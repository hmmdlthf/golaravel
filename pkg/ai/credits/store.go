package credits

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/database"
)

// Store keeps credits and recorded calls.
type Store interface {
	Settings(ctx context.Context) (s Settings, ok bool, err error)
	// UpdateSettings runs fn on the stored settings (def when there are
	// none) and stores the result, one caller at a time.
	UpdateSettings(ctx context.Context, def Settings, fn func(*Settings) error) error
	// Balance returns the bought credits and the free ones used in month.
	Balance(ctx context.Context, account, month string) (bought, freeUsed Amount, err error)
	// Record stores u and takes u.Charged from what is left of free in
	// month (Unlimited: all of it), then from the bought credits, in one step.
	Record(ctx context.Context, u Use, month string, free Amount) (Use, error)
	Add(ctx context.Context, e Entry) (added bool, err error)
	Entries(ctx context.Context, account string, limit, offset int) ([]Entry, int, error)
	Totals(ctx context.Context, by string, q Query) ([]Total, error)
	Uses(ctx context.Context, q Query) ([]Use, int, error)
}

// SQLStore keeps credits in SQL (SQLite, MySQL, Postgres), shared by every
// process that uses the database. Tables: <prefix>credit_accounts,
// credit_months, credit_entries, credit_uses and credit_settings. Create
// them with Migrate, or with the app's own migration of the same shape.
// Times are Unix microseconds.
//
// With several connections to SQLite, set a busy timeout (for example
// "?_busy_timeout=5000"); every transaction here begins with a write.
type SQLStore struct {
	db *sql.DB
	d  database.Dialect

	accounts, months, entries, uses, settings string
}

var _ Store = (*SQLStore)(nil)

// NewSQLStore uses db; prefix (optional) is prepended to the table names.
func NewSQLStore(db *sql.DB, d database.Dialect, prefix ...string) (*SQLStore, error) {
	p := ""
	if len(prefix) > 0 {
		p = prefix[0]
	}
	s := &SQLStore{db: db, d: d, accounts: p + "credit_accounts", months: p + "credit_months",
		entries: p + "credit_entries", uses: p + "credit_uses", settings: p + "credit_settings"}
	for _, n := range []string{s.accounts, s.months, s.entries, s.uses, s.settings} {
		if !database.ValidIdentifier(n) {
			return nil, fmt.Errorf("credits: invalid table name %q", n)
		}
	}
	return s, nil
}

// Migrate creates the tables and indexes if they do not exist.
func (s *SQLStore) Migrate(ctx context.Context) error {
	k, text := s.d.KeyType(), "TEXT"
	if s.d == database.MySQL {
		text = "LONGTEXT"
	}
	for _, q := range []string{
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (account %s PRIMARY KEY, bought BIGINT NOT NULL DEFAULT 0)`, s.accounts, k),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (account %s NOT NULL, month CHAR(7) NOT NULL,
			free_used BIGINT NOT NULL DEFAULT 0, PRIMARY KEY (account, month))`, s.months, k),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (id %s PRIMARY KEY, account %s NOT NULL, kind VARCHAR(20) NOT NULL,
			amount BIGINT NOT NULL, note %s NOT NULL, added_by %s NOT NULL, created_at BIGINT NOT NULL)`, s.entries, k, k, text, k),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (id %s PRIMARY KEY, account %s NOT NULL, feature %s NOT NULL, model %s NOT NULL,
			input_tokens BIGINT NOT NULL, output_tokens BIGINT NOT NULL, cache_read_tokens BIGINT NOT NULL, cache_write_tokens BIGINT NOT NULL,
			cost_nano BIGINT NOT NULL, charged BIGINT NOT NULL, from_free BIGINT NOT NULL, created_at BIGINT NOT NULL)`, s.uses, k, k, k, k),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (name %s PRIMARY KEY, value %s NOT NULL)`, s.settings, k, text),
	} {
		if _, err := s.db.ExecContext(ctx, q); err != nil {
			return err
		}
	}
	for _, i := range []struct{ table, name, cols string }{
		{s.uses, "account", "account, created_at"},
		{s.uses, "created", "created_at"},
		{s.entries, "account", "account, created_at"},
	} {
		if err := s.index(ctx, i.table, i.table+"_"+i.name+"_idx", i.cols); err != nil {
			return err
		}
	}
	return nil
}

func (s *SQLStore) index(ctx context.Context, table, name, cols string) error {
	if s.d != database.MySQL {
		_, err := s.db.ExecContext(ctx, fmt.Sprintf("CREATE INDEX IF NOT EXISTS %s ON %s (%s)", name, table, cols))
		return err
	}
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM information_schema.statistics
		WHERE table_schema = DATABASE() AND table_name = ? AND index_name = ?`, table, name).Scan(&n); err != nil || n > 0 {
		return err
	}
	_, err := s.db.ExecContext(ctx, fmt.Sprintf("CREATE INDEX %s ON %s (%s)", name, table, cols))
	return err
}

