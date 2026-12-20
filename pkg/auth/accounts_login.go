package auth

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// LoginOutcome is the decision Login or CompleteTwoFactor reached.
type LoginOutcome int

const (
	// LoginOK: authenticated. Token holds the JWT when a JWTManager is set.
	LoginOK LoginOutcome = iota + 1
	// LoginTwoFactor: password accepted, a second factor is due. Challenge
	// holds the short-lived token to hand to CompleteTwoFactor.
	LoginTwoFactor
	// LoginThrottled: too many attempts; RetryAfter says when to try again.
	// Also the outcome when the limiter itself failed (fail closed).
	LoginThrottled
	// LoginUnverified: right password, unverified email (only with
	// AccountsConfig.RequireVerifiedEmail).
	LoginUnverified
	// LoginBadCredentials: unknown user, wrong password, or (for
	// CompleteTwoFactor) a bad challenge or code.
	LoginBadCredentials
)

func (o LoginOutcome) String() string {
	switch o {
	case LoginOK:
		return "ok"
	case LoginTwoFactor:
		return "two_factor"
	case LoginThrottled:
		return "throttled"
	case LoginUnverified:
		return "unverified"
	case LoginBadCredentials:
		return "bad_credentials"
	}
	return "unknown"
}

// LoginResult is what Login and CompleteTwoFactor decided. Fields not
// belonging to the outcome are zero: a failure never carries a User.
type LoginResult struct {
	Outcome    LoginOutcome
	Token      string
	Challenge  string
	RetryAfter time.Duration
	User       AuthenticatableUser
}

func (a *Accounts) lookup(ctx context.Context, identifier string) (AuthenticatableUser, error) {
	switch {
	case a.callbacks.FindByLogin != nil:
		return a.callbacks.FindByLogin(ctx, identifier)
	case a.callbacks.FindByEmail != nil:
		return a.callbacks.FindByEmail(ctx, identifier)
	}
	return nil, ErrLookupNotConfigured
}

// throttleResult turns a Throttle denial into a result and error.
func throttleResult(retry time.Duration, err error) (LoginResult, error) {
	res := LoginResult{Outcome: LoginThrottled, RetryAfter: retry}
	if err != nil { // limiter failure: denied, and the cause is reported
		return res, err
	}
	return res, &ThrottledError{RetryAfter: retry}
}

// Login decides a password login. Order, as in WorkflowController: the
// attempt is counted (email+IP, lower-cased, also for unknown users), the
// user is looked up, the password is checked in constant time (unknown user
// and wrong password are the same result), then unverified email (opt-in),
// then the two-factor branch, then the token. A lookup error counts as an
// unknown user. Reset clears the attempt counter once the password is right.
//
// Outcomes are also reported as errors: ErrInvalidCredentials,
// *ThrottledError (errors.Is ErrThrottled), ErrEmailUnverified. LoginOK and
// LoginTwoFactor return a nil error. Other errors are faults (no lookup
// configured, token signing failed, limiter store down).
func (a *Accounts) Login(ctx context.Context, identifier, password, ip string) (LoginResult, error) {
	if a.callbacks.FindByLogin == nil && a.callbacks.FindByEmail == nil {
		return LoginResult{}, ErrLookupNotConfigured
	}
	ok, retry, err := a.throttle.Check("login", identifier, ip)
	if !ok {
		return throttleResult(retry, err)
	}
	user, lerr := a.lookup(ctx, identifier)
	if lerr != nil || isNilUser(user) {
		user = nil
	}
	if !checkPasswordConstantTime(user, password) {
		return LoginResult{Outcome: LoginBadCredentials}, ErrInvalidCredentials
	}
	a.throttle.Reset("login", identifier, ip)

	if a.requireVerify && !user.IsEmailVerified() {
		return LoginResult{Outcome: LoginUnverified}, ErrEmailUnverified
	}
	if user.IsTwoFactorEnabled() {
		if a.challenge == nil {
			return LoginResult{}, ErrChallengeNotConfigured
		}
		ch, err := a.challenge.GenerateChallengeToken(user.GetAuthIdentifier())
		if err != nil {
			return LoginResult{}, fmt.Errorf("auth: issue two-factor challenge: %w", err)
		}
		return LoginResult{Outcome: LoginTwoFactor, Challenge: ch}, nil
	}
	return a.success(user)
}

func (a *Accounts) success(user AuthenticatableUser) (LoginResult, error) {
	res := LoginResult{Outcome: LoginOK, User: user}
	if a.jwt != nil {
		tok, err := a.jwt.GenerateToken(user.GetAuthIdentifier())
		if err != nil {
			return LoginResult{}, fmt.Errorf("auth: issue token: %w", err)
		}
		res.Token = tok
	}
	return res, nil
}

