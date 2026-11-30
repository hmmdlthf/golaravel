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
	"ariga.io/atlas/sql/postgres"
	"ariga.io/atlas/sql/sqlite"
)

// This file is GoLaravel's native migration runner. It applies the versioned
// SQL files of an Atlas migration directory (YYYYMMDDHHMMSS_name.sql plus
// atlas.sum) without the atlas CLI.
//
// The work is done by Atlas's own Go library (ariga.io/atlas/sql/migrate):
// its Executor decides what is pending (baseline, out-of-order files,
// resuming a partially applied file), executes files statement by
// statement and writes the baseline; its drivers split statements, check
// the database is clean and take the PostgreSQL advisory lock. GoLaravel
// adds what lives in the atlas CLI rather than the library: the revision
// table (Atlas's exact layout, see migrate_db.go), one transaction per
// file, and loading the directory from an fs.FS.
//
// Supported: PostgreSQL and SQLite. MySQL is not supported natively.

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
	RevisionBaseline = int(migrate.RevisionTypeBaseline) // 1: marked applied by a baseline, never executed
	RevisionExecute  = int(migrate.RevisionTypeExecute)  // 2: executed
	RevisionResolved = int(migrate.RevisionTypeResolved) // 4: marked resolved by `atlas migrate set`
)

// migrateLockName is the lock the atlas CLI takes around `migrate apply`;
// sharing it means the atlas CLI and Migrate never run at the same time.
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
	// ErrPartialRevision reports a half-applied migration (only possible
	// with "atlas:txmode none" files) that can't be resumed: its file is
	// gone, or the statements it already ran were changed.
	ErrPartialRevision = errors.New("migrate: a partially applied migration can't be resumed")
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

	file migrate.File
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
	Partial    *MigrationRevision  // a half-applied revision Migrate will resume, if any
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

// migrationDir is a loaded, verified migration directory.
type migrationDir struct {
	dir   *migrate.MemDir
	files []MigrationFile
}

func (d *migrationDir) byVersion(v string) (MigrationFile, bool) {
	i := slices.IndexFunc(d.files, func(f MigrationFile) bool { return f.Version == v })
	if i < 0 {
		return MigrationFile{}, false
	}
	return d.files[i], true
}

// stmtScanner is the statement lexer of Atlas's driver for d.
func stmtScanner(d Dialect) migrate.StmtScanner {
	if d == SQLite {
		return (*sqlite.Driver)(nil)
	}
	return (*postgres.Driver)(nil)
}

// LoadMigrations reads the *.sql files at the root of fsys, verifies them
// against fsys's atlas.sum with Atlas's migrate.Validate, and splits each
// file into statements with the lexer of Atlas's driver for dialect.
func LoadMigrations(fsys fs.FS, dialect Dialect) ([]MigrationFile, error) {
	d, err := loadDir(fsys, dialect)
	if err != nil {
		return nil, err
	}
	return d.files, nil
}

func loadDir(fsys fs.FS, dialect Dialect) (*migrationDir, error) {
	entries, err := fs.ReadDir(fsys, ".")
	if err != nil {
		return nil, fmt.Errorf("migrate: read migration directory: %w", err)
	}
	dir := &migrate.MemDir{}
	for _, e := range entries {
		if e.IsDir() || (path.Ext(e.Name()) != ".sql" && e.Name() != migrate.HashFileName) {
			continue
		}
		b, err := fs.ReadFile(fsys, e.Name())
		if err != nil {
			return nil, fmt.Errorf("migrate: read %s: %w", e.Name(), err)
		}
		if err := dir.WriteFile(e.Name(), b); err != nil {
			return nil, err
		}
	}
	if err := validateDir(dir); err != nil {
		return nil, err
	}
	files, err := dir.Files()
	if err != nil {
		return nil, err
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Name() < files[j].Name() })
	sum, err := dir.Checksum()
	if err != nil {
		return nil, err
	}
	out := &migrationDir{dir: dir}
	seen := map[string]string{}
	scanner := stmtScanner(dialect)
	for _, f := range files {
		if c, ok := f.(migrate.CheckpointFile); ok && c.IsCheckpoint() {
			return nil, fmt.Errorf("migrate: %s: checkpoint files are not supported by the native runner", f.Name())
		}
		v := f.Version()
		if prev, ok := seen[v]; ok {
			return nil, fmt.Errorf("migrate: %s and %s have the same version %s", prev, f.Name(), v)
		}
		seen[v] = f.Name()
		hash, _ := sum.SumByName(f.Name())
		mf := MigrationFile{Name: f.Name(), Version: v, Description: f.Desc(), Hash: hash, TxMode: "file", file: f}
		if m := reTxMode.FindSubmatch(f.Bytes()); m != nil {
			switch mode := string(m[1]); mode {
			case "file", "none":
				mf.TxMode = mode
			default:
				return nil, fmt.Errorf("migrate: %s: unsupported atlas:txmode %q (use file or none)", f.Name(), mode)
			}
		}
		stmts, err := scanner.ScanStmts(string(f.Bytes()))
		if err != nil {
			return nil, fmt.Errorf("migrate: %s: %w", f.Name(), err)
		}
		for _, s := range stmts {
			mf.Stmts = append(mf.Stmts, s.Text)
		}
		out.files = append(out.files, mf)
	}
	return out, nil
}

