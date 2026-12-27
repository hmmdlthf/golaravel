package support

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/goccy/go-json"

	"github.com/hmmdlthf/golaravel/pkg/ai"
	"github.com/hmmdlthf/golaravel/pkg/broadcast"
	gcontext "github.com/hmmdlthf/golaravel/pkg/context"
	"github.com/hmmdlthf/golaravel/pkg/ratelimit"
	"github.com/hmmdlthf/golaravel/pkg/router"
)

// payers is an ai.Budget that remembers who paid.
type payers struct {
	spent map[string]int
	empty map[string]bool
}

func (p *payers) Allow(_ context.Context, key string) error {
	if p.empty[key] {
		return ai.ErrOverBudget
	}
	return nil
}

func (p *payers) Spend(_ context.Context, key string, u ai.Usage) error {
	p.spent[key] += u.Total()
	return nil
}

type visitorApp struct {
	*testApp
	pay   *payers
	sites map[string]*VisitorSite // by host
}

func newVisitorApp(t *testing.T, o VisitorOptions) *visitorApp {
	t.Helper()
	_ = ratelimit.Clear()
	t.Cleanup(func() { _ = ratelimit.Clear() })
	store := NewMemorySupportStore()
	svc := NewVisitorService(store)
	fake := ai.NewFake()
	svc.SetProvider(fake)
	pay := &payers{spent: map[string]int{}, empty: map[string]bool{}}
	a := &visitorApp{pay: pay, sites: map[string]*VisitorSite{
		"tea.test":  {ID: "tea", Name: "Tea House", About: "We sell Ceylon tea.", Budget: pay, Panel: "app"},
		"cake.test": {ID: "cake", Name: "Cake Shop", Budget: pay, Account: "cake-owner", Panel: "app"},
	}}
	o.Site = func(c *gcontext.Context) (*VisitorSite, error) { return a.sites[c.Request.Host], nil }
	o.Hub = broadcast.NewHub()
	r := router.New()
	MountVisitors(r, "/chat", svc, o)
	a.testApp = &testApp{t: t, r: r, svc: svc, store: store, fake: fake}
	return a
}

type browser struct {
	a      *visitorApp
	host   string
	ip     string
	cookie string
	header map[string]string
}

func (a *visitorApp) browser(host, ip string) *browser { return &browser{a: a, host: host, ip: ip} }

func (b *browser) do(method, path string, body any) *httptest.ResponseRecorder {
	b.a.t.Helper()
	data := ""
	if body != nil {
		raw, _ := json.Marshal(body)
		data = string(raw)
	}
	req := httptest.NewRequest(method, "/chat"+path, strings.NewReader(data))
	req.Host, req.RemoteAddr = b.host, b.ip+":999"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	if b.cookie != "" {
		req.Header.Set("Cookie", b.cookie)
	}
	for k, v := range b.header {
		if v == "" {
			req.Header.Del(k)
		} else {
			req.Header.Set(k, v)
		}
	}
	w := httptest.NewRecorder()
	b.a.ServeHTTP(w, req)
	for _, c := range w.Result().Cookies() {
		if c.Name == VisitorCookie {
			if !c.HttpOnly || c.SameSite != http.SameSiteLaxMode {
				b.a.t.Errorf("the cookie is not protected: %+v", c)
			}
			b.cookie = c.Name + "=" + c.Value
		}
	}
	return w
}

// start begins a conversation and returns its ID.
func (b *browser) start(text string) string {
	b.a.t.Helper()
	b.a.fake.Push(&ai.Response{Text: "Hello!", Usage: ai.Usage{InputTokens: 10, OutputTokens: 5}})
	w := b.do("POST", "/tickets", map[string]any{"message": text})
	expect(b.a.t, w, http.StatusCreated, "")
	return decode(b.a.t, w)["ticket"].(map[string]any)["id"].(string)
}

