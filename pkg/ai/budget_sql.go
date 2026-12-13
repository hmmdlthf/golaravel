package ai

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/golaravel/golaravel/pkg/database"
)

// SQLBudget is a Budget kept in SQL (SQLite, MySQL, Postgres), shared by
// every process that uses the same database. Table: <prefix>ai_usage. Create
// it with Migrate, or with the app's own migration of the same shape.
type SQLBudget struct {
	db    *sql.DB
	d     database.Dialect
	limit LimitFunc
	table string
	now   func() time.Time
}

// NewSQLBudget uses db; prefix (optional) is prepended to the table name. A
// nil limit means FixedLimit(DefaultDailyTokens).
func NewSQLBudget(db *sql.DB, d database.Dialect, limit LimitFunc, prefix ...string) (*SQLBudget, error) {
	p := ""
	if len(prefix) > 0 {
		p = prefix[0]
	}
	if limit == nil {
		limit = FixedLimit(DefaultDailyTokens)
	}
	b := &SQLBudget{db: db, d: d, limit: limit, table: p + "ai_usage", now: time.Now}
	if !database.ValidIdentifier(b.table) {
		return nil, fmt.Errorf("ai: invalid table name %q", b.table)
	}
	return b, nil
}

// Migrate creates the table if it does not exist.
func (b *SQLBudget) Migrate(ctx context.Context) error {
	_, err := b.db.ExecContext(ctx, fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
		budget_key %s NOT NULL, day CHAR(10) NOT NULL, tokens BIGINT NOT NULL DEFAULT 0,
		PRIMARY KEY (budget_key, day))`, b.table, b.d.KeyType()))
	return err
}

// Allow implements Budget.
func (b *SQLBudget) Allow(ctx context.Context, key string) error {
	n, err := b.Used(ctx, key)
	if err != nil {
		return err
	}
	if l := b.limit(key); l > 0 && n >= l {
		return ErrOverBudget
	}
	return nil
}

// Spend implements Budget. The row is created if missing, then incremented
// in one UPDATE, so concurrent spenders never lose tokens.
func (b *SQLBudget) Spend(ctx context.Context, key string, u Usage) error {
	d := day(b.now())
	if _, err := b.db.ExecContext(ctx, b.d.InsertIgnore(b.table, "budget_key", "day", "tokens"), key, d, 0); err != nil {
		return err
	}
	_, err := b.db.ExecContext(ctx,
		b.d.Rebind(fmt.Sprintf("UPDATE %s SET tokens = tokens + ? WHERE budget_key = ? AND day = ?", b.table)),
		u.Total(), key, d)
	return err
}

// Used returns the tokens the key has spent today (UTC).
func (b *SQLBudget) Used(ctx context.Context, key string) (int, error) {
	var n int64
	err := b.db.QueryRowContext(ctx,
		b.d.Rebind(fmt.Sprintf("SELECT tokens FROM %s WHERE budget_key = ? AND day = ?", b.table)),
		key, day(b.now())).Scan(&n)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return int(n), err
}
