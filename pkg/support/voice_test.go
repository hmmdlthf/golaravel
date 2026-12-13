package support

import (
	"context"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"strings"
	"testing"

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
	svc, store, fake, events := newTurnSvc(t,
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
	_ = store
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
