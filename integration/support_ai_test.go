package integration

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/golaravel/golaravel/pkg/ai"
	"github.com/golaravel/golaravel/pkg/support"
)

// TestSupportSQLStore runs the support chat's SQL store on every SQL backend.
func TestSupportSQLStore(t *testing.T) {
	for _, b := range sqlBackends(t) {
		t.Run(b.name, func(t *testing.T) {
			ctx := context.Background()
			prefix := "its" + suffix() + "_"
			t.Cleanup(func() {
				for _, tb := range []string{"support_intakes", "support_recordings", "support_messages", "support_tickets"} {
					_, _ = b.db.Exec("DROP TABLE IF EXISTS " + prefix + tb)
				}
			})
			st, err := support.NewSQLStore(b.db, b.dialect, prefix)
			if err != nil {
				t.Fatal(err)
			}
			for i := 0; i < 2; i++ {
				if err := st.Migrate(ctx); err != nil {
					t.Fatalf("migrate %d: %v", i+1, err)
				}
			}

			// A ticket with non-ASCII text in every text column.
			const sinhala = "ඇණවුම් සුරැකීම ක්‍රියා නොකරයි, කරුණාකර උදව් කරන්න"
			mk := func(id, tenant, panel, subject string) *support.Ticket {
				return &support.Ticket{
					ID: id, TenantID: tenant, PanelID: panel, UserKey: "u1", UserName: "අමල්",
					Subject: subject, Category: support.CategorySupport, Mode: support.ModeAI,
					Status: support.StatusOpen, Priority: "normal", Language: "si",
				}
			}
			for _, tk := range []*support.Ticket{
				mk("T1", "t1", "client", sinhala),
				mk("T2", "t2", "admin", "50% off does not apply"),
				mk("T3", "", "", "5x off"),
			} {
				if err := st.CreateTicket(ctx, tk); err != nil {
					t.Fatalf("create %s: %v", tk.ID, err)
				}
			}
			got, err := st.GetTicket(ctx, "T1")
			if err != nil {
				t.Fatal(err)
			}
			if got.Subject != sinhala || got.UserName != "අමල්" || !utf8.ValidString(got.Subject) {
				t.Fatalf("non-ASCII text did not round-trip: %q %q", got.Subject, got.UserName)
			}
			if _, err := st.GetTicket(ctx, "nope"); !errors.Is(err, support.ErrTicketNotFound) {
				t.Fatalf("missing ticket: want ErrTicketNotFound, got %v", err)
			}

			// Filters are exact; search escapes LIKE wildcards.
			list := func(f support.TicketFilter) string {
				ts, err := st.ListTickets(ctx, f)
				if err != nil {
					t.Fatalf("list %+v: %v", f, err)
				}
				ids := make([]string, 0, len(ts))
				for _, x := range ts {
					ids = append(ids, x.ID)
				}
				return strings.Join(ids, ",")
			}
			if g := list(support.TicketFilter{TenantID: "t1"}); g != "T1" {
				t.Errorf("tenant filter: got %q", g)
			}
			if g := list(support.TicketFilter{PanelID: "admin"}); g != "T2" {
				t.Errorf("panel filter: got %q", g)
			}
			if g := list(support.TicketFilter{Search: "50%"}); g != "T2" {
				t.Errorf("search with %%: got %q", g)
			}
			if g := list(support.TicketFilter{Search: "5_ off"}); g != "" {
				t.Errorf("search with _: got %q, want none", g)
			}
			if n := len(strings.Split(list(support.TicketFilter{}), ",")); n != 3 {
				t.Errorf("no filter: got %d tickets, want 3", n)
			}

			// Messages keep their order, also when written concurrently.
			var wg sync.WaitGroup
			errs := make(chan error, 20)
			for i := 0; i < 20; i++ {
				wg.Add(1)
				go func(i int) {
					defer wg.Done()
					errs <- st.AddMessage(ctx, "T1", &support.SupportMessage{
						ID: support.GenerateMessageID(), SenderType: "user",
						Content: fmt.Sprintf("පණිවිඩය %d", i),
					})
				}(i)
			}
			wg.Wait()
			close(errs)
			for err := range errs {
				if err != nil {
					t.Fatalf("concurrent AddMessage: %v", err)
				}
			}
			got, err = st.GetTicket(ctx, "T1")
			if err != nil {
				t.Fatal(err)
			}
			if len(got.Messages) != 20 {
				t.Fatalf("messages: got %d, want 20", len(got.Messages))
			}
			if err := st.AddMessage(ctx, "nope", &support.SupportMessage{ID: "M-x", Content: "x"}); !errors.Is(err, support.ErrTicketNotFound) {
				t.Fatalf("AddMessage on a missing ticket: want ErrTicketNotFound, got %v", err)
			}

			// Recording with binary audio.
			audio := []byte{0x00, 0xff, 0x1a, 0x45, 0xdf, 0xa3, 0x00, 0x80}
			rec := &support.VoiceRecording{
				ID: "REC-1", MimeType: "audio/webm", DurationSeconds: 3.5, Language: "si",
				AudioData: audio, OriginalText: sinhala, TranslatedEnglish: "Saving orders does not work",
			}
			if err := st.AddRecording(ctx, "T1", rec); err != nil {
				t.Fatalf("AddRecording: %v", err)
			}
			tid, back, err := st.GetRecording(ctx, "REC-1")
			if err != nil {
				t.Fatalf("GetRecording: %v", err)
			}
			if tid != "T1" || string(back.AudioData) != string(audio) || back.OriginalText != sinhala || back.DurationSeconds != 3.5 {
				t.Fatalf("recording did not round-trip: ticket %q, %d bytes, %q", tid, len(back.AudioData), back.OriginalText)
			}

			// Intakes come back oldest first, with their reason and recording,
			// and Since keeps only the ones created at or after it.
			base := time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC)
			for i, kind := range []string{support.IntakeBug, support.IntakeFeature} {
				in := &support.Intake{
					ID: fmt.Sprintf("IN-%d", i), TicketID: "T1", TenantID: "t1", Kind: kind,
					Summary: "summary", Details: "details", Level: "normal", Original: sinhala, Status: "new",
					CreatedAt: base.Add(time.Duration(i) * time.Hour),
				}
				if i == 1 {
					in.Status, in.Reason, in.RecordingID = support.IntakeStatusRefused, "Changes to billing are refused.", "REC-1"
				}
				if err := st.AddIntake(ctx, in); err != nil {
					t.Fatalf("AddIntake: %v", err)
				}
			}
			ins, err := st.ListIntakes(ctx, support.IntakeFilter{TicketID: "T1"})
			if err != nil {
				t.Fatal(err)
			}
			if len(ins) != 2 || ins[0].ID != "IN-0" || ins[1].ID != "IN-1" || ins[0].Original != sinhala {
				t.Fatalf("intakes: %+v", ins)
			}
			if ins[0].Reason != "" || ins[0].RecordingID != "" || ins[1].Status != support.IntakeStatusRefused ||
				ins[1].Reason != "Changes to billing are refused." || ins[1].RecordingID != "REC-1" {
				t.Fatalf("intake reason or recording did not round-trip: %+v %+v", ins[0], ins[1])
			}
			since, err := st.ListIntakes(ctx, support.IntakeFilter{TicketID: "T1", Since: base.Add(30 * time.Minute)})
			if err != nil {
				t.Fatal(err)
			}
			if len(since) != 1 || since[0].ID != "IN-1" {
				t.Fatalf("Since: %+v", since)
			}
			atSince, err := st.ListIntakes(ctx, support.IntakeFilter{TicketID: "T1", Since: base.Add(time.Hour)})
			if err != nil {
				t.Fatal(err)
			}
			if len(atSince) != 1 || atSince[0].ID != "IN-1" {
				t.Fatalf("Since at the exact creation time must include it: %+v", atSince)
			}

			// A whole AI turn through the service on this store.
			fake := ai.NewFake(
				&ai.Response{ToolCalls: []ai.ToolCall{{ID: "c1", Name: "report_bug", Args: map[string]any{
					"summary": "Saving orders does nothing", "steps": "Open orders, press save", "severity": "high",
				}}}},
				&ai.Response{Text: "Thanks, I recorded that bug."},
			)
			svc := support.NewService(st)
			svc.SetProvider(fake)
			_, reply, err := svc.SendUserMessage(ctx, "T2", "u1", "Amal", "Saving orders does nothing")
			if err != nil {
				t.Fatalf("turn: %v", err)
			}
			if reply == nil || reply.Content != "Thanks, I recorded that bug." {
				t.Fatalf("turn reply: %+v", reply)
			}
			ins, err = st.ListIntakes(ctx, support.IntakeFilter{TicketID: "T2"})
			if err != nil {
				t.Fatal(err)
			}
			if len(ins) != 1 || ins[0].Kind != support.IntakeBug {
				t.Fatalf("turn intake: %+v", ins)
			}
		})
	}
}

