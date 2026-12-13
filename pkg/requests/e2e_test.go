package requests_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/golaravel/golaravel/pkg/ai"
	gcontext "github.com/golaravel/golaravel/pkg/context"
	"github.com/golaravel/golaravel/pkg/ratelimit"
	"github.com/golaravel/golaravel/pkg/requests"
	"github.com/golaravel/golaravel/pkg/requests/requeststest"
	"github.com/golaravel/golaravel/pkg/router"
	"github.com/golaravel/golaravel/pkg/support"
)

var (
	e2eNow   = time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	e2eOwner = &requests.Approver{ID: "own", Stage: "owner", TenantID: "t1"}
	e2eSuper = &requests.Approver{ID: "sup", Stage: "super_admin"}
	e2eDev   = &requests.Approver{ID: "dev", Developer: true}
)

type e2eEnv struct {
	chat    *support.MemorySupportStore
	store   *requests.MemoryStore
	svc     *support.Service
	fake    *ai.Fake
	tracker *requests.FakeTracker // nil when the test asked for none
	q       *requests.Queue
}

// newE2E builds a chat service with a scripted AI and a queue on memory
// stores. The ticket T1 belongs to tenant t1.
func newE2E(t *testing.T, withTracker bool, replies ...*ai.Response) *e2eEnv {
	t.Helper()
	e := &e2eEnv{chat: support.NewMemorySupportStore(), store: requests.NewMemoryStore(), fake: ai.NewFake(replies...)}
	e.svc = support.NewService(e.chat)
	e.svc.SetProvider(e.fake)
	e.svc.SetApp("shop", "1.2.0")
	if withTracker {
		e.tracker = requests.NewFakeTracker()
	}
	e.q = e.newQueue(t)
	e.addTicket(t, "T1", "t1")
	return e
}

// newQueue builds a queue on the env's stores.
func (e *e2eEnv) newQueue(t *testing.T) *requests.Queue {
	t.Helper()
	cfg := requests.Config{
		Store: e.store, Support: e.svc, Now: func() time.Time { return e2eNow }, StartFrom: e2eNow.Add(-time.Hour),
		Ladder: func(context.Context, *support.Ticket) []requests.Stage {
			return []requests.Stage{{Name: "owner", TenantID: "t1"}, {Name: "super_admin"}}
		},
	}
	if e.tracker != nil {
		cfg.Tracker = e.tracker
	}
	q, err := requests.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	return q
}

func (e *e2eEnv) addTicket(t *testing.T, id, tenant string) {
	t.Helper()
	err := e.chat.CreateTicket(context.Background(), &support.Ticket{
		ID: id, TenantID: tenant, UserKey: "user-" + id, UserName: "Amal", Subject: "help",
		Category: support.CategorySupport, Mode: support.ModeAI, Status: support.StatusOpen,
		Priority: support.PriorityNormal, Language: "en",
	})
	if err != nil {
		t.Fatal(err)
	}
}

func (e *e2eEnv) say(t *testing.T, ticket, text string) {
	t.Helper()
	if _, _, err := e.svc.SendUserMessage(context.Background(), ticket, "user-"+ticket, "Amal", text, "en"); err != nil {
		t.Fatal(err)
	}
}

