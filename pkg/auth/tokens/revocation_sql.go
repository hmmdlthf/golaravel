package tokens

import (
	"context"
	"database/sql"
	"fmt"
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
	_, err := s.db.ExecContext(ctx, s.dialect.Upsert(s.table, "id", "kind", "at"), kindJTI+":"+jti, kindJTI, expires.Unix())
	return err
}

func (s *SQLRevocationStore) RevokeUserBefore(ctx context.Context, userID string, t time.Time) error {
	_, err := s.db.ExecContext(ctx, s.dialect.Upsert(s.table, "id", "kind", "at"), kindValidFrom+":"+userID, kindValidFrom, t.Unix())
	return err
}

func (s *SQLRevocationStore) IsRevoked(ctx context.Context, jti, userID string, issuedAt time.Time) (bool, error) {
	rows, err := s.db.QueryContext(ctx, s.dialect.Rebind(
		fmt.Sprintf("SELECT kind, at FROM %s WHERE id IN (?, ?)", s.table)), kindJTI+":"+jti, kindValidFrom+":"+userID)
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
