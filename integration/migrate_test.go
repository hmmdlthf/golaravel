package integration

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"ariga.io/atlas/sql/migrate"

	"github.com/golaravel/golaravel/pkg/database"
)

// pgDatabase creates an empty Postgres database for one test and drops it
// afterwards. It returns the connection and its URL.
func pgDatabase(t *testing.T) (*sql.DB, string) {
	t.Helper()
	dsn := os.Getenv("GOLARAVEL_TEST_POSTGRES_DSN")
	if dsn == "" {
		if required() {
			t.Fatal("GOLARAVEL_TEST_POSTGRES_DSN is required (GOLARAVEL_INTEGRATION_REQUIRED=1)")
		}
		t.Skip("GOLARAVEL_TEST_POSTGRES_DSN not set")
	}
	admin, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer admin.Close()
	name := "golaravel_mig_" + suffix()
	if _, err := admin.Exec("CREATE DATABASE " + name); err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + name
	db, err := sql.Open("pgx", u.String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		db.Close()
		if a, err := sql.Open("pgx", dsn); err == nil {
			_, _ = a.Exec("DROP DATABASE IF EXISTS " + name + " WITH (FORCE)")
			a.Close()
		}
	})
	return db, u.String()
}

func openPG(t *testing.T, dsn string) *sql.DB {
	t.Helper()
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

// fixture loads testdata/migrations into a MapFS, adds extra files and
// re-hashes atlas.sum (as `atlas migrate hash` would).
func fixture(t *testing.T, extra map[string]string) fstest.MapFS {
	t.Helper()
	fsys := fstest.MapFS{}
	paths, _ := filepath.Glob("testdata/migrations/*.sql")
	for _, p := range paths {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		fsys[filepath.Base(p)] = &fstest.MapFile{Data: b}
	}
	for n, c := range extra {
		fsys[n] = &fstest.MapFile{Data: []byte(c)}
	}
	names := make([]string, 0, len(fsys))
	for n := range fsys {
		names = append(names, n)
	}
	sort.Strings(names)
	var files []migrate.File
	for _, n := range names {
		files = append(files, migrate.NewLocalFile(n, fsys[n].Data))
	}
	sum, err := migrate.NewHashFile(files)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := sum.MarshalText()
	fsys["atlas.sum"] = &fstest.MapFile{Data: b}
	return fsys
}

func scalar[T any](t *testing.T, db *sql.DB, q string, args ...any) T {
	t.Helper()
	var v T
	if err := db.QueryRow(q, args...).Scan(&v); err != nil {
		t.Fatalf("%s: %v", q, err)
	}
	return v
}

const revTable = "atlas_schema_revisions.atlas_schema_revisions"

func TestMigratePostgres(t *testing.T) {
	ctx := context.Background()
	db, _ := pgDatabase(t)
	dir := os.DirFS("testdata/migrations")

	res, err := database.Migrate(ctx, db, dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Applied) != 3 || res.Current != "20260101000300" {
		t.Fatalf("res = %+v", res)
	}
	if got := scalar[int](t, db, "SELECT shop.add(2, 3)"); got != 5 {
		t.Fatalf("shop.add = %d", got)
	}
	if got := scalar[string](t, db, "SELECT name FROM shop.product_names"); got != "it's" {
		t.Fatalf("view = %q", got)
	}
	// Statement counts match Atlas's lexer (2, 3, 3) and rows are complete.
	if got := scalar[string](t, db, "SELECT string_agg(total::text, ',' ORDER BY version) FROM "+revTable+
		" WHERE type = 2 AND applied = total AND error = '' AND partial_hashes = 'null'::jsonb AND hash <> ''"); got != "2,3,3" {
		t.Fatalf("revision totals = %q", got)
	}

	// Idempotent re-run.
	res, err = database.Migrate(ctx, db, dir)
	if err != nil || len(res.Applied) != 0 || res.Current != "20260101000300" {
		t.Fatalf("re-run: %+v %v", res, err)
	}
	if got := scalar[int](t, db, "SELECT count(*) FROM shop.products"); got != 1 {
		t.Fatalf("products = %d", got)
	}
	st, err := database.MigrationStatus(ctx, db, dir)
	if err != nil || len(st.Pending) != 0 || len(st.Revisions) != 3 || len(st.Missing) != 0 {
		t.Fatalf("status = %+v %v", st, err)
	}
}

func TestMigratePostgresFailingFileCommitsNothing(t *testing.T) {
	ctx := context.Background()
	db, _ := pgDatabase(t)
	fsys := fixture(t, map[string]string{
		"20260101000400_bad.sql":  "CREATE TABLE shop.half (id int);\nINSERT INTO shop.products (name) VALUES ('x');\nSELECT 1/0;\n",
		"20260101000500_next.sql": "CREATE TABLE shop.next (id int);\n",
	})
	res, err := database.Migrate(ctx, db, fsys)
	var me *database.MigrationError
	if !errors.As(err, &me) || me.File != "20260101000400_bad.sql" || me.Index != 3 || !strings.Contains(me.Statement, "1/0") {
		t.Fatalf("err = %v", err)
	}
	if len(res.Applied) != 3 {
		t.Fatalf("applied before failure = %d", len(res.Applied))
	}
	if got := scalar[int](t, db, "SELECT count(*) FROM pg_tables WHERE schemaname = 'shop' AND tablename IN ('half', 'next')"); got != 0 {
		t.Fatalf("failed file left %d tables", got)
	}
	if got := scalar[int](t, db, "SELECT count(*) FROM shop.products"); got != 1 {
		t.Fatalf("failed file's insert was committed: %d products", got)
	}
	if got := scalar[int](t, db, "SELECT count(*) FROM "+revTable); got != 3 {
		t.Fatalf("revisions = %d", got)
	}
}

func TestMigratePostgresChecksumMismatch(t *testing.T) {
	ctx := context.Background()
	db, _ := pgDatabase(t)
	fsys := fixture(t, nil)
	fsys["20260101000200_products.sql"].Data = append([]byte("-- edited\n"), fsys["20260101000200_products.sql"].Data...)
	_, err := database.Migrate(ctx, db, fsys)
	if !errors.Is(err, database.ErrChecksum) || !strings.Contains(err.Error(), "20260101000200_products.sql was changed") {
		t.Fatalf("err = %v", err)
	}
	if got := scalar[int](t, db, "SELECT count(*) FROM pg_namespace WHERE nspname IN ('shop', 'atlas_schema_revisions')"); got != 0 {
		t.Fatalf("something ran despite the mismatch")
	}
}

func TestMigratePostgresConcurrentRunners(t *testing.T) {
	ctx := context.Background()
	_, dsn := pgDatabase(t)
	fsys := fixture(t, map[string]string{
		// Slow, and not idempotent: a second run would fail or double-insert.
		"20260101000050_runs.sql":  "CREATE TABLE runs (n int);\nSELECT pg_sleep(0.3);\n",
		"20260101000400_count.sql": "INSERT INTO runs VALUES (1);\nSELECT pg_sleep(0.2);\n",
	})
	const n = 6
	var wg sync.WaitGroup
	errs := make([]error, n)
	applied := make([]int, n)
	for i := range n {
		db := openPG(t, dsn)
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := database.Migrate(ctx, db, fsys)
			errs[i] = err
			if res != nil {
				applied[i] = len(res.Applied)
			}
		}()
	}
	wg.Wait()
	total := 0
	for i := range n {
		if errs[i] != nil {
			t.Fatalf("runner %d: %v", i, errs[i])
		}
		total += applied[i]
	}
	if total != 5 {
		t.Fatalf("files applied across runners = %d, want 5 (each once)", total)
	}
	db := openPG(t, dsn)
	if got := scalar[int](t, db, "SELECT count(*) FROM runs"); got != 1 {
		t.Fatalf("runs = %d", got)
	}
}

