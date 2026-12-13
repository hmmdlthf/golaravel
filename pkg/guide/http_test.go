package guide

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/goccy/go-json"

	gcontext "github.com/golaravel/golaravel/pkg/context"
	"github.com/golaravel/golaravel/pkg/middleware"
	"github.com/golaravel/golaravel/pkg/ratelimit"
	"github.com/golaravel/golaravel/pkg/router"
	"github.com/golaravel/golaravel/pkg/support"
)

type httpApp struct {
	t    *testing.T
	r    *router.Router
	f    *planFix
	seen []*support.Identity // identities the Switch hook was called with
	sw   Switch
}

// newHTTPApp mounts the routes over a plan fixture whose walk W belongs to
// planUser in planTenant (ticket T1, mode as given).
func newHTTPApp(t *testing.T, mode string, opts ...func(*Options)) *httpApp {
	t.Helper()
	_ = ratelimit.Clear()
	t.Cleanup(func() { _ = ratelimit.Clear() })
	a := &httpApp{t: t}
	a.f = newPlanFix(t, mode, func(c *Config) {
		c.Switch = func(_ context.Context, v Viewer) Switch {
			a.seen = append(a.seen, v.Identity)
			return a.sw
		}
	})
	o := Options{User: func(c *gcontext.Context) (*support.Identity, error) {
		if c.Header("X-User") == "" {
			return nil, errors.New("no user")
		}
		return &support.Identity{UserKey: c.Header("X-User"), TenantID: c.Header("X-Tenant"), PanelID: "client"}, nil
	}}
	for _, m := range opts {
		m(&o)
	}
	a.r = router.New()
	Mount(a.r, "/guide", a.f.e.g, o)
	return a
}

func owner() map[string]string { return map[string]string{"X-User": planUser, "X-Tenant": planTenant} }

func (a *httpApp) do(method, path string, headers map[string]string, body any) *httptest.ResponseRecorder {
	a.t.Helper()
	var rd io.Reader
	switch b := body.(type) {
	case nil:
	case string:
		rd = strings.NewReader(b)
	default:
		data, err := json.Marshal(b)
		if err != nil {
			a.t.Fatal(err)
		}
		rd = bytes.NewReader(data)
	}
	req := httptest.NewRequest(method, path, rd)
	if rd != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	c := gcontext.NewContext()
	c.Reset(w, req)
	handlers := a.r.Match(req.Method, req.URL.Path, c)
	if handlers == nil {
		http.NotFound(w, req)
		return w
	}
	c.SetHandlers(handlers)
	if err := c.Next(); err != nil {
		a.t.Errorf("handler error: %v", err)
	}
	return w
}

func (a *httpApp) walkPath(suffix string) string { return "/guide/walks/" + a.f.w.ID + suffix }

func decodeBody(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil {
		t.Fatalf("body %q: %v", w.Body.String(), err)
	}
	return m
}

func wantStatus(t *testing.T, w *httptest.ResponseRecorder, status int, errCode string) {
	t.Helper()
	if w.Code != status {
		t.Fatalf("status %d (%s), want %d", w.Code, w.Body.String(), status)
	}
	if errCode != "" {
		if got := decodeBody(t, w)["error"]; got != errCode {
			t.Fatalf("error %v, want %s", got, errCode)
		}
	}
}

func pageBody() map[string]any {
	return map[string]any{
		"path": planPath,
		"controls": []any{
			map[string]any{"key": "price", "kind": "number", "label": "Price"},
			map[string]any{"key": "save", "kind": "button", "label": "Save", "commit": true},
		},
	}
}

