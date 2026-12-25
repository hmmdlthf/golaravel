package merchants

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/hmmdlthf/golaravel/pkg/database"
)

// Store keeps applications.
type Store interface {
	// Create adds one; ErrOpen when the tenant has an unfinished one for the
	// same driver.
	Create(ctx context.Context, a *Application) error
	// Update saves a if its Version is still the stored one, then raises it;
	// ErrConflict otherwise.
	Update(ctx context.Context, a *Application) error
	Get(ctx context.Context, id string) (*Application, error)
	// List returns the newest first, and the count without Limit.
	List(ctx context.Context, q Query) ([]*Application, int, error)
}

func (a *Application) clone() *Application {
	c := *a
	c.Details = maps.Clone(a.Details)
	if c.Details == nil {
		c.Details = map[string]string{}
	}
	c.History = slices.Clone(a.History)
	return &c
}

// openKey is unique among unfinished applications and "" → its id after.
func (a *Application) openKey() string {
	if a.Status.Final() {
		return a.ID
	}
	return a.TenantID + "|" + a.Driver
}

// MemoryStore keeps applications in memory, for tests.
type MemoryStore struct {
	mu   sync.Mutex
	rows map[string]*Application
}

// NewMemoryStore returns an empty store.
func NewMemoryStore() *MemoryStore { return &MemoryStore{rows: map[string]*Application{}} }

// Create implements Store.
func (s *MemoryStore) Create(_ context.Context, a *Application) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.rows {
		if r.openKey() == a.openKey() {
			return ErrOpen
		}
	}
	s.rows[a.ID] = a.clone()
	return nil
}

// Update implements Store.
func (s *MemoryStore) Update(_ context.Context, a *Application) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, ok := s.rows[a.ID]
	if !ok {
		return ErrNotFound
	}
	if cur.Version != a.Version {
		return ErrConflict
	}
	a.Version++
	s.rows[a.ID] = a.clone()
	return nil
}

// Get implements Store.
func (s *MemoryStore) Get(_ context.Context, id string) (*Application, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.rows[id]
	if !ok {
		return nil, ErrNotFound
	}
	return a.clone(), nil
}

// List implements Store.
func (s *MemoryStore) List(_ context.Context, q Query) ([]*Application, int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*Application
	for _, a := range s.rows {
		if (q.TenantID == "" || a.TenantID == q.TenantID) && (q.Status == "" || a.Status == q.Status) && !(q.Unfinished && a.Status.Final()) {
			out = append(out, a.clone())
		}
	}
	slices.SortFunc(out, func(a, b *Application) int {
		if c := b.CreatedAt.Compare(a.CreatedAt); c != 0 {
			return c
		}
		return strings.Compare(b.ID, a.ID)
	})
	n := len(out)
	out = out[min(max(q.Offset, 0), n):]
	if q.Limit > 0 {
		out = out[:min(q.Limit, len(out))]
	}
	return out, n, nil
}

// SQLStore keeps applications in one table, merchant_applications by
// default, on SQLite, MySQL or Postgres.
type SQLStore struct {
	db    *sql.DB
	d     database.Dialect
	table string
}

// NewSQLStore returns the store. prefix goes in front of the table name.
func NewSQLStore(db *sql.DB, dialect database.Dialect, prefix ...string) (*SQLStore, error) {
	t := strings.Join(prefix, "") + "merchant_applications"
	if !database.ValidIdentifier(t) {
		return nil, fmt.Errorf("merchants: invalid table name %q", t)
	}
	return &SQLStore{db: db, d: dialect, table: t}, nil
}

// Migrate creates the table and its indexes if they do not exist.
func (s *SQLStore) Migrate(ctx context.Context) error {
	k, text := s.d.KeyType(), "TEXT"
	if s.d == database.MySQL {
		text = "LONGTEXT"
	}
	if _, err := s.db.ExecContext(ctx, fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
		id %s PRIMARY KEY, tenant_id %s NOT NULL, driver %s NOT NULL, status %s NOT NULL, open_key %s NOT NULL,
		created_at BIGINT NOT NULL, version BIGINT NOT NULL DEFAULT 0, body %s NOT NULL)`, s.table, k, k, k, k, k, text)); err != nil {
		return err
	}
	for _, i := range []struct{ unique, name, cols string }{{"UNIQUE ", "open", "open_key"}, {"", "tenant", "tenant_id, created_at"}} {
		exists := "IF NOT EXISTS "
		if s.d == database.MySQL {
			exists = ""
		}
		_, err := s.db.ExecContext(ctx, fmt.Sprintf("CREATE %sINDEX %s%s_%s_idx ON %s (%s)", i.unique, exists, s.table, i.name, s.table, i.cols))
		if err != nil && !(s.d == database.MySQL && strings.Contains(err.Error(), "Duplicate key name")) {
			return err
		}
	}
	return nil
}

// Create implements Store.
func (s *SQLStore) Create(ctx context.Context, a *Application) error {
	body, err := json.Marshal(a)
	if err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx, s.d.InsertIgnore(s.table, "id", "tenant_id", "driver", "status", "open_key", "created_at", "version", "body"),
		a.ID, a.TenantID, a.Driver, string(a.Status), a.openKey(), a.CreatedAt.UnixNano(), a.Version, string(body))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrOpen
	}
	return nil
}

// Update implements Store.
func (s *SQLStore) Update(ctx context.Context, a *Application) error {
	next := *a
	next.Version++
	body, err := json.Marshal(&next)
	if err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx, s.d.Rebind("UPDATE "+s.table+" SET status = ?, open_key = ?, version = ?, body = ? WHERE id = ? AND version = ?"),
		string(a.Status), a.openKey(), next.Version, string(body), a.ID, a.Version)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrConflict
	}
	a.Version = next.Version
	return nil
}

func scan(row interface{ Scan(...any) error }) (*Application, error) {
	var body string
	if err := row.Scan(&body); err != nil {
		return nil, err
	}
	a := &Application{}
	return a, json.Unmarshal([]byte(body), a)
}

// Get implements Store.
func (s *SQLStore) Get(ctx context.Context, id string) (*Application, error) {
	a, err := scan(s.db.QueryRowContext(ctx, s.d.Rebind("SELECT body FROM "+s.table+" WHERE id = ?"), id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return a, err
}

// List implements Store.
func (s *SQLStore) List(ctx context.Context, q Query) ([]*Application, int, error) {
	where, args := " WHERE 1 = 1", []any{}
	if q.TenantID != "" {
		where, args = where+" AND tenant_id = ?", append(args, q.TenantID)
	}
	if q.Status != "" {
		where, args = where+" AND status = ?", append(args, string(q.Status))
	}
	if q.Unfinished {
		where, args = where+" AND status NOT IN (?, ?)", append(args, string(Approved), string(Rejected))
	}
	var n int
	if err := s.db.QueryRowContext(ctx, s.d.Rebind("SELECT COUNT(*) FROM "+s.table+where), args...).Scan(&n); err != nil {
		return nil, 0, err
	}
	page := ""
	if q.Limit > 0 {
		page = " LIMIT " + strconv.Itoa(q.Limit)
	} else if q.Offset > 0 {
		page = " LIMIT 1000000000"
	}
	if q.Offset > 0 {
		page += " OFFSET " + strconv.Itoa(q.Offset)
	}
	rows, err := s.db.QueryContext(ctx, s.d.Rebind("SELECT body FROM "+s.table+where+" ORDER BY created_at DESC, id DESC"+page), args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []*Application
	for rows.Next() {
		a, err := scan(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, a)
	}
	return out, n, rows.Err()
}
