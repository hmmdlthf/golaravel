package auth

import (
	"context"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golaravel/golaravel/pkg/auth/signed"
	"github.com/golaravel/golaravel/pkg/hash"
	"github.com/golaravel/golaravel/pkg/notification"
	"github.com/golaravel/golaravel/pkg/ratelimit"
	"github.com/golaravel/golaravel/pkg/session"
)

// stateRevoker is a Revoker with the same rule as tokens.Revocations: a
// token is revoked when its jti is listed or its iat is strictly before the
// user's cut (whole seconds). fakeRevoker.Check always says "not revoked",
// which would let "revokes the old one" pass vacuously.
type stateRevoker struct {
	mu         sync.Mutex
	jtis       map[string]bool
	after      map[string]int64
	userCalls  int
	failUser   bool
	failClaims bool
}

func newStateRevoker() *stateRevoker {
	return &stateRevoker{jtis: map[string]bool{}, after: map[string]int64{}}
}

func (r *stateRevoker) Check(c *JWTClaims) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.jtis[c.Jti] && c.Jti != "" {
		return true, nil
	}
	if v, ok := r.after[c.Sub]; ok && c.Iat < v {
		return true, nil
	}
	return false, nil
}

func (r *stateRevoker) RevokeClaims(_ context.Context, c *JWTClaims) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.failClaims {
		return errors.New("claims store down")
	}
	if c == nil || c.Jti == "" {
		return errors.New("no jti")
	}
	r.jtis[c.Jti] = true
	return nil
}

func (r *stateRevoker) RevokeUser(_ context.Context, id string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.userCalls++
	if r.failUser {
		return errors.New("user store down")
	}
	r.after[id] = time.Now().Truncate(time.Second).Unix()
	return nil
}

type sentMail struct {
	to  string
	n   notification.Notification
	url string
}

// credHarness is acctHarness plus the callbacks the credential flows need.
type credHarness struct {
	*acctHarness
	rev     *stateRevoker
	mu2     sync.Mutex
	mails   []sentMail
	marked  []string
	created int32
	finds   int32
	updErr  error
	markErr error
}

func newCredHarness(t *testing.T, mutate ...func(*AccountsConfig)) *credHarness {
	t.Helper()
	rev := newStateRevoker()
	base := append([]func(*AccountsConfig){func(c *AccountsConfig) { c.Revoker = rev }}, mutate...)
	h := &credHarness{acctHarness: newAcctHarness(t, base...), rev: rev}
	find := func(_ context.Context, email string) (AuthenticatableUser, error) {
		atomic.AddInt32(&h.finds, 1)
		h.mu.Lock()
		defer h.mu.Unlock()
		for _, u := range h.users {
			if strings.EqualFold(u.Email, email) {
				c := *u
				return &c, nil
			}
		}
		return nil, nil
	}
	h.a.callbacks.FindByEmail = find
	h.a.callbacks.UpdatePassword = func(_ context.Context, id, ph string) error {
		atomic.AddInt32(&h.updates, 1)
		if h.updErr != nil {
			return h.updErr
		}
		h.mu.Lock()
		defer h.mu.Unlock()
		h.users[id].PasswordHash = ph
		return nil
	}
	h.a.callbacks.CreateUser = func(_ context.Context, email, ph, name string) (AuthenticatableUser, error) {
		atomic.AddInt32(&h.created, 1)
		u := &SimpleWorkflowUser{ID: "new-" + email, Email: email, PasswordHash: ph}
		h.mu.Lock()
		h.users[u.ID] = u
		h.mu.Unlock()
		return u, nil
	}
	h.a.callbacks.MarkEmailVerified = func(_ context.Context, id string) error {
		if h.markErr != nil {
			return h.markErr
		}
		h.mu.Lock()
		defer h.mu.Unlock()
		h.marked = append(h.marked, id)
		h.users[id].EmailVerified = true
		return nil
	}
	h.a.send = func(_ context.Context, to string, n notification.Notification) error {
		m := sentMail{to: to, n: n}
		switch x := n.(type) {
		case *ResetPasswordNotification:
			m.url = x.ResetURL
		case *VerifyEmailNotification:
			m.url = x.VerifyURL
		}
		h.mu2.Lock()
		h.mails = append(h.mails, m)
		h.mu2.Unlock()
		return nil
	}
	return h
}

func (h *credHarness) mailCount() int {
	h.mu2.Lock()
	defer h.mu2.Unlock()
	return len(h.mails)
}

func (h *credHarness) lastMail(t *testing.T) sentMail {
	t.Helper()
	h.mu2.Lock()
	defer h.mu2.Unlock()
	if len(h.mails) == 0 {
		t.Fatal("no mail was sent")
	}
	return h.mails[len(h.mails)-1]
}

