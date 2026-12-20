package confirm

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golaravel/golaravel/pkg/auth"
	"github.com/golaravel/golaravel/pkg/auth/signed"
	"github.com/golaravel/golaravel/pkg/context"
	"github.com/golaravel/golaravel/pkg/ratelimit"
	"github.com/golaravel/golaravel/pkg/router"
	"github.com/golaravel/golaravel/pkg/session"
)

func checker(user auth.Authenticatable, pw string) bool { return pw == "secret" }

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

type app struct {
	mgr *session.Manager
	jar []*http.Cookie
}

func newApp() *app {
	return &app{mgr: session.NewManager(session.Config{Driver: session.NewMemoryDriver(), SecretKey: "test-key"})}
}

func (a *app) do(method string, hdr map[string]string, handlers ...context.HandlerFunc) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r := httptest.NewRequest(method, "/x", nil)
	for k, v := range hdr {
		r.Header.Set(k, v)
	}
	for _, ck := range a.jar {
		r.AddCookie(ck)
	}
	c := context.NewContext()
	c.Reset(w, r)
	c.SetHandlers(append([]context.HandlerFunc{session.StartSession(a.mgr)}, handlers...))
	_ = c.Next()
	if cks := w.Result().Cookies(); len(cks) > 0 {
		a.jar = cks
	}
	return w
}

func ok(c *context.Context) error { return c.JSON(200, map[string]any{"ok": true}) }

func asUser(id string) context.HandlerFunc {
	return func(c *context.Context) error {
		c.Set(auth.ContextUserKey, &auth.SimpleUser{ID: id})
		return c.Next()
	}
}

func withJti(jti string) context.HandlerFunc {
	return func(c *context.Context) error {
		c.Set(auth.ContextTokenKey, &auth.JWTClaims{Jti: jti})
		return c.Next()
	}
}

func confirmH(pw string) context.HandlerFunc {
	return func(c *context.Context) error {
		if err := Confirm(c, auth.User(c), pw, checker); err != nil {
			return c.JSON(422, map[string]any{"err": err.Error()})
		}
		return c.JSON(200, map[string]any{"ok": true})
	}
}

func TestSessionConfirmWithinWindow(t *testing.T) {
	ratelimit.Clear()
	ck := &clock{time.Now()}
	cfg := Config{Window: 15 * time.Minute, Now: ck.now}
	a := newApp()
	if w := a.do("POST", nil, asUser("1"), confirmH("secret")); w.Code != 200 {
		t.Fatalf("confirm: %d %s", w.Code, w.Body)
	}
	ck.t = ck.t.Add(14 * time.Minute)
	if w := a.do("GET", nil, asUser("1"), Require(cfg), ok); w.Code != 200 {
		t.Fatalf("within window: %d", w.Code)
	}
}

func TestExpiresAfterWindow(t *testing.T) {
	ratelimit.Clear()
	ck := &clock{time.Now()}
	cfg := Config{Window: 15 * time.Minute, Now: ck.now}
	a := newApp()
	a.do("POST", nil, asUser("1"), confirmH("secret"))
	ck.t = ck.t.Add(16 * time.Minute)
	w := a.do("GET", nil, asUser("1"), Require(cfg), ok)
	if w.Code != 423 || !strings.Contains(w.Body.String(), "Password confirmation required.") {
		t.Fatalf("got %d %s", w.Code, w.Body)
	}
}

func TestWrongPasswordThrottled(t *testing.T) {
	ratelimit.Clear()
	a := newApp()
	for i := 0; i < auth.LoginAttempts; i++ {
		w := a.do("POST", nil, asUser("7"), confirmH("nope"))
		if !strings.Contains(w.Body.String(), ErrBadPassword.Error()) {
			t.Fatalf("attempt %d: %s", i, w.Body)
		}
	}
	w := a.do("POST", nil, asUser("7"), confirmH("secret"))
	if !strings.Contains(w.Body.String(), ErrThrottled.Error()) {
		t.Fatalf("correct password still allowed while throttled: %s", w.Body)
	}
	// another user is unaffected
	if w := a.do("POST", nil, asUser("8"), confirmH("secret")); w.Code != 200 {
		t.Fatalf("other user: %d", w.Code)
	}
}

func routeApp(cfg Config) *router.Router {
	r := router.New()
	RegisterRoute(r, cfg, checker)
	return r
}

func post(r *router.Router, pw string, hdr map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", "/auth/confirm-password", strings.NewReader(`{"password":"`+pw+`"}`))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	c := context.NewContext()
	c.Reset(w, req)
	hs := r.Match("POST", "/auth/confirm-password", c)
	if hs == nil {
		return httptest.NewRecorder()
	}
	c.SetHandlers(hs)
	_ = c.Next()
	return w
}

func guardAs(id, jti string) context.HandlerFunc {
	return func(c *context.Context) error {
		c.Set(auth.ContextUserKey, &auth.SimpleUser{ID: id})
		c.Set(auth.ContextTokenKey, &auth.JWTClaims{Jti: jti})
		return c.Next()
	}
}

