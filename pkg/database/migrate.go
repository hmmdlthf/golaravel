package database

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"ariga.io/atlas/sql/migrate"
)

// This file is GoLaravel's native migration runner. It applies the versioned
// SQL files of an Atlas migration directory (YYYYMMDDHHMMSS_name.sql plus
// atlas.sum) without the atlas CLI, and keeps its history in Atlas's own
// revision table, so `atlas migrate apply` and Migrate agree on what is
// applied in both directions.
//
// Supported: PostgreSQL (each file in its own transaction, advisory lock for
// the whole run) and SQLite (each file in its own transaction, no lock:
// run one migrator at a time). MySQL is not supported natively.

// RevisionTable is the name of the table Atlas, and so Migrate, records
// applied versions in. On PostgreSQL it lives in its own schema, by default
// also named atlas_schema_revisions.
const RevisionTable = "atlas_schema_revisions"

// DefaultRevisionSchema is the PostgreSQL schema of the revision table when
// MigrateOptions.RevisionSchema is empty, the same default as Atlas.
const DefaultRevisionSchema = "atlas_schema_revisions"

// MigrateOperator is written to the operator_version column of revisions
// the native runner records (Atlas writes "Atlas CLI vX.Y.Z").
var MigrateOperator = "GoLaravel migrate"

// Revision types, as Atlas stores them in the type column.
const (
	RevisionBaseline = 1 // marked applied by a baseline, never executed
	RevisionExecute  = 2 // executed
	RevisionResolved = 4 // marked resolved by `atlas migrate set`
)

// migrateLockName is the advisory lock Atlas takes around `migrate apply`;
// sharing it means the atlas CLI and Migrate never run at the same time.
// Postgres key: fnv32("atlas_migrate_execute") = 2686470616.
const migrateLockName = "atlas_migrate_execute"

var (
	// ErrChecksum reports a migration directory that doesn't match its
	// atlas.sum: a file was edited, added without re-hashing, or removed.
	ErrChecksum = errors.New("migrate: atlas.sum does not match the migration directory")
	// ErrDirtyDatabase reports a first run against a database that already
	// has tables but no migration history. Baseline it first.
	ErrDirtyDatabase = errors.New("migrate: database is not empty and has no migration history")
	// ErrOutOfOrder reports files older than the latest applied version
	// that were never applied (a branch merged an older migration).
	ErrOutOfOrder = errors.New("migrate: migration files were added out of order")
	// ErrPartialRevision reports a migration that was left half-applied
	// (only possible with "atlas:txmode none" files).
	ErrPartialRevision = errors.New("migrate: a migration was only partially applied")
	// ErrBaseline reports a baseline that can't be written: the version is
	// not in the directory, or the database already has history.
	ErrBaseline = errors.New("migrate: baseline")
	// ErrMigrateLocked reports that another migrator held the lock for
	// longer than MigrateOptions.LockTimeout.
	ErrMigrateLocked = errors.New("migrate: another migration is running (lock timeout)")
	// ErrMigrateDialect reports a database the native runner doesn't support.
	ErrMigrateDialect = errors.New("migrate: unsupported database (native migrations support postgres and sqlite)")
)

// MigrateOptions configures Migrate, MigrationStatus and Baseline. The zero
// value works.
type MigrateOptions struct {
	// Dialect of db. Detected from the driver when empty.
	Dialect Dialect
	// RevisionSchema is the PostgreSQL schema holding the revision table.
	// Default "atlas_schema_revisions". When Atlas connects with a
	// search_path (schema-bound URL) it uses that schema instead; set this to
	// the same schema to share its history.
	RevisionSchema string
	// LockTimeout bounds how long Migrate waits for another migrator
	// (another app instance, or the atlas CLI). Default 10 minutes.
	LockTimeout time.Duration
	// AllowDirty lets the first run proceed on a database that already has
	// tables but no revision table. Prefer Baseline.
	AllowDirty bool
	// Log, if set, receives progress lines ("applying 2026..._x.sql").
	Log func(format string, args ...any)
}

// MigrationFile is one versioned file of a migration directory.
type MigrationFile struct {
	Name        string // 20261110000100_create_users.sql
	Version     string // 20261110000100
	Description string // create_users
	Hash        string // its atlas.sum hash
	TxMode      string // "file" (default) or "none" (-- atlas:txmode none)
	Stmts       []string
}