func (h *credHarness) resetToken(t *testing.T) string {
	t.Helper()
	u, err := url.Parse(h.lastMail(t).url)
	if err != nil || u.Query().Get("token") == "" {
		t.Fatalf("bad reset url %q", h.lastMail(t).url)
	}
	return u.Query().Get("token")
}

func (h *credHarness) passwordOK(id, pw string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return hash.Check(pw, h.users[id].PasswordHash)
}

// --- DisableTwoFactor leftover (T13): an empty secret never validates a code ---

func TestAccountsDisableTwoFactorEmptySecretRefusesCode(t *testing.T) {
	h := newAcctHarness(t)
	u := h.addUser(t, "u1", "a@example.com", "pw-correct-1")
	h.mu.Lock()
	u.TwoFactorEnabled, u.TwoFactorSecret = true, ""
	h.mu.Unlock()
	// A code any attacker can compute: HMAC with an empty key.
	code := computeTOTP(nil, uint64(time.Now().Unix()/30), 6)
	called := false
	h.a.callbacks.DisableTwoFactor = func(context.Context, string) error { called = true; return nil }
	err := h.a.DisableTwoFactor(ctx, "u1", "", code, "13.0.0.1")
	if !errors.Is(err, ErrInvalidCode) {
		t.Fatalf("got %v, want ErrInvalidCode", err)
	}
	if called || len(h.revoked) != 0 {
		t.Fatal("empty-secret TOTP disabled 2FA or revoked credentials")
	}
}

// --- Register ---

func TestAccountsRegister(t *testing.T) {
	h := newCredHarness(t)
	res, err := h.a.Register(ctx, "n@example.com", "long-enough-1", "Nia")
	if err != nil || res.Outcome != LoginOK || res.Token == "" || res.User.GetEmail() != "n@example.com" {
		t.Fatalf("got %+v %v", res, err)
	}
	if !h.passwordOK("new-n@example.com", "long-enough-1") {
		t.Fatal("password not hashed into the stored user")
	}
	if _, err := h.a.jwt.VerifyToken(res.Token); err != nil {
		t.Fatal(err)
	}
}

func TestAccountsRegisterRefusals(t *testing.T) {
	h := newCredHarness(t)
	h.addUser(t, "u1", "taken@example.com", "pw-correct-1")
	if _, err := h.a.Register(ctx, "taken@example.com", "long-enough-1", "x"); !errors.Is(err, ErrEmailTaken) {
		t.Fatalf("taken: %v", err)
	}
	for name, c := range map[string][3]string{
		"short":    {"a@example.com", "short", "x"},
		"too long": {"a@example.com", strings.Repeat("a", 73), "x"},
		"no name":  {"a@example.com", "long-enough-1", " "},
		"bad mail": {"not-an-email", "long-enough-1", "x"},
	} {
		_, err := h.a.Register(ctx, c[0], c[1], c[2])
		if !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("%s: got %v", name, err)
		}
	}
	if h.created != 0 {
		t.Fatal("CreateUser ran for refused registrations")
	}
	h.a.callbacks.CreateUser = nil
	if _, err := h.a.Register(ctx, "b@example.com", "long-enough-1", "x"); !errors.Is(err, ErrCallbackNotConfigured) {
		t.Fatalf("no CreateUser: %v", err)
	}
}

// --- BeginPasswordReset ---

func TestAccountsBeginPasswordResetSendsToKnown(t *testing.T) {
	h := newCredHarness(t)
	h.addUser(t, "u1", "a@example.com", "pw-correct-1")
	if err := h.a.BeginPasswordReset(ctx, "a@example.com", "14.0.0.1"); err != nil {
		t.Fatal(err)
	}
	m := h.lastMail(t)
	u, _ := url.Parse(m.url)
	if m.to != "a@example.com" || !strings.HasPrefix(m.url, h.a.appURL+"/reset-password?") || u.Query().Get("email") != "a@example.com" {
		t.Fatalf("mail %+v", m)
	}
}

func TestAccountsBeginPasswordResetUnknownIsIndistinguishable(t *testing.T) {
	h := newCredHarness(t)
	h.addUser(t, "u1", "a@example.com", "pw-correct-1")
	st := ratelimit.GetStore().(*recStore)
	st.keys = nil
	known := h.a.BeginPasswordReset(ctx, "a@example.com", "14.1.1.1")
	knownKeys := len(st.keys)
	st.keys = nil
	unknown := h.a.BeginPasswordReset(ctx, "nobody@example.com", "14.1.1.1")
	if known != nil || unknown != nil {
		t.Fatalf("known=%v unknown=%v", known, unknown)
	}
	if len(st.keys) != knownKeys || knownKeys == 0 {
		t.Fatalf("throttle work differs: known %d unknown %d", knownKeys, len(st.keys))
	}
	if h.mailCount() != 1 {
		t.Fatalf("mails: %d (only the known address gets one)", h.mailCount())
	}
}

