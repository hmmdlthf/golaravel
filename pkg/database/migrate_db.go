package database

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"ariga.io/atlas/sql/migrate"
	"ariga.io/atlas/sql/postgres"
	"ariga.io/atlas/sql/schema"
	"ariga.io/atlas/sql/sqlite"
)

// runner holds one dedicated connection for a migrate run: the advisory
// lock, the revision table and every file's transaction use it.
type runner struct {
	conn    *sql.Conn
	dialect Dialect
	opts    MigrateOptions
}

func newRunner(ctx context.Context, db *sql.DB, opts []MigrateOptions) (*runner, error) {
	var o MigrateOptions
	if len(opts) > 0 {
		o = opts[0]
	}
	if o.RevisionSchema == "" {
		o.RevisionSchema = DefaultRevisionSchema
	}
	if o.LockTimeout <= 0 {
		o.LockTimeout = 10 * time.Minute
	}
	d := o.Dialect
	if d == "" {
		var err error
		if d, err = DetectDialect(db); err != nil {
			return nil, err
		}
	}
	if d != Postgres && d != SQLite {
		return nil, fmt.Errorf("%w: %s", ErrMigrateDialect, d)
	}
	conn, err := db.Conn(ctx)
	if err != nil {
		return nil, fmt.Errorf("migrate: connect: %w", err)
	}
	return &runner{conn: conn, dialect: d, opts: o}, nil
}

// DetectDialect guesses the Dialect of db from its driver's type
// (pgx, lib/pq, mattn/go-sqlite3, modernc.org/sqlite, go-sql-driver/mysql).
func DetectDialect(db *sql.DB) (Dialect, error) {
	t := strings.ToLower(fmt.Sprintf("%T", db.Driver()))
	switch {
	case strings.Contains(t, "pq.") || strings.Contains(t, "stdlib.") || strings.Contains(t, "pgx"):
		return Postgres, nil
	case strings.Contains(t, "sqlite"):
		return SQLite, nil
	case strings.Contains(t, "mysql"):
		return MySQL, nil
	}
	return "", fmt.Errorf("migrate: can't tell the dialect of driver %s; set MigrateOptions.Dialect", t)
}

func (r *runner) close() { _ = r.conn.Close() }

func (r *runner) logf(format string, args ...any) {
	if r.opts.Log != nil {
		r.opts.Log(format, args...)
	}
}

// openDriver opens Atlas's driver on a connection or a transaction.
func (r *runner) openDriver(eq schema.ExecQuerier) (migrate.Driver, error) {
	var (
		drv migrate.Driver
		err error
	)
	if r.dialect == SQLite {
		drv, err = sqlite.Open(eq)
	} else {
		drv, err = postgres.Open(eq)
	}
	if err != nil {
		return nil, fmt.Errorf("migrate: open atlas driver: %w", err)
	}
	return drv, nil
}

// executor builds Atlas's Executor on eq (the run's connection, or a
// file's transaction), with GoLaravel's revision table on the same eq.
func (r *runner) executor(eq schema.ExecQuerier, dir *migrationDir, opts ...migrate.ExecutorOption) (*migrate.Executor, error) {
	drv, err := r.openDriver(eq)
	if err != nil {
		return nil, err
	}
	opts = append(opts, migrate.WithOperatorVersion(MigrateOperator))
	return migrate.NewExecutor(drv, dir.dir, r.revisions(eq), opts...)
}

// lock takes the atlas CLI's migrate lock through Atlas's PostgreSQL
// driver: pg_try_advisory_lock(fnv32("atlas_migrate_execute")), polled
// until LockTimeout. SQLite runs take no lock (Atlas's SQLite lock is a
// machine-wide temp file); run one SQLite migrator at a time.
func (r *runner) lock(ctx context.Context) (func(), error) {
	if r.dialect != Postgres {
		return func() {}, nil
	}
	drv, err := r.openDriver(r.conn)
	if err != nil {
		return nil, err
	}
	locker, ok := drv.(schema.Locker)
	if !ok {
		return func() {}, nil
	}
	r.logf("taking the migration lock")
	unlock, err := locker.Lock(ctx, migrateLockName, r.opts.LockTimeout)
	if errors.Is(err, schema.ErrLocked) {
		return nil, ErrMigrateLocked
	}
	if err != nil {
		return nil, fmt.Errorf("migrate: lock: %w", err)
	}
	return func() { _ = unlock() }, nil
}

