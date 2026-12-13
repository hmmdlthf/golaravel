package requests_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	_ "github.com/mattn/go-sqlite3"

	"github.com/golaravel/golaravel/pkg/database"
	"github.com/golaravel/golaravel/pkg/requests"
	"github.com/golaravel/golaravel/pkg/requests/requeststest"
)

func TestSQLStoreContract(t *testing.T) {
	requeststest.RunStoreContract(t, func(t *testing.T) requests.Store {
		db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "requests.db")+"?_busy_timeout=5000")
		if err != nil {
			t.Fatal(err)
		}
		db.SetMaxOpenConns(1)
		t.Cleanup(func() { db.Close() })
		st, err := requests.NewSQLStore(db, database.SQLite, "x_")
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
	if _, err := requests.NewSQLStore(nil, database.SQLite, "x; DROP TABLE y;"); err == nil {
		t.Fatal("want an error for an invalid prefix")
	}
}