func issue(t *testing.T, cfg Config, jti string) string {
	t.Helper()
	w := post(routeApp(cfg), "secret", nil)
	if w.Code != 200 {
		t.Fatalf("route: %d %s", w.Code, w.Body)
	}
	var out struct {
		Confirmation string `json:"confirmation"`
		ExpiresIn    int    `json:"expires_in"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &out)
	if out.Confirmation == "" || out.ExpiresIn != int((15*time.Minute).Seconds()) {
		t.Fatalf("bad body %s", w.Body)
	}
	return out.Confirmation
}

func protect(cfg Config, jti string, proof string) *httptest.ResponseRecorder {
	a := newApp()
	return a.do("GET", map[string]string{ProofHeader: proof}, asUser("1"), withJti(jti), Require(cfg), ok)
}

func TestProofBoundToJti(t *testing.T) {
	ratelimit.Clear()
	s := signed.New([]byte("k"))
	base := Config{Signer: s}
	cfgA := base
	cfgA.Guard = guardAs("1", "jti-A")
	proof := issue(t, cfgA, "jti-A")
	if w := protect(base, "jti-A", proof); w.Code != 200 {
		t.Fatalf("own proof: %d %s", w.Code, w.Body)
	}
	if w := protect(base, "jti-B", proof); w.Code != 423 {
		t.Fatalf("another token's proof accepted: %d", w.Code)
	}
}

func TestProofExpires(t *testing.T) {
	ratelimit.Clear()
	ck := &clock{time.Unix(2_000_000, 0)}
	s := signed.New([]byte("k"))
	cfg := Config{Signer: s, Now: ck.now, Guard: guardAs("1", "j")}
	proof := issue(t, cfg, "j")
	ck.t = ck.t.Add(14 * time.Minute)
	if w := protect(cfg, "j", proof); w.Code != 200 {
		t.Fatalf("fresh: %d", w.Code)
	}
	ck.t = ck.t.Add(2 * time.Minute)
	if w := protect(cfg, "j", proof); w.Code != 423 {
		t.Fatalf("expired accepted: %d", w.Code)
	}
}

func TestProofTamperedOrOtherPurposeRejected(t *testing.T) {
	ratelimit.Clear()
	s := signed.New([]byte("k"))
	cfg := Config{Signer: s, Guard: guardAs("1", "j")}
	proof := issue(t, cfg, "j")
	if w := protect(cfg, "j", proof+"0"); w.Code != 423 {
		t.Fatalf("tampered: %d", w.Code)
	}
	if w := protect(Config{Signer: signed.New([]byte("other"))}, "j", proof); w.Code != 423 {
		t.Fatalf("other key: %d", w.Code)
	}
}

func TestRequireWithoutAnythingIs423(t *testing.T) {
	a := newApp()
	w := a.do("GET", nil, asUser("1"), Require(Config{}), ok)
	if w.Code != 423 || !strings.Contains(w.Body.String(), `"message":"Password confirmation required."`) {
		t.Fatalf("got %d %s", w.Code, w.Body)
	}
}

func TestRequireRedirectsHTML(t *testing.T) {
	a := newApp()
	w := a.do("GET", map[string]string{"Accept": "text/html"}, asUser("1"), Require(Config{RedirectTo: "/confirm"}), ok)
	if w.Code != 303 || w.Header().Get("Location") != "/confirm" {
		t.Fatalf("got %d %q", w.Code, w.Header().Get("Location"))
	}
	w = a.do("GET", map[string]string{"Accept": "application/json"}, asUser("1"), Require(Config{RedirectTo: "/confirm"}), ok)
	if w.Code != 423 {
		t.Fatalf("json client got %d", w.Code)
	}
}

func TestProofWithEmptyBindingRejected(t *testing.T) {
	ratelimit.Clear()
	s := signed.New([]byte("k"))
	// Forge a proof whose subject is "".
	exp := time.Now().Add(10 * time.Minute)
	sig := s.SignDetached(purpose, subject("", "1"), exp, nil)
	forged := formatProof(exp, sig)
	a := newApp() // session caller: no jti
	w := a.do("GET", map[string]string{ProofHeader: forged}, asUser("1"), Require(Config{Signer: s}), ok)
	if w.Code != 423 {
		t.Fatalf("empty-subject proof accepted: %d", w.Code)
	}
}

func TestRouteRequiresGuard(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("expected panic without Guard")
		}
	}()
	RegisterRoute(router.New(), Config{Signer: signed.New([]byte("k"))}, checker)
}

func TestRouteWrongPasswordThrottled(t *testing.T) {
	ratelimit.Clear()
	cfg := Config{Signer: signed.New([]byte("k")), Guard: guardAs("9", "j")}
	r := routeApp(cfg)
	for i := 0; i < auth.LoginAttempts; i++ {
		if w := post(r, "bad", nil); w.Code != 422 {
			t.Fatalf("attempt %d: %d", i, w.Code)
		}
	}
	w := post(r, "secret", nil)
	if w.Code != 429 || w.Header().Get("Retry-After") == "" {
		t.Fatalf("got %d %v", w.Code, w.Header())
	}
	if strings.Contains(w.Body.String(), "secret") {
		t.Fatal("password echoed")
	}
}

func TestStampWithNoUserIsNotFresh(t *testing.T) {
	ratelimit.Clear()
	a := newApp()
	a.do("POST", nil, asUser("1"), confirmH("secret"))
	w := a.do("GET", nil, Require(Config{}), ok) // no user
	if w.Code != 423 {
		t.Fatalf("stamp honoured without a user: %d", w.Code)
	}
}

func TestProofNotTransferableBetweenUsers(t *testing.T) {
	ratelimit.Clear()
	cfg := Config{Signer: signed.New([]byte("k")), Guard: guardAs("A", "shared")}
	proof := issue(t, cfg, "shared")
	a := newApp()
	w := a.do("GET", map[string]string{ProofHeader: proof}, asUser("B"), withJti("shared"), Require(Config{Signer: cfg.Signer}), ok)
	if w.Code != 423 {
		t.Fatalf("user B accepted A's proof: %d", w.Code)
	}
}

func TestConcurrentGuessesBounded(t *testing.T) {
	old := ratelimit.GetStore()
	t.Cleanup(func() { ratelimit.SetStore(old) })
	ratelimit.SetStore(ratelimit.NewMemoryStore())
	var calls int32
	check := func(auth.Authenticatable, string) bool { atomic.AddInt32(&calls, 1); return false }
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = verify(&auth.SimpleUser{ID: "c"}, "x", check)
		}()
	}
	wg.Wait()
	if got := atomic.LoadInt32(&calls); int(got) > auth.LoginAttempts {
		t.Fatalf("%d password checks, limit %d", got, auth.LoginAttempts)
	}
}

type failStore struct{ ratelimit.Store }

func (failStore) Hit(string, int, time.Duration) (ratelimit.Result, error) {
	return ratelimit.Result{}, errors.New("down")
}

func TestStoreErrorFailsClosed(t *testing.T) {
	old := ratelimit.GetStore()
	ratelimit.SetStore(failStore{old})
	defer ratelimit.SetStore(old)
	var calls int32
	check := func(auth.Authenticatable, string) bool { atomic.AddInt32(&calls, 1); return true }
	a := newApp()
	w := a.do("POST", nil, asUser("1"), func(c *context.Context) error {
		if err := Confirm(c, auth.User(c), "x", check); !errors.Is(err, ErrUnavailable) {
			t.Errorf("err = %v", err)
		}
		return c.JSON(200, nil)
	})
	_ = w
	cfg := Config{Signer: signed.New([]byte("k")), Guard: guardAs("1", "j")}
	if w := post(routeApp(cfg), "x", nil); w.Code != 503 {
		t.Fatalf("route status %d, want 503", w.Code)
	}
	if atomic.LoadInt32(&calls) != 0 {
		t.Fatal("checker called while store down")
	}
}

func TestProofSubjectIsUnambiguous(t *testing.T) {
	cfg := Config{Signer: signed.New([]byte("k")), Now: func() time.Time { return time.Unix(2_000_000, 0) }}
	exp := time.Unix(2_000_000, 0).Add(time.Minute)
	proof := formatProof(exp, cfg.Signer.SignDetached(purpose, subject("a|b", "c"), exp, nil))
	if !cfg.validProof(proof, "a|b", "c") {
		t.Fatal("own proof rejected")
	}
	if cfg.validProof(proof, "a", "b|c") {
		t.Fatal("binding/user split is ambiguous: proof moved between (a|b, c) and (a, b|c)")
	}
}

func TestProofWithoutUserIs423(t *testing.T) {
	ratelimit.Clear()
	cfg := Config{Signer: signed.New([]byte("k")), Guard: guardAs("1", "j")}
	proof := issue(t, cfg, "j")
	a := newApp()
	w := a.do("GET", map[string]string{ProofHeader: proof}, withJti("j"), Require(Config{Signer: cfg.Signer}), ok) // no user
	if w.Code != 423 {
		t.Fatalf("proof honoured without a user: %d", w.Code)
	}
}

func TestRequireDenialStopsTheChain(t *testing.T) {
	ratelimit.Clear()
	for _, accept := range []string{"application/json", "text/html"} {
		ran := false
		next := func(c *context.Context) error { ran = true; return ok(c) }
		a := newApp()
		w := a.do("POST", map[string]string{"Accept": accept}, asUser("1"), Require(Config{RedirectTo: "/c"}), next)
		if ran || (w.Code != 423 && w.Code != 303) {
			t.Fatalf("accept %q: handler ran=%v code=%d", accept, ran, w.Code)
		}
	}
}
