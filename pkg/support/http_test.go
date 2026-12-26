package support

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/goccy/go-json"

	"github.com/hmmdlthf/golaravel/pkg/ai"
	"github.com/hmmdlthf/golaravel/pkg/broadcast"
	gcontext "github.com/hmmdlthf/golaravel/pkg/context"
	"github.com/hmmdlthf/golaravel/pkg/ratelimit"
	"github.com/hmmdlthf/golaravel/pkg/router"
	"github.com/hmmdlthf/golaravel/pkg/storage"
)

type testApp struct {
	t     *testing.T
	r     *router.Router
	svc   *Service
	store *MemorySupportStore
	fake  *ai.Fake
}

type appConfig struct {
	opts    Options
	noStaff bool
	setup   func(svc *Service)
	wrap    func(*MemorySupportStore) Store // the service's store; default the memory store
}

func newApp(t *testing.T, cfgs ...appConfig) *testApp {
	t.Helper()
	var cfg appConfig
	if len(cfgs) > 0 {
		cfg = cfgs[0]
	}
	// ThrottleMax counts in a process-wide store: start and end clean.
	_ = ratelimit.Clear()
	t.Cleanup(func() { _ = ratelimit.Clear() })

	store := NewMemorySupportStore()
	var svcStore Store = store
	if cfg.wrap != nil {
		svcStore = cfg.wrap(store)
	}
	svc := NewService(svcStore, NewKnowledgeBase())
	fake := ai.NewFake()
	svc.SetProvider(fake)
	if cfg.setup != nil {
		cfg.setup(svc)
	}
	opts := cfg.opts
	opts.User = func(c *gcontext.Context) (*Identity, error) {
		if c.Header("X-User") == "" {
			return nil, errors.New("no user")
		}
		return &Identity{UserKey: c.Header("X-User"), UserName: "Ann", UserEmail: "ann@example.com", TenantID: c.Header("X-Tenant"), PanelID: "client"}, nil
	}
	if !cfg.noStaff {
		opts.Staff = func(c *gcontext.Context) (*StaffIdentity, error) {
			if c.Header("X-Staff-Panel") == "" {
				return nil, errors.New("no staff")
			}
			return &StaffIdentity{ID: "s1", Name: "Sam", Role: "support_agent", Panel: c.Header("X-Staff-Panel"), TenantID: c.Header("X-Staff-Tenant")}, nil
		}
	}
	if opts.Hub == nil {
		opts.Hub = broadcast.NewHub()
	}
	r := router.New()
	Mount(r, "/support", svc, opts)
	return &testApp{t: t, r: r, svc: svc, store: store, fake: fake}
}

// ServeHTTP runs a request through the router as pkg/router's tests do.
func (a *testApp) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	c := gcontext.NewContext()
	c.Reset(w, req)
	handlers := a.r.Match(req.Method, req.URL.Path, c)
	if handlers == nil {
		http.NotFound(w, req)
		return
	}
	c.SetHandlers(handlers)
	if err := c.Next(); err != nil {
		a.t.Errorf("handler error: %v", err)
	}
}

func user(key, tenant string) map[string]string {
	return map[string]string{"X-User": key, "X-Tenant": tenant}
}

func staff(panel, tenant string) map[string]string {
	return map[string]string{"X-Staff-Panel": panel, "X-Staff-Tenant": tenant}
}

func (a *testApp) do(method, path string, headers map[string]string, body any) *httptest.ResponseRecorder {
	a.t.Helper()
	var rd io.Reader
	ctype := ""
	switch b := body.(type) {
	case nil:
	case *multipartBody:
		rd, ctype = bytes.NewReader(b.data), b.ctype
	case string:
		rd, ctype = strings.NewReader(b), "application/json"
	default:
		data, err := json.Marshal(b)
		if err != nil {
			a.t.Fatal(err)
		}
		rd, ctype = bytes.NewReader(data), "application/json"
	}
	req := httptest.NewRequest(method, path, rd)
	if ctype != "" {
		req.Header.Set("Content-Type", ctype)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	a.ServeHTTP(w, req)
	return w
}

func decode(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode %q: %v", w.Body.String(), err)
	}
	return out
}

func expect(t *testing.T, w *httptest.ResponseRecorder, status int, errCode string) {
	t.Helper()
	if w.Code != status {
		t.Fatalf("status %d, want %d: %s", w.Code, status, w.Body.String())
	}
	if errCode != "" {
		if got := decode(t, w)["error"]; got != errCode {
			t.Fatalf("error %v, want %q", got, errCode)
		}
	}
}

// openTicket creates a ticket through the API and returns its ID.
func (a *testApp) openTicket(headers map[string]string) string {
	a.t.Helper()
	a.fake.Push(&ai.Response{Text: "Hello!"})
	w := a.do("POST", "/support/tickets", headers, map[string]any{"message": "Hi there"})
	expect(a.t, w, http.StatusCreated, "")
	return decode(a.t, w)["ticket"].(map[string]any)["id"].(string)
}

type multipartBody struct {
	data  []byte
	ctype string
}

func voiceBody(t *testing.T, audio []byte, mimeType, duration string) *multipartBody {
	t.Helper()
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	h := textproto.MIMEHeader{}
	h.Set("Content-Disposition", `form-data; name="audio"; filename="voice.webm"`)
	h.Set("Content-Type", mimeType)
	part, err := mw.CreatePart(h)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write(audio)
	_ = mw.WriteField("duration", duration)
	_ = mw.WriteField("language", "en")
	_ = mw.Close()
	return &multipartBody{data: buf.Bytes(), ctype: mw.FormDataContentType()}
}

