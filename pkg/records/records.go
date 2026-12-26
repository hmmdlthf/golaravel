// Package records keeps small JSON records of many owners in one table, for
// packages whose data an owner reads as a whole (pkg/payroll, pkg/leads).
// Nobody's change is lost: a record is only replaced by who read its last
// version.
package records

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/hmmdlthf/golaravel/pkg/database"
)

// Record is one thing an owner keeps, as JSON.
type Record struct {
	Owner, Kind, ID string
	// Version goes up by one with every change.
	Version int64
	Body    []byte
}

// ErrConflict is returned when someone else changed the record first.
var ErrConflict = errors.New("records: changed by someone else")

// ErrNotFound is returned when there is no such record.
var ErrNotFound = errors.New("records: not found")

// Store keeps records. Put with Version 0 adds a record; otherwise it
// replaces the one with that version. Both return ErrConflict when that is
// not how things are, and store Version+1.
type Store interface {
	List(ctx context.Context, owner, kind string) ([]Record, error)
	Get(ctx context.Context, owner, kind, id string) (Record, error) // ErrNotFound
	Put(ctx context.Context, r Record) error
	Delete(ctx context.Context, r Record) error // ErrConflict
}

// MemoryStore is a Store for tests.
type MemoryStore struct {
	mu   sync.Mutex
	rows map[[3]string]Record
}

func (s *MemoryStore) List(_ context.Context, owner, kind string) ([]Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Record
	for k, r := range s.rows {
		if k[0] == owner && k[1] == kind {
			out = append(out, r)
		}
	}
	slices.SortFunc(out, func(a, b Record) int { return strings.Compare(a.ID, b.ID) })
	return out, nil
}

func (s *MemoryStore) Get(_ context.Context, owner, kind, id string) (Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.rows[[3]string{owner, kind, id}]
	if !ok {
		return r, ErrNotFound
	}
	return r, nil
}

func (s *MemoryStore) Put(_ context.Context, r Record) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := [3]string{r.Owner, r.Kind, r.ID}
	if s.rows[k].Version != r.Version {
		return ErrConflict
	}
	if s.rows == nil {
		s.rows = map[[3]string]Record{}
	}
	r.Version++
	s.rows[k] = r
	return nil
}

func (s *MemoryStore) Delete(_ context.Context, r Record) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	k := [3]string{r.Owner, r.Kind, r.ID}
	if old, ok := s.rows[k]; !ok || old.Version != r.Version {
		return ErrConflict
	}
	delete(s.rows, k)
	return nil
}

// SQLStore keeps the records in one table, on SQLite, MySQL or Postgres.
type SQLStore struct {
	db    *sql.DB
	d     database.Dialect
	table string
}

var _ Store = (*SQLStore)(nil)

// NewSQLStore uses db and the table of that name.
func NewSQLStore(db *sql.DB, d database.Dialect, table string) (*SQLStore, error) {
	s := &SQLStore{db: db, d: d, table: table}
	if !database.ValidIdentifier(s.table) {
		return nil, fmt.Errorf("records: invalid table name %q", s.table)
	}
	return s, nil
}

// Migrate creates the table if it does not exist.
func (s *SQLStore) Migrate(ctx context.Context) error {
	k := s.d.KeyType()
	_, err := s.db.ExecContext(ctx, fmt.Sprintf(`CREATE TABLE IF NOT EXISTS %s (owner %s NOT NULL, kind %s NOT NULL, id %s NOT NULL,
		version BIGINT NOT NULL, body TEXT NOT NULL, PRIMARY KEY (owner, kind, id))`, s.table, k, k, k))
	return err
}

func (s *SQLStore) q(format string) string { return s.d.Rebind(fmt.Sprintf(format, s.table)) }

func (s *SQLStore) List(ctx context.Context, owner, kind string) ([]Record, error) {
	rows, err := s.db.QueryContext(ctx, s.q(`SELECT id, version, body FROM %s WHERE owner = ? AND kind = ? ORDER BY id`), owner, kind)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Record
	for rows.Next() {
		r := Record{Owner: owner, Kind: kind}
		if err := rows.Scan(&r.ID, &r.Version, &r.Body); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *SQLStore) Get(ctx context.Context, owner, kind, id string) (Record, error) {
	r := Record{Owner: owner, Kind: kind, ID: id}
	err := s.db.QueryRowContext(ctx, s.q(`SELECT version, body FROM %s WHERE owner = ? AND kind = ? AND id = ?`), owner, kind, id).Scan(&r.Version, &r.Body)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return r, err
}

func (s *SQLStore) Put(ctx context.Context, r Record) error {
	if r.Version == 0 {
		return changed(s.db.ExecContext(ctx, s.d.Rebind(s.d.InsertIgnore(s.table, "owner", "kind", "id", "version", "body")),
			r.Owner, r.Kind, r.ID, 1, string(r.Body)))
	}
	return changed(s.db.ExecContext(ctx, s.q(`UPDATE %s SET body = ?, version = version + 1 WHERE owner = ? AND kind = ? AND id = ? AND version = ?`),
		string(r.Body), r.Owner, r.Kind, r.ID, r.Version))
}

func (s *SQLStore) Delete(ctx context.Context, r Record) error {
	return changed(s.db.ExecContext(ctx, s.q(`DELETE FROM %s WHERE owner = ? AND kind = ? AND id = ? AND version = ?`), r.Owner, r.Kind, r.ID, r.Version))
}

func changed(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err == nil && n == 0 {
		err = ErrConflict
	}
	return err
}
