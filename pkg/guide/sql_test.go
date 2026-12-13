package guide_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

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