func TestHTTP_ChatHappyPath(t *testing.T) {
	a := newApp(t)
	a.fake.Push(&ai.Response{Text: "Use the Export button."})
	w := a.do("POST", "/support/tickets", user("u1", "t1"), map[string]any{"message": "How do I export?"})
	expect(t, w, http.StatusCreated, "")
	body := decode(t, w)
	if c := body["reply"].(map[string]any)["content"]; c != "Use the Export button." {
		t.Fatalf("reply: %v", c)
	}
	tk := body["ticket"].(map[string]any)
	if tk["tenant_id"] != "t1" || tk["user_key"] != "u1" || tk["user_email"] != "ann@example.com" || tk["panel_id"] != "client" {
		t.Fatalf("ticket: %v", tk)
	}
	id := tk["id"].(string)
	if !strings.HasPrefix(id, "TKT-") {
		t.Fatalf("id: %q", id)
	}

	a.fake.Push(&ai.Response{Text: "Then pick CSV."})
	w = a.do("POST", "/support/tickets/"+id+"/messages", user("u1", "t1"), map[string]any{"message": "And then?"})
	expect(t, w, http.StatusOK, "")
	body = decode(t, w)
	if body["reply"].(map[string]any)["content"] != "Then pick CSV." || body["message"].(map[string]any)["content"] != "And then?" {
		t.Fatalf("body: %v", body)
	}

	w = a.do("GET", "/support/tickets", user("u1", "t1"), nil)
	expect(t, w, http.StatusOK, "")
	list := decode(t, w)["tickets"].([]any)
	if len(list) != 1 {
		t.Fatalf("list: %v", list)
	}
	if _, ok := list[0].(map[string]any)["messages"]; ok {
		t.Fatalf("list carries messages: %v", list[0])
	}

	w = a.do("GET", "/support/tickets/"+id, user("u1", "t1"), nil)
	expect(t, w, http.StatusOK, "")
	if msgs := decode(t, w)["ticket"].(map[string]any)["messages"].([]any); len(msgs) != 4 {
		t.Fatalf("messages: %d", len(msgs))
	}
}

func TestHTTP_CreateTicketEvent(t *testing.T) {
	a := newApp(t)
	created := 0
	a.svc.OnEvent(func(e any) {
		if _, ok := e.(*TicketCreatedEvent); ok {
			created++
		}
	})
	a.openTicket(user("u1", "t1"))
	if created != 1 {
		t.Fatalf("TicketCreatedEvent dispatched %d times", created)
	}
}

func TestHTTP_Unauthenticated(t *testing.T) {
	a := newApp(t)
	id := a.openTicket(user("u1", "t1"))
	for _, rt := range []struct{ method, path string }{
		{"POST", "/support/tickets"},
		{"GET", "/support/tickets"},
		{"GET", "/support/tickets/" + id},
		{"POST", "/support/tickets/" + id + "/messages"},
		{"POST", "/support/tickets/" + id + "/voice"},
		{"POST", "/support/tickets/" + id + "/human"},
		{"GET", "/support/events?channel=" + TicketChannel(id)},
		{"GET", "/support/recordings/REC-x"},
		{"GET", "/support/staff/tickets"},
		{"GET", "/support/staff/tickets/" + id},
		{"POST", "/support/staff/tickets/" + id + "/messages"},
		{"POST", "/support/staff/tickets/" + id + "/resolve"},
	} {
		w := a.do(rt.method, rt.path, nil, map[string]any{"message": "x"})
		if w.Code != http.StatusUnauthorized || decode(t, w)["error"] != "unauthenticated" {
			t.Errorf("%s %s: %d %s", rt.method, rt.path, w.Code, w.Body.String())
		}
	}
	// A user is not staff.
	expect(t, a.do("GET", "/support/staff/tickets", user("u1", "t1"), nil), http.StatusUnauthorized, "unauthenticated")
}

func TestHTTP_OtherUsersTicketIs404(t *testing.T) {
	a := newApp(t, appConfig{setup: func(svc *Service) {
		svc.SetSpeechProcessor(stubSpeech{text: "hello", lang: "en"})
		svc.SetDisk(storage.NewMemoryDriver())
	}})
	id := a.openTicket(user("u1", "t1"))
	a.fake.Push(&ai.Response{Text: "ok"})
	w := a.do("POST", "/support/tickets/"+id+"/voice", user("u1", "t1"), voiceBody(t, []byte("abc"), "audio/webm", "2"))
	expect(t, w, http.StatusOK, "")
	audioURL := decode(t, w)["message"].(map[string]any)["audio_url"].(string)

	unknown := a.do("GET", "/support/tickets/TKT-unknown", user("u2", "t1"), nil)
	expect(t, unknown, http.StatusNotFound, "not_found")
	for _, who := range []map[string]string{user("u2", "t1"), user("u1", "t2")} {
		for _, rt := range []struct{ method, path string }{
			{"GET", "/support/tickets/" + id},
			{"POST", "/support/tickets/" + id + "/messages"},
			{"POST", "/support/tickets/" + id + "/human"},
			{"GET", audioURL},
		} {
			w := a.do(rt.method, rt.path, who, map[string]any{"message": "x"})
			if w.Code != http.StatusNotFound || w.Body.String() != unknown.Body.String() {
				t.Errorf("%v %s %s: %d %s", who, rt.method, rt.path, w.Code, w.Body.String())
			}
		}
	}
	// Posting to an unknown ID never creates a ticket.
	w = a.do("POST", "/support/tickets/TKT-mine/messages", user("u2", "t1"), map[string]any{"message": "x"})
	expect(t, w, http.StatusNotFound, "not_found")
	if _, err := a.store.GetTicket(context.Background(), "TKT-mine"); err == nil {
		t.Fatal("ticket created from a caller-chosen ID")
	}
	if tk, _ := a.store.GetTicket(context.Background(), id); tk.Mode != ModeAI {
		t.Fatalf("other user escalated the ticket: %s", tk.Mode)
	}
}

func TestHTTP_BodyCannotSetTenant(t *testing.T) {
	a := newApp(t)
	a.fake.Push(&ai.Response{Text: "ok"})
	w := a.do("POST", "/support/tickets", user("u1", "t1"), map[string]any{"message": "x", "tenant_id": "evil", "user_key": "evil", "panel_id": "evil"})
	expect(t, w, http.StatusCreated, "")
	tk := decode(t, w)["ticket"].(map[string]any)
	if tk["tenant_id"] != "t1" || tk["user_key"] != "u1" || tk["panel_id"] != "client" {
		t.Fatalf("ticket: %v", tk)
	}
}