func TestAccountsBeginPasswordResetThrottledBeforeLookup(t *testing.T) {
	h := newCredHarness(t)
	h.addUser(t, "u1", "a@example.com", "pw-correct-1")
	for i := 0; i < ResetEmails; i++ {
		if err := h.a.BeginPasswordReset(ctx, "a@example.com", "14.2.2.2"); err != nil {
			t.Fatalf("attempt %d: %v", i+1, err)
		}
	}
	before := atomic.LoadInt32(&h.finds)
	err := h.a.BeginPasswordReset(ctx, "a@example.com", "14.2.2.2")
	var te *ThrottledError
	if !errors.As(err, &te) || !errors.Is(err, ErrThrottled) || te.RetryAfter <= 0 {
		t.Fatalf("got %v", err)
	}
	if atomic.LoadInt32(&h.finds) != before {
		t.Fatal("the user was looked up although the attempt was throttled")
	}
	if h.mailCount() != ResetEmails {
		t.Fatalf("mails %d", h.mailCount())
	}
	// Unknown addresses are throttled exactly alike.
	for i := 0; i < ResetEmails; i++ {
		_ = h.a.BeginPasswordReset(ctx, "ghost@example.com", "14.2.2.2")
	}
	if err := h.a.BeginPasswordReset(ctx, "ghost@example.com", "14.2.2.2"); !errors.Is(err, ErrThrottled) {
		t.Fatalf("unknown not throttled: %v", err)
	}
}

func TestAccountsBeginPasswordResetNeverResetsTheCap(t *testing.T) {
	h := newCredHarness(t)
	h.addUser(t, "u1", "a@example.com", "pw-correct-1")
	for i := 0; i < ResetEmails; i++ {
		_ = h.a.BeginPasswordReset(ctx, "a@example.com", "14.3.3.3")
	}
	tok := h.resetToken(t)
	if err := h.a.FinishPasswordReset(ctx, "a@example.com", tok, "brand-new-pw-1"); err != nil {
		t.Fatal(err)
	}
	if err := h.a.BeginPasswordReset(ctx, "a@example.com", "14.3.3.3"); !errors.Is(err, ErrThrottled) {
		t.Fatalf("a finished reset lifted the cap: %v", err)
	}
}

func TestAccountsBeginPasswordResetStoreFailsClosed(t *testing.T) {
	h := newCredHarness(t)
	h.addUser(t, "u1", "a@example.com", "pw-correct-1")
	useStoreFailing(t)
	err := h.a.BeginPasswordReset(ctx, "a@example.com", "14.4.4.4")
	if !errors.Is(err, ErrThrottleStore) || h.mailCount() != 0 {
		t.Fatalf("got %v, mails %d", err, h.mailCount())
	}
}

func TestAccountsBeginPasswordResetNeedsLookup(t *testing.T) {
	h := newCredHarness(t)
	h.a.callbacks.FindByEmail = nil
	h.a.callbacks.FindByLogin = nil
	if err := h.a.BeginPasswordReset(ctx, "a@example.com", "14.5.5.5"); !errors.Is(err, ErrLookupNotConfigured) {
		t.Fatalf("got %v", err)
	}
	if h.mailCount() != 0 {
		t.Fatal("mail sent to an unchecked address")
	}
}

func TestAccountsBeginPasswordResetStoresOnlyAHash(t *testing.T) {
	store := NewMemoryResetTokenStore()
	h := newCredHarness(t, func(c *AccountsConfig) { c.ResetTokens = store })
	h.addUser(t, "u1", "a@example.com", "pw-correct-1")
	_ = h.a.BeginPasswordReset(ctx, "a@example.com", "14.6.6.6")
	tok := h.resetToken(t)
	stored, exp, ok, _ := store.Get("a@example.com")
	if !ok || stored == tok || stored != hashToken(tok) {
		t.Fatalf("stored %q for token %q", stored, tok)
	}
	if d := time.Until(exp); d < 59*time.Minute || d > 61*time.Minute {
		t.Fatalf("ttl %v, want 60m", d)
	}
}

// --- FinishPasswordReset ---

func seedReset(t *testing.T, h *credHarness, email string) string {
	t.Helper()
	if err := h.a.BeginPasswordReset(ctx, email, "15.0.0.1"); err != nil {
		t.Fatal(err)
	}
	return h.resetToken(t)
}