// table is the quoted, qualified revision table.
func (r *runner) table() string {
	if r.dialect == Postgres {
		return quoteIdent(r.opts.RevisionSchema) + "." + quoteIdent(RevisionTable)
	}
	return quoteIdent(RevisionTable)
}

func quoteIdent(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }

func (r *runner) tableExists(ctx context.Context) (bool, error) {
	var n int
	var err error
	if r.dialect == Postgres {
		err = r.conn.QueryRowContext(ctx,
			`SELECT count(*) FROM pg_catalog.pg_tables WHERE schemaname = $1 AND tablename = $2`,
			r.opts.RevisionSchema, RevisionTable).Scan(&n)
	} else {
		err = r.conn.QueryRowContext(ctx,
			`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?`, RevisionTable).Scan(&n)
	}
	if err != nil {
		return false, fmt.Errorf("migrate: look up revision table: %w", err)
	}
	return n > 0, nil
}

// ensureTable creates the revision table with the layout the atlas CLI
// creates (checked against `atlas migrate apply` on PostgreSQL and SQLite).
func (r *runner) ensureTable(ctx context.Context) error {
	if ok, err := r.tableExists(ctx); err != nil || ok {
		return err
	}
	var stmts []string
	if r.dialect == Postgres {
		stmts = []string{
			"CREATE SCHEMA IF NOT EXISTS " + quoteIdent(r.opts.RevisionSchema),
			`CREATE TABLE IF NOT EXISTS ` + r.table() + ` (
	"version" character varying NOT NULL,
	"description" character varying NOT NULL,
	"type" bigint NOT NULL DEFAULT 2,
	"applied" bigint NOT NULL DEFAULT 0,
	"total" bigint NOT NULL DEFAULT 0,
	"executed_at" timestamptz NOT NULL,
	"execution_time" bigint NOT NULL,
	"error" text NULL,
	"error_stmt" text NULL,
	"hash" character varying NOT NULL,
	"partial_hashes" jsonb NULL,
	"operator_version" character varying NOT NULL,
	PRIMARY KEY ("version")
)`,
		}
	} else {
		stmts = []string{"CREATE TABLE IF NOT EXISTS `atlas_schema_revisions` (`version` text NOT NULL, `description` text NOT NULL, `type` integer NOT NULL DEFAULT (2), `applied` integer NOT NULL DEFAULT (0), `total` integer NOT NULL DEFAULT (0), `executed_at` datetime NOT NULL, `execution_time` integer NOT NULL, `error` text NULL, `error_stmt` text NULL, `hash` text NOT NULL, `partial_hashes` json NULL, `operator_version` text NOT NULL, PRIMARY KEY (`version`))"}
	}
	for _, s := range stmts {
		if _, err := r.conn.ExecContext(ctx, s); err != nil {
			return fmt.Errorf("migrate: create revision table: %w", err)
		}
	}
	return nil
}

// readRevisions returns the history, or nothing when there is no table.
func (r *runner) readRevisions(ctx context.Context) ([]*migrate.Revision, error) {
	if ok, err := r.tableExists(ctx); err != nil || !ok {
		return nil, err
	}
	return r.revisions(r.conn).ReadRevisions(ctx)
}

func (r *runner) revisions(eq schema.ExecQuerier) *revisionStore {
	return &revisionStore{eq: eq, r: r}
}

// revisionStore is a migrate.RevisionReadWriter on Atlas's revision table.
// (The atlas CLI's own implementation is internal to the CLI.)
type revisionStore struct {
	eq schema.ExecQuerier
	r  *runner
}

var _ migrate.RevisionReadWriter = (*revisionStore)(nil)

func (s *revisionStore) Ident() *migrate.TableIdent {
	if s.r.dialect == Postgres {
		return &migrate.TableIdent{Name: RevisionTable, Schema: s.r.opts.RevisionSchema}
	}
	return &migrate.TableIdent{Name: RevisionTable}
}

const revisionColumns = `version, description, type, applied, total, executed_at, execution_time, error, error_stmt, hash, partial_hashes, operator_version`

// ReadRevisions returns the revisions ordered by version, without Atlas's
// internal rows (versions starting with a dot).
func (s *revisionStore) ReadRevisions(ctx context.Context) ([]*migrate.Revision, error) {
	rows, err := s.eq.QueryContext(ctx, `SELECT `+revisionColumns+` FROM `+s.r.table()+` ORDER BY version`)
	if err != nil {
		return nil, fmt.Errorf("migrate: read revisions: %w", err)
	}
	defer rows.Close()
	var out []*migrate.Revision
	for rows.Next() {
		rev, err := scanRevision(rows)
		if err != nil {
			return nil, err
		}
		if !strings.HasPrefix(rev.Version, ".") {
			out = append(out, rev)
		}
	}
	return out, rows.Err()
}

