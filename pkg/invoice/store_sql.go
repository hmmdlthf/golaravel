package invoice

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/golaravel/golaravel/pkg/database"
)

// SQLStore keeps issuers, invoices and number sequences in three tables
// (invoice_issuers, invoices, invoice_sequences by default) on SQLite,
// MySQL or Postgres. An invoice's searchable fields are columns; the rest
// is a JSON body.
type SQLStore struct {
	db       *sql.DB
	d        database.Dialect
	issuers  string
	invoices string
	seqs     string
}

// NewSQLStore returns the store. prefix, when given, goes in front of the
// table names.
func NewSQLStore(db *sql.DB, dialect database.Dialect, prefix ...string) (*SQLStore, error) {
	p := ""
	if len(prefix) > 0 {
		p = prefix[0]
	}
	s := &SQLStore{db: db, d: dialect, issuers: p + "invoice_issuers", invoices: p + "invoices", seqs: p + "invoice_sequences"}
	for _, t := range []string{s.issuers, s.invoices, s.seqs} {
		if !database.ValidIdentifier(t) {
			return nil, fmt.Errorf("invoice: invalid table name %q", t)
		}
	}
	return s, nil
}

func (s *SQLStore) q(query string) string { return s.d.Rebind(query) }

// Migrate creates the tables and indexes if they do not exist.
func (s *SQLStore) Migrate(ctx context.Context) error {
	k := s.d.KeyType()
	text := "TEXT"
	if s.d == database.MySQL {
		text = "LONGTEXT"
	}
	stmts := []string{
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
			id %s PRIMARY KEY, tenant_id %s NOT NULL DEFAULT '', name %s NOT NULL, body %s NOT NULL,
			created_at BIGINT NOT NULL, updated_at BIGINT NOT NULL)`, s.issuers, k, k, k, text),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
			id %s PRIMARY KEY, tenant_id %s NOT NULL DEFAULT '', issuer_id %s NOT NULL, kind %s NOT NULL,
			number %s, status %s NOT NULL, currency %s NOT NULL, customer_id %s, ref %s, credit_for %s,
			total BIGINT NOT NULL, amount_due BIGINT NOT NULL, issued_at BIGINT, due_at BIGINT,
			created_at BIGINT NOT NULL, updated_at BIGINT NOT NULL, version BIGINT NOT NULL DEFAULT 0, body %s NOT NULL)`,
			s.invoices, k, k, k, k, k, k, k, k, k, k, text),
		fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (id %s PRIMARY KEY, seq BIGINT NOT NULL)`, s.seqs, k),
	}
	for _, q := range stmts {
		if _, err := s.db.ExecContext(ctx, q); err != nil {
			return err
		}
	}
	idx := []struct {
		table, name, cols string
		unique            bool
	}{
		{s.issuers, "tenant", "tenant_id", false},
		{s.invoices, "number", "issuer_id, number", true},
		{s.invoices, "tenant", "tenant_id, created_at", false},
		{s.invoices, "customer", "customer_id", false},
		{s.invoices, "status", "status, due_at", false},
		{s.invoices, "ref", "ref", false},
	}
	for _, i := range idx {
		name := i.table + "_" + i.name + "_idx"
		u := ""
		if i.unique {
			u = "UNIQUE "
		}
		q := fmt.Sprintf("CREATE %sINDEX IF NOT EXISTS %s ON %s (%s)", u, name, i.table, i.cols)
		if s.d == database.MySQL {
			q = fmt.Sprintf("CREATE %sINDEX %s ON %s (%s)", u, name, i.table, i.cols)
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

func (s *SQLStore) SaveIssuer(ctx context.Context, iss *Issuer) error {
	body, err := json.Marshal(iss)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, s.d.Upsert(s.issuers, "id", "tenant_id", "name", "body", "created_at", "updated_at"),
		iss.ID, iss.TenantID, iss.Name, string(body), iss.CreatedAt.UnixNano(), iss.UpdatedAt.UnixNano())
	return err
}

func (s *SQLStore) Issuer(ctx context.Context, id string) (*Issuer, error) {
	var body string
	err := s.db.QueryRowContext(ctx, s.q("SELECT body FROM "+s.issuers+" WHERE id = ?"), id).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	var iss Issuer
	return &iss, json.Unmarshal([]byte(body), &iss)
}

func (s *SQLStore) Issuers(ctx context.Context, tenant string, all bool) ([]*Issuer, error) {
	q, args := "SELECT body FROM "+s.issuers, []any{}
	if !all {
		q += " WHERE tenant_id = ?"
		args = append(args, tenant)
	}
	rows, err := s.db.QueryContext(ctx, s.q(q+" ORDER BY name"), args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Issuer
	for rows.Next() {
		var body string
		if err := rows.Scan(&body); err != nil {
			return nil, err
		}
		var iss Issuer
		if err := json.Unmarshal([]byte(body), &iss); err != nil {
			return nil, err
		}
		out = append(out, &iss)
	}
	return out, rows.Err()
}

func nullable(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func nanos(inv *Invoice) (issued, due any) {
	if !inv.IssuedAt.IsZero() {
		issued = inv.IssuedAt.UnixNano()
	}
	if !inv.DueAt.IsZero() {
		due = inv.DueAt.UnixNano()
	}
	return
}

func (s *SQLStore) Create(ctx context.Context, inv *Invoice) error {
	body, err := json.Marshal(inv)
	if err != nil {
		return err
	}
	issued, due := nanos(inv)
	_, err = s.db.ExecContext(ctx, s.q(`INSERT INTO `+s.invoices+` (id, tenant_id, issuer_id, kind, number, status, currency,
		customer_id, ref, credit_for, total, amount_due, issued_at, due_at, created_at, updated_at, version, body)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`),
		inv.ID, inv.TenantID, inv.IssuerID, string(inv.Kind), nullable(inv.Number), string(inv.Status), inv.Currency,
		nullable(inv.Customer.ID), nullable(inv.Ref), nullable(inv.CreditFor), inv.Total, inv.AmountDue, issued, due,
		inv.CreatedAt.UnixNano(), inv.UpdatedAt.UnixNano(), inv.Version, string(body))
	return err
}

func (s *SQLStore) Get(ctx context.Context, id string) (*Invoice, error) {
	var body string
	err := s.db.QueryRowContext(ctx, s.q("SELECT body FROM "+s.invoices+" WHERE id = ?"), id).Scan(&body)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	var inv Invoice
	return &inv, json.Unmarshal([]byte(body), &inv)
}

type execer interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

func (s *SQLStore) update(ctx context.Context, db execer, inv *Invoice) error {
	prev := inv.Version
	inv.Version++
	body, err := json.Marshal(inv)
	if err != nil {
		inv.Version = prev
		return err
	}
	issued, due := nanos(inv)
	res, err := db.ExecContext(ctx, s.q(`UPDATE `+s.invoices+` SET number = ?, status = ?, customer_id = ?, ref = ?,
		total = ?, amount_due = ?, issued_at = ?, due_at = ?, updated_at = ?, version = ?, body = ?
		WHERE id = ? AND version = ?`),
		nullable(inv.Number), string(inv.Status), nullable(inv.Customer.ID), nullable(inv.Ref), inv.Total, inv.AmountDue,
		issued, due, inv.UpdatedAt.UnixNano(), inv.Version, string(body), inv.ID, prev)
	if err != nil {
		inv.Version = prev
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		inv.Version = prev
		return ErrConflict
	}
	return nil
}

func (s *SQLStore) Update(ctx context.Context, inv *Invoice) error { return s.update(ctx, s.db, inv) }

func (s *SQLStore) Finalize(ctx context.Context, inv *Invoice, series string, number func(int64) string) (err error) {
	key := inv.IssuerID + "|" + series
	// Create the sequence row on its own first: inserting it inside the
	// transaction makes concurrent first finalizations deadlock on MySQL.
	if _, err = s.db.ExecContext(ctx, s.d.InsertIgnore(s.seqs, "id", "seq"), key, 0); err != nil {
		return err
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
			inv.Number = ""
		}
	}()
	// The UPDATE locks the row until commit, so concurrent finalizations
	// of one issuer take turns, and a rollback gives the number back.
	if _, err = tx.ExecContext(ctx, s.q("UPDATE "+s.seqs+" SET seq = seq + 1 WHERE id = ?"), key); err != nil {
		return err
	}
	var seq int64
	if err = tx.QueryRowContext(ctx, s.q("SELECT seq FROM "+s.seqs+" WHERE id = ?"), key).Scan(&seq); err != nil {
		return err
	}
	inv.Number = number(seq)
	if err = s.update(ctx, tx, inv); err != nil {
		return err
	}
	return tx.Commit()
}

func (s *SQLStore) DeleteDraft(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, s.q("DELETE FROM "+s.invoices+" WHERE id = ? AND status = ?"), id, string(Draft))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return ErrStatus
	}
	return nil
}

func (s *SQLStore) List(ctx context.Context, q Query) ([]*Invoice, int, error) {
	var conds []string
	var args []any
	add := func(c string, a ...any) { conds, args = append(conds, c), append(args, a...) }
	if !q.AllTenants {
		add("tenant_id = ?", q.TenantID)
	}
	if q.IssuerID != "" {
		add("issuer_id = ?", q.IssuerID)
	}
	if q.CustomerID != "" {
		add("customer_id = ?", q.CustomerID)
	}
	if q.Kind != "" {
		add("kind = ?", string(q.Kind))
	}
	if q.Status != "" {
		add("status = ?", string(q.Status))
	}
	if q.Ref != "" {
		add("ref = ?", q.Ref)
	}
	if q.Overdue {
		add("due_at IS NOT NULL AND due_at < ?", q.Now.UnixNano())
	}
	where := ""
	if len(conds) > 0 {
		where = " WHERE " + strings.Join(conds, " AND ")
	}
	var n int
	if err := s.db.QueryRowContext(ctx, s.q("SELECT COUNT(*) FROM "+s.invoices+where), args...).Scan(&n); err != nil {
		return nil, 0, err
	}
	lim := ""
	if q.Limit > 0 {
		lim = " LIMIT " + strconv.Itoa(q.Limit)
	} else if q.Offset > 0 {
		lim = " LIMIT 1000000000"
	}
	if q.Offset > 0 {
		lim += " OFFSET " + strconv.Itoa(q.Offset)
	}
	rows, err := s.db.QueryContext(ctx, s.q("SELECT body FROM "+s.invoices+where+" ORDER BY created_at DESC, id DESC"+lim), args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	var out []*Invoice
	for rows.Next() {
		var body string
		if err := rows.Scan(&body); err != nil {
			return nil, 0, err
		}
		var inv Invoice
		if err := json.Unmarshal([]byte(body), &inv); err != nil {
			return nil, 0, err
		}
		out = append(out, &inv)
	}
	return out, n, rows.Err()
}
