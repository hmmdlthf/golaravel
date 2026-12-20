package tokens

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"
)

// ErrNotFound is returned by FindByID when no token has the id.
var ErrNotFound = errors.New("tokens: access token not found")

var (
	errNilStore   = errors.New("tokens: nil access token store")
	errEmptyID    = errors.New("tokens: empty access token id")
	errNoHash     = errors.New("tokens: empty secret hash")
	errExpiryGone = errors.New("tokens: expiry is not in the future")
)

// touchInterval is the least gap between two "last used" writes of one token.
const touchInterval = time.Minute

// Record is a personal access token as stored. It never holds the secret,
// only what is safe to list and show.
type Record struct {
	ID, UserID, Name string
	Abilities        []string
	LastUsedAt       *time.Time
	ExpiresAt        *time.Time
	RevokedAt        *time.Time
	CreatedAt        time.Time
}

// Store persists access tokens. Times are kept in whole seconds.
type Store interface {
	// Create stores r with the SHA-256 hex of its secret. Empty ids, user ids
	// or hashes and duplicate ids are errors.
	Create(ctx context.Context, r Record, secretHash string) error
	// FindByID returns the record and its secret hash, or ErrNotFound.
	// Expired and revoked tokens are returned as they are; callers check.
	FindByID(ctx context.Context, id string) (Record, string, error)
	// ListByUser lists the user's tokens, oldest first.
	ListByUser(ctx context.Context, userID string) ([]Record, error)
	// Touch records last use. It only moves forward and writes at most once a
	// minute per token: a call within a minute of the stored value is a no-op.
	Touch(ctx context.Context, id string, at time.Time) error
	// Revoke revokes the user's own token. It reports false when the id does
	// not exist or belongs to someone else; revoking twice is true.
	Revoke(ctx context.Context, userID, id string) (bool, error)
	// RevokeAllForUser revokes every token of the user.
	RevokeAllForUser(ctx context.Context, userID string) error
	// PruneExpired deletes tokens whose expiry has passed.
	PruneExpired(ctx context.Context) error
}

