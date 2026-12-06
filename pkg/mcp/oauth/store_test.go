package oauth_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	_ "github.com/mattn/go-sqlite3"

	"github.com/golaravel/golaravel/pkg/database"
	"github.com/golaravel/golaravel/pkg/mcp/oauth"
	"github.com/golaravel/golaravel/pkg/mcp/oauth/oauthtest"
)

func TestMemoryStore(t *testing.T) { oauthtest.Run(t, oauth.NewMemoryStore()) }

func TestSQLiteStore(t *testing.T) {
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "oauth.db")+"?_busy_timeout=5000")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	st, err := oauth.NewSQLStore(db, database.SQLite, "x_")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := st.Migrate(context.Background()); err != nil {
			t.Fatalf("migrate %d: %v", i, err)
		}
	}
	oauthtest.Run(t, st)
	if _, err := oauth.NewSQLStore(db, database.SQLite, "bad name;"); err == nil {
		t.Fatal("bad prefix accepted")
	}
}
