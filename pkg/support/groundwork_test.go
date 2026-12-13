package support

import (
	"context"
	"testing"
)

func newTestTicket(t *testing.T, store *MemorySupportStore, id, panel, target string) {
	t.Helper()
	err := store.CreateTicket(context.Background(), &Ticket{ID: id, PanelID: panel, TargetPanel: target, Mode: ModeAI, Status: StatusOpen})
	if err != nil {
		t.Fatal(err)
	}
}

func TestEscalateToLiveSetsTargetPanel(t *testing.T) {
	ctx := context.Background()
	store := NewMemorySupportStore()
	svc := NewService(store)
	var events []*TicketEscalatedEvent
	svc.OnEvent(func(e any) {
		if ev, ok := e.(*TicketEscalatedEvent); ok {
			events = append(events, ev)
		}
	})

	newTestTicket(t, store, "A", "client", "")
	if err := svc.EscalateToLive(ctx, "A", "r"); err != nil {
		t.Fatal(err)
	}
	a, _ := store.GetTicket(ctx, "A")
	if a.TargetPanel != "super_admin" || a.Mode != ModeLive || a.Status != StatusEscalated {
		t.Fatalf("A: %+v", a)
	}

	svc.SetParent(func(_ context.Context, _ *Ticket) string { return "owner" })
	newTestTicket(t, store, "B", "client", "")
	_ = svc.EscalateToLive(ctx, "B", "r")
	b, _ := store.GetTicket(ctx, "B")
	if b.TargetPanel != "owner" || events[len(events)-1].TargetPanel != "owner" {
		t.Fatalf("B: %q, event %q", b.TargetPanel, events[len(events)-1].TargetPanel)
	}

	newTestTicket(t, store, "C", "client", "x")
	_ = svc.EscalateToLive(ctx, "C", "r")
	if c, _ := store.GetTicket(ctx, "C"); c.TargetPanel != "x" {
		t.Fatalf("C: %q", c.TargetPanel)
	}

	svc.SetDefaultPanel("root")
	svc.SetParent(nil)
	newTestTicket(t, store, "D", "client", "")
	_ = svc.EscalateToLive(ctx, "D", "r")
	if d, _ := store.GetTicket(ctx, "D"); d.TargetPanel != "root" || svc.DefaultPanel() != "root" {
		t.Fatalf("D: %q", d.TargetPanel)
	}
}

func TestMemoryIntakesAndRecordings(t *testing.T) {
	ctx := context.Background()
	store := NewMemorySupportStore()
	for _, in := range []*Intake{
		{TicketID: "T1", Kind: IntakeBug, Summary: "first"},
		{TicketID: "T1", Kind: IntakeFeature, Summary: "second"},
		{TicketID: "T2", Kind: IntakeBug, Summary: "third"},
	} {
		if err := store.AddIntake(ctx, in); err != nil {
			t.Fatal(err)
		}
		if in.ID == "" || in.Status != IntakeStatusNew || in.CreatedAt.IsZero() {
			t.Fatalf("defaults not set: %+v", in)
		}
	}
	got, _ := store.ListIntakes(ctx, IntakeFilter{TicketID: "T1"})
	if len(got) != 2 || got[0].Summary != "first" || got[1].Summary != "second" {
		t.Fatalf("T1: %+v", got)
	}
	if got, _ = store.ListIntakes(ctx, IntakeFilter{Kind: IntakeBug}); len(got) != 2 {
		t.Fatalf("bugs: %d", len(got))
	}

	if err := store.AddRecording(ctx, "T1", &VoiceRecording{ID: "R1", Path: "voice/R1.webm"}); err != nil {
		t.Fatal(err)
	}
	tid, rec, err := store.GetRecording(ctx, "R1")
	if err != nil || tid != "T1" || rec.Path != "voice/R1.webm" {
		t.Fatalf("round trip: %q %+v %v", tid, rec, err)
	}
	if _, _, err := store.GetRecording(ctx, "missing"); err == nil {
		t.Fatal("expected error for missing recording")
	}
}

func TestListTicketsByTargetPanel(t *testing.T) {
	ctx := context.Background()
	store := NewMemorySupportStore()
	newTestTicket(t, store, "1", "", "super_admin")
	newTestTicket(t, store, "2", "", "owner")
	newTestTicket(t, store, "3", "", "")
	got, _ := store.ListTickets(ctx, TicketFilter{TargetPanel: "super_admin"})
	if len(got) != 1 {
		t.Fatalf("exact: %d", len(got))
	}
	got, _ = store.ListTickets(ctx, TicketFilter{TargetPanel: "super_admin", IncludeEmptyTarget: true})
	if len(got) != 2 {
		t.Fatalf("with empty: %d", len(got))
	}
}

func TestOnEventAndMessageAdded(t *testing.T) {
	ctx := context.Background()
	store := NewMemorySupportStore()
	svc := NewService(store)
	newTestTicket(t, store, "T", "", "")
	var viaListener, viaDispatcher *MessageAddedEvent
	svc.OnEvent(func(e any) {
		if ev, ok := e.(*MessageAddedEvent); ok {
			viaListener = ev
		}
	})
	svc.SetEventDispatcher(func(e any) {
		if ev, ok := e.(*MessageAddedEvent); ok {
			viaDispatcher = ev
		}
	})
	if _, err := svc.SendAgentMessage(ctx, "T", "a1", "Ann", "", "hello"); err != nil {
		t.Fatal(err)
	}
	for name, ev := range map[string]*MessageAddedEvent{"listener": viaListener, "dispatcher": viaDispatcher} {
		if ev == nil || ev.Message.Content != "hello" || ev.Message.ID == "" || ev.Ticket.ID != "T" {
			t.Fatalf("%s got %+v", name, ev)
		}
	}
}

func TestNoticesFallBackToEnglish(t *testing.T) {
	if noticeUnavailable("xx") != noticeUnavailable("en") || noticeVoiceUnavailable("xx") != noticeVoiceUnavailable("en") {
		t.Fatal("unknown language must fall back to English")
	}
	for lang := range SupportedLanguages {
		if noticeUnavailable(lang) == "" || noticeVoiceUnavailable(lang) == "" || noticeEscalated(lang) == "" {
			t.Fatalf("empty notice for %s", lang)
		}
	}
	if noticeUnavailable("de") == noticeUnavailable("en") {
		t.Fatal("German notice not translated")
	}
}