// validateDir runs Atlas's migrate.Validate and words its result.
func validateDir(dir migrate.Dir) error {
	err := migrate.Validate(dir)
	var ce *migrate.ChecksumError
	switch {
	case err == nil:
		return nil
	case errors.Is(err, migrate.ErrChecksumNotFound):
		return fmt.Errorf("%w: atlas.sum is missing (run `atlas migrate hash`)", ErrChecksum)
	case errors.As(err, &ce):
		switch ce.Reason {
		case migrate.ReasonEdited:
			return fmt.Errorf("%w: %s was changed after it was hashed", ErrChecksum, ce.File)
		case migrate.ReasonAdded:
			return fmt.Errorf("%w: %s is not in atlas.sum (run `atlas migrate hash`)", ErrChecksum, ce.File)
		case migrate.ReasonRemoved:
			return fmt.Errorf("%w: %s is listed in atlas.sum but missing from the directory", ErrChecksum, ce.File)
		}
		return fmt.Errorf("%w: %s (line %d of atlas.sum)", ErrChecksum, ce.File, ce.Line)
	case errors.Is(err, migrate.ErrChecksumMismatch), errors.Is(err, migrate.ErrChecksumFormat):
		return fmt.Errorf("%w: atlas.sum is corrupt (%v); re-hash with `atlas migrate hash`", ErrChecksum, err)
	}
	return fmt.Errorf("migrate: validate directory: %w", err)
}

// Migrate applies the pending migrations of fsys (a directory of Atlas
// versioned files with atlas.sum; use os.DirFS or an embed.FS) to db.
//
// It refuses to run when the directory doesn't match atlas.sum, holds
// Atlas's PostgreSQL advisory lock for the whole run (the same one the
// atlas CLI takes), runs each file and its revision row in one transaction,
// never re-runs a recorded version, and stops at the first failing
// statement with a *MigrationError.
func Migrate(ctx context.Context, db *sql.DB, fsys fs.FS, opts ...MigrateOptions) (*MigrateResult, error) {
	r, err := newRunner(ctx, db, opts)
	if err != nil {
		return nil, err
	}
	defer r.close()
	dir, err := loadDir(fsys, r.dialect)
	if err != nil {
		return nil, err
	}
	unlock, err := r.lock(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()

	res := &MigrateResult{}
	revs, err := r.readRevisions(ctx)
	if err != nil {
		return nil, err
	}
	if len(revs) > 0 {
		res.Current = revs[len(revs)-1].Version
	}
	if len(dir.files) == 0 {
		return res, nil
	}
	if err := r.ensureTable(ctx); err != nil {
		return nil, err
	}
	ex, err := r.executor(r.conn, dir, migrate.WithAllowDirty(r.opts.AllowDirty))
	if err != nil {
		return nil, err
	}
	pending, err := ex.Pending(ctx)
	if errors.Is(err, migrate.ErrNoPendingFiles) {
		return res, nil
	}
	if err != nil {
		return nil, r.wrapErr(err, dir)
	}
	for _, f := range pending {
		mf, _ := dir.byVersion(f.Version())
		r.logf("applying %s (%d statements)", mf.Name, len(mf.Stmts))
		start := time.Now()
		if err := r.apply(ctx, dir, mf); err != nil {
			return res, r.wrapErr(err, dir)
		}
		d := time.Since(start)
		res.Applied = append(res.Applied, AppliedMigration{MigrationFile: mf, Duration: d})
		res.Current = mf.Version
		r.logf("applied %s in %s", mf.Name, d.Round(time.Millisecond))
	}
	return res, nil
}

// apply runs one file with Atlas's Executor.Execute. With txmode file (the
// default) the executor works on a transaction, so the statements and the
// revision row commit together or not at all.
func (r *runner) apply(ctx context.Context, dir *migrationDir, f MigrationFile) error {
	if f.TxMode == "none" {
		ex, err := r.executor(r.conn, dir)
		if err != nil {
			return err
		}
		return ex.Execute(ctx, f.file)
	}
	tx, err := r.conn.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("migrate: %s: begin: %w", f.Name, err)
	}
	defer func() { _ = tx.Rollback() }()
	ex, err := r.executor(tx, dir)
	if err != nil {
		return err
	}
	if err := ex.Execute(ctx, f.file); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("migrate: %s: commit: %w", f.Name, err)
	}
	return nil
}

