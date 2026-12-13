package support

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"

	"github.com/golaravel/golaravel/pkg/ai"
	"github.com/golaravel/golaravel/pkg/database"
)

func newSQLiteStore(t *testing.T) (*SQLStore, *sql.DB) {
	t.Helper()
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "support.db")+"?_busy_timeout=5000")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	st, err := NewSQLStore(db, database.SQLite, "x_")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	return st, db
}

// fullStore is what the contract needs: the Store plus the optional interfaces.
type fullStore interface {
	Store
	IntakeStore
	RecordingStore
}

func TestMemoryStore(t *testing.T) { storeContract(t, NewMemorySupportStore()) }

func TestSQLStore(t *testing.T) {
	st, _ := newSQLiteStore(t)
	storeContract(t, st)
}

func ids(ts []*Ticket) map[string]bool {
	m := map[string]bool{}
	for _, t := range ts {
		m[t.ID] = true
	}
	return m
}

// storeContract is the behaviour every store must have.
func storeContract(t *testing.T, s fullStore) {
	ctx := context.Background()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	list := func(f TicketFilter) map[string]bool {
		t.Helper()
		got, err := s.ListTickets(ctx, f)
		must(err)
		return ids(got)
	}
	want := func(label string, got map[string]bool, ids ...string) {
		t.Helper()
		if len(got) != len(ids) {
			t.Fatalf("%s: got %v, want %v", label, got, ids)
		}
		for _, id := range ids {
			if !got[id] {
				t.Fatalf("%s: got %v, want %v", label, got, ids)
			}
		}
	}

	// A ticket round-trips every scalar field.
	esc := time.Unix(1_700_000_100, 0)
	res := time.Unix(1_700_000_200, 0)
	in := &Ticket{
		ID: "T1", TenantID: "acme", PanelID: "client", ParentTicketID: "P0", UserKey: "u1", UserName: "Ann",
		UserEmail: "ann@example.com", Subject: "Orders fail", Category: CategoryBug, Mode: ModeAI, Status: StatusOpen,
		Priority: PriorityHigh, Department: "Customer Support", Language: "si", Feasibility: FeasibilitySimple,
		ComplexityNotes: "one form", EscalatedAt: &esc, EscalatedReason: "billing", EscalatedBy: "ai",
		TargetPanel: "owner", CreatedAt: time.Unix(1_700_000_000, 0), ResolvedAt: &res,
	}
	must(s.CreateTicket(ctx, in))
	got, err := s.GetTicket(ctx, "T1")
	must(err)
	if got.TenantID != "acme" || got.PanelID != "client" || got.ParentTicketID != "P0" || got.UserKey != "u1" ||
		got.UserName != "Ann" || got.UserEmail != "ann@example.com" || got.Subject != "Orders fail" ||
		got.Category != CategoryBug || got.Mode != ModeAI || got.Status != StatusOpen || got.Priority != PriorityHigh ||
		got.Department != "Customer Support" || got.Language != "si" || got.Feasibility != FeasibilitySimple ||
		got.ComplexityNotes != "one form" || got.EscalatedReason != "billing" || got.EscalatedBy != "ai" ||
		got.TargetPanel != "owner" {
		t.Fatalf("ticket did not round-trip: %+v", got)
	}
	if got.EscalatedAt == nil || got.EscalatedAt.Unix() != esc.Unix() || got.ResolvedAt == nil || got.ResolvedAt.Unix() != res.Unix() ||
		got.CreatedAt.Unix() != 1_700_000_000 || got.UpdatedAt.IsZero() || got.Voice != nil {
		t.Fatalf("ticket times: %+v", got)
	}
	if _, err := s.GetTicket(ctx, "nope"); !errors.Is(err, ErrTicketNotFound) {
		t.Fatalf("GetTicket(nope) = %v", err)
	}
	if err := s.AddMessage(ctx, "nope", &SupportMessage{Content: "x"}); !errors.Is(err, ErrTicketNotFound) {
		t.Fatalf("AddMessage on a missing ticket = %v", err)
	}

	// Messages keep insertion order, even within one second, and keep their fields.
	for _, m := range []*SupportMessage{
		{SenderType: "user", SenderName: "Ann", SenderRole: "customer", Content: "one", OriginalLanguage: "si", TranslatedEnglish: "uno", RecordingID: "REC-1"},
		{SenderType: "ai", Content: "two"},
		{SenderType: "user", Content: "three", AudioURL: "/a.webm"},
	} {
		must(s.AddMessage(ctx, "T1", m))
		if m.ID == "" || m.CreatedAt.IsZero() || m.TicketID != "T1" {
			t.Fatalf("AddMessage did not fill the message: %+v", m)
		}
	}
	got, err = s.GetTicket(ctx, "T1")
	must(err)
	if len(got.Messages) != 3 || got.Messages[0].Content != "one" || got.Messages[1].Content != "two" || got.Messages[2].Content != "three" {
		t.Fatalf("messages: %+v", got.Messages)
	}
	if m := got.Messages[0]; m.RecordingID != "REC-1" || m.SenderName != "Ann" || m.SenderRole != "customer" ||
		m.OriginalLanguage != "si" || m.TranslatedEnglish != "uno" || m.TicketID != "T1" || m.CreatedAt.IsZero() {
		t.Fatalf("message fields: %+v", m)
	}
	if got.Messages[2].AudioURL != "/a.webm" {
		t.Fatalf("audio url: %+v", got.Messages[2])
	}

	// Status, mode and escalation change what their names say.
	must(s.CreateTicket(ctx, &Ticket{ID: "T2", UserKey: "u2", Subject: "50% off", UserName: "Bob", Mode: ModeAI, Status: StatusOpen, Category: CategorySupport}))
	must(s.CreateTicket(ctx, &Ticket{ID: "T3", UserKey: "u2", TenantID: "other", Subject: "500 off", Mode: ModeAI, Status: StatusOpen, Category: CategorySupport}))
	before, err := s.GetTicket(ctx, "T2")
	must(err)
	b := *before
	must(s.UpdateTicketStatus(ctx, "T2", StatusPending))
	after, _ := s.GetTicket(ctx, "T2")
	if after.Status != StatusPending || after.Mode != b.Mode || after.TargetPanel != "" || after.ResolvedAt != nil || after.Subject != b.Subject {
		t.Fatalf("UpdateTicketStatus: %+v", after)
	}
	must(s.UpdateTicketStatus(ctx, "T2", StatusResolved))
	if after, _ = s.GetTicket(ctx, "T2"); after.Status != StatusResolved || after.ResolvedAt == nil {
		t.Fatalf("resolve did not stamp ResolvedAt: %+v", after)
	}
	must(s.UpdateTicketMode(ctx, "T2", ModeLive))
	if after, _ = s.GetTicket(ctx, "T2"); after.Mode != ModeLive || after.Status != StatusResolved {
		t.Fatalf("UpdateTicketMode: %+v", after)
	}
	must(s.CreateTicket(ctx, &Ticket{ID: "T4", UserKey: "u3", Mode: ModeAI, Status: StatusOpen}))
	must(s.EscalateTicket(ctx, "T4", "owner", "refund"))
	after, _ = s.GetTicket(ctx, "T4")
	if after.Status != StatusEscalated || after.Mode != ModeLive || after.TargetPanel != "owner" ||
		after.EscalatedReason != "refund" || after.EscalatedAt == nil || after.UserKey != "u3" {
		t.Fatalf("EscalateTicket: %+v", after)
	}
	for name, err := range map[string]error{
		"status":   s.UpdateTicketStatus(ctx, "nope", StatusOpen),
		"mode":     s.UpdateTicketMode(ctx, "nope", ModeAI),
		"escalate": s.EscalateTicket(ctx, "nope", "owner", "x"),
		"update":   s.UpdateTicket(ctx, &Ticket{ID: "nope"}),
	} {
		if !errors.Is(err, ErrTicketNotFound) {
			t.Fatalf("%s on a missing ticket = %v", name, err)
		}
	}

	// UpdateTicket writes the ticket's own fields and leaves its messages.
	up, _ := s.GetTicket(ctx, "T1")
	up.Subject, up.Status, up.Language = "Orders still fail", StatusPending, "ta"
	cp := *up
	cp.Messages = nil
	must(s.UpdateTicket(ctx, &cp))
	if got, _ = s.GetTicket(ctx, "T1"); got.Subject != "Orders still fail" || got.Status != StatusPending || got.Language != "ta" ||
		len(got.Messages) != 3 || got.CreatedAt.Unix() != 1_700_000_000 {
		t.Fatalf("UpdateTicket: %+v", got)
	}

	// Listing filters.
	want("by user", list(TicketFilter{UserKey: "u2"}), "T2", "T3")
	want("by status", list(TicketFilter{Status: StatusEscalated}), "T4")
	want("by tenant", list(TicketFilter{TenantID: "other"}), "T3")
	want("by category", list(TicketFilter{Category: CategoryBug}), "T1")
	want("by mode", list(TicketFilter{Mode: ModeLive}), "T2", "T4")
	want("by department", list(TicketFilter{Department: "Customer Support"}), "T1")
	want("by target", list(TicketFilter{TargetPanel: "owner"}), "T1", "T4")
	want("by target, empty included", list(TicketFilter{TargetPanel: "owner", IncludeEmptyTarget: true}), "T1", "T2", "T3", "T4")
	want("by panel", list(TicketFilter{PanelID: "client"}), "T1")
	want("by panel, other", list(TicketFilter{PanelID: "admin"}))
	want("search 50%", list(TicketFilter{Search: "50%"}), "T2")
	must(s.CreateTicket(ctx, &Ticket{ID: "T6", Subject: "5x off", Mode: ModeAI, Status: StatusOpen}))
	must(s.CreateTicket(ctx, &Ticket{ID: "T7", Subject: "5_ off!", Mode: ModeAI, Status: StatusOpen}))
	want("search _ is literal", list(TicketFilter{Search: "5_ off"}), "T7")
	want("search ! is literal", list(TicketFilter{Search: "off!"}), "T7")
	want("search !_ ", list(TicketFilter{Search: "_ off!"}), "T7")
	want("search subject", list(TicketFilter{Search: "500 OFF"}), "T3")
	want("search user name", list(TicketFilter{Search: "ann"}), "T1")
	want("all", list(TicketFilter{}), "T1", "T2", "T3", "T4", "T6", "T7")
	if all, _ := s.ListTickets(ctx, TicketFilter{}); len(all) > 1 {
		for i := 1; i < len(all); i++ {
			if all[i].UpdatedAt.After(all[i-1].UpdatedAt) {
				t.Fatalf("ListTickets not newest first: %v then %v", all[i-1].UpdatedAt, all[i].UpdatedAt)
			}
		}
	}

	// Tenant and panel filters are strict: a ticket with none matches neither.
	for _, x := range []*Ticket{
		{ID: "S1", TenantID: "t1", PanelID: "p1"}, {ID: "S2", TenantID: "t2", PanelID: "p2"}, {ID: "S3"},
	} {
		x.Mode, x.Status = ModeAI, StatusOpen
		must(s.CreateTicket(ctx, x))
	}
	scoped := func(f TicketFilter) map[string]bool {
		got := list(f)
		for id := range got {
			if id[0] != 'S' {
				delete(got, id)
			}
		}
		return got
	}
	want("strict tenant", scoped(TicketFilter{TenantID: "t1"}), "S1")
	want("strict panel", scoped(TicketFilter{PanelID: "p2"}), "S2")
	want("no filter", scoped(TicketFilter{}), "S1", "S2", "S3")

	// Intakes, oldest first, filtered.
	for _, i := range []*Intake{
		{TicketID: "T1", TenantID: "acme", Kind: IntakeBug, Summary: "first", Details: "d1", Level: "high", Original: "o", AppName: "shop", AppVersion: "1.2.0"},
		{TicketID: "T1", TenantID: "acme", Kind: IntakeFeature, Summary: "second"},
		{TicketID: "T2", Kind: IntakeBug, Summary: "third"},
	} {
		must(s.AddIntake(ctx, i))
		if i.ID == "" || i.Status != IntakeStatusNew || i.CreatedAt.IsZero() {
			t.Fatalf("AddIntake did not fill: %+v", i)
		}
	}
	gi, err := s.ListIntakes(ctx, IntakeFilter{TicketID: "T1"})
	must(err)
	if len(gi) != 2 || gi[0].Summary != "first" || gi[1].Summary != "second" {
		t.Fatalf("intakes: %+v", gi)
	}
	if f := gi[0]; f.Kind != IntakeBug || f.Details != "d1" || f.Level != "high" || f.Original != "o" ||
		f.AppName != "shop" || f.AppVersion != "1.2.0" || f.TenantID != "acme" || f.TicketID != "T1" {
		t.Fatalf("intake fields: %+v", f)
	}
	if gi, _ = s.ListIntakes(ctx, IntakeFilter{Kind: IntakeBug}); len(gi) != 2 {
		t.Fatalf("by kind: %d", len(gi))
	}
	if gi, _ = s.ListIntakes(ctx, IntakeFilter{TenantID: "acme", Status: IntakeStatusNew}); len(gi) != 2 {
		t.Fatalf("by tenant and status: %d", len(gi))
	}
	if gi, _ = s.ListIntakes(ctx, IntakeFilter{Status: "done"}); len(gi) != 0 {
		t.Fatalf("by status: %d", len(gi))
	}

	// Recordings, inline and on disk.
	inline := &VoiceRecording{ID: "REC-1", MimeType: "audio/webm", DurationSeconds: 3.5, Language: "si", AudioData: []byte("abc"),
		OriginalText: "හෙලෝ", TranslatedEnglish: "hello", CreatedAt: time.Unix(1_700_000_300, 0)}
	must(s.AddRecording(ctx, "T1", inline))
	onDisk := &VoiceRecording{ID: "REC-2", MimeType: "audio/ogg", Path: "support/REC-2.ogg", URL: "/rec/REC-2"}
	must(s.AddRecording(ctx, "T2", onDisk))
	owner, rec, err := s.GetRecording(ctx, "REC-1")
	must(err)
	if owner != "T1" || rec.ID != "REC-1" || rec.MimeType != "audio/webm" || rec.DurationSeconds != 3.5 || rec.Language != "si" ||
		string(rec.AudioData) != "abc" || rec.OriginalText != "හෙලෝ" || rec.TranslatedEnglish != "hello" || rec.CreatedAt.Unix() != 1_700_000_300 {
		t.Fatalf("inline recording: %q %+v", owner, rec)
	}
	owner, rec, err = s.GetRecording(ctx, "REC-2")
	must(err)
	if owner != "T2" || rec.Path != "support/REC-2.ogg" || rec.URL != "/rec/REC-2" || len(rec.AudioData) != 0 {
		t.Fatalf("disk recording: %q %+v", owner, rec)
	}
	if _, _, err := s.GetRecording(ctx, "REC-nope"); err == nil {
		t.Fatal("GetRecording(nope) succeeded")
	}

	// A ticket's Voice is stored with it and comes back from GetTicket.
	v := &Ticket{ID: "T5", UserKey: "u5", Mode: ModeAI, Status: StatusOpen, Voice: &VoiceRecording{ID: "REC-5", Language: "ta", AudioData: []byte("xyz")}}
	must(s.CreateTicket(ctx, v))
	if got, _ = s.GetTicket(ctx, "T5"); got.Voice == nil || got.Voice.ID != "REC-5" || string(got.Voice.AudioData) != "xyz" || got.Voice.Language != "ta" {
		t.Fatalf("created voice: %+v", got.Voice)
	}
	up, _ = s.GetTicket(ctx, "T1")
	up.Voice = &VoiceRecording{ID: "REC-6", Language: "en", AudioData: []byte("new")}
	must(s.UpdateTicket(ctx, up))
	if got, _ = s.GetTicket(ctx, "T1"); got.Voice == nil || got.Voice.ID != "REC-6" || string(got.Voice.AudioData) != "new" {
		t.Fatalf("updated voice: %+v", got.Voice)
	}
	// Saving the ticket again, as the service does, keeps its recording.
	must(s.UpdateTicket(ctx, got))
	if got, _ = s.GetTicket(ctx, "T1"); got.Voice == nil || got.Voice.ID != "REC-6" {
		t.Fatalf("voice lost on update: %+v", got.Voice)
	}
}

