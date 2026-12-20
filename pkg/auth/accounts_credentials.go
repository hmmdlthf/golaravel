package auth

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/golaravel/golaravel/pkg/hash"
	"github.com/golaravel/golaravel/pkg/validation"
)

// Errors of the credential flows. Compare with errors.Is.
var (
	// ErrInvalidInput: a field failed validation (see *InvalidInputError for
	// the field and the message the controller shows).
	ErrInvalidInput = errors.New("auth: invalid input")
	// ErrEmailTaken: Register for an address that already has an account.
	ErrEmailTaken = errors.New("auth: the email has already been taken")
	// ErrVerificationNotConfigured: email verification links need a Signer or
	// a secret (ChallengeSecret or a JWT manager with an HMAC secret).
	ErrVerificationNotConfigured = errors.New("auth: email verification needs a signer or secret")
	// ErrPasswordResetTokenInvalid and ErrEmailVerificationInvalid (declared
	// in workflows.go) are the only answers for a bad, used, expired or
	// unknown reset token and a bad verification link.
)

// InvalidInputError says which field failed and why. It satisfies
// errors.Is(err, ErrInvalidInput).
type InvalidInputError struct{ Field, Message string }

func (e *InvalidInputError) Error() string { return "auth: invalid " + e.Field + ": " + e.Message }

func (e *InvalidInputError) Is(target error) bool { return target == ErrInvalidInput }

const (
	// passwordResetTTL and verificationTTL are today's controller values.
	passwordResetTTL = 60 * time.Minute
	verificationTTL  = 24 * time.Hour
	// changePasswordKey prefixes the "login"-kind throttle identifier for a
	// logged-in user's password change, so it never shares a counter with
	// login attempts.
	changePasswordKey = "change-password:"
)

// firstError turns the validator's messages for field into an error.
func firstError(v *validation.Validator, field string) error {
	if msgs := v.Errors()[field]; len(msgs) > 0 {
		return &InvalidInputError{Field: field, Message: msgs[0]}
	}
	return nil
}

// validatePassword is the controller's policy: required, at least 8
// characters, at most 72 bytes (bcrypt refuses longer input).
func validatePassword(password string) error {
	v := validation.New()
	v.Required("password", password).
		MinLength("password", password, 8).
		Rule("password", "The password may not be longer than 72 bytes.", len(password) <= 72)
	return firstError(v, "password")
}

func validateEmail(email string) error {
	v := validation.New()
	v.Required("email", email).Email("email", email)
	return firstError(v, "email")
}

// Register creates an account the way WorkflowController does: validate
// (name, email, password policy), refuse an address already taken, hash the
// password, CreateUser, and (with a JWT manager) issue a token. The result is
// LoginOK with the new user; nothing is verified yet and nobody is logged in
// to a session.
//
// CreateUser must be set (the controller fabricates an unsaved user without
// it; Accounts refuses with ErrCallbackNotConfigured). The "email taken"
// check is advisory: CreateUser must enforce uniqueness itself, since two
// concurrent registrations can both pass the check. Registration is not
// throttled here (the controller does not throttle it either).
func (a *Accounts) Register(ctx context.Context, email, password, name string) (LoginResult, error) {
	if strings.TrimSpace(name) == "" {
		return LoginResult{}, &InvalidInputError{Field: "name", Message: "The name field is required."}
	}
	if err := validateEmail(email); err != nil {
		return LoginResult{}, err
	}
	if err := validatePassword(password); err != nil {
		return LoginResult{}, err
	}
	if a.callbacks.CreateUser == nil {
		return LoginResult{}, fmt.Errorf("%w: CreateUser", ErrCallbackNotConfigured)
	}
	if a.callbacks.FindByEmail != nil {
		if existing, _ := a.callbacks.FindByEmail(ctx, email); !isNilUser(existing) {
			return LoginResult{}, ErrEmailTaken
		}
	}
	ph, err := hash.Make(password)
	if err != nil {
		return LoginResult{}, fmt.Errorf("auth: hash password: %w", err)
	}
	user, err := a.callbacks.CreateUser(ctx, email, ph, name)
	if err != nil {
		return LoginResult{}, fmt.Errorf("auth: create user: %w", err)
	}
	if isNilUser(user) {
		return LoginResult{}, errors.New("auth: CreateUser returned no user")
	}
	return a.success(user)
}