// MigrationRevision is one row of the revision table.
type MigrationRevision struct {
	Version         string
	Description     string
	Type            int // RevisionBaseline, RevisionExecute, RevisionResolved (a bit set)
	Applied         int // statements applied
	Total           int // statements in the file
	ExecutedAt      time.Time
	ExecutionTime   time.Duration
	Error           string
	ErrorStmt       string
	Hash            string
	OperatorVersion string
}

// AppliedMigration is a file Migrate applied.
type AppliedMigration struct {
	MigrationFile
	Duration time.Duration
}

// MigrateResult reports what Migrate did.
type MigrateResult struct {
	Applied []AppliedMigration
	Current string // latest applied version after the run ("" if none)
}

// MigrationState is what MigrationStatus reports.
type MigrationState struct {
	Files      []MigrationFile     // every file in the directory, in order
	Revisions  []MigrationRevision // every row of the revision table, in order
	Current    string              // latest recorded version ("" if none)
	Baseline   string              // baseline version, if the history starts with one
	Pending    []MigrationFile     // files Migrate would apply, in order
	OutOfOrder []MigrationFile     // unapplied files older than Current (Migrate refuses these)
	Missing    []MigrationRevision // recorded versions with no file in the directory
	Partial    *MigrationRevision  // a half-applied revision, if any
}

// MigrationError reports the file and statement that failed. Nothing of
// that file was committed unless it runs with "atlas:txmode none".
type MigrationError struct {
	File      string
	Version   string
	Index     int // 1-based statement number in the file
	Statement string
	Err       error
}

func (e *MigrationError) Error() string {
	stmt := strings.TrimSpace(e.Statement)
	if len(stmt) > 500 {
		stmt = stmt[:500] + " ..."
	}
	return fmt.Sprintf("migrate: %s: statement %d failed: %v\n%s", e.File, e.Index, e.Err, stmt)
}

func (e *MigrationError) Unwrap() error { return e.Err }

var reTxMode = regexp.MustCompile(`(?m)^--\s*atlas:txmode\s+(\w+)`)

// LoadMigrations reads the *.sql files at the root of fsys, verifies them
// against fsys's atlas.sum exactly as Atlas does, and splits each file into
// statements with Atlas's PostgreSQL/SQLite lexer. Files are ordered by
// name, which orders them by version.
func LoadMigrations(fsys fs.FS, dialect Dialect) ([]MigrationFile, error) {
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, fmt.Errorf("migrate: read migration directory: %w", err)
	}
	var files []migrate.File
	for _, e := range entries {
		if e.IsDir() || path.Ext(e.Name()) != ".sql" {
			continue
		}
		b, err := fs.ReadFile(fsys, e.Name())
		if err != nil {
			return nil, fmt.Errorf("migrate: read %s: %w", e.Name(), err)
		}
		files = append(files, migrate.NewLocalFile(e.Name(), b))
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Name() < files[j].Name() })

	sums, err := verifySum(fsys, files)
	if err != nil {
		return nil, err
	}

	out := make([]MigrationFile, 0, len(files))
	seen := map[string]string{}
	for _, f := range files {
		lf := f.(*migrate.LocalFile)
		if len(lf.Directive("checkpoint")) > 0 {
			return nil, fmt.Errorf("migrate: %s: checkpoint files are not supported by the native runner", f.Name())
		}
		v := f.Version()
		if prev, ok := seen[v]; ok {
			return nil, fmt.Errorf("migrate: %s and %s have the same version %s", prev, f.Name(), v)
		}
		seen[v] = f.Name()
		mf := MigrationFile{Name: f.Name(), Version: v, Description: f.Desc(), Hash: sums[f.Name()], TxMode: "file"}
		if m := reTxMode.FindSubmatch(f.Bytes()); m != nil {
			switch mode := string(m[1]); mode {
			case "file", "none":
				mf.TxMode = mode
			default:
				return nil, fmt.Errorf("migrate: %s: unsupported atlas:txmode %q (use file or none)", f.Name(), mode)
			}
		}
		stmts, err := scanStmts(dialect, string(f.Bytes()))
		if err != nil {
			return nil, fmt.Errorf("migrate: %s: %w", f.Name(), err)
		}
		mf.Stmts = stmts
		out = append(out, mf)
	}
	return out, nil
}

