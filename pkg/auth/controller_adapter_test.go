package auth_test

// Adapter-level tests: WorkflowController parses HTTP, calls auth.Accounts
// and maps its typed outcomes and errors back to JSON and status codes.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/golaravel/golaravel/pkg/auth"
	"github.com/golaravel/golaravel/pkg/auth/tokens"
	gcontext "github.com/golaravel/golaravel/pkg/context"
	"github.com/golaravel/golaravel/pkg/golaravel"
	"github.com/golaravel/golaravel/pkg/hash"
	"github.com/golaravel/golaravel/pkg/ratelimit"
	"github.com/golaravel/golaravel/pkg/session"
)

const (
	adapterSecret = "adapter-secret-test-32-characters!"
	adapterPass   = "correct-horse-1"
)

type adapterEnv struct {
	app   *golaravel.Engine
	ctrl  *auth.WorkflowController
	users map[string]*auth.SimpleWorkflowUser // by email
	u     *auth.SimpleWorkflowUser
}

func newAdapterEnv(t *testing.T, mut func(*auth.WorkflowConfig)) *adapterEnv {
	t.Helper()
	ratelimit.SetStore(ratelimit.NewMemoryStore())
	pw, err := hash.Make(adapterPass)
	if err != nil {
		t.Fatal(err)
	}
	e := &adapterEnv{users: map[string]*auth.SimpleWorkflowUser{}}
	e.u = &auth.SimpleWorkflowUser{ID: "u1", Email: "ann@example.com", PasswordHash: pw}
	e.users[e.u.Email] = e.u
	byID := func(id string) *auth.SimpleWorkflowUser {
		for _, u := range e.users {
			if u.ID == id {
				return u
			}
		}
		return nil
	}
	cfg := auth.WorkflowConfig{
		SecretKey: adapterSecret,
		Callbacks: auth.WorkflowCallbacks{
			FindByEmail: func(_ context.Context, email string) (auth.AuthenticatableUser, error) {
				if u, ok := e.users[email]; ok {
					return u, nil
				}
				return nil, errors.New("not found")
			},
			FindByID: func(_ context.Context, id string) (auth.AuthenticatableUser, error) {
				if u := byID(id); u != nil {
					return u, nil
				}
				return nil, errors.New("not found")
			},
			UpdatePassword: func(_ context.Context, id, h string) error {
				if u := byID(id); u != nil {
					u.PasswordHash = h
					return nil
				}
				return errors.New("not found")
			},
			EnableTwoFactor: func(_ context.Context, id, secret string, codes []string) error {
				u := byID(id)
				u.TwoFactorEnabled, u.TwoFactorSecret, u.RecoveryCodes = true, secret, codes
				return nil
			},
			DisableTwoFactor: func(_ context.Context, id string) error {
				u := byID(id)
				u.TwoFactorEnabled, u.TwoFactorSecret, u.RecoveryCodes = false, "", nil
				return nil
			},
			UpdateRecoveryCodes: func(_ context.Context, id string, codes []string) error {
				byID(id).RecoveryCodes = codes
				return nil
			},
		},
	}
	if mut != nil {
		mut(&cfg)
	}
	e.ctrl = auth.NewWorkflowController(cfg)
	e.app = golaravel.New()
	e.ctrl.RegisterRoutes(e.app.Router, "/auth")
	return e
}

func (e *adapterEnv) token(t *testing.T) string {
	t.Helper()
	tok, err := auth.NewJWTManager(adapterSecret, time.Hour).GenerateToken("u1")
	if err != nil {
		t.Fatal(err)
	}
	return tok
}

func (e *adapterEnv) post(path, body, bearer string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "198.51.100.7:4000"
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	rec := httptest.NewRecorder()
	e.app.ServeHTTP(rec, req)
	return rec
}

func decode(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &m); err != nil {
		t.Fatalf("not JSON (%d): %s", rec.Code, rec.Body.String())
	}
	return m
}