func (b *browser) say(id, text string) *httptest.ResponseRecorder {
	b.a.t.Helper()
	b.a.fake.Push(&ai.Response{Text: "Yes."})
	return b.do("POST", "/tickets/"+id+"/messages", map[string]any{"message": text})
}

func TestVisitorChat(t *testing.T) {
	a := newVisitorApp(t, VisitorOptions{})
	b := a.browser("tea.test", "203.0.113.1")

	// Looking at the page leaves nothing with the visitor.
	for _, path := range []string{"/config", "/tickets"} {
		w := b.do("GET", path, nil)
		expect(t, w, http.StatusOK, "")
		if b.cookie != "" {
			t.Fatalf("%s set a cookie", path)
		}
	}
	id := b.start("What do you sell?")
	if b.cookie == "" {
		t.Fatal("the first message set no cookie")
	}
	expect(t, b.say(id, "And green tea?"), http.StatusOK, "")
	if a.pay.spent["tea"] != 15 {
		t.Errorf("the site's owner did not pay: %v", a.pay.spent)
	}

	tk := ticket(t, a.store, id)
	if tk.TenantID != "tea" || strings.Contains(tk.UserKey, strings.TrimPrefix(b.cookie, VisitorCookie+"=")) {
		t.Errorf("stored as %+v", tk)
	}
	w := b.do("GET", "/tickets/"+id, nil)
	expect(t, w, http.StatusOK, "")
	for _, secret := range []string{"tenant_id", "user_key", "target_panel"} {
		if strings.Contains(w.Body.String(), secret) {
			t.Errorf("a visitor sees %s", secret)
		}
	}

	req := a.fake.Requests()[0]
	for _, want := range []string{"Tea House", "We sell Ceylon tea.", "Never make up or promise a price"} {
		if !strings.Contains(req.System, want) {
			t.Errorf("the prompt lacks %q", want)
		}
	}
	names := []string{}
	for _, tool := range req.Tools {
		names = append(names, tool.Name)
	}
	if got := strings.Join(names, ","); got != "ask_user,take_contact" {
		t.Errorf("tools: %s", got)
	}
	if req.MaxTokens != visitorMaxTokens {
		t.Errorf("max tokens %d", req.MaxTokens)
	}

	// The other shop's owner pays from the account the site names.
	a.browser("cake.test", "203.0.113.2").start("Hi")
	if a.pay.spent["cake-owner"] != 15 || a.pay.spent["cake"] != 0 {
		t.Errorf("spent: %v", a.pay.spent)
	}
}

func TestVisitorsAreKeptApart(t *testing.T) {
	a := newVisitorApp(t, VisitorOptions{})
	b := a.browser("tea.test", "203.0.113.1")
	id := b.start("Hi")
	path := "/tickets/" + id

	other := a.browser("tea.test", "203.0.113.2")
	expect(t, other.do("GET", path, nil), http.StatusUnauthorized, "")
	other.start("Hello")
	// The same visitor on another shop's website is a stranger there.
	elsewhere := &browser{a: a, host: "cake.test", ip: b.ip, cookie: b.cookie}
	for _, who := range []*browser{other, elsewhere} {
		expect(t, who.do("GET", path, nil), http.StatusNotFound, "not_found")
		expect(t, who.do("POST", path+"/messages", map[string]any{"message": "x"}), http.StatusNotFound, "not_found")
		expect(t, who.do("POST", path+"/contact", map[string]any{"name": "X", "phone": "0771234567"}), http.StatusNotFound, "not_found")
		expect(t, who.do("GET", "/events?channel="+TicketChannel(id), nil), http.StatusForbidden, "channel_forbidden")
		if strings.Contains(who.do("GET", "/tickets", nil).Body.String(), id) {
			t.Errorf("%s lists another's conversation", who.host)
		}
	}
	// A website without a chat has no routes, whatever the cookie.
	gone := &browser{a: a, host: "nochat.test", ip: b.ip, cookie: b.cookie}
	expect(t, gone.do("GET", "/config", nil), http.StatusNotFound, "not_found")
	expect(t, gone.do("POST", "/tickets", map[string]any{"message": "x"}), http.StatusNotFound, "not_found")
}