func TestHTTP_Language(t *testing.T) {
	a := newApp(t)
	a.fake.Push(&ai.Response{Text: "hola"})
	w := a.do("POST", "/support/tickets", user("u1", "t1"), map[string]any{"message": "hola", "language": "es"})
	expect(t, w, http.StatusCreated, "")
	if l := decode(t, w)["ticket"].(map[string]any)["language"]; l != "es" {
		t.Fatalf("language: %v", l)
	}
	a.fake.Push(&ai.Response{Text: "hi"})
	w = a.do("POST", "/support/tickets", user("u1", "t1"), map[string]any{"message": "hi", "language": "xx"})
	expect(t, w, http.StatusCreated, "")
	if l := decode(t, w)["ticket"].(map[string]any)["language"]; l != "en" {
		t.Fatalf("language: %v", l)
	}
}

func TestHTTP_MessageLimits(t *testing.T) {
	a := newApp(t)
	expect(t, a.do("POST", "/support/tickets", user("u1", "t1"), map[string]any{"message": "  "}), http.StatusUnprocessableEntity, "empty_message")
	long := strings.Repeat("é", 4001)
	expect(t, a.do("POST", "/support/tickets", user("u1", "t1"), map[string]any{"message": long}), http.StatusUnprocessableEntity, "message_too_long")
	if n := len(a.fake.Requests()); n != 0 {
		t.Fatalf("provider called %d times", n)
	}
	if list, _ := a.store.ListTickets(context.Background(), TicketFilter{}); len(list) != 0 {
		t.Fatalf("tickets stored: %d", len(list))
	}

	id := a.openTicket(user("u1", "t1"))
	expect(t, a.do("POST", "/support/tickets/"+id+"/messages", user("u1", "t1"), map[string]any{"message": ""}), http.StatusUnprocessableEntity, "empty_message")
	expect(t, a.do("POST", "/support/tickets/"+id+"/messages", user("u1", "t1"), map[string]any{"message": long}), http.StatusUnprocessableEntity, "message_too_long")
	if n := len(a.fake.Requests()); n != 1 {
		t.Fatalf("provider calls: %d", n)
	}
	if tk, _ := a.store.GetTicket(context.Background(), id); len(tk.Messages) != 2 {
		t.Fatalf("messages: %d", len(tk.Messages))
	}
	// 4000 runes is allowed.
	a.fake.Push(&ai.Response{Text: "ok"})
	expect(t, a.do("POST", "/support/tickets/"+id+"/messages", user("u1", "t1"), map[string]any{"message": strings.Repeat("é", 4000)}), http.StatusOK, "")

	expect(t, a.do("POST", "/support/tickets", user("u1", "t1"), "{not json"), http.StatusBadRequest, "invalid_json")
}

func TestHTTP_RateLimit(t *testing.T) {
	a := newApp(t, appConfig{opts: Options{MessagesPerMinute: 2}})
	id := a.openTicket(user("u1", "t1"))
	a.fake.Push(&ai.Response{Text: "ok"})
	expect(t, a.do("POST", "/support/tickets/"+id+"/messages", user("u1", "t1"), map[string]any{"message": "two"}), http.StatusOK, "")
	w := a.do("POST", "/support/tickets/"+id+"/messages", user("u1", "t1"), map[string]any{"message": "three"})
	expect(t, w, http.StatusTooManyRequests, "")
	if w.Header().Get("Retry-After") == "" {
		t.Fatal("no Retry-After")
	}
	// Another user has their own count.
	a.openTicket(user("u2", "t1"))
}

func TestHTTP_Human(t *testing.T) {
	a := newApp(t)
	id := a.openTicket(user("u1", "t1"))
	w := a.do("POST", "/support/tickets/"+id+"/human", user("u1", "t1"), nil)
	expect(t, w, http.StatusOK, "")
	tk := decode(t, w)["ticket"].(map[string]any)
	if tk["mode"] != ModeLive || tk["target_panel"] != "super_admin" || tk["status"] != StatusEscalated {
		t.Fatalf("ticket: %v", tk)
	}
	// In live mode a user message gets no reply.
	w = a.do("POST", "/support/tickets/"+id+"/messages", user("u1", "t1"), map[string]any{"message": "hello?"})
	expect(t, w, http.StatusOK, "")
	if body := decode(t, w); body["reply"] != nil {
		t.Fatalf("reply: %v", body["reply"])
	}
}

func listIDs(t *testing.T, w *httptest.ResponseRecorder) []string {
	t.Helper()
	expect(t, w, http.StatusOK, "")
	var ids []string
	for _, tk := range decode(t, w)["tickets"].([]any) {
		ids = append(ids, tk.(map[string]any)["id"].(string))
	}
	return ids
}

func has(ids []string, id string) bool {
	for _, x := range ids {
		if x == id {
			return true
		}
	}
	return false
}