func loginBody(pw string) string {
	return `{"email":"ann@example.com","password":"` + pw + `"}`
}

// ---- throttling ---------------------------------------------------------

func TestAdapterThrottledIs429WithSameBodyAndHeader(t *testing.T) {
	e := newAdapterEnv(t, nil)
	for i := 0; i < auth.LoginAttempts; i++ {
		if rec := e.post("/auth/login", loginBody("wrong"), ""); rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: %d", i, rec.Code)
		}
	}
	rec := e.post("/auth/login", loginBody(adapterPass), "")
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("want 429, got %d: %s", rec.Code, rec.Body.String())
	}
	body := decode(t, rec)
	secs, _ := body["retry_after"].(float64)
	if body["error"] != "Too Many Attempts" || secs < 1 {
		t.Fatalf("body: %v", body)
	}
	if want := "Too many attempts. Please try again in " + strconv.Itoa(int(secs)) + " seconds."; body["message"] != want {
		t.Fatalf("message %q, want %q", body["message"], want)
	}
	if got := rec.Header().Get("Retry-After"); got != strconv.Itoa(int(secs)) {
		t.Fatalf("Retry-After %q, body retry_after %v", got, secs)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
		t.Fatalf("content type %q", ct)
	}
}

type failingLimiter struct{ ratelimit.Store }

func (failingLimiter) Hit(string, int, time.Duration) (ratelimit.Result, error) {
	return ratelimit.Result{}, errors.New("redis down")
}
func (failingLimiter) Status(string, int, time.Duration) (ratelimit.Result, error) {
	return ratelimit.Result{}, errors.New("redis down")
}

func TestAdapterLimiterDownFailsClosedWith503(t *testing.T) {
	e := newAdapterEnv(t, nil)
	tok := e.token(t)
	ratelimit.SetStore(failingLimiter{ratelimit.NewMemoryStore()})
	t.Cleanup(func() { ratelimit.SetStore(ratelimit.NewMemoryStore()) })

	for name, c := range map[string]struct{ path, body, bearer string }{
		"login":     {"/auth/login", loginBody(adapterPass), ""},
		"forgot":    {"/auth/forgot-password", `{"email":"ann@example.com"}`, ""},
		"challenge": {"/auth/two-factor-challenge", `{"two_factor_token":"x","code":"123456"}`, ""},
		"disable":   {"/auth/two-factor/disable", `{"password":"` + adapterPass + `"}`, tok},
	} {
		rec := e.post(c.path, c.body, c.bearer)
		// The challenge route rejects a bad challenge before it needs the limiter.
		if name == "challenge" {
			if rec.Code == http.StatusOK {
				t.Fatalf("%s: %d", name, rec.Code)
			}
			continue
		}
		if rec.Code != http.StatusServiceUnavailable {
			t.Fatalf("%s: want 503, got %d: %s", name, rec.Code, rec.Body.String())
		}
		if decode(t, rec)["message"] == nil {
			t.Fatalf("%s: want a JSON message: %s", name, rec.Body.String())
		}
	}
}

func TestAdapterSuccessfulLoginResetsTheCounter(t *testing.T) {
	e := newAdapterEnv(t, nil)
	for i := 0; i < auth.LoginAttempts-1; i++ {
		e.post("/auth/login", loginBody("wrong"), "")
	}
	if rec := e.post("/auth/login", loginBody(adapterPass), ""); rec.Code != http.StatusOK {
		t.Fatalf("login: %d %s", rec.Code, rec.Body.String())
	}
	// Without a reset the next wrong attempts would hit the cap right away.
	for i := 0; i < auth.LoginAttempts-1; i++ {
		if rec := e.post("/auth/login", loginBody("wrong"), ""); rec.Code != http.StatusUnauthorized {
			t.Fatalf("after success, attempt %d: %d", i, rec.Code)
		}
	}
}

// ---- login shapes -------------------------------------------------------