func TestVisitorOtherOrigin(t *testing.T) {
	a := newVisitorApp(t, VisitorOptions{})
	b := a.browser("tea.test", "203.0.113.1")
	id := b.start("Hi")
	for name, h := range map[string]map[string]string{
		"other site":   {"Sec-Fetch-Site": "cross-site"},
		"sibling host": {"Sec-Fetch-Site": "same-site"},
		"old browser":  {"Sec-Fetch-Site": "", "Origin": "https://evil.test"},
		"no origin":    {"Sec-Fetch-Site": ""},
	} {
		b.header = h
		for _, path := range []string{"/tickets", "/contact", "/tickets/" + id + "/messages", "/tickets/" + id + "/contact"} {
			if w := b.do("POST", path, map[string]any{"message": "x"}); w.Code != http.StatusForbidden {
				t.Errorf("%s: POST %s answers %d", name, path, w.Code)
			}
		}
	}
	b.header = map[string]string{"Sec-Fetch-Site": "", "Origin": "https://tea.test"}
	expect(t, b.say(id, "hello"), http.StatusOK, "")
}

func TestVisitorLimits(t *testing.T) {
	t.Run("a minute", func(t *testing.T) {
		a := newVisitorApp(t, VisitorOptions{VisitorPerMinute: 2})
		b := a.browser("tea.test", "203.0.113.1")
		id := b.start("1")
		expect(t, b.say(id, "2"), http.StatusOK, "")
		w := b.say(id, "3")
		expect(t, w, http.StatusTooManyRequests, "rate_limited")
		if w.Header().Get("Retry-After") == "" {
			t.Error("no Retry-After")
		}
	})
	t.Run("an address that drops its cookie", func(t *testing.T) {
		a := newVisitorApp(t, VisitorOptions{AddressPerDay: 2})
		a.browser("tea.test", "203.0.113.1").start("1")
		a.browser("tea.test", "203.0.113.1").start("2")
		w := a.browser("tea.test", "203.0.113.1").do("POST", "/tickets", map[string]any{"message": "3"})
		expect(t, w, http.StatusTooManyRequests, "chat_limit")
		a.browser("tea.test", "203.0.113.2").start("another address")
	})
	t.Run("a conversation", func(t *testing.T) {
		a := newVisitorApp(t, VisitorOptions{PerConversation: 2})
		b := a.browser("tea.test", "203.0.113.1")
		id := b.start("1")
		expect(t, b.say(id, "2"), http.StatusOK, "")
		expect(t, b.say(id, "3"), http.StatusTooManyRequests, "chat_limit")
	})
	t.Run("a visitor's day", func(t *testing.T) {
		a := newVisitorApp(t, VisitorOptions{VisitorPerDay: 2})
		b := a.browser("tea.test", "203.0.113.1")
		b.start("1")
		b.start("2")
		expect(t, b.do("POST", "/tickets", map[string]any{"message": "3"}), http.StatusTooManyRequests, "chat_limit")
	})
	t.Run("a website's day", func(t *testing.T) {
		a := newVisitorApp(t, VisitorOptions{SitePerDay: 50})
		a.sites["tea.test"].MessagesPerDay = 2
		b := a.browser("tea.test", "203.0.113.1")
		id := b.start("1")
		a.browser("tea.test", "203.0.113.2").start("2")
		// Counted from the store, so a restart forgets nothing.
		_ = ratelimit.Clear()
		expect(t, b.say(id, "3"), http.StatusTooManyRequests, "chat_limit")
		a.browser("cake.test", "203.0.113.1").start("the other shop goes on")
		// A person who answers costs no credits.
		if _, err := a.svc.SendAgentMessage(context.Background(), id, "s", "Sam", "", "Hi, Sam here"); err != nil {
			t.Fatal(err)
		}
		expect(t, b.say(id, "4"), http.StatusOK, "")
	})
	t.Run("a long message", func(t *testing.T) {
		a := newVisitorApp(t, VisitorOptions{MaxMessageLen: 5})
		w := a.browser("tea.test", "203.0.113.1").do("POST", "/tickets", map[string]any{"message": "123456"})
		expect(t, w, http.StatusUnprocessableEntity, "message_too_long")
	})
	t.Run("one home of IPv6 addresses", func(t *testing.T) {
		a := newVisitorApp(t, VisitorOptions{AddressPerDay: 1})
		a.browser("tea.test", "[2001:db8:1:2::1]").start("1")
		w := a.browser("tea.test", "[2001:db8:1:2::9]").do("POST", "/tickets", map[string]any{"message": "2"})
		expect(t, w, http.StatusTooManyRequests, "chat_limit")
	})
}

