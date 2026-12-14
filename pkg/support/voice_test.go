package support

import (
	"context"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"strings"
	"testing"

	"github.com/golaravel/golaravel/pkg/ai"
	glhttp "github.com/golaravel/golaravel/pkg/http"
	"github.com/golaravel/golaravel/pkg/storage"
)

type stubSpeech struct {
	text, english, lang string
	err                 error
}

func (s stubSpeech) ProcessVoice(context.Context, []byte, string, string) (string, string, string, error) {
	return s.text, s.english, s.lang, s.err
}

const sinhalaText = "මට වාර්තාවක් අවශ්‍යයි"

func voiceReq() VoiceFeatureRequest {
	return VoiceFeatureRequest{
		TicketID: "V1", AudioBytes: []byte("abc"), MimeType: "audio/webm",
		DurationSeconds: 3, Language: "si", UserKey: "u1", TenantID: "t1",
	}
}

func TestVoice_DefaultProcessorNotConfigured(t *testing.T) {
	store := NewMemorySupportStore()
	svc := NewService(store)
	ctx := context.Background()

	if _, _, err := svc.SendVoiceMessage(ctx, voiceReq()); !errors.Is(err, ErrVoiceNotConfigured) {
		t.Fatalf("SendVoiceMessage err = %v", err)
	}
	if _, _, err := svc.SubmitVoiceFeatureRequest(ctx, voiceReq()); !errors.Is(err, ErrVoiceNotConfigured) {
		t.Fatalf("SubmitVoiceFeatureRequest err = %v", err)
	}
	if _, err := store.GetTicket(ctx, "V1"); err == nil {
		t.Error("a ticket was stored")
	}
}

func TestVoice_TranscriptGoesThroughTurn(t *testing.T) {
	svc, _, fake, events := newTurnSvc(t,
		call("request_feature", map[string]any{"summary": "report", "details": "wants a report", "size": "small"}),
		text("හරි"))
	svc.SetSpeechProcessor(stubSpeech{text: sinhalaText, lang: "si"})

	tk, reply, err := svc.SubmitVoiceFeatureRequest(context.Background(), voiceReq())
	if err != nil {
		t.Fatal(err)
	}
	if tk.Category != CategoryFeatureRequest || tk.Feasibility != FeasibilitySimple || tk.Language != "si" || tk.TenantID != "t1" {
		t.Errorf("ticket = %+v", tk)
	}
	if reply == nil || reply.Content != "හරි" || reply.SenderType != "ai" {
		t.Fatalf("reply = %+v", reply)
	}
	if len(tk.Messages) != 2 {
		t.Fatalf("messages = %d", len(tk.Messages))
	}
	um := tk.Messages[0]
	if um.SenderType != "user" || um.Content != sinhalaText || um.RecordingID == "" {
		t.Errorf("user message = %+v", um)
	}
	if string(tk.Voice.AudioData) != "abc" || tk.Voice.AudioBase64 == "" || tk.Voice.Path != "" {
		t.Errorf("voice = %+v", tk.Voice)
	}
	if tk.Voice.ID != um.RecordingID {
		t.Errorf("recording id %q vs message %q", tk.Voice.ID, um.RecordingID)
	}
	if !hasEvent[*MessageAddedEvent](*events) || !hasEvent[*FeatureRequestLoggedEvent](*events) {
		t.Errorf("events = %v", *events)
	}
	if n := len(fake.Requests()); n != 2 {
		t.Errorf("provider calls = %d", n)
	}
	if _, rec, audio, err := svc.OpenRecording(context.Background(), um.RecordingID); err != nil || string(audio) != "abc" || rec.ID != um.RecordingID {
		t.Errorf("OpenRecording inline: %v %q", err, audio)
	}
}