func TestHTTP_Staff(t *testing.T) {
	a := newApp(t)
	ctx := context.Background()
	id := a.openTicket(user("u1", "t1"))
	expect(t, a.do("POST", "/support/tickets/"+id+"/human", user("u1", "t1"), nil), http.StatusOK, "")
	aiID := a.openTicket(user("u1", "t1"))
	if err := a.store.CreateTicket(ctx, &Ticket{ID: "OLD", TenantID: "t1", UserKey: "u9", Mode: ModeLive, Status: StatusEscalated}); err != nil {
		t.Fatal(err)
	}

	sa := staff("super_admin", "")
	ids := listIDs(t, a.do("GET", "/support/staff/tickets", sa, nil))
	if !has(ids, id) || !has(ids, "OLD") || has(ids, aiID) {
		t.Fatalf("super_admin list: %v", ids)
	}
	// why it was handed over is for staff only
	if tk := decode(t, a.do("GET", "/support/staff/tickets/"+id, sa, nil))["ticket"].(map[string]any); tk["escalated_reason"] == nil {
		t.Fatalf("staff don't see why: %v", tk)
	}
	if tk := decode(t, a.do("GET", "/support/tickets/"+id, user("u1", "t1"), nil))["ticket"].(map[string]any); tk["escalated_reason"] != nil {
		t.Fatalf("the user sees the reason: %v", tk)
	}
	w := a.do("POST", "/support/staff/tickets/"+id+"/messages", sa, map[string]any{"message": "On it."})
	expect(t, w, http.StatusOK, "")
	if m := decode(t, w)["message"].(map[string]any); m["sender_type"] != "agent" || m["sender_name"] != "Sam" {
		t.Fatalf("message: %v", m)
	}
	expect(t, a.do("POST", "/support/staff/tickets/"+id+"/messages", sa, map[string]any{"message": " "}), http.StatusUnprocessableEntity, "empty_message")
	if tk, _ := a.store.GetTicket(ctx, id); tk.Messages[len(tk.Messages)-1].Content != "On it." || tk.Status != StatusPending {
		t.Fatalf("ticket after agent message: %+v", tk)
	}

	for _, other := range []map[string]string{staff("owner", ""), staff("super_admin", "t2")} {
		if ids := listIDs(t, a.do("GET", "/support/staff/tickets", other, nil)); has(ids, id) || has(ids, "OLD") {
			t.Errorf("%v lists: %v", other, ids)
		}
		expect(t, a.do("GET", "/support/staff/tickets/"+id, other, nil), http.StatusNotFound, "not_found")
		expect(t, a.do("POST", "/support/staff/tickets/"+id+"/messages", other, map[string]any{"message": "x"}), http.StatusNotFound, "not_found")
		expect(t, a.do("POST", "/support/staff/tickets/"+id+"/resolve", other, nil), http.StatusNotFound, "not_found")
	}
	if ids := listIDs(t, a.do("GET", "/support/staff/tickets", staff("super_admin", "t1"), nil)); !has(ids, id) {
		t.Fatalf("tenant staff list: %v", ids)
	}

	w = a.do("POST", "/support/staff/tickets/"+id+"/resolve", sa, map[string]any{"notes": "fixed"})
	expect(t, w, http.StatusOK, "")
	if s := decode(t, w)["ticket"].(map[string]any)["status"]; s != StatusResolved {
		t.Fatalf("status: %v", s)
	}
	// Resolve without a body.
	expect(t, a.do("POST", "/support/staff/tickets/OLD/resolve", sa, nil), http.StatusOK, "")

	b := newApp(t, appConfig{noStaff: true})
	w = b.do("GET", "/support/staff/tickets", sa, nil)
	if w.Code != http.StatusNotFound {
		t.Fatalf("staff routes without Options.Staff: %d", w.Code)
	}
}

func TestHTTP_Voice(t *testing.T) {
	disk := storage.NewMemoryDriver()
	a := newApp(t, appConfig{setup: func(svc *Service) {
		svc.SetSpeechProcessor(stubSpeech{text: "hello by voice", lang: "en"})
		svc.SetDisk(disk)
	}})
	id := a.openTicket(user("u1", "t1"))
	a.fake.Push(&ai.Response{Text: "heard you"})
	w := a.do("POST", "/support/tickets/"+id+"/voice", user("u1", "t1"), voiceBody(t, []byte("abc"), "audio/webm", "3.5"))
	expect(t, w, http.StatusOK, "")
	body := decode(t, w)
	msg := body["message"].(map[string]any)
	audioURL, _ := msg["audio_url"].(string)
	if !strings.HasPrefix(audioURL, "/support/recordings/REC-") || msg["content"] != "hello by voice" {
		t.Fatalf("message: %v", msg)
	}
	if body["reply"].(map[string]any)["content"] != "heard you" {
		t.Fatalf("reply: %v", body["reply"])
	}

	w = a.do("GET", audioURL, user("u1", "t1"), nil)
	expect(t, w, http.StatusOK, "")
	if w.Header().Get("Content-Type") != "audio/webm" || w.Body.String() != "abc" || w.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("recording: %v %q", w.Header(), w.Body.String())
	}
	expect(t, a.do("GET", audioURL, user("u2", "t1"), nil), http.StatusNotFound, "not_found")
	expect(t, a.do("POST", "/support/tickets/"+id+"/human", user("u1", "t1"), nil), http.StatusOK, "")
	expect(t, a.do("GET", audioURL, staff("super_admin", ""), nil), http.StatusOK, "")
	expect(t, a.do("GET", audioURL, staff("owner", ""), nil), http.StatusNotFound, "not_found")

	w = a.do("GET", "/support/tickets/"+id, user("u1", "t1"), nil)
	if s := w.Body.String(); strings.Contains(s, "audio_data") || strings.Contains(s, "audio_base64") || !strings.Contains(s, audioURL) {
		t.Fatalf("ticket JSON: %s", s)
	}

	expect(t, a.do("POST", "/support/tickets/"+id+"/voice", user("u1", "t1"), voiceBody(t, []byte("abc"), "audio/webm", "121")), http.StatusUnprocessableEntity, "recording_too_long")
	expect(t, a.do("POST", "/support/tickets/"+id+"/voice", user("u1", "t1"), voiceBody(t, []byte("abc"), "text/plain", "1")), http.StatusUnprocessableEntity, "not_audio")

	small := newApp(t, appConfig{opts: Options{MaxRecordingBytes: 2}, setup: func(svc *Service) {
		svc.SetSpeechProcessor(stubSpeech{text: "x", lang: "en"})
	}})
	sid := small.openTicket(user("u1", "t1"))
	expect(t, small.do("POST", "/support/tickets/"+sid+"/voice", user("u1", "t1"), voiceBody(t, []byte("abc"), "audio/webm", "1")), http.StatusRequestEntityTooLarge, "recording_too_large")
	expect(t, small.do("POST", "/support/tickets/"+sid+"/voice", user("u1", "t1"), voiceBody(t, bytes.Repeat([]byte("a"), 200<<10), "audio/webm", "1")), http.StatusRequestEntityTooLarge, "recording_too_large")

	none := newApp(t)
	nid := none.openTicket(user("u1", "t1"))
	w = none.do("POST", "/support/tickets/"+nid+"/voice", user("u1", "t1"), voiceBody(t, []byte("abc"), "audio/webm", "1"))
	expect(t, w, http.StatusServiceUnavailable, "voice_unavailable")
	if decode(t, w)["notice"] != noticeVoiceUnavailable("en") {
		t.Fatalf("notice: %v", decode(t, w)["notice"])
	}

	empty := newApp(t, appConfig{setup: func(svc *Service) { svc.SetSpeechProcessor(stubSpeech{text: " "}) }})
	eid := empty.openTicket(user("u1", "t1"))
	expect(t, empty.do("POST", "/support/tickets/"+eid+"/voice", user("u1", "t1"), voiceBody(t, []byte("abc"), "audio/webm", "1")), http.StatusUnprocessableEntity, "empty_transcript")
}

