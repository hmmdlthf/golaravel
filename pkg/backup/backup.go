// Package backup copies a PostgreSQL database and folders of files to a
// local folder and, when a storage driver is given, to a place off the
// server. It runs PostgreSQL's own tools (pg_dump, pg_restore, psql,
// createdb, dropdb), which must be at least as new as the server.
//
//	b := &backup.Backup{
//		Name: "shop", Database: "host=/var/run/postgresql dbname=shop",
//		Dir: "/var/backups/shop", Files: []string{"/var/lib/shop/storage"},
//		Offsite: s3, // any storage.Driver
//	}
//	res, err := b.Run(ctx, "")
//
// A backup counts only once it was read back (pg_restore --list), and Check
// restores the newest one into a database of its own to prove that it works.
package backup

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/storage"
)

// The endings of a backup's two files.
const (
	databaseExt = ".dump"
	filesExt    = ".files.tar.gz"
	stampLayout = "20060102T150405Z"
)

// KeepAtLeast is how many backups of each kind are kept however old they
// are, so a job that stopped weeks ago never prunes the last good ones.
const KeepAtLeast = 3

// ErrNone: there is no backup yet.
var ErrNone = errors.New("backup: there is no backup yet")

// Backup says what is copied and where to.
type Backup struct {
	// Name starts every file name: lowercase letters, digits and hyphens.
	Name string
	// Database is a connection string or URL for PostgreSQL's tools. A
	// password in it can be seen in the process list: use a local socket, or
	// ~/.pgpass.
	Database string
	// Files are folders packed with the database (uploads). Optional. A
	// folder that is missing is an error.
	Files []string
	// Dir is the local folder. It is made with access for its owner only.
	Dir string
	// Offsite also receives every backup, under OffsitePrefix. Optional, but
	// without it a lost server loses the backups too.
	Offsite       storage.Driver
	OffsitePrefix string
	// KeepDays and KeepOffsiteDays remove older backups (default 7 and 30).
	KeepDays, KeepOffsiteDays int
	// Command goes in front of every PostgreSQL tool, to run it as the
	// database's owner: []string{"runuser", "-u", "postgres", "--"}.
	Command []string
	// Now is time.Now, for tests.
	Now func() time.Time
}

// Result is a finished backup.
type Result struct {
	Database, Files         string // local paths; Files is empty without folders
	DatabaseSize, FilesSize int64
	Offsite                 bool // copied off the server
	Removed                 int  // old backups removed, here and off the server
}

// Entry is one stored backup of a database.
type Entry struct {
	Name string // the file name
	Path string // the local path
	Time time.Time
	Size int64
}

var nameRe = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
var labelRe = regexp.MustCompile(`[^a-z0-9.]+`)

func (b *Backup) now() time.Time {
	if b.Now != nil {
		return b.Now().UTC()
	}
	return time.Now().UTC()
}

func (b *Backup) check() error {
	switch {
	case !nameRe.MatchString(b.Name):
		return fmt.Errorf("backup: name %q: use lowercase letters, digits and hyphens", b.Name)
	case b.Database == "":
		return errors.New("backup: no database")
	case b.Dir == "":
		return errors.New("backup: no folder")
	}
	return nil
}

func (b *Backup) tool(ctx context.Context, name string, args ...string) *exec.Cmd {
	full := append(append([]string{}, b.Command...), name)
	full = append(full, args...)
	cmd := exec.CommandContext(ctx, full[0], full[1:]...)
	cmd.Dir = os.TempDir() // a folder every user can enter
	return cmd
}

func run(cmd *exec.Cmd, what string) error {
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if len(msg) > 2000 {
			msg = msg[:2000]
		}
		return fmt.Errorf("backup: %s: %w: %s", what, err, msg)
	}
	return nil
}

// Run makes a backup, copies it off the server and removes old ones. label
// is added to the file names ("before v1.2.0"); it can be empty. With an
// error from Offsite the local backup is kept, and the result says so.
func (b *Backup) Run(ctx context.Context, label string) (*Result, error) {
	if err := b.check(); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(b.Dir, 0o700); err != nil {
		return nil, fmt.Errorf("backup: %w", err)
	}
	base := b.Name + "-" + b.now().Format(stampLayout)
	if l := strings.Trim(labelRe.ReplaceAllString(strings.ToLower(label), "-"), "-."); l != "" {
		base += "-" + l
	}
	res := &Result{Database: filepath.Join(b.Dir, base+databaseExt)}

	err := b.write(res.Database, func(w io.Writer) error {
		cmd := b.tool(ctx, "pg_dump", "--format=custom", "--dbname="+b.Database)
		cmd.Stdout = w
		return run(cmd, "pg_dump")
	}, func(tmp string) error { return b.readable(ctx, tmp) })
	if err != nil {
		return nil, err
	}
	if len(b.Files) > 0 {
		res.Files = filepath.Join(b.Dir, base+filesExt)
		if err := b.write(res.Files, func(w io.Writer) error { return pack(ctx, w, b.Files) }, nil); err != nil {
			return nil, err
		}
	}
	res.DatabaseSize, res.FilesSize = size(res.Database), size(res.Files)

	if b.Offsite != nil {
		for _, f := range []string{res.Database, res.Files} {
			if f == "" {
				continue
			}
			if err := b.upload(f); err != nil {
				return res, fmt.Errorf("backup: the backup is at %s, but copying it off the server failed: %w", res.Database, err)
			}
		}
		res.Offsite = true
	}
	res.Removed, err = b.prune()
	return res, err
}