func TestSQLStore_Migrate(t *testing.T) {
	st, db := newSQLiteStore(t)
	if err := st.Migrate(context.Background()); err != nil {
		t.Fatalf("second Migrate: %v", err)
	}
	for _, bad := range []string{"bad-prefix;", "a b_"} {
		if _, err := NewSQLStore(db, database.SQLite, bad); err == nil {
			t.Fatalf("prefix %q accepted", bad)
		}
	}
}

func TestSQLStore_Injection(t *testing.T) {
	ctx := context.Background()
	st, db := newSQLiteStore(t)
	subject := `'); DROP TABLE x_support_tickets;--`
	if err := st.CreateTicket(ctx, &Ticket{ID: "T1", Subject: subject, UserKey: "u'; --", Mode: ModeAI, Status: StatusOpen}); err != nil {
		t.Fatal(err)
	}
	if err := st.AddMessage(ctx, "T1", &SupportMessage{Content: subject}); err != nil {
		t.Fatal(err)
	}
	got, err := st.GetTicket(ctx, "T1")
	if err != nil || got.Subject != subject || got.UserKey != "u'; --" || got.Messages[0].Content != subject {
		t.Fatalf("round trip: %v %+v", err, got)
	}
	found, err := st.ListTickets(ctx, TicketFilter{Search: "drop table", UserKey: "u'; --"})
	if err != nil || len(found) != 1 {
		t.Fatalf("search: %v %d", err, len(found))
	}
	var n int
	if err := db.QueryRow("SELECT COUNT(*) FROM x_support_tickets").Scan(&n); err != nil || n != 1 {
		t.Fatalf("tickets table: %v %d", err, n)
	}
}

