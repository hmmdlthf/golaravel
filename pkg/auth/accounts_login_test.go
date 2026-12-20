package auth

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golaravel/golaravel/pkg/hash"
)

type acctHarness struct {
	a       *Accounts
	mu      sync.Mutex
	users   map[string]*SimpleWorkflowUser // by id
	revoked []string
	ptRevok []string
	updates int32
	totp    *TOTPManager
}

type fakeRevoker struct{ h *acctHarness }

func (f fakeRevoker) Check(*JWTClaims) (bool, error)                 { return false, nil }
func (f fakeRevoker) RevokeClaims(context.Context, *JWTClaims) error { return nil }
func (f fakeRevoker) RevokeUser(_ context.Context, id string) error {
	f.h.mu.Lock()
	defer f.h.mu.Unlock()
	f.h.revoked = append(f.h.revoked, id)
	return nil
}

type fakePT struct{ h *acctHarness }

func (f fakePT) RevokeAllForUser(_ context.Context, id string) error {
	f.h.mu.Lock()
	defer f.h.mu.Unlock()
	f.h.ptRevok = append(f.h.ptRevok, id)
	return nil
}

func newAcctHarness(t *testing.T, mutate ...func(*AccountsConfig)) *acctHarness {
	t.Helper()
	useStore(t)
	setGlobals(t)
	h := &acctHarness{users: map[string]*SimpleWorkflowUser{}, totp: NewTOTPManager()}
	find := func(_ context.Context, ident string) (AuthenticatableUser, error) {
		h.mu.Lock()
		defer h.mu.Unlock()
		for _, u := range h.users {
			if strings.EqualFold(u.Email, ident) {
				c := *u
				c.RecoveryCodes = append([]string(nil), u.RecoveryCodes...)
				return &c, nil
			}
		}
		return nil, nil
	}
	cfg := AccountsConfig{
		JWT: NewJWTManager("accounts-secret-test-32-chars!!!", time.Hour),
		Callbacks: WorkflowCallbacks{
			FindByLogin: find,
			FindByID: func(_ context.Context, id string) (AuthenticatableUser, error) {
				h.mu.Lock()
				defer h.mu.Unlock()
				if u, ok := h.users[id]; ok {
					c := *u
					c.RecoveryCodes = append([]string(nil), u.RecoveryCodes...)
					return &c, nil
				}
				return nil, nil
			},
			UpdateRecoveryCodes: func(_ context.Context, id string, rem []string) error {
				atomic.AddInt32(&h.updates, 1)
				h.mu.Lock()
				defer h.mu.Unlock()
				h.users[id].RecoveryCodes = rem
				return nil
			},
			EnableTwoFactor: func(_ context.Context, id, secret string, codes []string) error {
				h.mu.Lock()
				defer h.mu.Unlock()
				u := h.users[id]
				u.TwoFactorEnabled, u.TwoFactorSecret, u.RecoveryCodes = true, secret, codes
				return nil
			},
			DisableTwoFactor: func(_ context.Context, id string) error {
				h.mu.Lock()
				defer h.mu.Unlock()
				u := h.users[id]
				u.TwoFactorEnabled, u.TwoFactorSecret, u.RecoveryCodes = false, "", nil
				return nil
			},
		},
		AppName: "Test",
	}
	cfg.Revoker = fakeRevoker{h}
	cfg.PersonalTokens = fakePT{h}
	for _, m := range mutate {
		m(&cfg)
	}
	h.a = NewAccounts(cfg)
	return h
}

func (h *acctHarness) addUser(t *testing.T, id, email, password string) *SimpleWorkflowUser {
	t.Helper()
	ph, err := hash.Make(password)
	if err != nil {
		t.Fatal(err)
	}
	u := &SimpleWorkflowUser{ID: id, Email: email, PasswordHash: ph, EmailVerified: true}
	h.mu.Lock()
	h.users[id] = u
	h.mu.Unlock()
	return u
}

func (h *acctHarness) addTwoFactorUser(t *testing.T, id, email, password string) (secret string, plainCodes []string) {
	t.Helper()
	u := h.addUser(t, id, email, password)
	secret, err := h.totp.GenerateSecret()
	if err != nil {
		t.Fatal(err)
	}
	plain, hashed, _ := h.totp.GenerateRecoveryCodes(4)
	u.TwoFactorEnabled, u.TwoFactorSecret, u.RecoveryCodes = true, secret, hashed
	return secret, plain
}

func (h *acctHarness) challenge(t *testing.T, email, password, ip string) string {
	t.Helper()
	res, err := h.a.Login(context.Background(), email, password, ip)
	if err != nil || res.Outcome != LoginTwoFactor || res.Challenge == "" {
		t.Fatalf("login for challenge: %+v %v", res, err)
	}
	return res.Challenge
}

var ctx = context.Background()

