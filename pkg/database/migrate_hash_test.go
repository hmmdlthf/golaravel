package database

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"

	_ "github.com/mattn/go-sqlite3"
)

func TestHashMigrationsMakesADirectoryMigrate(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("20260101000000_a.sql", "CREATE TABLE a (id integer primary key);\n")

	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ctx := context.Background()

	if _, err := Migrate(ctx, db, os.DirFS(dir)); !errors.Is(err, ErrChecksum) {
		t.Fatalf("without atlas.sum: want ErrChecksum, got %v", err)
	}
	if err := HashMigrations(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := Migrate(ctx, db, os.DirFS(dir)); err != nil {
		t.Fatalf("after hashing: %v", err)
	}

	// A file added later is refused until the sum is rewritten.
	write("20260102000000_b.sql", "CREATE TABLE b (id integer primary key);\n")
	if _, err := Migrate(ctx, db, os.DirFS(dir)); !errors.Is(err, ErrChecksum) {
		t.Fatalf("stale atlas.sum: want ErrChecksum, got %v", err)
	}
	if err := HashMigrations(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := Migrate(ctx, db, os.DirFS(dir)); err != nil {
		t.Fatalf("after re-hashing: %v", err)
	}
	if _, err := db.Exec("INSERT INTO b (id) VALUES (1)"); err != nil {
		t.Fatalf("table b was not created: %v", err)
	}

	if err := HashMigrations(filepath.Join(dir, "missing")); err == nil {
		t.Fatal("a missing directory must be an error")
	}
}