// Whatever is missing, the assistant is not asked and nobody pays by accident.
func TestVisitorNobodyPays(t *testing.T) {
	a := newVisitorApp(t, VisitorOptions{})
	b := a.browser("tea.test", "203.0.113.1")
	say := func() string {
		w := b.do("POST", "/tickets", map[string]any{"message": "Hi"})
		expect(t, w, http.StatusCreated, "")
		return decode(t, w)["reply"].(map[string]any)["content"].(string)
	}
	want := noticeVisitorUnavailable("en")

	a.pay.empty["tea"] = true
	if got := say(); got != want {
		t.Errorf("without credits: %q", got)
	}
	a.sites["tea.test"].Budget = nil
	if got := say(); got != want {
		t.Errorf("without a budget: %q", got)
	}
	if n := len(a.fake.Requests()); n != 0 {
		t.Errorf("the provider was asked %d times", n)
	}
	// A call that forgets the website.
	_, reply, err := a.svc.SendUserMessage(context.Background(), "T9", "visitor:x", "Visitor", "Hi")
	if err != nil || reply.Content != want {
		t.Errorf("without a site: %v %v", reply, err)
	}
	// One website's budget never pays for another's conversation.
	ctx := WithVisitorSite(context.Background(), a.sites["cake.test"])
	id := ""
	list, _ := a.store.ListTickets(ctx, TicketFilter{TenantID: "tea"})
	id = list[0].ID
	if _, reply, err = a.svc.SendUserMessage(ctx, id, "visitor:x", "Visitor", "Hi"); err != nil || reply.Content != want {
		t.Errorf("another site: %v %v", reply, err)
	}
	if n := len(a.fake.Requests()); n != 0 {
		t.Errorf("the provider was asked %d times", n)
	}
}

func TestVisitorTools(t *testing.T) {
	a := newVisitorApp(t, VisitorOptions{})
	var asked map[string]any
	fail := false
	a.sites["tea.test"].Tools = []VisitorTool{{
		Tool: ai.Tool{Name: "find_products", Description: "Find products.", Schema: objectSchema(map[string]any{"query": stringProp("What.")}, "query")},
		Run: func(ctx context.Context, m map[string]any) (string, error) {
			if fail {
				return "", errors.New("secret database text")
			}
			asked = m
			return "Green tea, Rs 900" + strings.Repeat(".", maxToolResult), nil
		},
	}}
	b := a.browser("tea.test", "203.0.113.1")
	a.fake.Push(call("find_products", map[string]any{"query": "green"}))
	id := b.start("Green tea?")
	if asked["query"] != "green" {
		t.Fatalf("the lookup got %v", asked)
	}
	if got := lastPart(a.fake.Requests()[1].Messages).ToolResult.Content; !strings.HasPrefix(got, "Green tea, Rs 900") || len(got) > maxToolResult {
		t.Errorf("result of %d characters", len(got))
	}

	// The tools of signed-in users don't exist here, even when called.
	for _, name := range []string{"report_bug", "request_feature", "hand_to_human", "search_knowledge", "refuse_request", "start_walk"} {
		a.fake.Push(call(name, map[string]any{"summary": "s", "steps": "s", "severity": "low", "details": "d", "size": "small", "reason": "r", "query": "q"}))
		_ = ratelimit.Clear()
		expect(t, b.say(id, "x"), http.StatusOK, "")
		reqs := a.fake.Requests()
		if r := lastPart(reqs[len(reqs)-1].Messages).ToolResult; r == nil || !r.IsError {
			t.Errorf("%s ran: %+v", name, r)
		}
	}
	if tk := ticket(t, a.store, id); tk.Mode != ModeAI || tk.Category != CategorySupport || len(intakes(t, a.store, id)) != 0 {
		t.Errorf("a tool changed the ticket: %+v", tk)
	}

	fail = true
	a.fake.Push(call("find_products", map[string]any{"query": "green"}))
	_ = ratelimit.Clear()
	expect(t, b.say(id, "again"), http.StatusOK, "")
	reqs := a.fake.Requests()
	if got := lastPart(reqs[len(reqs)-1].Messages).ToolResult.Content; strings.Contains(got, "secret") {
		t.Errorf("the assistant reads the error: %s", got)
	}
}