func TestHTTP_EventsAuthorize(t *testing.T) {
	a := newApp(t)
	own := a.openTicket(user("u1", "t1"))
	other := a.openTicket(user("u2", "t1"))

	expect(t, a.do("GET", "/support/events?channel="+TicketChannel(other), user("u1", "t1"), nil), http.StatusForbidden, "")
	expect(t, a.do("GET", "/support/events?channel=default", user("u1", "t1"), nil), http.StatusForbidden, "")
	expect(t, a.do("GET", "/support/events?channel=private-support.ticket.", user("u1", "t1"), nil), http.StatusForbidden, "")
	expect(t, a.do("GET", "/support/events", user("u1", "t1"), nil), http.StatusForbidden, "")

	srv := httptest.NewServer(a)
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+"/support/events?channel="+TicketChannel(own), nil)
	req.Header.Set("X-User", "u1")
	req.Header.Set("X-Tenant", "t1")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status %d", resp.StatusCode)
	}
	lines := bufio.NewScanner(resp.Body)
	waitFor := func(prefix string) string {
		t.Helper()
		for lines.Scan() {
			if strings.HasPrefix(lines.Text(), prefix) {
				return lines.Text()
			}
		}
		t.Fatalf("stream ended before %q: %v", prefix, lines.Err())
		return ""
	}
	waitFor("event: connected")

	a.fake.Push(&ai.Response{Text: "pong"})
	expect(t, a.do("POST", "/support/tickets/"+own+"/messages", user("u1", "t1"), map[string]any{"message": "ping"}), http.StatusOK, "")
	waitFor("event: message")
	if data := waitFor("data: "); !strings.Contains(data, `"ping"`) {
		t.Fatalf("data: %s", data)
	}
	waitFor("event: message")
	if data := waitFor("data: "); !strings.Contains(data, `"pong"`) {
		t.Fatalf("data: %s", data)
	}

	expect(t, a.do("POST", "/support/tickets/"+own+"/human", user("u1", "t1"), nil), http.StatusOK, "")
	waitFor("event: ticket")
	if data := waitFor("data: "); !strings.Contains(data, `"mode":"live"`) {
		t.Fatalf("data: %s", data)
	}

	// Resolving outside HTTP reaches listeners too.
	if err := a.svc.ResolveTicket(context.Background(), own, ""); err != nil {
		t.Fatal(err)
	}
	waitFor("event: ticket")
	if data := waitFor("data: "); !strings.Contains(data, `"status":"resolved"`) {
		t.Fatalf("data: %s", data)
	}

	// Writing again reopens the ticket in AI mode, and the stream says so.
	a.fake.Push(&ai.Response{Text: "welcome back"})
	expect(t, a.do("POST", "/support/tickets/"+own+"/messages", user("u1", "t1"), map[string]any{"message": "again"}), http.StatusOK, "")
	waitFor("event: ticket")
	if data := waitFor("data: "); !strings.Contains(data, `"mode":"ai"`) || !strings.Contains(data, `"status":"open"`) {
		t.Fatalf("data: %s", data)
	}
	cancel()
}

func TestHTTP_EventsStaff(t *testing.T) {
	a := newApp(t)
	id := a.openTicket(user("u1", "t1"))
	expect(t, a.do("GET", "/support/events?channel="+TicketChannel(id), staff("owner", ""), nil), http.StatusForbidden, "")
	expect(t, a.do("GET", "/support/events?channel="+TicketChannel(id), staff("super_admin", "t2"), nil), http.StatusForbidden, "")
}

func TestMount_RequiresUser(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("Mount did not panic without Options.User")
		}
	}()
	Mount(router.New(), "/support", NewService(NewMemorySupportStore()), Options{})
}

func TestTicketChannel(t *testing.T) {
	if got := TicketChannel("TKT-1"); got != "private-support.ticket.TKT-1" {
		t.Fatalf("got %q", got)
	}
}

func TestHTTP_StaffOnlyReachHandedOffTickets(t *testing.T) {
	a := newApp(t, appConfig{setup: func(svc *Service) {
		svc.SetSpeechProcessor(stubSpeech{text: "hello by voice", lang: "en"})
		svc.SetDisk(storage.NewMemoryDriver())
	}})
	u := user("u1", "t1")
	sa := staff("super_admin", "")
	id := a.openTicket(u)
	a.fake.Push(&ai.Response{Text: "ok"})
	w := a.do("POST", "/support/tickets/"+id+"/voice", u, voiceBody(t, []byte("abc"), "audio/webm", "1"))
	expect(t, w, http.StatusOK, "")
	audioURL := decode(t, w)["message"].(map[string]any)["audio_url"].(string)

	// Never handed off: private to its user.
	expect(t, a.do("GET", "/support/staff/tickets/"+id, sa, nil), http.StatusNotFound, "not_found")
	expect(t, a.do("POST", "/support/staff/tickets/"+id+"/messages", sa, map[string]any{"message": "x"}), http.StatusNotFound, "not_found")
	expect(t, a.do("POST", "/support/staff/tickets/"+id+"/resolve", sa, nil), http.StatusNotFound, "not_found")
	expect(t, a.do("GET", audioURL, sa, nil), http.StatusNotFound, "not_found")
	expect(t, a.do("GET", "/support/events?channel="+TicketChannel(id), sa, nil), http.StatusForbidden, "")
	if tk, _ := a.store.GetTicket(context.Background(), id); tk.Status != StatusOpen || len(tk.Messages) != 4 {
		t.Fatalf("staff changed a private ticket: status=%s messages=%d", tk.Status, len(tk.Messages))
	}

	// Handed off, resolved, then reopened by the user in AI mode.
	expect(t, a.do("POST", "/support/tickets/"+id+"/human", u, nil), http.StatusOK, "")
	expect(t, a.do("POST", "/support/staff/tickets/"+id+"/resolve", sa, nil), http.StatusOK, "")
	a.fake.Push(&ai.Response{Text: "back"})
	expect(t, a.do("POST", "/support/tickets/"+id+"/messages", u, map[string]any{"message": "again"}), http.StatusOK, "")
	if tk, _ := a.store.GetTicket(context.Background(), id); tk.Mode != ModeAI || tk.EscalatedAt == nil {
		t.Fatalf("ticket not reopened in AI mode: mode=%s escalated=%v", tk.Mode, tk.EscalatedAt)
	}
	expect(t, a.do("GET", "/support/staff/tickets/"+id, sa, nil), http.StatusOK, "")
	expect(t, a.do("GET", audioURL, sa, nil), http.StatusOK, "")
	// Staff may read it, but not write to it while the AI has it.
	expect(t, a.do("POST", "/support/staff/tickets/"+id+"/messages", sa, map[string]any{"message": "still here"}), http.StatusConflict, "not_live")
	if ids := listIDs(t, a.do("GET", "/support/staff/tickets", sa, nil)); has(ids, id) {
		t.Fatalf("AI-mode ticket listed: %v", ids)
	}
	expect(t, a.do("POST", "/support/staff/tickets/"+id+"/resolve", sa, nil), http.StatusConflict, "not_live")
	if tk, _ := a.store.GetTicket(context.Background(), id); tk.Status != StatusOpen || tk.Messages[len(tk.Messages)-1].SenderType == "agent" {
		t.Fatalf("staff wrote to an AI-mode ticket: status=%s", tk.Status)
	}
}