func TestAdapterLoginShapes(t *testing.T) {
	e := newAdapterEnv(t, nil)
	rec := e.post("/auth/login", loginBody("nope"), "")
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("bad password: %d", rec.Code)
	}
	if b := decode(t, rec); b["error"] != "Unauthorized" || b["message"] != "Invalid email or password" {
		t.Fatalf("bad credentials body: %v", b)
	}
	unknown := e.post("/auth/login", `{"email":"nobody@example.com","password":"x"}`, "")
	if unknown.Code != http.StatusUnauthorized || unknown.Body.String() != rec.Body.String() {
		t.Fatalf("unknown user must look the same: %d %s", unknown.Code, unknown.Body.String())
	}
	ok := decode(t, e.post("/auth/login", loginBody(adapterPass), ""))
	user, _ := ok["user"].(map[string]any)
	if ok["two_factor"] != false || ok["token"] == "" || user["id"] != "u1" || user["email"] != "ann@example.com" {
		t.Fatalf("success body: %v", ok)
	}

	e.u.TwoFactorEnabled, e.u.TwoFactorSecret = true, "JBSWY3DPEHPK3PXP"
	ch := decode(t, e.post("/auth/login", loginBody(adapterPass), ""))
	if ch["two_factor"] != true || ch["two_factor_token"] == "" || ch["token"] != nil {
		t.Fatalf("challenge body: %v", ch)
	}
}

// ---- 2FA setup ----------------------------------------------------------

func TestAdapterEnableWhileEnabledIsConflict(t *testing.T) {
	e := newAdapterEnv(t, nil)
	tok := e.token(t)
	e.u.TwoFactorEnabled, e.u.TwoFactorSecret = true, "JBSWY3DPEHPK3PXP"
	rec := e.post("/auth/two-factor/enable", "", tok)
	if rec.Code != http.StatusConflict {
		t.Fatalf("want 409, got %d: %s", rec.Code, rec.Body.String())
	}
	b := decode(t, rec)
	if msg, _ := b["message"].(string); !strings.Contains(strings.ToLower(msg), "disable") {
		t.Fatalf("message should tell the client to disable first: %v", b)
	}
	if b["secret"] != nil {
		t.Fatal("must not hand out a new secret")
	}
}

func TestAdapterConfirmReturnsTheRecoveryCodesShownAtEnable(t *testing.T) {
	e := newAdapterEnv(t, nil)
	tok := e.token(t)
	init := decode(t, e.post("/auth/two-factor/enable", "", tok))
	secret, _ := init["secret"].(string)
	shown, _ := init["recovery_codes"].([]any)
	if secret == "" || len(shown) == 0 {
		t.Fatalf("enable: %v", init)
	}
	code, _ := auth.NewTOTPManager().GenerateCode(secret)
	rec := e.post("/auth/two-factor/confirm", fmt.Sprintf(`{"secret":%q,"code":%q}`, secret, code), tok)
	if rec.Code != http.StatusOK {
		t.Fatalf("confirm: %d %s", rec.Code, rec.Body.String())
	}
	b := decode(t, rec)
	got, _ := b["recovery_codes"].([]any)
	if len(got) != len(shown) || got[0] != shown[0] {
		t.Fatalf("confirm must return the codes that were stored: %v vs %v", got, shown)
	}
	if b["message"] != "Two-factor authentication confirmed and enabled." {
		t.Fatalf("message: %v", b["message"])
	}
	if !e.u.TwoFactorEnabled {
		t.Fatal("2FA not enabled")
	}
	// A wrong code keeps the old body.
	e2 := newAdapterEnv(t, nil)
	i2 := decode(t, e2.post("/auth/two-factor/enable", "", e2.token(t)))
	bad := e2.post("/auth/two-factor/confirm", fmt.Sprintf(`{"secret":%q,"code":"000000"}`, i2["secret"]), e2.token(t))
	if bad.Code != http.StatusUnprocessableEntity {
		t.Fatalf("wrong code: %d", bad.Code)
	}
	if m := decode(t, bad); m["message"] != "The provided two-factor confirmation code was invalid." {
		t.Fatalf("body: %v", m)
	}
}

