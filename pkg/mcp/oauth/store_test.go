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

// Tables made before per-connection areas get the column on Migrate.
func TestSQLiteMigrateAddsAreas(t *testing.T) {
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "old.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	for _, q := range []string{
		`CREATE TABLE mcp_auth_codes (code_hash VARCHAR(255) PRIMARY KEY, client_id VARCHAR(255) NOT NULL, audience TEXT NOT NULL,
			tenant_id VARCHAR(255) NOT NULL DEFAULT '', user_id VARCHAR(255) NOT NULL, scopes VARCHAR(255) NOT NULL,
			code_challenge VARCHAR(255) NOT NULL, redirect_uri TEXT NOT NULL, expires_at BIGINT NOT NULL, used_at BIGINT NOT NULL DEFAULT 0)`,
		`CREATE TABLE mcp_tokens (id VARCHAR(255) PRIMARY KEY, client_id VARCHAR(255) NOT NULL, audience TEXT NOT NULL,
			panel VARCHAR(255) NOT NULL DEFAULT '', tenant_id VARCHAR(255) NOT NULL DEFAULT '', user_id VARCHAR(255) NOT NULL,
			scopes VARCHAR(255) NOT NULL, access_hash VARCHAR(255) NOT NULL, access_expires_at BIGINT NOT NULL DEFAULT 0,
			refresh_hash VARCHAR(255), prev_refresh_hash VARCHAR(255), refresh_expires_at BIGINT NOT NULL DEFAULT 0,
			label VARCHAR(255) NOT NULL DEFAULT '', created_at BIGINT NOT NULL, last_used_at BIGINT NOT NULL DEFAULT 0,
			last_ip VARCHAR(255) NOT NULL DEFAULT '', revoked_at BIGINT NOT NULL DEFAULT 0)`,
		`INSERT INTO mcp_tokens (id, client_id, audience, user_id, scopes, access_hash, created_at) VALUES ('old', 'c', 'a', 'u', 'read', 'ah', 1)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	st, _ := oauth.NewSQLStore(db, database.SQLite)
	if err := st.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
	tok, err := st.Token(context.Background(), "old")
	if err != nil || tok.AreasOff != nil {
		t.Fatalf("old token %+v %v", tok, err)
	}
	if err := st.SetAreasOff(context.Background(), "old", []string{"finance"}); err != nil {
		t.Fatal(err)
	}
}