// CompleteTwoFactor finishes a login that returned LoginTwoFactor. code is a
// TOTP code or a recovery code. Order, as in WorkflowController: challenge
// token, user lookup, throttle (per user id, so rotating IPs does not help),
// then the code. A TOTP step may be used once (replay); a recovery code is
// consumed under a per-user lock and refused unless UpdateRecoveryCodes
// persisted the consumption. ip is unused by the default limits (the key is
// the user id) and kept for limiter options.
//
// A code that is not a valid TOTP code is retried as a recovery code, so a
// mistyped TOTP code costs one recovery-code lookup (no extra throttle hit).
// The replay map, the per-user recovery lock and the pending-setup map are
// in-process only: with several instances, make UpdateRecoveryCodes a
// compare-and-swap on the stored codes so one code cannot be consumed twice.
//
// Failures: ErrInvalidChallenge, ErrInvalidCode, *ThrottledError, and
// faults; the result's Outcome is LoginBadCredentials or LoginThrottled.
func (a *Accounts) CompleteTwoFactor(ctx context.Context, challenge, code, ip string) (LoginResult, error) {
	if a.challenge == nil {
		return LoginResult{}, ErrChallengeNotConfigured
	}
	bad := LoginResult{Outcome: LoginBadCredentials}
	userID, err := a.challenge.VerifyChallengeToken(challenge)
	if err != nil {
		return bad, ErrInvalidChallenge
	}
	if a.callbacks.FindByID == nil {
		return LoginResult{}, ErrLookupNotConfigured
	}
	user, err := a.callbacks.FindByID(ctx, userID)
	if err != nil || isNilUser(user) {
		return bad, ErrInvalidChallenge
	}
	if !user.IsTwoFactorEnabled() || user.GetTwoFactorSecret() == "" {
		return bad, ErrInvalidChallenge // 2FA was turned off since the challenge
	}
	ok, retry, terr := a.throttle.Check("2fa", userID, ip)
	if !ok {
		return throttleResult(retry, terr)
	}

	code = strings.TrimSpace(code)
	if code == "" {
		return bad, ErrInvalidCode
	}
	if matched, step := a.totp.VerifyCodeStep(user.GetTwoFactorSecret(), code); matched {
		if !a.replay.accept(userID, step) {
			return bad, ErrInvalidCode // the same code was already used
		}
	} else {
		fresh, err := a.consumeRecoveryCode(ctx, userID, code)
		if err != nil {
			return bad, err
		}
		user = fresh
	}
	a.throttle.Reset("2fa", userID, ip)
	return a.success(user)
}

// consumeRecoveryCode redeems a single-use recovery code. The user is read
// again inside a per-user lock so two requests cannot both redeem one code
// from a stale copy; the codes are copied because VerifyRecoveryCode edits
// its input in place.
func (a *Accounts) consumeRecoveryCode(ctx context.Context, userID, code string) (AuthenticatableUser, error) {
	unlock := a.locks.lock(userID)
	defer unlock()
	user, err := a.callbacks.FindByID(ctx, userID)
	if err != nil || isNilUser(user) {
		return nil, ErrInvalidChallenge
	}
	codes := append([]string(nil), user.GetRecoveryCodes()...)
	ok, remaining := a.totp.VerifyRecoveryCode(code, codes)
	if !ok {
		return nil, ErrInvalidCode
	}
	// Without persisting the consumption the code would stay usable, so
	// refuse rather than accept it silently.
	if a.callbacks.UpdateRecoveryCodes == nil {
		return nil, fmt.Errorf("%w: UpdateRecoveryCodes (recovery codes cannot be consumed)", ErrCallbackNotConfigured)
	}
	if err := a.callbacks.UpdateRecoveryCodes(ctx, userID, remaining); err != nil {
		return nil, fmt.Errorf("auth: consume recovery code: %w", err)
	}
	return user, nil
}

// BeginTwoFactor starts 2FA setup: it returns a new secret, the otpauth URI
// for a QR code and 8 plain recovery codes to show once. Nothing is stored
// on the user yet. The setup waits (in this process's memory, 15 minutes)
// for ConfirmTwoFactor; calling Begin again replaces it.
//
// It refuses with ErrTwoFactorAlreadyEnabled when 2FA is already on (stricter
// than WorkflowController, which allows it): replacing a secret needs
// DisableTwoFactor, with proof, first. The transport must still authenticate
// the caller. After ConfirmTwoFactor the transport must issue a fresh
// token or session, since the user's older ones are revoked.
func (a *Accounts) BeginTwoFactor(ctx context.Context, userID string) (secret, uri string, recovery []string, err error) {
	if a.callbacks.FindByID == nil {
		return "", "", nil, ErrLookupNotConfigured
	}
	u, err := a.callbacks.FindByID(ctx, userID)
	if err != nil || isNilUser(u) {
		return "", "", nil, ErrUserNotFound
	}
	if u.IsTwoFactorEnabled() {
		return "", "", nil, ErrTwoFactorAlreadyEnabled
	}
	secret, err = a.totp.GenerateSecret()
	if err != nil {
		return "", "", nil, fmt.Errorf("auth: generate 2FA secret: %w", err)
	}
	plain, hashed, err := a.totp.GenerateRecoveryCodes(8)
	if err != nil {
		return "", "", nil, fmt.Errorf("auth: generate recovery codes: %w", err)
	}
	now := time.Now()
	a.pendingMu.Lock()
	for id, p := range a.pending {
		if now.After(p.expires) {
			delete(a.pending, id)
		}
	}
	a.pending[userID] = pendingTwoFactor{secret: secret, plain: plain, hashed: hashed, expires: now.Add(pendingTwoFactorTTL)}
	a.pendingMu.Unlock()
	return secret, a.totp.ProvisioningURI(userID, secret), plain, nil
}