func TestAdapterDisableProofMapping(t *testing.T) {
	e := newAdapterEnv(t, nil)
	tok := e.token(t)
	e.u.TwoFactorEnabled, e.u.TwoFactorSecret = true, "JBSWY3DPEHPK3PXP"
	_, hashed, _ := auth.NewTOTPManager().GenerateRecoveryCodes(2)
	e.u.RecoveryCodes = hashed

	rec := e.post("/auth/two-factor/disable", `{}`, tok)
	if rec.Code != http.StatusUnprocessableEntity || !e.u.TwoFactorEnabled {
		t.Fatalf("no proof: %d", rec.Code)
	}
	if m := decode(t, rec); m["message"] != "Confirm with your password or a current two-factor code." {
		t.Fatalf("body: %v", m)
	}
	// A recovery code in the code field is not proof.
	plain, hashed2, _ := auth.NewTOTPManager().GenerateRecoveryCodes(1)
	e.u.RecoveryCodes = hashed2
	if rec := e.post("/auth/two-factor/disable", fmt.Sprintf(`{"code":%q}`, plain[0]), tok); rec.Code != http.StatusUnprocessableEntity || !e.u.TwoFactorEnabled {
		t.Fatalf("recovery code accepted for disable: %d", rec.Code)
	}
	code, _ := auth.NewTOTPManager().GenerateCode(e.u.TwoFactorSecret)
	rec = e.post("/auth/two-factor/disable", fmt.Sprintf(`{"code":%q}`, code), tok)
	if rec.Code != http.StatusOK || e.u.TwoFactorEnabled {
		t.Fatalf("disable with code: %d %s", rec.Code, rec.Body.String())
	}
	b := decode(t, rec)
	if b["message"] != "Two-factor authentication disabled." || b["token"] == nil || b["token"] == "" {
		t.Fatalf("body must keep the message and carry a fresh token: %v", b)
	}
}

// ---- revocation, reissue ------------------------------------------------

type failingUserRevoker struct{ auth.Revoker }

func (failingUserRevoker) RevokeUser(context.Context, string) error { return errors.New("store down") }

func memRev() auth.Revoker {
	return tokens.NewRevocations(tokens.NewMemoryRevocationStore(), func(error) {})
}

func TestAdapterRevocationFailureIs500NeverSilent200(t *testing.T) {
	e := newAdapterEnv(t, func(c *auth.WorkflowConfig) { c.Revoker = failingUserRevoker{memRev()} })
	tok := e.token(t)
	e.u.TwoFactorEnabled, e.u.TwoFactorSecret = true, "JBSWY3DPEHPK3PXP"

	rec := e.post("/auth/two-factor/disable", `{"password":"`+adapterPass+`"}`, tok)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("disable: want 500, got %d: %s", rec.Code, rec.Body.String())
	}
	if m := decode(t, rec); m["message"] == nil || m["token"] != nil {
		t.Fatalf("disable body: %v", m)
	}
	if e.u.TwoFactorEnabled {
		t.Fatal("the change was applied: 2FA must be off")
	}

	rec = e.post("/auth/change-password", `{"current_password":"`+adapterPass+`","password":"brandNewPassw0rd"}`, tok)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("change password: want 500, got %d: %s", rec.Code, rec.Body.String())
	}
	if m := decode(t, rec); m["message"] == nil || m["token"] != nil {
		t.Fatalf("change body: %v", m)
	}
	if !hash.Check("brandNewPassw0rd", e.u.PasswordHash) {
		t.Fatal("the password change was applied")
	}
}

