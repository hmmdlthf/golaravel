// Package confirm asks a signed-in user for their password again before a
// sensitive action (changing an email, deleting an account, creating a
// token).
//
// Sessions: Confirm checks the password and stamps the time in the session;
// Require lets requests through while the stamp is younger than Window.
//
// JWT and access-token clients have no session. RegisterRoute exposes
// POST /auth/confirm-password, which returns a short-lived proof bound to the
// caller's token (see Config.Binding); the client sends it back in the
// X-Password-Confirmation header and Require accepts it for that token only.
//
// confirm does not import tokens. Apps that use access tokens set
// Config.Binding to return the token record id.
package confirm

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/golaravel/golaravel/pkg/auth"
	"github.com/golaravel/golaravel/pkg/auth/signed"
	"github.com/golaravel/golaravel/pkg/context"
	"github.com/golaravel/golaravel/pkg/ratelimit"
	"github.com/golaravel/golaravel/pkg/router"
	"github.com/golaravel/golaravel/pkg/session"
)

const (
	// ProofHeader carries the proof from the confirm route.
	ProofHeader = "X-Password-Confirmation"

	purpose        = "password-confirm"
	sessionStamp   = "auth.password_confirmed_at"
	sessionStampID = "auth.password_confirmed_for"
	defaultWindow  = 15 * time.Minute
)

var (
	// ErrBadPassword means the password did not match.
	ErrBadPassword = errors.New("confirm: wrong password")
	// ErrThrottled means too many attempts; try again later.
	ErrThrottled = errors.New("confirm: too many attempts")
	// ErrUnavailable means the throttle store failed; the attempt is denied
	// (fail closed) and the password is not checked.
	ErrUnavailable = errors.New("confirm: throttle unavailable")
	// ErrNoSession means Confirm was called without session middleware.
	ErrNoSession = errors.New("confirm: no session")
)

// Checker verifies a password for a user.
type Checker func(user auth.Authenticatable, password string) bool

// Config configures Require and RegisterRoute.
type Config struct {
	// Window is how long a confirmation lasts. Default 15 minutes.
	Window time.Duration
	// Signer makes and checks proofs. Without one only the session path works.
	Signer *signed.Signer
	// RedirectTo, when set, is where HTML clients are sent (303) instead of
	// getting 423 JSON.
	RedirectTo string
	// Binding returns the id a proof is bound to. Default: the JWT jti. An
	// empty result means "no token": only the session path is used.
	Binding func(c *context.Context) string
	// Guard authenticates the confirm route. Required by RegisterRoute.
	Guard context.HandlerFunc
	// Now is the clock used by Require and the route. Default time.Now.
	// Confirm stamps sessions with time.Now.
	Now func() time.Time
}

func (cfg Config) window() time.Duration {
	if cfg.Window <= 0 {
		return defaultWindow
	}
	return cfg.Window
}

func (cfg Config) now() time.Time {
	if cfg.Now != nil {
		return cfg.Now()
	}
	return time.Now()
}

func (cfg Config) binding(c *context.Context) string {
	if cfg.Binding != nil {
		return cfg.Binding(c)
	}
	if cl := auth.Claims(c); cl != nil {
		return cl.Jti
	}
	return ""
}

func userKey(id string) string {
	h := sha256.Sum256([]byte(id))
	return "auth:confirm:" + hex.EncodeToString(h[:16])
}

// verify checks the password with throttling per user id.
func verify(user auth.Authenticatable, password string, check Checker) (retry time.Duration, err error) {
	if user == nil || check == nil {
		return 0, ErrBadPassword
	}
	key := userKey(user.GetAuthIdentifier())
	// Record the attempt first (atomic) and decide from its result, so
	// parallel guesses cannot all pass a separate check.
	res, e := ratelimit.Hit(key, auth.LoginAttempts, auth.LoginWindow)
	if e != nil {
		return 0, ErrUnavailable
	}
	if !res.Allowed {
		return res.RetryAfter, ErrThrottled
	}
	if !check(user, password) {
		return 0, ErrBadPassword
	}
	_ = ratelimit.Reset(key)
	return 0, nil
}

// Confirm verifies password for user and stamps the session. Every attempt
// counts toward the per-user limit (auth.LoginAttempts per auth.LoginWindow)
// until a correct password resets the counter; over the limit ErrThrottled is
// returned even for the right password.
func Confirm(c *context.Context, user auth.Authenticatable, password string, check Checker) error {
	sess := session.FromContext(c)
	if sess == nil {
		return ErrNoSession
	}
	if _, err := verify(user, password, check); err != nil {
		return err
	}
	sess.Put(sessionStamp, time.Now().Unix())
	sess.Put(sessionStampID, user.GetAuthIdentifier())
	return nil
}

