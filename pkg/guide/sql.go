package guide

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/golaravel/golaravel/pkg/database"
)

// SQLStore keeps walks and their action logs in SQL (SQLite, MySQL,
// Postgres). Tables: <prefix>guide_walks, guide_actions and guide_lock. Create
// them with Migrate, or with the app's own migration of the same shape.
//
// With several connections to SQLite, set a busy timeout (for example
// "?_busy_timeout=5000"); every transaction here begins with a write.
//
// Times are Unix microseconds (0 = none). Need is JSON text. Start and
// AddActions first update the one row of guide_lock, so write transactions
// queue up behind each other until commit on every database and never
// deadlock.
type SQLStore struct {
	db *sql.DB
	d  database.Dialect

	walks, actions, lock string
}

var _ Store = (*SQLStore)(nil)

const lockRow = "start"

// NewSQLStore uses db; prefix (optional) is prepended to the table names.
func NewSQLStore(db *sql.DB, d database.Dialect, prefix ...string) (*SQLStore, error) {
	p := ""
	if len(prefix) > 0 {
		p = prefix[0]
	}
	s := &SQLStore{db: db, d: d, walks: p + "guide_walks", actions: p + "guide_actions", lock: p + "guide_lock"}
	// The index names are checked too: MySQL allows 64 characters.
	for _, name := range []string{s.walks, s.actions, s.lock, s.walks + "_tk_idx", s.actions + "_wk_idx"} {
		if !database.ValidIdentifier(name) {
			return nil, fmt.Errorf("guide: invalid table name %q", name)
		}
	}
	return s, nil
}