func TestAdapterChangePasswordReissuesJWTAndRevokesOld(t *testing.T) {
	rev := memRev()
	e := newAdapterEnv(t, func(c *auth.WorkflowConfig) { c.Revoker = rev })
	old := e.token(t)
	probe := func(tok string) int { return e.post("/auth/two-factor/enable", "", tok).Code }
	if probe(old) == http.StatusUnauthorized {
		t.Fatal("old token should work first")
	}
	// Wrong current password: 422, nothing changes.
	if rec := e.post("/auth/change-password", `{"current_password":"nope","password":"brandNewPassw0rd"}`, old); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("wrong current: %d %s", rec.Code, rec.Body.String())
	}
	rec := e.post("/auth/change-password", `{"current_password":"`+adapterPass+`","password":"brandNewPassw0rd"}`, old)
	if rec.Code != http.StatusOK {
		t.Fatalf("change: %d %s", rec.Code, rec.Body.String())
	}
	fresh, _ := decode(t, rec)["token"].(string)
	if fresh == "" || fresh == old {
		t.Fatalf("no fresh token: %s", rec.Body.String())
	}
	if probe(old) != http.StatusUnauthorized {
		t.Fatal("the old token must be revoked, even one issued in the same second")
	}
	if probe(fresh) == http.StatusUnauthorized {
		t.Fatal("the fresh token must work")
	}
}

func TestAdapterConfirmAndDisableReissueJWT(t *testing.T) {
	rev := memRev()
	e := newAdapterEnv(t, func(c *auth.WorkflowConfig) { c.Revoker = rev })
	old := e.token(t)
	probe := func(tok string) int { return e.post("/auth/two-factor/enable", "", tok).Code }

	init := decode(t, e.post("/auth/two-factor/enable", "", old))
	secret := init["secret"].(string)
	code, _ := auth.NewTOTPManager().GenerateCode(secret)
	rec := e.post("/auth/two-factor/confirm", fmt.Sprintf(`{"secret":%q,"code":%q}`, secret, code), old)
	if rec.Code != http.StatusOK {
		t.Fatalf("confirm: %d %s", rec.Code, rec.Body.String())
	}
	fresh, _ := decode(t, rec)["token"].(string)
	if fresh == "" {
		t.Fatalf("confirm must reissue: %s", rec.Body.String())
	}
	if c := probe(old); c != http.StatusUnauthorized {
		t.Fatalf("old token after confirm: %d", c)
	}
	rec = e.post("/auth/two-factor/disable", `{"password":"`+adapterPass+`"}`, fresh)
	if rec.Code != http.StatusOK {
		t.Fatalf("disable: %d %s", rec.Code, rec.Body.String())
	}
	fresh2, _ := decode(t, rec)["token"].(string)
	if fresh2 == "" || probe(fresh) != http.StatusUnauthorized || probe(fresh2) == http.StatusUnauthorized {
		t.Fatalf("disable must revoke the used token and issue a working one: %s", rec.Body.String())
	}
}

// A caller on a personal access token passes no JWT claims: they get no JWT
// and are told their access token no longer works.
type fakePAT struct{}

func (fakePAT) RevokeAllForUser(context.Context, string) error { return nil }

func TestAdapterChangePasswordTellsAccessTokenCallers(t *testing.T) {
	e := newAdapterEnv(t, func(c *auth.WorkflowConfig) { c.PersonalTokens = fakePAT{} })
	e.app.Router.POST("/pat/change-password",
		func(c *golaravelContext) error {
			c.Set(auth.ContextUserKey, &auth.SimpleUser{ID: "u1"})
			return c.Next()
		},
		e.ctrl.ChangePassword)
	rec := e.post("/pat/change-password", `{"current_password":"`+adapterPass+`","password":"brandNewPassw0rd"}`, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("change: %d %s", rec.Code, rec.Body.String())
	}
	b := decode(t, rec)
	if b["access_token_revoked"] != true || b["token"] != nil {
		t.Fatalf("an access-token caller gets no JWT: %v", b)
	}
}

// ---- session callers ----------------------------------------------------

