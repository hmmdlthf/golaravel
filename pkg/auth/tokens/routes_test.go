package tokens_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/golaravel/golaravel/pkg/auth"
	"github.com/golaravel/golaravel/pkg/auth/tokens"
	gctx "github.com/golaravel/golaravel/pkg/context"
	"github.com/golaravel/golaravel/pkg/golaravel"
	"github.com/golaravel/golaravel/pkg/session"
)

type routeEnv struct {
	app    *golaravel.Engine
	store  tokens.Store
	revoke *spyRevoker
	jwt    *auth.JWTManager
	driver *session.MemoryDriver
}

// spyRevoker wraps the real revocations and counts RevokeUser calls.
type spyRevoker struct {
	*tokens.Revocations
	users []string
	err   error
}

func (s *spyRevoker) RevokeUser(ctx context.Context, id string) error {
	s.users = append(s.users, id)
	if s.err != nil {
		return s.err
	}
	return s.Revocations.RevokeUser(ctx, id)
}

func routeProvider() auth.UserProvider {
	return auth.UserProviderFunc(func(id string) (auth.Authenticatable, error) {
		if id == "u1" || id == "u2" {
			return &auth.SimpleUser{ID: id}, nil
		}
		return nil, nil
	})
}

// testGuard authenticates "X-User: <id>" (a stand-in for a session login) and
// attaches the session named by "X-Session".
func testGuard(c *gctx.Context) (auth.Authenticatable, error) {
	u := c.Header("X-User")
	if u == "" {
		return nil, errors.New("no user")
	}
	if sid := c.Header("X-Session"); sid != "" {
		c.Set(session.ContextSessionKey, session.NewSession(sid))
	}
	return &auth.SimpleUser{ID: u}, nil
}

func newRouteEnv(t *testing.T, mut func(*tokens.RouteConfig)) *routeEnv {
	t.Helper()
	store := tokens.NewMemoryStore()
	rev := &spyRevoker{Revocations: tokens.NewRevocations(tokens.NewMemoryRevocationStore(), nil)}
	jwt := auth.NewJWTManager("route-secret-test-32-characters!!", time.Hour)
	jwt.RevokedUsingErr(rev.Check)
	driver := session.NewMemoryDriver()
	mgr := session.NewManager(session.Config{Driver: driver, SecretKey: "session-secret-test-32-characters"})
	p := routeProvider()
	cfg := tokens.RouteConfig{
		Store:    store,
		Issuer:   tokens.NewIssuer(store),
		Revoker:  rev,
		JWT:      jwt,
		Sessions: mgr,
		Guard:    auth.MultiGuard(tokens.Guard(store, p), auth.BearerGuardFunc(jwt, p), testGuard),
	}
	if mut != nil {
		mut(&cfg)
	}
	app := golaravel.New()
	tokens.RegisterRoutes(app.Router, cfg)
	return &routeEnv{app: app, store: store, revoke: rev, jwt: jwt, driver: driver}
}

func (e *routeEnv) do(method, path, body string, headers ...string) (*httptest.ResponseRecorder, map[string]any) {
	var rd *bytes.Reader
	if body != "" {
		rd = bytes.NewReader([]byte(body))
	} else {
		rd = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, rd)
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	w := httptest.NewRecorder()
	e.app.ServeHTTP(w, req)
	var m map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &m)
	return w, m
}