func TestVisitorContact(t *testing.T) {
	a := newVisitorApp(t, VisitorOptions{ContactsPerHour: 20})
	escalated := 0
	a.svc.OnEvent(func(e any) {
		if _, ok := e.(*TicketEscalatedEvent); ok {
			escalated++
		}
	})
	b := a.browser("tea.test", "203.0.113.1")
	for _, bad := range []map[string]any{
		{"name": "Nimal"}, {"phone": "0771234567"}, {"name": "Nimal", "phone": "call me"}, {"name": "Nimal", "phone": "12"},
		{"name": "Nimal", "email": "nimal"}, {"name": "Nimal", "email": "Nimal <nimal@example.com>"}, {"name": "Nimal", "email": "nimal@example"},
	} {
		expect(t, b.do("POST", "/contact", bad), http.StatusUnprocessableEntity, "bad_contact")
	}

	// Without a conversation, and without the assistant.
	a.pay.empty["tea"] = true
	w := b.do("POST", "/contact", map[string]any{"name": " Nimal\nPerera ", "phone": "+94 77 123 4567", "note": "Bulk order"})
	expect(t, w, http.StatusOK, "")
	id := decode(t, w)["ticket"].(map[string]any)["id"].(string)
	tk := ticket(t, a.store, id)
	if tk.UserName != "Nimal Perera" || tk.Status != StatusEscalated || tk.Mode != ModeAI || tk.TargetPanel != "app" ||
		tk.EscalatedReason != "Wants to be contacted: Nimal Perera, +94 77 123 4567\nBulk order" || escalated != 1 {
		t.Errorf("stored %+v, %d events", tk, escalated)
	}
	if strings.Contains(w.Body.String(), "Wants to be contacted") {
		t.Error("the note for staff goes to the visitor")
	}

	// The assistant takes them in the chat, and goes on answering.
	a.pay.empty["tea"] = false
	a.fake.Push(call("take_contact", map[string]any{"name": "Nimal", "note": "Wants a price"}))
	id = b.start("Call me")
	if tk = ticket(t, a.store, id); tk.Status != StatusOpen {
		t.Errorf("details without a way to reach them were taken: %+v", tk)
	}
	a.fake.Push(call("take_contact", map[string]any{"name": "Nimal", "email": "nimal@example.com", "note": "Wants a price"}))
	expect(t, b.say(id, "nimal@example.com"), http.StatusOK, "")
	if tk = ticket(t, a.store, id); tk.Status != StatusEscalated || tk.UserEmail != "nimal@example.com" || tk.Mode != ModeAI {
		t.Errorf("stored %+v", tk)
	}

	// Once a person writes, only people answer, until it is resolved.
	ctx := context.Background()
	if _, err := a.svc.SendAgentMessage(ctx, id, "s", "Sam", "", "Hello Nimal"); err != nil {
		t.Fatal(err)
	}
	asked := len(a.fake.Requests())
	w = b.do("POST", "/tickets/"+id+"/messages", map[string]any{"message": "Thanks"})
	expect(t, w, http.StatusOK, "")
	if decode(t, w)["reply"] != nil || len(a.fake.Requests()) != asked {
		t.Errorf("the assistant answers beside a person: %s", w.Body.String())
	}
	if err := a.svc.ResolveTicket(ctx, id, ""); err != nil {
		t.Fatal(err)
	}
	expect(t, b.say(id, "One more thing"), http.StatusOK, "")
	if len(a.fake.Requests()) != asked+1 {
		t.Error("the assistant stays silent after the conversation was resolved")
	}
}

