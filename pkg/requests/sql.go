package requests

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/database"
	"github.com/hmmdlthf/golaravel/pkg/support"
)

// SQLStore keeps the request queue in SQL (SQLite, MySQL, Postgres).
// Tables: <prefix>request_items, request_sources, request_history,
// request_decisions, request_refusals, request_settings and request_jobs.
// Create them with Migrate, or with the app's own migration of the same shape.
//
// With several connections to SQLite, set a busy timeout (for example
// "?_busy_timeout=5000"); every transaction here begins with a write.
//
// Times are Unix microseconds (0 = none). Ladders and the boundaries are
// JSON text. Rows whose order matters (jobs, sources, history, refusals,
// decisions) take a number from one counter row in the settings table, so
// the order of the calls holds even when times are equal. Every Tx locks that
// row first, so write transactions queue up behind each other until commit.
type SQLStore struct {
	db *sql.DB
	d  database.Dialect

	items, sources, history, decisions, refusals, settings, jobs string
}

var _ Store = (*SQLStore)(nil)

// Names of the rows of the settings table.
const (
	settingSeq        = "seq"
	settingBoundaries = "boundaries"
	settingMark       = "mark"
)

// NewSQLStore uses db; prefix (optional) is prepended to the table names.
func NewSQLStore(db *sql.DB, d database.Dialect, prefix ...string) (*SQLStore, error) {
	p := ""
	if len(prefix) > 0 {
		p = prefix[0]
	}
	s := &SQLStore{
		db: db, d: d,
		items:     p + "request_items",
		sources:   p + "request_sources",
		history:   p + "request_history",
		decisions: p + "request_decisions",
		refusals:  p + "request_refusals",
		settings:  p + "request_settings",
		jobs:      p + "request_jobs",
	}
	for _, name := range []string{s.items, s.sources, s.history, s.decisions, s.refusals, s.settings, s.jobs} {
		if !database.ValidIdentifier(name) {
			return nil, fmt.Errorf("requests: invalid table name %q", name)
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
			id %s PRIMARY KEY, kind %s NOT NULL DEFAULT '', summary %s NOT NULL, details %s NOT NULL,
			level %s NOT NULL DEFAULT '', app_name %s NOT NULL DEFAULT '', app_version %s NOT NULL DEFAULT '',
			state %s NOT NULL, ladder %s NOT NULL, stage_name %s NOT NULL DEFAULT '', stage_tenant %s NOT NULL DEFAULT '',
			rejected_by %s NOT NULL DEFAULT '', reject_reason %s NOT NULL, merged_into %s NOT NULL DEFAULT '',
			issue_number BIGINT NOT NULL DEFAULT 0, issue_url %s NOT NULL, quote_minor BIGINT NULL,
			version BIGINT NOT NULL DEFAULT 0, created_at BIGINT NOT NULL, updated_at BIGINT NOT NULL)`,
			s.items, k, k, text, text, k, k, k, k, text, k, k, k, text, k, text),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
			id %s PRIMARY KEY, seq BIGINT NOT NULL, item_id %s NOT NULL, intake_id %s NOT NULL,
			ticket_id %s NOT NULL DEFAULT '', tenant_id %s NOT NULL DEFAULT '', user_key %s NOT NULL DEFAULT '',
			language %s NOT NULL DEFAULT '', original %s NOT NULL, recording_id %s NOT NULL DEFAULT '',
			ladder %s NOT NULL, dropped INT NOT NULL DEFAULT 0, payer %s NOT NULL DEFAULT '',
			offer_minor BIGINT NULL, created_at BIGINT NOT NULL, UNIQUE (intake_id))`,
			s.sources, k, k, k, k, k, k, k, text, k, text, k),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
			id %s PRIMARY KEY, seq BIGINT NOT NULL, item_id %s NOT NULL, from_state %s NOT NULL DEFAULT '',
			to_state %s NOT NULL DEFAULT '', stage_name %s NOT NULL DEFAULT '', stage_tenant %s NOT NULL DEFAULT '',
			actor %s NOT NULL DEFAULT '', reason %s NOT NULL, created_at BIGINT NOT NULL)`,
			s.history, k, k, k, k, k, k, k, text),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
			item_id %s NOT NULL, stage_name %s NOT NULL, stage_tenant %s NOT NULL, seq BIGINT NOT NULL,
			choice %s NOT NULL DEFAULT '', price BIGINT NOT NULL DEFAULT 0, above BIGINT NOT NULL DEFAULT 0,
			actor %s NOT NULL DEFAULT '', created_at BIGINT NOT NULL, PRIMARY KEY (item_id, stage_name, stage_tenant))`,
			s.decisions, k, k, k, k, k),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
			intake_id %s PRIMARY KEY, seq BIGINT NOT NULL, ticket_id %s NOT NULL DEFAULT '',
			tenant_id %s NOT NULL DEFAULT '', summary %s NOT NULL, reason %s NOT NULL, created_at BIGINT NOT NULL)`,
			s.refusals, k, k, k, text, text),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
			name %s PRIMARY KEY, value %s NOT NULL, num BIGINT NOT NULL DEFAULT 0)`,
			s.settings, k, text),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
			id %s PRIMARY KEY, seq BIGINT NOT NULL, item_id %s NOT NULL DEFAULT '', kind %s NOT NULL DEFAULT '',
			payload %s NOT NULL, tries INT NOT NULL DEFAULT 0, run_at BIGINT NOT NULL DEFAULT 0,
			holder %s NOT NULL DEFAULT '', lease_until BIGINT NOT NULL DEFAULT 0, parked INT NOT NULL DEFAULT 0,
			done INT NOT NULL DEFAULT 0, last_error %s NOT NULL, UNIQUE (seq))`,
			s.jobs, k, k, k, text, k, text),
	}
	for _, q := range stmts {
		if _, err := s.db.ExecContext(ctx, q); err != nil {
			return err
		}
	}
	// The counter row that numbers jobs, sources, history, refusals and decisions.
	if _, err := s.db.ExecContext(ctx, s.d.InsertIgnore(s.settings, "name", "value", "num"), settingSeq, "", 0); err != nil {
		return err
	}
	idx := []struct{ table, name, cols string }{
		{s.items, "state", "state, kind"},
		{s.items, "stage", "stage_name, stage_tenant, state"},
		{s.sources, "item", "item_id, created_at"},
		{s.history, "item", "item_id, created_at"},
		{s.history, "stage", "stage_name, stage_tenant"},
		{s.refusals, "created", "created_at"},
		{s.jobs, "item", "item_id, seq"},
		{s.jobs, "ready", "done, parked, run_at"},
	}
	for _, i := range idx {
		name := i.table + "_" + i.name + "_idx"
		q := fmt.Sprintf("CREATE INDEX IF NOT EXISTS %s ON %s (%s)", name, i.table, i.cols)
		if s.d == database.MySQL {
			q = fmt.Sprintf("CREATE INDEX %s ON %s (%s)", name, i.table, i.cols)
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

// ---- helpers ----

// querier is what *sql.DB and *sql.Tx share.
type querier interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

type scanner interface{ Scan(dest ...any) error }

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

func flag(b bool) int {
	if b {
		return 1
	}
	return 0
}

func nullInt(p *int64) sql.NullInt64 {
	if p == nil {
		return sql.NullInt64{}
	}
	return sql.NullInt64{Int64: *p, Valid: true}
}

func intPtr(n sql.NullInt64) *int64 {
	if !n.Valid {
		return nil
	}
	v := n.Int64
	return &v
}

func encodeStages(st []Stage) (string, error) {
	if len(st) == 0 {
		return "[]", nil
	}
	b, err := json.Marshal(st)
	return string(b), err
}

func decodeStages(s string) ([]Stage, error) {
	var st []Stage
	if s == "" {
		return nil, nil
	}
	if err := json.Unmarshal([]byte(s), &st); err != nil {
		return nil, err
	}
	if len(st) == 0 {
		return nil, nil
	}
	return st, nil
}

// insertedOne reports whether an INSERT ... (ignore) added its row.
func insertedOne(res sql.Result, err error) (bool, error) {
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// reader implements Reader over a database or a transaction.
type reader struct {
	s *SQLStore
	x querier
}

var _ Reader = reader{}

// nextSeq takes the next number of the counter row. The row stays locked
// until the transaction ends.
func (r reader) nextSeq(ctx context.Context) (int64, error) {
	if _, err := r.x.ExecContext(ctx, r.s.q("UPDATE "+r.s.settings+" SET num = num + 1 WHERE name = ?"), settingSeq); err != nil {
		return 0, err
	}
	var n int64
	err := r.x.QueryRowContext(ctx, r.s.q("SELECT num FROM "+r.s.settings+" WHERE name = ?"), settingSeq).Scan(&n)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, errors.New("requests: the counter row is missing; run Migrate")
	}
	return n, err
}

func (r reader) exists(ctx context.Context, query string, args ...any) (bool, error) {
	var one int
	err := r.x.QueryRowContext(ctx, r.s.q(query), args...).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// ---- items ----

const itemCols = "id, kind, summary, details, level, app_name, app_version, state, ladder, rejected_by, " +
	"reject_reason, merged_into, issue_number, issue_url, quote_minor, version, created_at, updated_at"

func scanItem(r scanner) (*Item, error) {
	var i Item
	var state, ladder string
	var quote sql.NullInt64
	var created, updated int64
	if err := r.Scan(&i.ID, &i.Kind, &i.Summary, &i.Details, &i.Level, &i.AppName, &i.AppVersion, &state, &ladder,
		&i.RejectedBy, &i.RejectReason, &i.MergedInto, &i.IssueNumber, &i.IssueURL, &quote, &i.Version,
		&created, &updated); err != nil {
		return nil, err
	}
	var err error
	if i.Ladder, err = decodeStages(ladder); err != nil {
		return nil, fmt.Errorf("requests: item %s: bad ladder: %w", i.ID, err)
	}
	i.State = State(state)
	i.Quote = intPtr(quote)
	i.CreatedAt, i.UpdatedAt = fromMicro(created), fromMicro(updated)
	return &i, nil
}

func (r reader) Item(ctx context.Context, id string) (*Item, error) {
	i, err := scanItem(r.x.QueryRowContext(ctx, r.s.q("SELECT "+itemCols+" FROM "+r.s.items+" WHERE id = ?"), id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return i, err
}

func (r reader) ItemByIssue(ctx context.Context, number int) (*Item, error) {
	i, err := scanItem(r.x.QueryRowContext(ctx, r.s.q("SELECT "+itemCols+" FROM "+r.s.items+" WHERE issue_number = ? AND issue_number > 0 ORDER BY created_at, id LIMIT 1"), number))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return i, err
}

func (r reader) Items(ctx context.Context, f ItemFilter) ([]*Item, error) {
	var where []string
	var args []any
	if len(f.States) > 0 {
		ph := strings.TrimSuffix(strings.Repeat("?, ", len(f.States)), ", ")
		where = append(where, "state IN ("+ph+")")
		for _, st := range f.States {
			args = append(args, string(st))
		}
	}
	if f.Kind != "" {
		where = append(where, "kind = ?")
		args = append(args, f.Kind)
	}
	if f.Stage != nil {
		where = append(where, "state = ? AND stage_name = ? AND stage_tenant = ?")
		args = append(args, string(StatePending), f.Stage.Name, f.Stage.TenantID)
	}
	if f.DecidedBy != nil {
		where = append(where, "EXISTS (SELECT 1 FROM "+r.s.history+" h WHERE h.item_id = "+r.s.items+".id AND h.stage_name = ? AND h.stage_tenant = ?)")
		args = append(args, f.DecidedBy.Name, f.DecidedBy.TenantID)
	}
	query := "SELECT " + itemCols + " FROM " + r.s.items
	if len(where) > 0 {
		query += " WHERE " + strings.Join(where, " AND ")
	}
	// Bugs by severity, then everything else; oldest first within a group.
	query += fmt.Sprintf(" ORDER BY CASE WHEN kind = '%s' THEN (CASE level WHEN 'urgent' THEN 0 WHEN 'high' THEN 1 WHEN 'low' THEN 3 ELSE 2 END) ELSE 4 END, created_at, id",
		support.IntakeBug)
	if f.Limit > 0 || f.Offset > 0 {
		limit := f.Limit
		if limit <= 0 {
			limit = 1 << 62
		}
		query += " LIMIT ? OFFSET ?"
		args = append(args, limit, max(f.Offset, 0))
	}
	rows, err := r.x.QueryContext(ctx, r.s.q(query), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Item
	for rows.Next() {
		i, err := scanItem(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, i)
	}
	return out, rows.Err()
}

// ---- sources ----

const sourceCols = "id, item_id, intake_id, ticket_id, tenant_id, user_key, language, original, recording_id, " +
	"ladder, dropped, payer, offer_minor, created_at"

func scanSource(r scanner) (*Source, error) {
	var x Source
	var ladder string
	var dropped int
	var offer sql.NullInt64
	var created int64
	if err := r.Scan(&x.ID, &x.ItemID, &x.IntakeID, &x.TicketID, &x.TenantID, &x.UserKey, &x.Language, &x.Original,
		&x.RecordingID, &ladder, &dropped, &x.Payer, &offer, &created); err != nil {
		return nil, err
	}
	var err error
	if x.Ladder, err = decodeStages(ladder); err != nil {
		return nil, fmt.Errorf("requests: source %s: bad ladder: %w", x.ID, err)
	}
	x.Dropped = dropped != 0
	x.Offer = intPtr(offer)
	x.CreatedAt = fromMicro(created)
	return &x, nil
}

func (r reader) Sources(ctx context.Context, itemID string) ([]*Source, error) {
	return r.listSources(ctx, " WHERE item_id = ? ORDER BY created_at, seq", itemID)
}

func (r reader) UserSources(ctx context.Context, tenantID, userKey string, limit int) ([]*Source, error) {
	where, args := " WHERE user_key = ? AND tenant_id = ? ORDER BY created_at DESC, seq DESC", []any{userKey, tenantID}
	if limit > 0 {
		where += " LIMIT ?"
		args = append(args, limit)
	}
	return r.listSources(ctx, where, args...)
}

func (r reader) listSources(ctx context.Context, where string, args ...any) ([]*Source, error) {
	rows, err := r.x.QueryContext(ctx, r.s.q("SELECT "+sourceCols+" FROM "+r.s.sources+where), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Source
	for rows.Next() {
		x, err := scanSource(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, x)
	}
	return out, rows.Err()
}

func (r reader) SourceByIntake(ctx context.Context, intakeID string) (*Source, error) {
	x, err := scanSource(r.x.QueryRowContext(ctx, r.s.q("SELECT "+sourceCols+" FROM "+r.s.sources+" WHERE intake_id = ?"), intakeID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return x, err
}

// ---- history, decisions, refusals ----

func (r reader) History(ctx context.Context, itemID string) ([]*History, error) {
	rows, err := r.x.QueryContext(ctx, r.s.q(`SELECT id, item_id, from_state, to_state, stage_name, stage_tenant, actor, reason, created_at
		FROM `+r.s.history+` WHERE item_id = ? ORDER BY created_at, seq`), itemID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*History
	for rows.Next() {
		var h History
		var from, to string
		var at int64
		if err := rows.Scan(&h.ID, &h.ItemID, &from, &to, &h.Stage.Name, &h.Stage.TenantID, &h.By, &h.Reason, &at); err != nil {
			return nil, err
		}
		h.From, h.To, h.At = State(from), State(to), fromMicro(at)
		out = append(out, &h)
	}
	return out, rows.Err()
}

func (r reader) Decisions(ctx context.Context, itemID string) ([]*Decision, error) {
	rows, err := r.x.QueryContext(ctx, r.s.q(`SELECT item_id, stage_name, stage_tenant, choice, price, above, actor, created_at
		FROM `+r.s.decisions+` WHERE item_id = ? ORDER BY seq`), itemID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Decision
	for rows.Next() {
		var d Decision
		var at int64
		if err := rows.Scan(&d.ItemID, &d.Stage.Name, &d.Stage.TenantID, &d.Choice, &d.Price, &d.Above, &d.By, &at); err != nil {
			return nil, err
		}
		d.At = fromMicro(at)
		out = append(out, &d)
	}
	return out, rows.Err()
}

func (r reader) Refusals(ctx context.Context, limit, offset int) ([]*Refusal, error) {
	query := "SELECT intake_id, ticket_id, tenant_id, summary, reason, created_at FROM " + r.s.refusals + " ORDER BY created_at DESC, seq DESC"
	var args []any
	if limit > 0 || offset > 0 {
		if limit <= 0 {
			limit = 1 << 62
		}
		query += " LIMIT ? OFFSET ?"
		args = append(args, limit, max(offset, 0))
	}
	rows, err := r.x.QueryContext(ctx, r.s.q(query), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Refusal
	for rows.Next() {
		var f Refusal
		var at int64
		if err := rows.Scan(&f.IntakeID, &f.TicketID, &f.TenantID, &f.Summary, &f.Reason, &at); err != nil {
			return nil, err
		}
		f.CreatedAt = fromMicro(at)
		out = append(out, &f)
	}
	return out, rows.Err()
}

// ---- settings ----

func (r reader) Boundaries(ctx context.Context) (*Boundaries, error) {
	var raw string
	err := r.x.QueryRowContext(ctx, r.s.q("SELECT value FROM "+r.s.settings+" WHERE name = ?"), settingBoundaries).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return &Boundaries{}, nil
	}
	if err != nil {
		return nil, err
	}
	b := &Boundaries{}
	if err := json.Unmarshal([]byte(raw), b); err != nil {
		return nil, fmt.Errorf("requests: bad boundaries: %w", err)
	}
	return b, nil
}

func (r reader) Mark(ctx context.Context) (time.Time, error) {
	var n int64
	err := r.x.QueryRowContext(ctx, r.s.q("SELECT num FROM "+r.s.settings+" WHERE name = ?"), settingMark).Scan(&n)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, nil
	}
	return fromMicro(n), err
}

// ---- transactions ----

type sqlTx struct {
	reader
}

var _ Tx = (*sqlTx)(nil)

// Tx runs fn in a transaction. It begins by locking the counter row, on every
// dialect, so every transaction takes that lock before any item row lock (no
// lock-order deadlocks) and, on SQLite, never reads first and then fights
// over the write lock. Transactions therefore run one after another.
func (s *SQLStore) Tx(ctx context.Context, fn func(tx Tx) error) error {
	t, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if _, err := t.ExecContext(ctx, "UPDATE "+s.settings+" SET num = num WHERE name = '"+settingSeq+"'"); err != nil {
		_ = t.Rollback()
		return err
	}
	if err := fn(&sqlTx{reader{s, t}}); err != nil {
		_ = t.Rollback()
		return err
	}
	return t.Commit()
}

func (t *sqlTx) InsertItem(ctx context.Context, i *Item) error {
	ladder, err := encodeStages(i.Ladder)
	if err != nil {
		return err
	}
	st := i.Stage()
	ok, err := insertedOne(t.x.ExecContext(ctx,
		t.s.d.InsertIgnore(t.s.items, "id", "kind", "summary", "details", "level", "app_name", "app_version", "state", "ladder",
			"stage_name", "stage_tenant", "rejected_by", "reject_reason", "merged_into", "issue_number", "issue_url",
			"quote_minor", "version", "created_at", "updated_at"),
		i.ID, i.Kind, i.Summary, i.Details, i.Level, i.AppName, i.AppVersion, string(i.State), ladder,
		st.Name, st.TenantID, i.RejectedBy, i.RejectReason, i.MergedInto, i.IssueNumber, i.IssueURL,
		nullInt(i.Quote), i.Version, micro(i.CreatedAt), micro(i.UpdatedAt)))
	if err != nil {
		return err
	}
	if !ok {
		return ErrConflict
	}
	return nil
}

func (t *sqlTx) UpdateItem(ctx context.Context, i *Item) error {
	ladder, err := encodeStages(i.Ladder)
	if err != nil {
		return err
	}
	st := i.Stage()
	res, err := t.x.ExecContext(ctx, t.s.q(`UPDATE `+t.s.items+` SET kind = ?, summary = ?, details = ?, level = ?, app_name = ?,
		app_version = ?, state = ?, ladder = ?, stage_name = ?, stage_tenant = ?, rejected_by = ?, reject_reason = ?,
		merged_into = ?, issue_number = ?, issue_url = ?, quote_minor = ?, created_at = ?, updated_at = ?,
		version = version + 1 WHERE id = ? AND version = ?`),
		i.Kind, i.Summary, i.Details, i.Level, i.AppName, i.AppVersion, string(i.State), ladder,
		st.Name, st.TenantID, i.RejectedBy, i.RejectReason, i.MergedInto, i.IssueNumber, i.IssueURL,
		nullInt(i.Quote), micro(i.CreatedAt), micro(i.UpdatedAt), i.ID, i.Version)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		found, err := t.exists(ctx, "SELECT 1 FROM "+t.s.items+" WHERE id = ?", i.ID)
		if err != nil {
			return err
		}
		if !found {
			return ErrNotFound
		}
		return ErrConflict
	}
	i.Version++
	return nil
}

func (t *sqlTx) InsertSource(ctx context.Context, x *Source) error {
	ladder, err := encodeStages(x.Ladder)
	if err != nil {
		return err
	}
	seq, err := t.nextSeq(ctx)
	if err != nil {
		return err
	}
	ok, err := insertedOne(t.x.ExecContext(ctx,
		t.s.d.InsertIgnore(t.s.sources, "id", "seq", "item_id", "intake_id", "ticket_id", "tenant_id", "user_key", "language",
			"original", "recording_id", "ladder", "dropped", "payer", "offer_minor", "created_at"),
		x.ID, seq, x.ItemID, x.IntakeID, x.TicketID, x.TenantID, x.UserKey, x.Language,
		x.Original, x.RecordingID, ladder, flag(x.Dropped), x.Payer, nullInt(x.Offer), micro(x.CreatedAt)))
	if err != nil {
		return err
	}
	if !ok {
		return ErrConflict
	}
	return nil
}

func (t *sqlTx) UpdateSource(ctx context.Context, x *Source) error {
	ladder, err := encodeStages(x.Ladder)
	if err != nil {
		return err
	}
	res, err := t.x.ExecContext(ctx, t.s.q(`UPDATE `+t.s.sources+` SET item_id = ?, intake_id = ?, ticket_id = ?, tenant_id = ?,
		user_key = ?, language = ?, original = ?, recording_id = ?, ladder = ?, dropped = ?, payer = ?, offer_minor = ?,
		created_at = ? WHERE id = ?`),
		x.ItemID, x.IntakeID, x.TicketID, x.TenantID, x.UserKey, x.Language, x.Original, x.RecordingID, ladder,
		flag(x.Dropped), x.Payer, nullInt(x.Offer), micro(x.CreatedAt), x.ID)
	if err != nil {
		return err
	}
	// MySQL reports changed rows, so zero does not yet mean "no such source".
	if n, err := res.RowsAffected(); err != nil || n > 0 {
		return err
	}
	found, err := t.exists(ctx, "SELECT 1 FROM "+t.s.sources+" WHERE id = ?", x.ID)
	if err != nil {
		return err
	}
	if !found {
		return ErrNotFound
	}
	return nil
}

func (t *sqlTx) AddHistory(ctx context.Context, h *History) error {
	seq, err := t.nextSeq(ctx)
	if err != nil {
		return err
	}
	_, err = t.x.ExecContext(ctx, t.s.q(`INSERT INTO `+t.s.history+` (id, seq, item_id, from_state, to_state, stage_name,
		stage_tenant, actor, reason, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`),
		h.ID, seq, h.ItemID, string(h.From), string(h.To), h.Stage.Name, h.Stage.TenantID, h.By, h.Reason, micro(h.At))
	return err
}

func (t *sqlTx) PutDecision(ctx context.Context, d *Decision) error {
	found, err := t.exists(ctx, "SELECT 1 FROM "+t.s.decisions+" WHERE item_id = ? AND stage_name = ? AND stage_tenant = ?",
		d.ItemID, d.Stage.Name, d.Stage.TenantID)
	if err != nil {
		return err
	}
	if found { // a second put replaces the choice and keeps the place in the order
		_, err = t.x.ExecContext(ctx, t.s.q(`UPDATE `+t.s.decisions+` SET choice = ?, price = ?, above = ?, actor = ?, created_at = ?
			WHERE item_id = ? AND stage_name = ? AND stage_tenant = ?`),
			d.Choice, d.Price, d.Above, d.By, micro(d.At), d.ItemID, d.Stage.Name, d.Stage.TenantID)
		return err
	}
	seq, err := t.nextSeq(ctx)
	if err != nil {
		return err
	}
	_, err = t.x.ExecContext(ctx, t.s.q(`INSERT INTO `+t.s.decisions+` (item_id, stage_name, stage_tenant, seq, choice, price,
		above, actor, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`),
		d.ItemID, d.Stage.Name, d.Stage.TenantID, seq, d.Choice, d.Price, d.Above, d.By, micro(d.At))
	return err
}

func (t *sqlTx) ClearDecisions(ctx context.Context, itemID string) error {
	_, err := t.x.ExecContext(ctx, t.s.q("DELETE FROM "+t.s.decisions+" WHERE item_id = ?"), itemID)
	return err
}

func (t *sqlTx) InsertRefusal(ctx context.Context, f *Refusal) error {
	seq, err := t.nextSeq(ctx)
	if err != nil {
		return err
	}
	_, err = t.x.ExecContext(ctx,
		t.s.d.InsertIgnore(t.s.refusals, "intake_id", "seq", "ticket_id", "tenant_id", "summary", "reason", "created_at"),
		f.IntakeID, seq, f.TicketID, f.TenantID, f.Summary, f.Reason, micro(f.CreatedAt))
	return err
}

func (t *sqlTx) putSetting(ctx context.Context, name, value string, num int64) error {
	_, err := t.x.ExecContext(ctx, t.s.d.Upsert(t.s.settings, "name", "value", "num"), name, value, num)
	return err
}

func (t *sqlTx) PutBoundaries(ctx context.Context, b *Boundaries) error {
	raw, err := json.Marshal(b)
	if err != nil {
		return err
	}
	return t.putSetting(ctx, settingBoundaries, string(raw), 0)
}

func (t *sqlTx) SetMark(ctx context.Context, at time.Time) error {
	return t.putSetting(ctx, settingMark, "", micro(at))
}

func (t *sqlTx) Enqueue(ctx context.Context, j *Job) error {
	seq, err := t.nextSeq(ctx)
	if err != nil {
		return err
	}
	ok, err := insertedOne(t.x.ExecContext(ctx,
		t.s.d.InsertIgnore(t.s.jobs, "id", "seq", "item_id", "kind", "payload", "tries", "run_at", "holder", "lease_until",
			"parked", "done", "last_error"),
		j.ID, seq, j.ItemID, j.Kind, j.Payload, j.Tries, micro(j.RunAt), j.Holder, micro(j.LeaseUntil),
		flag(j.Parked), flag(j.Done), j.LastError))
	if err != nil {
		return err
	}
	if ok { // a known ID, finished or not, is ignored and keeps its own Seq
		j.Seq = seq
	}
	return nil
}

// ---- jobs ----

const jobCols = "id, seq, item_id, kind, payload, tries, run_at, holder, lease_until, parked, done, last_error"

func scanJob(r scanner) (*Job, error) {
	var j Job
	var runAt, lease int64
	var parked, done int
	if err := r.Scan(&j.ID, &j.Seq, &j.ItemID, &j.Kind, &j.Payload, &j.Tries, &runAt, &j.Holder, &lease,
		&parked, &done, &j.LastError); err != nil {
		return nil, err
	}
	j.RunAt, j.LeaseUntil = fromMicro(runAt), fromMicro(lease)
	j.Parked, j.Done = parked != 0, done != 0
	return &j, nil
}

// ClaimJob picks the candidates, oldest first, and claims the first one it
// wins with a conditional UPDATE; another worker that won it first makes
// this one try the next. A job of an item that someone un-parks between the
// pick and the claim may still be claimed once; the worker handles jobs
// idempotently.
func (s *SQLStore) ClaimJob(ctx context.Context, holder string, lease time.Duration, now time.Time) (*Job, error) {
	// A zero lease would write the values the row already has, which MySQL
	// reports as no change, and the loop below would pick the row forever.
	if lease <= 0 {
		return nil, fmt.Errorf("%w: lease must be positive", ErrInvalid)
	}
	const batch = 10
	pick := s.q(`SELECT j.id FROM ` + s.jobs + ` j WHERE j.done = 0 AND j.parked = 0 AND j.run_at <= ? AND j.lease_until <= ?
		AND (j.item_id = '' OR NOT EXISTS (SELECT 1 FROM ` + s.jobs + ` o WHERE o.item_id = j.item_id AND o.seq < j.seq
			AND o.parked = 0 AND o.done = 0))
		ORDER BY j.seq LIMIT ` + fmt.Sprint(batch))
	claim := s.q("UPDATE " + s.jobs + " SET holder = ?, lease_until = ? WHERE id = ? AND done = 0 AND parked = 0 AND lease_until <= ?")
	for {
		ids, err := s.pickIDs(ctx, pick, micro(now), micro(now))
		if err != nil {
			return nil, err
		}
		if len(ids) == 0 {
			return nil, nil
		}
		for _, id := range ids {
			res, err := s.db.ExecContext(ctx, claim, holder, micro(now.Add(lease)), id, micro(now))
			if err != nil {
				return nil, err
			}
			if n, err := res.RowsAffected(); err != nil {
				return nil, err
			} else if n == 0 {
				continue
			}
			j, err := scanJob(s.db.QueryRowContext(ctx, s.q("SELECT "+jobCols+" FROM "+s.jobs+" WHERE id = ?"), id))
			if err != nil {
				return nil, err
			}
			return j, nil
		}
		// Every candidate went to someone else; look again.
	}
}

func (s *SQLStore) pickIDs(ctx context.Context, query string, args ...any) ([]string, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (s *SQLStore) FinishJob(ctx context.Context, id, holder string) error {
	if holder == "" {
		return nil
	}
	_, err := s.db.ExecContext(ctx, s.q("UPDATE "+s.jobs+" SET done = 1, holder = '', lease_until = 0 WHERE id = ? AND holder = ? AND done = 0"), id, holder)
	return err
}

func (s *SQLStore) FailJob(ctx context.Context, id, holder, errText string, runAt time.Time, park bool) error {
	if holder == "" {
		return nil
	}
	_, err := s.db.ExecContext(ctx, s.q(`UPDATE `+s.jobs+` SET tries = tries + 1, last_error = ?, run_at = ?, parked = ?,
		holder = '', lease_until = 0 WHERE id = ? AND holder = ? AND done = 0`),
		errText, micro(runAt), flag(park), id, holder)
	return err
}

func (s *SQLStore) ParkedJobs(ctx context.Context) ([]*Job, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT "+jobCols+" FROM "+s.jobs+" WHERE parked = 1 AND done = 0 ORDER BY seq")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Job
	for rows.Next() {
		j, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, j)
	}
	return out, rows.Err()
}

func (s *SQLStore) RetryJob(ctx context.Context, id string, now time.Time) error {
	// Look first: MySQL counts changed rows, so a no-op UPDATE reports zero.
	found, err := reader{s, s.db}.exists(ctx, "SELECT 1 FROM "+s.jobs+" WHERE id = ?", id)
	if err != nil {
		return err
	}
	if !found {
		return ErrNotFound
	}
	_, err = s.db.ExecContext(ctx, s.q("UPDATE "+s.jobs+" SET parked = 0, tries = 0, run_at = ?, holder = '', lease_until = 0 WHERE id = ?"), micro(now), id)
	return err
}

// ---- Reader on the store itself ----

func (s *SQLStore) rd() reader { return reader{s, s.db} }

func (s *SQLStore) Item(ctx context.Context, id string) (*Item, error) { return s.rd().Item(ctx, id) }
func (s *SQLStore) ItemByIssue(ctx context.Context, number int) (*Item, error) {
	return s.rd().ItemByIssue(ctx, number)
}
func (s *SQLStore) Items(ctx context.Context, f ItemFilter) ([]*Item, error) {
	return s.rd().Items(ctx, f)
}
func (s *SQLStore) Sources(ctx context.Context, itemID string) ([]*Source, error) {
	return s.rd().Sources(ctx, itemID)
}
func (s *SQLStore) UserSources(ctx context.Context, tenantID, userKey string, limit int) ([]*Source, error) {
	return s.rd().UserSources(ctx, tenantID, userKey, limit)
}
func (s *SQLStore) SourceByIntake(ctx context.Context, intakeID string) (*Source, error) {
	return s.rd().SourceByIntake(ctx, intakeID)
}
func (s *SQLStore) History(ctx context.Context, itemID string) ([]*History, error) {
	return s.rd().History(ctx, itemID)
}
func (s *SQLStore) Decisions(ctx context.Context, itemID string) ([]*Decision, error) {
	return s.rd().Decisions(ctx, itemID)
}
func (s *SQLStore) Refusals(ctx context.Context, limit, offset int) ([]*Refusal, error) {
	return s.rd().Refusals(ctx, limit, offset)
}
func (s *SQLStore) Boundaries(ctx context.Context) (*Boundaries, error) {
	return s.rd().Boundaries(ctx)
}
func (s *SQLStore) Mark(ctx context.Context) (time.Time, error) { return s.rd().Mark(ctx) }
