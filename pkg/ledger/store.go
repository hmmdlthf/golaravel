package ledger

import (
	"context"
	"sort"
	"strings"
	"sync"
	"time"
)

// Store keeps accounts and transactions. MemoryStore and SQLStore
// implement it; the Ledger does the validation.
type Store interface {
	// CreateAccount stores a new account, or answers ErrDuplicate when the
	// tenant has the code.
	CreateAccount(ctx context.Context, a *Account) error
	Account(ctx context.Context, id string) (*Account, error)
	AccountByCode(ctx context.Context, tenant, code string) (*Account, error)
	Accounts(ctx context.Context, q AccountQuery) ([]*Account, int, error)
	// Post stores tx and its entries atomically, or answers ErrDuplicate
	// when the tenant has its key. Before committing it calls guard with
	// the entries applied and the touched accounts locked against other
	// postings; balance returns an account's Net in a currency. An error
	// from guard aborts the posting.
	Post(ctx context.Context, tx *Transaction, guard func(balance func(accountID, currency string) (int64, error)) error) error
	Transaction(ctx context.Context, id string) (*Transaction, error)
	TransactionByKey(ctx context.Context, tenant, key string) (*Transaction, error)
	Transactions(ctx context.Context, q TxQuery) ([]*Transaction, int, error)
	// Sums returns an account's debits and credits per currency, counting
	// entries posted before asOf (all when zero).
	Sums(ctx context.Context, accountID string, asOf time.Time) ([]Balance, error)
	// Lines returns an account's entries in currency posted in [from, to),
	// oldest first, with Amount as stored (debit positive).
	Lines(ctx context.Context, accountID, currency string, from, to time.Time) ([]StatementLine, error)
}

// MemoryStore keeps the ledger in memory, for tests and tools.
type MemoryStore struct {
	mu       sync.Mutex
	accounts map[string]*Account
	txs      []*Transaction
}

// NewMemoryStore returns an empty MemoryStore.
func NewMemoryStore() *MemoryStore { return &MemoryStore{accounts: map[string]*Account{}} }

func cloneAccount(a *Account) *Account {
	c := *a
	if a.Meta != nil {
		c.Meta = make(map[string]string, len(a.Meta))
		for k, v := range a.Meta {
			c.Meta[k] = v
		}
	}
	return &c
}

func cloneTx(t *Transaction) *Transaction {
	c := *t
	c.Entries = append([]Entry(nil), t.Entries...)
	if t.Meta != nil {
		c.Meta = make(map[string]string, len(t.Meta))
		for k, v := range t.Meta {
			c.Meta[k] = v
		}
	}
	return &c
}

func (s *MemoryStore) CreateAccount(_ context.Context, a *Account) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, x := range s.accounts {
		if x.TenantID == a.TenantID && x.Code == a.Code {
			return ErrDuplicate
		}
	}
	if _, ok := s.accounts[a.ID]; ok {
		return ErrDuplicate
	}
	s.accounts[a.ID] = cloneAccount(a)
	return nil
}

func (s *MemoryStore) Account(_ context.Context, id string) (*Account, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if a, ok := s.accounts[id]; ok {
		return cloneAccount(a), nil
	}
	return nil, ErrNotFound
}

func (s *MemoryStore) AccountByCode(_ context.Context, tenant, code string) (*Account, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, a := range s.accounts {
		if a.TenantID == tenant && a.Code == code {
			return cloneAccount(a), nil
		}
	}
	return nil, ErrNotFound
}

func (s *MemoryStore) Accounts(_ context.Context, q AccountQuery) ([]*Account, int, error) {
	s.mu.Lock()
	var out []*Account
	for _, a := range s.accounts {
		if (q.AllTenants || a.TenantID == q.TenantID) && strings.HasPrefix(a.Code, q.CodePrefix) &&
			(q.Type == "" || a.Type == q.Type) {
			out = append(out, cloneAccount(a))
		}
	}
	s.mu.Unlock()
	sort.Slice(out, func(i, j int) bool { return out[i].Code < out[j].Code })
	return page(out, q.Limit, q.Offset), len(out), nil
}

func (s *MemoryStore) Post(_ context.Context, tx *Transaction, guard func(func(string, string) (int64, error)) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.txs {
		if t.TenantID == tx.TenantID && t.Key == tx.Key {
			return ErrDuplicate
		}
	}
	s.txs = append(s.txs, cloneTx(tx))
	err := guard(func(accountID, currency string) (int64, error) {
		var net int64
		for _, t := range s.txs {
			for _, e := range t.Entries {
				if e.AccountID == accountID && e.Currency == currency {
					net += e.Amount
				}
			}
		}
		return net, nil
	})
	if err != nil {
		s.txs = s.txs[:len(s.txs)-1]
	}
	return err
}

