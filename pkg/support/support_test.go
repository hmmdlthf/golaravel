package support

import (
	"context"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/golaravel/golaravel/pkg/ai"
)

func TestSupport_AIChatAndEscalation(t *testing.T) {
	ctx := context.Background()
	store := NewMemorySupportStore()
	service := NewService(store)
	fake := ai.NewFake(
		&ai.Response{Text: "Open Settings, then Users."},
		&ai.Response{ToolCalls: []ai.ToolCall{{ID: "c1", Name: "hand_to_human", Args: map[string]any{"reason": "user asked for a person"}}}},
		&ai.Response{Text: "A person will reply here soon."},
	)
	service.SetProvider(fake)

	var dispatchedEvent any
	service.SetEventDispatcher(func(event any) {
		if _, ok := event.(*TicketEscalatedEvent); ok {
			dispatchedEvent = event
		}
	})

	// 1. An answered question
	userMsg, aiReply, err := service.SendUserMessage(ctx, "TKT-100", "user_1", "Kasun Perera", "How do I add a user?", "en")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if userMsg == nil || aiReply == nil {
		t.Fatalf("expected both userMsg and aiReply")
	}
	if aiReply.SenderType != "ai" || aiReply.Content != "Open Settings, then Users." {
		t.Errorf("unexpected reply %+v", aiReply)
	}

	ticket, err := store.GetTicket(ctx, "TKT-100")
	if err != nil {
		t.Fatalf("ticket not found: %v", err)
	}
	if ticket.Mode != ModeAI || ticket.Status != StatusOpen {
		t.Errorf("expected ModeAI and StatusOpen, got mode=%s status=%s", ticket.Mode, ticket.Status)
	}

	// 2. The AI hands the conversation to a person
	userMsg2, reply2, err := service.SendUserMessage(ctx, "TKT-100", "user_1", "Kasun Perera", "I need to speak to a person please.", "en")
	if err != nil {
		t.Fatalf("unexpected error on escalation: %v", err)
	}
	if userMsg2 == nil || reply2 == nil || reply2.Content != "A person will reply here soon." {
		t.Fatalf("expected user message and AI hand-off reply, got %+v", reply2)
	}

	ticketAfter, _ := store.GetTicket(ctx, "TKT-100")
	if ticketAfter.Mode != ModeLive || ticketAfter.Status != StatusEscalated {
		t.Errorf("expected ModeLive and StatusEscalated, got mode=%s status=%s", ticketAfter.Mode, ticketAfter.Status)
	}
	if ticketAfter.EscalatedAt == nil || ticketAfter.EscalatedReason != "user asked for a person" {
		t.Errorf("expected EscalatedAt and reason to be set, got %v %q", ticketAfter.EscalatedAt, ticketAfter.EscalatedReason)
	}
	if _, ok := dispatchedEvent.(*TicketEscalatedEvent); !ok {
		t.Errorf("expected TicketEscalatedEvent to be dispatched")
	}

	// 3. Human Agent joins and replies
	agentMsg, err := service.SendAgentMessage(ctx, "TKT-100", "agent_42", "Sarah Connor", "support_agent", "Hello Kasun, I am taking over this ticket. Let me resolve this for you.")
	if err != nil {
		t.Fatalf("failed sending agent message: %v", err)
	}
	if agentMsg.SenderRole != "support_agent" {
		t.Errorf("expected agent role support_agent")
	}

	// 4. Resolve Ticket
	if err := service.ResolveTicket(ctx, "TKT-100", "Issue resolved via agent guidance"); err != nil {
		t.Fatalf("failed to resolve ticket: %v", err)
	}
	resolvedTicket, _ := store.GetTicket(ctx, "TKT-100")
	if resolvedTicket.Status != StatusResolved || resolvedTicket.ResolvedAt == nil {
		t.Errorf("expected StatusResolved and ResolvedAt set")
	}
	if n := len(fake.Requests()); n != 3 {
		t.Errorf("expected 3 provider calls, got %d", n)
	}
}

