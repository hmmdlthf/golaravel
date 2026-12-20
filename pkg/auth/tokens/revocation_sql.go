package tokens

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"

	"github.com/golaravel/golaravel/pkg/database"
)

const (
	kindJTI       = "jti"
	kindValidFrom = "user"
)

// SQLRevocationStore keeps revocations in one table (default
// token_revocations): jti rows hold the token's expiry, user rows hold the
// valid-after time. SQLite, MySQL and Postgres; create it with Migrate.
type SQLRevocationStore struct {
	db      *sql.DB
	dialect database.Dialect
	table   string
}

// NewSQLRevocationStore creates the store.
func NewSQLRevocationStore(db *sql.DB, d database.Dialect, table ...string) (*SQLRevocationStore, error) {
	t := "token_revocations"
	if len(table) > 0 && table[0] != "" {
		t = table[0]
	}
	if !database.ValidIdentifier(t) {
		return nil, fmt.Errorf("tokens: invalid table name %q", t)
	}
	return &SQLRevocationStore{db: db, dialect: d, table: t}, nil
}

// Migrate creates the table if it does not exist.
func (s *SQLRevocationStore) Migrate(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, fmt.Sprintf(
		"CREATE TABLE IF NOT EXISTS %s (id %s PRIMARY KEY, kind VARCHAR(8) NOT NULL, at BIGINT NOT NULL)",
		s.table, s.dialect.KeyType()))
	return err
}

func (s *SQLRevocationStore) RevokeToken(ctx context.Context, jti string, expires time.Time) error {
	if jti == "" || !expires.After(time.Now()) {
		return nil
	}
	_, err := s.db.ExecContext(ctx, s.upsertMax(), kindJTI+":"+jti, kindJTI, expires.Unix())
	return err
}

func (s *SQLRevocationStore) RevokeUserBefore(ctx context.Context, userID string, t time.Time) error {
	if userID == "" {
		return errEmptyUser
	}
	_, err := s.db.ExecContext(ctx, s.upsertMax(), kindValidFrom+":"+userID, kindValidFrom, t.Unix())
	return err
}

// upsertMax inserts (id, kind, at) and, on conflict, keeps the larger at, so
// neither an expiry nor a valid-after cut can move backward.
func (s *SQLRevocationStore) upsertMax() string {
	q := fmt.Sprintf("INSERT INTO %s (id, kind, at) VALUES (?, ?, ?)", s.table)
	switch s.dialect {
	case database.MySQL:
		q += " ON DUPLICATE KEY UPDATE kind = VALUES(kind), at = GREATEST(at, VALUES(at))"
	case database.Postgres:
		q += fmt.Sprintf(" ON CONFLICT (id) DO UPDATE SET kind = excluded.kind, at = GREATEST(%s.at, excluded.at)", s.table)
	default:
		q += " ON CONFLICT (id) DO UPDATE SET kind = excluded.kind, at = MAX(at, excluded.at)"
	}
	return s.dialect.Rebind(q)
}

func (s *SQLRevocationStore) IsRevoked(ctx context.Context, jti, userID string, issuedAt time.Time) (bool, error) {
	// An empty jti or user id never matches a row.
	ids := []any{kindJTI + ":" + jti}
	if userID != "" {
		ids = append(ids, kindValidFrom+":"+userID)
	}
	rows, err := s.db.QueryContext(ctx, s.dialect.Rebind(
		fmt.Sprintf("SELECT kind, at FROM %s WHERE id IN (%s)", s.table, strings.TrimSuffix(strings.Repeat("?, ", len(ids)), ", "))), ids...)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	revoked := false
	for rows.Next() {
		var kind string
		var at int64
		if err := rows.Scan(&kind, &at); err != nil {
			return false, err
		}
		switch {
		case kind == kindJTI && jti != "":
			revoked = true
		case kind == kindValidFrom && issuedAt.Unix() < at:
			revoked = true
		}
	}
	return revoked, rows.Err()
}

// PruneExpired deletes jti rows whose token has expired (run it from the
// scheduler). Valid-after rows are kept.
func (s *SQLRevocationStore) PruneExpired(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, s.dialect.Rebind(
		fmt.Sprintf("DELETE FROM %s WHERE kind = ? AND at < ?", s.table)), kindJTI, time.Now().Unix())
	return err
}