func TestMigratePostgresBaseline(t *testing.T) {
	ctx := context.Background()
	db, _ := pgDatabase(t)
	dir := os.DirFS("testdata/migrations")
	// Production-like: the first two files were run by hand, no history.
	for _, f := range []string{"20260101000100_schemas.sql", "20260101000200_products.sql"} {
		b, _ := os.ReadFile("testdata/migrations/" + f)
		if _, err := db.Exec(string(b)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := database.Migrate(ctx, db, dir); !errors.Is(err, database.ErrDirtyDatabase) {
		t.Fatalf("dirty err = %v", err)
	}
	if err := database.Baseline(ctx, db, dir, "20990101000000"); !errors.Is(err, database.ErrBaseline) {
		t.Fatalf("unknown version err = %v", err)
	}
	if err := database.Baseline(ctx, db, dir, "20260101000200"); err != nil {
		t.Fatal(err)
	}
	if err := database.Baseline(ctx, db, dir, "20260101000200"); !errors.Is(err, database.ErrBaseline) {
		t.Fatalf("repeat baseline err = %v", err)
	}
	res, err := database.Migrate(ctx, db, dir)
	if err != nil || len(res.Applied) != 1 || res.Applied[0].Version != "20260101000300" {
		t.Fatalf("after baseline: %+v %v", res, err)
	}
	st, err := database.MigrationStatus(ctx, db, dir)
	if err != nil || st.Baseline != "20260101000200" || len(st.Pending) != 0 {
		t.Fatalf("status = %+v %v", st, err)
	}
}

// atlasBin finds the atlas CLI for the interop tests; they skip without it.
func atlasBin(t *testing.T) string {
	if p, err := exec.LookPath("atlas"); err == nil {
		return p
	}
	if home, err := os.UserHomeDir(); err == nil {
		if p := filepath.Join(home, ".local", "bin", "atlas"); fileExists(p) {
			return p
		}
	}
	t.Skip("atlas CLI not installed: skipping interop check")
	return ""
}

func fileExists(p string) bool { _, err := os.Stat(p); return err == nil }

func atlas(t *testing.T, args ...string) string {
	t.Helper()
	out, err := exec.Command(atlasBin(t), args...).CombinedOutput()
	if err != nil {
		t.Fatalf("atlas %v: %v\n%s", args, err, out)
	}
	return string(out)
}

func withSSL(dsn string) string {
	if strings.Contains(dsn, "sslmode=") {
		return dsn
	}
	if strings.Contains(dsn, "?") {
		return dsn + "&sslmode=disable"
	}
	return dsn + "?sslmode=disable"
}

// TestMigrateAtlasInterop checks both directions against the atlas CLI.
// GOLARAVEL_TEST_MIGRATIONS_DIR points it at a real project's directory.
func TestMigrateAtlasInterop(t *testing.T) {
	ctx := context.Background()
	atlasBin(t)
	dirPath, _ := filepath.Abs("testdata/migrations")
	if d := os.Getenv("GOLARAVEL_TEST_MIGRATIONS_DIR"); d != "" {
		dirPath = d
	}
	dir := os.DirFS(dirPath)
	files, err := database.LoadMigrations(dir, database.Postgres)
	if err != nil {
		t.Fatal(err)
	}

	// Native apply, then atlas agrees nothing is pending.
	db, dsn := pgDatabase(t)
	if _, err := database.Migrate(ctx, db, dir); err != nil {
		t.Fatal(err)
	}
	out := atlas(t, "migrate", "status", "--dir", "file://"+dirPath, "--url", withSSL(dsn))
	if !strings.Contains(out, "Migration Status: OK") || !strings.Contains(out, "Executed Files:  "+strconv.Itoa(len(files))) {
		t.Fatalf("atlas status after native apply:\n%s", out)
	}
	out = atlas(t, "migrate", "apply", "--dir", "file://"+dirPath, "--url", withSSL(dsn))
	if !strings.Contains(out, "No migration files to execute") {
		t.Fatalf("atlas apply after native apply:\n%s", out)
	}

	// Atlas apply, then the native runner agrees.
	db2, dsn2 := pgDatabase(t)
	atlas(t, "migrate", "apply", "--dir", "file://"+dirPath, "--url", withSSL(dsn2))
	st, err := database.MigrationStatus(ctx, db2, dir)
	if err != nil || len(st.Pending) != 0 || len(st.Revisions) != len(files) || len(st.Missing) != 0 {
		t.Fatalf("native status after atlas apply: %+v %v", st, err)
	}
	if res, err := database.Migrate(ctx, db2, dir); err != nil || len(res.Applied) != 0 {
		t.Fatalf("native migrate after atlas apply: %+v %v", res, err)
	}
	// Same statement counts and hashes as Atlas recorded.
	q := "SELECT string_agg(version || ':' || total || ':' || hash, ',' ORDER BY version) FROM " + revTable
	if a, b := scalar[string](t, db, q), scalar[string](t, db2, q); a != b {
		t.Fatalf("revision rows differ:\nnative %s\natlas  %s", a, b)
	}

	// Native baseline, then atlas applies the rest.
	if len(files) >= 2 {
		db3, dsn3 := pgDatabase(t)
		base := files[len(files)/2-1]
		atlas(t, "migrate", "apply", "--dir", "file://"+dirPath, "--url", withSSL(dsn3), strconv.Itoa(len(files)/2))
		if _, err := db3.Exec("DROP SCHEMA atlas_schema_revisions CASCADE"); err != nil {
			t.Fatal(err)
		}
		if err := database.Baseline(ctx, db3, dir, base.Version); err != nil {
			t.Fatal(err)
		}
		out = atlas(t, "migrate", "status", "--dir", "file://"+dirPath, "--url", withSSL(dsn3))
		if !strings.Contains(out, "Current Version: "+base.Version) || !strings.Contains(out, "Pending Files:   "+strconv.Itoa(len(files)-len(files)/2)) {
			t.Fatalf("atlas status after native baseline:\n%s", out)
		}
		atlas(t, "migrate", "apply", "--dir", "file://"+dirPath, "--url", withSSL(dsn3))
		if st, err := database.MigrationStatus(ctx, db3, dir); err != nil || len(st.Pending) != 0 {
			t.Fatalf("native status after atlas finished: %+v %v", st, err)
		}
	}
}