func TestAccountsLoginOK(t *testing.T) {
	h := newAcctHarness(t)
	h.addUser(t, "u1", "a@example.com", "correct horse")
	res, err := h.a.Login(ctx, "a@example.com", "correct horse", "1.1.1.1")
	if err != nil || res.Outcome != LoginOK || res.Token == "" || res.User == nil || res.User.GetAuthIdentifier() != "u1" {
		t.Fatalf("got %+v %v", res, err)
	}
	claims, err := h.a.jwt.VerifyToken(res.Token)
	if err != nil || claims.Sub != "u1" {
		t.Fatalf("token: %v %v", claims, err)
	}
}

func TestAccountsLoginBadCredentialsUniform(t *testing.T) {
	h := newAcctHarness(t)
	h.addUser(t, "u1", "a@example.com", "correct horse")
	wrong, errW := h.a.Login(ctx, "a@example.com", "nope", "2.2.2.2")
	unknown, errU := h.a.Login(ctx, "ghost@example.com", "nope", "2.2.2.3")
	if wrong.Outcome != LoginBadCredentials || unknown.Outcome != LoginBadCredentials {
		t.Fatalf("outcomes: %v %v", wrong.Outcome, unknown.Outcome)
	}
	if !errors.Is(errW, ErrInvalidCredentials) || !errors.Is(errU, ErrInvalidCredentials) || errW.Error() != errU.Error() {
		t.Fatalf("errors differ: %v / %v", errW, errU)
	}
	if wrong.Token != "" || unknown.Token != "" || wrong.Challenge != "" || unknown.Challenge != "" || wrong.User != nil || unknown.User != nil {
		t.Fatal("failure leaked data")
	}
	if wrong.RetryAfter != unknown.RetryAfter {
		t.Fatal("RetryAfter differs")
	}
}

func TestAccountsLoginUnknownUserRunsDummyHash(t *testing.T) {
	// A missing user must cost a hash comparison, like a wrong password.
	h := newAcctHarness(t)
	h.addUser(t, "u1", "a@example.com", "correct horse")
	_, _ = h.a.Login(ctx, "ghost@example.com", "x", "3.3.3.3") // warm the dummy hash
	time0 := time.Now()
	for i := 0; i < 3; i++ {
		_, _ = h.a.Login(ctx, "ghost@example.com", "x", "3.3.3.4")
	}
	unknown := time.Since(time0)
	time0 = time.Now()
	for i := 0; i < 3; i++ {
		_, _ = h.a.Login(ctx, "a@example.com", "x", "3.3.3.5")
	}
	wrong := time.Since(time0)
	if unknown < wrong/4 {
		t.Fatalf("unknown user is far faster than wrong password: %v vs %v", unknown, wrong)
	}
}

func TestAccountsLoginTypedNilUserIsUnknown(t *testing.T) {
	h := newAcctHarness(t, func(c *AccountsConfig) {
		c.Callbacks.FindByLogin = func(context.Context, string) (AuthenticatableUser, error) {
			var u *SimpleWorkflowUser
			return u, nil // non-nil interface holding a nil pointer
		}
	})
	res, err := h.a.Login(ctx, "a@example.com", "x", "4.4.4.4")
	if res.Outcome != LoginBadCredentials || !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("got %+v %v", res, err)
	}
}

func TestAccountsLoginLookupErrorIsBadCredentials(t *testing.T) {
	h := newAcctHarness(t, func(c *AccountsConfig) {
		c.Callbacks.FindByLogin = func(context.Context, string) (AuthenticatableUser, error) {
			return nil, errors.New("db down")
		}
	})
	res, _ := h.a.Login(ctx, "a@example.com", "x", "4.4.4.5")
	if res.Outcome != LoginBadCredentials {
		t.Fatalf("got %v", res.Outcome)
	}
}

func TestAccountsLoginFallsBackToFindByEmail(t *testing.T) {
	h := newAcctHarness(t)
	h.addUser(t, "u1", "a@example.com", "pw-correct-1")
	find := h.a.callbacks.FindByLogin
	h.a.callbacks.FindByLogin = nil
	h.a.callbacks.FindByEmail = find
	res, err := h.a.Login(ctx, "a@example.com", "pw-correct-1", "4.4.4.6")
	if err != nil || res.Outcome != LoginOK {
		t.Fatalf("got %+v %v", res, err)
	}
}

func TestAccountsLoginNoLookupConfigured(t *testing.T) {
	h := newAcctHarness(t, func(c *AccountsConfig) { c.Callbacks.FindByLogin = nil })
	_, err := h.a.Login(ctx, "a@example.com", "x", "4.4.4.7")
	if !errors.Is(err, ErrLookupNotConfigured) {
		t.Fatalf("got %v", err)
	}
}

