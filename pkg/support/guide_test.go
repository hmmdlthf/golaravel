package support

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/golaravel/golaravel/pkg/ai"
)

// fakeGuide is a Guide that records its calls.
type fakeGuide struct {
	mu       sync.Mutex
	disabled bool
	screens  []GuideScreen
	context  string
	active   *GuideWalk
	activeEr error
	startErr error
	contErr  error
	retMode  string // mode the walk comes back with; the asked mode when empty

	startArgs []string // screen, goal, mode, values
	contArgs  []string // values, mode
	findQuery string
}

func (g *fakeGuide) Enabled(context.Context, *Ticket) bool { return !g.disabled }

func (g *fakeGuide) FindScreens(_ context.Context, _ *Ticket, query string) ([]GuideScreen, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.findQuery = query
	return g.screens, nil
}

func (g *fakeGuide) StartWalk(_ context.Context, _ *Ticket, screen, goal, mode, values string) (*GuideWalk, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.startArgs = []string{screen, goal, mode, values}
	if g.startErr != nil {
		return nil, g.startErr
	}
	if g.retMode != "" {
		mode = g.retMode
	}
	return &GuideWalk{ID: "W1", Rev: 1, Screen: screen, Mode: mode, State: "active"}, nil
}

func (g *fakeGuide) ContinueWalk(_ context.Context, _ *Ticket, values, mode string) (*GuideWalk, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.contArgs = []string{values, mode}
	if g.contErr != nil {
		return nil, g.contErr
	}
	if mode == "" {
		mode = "guide"
	}
	if g.retMode != "" {
		mode = g.retMode
	}
	return &GuideWalk{ID: "W1", Rev: 2, Mode: mode, State: "active"}, nil
}

func (g *fakeGuide) ActiveWalk(context.Context, *Ticket) (*GuideWalk, error) {
	return g.active, g.activeEr
}

func (g *fakeGuide) Context(context.Context, *Ticket) string { return g.context }

func TestNoGuideLeavesTurnUnchanged(t *testing.T) {
	svc, _, fake, _ := newTurnSvc(t, text("ok"))
	send(t, svc, "T1", "hi")
	req := fake.Requests()[0]
	if got := toolNames(req); got != "search_knowledge,report_bug,request_feature,hand_to_human" {
		t.Fatalf("tools: %s", got)
	}
	if strings.Contains(req.System, "walk") {
		t.Fatalf("system mentions walk: %q", req.System)
	}
}

func TestGuideToolsOffered(t *testing.T) {
	svc, _, fake, _ := newTurnSvc(t, text("ok"), text("ok"))
	g := &fakeGuide{}
	svc.SetGuide(g)
	send(t, svc, "T1", "hi")
	got := toolNames(fake.Requests()[0])
	if got != "search_knowledge,report_bug,request_feature,hand_to_human,find_screen,start_walk,continue_walk" {
		t.Fatalf("tools: %s", got)
	}
	if !strings.Contains(fake.Requests()[0].System, "walk") {
		t.Fatalf("system lacks the walk rules")
	}

	g.disabled = true
	send(t, svc, "T1", "again")
	req := fake.Requests()[1]
	if got := toolNames(req); got != v1390Tools {
		t.Fatalf("disabled guide tools: %s", got)
	}
	if strings.Contains(req.System, "walk") {
		t.Fatalf("disabled guide leaves rules in system: %q", req.System)
	}
}

func TestGuideToolsKeepRefuseTool(t *testing.T) {
	svc, _, fake, _ := newTurnSvc(t, text("ok"))
	svc.SetGuide(&fakeGuide{})
	svc.SetBoundaries(func(context.Context, *Ticket) string { return "no refunds" })
	send(t, svc, "T1", "hi")
	got := toolNames(fake.Requests()[0])
	if !strings.Contains(got, "refuse_request") || !strings.Contains(got, "start_walk") {
		t.Fatalf("tools: %s", got)
	}
}

// toolResult returns the content of the tool result the model got back in
// the last request.
func toolResult(t *testing.T, fake *ai.Fake) ai.ToolResult {
	t.Helper()
	reqs := fake.Requests()
	p := lastPart(reqs[len(reqs)-1].Messages)
	if p.ToolResult == nil {
		t.Fatalf("last part is not a tool result: %+v", p)
	}
	return *p.ToolResult
}

