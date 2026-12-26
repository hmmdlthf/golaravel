package support

import (
	"context"
	"testing"
)

// A ticket goes to a partner first, which passes it on; the user hears each
// time who answers.
func TestPassOn(t *testing.T) {
	ctx := context.Background()
	s := NewService(NewMemorySupportStore())
	s.SetDefaultPanel("ops")
	s.SetParent(func(_ context.Context, t *Ticket) string {
		if t.TenantID == "shop" {
			return "partner:1"
		}
		return ""
	})
	s.SetAnswerer(func(_ context.Context, t *Ticket) string {
		if t.TargetPanel == "partner:1" {
			return "Kandy Computers"
		}
		return ""
	})
	var to []string
	s.OnEvent(func(ev any) {
		if e, ok := ev.(*TicketEscalatedEvent); ok {
			to = append(to, e.TargetPanel)
		}
	})
	last := func(id string) (*Ticket, string) {
		got, err := s.Store().GetTicket(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return got, got.Messages[len(got.Messages)-1].Content
	}
	for _, tk := range []*Ticket{{ID: "a", TenantID: "shop", UserKey: "u"}, {ID: "b", TenantID: "other", UserKey: "u"}} {
		if err := s.Store().CreateTicket(ctx, tk); err != nil {
			t.Fatal(err)
		}
	}
	if ok, err := s.PassOn(ctx, "a", "ops", "early"); ok || err != nil {
		t.Fatalf("a ticket the assistant has was passed on: %v %v", ok, err)
	}
	for _, id := range []string{"a", "b"} {
		if err := s.EscalateToLive(ctx, id, "asked"); err != nil {
			t.Fatal(err)
		}
	}
	if tk, text := last("a"); tk.TargetPanel != "partner:1" || text != "Kandy Computers will answer here." {
		t.Fatalf("%s: %s", tk.TargetPanel, text)
	}
	if tk, text := last("b"); tk.TargetPanel != "ops" || text != noticeEscalated("en") {
		t.Fatalf("%s: %s", tk.TargetPanel, text)
	}
	if ok, err := s.PassOn(ctx, "a", "ops", "can't solve it"); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if tk, text := last("a"); tk.TargetPanel != "ops" || tk.Status != StatusEscalated || text != noticeEscalated("en") {
		t.Fatalf("%s %s: %s", tk.TargetPanel, tk.Status, text)
	}
	if ok, _ := s.PassOn(ctx, "a", "ops", "again"); ok {
		t.Error("passed on twice")
	}
	if len(to) != 3 || to[2] != "ops" {
		t.Errorf("events: %v", to)
	}
	if err := s.ResolveTicket(ctx, "a", ""); err != nil {
		t.Fatal(err)
	}
	if ok, _ := s.PassOn(ctx, "a", "partner:1", "closed"); ok {
		t.Error("a resolved ticket was passed on")
	}
}