func (s *SQLStore) q(format string, args ...any) string {
	return s.d.Rebind(fmt.Sprintf(format, args...))
}

// tx runs fn in a transaction, again when the database gave up on it to end
// a deadlock or a lock wait, so fn must start afresh each time.
func (s *SQLStore) tx(ctx context.Context, fn func(*sql.Tx) error) error {
	var err error
	for try := range 5 {
		if err = s.once(ctx, fn); err == nil || !transient(err) {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(time.Duration(try+1) * 10 * time.Millisecond):
		}
	}
	return err
}

func transient(err error) bool {
	msg := strings.ToLower(err.Error())
	for _, s := range []string{"deadlock", "40001", "40p01", "could not serialize", "database is locked", "lock wait timeout"} {
		if strings.Contains(msg, s) {
			return true
		}
	}
	return false
}

func (s *SQLStore) once(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

const settingsRow = "settings"

func parseSettings(raw string) (Settings, error) {
	var out Settings
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return out, fmt.Errorf("credits: stored settings: %w", err)
	}
	return out, nil
}

// Settings implements Store.
func (s *SQLStore) Settings(ctx context.Context) (Settings, bool, error) {
	var raw string
	err := s.db.QueryRowContext(ctx, s.q("SELECT value FROM %s WHERE name = ?", s.settings), settingsRow).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && raw == "") {
		return Settings{}, false, nil
	}
	if err != nil {
		return Settings{}, false, err
	}
	out, err := parseSettings(raw)
	return out, err == nil, err
}

// UpdateSettings implements Store.
func (s *SQLStore) UpdateSettings(ctx context.Context, def Settings, fn func(*Settings) error) error {
	if _, err := s.db.ExecContext(ctx, s.d.InsertIgnore(s.settings, "name", "value"), settingsRow, ""); err != nil {
		return err
	}
	return s.tx(ctx, func(tx *sql.Tx) error {
		var raw string
		if err := tx.QueryRowContext(ctx, s.q("SELECT value FROM %s WHERE name = ?%s", s.settings, s.d.ForUpdate()), settingsRow).Scan(&raw); err != nil {
			return err
		}
		cur := def
		if raw != "" {
			var err error
			if cur, err = parseSettings(raw); err != nil {
				return err
			}
		}
		if err := fn(&cur); err != nil {
			return err
		}
		b, err := json.Marshal(cur)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, s.q("UPDATE %s SET value = ? WHERE name = ?", s.settings), string(b), settingsRow)
		return err
	})
}

type queryer interface {
	QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row
}

func (s *SQLStore) amount(ctx context.Context, db queryer, q string, args ...any) (Amount, error) {
	var n int64
	err := db.QueryRowContext(ctx, q, args...).Scan(&n)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return Amount(n), err
}

