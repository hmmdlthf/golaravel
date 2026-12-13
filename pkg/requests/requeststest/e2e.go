package requeststest

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/golaravel/golaravel/pkg/ai"
	"github.com/golaravel/golaravel/pkg/requests"
	"github.com/golaravel/golaravel/pkg/support"
)

// RunFeatureFromChatToDone walks one feature request through the whole path
// on the stores it is given: a user asks in the chat, the AI records the
// request, an owner and a super admin approve it, the queue opens an issue
// on a fake tracker, the developer labels it accepted and then closes it as
// completed. It checks the notices the requester's ticket received, in order,
// and that nothing identifying the requester reached the tracker.
//
// Both stores must be empty and migrated. The memory stores, and the SQL
// stores in the integration module, run it.
func RunFeatureFromChatToDone(t *testing.T, chat support.Store, store requests.Store) {
	t.Helper()
	ctx := context.Background()
	now := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	const original = "mage original words about dark mode"

	if err := chat.CreateTicket(ctx, &support.Ticket{
		ID: "T-e2e", TenantID: "t1", UserKey: "u-e2e", UserName: "Amal Perera", Subject: "dark mode",
		Category: support.CategorySupport, Mode: support.ModeAI, Status: support.StatusOpen,
		Priority: support.PriorityNormal, Language: "en",
	}); err != nil {
		t.Fatalf("create ticket: %v", err)
	}
	fake := ai.NewFake(
		&ai.Response{ToolCalls: []ai.ToolCall{{ID: "c1", Name: "request_feature", Args: map[string]any{
			"summary": "Dark mode", "details": "Add a dark colour theme", "size": "medium",
		}}}},
		&ai.Response{Text: "Thanks, I recorded your request."},
	)
	svc := support.NewService(chat)
	svc.SetProvider(fake)
	svc.SetApp("shop", "1.2.0")

	tracker := requests.NewFakeTracker()
	q, err := requests.New(requests.Config{
		Store: store, Support: svc, Tracker: tracker, Now: func() time.Time { return now },
		Ladder: func(context.Context, *support.Ticket) []requests.Stage {
			return []requests.Stage{{Name: "owner", TenantID: "t1"}, {Name: "super_admin"}}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	q.Attach()
	work := func() {
		t.Helper()
		if _, err := q.Work(ctx); err != nil {
			t.Fatalf("work: %v", err)
		}
	}
	owner := &requests.Approver{ID: "own", Stage: "owner", TenantID: "t1"}
	super := &requests.Approver{ID: "sup", Stage: "super_admin"}
	dev := &requests.Approver{ID: "dev", Developer: true}

	// 1. The user asks; the AI records it; the queue holds it at the owner.
	if _, reply, err := svc.SendUserMessage(ctx, "T-e2e", "u-e2e", "Amal Perera", original, "en"); err != nil || reply == nil {
		t.Fatalf("chat turn: %v %+v", err, reply)
	}
	work()
	waiting, err := q.Waiting(ctx, owner)
	if err != nil || len(waiting) != 1 {
		t.Fatalf("owner waiting: %v %+v", err, waiting)
	}
	id := waiting[0].ID
	if w, _ := q.Waiting(ctx, super); len(w) != 0 {
		t.Fatalf("super admin sees the item before the owner decided: %+v", w)
	}

	// 2. The owner approves, then the super admin.
	if err := q.Approve(ctx, owner, id); err != nil {
		t.Fatalf("owner approve: %v", err)
	}
	work()
	if err := q.Approve(ctx, super, id); err != nil {
		t.Fatalf("super approve: %v", err)
	}
	work()

	// 3. The item is with the developer and an issue exists.
	if n := tracker.Count("create"); n != 1 {
		t.Fatalf("issues created = %d, calls %v", n, tracker.Calls())
	}
	v, err := q.Open(ctx, dev, id)
	if err != nil || v.Item.State != requests.StateWithDeveloper || v.Item.IssueNumber != 1 {
		t.Fatalf("developer view: %v %+v", err, v)
	}
	for _, leak := range []string{original, "Amal", "u-e2e", "t1", "T-e2e"} {
		if strings.Contains(tracker.Body(1), leak) || strings.Contains(tracker.Title(1), leak) {
			t.Fatalf("the issue leaks %q:\n%s", leak, tracker.Body(1))
		}
	}
	for _, s := range v.Sources {
		if s.Original != "" || s.HasRecording {
			t.Fatalf("the developer sees the requester's words or recording: %+v", s)
		}
	}

	// 4. The developer labels it accepted on the tracker, then closes it as completed.
	tracker.Set(1, func(is *requests.Issue) { is.Labels = append(is.Labels, "accepted") })
	if err := q.SyncIssue(ctx, 1); err != nil {
		t.Fatal(err)
	}
	work()
	if got := stateOf(t, q, dev, id); got != requests.StateAccepted {
		t.Fatalf("state after the label = %s", got)
	}
	tracker.Set(1, func(is *requests.Issue) { is.Open, is.CloseReason = false, "completed" })
	if err := q.SyncIssue(ctx, 1); err != nil {
		t.Fatal(err)
	}
	work()
	if got := stateOf(t, q, dev, id); got != requests.StateDone {
		t.Fatalf("state after closing = %s", got)
	}

	// 5. The requester's ticket holds the six notices, in order.
	got := Notices(t, chat, "T-e2e")
	want := []string{
		"was received", "approved by owner", "approved by super_admin",
		"is now with the developer", "was accepted", "is done",
	}
	if len(got) != len(want) {
		t.Fatalf("notices = %q", got)
	}
	for i, w := range want {
		if !strings.Contains(got[i], w) || !strings.Contains(got[i], `"Dark mode"`) {
			t.Fatalf("notice %d = %q, want it to contain %q", i, got[i], w)
		}
	}
}

// Notices returns the system messages on a ticket, oldest first.
func Notices(t *testing.T, chat support.Store, ticketID string) []string {
	t.Helper()
	tk, err := chat.GetTicket(context.Background(), ticketID)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, m := range tk.Messages {
		if m.SenderType == "system" {
			out = append(out, m.Content)
		}
	}
	return out
}

func stateOf(t *testing.T, q *requests.Queue, a *requests.Approver, id string) requests.State {
	t.Helper()
	v, err := q.Open(context.Background(), a, id)
	if err != nil {
		t.Fatalf("open %s: %v", id, err)
	}
	return v.Item.State
}
