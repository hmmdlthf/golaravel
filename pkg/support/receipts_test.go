package support

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/ai"
)

func messagesOf(tk map[string]any) (types, contents []string) {
	for _, m := range tk["messages"].([]any) {
		types = append(types, m.(map[string]any)["sender_type"].(string))
		contents = append(contents, m.(map[string]any)["content"].(string))
	}
	return
}

// The line that says a person will answer is stored when the ticket is handed
// over, so whatever comes later comes after it.
func TestHandOffNoticeKeepsItsPlace(t *testing.T) {
	a := newApp(t)
	u, s := user("u1", "t1"), staff("super_admin", "")
	id := a.openTicket(u)
	expect(t, a.do("POST", "/support/tickets/"+id+"/human", u, nil), http.StatusOK, "")
	expect(t, a.do("POST", "/support/tickets/"+id+"/human", u, nil), http.StatusOK, "")
	expect(t, a.do("POST", "/support/staff/tickets/"+id+"/messages", s, map[string]any{"message": "Hi, Sam here"}), http.StatusOK, "")

	w := a.do("GET", "/support/tickets/"+id, u, nil)
	types, contents := messagesOf(decode(t, w)["ticket"].(map[string]any))
	n := len(types)
	if n < 3 || types[n-2] != "system" || contents[n-2] != noticeEscalated("en") || types[n-1] != "agent" || types[n-3] == "system" {
		t.Fatalf("messages: %v %v", types, contents)
	}
}

func TestHandOffByTheAssistantAnswersWithTheNotice(t *testing.T) {
	a := newApp(t)
	u := user("u1", "t1")
	id := a.openTicket(u)
	a.fake.Push(&ai.Response{ToolCalls: []ai.ToolCall{{ID: "c1", Name: "hand_to_human", Args: map[string]any{"reason": "asked"}}}})
	a.fake.Push(&ai.Response{Text: "I passed it on."})
	w := a.do("POST", "/support/tickets/"+id+"/messages", u, map[string]any{"message": "a person please"})
	expect(t, w, http.StatusOK, "")
	body := decode(t, w)
	if body["reply"].(map[string]any)["content"] != "I passed it on." || body["notice"].(map[string]any)["content"] != noticeEscalated("en") {
		t.Fatalf("answer: %v", body)
	}
	w = a.do("GET", "/support/tickets/"+id, u, nil)
	types, _ := messagesOf(decode(t, w)["ticket"].(map[string]any))
	if n := len(types); types[n-2] != "ai" || types[n-1] != "system" {
		t.Fatalf("messages: %v", types)
	}
}

func receiptsContract(t *testing.T, s fullStore) {
	ctx := context.Background()
	rs := s.(ReceiptStore)
	if err := s.CreateTicket(ctx, &Ticket{ID: "R1", Subject: "x", UserKey: "u"}); err != nil {
		t.Fatal(err)
	}
	stale, _ := s.GetTicket(ctx, "R1")
	staleCopy := *stale
	at := time.Now().Round(0)
	mark := func(side Side, read bool, at time.Time, want bool) {
		t.Helper()
		got, err := rs.MarkReceipt(ctx, "R1", side, read, at)
		if err != nil || got != want {
			t.Fatalf("mark %s read=%v: %v %v", side, read, got, err)
		}
	}
	mark(SideStaff, false, at, true)
	mark(SideStaff, false, at, false)
	mark(SideStaff, true, at.Add(-time.Nanosecond), true) // delivered stays ahead
	mark(SideUser, true, at.Add(time.Second), true)
	mark(SideUser, false, at, false) // never back

	// Saving a ticket loaded earlier keeps them.
	if err := s.UpdateTicket(ctx, &staleCopy); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetTicket(ctx, "R1")
	if err != nil {
		t.Fatal(err)
	}
	r := got.Receipts
	if !r.StaffDeliveredAt.Equal(at) || !r.StaffReadAt.Equal(at.Add(-time.Nanosecond)) ||
		!r.UserReadAt.Equal(at.Add(time.Second)) || !r.UserDeliveredAt.Equal(at.Add(time.Second)) {
		t.Fatalf("receipts: %+v (at %v)", r, at)
	}
	if ts, _ := s.ListTickets(ctx, TicketFilter{UserKey: "u"}); len(ts) != 1 || !ts[0].Receipts.StaffDeliveredAt.Equal(at) {
		t.Fatalf("listed: %+v", ts)
	}
}