func TestSupport_VoiceFeatureRequest_MultilingualAndKnowledge(t *testing.T) {
	ctx := context.Background()
	store := NewMemorySupportStore()
	service := NewService(store, NewKnowledgeBase())
	fake := ai.NewFake()
	service.SetProvider(fake)

	var lastFeature *FeatureRequestLoggedEvent
	service.SetEventDispatcher(func(e any) {
		if ev, ok := e.(*FeatureRequestLoggedEvent); ok {
			lastFeature = ev
		}
	})

	sp := NewDefaultSpeechProcessor()
	service.SetSpeechProcessor(sp)
	speak := func(text, english, lang string) {
		sp.SetCustomHandler(func(context.Context, []byte, string, string) (string, string, string, error) {
			return text, english, lang, nil
		})
	}
	req := func(id, lang string) VoiceFeatureRequest {
		return VoiceFeatureRequest{
			TicketID: id, AudioBytes: []byte("audio-" + id), MimeType: "audio/webm", DurationSeconds: 5,
			Language: lang, UserKey: "user_" + id, UserName: "Test User", TenantID: "tenant_" + id, PanelID: "client",
		}
	}

	// 1. Sinhala request for a small new feature.
	speak("කරුණාකර WhatsApp දැනුම්දීම් එක් කරන්න", "Please add WhatsApp notifications", "si")
	fake.Push(call("request_feature", map[string]any{"summary": "WhatsApp notifications", "details": "notify customers", "size": "small"})).
		Push(text("ස්තූතියි"))
	tk, reply, err := service.SubmitVoiceFeatureRequest(ctx, req("SI", "si"))
	if err != nil {
		t.Fatalf("sinhala voice request: %v", err)
	}
	if tk.Category != CategoryFeatureRequest || tk.Feasibility != FeasibilitySimple || tk.Language != "si" {
		t.Errorf("ticket = %s %s %s", tk.Category, tk.Feasibility, tk.Language)
	}
	if tk.Voice == nil || string(tk.Voice.AudioData) != "audio-SI" || tk.Voice.Language != "si" || tk.Voice.TranslatedEnglish != "Please add WhatsApp notifications" {
		t.Errorf("voice = %+v", tk.Voice)
	}
	if reply == nil || reply.Content != "ස්තූතියි" {
		t.Errorf("reply = %+v", reply)
	}
	if lastFeature == nil || lastFeature.OriginalLanguage != "si" {
		t.Errorf("FeatureRequestLoggedEvent = %+v", lastFeature)
	}

	// 2. Arabic request for a feature the application already has.
	speak("نحتاج إلى سلة محذوفات", "We need a recycle bin", "ar")
	fake.Push(call("search_knowledge", map[string]any{"query": "soft delete"})).
		Push(call("request_feature", map[string]any{"summary": "recycle bin", "details": "restore deleted records", "size": "medium", "already_exists": true})).
		Push(text("متوفرة بالفعل"))
	tk, reply, err = service.SubmitVoiceFeatureRequest(ctx, req("AR", "ar"))
	if err != nil {
		t.Fatalf("arabic voice request: %v", err)
	}
	if tk.Feasibility != FeasibilityExisting || tk.Language != "ar" || reply == nil || reply.Content != "متوفرة بالفعل" {
		t.Errorf("ticket = %s %s, reply = %+v", tk.Feasibility, tk.Language, reply)
	}
	if got := intakes(t, store, "AR"); len(got) != 0 {
		t.Errorf("an intake was stored for an existing feature: %d", len(got))
	}

	// 3. English request for a large feature.
	speak("We need offline P2P mesh replication", "", "en")
	fake.Push(call("request_feature", map[string]any{"summary": "P2P mesh", "details": "offline replication", "size": "large"})).
		Push(text("We will review it."))
	tk, _, err = service.SubmitVoiceFeatureRequest(ctx, req("EN", "en"))
	if err != nil {
		t.Fatalf("english voice request: %v", err)
	}
	if tk.Feasibility != FeasibilityComplex {
		t.Errorf("feasibility = %s", tk.Feasibility)
	}
	if got := intakes(t, store, "EN"); len(got) != 1 || got[0].Kind != IntakeFeature || got[0].Original != "We need offline P2P mesh replication" {
		t.Errorf("intakes = %+v", got)
	}
}