func TestWalkRoute(t *testing.T) {
	a := newHTTPApp(t, ModeGuide)
	w := a.do("GET", "/guide/walk", owner(), nil)
	wantStatus(t, w, 200, "")
	got := decodeBody(t, w)
	walk, _ := got["walk"].(map[string]any)
	if got["switch"] != "all" || got["lang"] != "en" || walk == nil {
		t.Fatalf("answer: %s", w.Body.String())
	}
	if walk["id"] != a.f.w.ID || walk["rev"] != float64(1) || walk["screen"] != "invoice.new" || walk["mode"] != "guide" || walk["state"] != "active" || walk["path"] != "/invoices/new" {
		t.Errorf("walk: %v", walk)
	}
	if need, ok := walk["need"].([]any); !ok || len(need) != 0 {
		t.Errorf("need: %v", walk["need"])
	}
	if labels, _ := got["labels"].(map[string]any); labels["planning"] == nil {
		t.Errorf("labels: %v", got["labels"])
	}
	for _, secret := range []string{planUser, planTenant, "T1"} {
		if strings.Contains(w.Body.String(), secret) {
			t.Errorf("answer holds %q", secret)
		}
	}
	// The switch hook saw the caller's identity.
	if n := len(a.seen); n == 0 || a.seen[n-1] == nil || a.seen[n-1].UserKey != planUser {
		t.Errorf("hook identities: %v", a.seen)
	}
}

func TestWalkRoutePausedNeed(t *testing.T) {
	a := newHTTPApp(t, ModeDo)
	a.f.fake.Push(planCall(map[string]any{"result": "need", "need": []any{"price"}}))
	if p, err := a.f.plan(t, a.f.page()); err != nil || p.Result != ResultNeed {
		t.Fatalf("%+v %v", p, err)
	}
	walk := decodeBody(t, a.do("GET", "/guide/walk", owner(), nil))["walk"].(map[string]any)
	if walk["state"] != "paused" || fmt.Sprint(walk["need"]) != "[Price]" {
		t.Errorf("walk: %v", walk)
	}
}

func TestWalkRouteNoTicket(t *testing.T) {
	a := newHTTPApp(t, ModeGuide)
	h := map[string]string{"X-User": "nobody", "X-Tenant": planTenant, "Accept-Language": "de"}
	got := decodeBody(t, a.do("GET", "/guide/walk", h, nil))
	if got["walk"] != nil || got["lang"] != "de" || got["switch"] != "all" {
		t.Fatalf("answer: %v", got)
	}
	if labels := got["labels"].(map[string]any); labels["planning"] != Labels("de")["planning"] {
		t.Errorf("labels not in German: %v", labels["planning"])
	}
	// The same user key in another tenant has no ticket either.
	got = decodeBody(t, a.do("GET", "/guide/walk", map[string]string{"X-User": planUser, "X-Tenant": "other"}, nil))
	if got["walk"] != nil {
		t.Errorf("other tenant: %v", got["walk"])
	}
}

func TestWalkRouteTicketChoice(t *testing.T) {
	a := newHTTPApp(t, ModeGuide)
	ctx := context.Background()
	// A newer ticket without a walk is the caller's latest open one.
	newer := a.f.e.ticket(t, "T2", planUser, planTenant, "client", "si")
	newer.UpdatedAt = time.Now().Add(time.Hour)
	if err := a.f.e.svc.Store().UpdateTicket(ctx, newer); err != nil {
		t.Fatal(err)
	}
	got := decodeBody(t, a.do("GET", "/guide/walk", owner(), nil))
	if got["walk"] != nil || got["lang"] != "si" {
		t.Fatalf("latest ticket: %v", got)
	}
	// ?ticket= narrows to a ticket of the caller's.
	got = decodeBody(t, a.do("GET", "/guide/walk?ticket=T1", owner(), nil))
	if got["walk"] == nil || got["lang"] != "en" {
		t.Fatalf("?ticket=T1: %v", got)
	}
	// Someone else's ticket, and an unknown one, are no ticket.
	a.f.e.ticket(t, "T3", "someone-else", planTenant, "client", "en")
	for _, id := range []string{"T3", "T-none"} {
		if got := decodeBody(t, a.do("GET", "/guide/walk?ticket="+id, owner(), nil)); got["walk"] != nil {
			t.Errorf("?ticket=%s: %v", id, got["walk"])
		}
	}
	// A resolved ticket is not open.
	if err := a.f.e.svc.Store().UpdateTicketStatus(ctx, "T1", support.StatusResolved); err != nil {
		t.Fatal(err)
	}
	if got := decodeBody(t, a.do("GET", "/guide/walk?ticket=T1", owner(), nil)); got["walk"] != nil {
		t.Errorf("resolved: %v", got["walk"])
	}
}

