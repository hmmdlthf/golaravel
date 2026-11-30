package database

import (
	"context"
	"database/sql"
	"fmt"
	"hash/fnv"
	"math/rand/v2"
	"strings"
	"time"
)

// runner holds one dedicated connection for a migrate run: the advisory
// lock, the revision table and every file's transaction use it.
type runner struct {
	db      *sql.DB
	conn    *sql.Conn
	dialect Dialect
	opts    MigrateOptions
	locked  bool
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
	return &runner{db: db, conn: conn, dialect: d, opts: o}, nil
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

// table is the quoted, qualified revision table.
func (r *runner) table() string {
	if r.dialect == Postgres {
		return quoteIdent(r.opts.RevisionSchema) + "." + quoteIdent(RevisionTable)
	}
	return quoteIdent(RevisionTable)
}

func quoteIdent(s string) string { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }

func lockKey() int64 {
	h := fnv.New32()
	h.Write([]byte(migrateLockName))
	return int64(h.Sum32())
}

// lock takes Atlas's migrate advisory lock on PostgreSQL, polling with
// pg_try_advisory_lock like Atlas does (a blocking wait could deadlock
// against a CREATE INDEX CONCURRENTLY run by the holder).
func (r *runner) lock(ctx context.Context) error {
	if r.dialect != Postgres {
		return nil
	}
	deadline := time.Now().Add(r.opts.LockTimeout)
	wait := 25 * time.Millisecond
	logged := false
	for {
		var ok bool
		if err := r.conn.QueryRowContext(ctx, "SELECT pg_try_advisory_lock($1)", lockKey()).Scan(&ok); err != nil {
			return fmt.Errorf("migrate: lock: %w", err)
		}
		if ok {
			r.locked = true
			return nil
		}
		if time.Now().After(deadline) {
			return ErrMigrateLocked
		}
		if !logged {
			r.logf("waiting for another migration to finish")
			logged = true
		}
		d := wait + rand.N(wait)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(d):
		}
		wait = min(wait*2, time.Second)
	}
}

func (r *runner) unlock() {
	if !r.locked {
		return
	}
	// A fresh context: release even when the run's context was canceled.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, _ = r.conn.ExecContext(ctx, "SELECT pg_advisory_unlock($1)", lockKey())
	r.locked = false
}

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

// ensureTable creates the revision table with Atlas's exact layout.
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

// readRevisions returns the revision rows ordered by version, without
// Atlas's internal rows (versions starting with a dot).
func (r *runner) readRevisions(ctx context.Context) ([]MigrationRevision, error) {
	if ok, err := r.tableExists(ctx); err != nil || !ok {
		return nil, err
	}
	rows, err := r.conn.QueryContext(ctx, `SELECT version, description, type, applied, total, executed_at,
	execution_time, error, error_stmt, hash, operator_version FROM `+r.table()+` ORDER BY version`)
	if err != nil {
		return nil, fmt.Errorf("migrate: read revisions: %w", err)
	}
	defer rows.Close()
	var out []MigrationRevision
	for rows.Next() {
		var (
			rev            MigrationRevision
			execNs         int64
			errMsg, errStm sql.NullString
			at             any
		)
		if err := rows.Scan(&rev.Version, &rev.Description, &rev.Type, &rev.Applied, &rev.Total, &at,
			&execNs, &errMsg, &errStm, &rev.Hash, &rev.OperatorVersion); err != nil {
			return nil, fmt.Errorf("migrate: read revisions: %w", err)
		}
		if strings.HasPrefix(rev.Version, ".") {
			continue
		}
		rev.ExecutedAt = parseTime(at)
		rev.ExecutionTime = time.Duration(execNs)
		rev.Error, rev.ErrorStmt = errMsg.String, errStm.String
		out = append(out, rev)
	}
	return out, rows.Err()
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

type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func (r *runner) insertRevision(ctx context.Context, ex execer, rev MigrationRevision) error {
	q := r.dialect.Rebind(`INSERT INTO ` + r.table() + ` (version, description, type, applied, total, executed_at,
	execution_time, error, error_stmt, hash, partial_hashes, operator_version) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'null', ?)`)
	_, err := ex.ExecContext(ctx, q, rev.Version, rev.Description, rev.Type, rev.Applied, rev.Total,
		rev.ExecutedAt, int64(rev.ExecutionTime), rev.Error, rev.ErrorStmt, rev.Hash, rev.OperatorVersion)
	if err != nil {
		return fmt.Errorf("migrate: record revision %s: %w", rev.Version, err)
	}
	return nil
}

// apply runs one file. With txmode file (the default) its statements and
// its revision row commit together or not at all.
func (r *runner) apply(ctx context.Context, f MigrationFile) (time.Duration, error) {
	start := time.Now()
	rev := MigrationRevision{
		Version: f.Version, Description: f.Description, Type: RevisionExecute,
		Total: len(f.Stmts), ExecutedAt: start, Hash: f.Hash, OperatorVersion: MigrateOperator,
	}
	if f.TxMode == "none" {
		for i, s := range f.Stmts {
			if _, err := r.conn.ExecContext(ctx, s); err != nil {
				rev.Applied, rev.Error, rev.ErrorStmt = i, err.Error(), s
				rev.ExecutionTime = time.Since(start)
				_ = r.insertRevision(context.WithoutCancel(ctx), r.conn, rev)
				return 0, &MigrationError{File: f.Name, Version: f.Version, Index: i + 1, Statement: s, Err: err}
			}
		}
		rev.Applied = len(f.Stmts)
		rev.ExecutionTime = time.Since(start)
		return rev.ExecutionTime, r.insertRevision(ctx, r.conn, rev)
	}

	tx, err := r.conn.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("migrate: %s: begin: %w", f.Name, err)
	}
	defer func() { _ = tx.Rollback() }()
	for i, s := range f.Stmts {
		if _, err := tx.ExecContext(ctx, s); err != nil {
			return 0, &MigrationError{File: f.Name, Version: f.Version, Index: i + 1, Statement: s, Err: err}
		}
	}
	rev.Applied = len(f.Stmts)
	rev.ExecutionTime = time.Since(start)
	if err := r.insertRevision(ctx, tx, rev); err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("migrate: %s: commit: %w", f.Name, err)
	}
	return rev.ExecutionTime, nil
}

// dirtyObject names a user table, view or schema when the database is not
// empty, like Atlas's clean check before a first run without baseline.
func (r *runner) dirtyObject(ctx context.Context) (string, error) {
	var name string
	var err error
	if r.dialect == Postgres {
		err = r.conn.QueryRowContext(ctx, `
SELECT kind || ' ' || name FROM (
	SELECT 'schema' AS kind, nspname AS name FROM pg_catalog.pg_namespace
	WHERE nspname NOT IN ('public', 'information_schema', $1) AND nspname NOT LIKE 'pg\_%'
	UNION ALL
	SELECT 'table', n.nspname || '.' || c.relname FROM pg_catalog.pg_class c
	JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
	WHERE n.nspname = 'public' AND c.relkind IN ('r', 'p', 'v', 'm', 'f')
) o ORDER BY name LIMIT 1`, r.opts.RevisionSchema).Scan(&name)
	} else {
		err = r.conn.QueryRowContext(ctx, `SELECT type || ' ' || name FROM sqlite_master
WHERE type IN ('table', 'view') AND name NOT LIKE 'sqlite\_%' ESCAPE '\' AND name <> ? ORDER BY name LIMIT 1`, RevisionTable).Scan(&name)
	}
	if err == sql.ErrNoRows {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("migrate: check database is empty: %w", err)
	}
	return name, nil
}