func TestSupport_LanguageResolutionAndCookies(t *testing.T) {
	// 1. Default to English
	req1 := httptest.NewRequest("GET", "/support/chat", nil)
	if lang := ResolveSupportLanguage(req1); lang != "en" {
		t.Errorf("expected default en, got %s", lang)
	}

	// 2. Cookie resolution
	req2 := httptest.NewRequest("GET", "/support/chat", nil)
	req2.AddCookie(&http.Cookie{Name: LanguageCookieName, Value: "si"})
	if lang := ResolveSupportLanguage(req2); lang != "si" {
		t.Errorf("expected si from cookie, got %s", lang)
	}

	// 3. Query param overrides cookie
	req3 := httptest.NewRequest("GET", "/support/chat?lang=ta", nil)
	req3.AddCookie(&http.Cookie{Name: LanguageCookieName, Value: "si"})
	if lang := ResolveSupportLanguage(req3); lang != "ta" {
		t.Errorf("expected ta from query param, got %s", lang)
	}

	// 4. Set cookie helper
	w := httptest.NewRecorder()
	SetSupportLanguageCookie(w, "ar")
	cookies := w.Result().Cookies()
	var found *http.Cookie
	for _, c := range cookies {
		if c.Name == LanguageCookieName {
			found = c
			break
		}
	}
	if found == nil || found.Value != "ar" {
		t.Errorf("expected cookie to be set with value 'ar'")
	}
}

func TestSupport_HierarchicalEscalation(t *testing.T) {
	ctx := context.Background()
	store := NewMemorySupportStore()
	service := NewService(store)

	// Create initial ticket on tenant panel
	ticket := &Ticket{
		ID:       "TKT-TENANT-01",
		TenantID: "tenant_alpha",
		PanelID:  "tenant_admin",
		UserKey:  "user_5",
		UserName: "Alice Cooper",
		Subject:  "Server database latency spike",
		Category: CategorySupport,
		Mode:     ModeLive,
		Status:   StatusOpen,
	}
	_ = store.CreateTicket(ctx, ticket)

	// Tenant admin escalates ticket upstream to Super Admin Panel
	err := service.EscalateToSuperAdmin(ctx, ticket.ID, "super_admin", "Requires root infrastructure diagnostics")
	if err != nil {
		t.Fatalf("unexpected error on super admin escalation: %v", err)
	}

	updated, _ := store.GetTicket(ctx, ticket.ID)
	if updated.TargetPanel != "super_admin" {
		t.Errorf("expected TargetPanel super_admin, got %s", updated.TargetPanel)
	}
	if updated.Status != StatusEscalated {
		t.Errorf("expected StatusEscalated, got %s", updated.Status)
	}

	// Verify system message was appended
	if len(updated.Messages) == 0 || !strings.Contains(updated.Messages[0].Content, "super_admin") {
		t.Errorf("expected escalation message in ticket transcript")
	}
}

func TestTicketIDsAreUnguessable(t *testing.T) {
	id := GenerateTicketID()
	if len(id) != len("TKT-")+32 {
		t.Fatalf("ticket IDs must carry 128 bits: %q", id)
	}
	if GenerateTicketID() == id {
		t.Fatal("ticket IDs repeat")
	}
}

func TestMessageAndIntakeIDsCarry128Bits(t *testing.T) {
	for _, tc := range []struct {
		prefix string
		gen    func() string
	}{
		{"MSG-", GenerateMessageID},
		{"INT-", GenerateIntakeID},
	} {
		id := tc.gen()
		hexPart, ok := strings.CutPrefix(id, tc.prefix)
		if !ok || len(hexPart) != 32 {
			t.Fatalf("%s IDs must carry 128 bits: %q", tc.prefix, id)
		}
		if _, err := hex.DecodeString(hexPart); err != nil {
			t.Fatalf("%q is not hex: %v", id, err)
		}
		if tc.gen() == id {
			t.Fatalf("%s IDs repeat", tc.prefix)
		}
	}
}

func TestTruncationKeepsUTF8Valid(t *testing.T) {
	// 60 Sinhala characters: each is 3 bytes in UTF-8.
	msg := strings.Repeat("ස", 60)
	subject := deriveSubject(msg)
	if !utf8.ValidString(subject) {
		t.Fatalf("subject is not valid UTF-8: %q", subject)
	}
	if n := utf8.RuneCountInString(subject); n != 50 {
		t.Fatalf("subject runes: %d", n)
	}
	sum := summarizeText(msg, 45)
	if !utf8.ValidString(sum) || utf8.RuneCountInString(sum) != 45 {
		t.Fatalf("summary: %q", sum)
	}
	if got := summarizeText("short", 45); got != "short" {
		t.Fatalf("short summary: %q", got)
	}
}