func (e *e2eEnv) work(t *testing.T, q *requests.Queue) {
	t.Helper()
	if _, err := q.Work(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func toolCall(name string, args map[string]any) *ai.Response {
	return &ai.Response{ToolCalls: []ai.ToolCall{{ID: "c-" + name, Name: name, Args: args}}}
}

func featureCall() *ai.Response {
	return toolCall("request_feature", map[string]any{"summary": "Dark mode", "details": "A dark theme", "size": "small"})
}

func bugCall() *ai.Response {
	return toolCall("report_bug", map[string]any{"summary": "Save fails", "steps": "Press save", "severity": "high"})
}

func contains(t *testing.T, notices []string, want ...string) {
	t.Helper()
	if len(notices) != len(want) {
		t.Fatalf("notices = %q, want %d of them", notices, len(want))
	}
	for i, w := range want {
		if !strings.Contains(notices[i], w) {
			t.Fatalf("notice %d = %q, want it to contain %q", i, notices[i], w)
		}
	}
}

func TestFeatureFromChatToDone(t *testing.T) {
	requeststest.RunFeatureFromChatToDone(t, support.NewMemorySupportStore(), requests.NewMemoryStore())
}

func TestBugFromChatToRejected(t *testing.T) {
	ctx := context.Background()
	e := newE2E(t, true, bugCall(), &ai.Response{Text: "Recorded."})
	e.q.Attach()
	e.say(t, "T1", "Saving does nothing")
	e.work(t, e.q)
	// A bug skips the ladder.
	if w, _ := e.q.Waiting(ctx, e2eOwner); len(w) != 0 {
		t.Fatalf("a bug waits at the owner: %+v", w)
	}
	items, err := e.q.DeveloperItems(ctx, e2eDev, nil)
	if err != nil || len(items) != 1 || items[0].State != requests.StateWithDeveloper || items[0].IssueNumber != 1 {
		t.Fatalf("developer items: %v %+v", err, items)
	}
	// The developer closes the issue as not planned and writes /reason.
	e.tracker.Set(1, func(is *requests.Issue) {
		is.Open, is.CloseReason, is.Reason = false, "not_planned", "Out of scope for this year"
	})
	if err := e.q.SyncIssue(ctx, 1); err != nil {
		t.Fatal(err)
	}
	e.work(t, e.q)
	v, err := e.q.Open(ctx, e2eDev, items[0].ID)
	if err != nil || v.Item.State != requests.StateRejected || v.Item.RejectedBy != requests.StageDeveloper ||
		!strings.Contains(v.Item.RejectReason, "Out of scope for this year") {
		t.Fatalf("item: %v %+v", err, v)
	}
	notices := requeststest.Notices(t, e.chat, "T1")
	contains(t, notices, "was received", "is now with the developer", "was declined")
	if !strings.Contains(notices[2], "Out of scope for this year") {
		t.Fatalf("the requester is not told the reason: %q", notices[2])
	}
}

func TestRefusalNeverQueues(t *testing.T) {
	ctx := context.Background()
	e := newE2E(t, true,
		toolCall("refuse_request", map[string]any{"summary": "Rewrite billing", "reason": "Changes to billing are refused."}),
		&ai.Response{Text: "Sorry, that is not something we take."})
	e.q.Attach()
	if err := e.q.SetBoundaries(ctx, e2eDev, &requests.Boundaries{Refused: []string{"Changes to billing."}}); err != nil {
		t.Fatal(err)
	}
	e.say(t, "T1", "Please rewrite billing")
	e.work(t, e.q)

	if items, _ := e.q.DeveloperItems(ctx, e2eDev, nil); len(items) != 0 {
		t.Fatalf("a refused request became an item: %+v", items)
	}
	if w, _ := e.q.Waiting(ctx, e2eOwner); len(w) != 0 {
		t.Fatalf("a refused request waits at the owner: %+v", w)
	}
	refusals, err := e.q.Refusals(ctx, e2eDev, 10, 0)
	if err != nil || len(refusals) != 1 || refusals[0].Summary != "Rewrite billing" || refusals[0].Reason != "Changes to billing are refused." {
		t.Fatalf("refusals: %v %+v", err, refusals)
	}
	if calls := e.tracker.Calls(); len(calls) != 0 {
		t.Fatalf("the tracker was called: %v", calls)
	}
	first := e.fake.Requests()[0]
	var tools []string
	for _, tl := range first.Tools {
		tools = append(tools, tl.Name)
	}
	if !strings.Contains(first.System, "Changes to billing.") || !strings.Contains(strings.Join(tools, ","), "refuse_request") {
		t.Fatalf("the AI was not given the boundaries: tools %v", tools)
	}
	if n := requeststest.Notices(t, e.chat, "T1"); len(n) != 0 {
		t.Fatalf("a refusal sent notices: %q", n)
	}
}

// httpDo sends one request through the mounted routes.
func httpDo(t *testing.T, r *router.Router, method, path, who string, body any) (int, map[string]any) {
	t.Helper()
	var rd *strings.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = strings.NewReader(string(b))
	} else {
		rd = strings.NewReader("")
	}
	req := httptest.NewRequest(method, path, rd)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Who", who)
	w := httptest.NewRecorder()
	c := gcontext.NewContext()
	c.Reset(w, req)
	handlers := r.Match(req.Method, req.URL.Path, c)
	if handlers == nil {
		t.Fatalf("no route for %s %s", method, path)
	}
	c.SetHandlers(handlers)
	if err := c.Next(); err != nil {
		t.Fatalf("handler error: %v", err)
	}
	var out map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

func TestNoTrackerNoProvider(t *testing.T) {
	_ = ratelimit.Clear()
	t.Cleanup(func() { _ = ratelimit.Clear() })
	ctx := context.Background()
	e := newE2E(t, false, featureCall(), &ai.Response{Text: "Recorded."})
	e.q.Attach()
	approvers := map[string]*requests.Approver{"owner": e2eOwner, "super": e2eSuper, "dev": e2eDev}
	r := router.New()
	requests.Mount(r, "/requests", e.q, requests.Options{
		Approver: func(c *gcontext.Context) (*requests.Approver, error) {
			if a, ok := approvers[c.Header("X-Who")]; ok {
				return a, nil
			}
			return nil, errors.New("not signed in")
		},
	})

	e.say(t, "T1", "Please add dark mode")
	e.work(t, e.q)

	code, list := httpDo(t, r, "GET", "/requests/items?view=waiting", "owner", nil)
	items, _ := list["items"].([]any)
	if code != http.StatusOK || len(items) != 1 {
		t.Fatalf("owner waiting: %d %v", code, list)
	}
	id := items[0].(map[string]any)["id"].(string)
	step := func(who, action string, body any) {
		t.Helper()
		if code, out := httpDo(t, r, "POST", "/requests/items/"+id+"/"+action, who, body); code != http.StatusOK {
			t.Fatalf("%s %s: %d %v", who, action, code, out)
		}
		e.work(t, e.q)
	}
	step("owner", "approve", nil)
	step("super", "approve", nil)
	step("dev", "accept", nil)
	step("dev", "done", nil)

	code, got := httpDo(t, r, "GET", "/requests/items/"+id, "dev", nil)
	item, _ := got["item"].(map[string]any)
	if item == nil {
		item = got
	}
	if code != http.StatusOK || item["state"] != string(requests.StateDone) {
		t.Fatalf("final item: %d %v", code, got)
	}
	contains(t, requeststest.Notices(t, e.chat, "T1"),
		"was received", "approved by owner", "approved by super_admin", "is now with the developer", "was accepted", "is done")
	// Nothing but the chat turn used the AI: no duplicate check was made.
	if n := len(e.fake.Requests()); n != 2 {
		t.Fatalf("provider calls = %d, want the 2 of the chat turn", n)
	}
	if v, err := e.q.Open(ctx, e2eDev, id); err != nil || v.Item.IssueNumber != 0 {
		t.Fatalf("an issue number without a tracker: %v %+v", err, v)
	}
}

func TestProcessRestartLosesNothing(t *testing.T) {
	ctx := context.Background()
	e := newE2E(t, true, bugCall(), &ai.Response{Text: "Recorded."})
	first := e.q
	first.Attach()
	e.say(t, "T1", "Saving does nothing")
	// The process dies before the worker ran a single job.
	if n := requeststest.Notices(t, e.chat, "T1"); len(n) != 0 {
		t.Fatalf("notices before the worker: %q", n)
	}
	if e.tracker.Count("create") != 0 {
		t.Fatal("an issue was created before the worker ran")
	}

	// A report recorded while no queue was listening.
	e.addTicket(t, "T2", "t1")
	err := e.chat.AddIntake(ctx, &support.Intake{
		ID: "INT-missed", TicketID: "T2", TenantID: "t1", Kind: support.IntakeBug, Summary: "Export is empty",
		Details: "Press export", Level: "normal", Original: "export is empty", Status: support.IntakeStatusNew, CreatedAt: e2eNow,
	})
	if err != nil {
		t.Fatal(err)
	}

	// A new process: a new Queue on the same stores.
	second := e.newQueue(t)
	e.work(t, second)

	contains(t, requeststest.Notices(t, e.chat, "T1"), "was received", "is now with the developer")
	contains(t, requeststest.Notices(t, e.chat, "T2"), "was received", "is now with the developer")
	if n := e.tracker.Count("create"); n != 2 {
		t.Fatalf("issues created = %d, calls %v", n, e.tracker.Calls())
	}
	// Running the worker again repeats nothing.
	e.work(t, second)
	if e.tracker.Count("create") != 2 || len(requeststest.Notices(t, e.chat, "T1")) != 2 {
		t.Fatalf("a second pass repeated work: %v", e.tracker.Calls())
	}
}