func TestAccountsLoginUnverified(t *testing.T) {
	h := newAcctHarness(t, func(c *AccountsConfig) { c.RequireVerifiedEmail = true })
	u := h.addUser(t, "u1", "a@example.com", "pw-correct-1")
	u.EmailVerified = false
	res, err := h.a.Login(ctx, "a@example.com", "pw-correct-1", "5.5.5.5")
	if res.Outcome != LoginUnverified || !errors.Is(err, ErrEmailUnverified) || res.Token != "" {
		t.Fatalf("got %+v %v", res, err)
	}
	// A wrong password must not reveal that the account is unverified.
	res, _ = h.a.Login(ctx, "a@example.com", "wrong", "5.5.5.6")
	if res.Outcome != LoginBadCredentials {
		t.Fatalf("wrong password on unverified account: %v", res.Outcome)
	}
}

func TestAccountsLoginUnverifiedAllowedByDefault(t *testing.T) {
	h := newAcctHarness(t) // today's controller does not gate on verification
	u := h.addUser(t, "u1", "a@example.com", "pw-correct-1")
	u.EmailVerified = false
	res, _ := h.a.Login(ctx, "a@example.com", "pw-correct-1", "5.5.5.7")
	if res.Outcome != LoginOK {
		t.Fatalf("got %v", res.Outcome)
	}
}

func TestAccountsLoginTwoFactorRequired(t *testing.T) {
	h := newAcctHarness(t)
	h.addTwoFactorUser(t, "u1", "a@example.com", "pw-correct-1")
	res, err := h.a.Login(ctx, "a@example.com", "pw-correct-1", "6.6.6.6")
	if err != nil || res.Outcome != LoginTwoFactor || res.Challenge == "" || res.Token != "" {
		t.Fatalf("got %+v %v", res, err)
	}
	// The challenge is not an access token.
	if _, err := h.a.jwt.VerifyToken(res.Challenge); err == nil {
		t.Fatal("challenge accepted as an access token")
	}
}

func TestAccountsLoginThrottledAtSixthAttempt(t *testing.T) {
	h := newAcctHarness(t)
	h.addUser(t, "u1", "a@example.com", "pw-correct-1")
	for i := 1; i <= 5; i++ {
		res, _ := h.a.Login(ctx, "a@example.com", "wrong", "7.7.7.7")
		if res.Outcome != LoginBadCredentials {
			t.Fatalf("attempt %d: %v", i, res.Outcome)
		}
	}
	// 6th attempt: throttled even with the right password.
	res, err := h.a.Login(ctx, "a@example.com", "pw-correct-1", "7.7.7.7")
	var te *ThrottledError
	if res.Outcome != LoginThrottled || res.RetryAfter <= 0 || !errors.Is(err, ErrThrottled) || !errors.As(err, &te) || te.RetryAfter != res.RetryAfter {
		t.Fatalf("got %+v %v", res, err)
	}
	if res.Token != "" || res.User != nil {
		t.Fatal("throttled result leaked data")
	}
	// A different IP has its own counter (key is email + IP).
	res, _ = h.a.Login(ctx, "a@example.com", "pw-correct-1", "7.7.7.8")
	if res.Outcome != LoginOK {
		t.Fatalf("other IP: %v", res.Outcome)
	}
}

func TestAccountsLoginThrottleKeyCaseInsensitiveEvenForUnknownUsers(t *testing.T) {
	h := newAcctHarness(t)
	for i := 0; i < 5; i++ {
		_, _ = h.a.Login(ctx, "GHOST@example.com", "x", "7.7.7.9")
	}
	res, _ := h.a.Login(ctx, "ghost@EXAMPLE.com", "x", "7.7.7.9")
	if res.Outcome != LoginThrottled {
		t.Fatalf("unknown user not throttled: %v", res.Outcome)
	}
}

func TestAccountsLoginResetOnSuccess(t *testing.T) {
	h := newAcctHarness(t)
	h.addUser(t, "u1", "a@example.com", "pw-correct-1")
	for round := 0; round < 3; round++ { // 3 x (4 failures + 1 success) > 5 attempts
		for i := 0; i < 4; i++ {
			_, _ = h.a.Login(ctx, "a@example.com", "wrong", "8.8.8.8")
		}
		res, _ := h.a.Login(ctx, "a@example.com", "pw-correct-1", "8.8.8.8")
		if res.Outcome != LoginOK {
			t.Fatalf("round %d: legitimate user throttled (%v)", round, res.Outcome)
		}
	}
}

func TestAccountsLoginThrottleStoreFailsClosed(t *testing.T) {
	h := newAcctHarness(t)
	h.addUser(t, "u1", "a@example.com", "pw-correct-1")
	useStoreFailing(t)
	res, err := h.a.Login(ctx, "a@example.com", "pw-correct-1", "9.9.9.9")
	if res.Outcome != LoginThrottled || !errors.Is(err, ErrThrottleStore) || res.Token != "" {
		t.Fatalf("got %+v %v", res, err)
	}
}

func useStoreFailing(t *testing.T) {
	t.Helper()
	s := useStore(t)
	s.fail = true
}

