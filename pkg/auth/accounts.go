package auth

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"sync"
	"time"

	"github.com/golaravel/golaravel/pkg/auth/signed"
	"github.com/golaravel/golaravel/pkg/notification"
	"github.com/golaravel/golaravel/pkg/session"
)

// Errors returned by Accounts. Compare with errors.Is.
var (
	// ErrInvalidCredentials: unknown user or wrong password. The two are
	// deliberately the same error (and take the same time).
	ErrInvalidCredentials = errors.New("auth: invalid credentials")
	// ErrEmailUnverified: the password was right but the email is not verified.
	ErrEmailUnverified = errors.New("auth: email address is not verified")
	// ErrThrottled: too many attempts. The concrete error is a *ThrottledError
	// carrying RetryAfter; a limiter failure is reported as ErrThrottleStore.
	ErrThrottled = errors.New("auth: too many attempts")
	// ErrInvalidChallenge: the two-factor challenge token is missing, expired,
	// forged, not a challenge, or its user is gone.
	ErrInvalidChallenge = errors.New("auth: two-factor challenge is invalid or expired")
	// ErrInvalidCode (declared in totp.go) is also what CompleteTwoFactor and
	// ConfirmTwoFactor return for a wrong, already used or replayed code.
	// ErrNoPendingTwoFactor: ConfirmTwoFactor without a live BeginTwoFactor.
	ErrNoPendingTwoFactor = errors.New("auth: no two-factor setup in progress")
	// ErrTwoFactorAlreadyEnabled: BeginTwoFactor on a user who has 2FA on.
	ErrTwoFactorAlreadyEnabled = errors.New("auth: two-factor authentication is already enabled")
	// ErrUserNotFound: the user id does not resolve.
	ErrUserNotFound = errors.New("auth: user not found")
	// ErrLookupNotConfigured: the callback that finds users is not set.
	ErrLookupNotConfigured = errors.New("auth: user lookup not configured")
	// ErrCallbackNotConfigured: a callback needed to do the change safely is
	// not set. Accounts refuses rather than pretend the change happened.
	ErrCallbackNotConfigured = errors.New("auth: required callback not configured")
	// ErrChallengeNotConfigured: no secret to sign two-factor challenges with.
	ErrChallengeNotConfigured = errors.New("auth: two-factor challenges need a JWT secret or ChallengeSecret")
	// ErrRevocationFailed: the change was applied but ending the user's older
	// tokens or sessions failed, at least in part.
	ErrRevocationFailed = errors.New("auth: could not revoke the user's older credentials")
)

// ThrottledError is returned with LoginThrottled. It satisfies
// errors.Is(err, ErrThrottled).
type ThrottledError struct{ RetryAfter time.Duration }

func (e *ThrottledError) Error() string {
	return fmt.Sprintf("auth: too many attempts, retry in %s", e.RetryAfter)
}

func (e *ThrottledError) Is(target error) bool { return target == ErrThrottled }

// AccountsConfig wires the Accounts service. Everything but Callbacks is
// optional.
type AccountsConfig struct {
	Callbacks WorkflowCallbacks
	// JWT issues the access token on success. Nil: LoginResult.Token stays
	// empty and the caller starts a session from LoginResult.User.
	JWT  *JWTManager
	TOTP *TOTPManager
	// Throttle defaults to NewThrottle() (today's controller limits).
	Throttle *Throttle
	// Revoker, PersonalTokens and Sessions are told to end the user's older
	// credentials when a credential changes (enabling or disabling 2FA).
	Revoker        Revoker
	PersonalTokens interface {
		RevokeAllForUser(ctx context.Context, userID string) error
	}
	Sessions *session.Manager
	// ResetTokens stores password reset token hashes. Default: in memory,
	// per process (see CacheResetTokenStore and SQLResetTokenStore).
	ResetTokens ResetTokenStore
	// Signer signs email verification links (purpose "verify-email").
	// Default: a signer keyed with the resolved secret (ChallengeSecret or the
	// JWT secret).
	Signer  *signed.Signer
	AppName string
	AppURL  string

	// ChallengeSecret signs two-factor challenge tokens (derived exactly as
	// WorkflowController does from WorkflowConfig.SecretKey). Empty: the JWT
	// manager's HMAC secret is used. Needed with key-based (RS256, ...)
	// JWT managers, which have no HMAC secret.
	ChallengeSecret string
	// RequireVerifiedEmail makes Login answer LoginUnverified, after the
	// password checked out, for users whose email is not verified. Off by
	// default: WorkflowController does not gate login on verification.
	RequireVerifiedEmail bool
}

// Accounts owns the decisions of login and two-factor authentication
// without any HTTP: callers pass plain values and switch on typed results.
// The replay map, per-user recovery lock and pending 2FA setups are in
// process memory only. WorkflowController is a thin HTTP adapter over it.
type Accounts struct {
	callbacks WorkflowCallbacks
	jwt       *JWTManager
	totp      *TOTPManager
	throttle  *Throttle
	revoker   Revoker
	personal  interface {
		RevokeAllForUser(context.Context, string) error
	}
	sessions      *session.Manager
	challenge     *TwoFactorChallengeBroker
	appName       string
	appURL        string
	requireVerify bool

	// passwordResets keeps the hashed reset tokens (60 minute TTL).
	passwordResets *PasswordResetBroker
	// verifier signs and checks email verification links. Nil when there is
	// neither a Signer nor a secret: verification is then refused.
	verifier *EmailVerificationBroker
	// send delivers a notification to an email address; tests replace it.
	send func(ctx context.Context, to string, n notification.Notification) error

	replay totpReplay
	locks  keyedMutex

	pendingMu sync.Mutex
	pending   map[string]pendingTwoFactor
}