// Tickets are listed newest update first, and ListTickets leaves messages out.
func TestSQLStore_ListOrderAndNoMessages(t *testing.T) {
	ctx := context.Background()
	st, db := newSQLiteStore(t)
	for _, id := range []string{"A", "B", "C"} {
		if err := st.CreateTicket(ctx, &Ticket{ID: id, Mode: ModeAI, Status: StatusOpen}); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.AddMessage(ctx, "A", &SupportMessage{Content: "hi"}); err != nil {
		t.Fatal(err)
	}
	for id, at := range map[string]int64{"A": 100, "B": 300, "C": 200} {
		if _, err := db.Exec("UPDATE x_support_tickets SET updated_at = ? WHERE id = ?", at, id); err != nil {
			t.Fatal(err)
		}
	}
	list, err := st.ListTickets(ctx, TicketFilter{})
	if err != nil || len(list) != 3 || list[0].ID != "B" || list[1].ID != "C" || list[2].ID != "A" {
		t.Fatalf("order: %v %v", err, ids(list))
	}
	if len(list[2].Messages) != 0 {
		t.Fatalf("ListTickets loaded messages: %+v", list[2].Messages)
	}
}

// Messages added at once to one ticket are all kept, in a stable order.
func TestSQLStore_ConcurrentMessages(t *testing.T) {
	ctx := context.Background()
	st, _ := newSQLiteStore(t)
	if err := st.CreateTicket(ctx, &Ticket{ID: "T1", Mode: ModeAI, Status: StatusOpen}); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := st.AddMessage(ctx, "T1", &SupportMessage{SenderType: "user", Content: "m"}); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	got, err := st.GetTicket(ctx, "T1")
	if err != nil || len(got.Messages) != 20 {
		t.Fatalf("messages: %v %d", err, len(got.Messages))
	}
	for i := 1; i < len(got.Messages); i++ {
		if got.Messages[i].CreatedAt.Before(got.Messages[i-1].CreatedAt) {
			t.Fatal("messages out of order")
		}
	}
}

// With several connections, concurrent writers on one ticket lose nothing.
func TestSQLStore_ConcurrentMessagesManyConnections(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "many.db")+"?_busy_timeout=5000")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	st, err := NewSQLStore(db, database.SQLite, "x_")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if err := st.CreateTicket(ctx, &Ticket{ID: "T1", Mode: ModeAI, Status: StatusOpen}); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := st.AddMessage(ctx, "T1", &SupportMessage{SenderType: "user", Content: "m"}); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if got, err := st.GetTicket(ctx, "T1"); err != nil || len(got.Messages) != 20 {
		t.Fatalf("messages: %v %v", err, got)
	}
}