// wrapErr turns Atlas's errors into GoLaravel's.
func (r *runner) wrapErr(err error, dir *migrationDir) error {
	var (
		se *migrate.StmtExecError
		nl *migrate.HistoryNonLinearError
		hc migrate.HistoryChangedError
		mm *migrate.MissingMigrationError
		nc *migrate.NotCleanError
	)
	switch {
	case errors.As(err, &se):
		me := &MigrationError{Version: se.Version, Err: se.Err}
		if se.Stmt != nil {
			me.Statement = se.Stmt.Text
		}
		if f, ok := dir.byVersion(se.Version); ok {
			me.File = f.Name
			me.Index = slices.Index(f.Stmts, me.Statement) + 1
		}
		return me
	case errors.As(err, &nl):
		names := make([]string, len(nl.OutOfOrder))
		for i, f := range nl.OutOfOrder {
			names[i] = f.Name()
		}
		return fmt.Errorf("%w: %s not applied but older than the latest applied version; give them newer versions",
			ErrOutOfOrder, strings.Join(names, ", "))
	case errors.As(err, &hc), errors.As(err, &mm):
		return fmt.Errorf("%w: %w", ErrPartialRevision, err)
	case errors.As(err, &nc):
		return fmt.Errorf("%w (%s); mark the versions it already has with Baseline (artisan migrate:baseline <version>), or set AllowDirty (artisan migrate --allow-dirty)",
			ErrDirtyDatabase, nc.Reason)
	}
	return err
}

// MigrationStatus reports applied, pending and missing migrations without
// changing anything. It also verifies atlas.sum.
func MigrationStatus(ctx context.Context, db *sql.DB, fsys fs.FS, opts ...MigrateOptions) (*MigrationState, error) {
	r, err := newRunner(ctx, db, opts)
	if err != nil {
		return nil, err
	}
	defer r.close()
	dir, err := loadDir(fsys, r.dialect)
	if err != nil {
		return nil, err
	}
	st := &MigrationState{Files: dir.files}
	revs, err := r.readRevisions(ctx)
	if err != nil {
		return nil, err
	}
	for _, rev := range revs {
		mr := toMigrationRevision(rev)
		st.Revisions = append(st.Revisions, mr)
		if _, ok := dir.byVersion(rev.Version); !ok {
			st.Missing = append(st.Missing, mr)
		}
	}
	if len(revs) == 0 {
		st.Pending = dir.files
		return st, nil
	}
	if revs[0].Type.Has(migrate.RevisionTypeBaseline) {
		st.Baseline = revs[0].Version
	}
	last := st.Revisions[len(st.Revisions)-1]
	st.Current = last.Version
	if last.Applied != last.Total {
		st.Partial = &last
	}
	// Atlas's Executor.Pending decides. With history present it neither
	// writes anything nor checks that the database is clean.
	ex, err := r.executor(r.conn, dir)
	if err != nil {
		return nil, err
	}
	pending, err := ex.Pending(ctx)
	var nl *migrate.HistoryNonLinearError
	switch {
	case errors.Is(err, migrate.ErrNoPendingFiles):
	case errors.As(err, &nl):
		st.OutOfOrder = toFiles(dir, nl.OutOfOrder)
		st.Pending = toFiles(dir, nl.Pending)
	case err != nil:
		return nil, r.wrapErr(err, dir)
	default:
		st.Pending = toFiles(dir, pending)
	}
	return st, nil
}

func toFiles(dir *migrationDir, fs []migrate.File) []MigrationFile {
	out := make([]MigrationFile, 0, len(fs))
	for _, f := range fs {
		if mf, ok := dir.byVersion(f.Version()); ok {
			out = append(out, mf)
		}
	}
	return out
}

// Baseline marks every version up to and including version as applied
// without running them, for a database whose schema was created without a
// revision table. Atlas's Executor writes the baseline revision, exactly as
// `atlas migrate apply --baseline` does; later files are applied by
// Migrate. It refuses when version is not a file of fsys or the database
// already has history.
func Baseline(ctx context.Context, db *sql.DB, fsys fs.FS, version string, opts ...MigrateOptions) error {
	r, err := newRunner(ctx, db, opts)
	if err != nil {
		return err
	}
	defer r.close()
	dir, err := loadDir(fsys, r.dialect)
	if err != nil {
		return err
	}
	if _, ok := dir.byVersion(version); !ok {
		return fmt.Errorf("%w: version %q is not in the migration directory", ErrBaseline, version)
	}
	unlock, err := r.lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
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
	ex, err := r.executor(r.conn, dir, migrate.WithBaselineVersion(version))
	if err != nil {
		return err
	}
	// On a database without history, Pending writes the baseline revision.
	if _, err := ex.Pending(ctx); err != nil && !errors.Is(err, migrate.ErrNoPendingFiles) {
		return r.wrapErr(err, dir)
	}
	return nil
}