func TestAccountsFinishPasswordReset(t *testing.T) {
	d := session.NewMemoryDriver()
	sm := session.NewManager(session.Config{Driver: d, SecretKey: strings.Repeat("k", 32)})
	h := newCredHarness(t, func(c *AccountsConfig) { c.Sessions = sm })
	h.addUser(t, "u1", "a@example.com", "pw-correct-1")
	if err := d.WriteUser("aaaaaaaaaaaaaaaa1", []byte(`{"id":"x","attributes":{"`+session.AuthUserKey+`":"u1"}}`), "u1"); err != nil {
		t.Fatal(err)
	}
	old, _ := h.a.jwt.GenerateToken("u1")
	oldClaims, _ := h.a.jwt.VerifyToken(old)
	tok := seedReset(t, h, "a@example.com")

	if err := h.a.FinishPasswordReset(ctx, "A@Example.com", tok, "brand-new-pw-1"); err != nil {
		t.Fatal(err)
	}
	if !h.passwordOK("u1", "brand-new-pw-1") || h.passwordOK("u1", "pw-correct-1") {
		t.Fatal("password not replaced")
	}
	if h.rev.userCalls != 1 || h.rev.after["u1"] == 0 || len(h.ptRevok) != 1 {
		t.Fatalf("jwt cut=%v pat=%v: older credentials must all be revoked", h.rev.after, h.ptRevok)
	}
	if _, err := d.Read("aaaaaaaaaaaaaaaa1"); err == nil {
		t.Fatal("the user's other session survived")
	}
	_ = oldClaims
	// Single use.
	if err := h.a.FinishPasswordReset(ctx, "a@example.com", tok, "another-pw-12"); !errors.Is(err, ErrPasswordResetTokenInvalid) {
		t.Fatalf("reuse: %v", err)
	}
}

func TestAccountsFinishPasswordResetRevokesOlderJWT(t *testing.T) {
	h := newCredHarness(t)
	h.addUser(t, "u1", "a@example.com", "pw-correct-1")
	old, _ := h.a.jwt.GenerateToken("u1")
	oc, _ := h.a.jwt.VerifyToken(old)
	time.Sleep(1100 * time.Millisecond) // the cut is whole seconds
	tok := seedReset(t, h, "a@example.com")
	if err := h.a.FinishPasswordReset(ctx, "a@example.com", tok, "brand-new-pw-1"); err != nil {
		t.Fatal(err)
	}
	if revoked, _ := h.rev.Check(oc); !revoked {
		t.Fatal("older JWT still valid after a reset")
	}
}

func TestAccountsFinishPasswordResetUniformTokenFailure(t *testing.T) {
	store := NewMemoryResetTokenStore()
	h := newCredHarness(t, func(c *AccountsConfig) { c.ResetTokens = store })
	h.addUser(t, "u1", "a@example.com", "pw-correct-1")
	tok := seedReset(t, h, "a@example.com")
	// An expired token for another address.
	h.addUser(t, "u2", "b@example.com", "pw-correct-2")
	_ = store.Put("b@example.com", hashToken("expired-token"), time.Now().Add(-time.Minute))

	cases := map[string][2]string{
		"wrong token":   {"a@example.com", "not-the-token"},
		"empty token":   {"a@example.com", ""},
		"unknown email": {"ghost@example.com", tok},
		"expired":       {"b@example.com", "expired-token"},
		"other's token": {"b@example.com", tok},
	}
	for name, c := range cases {
		if err := h.a.FinishPasswordReset(ctx, c[0], c[1], "brand-new-pw-1"); err != ErrPasswordResetTokenInvalid {
			t.Fatalf("%s: got %v, want exactly ErrPasswordResetTokenInvalid", name, err)
		}
	}
	if h.updates != 0 || h.rev.userCalls != 0 {
		t.Fatal("a refused reset changed something")
	}
	// The valid token still works: failures did not consume it.
	if err := h.a.FinishPasswordReset(ctx, "a@example.com", tok, "brand-new-pw-1"); err != nil {
		t.Fatal(err)
	}
}

func TestAccountsFinishPasswordResetPolicyKeepsToken(t *testing.T) {
	h := newCredHarness(t)
	h.addUser(t, "u1", "a@example.com", "pw-correct-1")
	tok := seedReset(t, h, "a@example.com")
	for _, pw := range []string{"", "short", strings.Repeat("x", 73)} {
		if err := h.a.FinishPasswordReset(ctx, "a@example.com", tok, pw); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("%q: got %v", pw, err)
		}
	}
	if err := h.a.FinishPasswordReset(ctx, "a@example.com", tok, "brand-new-pw-1"); err != nil {
		t.Fatalf("token was consumed by a policy refusal: %v", err)
	}
}

