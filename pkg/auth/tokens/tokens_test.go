package tokens_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"

	"github.com/golaravel/golaravel/pkg/auth/tokens"
	"github.com/golaravel/golaravel/pkg/auth/tokens/tokenstest"
	"github.com/golaravel/golaravel/pkg/database"
)

func TestMemoryAccessTokenContract(t *testing.T) {
	tokenstest.RunAccessTokens(t, func(t *testing.T) (tokens.Store, func() []string) {
		return tokens.NewMemoryStore(), nil
	})
}

func TestSQLAccessTokenContract(t *testing.T) {
	tokenstest.RunAccessTokens(t, func(t *testing.T) (tokens.Store, func() []string) {
		db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "a.db"))
		if err != nil {
			t.Fatal(err)
		}
		db.SetMaxOpenConns(1)
		t.Cleanup(func() { db.Close() })
		s, err := tokens.NewSQLStore(db, database.SQLite)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Migrate(context.Background()); err != nil {
			t.Fatal(err)
		}
		if err := s.Migrate(context.Background()); err != nil {
			t.Fatalf("migrate twice: %v", err)
		}
		return s, func() []string { return tokenstest.DumpTable(t, db, "access_tokens") }
	})
}

func TestSQLStoreRejectsBadInput(t *testing.T) {
	db, _ := sql.Open("sqlite3", filepath.Join(t.TempDir(), "b.db"))
	defer db.Close()
	if _, err := tokens.NewSQLStore(db, database.SQLite, "bad;name"); err == nil {
		t.Fatal("bad table accepted")
	}
	if _, err := tokens.NewSQLStore(nil, database.SQLite); err == nil {
		t.Fatal("nil db accepted")
	}
}

func TestNilStoresReturnErrors(t *testing.T) {
	ctx := context.Background()
	var sqlNil *tokens.SQLStore
	var _ tokens.Store = sqlNil
	if err := sqlNil.Touch(ctx, "a", time.Now()); err == nil {
		t.Fatal("typed-nil SQL store did not error")
	}
	if _, _, err := tokens.NewIssuer(nil).Create(ctx, "u", "n", nil, time.Time{}); err == nil {
		t.Fatal("nil store issued a token")
	}
	var i *tokens.Issuer
	if _, _, err := i.Create(ctx, "u", "n", nil, time.Time{}); err == nil {
		t.Fatal("nil issuer issued a token")
	}
	// A typed-nil store inside the interface errors instead of panicking.
	if _, _, err := tokens.NewIssuer(sqlNil).Create(ctx, "u", "n", nil, time.Time{}); err == nil {
		t.Fatal("typed-nil store issued a token")
	}
}

func TestSplitToken(t *testing.T) {
	for in, ok := range map[string]bool{"a|b": true, "": false, "a": false, "|b": false, "a|": false, "a|b|c": false} {
		if _, _, got := tokens.SplitToken(in); got != ok {
			t.Errorf("%q: %v", in, got)
		}
	}
}
