// Package records keeps small JSON records of many owners in one table, for
// packages whose data an owner reads as a whole (pkg/payroll, pkg/leads).
// Nobody's change is lost: a record is only replaced by who read its last
// version.
package records

import (
	"cmp"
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

// Lister is a Store that also gives what all owners keep of a kind, for the
// people who run the app. Both stores here are.
type Lister interface {
	All(ctx context.Context, kind string) ([]Record, error)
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

func (s *MemoryStore) All(_ context.Context, kind string) ([]Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Record
	for k, r := range s.rows {
		if k[1] == kind {
			out = append(out, r)
		}
	}
	slices.SortFunc(out, func(a, b Record) int { return cmp.Or(strings.Compare(a.Owner, b.Owner), strings.Compare(a.ID, b.ID)) })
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

// DB runs the SQL of a SQLStore: a *sql.DB, or anything else that can, such as
// an Ent client whose calls run in the transaction of a request.
type DB interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

// SQLStore keeps the records in one table, on SQLite, MySQL or Postgres.
type SQLStore struct {
	db    DB
	d     database.Dialect
	table string
}

var (
	_ Store  = (*SQLStore)(nil)
	_ Lister = (*SQLStore)(nil)
	_ Lister = (*MemoryStore)(nil)
)

// NewSQLStore uses db and the table of that name.
func NewSQLStore(db DB, d database.Dialect, table string) (*SQLStore, error) {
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
	return s.list(ctx, kind, `SELECT owner, id, version, body FROM %s WHERE owner = ? AND kind = ? ORDER BY id`, owner, kind)
}

func (s *SQLStore) All(ctx context.Context, kind string) ([]Record, error) {
	return s.list(ctx, kind, `SELECT owner, id, version, body FROM %s WHERE kind = ? ORDER BY owner, id`, kind)
}

func (s *SQLStore) list(ctx context.Context, kind, query string, args ...any) ([]Record, error) {
	rows, err := s.db.QueryContext(ctx, s.q(query), args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Record
	for rows.Next() {
		r := Record{Kind: kind}
		if err := rows.Scan(&r.Owner, &r.ID, &r.Version, &r.Body); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *SQLStore) Get(ctx context.Context, owner, kind, id string) (Record, error) {
	list, err := s.list(ctx, kind, `SELECT owner, id, version, body FROM %s WHERE owner = ? AND kind = ? AND id = ?`, owner, kind, id)
	if err == nil && len(list) == 0 {
		err = ErrNotFound
	}
	if err != nil {
		return Record{Owner: owner, Kind: kind, ID: id}, err
	}
	return list[0], nil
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
