package support

import (
	"bufio"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/goccy/go-json"

	"github.com/hmmdlthf/golaravel/pkg/ai"
)

type liveEvent struct {
	name string
	data map[string]any
}

func parseLive(t *testing.T, body string) []liveEvent {
	t.Helper()
	var out []liveEvent
	for _, block := range strings.Split(strings.TrimSpace(body), "\n\n") {
		if strings.HasPrefix(block, ":") {
			continue
		}
		name, data, ok := strings.Cut(block, "\n")
		if !ok {
			t.Fatalf("event %q", block)
		}
		e := liveEvent{name: strings.TrimPrefix(name, "event: ")}
		if err := json.Unmarshal([]byte(strings.TrimPrefix(data, "data: ")), &e.data); err != nil {
			t.Fatalf("event %q: %v", block, err)
		}
		out = append(out, e)
	}
	return out
}

// script writes events as one line each, for comparing.
func script(events []liveEvent) string {
	var out []string
	for _, e := range events {
		switch e.name {
		case "step":
			out = append(out, "step "+e.data["kind"].(string)+": "+e.data["label"].(string))
		case "text":
			out = append(out, "text "+e.data["text"].(string))
		default:
			out = append(out, e.name)
		}
	}
	return strings.Join(out, "\n")
}

func liveUser(key, tenant string) map[string]string {
	h := user(key, tenant)
	h["Accept"] = "text/event-stream"
	return h
}

type titledGuide struct {
	*fakeGuide
	catalog []GuideScreen
}

func (g titledGuide) Catalog(context.Context, *Ticket) []GuideScreen { return g.catalog }
func (g titledGuide) ScreenDetails(context.Context, *Ticket, string) (string, error) {
	return "columns: name", nil
}

func TestLive_NewConversationReportsStepsAndText(t *testing.T) {
	a := newApp(t)
	a.svc.SetGuide(titledGuide{&fakeGuide{screens: []GuideScreen{{Key: "students", Title: "Students"}}}, []GuideScreen{{Key: "students", Title: "Students"}}})
	looking := call("find_screen", map[string]any{"query": "students"})
	looking.Text = "Let me look."
	a.fake.Push(looking)
	a.fake.Push(call("screen_details", map[string]any{"screen": "students"}))
	a.fake.Push(call("screen_details", map[string]any{"screen": "made up"}))
	a.fake.Push(text("Open Students."))

	w := a.do("POST", "/support/tickets", liveUser("u1", "t1"), map[string]any{"message": "Where are the students?"})
	expect(t, w, http.StatusOK, "")
	if ct := w.Header().Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("content type %q", ct)
	}
	events := parseLive(t, w.Body.String())
	want := `message
step thinking: Thinking
text Let 
text me 
text look.
step search: Looking for the right screen
clear
step thinking: Thinking
step screen: Reading the Students screen
step thinking: Thinking
step screen: Reading a screen
step thinking: Thinking
text Open 
text Students.
done`
	if got := script(events); got != want {
		t.Fatalf("events:\n%s\nwant:\n%s", got, want)
	}
	first, last := events[0].data, events[len(events)-1].data
	id := first["ticket"].(map[string]any)["id"]
	if id == "" || last["ticket"].(map[string]any)["id"] != id {
		t.Fatalf("ticket ids: %v, %v", id, last["ticket"])
	}
	if c := first["message"].(map[string]any)["content"]; c != "Where are the students?" {
		t.Fatalf("first message: %v", c)
	}
	if c := last["reply"].(map[string]any)["content"]; c != "Open Students." {
		t.Fatalf("reply: %v", c)
	}
}

func TestLive_LabelsInTheUsersLanguage(t *testing.T) {
	for kind, labels := range stepLabels {
		for lang := range SupportedLanguages {
			if labels[lang] == "" {
				t.Errorf("step %q has no label in %q", kind, lang)
			}
		}
	}
	a := newApp(t)
	a.fake.Push(text("Hallo"))
	w := a.do("POST", "/support/tickets", liveUser("u1", ""), map[string]any{"message": "Hallo", "language": "de"})
	if got := script(parseLive(t, w.Body.String())); !strings.Contains(got, "step thinking: Denkt nach") {
		t.Fatal(got)
	}
}