func TestAccountsCompleteTwoFactorTOTP(t *testing.T) {
	h := newAcctHarness(t)
	secret, _ := h.addTwoFactorUser(t, "u1", "a@example.com", "pw-correct-1")
	ch := h.challenge(t, "a@example.com", "pw-correct-1", "10.0.0.1")
	code, _ := h.totp.GenerateCode(secret)
	res, err := h.a.CompleteTwoFactor(ctx, ch, code, "10.0.0.1")
	if err != nil || res.Outcome != LoginOK || res.Token == "" || res.User.GetAuthIdentifier() != "u1" {
		t.Fatalf("got %+v %v", res, err)
	}
}

func TestAccountsCompleteTwoFactorReplayRejected(t *testing.T) {
	h := newAcctHarness(t)
	secret, _ := h.addTwoFactorUser(t, "u1", "a@example.com", "pw-correct-1")
	code, _ := h.totp.GenerateCode(secret)
	ch := h.challenge(t, "a@example.com", "pw-correct-1", "10.0.0.2")
	if res, err := h.a.CompleteTwoFactor(ctx, ch, code, "10.0.0.2"); err != nil || res.Outcome != LoginOK {
		t.Fatalf("first use: %+v %v", res, err)
	}
	ch2 := h.challenge(t, "a@example.com", "pw-correct-1", "10.0.0.2")
	res, err := h.a.CompleteTwoFactor(ctx, ch2, code, "10.0.0.2")
	if !errors.Is(err, ErrInvalidCode) || res.Token != "" {
		t.Fatalf("replay accepted: %+v %v", res, err)
	}
}

func TestAccountsCompleteTwoFactorReplayRace(t *testing.T) {
	h := newAcctHarness(t)
	secret, _ := h.addTwoFactorUser(t, "u1", "a@example.com", "pw-correct-1")
	code, _ := h.totp.GenerateCode(secret)
	ch := h.challenge(t, "a@example.com", "pw-correct-1", "10.0.0.3")
	var ok int32
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if res, err := h.a.CompleteTwoFactor(ctx, ch, code, "10.0.0.3"); err == nil && res.Outcome == LoginOK {
				atomic.AddInt32(&ok, 1)
			}
		}()
	}
	wg.Wait()
	if ok != 1 {
		t.Fatalf("%d concurrent uses of one code succeeded, want 1", ok)
	}
}

func TestAccountsCompleteTwoFactorWrongCode(t *testing.T) {
	h := newAcctHarness(t)
	h.addTwoFactorUser(t, "u1", "a@example.com", "pw-correct-1")
	ch := h.challenge(t, "a@example.com", "pw-correct-1", "10.0.0.4")
	res, err := h.a.CompleteTwoFactor(ctx, ch, "000000", "10.0.0.4")
	if !errors.Is(err, ErrInvalidCode) || res.Outcome != LoginBadCredentials || res.Token != "" {
		t.Fatalf("got %+v %v", res, err)
	}
	if _, err := h.a.CompleteTwoFactor(ctx, ch, "", "10.0.0.4"); !errors.Is(err, ErrInvalidCode) {
		t.Fatalf("empty code: %v", err)
	}
}

func TestAccountsCompleteTwoFactorRecoveryCodeSingleUse(t *testing.T) {
	h := newAcctHarness(t)
	_, plain := h.addTwoFactorUser(t, "u1", "a@example.com", "pw-correct-1")
	ch := h.challenge(t, "a@example.com", "pw-correct-1", "10.0.0.5")
	res, err := h.a.CompleteTwoFactor(ctx, ch, plain[0], "10.0.0.5")
	if err != nil || res.Outcome != LoginOK {
		t.Fatalf("first use: %+v %v", res, err)
	}
	if got := len(h.users["u1"].RecoveryCodes); got != 3 {
		t.Fatalf("remaining codes = %d, want 3", got)
	}
	res, err = h.a.CompleteTwoFactor(ctx, ch, plain[0], "10.0.0.5")
	if !errors.Is(err, ErrInvalidCode) || res.Token != "" {
		t.Fatalf("recovery code reused: %+v %v", res, err)
	}
	// Another code still works.
	if res, err = h.a.CompleteTwoFactor(ctx, ch, plain[1], "10.0.0.5"); err != nil || res.Outcome != LoginOK {
		t.Fatalf("second code: %+v %v", res, err)
	}
}

func TestAccountsRecoveryCodeConcurrentUseConsumedOnce(t *testing.T) {
	h := newAcctHarness(t)
	_, plain := h.addTwoFactorUser(t, "u1", "a@example.com", "pw-correct-1")
	ch := h.challenge(t, "a@example.com", "pw-correct-1", "10.0.0.6")
	var ok int32
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if res, err := h.a.CompleteTwoFactor(ctx, ch, plain[0], "10.0.0.6"); err == nil && res.Outcome == LoginOK {
				atomic.AddInt32(&ok, 1)
			}
		}()
	}
	wg.Wait()
	if ok != 1 {
		t.Fatalf("recovery code redeemed %d times, want 1", ok)
	}
}

