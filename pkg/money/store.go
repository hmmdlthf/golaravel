package money

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/golaravel/golaravel/pkg/database"
)

// Store keeps the latest Rates snapshot.
type Store interface {
	Load(ctx context.Context) (Rates, error)
	Save(ctx context.Context, r Rates, source string) error
}

// SQLStore keeps rates in one table: (currency, per_usd, fetched_at, source).
type SQLStore struct {
	db    *sql.DB
	d     database.Dialect
	table string
}

// NewSQLStore stores rates in table. Apps with their own migrations create
// the table themselves; others call Migrate.
func NewSQLStore(db *sql.DB, dialect database.Dialect, table string) *SQLStore {
	return &SQLStore{db: db, d: dialect, table: table}
}

// Migrate creates the table if it is missing.
func (s *SQLStore) Migrate(ctx context.Context) error {
	ts := "timestamp"
	if s.d == database.Postgres {
		ts = "timestamptz"
	}
	_, err := s.db.ExecContext(ctx, fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (
	currency varchar(8) PRIMARY KEY,
	per_usd double precision NOT NULL,
	fetched_at %s NOT NULL,
	source varchar(64) NOT NULL)`, s.table, ts))
	return err
}

// Load reads the stored snapshot; FetchedAt is the oldest row's, so a
// partly refreshed table never looks fresher than it is.
func (s *SQLStore) Load(ctx context.Context) (Rates, error) {
	rows, err := s.db.QueryContext(ctx, "SELECT currency, per_usd, fetched_at FROM "+s.table)
	if err != nil {
		return Rates{}, err
	}
	defer rows.Close()
	r := Rates{PerUSD: map[string]float64{}}
	for rows.Next() {
		var code string
		var v float64
		var at time.Time
		if err := rows.Scan(&code, &v, &at); err != nil {
			return Rates{}, err
		}
		r.PerUSD[code] = v
		if r.FetchedAt.IsZero() || at.Before(r.FetchedAt) {
			r.FetchedAt = at
		}
	}
	return r, rows.Err()
}

// Save replaces the stored snapshot with r in one transaction. Rows are
// upserted, so two instances saving at once don't collide; currencies r no
// longer has are removed.
func (s *SQLStore) Save(ctx context.Context, r Rates, source string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	ins := s.d.Rebind(s.d.Upsert(s.table, "currency", "per_usd", "fetched_at", "source"))
	at := r.FetchedAt.UTC()
	for code, v := range r.PerUSD {
		if _, err := tx.ExecContext(ctx, ins, code, v, at, source); err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, s.d.Rebind("DELETE FROM "+s.table+" WHERE fetched_at <> ?"), at); err != nil {
		return err
	}
	return tx.Commit()
}