func TestHTTP_NonASCIISubjectIsValidUTF8(t *testing.T) {
	a := newApp(t)
	a.fake.Push(&ai.Response{Text: "ok"})
	w := a.do("POST", "/support/tickets", user("u1", "t1"), map[string]any{"message": strings.Repeat("ස", 60), "language": "si"})
	expect(t, w, http.StatusCreated, "")
	// The JSON encoder would hide invalid bytes, so read the stored ticket.
	id := decode(t, w)["ticket"].(map[string]any)["id"].(string)
	tk, err := a.store.GetTicket(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	if !utf8.ValidString(tk.Subject) {
		t.Fatalf("subject is not valid UTF-8: %q", tk.Subject)
	}
}

// listFailStore fails ListTickets.
type listFailStore struct{ *MemorySupportStore }

func (listFailStore) ListTickets(context.Context, TicketFilter) ([]*Ticket, error) {
	return nil, errors.New("db: connection refused")
}

func TestHTTP_ServerErrorIsReported(t *testing.T) {
	var got []*ErrorEvent
	a := newApp(t, appConfig{
		wrap: func(m *MemorySupportStore) Store { return listFailStore{m} },
		setup: func(svc *Service) {
			svc.OnEvent(func(e any) {
				if ev, ok := e.(*ErrorEvent); ok {
					got = append(got, ev)
				}
			})
		},
	})
	expect(t, a.do("GET", "/support/tickets", user("u1", "t1"), nil), http.StatusInternalServerError, "server_error")
	if len(got) != 1 || got[0].Op != "http" || got[0].Err == nil || !strings.Contains(got[0].Err.Error(), "connection refused") {
		t.Fatalf("error events: %+v", got)
	}
}

// getFailStore fails GetTicket like a dropped database connection while
// fail is set.
type getFailStore struct {
	*MemorySupportStore
	fail *bool
}

func (s getFailStore) GetTicket(ctx context.Context, id string) (*Ticket, error) {
	if *s.fail {
		return nil, errors.New("db: connection refused")
	}
	return s.MemorySupportStore.GetTicket(ctx, id)
}

// A store error is not "not found": app clients give up on 404/403, so a
// passing outage must answer 500/503 and they retry.
func TestHTTP_StoreErrorIsNotNotFound(t *testing.T) {
	fail := false
	a := newApp(t, appConfig{wrap: func(m *MemorySupportStore) Store { return getFailStore{m, &fail} }})
	id := a.openTicket(user("u1", "t1"))
	fail = true
	expect(t, a.do("GET", "/support/tickets/"+id, user("u1", "t1"), nil), http.StatusInternalServerError, "server_error")
	expect(t, a.do("GET", "/support/events?channel="+TicketChannel(id), user("u1", "t1"), nil), http.StatusServiceUnavailable, "unavailable")
	fail = false
	expect(t, a.do("GET", "/support/tickets/missing", user("u1", "t1"), nil), http.StatusNotFound, "not_found")
	expect(t, a.do("GET", "/support/events?channel="+TicketChannel("missing"), user("u1", "t1"), nil), http.StatusForbidden, "")
}

func TestHTTP_ErrorEventNotBroadcast(t *testing.T) {
	hub := broadcast.NewHub()
	a := newApp(t, appConfig{opts: Options{Hub: hub}})
	id := a.openTicket(user("u1", "t1"))
	ch, stop := hub.Subscribe(TicketChannel(id))
	defer stop()
	a.svc.reportError(id, "provider", errors.New("boom"))
	select {
	case m := <-ch:
		t.Fatalf("broadcast: %+v", m)
	case <-time.After(50 * time.Millisecond):
	}
}

func TestHTTP_ReopenRestoresTicketState(t *testing.T) {
	hub := broadcast.NewHub()
	a := newApp(t, appConfig{opts: Options{Hub: hub}})
	u := user("u1", "t1")
	id := a.openTicket(u)
	expect(t, a.do("POST", "/support/tickets/"+id+"/human", u, nil), http.StatusOK, "")
	expect(t, a.do("POST", "/support/staff/tickets/"+id+"/resolve", staff("super_admin", ""), nil), http.StatusOK, "")

	ch, stop := hub.Subscribe(TicketChannel(id))
	defer stop()
	a.fake.Push(&ai.Response{Text: "back"})
	w := a.do("POST", "/support/tickets/"+id+"/messages", u, map[string]any{"message": "again"})
	expect(t, w, http.StatusOK, "")
	tk, _ := decode(t, w)["ticket"].(map[string]any)
	if tk["mode"] != ModeAI || tk["status"] != StatusOpen {
		t.Fatalf("response ticket: %v", tk)
	}
	sawTicket := false
	for len(ch) > 0 {
		m := <-ch
		if m.Event == "ticket" && m.Data["mode"] == ModeAI && m.Data["status"] == StatusOpen {
			sawTicket = true
		}
	}
	if !sawTicket {
		t.Fatal("no ticket event on reopen")
	}
}

func TestHTTP_VoiceResponseCarriesTicketAndRecordingID(t *testing.T) {
	a := newApp(t, appConfig{setup: func(svc *Service) {
		svc.SetSpeechProcessor(stubSpeech{text: "hello by voice", lang: "en"})
	}})
	id := a.openTicket(user("u1", "t1"))
	a.fake.Push(&ai.Response{Text: "heard you"})
	w := a.do("POST", "/support/tickets/"+id+"/voice", user("u1", "t1"), voiceBody(t, []byte("abcdef"), "audio/webm", "1"))
	expect(t, w, http.StatusOK, "")
	body := decode(t, w)
	msg := body["message"].(map[string]any)
	recID, _ := msg["recording_id"].(string)
	if !strings.HasPrefix(recID, "REC-") || msg["audio_url"] != "/support/recordings/"+recID {
		t.Fatalf("message: %v", msg)
	}
	if tk, _ := body["ticket"].(map[string]any); tk["mode"] != ModeAI || tk["status"] != StatusOpen {
		t.Fatalf("ticket: %v", body["ticket"])
	}

	// Range requests work, so browsers can seek.
	req := httptest.NewRequest("GET", "/support/recordings/"+recID, nil)
	req.Header.Set("X-User", "u1")
	req.Header.Set("X-Tenant", "t1")
	req.Header.Set("Range", "bytes=0-1")
	rw := httptest.NewRecorder()
	a.ServeHTTP(rw, req)
	if rw.Code != http.StatusPartialContent || rw.Body.String() != "ab" {
		t.Fatalf("range: %d %q", rw.Code, rw.Body.String())
	}
	if rw.Header().Get("Content-Type") != "audio/webm" || rw.Header().Get("X-Content-Type-Options") != "nosniff" || rw.Header().Get("Cache-Control") != "private, no-store" {
		t.Fatalf("headers: %v", rw.Header())
	}
}

func TestHTTP_HumanIsIdempotentAndThrottled(t *testing.T) {
	var escalations int
	a := newApp(t, appConfig{opts: Options{MessagesPerMinute: 3}, setup: func(svc *Service) {
		svc.OnEvent(func(e any) {
			if _, ok := e.(*TicketEscalatedEvent); ok {
				escalations++
			}
		})
	}})
	u := user("u1", "t1")
	// Three requests share the message bucket: open, then two hand-offs.
	id := a.openTicket(u)
	expect(t, a.do("POST", "/support/tickets/"+id+"/human", u, nil), http.StatusOK, "")
	expect(t, a.do("POST", "/support/tickets/"+id+"/human", u, nil), http.StatusOK, "")
	expect(t, a.do("POST", "/support/tickets/"+id+"/human", u, nil), http.StatusTooManyRequests, "")
	if escalations != 1 {
		t.Fatalf("escalations: %d", escalations)
	}
}

func TestHTTP_RateLimitPerTenant(t *testing.T) {
	a := newApp(t, appConfig{opts: Options{MessagesPerMinute: 1}})
	a.openTicket(user("u1", "t1"))
	expect(t, a.do("POST", "/support/tickets", user("u1", "t1"), map[string]any{"message": "again"}), http.StatusTooManyRequests, "")
	// The same user key in another tenant has its own bucket.
	a.openTicket(user("u1", "t2"))
}

func TestWalkInAnswers(t *testing.T) {
	g := &fakeGuide{}
	a := newApp(t, appConfig{setup: func(svc *Service) { svc.SetGuide(g) }})
	walkOf := func(w map[string]any) (map[string]any, bool) {
		v, ok := w["walk"]
		if !ok {
			return nil, false
		}
		return v.(map[string]any), true
	}

	a.fake.Push(&ai.Response{Text: "hi"})
	w := a.do("POST", "/support/tickets", user("u1", "t1"), map[string]any{"message": "hello"})
	expect(t, w, http.StatusCreated, "")
	if _, ok := walkOf(decode(t, w)); ok {
		t.Fatalf("walk without an active walk: %s", w.Body)
	}
	id := decode(t, w)["ticket"].(map[string]any)["id"].(string)

	for _, state := range []string{"active", "paused"} {
		g.active = &GuideWalk{ID: "W1", Rev: 3, Screen: "products.create", Title: "New product", Path: "/products/new", Mode: "do", State: state}
		a.fake.Push(&ai.Response{Text: "ok"})
		w = a.do("POST", "/support/tickets/"+id+"/messages", user("u1", "t1"), map[string]any{"message": "go"})
		expect(t, w, http.StatusOK, "")
		wk, ok := walkOf(decode(t, w))
		if !ok || wk["id"] != "W1" || wk["rev"] != float64(3) || wk["screen"] != "products.create" ||
			wk["path"] != "/products/new" || wk["mode"] != "do" || wk["state"] != state || wk["title"] != "New product" {
			t.Fatalf("%s walk: %s", state, w.Body)
		}
	}

	g.active = &GuideWalk{ID: "W1", State: "done"}
	a.fake.Push(&ai.Response{Text: "ok"})
	w = a.do("POST", "/support/tickets/"+id+"/messages", user("u1", "t1"), map[string]any{"message": "go"})
	if _, ok := walkOf(decode(t, w)); ok {
		t.Fatalf("walk in state done: %s", w.Body)
	}

	// The create route too.
	g.active = &GuideWalk{ID: "W2", State: "active"}
	a.fake.Push(&ai.Response{Text: "ok"})
	w = a.do("POST", "/support/tickets", user("u2", "t1"), map[string]any{"message": "hello"})
	expect(t, w, http.StatusCreated, "")
	if wk, ok := walkOf(decode(t, w)); !ok || wk["id"] != "W2" {
		t.Fatalf("create walk: %s", w.Body)
	}

	// The voice route.
	va := newApp(t, appConfig{setup: func(svc *Service) {
		svc.SetSpeechProcessor(stubSpeech{text: "hello by voice", lang: "en"})
		svc.SetDisk(storage.NewMemoryDriver())
		svc.SetGuide(g)
	}})
	vid := va.openTicket(user("u1", "t1"))
	g.active = &GuideWalk{ID: "W3", State: "paused"}
	va.fake.Push(&ai.Response{Text: "ok"})
	w = va.do("POST", "/support/tickets/"+vid+"/voice", user("u1", "t1"), voiceBody(t, []byte("abc"), "audio/webm", "3.5"))
	expect(t, w, http.StatusOK, "")
	if wk, ok := walkOf(decode(t, w)); !ok || wk["id"] != "W3" {
		t.Fatalf("voice walk: %s", w.Body)
	}
}

func TestWalkInAnswersNoGuide(t *testing.T) {
	a := newApp(t)
	a.fake.Push(&ai.Response{Text: "hi"})
	w := a.do("POST", "/support/tickets", user("u1", "t1"), map[string]any{"message": "hello"})
	expect(t, w, http.StatusCreated, "")
	if _, ok := decode(t, w)["walk"]; ok {
		t.Fatalf("walk with no guide: %s", w.Body)
	}
}

func TestWalkInAnswersActiveWalkError(t *testing.T) {
	g := &fakeGuide{active: &GuideWalk{ID: "W1", State: "active"}, activeEr: errors.New("db down")}
	a := newApp(t, appConfig{setup: func(svc *Service) { svc.SetGuide(g) }})
	var mu sync.Mutex
	var events []any
	a.svc.OnEvent(func(e any) { mu.Lock(); events = append(events, e); mu.Unlock() })
	a.fake.Push(&ai.Response{Text: "hi"})
	w := a.do("POST", "/support/tickets", user("u1", "t1"), map[string]any{"message": "hello"})
	expect(t, w, http.StatusCreated, "")
	if _, ok := decode(t, w)["walk"]; ok {
		t.Fatalf("walk despite error: %s", w.Body)
	}
	mu.Lock()
	defer mu.Unlock()
	if !hasEvent[*ErrorEvent](events) {
		t.Fatalf("no ErrorEvent: %v", events)
	}
}

func TestHTTP_Config(t *testing.T) {
	a := newApp(t)
	expect(t, a.do("GET", "/support/config", nil, nil), http.StatusUnauthorized, "unauthenticated")

	w := a.do("GET", "/support/config", user("u1", "t1"), nil)
	expect(t, w, http.StatusOK, "")
	if cc := w.Header().Get("Cache-Control"); cc != "private, no-store" {
		t.Fatalf("Cache-Control %q", cc)
	}
	body := decode(t, w)
	want := map[string]any{"max_message_len": float64(4000), "max_recording_bytes": float64(10485760), "max_recording_seconds": float64(120), "voice": false, "requests": false}
	if len(body) != len(want) {
		t.Fatalf("config keys: %v", body)
	}
	for k, v := range want {
		if body[k] != v {
			t.Fatalf("%s = %v, want %v (body %v)", k, body[k], v, body)
		}
	}

	a = newApp(t, appConfig{opts: Options{MaxMessageLen: 50, MaxRecordingBytes: 1000, MaxRecordingSeconds: 30}})
	body = decode(t, a.do("GET", "/support/config", user("u1", "t1"), nil))
	if body["max_message_len"] != float64(50) || body["max_recording_bytes"] != float64(1000) || body["max_recording_seconds"] != float64(30) {
		t.Fatalf("custom config: %v", body)
	}

	a = newApp(t, appConfig{setup: func(svc *Service) {
		sp := NewDefaultSpeechProcessor()
		sp.SetCustomHandler(func(context.Context, []byte, string, string) (string, string, string, error) {
			return "hi", "hi", "en", nil
		})
		svc.SetSpeechProcessor(sp)
	}})
	if v := decode(t, a.do("GET", "/support/config", user("u1", "t1"), nil))["voice"]; v != true {
		t.Fatalf("voice = %v, want true", v)
	}
}

// twoMounts mounts one service at /support and /api/support on one hub; the
// second mount has SkipBroadcast set to skip.
func twoMounts(t *testing.T, skip bool) (*testApp, *broadcast.Hub) {
	t.Helper()
	_ = ratelimit.Clear()
	t.Cleanup(func() { _ = ratelimit.Clear() })
	store := NewMemorySupportStore()
	svc := NewService(store, NewKnowledgeBase())
	fake := ai.NewFake()
	svc.SetProvider(fake)
	hub := broadcast.NewHub()
	userFn := func(c *gcontext.Context) (*Identity, error) {
		if c.Header("X-User") == "" {
			return nil, errors.New("no user")
		}
		return &Identity{UserKey: c.Header("X-User"), TenantID: c.Header("X-Tenant")}, nil
	}
	r := router.New()
	Mount(r, "/support", svc, Options{User: userFn, Hub: hub})
	Mount(r, "/api/support", svc, Options{User: userFn, Hub: hub, SkipBroadcast: skip})
	return &testApp{t: t, r: r, svc: svc, store: store, fake: fake}, hub
}

// countMessageEvents counts the "message" events one sent message
// broadcasts. It relies on Hub.Broadcast handing events to subscribers
// before the request returns (buffered channels, no goroutine), so the
// 50 ms quiet period only has to cover a duplicate, never a slow first event.
func countMessageEvents(t *testing.T, a *testApp, hub *broadcast.Hub) int {
	t.Helper()
	a.fake.Push(&ai.Response{Text: "Hello!"})
	w := a.do("POST", "/api/support/tickets", user("u1", "t1"), map[string]any{"message": "Hi there"})
	expect(t, w, http.StatusCreated, "")
	id := decode(t, w)["ticket"].(map[string]any)["id"].(string)

	ch, stop := hub.Subscribe(TicketChannel(id))
	defer stop()
	a.fake.Push(&ai.Response{Text: "Sure."})
	expect(t, a.do("POST", "/api/support/tickets/"+id+"/messages", user("u1", "t1"), map[string]any{"message": "One more"}), http.StatusOK, "")
	n := 0
	for {
		select {
		case m := <-ch:
			if m.Event == "message" {
				n++
			}
		case <-time.After(50 * time.Millisecond):
			return n
		}
	}
}

func TestMount_SkipBroadcast(t *testing.T) {
	a, hub := twoMounts(t, true)
	if n := countMessageEvents(t, a, hub); n != 2 {
		t.Fatalf("with SkipBroadcast: %d message events, want 2 (user + reply)", n)
	}
	// Without it every mount broadcasts every event: the old behaviour.
	a, hub = twoMounts(t, false)
	if n := countMessageEvents(t, a, hub); n != 4 {
		t.Fatalf("without SkipBroadcast: %d message events, want 4", n)
	}
}