func TestAccountsRecoveryCodeNotConsumableRefused(t *testing.T) {
	h := newAcctHarness(t, func(c *AccountsConfig) { c.Callbacks.UpdateRecoveryCodes = nil })
	_, plain := h.addTwoFactorUser(t, "u1", "a@example.com", "pw-correct-1")
	ch := h.challenge(t, "a@example.com", "pw-correct-1", "10.0.0.7")
	res, err := h.a.CompleteTwoFactor(ctx, ch, plain[0], "10.0.0.7")
	if err == nil || res.Token != "" || res.Outcome == LoginOK {
		t.Fatalf("code accepted without being consumed: %+v %v", res, err)
	}
}

func TestAccountsRecoveryCodePersistFailureRefused(t *testing.T) {
	h := newAcctHarness(t, func(c *AccountsConfig) {
		c.Callbacks.UpdateRecoveryCodes = func(context.Context, string, []string) error { return errors.New("db down") }
	})
	_, plain := h.addTwoFactorUser(t, "u1", "a@example.com", "pw-correct-1")
	ch := h.challenge(t, "a@example.com", "pw-correct-1", "10.0.0.8")
	res, err := h.a.CompleteTwoFactor(ctx, ch, plain[0], "10.0.0.8")
	if err == nil || res.Token != "" {
		t.Fatalf("got %+v %v", res, err)
	}
}

func TestAccountsCompleteTwoFactorChallengeExpired(t *testing.T) {
	h := newAcctHarness(t)
	secret, _ := h.addTwoFactorUser(t, "u1", "a@example.com", "pw-correct-1")
	expired := NewTwoFactorChallengeBroker("accounts-secret-test-32-chars!!!")
	expired.jwt.ttl = -time.Minute
	tok, err := expired.GenerateChallengeToken("u1")
	if err != nil {
		t.Fatal(err)
	}
	code, _ := h.totp.GenerateCode(secret)
	res, err := h.a.CompleteTwoFactor(ctx, tok, code, "10.0.1.1")
	if !errors.Is(err, ErrInvalidChallenge) || res.Token != "" {
		t.Fatalf("expired challenge accepted: %+v %v", res, err)
	}
}

func TestAccountsCompleteTwoFactorChallengeMisuse(t *testing.T) {
	h := newAcctHarness(t)
	secret, _ := h.addTwoFactorUser(t, "u1", "a@example.com", "pw-correct-1")
	code, _ := h.totp.GenerateCode(secret)
	// An access token is not a challenge.
	access, _ := h.a.jwt.GenerateToken("u1")
	if _, err := h.a.CompleteTwoFactor(ctx, access, code, "10.0.1.2"); !errors.Is(err, ErrInvalidChallenge) {
		t.Fatalf("access token as challenge: %v", err)
	}
	// A challenge is not an access token (also covered at login), and garbage fails.
	if _, err := h.a.CompleteTwoFactor(ctx, "garbage", code, "10.0.1.2"); !errors.Is(err, ErrInvalidChallenge) {
		t.Fatalf("garbage: %v", err)
	}
	// A challenge signed with another secret is refused.
	other := NewTwoFactorChallengeBroker("another-secret-another-secret-12")
	tok, _ := other.GenerateChallengeToken("u1")
	if _, err := h.a.CompleteTwoFactor(ctx, tok, code, "10.0.1.2"); !errors.Is(err, ErrInvalidChallenge) {
		t.Fatalf("foreign challenge: %v", err)
	}
}

func TestAccountsCompleteTwoFactorUserGone(t *testing.T) {
	h := newAcctHarness(t)
	h.addTwoFactorUser(t, "u1", "a@example.com", "pw-correct-1")
	ch := h.challenge(t, "a@example.com", "pw-correct-1", "10.0.1.3")
	h.mu.Lock()
	delete(h.users, "u1")
	h.mu.Unlock()
	if _, err := h.a.CompleteTwoFactor(ctx, ch, "123456", "10.0.1.3"); !errors.Is(err, ErrInvalidChallenge) {
		t.Fatalf("got %v", err)
	}
}

func TestAccountsCompleteTwoFactorThrottled(t *testing.T) {
	h := newAcctHarness(t)
	secret, _ := h.addTwoFactorUser(t, "u1", "a@example.com", "pw-correct-1")
	ch := h.challenge(t, "a@example.com", "pw-correct-1", "10.0.2.1")
	for i := 0; i < 5; i++ {
		if _, err := h.a.CompleteTwoFactor(ctx, ch, "000000", "10.0.2.1"); !errors.Is(err, ErrInvalidCode) {
			t.Fatalf("attempt %d: %v", i+1, err)
		}
	}
	code, _ := h.totp.GenerateCode(secret)
	res, err := h.a.CompleteTwoFactor(ctx, ch, code, "10.0.2.1")
	if res.Outcome != LoginThrottled || res.RetryAfter <= 0 || !errors.Is(err, ErrThrottled) || res.Token != "" {
		t.Fatalf("6th attempt: %+v %v", res, err)
	}
}

