package verify

import (
	"context"
	"sync"
	"time"

	"github.com/goccy/go-json"
	"github.com/golaravel/golaravel/pkg/cache"
)

// Store keeps live challenges and the counters behind the attempt and send
// limits. Several app instances must share one store (CacheStore over Redis
// or the SQL cache), or a code sent by one instance fails on another.
type Store interface {
	Get(ctx context.Context, key string) (*Entry, bool, error)
	Put(ctx context.Context, key string, e *Entry, ttl time.Duration) error
	Delete(ctx context.Context, key string) error
	// Hit adds one to the counter key and returns the new count. A counter
	// starts at zero and lasts window from its first hit.
	Hit(ctx context.Context, key string, window time.Duration) (int, error)
}

// MemoryStore is a Store for one process (development, tests, single
// instance deployments).
type MemoryStore struct {
	mu       sync.Mutex
	entries  map[string]memEntry
	counters map[string]memCounter
	now      func() time.Time
}

type memEntry struct {
	e   Entry
	exp time.Time
}

type memCounter struct {
	n   int
	exp time.Time
}

// NewMemoryStore creates an in-memory store.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{entries: map[string]memEntry{}, counters: map[string]memCounter{}, now: time.Now}
}

// Get returns the entry for key.
func (s *MemoryStore) Get(_ context.Context, key string) (*Entry, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, ok := s.entries[key]
	if !ok || s.now().After(m.exp) {
		delete(s.entries, key)
		return nil, false, nil
	}
	e := m.e
	return &e, true, nil
}

// Put stores e under key for ttl.
func (s *MemoryStore) Put(_ context.Context, key string, e *Entry, ttl time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweep()
	s.entries[key] = memEntry{e: *e, exp: s.now().Add(ttl)}
	return nil
}

// Delete removes key.
func (s *MemoryStore) Delete(_ context.Context, key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.entries, key)
	return nil
}

// Hit counts one event against key.
func (s *MemoryStore) Hit(_ context.Context, key string, window time.Duration) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	c, ok := s.counters[key]
	if !ok || now.After(c.exp) {
		c = memCounter{exp: now.Add(window)}
	}
	c.n++
	s.counters[key] = c
	return c.n, nil
}

// sweep drops expired items now and then so the maps do not grow forever.
func (s *MemoryStore) sweep() {
	if len(s.entries)+len(s.counters) < 1024 {
		return
	}
	now := s.now()
	for k, m := range s.entries {
		if now.After(m.exp) {
			delete(s.entries, k)
		}
	}
	for k, c := range s.counters {
		if now.After(c.exp) {
			delete(s.counters, k)
		}
	}
}

// CacheStore keeps challenges in a golaravel cache (memory, Redis or SQL).
// Entries are stored as JSON so every backend can hold them.
func CacheStore(c cache.Store, prefix ...string) Store {
	p := "verify:"
	if len(prefix) > 0 && prefix[0] != "" {
		p = prefix[0]
	}
	return &cacheStore{c: c, prefix: p}
}

type cacheStore struct {
	c      cache.Store
	prefix string
}

func (s *cacheStore) Get(_ context.Context, key string) (*Entry, bool, error) {
	raw := s.c.GetString(s.prefix + key)
	if raw == "" {
		return nil, false, nil
	}
	var e Entry
	if err := json.Unmarshal([]byte(raw), &e); err != nil {
		return nil, false, nil
	}
	return &e, true, nil
}

func (s *cacheStore) Put(_ context.Context, key string, e *Entry, ttl time.Duration) error {
	raw, err := json.Marshal(e)
	if err != nil {
		return err
	}
	return s.c.Put(s.prefix+key, string(raw), ttl)
}

func (s *cacheStore) Delete(_ context.Context, key string) error {
	return s.c.Forget(s.prefix + key)
}

func (s *cacheStore) Hit(_ context.Context, key string, window time.Duration) (int, error) {
	k := s.prefix + key
	if _, err := s.c.Add(k, int64(0), window); err != nil {
		return 0, err
	}
	n, err := s.c.Increment(k)
	return int(n), err
}
