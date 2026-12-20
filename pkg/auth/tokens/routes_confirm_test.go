package tokens_test

import (
	"testing"
	"time"

	"github.com/golaravel/golaravel/pkg/auth"
	"github.com/golaravel/golaravel/pkg/auth/confirm"
	"github.com/golaravel/golaravel/pkg/auth/signed"
	"github.com/golaravel/golaravel/pkg/auth/tokens"
	gctx "github.com/golaravel/golaravel/pkg/context"
	"github.com/golaravel/golaravel/pkg/ratelimit"
	"github.com/golaravel/golaravel/pkg/session"
)

// TestBulkRoutesBehindRequire wires the real confirm.Require into
// RouteConfig.Confirm and proves the pieces compose.
func TestBulkRoutesBehindRequire(t *testing.T) {
	old := ratelimit.GetStore()
	t.Cleanup(func() { ratelimit.SetStore(old) })
	ratelimit.SetStore(ratelimit.NewMemoryStore())

	now := time.Now()
	cfg := confirm.Config{
		Signer: signed.New([]byte("confirm-key")),
		Window: time.Minute,
		Now:    func() time.Time { return now },
		Binding: func(c *gctx.Context) string {
			if r := tokens.Current(c); r != nil {
				return r.ID
			}
			return ""
		},
	}
	check := func(_ auth.Authenticatable, pw string) bool { return pw == "secret" }

	// One shared session per X-Session id, so the stamp survives requests.
	sessions := map[string]*session.Session{}
	e := newRouteEnv(t, func(rc *tokens.RouteConfig) {
		inner := rc.Guard
		rc.Guard = func(c *gctx.Context) error {
			if sid := c.Header("X-Shared-Session"); sid != "" {
				if sessions[sid] == nil {
					sessions[sid] = session.NewSession(sid)
				}
				c.Set(session.ContextSessionKey, sessions[sid])
			}
			return inner(c)
		}
		rc.Confirm = confirm.Require(cfg)
		cfg.Guard = rc.Guard
	})
	// Real confirm routes: the proof route (token callers) and a session
	// confirm route.
	confirm.RegisterRoute(e.app.Router, cfg, check)
	e.app.Router.POST("/confirm-session", cfg.Guard, func(c *gctx.Context) error {
		if err := confirm.Confirm(c, auth.User(c), "secret", check); err != nil {
			return c.JSON(422, map[string]any{"message": err.Error()})
		}
		return c.JSON(200, map[string]any{"ok": true})
	})

	live := func(tok string) bool {
		w, _ := e.do("GET", "/auth/tokens", "", "Authorization", "Bearer "+tok)
		return w.Code == 200
	}
	bulk := [][2]string{{"DELETE", "/auth/tokens"}, {"POST", "/auth/logout-everywhere"}}

	// Session caller: 423 and nothing mutated, then 200 after confirming.
	victim, _ := e.issue(t, "u1", []string{"x"})
	sess := []string{"X-User", "u1", "X-Shared-Session", "s1"}
	for _, rc := range bulk {
		if w, _ := e.do(rc[0], rc[1], "", sess...); w.Code != 423 {
			t.Fatalf("session %s %s unconfirmed: %d %s", rc[0], rc[1], w.Code, w.Body)
		}
	}
	if len(e.revoke.users) != 0 || !live(victim) {
		t.Fatalf("mutated before confirmation: revoked=%v live=%v", e.revoke.users, live(victim))
	}
	if w, _ := e.do("POST", "/confirm-session", "", sess...); w.Code != 200 {
		t.Fatalf("confirm session: %d %s", w.Code, w.Body)
	}
	if w, _ := e.do("POST", "/auth/logout-everywhere", "", sess...); w.Code != 200 || len(e.revoke.users) != 1 {
		t.Fatalf("session logout-everywhere after confirm: %d %s", w.Code, w.Body)
	}
	if live(victim) {
		t.Fatal("token survived logout-everywhere")
	}

	// Access-token callers holding "*": proof path, bound to the token.
	tokA, _ := e.issue(t, "u1", []string{"*"})
	tokB, _ := e.issue(t, "u1", []string{"*"})
	other, _ := e.issue(t, "u1", []string{"x"})
	e.revoke.users = nil
	bearer := func(tok string, extra ...string) []string {
		return append([]string{"Authorization", "Bearer " + tok}, extra...)
	}
	for _, rc := range bulk {
		if w, _ := e.do(rc[0], rc[1], "", bearer(tokA)...); w.Code != 423 {
			t.Fatalf("token %s %s unconfirmed: %d %s", rc[0], rc[1], w.Code, w.Body)
		}
	}
	if len(e.revoke.users) != 0 || !live(tokA) || !live(other) {
		t.Fatal("mutated before confirmation")
	}
	w, m := e.do("POST", "/auth/confirm-password", `{"password":"secret"}`, bearer(tokA)...)
	proof, _ := m["confirmation"].(string)
	if w.Code != 200 || proof == "" {
		t.Fatalf("mint proof: %d %s", w.Code, w.Body)
	}
	// A proof minted for token A is rejected for token B.
	for _, rc := range bulk {
		if w, _ := e.do(rc[0], rc[1], "", bearer(tokB, confirm.ProofHeader, proof)...); w.Code != 423 {
			t.Fatalf("proof for A accepted for B on %s %s: %d", rc[0], rc[1], w.Code)
		}
	}
	if len(e.revoke.users) != 0 || !live(tokB) || !live(other) {
		t.Fatal("mutated by another token's proof")
	}
	// Past the window the proof is dead.
	now = now.Add(2 * time.Minute)
	if w, _ := e.do("DELETE", "/auth/tokens", "", bearer(tokA, confirm.ProofHeader, proof)...); w.Code != 423 {
		t.Fatalf("expired proof: %d", w.Code)
	}
	now = now.Add(-2 * time.Minute)
	// The right token with its own proof passes.
	w, _ = e.do("DELETE", "/auth/tokens", "", bearer(tokA, confirm.ProofHeader, proof)...)
	if w.Code != 200 {
		t.Fatalf("own proof: %d %s", w.Code, w.Body)
	}
	if live(tokB) || live(other) {
		t.Fatal("delete-all left tokens alive")
	}
}
