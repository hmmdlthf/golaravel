package guide_test

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"

	"github.com/golaravel/golaravel/pkg/database"
	"github.com/golaravel/golaravel/pkg/guide"
	"github.com/golaravel/golaravel/pkg/guide/guidetest"
)

func TestSQLStoreContract(t *testing.T) {
	guidetest.RunStoreContract(t, func(t *testing.T) guide.Store {
		db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "guide.db")+"?_busy_timeout=5000")
		if err != nil {
			t.Fatal(err)
		}
		db.SetMaxOpenConns(1)
		t.Cleanup(func() { db.Close() })
		st, err := guide.NewSQLStore(db, database.SQLite, "x_")
		if err != nil {
			t.Fatal(err)
		}
		// Migrate twice: it must be safe to repeat.
		for i := 0; i < 2; i++ {
			if err := st.Migrate(context.Background()); err != nil {
				t.Fatal(err)
			}
		}
		return st
	})
}

func TestSQLStoreRejectsBadPrefix(t *testing.T) {
	for _, p := range []string{"x; DROP TABLE y;", "a_very_long_prefix_that_leaves_no_room_for_the_table_names_at_all_"} {
		if _, err := guide.NewSQLStore(nil, database.SQLite, p); err == nil {
			t.Errorf("prefix %q: want an error", p)
		}
	}
}

func TestSQLStoreRejectsLongIndexName(t *testing.T) {
	// Table names stay within 64 characters; the actions index name does not.
	if _, err := guide.NewSQLStore(nil, database.SQLite, strings.Repeat("a", 45)); err == nil {
		t.Fatal("want an error when an index name would exceed 64 characters")
	}
	if _, err := guide.NewSQLStore(nil, database.SQLite, strings.Repeat("a", 40)); err != nil {
		t.Fatalf("40-character prefix: %v", err)
	}
}

func openFileStore(t *testing.T, conns int) (*guide.SQLStore, *sql.DB) {
	t.Helper()
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "guide.db")+"?_busy_timeout=5000")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(conns)
	t.Cleanup(func() { db.Close() })
	st, err := guide.NewSQLStore(db, database.SQLite)
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	return st, db
}

func TestSQLStoreConcurrentAddActionsManyConnections(t *testing.T) {
	ctx := context.Background()
	st, _ := openFileStore(t, 4)
	at := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	if err := st.Start(ctx, &guide.Walk{ID: "w1", TicketID: "t1", State: guide.StateActive, Mode: guide.ModeGuide, CreatedAt: at, UpdatedAt: at}); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for g := 0; g < 2; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				a := &guide.Action{ID: fmt.Sprintf("a-%d-%d", g, i), WalkID: "w1", Kind: "step", At: at}
				if err := st.AddActions(ctx, a); err != nil {
					t.Errorf("AddActions %d/%d: %v", g, i, err)
					return
				}
			}
		}()
	}
	wg.Wait()
	if got, err := st.Actions(ctx, "w1"); err != nil || len(got) != 100 {
		t.Errorf("stored %d actions, %v; want 100", len(got), err)
	}
}

func TestSQLStoreMissingLockRow(t *testing.T) {
	ctx := context.Background()
	st, db := openFileStore(t, 1)
	if _, err := db.Exec("DELETE FROM guide_lock"); err != nil {
		t.Fatal(err)
	}
	w := &guide.Walk{ID: "w1", TicketID: "t1", State: guide.StateActive}
	if err := st.Start(ctx, w); err == nil || !strings.Contains(err.Error(), "Migrate") {
		t.Errorf("Start err = %v, want one telling to run Migrate", err)
	}
	if err := st.AddActions(ctx, &guide.Action{ID: "a", WalkID: "w1"}); err == nil || !strings.Contains(err.Error(), "Migrate") {
		t.Errorf("AddActions err = %v, want one telling to run Migrate", err)
	}
}
