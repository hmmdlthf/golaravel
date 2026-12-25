package backup

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/storage"
)

// fake stands in for PostgreSQL's tools: pg_dump prints FAKE_DUMP, and
// pg_restore refuses anything that doesn't start with PGDMP.
func fake(t *testing.T, dump string) []string {
	t.Helper()
	script := filepath.Join(t.TempDir(), "tools.sh")
	body := `case "$1" in
pg_dump) printf '%s' "$FAKE_DUMP" ;;
pg_restore) read -r head; case "$head" in PGDMP*) ;; *) echo "not a dump" >&2; exit 1 ;; esac ;;
psql) for a; do case "$a" in --command=SELECT*) echo "${FAKE_COUNT:-0}" ;; --command=*) echo "$a" >> "$FAKE_LOG" ;; esac; done ;;
esac
`
	if err := os.WriteFile(script, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_DUMP", dump)
	t.Setenv("FAKE_LOG", filepath.Join(t.TempDir(), "log"))
	return []string{"sh", script}
}

func TestRunCopiesDatabaseAndFiles(t *testing.T) {
	uploads := filepath.Join(t.TempDir(), "uploads")
	if err := os.MkdirAll(filepath.Join(uploads, "t", "1"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(uploads, "t", "1", "a.txt"), []byte("hello"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/passwd", filepath.Join(uploads, "link")); err != nil {
		t.Fatal(err)
	}
	off := storage.NewMemoryDriver()
	b := &Backup{Name: "shop", Database: "shop", Dir: filepath.Join(t.TempDir(), "backups"), Files: []string{uploads},
		Offsite: off, OffsitePrefix: "db", Command: fake(t, "PGDMP one")}
	res, err := b.Run(context.Background(), "Before v1.2.0!")
	if err != nil {
		t.Fatal(err)
	}
	if !res.Offsite || !strings.HasSuffix(res.Database, "-before-v1.2.0.dump") {
		t.Fatalf("result: %+v", res)
	}
	if i, _ := os.Stat(res.Database); i.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", i.Mode())
	}
	if got, err := off.Get("db/" + filepath.Base(res.Database)); err != nil || string(got) != "PGDMP one" {
		t.Fatalf("off the server: %q %v", got, err)
	}
	f, err := os.Open(res.Files)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	found := map[string]string{}
	for tr := tar.NewReader(gz); ; {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		data, _ := io.ReadAll(tr)
		found[h.Name] = string(data)
	}
	if found["uploads/t/1/a.txt"] != "hello" {
		t.Fatalf("files: %v", found)
	}
	if _, ok := found["uploads/link"]; ok {
		t.Fatal("a link was packed")
	}
}

// A dump that can't be read back is no backup: nothing is left behind.
func TestRunRefusesABrokenDump(t *testing.T) {
	b := &Backup{Name: "shop", Database: "shop", Dir: t.TempDir(), Command: fake(t, "rubbish")}
	if _, err := b.Run(context.Background(), ""); err == nil || !strings.Contains(err.Error(), "not a dump") {
		t.Fatalf("err = %v", err)
	}
	if left, _ := os.ReadDir(b.Dir); len(left) != 0 {
		t.Fatalf("left behind: %v", left)
	}
}

type brokenDriver struct{ storage.Driver }

func (brokenDriver) PutReader(string, io.Reader) error { return errors.New("no connection") }

func TestRunKeepsTheLocalBackupWhenTheCopyFails(t *testing.T) {
	b := &Backup{Name: "shop", Database: "shop", Dir: t.TempDir(), Offsite: brokenDriver{}, Command: fake(t, "PGDMP")}
	res, err := b.Run(context.Background(), "")
	if err == nil || res == nil || res.Offsite {
		t.Fatalf("%+v %v", res, err)
	}
	if list, _ := b.List(); len(list) != 1 {
		t.Fatalf("list: %v", list)
	}
}

func TestPruneKeepsTheNewestAndOtherFiles(t *testing.T) {
	now := time.Date(2026, 12, 25, 2, 0, 0, 0, time.UTC)
	off := storage.NewMemoryDriver()
	b := &Backup{Name: "shop", Database: "shop", Dir: t.TempDir(), Offsite: off, OffsitePrefix: "p", KeepDays: 7,
		Command: fake(t, "PGDMP"), Now: func() time.Time { return now }}
	put := func(name string) {
		if err := os.WriteFile(filepath.Join(b.Dir, name), []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := off.Put("p/"+name, []byte("x")); err != nil {
			t.Fatal(err)
		}
	}
	put("shop-20261101T020000Z.dump")       // too old for both
	put("shop-20261210T020000Z.dump")       // too old here, kept there
	put("shop-20261211T020000Z.dump")       // too old here, but among the newest three
	put("shop-20261220T020000Z.dump")       // recent
	put("shop-eu-20261101T020000Z.dump")    // another backup's
	put("shop-20261101T020000Z.dump.notes") // not a backup
	if _, err := b.Run(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	here := func(n string) bool { _, err := os.Stat(filepath.Join(b.Dir, n)); return err == nil }
	for name, want := range map[string][2]bool{
		"shop-20261101T020000Z.dump":       {false, false},
		"shop-20261210T020000Z.dump":       {false, true},
		"shop-20261211T020000Z.dump":       {true, true},
		"shop-20261220T020000Z.dump":       {true, true},
		"shop-20261225T020000Z.dump":       {true, true},
		"shop-eu-20261101T020000Z.dump":    {true, true},
		"shop-20261101T020000Z.dump.notes": {true, true},
	} {
		if got := [2]bool{here(name), off.Exists("p/" + name)}; got != want {
			t.Errorf("%s: here and there %v, want %v", name, got, want)
		}
	}
}

func TestCheckDropsTheTestDatabase(t *testing.T) {
	b := &Backup{Name: "shop", Database: "host=/tmp dbname=shop", Dir: t.TempDir(), Command: fake(t, "PGDMP")}
	if _, _, err := b.Check(context.Background(), "SELECT 1"); !errors.Is(err, ErrNone) {
		t.Fatalf("no backup: %v", err)
	}
	if _, err := b.Run(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	if _, _, err := b.Check(context.Background(), "SELECT COUNT(*) FROM users"); err == nil {
		t.Fatal("an empty database passed")
	}
	t.Setenv("FAKE_COUNT", "12")
	if _, n, err := b.Check(context.Background(), "SELECT COUNT(*) FROM users"); err != nil || n != "12" {
		t.Fatalf("%q %v", n, err)
	}
	log, _ := os.ReadFile(os.Getenv("FAKE_LOG"))
	if c, d := strings.Count(string(log), "CREATE DATABASE"), strings.Count(string(log), "DROP DATABASE"); c != 2 || d != 2 {
		t.Fatalf("created %d, dropped %d", c, d)
	}
}

func TestWithDatabase(t *testing.T) {
	for in, want := range map[string]string{
		"postgres://u:p@h:5432/shop?sslmode=disable": "postgres://u:p@h:5432/x?sslmode=disable",
		"host=/run dbname=shop":                      "host=/run dbname=shop dbname=x",
		"shop":                                       "x",
	} {
		if got, err := withDatabase(in, "x"); err != nil || got != want {
			t.Errorf("%s: %q %v", in, got, err)
		}
	}
}

// BACKUP_TEST_DB is a real PostgreSQL database with at least one table.
func TestRealPostgres(t *testing.T) {
	db := os.Getenv("BACKUP_TEST_DB")
	if db == "" {
		t.Skip("BACKUP_TEST_DB is not set")
	}
	b := &Backup{Name: "real", Database: db, Dir: t.TempDir(), Command: strings.Fields(os.Getenv("BACKUP_TEST_COMMAND"))}
	if _, err := b.Run(context.Background(), ""); err != nil {
		t.Fatal(err)
	}
	_, n, err := b.Check(context.Background(), "SELECT COUNT(*) FROM information_schema.tables WHERE table_schema NOT IN ('pg_catalog', 'information_schema')")
	if err != nil {
		t.Fatal(err)
	}
	t.Log("tables restored:", n)
}