func (e *routeEnv) issue(t *testing.T, user string, abilities []string) (string, tokens.Record) {
	t.Helper()
	plain, rec, err := tokens.NewIssuer(e.store).Create(context.Background(), user, "t", abilities, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	return plain, rec
}

func TestListNeverReturnsSecret(t *testing.T) {
	e := newRouteEnv(t, nil)
	plain, rec := e.issue(t, "u1", []string{"read"})
	_, _, _ = tokens.SplitToken(plain)
	_, secret, _ := tokens.SplitToken(plain)
	e.issue(t, "u2", nil)
	w, m := e.do("GET", "/auth/tokens", "", "X-User", "u1")
	if w.Code != 200 {
		t.Fatalf("code %d %s", w.Code, w.Body)
	}
	body := w.Body.String()
	_, hash, _ := e.store.FindByID(context.Background(), rec.ID)
	if strings.Contains(body, secret) || strings.Contains(body, hash) || strings.Contains(strings.ToLower(body), "hash") {
		t.Fatalf("secret or hash leaked: %s", body)
	}
	list, _ := m["tokens"].([]any)
	if len(list) != 1 {
		t.Fatalf("want only the caller's token, got %s", body)
	}
	first := list[0].(map[string]any)
	if first["id"] != rec.ID || first["name"] != "t" {
		t.Fatalf("shape: %v", first)
	}
	if w, _ := e.do("GET", "/auth/tokens", ""); w.Code != 401 {
		t.Fatalf("anonymous: %d", w.Code)
	}
}

func TestCreateShowsPlainOnce(t *testing.T) {
	e := newRouteEnv(t, nil)
	w, m := e.do("POST", "/auth/tokens", `{"name":"ci","abilities":["read"],"expires_in":3600}`, "X-User", "u1")
	if w.Code != 201 {
		t.Fatalf("code %d %s", w.Code, w.Body)
	}
	plain, _ := m["token"].(string)
	id, secret, ok := tokens.SplitToken(plain)
	if !ok {
		t.Fatalf("no plain token in %s", w.Body)
	}
	rec, hash, err := e.store.FindByID(context.Background(), id)
	if err != nil || rec.UserID != "u1" || rec.Name != "ci" || rec.ExpiresAt == nil {
		t.Fatalf("stored %+v %v", rec, err)
	}
	if strings.Contains(w.Body.String(), hash) {
		t.Fatal("hash in response")
	}
	// The new token works, and no later response shows the secret again.
	if w, _ := e.do("GET", "/auth/tokens", "", "Authorization", "Bearer "+plain); w.Code != 200 || strings.Contains(w.Body.String(), secret) {
		t.Fatalf("list with new token: %d %s", w.Code, w.Body)
	}
}

func TestCreateValidation(t *testing.T) {
	e := newRouteEnv(t, nil)
	for name, body := range map[string]string{
		"missing name": `{"abilities":["read"]}`,
		"long name":    `{"name":"` + strings.Repeat("a", 256) + `"}`,
		"negative":     `{"name":"x","expires_in":-5}`,
		"zero":         `{"name":"x","expires_in":0}`,
		"too far":      `{"name":"x","expires_in":9999999999}`,
	} {
		w, m := e.do("POST", "/auth/tokens", body, "X-User", "u1")
		if w.Code != 422 || m["errors"] == nil {
			t.Fatalf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	if w, _ := e.do("POST", "/auth/tokens", `{"name":"ok"}`, "X-User", "u1"); w.Code != 201 {
		t.Fatalf("no expiry, no abilities: %d %s", w.Code, w.Body)
	}
}

func TestUnknownAbility422(t *testing.T) {
	e := newRouteEnv(t, func(c *tokens.RouteConfig) { c.AllowedAbilities = []string{"read", "write"} })
	w, m := e.do("POST", "/auth/tokens", `{"name":"x","abilities":["read","admin"]}`, "X-User", "u1")
	errs, _ := m["errors"].(map[string]any)
	if w.Code != 422 || errs["abilities"] == nil {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if w, _ := e.do("POST", "/auth/tokens", `{"name":"x","abilities":["read"]}`, "X-User", "u1"); w.Code != 201 {
		t.Fatalf("allowed ability: %d %s", w.Code, w.Body)
	}
	// Empty AllowedAbilities means anything goes.
	open := newRouteEnv(t, nil)
	if w, _ := open.do("POST", "/auth/tokens", `{"name":"x","abilities":["whatever"]}`, "X-User", "u1"); w.Code != 201 {
		t.Fatalf("open: %d %s", w.Code, w.Body)
	}
}

func TestCap50CountsOnlyLiveTokens(t *testing.T) {
	e := newRouteEnv(t, nil)
	ctx := context.Background()
	// 10 revoked and 5 expired tokens must not count.
	for i := 0; i < 10; i++ {
		_, rec := e.issue(t, "u1", nil)
		if _, err := e.store.Revoke(ctx, "u1", rec.ID); err != nil {
			t.Fatal(err)
		}
	}
	past := time.Now().Add(-time.Hour)
	for i := 0; i < 5; i++ {
		rec := tokens.Record{ID: fmt.Sprintf("old%d", i), UserID: "u1", ExpiresAt: &past, CreatedAt: time.Now()}
		if err := e.store.Create(ctx, rec, tokens.HashSecret("s")); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 49; i++ {
		e.issue(t, "u1", nil)
	}
	if w, _ := e.do("POST", "/auth/tokens", `{"name":"fiftieth"}`, "X-User", "u1"); w.Code != 201 {
		t.Fatalf("50th live token: %d %s", w.Code, w.Body)
	}
	w, m := e.do("POST", "/auth/tokens", `{"name":"fifty-first"}`, "X-User", "u1")
	if w.Code != 422 || m["errors"] == nil {
		t.Fatalf("51st: %d %s", w.Code, w.Body)
	}
	// Another user is unaffected.
	if w, _ := e.do("POST", "/auth/tokens", `{"name":"x"}`, "X-User", "u2"); w.Code != 201 {
		t.Fatalf("other user: %d", w.Code)
	}
	// Revoking one live token frees a slot for a new one.
	e.issue2(t)
}

// issue2 revokes one never-expiring live token of u1 through the route, then
// creates another through the route and expects 201.
func (e *routeEnv) issue2(t *testing.T) (*httptest.ResponseRecorder, tokens.Record) {
	t.Helper()
	list, _ := e.store.ListByUser(context.Background(), "u1")
	for _, r := range list {
		if r.RevokedAt == nil && r.ExpiresAt == nil {
			if w, _ := e.do("DELETE", "/auth/tokens/"+r.ID, "", "X-User", "u1"); w.Code != 200 {
				t.Fatalf("revoke: %d", w.Code)
			}
			w, _ := e.do("POST", "/auth/tokens", `{"name":"again"}`, "X-User", "u1")
			if w.Code != 201 {
				t.Fatalf("after revoke: %d %s", w.Code, w.Body)
			}
			return w, r
		}
	}
	t.Fatal("no live token")
	return nil, tokens.Record{}
}

func TestRevokeAnotherUsersToken404(t *testing.T) {
	e := newRouteEnv(t, nil)
	theirs, rec := e.issue(t, "u2", nil)
	w1, _ := e.do("DELETE", "/auth/tokens/"+rec.ID, "", "X-User", "u1")
	w2, _ := e.do("DELETE", "/auth/tokens/doesnotexist", "", "X-User", "u1")
	if w1.Code != 404 || w2.Code != 404 || w1.Body.String() != w2.Body.String() {
		t.Fatalf("foreign=%d %q missing=%d %q", w1.Code, w1.Body, w2.Code, w2.Body)
	}
	if w, _ := e.do("GET", "/auth/tokens", "", "Authorization", "Bearer "+theirs); w.Code != 200 {
		t.Fatalf("u2's token was revoked: %d", w.Code)
	}
	// The owner can revoke it, and twice is fine.
	if w, _ := e.do("DELETE", "/auth/tokens/"+rec.ID, "", "X-User", "u2"); w.Code != 200 {
		t.Fatalf("owner: %d", w.Code)
	}
	if w, _ := e.do("GET", "/auth/tokens", "", "Authorization", "Bearer "+theirs); w.Code != 401 {
		t.Fatalf("revoked token still works: %d", w.Code)
	}
}

func TestTokenCannotGrantAbilitiesItLacks(t *testing.T) {
	e := newRouteEnv(t, nil)
	read, _ := e.issue(t, "u1", []string{"read"})
	h := []string{"Authorization", "Bearer " + read}
	if w, _ := e.do("POST", "/auth/tokens", `{"name":"x","abilities":["read","write"]}`, h...); w.Code != 403 {
		t.Fatalf("escalation: %d %s", w.Code, w.Body)
	}
	if w, _ := e.do("POST", "/auth/tokens", `{"name":"x","abilities":["*"]}`, h...); w.Code != 403 {
		t.Fatalf("wildcard escalation: %d", w.Code)
	}
	if w, _ := e.do("POST", "/auth/tokens", `{"name":"x"}`, h...); w.Code != 201 {
		t.Fatalf("no abilities asked: %d %s", w.Code, w.Body)
	}
	if w, _ := e.do("POST", "/auth/tokens", `{"name":"x","abilities":["read"]}`, h...); w.Code != 201 {
		t.Fatalf("same ability: %d %s", w.Code, w.Body)
	}
	star, _ := e.issue(t, "u1", []string{"*"})
	if w, _ := e.do("POST", "/auth/tokens", `{"name":"x","abilities":["anything","*"]}`, "Authorization", "Bearer "+star); w.Code != 201 {
		t.Fatalf("star token: %d %s", w.Code, w.Body)
	}
	// A session login is not limited by abilities.
	if w, _ := e.do("POST", "/auth/tokens", `{"name":"x","abilities":["write"]}`, "X-User", "u1"); w.Code != 201 {
		t.Fatalf("session: %d", w.Code)
	}
}

func confirmStub(c *gctx.Context) error {
	if c.Header("X-Confirmed") == "" {
		c.AbortWithStatus(http.StatusLocked)
		return c.JSON(http.StatusLocked, map[string]string{"message": "Password confirmation required"})
	}
	return c.Next()
}

func TestDeleteAllNeedsConfirmWhenSet(t *testing.T) {
	e := newRouteEnv(t, func(c *tokens.RouteConfig) { c.Confirm = confirmStub })
	plain, _ := e.issue(t, "u1", nil)
	live := func() bool {
		w, _ := e.do("GET", "/auth/tokens", "", "Authorization", "Bearer "+plain)
		return w.Code == 200
	}
	if w, _ := e.do("DELETE", "/auth/tokens", "", "X-User", "u1"); w.Code != 423 || !live() {
		t.Fatalf("unconfirmed delete-all: %d", w.Code)
	}
	if w, _ := e.do("POST", "/auth/logout-everywhere", "", "X-User", "u1"); w.Code != 423 || !live() {
		t.Fatalf("unconfirmed logout-everywhere: %d", w.Code)
	}
	if len(e.revoke.users) != 0 {
		t.Fatal("revoked without confirmation")
	}
	// The single-token routes are not gated.
	if w, _ := e.do("GET", "/auth/tokens", "", "X-User", "u1"); w.Code != 200 {
		t.Fatalf("list gated: %d", w.Code)
	}
	if w, _ := e.do("DELETE", "/auth/tokens", "", "X-User", "u1", "X-Confirmed", "1"); w.Code != 200 || live() {
		t.Fatalf("confirmed delete-all: %d", w.Code)
	}
	// Without a Confirm middleware the routes are open to any logged-in caller.
	open := newRouteEnv(t, nil)
	if w, _ := open.do("DELETE", "/auth/tokens", "", "X-User", "u1"); w.Code != 200 {
		t.Fatalf("no confirm: %d", w.Code)
	}
}

func TestLogoutEverywhereKeepsCallerWithFreshJWT(t *testing.T) {
	e := newRouteEnv(t, nil)
	plain, _ := e.issue(t, "u1", nil)
	old, err := e.jwt.GenerateToken("u1")
	if err != nil {
		t.Fatal(err)
	}
	w, m := e.do("POST", "/auth/logout-everywhere", "", "Authorization", "Bearer "+old)
	if w.Code != 200 {
		t.Fatalf("code %d %s", w.Code, w.Body)
	}
	fresh, _ := m["token"].(string)
	if fresh == "" {
		t.Fatalf("no fresh token: %s", w.Body)
	}
	if len(e.revoke.users) != 1 || e.revoke.users[0] != "u1" {
		t.Fatalf("RevokeUser calls: %v", e.revoke.users)
	}
	if w, _ := e.do("GET", "/auth/tokens", "", "Authorization", "Bearer "+fresh); w.Code != 200 {
		t.Fatalf("fresh JWT rejected: %d %s", w.Code, w.Body)
	}
	if w, _ := e.do("GET", "/auth/tokens", "", "Authorization", "Bearer "+plain); w.Code != 401 {
		t.Fatalf("access token survived: %d", w.Code)
	}
}

func sessionPayload(uid string) []byte {
	return []byte(fmt.Sprintf(`{"id":"x","attributes":{%q:%q}}`, session.AuthUserKey, uid))
}

func TestLogoutEverywhereEndsOtherSessions(t *testing.T) {
	e := newRouteEnv(t, nil)
	for id, uid := range map[string]string{"cur-session-0000001": "u1", "other-session-000001": "u1", "third-session-000001": "u1", "u2-session-00000001": "u2"} {
		if err := e.driver.WriteUser(id, sessionPayload(uid), uid); err != nil {
			t.Fatal(err)
		}
	}
	w, m := e.do("POST", "/auth/logout-everywhere", "", "X-User", "u1", "X-Session", "cur-session-0000001")
	if w.Code != 200 {
		t.Fatalf("code %d %s", w.Code, w.Body)
	}
	if _, has := m["token"]; has {
		t.Fatalf("session caller got a JWT: %s", w.Body)
	}
	for id, want := range map[string]bool{"cur-session-0000001": true, "other-session-000001": false, "third-session-000001": false, "u2-session-00000001": true} {
		if _, err := e.driver.Read(id); (err == nil) != want {
			t.Fatalf("%s exists=%v want %v", id, err == nil, want)
		}
	}
}

func TestLogoutEverywhereRevokesAccessTokenCaller(t *testing.T) {
	e := newRouteEnv(t, nil)
	plain, _ := e.issue(t, "u1", []string{"*"})
	w, m := e.do("POST", "/auth/logout-everywhere", "", "Authorization", "Bearer "+plain)
	if w.Code != 200 {
		t.Fatalf("code %d %s", w.Code, w.Body)
	}
	if _, has := m["token"]; has || m["revoked_current_token"] != true {
		t.Fatalf("body %s", w.Body)
	}
	if w, _ := e.do("GET", "/auth/tokens", "", "Authorization", "Bearer "+plain); w.Code != 401 {
		t.Fatalf("token still works: %d", w.Code)
	}
}

// failingStore fails every call named in fail.
type failingStore struct {
	tokens.Store
	fail map[string]bool
}

var errStore = errors.New("store down")

func (f failingStore) ListByUser(ctx context.Context, u string) ([]tokens.Record, error) {
	if f.fail["list"] {
		return nil, errStore
	}
	return f.Store.ListByUser(ctx, u)
}

func (f failingStore) Create(ctx context.Context, r tokens.Record, h string) error {
	if f.fail["create"] {
		return errStore
	}
	return f.Store.Create(ctx, r, h)
}

func (f failingStore) Revoke(ctx context.Context, u, id string) (bool, error) {
	if f.fail["revoke"] {
		return false, errStore
	}
	return f.Store.Revoke(ctx, u, id)
}

func (f failingStore) RevokeAllForUser(ctx context.Context, u string) error {
	if f.fail["revokeall"] {
		return errStore
	}
	return f.Store.RevokeAllForUser(ctx, u)
}

func TestRouteStoreErrorIs500(t *testing.T) {
	for _, op := range []string{"list", "create", "revoke", "revokeall"} {
		t.Run(op, func(t *testing.T) {
			e := newRouteEnv(t, func(c *tokens.RouteConfig) {
				c.Store = failingStore{Store: c.Store, fail: map[string]bool{op: true}}
				c.Issuer = tokens.NewIssuer(c.Store)
			})
			cases := map[string][3]string{
				"list":      {"GET", "/auth/tokens", ""},
				"create":    {"POST", "/auth/tokens", `{"name":"x"}`},
				"revoke":    {"DELETE", "/auth/tokens/abc", ""},
				"revokeall": {"DELETE", "/auth/tokens", ""},
			}
			rc := cases[op]
			w, m := e.do(rc[0], rc[1], rc[2], "X-User", "u1")
			if w.Code != 500 || m["message"] == nil || strings.Contains(w.Body.String(), "store down") {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			if op == "revokeall" {
				w, m := e.do("POST", "/auth/logout-everywhere", "", "Authorization", "Bearer "+mustJWT(t, e))
				if w.Code != 500 || m["token"] != nil {
					t.Fatalf("logout-everywhere: %d %s", w.Code, w.Body)
				}
			}
		})
	}
	t.Run("revoker", func(t *testing.T) {
		e := newRouteEnv(t, nil)
		e.revoke.err = errStore
		w, m := e.do("POST", "/auth/logout-everywhere", "", "Authorization", "Bearer "+mustJWT(t, e))
		if w.Code != 500 || m["token"] != nil {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	})
}

func mustJWT(t *testing.T, e *routeEnv) string {
	t.Helper()
	tok, err := e.jwt.GenerateToken("u1")
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func (e *routeEnv) issueExp(t *testing.T, abilities []string, d time.Duration) (string, tokens.Record) {
	t.Helper()
	var exp time.Time
	if d > 0 {
		exp = time.Now().Add(d)
	}
	plain, rec, err := tokens.NewIssuer(e.store).Create(context.Background(), "u1", "p", abilities, exp)
	if err != nil {
		t.Fatal(err)
	}
	return plain, rec
}

func TestTokenCannotOutliveItsParent(t *testing.T) {
	e := newRouteEnv(t, nil)
	parent, prec := e.issueExp(t, []string{"read"}, time.Hour)
	h := []string{"Authorization", "Bearer " + parent}

	// Omitted expires_in is clamped to the parent's expiry.
	w, m := e.do("POST", "/auth/tokens", `{"name":"x","abilities":["read"]}`, h...)
	if w.Code != 201 {
		t.Fatalf("omitted: %d %s", w.Code, w.Body)
	}
	id, _, _ := tokens.SplitToken(m["token"].(string))
	child, _, _ := e.store.FindByID(context.Background(), id)
	if child.ExpiresAt == nil || child.ExpiresAt.After(*prec.ExpiresAt) {
		t.Fatalf("child expiry %v parent %v", child.ExpiresAt, prec.ExpiresAt)
	}
	// An explicit later expiry is a 422 on expires_in.
	w, m = e.do("POST", "/auth/tokens", `{"name":"x","abilities":["read"],"expires_in":7200}`, h...)
	errs, _ := m["errors"].(map[string]any)
	if w.Code != 422 || errs["expires_in"] == nil {
		t.Fatalf("later: %d %s", w.Code, w.Body)
	}
	// An earlier one is fine.
	if w, _ := e.do("POST", "/auth/tokens", `{"name":"x","abilities":["read"],"expires_in":600}`, h...); w.Code != 201 {
		t.Fatalf("earlier: %d %s", w.Code, w.Body)
	}
	// A never-expiring parent can mint never-expiring tokens.
	forever, _ := e.issueExp(t, []string{"read"}, 0)
	w, m = e.do("POST", "/auth/tokens", `{"name":"x","abilities":["read"]}`, "Authorization", "Bearer "+forever)
	at, _ := m["access_token"].(map[string]any)
	if w.Code != 201 || at["expires_at"] != nil {
		t.Fatalf("forever parent: %d %s", w.Code, w.Body)
	}
}

func TestBulkRoutesNeedFullAccessToken(t *testing.T) {
	e := newRouteEnv(t, nil)
	limited, lrec := e.issueExp(t, []string{"read"}, 0)
	empty, _ := e.issueExp(t, nil, 0)
	victim, _ := e.issueExp(t, []string{"x"}, 0)
	for _, tok := range []string{limited, empty} {
		h := []string{"Authorization", "Bearer " + tok}
		for _, rc := range [][2]string{{"DELETE", "/auth/tokens"}, {"POST", "/auth/logout-everywhere"}} {
			if w, m := e.do(rc[0], rc[1], "", h...); w.Code != 403 || m["message"] == nil {
				t.Fatalf("%s %s: %d %s", rc[0], rc[1], w.Code, w.Body)
			}
		}
	}
	if len(e.revoke.users) != 0 {
		t.Fatal("RevokeUser ran for a limited token")
	}
	if w, _ := e.do("GET", "/auth/tokens", "", "Authorization", "Bearer "+victim); w.Code != 200 {
		t.Fatalf("a token was revoked: %d", w.Code)
	}
	// Single-token management stays open to any token of the same user.
	if w, _ := e.do("DELETE", "/auth/tokens/"+lrec.ID, "", "Authorization", "Bearer "+limited); w.Code != 200 {
		t.Fatalf("revoke own: %d", w.Code)
	}
	star, _ := e.issueExp(t, []string{"*"}, 0)
	if w, _ := e.do("DELETE", "/auth/tokens", "", "Authorization", "Bearer "+star); w.Code != 200 {
		t.Fatalf("star delete-all: %d", w.Code)
	}
	star2, _ := e.issueExp(t, []string{"*"}, 0)
	if w, _ := e.do("POST", "/auth/logout-everywhere", "", "Authorization", "Bearer "+star2); w.Code != 200 {
		t.Fatalf("star logout-everywhere: %d", w.Code)
	}
}

func TestCreateInputHandling(t *testing.T) {
	e := newRouteEnv(t, nil)
	h := []string{"X-User", "u1"}
	if w, _ := e.do("POST", "/auth/tokens", `{"name":"   "}`, h...); w.Code != 422 {
		t.Fatalf("blank name: %d", w.Code)
	}
	if w, _ := e.do("POST", "/auth/tokens", `{"name":"x","abilities":[""]}`, h...); w.Code != 422 {
		t.Fatalf("empty ability: %d", w.Code)
	}
	if w, _ := e.do("POST", "/auth/tokens", `{"name":`, h...); w.Code != 400 {
		t.Fatalf("malformed: %d", w.Code)
	}
	if w, _ := e.do("POST", "/auth/tokens", `{"name":"x","expires_in":1.5}`, h...); w.Code != 400 {
		t.Fatalf("fractional: %d", w.Code)
	}
	w, m := e.do("POST", "/auth/tokens", `{"name":"  padded  ","abilities":["b","a","b","a"]}`, h...)
	at, _ := m["access_token"].(map[string]any)
	if w.Code != 201 || at["name"] != "padded" || fmt.Sprint(at["abilities"]) != "[b a]" {
		t.Fatalf("trim/dedupe: %d %s", w.Code, w.Body)
	}
}

// Revoking is idempotent: the owner revoking the same token twice gets 200
// both times (Store.Revoke reports true for an already revoked own token).
func TestRevokeSameTokenTwice(t *testing.T) {
	e := newRouteEnv(t, nil)
	_, rec := e.issue(t, "u1", nil)
	for i := 0; i < 2; i++ {
		if w, _ := e.do("DELETE", "/auth/tokens/"+rec.ID, "", "X-User", "u1"); w.Code != 200 {
			t.Fatalf("attempt %d: %d", i, w.Code)
		}
	}
}

func TestQuoteTruncatesOnRuneBoundary(t *testing.T) {
	e := newRouteEnv(t, func(c *tokens.RouteConfig) { c.AllowedAbilities = []string{"read"} })
	long := strings.Repeat("é", 30) // 60 bytes
	w, _ := e.do("POST", "/auth/tokens", `{"name":"x","abilities":["`+long+`"]}`, "X-User", "u1")
	if w.Code != 422 || !json.Valid(w.Body.Bytes()) || strings.Contains(w.Body.String(), "\ufffd") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}