func TestAccountsCompleteTwoFactorKeyedByUserNotIP(t *testing.T) {
	h := newAcctHarness(t)
	h.addTwoFactorUser(t, "u1", "a@example.com", "pw-correct-1")
	ch := h.challenge(t, "a@example.com", "pw-correct-1", "10.0.2.2")
	for i := 0; i < 5; i++ {
		_, _ = h.a.CompleteTwoFactor(ctx, ch, "000000", "10.0.2.2")
	}
	res, _ := h.a.CompleteTwoFactor(ctx, ch, "000000", "10.0.2.99") // rotating IP does not help
	if res.Outcome != LoginThrottled {
		t.Fatalf("got %v", res.Outcome)
	}
}

func TestAccountsCompleteTwoFactorStoreFailsClosed(t *testing.T) {
	h := newAcctHarness(t)
	secret, _ := h.addTwoFactorUser(t, "u1", "a@example.com", "pw-correct-1")
	ch := h.challenge(t, "a@example.com", "pw-correct-1", "10.0.2.3")
	useStoreFailing(t)
	code, _ := h.totp.GenerateCode(secret)
	res, err := h.a.CompleteTwoFactor(ctx, ch, code, "10.0.2.3")
	if res.Outcome != LoginThrottled || !errors.Is(err, ErrThrottleStore) || res.Token != "" {
		t.Fatalf("got %+v %v", res, err)
	}
}

func TestAccountsCompleteTwoFactorResetsOnSuccess(t *testing.T) {
	h := newAcctHarness(t)
	secret, plain := h.addTwoFactorUser(t, "u1", "a@example.com", "pw-correct-1")
	ch := h.challenge(t, "a@example.com", "pw-correct-1", "10.0.2.4")
	for i := 0; i < 4; i++ {
		_, _ = h.a.CompleteTwoFactor(ctx, ch, "000000", "10.0.2.4")
	}
	if res, err := h.a.CompleteTwoFactor(ctx, ch, plain[0], "10.0.2.4"); err != nil || res.Outcome != LoginOK {
		t.Fatalf("success: %+v %v", res, err)
	}
	// The counter was cleared: five fresh failures are allowed again.
	for i := 0; i < 4; i++ {
		if _, err := h.a.CompleteTwoFactor(ctx, ch, "000000", "10.0.2.4"); !errors.Is(err, ErrInvalidCode) {
			t.Fatalf("after reset, attempt %d: %v", i+1, err)
		}
	}
	_ = secret
}

func TestAccountsBeginAndConfirmTwoFactor(t *testing.T) {
	h := newAcctHarness(t)
	h.addUser(t, "u1", "a@example.com", "pw-correct-1")
	secret, uri, recovery, err := h.a.BeginTwoFactor(ctx, "u1")
	if err != nil || secret == "" || !strings.HasPrefix(uri, "otpauth://totp/") || !strings.Contains(uri, secret) || len(recovery) != 8 {
		t.Fatalf("begin: %q %q %v %v", secret, uri, recovery, err)
	}
	if h.users["u1"].TwoFactorEnabled {
		t.Fatal("2FA enabled before confirmation")
	}
	if len(h.revoked) != 0 {
		t.Fatal("credentials revoked before confirmation")
	}
	if err := h.a.ConfirmTwoFactor(ctx, "u1", "000000"); !errors.Is(err, ErrInvalidCode) {
		t.Fatalf("wrong code: %v", err)
	}
	if h.users["u1"].TwoFactorEnabled {
		t.Fatal("enabled with a wrong code")
	}
	code, _ := h.totp.GenerateCode(secret)
	if err := h.a.ConfirmTwoFactor(ctx, "u1", code); err != nil {
		t.Fatal(err)
	}
	u := h.users["u1"]
	if !u.TwoFactorEnabled || u.TwoFactorSecret != secret || len(u.RecoveryCodes) != 8 {
		t.Fatalf("not enabled: %+v", u)
	}
	for _, c := range recovery { // only hashes are stored
		for _, s := range u.RecoveryCodes {
			if s == c {
				t.Fatal("plain recovery code stored")
			}
		}
	}
	// The codes shown at Begin are the ones that work.
	if ok, _ := h.totp.VerifyRecoveryCode(recovery[0], append([]string(nil), u.RecoveryCodes...)); !ok {
		t.Fatal("recovery codes shown at Begin do not match stored hashes")
	}
	if len(h.revoked) != 1 || h.revoked[0] != "u1" || len(h.ptRevok) != 1 || h.ptRevok[0] != "u1" {
		t.Fatalf("enabling 2FA must revoke older credentials: jwt=%v pat=%v", h.revoked, h.ptRevok)
	}
	// Pending state is consumed.
	if err := h.a.ConfirmTwoFactor(ctx, "u1", code); !errors.Is(err, ErrNoPendingTwoFactor) {
		t.Fatalf("second confirm: %v", err)
	}
}

func TestAccountsConfirmTwoFactorWithoutBegin(t *testing.T) {
	h := newAcctHarness(t)
	h.addUser(t, "u1", "a@example.com", "pw-correct-1")
	if err := h.a.ConfirmTwoFactor(ctx, "u1", "123456"); !errors.Is(err, ErrNoPendingTwoFactor) {
		t.Fatalf("got %v", err)
	}
}