func TestAdapterSessionCallerGetsANewSession(t *testing.T) {
	driver := session.NewMemoryDriver()
	mgr := session.NewManager(session.Config{Driver: driver, SecretKey: "session-test-key"})
	e := newAdapterEnv(t, func(c *auth.WorkflowConfig) { c.Sessions = mgr })
	users := auth.UserProviderFunc(func(id string) (auth.Authenticatable, error) {
		if id == "u1" {
			return e.u, nil
		}
		return nil, errors.New("not found")
	})
	guard := auth.SessionGuard(users)
	e.app.Router.POST("/s/login", session.StartSession(mgr), func(c *golaravelContext) error {
		if err := auth.Login(c, e.u); err != nil {
			return err
		}
		return c.JSON(200, map[string]string{"ok": "1"})
	})
	e.app.Router.POST("/s/change-password", session.StartSession(mgr), guard, e.ctrl.ChangePassword)
	e.app.Router.POST("/s/two-factor/disable", session.StartSession(mgr), guard, e.ctrl.TwoFactorDisable)
	e.app.Router.GET("/s/whoami", session.StartSession(mgr), guard, func(c *golaravelContext) error {
		return c.String(200, "%s", auth.User(c).GetAuthIdentifier())
	})

	do := func(method, path, body string, cookies []*http.Cookie) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		for _, ck := range cookies {
			req.AddCookie(ck)
		}
		rec := httptest.NewRecorder()
		e.app.ServeHTTP(rec, req)
		return rec
	}
	first := do("POST", "/s/login", "", nil).Result().Cookies()
	if len(first) == 0 || do("GET", "/s/whoami", "", first).Code != 200 {
		t.Fatal("login by session failed")
	}
	// A second device of the same user.
	other := do("POST", "/s/login", "", nil).Result().Cookies()

	rec := do("POST", "/s/change-password", `{"current_password":"`+adapterPass+`","password":"brandNewPassw0rd"}`, first)
	if rec.Code != http.StatusOK {
		t.Fatalf("change: %d %s", rec.Code, rec.Body.String())
	}
	fresh := rec.Result().Cookies()
	if len(fresh) == 0 {
		t.Fatal("no new session cookie issued")
	}
	if b := decode(t, rec); b["token"] != nil {
		t.Fatalf("session callers get a session, not a token: %v", b)
	}
	if c := do("GET", "/s/whoami", "", fresh).Code; c != 200 {
		t.Fatalf("the new session must be logged in: %d", c)
	}
	if c := do("GET", "/s/whoami", "", first).Code; c != http.StatusUnauthorized {
		t.Fatalf("the old session must be gone: %d", c)
	}
	if c := do("GET", "/s/whoami", "", other).Code; c != http.StatusUnauthorized {
		t.Fatalf("other devices must be logged out: %d", c)
	}

	// Disabling 2FA does the same.
	e.u.TwoFactorEnabled, e.u.TwoFactorSecret = true, "JBSWY3DPEHPK3PXP"
	rec = do("POST", "/s/two-factor/disable", `{"password":"brandNewPassw0rd"}`, fresh)
	if rec.Code != http.StatusOK {
		t.Fatalf("disable: %d %s", rec.Code, rec.Body.String())
	}
	fresh2 := rec.Result().Cookies()
	if len(fresh2) == 0 || do("GET", "/s/whoami", "", fresh2).Code != 200 || do("GET", "/s/whoami", "", fresh).Code != http.StatusUnauthorized {
		t.Fatal("disable must end the old session and start a new one")
	}
}

// ---- reset, verification deltas ----------------------------------------