func TestWalkRouteSwitchOff(t *testing.T) {
	a := newHTTPApp(t, ModeGuide)
	a.sw = Off
	w := a.do("GET", "/guide/walk", owner(), nil)
	wantStatus(t, w, 200, "")
	got := decodeBody(t, w)
	if got["switch"] != "off" || got["walk"] != nil || got["labels"] == nil {
		t.Fatalf("answer: %v", got)
	}
	for _, r := range [][2]string{{"/plan", "plan"}, {"/actions", "actions"}, {"/mode", "mode"}, {"/end", "end"}} {
		w := a.do("POST", a.walkPath(r[0]), owner(), map[string]any{"mode": "guide", "state": "stopped", "path": "/x", "actions": []any{}})
		wantStatus(t, w, 404, "not_found")
	}
	a.sw = GuideOnly
	if got := decodeBody(t, a.do("GET", "/guide/walk", owner(), nil)); got["switch"] != "guide" {
		t.Errorf("guide-only: %v", got["switch"])
	}
}

// Review Focus 4: one answer, whatever the reason.
func TestNotFoundIsOneAnswer(t *testing.T) {
	type route struct {
		name, suffix string
		body         any
	}
	routes := []route{
		{"plan", "/plan", pageBody()},
		{"actions", "/actions", map[string]any{"actions": []any{map[string]any{"kind": "step", "control": "price", "do": "fill", "by": "ai"}}}},
		{"mode", "/mode", map[string]any{"mode": "guide"}},
		{"end", "/end", map[string]any{"state": "stopped"}},
	}
	for _, rt := range routes {
		t.Run(rt.name, func(t *testing.T) {
			a := newHTTPApp(t, ModeDo)
			type probe struct {
				name    string
				path    string
				headers map[string]string
				setup   func()
			}
			ended := func() {
				if err := a.f.e.g.End(context.Background(), a.f.v, a.f.w.ID, StateStopped); err != nil {
					t.Fatal(err)
				}
			}
			probes := []probe{
				{"unknown id", "/guide/walks/W-nope" + rt.suffix, owner(), nil},
				{"other user", a.walkPath(rt.suffix), map[string]string{"X-User": "someone-else", "X-Tenant": planTenant}, nil},
				{"other tenant", a.walkPath(rt.suffix), map[string]string{"X-User": planUser, "X-Tenant": "other"}, nil},
			}
			if rt.name != "end" {
				probes = append(probes, probe{"ended walk", a.walkPath(rt.suffix), owner(), ended})
			}
			probes = append(probes,
				probe{"resolved ticket", a.walkPath(rt.suffix), owner(), func() {
					if err := a.f.e.svc.Store().UpdateTicketStatus(context.Background(), "T1", support.StatusResolved); err != nil {
						t.Fatal(err)
					}
				}},
			)
			var first *httptest.ResponseRecorder
			for _, p := range probes {
				if p.setup != nil {
					p.setup()
				}
				w := a.do("POST", p.path, p.headers, rt.body)
				wantStatus(t, w, 404, "not_found")
				if first == nil {
					first = w
				} else if w.Body.String() != first.Body.String() || w.Header().Get("Content-Type") != first.Header().Get("Content-Type") {
					t.Errorf("%s: body %q differs from %q", p.name, w.Body.String(), first.Body.String())
				}
			}
			if len(a.f.fake.Requests()) != 0 {
				t.Error("provider called")
			}
		})
	}
}