// lookupByEmail finds a user by email: FindByEmail, else FindByLogin.
func (a *Accounts) lookupByEmail(ctx context.Context, email string) (AuthenticatableUser, error) {
	switch {
	case a.callbacks.FindByEmail != nil:
		return a.callbacks.FindByEmail(ctx, email)
	case a.callbacks.FindByLogin != nil:
		return a.callbacks.FindByLogin(ctx, email)
	}
	return nil, ErrLookupNotConfigured
}

// BeginPasswordReset emails a reset link to an address that has an account.
// Order, as in WorkflowController: validate the address, count the attempt on
// the "reset" throttle keyed by email (ResetEmails per ResetWindow, before the
// lookup, never reset by a success), look the user up, create the token
// (stored as a SHA-256 hash, 60 minutes) and send the mail.
//
// An address with no account returns nil, having done the same throttle
// work, so the result does not say who has an account. The one remaining
// difference is the controller's: a known address spends time creating the
// token and sending, an unknown one does not. A throttled request returns a
// *ThrottledError (limiter failure: ErrThrottleStore) whether or not the
// account exists. Failing to create the token is an error (known accounts
// only), as in the controller; failing to send is logged and not reported.
//
// ip is unused by the default limits (the key is the email).
func (a *Accounts) BeginPasswordReset(ctx context.Context, email, ip string) error {
	if err := validateEmail(email); err != nil {
		return err
	}
	if a.callbacks.FindByEmail == nil && a.callbacks.FindByLogin == nil {
		return ErrLookupNotConfigured
	}
	if ok, retry, terr := a.throttle.Check("reset", email, ip); !ok {
		_, err := throttleResult(retry, terr)
		return err
	}
	user, err := a.lookupByEmail(ctx, email)
	if err != nil || isNilUser(user) {
		return nil
	}
	token, err := a.passwordResets.CreateToken(email)
	if err != nil {
		return fmt.Errorf("auth: create reset token: %w", err)
	}
	resetURL := fmt.Sprintf("%s/reset-password?token=%s&email=%s", a.appURL, url.QueryEscape(token), url.QueryEscape(email))
	if err := a.send(ctx, email, NewResetPasswordNotification(resetURL, a.appName)); err != nil {
		slog.Warn("auth: sending the password reset mail failed", "error", err)
	}
	return nil
}

// consume deletes the token for email and reports a store failure (unlike
// DeleteToken, which ignores it and would leave a live token behind).
func (b *PasswordResetBroker) consume(email string) error {
	return b.store.Delete(normalizeEmail(email))
}

// FinishPasswordReset replaces the password of the account the token was
// issued for. The caller is anonymous, so nobody is logged in afterwards and
// every older JWT, personal access token and session of the user is ended.
//
// Order: validate the password policy and the callbacks (a refusal does not
// touch the token), then, under a per-email lock, check the token, find the
// user, hash, consume the token, update the password, revoke. A wrong,
// unknown, used or expired token (and a user who is gone) all return exactly
// ErrPasswordResetTokenInvalid. The token is deleted before the password is
// updated, so if the update fails the user asks for a new link, and a delete
// failure aborts before anything changes.
//
// The lock is in process memory: with several instances the store must make
// Delete the single point of truth (or use a store whose Delete is atomic).
// ErrRevocationFailed means the password changed but ending older credentials
// failed.
func (a *Accounts) FinishPasswordReset(ctx context.Context, email, token, newPassword string) error {
	if err := validateEmail(email); err != nil {
		return err
	}
	if err := validatePassword(newPassword); err != nil {
		return err
	}
	if a.callbacks.FindByEmail == nil && a.callbacks.FindByLogin == nil {
		return ErrLookupNotConfigured
	}
	if a.callbacks.UpdatePassword == nil {
		return fmt.Errorf("%w: UpdatePassword", ErrCallbackNotConfigured)
	}
	unlock := a.locks.lock("reset|" + normalizeEmail(email))
	defer unlock()

	if token == "" || !a.passwordResets.ValidateToken(email, token) {
		return ErrPasswordResetTokenInvalid
	}
	user, err := a.lookupByEmail(ctx, email)
	if err != nil || isNilUser(user) {
		return ErrPasswordResetTokenInvalid
	}
	ph, err := hash.Make(newPassword)
	if err != nil {
		return fmt.Errorf("auth: hash password: %w", err)
	}
	if err := a.passwordResets.consume(email); err != nil {
		return fmt.Errorf("auth: consume reset token: %w", err)
	}
	id := user.GetAuthIdentifier()
	if err := a.callbacks.UpdatePassword(ctx, id, ph); err != nil {
		return fmt.Errorf("auth: update password: %w", err)
	}
	return a.revokeCredentials(ctx, id)
}

