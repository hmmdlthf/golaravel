package tokenstest

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/golaravel/golaravel/pkg/auth/tokens"
)

// AccessFactory returns a fresh, empty access-token store and a dump that
// returns every stored column value of every row as a string (nil for stores
// with no raw rows to inspect).
type AccessFactory func(t *testing.T) (tokens.Store, func() []string)

// DumpTable returns all column values of all rows of table as strings.
func DumpTable(t *testing.T, db *sql.DB, table string) []string {
	t.Helper()
	rows, err := db.Query("SELECT * FROM " + table)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	cols, _ := rows.Columns()
	var out []string
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			t.Fatal(err)
		}
		for _, v := range vals {
			switch x := v.(type) {
			case []byte:
				out = append(out, string(x))
			default:
				out = append(out, fmt.Sprint(x))
			}
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// RunAccessTokens executes the access-token store contract.
func RunAccessTokens(t *testing.T, newStore AccessFactory) {
	ctx := context.Background()
	iss := func(s tokens.Store, user string, exp time.Time) (string, tokens.Record) {
		t.Helper()
		plain, rec, err := tokens.NewIssuer(s).Create(ctx, user, "n", []string{"read"}, exp)
		if err != nil {
			t.Fatal(err)
		}
		return plain, rec
	}

	t.Run("TestCreateStoresOnlyHash", func(t *testing.T) {
		s, dump := newStore(t)
		plain, rec := iss(s, "u1", time.Time{})
		id, secret, ok := tokens.SplitToken(plain)
		if !ok || id != rec.ID || len(id) != 32 || len(secret) < 43 {
			t.Fatalf("plain %q id %q", plain, id)
		}
		got, hash, err := s.FindByID(ctx, id)
		if err != nil || hash != tokens.HashSecret(secret) || !tokens.VerifySecret(secret, hash) || tokens.VerifySecret(secret+"x", hash) {
			t.Fatalf("find: %v hash=%q", err, hash)
		}
		if got.UserID != "u1" || got.Name != "n" || len(got.Abilities) != 1 || got.Abilities[0] != "read" || got.ExpiresAt != nil || got.RevokedAt != nil || got.LastUsedAt != nil {
			t.Fatalf("record %+v", got)
		}
		if strings.Contains(fmt.Sprintf("%+v", got), secret) || strings.Contains(hash, secret) {
			t.Fatal("secret leaked into record or hash")
		}
		if dump != nil {
			vals := dump()
			if len(vals) == 0 {
				t.Fatal("empty dump")
			}
			for _, v := range vals {
				if strings.Contains(v, secret) {
					t.Fatalf("secret stored in a column: %q", v)
				}
			}
		}
	})

	t.Run("TestFindMissing", func(t *testing.T) {
		s, _ := newStore(t)
		if _, _, err := s.FindByID(ctx, "nope"); !errors.Is(err, tokens.ErrNotFound) {
			t.Fatalf("err %v", err)
		}
		if _, _, err := s.FindByID(ctx, ""); !errors.Is(err, tokens.ErrNotFound) {
			t.Fatalf("empty id err %v", err)
		}
	})

	t.Run("TestRejectsEmptyAndDuplicate", func(t *testing.T) {
		s, _ := newStore(t)
		now := time.Now()
		bad := []tokens.Record{{UserID: "u1", CreatedAt: now}, {ID: "a", CreatedAt: now}}
		for _, r := range bad {
			if err := s.Create(ctx, r, "h"); err == nil {
				t.Fatalf("accepted %+v", r)
			}
		}
		if err := s.Create(ctx, tokens.Record{ID: "a", UserID: "u1", CreatedAt: now}, ""); err == nil {
			t.Fatal("accepted empty hash")
		}
		if err := s.Create(ctx, tokens.Record{ID: "a", UserID: "u1", CreatedAt: now}, "h"); err != nil {
			t.Fatal(err)
		}
		if err := s.Create(ctx, tokens.Record{ID: "a", UserID: "u2", CreatedAt: now}, "h2"); err == nil {
			t.Fatal("duplicate id accepted")
		}
		if _, err := s.ListByUser(ctx, ""); err == nil {
			t.Fatal("empty user listed")
		}
		if _, err := s.Revoke(ctx, "", "a"); err == nil {
			t.Fatal("empty user revoke")
		}
		if _, err := s.Revoke(ctx, "u1", ""); err == nil {
			t.Fatal("empty id revoke")
		}
		if err := s.RevokeAllForUser(ctx, ""); err == nil {
			t.Fatal("empty user revoke-all")
		}
		if err := s.Touch(ctx, "", now); err == nil {
			t.Fatal("empty id touch")
		}
		if _, _, err := tokens.NewIssuer(s).Create(ctx, "", "n", nil, time.Time{}); err == nil {
			t.Fatal("issuer accepted empty user")
		}
		if _, _, err := tokens.NewIssuer(s).Create(ctx, "u1", "n", nil, time.Now().Add(-time.Hour)); err == nil {
			t.Fatal("issuer accepted past expiry")
		}
	})

	t.Run("TestListByUser", func(t *testing.T) {
		s, _ := newStore(t)
		iss(s, "u1", time.Time{})
		iss(s, "u1", time.Now().Add(time.Hour))
		iss(s, "u2", time.Time{})
		l, err := s.ListByUser(ctx, "u1")
		if err != nil || len(l) != 2 {
			t.Fatalf("%v %v", l, err)
		}
		for _, r := range l {
			if r.UserID != "u1" {
				t.Fatalf("foreign row %+v", r)
			}
		}
		if l, _ := s.ListByUser(ctx, "nobody"); l == nil || len(l) != 0 {
			t.Fatalf("want empty non-nil, got %#v", l)
		}
	})

	t.Run("TestRevokeOnlyOwn", func(t *testing.T) {
		s, _ := newStore(t)
		_, rec := iss(s, "u1", time.Time{})
		if ok, err := s.Revoke(ctx, "u2", rec.ID); err != nil || ok {
			t.Fatalf("other user: %v %v", ok, err)
		}
		if r, _, _ := s.FindByID(ctx, rec.ID); r.RevokedAt != nil {
			t.Fatal("other user revoked it")
		}
		if ok, err := s.Revoke(ctx, "u1", "missing"); err != nil || ok {
			t.Fatalf("missing: %v %v", ok, err)
		}
		if ok, err := s.Revoke(ctx, "u1", rec.ID); err != nil || !ok {
			t.Fatalf("own: %v %v", ok, err)
		}
		first, _, _ := s.FindByID(ctx, rec.ID)
		if first.RevokedAt == nil {
			t.Fatal("not revoked")
		}
		if ok, err := s.Revoke(ctx, "u1", rec.ID); err != nil || !ok {
			t.Fatalf("again: %v %v", ok, err)
		}
		if again, _, _ := s.FindByID(ctx, rec.ID); !again.RevokedAt.Equal(*first.RevokedAt) {
			t.Fatal("revoked_at moved on second revoke")
		}
	})

	t.Run("TestRevokeAllForUser", func(t *testing.T) {
		s, _ := newStore(t)
		_, a := iss(s, "u1", time.Time{})
		_, b := iss(s, "u1", time.Time{})
		_, c := iss(s, "u2", time.Time{})
		if err := s.RevokeAllForUser(ctx, "u1"); err != nil {
			t.Fatal(err)
		}
		for _, id := range []string{a.ID, b.ID} {
			if r, _, _ := s.FindByID(ctx, id); r.RevokedAt == nil {
				t.Fatalf("%s not revoked", id)
			}
		}
		if r, _, _ := s.FindByID(ctx, c.ID); r.RevokedAt != nil {
			t.Fatal("other user's token revoked")
		}
	})

	t.Run("TestPruneExpired", func(t *testing.T) {
		s, _ := newStore(t)
		now := time.Now()
		past := now.Add(-time.Hour)
		if err := s.Create(ctx, tokens.Record{ID: "old", UserID: "u1", ExpiresAt: &past, CreatedAt: now}, "h"); err != nil {
			t.Fatal(err)
		}
		_, live := iss(s, "u1", now.Add(time.Hour))
		_, forever := iss(s, "u1", time.Time{})
		if err := s.PruneExpired(ctx); err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.FindByID(ctx, "old"); !errors.Is(err, tokens.ErrNotFound) {
			t.Fatalf("expired survived: %v", err)
		}
		for _, id := range []string{live.ID, forever.ID} {
			if _, _, err := s.FindByID(ctx, id); err != nil {
				t.Fatalf("live token pruned: %v", err)
			}
		}
	})

	t.Run("TestTouchThrottledToOneMinute", func(t *testing.T) {
		s, _ := newStore(t)
		_, rec := iss(s, "u1", time.Time{})
		base := time.Unix(time.Now().Unix(), 0)
		last := func() int64 {
			r, _, err := s.FindByID(ctx, rec.ID)
			if err != nil || r.LastUsedAt == nil {
				t.Fatalf("find: %v %+v", err, r)
			}
			return r.LastUsedAt.Unix()
		}
		touch := func(at time.Time) {
			if err := s.Touch(ctx, rec.ID, at); err != nil {
				t.Fatal(err)
			}
		}
		if r, _, _ := s.FindByID(ctx, rec.ID); r.LastUsedAt != nil {
			t.Fatal("new token has last used")
		}
		touch(base)
		if last() != base.Unix() {
			t.Fatal("first touch not written")
		}
		touch(base.Add(59 * time.Second))
		if last() != base.Unix() {
			t.Fatal("touch within a minute written")
		}
		touch(base.Add(60 * time.Second))
		if last() != base.Unix()+60 {
			t.Fatal("touch after a minute not written")
		}
		touch(base.Add(-time.Hour))
		touch(base)
		if last() != base.Unix()+60 {
			t.Fatal("last used moved backward")
		}
		if err := s.Touch(ctx, "missing", base); err != nil {
			t.Fatalf("touch missing: %v", err)
		}
	})
}