// End on the caller's own ended walk is 204; a second end changes nothing.
func TestEndRoute(t *testing.T) {
	a := newHTTPApp(t, ModeGuide)
	wantStatus(t, a.do("POST", a.walkPath("/end"), owner(), map[string]any{"state": "bogus"}), 422, "bad_state")
	wantStatus(t, a.do("POST", a.walkPath("/end"), owner(), "{"), 400, "bad_request")
	w := a.do("POST", a.walkPath("/end"), owner(), map[string]any{"state": "stopped"})
	wantStatus(t, w, 204, "")
	if w.Body.Len() != 0 {
		t.Errorf("204 with a body: %q", w.Body.String())
	}
	if st := a.f.stored(t).State; st != StateStopped {
		t.Errorf("state %s", st)
	}
	wantStatus(t, a.do("POST", a.walkPath("/end"), owner(), map[string]any{"state": "done"}), 204, "")
	if st := a.f.stored(t).State; st != StateStopped {
		t.Errorf("second end changed the state: %s", st)
	}
	if n := len(a.f.e.notices(t, "T1")); n != 1 {
		t.Errorf("notices: %d", n)
	}
	// Someone else's ended walk is the 404.
	wantStatus(t, a.do("POST", a.walkPath("/end"), map[string]string{"X-User": "x", "X-Tenant": planTenant}, map[string]any{"state": "stopped"}), 404, "not_found")
	// An unknown state on someone else's walk does not tell it exists.
	wantStatus(t, a.do("POST", a.walkPath("/end"), map[string]string{"X-User": "x", "X-Tenant": planTenant}, map[string]any{"state": "bogus"}), 404, "not_found")
}

// Review Focus 1.
func TestPlanRouteBadPage(t *testing.T) {
	a := newHTTPApp(t, ModeGuide)
	a.f.fake.Push(goodSteps())
	dup := pageBody()
	dup["controls"] = append(dup["controls"].([]any), map[string]any{"key": "price", "kind": "text", "label": "Again"})
	wantStatus(t, a.do("POST", a.walkPath("/plan"), owner(), dup), 422, "bad_page")

	many := make([]any, 200)
	for i := range many {
		many[i] = map[string]any{"key": fmt.Sprintf("k%d", i), "kind": "text", "label": "L"}
	}
	wantStatus(t, a.do("POST", a.walkPath("/plan"), owner(), map[string]any{"path": planPath, "controls": many}), 422, "bad_page")

	huge := make([]any, 10000)
	for i := range huge {
		huge[i] = map[string]any{"key": fmt.Sprintf("k%d", i), "kind": "text", "label": "L"}
	}
	wantStatus(t, a.do("POST", a.walkPath("/plan"), owner(), map[string]any{"path": planPath, "controls": huge}), 413, "too_large")

	wantStatus(t, a.do("POST", a.walkPath("/plan"), owner(), map[string]any{"path": "/x?y=1"}), 422, "bad_page")
	wantStatus(t, a.do("POST", a.walkPath("/plan"), owner(), "not json"), 400, "bad_request")
	if n := len(a.f.fake.Requests()); n != 0 {
		t.Errorf("provider saw %d requests", n)
	}
	if w := a.f.stored(t); w.Plans != 0 || w.State != StateActive {
		t.Errorf("walk: %+v", w)
	}
}

