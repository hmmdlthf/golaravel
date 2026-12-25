// Package pending keeps a request until the person proves that its email
// address is theirs: a sign-up, a newsletter, a change of address. The app
// stores what was asked for, emails a link with the token, and carries the
// request out once the link is opened and confirmed.
//
//	store, err := pending.NewStore(db, database.Postgres, "pending_signups")
//	token, err := store.Create(ctx, email, signup, 24*time.Hour)
//	// email https://example.com/signup/confirm?t=<token>
//
//	// GET: show what is about to happen, with a button. Mail scanners open
//	// links, so opening one must not carry anything out.
//	req, err := store.Get(ctx, token)
//
//	// POST:
//	req, err := store.Claim(ctx, token) // one caller gets it
//	err = req.Decode(&signup)
//	... carry it out; on failure store.Release(ctx, token)
//	store.Done(ctx, token) // forgets the request
//
// Only the token's hash is stored. Put no plain password in the request:
// hash it first.
package pending

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/database"
)

var (
	// ErrNotFound: the token is wrong, expired, or its request is done.
	ErrNotFound = errors.New("pending: this link is not valid any more")
	// ErrBusy: another caller is carrying the request out right now.
	ErrBusy = errors.New("pending: this request is being carried out")
)

// ClaimFor is how long a claim holds. A process that stopped halfway gives
// the request back after it.
const ClaimFor = 2 * time.Minute

// Store keeps requests in a database table.
type Store struct {
	db      *sql.DB
	dialect database.Dialect
	table   string
	// Now is time.Now, for tests.
	Now func() time.Time
}

// Request is a request that waits for its confirmation.
type Request struct {
	Email     string
	CreatedAt time.Time
	ExpiresAt time.Time
	payload   []byte
}

// Decode reads what Create stored.
func (r *Request) Decode(v any) error { return json.Unmarshal(r.payload, v) }

// NewStore uses table, which Migrate creates.
func NewStore(db *sql.DB, dialect database.Dialect, table string) (*Store, error) {
	if !database.ValidIdentifier(table) {
		return nil, fmt.Errorf("pending: invalid table name %q", table)
	}
	return &Store{db: db, dialect: dialect, table: table, Now: time.Now}, nil
}

// Migrate creates the table if it does not exist.
func (s *Store) Migrate(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, fmt.Sprintf(
		"CREATE TABLE IF NOT EXISTS %s (token %s PRIMARY KEY, email %s NOT NULL, payload TEXT NOT NULL, "+
			"claimed_at BIGINT NOT NULL DEFAULT 0, expires_at BIGINT NOT NULL, created_at BIGINT NOT NULL)",
		s.table, s.dialect.KeyType(), s.dialect.KeyType()))
	return err
}

func hash(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func normalize(email string) string { return strings.ToLower(strings.TrimSpace(email)) }

// exec runs a statement and returns how many rows it changed.
func (s *Store) exec(ctx context.Context, q string, args ...any) (int64, error) {
	res, err := s.db.ExecContext(ctx, s.dialect.Rebind(fmt.Sprintf(q, s.table)), args...)
	if err != nil {
		return 0, fmt.Errorf("pending: %w", err)
	}
	return res.RowsAffected()
}

// Create stores a request (encoded as JSON) and returns the token for its
// link. Expired requests are removed on the way.
func (s *Store) Create(ctx context.Context, email string, payload any, ttl time.Duration) (string, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return "", fmt.Errorf("pending: %w", err)
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	if err := s.Prune(ctx); err != nil {
		return "", err
	}
	now := s.Now()
	_, err = s.exec(ctx, "INSERT INTO %s (token, email, payload, expires_at, created_at) VALUES (?, ?, ?, ?, ?)",
		hash(token), normalize(email), string(body), now.Add(ttl).Unix(), now.Unix())
	return token, err
}

// Get reads a request without claiming it.
func (s *Store) Get(ctx context.Context, token string) (*Request, error) {
	var r Request
	var exp, created int64
	var body string
	err := s.db.QueryRowContext(ctx, s.dialect.Rebind(fmt.Sprintf(
		"SELECT email, payload, expires_at, created_at FROM %s WHERE token = ?", s.table)), hash(token)).
		Scan(&r.Email, &body, &exp, &created)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && exp <= s.Now().Unix()) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("pending: %w", err)
	}
	r.payload, r.ExpiresAt, r.CreatedAt = []byte(body), time.Unix(exp, 0), time.Unix(created, 0)
	return &r, nil
}

// Claim takes a request to carry it out. Of several callers with one token
// only one gets it; the others get ErrBusy, or ErrNotFound once it's done.
// Call Done when it worked and Release when it didn't.
func (s *Store) Claim(ctx context.Context, token string) (*Request, error) {
	now := s.Now()
	n, err := s.exec(ctx, "UPDATE %s SET claimed_at = ? WHERE token = ? AND expires_at > ? AND claimed_at <= ?",
		now.Unix(), hash(token), now.Unix(), now.Add(-ClaimFor).Unix())
	if err != nil {
		return nil, err
	}
	r, err := s.Get(ctx, token)
	if err != nil {
		return nil, err
	}
	if n == 0 {
		return nil, ErrBusy
	}
	return r, nil
}

// Release gives a claimed request back, so that its link works again.
func (s *Store) Release(ctx context.Context, token string) error {
	_, err := s.exec(ctx, "UPDATE %s SET claimed_at = 0 WHERE token = ?", hash(token))
	return err
}

// Done forgets a request that was carried out: its link stops working.
func (s *Store) Done(ctx context.Context, token string) error {
	_, err := s.exec(ctx, "DELETE FROM %s WHERE token = ?", hash(token))
	return err
}

// Prune removes expired requests, with the personal data in them.
func (s *Store) Prune(ctx context.Context) error {
	_, err := s.exec(ctx, "DELETE FROM %s WHERE expires_at <= ?", s.Now().Unix())
	return err
}