// verifySum checks the files against atlas.sum and returns each file's hash.
func verifySum(fsys fs.FS, files []migrate.File) (map[string]string, error) {
	want, err := migrate.NewHashFile(files)
	if err != nil {
		return nil, err
	}
	hashes := make(map[string]string, len(want))
	for _, h := range want {
		hashes[h.N] = h.H
	}
	b, err := fs.ReadFile(fsys, migrate.HashFileName)
	if errors.Is(err, fs.ErrNotExist) {
		if len(files) == 0 {
			return hashes, nil
		}
		return nil, fmt.Errorf("%w: atlas.sum is missing (run `atlas migrate hash`)", ErrChecksum)
	}
	if err != nil {
		return nil, fmt.Errorf("migrate: read atlas.sum: %w", err)
	}
	var got migrate.HashFile
	if err := got.UnmarshalText(b); err != nil {
		return nil, fmt.Errorf("%w: atlas.sum is corrupt (%v); re-hash with `atlas migrate hash`", ErrChecksum, err)
	}
	if got.Sum() == want.Sum() {
		return hashes, nil
	}
	inSum := map[string]bool{}
	for _, h := range got {
		inSum[h.N] = true
	}
	for i, h := range got {
		if i < len(want) && want[i] == h {
			continue
		}
		if _, ok := hashes[h.N]; !ok {
			return nil, fmt.Errorf("%w: %s is listed in atlas.sum but missing from the directory", ErrChecksum, h.N)
		}
		if i < len(want) && want[i].N == h.N {
			return nil, fmt.Errorf("%w: %s was changed after it was hashed", ErrChecksum, h.N)
		}
		break
	}
	for _, h := range want {
		if !inSum[h.N] {
			return nil, fmt.Errorf("%w: %s is not in atlas.sum (run `atlas migrate hash`)", ErrChecksum, h.N)
		}
	}
	return nil, fmt.Errorf("%w: files are in a different order than in atlas.sum", ErrChecksum)
}

func scanStmts(d Dialect, input string) ([]string, error) {
	opts := migrate.ScannerOptions{MatchBegin: true}
	if d != SQLite {
		// Same options as Atlas's PostgreSQL driver.
		opts.MatchBeginAtomic = true
		opts.MatchDollarQuote = true
		opts.EscapedStringExt = true
	}
	ss, err := (&migrate.Scanner{ScannerOptions: opts}).Scan(input)
	if err != nil {
		return nil, err
	}
	out := make([]string, len(ss))
	for i, s := range ss {
		out[i] = s.Text
	}
	return out, nil
}

// Migrate applies the pending migrations of fsys (a directory of Atlas
// versioned files with atlas.sum; use os.DirFS or an embed.FS) to db.
//
// It refuses to run when the directory doesn't match atlas.sum, holds a
// PostgreSQL advisory lock for the whole run (the same one the atlas CLI
// takes), runs each file and its revision row in one transaction, never
// re-runs a recorded version, and stops at the first failing statement
// with a *MigrationError.
func Migrate(ctx context.Context, db *sql.DB, fsys fs.FS, opts ...MigrateOptions) (*MigrateResult, error) {
	r, err := newRunner(ctx, db, opts)
	if err != nil {
		return nil, err
	}
	defer r.close()
	files, err := LoadMigrations(fsys, r.dialect)
	if err != nil {
		return nil, err
	}
	if err := r.lock(ctx); err != nil {
		return nil, err
	}
	defer r.unlock()

	revs, err := r.readRevisions(ctx)
	if err != nil {
		return nil, err
	}
	if len(revs) == 0 && !r.opts.AllowDirty {
		if obj, err := r.dirtyObject(ctx); err != nil {
			return nil, err
		} else if obj != "" {
			return nil, fmt.Errorf("%w (found %s); mark the versions it already has with Baseline (artisan migrate:baseline <version>), or set AllowDirty (artisan migrate --allow-dirty)", ErrDirtyDatabase, obj)
		}
	}
	st := computeState(files, revs)
	if st.Partial != nil {
		return nil, fmt.Errorf("%w: %s (%d of %d statements, error: %s); fix the database by hand, then delete or complete its row in the revision table",
			ErrPartialRevision, st.Partial.Version, st.Partial.Applied, st.Partial.Total, st.Partial.Error)
	}
	if len(st.OutOfOrder) > 0 {
		return nil, fmt.Errorf("%w: %s not applied but older than the latest applied version %s; give them newer versions",
			ErrOutOfOrder, fileNames(st.OutOfOrder), st.Current)
	}
	res := &MigrateResult{Current: st.Current}
	if len(st.Pending) == 0 {
		return res, nil
	}
	if err := r.ensureTable(ctx); err != nil {
		return res, err
	}
	for _, f := range st.Pending {
		r.logf("applying %s (%d statements)", f.Name, len(f.Stmts))
		d, err := r.apply(ctx, f)
		if err != nil {
			return res, err
		}
		res.Applied = append(res.Applied, AppliedMigration{MigrationFile: f, Duration: d})
		res.Current = f.Version
		r.logf("applied %s in %s", f.Name, d.Round(time.Millisecond))
	}
	return res, nil
}