// ChangePassword replaces the password of a logged-in user who proves the
// current one. Order: password policy, user lookup, callbacks, the attempt
// is counted on the "login" throttle under a per-user key (before the
// password is looked at; a success clears it), the current password is
// checked in constant time, the new one is hashed and stored, and every older
// JWT, personal access token and session of the user is ended, the caller's
// own included (claims, when given, also revokes that exact token: the cut is
// whole seconds, so a token minted in the same second would survive it).
//
// The caller stays logged in through the returned token: a fresh JWT issued
// after the cut (empty with no JWT manager; then the transport must start a
// new session, as DestroyUserSessions also ended the caller's). A caller who
// used a personal access token passes nil claims; the transport must NOT hand
// them the returned JWT (an ability-limited token must not become a full
// login) and must tell them that the access token they used no longer works,
// so they log in again.
//
// Errors: *InvalidInputError, ErrUserNotFound, ErrInvalidCredentials (wrong
// current password), *ThrottledError / ErrThrottleStore, and
// ErrRevocationFailed (the password changed but older credentials may still
// work: no token is returned then, because the caller cannot be sure of
// their standing).
func (a *Accounts) ChangePassword(ctx context.Context, userID, current, next string, claims *JWTClaims) (string, error) {
	if err := validatePassword(next); err != nil {
		return "", err
	}
	if a.callbacks.FindByID == nil {
		return "", ErrLookupNotConfigured
	}
	user, err := a.callbacks.FindByID(ctx, userID)
	if err != nil || isNilUser(user) {
		return "", ErrUserNotFound
	}
	if a.callbacks.UpdatePassword == nil {
		return "", fmt.Errorf("%w: UpdatePassword", ErrCallbackNotConfigured)
	}
	ok, retry, terr := a.throttle.Check("login", changePasswordKey+userID, "")
	if !ok {
		_, err := throttleResult(retry, terr)
		return "", err
	}
	if !checkPasswordConstantTime(user, current) {
		return "", ErrInvalidCredentials
	}
	a.throttle.Reset("login", changePasswordKey+userID, "")
	ph, err := hash.Make(next)
	if err != nil {
		return "", fmt.Errorf("auth: hash password: %w", err)
	}
	if err := a.callbacks.UpdatePassword(ctx, userID, ph); err != nil {
		return "", fmt.Errorf("auth: update password: %w", err)
	}
	rerr := a.revokeCredentials(ctx, userID)
	if a.revoker != nil && claims != nil && claims.Jti != "" {
		if err := a.revoker.RevokeClaims(ctx, claims); err != nil {
			rerr = errors.Join(rerr, fmt.Errorf("%w: %w", ErrRevocationFailed, err))
		}
	}
	if rerr != nil {
		return "", rerr
	}
	if a.jwt == nil {
		return "", nil
	}
	tok, err := a.jwt.GenerateToken(userID)
	if err != nil {
		return "", fmt.Errorf("auth: issue token: %w", err)
	}
	return tok, nil
}