// ConfirmTwoFactor activates the setup begun by BeginTwoFactor when code is
// a valid TOTP code for its secret (ErrInvalidCode otherwise, ErrNoPendingTwoFactor
// without a live setup). It stores the secret and the hashes of the recovery
// codes shown at Begin through EnableTwoFactor, then ends the user's older
// JWTs, personal access tokens and sessions (the caller's own included: the
// transport must issue a fresh token or session). ErrRevocationFailed means
// the change was applied but revocation failed.
func (a *Accounts) ConfirmTwoFactor(ctx context.Context, userID, code string) error {
	_, err := a.ConfirmTwoFactorWithRecovery(ctx, userID, code)
	return err
}

// ConfirmTwoFactorWithRecovery is ConfirmTwoFactor that also returns the
// plain recovery codes (the ones BeginTwoFactor showed, whose hashes were
// stored) so a transport can show them again, as WorkflowController does.
// The codes are returned even with ErrRevocationFailed (the change was
// applied: without them the user could not use their recovery codes). They
// are kept in process memory only until the setup is confirmed or expires.
func (a *Accounts) ConfirmTwoFactorWithRecovery(ctx context.Context, userID, code string) ([]string, error) {
	if a.callbacks.EnableTwoFactor == nil {
		return nil, fmt.Errorf("%w: EnableTwoFactor", ErrCallbackNotConfigured)
	}
	// The entry is taken out under the lock before the callback runs, so two
	// concurrent confirms cannot both enable.
	now := time.Now()
	a.pendingMu.Lock()
	for id, q := range a.pending {
		if now.After(q.expires) {
			delete(a.pending, id)
		}
	}
	p, ok := a.pending[userID]
	if !ok {
		a.pendingMu.Unlock()
		return nil, ErrNoPendingTwoFactor
	}
	if !a.totp.VerifyCode(p.secret, code) {
		a.pendingMu.Unlock()
		return nil, ErrInvalidCode
	}
	delete(a.pending, userID)
	a.pendingMu.Unlock()

	if err := a.callbacks.EnableTwoFactor(ctx, userID, p.secret, p.hashed); err != nil {
		// Not terminal: put the setup back (unless a new Begin replaced it).
		a.pendingMu.Lock()
		if _, exists := a.pending[userID]; !exists && time.Now().Before(p.expires) {
			a.pending[userID] = p
		}
		a.pendingMu.Unlock()
		return nil, fmt.Errorf("auth: enable two-factor: %w", err)
	}
	// The plain codes now live only in this return value.
	return p.plain, a.revokeCredentials(ctx, userID)
}

// DisableTwoFactor turns 2FA off for a user who proves it is them: the
// current password, or a current TOTP code (same combinations as
// WorkflowController). The attempt is counted on the "2fa" throttle before
// the proof is evaluated (a throttled attempt returns *ThrottledError
// without looking at it), and the counter is reset on success. A wrong or
// missing proof returns ErrInvalidCode, the same for every cause; a code is
// never evaluated for a user with no stored 2FA secret (only the password
// can prove it then); a limiter failure denies. On success it ends the user's older JWTs, personal access
// tokens and sessions, the caller's own included: the transport must issue
// a fresh token or session. ErrRevocationFailed means the change was applied
// but revocation failed.
func (a *Accounts) DisableTwoFactor(ctx context.Context, userID, password, code, ip string) error {
	if a.callbacks.FindByID == nil {
		return ErrLookupNotConfigured
	}
	user, err := a.callbacks.FindByID(ctx, userID)
	if err != nil || isNilUser(user) {
		return ErrUserNotFound
	}
	ok, retry, terr := a.throttle.Check("2fa", userID, ip)
	if !ok {
		_, err := throttleResult(retry, terr)
		return err
	}
	confirmed := password != "" && checkPasswordConstantTime(user, password)
	// With no stored secret the code branch is never evaluated: a TOTP code
	// computed from an empty key must not count as proof.
	if !confirmed && code != "" && user.GetTwoFactorSecret() != "" {
		matched, step := a.totp.VerifyCodeStep(user.GetTwoFactorSecret(), code)
		confirmed = matched && a.replay.accept(userID, step)
	}
	if !confirmed {
		return ErrInvalidCode
	}
	a.throttle.Reset("2fa", userID, ip)
	if a.callbacks.DisableTwoFactor == nil {
		return fmt.Errorf("%w: DisableTwoFactor", ErrCallbackNotConfigured)
	}
	if err := a.callbacks.DisableTwoFactor(ctx, userID); err != nil {
		return fmt.Errorf("auth: disable two-factor: %w", err)
	}
	return a.revokeCredentials(ctx, userID)
}