// pendingTwoFactorTTL is how long a BeginTwoFactor setup waits for its code.
const pendingTwoFactorTTL = 15 * time.Minute

type pendingTwoFactor struct {
	secret  string
	plain   []string // shown at Begin; returned again by ConfirmTwoFactorWithRecovery
	hashed  []string
	expires time.Time
}

// NewAccounts builds the service.
func NewAccounts(cfg AccountsConfig) *Accounts {
	if cfg.AppName == "" {
		cfg.AppName = "GoLaravel"
	}
	if cfg.AppURL == "" {
		cfg.AppURL = "http://localhost:8080"
	}
	if cfg.Throttle == nil {
		cfg.Throttle = NewThrottle()
	}
	if cfg.TOTP == nil {
		cfg.TOTP = NewTOTPManager(TOTPOptions{Issuer: cfg.AppName})
	}
	a := &Accounts{
		callbacks:     cfg.Callbacks,
		jwt:           cfg.JWT,
		totp:          cfg.TOTP,
		throttle:      cfg.Throttle,
		revoker:       cfg.Revoker,
		personal:      cfg.PersonalTokens,
		sessions:      cfg.Sessions,
		appName:       cfg.AppName,
		appURL:        cfg.AppURL,
		requireVerify: cfg.RequireVerifiedEmail,
		pending:       map[string]pendingTwoFactor{},

		passwordResets: NewPasswordResetBrokerWithStore(cfg.ResetTokens, passwordResetTTL),
		send: func(ctx context.Context, to string, n notification.Notification) error {
			return notification.SendOne(ctx, notification.OnDemand("mail", to), n)
		},
	}
	secret := cfg.ChallengeSecret
	if secret == "" && cfg.JWT != nil {
		secret = string(cfg.JWT.secret)
	}
	// Verification links use the same secret WorkflowController derives from
	// SecretKey, so links it emailed (including pre-signed legacy ones) still
	// verify. Without a secret there is no legacy path (an empty HMAC key
	// would be forgeable); a configured Signer still serves current links.
	if sg := cfg.Signer; sg != nil || secret != "" {
		if sg == nil {
			sg = signed.New([]byte(secret))
		}
		a.verifier = &EmailVerificationBroker{secret: []byte(secret), signer: sg}
	}
	if secret != "" {
		a.challenge = NewTwoFactorChallengeBroker(secret)
	} else {
		slog.Warn("auth: Accounts has no JWT secret or ChallengeSecret; two-factor logins will fail")
	}
	return a
}

// revokeCredentials ends the user's older JWTs, personal access tokens and
// sessions. Every target is attempted; failures are joined under
// ErrRevocationFailed. A session driver that cannot list a user's sessions
// is skipped (session.ErrUserSessionsUnsupported).
//
// It includes the caller's own credentials: Accounts is handed a user id,
// not the current token or session.
func (a *Accounts) revokeCredentials(ctx context.Context, userID string) error {
	var errs []error
	if a.revoker != nil {
		if err := a.revoker.RevokeUser(ctx, userID); err != nil {
			errs = append(errs, err)
		}
	}
	if a.personal != nil {
		if err := a.personal.RevokeAllForUser(ctx, userID); err != nil {
			errs = append(errs, err)
		}
	}
	if a.sessions != nil {
		if err := a.sessions.DestroyUserSessions(userID); err != nil && !errors.Is(err, session.ErrUserSessionsUnsupported) {
			errs = append(errs, err)
		}
	}
	if len(errs) == 0 {
		return nil
	}
	return fmt.Errorf("%w: %w", ErrRevocationFailed, errors.Join(errs...))
}

// isNilUser reports a nil interface or one holding a nil pointer (a
// callback returning a typed nil must not be treated as a user).
func isNilUser(u AuthenticatableUser) bool {
	if u == nil {
		return true
	}
	v := reflect.ValueOf(u)
	return v.Kind() == reflect.Ptr && v.IsNil()
}

// keyedMutex serialises work per key and forgets idle keys.
type keyedMutex struct {
	mu sync.Mutex
	m  map[string]*keyedLock
}

type keyedLock struct {
	sync.Mutex
	refs int
}

func (k *keyedMutex) lock(key string) func() {
	k.mu.Lock()
	if k.m == nil {
		k.m = map[string]*keyedLock{}
	}
	l := k.m[key]
	if l == nil {
		l = &keyedLock{}
		k.m[key] = l
	}
	l.refs++
	k.mu.Unlock()
	l.Lock()
	return func() {
		l.Unlock()
		k.mu.Lock()
		if l.refs--; l.refs == 0 {
			delete(k.m, key)
		}
		k.mu.Unlock()
	}
}