func TestFindScreenResult(t *testing.T) {
	svc, _, fake, _ := newTurnSvc(t,
		call("find_screen", map[string]any{"query": "add product"}), text("ok"),
		call("find_screen", map[string]any{"query": "nothing"}), text("ok"))
	g := &fakeGuide{screens: []GuideScreen{
		{Key: "products.create", Title: "New product", About: "Add an item to the catalog."},
		{Key: "products.import", Title: "Import", About: "Bulk upload."},
	}}
	svc.SetGuide(g)
	send(t, svc, "T1", "how do I add a product?")
	if g.findQuery != "add product" {
		t.Fatalf("query: %q", g.findQuery)
	}
	r := toolResult(t, fake)
	lines := strings.Split(r.Content, "\n")
	if len(lines) != 2 || r.IsError {
		t.Fatalf("result: %+v", r)
	}
	for i, s := range g.screens {
		for _, want := range []string{s.Key, s.Title, s.About} {
			if !strings.Contains(lines[i], want) {
				t.Errorf("line %d %q lacks %q", i, lines[i], want)
			}
		}
	}

	g.screens = nil
	send(t, svc, "T1", "and nothing?")
	if r := toolResult(t, fake); r.Content != "no screen fits" {
		t.Fatalf("empty result: %q", r.Content)
	}
}

func TestStartWalkArgs(t *testing.T) {
	svc, _, fake, _ := newTurnSvc(t,
		call("start_walk", map[string]any{"screen": "products.create", "goal": "add a mug", "mode": "do", "values": "Price: 5"}), text("ok"),
		call("start_walk", map[string]any{"screen": "products.create", "goal": "add a mug", "mode": "guide"}), text("ok"),
		call("start_walk", map[string]any{"screen": "products.create", "goal": "add a mug", "mode": "fly"}), text("ok"),
		call("start_walk", map[string]any{"goal": "add a mug", "mode": "guide"}), text("ok"),
		call("start_walk", map[string]any{"screen": "products.create", "mode": "guide"}), text("ok"),
		call("start_walk", map[string]any{"screen": "nope", "goal": "x", "mode": "guide"}), text("ok"),
		call("start_walk", map[string]any{"screen": "products.create", "goal": "x", "mode": "do"}), text("ok"),
		call("start_walk", map[string]any{"screen": "products.create", "goal": "x", "mode": "guide"}), text("ok"),
	)
	g := &fakeGuide{}
	svc.SetGuide(g)

	send(t, svc, "T1", "one")
	if got := strings.Join(g.startArgs, "|"); got != "products.create|add a mug|do|Price: 5" {
		t.Fatalf("args: %s", got)
	}
	if r := toolResult(t, fake); r.Content != "walk started (mode do)" || r.IsError {
		t.Fatalf("result: %+v", r)
	}

	send(t, svc, "T1", "two") // values optional
	if got := strings.Join(g.startArgs, "|"); got != "products.create|add a mug|guide|" {
		t.Fatalf("args: %s", got)
	}

	g.startArgs = nil
	for _, msg := range []string{"bad mode", "no screen", "no goal"} {
		send(t, svc, "T1", msg)
		if r := toolResult(t, fake); !r.IsError || !strings.HasPrefix(r.Content, "error:") {
			t.Fatalf("%s: %+v", msg, r)
		}
	}
	if g.startArgs != nil {
		t.Fatalf("bad arguments reached the guide: %v", g.startArgs)
	}

	g.startErr = ErrGuideUnknownScreen
	send(t, svc, "T1", "unknown")
	if r := toolResult(t, fake); !r.IsError || r.Content != "error: unknown screen; use a key from find_screen" {
		t.Fatalf("unknown screen: %+v", r)
	}

	// A guide that downgrades do to guide: the result says so.
	g.startErr, g.retMode = nil, "guide"
	send(t, svc, "T1", "downgrade")
	if r := toolResult(t, fake); r.Content != "walk started (mode guide)" {
		t.Fatalf("downgrade: %+v", r)
	}
	g.retMode = ""
	send(t, svc, "T1", "last")
	if r := toolResult(t, fake); r.Content != "walk started (mode guide)" {
		t.Fatalf("last: %+v", r)
	}
}