// Balance implements Store.
func (s *SQLStore) Balance(ctx context.Context, account, month string) (bought, freeUsed Amount, err error) {
	if bought, err = s.amount(ctx, s.db, s.q("SELECT bought FROM %s WHERE account = ?", s.accounts), account); err != nil {
		return 0, 0, err
	}
	freeUsed, err = s.amount(ctx, s.db, s.q("SELECT free_used FROM %s WHERE account = ? AND month = ?", s.months), account, month)
	return bought, freeUsed, err
}

// open makes the account's row, before the transaction that locks it: on
// MySQL, two transactions that insert the same row and then lock it deadlock.
func (s *SQLStore) open(ctx context.Context, account string) error {
	_, err := s.db.ExecContext(ctx, s.d.InsertIgnore(s.accounts, "account", "bought"), account, 0)
	return err
}

// lock makes this transaction the only one that changes the account.
func (s *SQLStore) lock(ctx context.Context, tx *sql.Tx, account string) error {
	var n int64
	return tx.QueryRowContext(ctx, s.q("SELECT bought FROM %s WHERE account = ?%s", s.accounts, s.d.ForUpdate()), account).Scan(&n)
}

// Record implements Store.
func (s *SQLStore) Record(ctx context.Context, u Use, month string, free Amount) (Use, error) {
	if u.Charged > 0 {
		if err := s.open(ctx, u.Account); err != nil {
			return u, err
		}
	}
	err := s.tx(ctx, func(tx *sql.Tx) error {
		if u.Charged > 0 {
			if err := s.lock(ctx, tx, u.Account); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, s.d.InsertIgnore(s.months, "account", "month", "free_used"), u.Account, month, 0); err != nil {
				return err
			}
			used, err := s.amount(ctx, tx, s.q("SELECT free_used FROM %s WHERE account = ? AND month = ?", s.months), u.Account, month)
			if err != nil {
				return err
			}
			u.FromFree = u.Charged
			if free != Unlimited {
				u.FromFree = min(u.Charged, max(free-used, 0))
			}
			if _, err := tx.ExecContext(ctx, s.q("UPDATE %s SET free_used = free_used + ? WHERE account = ? AND month = ?", s.months),
				int64(u.FromFree), u.Account, month); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, s.q("UPDATE %s SET bought = bought - ? WHERE account = ?", s.accounts),
				int64(u.Charged-u.FromFree), u.Account); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, s.q(`INSERT INTO %s (id, account, feature, model, input_tokens, output_tokens,
			cache_read_tokens, cache_write_tokens, cost_nano, charged, from_free, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, s.uses),
			u.ID, u.Account, u.Feature, u.Model, u.Tokens.InputTokens, u.Tokens.OutputTokens, u.Tokens.CacheReadTokens,
			u.Tokens.CacheWriteTokens, int64(u.Cost), int64(u.Charged), int64(u.FromFree), u.At.UnixMicro())
		return err
	})
	return u, err
}

// Add implements Store.
func (s *SQLStore) Add(ctx context.Context, e Entry) (added bool, err error) {
	if err := s.open(ctx, e.Account); err != nil {
		return false, err
	}
	err = s.tx(ctx, func(tx *sql.Tx) error {
		added = false
		if err := s.lock(ctx, tx, e.Account); err != nil {
			return err
		}
		res, err := tx.ExecContext(ctx, s.d.InsertIgnore(s.entries, "id", "account", "kind", "amount", "note", "added_by", "created_at"),
			e.ID, e.Account, e.Kind, int64(e.Amount), e.Note, e.By, e.At.UnixMicro())
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil || n == 0 {
			return err
		}
		added = true
		_, err = tx.ExecContext(ctx, s.q("UPDATE %s SET bought = bought + ? WHERE account = ?", s.accounts), int64(e.Amount), e.Account)
		return err
	})
	return added && err == nil, err
}

func page(limit, offset int) string {
	if limit <= 0 {
		limit = 50
	}
	return fmt.Sprintf(" LIMIT %d OFFSET %d", limit, max(offset, 0))
}

// Entries implements Store.
func (s *SQLStore) Entries(ctx context.Context, account string, limit, offset int) ([]Entry, int, error) {
	where, args := "", []any{}
	if account != "" {
		where, args = " WHERE account = ?", []any{account}
	}
	var total int
	if err := s.db.QueryRowContext(ctx, s.q("SELECT COUNT(*) FROM %s%s", s.entries, where), args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.db.QueryContext(ctx, s.q("SELECT id, account, kind, amount, note, added_by, created_at FROM %s%s ORDER BY created_at DESC, id%s",
		s.entries, where, page(limit, offset)), args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []Entry
	for rows.Next() {
		var e Entry
		var at int64
		if err := rows.Scan(&e.ID, &e.Account, &e.Kind, &e.Amount, &e.Note, &e.By, &at); err != nil {
			return nil, 0, err
		}
		e.At = time.UnixMicro(at)
		out = append(out, e)
	}
	return out, total, rows.Err()
}

func (q Query) where() (string, []any) {
	var conds []string
	var args []any
	add := func(c string, v any) { conds, args = append(conds, c), append(args, v) }
	if q.Account != "" {
		add("account = ?", q.Account)
	}
	if q.Feature != "" {
		add("feature = ?", q.Feature)
	}
	if !q.From.IsZero() {
		add("created_at >= ?", q.From.UnixMicro())
	}
	if !q.To.IsZero() {
		add("created_at < ?", q.To.UnixMicro())
	}
	if len(conds) == 0 {
		return "", nil
	}
	return " WHERE " + strings.Join(conds, " AND "), args
}

// Totals implements Store. by is a column name the Meter has checked.
func (s *SQLStore) Totals(ctx context.Context, by string, q Query) ([]Total, error) {
	where, args := q.where()
	limit := ""
	if q.Limit > 0 {
		limit = page(q.Limit, q.Offset)
	}
	// SUM of BIGINT is a decimal on MySQL and Postgres
	kind := "BIGINT"
	if s.d == database.MySQL {
		kind = "SIGNED"
	}
	sum := func(col string) string { return "CAST(SUM(" + col + ") AS " + kind + ")" }
	rows, err := s.db.QueryContext(ctx, s.q("SELECT %s, COUNT(*), %s, %s, %s, %s, %s, %s, %s FROM %s%s GROUP BY %s ORDER BY SUM(cost_nano) DESC, %s%s",
		by, sum("input_tokens"), sum("output_tokens"), sum("cache_read_tokens"), sum("cache_write_tokens"), sum("cost_nano"),
		sum("charged"), sum("from_free"), s.uses, where, by, by, limit), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Total
	for rows.Next() {
		var t Total
		if err := rows.Scan(&t.Key, &t.Calls, &t.Tokens.InputTokens, &t.Tokens.OutputTokens, &t.Tokens.CacheReadTokens,
			&t.Tokens.CacheWriteTokens, &t.Cost, &t.Charged, &t.FromFree); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// Uses implements Store.
func (s *SQLStore) Uses(ctx context.Context, q Query) ([]Use, int, error) {
	where, args := q.where()
	var total int
	if err := s.db.QueryRowContext(ctx, s.q("SELECT COUNT(*) FROM %s%s", s.uses, where), args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.db.QueryContext(ctx, s.q(`SELECT id, account, feature, model, input_tokens, output_tokens, cache_read_tokens,
		cache_write_tokens, cost_nano, charged, from_free, created_at FROM %s%s ORDER BY created_at DESC, id%s`, s.uses, where, page(q.Limit, q.Offset)), args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []Use
	for rows.Next() {
		var u Use
		var at int64
		if err := rows.Scan(&u.ID, &u.Account, &u.Feature, &u.Model, &u.Tokens.InputTokens, &u.Tokens.OutputTokens, &u.Tokens.CacheReadTokens,
			&u.Tokens.CacheWriteTokens, &u.Cost, &u.Charged, &u.FromFree, &at); err != nil {
			return nil, 0, err
		}
		u.At = time.UnixMicro(at)
		out = append(out, u)
	}
	return out, total, rows.Err()
}
