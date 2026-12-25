package pending

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"sync"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"

	"github.com/hmmdlthf/golaravel/pkg/database"
)

type signup struct{ Shop string }

func newStore(t *testing.T) *Store {
	t.Helper()
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "p.db"))
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	s, err := NewStore(db, database.SQLite, "pending_signups")
	if err != nil {
		t.Fatal(err)
	}
	for range 2 { // running it again changes nothing
		if err := s.Migrate(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

func TestARequestIsCarriedOutOnce(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	token, err := s.Create(ctx, " Ann@Example.com ", signup{Shop: "ann"}, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	var stored string
	if err := s.db.QueryRow("SELECT token FROM pending_signups").Scan(&stored); err != nil || stored == token {
		t.Fatalf("the token itself is stored: %v", err)
	}
	for range 2 { // looking changes nothing
		if _, err := s.Get(ctx, token); err != nil {
			t.Fatal(err)
		}
	}

	var wg sync.WaitGroup
	var mu sync.Mutex
	got := 0
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r, err := s.Claim(ctx, token)
			if errors.Is(err, ErrBusy) {
				return
			}
			var v signup
			if err != nil || r.Decode(&v) != nil || v.Shop != "ann" || r.Email != "ann@example.com" {
				t.Errorf("claim: %+v %v", r, err)
			}
			mu.Lock()
			got++
			mu.Unlock()
		}()
	}
	wg.Wait()
	if got != 1 {
		t.Fatalf("%d callers got it", got)
	}

	if err := s.Release(ctx, token); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Claim(ctx, token); err != nil {
		t.Fatalf("after a release: %v", err)
	}
	if err := s.Done(ctx, token); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Claim(ctx, token); !errors.Is(err, ErrNotFound) {
		t.Fatalf("after it was done: %v", err)
	}
}

func TestExpiryAndAbandonedClaims(t *testing.T) {
	ctx := context.Background()
	s := newStore(t)
	now := time.Now()
	s.Now = func() time.Time { return now }
	token, err := s.Create(ctx, "a@example.com", signup{}, time.Hour)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Claim(ctx, token); err != nil {
		t.Fatal(err)
	}
	now = now.Add(ClaimFor + time.Second)
	if _, err := s.Claim(ctx, token); err != nil {
		t.Fatalf("a claim whose process stopped: %v", err)
	}
	now = now.Add(time.Hour)
	if _, err := s.Get(ctx, token); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expired: %v", err)
	}
	if _, err := s.Claim(ctx, token); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expired: %v", err)
	}
	// the next request clears expired ones away
	if _, err := s.Create(ctx, "b@example.com", signup{}, time.Hour); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := s.db.QueryRow("SELECT COUNT(*) FROM pending_signups").Scan(&n); err != nil || n != 1 {
		t.Fatalf("rows left: %d %v", n, err)
	}
	if _, err := NewStore(s.db, database.SQLite, "x; DROP"); err == nil {
		t.Fatal("a bad table name was accepted")
	}
}
