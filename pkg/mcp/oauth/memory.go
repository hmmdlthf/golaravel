package oauth

import (
	"context"
	"slices"
	"sort"
	"sync"
	"time"
)

// MemoryStore keeps everything in process memory: tests and single-process
// development.
type MemoryStore struct {
	mu      sync.Mutex
	clients map[string]*Client
	codes   map[string]*AuthCode
	tokens  map[string]*Token
}

// NewMemoryStore returns an empty store.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{clients: map[string]*Client{}, codes: map[string]*AuthCode{}, tokens: map[string]*Token{}}
}

func cloneClient(c *Client) *Client {
	cp := *c
	cp.RedirectURIs = slices.Clone(c.RedirectURIs)
	return &cp
}

func (m *MemoryStore) cloneToken(t *Token) *Token {
	cp := *t
	cp.Scopes = slices.Clone(t.Scopes)
	cp.AreasOff = slices.Clone(t.AreasOff)
	if c, ok := m.clients[t.ClientID]; ok {
		cp.ClientName = c.ClientName
	} else if t.Static() {
		cp.ClientName = t.Label
	}
	return &cp
}

func (m *MemoryStore) CreateClient(_ context.Context, c *Client) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.clients[c.ClientID] = cloneClient(c)
	return nil
}

func (m *MemoryStore) Client(_ context.Context, id string) (*Client, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.clients[id]
	if !ok {
		return nil, ErrNotFound
	}
	return cloneClient(c), nil
}

func (m *MemoryStore) TouchClient(_ context.Context, id string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if c, ok := m.clients[id]; ok {
		c.LastUsedAt = at
	}
	return nil
}

func (m *MemoryStore) CreateCode(_ context.Context, c *AuthCode) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := *c
	cp.Scopes = slices.Clone(c.Scopes)
	cp.AreasOff = slices.Clone(c.AreasOff)
	m.codes[c.CodeHash] = &cp
	return nil
}

func (m *MemoryStore) ConsumeCode(_ context.Context, h string, at time.Time) (*AuthCode, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	c, ok := m.codes[h]
	if !ok {
		return nil, ErrNotFound
	}
	cp := *c
	if !c.UsedAt.IsZero() {
		return &cp, ErrCodeUsed
	}
	c.UsedAt = at
	cp.UsedAt = at
	return &cp, nil
}

func (m *MemoryStore) CreateToken(_ context.Context, t *Token) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := *t
	cp.Scopes = slices.Clone(t.Scopes)
	cp.AreasOff = slices.Clone(t.AreasOff)
	cp.ClientName = ""
	m.tokens[t.ID] = &cp
	return nil
}

func (m *MemoryStore) Token(_ context.Context, id string) (*Token, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tokens[id]
	if !ok {
		return nil, ErrNotFound
	}
	return m.cloneToken(t), nil
}

func (m *MemoryStore) TokenByAccess(_ context.Context, h string) (*Token, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, t := range m.tokens {
		if t.AccessHash == h {
			return m.cloneToken(t), nil
		}
	}
	return nil, ErrNotFound
}

func (m *MemoryStore) TokenByRefresh(_ context.Context, h string) (*Token, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if h == "" {
		return nil, false, ErrNotFound
	}
	for _, t := range m.tokens {
		if t.RefreshHash == h {
			return m.cloneToken(t), false, nil
		}
		if t.PrevRefreshHash == h {
			return m.cloneToken(t), true, nil
		}
	}
	return nil, false, ErrNotFound
}

func (m *MemoryStore) RotateToken(_ context.Context, id, old string, r Rotation) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tokens[id]
	if !ok || t.RefreshHash != old || !t.RevokedAt.IsZero() {
		return ErrConflict
	}
	t.PrevRefreshHash = old
	t.AccessHash, t.AccessExpiresAt = r.AccessHash, r.AccessExpiresAt
	t.RefreshHash, t.RefreshExpiresAt = r.RefreshHash, r.RefreshExpiresAt
	t.LastUsedAt = r.At
	return nil
}

func (m *MemoryStore) TouchToken(_ context.Context, id string, at time.Time, ip string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if t, ok := m.tokens[id]; ok {
		t.LastUsedAt, t.LastIP = at, ip
	}
	return nil
}

func (m *MemoryStore) SetAreasOff(_ context.Context, id string, areasOff []string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tokens[id]
	if !ok {
		return ErrNotFound
	}
	t.AreasOff = slices.Clone(areasOff)
	return nil
}

func (m *MemoryStore) RevokeToken(_ context.Context, id string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	t, ok := m.tokens[id]
	if !ok {
		return ErrNotFound
	}
	if t.RevokedAt.IsZero() {
		t.RevokedAt = at
	}
	return nil
}

func (m *MemoryStore) Tokens(_ context.Context, f TokenFilter) ([]*Token, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	var out []*Token
	for _, t := range m.tokens {
		if (f.UserID != "" && t.UserID != f.UserID) || (f.TenantID != "" && t.TenantID != f.TenantID) ||
			(f.Audience != "" && t.Audience != f.Audience) || (f.ActiveOnly && !t.Active(now)) {
			continue
		}
		out = append(out, m.cloneToken(t))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].ID > out[j].ID
		}
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	return out, nil
}

func (m *MemoryStore) Prune(_ context.Context, now, endedBefore, unusedBefore time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for h, c := range m.codes {
		if now.After(c.ExpiresAt) {
			delete(m.codes, h)
		}
	}
	used := map[string]bool{}
	for id, t := range m.tokens {
		if ended := tokenEnded(t); !ended.IsZero() && ended.Before(endedBefore) {
			delete(m.tokens, id)
			continue
		}
		used[t.ClientID] = true
	}
	for id, c := range m.clients {
		last := c.LastUsedAt
		if last.IsZero() {
			last = c.CreatedAt
		}
		if !used[id] && last.Before(unusedBefore) {
			delete(m.clients, id)
		}
	}
	return nil
}

// tokenEnded is when the connection stopped working, or zero if it has
// not (or never ends).
func tokenEnded(t *Token) time.Time {
	if !t.RevokedAt.IsZero() {
		return t.RevokedAt
	}
	if t.Static() {
		return t.AccessExpiresAt
	}
	return t.RefreshExpiresAt
}
