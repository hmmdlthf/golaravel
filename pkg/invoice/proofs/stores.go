package proofs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/hmmdlthf/golaravel/pkg/database"
)

// MemoryStore keeps proofs in memory (tests, demos).
type MemoryStore struct {
	mu   sync.Mutex
	rows map[string]Proof
}

// NewMemoryStore returns an empty store.
func NewMemoryStore() *MemoryStore { return &MemoryStore{rows: map[string]Proof{}} }

func clone(p Proof) *Proof {
	p.Files = slices.Clone(p.Files)
	return &p
}

func (s *MemoryStore) Create(_ context.Context, p *Proof) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.rows {
		if r.ID == p.ID || r.Key == p.Key {
			return ErrDuplicate
		}
	}
	s.rows[p.ID] = *clone(*p)
	return nil
}

func (s *MemoryStore) Update(_ context.Context, p *Proof) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, ok := s.rows[p.ID]
	if !ok {
		return ErrNotFound
	}
	if cur.Version != p.Version {
		return ErrConflict
	}
	p.Version++
	s.rows[p.ID] = *clone(*p)
	return nil
}

func (s *MemoryStore) Get(_ context.Context, id string) (*Proof, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p, ok := s.rows[id]
	if !ok {
		return nil, ErrNotFound
	}
	return clone(p), nil
}

func (s *MemoryStore) List(_ context.Context, q Query) ([]*Proof, int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*Proof
	for _, p := range s.rows {
		if q.matches(&p) {
			out = append(out, clone(p))
		}
	}
	slices.SortFunc(out, func(a, b *Proof) int {
		if (a.Status == Pending) != (b.Status == Pending) {
			if a.Status == Pending {
				return -1
			}
			return 1
		}
		if c := b.SubmittedAt.Compare(a.SubmittedAt); c != 0 {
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

// SQLStore keeps proofs in one table (invoice_proofs by default) on SQLite,
// MySQL or Postgres.
type SQLStore struct {
	db    *sql.DB
	d     database.Dialect
	table string
}

// NewSQLStore returns the store. prefix, when given, goes in front of the
// table's name.
func NewSQLStore(db *sql.DB, dialect database.Dialect, prefix ...string) (*SQLStore, error) {
	s := &SQLStore{db: db, d: dialect, table: strings.Join(prefix, "") + "invoice_proofs"}
	if !database.ValidIdentifier(s.table) {
		return nil, fmt.Errorf("proofs: invalid table name %q", s.table)
	}
	return s, nil
}

// Migrate creates the table and its indexes if they do not exist.
func (s *SQLStore) Migrate(ctx context.Context) error {
	k, text := s.d.KeyType(), "TEXT"
	if s.d == database.MySQL {
		text = "LONGTEXT"
	}
	if _, err := s.db.ExecContext(ctx, fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
		id %s PRIMARY KEY, tenant_id %s NOT NULL DEFAULT '', invoice_id %s NOT NULL, customer_id %s NOT NULL DEFAULT '',
		status %s NOT NULL, dedupe_key %s NOT NULL, search %s NOT NULL, submitted_at BIGINT NOT NULL,
		version BIGINT NOT NULL DEFAULT 0, body %s NOT NULL)`, s.table, k, k, k, k, k, k, text, text)); err != nil {
		return err
	}
	for _, i := range []struct{ unique, name, cols string }{
		{"UNIQUE ", "key", "dedupe_key"}, {"", "invoice", "invoice_id"}, {"", "customer", "customer_id"}, {"", "status", "status, submitted_at"},
	} {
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

func (s *SQLStore) Create(ctx context.Context, p *Proof) error {
	body, err := json.Marshal(p)
	if err != nil {
		return err
	}
	// InsertIgnore: a taken key inserts nothing, on every database
	res, err := s.db.ExecContext(ctx, s.d.InsertIgnore(s.table, "id", "tenant_id", "invoice_id", "customer_id", "status", "dedupe_key",
		"search", "submitted_at", "version", "body"),
		p.ID, p.TenantID, p.InvoiceID, p.CustomerID, string(p.Status), p.Key, p.search(), p.SubmittedAt.UnixNano(), p.Version, string(body))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrDuplicate
	}
	return nil
}

func (s *SQLStore) Update(ctx context.Context, p *Proof) error {
	next := *p
	next.Version++
	body, err := json.Marshal(&next)
	if err != nil {
		return err
	}
	res, err := s.db.ExecContext(ctx, s.d.Rebind("UPDATE "+s.table+
		" SET status = ?, dedupe_key = ?, search = ?, version = ?, body = ? WHERE id = ? AND version = ?"),
		string(p.Status), p.Key, p.search(), next.Version, string(body), p.ID, p.Version)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrConflict
	}
	p.Version = next.Version
	return nil
}

func scan(row interface{ Scan(...any) error }) (*Proof, error) {
	var body, key string
	if err := row.Scan(&body, &key); err != nil {
		return nil, err
	}
	p := &Proof{}
	if err := json.Unmarshal([]byte(body), p); err != nil {
		return nil, err
	}
	p.Key = key
	return p, nil
}

func (s *SQLStore) Get(ctx context.Context, id string) (*Proof, error) {
	p, err := scan(s.db.QueryRowContext(ctx, s.d.Rebind("SELECT body, dedupe_key FROM "+s.table+" WHERE id = ?"), id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	return p, err
}

func (s *SQLStore) List(ctx context.Context, q Query) ([]*Proof, int, error) {
	var conds []string
	var args []any
	add := func(c string, a ...any) { conds, args = append(conds, c), append(args, a...) }
	if !q.AllTenants {
		add("tenant_id = ?", q.TenantID)
	}
	if len(q.InvoiceIDs) > 0 {
		ids := make([]any, len(q.InvoiceIDs))
		for i, id := range q.InvoiceIDs {
			ids[i] = id
		}
		add("invoice_id IN (?"+strings.Repeat(", ?", len(ids)-1)+")", ids...)
	}
	if q.CustomerID != "" {
		add("customer_id = ?", q.CustomerID)
	}
	if q.Status != "" {
		add("status = ?", string(q.Status))
	}
	if term := strings.ToLower(strings.TrimSpace(q.Search)); term != "" {
		add("search LIKE ? ESCAPE '!'", "%"+strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(term)+"%")
	}
	where := ""
	if len(conds) > 0 {
		where = " WHERE " + strings.Join(conds, " AND ")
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
	rows, err := s.db.QueryContext(ctx, s.d.Rebind("SELECT body, dedupe_key FROM "+s.table+where+
		" ORDER BY CASE WHEN status = 'pending' THEN 0 ELSE 1 END, submitted_at DESC, id DESC"+page), args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []*Proof
	for rows.Next() {
		p, err := scan(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, p)
	}
	return out, n, rows.Err()
}
