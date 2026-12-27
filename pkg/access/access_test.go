package access

import (
	"context"
	"database/sql"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"

	"github.com/hmmdlthf/golaravel/pkg/database"
)

var ctx = context.Background()

func newStore(t *testing.T) *Store {
	t.Helper()
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	s, err := NewStore(db, database.SQLite, "feature_access")
	if err != nil {
		t.Fatal(err)
	}
	for range 2 { // running it again changes nothing
		if err := s.Migrate(ctx); err != nil {
			t.Fatal(err)
		}
	}
	return s
}

func TestAskAndDecide(t *testing.T) {
	s := newStore(t)
	now := time.Unix(1_800_000_000, 0)
	s.Now = func() time.Time { now = now.Add(time.Minute); return now }
	ask := func(want bool) {
		t.Helper()
		if got, err := s.Ask(ctx, "shop", "pictures", "ann"); err != nil || got != want {
			t.Fatalf("asked: %v %v, want %v", got, err, want)
		}
	}
	decide := func(to State) {
		t.Helper()
		if err := s.Decide(ctx, "shop", "pictures", to, "staff"); err != nil {
			t.Fatal(err)
		}
		if s.Allows(ctx, "shop", "pictures") != (to == Granted) {
			t.Fatalf("%s: wrong access", to)
		}
	}
	if r, err := s.Get(ctx, "shop", "pictures"); err != nil || r.State != "" {
		t.Fatalf("before asking: %+v %v", r, err)
	}
	ask(true)
	ask(false) // one request, however often the button is pressed
	if s.Allows(ctx, "shop", "pictures") {
		t.Fatal("asking gave access")
	}
	decide(Granted)
	ask(false) // must not take the access away
	if !s.Allows(ctx, "shop", "pictures") || s.Allows(ctx, "other", "pictures") || s.Allows(ctx, "shop", "voice") {
		t.Fatal("access reaches too far or was lost")
	}
	decide(Refused)
	ask(true) // may ask again
	if r, _ := s.Get(ctx, "shop", "pictures"); r.State != Asked || r.DecidedBy != "" || !r.DecidedAt.IsZero() || r.AskedBy != "ann" {
		t.Fatalf("asked again: %+v", r)
	}

	// access without a request, and what waits comes first
	if err := s.Decide(ctx, "gift", "pictures", Granted, "staff"); err != nil {
		t.Fatal(err)
	}
	list, total, err := s.List(ctx, Query{Limit: 1})
	if err != nil || total != 2 || len(list) != 1 || list[0].Account != "shop" {
		t.Fatalf("%+v %d %v", list, total, err)
	}
	if list, total, _ := s.List(ctx, Query{State: Granted}); total != 1 || list[0].Account != "gift" || !list[0].AskedAt.IsZero() {
		t.Fatalf("granted: %+v", list)
	}
}

func TestBadRequests(t *testing.T) {
	s := newStore(t)
	if _, err := s.Ask(ctx, "", "x", ""); err != ErrInvalid {
		t.Error(err)
	}
	if err := s.Decide(ctx, "a", "x", Asked, ""); err != ErrInvalid {
		t.Error(err)
	}
	if _, err := NewStore(nil, database.SQLite, "a; drop"); err == nil {
		t.Error("a bad table name")
	}
}

func TestManyPressesAreOneRequest(t *testing.T) {
	s := newStore(t)
	var news atomic.Int32
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if ok, err := s.Ask(ctx, "shop", "x", ""); err == nil && ok {
				news.Add(1)
			}
		})
	}
	wg.Wait()
	if news.Load() != 1 {
		t.Fatalf("%d requests", news.Load())
	}
}