func TestPlanRoute(t *testing.T) {
	a := newHTTPApp(t, ModeDo)
	a.f.fake.Push(goodSteps())
	// Unknown JSON fields are ignored.
	body := pageBody()
	body["extra"] = "ignored"
	w := a.do("POST", a.walkPath("/plan"), owner(), body)
	wantStatus(t, w, 200, "")
	got := decodeBody(t, w)
	steps, _ := got["steps"].([]any)
	if got["result"] != "steps" || len(steps) != 2 {
		t.Fatalf("plan: %s", w.Body.String())
	}
	if s := steps[0].(map[string]any); s["control"] != "price" || s["do"] != "fill" || s["value"] != "12" {
		t.Errorf("step: %v", s)
	}
	// A stuck plan ends the walk and is still a 200.
	a.f.fake.FailNext(errors.New("boom"))
	w = a.do("POST", a.walkPath("/plan"), owner(), body)
	wantStatus(t, w, 200, "")
	if got := decodeBody(t, w); got["result"] != "stuck" || got["say"] == "" {
		t.Errorf("stuck: %v", got)
	}
	if strings.Contains(w.Body.String(), "boom") {
		t.Error("provider error text in the body")
	}
}

func TestPlanRoute503(t *testing.T) {
	a := newHTTPApp(t, ModeGuide)
	a.f.e.g.cfg.Provider = nil
	w := a.do("POST", a.walkPath("/plan"), owner(), pageBody())
	wantStatus(t, w, 503, "unavailable")
	if st := a.f.stored(t).State; st != StateFailed {
		t.Errorf("state %s", st)
	}
}

func TestModeRoute(t *testing.T) {
	a := newHTTPApp(t, ModeGuide)
	w := a.do("POST", a.walkPath("/mode"), owner(), map[string]any{"mode": "do"})
	wantStatus(t, w, 200, "")
	if got := decodeBody(t, w); got["mode"] != "do" || got["id"] != a.f.w.ID {
		t.Errorf("walk: %v", got)
	}
	wantStatus(t, a.do("POST", a.walkPath("/mode"), owner(), map[string]any{"mode": "fly"}), 422, "bad_mode")
	a.sw = GuideOnly
	wantStatus(t, a.do("POST", a.walkPath("/mode"), owner(), map[string]any{"mode": "do"}), 422, "bad_mode")
	if got := decodeBody(t, a.do("POST", a.walkPath("/mode"), owner(), map[string]any{"mode": "guide"})); got["mode"] != "guide" {
		t.Errorf("back to guide: %v", got)
	}
}

func TestActionsRoute(t *testing.T) {
	a := newHTTPApp(t, ModeDo)
	good := map[string]any{"kind": "step", "control": "price", "do": "fill", "by": "ai", "detail": "done", "id": "A-x", "walk_id": "W-other", "at": "2000-01-01T00:00:00Z"}
	bad := map[string]any{"kind": "step", "control": "price", "do": "fill", "by": "ai", "detail": "my password is hunter2"}
	w := a.do("POST", a.walkPath("/actions"), owner(), map[string]any{"actions": []any{good, bad}})
	wantStatus(t, w, 204, "")
	acts, _ := a.f.e.store.Actions(context.Background(), a.f.w.ID)
	if len(acts) != 1 || acts[0].Control != "price" || acts[0].ID == "A-x" || acts[0].WalkID != a.f.w.ID || acts[0].At.Year() != 2026 {
		t.Fatalf("actions: %+v", acts)
	}
	// Only invalid actions: still 204.
	wantStatus(t, a.do("POST", a.walkPath("/actions"), owner(), map[string]any{"actions": []any{bad}}), 204, "")
	// More than 50 in one body is refused, and stores nothing.
	list := make([]any, 51)
	for i := range list {
		list[i] = good
	}
	wantStatus(t, a.do("POST", a.walkPath("/actions"), owner(), map[string]any{"actions": list}), 422, "too_many")
	list = list[:50]
	wantStatus(t, a.do("POST", a.walkPath("/actions"), owner(), map[string]any{"actions": list}), 204, "")
	if acts, _ := a.f.e.store.Actions(context.Background(), a.f.w.ID); len(acts) != 51 {
		t.Errorf("stored %d actions", len(acts))
	}
}