// The whole AI turn runs on the SQL store.
func TestSQLStore_Turn(t *testing.T) {
	ctx := context.Background()
	st, _ := newSQLiteStore(t)
	svc := NewService(st, NewKnowledgeBase())
	svc.SetProvider(ai.NewFake(
		call("report_bug", map[string]any{"summary": "Save fails", "steps": "Open order, press save", "severity": "high"}),
		text("Logged."),
		text("Anything else?")))
	svc.SetApp("shop", "1.2.0")

	_, reply, err := svc.SendUserMessage(ctx, "T1", "u1", "Ann", "Saving an order does nothing", "en")
	if err != nil || reply == nil || reply.Content != "Logged." {
		t.Fatalf("turn: %v %+v", err, reply)
	}
	if _, reply, err = svc.SendUserMessage(ctx, "T1", "u1", "Ann", "thanks", "en"); err != nil || reply.Content != "Anything else?" {
		t.Fatalf("second turn: %v %+v", err, reply)
	}
	got, err := st.ListIntakes(ctx, IntakeFilter{TicketID: "T1"})
	if err != nil || len(got) != 1 || got[0].Kind != IntakeBug || got[0].Level != "high" || got[0].AppName != "shop" {
		t.Fatalf("intakes: %v %+v", err, got)
	}
	tk, err := st.GetTicket(ctx, "T1")
	if err != nil || tk.Category != CategoryBug || tk.Priority != PriorityHigh || len(tk.Messages) != 4 {
		t.Fatalf("ticket: %v %+v", err, tk)
	}
	if tk.Messages[0].SenderType != "user" || tk.Messages[1].Content != "Logged." || tk.Messages[3].Content != "Anything else?" {
		t.Fatalf("message order: %+v", tk.Messages)
	}
}