func TestStartWalkStoreFailure(t *testing.T) {
	svc, _, fake, events := newTurnSvc(t,
		call("start_walk", map[string]any{"screen": "s", "goal": "g", "mode": "guide"}), text("ok"))
	svc.SetGuide(&fakeGuide{startErr: errors.New("db down")})
	send(t, svc, "T1", "go")
	r := toolResult(t, fake)
	if !r.IsError || r.Content != "error: "+toolStoreFailure {
		t.Fatalf("result: %+v", r)
	}
	if !hasEvent[*ErrorEvent](*events) {
		t.Fatalf("no ErrorEvent: %v", *events)
	}
}

func TestContinueWalk(t *testing.T) {
	svc, _, fake, _ := newTurnSvc(t,
		call("continue_walk", map[string]any{"values": "Price: 5"}), text("ok"),
		call("continue_walk", map[string]any{"values": "Price: 5", "mode": "do"}), text("ok"),
		call("continue_walk", map[string]any{"values": "x", "mode": "fly"}), text("ok"),
		call("continue_walk", map[string]any{"values": "x"}), text("ok"),
	)
	g := &fakeGuide{}
	svc.SetGuide(g)
	send(t, svc, "T1", "one")
	if got := strings.Join(g.contArgs, "|"); got != "Price: 5|" {
		t.Fatalf("args: %s", got)
	}
	if r := toolResult(t, fake); r.Content != "walk continued (mode guide)" {
		t.Fatalf("result: %+v", r)
	}
	send(t, svc, "T1", "two")
	if got := strings.Join(g.contArgs, "|"); got != "Price: 5|do" {
		t.Fatalf("args: %s", got)
	}
	if r := toolResult(t, fake); r.Content != "walk continued (mode do)" {
		t.Fatalf("result: %+v", r)
	}
	g.contArgs = nil
	send(t, svc, "T1", "bad mode")
	if r := toolResult(t, fake); !r.IsError || g.contArgs != nil {
		t.Fatalf("bad mode: %+v %v", r, g.contArgs)
	}
	g.contErr = ErrGuideNoWalk
	send(t, svc, "T1", "none")
	if r := toolResult(t, fake); !r.IsError || r.Content != "error: no walk to continue" {
		t.Fatalf("no walk: %+v", r)
	}
}

func TestContinueWalkNoWalk(t *testing.T) {
	svc, _, fake, events := newTurnSvc(t, call("continue_walk", map[string]any{"values": "x"}), text("ok"))
	svc.SetGuide(&fakeGuide{contErr: ErrGuideNoWalk})
	send(t, svc, "T1", "go on")
	if r := toolResult(t, fake); !r.IsError || r.Content != "error: no walk to continue" {
		t.Fatalf("result: %+v", r)
	}
	if hasEvent[*ErrorEvent](*events) {
		t.Fatalf("ErrGuideNoWalk is not a store failure")
	}
}

func TestInstructionCarriesContext(t *testing.T) {
	svc, _, fake, _ := newTurnSvc(t, text("ok"))
	svc.SetGuide(&fakeGuide{context: "A walk is paused; it needs: Price"})
	send(t, svc, "T1", "hi")
	sys := fake.Requests()[0].System
	for _, want := range []string{
		"A walk is paused; it needs: Price",
		"Offer a walk when a screen from find_screen fits the user's question.",
		"Never describe a screen that find_screen did not return.",
		`Use mode "do" only when the user asked you to do it for them.`,
	} {
		if !strings.Contains(sys, want) {
			t.Errorf("system lacks %q\n%s", want, sys)
		}
	}
}

func TestBudgetKeyExported(t *testing.T) {
	svc, _, _, _ := newTurnSvc(t)
	if got := svc.BudgetKey(&Ticket{TenantID: "t9"}); got != "t9" {
		t.Fatalf("BudgetKey = %q", got)
	}
	if got := svc.BudgetKey(&Ticket{}); got != "app" {
		t.Fatalf("BudgetKey = %q", got)
	}
}