func TestAccountsConfirmTwoFactorPendingIsPerUserAndExpires(t *testing.T) {
	h := newAcctHarness(t)
	h.addUser(t, "u1", "a@example.com", "pw-correct-1")
	h.addUser(t, "u2", "b@example.com", "pw-correct-2")
	secret, _, _, _ := h.a.BeginTwoFactor(ctx, "u1")
	code, _ := h.totp.GenerateCode(secret)
	if err := h.a.ConfirmTwoFactor(ctx, "u2", code); !errors.Is(err, ErrNoPendingTwoFactor) {
		t.Fatalf("another user confirmed u1's setup: %v", err)
	}
	h.a.pendingMu.Lock()
	p := h.a.pending["u1"]
	p.expires = time.Now().Add(-time.Second)
	h.a.pending["u1"] = p
	h.a.pendingMu.Unlock()
	if err := h.a.ConfirmTwoFactor(ctx, "u1", code); !errors.Is(err, ErrNoPendingTwoFactor) {
		t.Fatalf("expired setup confirmed: %v", err)
	}
}

func TestAccountsConfirmTwoFactorCallbackFailureDoesNotRevokeOrConsume(t *testing.T) {
	h := newAcctHarness(t, func(c *AccountsConfig) {
		c.Callbacks.EnableTwoFactor = func(context.Context, string, string, []string) error { return errors.New("db down") }
	})
	h.addUser(t, "u1", "a@example.com", "pw-correct-1")
	secret, _, _, _ := h.a.BeginTwoFactor(ctx, "u1")
	code, _ := h.totp.GenerateCode(secret)
	if err := h.a.ConfirmTwoFactor(ctx, "u1", code); err == nil {
		t.Fatal("expected error")
	}
	if len(h.revoked) != 0 {
		t.Fatal("revoked although nothing changed")
	}
}

func TestAccountsDisableTwoFactor(t *testing.T) {
	h := newAcctHarness(t)
	h.addTwoFactorUser(t, "u1", "a@example.com", "pw-correct-1")
	if err := h.a.DisableTwoFactor(ctx, "u1", "pw-correct-1", "", "12.0.0.1"); err != nil {
		t.Fatal(err)
	}
	if h.users["u1"].TwoFactorEnabled {
		t.Fatal("still enabled")
	}
	if len(h.revoked) != 1 || h.revoked[0] != "u1" || len(h.ptRevok) != 1 {
		t.Fatalf("disabling 2FA must revoke older credentials: jwt=%v pat=%v", h.revoked, h.ptRevok)
	}
}

func TestAccountsDisableTwoFactorNotConfigured(t *testing.T) {
	h := newAcctHarness(t, func(c *AccountsConfig) { c.Callbacks.DisableTwoFactor = nil })
	h.addUser(t, "u1", "a@example.com", "pw-correct-1")
	if err := h.a.DisableTwoFactor(ctx, "u1", "pw-correct-1", "", "12.0.0.1"); !errors.Is(err, ErrCallbackNotConfigured) {
		t.Fatalf("got %v", err)
	}
	if len(h.revoked) != 0 {
		t.Fatal("revoked without disabling")
	}
}

func TestAccountsRevocationFailureIsReported(t *testing.T) {
	h := newAcctHarness(t, func(c *AccountsConfig) { c.Revoker = failingRevoker{} })
	h.addTwoFactorUser(t, "u1", "a@example.com", "pw-correct-1")
	err := h.a.DisableTwoFactor(ctx, "u1", "pw-correct-1", "", "12.0.0.1")
	if !errors.Is(err, ErrRevocationFailed) {
		t.Fatalf("got %v", err)
	}
	if h.users["u1"].TwoFactorEnabled {
		t.Fatal("the change itself should have been applied")
	}
	if len(h.ptRevok) != 1 {
		t.Fatal("one failing revoker must not skip the others")
	}
}

type failingRevoker struct{}

func (failingRevoker) Check(*JWTClaims) (bool, error)                 { return false, nil }
func (failingRevoker) RevokeClaims(context.Context, *JWTClaims) error { return nil }
func (failingRevoker) RevokeUser(context.Context, string) error       { return errors.New("down") }

func TestAccountsNilOptionalDependencies(t *testing.T) {
	h := newAcctHarness(t, func(c *AccountsConfig) { c.Revoker, c.PersonalTokens = nil, nil })
	h.addTwoFactorUser(t, "u1", "a@example.com", "pw-correct-1")
	if err := h.a.DisableTwoFactor(ctx, "u1", "pw-correct-1", "", "12.0.0.1"); err != nil {
		t.Fatal(err)
	}
}