func TestAccountsFinishPasswordResetCallbacksChecked(t *testing.T) {
	h := newCredHarness(t)
	h.addUser(t, "u1", "a@example.com", "pw-correct-1")
	tok := seedReset(t, h, "a@example.com")
	h.a.callbacks.UpdatePassword = nil
	if err := h.a.FinishPasswordReset(ctx, "a@example.com", tok, "brand-new-pw-1"); !errors.Is(err, ErrCallbackNotConfigured) {
		t.Fatalf("got %v", err)
	}
	h.a.callbacks.FindByEmail, h.a.callbacks.FindByLogin = nil, nil
	if err := h.a.FinishPasswordReset(ctx, "a@example.com", tok, "brand-new-pw-1"); !errors.Is(err, ErrLookupNotConfigured) {
		t.Fatalf("got %v", err)
	}
	h.a.callbacks.UpdatePassword = func(context.Context, string, string) error { return nil }
	h.a.callbacks.FindByEmail = func(context.Context, string) (AuthenticatableUser, error) { return nil, nil }
	// Token is still alive: nothing above consumed it.
	if ok := h.a.passwordResets.ValidateToken("a@example.com", tok); !ok {
		t.Fatal("a misconfigured callback burnt the token")
	}
}

// failingDelete is a ResetTokenStore whose Delete fails.
type failingDelete struct{ ResetTokenStore }

func (failingDelete) Delete(string) error { return errors.New("delete failed") }

func TestAccountsFinishPasswordResetDeleteFailureFailsClosed(t *testing.T) {
	inner := NewMemoryResetTokenStore()
	h := newCredHarness(t, func(c *AccountsConfig) { c.ResetTokens = failingDelete{inner} })
	h.addUser(t, "u1", "a@example.com", "pw-correct-1")
	tok := seedReset(t, h, "a@example.com")
	err := h.a.FinishPasswordReset(ctx, "a@example.com", tok, "brand-new-pw-1")
	if err == nil || errors.Is(err, ErrPasswordResetTokenInvalid) {
		t.Fatalf("got %v", err)
	}
	if h.updates != 0 || !h.passwordOK("u1", "pw-correct-1") {
		t.Fatal("password changed although the token could not be consumed")
	}
}

func TestAccountsFinishPasswordResetUpdateFailure(t *testing.T) {
	h := newCredHarness(t)
	h.addUser(t, "u1", "a@example.com", "pw-correct-1")
	tok := seedReset(t, h, "a@example.com")
	h.updErr = errors.New("db down")
	if err := h.a.FinishPasswordReset(ctx, "a@example.com", tok, "brand-new-pw-1"); err == nil || errors.Is(err, ErrPasswordResetTokenInvalid) {
		t.Fatalf("got %v", err)
	}
	if h.rev.userCalls != 0 {
		t.Fatal("revoked although the password was not changed")
	}
}

func TestAccountsFinishPasswordResetRevocationFailure(t *testing.T) {
	h := newCredHarness(t)
	h.addUser(t, "u1", "a@example.com", "pw-correct-1")
	tok := seedReset(t, h, "a@example.com")
	h.rev.failUser = true
	err := h.a.FinishPasswordReset(ctx, "a@example.com", tok, "brand-new-pw-1")
	if !errors.Is(err, ErrRevocationFailed) {
		t.Fatalf("got %v", err)
	}
	if !h.passwordOK("u1", "brand-new-pw-1") {
		t.Fatal("password should be changed; only the revocation failed")
	}
}

func TestAccountsFinishPasswordResetConcurrentSingleUse(t *testing.T) {
	h := newCredHarness(t)
	h.addUser(t, "u1", "a@example.com", "pw-correct-1")
	tok := seedReset(t, h, "a@example.com")
	const n = 16
	var wg sync.WaitGroup
	var ok, invalid int32
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			err := h.a.FinishPasswordReset(ctx, "a@example.com", tok, "brand-new-pw-"+strconv.Itoa(i))
			switch {
			case err == nil:
				atomic.AddInt32(&ok, 1)
			case errors.Is(err, ErrPasswordResetTokenInvalid):
				atomic.AddInt32(&invalid, 1)
			default:
				t.Errorf("unexpected: %v", err)
			}
		}(i)
	}
	close(start)
	wg.Wait()
	if ok != 1 || invalid != n-1 || atomic.LoadInt32(&h.updates) != 1 {
		t.Fatalf("ok=%d invalid=%d updates=%d: a token must redeem exactly once", ok, invalid, h.updates)
	}
}

// --- ChangePassword ---

func TestAccountsChangePasswordKeepsCallerLoggedIn(t *testing.T) {
	h := newCredHarness(t)
	h.addUser(t, "u1", "a@example.com", "pw-correct-1")
	old, _ := h.a.jwt.GenerateToken("u1")
	oc, _ := h.a.jwt.VerifyToken(old)

	nt, err := h.a.ChangePassword(ctx, "u1", "pw-correct-1", "brand-new-pw-1", oc)
	if err != nil || nt == "" {
		t.Fatalf("got %q %v", nt, err)
	}
	if revoked, _ := h.rev.Check(oc); !revoked {
		t.Fatal("the caller's old JWT survived (same-second token needs the jti revoke)")
	}
	nc, err := h.a.jwt.VerifyToken(nt)
	if err != nil {
		t.Fatal(err)
	}
	if revoked, _ := h.rev.Check(nc); revoked {
		t.Fatal("the fresh JWT was revoked by the change that issued it")
	}
	if !h.passwordOK("u1", "brand-new-pw-1") {
		t.Fatal("password not changed")
	}
	if h.rev.userCalls != 1 || len(h.ptRevok) != 1 {
		t.Fatalf("user revokes %d, PAT revokes %v", h.rev.userCalls, h.ptRevok)
	}
}