// MigrationStatus reports applied, pending and missing migrations without
// changing anything. It also verifies atlas.sum.
func MigrationStatus(ctx context.Context, db *sql.DB, fsys fs.FS, opts ...MigrateOptions) (*MigrationState, error) {
	r, err := newRunner(ctx, db, opts)
	if err != nil {
		return nil, err
	}
	defer r.close()
	files, err := LoadMigrations(fsys, r.dialect)
	if err != nil {
		return nil, err
	}
	revs, err := r.readRevisions(ctx)
	if err != nil {
		return nil, err
	}
	return computeState(files, revs), nil
}

// Baseline marks every version up to and including version as applied
// without running them, for a database whose schema was created without a
// revision table. Like `atlas migrate apply --baseline`, it records one
// baseline revision; later files are applied by Migrate. It refuses when
// version is not a file of fsys or the database already has history.
func Baseline(ctx context.Context, db *sql.DB, fsys fs.FS, version string, opts ...MigrateOptions) error {
	r, err := newRunner(ctx, db, opts)
	if err != nil {
		return err
	}
	defer r.close()
	files, err := LoadMigrations(fsys, r.dialect)
	if err != nil {
		return err
	}
	i := slices.IndexFunc(files, func(f MigrationFile) bool { return f.Version == version })
	if i < 0 {
		return fmt.Errorf("%w: version %q is not in the migration directory", ErrBaseline, version)
	}
	if err := r.lock(ctx); err != nil {
		return err
	}
	defer r.unlock()
	revs, err := r.readRevisions(ctx)
	if err != nil {
		return err
	}
	if len(revs) > 0 {
		return fmt.Errorf("%w: the database already has migration history (latest %s)", ErrBaseline, revs[len(revs)-1].Version)
	}
	if err := r.ensureTable(ctx); err != nil {
		return err
	}
	f := files[i]
	return r.insertRevision(ctx, r.conn, MigrationRevision{
		Version:         f.Version,
		Description:     f.Description,
		Type:            RevisionBaseline,
		ExecutedAt:      time.Now(),
		OperatorVersion: MigrateOperator,
	})
}

// computeState ports Atlas's Executor.Pending (linear execution order).
func computeState(files []MigrationFile, revs []MigrationRevision) *MigrationState {
	st := &MigrationState{Files: files, Revisions: revs}
	inDir := map[string]bool{}
	for _, f := range files {
		inDir[f.Version] = true
	}
	recorded := map[string]bool{}
	for i := range revs {
		recorded[revs[i].Version] = true
		if !inDir[revs[i].Version] {
			st.Missing = append(st.Missing, revs[i])
		}
	}
	if len(revs) == 0 {
		st.Pending = files
		return st
	}
	if revs[0].Type&RevisionBaseline != 0 {
		st.Baseline = revs[0].Version
	}
	last := revs[len(revs)-1]
	st.Current = last.Version
	if last.Applied != last.Total {
		st.Partial = &revs[len(revs)-1]
	}
	for _, f := range files {
		switch {
		case f.Version > last.Version:
			st.Pending = append(st.Pending, f)
		case f.Version >= revs[0].Version && !recorded[f.Version]:
			st.OutOfOrder = append(st.OutOfOrder, f)
		}
	}
	return st
}

func fileNames(fs []MigrationFile) string {
	names := make([]string, len(fs))
	for i, f := range fs {
		names[i] = f.Name
	}
	return strings.Join(names, ", ")
}
