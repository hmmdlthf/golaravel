package invoice

import (
	"context"
	"encoding/json"
	"sort"
	"sync"
)

// Store keeps issuers and invoices. MemoryStore and SQLStore implement
// it; the Manager does the validation and status rules.
type Store interface {
	SaveIssuer(ctx context.Context, iss *Issuer) error
	Issuer(ctx context.Context, id string) (*Issuer, error)
	Issuers(ctx context.Context, tenant string, all bool) ([]*Issuer, error)
	// Create stores a new invoice (a draft).
	Create(ctx context.Context, inv *Invoice) error
	Get(ctx context.Context, id string) (*Invoice, error)
	// Update stores inv if its stored version is still inv.Version, then
	// increments inv.Version; otherwise ErrConflict.
	Update(ctx context.Context, inv *Invoice) error
	// Finalize takes the next number of the issuer's series, sets
	// inv.Number = number(seq) and stores inv as Update does, in one
	// transaction, so numbers have no gaps and are never used twice.
	Finalize(ctx context.Context, inv *Invoice, series string, number func(seq int64) string) error
	DeleteDraft(ctx context.Context, id string) error
	List(ctx context.Context, q Query) ([]*Invoice, int, error)
}

// MemoryStore keeps invoices in memory, for tests and tools.
type MemoryStore struct {
	mu       sync.Mutex
	issuers  map[string]*Issuer
	invoices map[string][]byte
	seqs     map[string]int64
}

// NewMemoryStore returns an empty MemoryStore.
func NewMemoryStore() *MemoryStore {
	return &MemoryStore{issuers: map[string]*Issuer{}, invoices: map[string][]byte{}, seqs: map[string]int64{}}
}

func cloneIssuer(i *Issuer) *Issuer {
	b, _ := json.Marshal(i)
	var c Issuer
	_ = json.Unmarshal(b, &c)
	return &c
}

func (s *MemoryStore) SaveIssuer(_ context.Context, iss *Issuer) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.issuers[iss.ID] = cloneIssuer(iss)
	return nil
}

func (s *MemoryStore) Issuer(_ context.Context, id string) (*Issuer, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if i, ok := s.issuers[id]; ok {
		return cloneIssuer(i), nil
	}
	return nil, ErrNotFound
}

func (s *MemoryStore) Issuers(_ context.Context, tenant string, all bool) ([]*Issuer, error) {
	s.mu.Lock()
	var out []*Issuer
	for _, i := range s.issuers {
		if all || i.TenantID == tenant {
			out = append(out, cloneIssuer(i))
		}
	}
	s.mu.Unlock()
	sort.Slice(out, func(a, b int) bool { return out[a].Name < out[b].Name })
	return out, nil
}

func (s *MemoryStore) Create(_ context.Context, inv *Invoice) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, err := json.Marshal(inv)
	if err != nil {
		return err
	}
	s.invoices[inv.ID] = b
	return nil
}

func (s *MemoryStore) get(id string) (*Invoice, error) {
	b, ok := s.invoices[id]
	if !ok {
		return nil, ErrNotFound
	}
	var inv Invoice
	return &inv, json.Unmarshal(b, &inv)
}

func (s *MemoryStore) Get(_ context.Context, id string) (*Invoice, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.get(id)
}

func (s *MemoryStore) update(inv *Invoice) error {
	cur, err := s.get(inv.ID)
	if err != nil {
		return err
	}
	if cur.Version != inv.Version {
		return ErrConflict
	}
	inv.Version++
	b, err := json.Marshal(inv)
	if err != nil {
		inv.Version--
		return err
	}
	s.invoices[inv.ID] = b
	return nil
}

func (s *MemoryStore) Update(_ context.Context, inv *Invoice) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.update(inv)
}

func (s *MemoryStore) Finalize(_ context.Context, inv *Invoice, series string, number func(int64) string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := inv.IssuerID + "|" + series
	inv.Number = number(s.seqs[key] + 1)
	if err := s.update(inv); err != nil {
		inv.Number = ""
		return err
	}
	s.seqs[key]++
	return nil
}

func (s *MemoryStore) DeleteDraft(_ context.Context, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, err := s.get(id)
	if err != nil {
		return err
	}
	if cur.Status != Draft {
		return ErrStatus
	}
	delete(s.invoices, id)
	return nil
}

func (s *MemoryStore) List(_ context.Context, q Query) ([]*Invoice, int, error) {
	s.mu.Lock()
	var out []*Invoice
	for id := range s.invoices {
		inv, _ := s.get(id)
		if inv == nil || !matches(inv, q) {
			continue
		}
		out = append(out, inv)
	}
	s.mu.Unlock()
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		return out[i].ID > out[j].ID
	})
	n := len(out)
	if q.Offset > len(out) {
		q.Offset = len(out)
	}
	out = out[q.Offset:]
	if q.Limit > 0 && q.Limit < len(out) {
		out = out[:q.Limit]
	}
	return out, n, nil
}

func matches(inv *Invoice, q Query) bool {
	return (q.AllTenants || inv.TenantID == q.TenantID) &&
		(q.IssuerID == "" || inv.IssuerID == q.IssuerID) &&
		(q.CustomerID == "" || inv.Customer.ID == q.CustomerID) &&
		(q.Kind == "" || inv.Kind == q.Kind) &&
		(q.Status == "" || inv.Status == q.Status) &&
		(q.Ref == "" || inv.Ref == q.Ref) &&
		(!q.Overdue || inv.Overdue(q.Now))
}
