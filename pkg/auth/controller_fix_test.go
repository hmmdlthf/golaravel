package auth_test

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/golaravel/golaravel/pkg/auth"
)

func verifyLink(t *testing.T, e *adapterEnv, base string) url.Values {
	t.Helper()
	b := auth.NewEmailVerificationBroker(adapterSecret)
	u, err := url.Parse(b.GenerateSignedURL(base, "u1", e.u.Email, time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	return u.Query()
}

func (e *adapterEnv) get(path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	e.app.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
	return rec
}

func TestAdapterVerifyIgnoresExtraParamsButNotTampering(t *testing.T) {
	marked := 0
	e := newAdapterEnv(t, func(c *auth.WorkflowConfig) {
		c.Callbacks.MarkEmailVerified = func(context.Context, string) error { marked++; return nil }
	})
	q := verifyLink(t, e, "https://app.example.com/x")
	with := func(f func(url.Values)) string {
		c := url.Values{}
		for k, v := range q {
			c[k] = append([]string(nil), v...)
		}
		f(c)
		return "/auth/verify-email?" + c.Encode()
	}
	if rec := e.get(with(func(c url.Values) { c.Set("utm_source", "mail"); c.Set("fbclid", "abc") })); rec.Code != http.StatusOK {
		t.Fatalf("extra params: %d %s", rec.Code, rec.Body.String())
	}
	if marked != 1 {
		t.Fatalf("marked %d", marked)
	}
	bad := map[string]string{
		"duplicate signature": with(func(c url.Values) { c.Add("signature", q.Get("signature")) }),
		"tampered hash":       with(func(c url.Values) { c.Set("hash", "00"+q.Get("hash")[2:]) }),
		"tampered expires":    with(func(c url.Values) { n, _ := strconv.Atoi(q.Get("expires")); c.Set("expires", strconv.Itoa(n+60)) }),
	}
	for name, p := range bad {
		if rec := e.get(p); rec.Code != http.StatusForbidden {
			t.Fatalf("%s: %d", name, rec.Code)
		}
	}
}

func TestAdapterAppURLWithQueryYieldsVerifiableLink(t *testing.T) {
	e := newAdapterEnv(t, func(c *auth.WorkflowConfig) {
		c.AppURL = "https://app.example.com/base?tenant=7"
		c.Callbacks.MarkEmailVerified = func(context.Context, string) error { return nil }
	})
	link := e.ctrl.Accounts().VerifyBaseURLForTest()
	u, err := url.Parse(link)
	if err != nil || u.Path != "/base/auth/verify-email" || u.Query().Get("tenant") != "7" {
		t.Fatalf("base %q", link)
	}
	signed := auth.NewEmailVerificationBroker(adapterSecret).GenerateSignedURL(link, "u1", e.u.Email, time.Hour)
	if err := e.ctrl.Accounts().Verify(context.Background(), signed); err != nil {
		t.Fatalf("link does not verify: %v", err)
	}
}

func TestAdapterConfirmEdgeCases(t *testing.T) {
	e := newAdapterEnv(t, nil)
	rec := e.post("/auth/two-factor/confirm", `{"secret":"x","code":"123456"}`, e.token(t))
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("no pending setup: %d", rec.Code)
	}

	e2 := newAdapterEnv(t, func(c *auth.WorkflowConfig) { c.Revoker = failingUserRevoker{memRev()} })
	tok := e2.token(t)
	init := decode(t, e2.post("/auth/two-factor/enable", "", tok))
	code, _ := auth.NewTOTPManager().GenerateCode(init["secret"].(string))
	rec = e2.post("/auth/two-factor/confirm", fmt.Sprintf(`{"secret":"x","code":%q}`, code), tok)
	b := decode(t, rec)
	if rec.Code != http.StatusInternalServerError || b["token"] != nil {
		t.Fatalf("revocation failure: %d %v", rec.Code, b)
	}
	if codes, _ := b["recovery_codes"].([]any); len(codes) == 0 {
		t.Fatalf("body must carry recovery_codes: %v", b)
	}
}

func TestAdapterMissingCallbacksAre500(t *testing.T) {
	type tc struct {
		name   string
		mut    func(*auth.WorkflowConfig)
		method string
		path   string
		body   string
		bearer bool
	}
	cases := []tc{
		{"register without CreateUser", nil, "POST", "/auth/register", `{"name":"B","email":"b@example.com","password":"securePassword123"}`, false},
		{"reset without UpdatePassword", func(c *auth.WorkflowConfig) { c.Callbacks.UpdatePassword = nil }, "POST", "/auth/reset-password", `{"email":"ann@example.com","token":"t","password":"brandNewPassw0rd"}`, false},
		{"forgot without any lookup", func(c *auth.WorkflowConfig) { c.Callbacks.FindByEmail = nil }, "POST", "/auth/forgot-password", `{"email":"ann@example.com"}`, false},
		{"login without lookup", func(c *auth.WorkflowConfig) { c.Callbacks.FindByEmail = nil }, "POST", "/auth/login", loginBody("x"), false},
		{"enable without FindByID", func(c *auth.WorkflowConfig) { c.Callbacks.FindByID = nil }, "POST", "/auth/two-factor/enable", "", true},
		{"disable without DisableTwoFactor", func(c *auth.WorkflowConfig) { c.Callbacks.DisableTwoFactor = nil }, "POST", "/auth/two-factor/disable", `{"password":"` + adapterPass + `"}`, true},
	}
	for _, c := range cases {
		e := newAdapterEnv(t, c.mut)
		bearer := ""
		if c.bearer {
			bearer = e.token(t)
		}
		if rec := e.post(c.path, c.body, bearer); rec.Code != http.StatusInternalServerError {
			t.Fatalf("%s: want 500, got %d %s", c.name, rec.Code, rec.Body.String())
		}
	}
	// Confirm without EnableTwoFactor, and verify without MarkEmailVerified.
	e := newAdapterEnv(t, func(c *auth.WorkflowConfig) { c.Callbacks.EnableTwoFactor = nil })
	tok := e.token(t)
	init := decode(t, e.post("/auth/two-factor/enable", "", tok))
	code, _ := auth.NewTOTPManager().GenerateCode(init["secret"].(string))
	if rec := e.post("/auth/two-factor/confirm", fmt.Sprintf(`{"secret":"x","code":%q}`, code), tok); rec.Code != http.StatusInternalServerError {
		t.Fatalf("confirm: %d", rec.Code)
	}
	e = newAdapterEnv(t, nil)
	q := verifyLink(t, e, "https://app.example.com/x")
	if rec := e.get("/auth/verify-email?" + q.Encode()); rec.Code != http.StatusInternalServerError {
		t.Fatalf("verify without MarkEmailVerified: %d", rec.Code)
	}
	// An empty secret cannot sign verification links.
	e = newAdapterEnv(t, func(c *auth.WorkflowConfig) { c.SecretKey = "" })
	if err := e.ctrl.Accounts().SendVerification(context.Background(), "u1"); err != auth.ErrVerificationNotConfigured {
		t.Fatalf("empty secret: %v", err)
	}
}

func TestAccountsConcurrentConfirmEnablesOnce(t *testing.T) {
	enabled := 0
	var mu sync.Mutex
	e := newAdapterEnv(t, func(c *auth.WorkflowConfig) {
		c.Callbacks.EnableTwoFactor = func(context.Context, string, string, []string) error {
			mu.Lock()
			enabled++
			mu.Unlock()
			return nil
		}
	})
	acc := e.ctrl.Accounts()
	secret, _, _, err := acc.BeginTwoFactor(context.Background(), "u1")
	if err != nil {
		t.Fatal(err)
	}
	code, _ := auth.NewTOTPManager().GenerateCode(secret)
	var wg sync.WaitGroup
	var ok int32
	var okMu sync.Mutex
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := acc.ConfirmTwoFactorWithRecovery(context.Background(), "u1", code); err == nil {
				okMu.Lock()
				ok++
				okMu.Unlock()
			}
		}()
	}
	wg.Wait()
	if ok != 1 || enabled != 1 {
		t.Fatalf("successes %d, EnableTwoFactor calls %d; want exactly 1", ok, enabled)
	}
}
