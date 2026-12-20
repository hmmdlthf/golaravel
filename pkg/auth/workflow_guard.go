package auth

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"sync"
	"time"

	"github.com/golaravel/golaravel/pkg/hash"
)

// Workflow throttling limits. They use the configured ratelimit store, so
// with ratelimit.SetStore(redis store) they hold across instances.
var (
	// LoginAttempts failed logins per email and client IP per LoginWindow.
	LoginAttempts = 5
	LoginWindow   = time.Minute
	// TwoFactorAttempts failed 2FA codes per user per TwoFactorWindow; a
	// 6-digit code must not be guessable within a challenge's lifetime.
	TwoFactorAttempts = 5
	TwoFactorWindow   = 5 * time.Minute
	// ResetEmails reset emails per address per ResetWindow.
	ResetEmails = 3
	ResetWindow = 15 * time.Minute
)

func throttleKey(parts ...string) string {
	h := sha256.Sum256([]byte(strings.ToLower(strings.Join(parts, "|"))))
	return "auth:" + hex.EncodeToString(h[:16])
}

var (
	dummyHashOnce sync.Once
	dummyHash     string
)

// checkPasswordConstantTime always runs one hash comparison, so a missing
// user takes as long as a wrong password (no account enumeration by timing).
func checkPasswordConstantTime(user AuthenticatableUser, password string) bool {
	if user == nil {
		dummyHashOnce.Do(func() { dummyHash, _ = hash.Make("golaravel-timing-equaliser") })
		_ = hash.Check(password, dummyHash)
		return false
	}
	return hash.Check(password, user.GetPasswordHash())
}

// totpReplay remembers the last time step used per user, so a code cannot
// be used twice within its validity window.
type totpReplay struct {
	mu   sync.Mutex
	last map[string]int64
}

func (r *totpReplay) accept(userID string, step int64) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.last == nil {
		r.last = map[string]int64{}
	}
	if prev, ok := r.last[userID]; ok && step <= prev {
		return false
	}
	r.last[userID] = step
	return true
}
