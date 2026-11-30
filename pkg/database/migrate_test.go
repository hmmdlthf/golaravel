package database

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"testing/fstest"

	"ariga.io/atlas/sql/migrate"
	_ "github.com/mattn/go-sqlite3"
)

// migDir builds a migration directory with a correct atlas.sum.
func migDir(t *testing.T, files map[string]string) fstest.MapFS {
	t.Helper()
	fsys := fstest.MapFS{}
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	var mf []migrate.File
	for _, n := range names {
		fsys[n] = &fstest.MapFile{Data: []byte(files[n])}
		mf = append(mf, migrate.NewLocalFile(n, []byte(files[n])))
	}
	sum, err := migrate.NewHashFile(mf)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := sum.MarshalText()
	fsys[migrate.HashFileName] = &fstest.MapFile{Data: b}
	return fsys
}

func sqliteDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "m.db")+"?_busy_timeout=5000")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func count(t *testing.T, db *sql.DB, q string) int {
	t.Helper()
	var n int
	if err := db.QueryRow(q).Scan(&n); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return n
}

func TestLoadMigrationsSplitsPostgresBodies(t *testing.T) {
	fsys := migDir(t, map[string]string{
		"20260101000002_b.sql": "-- atlas:txmode none\nCREATE INDEX CONCURRENTLY i ON t (a);\n",
		"20260101000001_a.sql": `-- a comment; with a semicolon
CREATE TABLE t (a text DEFAULT 'x;y');
CREATE FUNCTION f() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  NEW.a := 'z;'; -- inner ; comment
  RETURN NEW;
END;
$$;
DO $body$ BEGIN PERFORM 1; END $body$;
/* block; comment */ SELECT 'it''s;';
`,
	})
	files, err := LoadMigrations(fsys, Postgres)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 || files[0].Version != "20260101000001" || files[1].Description != "b" {
		t.Fatalf("files = %+v", files)
	}
	if got := len(files[0].Stmts); got != 4 {
		t.Fatalf("got %d statements: %q", got, files[0].Stmts)
	}
	if !strings.Contains(files[0].Stmts[1], "RETURN NEW;") || files[0].TxMode != "file" || files[1].TxMode != "none" {
		t.Fatalf("unexpected split/txmode: %+v", files)
	}
}

func TestLoadMigrationsChecksum(t *testing.T) {
	base := map[string]string{
		"20260101000001_a.sql": "CREATE TABLE a (id int);",
		"20260101000002_b.sql": "CREATE TABLE b (id int);",
	}
	cases := map[string]struct {
		mutate func(fstest.MapFS)
		want   string
	}{
		"edited": {func(f fstest.MapFS) {
			f["20260101000001_a.sql"] = &fstest.MapFile{Data: []byte("CREATE TABLE a (id bigint);")}
		}, "20260101000001_a.sql was changed"},
		"added": {func(f fstest.MapFS) {
			f["20260101000003_c.sql"] = &fstest.MapFile{Data: []byte("SELECT 1;")}
		}, "20260101000003_c.sql is not in atlas.sum"},
		"added in the middle": {func(f fstest.MapFS) {
			f["20260101000001_aa.sql"] = &fstest.MapFile{Data: []byte("SELECT 1;")}
		}, "20260101000001_aa.sql is not in atlas.sum"},
		"removed": {func(f fstest.MapFS) { delete(f, "20260101000002_b.sql") }, "20260101000002_b.sql is listed in atlas.sum but missing"},
		"no sum":  {func(f fstest.MapFS) { delete(f, "atlas.sum") }, "atlas.sum is missing"},
		"corrupt": {func(f fstest.MapFS) {
			f["atlas.sum"].Data = append([]byte("h1:AAAA\n"), f["atlas.sum"].Data[48:]...)
		}, "atlas.sum is corrupt"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			fsys := migDir(t, base)
			c.mutate(fsys)
			_, err := LoadMigrations(fsys, Postgres)
			if !errors.Is(err, ErrChecksum) || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("err = %v, want %q", err, c.want)
			}
		})
	}
}