func TestAccountsChangePasswordByAccessTokenCaller(t *testing.T) {
	h := newCredHarness(t)
	h.addUser(t, "u1", "a@example.com", "pw-correct-1")
	// A PAT caller has no JWT claims.
	nt, err := h.a.ChangePassword(ctx, "u1", "pw-correct-1", "brand-new-pw-1", nil)
	if err != nil || nt == "" {
		t.Fatalf("got %q %v", nt, err)
	}
	if len(h.ptRevok) != 1 || h.ptRevok[0] != "u1" {
		t.Fatalf("the caller's own access token must be revoked too: %v", h.ptRevok)
	}
	nc, _ := h.a.jwt.VerifyToken(nt)
	if revoked, _ := h.rev.Check(nc); revoked {
		t.Fatal("replacement JWT is revoked")
	}
}

func TestAccountsChangePasswordNoJWTManager(t *testing.T) {
	h := newCredHarness(t, func(c *AccountsConfig) { c.JWT, c.ChallengeSecret = nil, "x-secret-for-challenges-32chars!" })
	h.addUser(t, "u1", "a@example.com", "pw-correct-1")
	nt, err := h.a.ChangePassword(ctx, "u1", "pw-correct-1", "brand-new-pw-1", nil)
	if err != nil || nt != "" {
		t.Fatalf("got %q %v (no JWT manager: empty token, the transport restarts the session)", nt, err)
	}
}

func TestAccountsChangePasswordWrongCurrent(t *testing.T) {
	h := newCredHarness(t)
	h.addUser(t, "u1", "a@example.com", "pw-correct-1")
	nt, err := h.a.ChangePassword(ctx, "u1", "wrong-password", "brand-new-pw-1", nil)
	if !errors.Is(err, ErrInvalidCredentials) || nt != "" {
		t.Fatalf("got %q %v", nt, err)
	}
	if h.updates != 0 || h.rev.userCalls != 0 || !h.passwordOK("u1", "pw-correct-1") {
		t.Fatal("a wrong current password changed something")
	}
}

func TestAccountsChangePasswordPolicyAndUnknownUser(t *testing.T) {
	h := newCredHarness(t)
	h.addUser(t, "u1", "a@example.com", "pw-correct-1")
	for _, pw := range []string{"", "short", strings.Repeat("y", 73)} {
		if _, err := h.a.ChangePassword(ctx, "u1", "pw-correct-1", pw, nil); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("%q: %v", pw, err)
		}
	}
	if _, err := h.a.ChangePassword(ctx, "ghost", "x", "brand-new-pw-1", nil); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("unknown: %v", err)
	}
}

func TestAccountsChangePasswordThrottledBeforeVerifying(t *testing.T) {
	h := newCredHarness(t)
	h.addUser(t, "u1", "a@example.com", "pw-correct-1")
	for i := 0; i < LoginAttempts; i++ {
		if _, err := h.a.ChangePassword(ctx, "u1", "wrong", "brand-new-pw-1", nil); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatalf("attempt %d: %v", i+1, err)
		}
	}
	// Even the right password is refused now: the attempt is counted and
	// decided before the password is looked at.
	_, err := h.a.ChangePassword(ctx, "u1", "pw-correct-1", "brand-new-pw-1", nil)
	var te *ThrottledError
	if !errors.As(err, &te) || h.updates != 0 {
		t.Fatalf("got %v, updates %d", err, h.updates)
	}
}

func TestAccountsChangePasswordResetsCounterOnSuccess(t *testing.T) {
	h := newCredHarness(t)
	h.addUser(t, "u1", "a@example.com", "pw-correct-1")
	for i := 0; i < LoginAttempts-1; i++ {
		_, _ = h.a.ChangePassword(ctx, "u1", "wrong", "brand-new-pw-1", nil)
	}
	if _, err := h.a.ChangePassword(ctx, "u1", "pw-correct-1", "brand-new-pw-1", nil); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < LoginAttempts; i++ {
		if _, err := h.a.ChangePassword(ctx, "u1", "wrong", "brand-new-pw-2", nil); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatalf("attempt %d after success: %v (counter not cleared)", i+1, err)
		}
	}
}