func (s *MemoryStore) Transaction(_ context.Context, id string) (*Transaction, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.txs {
		if t.ID == id {
			return cloneTx(t), nil
		}
	}
	return nil, ErrNotFound
}

func (s *MemoryStore) TransactionByKey(_ context.Context, tenant, key string) (*Transaction, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, t := range s.txs {
		if t.TenantID == tenant && t.Key == key {
			return cloneTx(t), nil
		}
	}
	return nil, ErrNotFound
}

func matches(t *Transaction, search string) bool {
	search = strings.ToLower(search)
	return strings.Contains(strings.ToLower(t.Description), search) || strings.Contains(strings.ToLower(t.Ref), search) ||
		strings.Contains(strings.ToLower(t.Key), search)
}

func (s *MemoryStore) Transactions(_ context.Context, q TxQuery) ([]*Transaction, int, error) {
	s.mu.Lock()
	var out []*Transaction
	for _, t := range s.txs {
		if !(q.AllTenants || t.TenantID == q.TenantID) || (q.Ref != "" && t.Ref != q.Ref) ||
			(q.ReversalOf != "" && t.ReversalOf != q.ReversalOf) ||
			(q.Search != "" && !matches(t, q.Search)) ||
			(!q.From.IsZero() && t.PostedAt.Before(q.From)) || (!q.To.IsZero() && !t.PostedAt.Before(q.To)) {
			continue
		}
		if q.AccountID != "" {
			hit := false
			for _, e := range t.Entries {
				hit = hit || e.AccountID == q.AccountID
			}
			if !hit {
				continue
			}
		}
		out = append(out, cloneTx(t))
	}
	s.mu.Unlock()
	sort.SliceStable(out, func(i, j int) bool { return out[i].PostedAt.After(out[j].PostedAt) })
	return page(out, q.Limit, q.Offset), len(out), nil
}

func (s *MemoryStore) Sums(_ context.Context, accountID string, asOf time.Time) ([]Balance, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	by := map[string]*Balance{}
	for _, t := range s.txs {
		if !asOf.IsZero() && !t.PostedAt.Before(asOf) {
			continue
		}
		for _, e := range t.Entries {
			if e.AccountID != accountID {
				continue
			}
			b := by[e.Currency]
			if b == nil {
				b = &Balance{Currency: e.Currency}
				by[e.Currency] = b
			}
			if e.Amount > 0 {
				b.Debits += e.Amount
			} else {
				b.Credits -= e.Amount
			}
		}
	}
	out := make([]Balance, 0, len(by))
	for _, b := range by {
		out = append(out, *b)
	}
	return out, nil
}

func (s *MemoryStore) Lines(_ context.Context, accountID, currency string, from, to time.Time) ([]StatementLine, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []StatementLine
	for _, t := range s.txs {
		if (!from.IsZero() && t.PostedAt.Before(from)) || (!to.IsZero() && !t.PostedAt.Before(to)) {
			continue
		}
		for _, e := range t.Entries {
			if e.AccountID == accountID && e.Currency == currency {
				out = append(out, StatementLine{TxID: t.ID, Key: t.Key, Description: t.Description, Ref: t.Ref,
					Memo: e.Memo, PostedAt: t.PostedAt, Amount: e.Amount})
			}
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].PostedAt.Before(out[j].PostedAt) })
	return out, nil
}

func page[T any](all []T, limit, offset int) []T {
	if offset > len(all) {
		offset = len(all)
	}
	all = all[offset:]
	if limit > 0 && limit < len(all) {
		all = all[:limit]
	}
	return all
}

// SumsFor totals many accounts at once (BulkSummer).
func (s *MemoryStore) SumsFor(_ context.Context, ids []string, asOf time.Time) (map[string][]Balance, error) {
	want := make(map[string]bool, len(ids))
	for _, id := range ids {
		want[id] = true
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	by := map[string]map[string]*Balance{}
	for _, t := range s.txs {
		if !asOf.IsZero() && !t.PostedAt.Before(asOf) {
			continue
		}
		for _, e := range t.Entries {
			if !want[e.AccountID] {
				continue
			}
			m := by[e.AccountID]
			if m == nil {
				m = map[string]*Balance{}
				by[e.AccountID] = m
			}
			b := m[e.Currency]
			if b == nil {
				b = &Balance{Currency: e.Currency}
				m[e.Currency] = b
			}
			if e.Amount > 0 {
				b.Debits += e.Amount
			} else {
				b.Credits -= e.Amount
			}
		}
	}
	out := make(map[string][]Balance, len(by))
	for id, m := range by {
		for _, b := range m {
			out[id] = append(out[id], *b)
		}
	}
	return out, nil
}
