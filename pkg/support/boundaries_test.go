package support

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/ai"
)

func toolNames(req ai.Request) string {
	var names []string
	for _, tool := range req.Tools {
		names = append(names, tool.Name)
	}
	return strings.Join(names, ",")
}

const v1390Tools = "ask_user,search_knowledge,report_bug,request_feature,hand_to_human"

func TestNoBoundariesMeansV1390Tools(t *testing.T) {
	base, _, baseFake, _ := newTurnSvc(t, text("ok"))
	send(t, base, "T1", "hello")
	want := baseFake.Requests()[0]

	empty, _, emptyFake, _ := newTurnSvc(t, text("ok"))
	empty.SetBoundaries(func(ctx context.Context, tk *Ticket) string { return "  " })
	send(t, empty, "T1", "hello")
	got := emptyFake.Requests()[0]

	if toolNames(want) != v1390Tools || toolNames(got) != v1390Tools {
		t.Fatalf("tools: %q / %q", toolNames(want), toolNames(got))
	}
	if got.System != want.System {
		t.Fatalf("system prompt changed:\n%q\n%q", got.System, want.System)
	}
	if len(turnTools) != 5 {
		t.Fatalf("turnTools was mutated: %d", len(turnTools))
	}
}

func TestBoundariesAddRulesAndTool(t *testing.T) {
	svc, _, fake, _ := newTurnSvc(t, text("ok"))
	svc.SetBoundaries(func(ctx context.Context, tk *Ticket) string { return "Refuse: changes to billing." })
	send(t, svc, "T1", "hello")
	req := fake.Requests()[0]
	if !strings.Contains(req.System, "Request rules:") || !strings.Contains(req.System, "Refuse: changes to billing.") {
		t.Fatalf("system: %q", req.System)
	}
	if toolNames(req) != v1390Tools+",refuse_request" {
		t.Fatalf("tools: %s", toolNames(req))
	}
	if len(turnTools) != 5 {
		t.Fatalf("turnTools was mutated: %d", len(turnTools))
	}
}

func TestRefuseRequestRecordsRefusal(t *testing.T) {
	svc, store, fake, events := newTurnSvc(t,
		call("refuse_request", map[string]any{"summary": "Rewrite billing", "reason": "Changes to billing are refused."}),
		text("Sorry, no."))
	svc.SetBoundaries(func(ctx context.Context, tk *Ticket) string { return "Refuse: changes to billing." })
	reply := send(t, svc, "T1", "Please rewrite billing")
	if reply.Content != "Sorry, no." {
		t.Fatalf("reply: %+v", reply)
	}
	got := intakes(t, store, "T1")
	if len(got) != 1 {
		t.Fatalf("intakes: %d", len(got))
	}
	in := got[0]
	if in.Kind != IntakeFeature || in.Status != IntakeStatusRefused || in.Reason != "Changes to billing are refused." ||
		in.Summary != "Rewrite billing" || in.Original != "Please rewrite billing" {
		t.Fatalf("intake: %+v", in)
	}
	refused, recorded := 0, 0
	for _, e := range *events {
		switch ev := e.(type) {
		case *IntakeRefusedEvent:
			refused++
			if ev.Intake.ID != in.ID || ev.Ticket.ID != "T1" || ev.Timestamp.IsZero() {
				t.Fatalf("event: %+v", ev)
			}
		case *IntakeRecordedEvent:
			recorded++
		}
	}
	if refused != 1 || recorded != 0 {
		t.Fatalf("refused=%d recorded=%d", refused, recorded)
	}
	res := lastPart(fake.Requests()[1].Messages).ToolResult
	if res == nil || res.IsError || !strings.Contains(res.Content, "refusal") || !strings.Contains(res.Content, "logged") {
		t.Fatalf("tool result: %+v", res)
	}
}