// intakeStores runs fn on the memory store and on a SQLite store.
func intakeStores(t *testing.T, fn func(t *testing.T, s IntakeStore)) {
	t.Run("memory", func(t *testing.T) { fn(t, NewMemorySupportStore()) })
	t.Run("sql", func(t *testing.T) {
		st, _ := newSQLiteStore(t)
		fn(t, st)
	})
}

func TestListIntakesSince(t *testing.T) {
	intakeStores(t, func(t *testing.T, s IntakeStore) {
		ctx := context.Background()
		base := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
		for i, name := range []string{"a", "b", "c"} {
			if err := s.AddIntake(ctx, &Intake{TicketID: "T1", Kind: IntakeBug, Summary: name,
				CreatedAt: base.Add(time.Duration(i) * time.Hour)}); err != nil {
				t.Fatal(err)
			}
		}
		got, err := s.ListIntakes(ctx, IntakeFilter{Since: base.Add(time.Hour)})
		if err != nil || len(got) != 2 || got[0].Summary != "b" || got[1].Summary != "c" {
			t.Fatalf("since: %v %+v", err, got)
		}
		if got, _ = s.ListIntakes(ctx, IntakeFilter{}); len(got) != 3 {
			t.Fatalf("no bound: %d", len(got))
		}
	})
}