func TestRateLimit(t *testing.T) {
	a := newHTTPApp(t, ModeGuide)
	other := map[string]string{"X-User": planUser, "X-Tenant": "other"}
	for i := 1; i <= 12; i++ {
		// A bad page costs no provider call but counts.
		wantStatus(t, a.do("POST", a.walkPath("/plan"), owner(), map[string]any{"path": "x"}), 422, "bad_page")
	}
	w := a.do("POST", a.walkPath("/plan"), owner(), map[string]any{"path": "x"})
	wantStatus(t, w, 429, "rate_limited")
	if w.Header().Get("Retry-After") == "" {
		t.Error("no Retry-After")
	}
	// Plans and actions have separate buckets; the tenant is part of the key.
	wantStatus(t, a.do("POST", a.walkPath("/mode"), owner(), map[string]any{"mode": "guide"}), 200, "")
	wantStatus(t, a.do("POST", a.walkPath("/plan"), other, pageBody()), 404, "not_found")

	b := newHTTPApp(t, ModeGuide, func(o *Options) { o.ActionsPerMinute = 3 })
	for i := 0; i < 3; i++ {
		wantStatus(t, b.do("POST", b.walkPath("/actions"), owner(), map[string]any{"actions": []any{}}), 204, "")
	}
	// Mode and end share the actions bucket.
	wantStatus(t, b.do("POST", b.walkPath("/mode"), owner(), map[string]any{"mode": "guide"}), 429, "rate_limited")
	wantStatus(t, b.do("POST", b.walkPath("/end"), owner(), map[string]any{"state": "stopped"}), 429, "rate_limited")
}

func TestAssets(t *testing.T) {
	a := newHTTPApp(t, ModeGuide)
	for path, ctype := range map[string]string{
		"/guide/guide.js":  "text/javascript; charset=utf-8",
		"/guide/guide.css": "text/css; charset=utf-8",
	} {
		w := a.do("GET", path, nil, nil) // no identity
		wantStatus(t, w, 200, "")
		if w.Header().Get("Content-Type") != ctype || w.Header().Get("X-Content-Type-Options") != "nosniff" || !strings.Contains(w.Header().Get("Cache-Control"), "max-age") {
			t.Errorf("%s headers: %v", path, w.Header())
		}
		if w.Body.Len() == 0 {
			t.Errorf("%s empty", path)
		}
	}

	// The real overlay: it listens for the chat's walks, sends the CSRF
	// header, and never builds markup from strings or evaluates code.
	js := a.do("GET", "/guide/guide.js", nil, nil).Body.String()
	for _, want := range []string{`"gl-support:walk"`, `"gl-support:minimize"`, `"gl-support:restore"`, `data-guide-endpoint`, `X-XSRF-TOKEN`, `"/walk"`, `"/plan"`, `"/actions"`, `"/end"`, `role", "dialog"`, `"Escape"`} {
		if !strings.Contains(js, want) {
			t.Errorf("guide.js lacks %s", want)
		}
	}
	for _, bad := range []string{"innerHTML", "outerHTML", "insertAdjacentHTML", "document.write", "eval(", "new Function"} {
		if strings.Contains(js, bad) {
			t.Errorf("guide.js uses %s", bad)
		}
	}
	css := a.do("GET", "/guide/guide.css", nil, nil).Body.String()
	for _, want := range []string{".gl-guide-bubble", ".gl-guide-dim", ".gl-guide-ring", "prefers-reduced-motion"} {
		if !strings.Contains(css, want) {
			t.Errorf("guide.css lacks %s", want)
		}
	}
}

func TestUnauthenticated(t *testing.T) {
	a := newHTTPApp(t, ModeGuide)
	for _, r := range [][2]string{{"GET", "/guide/walk"}, {"POST", a.walkPath("/plan")}, {"POST", a.walkPath("/actions")}, {"POST", a.walkPath("/mode")}, {"POST", a.walkPath("/end")}} {
		wantStatus(t, a.do(r[0], r[1], nil, map[string]any{}), 401, "unauthenticated")
	}
}