// HashSecret returns the SHA-256 hex stored for a secret.
func HashSecret(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

// VerifySecret compares secret with a stored hash in constant time.
func VerifySecret(secret, storedHash string) bool {
	a, b := HashSecret(secret), storedHash
	return len(b) == len(a) && subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// SplitToken splits a plain token "<id>|<secret>". ok is false for anything
// else, including an empty part.
func SplitToken(plain string) (id, secret string, ok bool) {
	id, secret, ok = strings.Cut(plain, "|")
	if !ok || id == "" || secret == "" || strings.Contains(secret, "|") {
		return "", "", false
	}
	return id, secret, true
}

// Issuer creates personal access tokens.
type Issuer struct{ store Store }

// NewIssuer returns an issuer over s.
func NewIssuer(s Store) *Issuer { return &Issuer{store: s} }

// Create issues a token for userID. expires is zero for a token that never
// expires, otherwise it must be in the future. The returned plain token
// (<id>|<secret>) is the only time the secret exists outside the caller's
// hands; only its SHA-256 is stored.
func (i *Issuer) Create(ctx context.Context, userID, name string, abilities []string, expires time.Time) (string, Record, error) {
	if i == nil || i.store == nil {
		return "", Record{}, errNilStore
	}
	if userID == "" {
		return "", Record{}, errors.New("tokens: empty user id")
	}
	if !expires.IsZero() && !expires.After(time.Now()) {
		return "", Record{}, errExpiryGone
	}
	idRaw, secretRaw := make([]byte, 16), make([]byte, 32)
	if _, err := rand.Read(idRaw); err != nil {
		return "", Record{}, err
	}
	if _, err := rand.Read(secretRaw); err != nil {
		return "", Record{}, err
	}
	id := hex.EncodeToString(idRaw)
	secret := base64.RawURLEncoding.EncodeToString(secretRaw)
	rec := Record{
		ID: id, UserID: userID, Name: name,
		Abilities: append([]string{}, abilities...),
		CreatedAt: time.Unix(time.Now().Unix(), 0),
	}
	if !expires.IsZero() {
		e := time.Unix(expires.Unix(), 0)
		rec.ExpiresAt = &e
	}
	if err := i.store.Create(ctx, rec, HashSecret(secret)); err != nil {
		return "", Record{}, err
	}
	return id + "|" + secret, rec, nil
}

type memoryStore struct {
	mu     sync.Mutex
	rows   map[string]Record
	hashes map[string]string
}

// NewMemoryStore returns an in-process store (single instance, lost on
// restart).
func NewMemoryStore() Store {
	return &memoryStore{rows: map[string]Record{}, hashes: map[string]string{}}
}

func secs(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	v := time.Unix(t.Unix(), 0)
	return &v
}

func clone(r Record) Record {
	r.Abilities = append([]string{}, r.Abilities...)
	r.LastUsedAt, r.ExpiresAt, r.RevokedAt = secs(r.LastUsedAt), secs(r.ExpiresAt), secs(r.RevokedAt)
	r.CreatedAt = time.Unix(r.CreatedAt.Unix(), 0)
	return r
}

func (s *memoryStore) Create(_ context.Context, r Record, secretHash string) error {
	if s == nil {
		return errNilStore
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
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, dup := s.rows[r.ID]; dup {
		return errors.New("tokens: duplicate access token id")
	}
	s.rows[r.ID], s.hashes[r.ID] = clone(r), secretHash
	return nil
}

func (s *memoryStore) FindByID(_ context.Context, id string) (Record, string, error) {
	if s == nil {
		return Record{}, "", errNilStore
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.rows[id]
	if !ok || id == "" {
		return Record{}, "", ErrNotFound
	}
	return clone(r), s.hashes[id], nil
}

func (s *memoryStore) ListByUser(_ context.Context, userID string) ([]Record, error) {
	if s == nil {
		return nil, errNilStore
	}
	if userID == "" {
		return nil, errors.New("tokens: empty user id")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []Record{}
	for _, r := range s.rows {
		if r.UserID == userID {
			out = append(out, clone(r))
		}
	}
	sort.Slice(out, func(a, b int) bool {
		if !out[a].CreatedAt.Equal(out[b].CreatedAt) {
			return out[a].CreatedAt.Before(out[b].CreatedAt)
		}
		return out[a].ID < out[b].ID
	})
	return out, nil
}

func (s *memoryStore) Touch(_ context.Context, id string, at time.Time) error {
	if s == nil {
		return errNilStore
	}
	if id == "" {
		return errEmptyID
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.rows[id]
	if !ok {
		return nil
	}
	if r.LastUsedAt == nil || at.Unix()-r.LastUsedAt.Unix() >= int64(touchInterval/time.Second) {
		v := time.Unix(at.Unix(), 0)
		r.LastUsedAt = &v
		s.rows[id] = r
	}
	return nil
}

func (s *memoryStore) Revoke(_ context.Context, userID, id string) (bool, error) {
	if s == nil {
		return false, errNilStore
	}
	if userID == "" || id == "" {
		return false, errors.New("tokens: empty user id or token id")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.rows[id]
	if !ok || r.UserID != userID {
		return false, nil
	}
	if r.RevokedAt == nil {
		now := time.Unix(time.Now().Unix(), 0)
		r.RevokedAt = &now
		s.rows[id] = r
	}
	return true, nil
}

func (s *memoryStore) RevokeAllForUser(_ context.Context, userID string) error {
	if s == nil {
		return errNilStore
	}
	if userID == "" {
		return errors.New("tokens: empty user id")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Unix(time.Now().Unix(), 0)
	for id, r := range s.rows {
		if r.UserID == userID && r.RevokedAt == nil {
			v := now
			r.RevokedAt = &v
			s.rows[id] = r
		}
	}
	return nil
}

func (s *memoryStore) PruneExpired(context.Context) error {
	if s == nil {
		return errNilStore
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().Unix()
	for id, r := range s.rows {
		if r.ExpiresAt != nil && r.ExpiresAt.Unix() < now {
			delete(s.rows, id)
			delete(s.hashes, id)
		}
	}
	return nil
}