func (s *revisionStore) ReadRevision(ctx context.Context, version string) (*migrate.Revision, error) {
	rows, err := s.eq.QueryContext(ctx, s.r.dialect.Rebind(`SELECT `+revisionColumns+` FROM `+s.r.table()+` WHERE version = ?`), version)
	if err != nil {
		return nil, fmt.Errorf("migrate: read revision: %w", err)
	}
	defer rows.Close()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return nil, migrate.ErrRevisionNotExist
	}
	return scanRevision(rows)
}

func (s *revisionStore) WriteRevision(ctx context.Context, rev *migrate.Revision) error {
	hashes, err := json.Marshal(rev.PartialHashes) // nil -> null, as Atlas stores it
	if err != nil {
		return err
	}
	ph := "?"
	if s.r.dialect == Postgres {
		ph = "CAST(? AS jsonb)"
	}
	q := s.r.dialect.Rebind(`INSERT INTO ` + s.r.table() + ` (` + revisionColumns + `)
VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ` + ph + `, ?)
ON CONFLICT (version) DO UPDATE SET description = excluded.description, type = excluded.type,
	applied = excluded.applied, total = excluded.total, executed_at = excluded.executed_at,
	execution_time = excluded.execution_time, error = excluded.error, error_stmt = excluded.error_stmt,
	hash = excluded.hash, partial_hashes = excluded.partial_hashes, operator_version = excluded.operator_version`)
	_, err = s.eq.ExecContext(ctx, q, rev.Version, rev.Description, int64(rev.Type), rev.Applied, rev.Total,
		rev.ExecutedAt, int64(rev.ExecutionTime), rev.Error, rev.ErrorStmt, rev.Hash, string(hashes), rev.OperatorVersion)
	return err
}

func (s *revisionStore) DeleteRevision(ctx context.Context, version string) error {
	_, err := s.eq.ExecContext(ctx, s.r.dialect.Rebind(`DELETE FROM `+s.r.table()+` WHERE version = ?`), version)
	return err
}

func scanRevision(rows *sql.Rows) (*migrate.Revision, error) {
	var (
		rev            migrate.Revision
		typ, execNs    int64
		errMsg, errStm sql.NullString
		hashes         sql.NullString
		at             any
	)
	if err := rows.Scan(&rev.Version, &rev.Description, &typ, &rev.Applied, &rev.Total, &at,
		&execNs, &errMsg, &errStm, &rev.Hash, &hashes, &rev.OperatorVersion); err != nil {
		return nil, fmt.Errorf("migrate: read revisions: %w", err)
	}
	rev.Type = migrate.RevisionType(typ)
	rev.ExecutedAt = parseTime(at)
	rev.ExecutionTime = time.Duration(execNs)
	rev.Error, rev.ErrorStmt = errMsg.String, errStm.String
	if hashes.Valid && hashes.String != "" {
		if err := json.Unmarshal([]byte(hashes.String), &rev.PartialHashes); err != nil {
			return nil, fmt.Errorf("migrate: revision %s: partial_hashes: %w", rev.Version, err)
		}
	}
	return &rev, nil
}

func toMigrationRevision(r *migrate.Revision) MigrationRevision {
	return MigrationRevision{
		Version: r.Version, Description: r.Description, Type: int(r.Type),
		Applied: r.Applied, Total: r.Total, ExecutedAt: r.ExecutedAt, ExecutionTime: r.ExecutionTime,
		Error: r.Error, ErrorStmt: r.ErrorStmt, Hash: r.Hash, OperatorVersion: r.OperatorVersion,
	}
}

// parseTime accepts a time.Time (postgres, sqlite with a datetime column
// type) or the text SQLite drivers sometimes return.
func parseTime(v any) time.Time {
	switch t := v.(type) {
	case time.Time:
		return t
	case []byte:
		return parseTime(string(t))
	case string:
		for _, layout := range []string{"2006-01-02 15:04:05.999999999-07:00", time.RFC3339Nano, "2006-01-02 15:04:05.999999999"} {
			if p, err := time.Parse(layout, t); err == nil {
				return p
			}
		}
	}
	return time.Time{}
}