// verifyBaseURL is where verification links point (the controller's route).
// An AppURL that already has a query keeps it; the path is appended to the
// URL's path, not to its query.
func (a *Accounts) verifyBaseURL() string {
	u, err := url.Parse(a.appURL)
	if err != nil {
		return a.appURL + "/auth/verify-email"
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/auth/verify-email"
	u.RawPath = ""
	u.Fragment = ""
	return u.String()
}

// SendVerification emails a signed verification link (24 hours) to the
// user's current address. The link keeps the query names id, hash, expires
// and signature, purpose "verify-email", so links from before the upgrade
// and from WorkflowController are interchangeable. It does not refuse an
// already verified user (as the controller). ErrVerificationNotConfigured
// without a Signer or secret; the transport must authenticate the caller.
func (a *Accounts) SendVerification(ctx context.Context, userID string) error {
	if a.verifier == nil {
		return ErrVerificationNotConfigured
	}
	if a.callbacks.FindByID == nil {
		return ErrLookupNotConfigured
	}
	user, err := a.callbacks.FindByID(ctx, userID)
	if err != nil || isNilUser(user) {
		return ErrUserNotFound
	}
	link := a.verifier.GenerateSignedURL(a.verifyBaseURL(), user.GetAuthIdentifier(), user.GetEmail(), verificationTTL)
	if err := a.send(ctx, user.GetEmail(), NewVerifyEmailNotification(link, a.appName)); err != nil {
		return fmt.Errorf("auth: send verification mail: %w", err)
	}
	return nil
}

// verifyParams are the only query names a verification link may carry.
var verifyParams = [...]string{"id", "hash", "expires", "signature"}

// Unknown extra parameters (utm_*, click tracking) are ignored: the signature
// covers only id, hash and expires.
//
// Verify checks an emailed verification link (a full URL or just its query)
// and marks the user's email verified. Every failure to prove the link is
// exactly ErrEmailVerificationInvalid: malformed, a repeated or missing
// one of the four parameters, unknown user, a hash that is not the user's current address,
// a bad or expired signature (current or legacy format). A link therefore
// stops working when the user's email changes. A link may be clicked again;
// an already verified user is left alone.
//
// MarkEmailVerified must be set (ErrCallbackNotConfigured; the controller
// ignores that case and its error); its error is returned.
func (a *Accounts) Verify(ctx context.Context, rawURL string) error {
	if a.verifier == nil {
		return ErrVerificationNotConfigured
	}
	if a.callbacks.FindByID == nil {
		return ErrLookupNotConfigured
	}
	raw := rawURL
	if i := strings.IndexByte(raw, '#'); i >= 0 {
		raw = raw[:i]
	}
	if i := strings.IndexByte(raw, '?'); i >= 0 {
		raw = raw[i+1:]
	}
	q, err := url.ParseQuery(raw)
	if err != nil {
		return ErrEmailVerificationInvalid
	}
	for _, k := range verifyParams {
		if len(q[k]) != 1 || q[k][0] == "" {
			return ErrEmailVerificationInvalid
		}
	}
	id, linkHash, sig := q.Get("id"), q.Get("hash"), q.Get("signature")
	expires, err := strconv.ParseInt(q.Get("expires"), 10, 64)
	if err != nil {
		return ErrEmailVerificationInvalid
	}
	user, err := a.callbacks.FindByID(ctx, id)
	if err != nil || isNilUser(user) {
		return ErrEmailVerificationInvalid
	}
	email := user.GetEmail()
	if subtle.ConstantTimeCompare([]byte(linkHash), []byte(emailHashHex(email))) != 1 ||
		!a.verifier.VerifySignature(id, email, expires, sig) {
		return ErrEmailVerificationInvalid
	}
	if user.IsEmailVerified() {
		return nil
	}
	if a.callbacks.MarkEmailVerified == nil {
		return fmt.Errorf("%w: MarkEmailVerified", ErrCallbackNotConfigured)
	}
	if err := a.callbacks.MarkEmailVerified(ctx, id); err != nil {
		return fmt.Errorf("auth: mark email verified: %w", err)
	}
	return nil
}
