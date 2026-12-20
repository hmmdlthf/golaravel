package tokens_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	_ "github.com/mattn/go-sqlite3"

	"github.com/golaravel/golaravel/pkg/auth/tokens"
	"github.com/golaravel/golaravel/pkg/auth/tokens/tokenstest"
	"github.com/golaravel/golaravel/pkg/database"
)

func TestMemoryRevocationContract(t *testing.T) {
	tokenstest.Run(t, func(t *testing.T) (tokens.RevocationStore, func(context.Context) error) {
		s := tokens.NewMemoryRevocationStore()
		return s, s.(interface{ PruneExpired(context.Context) error }).PruneExpired
	})
}

func TestSQLRevocationContract(t *testing.T) {
	tokenstest.Run(t, func(t *testing.T) (tokens.RevocationStore, func(context.Context) error) {
		db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "r.db"))
		if err != nil {
			t.Fatal(err)
		}
		db.SetMaxOpenConns(1)
		t.Cleanup(func() { db.Close() })
		s, err := tokens.NewSQLRevocationStore(db, database.SQLite)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Migrate(context.Background()); err != nil {
			t.Fatal(err)
		}
		if err := s.Migrate(context.Background()); err != nil {
			t.Fatalf("migrate twice: %v", err)
		}
		return s, s.PruneExpired
	})
}

func TestSQLRevocationRejectsBadTable(t *testing.T) {
	if _, err := tokens.NewSQLRevocationStore(nil, database.SQLite, "bad;name"); err == nil {
		t.Fatal("want error")
	}
}