// write makes a file under a temporary name and gives it its own name only
// once it is complete, checked and on the disk.
func (b *Backup) write(name string, fill func(io.Writer) error, verify func(tmp string) error) (err error) {
	tmp := name + ".partial"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("backup: %w", err)
	}
	defer func() {
		if err != nil {
			_ = f.Close()
			_ = os.Remove(tmp)
		}
	}()
	if err = fill(f); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return fmt.Errorf("backup: %w", err)
	}
	if err = f.Close(); err != nil {
		return fmt.Errorf("backup: %w", err)
	}
	if verify != nil {
		if err = verify(tmp); err != nil {
			return err
		}
	}
	if err = os.Rename(tmp, name); err != nil {
		return fmt.Errorf("backup: %w", err)
	}
	return nil
}

// readable reads the table of contents of a dump.
func (b *Backup) readable(ctx context.Context, file string) error {
	f, err := os.Open(file)
	if err != nil {
		return fmt.Errorf("backup: %w", err)
	}
	defer f.Close()
	cmd := b.tool(ctx, "pg_restore", "--list")
	cmd.Stdin = f
	return run(cmd, "reading the backup back")
}

func (b *Backup) upload(file string) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	key := path.Join(b.OffsitePrefix, filepath.Base(file))
	if err := b.Offsite.PutReader(key, f); err != nil {
		return err
	}
	n, err := b.Offsite.Size(key)
	if err != nil {
		return err
	}
	if want := size(file); n != want {
		return fmt.Errorf("%s has %d bytes there and %d here", key, n, want)
	}
	return nil
}

// pack writes folders as a .tar.gz, each under its own name.
func pack(ctx context.Context, w io.Writer, folders []string) error {
	gz := gzip.NewWriter(w)
	tw := tar.NewWriter(gz)
	for _, dir := range folders {
		root := filepath.Dir(filepath.Clean(dir))
		err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				if p != dir && errors.Is(err, fs.ErrNotExist) {
					return nil // deleted while we walk
				}
				return err
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			return packOne(tw, root, p, d)
		})
		if err != nil {
			return fmt.Errorf("backup: files: %w", err)
		}
	}
	if err := tw.Close(); err != nil {
		return fmt.Errorf("backup: files: %w", err)
	}
	if err := gz.Close(); err != nil {
		return fmt.Errorf("backup: files: %w", err)
	}
	return nil
}

func packOne(tw *tar.Writer, root, p string, d fs.DirEntry) error {
	if !d.IsDir() && !d.Type().IsRegular() {
		return nil // no links, sockets or devices
	}
	rel, err := filepath.Rel(root, p)
	if err != nil {
		return err
	}
	var f *os.File
	var info fs.FileInfo
	if d.IsDir() {
		info, err = d.Info()
	} else if f, err = os.Open(p); err == nil {
		defer f.Close()
		info, err = f.Stat()
	}
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	h, err := tar.FileInfoHeader(info, "")
	if err != nil {
		return err
	}
	h.Name = filepath.ToSlash(rel)
	if d.IsDir() {
		h.Name += "/"
	}
	if err := tw.WriteHeader(h); err != nil {
		return err
	}
	if f == nil {
		return nil
	}
	_, err = io.CopyN(tw, f, h.Size)
	if errors.Is(err, io.EOF) {
		return fmt.Errorf("%s became shorter while it was read", p)
	}
	return err
}

func size(file string) int64 {
	if file == "" {
		return 0
	}
	if i, err := os.Stat(file); err == nil {
		return i.Size()
	}
	return 0
}

// parse reads a backup's time and kind from its file name; ok is false for
// any other file, which is never touched.
func (b *Backup) parse(name string) (t time.Time, kind string, ok bool) {
	switch {
	case strings.HasSuffix(name, databaseExt):
		kind = databaseExt
	case strings.HasSuffix(name, filesExt):
		kind = filesExt
	default:
		return t, "", false
	}
	rest, found := strings.CutPrefix(strings.TrimSuffix(name, kind), b.Name+"-")
	if !found || len(rest) < len(stampLayout) || (len(rest) > len(stampLayout) && rest[len(stampLayout)] != '-') {
		return t, "", false
	}
	t, err := time.Parse(stampLayout, rest[:len(stampLayout)])
	return t, kind, err == nil
}