func TestVoice_SendVoiceMessageDefaultsToSupportAndIgnoresBadLanguage(t *testing.T) {
	svc, store, _, _ := newTurnSvc(t, text("ok"))
	svc.SetSpeechProcessor(stubSpeech{text: "hello", english: "hello", lang: "xx"})
	req := voiceReq()
	req.Language = ""
	um, reply, err := svc.SendVoiceMessage(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if reply == nil || reply.Content != "ok" || um.TranslatedEnglish != "hello" {
		t.Errorf("um=%+v reply=%+v", um, reply)
	}
	tk := ticket(t, store, "V1")
	if tk.Category != CategorySupport || tk.Language != "en" {
		t.Errorf("category %q language %q", tk.Category, tk.Language)
	}
	if tk.Voice.Language != "en" {
		t.Errorf("recording language = %q", tk.Voice.Language)
	}
}

func TestVoice_DiskStorage(t *testing.T) {
	svc, store, _, _ := newTurnSvc(t, text("ok"))
	disk := storage.NewMemoryDriver()
	svc.SetDisk(disk)
	svc.SetSpeechProcessor(stubSpeech{text: "hi", lang: "en"})

	um, _, err := svc.SendVoiceMessage(context.Background(), voiceReq())
	if err != nil {
		t.Fatal(err)
	}
	v := ticket(t, store, "V1").Voice
	if len(v.AudioData) != 0 || v.AudioBase64 != "" {
		t.Errorf("audio kept inline: %+v", v)
	}
	if v.URL != v.Path || !strings.HasPrefix(v.Path, "support/recordings/V1/REC-") || !strings.HasSuffix(v.Path, ".webm") {
		t.Errorf("path %q url %q", v.Path, v.URL)
	}
	if b, err := disk.Get(v.Path); err != nil || string(b) != "abc" {
		t.Errorf("disk.Get = %q, %v", b, err)
	}
	ticketID, rec, audio, err := svc.OpenRecording(context.Background(), um.RecordingID)
	if err != nil || ticketID != "V1" || string(audio) != "abc" || rec.ID != um.RecordingID {
		t.Errorf("OpenRecording = %q %v %q %v", ticketID, rec, audio, err)
	}
	if _, _, _, err := svc.OpenRecording(context.Background(), "REC-nope"); err == nil {
		t.Error("unknown recording opened")
	}
}

func TestVoice_EmptyTranscript(t *testing.T) {
	svc, store, fake, _ := newTurnSvc(t, text("never"))
	svc.SetSpeechProcessor(stubSpeech{text: "  "})
	_, _, err := svc.SendVoiceMessage(context.Background(), voiceReq())
	if !errors.Is(err, ErrEmptyTranscript) {
		t.Fatalf("err = %v", err)
	}
	if _, gerr := store.GetTicket(context.Background(), "V1"); gerr == nil {
		t.Error("a ticket was stored")
	}
	if len(fake.Requests()) != 0 {
		t.Error("provider was called")
	}
}

func TestVoice_SpeechErrorStoresNothing(t *testing.T) {
	svc, store, fake, _ := newTurnSvc(t, text("never"))
	boom := errors.New("boom")
	svc.SetSpeechProcessor(stubSpeech{err: boom})
	if _, _, err := svc.SendVoiceMessage(context.Background(), voiceReq()); !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	if _, gerr := store.GetTicket(context.Background(), "V1"); gerr == nil || len(fake.Requests()) != 0 {
		t.Error("something was stored or sent")
	}
}

func TestHTTPSpeech(t *testing.T) {
	const endpoint = "https://stt.test/v1/audio/transcriptions"
	newProc := func(c *glhttp.Client) *HTTPSpeechProcessor {
		p, err := NewHTTPSpeechProcessor(HTTPSpeechConfig{URL: endpoint, APIKey: "sk-secret", Model: "whisper-1", Client: c})
		if err != nil {
			t.Fatal(err)
		}
		return p
	}

	c := glhttp.NewClient()
	c.Fake(endpoint, glhttp.MockResponse(`{"text":"hello there","language":"en"}`, 200))
	got, eng, lang, err := newProc(c).ProcessVoice(context.Background(), []byte("abc"), "audio/webm", "si")
	if err != nil || got != "hello there" || eng != "" || lang != "en" {
		t.Fatalf("got %q %q %q %v", got, eng, lang, err)
	}
	rec := c.Recorded()
	if len(rec) != 1 {
		t.Fatalf("recorded %d", len(rec))
	}
	req := rec[0].Request
	if req.Header("Authorization") != "Bearer sk-secret" {
		t.Errorf("auth = %q", req.Header("Authorization"))
	}
	fields, files := parseMultipart(t, req)
	if fields["model"] != "whisper-1" || fields["language"] != "si" {
		t.Errorf("fields = %v", fields)
	}
	if files["file"] != "audio.webm" {
		t.Errorf("files = %v", files)
	}

	// Invalid hint, no language in the response.
	c2 := glhttp.NewClient()
	c2.Fake(endpoint, glhttp.MockResponse(`{"text":"hi"}`, 200))
	_, _, lang, err = newProc(c2).ProcessVoice(context.Background(), []byte("abc"), "audio/webm", "zz")
	if err != nil || lang != "" {
		t.Errorf("lang %q err %v", lang, err)
	}
	fields, _ = parseMultipart(t, c2.Recorded()[0].Request)
	if _, ok := fields["language"]; ok {
		t.Error("language sent for an invalid hint")
	}

	// A valid hint is returned when the response has no language.
	c3 := glhttp.NewClient()
	c3.Fake(endpoint, glhttp.MockResponse(`{"text":"hi"}`, 200))
	if _, _, lang, _ = newProc(c3).ProcessVoice(context.Background(), []byte("abc"), "audio/webm", "ta"); lang != "ta" {
		t.Errorf("lang = %q", lang)
	}

	// Failure never leaks the key.
	c4 := glhttp.NewClient()
	c4.Fake(endpoint, glhttp.MockResponse(`{"error":"bad key sk-secret"}`, 500))
	_, _, _, err = newProc(c4).ProcessVoice(context.Background(), []byte("abc"), "audio/webm", "")
	if err == nil || strings.Contains(err.Error(), "sk-secret") {
		t.Errorf("err = %v", err)
	}

	if _, err := NewHTTPSpeechProcessor(HTTPSpeechConfig{}); err == nil {
		t.Error("empty config accepted")
	}
}

func parseMultipart(t *testing.T, req *glhttp.Request) (fields, files map[string]string) {
	t.Helper()
	ct := req.Header("Content-Type")
	mt, params, err := mime.ParseMediaType(ct)
	if err != nil || mt != "multipart/form-data" {
		t.Fatalf("content type %q: %v", ct, err)
	}
	fields, files = map[string]string{}, map[string]string{}
	mr := multipart.NewReader(strings.NewReader(req.BodyString()), params["boundary"])
	for {
		p, err := mr.NextPart()
		if err == io.EOF {
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(p)
		if p.FileName() != "" {
			files[p.FormName()] = p.FileName()
		} else {
			fields[p.FormName()] = string(b)
		}
	}
}

func TestVoice_ExistingTicketResolvedReopens(t *testing.T) {
	svc, store, _, _ := newTurnSvc(t, text("back again"))
	ctx := context.Background()
	old := &VoiceRecording{ID: "REC-old", Language: "ta", AudioData: []byte("old")}
	tk := &Ticket{ID: "V1", UserKey: "u1", Category: CategoryBug, Mode: ModeLive, Status: StatusResolved, Language: "ta", Voice: old}
	if err := store.CreateTicket(ctx, tk); err != nil {
		t.Fatal(err)
	}
	// An unsupported detected language and no hint leave the language alone.
	svc.SetSpeechProcessor(stubSpeech{text: "hello", lang: "xx"})
	req := voiceReq()
	req.Language = ""
	um, reply, err := svc.SendVoiceMessage(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	got := ticket(t, store, "V1")
	if got.Status != StatusOpen || got.Mode != ModeAI || got.ResolvedAt != nil {
		t.Errorf("not reopened: status %q mode %q", got.Status, got.Mode)
	}
	if got.Language != "ta" || got.Category != CategoryBug {
		t.Errorf("language %q category %q", got.Language, got.Category)
	}
	if got.Voice == nil || got.Voice.ID == "REC-old" || got.Voice.ID != um.RecordingID || string(got.Voice.AudioData) != "abc" || got.Voice.Language != "ta" {
		t.Errorf("recording not replaced: %+v", got.Voice)
	}
	if reply == nil || reply.Content != "back again" {
		t.Errorf("reply = %+v", reply)
	}
	if _, rec, _, err := svc.OpenRecording(ctx, um.RecordingID); err != nil || rec.ID != um.RecordingID {
		t.Errorf("OpenRecording: %v", err)
	}

	// A detected supported language switches the ticket.
	svc.SetSpeechProcessor(stubSpeech{text: "hola", lang: "es"})
	svc.provider().(interface{ Push(*ai.Response) *ai.Fake }).Push(text("hola"))
	if _, _, err := svc.SendVoiceMessage(ctx, req); err != nil {
		t.Fatal(err)
	}
	if got := ticket(t, store, "V1"); got.Language != "es" || got.Voice.Language != "es" {
		t.Errorf("language %q recording %q", got.Language, got.Voice.Language)
	}
}

func TestVoice_ExistingLiveTicket(t *testing.T) {
	svc, store, fake, _ := newTurnSvc(t, text("never"))
	ctx := context.Background()
	svc.SetSpeechProcessor(stubSpeech{text: "hello", lang: "en"})
	for _, tc := range []struct{ from, want string }{
		{StatusEscalated, StatusEscalated},
		{StatusPending, StatusOpen},
	} {
		id := "L-" + tc.from
		if err := store.CreateTicket(ctx, &Ticket{ID: id, Mode: ModeLive, Status: tc.from, Language: "en"}); err != nil {
			t.Fatal(err)
		}
		req := voiceReq()
		req.TicketID = id
		um, reply, err := svc.SendVoiceMessage(ctx, req)
		if err != nil {
			t.Fatal(err)
		}
		if reply != nil {
			t.Errorf("%s: live ticket got a reply %+v", tc.from, reply)
		}
		got := ticket(t, store, id)
		if got.Status != tc.want || got.Mode != ModeLive {
			t.Errorf("%s: status %q mode %q, want %q live", tc.from, got.Status, got.Mode, tc.want)
		}
		if got.Voice == nil || got.Voice.ID != um.RecordingID || len(got.Messages) != 1 {
			t.Errorf("%s: voice %+v messages %d", tc.from, got.Voice, len(got.Messages))
		}
	}
	if len(fake.Requests()) != 0 {
		t.Error("provider was called for a live ticket")
	}
}

// failingStore fails the writes a test asks it to.
type failingStore struct {
	*MemorySupportStore
	failCreate, failRecording bool
}

func (f *failingStore) CreateTicket(ctx context.Context, t *Ticket) error {
	if f.failCreate {
		return errors.New("create failed")
	}
	return f.MemorySupportStore.CreateTicket(ctx, t)
}

func (f *failingStore) AddRecording(ctx context.Context, id string, r *VoiceRecording) error {
	if f.failRecording {
		return errors.New("recording failed")
	}
	return f.MemorySupportStore.AddRecording(ctx, id, r)
}

func TestVoice_FailureRemovesAudioFromDisk(t *testing.T) {
	for name, fs := range map[string]*failingStore{
		"create ticket": {MemorySupportStore: NewMemorySupportStore(), failCreate: true},
		"add recording": {MemorySupportStore: NewMemorySupportStore(), failRecording: true},
	} {
		t.Run(name, func(t *testing.T) {
			svc := NewService(fs, NewKnowledgeBase())
			disk := storage.NewMemoryDriver()
			svc.SetDisk(disk)
			svc.SetSpeechProcessor(stubSpeech{text: "hi", lang: "en"})
			if _, _, err := svc.SendVoiceMessage(context.Background(), voiceReq()); err == nil {
				t.Fatal("expected an error")
			}
			if files, _ := disk.List(""); len(files) != 0 {
				t.Errorf("disk still holds %d file(s): %v", len(files), files)
			}
		})
	}
}

func TestVoice_UnsafeTicketIDStaysOutOfPath(t *testing.T) {
	for _, id := range []string{"../../etc", "a/b", "a b", "tick\u00e9"} {
		svc, store, _, _ := newTurnSvc(t, text("ok"))
		disk := storage.NewMemoryDriver()
		svc.SetDisk(disk)
		svc.SetSpeechProcessor(stubSpeech{text: "hi", lang: "en"})
		req := voiceReq()
		req.TicketID = id
		if _, _, err := svc.SendVoiceMessage(context.Background(), req); err != nil {
			t.Fatalf("%q: %v", id, err)
		}
		p := ticket(t, store, id).Voice.Path
		parts := strings.Split(p, "/")
		if len(parts) != 4 || parts[0] != "support" || parts[1] != "recordings" || parts[2] != "_" ||
			!strings.HasPrefix(parts[3], "REC-") || strings.Contains(p, "..") {
			t.Errorf("%q: path = %q", id, p)
		}
		if b, err := disk.Get(p); err != nil || string(b) != "abc" {
			t.Errorf("%q: disk.Get = %q, %v", id, b, err)
		}
	}
	if got := recordingPath("V-1_x", "REC-1", ".webm"); got != "support/recordings/V-1_x/REC-1.webm" {
		t.Errorf("safe id path = %q", got)
	}
}

func TestVoice_SpeechErrorIsReported(t *testing.T) {
	svc, _, _, events := newTurnSvc(t)
	svc.SetSpeechProcessor(stubSpeech{err: errors.New("speech 502")})
	req := voiceReq()
	req.TicketID = "T1"
	if _, _, err := svc.SendVoiceMessage(context.Background(), req); err == nil {
		t.Fatal("no error")
	}
	if got := errorEvents(*events); len(got) != 1 || got[0].Op != "speech" || got[0].TicketID != "T1" {
		t.Fatalf("error events: %+v", got)
	}
	// Not configured is not an operator error.
	svc2, _, _, events2 := newTurnSvc(t)
	if _, _, err := svc2.SendVoiceMessage(context.Background(), voiceReq()); !errors.Is(err, ErrVoiceNotConfigured) {
		t.Fatalf("err: %v", err)
	}
	if got := errorEvents(*events2); len(got) != 0 {
		t.Fatalf("error events: %+v", got)
	}
}

func TestVoiceIntakeCarriesRecordingID(t *testing.T) {
	bug := map[string]any{"summary": "Save fails", "steps": "press save", "severity": "high"}
	svc, store, _, _ := newTurnSvc(t, call("report_bug", bug), text("Logged."), call("report_bug", bug), text("Logged."))
	svc.SetSpeechProcessor(stubSpeech{text: "saving fails", english: "saving fails", lang: "en"})

	userMsg, _, err := svc.SendVoiceMessage(context.Background(), voiceReq())
	if err != nil || userMsg.RecordingID == "" {
		t.Fatalf("voice: %v %+v", err, userMsg)
	}
	got := intakes(t, store, "V1")
	if len(got) != 1 || got[0].RecordingID != userMsg.RecordingID {
		t.Fatalf("voice intake: %+v want %q", got, userMsg.RecordingID)
	}

	// A typed message in another ticket has no recording.
	send(t, svc, "T9", "saving fails")
	if got := intakes(t, store, "T9"); len(got) != 1 || got[0].RecordingID != "" {
		t.Fatalf("typed intake: %+v", got)
	}
}

func TestService_VoiceAvailable(t *testing.T) {
	svc := NewService(NewMemorySupportStore())
	if svc.VoiceAvailable() {
		t.Fatal("new service: voice available")
	}
	svc.SetSpeechProcessor(nil)
	if svc.VoiceAvailable() {
		t.Fatal("nil processor: voice available")
	}
	sp := NewDefaultSpeechProcessor()
	sp.SetCustomHandler(func(context.Context, []byte, string, string) (string, string, string, error) {
		return "", "", "", nil
	})
	svc.SetSpeechProcessor(sp)
	if !svc.VoiceAvailable() {
		t.Fatal("default processor with custom handler: voice unavailable")
	}
	svc.SetSpeechProcessor(stubSpeech{})
	if !svc.VoiceAvailable() {
		t.Fatal("other processor: voice unavailable")
	}
}
