package auth

import (
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/golaravel/golaravel/pkg/ratelimit"
)

// ErrThrottleStore is returned by Throttle.Check when the rate-limit store
// failed. The attempt is denied (fail closed): a broken limiter must not turn
// into unlimited password or code guessing.
var ErrThrottleStore = errors.New("auth: throttle store unavailable")

// Throttle limits credential-guessing paths. Kinds are "login", "2fa" and
// "reset"; their limits are read from LoginAttempts/LoginWindow,
// TwoFactorAttempts/TwoFactorWindow and ResetEmails/ResetWindow at call time,
// so the defaults match WorkflowController's limits and changing a global
// changes the limit.
//
// Contract: Allow decides and counts the attempt in one atomic store Hit, so
// concurrent callers are never admitted beyond the limit. Reset clears that
// count after a success. Nothing else counts or clears.
//
// Differences from today's controller, for whoever ports it:
//   - A success followed by Reset now clears earlier failures (the controller
//     never clears).
//   - A rate-limit store error denies (fail closed, ErrThrottleStore via
//     Check); the controller fails open.
type Throttle struct {
	ipMax    int
	ipWindow time.Duration
}

// ThrottleOption configures a Throttle.
type ThrottleOption func(*Throttle)

// WithIPLimit adds a second limit per client IP, across all identifiers, for
// every kind. It is off by default (the controller has no such limit).
// Reset does not refund the IP counter, and an attempt denied by the IP limit
// has already consumed the identifier counter.
func WithIPLimit(max int, window time.Duration) ThrottleOption {
	return func(t *Throttle) { t.ipMax, t.ipWindow = max, window }
}

// NewThrottle builds a Throttle with today's controller limits.
func NewThrottle(opts ...ThrottleOption) *Throttle {
	t := &Throttle{}
	for _, o := range opts {
		o(t)
	}
	return t
}

// throttleSpec returns the key and limit for a kind, matching the keys the
// controller derives so both share one counter.
func throttleSpec(kind, identifier, ip string) (key string, max int, window time.Duration, ok bool) {
	switch kind {
	case "login":
		return throttleKey("login", identifier, ip), LoginAttempts, LoginWindow, true
	case "2fa":
		return throttleKey("2fa", identifier), TwoFactorAttempts, TwoFactorWindow, true
	case "reset":
		return throttleKey("reset", identifier), ResetEmails, ResetWindow, true
	}
	return "", 0, 0, false
}

func (t *Throttle) ipKey(kind, ip string) string { return throttleKey(kind, "ip", ip) }

// Allow reports whether the attempt may proceed and counts it. When denied,
// retryAfter is whole seconds, at least one. A store error denies.
func (t *Throttle) Allow(kind, identifier, ip string) (ok bool, retryAfter time.Duration) {
	ok, retryAfter, _ = t.Check(kind, identifier, ip)
	return ok, retryAfter
}

// Check is Allow with the reason for a denial: a nil error means the
// limit was reached, ErrThrottleStore means the store failed (fail closed).
func (t *Throttle) Check(kind, identifier, ip string) (bool, time.Duration, error) {
	key, max, window, known := throttleSpec(kind, identifier, ip)
	if !known {
		return false, time.Second, fmt.Errorf("auth: unknown throttle kind %q", kind)
	}
	res, err := ratelimit.Hit(key, max, window)
	if err != nil {
		return false, time.Second, fmt.Errorf("%w: %v", ErrThrottleStore, err)
	}
	if !res.Allowed {
		return false, retryDuration(res.RetryAfter), nil
	}
	if t.ipMax > 0 && ip != "" {
		res, err = ratelimit.Hit(t.ipKey(kind, ip), t.ipMax, t.ipWindow)
		if err != nil {
			return false, time.Second, fmt.Errorf("%w: %v", ErrThrottleStore, err)
		}
		if !res.Allowed {
			return false, retryDuration(res.RetryAfter), nil
		}
	}
	return true, 0, nil
}

// Reset clears the identifier's counter after a success. It is a no-op for
// the "reset" kind: every reset-email request counts and must keep counting,
// so calling Reset there would not lift the cap. The per-IP counter is left
// alone. A store failure while clearing is ignored (nothing is returned): the
// counter stays stale, which is stricter, never looser.
func (t *Throttle) Reset(kind, identifier, ip string) {
	if kind == "reset" {
		return
	}
	if key, _, _, ok := throttleSpec(kind, identifier, ip); ok {
		_ = ratelimit.Reset(key)
	}
}

// retrySeconds rounds a wait up to whole seconds, minimum 1.
func retrySeconds(d time.Duration) int {
	secs := int(math.Ceil(d.Seconds()))
	if secs < 1 {
		secs = 1
	}
	return secs
}

func retryDuration(d time.Duration) time.Duration {
	return time.Duration(retrySeconds(d)) * time.Second
}