// old picks the names to remove: older than days, except the newest
// KeepAtLeast of each kind.
func (b *Backup) old(names []string, days int) []string {
	type item struct {
		name string
		t    time.Time
	}
	byKind := map[string][]item{}
	for _, n := range names {
		if t, kind, ok := b.parse(n); ok {
			byKind[kind] = append(byKind[kind], item{n, t})
		}
	}
	limit := b.now().AddDate(0, 0, -days)
	var out []string
	for _, items := range byKind {
		sort.Slice(items, func(i, j int) bool { return items[i].t.After(items[j].t) })
		for i, it := range items {
			if i >= KeepAtLeast && it.t.Before(limit) {
				out = append(out, it.name)
			}
		}
	}
	return out
}

func orDefault(n, def int) int {
	if n <= 0 {
		return def
	}
	return n
}

func (b *Backup) prune() (int, error) {
	entries, err := os.ReadDir(b.Dir)
	if err != nil {
		return 0, fmt.Errorf("backup: %w", err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	removed := 0
	for _, n := range b.old(names, orDefault(b.KeepDays, 7)) {
		if err := os.Remove(filepath.Join(b.Dir, n)); err != nil {
			return removed, fmt.Errorf("backup: removing an old backup: %w", err)
		}
		removed++
	}
	l, ok := b.Offsite.(storage.Lister)
	if !ok {
		return removed, nil
	}
	files, err := l.List(b.OffsitePrefix)
	if err != nil {
		return removed, fmt.Errorf("backup: listing the copies off the server: %w", err)
	}
	keys := map[string]string{}
	names = names[:0]
	for _, f := range files {
		n := path.Base(f.Path)
		keys[n] = f.Path
		names = append(names, n)
	}
	for _, n := range b.old(names, orDefault(b.KeepOffsiteDays, 30)) {
		if err := b.Offsite.Delete(keys[n]); err != nil {
			return removed, fmt.Errorf("backup: removing an old copy: %w", err)
		}
		removed++
	}
	return removed, nil
}

// List returns the local database backups, newest first.
func (b *Backup) List() ([]Entry, error) {
	entries, err := os.ReadDir(b.Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("backup: %w", err)
	}
	var out []Entry
	for _, e := range entries {
		if t, kind, ok := b.parse(e.Name()); ok && kind == databaseExt {
			p := filepath.Join(b.Dir, e.Name())
			out = append(out, Entry{Name: e.Name(), Path: p, Time: t, Size: size(p)})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Time.After(out[j].Time) })
	return out, nil
}

// Check restores the newest local backup into a new database on the same
// server, runs query there (one that returns a number above zero, such as
// "SELECT COUNT(*) FROM users") and drops the database again. It returns
// the backup and the number.
func (b *Backup) Check(ctx context.Context, query string) (e Entry, n string, err error) {
	if err := b.check(); err != nil {
		return e, "", err
	}
	list, err := b.List()
	if err != nil {
		return e, "", err
	}
	if len(list) == 0 {
		return e, "", ErrNone
	}
	e = list[0]
	scratch := strings.ReplaceAll(b.Name, "-", "_") + "_backup_check_" + b.now().Format("20060102150405")
	if err := run(b.tool(ctx, "psql", "--no-psqlrc", "--quiet", "--dbname="+b.Database,
		"--command=CREATE DATABASE "+scratch+" TEMPLATE template0"), "creating the test database"); err != nil {
		return e, "", err
	}
	defer func() {
		// also when ctx has ended: the test database must not stay
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), time.Minute)
		defer cancel()
		if derr := run(b.tool(ctx, "psql", "--no-psqlrc", "--quiet", "--dbname="+b.Database,
			"--command=DROP DATABASE "+scratch+" WITH (FORCE)"), "dropping the test database "+scratch); derr != nil && err == nil {
			err = derr
		}
	}()
	target, err := withDatabase(b.Database, scratch)
	if err != nil {
		return e, "", err
	}
	f, err := os.Open(e.Path)
	if err != nil {
		return e, "", fmt.Errorf("backup: %w", err)
	}
	defer f.Close()
	cmd := b.tool(ctx, "pg_restore", "--exit-on-error", "--dbname="+target)
	cmd.Stdin = f
	if err := run(cmd, "restoring "+e.Name); err != nil {
		return e, "", err
	}
	var out bytes.Buffer
	cmd = b.tool(ctx, "psql", "--no-psqlrc", "--no-align", "--tuples-only", "--set=ON_ERROR_STOP=1", "--dbname="+target, "--command="+query)
	cmd.Stdout = &out
	if err := run(cmd, "checking "+e.Name); err != nil {
		return e, "", err
	}
	n = strings.TrimSpace(out.String())
	if n == "" || n == "0" {
		return e, n, fmt.Errorf("backup: %s was restored, but %q found nothing", e.Name, query)
	}
	return e, n, nil
}