func formatProof(exp time.Time, sig string) string {
	return strconv.FormatInt(exp.Unix(), 10) + "." + sig
}

// subject length-prefixes the binding so no (binding, user) pair can be read
// as another, whatever characters either contains.
func subject(binding, userID string) string {
	return strconv.Itoa(len(binding)) + ":" + binding + "|" + userID
}

func (cfg Config) validProof(proof, binding, userID string) bool {
	if cfg.Signer == nil || binding == "" || proof == "" {
		return false
	}
	i := strings.IndexByte(proof, '.')
	if i <= 0 {
		return false
	}
	secs, err := strconv.ParseInt(proof[:i], 10, 64)
	if err != nil {
		return false
	}
	exp := time.Unix(secs, 0)
	if !cfg.Signer.VerifyDetached(purpose, subject(binding, userID), exp, nil, proof[i+1:]) {
		return false
	}
	return !cfg.now().After(exp)
}

func (cfg Config) sessionFresh(c *context.Context) bool {
	sess := session.FromContext(c)
	if sess == nil || !sess.Has(sessionStamp) {
		return false
	}
	u := auth.User(c)
	if u == nil || sess.GetString(sessionStampID) != u.GetAuthIdentifier() {
		return false
	}
	at := time.Unix(int64(sess.GetInt(sessionStamp)), 0)
	age := cfg.now().Sub(at)
	return age >= 0 && age < cfg.window()
}

// Require passes when the session was confirmed within Window, or when the
// request carries a valid proof bound to Binding(c). Otherwise it answers
// 423 {"message": "Password confirmation required."}, or redirects (303) to
// RedirectTo when set and the client accepts HTML.
func Require(cfg Config) context.HandlerFunc {
	return func(c *context.Context) error {
		if cfg.sessionFresh(c) {
			return c.Next()
		}
		if u, b := auth.User(c), cfg.binding(c); u != nil && b != "" && cfg.validProof(c.Header(ProofHeader), b, u.GetAuthIdentifier()) {
			return c.Next()
		}
		// Abort: the router keeps running later handlers after this one
		// returns, so a denial must stop the chain or the action still runs.
		c.Abort()
		if cfg.RedirectTo != "" && strings.Contains(c.Header("Accept"), "text/html") {
			return c.Redirect(http.StatusSeeOther, cfg.RedirectTo)
		}
		return c.JSON(423, map[string]any{"message": "Password confirmation required."})
	}
}

// RegisterRoute registers POST <prefix>/confirm-password (default prefix
// /auth). cfg.Guard must authenticate the caller and cfg.Signer must be set;
// both are required and RegisterRoute panics without them. The body is
// {"password": "..."}. Success: {"confirmation": "<proof>", "expires_in": s}.
// The proof is shown once and is valid only for Binding(c) of the caller.
func RegisterRoute(r router.RouteRegistrar, cfg Config, check Checker, prefix ...string) {
	if cfg.Guard == nil {
		panic("confirm: RegisterRoute needs Config.Guard (the route must sit behind the app's auth guard)")
	}
	if cfg.Signer == nil {
		panic("confirm: RegisterRoute needs Config.Signer")
	}
	p := "/auth"
	if len(prefix) > 0 {
		p = strings.TrimRight(prefix[0], "/")
	}
	r.POST(p+"/confirm-password", cfg.Guard, func(c *context.Context) error {
		binding := cfg.binding(c)
		if binding == "" {
			return c.JSON(400, map[string]any{"message": "This credential cannot hold a confirmation; confirm through the session."})
		}
		var req struct {
			Password string `json:"password"`
		}
		if err := c.BindJSON(&req); err != nil || req.Password == "" {
			return c.JSON(422, map[string]any{"message": "The password field is required."})
		}
		user := auth.User(c)
		retry, err := verify(user, req.Password, check)
		switch {
		case errors.Is(err, ErrUnavailable):
			return c.JSON(503, map[string]any{"message": "Password confirmation is temporarily unavailable."})
		case errors.Is(err, ErrThrottled):
			secs := int(math.Ceil(retry.Seconds()))
			if secs < 1 {
				secs = 1
			}
			c.SetHeader("Retry-After", strconv.Itoa(secs))
			return c.JSON(429, map[string]any{
				"error":       "Too Many Attempts",
				"message":     "Too many attempts. Please try again in " + strconv.Itoa(secs) + " seconds.",
				"retry_after": secs,
			})
		case err != nil:
			return c.JSON(422, map[string]any{"message": "The password is incorrect."})
		}
		w := cfg.window()
		exp := cfg.now().Add(w)
		sig := cfg.Signer.SignDetached(purpose, subject(binding, user.GetAuthIdentifier()), exp, nil)
		return c.JSON(200, map[string]any{
			"confirmation": formatProof(exp, sig),
			"expires_in":   int(w.Seconds()),
		})
	})
}