// TestAISQLBudget runs the AI token budget on every SQL backend.
func TestAISQLBudget(t *testing.T) {
	for _, b := range sqlBackends(t) {
		t.Run(b.name, func(t *testing.T) {
			ctx := context.Background()
			prefix := "itb" + suffix() + "_"
			t.Cleanup(func() { _, _ = b.db.Exec("DROP TABLE IF EXISTS " + prefix + "ai_usage") })
			bud, err := ai.NewSQLBudget(b.db, b.dialect, ai.FixedLimit(100), prefix)
			if err != nil {
				t.Fatal(err)
			}
			for i := 0; i < 2; i++ {
				if err := bud.Migrate(ctx); err != nil {
					t.Fatalf("migrate %d: %v", i+1, err)
				}
			}
			if err := bud.Allow(ctx, "tenant-a"); err != nil {
				t.Fatalf("fresh key: %v", err)
			}
			for i := 0; i < 2; i++ {
				if err := bud.Spend(ctx, "tenant-a", ai.Usage{InputTokens: 40, OutputTokens: 20}); err != nil {
					t.Fatalf("spend: %v", err)
				}
			}
			used, err := bud.Used(ctx, "tenant-a")
			if err != nil || used != 120 {
				t.Fatalf("used: %d, %v; want 120", used, err)
			}
			if err := bud.Allow(ctx, "tenant-a"); !errors.Is(err, ai.ErrOverBudget) {
				t.Fatalf("over the limit: want ErrOverBudget, got %v", err)
			}
			if err := bud.Allow(ctx, "tenant-b"); err != nil {
				t.Fatalf("another key shares the count: %v", err)
			}
		})
	}
}