func TestMountNeedsUser(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("no panic")
		}
	}()
	Mount(router.New(), "/guide", nil, Options{})
}

func TestServerErrorHidesText(t *testing.T) {
	a := newHTTPApp(t, ModeGuide)
	var secret = errors.New("sql: password=hunter2")
	w := httptest.NewRecorder()
	c := gcontext.NewContext()
	c.Reset(w, httptest.NewRequest("GET", "/", nil))
	_ = fail(c, secret)
	_ = a
	if w.Code != 500 || strings.Contains(w.Body.String(), "hunter2") || !strings.Contains(w.Body.String(), "server_error") {
		t.Errorf("%d %s", w.Code, w.Body.String())
	}
}

// The routes work behind middleware.CSRF exactly as the chat routes do: no
// token, no POST; the XSRF-TOKEN cookie echoed in X-XSRF-TOKEN passes.
func TestBehindCSRF(t *testing.T) {
	a := newHTTPApp(t, ModeGuide)
	r := router.New()
	Mount(r.Group("/app", middleware.CSRF()), "/guide", a.f.e.g, Options{User: func(c *gcontext.Context) (*support.Identity, error) {
		return &support.Identity{UserKey: planUser, TenantID: planTenant}, nil
	}})
	a.r = r
	path := "/app/guide/walks/" + a.f.w.ID + "/mode"
	wantStatus(t, a.do("POST", path, nil, map[string]any{"mode": "guide"}), 403, "")
	w := a.do("GET", "/app/guide/walk", nil, nil)
	wantStatus(t, w, 200, "")
	var token string
	for _, ck := range w.Result().Cookies() {
		if ck.Name == middleware.CSRFCookieName {
			token = ck.Value
		}
	}
	if token == "" {
		t.Fatal("no CSRF cookie")
	}
	wantStatus(t, a.do("POST", path, map[string]string{"Cookie": middleware.CSRFCookieName + "=" + token, middleware.CSRFHeaderName: token}, map[string]any{"mode": "guide"}), 200, "")
}

// brokenWalks is a store whose Walk fails.
type brokenWalks struct{ Store }

func (brokenWalks) Walk(context.Context, string) (*Walk, error) {
	return nil, errors.New("store down: password=hunter2")
}

// A 500 from a route reaches the guide's listener as a support.ErrorEvent
// with Op "http"; the body still holds no error text.
func TestServerErrorIsReported(t *testing.T) {
	a := newHTTPApp(t, ModeGuide)
	a.f.e.g.cfg.Store = brokenWalks{a.f.e.store}
	w := a.do("POST", "/guide/walks/"+a.f.w.ID+"/mode", owner(), map[string]any{"mode": "do"})
	wantStatus(t, w, 500, "server_error")
	if strings.Contains(w.Body.String(), "hunter2") {
		t.Errorf("body: %s", w.Body.String())
	}
	var got []support.ErrorEvent
	for _, ev := range a.f.e.evs() {
		if e, ok := ev.(support.ErrorEvent); ok {
			got = append(got, e)
		}
	}
	if len(got) != 1 || got[0].Op != "http" || got[0].Err == nil || !strings.Contains(got[0].Err.Error(), "store down") {
		t.Fatalf("error events: %+v", got)
	}
	// A 404 is not an error event.
	before := len(a.f.e.evs())
	a.f.e.g.cfg.Store = a.f.e.store
	wantStatus(t, a.do("POST", "/guide/walks/W-unknown/mode", owner(), map[string]any{"mode": "do"}), 404, "not_found")
	for _, ev := range a.f.e.evs()[before:] {
		if _, ok := ev.(support.ErrorEvent); ok {
			t.Errorf("404 reported: %+v", ev)
		}
	}
}