func TestIntakeRoundTripsReasonAndRecording(t *testing.T) {
	intakeStores(t, func(t *testing.T, s IntakeStore) {
		ctx := context.Background()
		in := &Intake{TicketID: "T1", Kind: IntakeFeature, Summary: "s", Reason: "core change", RecordingID: "REC-1"}
		if err := s.AddIntake(ctx, in); err != nil {
			t.Fatal(err)
		}
		got, err := s.ListIntakes(ctx, IntakeFilter{TicketID: "T1"})
		if err != nil || len(got) != 1 || got[0].Reason != "core change" || got[0].RecordingID != "REC-1" {
			t.Fatalf("round trip: %v %+v", err, got)
		}
	})
}

// v1390Intakes is the support_intakes table as v1.39.0 created it.
const v1390Intakes = `CREATE TABLE x_support_intakes (
	id VARCHAR(191) PRIMARY KEY, ticket_id VARCHAR(191) NOT NULL DEFAULT '', tenant_id VARCHAR(191) NOT NULL DEFAULT '',
	kind VARCHAR(191) NOT NULL DEFAULT '', summary TEXT NOT NULL, details TEXT NOT NULL, level VARCHAR(191) NOT NULL DEFAULT '',
	original TEXT NOT NULL, app_name VARCHAR(191) NOT NULL DEFAULT '', app_version VARCHAR(191) NOT NULL DEFAULT '',
	status VARCHAR(191) NOT NULL DEFAULT '', created_at BIGINT NOT NULL)`

func TestMigrateUpgradesV1390Intakes(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "old.db")+"?_busy_timeout=5000")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	if _, err := db.Exec(v1390Intakes); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO x_support_intakes (id, ticket_id, kind, summary, details, original, status, created_at)
		VALUES ('INT-old', 'T1', 'bug', 'old', 'd', 'o', 'new', 1000)`); err != nil {
		t.Fatal(err)
	}
	st, err := NewSQLStore(db, database.SQLite, "x_")
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := st.Migrate(ctx); err != nil {
			t.Fatalf("Migrate: %v", err)
		}
	}
	got, err := st.ListIntakes(ctx, IntakeFilter{})
	if err != nil || len(got) != 1 || got[0].ID != "INT-old" || got[0].Reason != "" || got[0].RecordingID != "" {
		t.Fatalf("old row: %v %+v", err, got)
	}
	if err := st.AddIntake(ctx, &Intake{TicketID: "T1", Kind: IntakeBug, Summary: "new", Reason: "r", RecordingID: "REC-2"}); err != nil {
		t.Fatal(err)
	}
	if got, _ = st.ListIntakes(ctx, IntakeFilter{TicketID: "T1"}); len(got) != 2 || got[1].Reason != "r" || got[1].RecordingID != "REC-2" {
		t.Fatalf("new row: %+v", got)
	}
}