func TestMigrateSQLite(t *testing.T) {
	ctx := context.Background()
	db := sqliteDB(t)
	files := map[string]string{
		"20260101000001_users.sql": "CREATE TABLE users (id integer primary key, name text);\nINSERT INTO users (name) VALUES ('a');",
		"20260101000002_posts.sql": "CREATE TABLE posts (id integer primary key);",
	}
	res, err := Migrate(ctx, db, migDir(t, files))
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Applied) != 2 || res.Current != "20260101000002" {
		t.Fatalf("res = %+v", res)
	}
	// Idempotent: a re-run applies nothing and doesn't re-insert.
	res, err = Migrate(ctx, db, migDir(t, files))
	if err != nil || len(res.Applied) != 0 {
		t.Fatalf("re-run: %+v %v", res, err)
	}
	if n := count(t, db, "SELECT count(*) FROM users"); n != 1 {
		t.Fatalf("users = %d", n)
	}
	if n := count(t, db, "SELECT count(*) FROM atlas_schema_revisions WHERE type = 2 AND applied = total"); n != 2 {
		t.Fatalf("revisions = %d", n)
	}

	// A failing file stops the run, and nothing of it is committed.
	files["20260101000003_bad.sql"] = "CREATE TABLE half (id int);\nINSERT INTO nope VALUES (1);"
	files["20260101000004_after.sql"] = "CREATE TABLE after_bad (id int);"
	res, err = Migrate(ctx, db, migDir(t, files))
	var me *MigrationError
	if !errors.As(err, &me) || me.File != "20260101000003_bad.sql" || me.Index != 2 || !strings.Contains(me.Statement, "nope") {
		t.Fatalf("err = %v", err)
	}
	if len(res.Applied) != 0 {
		t.Fatalf("applied = %+v", res.Applied)
	}
	if n := count(t, db, "SELECT count(*) FROM sqlite_master WHERE name IN ('half', 'after_bad')"); n != 0 {
		t.Fatalf("failed file left %d tables", n)
	}
	if n := count(t, db, "SELECT count(*) FROM atlas_schema_revisions"); n != 2 {
		t.Fatalf("revisions after failure = %d", n)
	}

	// Fixed, it applies.
	files["20260101000003_bad.sql"] = "CREATE TABLE half (id int);"
	if res, err = Migrate(ctx, db, migDir(t, files)); err != nil || len(res.Applied) != 2 {
		t.Fatalf("after fix: %+v %v", res, err)
	}

	// Out of order: an older, never-applied file is refused.
	// (version 202601010000025 sorts between 2 and 3)
	files["202601010000025_late.sql"] = "CREATE TABLE late (id int);"
	if _, err := Migrate(ctx, db, migDir(t, files)); !errors.Is(err, ErrOutOfOrder) {
		t.Fatalf("out of order err = %v", err)
	}
	delete(files, "202601010000025_late.sql")

	// Missing: an applied version whose file is gone.
	delete(files, "20260101000004_after.sql")
	st, err := MigrationStatus(ctx, db, migDir(t, files))
	if err != nil || len(st.Missing) != 1 || st.Missing[0].Version != "20260101000004" {
		t.Fatalf("status = %+v %v", st, err)
	}
}