func TestReceiptStores(t *testing.T) {
	t.Run("memory", func(t *testing.T) { receiptsContract(t, NewMemorySupportStore()) })
	t.Run("sql", func(t *testing.T) {
		s, _ := newSQLiteStore(t)
		receiptsContract(t, s)
	})
}

// Tables made before the receipts get their columns, and keep their rows.
func TestMigrateAddsReceiptColumns(t *testing.T) {
	ctx := context.Background()
	s, db := newSQLiteStore(t)
	if err := s.CreateTicket(ctx, &Ticket{ID: "OLD", Subject: "x"}); err != nil {
		t.Fatal(err)
	}
	for _, c := range receiptCols {
		if _, err := db.Exec("ALTER TABLE " + s.tickets + " DROP COLUMN " + c); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		if err := s.Migrate(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if tk, err := s.GetTicket(ctx, "OLD"); err != nil || tk.Receipts != (Receipts{}) {
		t.Fatalf("%+v %v", tk, err)
	}
}

func TestHTTP_Receipts(t *testing.T) {
	var events []Receipts
	a := newApp(t, appConfig{setup: func(svc *Service) {
		svc.OnEvent(func(e any) {
			if r, ok := e.(*receiptsEvent); ok {
				events = append(events, r.Receipts)
			}
		})
	}})
	u, s := user("u1", "t1"), staff("super_admin", "")
	id := a.openTicket(u)
	path := "/support/tickets/" + id
	state := func(sender string) MessageState {
		t.Helper()
		tk, err := a.svc.Store().GetTicket(context.Background(), id)
		if err != nil {
			t.Fatal(err)
		}
		for i := len(tk.Messages) - 1; i >= 0; i-- {
			if tk.Messages[i].SenderType == sender {
				return tk.MessageState(&tk.Messages[i])
			}
		}
		t.Fatalf("no %s message", sender)
		return ""
	}
	if got := state("user"); got != MessageRead {
		t.Fatalf("a message the assistant answered: %s", got)
	}
	if got := state("ai"); got != "" {
		t.Fatalf("the assistant's message: %s", got)
	}

	expect(t, a.do("POST", path+"/human", u, nil), http.StatusOK, "")
	expect(t, a.do("POST", path+"/messages", u, map[string]any{"message": "hello?"}), http.StatusOK, "")
	if got := state("user"); got != MessageSent {
		t.Fatalf("after sending: %s", got)
	}
	expect(t, a.do("GET", "/support/staff/tickets", s, nil), http.StatusOK, "")
	if got := state("user"); got != MessageDelivered {
		t.Fatalf("after staff listed: %s", got)
	}
	expect(t, a.do("GET", "/support/staff/tickets/"+id, s, nil), http.StatusOK, "")
	expect(t, a.do("GET", "/support/staff/tickets/"+id, s, nil), http.StatusOK, "")
	if got := state("user"); got != MessageRead {
		t.Fatalf("after staff opened: %s", got)
	}
	if len(events) != 2 {
		t.Fatalf("events: %+v", events)
	}

	w := a.do("POST", "/support/staff/tickets/"+id+"/messages", s, map[string]any{"message": "Sam here"})
	expect(t, w, http.StatusOK, "")
	staffMsg := decode(t, w)["message"].(map[string]any)["id"]
	if got := state("agent"); got != MessageSent {
		t.Fatalf("staff message sent: %s", got)
	}
	expect(t, a.do("GET", "/support/tickets", u, nil), http.StatusOK, "")
	if got := state("agent"); got != MessageDelivered {
		t.Fatalf("staff message listed: %s", got)
	}
	expect(t, a.do("POST", path+"/receipt", user("u2", "t1"), map[string]any{"message_id": staffMsg, "read": true}), http.StatusNotFound, "not_found")
	expect(t, a.do("POST", path+"/receipt", u, map[string]any{"message_id": "nope", "read": true}), http.StatusUnprocessableEntity, "unknown_message")
	expect(t, a.do("POST", path+"/receipt", u, map[string]any{"message_id": staffMsg, "read": true}), http.StatusOK, "")
	if got := state("agent"); got != MessageRead {
		t.Fatalf("staff message seen: %s", got)
	}
	tk := decode(t, a.do("GET", path, u, nil))["ticket"].(map[string]any)
	if r := tk["receipts"].(map[string]any); r["user_read_at"] == nil || r["staff_read_at"] == nil {
		t.Fatalf("receipts: %v", r)
	}
}