func TestAccountsChangePasswordStoreFailsClosed(t *testing.T) {
	h := newCredHarness(t)
	h.addUser(t, "u1", "a@example.com", "pw-correct-1")
	useStoreFailing(t)
	nt, err := h.a.ChangePassword(ctx, "u1", "pw-correct-1", "brand-new-pw-1", nil)
	if !errors.Is(err, ErrThrottleStore) || nt != "" || h.updates != 0 {
		t.Fatalf("got %q %v updates %d", nt, err, h.updates)
	}
}

func TestAccountsChangePasswordRevocationFailureIssuesNoToken(t *testing.T) {
	h := newCredHarness(t)
	h.addUser(t, "u1", "a@example.com", "pw-correct-1")
	h.rev.failClaims = true
	oc := &JWTClaims{Sub: "u1", Jti: "j1", Iat: time.Now().Unix()}
	nt, err := h.a.ChangePassword(ctx, "u1", "pw-correct-1", "brand-new-pw-1", oc)
	if !errors.Is(err, ErrRevocationFailed) || nt != "" {
		t.Fatalf("got %q %v: no new token while old ones may still work", nt, err)
	}
	if !h.passwordOK("u1", "brand-new-pw-1") {
		t.Fatal("password should be changed; only revocation failed")
	}
}

func TestAccountsChangePasswordNeedsCallbacks(t *testing.T) {
	h := newCredHarness(t)
	h.addUser(t, "u1", "a@example.com", "pw-correct-1")
	h.a.callbacks.UpdatePassword = nil
	if _, err := h.a.ChangePassword(ctx, "u1", "pw-correct-1", "brand-new-pw-1", nil); !errors.Is(err, ErrCallbackNotConfigured) {
		t.Fatalf("got %v", err)
	}
}

// --- SendVerification / Verify ---

func verifyQuery(t *testing.T, raw string) url.Values {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u.Query()
}

func TestAccountsSendVerificationAndVerify(t *testing.T) {
	h := newCredHarness(t)
	h.addUser(t, "u1", "a@example.com", "pw-correct-1").EmailVerified = false
	if err := h.a.SendVerification(ctx, "u1"); err != nil {
		t.Fatal(err)
	}
	m := h.lastMail(t)
	q := verifyQuery(t, m.url)
	for _, k := range []string{"id", "hash", "expires", "signature"} {
		if q.Get(k) == "" {
			t.Fatalf("link lacks %q: %s", k, m.url)
		}
	}
	if m.to != "a@example.com" || !strings.HasPrefix(m.url, h.a.appURL+"/auth/verify-email?") || len(q) != 4 {
		t.Fatalf("mail %+v", m)
	}
	exp, _ := strconv.ParseInt(q.Get("expires"), 10, 64)
	if d := time.Until(time.Unix(exp, 0)); d < 23*time.Hour || d > 25*time.Hour {
		t.Fatalf("ttl %v", d)
	}
	if err := h.a.Verify(ctx, m.url); err != nil {
		t.Fatal(err)
	}
	if len(h.marked) != 1 || h.marked[0] != "u1" {
		t.Fatalf("marked %v", h.marked)
	}
	// Re-clicking an already used link is harmless.
	if err := h.a.Verify(ctx, m.url); err != nil {
		t.Fatalf("second click: %v", err)
	}
}

func TestAccountsSendVerificationUnknownUser(t *testing.T) {
	h := newCredHarness(t)
	if err := h.a.SendVerification(ctx, "ghost"); !errors.Is(err, ErrUserNotFound) || h.mailCount() != 0 {
		t.Fatalf("got %v", err)
	}
}

func TestAccountsVerifyAcceptsLegacyLinks(t *testing.T) {
	h := newCredHarness(t)
	h.addUser(t, "u1", "a@example.com", "pw-correct-1").EmailVerified = false
	secret := string(h.a.jwt.secret)
	b := NewEmailVerificationBroker(secret)
	exp := time.Now().Add(time.Hour).Unix()
	hh := emailHashHex("a@example.com")
	q := url.Values{"id": {"u1"}, "hash": {hh}, "expires": {strconv.FormatInt(exp, 10)}, "signature": {b.computeSignature("u1", hh, exp)}}
	if err := h.a.Verify(ctx, "https://app.example.com/auth/verify-email?"+q.Encode()); err != nil {
		t.Fatalf("legacy link: %v", err)
	}
}