func TestAccountsLoginWithoutJWTLeavesTokenEmpty(t *testing.T) {
	h := newAcctHarness(t, func(c *AccountsConfig) { c.JWT = nil })
	h.addUser(t, "u1", "a@example.com", "pw-correct-1")
	res, err := h.a.Login(ctx, "a@example.com", "pw-correct-1", "11.0.0.1")
	if err != nil || res.Outcome != LoginOK || res.Token != "" || res.User == nil {
		t.Fatalf("got %+v %v", res, err)
	}
}

func TestAccountsDisableTwoFactorNeedsProof(t *testing.T) {
	h := newAcctHarness(t)
	secret, _ := h.addTwoFactorUser(t, "u1", "a@example.com", "pw-correct-1")
	for _, c := range [][2]string{{"", ""}, {"wrong", ""}, {"", "000000"}} {
		if err := h.a.DisableTwoFactor(ctx, "u1", c[0], c[1], "12.1.1.1"); !errors.Is(err, ErrInvalidCode) {
			t.Fatalf("proof %v: %v", c, err)
		}
	}
	if !h.users["u1"].TwoFactorEnabled || len(h.revoked) != 0 {
		t.Fatal("disabled without proof")
	}
	// the three failures were counted: two more exhaust the limit of 5
	_ = h.a.DisableTwoFactor(ctx, "u1", "x", "", "12.1.1.1")
	_ = h.a.DisableTwoFactor(ctx, "u1", "x", "", "12.1.1.1")
	code, _ := h.totp.GenerateCode(secret)
	err := h.a.DisableTwoFactor(ctx, "u1", "pw-correct-1", code, "12.1.1.1")
	if !errors.Is(err, ErrThrottled) || !h.users["u1"].TwoFactorEnabled {
		t.Fatalf("throttled disable must not evaluate the proof: %v", err)
	}
}

func TestAccountsDisableTwoFactorByCodeAndReset(t *testing.T) {
	h := newAcctHarness(t)
	secret, _ := h.addTwoFactorUser(t, "u1", "a@example.com", "pw-correct-1")
	for i := 0; i < 4; i++ {
		_ = h.a.DisableTwoFactor(ctx, "u1", "x", "", "12.2.2.2")
	}
	code, _ := h.totp.GenerateCode(secret)
	if err := h.a.DisableTwoFactor(ctx, "u1", "", code, "12.2.2.2"); err != nil {
		t.Fatal(err)
	}
	if h.users["u1"].TwoFactorEnabled || len(h.revoked) != 1 {
		t.Fatal("not disabled/revoked")
	}
	// counter cleared by the success
	h.users["u1"].TwoFactorEnabled = true
	for i := 0; i < 4; i++ {
		if err := h.a.DisableTwoFactor(ctx, "u1", "x", "", "12.2.2.2"); !errors.Is(err, ErrInvalidCode) {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
}

func TestAccountsDisableTwoFactorStoreFailsClosed(t *testing.T) {
	h := newAcctHarness(t)
	h.addTwoFactorUser(t, "u1", "a@example.com", "pw-correct-1")
	useStoreFailing(t)
	err := h.a.DisableTwoFactor(ctx, "u1", "pw-correct-1", "", "12.3.3.3")
	if !errors.Is(err, ErrThrottleStore) || !h.users["u1"].TwoFactorEnabled {
		t.Fatalf("got %v", err)
	}
}

func TestAccountsBeginRefusedWhenAlreadyEnabled(t *testing.T) {
	h := newAcctHarness(t)
	h.addTwoFactorUser(t, "u1", "a@example.com", "pw-correct-1")
	if _, _, _, err := h.a.BeginTwoFactor(ctx, "u1"); !errors.Is(err, ErrTwoFactorAlreadyEnabled) {
		t.Fatalf("got %v", err)
	}
}

func TestAccountsCompleteTwoFactorRefusedAfterDisable(t *testing.T) {
	h := newAcctHarness(t)
	secret, _ := h.addTwoFactorUser(t, "u1", "a@example.com", "pw-correct-1")
	ch := h.challenge(t, "a@example.com", "pw-correct-1", "12.4.4.4")
	if err := h.a.DisableTwoFactor(ctx, "u1", "pw-correct-1", "", "12.4.4.4"); err != nil {
		t.Fatal(err)
	}
	code, _ := h.totp.GenerateCode(secret)
	res, err := h.a.CompleteTwoFactor(ctx, ch, code, "12.4.4.4")
	if !errors.Is(err, ErrInvalidChallenge) || res.Token != "" {
		t.Fatalf("got %+v %v", res, err)
	}
}

func TestAccountsFindByLoginTakesPrecedence(t *testing.T) {
	h := newAcctHarness(t)
	h.addUser(t, "u1", "a@example.com", "pw-correct-1")
	called := false
	h.a.callbacks.FindByEmail = func(context.Context, string) (AuthenticatableUser, error) {
		called = true
		return nil, nil
	}
	res, _ := h.a.Login(ctx, "a@example.com", "pw-correct-1", "12.5.5.5")
	if res.Outcome != LoginOK || called {
		t.Fatalf("FindByEmail used (%v) or login failed (%v)", called, res.Outcome)
	}
}