func TestVisitorContactLimit(t *testing.T) {
	a := newVisitorApp(t, VisitorOptions{ContactsPerHour: 1})
	b := a.browser("tea.test", "203.0.113.1")
	body := map[string]any{"name": "Nimal", "phone": "0771234567"}
	expect(t, b.do("POST", "/contact", body), http.StatusOK, "")
	expect(t, b.do("POST", "/contact", body), http.StatusTooManyRequests, "rate_limited")
}

func TestMountVisitorsRefusesTheUsersService(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("a service for users was mounted for visitors")
		}
	}()
	MountVisitors(router.New(), "/chat", NewService(NewMemorySupportStore()), VisitorOptions{
		Site: func(*gcontext.Context) (*VisitorSite, error) { return nil, nil },
	})
}

func TestCountAndDeleteOldConversations(t *testing.T) {
	ctx := context.Background()
	st, db := newSQLiteStore(t)
	now := time.Now()
	for name, s := range map[string]interface {
		Store
		MessageCounter
	}{"memory": NewMemorySupportStore(), "sql": st} {
		for i, tk := range []*Ticket{{ID: "a", TenantID: "tea", UserKey: "v1"}, {ID: "b", TenantID: "tea", UserKey: "v2"}, {ID: "c", TenantID: "cake", UserKey: "v1"}} {
			if err := s.CreateTicket(ctx, tk); err != nil {
				t.Fatal(err)
			}
			for j, m := range []*SupportMessage{
				{SenderType: "user", CreatedAt: now.Add(-48 * time.Hour)}, {SenderType: "user", CreatedAt: now}, {SenderType: "ai", CreatedAt: now},
			} {
				m.ID = fmt.Sprintf("m%d%d", i, j)
				if err := s.AddMessage(ctx, tk.ID, m); err != nil {
					t.Fatal(err)
				}
			}
		}
		for _, c := range []struct {
			tenant, user string
			want         int
		}{{"tea", "", 2}, {"tea", "v1", 1}, {"cake", "", 1}, {"none", "", 0}} {
			if n, err := s.CountUserMessages(ctx, c.tenant, c.user, now.Add(-time.Hour)); err != nil || n != c.want {
				t.Errorf("%s: %+v counts %d, %v", name, c, n, err)
			}
		}
	}
	if list, err := st.ListTickets(ctx, TicketFilter{TenantID: "tea", Limit: 1}); err != nil || len(list) != 1 {
		t.Errorf("a limit of 1 lists %d, %v", len(list), err)
	}
	if _, err := db.Exec("UPDATE x_support_tickets SET updated_at = ? WHERE id = 'a'", now.Add(-time.Hour).Unix()); err != nil {
		t.Fatal(err)
	}
	n, err := st.DeleteBefore(ctx, now.Add(-time.Minute))
	if err != nil || n != 1 {
		t.Fatalf("deleted %d, %v", n, err)
	}
	left := 0
	_ = db.QueryRow("SELECT COUNT(*) FROM x_support_messages").Scan(&left)
	if _, err := st.GetTicket(ctx, "a"); !errors.Is(err, ErrTicketNotFound) || left != 6 {
		t.Errorf("ticket a: %v, %d messages left", err, left)
	}
}