func TestAdapterResetFinishIsUniformForInvalidCases(t *testing.T) {
	store := auth.NewMemoryResetTokenStore()
	e := newAdapterEnv(t, func(c *auth.WorkflowConfig) { c.ResetTokens = store })
	broker := auth.NewPasswordResetBrokerWithStore(store, time.Hour)
	// A valid token for an address that has no account (any more).
	ghost, _ := broker.CreateToken("ghost@example.com")
	good, _ := broker.CreateToken("ann@example.com")
	body := func(email, token string) string {
		return fmt.Sprintf(`{"email":%q,"token":%q,"password":"brandNewPassw0rd"}`, email, token)
	}
	wrong := e.post("/auth/reset-password", body("ann@example.com", "nope"), "")
	if wrong.Code != http.StatusUnprocessableEntity {
		t.Fatalf("wrong token: %d", wrong.Code)
	}
	gone := e.post("/auth/reset-password", body("ghost@example.com", ghost), "")
	if gone.Code != wrong.Code || gone.Body.String() != wrong.Body.String() {
		t.Fatalf("unknown user must look like a wrong token: %d %s vs %d %s", gone.Code, gone.Body.String(), wrong.Code, wrong.Body.String())
	}
	if rec := e.post("/auth/reset-password", body("ann@example.com", good), ""); rec.Code != http.StatusOK {
		t.Fatalf("good token: %d %s", rec.Code, rec.Body.String())
	}
	if rec := e.post("/auth/reset-password", body("ann@example.com", good), ""); rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("a reset token is single use: %d", rec.Code)
	}
}

func TestAdapterForgotPasswordIsUniform(t *testing.T) {
	e := newAdapterEnv(t, nil)
	known := e.post("/auth/forgot-password", `{"email":"ann@example.com"}`, "")
	unknown := e.post("/auth/forgot-password", `{"email":"nobody@example.com"}`, "")
	if known.Code != http.StatusOK || known.Body.String() != unknown.Body.String() || unknown.Code != http.StatusOK {
		t.Fatalf("known %d %s, unknown %d %s", known.Code, known.Body.String(), unknown.Code, unknown.Body.String())
	}
	if decode(t, known)["message"] != "We have emailed your password reset link." {
		t.Fatalf("body: %s", known.Body.String())
	}
}

func TestAdapterVerifyEmailUniformFailure(t *testing.T) {
	e := newAdapterEnv(t, func(c *auth.WorkflowConfig) {
		c.Callbacks.MarkEmailVerified = func(_ context.Context, id string) error { return nil }
	})
	get := func(q string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		e.app.ServeHTTP(rec, httptest.NewRequest("GET", "/auth/verify-email?"+q, nil))
		return rec
	}
	a := get("id=u1&expires=1&signature=zz")
	b := get("id=nobody&hash=00&expires=99999999999&signature=zz")
	c := get("id=u1&hash=00&expires=notanumber&signature=zz")
	if a.Code != b.Code || b.Code != c.Code || a.Body.String() != b.Body.String() || b.Body.String() != c.Body.String() {
		t.Fatalf("all invalid links must answer the same: %d/%d/%d", a.Code, b.Code, c.Code)
	}
	if a.Code < 400 {
		t.Fatalf("invalid link accepted: %d", a.Code)
	}
}

// ---- register -----------------------------------------------------------

func TestAdapterRegisterShapes(t *testing.T) {
	e := newAdapterEnv(t, func(c *auth.WorkflowConfig) {
		c.Callbacks.CreateUser = func(_ context.Context, email, h, name string) (auth.AuthenticatableUser, error) {
			return &auth.SimpleWorkflowUser{ID: "n1", Email: email, PasswordHash: h}, nil
		}
	})
	dup := e.post("/auth/register", `{"name":"Ann","email":"ann@example.com","password":"securePassword123"}`, "")
	if dup.Code != http.StatusUnprocessableEntity {
		t.Fatalf("taken: %d", dup.Code)
	}
	if m := decode(t, dup); m["message"] != "The given data was invalid." {
		t.Fatalf("taken body: %v", m)
	}
	ok := e.post("/auth/register", `{"name":"Bo","email":"bo@example.com","password":"securePassword123"}`, "")
	if ok.Code != http.StatusCreated {
		t.Fatalf("register: %d %s", ok.Code, ok.Body.String())
	}
	if m := decode(t, ok); m["token"] == "" || m["user"].(map[string]any)["id"] != "n1" {
		t.Fatalf("body: %v", m)
	}
}

// golaravelContext keeps the handler signatures above short.
type golaravelContext = gcontext.Context