func TestLive_OtherClientsStillGetJSON(t *testing.T) {
	a := newApp(t)
	id := a.openTicket(user("u1", ""))
	a.fake.Push(text("Sure."))
	w := a.do("POST", "/support/tickets/"+id+"/messages", user("u1", ""), map[string]any{"message": "And then?"})
	expect(t, w, http.StatusOK, "")
	if c := decode(t, w)["reply"].(map[string]any)["content"]; c != "Sure." {
		t.Fatal(c)
	}
}

func TestLive_RefusedRequestKeepsItsStatus(t *testing.T) {
	a := newApp(t)
	expect(t, a.do("POST", "/support/tickets", liveUser("u1", ""), map[string]any{"message": " "}), http.StatusUnprocessableEntity, "empty_message")
	expect(t, a.do("POST", "/support/tickets/nope/messages", liveUser("u1", ""), map[string]any{"message": "x"}), http.StatusNotFound, "not_found")
}

func TestLive_FailedTurnEndsWithTheNotice(t *testing.T) {
	a := newApp(t)
	a.fake.FailNext(errors.New("down"))
	w := a.do("POST", "/support/tickets", liveUser("u1", ""), map[string]any{"message": "Hi"})
	events := parseLive(t, w.Body.String())
	last := events[len(events)-1]
	if last.name != "done" || last.data["reply"].(map[string]any)["sender_type"] != "system" {
		t.Fatalf("last event: %+v", last)
	}
}

// brokenAfterMessage fails to store anything but the user's message.
type brokenAfterMessage struct{ Store }

func (s brokenAfterMessage) AddMessage(ctx context.Context, id string, m *SupportMessage) error {
	if m.SenderType != "user" {
		return errors.New("disk full")
	}
	return s.Store.AddMessage(ctx, id, m)
}

func TestLive_ErrorAfterTheStartIsAnEvent(t *testing.T) {
	a := newApp(t, appConfig{wrap: func(m *MemorySupportStore) Store { return brokenAfterMessage{m} }})
	a.fake.Push(text("Hi"))
	w := a.do("POST", "/support/tickets", liveUser("u1", ""), map[string]any{"message": "Hi"})
	events := parseLive(t, w.Body.String())
	if last := events[len(events)-1]; last.name != "error" || last.data["error"] != "server_error" {
		t.Fatalf("last event: %+v", last)
	}
}

// slowProvider writes some text and then waits until it is told to go on.
type slowProvider struct {
	before string
	goOn   chan struct{}
}

func (p slowProvider) Complete(ctx context.Context, req ai.Request) (*ai.Response, error) {
	return p.Stream(ctx, req, func(string) {})
}

func (p slowProvider) Stream(ctx context.Context, _ ai.Request, onText func(string)) (*ai.Response, error) {
	if p.before != "" {
		onText(p.before)
	}
	select {
	case <-ctx.Done():
		return &ai.Response{Usage: ai.Usage{InputTokens: 70}}, ctx.Err()
	case <-p.goOn:
		onText(" the rest.")
		return &ai.Response{Text: p.before + " the rest."}, nil
	}
}

// startLive opens a conversation on a real server and reads its events up to
// the first one named until.
func startLive(t *testing.T, srv *httptest.Server, until string) (ticketID string, body *bufio.Reader, hangUp func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	req, _ := http.NewRequestWithContext(ctx, "POST", srv.URL+"/support/tickets", strings.NewReader(`{"message":"Tell me all"}`))
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("X-User", "u1")
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cancel(); res.Body.Close() })
	body = bufio.NewReader(res.Body)
	for {
		block := ""
		for !strings.HasSuffix(block, "\n\n") {
			line, err := body.ReadString('\n')
			if err != nil {
				t.Fatalf("stream ended before %q: %v", until, err)
			}
			block += line
		}
		e := parseLive(t, block)[0]
		if e.name == "message" {
			ticketID = e.data["ticket"].(map[string]any)["id"].(string)
		}
		if e.name == until {
			return ticketID, body, cancel
		}
	}
}

