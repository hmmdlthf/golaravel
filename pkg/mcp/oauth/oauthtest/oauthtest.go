// Package oauthtest checks an oauth.Store implementation.
package oauthtest

import (
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/golaravel/golaravel/pkg/mcp/oauth"
)

// Run checks st, which must start empty.
func Run(t *testing.T, st oauth.Store) {
	ctx := context.Background()
	now := time.Now().Truncate(time.Second)

	t.Run("clients", func(t *testing.T) {
		c := &oauth.Client{ClientID: "c1", ClientName: "Claude", RedirectURIs: []string{"https://claude.ai/cb", "http://localhost:3000/cb"}, CreatedIP: "1.2.3.4", CreatedAt: now}
		if err := st.CreateClient(ctx, c); err != nil {
			t.Fatal(err)
		}
		got, err := st.Client(ctx, "c1")
		if err != nil || got.ClientName != "Claude" || !reflect.DeepEqual(got.RedirectURIs, c.RedirectURIs) || got.CreatedIP != "1.2.3.4" || !got.CreatedAt.Equal(now) {
			t.Fatalf("client %+v %v", got, err)
		}
		if _, err := st.Client(ctx, "nope"); !errors.Is(err, oauth.ErrNotFound) {
			t.Fatalf("missing client: %v", err)
		}
		_ = st.TouchClient(ctx, "c1", now.Add(time.Minute))
		if got, _ := st.Client(ctx, "c1"); !got.LastUsedAt.Equal(now.Add(time.Minute)) {
			t.Fatalf("touch %v", got.LastUsedAt)
		}
	})

	t.Run("codes are single use", func(t *testing.T) {
		code := &oauth.AuthCode{CodeHash: "h1", ClientID: "c1", Audience: "https://x/app/mcp", TenantID: "t1", UserID: "u1",
			Scopes: []string{"read", "write"}, CodeChallenge: "ch", RedirectURI: "https://claude.ai/cb", ExpiresAt: now.Add(5 * time.Minute),
			AreasOff: []string{"finance", "customers"}}
		if err := st.CreateCode(ctx, code); err != nil {
			t.Fatal(err)
		}
		var wg sync.WaitGroup
		var mu sync.Mutex
		wins := 0
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				got, err := st.ConsumeCode(ctx, "h1", now)
				if err == nil {
					mu.Lock()
					wins++
					mu.Unlock()
					if got.UserID != "u1" || !reflect.DeepEqual(got.Scopes, []string{"read", "write"}) || got.Audience != code.Audience ||
						!reflect.DeepEqual(got.AreasOff, []string{"finance", "customers"}) {
						t.Errorf("code %+v", got)
					}
				} else if !errors.Is(err, oauth.ErrCodeUsed) {
					t.Errorf("consume: %v", err)
				}
			}()
		}
		wg.Wait()
		if wins != 1 {
			t.Fatalf("code used %d times", wins)
		}
		if _, err := st.ConsumeCode(ctx, "nope", now); !errors.Is(err, oauth.ErrNotFound) {
			t.Fatalf("missing code: %v", err)
		}
	})

	t.Run("tokens", func(t *testing.T) {
		tok := &oauth.Token{ID: "t1", ClientID: "c1", Audience: "https://x/app/mcp", Panel: "app", TenantID: "t1", UserID: "u1",
			Scopes: []string{"read"}, AccessHash: "a1", AccessExpiresAt: now.Add(time.Hour), RefreshHash: "r1",
			RefreshExpiresAt: now.Add(48 * time.Hour), Label: "Claude", CreatedAt: now, LastIP: "1.1.1.1"}
		if err := st.CreateToken(ctx, tok); err != nil {
			t.Fatal(err)
		}
		got, err := st.TokenByAccess(ctx, "a1")
		if err != nil || got.ID != "t1" || got.ClientName != "Claude" || got.Panel != "app" || !got.AccessExpiresAt.Equal(tok.AccessExpiresAt) || got.Static() {
			t.Fatalf("by access %+v %v", got, err)
		}
		if _, err := st.TokenByAccess(ctx, "zz"); !errors.Is(err, oauth.ErrNotFound) {
			t.Fatalf("missing: %v", err)
		}
		if got, reused, err := st.TokenByRefresh(ctx, "r1"); err != nil || reused || got.ID != "t1" {
			t.Fatalf("by refresh %+v %v %v", got, reused, err)
		}
		if got.AreasOff != nil {
			t.Fatalf("new token has areas off: %v", got.AreasOff)
		}
		if err := st.SetAreasOff(ctx, "t1", []string{"finance"}); err != nil {
			t.Fatal(err)
		}
		if err := st.SetAreasOff(ctx, "t1", []string{"finance"}); err != nil {
			t.Fatalf("unchanged areas: %v", err)
		}
		if err := st.SetAreasOff(ctx, "nope", nil); !errors.Is(err, oauth.ErrNotFound) {
			t.Fatalf("areas of a missing token: %v", err)
		}
		if _, _, err := st.TokenByRefresh(ctx, ""); !errors.Is(err, oauth.ErrNotFound) {
			t.Fatalf("empty refresh: %v", err)
		}

		rot := oauth.Rotation{AccessHash: "a2", AccessExpiresAt: now.Add(2 * time.Hour), RefreshHash: "r2", RefreshExpiresAt: now.Add(72 * time.Hour), At: now.Add(time.Minute)}
		if err := st.RotateToken(ctx, "t1", "r1", rot); err != nil {
			t.Fatal(err)
		}
		if err := st.RotateToken(ctx, "t1", "r1", rot); !errors.Is(err, oauth.ErrConflict) {
			t.Fatalf("second rotation: %v", err)
		}
		if got, reused, err := st.TokenByRefresh(ctx, "r1"); err != nil || !reused || got.ID != "t1" {
			t.Fatalf("old refresh %+v %v %v", got, reused, err)
		}
		got, _ = st.Token(ctx, "t1")
		if got.AccessHash != "a2" || got.RefreshHash != "r2" || got.PrevRefreshHash != "r1" || !got.RefreshExpiresAt.Equal(rot.RefreshExpiresAt) || !got.LastUsedAt.Equal(rot.At) ||
			!reflect.DeepEqual(got.AreasOff, []string{"finance"}) {
			t.Fatalf("rotated %+v", got)
		}
		if _, err := st.TokenByAccess(ctx, "a1"); !errors.Is(err, oauth.ErrNotFound) {
			t.Fatal("old access token still works")
		}

		_ = st.TouchToken(ctx, "t1", now.Add(2*time.Minute), "9.9.9.9")
		if got, _ := st.Token(ctx, "t1"); got.LastIP != "9.9.9.9" || !got.LastUsedAt.Equal(now.Add(2*time.Minute)) {
			t.Fatalf("touch %+v", got)
		}

		static := &oauth.Token{ID: "s1", ClientID: oauth.StaticClientID, Audience: "https://x/app/mcp", TenantID: "t1", UserID: "u1",
			Scopes: []string{"read", "write"}, AccessHash: "sa", Label: "Cursor", CreatedAt: now.Add(time.Second)}
		if err := st.CreateToken(ctx, static); err != nil {
			t.Fatal(err)
		}
		if got, _ := st.TokenByAccess(ctx, "sa"); !got.Static() || got.ClientName != "Cursor" || !got.AccessExpiresAt.IsZero() || got.RefreshHash != "" {
			t.Fatalf("static %+v", got)
		}
		other := &oauth.Token{ID: "o1", ClientID: "c1", Audience: "https://x/platform/mcp", UserID: "u2", Scopes: []string{"read"},
			AccessHash: "oa", RefreshHash: "or", RefreshExpiresAt: now.Add(time.Hour), CreatedAt: now.Add(2 * time.Second)}
		_ = st.CreateToken(ctx, other)

		list, err := st.Tokens(ctx, oauth.TokenFilter{UserID: "u1", TenantID: "t1"})
		if err != nil || len(list) != 2 || list[0].ID != "s1" || list[1].ID != "t1" {
			t.Fatalf("list %v %v", ids(list), err)
		}
		if list, _ := st.Tokens(ctx, oauth.TokenFilter{Audience: "https://x/platform/mcp"}); len(list) != 1 || list[0].ID != "o1" {
			t.Fatalf("by audience %v", ids(list))
		}

		if err := st.RevokeToken(ctx, "t1", now.Add(3*time.Minute)); err != nil {
			t.Fatal(err)
		}
		if err := st.RevokeToken(ctx, "t1", now.Add(time.Hour)); err != nil {
			t.Fatal(err)
		}
		if got, _ := st.Token(ctx, "t1"); !got.RevokedAt.Equal(now.Add(3 * time.Minute)) {
			t.Fatalf("revoked at %v", got.RevokedAt)
		}
		if err := st.RevokeToken(ctx, "nope", now); !errors.Is(err, oauth.ErrNotFound) {
			t.Fatalf("revoke missing: %v", err)
		}
		if err := st.RotateToken(ctx, "t1", "r2", rot); !errors.Is(err, oauth.ErrConflict) {
			t.Fatalf("rotate revoked: %v", err)
		}
		if list, _ := st.Tokens(ctx, oauth.TokenFilter{UserID: "u1", ActiveOnly: true}); len(list) != 1 || list[0].ID != "s1" {
			t.Fatalf("active %v", ids(list))
		}
	})

	t.Run("prune", func(t *testing.T) {
		old := now.Add(-40 * 24 * time.Hour)
		_ = st.CreateClient(ctx, &oauth.Client{ClientID: "stale", ClientName: "x", RedirectURIs: []string{"https://a/cb"}, CreatedAt: old})
		_ = st.CreateClient(ctx, &oauth.Client{ClientID: "fresh", ClientName: "y", RedirectURIs: []string{"https://a/cb"}, CreatedAt: now})
		_ = st.CreateCode(ctx, &oauth.AuthCode{CodeHash: "expired", ClientID: "fresh", Audience: "a", UserID: "u", CodeChallenge: "c", RedirectURI: "r", ExpiresAt: now.Add(-time.Minute)})
		_ = st.CreateToken(ctx, &oauth.Token{ID: "ended", ClientID: "c1", Audience: "a", UserID: "u", AccessHash: "ea",
			RefreshHash: "er", RefreshExpiresAt: old, CreatedAt: old})
		cut := now.Add(-30 * 24 * time.Hour)
		if err := st.Prune(ctx, now, cut, cut); err != nil {
			t.Fatal(err)
		}
		if _, err := st.Client(ctx, "stale"); !errors.Is(err, oauth.ErrNotFound) {
			t.Error("stale client kept")
		}
		if _, err := st.Client(ctx, "fresh"); err != nil {
			t.Error("fresh client pruned")
		}
		if _, err := st.Client(ctx, "c1"); err != nil {
			t.Error("client with tokens pruned")
		}
		if _, err := st.ConsumeCode(ctx, "expired", now); !errors.Is(err, oauth.ErrNotFound) {
			t.Error("expired code kept")
		}
		if _, err := st.Token(ctx, "ended"); !errors.Is(err, oauth.ErrNotFound) {
			t.Error("ended token kept")
		}
		for _, id := range []string{"t1", "s1", "o1"} {
			if _, err := st.Token(ctx, id); err != nil {
				t.Errorf("%s pruned", id)
			}
		}
	})
}

func ids(ts []*oauth.Token) []string {
	var out []string
	for _, t := range ts {
		out = append(out, t.ID)
	}
	return out
}
