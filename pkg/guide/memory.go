package guide

import (
	"context"
	"errors"
	"sort"
	"sync"
)

// MemoryStore is a Store held in memory, for tests and demos.
type MemoryStore struct {
	mu      sync.Mutex
	walks   map[string]*Walk
	actions map[string][]*Action
}

// NewMemoryStore returns an empty MemoryStore.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{walks: map[string]*Walk{}, actions: map[string][]*Action{}}
}

var _ Store = (*MemoryStore)(nil)

func cloneWalk(w *Walk) *Walk {
	c := *w
	c.Need = append([]string(nil), w.Need...)
	c.CreatedAt, c.UpdatedAt = w.CreatedAt.UTC(), w.UpdatedAt.UTC()
	return &c
}

// newer reports whether w beats best: later CreatedAt, then larger ID.
func newer(w, best *Walk) bool {
	if best == nil || w.CreatedAt.After(best.CreatedAt) {
		return true
	}
	return w.CreatedAt.Equal(best.CreatedAt) && w.ID > best.ID
}

func isActive(w *Walk) bool { return w.State == StateActive || w.State == StatePaused }

func (m *MemoryStore) Start(_ context.Context, w *Walk) error {
	if w == nil || w.ID == "" || w.TicketID == "" {
		return errors.New("guide: a walk needs an ID and a ticket")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.walks[w.ID]; ok {
		return errors.New("guide: duplicate walk ID")
	}
	for _, o := range m.walks {
		if o.TicketID == w.TicketID && isActive(o) {
			o.State = StateReplaced
			o.Rev++
		}
	}
	m.walks[w.ID] = cloneWalk(w)
	return nil
}

func (m *MemoryStore) Walk(_ context.Context, id string) (*Walk, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	w, ok := m.walks[id]
	if !ok {
		return nil, ErrNotFound
	}
	return cloneWalk(w), nil
}

func (m *MemoryStore) Active(_ context.Context, ticketID string) (*Walk, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var best *Walk
	for _, w := range m.walks {
		if w.TicketID == ticketID && isActive(w) && newer(w, best) {
			best = w
		}
	}
	if best == nil {
		return nil, nil
	}
	return cloneWalk(best), nil
}

func (m *MemoryStore) Latest(_ context.Context, ticketID string) (*Walk, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var best *Walk
	for _, w := range m.walks {
		if w.TicketID == ticketID && newer(w, best) {
			best = w
		}
	}
	if best == nil {
		return nil, nil
	}
	return cloneWalk(best), nil
}

func (m *MemoryStore) Update(_ context.Context, w *Walk, rev int) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, ok := m.walks[w.ID]
	if !ok {
		return ErrNotFound
	}
	if cur.Rev != rev {
		return ErrStale
	}
	m.walks[w.ID] = cloneWalk(w)
	return nil
}

func (m *MemoryStore) AddActions(_ context.Context, as ...*Action) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	seen := map[string]bool{}
	for _, a := range as {
		if a.ID == "" {
			return errors.New("guide: an action needs an ID")
		}
		if _, ok := m.walks[a.WalkID]; !ok {
			return ErrNotFound
		}
		if seen[a.ID] || m.hasAction(a.ID) {
			return errors.New("guide: duplicate action ID")
		}
		seen[a.ID] = true
	}
	for _, a := range as {
		c := *a
		c.At = a.At.UTC()
		m.actions[a.WalkID] = append(m.actions[a.WalkID], &c)
	}
	return nil
}

func (m *MemoryStore) hasAction(id string) bool {
	for _, list := range m.actions {
		for _, a := range list {
			if a.ID == id {
				return true
			}
		}
	}
	return false
}

func (m *MemoryStore) Actions(_ context.Context, walkID string) ([]*Action, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]*Action, 0, len(m.actions[walkID]))
	for _, a := range m.actions[walkID] {
		c := *a
		out = append(out, &c)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].At.Equal(out[j].At) {
			return out[i].At.Before(out[j].At)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}