func contents(tk *Ticket) string {
	var out []string
	for _, m := range tk.Messages {
		out = append(out, m.SenderType+": "+m.Content)
	}
	return strings.Join(out, "\n")
}

func TestLive_StopKeepsWhatWasWritten(t *testing.T) {
	for _, tc := range []struct{ before, until, want string }{
		{"Half an", "text", "user: Tell me all\nai: Half an\nsystem: You stopped this answer."},
		{"", "step", "user: Tell me all\nsystem: You stopped this answer."},
	} {
		a := newApp(t)
		budget := ai.NewMemoryBudget(ai.FixedLimit(1000))
		a.svc.SetBudget(budget)
		a.svc.SetProvider(slowProvider{before: tc.before, goOn: make(chan struct{})})
		srv := httptest.NewServer(a)
		id, body, _ := startLive(t, srv, tc.until)

		w := a.do("POST", "/support/tickets/"+id+"/stop", user("u2", ""), nil)
		if decode(t, w)["stopped"] != false {
			t.Fatal("another user stopped it")
		}
		w = a.do("POST", "/support/tickets/"+id+"/stop", user("u1", ""), nil)
		if decode(t, w)["stopped"] != true {
			t.Fatal("not stopped")
		}
		rest := new(strings.Builder)
		_, _ = body.WriteTo(rest)
		events := parseLive(t, rest.String())
		if last := events[len(events)-1]; last.name != "done" {
			t.Fatalf("last event: %+v", last)
		}
		if got := contents(ticket(t, a.store, id)); got != tc.want {
			t.Errorf("stored:\n%s\nwant:\n%s", got, tc.want)
		}
		if used, _ := budget.Used(context.Background(), "app"); used != 70 {
			t.Errorf("used %d tokens, want the 70 of the stopped reply", used)
		}
		if w = a.do("POST", "/support/tickets/"+id+"/stop", user("u1", ""), nil); decode(t, w)["stopped"] != false {
			t.Error("stopped a reply that was over")
		}
		srv.Close()
	}
}

func TestLive_ReplyIsFinishedWhenTheUserLeaves(t *testing.T) {
	a := newApp(t)
	goOn := make(chan struct{})
	a.svc.SetProvider(slowProvider{before: "First", goOn: goOn})
	srv := httptest.NewServer(a)
	defer srv.Close()
	replies := make(chan string, 1)
	a.svc.OnEvent(func(e any) {
		if m, ok := e.(*MessageAddedEvent); ok && m.Message.SenderType != "user" {
			replies <- m.Message.Content
		}
	})
	_, _, hangUp := startLive(t, srv, "text")
	hangUp()
	time.Sleep(50 * time.Millisecond) // let the server notice
	close(goOn)
	select {
	case got := <-replies:
		if got != "First the rest." {
			t.Fatalf("stored %q", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the reply was never stored")
	}
}

func TestLive_OutlastsTheServersWriteTimeout(t *testing.T) {
	a := newApp(t)
	goOn := make(chan struct{})
	a.svc.SetProvider(slowProvider{before: "First", goOn: goOn})
	srv := httptest.NewUnstartedServer(a)
	srv.Config.WriteTimeout = 200 * time.Millisecond
	srv.Start()
	defer srv.Close()
	_, body, _ := startLive(t, srv, "text")
	time.Sleep(400 * time.Millisecond)
	close(goOn)
	rest := new(strings.Builder)
	_, _ = body.WriteTo(rest)
	if events := parseLive(t, rest.String()); events[len(events)-1].name != "done" {
		t.Fatalf("rest: %q", rest)
	}
}
