package tokens

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/golaravel/golaravel/pkg/database"
)

// SQLStore keeps personal access tokens in one table (default
// access_tokens). SQLite, MySQL and Postgres; create it with Migrate.
type SQLStore struct {
	db      *sql.DB
	dialect database.Dialect
	table   string
}

// NewSQLStore creates the store.
func NewSQLStore(db *sql.DB, d database.Dialect, table ...string) (*SQLStore, error) {
	t := "access_tokens"
	if len(table) > 0 && table[0] != "" {
		t = table[0]
	}
	if !database.ValidIdentifier(t) {
		return nil, fmt.Errorf("tokens: invalid table name %q", t)
	}
	if db == nil {
		return nil, errors.New("tokens: nil database")
	}
	return &SQLStore{db: db, dialect: d, table: t}, nil
}

func (s *SQLStore) ready() error {
	if s == nil || s.db == nil {
		return errNilStore
	}
	return nil
}

// Migrate creates the table if it does not exist.
func (s *SQLStore) Migrate(ctx context.Context) error {
	if err := s.ready(); err != nil {
		return err
	}
	k := s.dialect.KeyType()
	_, err := s.db.ExecContext(ctx, fmt.Sprintf(
		"CREATE TABLE IF NOT EXISTS %s (id %s PRIMARY KEY, user_id %s NOT NULL, name VARCHAR(255) NOT NULL, abilities TEXT NOT NULL, secret_hash VARCHAR(64) NOT NULL, last_used_at BIGINT NULL, expires_at BIGINT NULL, revoked_at BIGINT NULL, created_at BIGINT NOT NULL)",
		s.table, k, k))
	return err
}

func nullable(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.Unix()
}

func fromNull(v sql.NullInt64) *time.Time {
	if !v.Valid {
		return nil
	}
	t := time.Unix(v.Int64, 0)
	return &t
}

func (s *SQLStore) Create(ctx context.Context, r Record, secretHash string) error {
	if err := s.ready(); err != nil {
		return err
	}
	if r.ID == "" {
		return errEmptyID
	}
	if r.UserID == "" {
		return errors.New("tokens: empty user id")
	}
	if secretHash == "" {
		return errNoHash
	}
	ab, err := json.Marshal(append([]string{}, r.Abilities...))
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, s.dialect.Rebind(fmt.Sprintf(
		"INSERT INTO %s (id, user_id, name, abilities, secret_hash, last_used_at, expires_at, revoked_at, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)", s.table)),
		r.ID, r.UserID, r.Name, string(ab), secretHash, nullable(r.LastUsedAt), nullable(r.ExpiresAt), nullable(r.RevokedAt), r.CreatedAt.Unix())
	return err
}

const cols = "id, user_id, name, abilities, secret_hash, last_used_at, expires_at, revoked_at, created_at"

type scanner interface{ Scan(...any) error }

func scanRecord(sc scanner) (Record, string, error) {
	var r Record
	var ab, hash string
	var used, exp, rev sql.NullInt64
	var created int64
	if err := sc.Scan(&r.ID, &r.UserID, &r.Name, &ab, &hash, &used, &exp, &rev, &created); err != nil {
		return Record{}, "", err
	}
	r.Abilities = []string{}
	if err := json.Unmarshal([]byte(ab), &r.Abilities); err != nil {
		return Record{}, "", fmt.Errorf("tokens: bad abilities for %s: %w", r.ID, err)
	}
	r.LastUsedAt, r.ExpiresAt, r.RevokedAt = fromNull(used), fromNull(exp), fromNull(rev)
	r.CreatedAt = time.Unix(created, 0)
	return r, hash, nil
}

func (s *SQLStore) FindByID(ctx context.Context, id string) (Record, string, error) {
	if err := s.ready(); err != nil {
		return Record{}, "", err
	}
	if id == "" {
		return Record{}, "", ErrNotFound
	}
	r, h, err := scanRecord(s.db.QueryRowContext(ctx, s.dialect.Rebind(
		fmt.Sprintf("SELECT %s FROM %s WHERE id = ?", cols, s.table)), id))
	if errors.Is(err, sql.ErrNoRows) {
		return Record{}, "", ErrNotFound
	}
	return r, h, err
}

func (s *SQLStore) ListByUser(ctx context.Context, userID string) ([]Record, error) {
	if err := s.ready(); err != nil {
		return nil, err
	}
	if userID == "" {
		return nil, errors.New("tokens: empty user id")
	}
	rows, err := s.db.QueryContext(ctx, s.dialect.Rebind(
		fmt.Sprintf("SELECT %s FROM %s WHERE user_id = ? ORDER BY created_at, id", cols, s.table)), userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Record{}
	for rows.Next() {
		r, _, err := scanRecord(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// Touch sets last_used_at only when it is unset or at least a minute older
// than at, so it never moves backward and writes at most once a minute.
func (s *SQLStore) Touch(ctx context.Context, id string, at time.Time) error {
	if err := s.ready(); err != nil {
		return err
	}
	if id == "" {
		return errEmptyID
	}
	_, err := s.db.ExecContext(ctx, s.dialect.Rebind(fmt.Sprintf(
		"UPDATE %s SET last_used_at = ? WHERE id = ? AND (last_used_at IS NULL OR last_used_at <= ?)", s.table)),
		at.Unix(), id, at.Unix()-int64(touchInterval/time.Second))
	return err
}

func (s *SQLStore) Revoke(ctx context.Context, userID, id string) (bool, error) {
	if err := s.ready(); err != nil {
		return false, err
	}
	if userID == "" || id == "" {
		return false, errors.New("tokens: empty user id or token id")
	}
	if _, err := s.db.ExecContext(ctx, s.dialect.Rebind(fmt.Sprintf(
		"UPDATE %s SET revoked_at = ? WHERE id = ? AND user_id = ? AND revoked_at IS NULL", s.table)),
		time.Now().Unix(), id, userID); err != nil {
		return false, err
	}
	// Rows affected differs between drivers for no-op updates, so ask.
	var one int
	err := s.db.QueryRowContext(ctx, s.dialect.Rebind(fmt.Sprintf(
		"SELECT 1 FROM %s WHERE id = ? AND user_id = ?", s.table)), id, userID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func (s *SQLStore) RevokeAllForUser(ctx context.Context, userID string) error {
	if err := s.ready(); err != nil {
		return err
	}
	if userID == "" {
		return errors.New("tokens: empty user id")
	}
	_, err := s.db.ExecContext(ctx, s.dialect.Rebind(fmt.Sprintf(
		"UPDATE %s SET revoked_at = ? WHERE user_id = ? AND revoked_at IS NULL", s.table)), time.Now().Unix(), userID)
	return err
}

func (s *SQLStore) PruneExpired(ctx context.Context) error {
	if err := s.ready(); err != nil {
		return err
	}
	_, err := s.db.ExecContext(ctx, s.dialect.Rebind(fmt.Sprintf(
		"DELETE FROM %s WHERE expires_at IS NOT NULL AND expires_at < ?", s.table)), time.Now().Unix())
	return err
}
