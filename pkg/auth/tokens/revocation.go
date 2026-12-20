// Package tokens holds the shared token machinery: JWT revocation and,
// in later files, personal access tokens.
package tokens

import (
	"context"
	"errors"
	"log"
	"sync"
	"time"

	"github.com/golaravel/golaravel/pkg/auth"
)

// RevocationStore records revoked JWTs. A token is revoked when its jti is
// listed (kept only until the token's own expiry) or when it was issued
// strictly before the user's "valid after" time.
type RevocationStore interface {
	// RevokeToken lists a jti until expires. Listing one already listed keeps
	// the later expiry; one whose expiry has passed is a no-op.
	RevokeToken(ctx context.Context, jti string, expires time.Time) error
	// RevokeUserBefore sets the user's valid-after time (whole seconds).
	RevokeUserBefore(ctx context.Context, userID string, t time.Time) error
	// IsRevoked reports whether the token is revoked.
	IsRevoked(ctx context.Context, jti, userID string, issuedAt time.Time) (bool, error)
}

var errEmptyUser = errors.New("tokens: empty user id")

type memoryRevocationStore struct {
	mu    sync.Mutex
	jtis  map[string]int64
	after map[string]int64
}

// NewMemoryRevocationStore returns an in-process store (single instance,
// lost on restart). It also has PruneExpired(ctx) error.
func NewMemoryRevocationStore() RevocationStore {
	return &memoryRevocationStore{jtis: map[string]int64{}, after: map[string]int64{}}
}

func (s *memoryRevocationStore) RevokeToken(_ context.Context, jti string, expires time.Time) error {
	if !expires.After(time.Now()) {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if cur, ok := s.jtis[jti]; !ok || expires.Unix() > cur {
		s.jtis[jti] = expires.Unix()
	}
	return nil
}

func (s *memoryRevocationStore) RevokeUserBefore(_ context.Context, userID string, t time.Time) error {
	if userID == "" {
		return errEmptyUser
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if cur, ok := s.after[userID]; !ok || t.Unix() > cur {
		s.after[userID] = t.Unix()
	}
	return nil
}

func (s *memoryRevocationStore) IsRevoked(_ context.Context, jti, userID string, issuedAt time.Time) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.jtis[jti]; ok && jti != "" {
		return true, nil
	}
	if v, ok := s.after[userID]; ok && userID != "" && issuedAt.Unix() < v {
		return true, nil
	}
	return false, nil
}

// PruneExpired drops jti rows whose expiry has passed; valid-after rows stay.
func (s *memoryRevocationStore) PruneExpired(context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().Unix()
	for k, exp := range s.jtis {
		if exp < now {
			delete(s.jtis, k)
		}
	}
	return nil
}

// Revocations adapts a RevocationStore to auth.Revoker.
type Revocations struct {
	store   RevocationStore
	onError func(error)
}

var _ auth.Revoker = (*Revocations)(nil)

// NewRevocations wraps a store. onError receives store failures seen by
// Check (nil logs with log.Printf).
func NewRevocations(s RevocationStore, onError func(error)) *Revocations {
	if onError == nil {
		onError = func(err error) { log.Printf("auth: token revocation check failed: %v", err) }
	}
	return &Revocations{store: s, onError: onError}
}

// Check reports whether the token is revoked. A store error rejects the
// token (fail closed): it returns true with the error, after reporting it.
func (r *Revocations) Check(c *auth.JWTClaims) (bool, error) {
	revoked, err := r.store.IsRevoked(context.Background(), c.Jti, c.Sub, time.Unix(c.Iat, 0))
	if err != nil {
		r.onError(err)
		return true, err
	}
	return revoked, nil
}

// RevokeClaims revokes one token until its own expiry.
func (r *Revocations) RevokeClaims(ctx context.Context, c *auth.JWTClaims) error {
	if c == nil || c.Jti == "" {
		return errors.New("tokens: token has no jti to revoke")
	}
	err := r.store.RevokeToken(ctx, c.Jti, time.Unix(c.Exp, 0))
	if err != nil {
		r.onError(err)
	}
	return err
}

// RevokeUser rejects every token issued to the user before now (whole
// seconds; a token issued in the same second survives).
func (r *Revocations) RevokeUser(ctx context.Context, userID string) error {
	return r.store.RevokeUserBefore(ctx, userID, time.Now().Truncate(time.Second))
}
