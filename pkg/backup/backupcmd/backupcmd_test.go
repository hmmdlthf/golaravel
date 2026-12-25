package backupcmd

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/backup"
	"github.com/hmmdlthf/golaravel/pkg/storage"
)

func TestCommands(t *testing.T) {
	script := filepath.Join(t.TempDir(), "tools.sh")
	if err := os.WriteFile(script, []byte(`[ "$1" != pg_dump ] || echo PGDMP`), 0o600); err != nil {
		t.Fatal(err)
	}
	files := t.TempDir()
	off := storage.NewMemoryDriver()
	var out bytes.Buffer
	now := time.Now().Add(-48 * time.Hour)
	c := Config{Out: &out, Backup: &backup.Backup{Name: "shop", Database: "shop", Dir: t.TempDir(), Files: []string{files},
		Offsite: off, Command: []string{"sh", script}, Now: func() time.Time { return now }}}

	if err := c.List(nil); !errors.Is(err, backup.ErrNone) {
		t.Fatalf("an empty list: %v", err)
	}
	if err := c.Run([]string{"-local", "-database-only"}); err != nil {
		t.Fatal(err)
	}
	if l, _ := off.List(""); len(l) != 0 || strings.Contains(out.String(), "files:") || strings.Contains(out.String(), "WARNING") {
		t.Fatalf("a local backup of the database: %v %s", l, &out)
	}
	if err := c.List([]string{"-max-age", "26h"}); err == nil {
		t.Fatal("a backup of two days ago is new enough")
	}
	now = time.Now()
	if err := c.Run(nil); err != nil {
		t.Fatal(err)
	}
	if l, _ := off.List(""); len(l) != 2 || !strings.Contains(out.String(), "copied off the server") {
		t.Fatalf("a full backup: %v %s", l, &out)
	}
	if err := c.List([]string{"-max-age", "26h"}); err != nil {
		t.Fatal(err)
	}
}