func TestRefuseRequestWithoutBoundariesIsUnknownTool(t *testing.T) {
	svc, store, fake, events := newTurnSvc(t,
		call("refuse_request", map[string]any{"summary": "x", "reason": "y"}),
		text("ok"))
	send(t, svc, "T1", "hello")
	if n := len(intakes(t, store, "T1")); n != 0 {
		t.Fatalf("intakes: %d", n)
	}
	if hasEvent[*IntakeRefusedEvent](*events) {
		t.Fatal("refused event dispatched")
	}
	res := lastPart(fake.Requests()[1].Messages).ToolResult
	if res == nil || !res.IsError {
		t.Fatalf("tool result: %+v", res)
	}
}

func TestPostNotice(t *testing.T) {
	svc, store, _, events := newTurnSvc(t, text("hi"))
	send(t, svc, "T1", "hello")
	before := ticket(t, store, "T1")
	mode, status, n := before.Mode, before.Status, len(before.Messages)
	*events = nil

	ctx := context.Background()
	m, err := svc.PostNotice(ctx, "T1", "Your request was accepted.", "k1")
	if err != nil {
		t.Fatal(err)
	}
	if m.SenderType != "system" || m.OriginalLanguage != "en" || m.Content != "Your request was accepted." || !strings.HasPrefix(m.ID, "MSG-") || len(m.ID) != 36 {
		t.Fatalf("message: %+v", m)
	}
	if c := countEvents[*MessageAddedEvent](*events); c != 1 {
		t.Fatalf("events: %d", c)
	}
	again, err := svc.PostNotice(ctx, "T1", "different text", "k1")
	if err != nil {
		t.Fatal(err)
	}
	if again.ID != m.ID || again.Content != m.Content {
		t.Fatalf("second: %+v", again)
	}
	if c := countEvents[*MessageAddedEvent](*events); c != 1 {
		t.Fatalf("events after repeat: %d", c)
	}
	for range 2 {
		if _, err := svc.PostNotice(ctx, "T1", "no key", ""); err != nil {
			t.Fatal(err)
		}
	}
	after := ticket(t, store, "T1")
	if len(after.Messages) != n+3 {
		t.Fatalf("messages: %d, want %d", len(after.Messages), n+3)
	}
	if after.Mode != mode || after.Status != status {
		t.Fatalf("ticket changed: %s/%s", after.Mode, after.Status)
	}
	if _, err := svc.PostNotice(ctx, "NOPE", "x", "k"); !errors.Is(err, ErrTicketNotFound) {
		t.Fatalf("unknown ticket: %v", err)
	}
}

func countEvents[T any](events []any) int {
	n := 0
	for _, e := range events {
		if _, ok := e.(T); ok {
			n++
		}
	}
	return n
}

type blockingProvider struct {
	started chan struct{}
	release chan struct{}
}

func (b *blockingProvider) Complete(ctx context.Context, req ai.Request) (*ai.Response, error) {
	close(b.started)
	<-b.release
	return &ai.Response{Text: "done"}, nil
}

func TestPostNoticeWaitsForTheTicketLock(t *testing.T) {
	svc, _, _, _ := newTurnSvc(t, text("first"))
	send(t, svc, "T1", "hello")
	bp := &blockingProvider{started: make(chan struct{}), release: make(chan struct{})}
	svc.SetProvider(bp)

	turnDone := make(chan struct{})
	go func() {
		defer close(turnDone)
		_, _, _ = svc.SendUserMessage(context.Background(), "T1", "u1", "Ann", "again", "en")
	}()
	<-bp.started

	posted := make(chan struct{})
	go func() {
		defer close(posted)
		_, _ = svc.PostNotice(context.Background(), "T1", "notice", "")
	}()
	select {
	case <-posted:
		t.Fatal("PostNotice returned while a turn held the ticket")
	case <-time.After(100 * time.Millisecond):
	}
	close(bp.release)
	select {
	case <-posted:
	case <-time.After(2 * time.Second):
		t.Fatal("PostNotice did not return after the turn ended")
	}
	<-turnDone
}