func TestMigrateDirtyAndBaselineSQLite(t *testing.T) {
	ctx := context.Background()
	db := sqliteDB(t)
	files := map[string]string{
		"20260101000001_a.sql": "CREATE TABLE a (id int);",
		"20260101000002_b.sql": "CREATE TABLE b (id int);",
		"20260101000003_c.sql": "CREATE TABLE c (id int);",
	}
	// The database has a and b, created without history.
	if _, err := db.Exec("CREATE TABLE a (id int); CREATE TABLE b (id int);"); err != nil {
		t.Fatal(err)
	}
	if _, err := Migrate(ctx, db, migDir(t, files)); !errors.Is(err, ErrDirtyDatabase) {
		t.Fatalf("dirty err = %v", err)
	}
	if err := Baseline(ctx, db, migDir(t, files), "20260101000009"); !errors.Is(err, ErrBaseline) {
		t.Fatalf("unknown baseline err = %v", err)
	}
	if err := Baseline(ctx, db, migDir(t, files), "20260101000002"); err != nil {
		t.Fatal(err)
	}
	if err := Baseline(ctx, db, migDir(t, files), "20260101000002"); !errors.Is(err, ErrBaseline) {
		t.Fatalf("second baseline err = %v", err)
	}
	st, err := MigrationStatus(ctx, db, migDir(t, files))
	if err != nil || st.Baseline != "20260101000002" || len(st.Pending) != 1 || st.Pending[0].Version != "20260101000003" {
		t.Fatalf("status = %+v %v", st, err)
	}
	res, err := Migrate(ctx, db, migDir(t, files))
	if err != nil || len(res.Applied) != 1 || res.Applied[0].Version != "20260101000003" {
		t.Fatalf("migrate after baseline: %+v %v", res, err)
	}
	// Baseline row looks like Atlas's: type 1, nothing applied, no hash.
	var typ, applied, total int
	var hash string
	if err := db.QueryRow("SELECT type, applied, total, hash FROM atlas_schema_revisions WHERE version = '20260101000002'").
		Scan(&typ, &applied, &total, &hash); err != nil || typ != 1 || applied != 0 || total != 0 || hash != "" {
		t.Fatalf("baseline row = %d %d %d %q %v", typ, applied, total, hash, err)
	}
}

func TestMigrateEmptyDirectory(t *testing.T) {
	res, err := Migrate(context.Background(), sqliteDB(t), fstest.MapFS{})
	if err != nil || len(res.Applied) != 0 {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestMigrateTxModeNoneResumesSQLite(t *testing.T) {
	ctx := context.Background()
	db := sqliteDB(t)
	files := map[string]string{
		"20260101000001_a.sql": "-- atlas:txmode none\nCREATE TABLE a (id int);\nINSERT INTO nope VALUES (1);\nCREATE TABLE c (id int);",
	}
	if _, err := Migrate(ctx, db, migDir(t, files)); err == nil {
		t.Fatal("expected failure")
	}
	// Outside a transaction the first statement stays, and the revision
	// records how far it got.
	st, err := MigrationStatus(ctx, db, migDir(t, files))
	if err != nil || st.Partial == nil || st.Partial.Applied != 1 || st.Partial.Total != 3 || len(st.Pending) != 1 {
		t.Fatalf("status = %+v %v", st, err)
	}
	// Fixing the failed statement resumes after the applied one.
	files["20260101000001_a.sql"] = "-- atlas:txmode none\nCREATE TABLE a (id int);\nCREATE TABLE b (id int);\nCREATE TABLE c (id int);"
	res, err := Migrate(ctx, db, migDir(t, files))
	if err != nil || len(res.Applied) != 1 {
		t.Fatalf("resume: %+v %v", res, err)
	}
	if n := count(t, db, "SELECT count(*) FROM sqlite_master WHERE name IN ('a', 'b', 'c')"); n != 3 {
		t.Fatalf("tables = %d", n)
	}
	// Changing a statement that already ran is refused.
	db2 := sqliteDB(t)
	files["20260101000001_a.sql"] = "-- atlas:txmode none\nCREATE TABLE a (id int);\nINSERT INTO nope VALUES (1);"
	_, _ = Migrate(ctx, db2, migDir(t, files))
	files["20260101000001_a.sql"] = "-- atlas:txmode none\nCREATE TABLE a2 (id int);\nSELECT 1;"
	if _, err := Migrate(ctx, db2, migDir(t, files)); !errors.Is(err, ErrPartialRevision) {
		t.Fatalf("changed history err = %v", err)
	}
}
