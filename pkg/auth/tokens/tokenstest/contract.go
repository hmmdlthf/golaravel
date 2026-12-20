// Package tokenstest holds the behavioural contract every
// tokens.RevocationStore must satisfy. It is shared by the unit tests and the
// integration module so the memory store and each SQL backend are held to the
// same rules.
package tokenstest

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/golaravel/golaravel/pkg/auth"
	"github.com/golaravel/golaravel/pkg/auth/tokens"
)

// Factory returns a fresh, empty store and a prune function that removes
// expired jti rows (and never valid-after rows).
type Factory func(t *testing.T) (tokens.RevocationStore, func(ctx context.Context) error)

// Run executes the contract against stores built by newStore.
func Run(t *testing.T, newStore Factory) {
	ctx := context.Background()
	hour := time.Hour

	t.Run("TestJTIRevoked", func(t *testing.T) {
		s, _ := newStore(t)
		now := time.Now()
		if r, err := s.IsRevoked(ctx, "j1", "u1", now); err != nil || r {
			t.Fatalf("fresh: %v %v", r, err)
		}
		if err := s.RevokeToken(ctx, "j1", now.Add(hour)); err != nil {
			t.Fatal(err)
		}
		// Revoking again is a no-op, not an error.
		if err := s.RevokeToken(ctx, "j1", now.Add(hour)); err != nil {
			t.Fatalf("second revoke: %v", err)
		}
		if r, err := s.IsRevoked(ctx, "j1", "u1", now); err != nil || !r {
			t.Fatalf("listed jti: %v %v", r, err)
		}
		if r, _ := s.IsRevoked(ctx, "j2", "u1", now); r {
			t.Fatal("other jti revoked")
		}
		// An already expired token is a no-op too.
		if err := s.RevokeToken(ctx, "old", now.Add(-hour)); err != nil {
			t.Fatalf("expired revoke: %v", err)
		}
	})

	t.Run("TestIssuedBeforeValidAfterRevoked", func(t *testing.T) {
		s, _ := newStore(t)
		cut := time.Now().Truncate(time.Second)
		if err := s.RevokeUserBefore(ctx, "u1", cut); err != nil {
			t.Fatal(err)
		}
		if r, err := s.IsRevoked(ctx, "j1", "u1", cut.Add(-time.Second)); err != nil || !r {
			t.Fatalf("older token: %v %v", r, err)
		}
		if r, _ := s.IsRevoked(ctx, "j1", "u1", cut.Add(time.Second)); r {
			t.Fatal("newer token revoked")
		}
	})

	t.Run("TestIssuedSameSecondNotRevoked", func(t *testing.T) {
		s, _ := newStore(t)
		cut := time.Now().Truncate(time.Second)
		if err := s.RevokeUserBefore(ctx, "u1", cut); err != nil {
			t.Fatal(err)
		}
		if r, err := s.IsRevoked(ctx, "j1", "u1", cut.Add(500*time.Millisecond)); err != nil || r {
			t.Fatalf("same second must not be revoked: %v %v", r, err)
		}
		if r, _ := s.IsRevoked(ctx, "j1", "u1", cut); r {
			t.Fatal("equal time must not be revoked")
		}
	})

	t.Run("TestOtherUserUnaffected", func(t *testing.T) {
		s, _ := newStore(t)
		cut := time.Now().Truncate(time.Second)
		if err := s.RevokeUserBefore(ctx, "u1", cut); err != nil {
			t.Fatal(err)
		}
		if r, err := s.IsRevoked(ctx, "j1", "u2", cut.Add(-hour)); err != nil || r {
			t.Fatalf("other user: %v %v", r, err)
		}
	})

	t.Run("TestStoreErrorFailsClosedAndReports", func(t *testing.T) {
		boom := errors.New("db down")
		var got []error
		rev := tokens.NewRevocations(failingStore{boom}, func(err error) { got = append(got, err) })
		revoked, err := rev.Check(&auth.JWTClaims{Sub: "u1", Jti: "j1", Iat: time.Now().Unix()})
		if !revoked || !errors.Is(err, boom) {
			t.Fatalf("revoked=%v err=%v", revoked, err)
		}
		if len(got) != 1 || !errors.Is(got[0], boom) {
			t.Fatalf("onError got %v", got)
		}
		// Through the JWT manager the token is rejected as revoked.
		m := auth.NewJWTManager("secret-secret-secret", hour).RevokedUsingErr(rev.Check)
		tok, _ := m.GenerateToken("u1")
		if _, err := m.VerifyToken(tok); !errors.Is(err, auth.ErrTokenRevoked) {
			t.Fatalf("verify: %v", err)
		}
		// A nil hook falls back to log.Printf and must not panic.
		tokens.NewRevocations(failingStore{boom}, nil).Check(&auth.JWTClaims{Sub: "u1"})
	})

	t.Run("TestRevocationsEndToEnd", func(t *testing.T) {
		s, _ := newStore(t)
		rev := tokens.NewRevocations(s, nil)
		m := auth.NewJWTManager("secret-secret-secret", hour).RevokedUsingErr(rev.Check)
		tok, _ := m.GenerateToken("u1")
		claims, err := m.VerifyToken(tok)
		if err != nil {
			t.Fatal(err)
		}
		if claims.Jti == "" {
			t.Fatal("manager issued a token without jti")
		}
		if err := rev.RevokeClaims(ctx, claims); err != nil {
			t.Fatal(err)
		}
		if err := rev.RevokeClaims(ctx, claims); err != nil {
			t.Fatalf("double revoke: %v", err)
		}
		if _, err := m.VerifyToken(tok); !errors.Is(err, auth.ErrTokenRevoked) {
			t.Fatalf("after RevokeClaims: %v", err)
		}
		// RevokeUser cuts older tokens only.
		if err := rev.RevokeUser(ctx, "u2"); err != nil {
			t.Fatal(err)
		}
		if r, _ := rev.Check(&auth.JWTClaims{Sub: "u2", Jti: "x", Iat: time.Now().Add(-hour).Unix()}); !r {
			t.Fatal("old token of revoked user accepted")
		}
		if r, _ := rev.Check(&auth.JWTClaims{Sub: "u2", Jti: "x", Iat: time.Now().Add(hour).Unix()}); r {
			t.Fatal("new token of revoked user rejected")
		}
	})

	t.Run("TestCutNeverMovesBackward", func(t *testing.T) {
		s, _ := newStore(t)
		cut := time.Now().Truncate(time.Second)
		if err := s.RevokeUserBefore(ctx, "u1", cut); err != nil {
			t.Fatal(err)
		}
		if err := s.RevokeUserBefore(ctx, "u1", cut.Add(-hour)); err != nil {
			t.Fatal(err)
		}
		if r, err := s.IsRevoked(ctx, "j1", "u1", cut.Add(-time.Minute)); err != nil || !r {
			t.Fatalf("earlier cut un-revoked a token: %v %v", r, err)
		}
	})

	t.Run("TestEmptyUserID", func(t *testing.T) {
		s, _ := newStore(t)
		if err := s.RevokeUserBefore(ctx, "", time.Now()); err == nil {
			t.Fatal("empty user id accepted")
		}
		if r, err := s.IsRevoked(ctx, "j1", "", time.Now().Add(-hour)); err != nil || r {
			t.Fatalf("empty user id consulted a cut: %v %v", r, err)
		}
	})

	t.Run("TestRevokeTokenKeepsLargerExpiry", func(t *testing.T) {
		s, prune := newStore(t)
		now := time.Now()
		if err := s.RevokeToken(ctx, "j1", now.Add(hour)); err != nil {
			t.Fatal(err)
		}
		if err := s.RevokeToken(ctx, "j1", now.Add(500*time.Millisecond)); err != nil {
			t.Fatal(err)
		}
		time.Sleep(1600 * time.Millisecond)
		if err := prune(ctx); err != nil {
			t.Fatal(err)
		}
		if r, _ := s.IsRevoked(ctx, "j1", "u9", now); !r {
			t.Fatal("expiry was shortened")
		}
	})

	t.Run("TestPruneKeepsLiveRows", func(t *testing.T) {
		s, prune := newStore(t)
		now := time.Now()
		// Short-lived row that expires during the test.
		if err := s.RevokeToken(ctx, "short", now.Add(1100*time.Millisecond)); err != nil {
			t.Fatal(err)
		}
		if err := s.RevokeToken(ctx, "live", now.Add(hour)); err != nil {
			t.Fatal(err)
		}
		cut := now.Truncate(time.Second)
		if err := s.RevokeUserBefore(ctx, "u1", cut); err != nil {
			t.Fatal(err)
		}
		time.Sleep(2200 * time.Millisecond)
		if err := prune(ctx); err != nil {
			t.Fatal(err)
		}
		if r, _ := s.IsRevoked(ctx, "live", "u9", now); !r {
			t.Fatal("live jti row pruned")
		}
		if r, _ := s.IsRevoked(ctx, "x", "u1", cut.Add(-time.Second)); !r {
			t.Fatal("valid-after row pruned")
		}
		if r, _ := s.IsRevoked(ctx, "short", "u9", now); r {
			t.Fatal("expired row survived prune")
		}
	})
}

type failingStore struct{ err error }

func (f failingStore) RevokeToken(context.Context, string, time.Time) error      { return f.err }
func (f failingStore) RevokeUserBefore(context.Context, string, time.Time) error { return f.err }
func (f failingStore) IsRevoked(context.Context, string, string, time.Time) (bool, error) {
	return false, f.err
}