func TestAccountsVerifyRejectsBadLinksUniformly(t *testing.T) {
	h := newCredHarness(t)
	h.addUser(t, "u1", "a@example.com", "pw-correct-1").EmailVerified = false
	_ = h.a.SendVerification(ctx, "u1")
	good := h.lastMail(t).url
	q := verifyQuery(t, good)
	with := func(mut func(url.Values)) string {
		c := url.Values{}
		for k, v := range q {
			c[k] = append([]string(nil), v...)
		}
		mut(c)
		return "https://app.example.com/auth/verify-email?" + c.Encode()
	}
	expired := h.a.verifier.GenerateSignedURL("https://app.example.com/auth/verify-email", "u1", "a@example.com", -time.Minute)
	cases := map[string]string{
		"tampered signature": with(func(c url.Values) { c.Set("signature", strings.Repeat("0", 64)) }),
		"other user id":      with(func(c url.Values) { c.Set("id", "u2") }),
		"extra parameter":    with(func(c url.Values) { c.Set("utm", "x") }),
		"duplicate id":       good + "&id=u1",
		"hash swapped":       with(func(c url.Values) { c.Set("hash", emailHashHex("b@example.com")) }),
		"upper-case id":      with(func(c url.Values) { c.Set("id", "U1") }),
		"padded email hash":  with(func(c url.Values) { c.Set("hash", emailHashHex(" a@example.com ")) }),
		"expired":            expired,
		"no signature":       with(func(c url.Values) { c.Del("signature") }),
		"bad expires":        with(func(c url.Values) { c.Set("expires", "soon") }),
		"empty":              "",
		"garbage":            "%%%\x00??&&==",
		"no query":           "https://app.example.com/auth/verify-email",
	}
	for name, raw := range cases {
		if err := h.a.Verify(ctx, raw); err != ErrEmailVerificationInvalid {
			t.Fatalf("%s: got %v, want exactly ErrEmailVerificationInvalid", name, err)
		}
	}
	if len(h.marked) != 0 {
		t.Fatalf("a bad link verified %v", h.marked)
	}
}

func TestAccountsVerifyDiesWhenEmailChanges(t *testing.T) {
	h := newCredHarness(t)
	u := h.addUser(t, "u1", "a@example.com", "pw-correct-1")
	u.EmailVerified = false
	_ = h.a.SendVerification(ctx, "u1")
	link := h.lastMail(t).url
	h.mu.Lock()
	u.Email = "changed@example.com"
	h.mu.Unlock()
	if err := h.a.Verify(ctx, link); err != ErrEmailVerificationInvalid {
		t.Fatalf("a link for the old address verified the new one: %v", err)
	}
}

func TestAccountsVerifyCallbacks(t *testing.T) {
	h := newCredHarness(t)
	h.addUser(t, "u1", "a@example.com", "pw-correct-1").EmailVerified = false
	_ = h.a.SendVerification(ctx, "u1")
	link := h.lastMail(t).url
	h.markErr = errors.New("db down")
	if err := h.a.Verify(ctx, link); err == nil || errors.Is(err, ErrEmailVerificationInvalid) {
		t.Fatalf("a failed MarkEmailVerified must surface: %v", err)
	}
	h.markErr = nil
	h.a.callbacks.MarkEmailVerified = nil
	if err := h.a.Verify(ctx, link); !errors.Is(err, ErrCallbackNotConfigured) {
		t.Fatalf("got %v", err)
	}
}

func TestAccountsVerificationNeedsASecret(t *testing.T) {
	h := newCredHarness(t, func(c *AccountsConfig) { c.JWT = nil })
	h.addUser(t, "u1", "a@example.com", "pw-correct-1")
	if err := h.a.SendVerification(ctx, "u1"); !errors.Is(err, ErrVerificationNotConfigured) {
		t.Fatalf("send: %v", err)
	}
	if err := h.a.Verify(ctx, "https://x/?id=u1"); !errors.Is(err, ErrVerificationNotConfigured) {
		t.Fatalf("verify: %v", err)
	}
	if h.mailCount() != 0 {
		t.Fatal("mail sent with no signing key")
	}
}

// An empty broker secret must not make the legacy HMAC forgeable.
func TestEmailVerificationBrokerEmptySecretRejectsLegacy(t *testing.T) {
	b := NewEmailVerificationBroker("")
	exp := time.Now().Add(time.Hour).Unix()
	hh := emailHashHex("a@example.com")
	forged := b.computeSignature("u1", hh, exp)
	if b.VerifySignature("u1", "a@example.com", exp, forged) {
		t.Fatal("legacy signature with an empty key verified: anyone can forge it")
	}
}

func TestAccountsVerifyUsesConfiguredSigner(t *testing.T) {
	// ChallengeSecret absent, JWT absent, but a Signer is configured: new
	// links verify (no legacy path without a raw secret).
	h := newCredHarness(t, func(c *AccountsConfig) {
		c.JWT = nil
		c.Signer = signed.New([]byte("signer-key-for-tests-32-bytes!!!"))
	})
	h.addUser(t, "u1", "a@example.com", "pw-correct-1").EmailVerified = false
	if err := h.a.SendVerification(ctx, "u1"); err != nil {
		t.Fatal(err)
	}
	if err := h.a.Verify(ctx, h.lastMail(t).url); err != nil {
		t.Fatal(err)
	}
}
