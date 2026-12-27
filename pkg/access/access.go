// Package access is for features an account gets one by one: it asks, the
// people who run the app say yes or no, and they can take it back. Use it
// for a feature that costs money or isn't ready for everybody.
//
//	store, err := access.NewStore(db, database.Postgres, "feature_access")
//	asked, err := store.Ask(ctx, tenantID, "ai-pictures", "ann@example.com") // false: it was asked before
//	err = store.Decide(ctx, tenantID, "ai-pictures", access.Granted, "staff@example.com")
//	if store.Allows(ctx, tenantID, "ai-pictures") { ... }
//
// For what a plan includes, use pkg/features.
package access

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/database"
)

// State is where a request stands. An account that never asked has "".
type State string

// The states of a request.
const (
	Asked   State = "asked"
	Granted State = "granted"
	Refused State = "refused" // also: taken back
)

// ErrInvalid is returned for an empty account or feature, or a decision that
// is neither Granted nor Refused.
var ErrInvalid = errors.New("access: invalid request")

// Request is one account's access to one feature.
type Request struct {
	Account, Feature string
	State            State
	AskedBy          string // empty when access was given without asking
	AskedAt          time.Time
	DecidedBy        string
	DecidedAt        time.Time // zero while nobody has decided
}

// Store keeps the requests in a database table.
type Store struct {
	db      *sql.DB
	dialect database.Dialect
	table   string
	// Now is time.Now, for tests.
	Now func() time.Time
}

// NewStore uses table, which Migrate creates.
func NewStore(db *sql.DB, dialect database.Dialect, table string) (*Store, error) {
	if !database.ValidIdentifier(table) {
		return nil, fmt.Errorf("access: invalid table name %q", table)
	}
	return &Store{db: db, dialect: dialect, table: table, Now: time.Now}, nil
}

// Migrate creates the table if it does not exist.
func (s *Store) Migrate(ctx context.Context) error {
	key := s.dialect.KeyType()
	_, err := s.db.ExecContext(ctx, fmt.Sprintf("CREATE TABLE IF NOT EXISTS %s (account %s NOT NULL, feature %s NOT NULL, "+
		"state VARCHAR(20) NOT NULL, asked_by %s NOT NULL, asked_at BIGINT NOT NULL, decided_by %s NOT NULL, decided_at BIGINT NOT NULL, "+
		"PRIMARY KEY (account, feature))", s.table, key, key, key, key))
	return err
}

func (s *Store) exec(ctx context.Context, q string, args ...any) (int64, error) {
	res, err := s.db.ExecContext(ctx, s.dialect.Rebind(q), args...)
	if err != nil {
		return 0, fmt.Errorf("access: %w", err)
	}
	return res.RowsAffected()
}

func (s *Store) insert(ctx context.Context, r Request) (bool, error) {
	n, err := s.exec(ctx, s.dialect.InsertIgnore(s.table, "account", "feature", "state", "asked_by", "asked_at", "decided_by", "decided_at"),
		r.Account, r.Feature, string(r.State), r.AskedBy, unix(r.AskedAt), r.DecidedBy, unix(r.DecidedAt))
	return n > 0, err
}

// Ask records that account wants feature; by is the person. It reports
// whether this is news: false while a request waits or access was given. An
// account that was refused can ask again.
func (s *Store) Ask(ctx context.Context, account, feature, by string) (bool, error) {
	if account == "" || feature == "" {
		return false, ErrInvalid
	}
	now := s.Now()
	if added, err := s.insert(ctx, Request{Account: account, Feature: feature, State: Asked, AskedBy: by, AskedAt: now}); err != nil || added {
		return added, err
	}
	n, err := s.exec(ctx, "UPDATE "+s.table+" SET state = ?, asked_by = ?, asked_at = ?, decided_by = '', decided_at = 0 "+
		"WHERE account = ? AND feature = ? AND state = ?", string(Asked), by, unix(now), account, feature, string(Refused))
	return n > 0, err
}

// Decide gives access (Granted), refuses it or takes it back (Refused).
// Nobody has to have asked.
func (s *Store) Decide(ctx context.Context, account, feature string, to State, by string) error {
	if account == "" || feature == "" || to != Granted && to != Refused {
		return ErrInvalid
	}
	now := s.Now()
	if added, err := s.insert(ctx, Request{Account: account, Feature: feature, State: to, DecidedBy: by, DecidedAt: now}); err != nil || added {
		return err
	}
	_, err := s.exec(ctx, "UPDATE "+s.table+" SET state = ?, decided_by = ?, decided_at = ? WHERE account = ? AND feature = ?",
		string(to), by, unix(now), account, feature)
	return err
}

// Get is an account's request. One that never asked has the State "".
func (s *Store) Get(ctx context.Context, account, feature string) (Request, error) {
	list, _, err := s.List(ctx, Query{Account: account, Feature: feature})
	if err != nil || len(list) == 0 {
		return Request{Account: account, Feature: feature}, err
	}
	return list[0], nil
}

// Allows reports whether account has access. An error counts as no.
func (s *Store) Allows(ctx context.Context, account, feature string) bool {
	r, err := s.Get(ctx, account, feature)
	return err == nil && r.State == Granted
}

// Query filters List. Empty fields match everything.
type Query struct {
	Account, Feature string
	State            State
	Limit, Offset    int // Limit 0: all
}

// List returns requests, those that wait first, then the newest, and how
// many match.
func (s *Store) List(ctx context.Context, q Query) ([]Request, int, error) {
	where, args := []string{"1 = 1"}, []any{}
	for _, f := range [][2]string{{"account", q.Account}, {"feature", q.Feature}, {"state", string(q.State)}} {
		if f[1] != "" {
			where, args = append(where, f[0]+" = ?"), append(args, f[1])
		}
	}
	from := " FROM " + s.table + " WHERE " + strings.Join(where, " AND ")
	var total int
	if err := s.db.QueryRowContext(ctx, s.dialect.Rebind("SELECT COUNT(*)"+from), args...).Scan(&total); err != nil {
		return nil, 0, fmt.Errorf("access: %w", err)
	}
	text := "SELECT account, feature, state, asked_by, asked_at, decided_by, decided_at" + from +
		" ORDER BY CASE WHEN state = 'asked' THEN 0 ELSE 1 END, CASE WHEN decided_at > asked_at THEN decided_at ELSE asked_at END DESC, account, feature"
	if q.Limit > 0 {
		text, args = text+" LIMIT ? OFFSET ?", append(args, q.Limit, max(q.Offset, 0))
	}
	rows, err := s.db.QueryContext(ctx, s.dialect.Rebind(text), args...)
	if err != nil {
		return nil, 0, fmt.Errorf("access: %w", err)
	}
	defer rows.Close()
	var out []Request
	for rows.Next() {
		var r Request
		var asked, decided int64
		if err := rows.Scan(&r.Account, &r.Feature, &r.State, &r.AskedBy, &asked, &r.DecidedBy, &decided); err != nil {
			return nil, 0, fmt.Errorf("access: %w", err)
		}
		r.AskedAt, r.DecidedAt = from1970(asked), from1970(decided)
		out = append(out, r)
	}
	return out, total, rows.Err()
}

func unix(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.Unix()
}

func from1970(n int64) time.Time {
	if n == 0 {
		return time.Time{}
	}
	return time.Unix(n, 0)
}