// Migrate creates the tables and indexes if they do not exist.
func (s *SQLStore) Migrate(ctx context.Context) error {
	k := s.d.KeyType()
	text := "TEXT"
	if s.d == database.MySQL {
		// MySQL allows no default on a TEXT column before 8.0.13, so no text
		// column has one; every insert here gives the value.
		text = "LONGTEXT"
	}
	stmts := []string{
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
			id %s PRIMARY KEY, ticket_id %s NOT NULL, tenant_id %s NOT NULL, user_key %s NOT NULL,
			screen %s NOT NULL, goal %s NOT NULL, walk_mode %s NOT NULL, values_text %s NOT NULL,
			walk_state %s NOT NULL, need_json %s NOT NULL, plans INT NOT NULL DEFAULT 0, turn BIGINT NOT NULL DEFAULT 0,
			rev BIGINT NOT NULL DEFAULT 0, created_us BIGINT NOT NULL, updated_us BIGINT NOT NULL)`,
			s.walks, k, k, text, text, text, text, k, text, k, text),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
			id %s PRIMARY KEY, walk_id %s NOT NULL, act_kind %s NOT NULL, control_key %s NOT NULL,
			act_do %s NOT NULL, act_by %s NOT NULL, detail %s NOT NULL, at_us BIGINT NOT NULL)`,
			s.actions, k, k, k, text, k, k, text),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (name %s PRIMARY KEY, num BIGINT NOT NULL DEFAULT 0)`, s.lock, k),
	}
	for _, q := range stmts {
		if _, err := s.db.ExecContext(ctx, q); err != nil {
			return err
		}
	}
	// The row every Start locks first.
	if _, err := s.db.ExecContext(ctx, s.d.InsertIgnore(s.lock, "name", "num"), lockRow, 0); err != nil {
		return err
	}
	idx := []struct{ name, table, cols string }{
		{s.walks + "_tk_idx", s.walks, "ticket_id, created_us"},
		{s.actions + "_wk_idx", s.actions, "walk_id, at_us"},
	}
	for _, i := range idx {
		q := fmt.Sprintf("CREATE INDEX IF NOT EXISTS %s ON %s (%s)", i.name, i.table, i.cols)
		if s.d == database.MySQL {
			q = fmt.Sprintf("CREATE INDEX %s ON %s (%s)", i.name, i.table, i.cols)
		}
		if _, err := s.db.ExecContext(ctx, q); err != nil {
			if s.d == database.MySQL && strings.Contains(err.Error(), "Duplicate key name") {
				continue
			}
			return err
		}
	}
	return nil
}

func (s *SQLStore) q(query string) string { return s.d.Rebind(query) }

func micro(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMicro()
}

func fromMicro(n int64) time.Time {
	if n == 0 {
		return time.Time{}
	}
	return time.UnixMicro(n).UTC()
}

type scanner interface{ Scan(dest ...any) error }

const walkCols = "id, ticket_id, tenant_id, user_key, screen, goal, walk_mode, values_text, walk_state, " +
	"need_json, plans, turn, rev, created_us, updated_us"

func scanWalk(r scanner) (*Walk, error) {
	var w Walk
	var need string
	var created, updated int64
	if err := r.Scan(&w.ID, &w.TicketID, &w.TenantID, &w.UserKey, &w.Screen, &w.Goal, &w.Mode, &w.Values,
		&w.State, &need, &w.Plans, &w.Turn, &w.Rev, &created, &updated); err != nil {
		return nil, err
	}
	if need != "" {
		if err := json.Unmarshal([]byte(need), &w.Need); err != nil {
			return nil, fmt.Errorf("guide: walk %s: bad need: %w", w.ID, err)
		}
	}
	if len(w.Need) == 0 {
		w.Need = nil
	}
	w.CreatedAt, w.UpdatedAt = fromMicro(created), fromMicro(updated)
	return &w, nil
}

func encodeNeed(need []string) (string, error) {
	if len(need) == 0 {
		return "[]", nil
	}
	b, err := json.Marshal(need)
	return string(b), err
}

// takeLock updates the lock row; the row stays locked until tx ends, and the
// transaction holds the write lock from its first statement.
func (s *SQLStore) takeLock(ctx context.Context, tx *sql.Tx) error {
	res, err := tx.ExecContext(ctx, s.q("UPDATE "+s.lock+" SET num = num + 1 WHERE name = ?"), lockRow)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil {
		return err
	} else if n != 1 {
		return errors.New("guide: the lock row is missing; run Migrate")
	}
	return nil
}

// Start implements Store.
func (s *SQLStore) Start(ctx context.Context, w *Walk) error {
	if w.ID == "" || w.TicketID == "" {
		return errors.New("guide: a walk needs an ID and a TicketID")
	}
	need, err := encodeNeed(w.Need)
	if err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := s.takeLock(ctx, tx); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, s.q("UPDATE "+s.walks+" SET walk_state = ?, rev = rev + 1 WHERE ticket_id = ? AND walk_state IN (?, ?)"),
		StateReplaced, w.TicketID, StateActive, StatePaused); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, s.q("INSERT INTO "+s.walks+" ("+walkCols+") VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)"),
		w.ID, w.TicketID, w.TenantID, w.UserKey, w.Screen, w.Goal, w.Mode, w.Values, w.State, need, w.Plans, w.Turn, w.Rev,
		micro(w.CreatedAt), micro(w.UpdatedAt)); err != nil {
		return err
	}
	return tx.Commit()
}

// Walk implements Store.
func (s *SQLStore) Walk(ctx context.Context, id string) (*Walk, error) {
	w, err := scanWalk(s.db.QueryRowContext(ctx, s.q("SELECT "+walkCols+" FROM "+s.walks+" WHERE id = ?"), id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return w, err
}

func (s *SQLStore) newest(ctx context.Context, where string, args ...any) (*Walk, error) {
	w, err := scanWalk(s.db.QueryRowContext(ctx, s.q("SELECT "+walkCols+" FROM "+s.walks+" WHERE "+where+
		" ORDER BY created_us DESC, id DESC LIMIT 1"), args...))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return w, err
}

// Active implements Store.
func (s *SQLStore) Active(ctx context.Context, ticketID string) (*Walk, error) {
	return s.newest(ctx, "ticket_id = ? AND walk_state IN (?, ?)", ticketID, StateActive, StatePaused)
}

// Latest implements Store.
func (s *SQLStore) Latest(ctx context.Context, ticketID string) (*Walk, error) {
	return s.newest(ctx, "ticket_id = ?", ticketID)
}

// Update implements Store.
func (s *SQLStore) Update(ctx context.Context, w *Walk, rev int) error {
	need, err := encodeNeed(w.Need)
	if err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx, s.q("UPDATE "+s.walks+" SET ticket_id = ?, tenant_id = ?, user_key = ?, screen = ?, goal = ?, "+
		"walk_mode = ?, values_text = ?, walk_state = ?, need_json = ?, plans = ?, turn = ?, rev = ?, created_us = ?, updated_us = ? "+
		"WHERE id = ? AND rev = ?"),
		w.TicketID, w.TenantID, w.UserKey, w.Screen, w.Goal, w.Mode, w.Values, w.State, need, w.Plans, w.Turn, w.Rev,
		micro(w.CreatedAt), micro(w.UpdatedAt), w.ID, rev)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err == nil && n > 0 {
		return nil
	}
	// Nothing changed: no such walk, a different Rev, or (MySQL) a row that
	// already holds these exact values.
	var cur int
	err = s.db.QueryRowContext(ctx, s.q("SELECT rev FROM "+s.walks+" WHERE id = ?"), w.ID).Scan(&cur)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return ErrNotFound
	case err != nil:
		return err
	case cur == rev && s.d == database.MySQL:
		return nil
	}
	return ErrStale
}

// AddActions implements Store.
func (s *SQLStore) AddActions(ctx context.Context, a ...*Action) error {
	if len(a) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(a))
	for _, x := range a {
		if x.ID == "" {
			return errors.New("guide: an action needs an ID")
		}
		if seen[x.ID] {
			return fmt.Errorf("guide: duplicate action ID %q", x.ID)
		}
		seen[x.ID] = true
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := s.takeLock(ctx, tx); err != nil {
		return err
	}
	known := map[string]bool{}
	for _, x := range a {
		if !known[x.WalkID] {
			var one int
			err := tx.QueryRowContext(ctx, s.q("SELECT 1 FROM "+s.walks+" WHERE id = ?"), x.WalkID).Scan(&one)
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			if err != nil {
				return err
			}
			known[x.WalkID] = true
		}
		// A stored duplicate violates the primary key and rolls everything back.
		if _, err := tx.ExecContext(ctx, s.q("INSERT INTO "+s.actions+
			" (id, walk_id, act_kind, control_key, act_do, act_by, detail, at_us) VALUES (?, ?, ?, ?, ?, ?, ?, ?)"),
			x.ID, x.WalkID, x.Kind, x.Control, x.Do, x.By, x.Detail, micro(x.At)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Actions implements Store.
func (s *SQLStore) Actions(ctx context.Context, walkID string) ([]*Action, error) {
	rows, err := s.db.QueryContext(ctx, s.q("SELECT id, walk_id, act_kind, control_key, act_do, act_by, detail, at_us FROM "+
		s.actions+" WHERE walk_id = ? ORDER BY at_us, id"), walkID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Action
	for rows.Next() {
		var x Action
		var at int64
		if err := rows.Scan(&x.ID, &x.WalkID, &x.Kind, &x.Control, &x.Do, &x.By, &x.Detail, &at); err != nil {
			return nil, err
		}
		x.At = fromMicro(at)
		out = append(out, &x)
	}
	return out, rows.Err()
}
