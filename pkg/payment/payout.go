package payment

import (
	"context"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"
)

// Payouts
//
// Payouts move money out: to a marketplace seller, a driver, a reseller or
// a referral agent. They run through the same configured gateways as
// payments (the same keys, modes, tenancy and webhook URL), with drivers
// that can pay out:
//
//   - a PayoutAccount is a recipient's account at one gateway (a Stripe
//     Connect account, a PayPal email, bank details for manual transfers);
//   - a Payout is one amount to one account, idempotent on its Key;
//   - a PayoutBatch is many payouts approved and sent together.
//
// Statuses move through PayoutTransitions; webhooks, status lookups and
// staff actions all go through the same checks, so replayed or late
// notifications change nothing they shouldn't.

var (
	// ErrPayoutAccountNotReady: the account can't receive payouts yet
	// (onboarding unfinished, restricted or disabled).
	ErrPayoutAccountNotReady = errors.New("payment: the payout account can't receive payouts")
	// ErrPayoutKeyConflict: the key was used for a different payout.
	ErrPayoutKeyConflict = errors.New("payment: the payout key was used for a different payout")
	// ErrPayoutStatus: the payout's status doesn't allow it.
	ErrPayoutStatus = errors.New("payment: not allowed in the payout's status")
	// ErrPayoutLimit: below the driver's minimum or over the daily limit.
	ErrPayoutLimit = errors.New("payment: the payout is outside the limits")
	// ErrModeMismatch: a test-mode account used with a live gateway, or the
	// reverse.
	ErrModeMismatch = errors.New("payment: the payout account belongs to the gateway's other mode")
)

// PayoutStatus is where a payout stands.
type PayoutStatus string

const (
	// PayoutPending: created, not yet accepted by the gateway (or a send
	// failed in transit and will be retried).
	PayoutPending PayoutStatus = "pending"
	// PayoutProcessing: the gateway accepted it and is moving the money,
	// or staff are to make a manual transfer.
	PayoutProcessing PayoutStatus = "processing"
	// PayoutPaid: the money left the platform.
	PayoutPaid PayoutStatus = "paid"
	// PayoutFailed: the gateway refused or couldn't deliver it. It can be
	// retried.
	PayoutFailed PayoutStatus = "failed"
	// PayoutCanceled: stopped before it was paid.
	PayoutCanceled PayoutStatus = "canceled"
	// PayoutReturned: paid, then sent back (a bounced bank transfer, an
	// unclaimed PayPal payout, a reversed Stripe transfer).
	PayoutReturned PayoutStatus = "returned"
)

// PayoutTransitions lists the allowed status changes.
var PayoutTransitions = map[PayoutStatus][]PayoutStatus{
	PayoutPending:    {PayoutProcessing, PayoutPaid, PayoutFailed, PayoutCanceled},
	PayoutProcessing: {PayoutPaid, PayoutFailed, PayoutCanceled, PayoutReturned},
	PayoutPaid:       {PayoutReturned},
	PayoutFailed:     {PayoutPending}, // RetryPayout
}

// CanTransitionPayout reports whether a payout may go from one status to
// another.
func CanTransitionPayout(from, to PayoutStatus) bool {
	for _, s := range PayoutTransitions[from] {
		if s == to {
			return true
		}
	}
	return false
}

// AccountStatus is where a payout account stands.
type AccountStatus string

const (
	// AccountOnboarding: the recipient has to finish the gateway's
	// onboarding (identity, bank account).
	AccountOnboarding AccountStatus = "pending_onboarding"
	// AccountVerifying: onboarding is done and the gateway is checking it.
	AccountVerifying AccountStatus = "pending_verification"
	// AccountActive: can receive payouts.
	AccountActive AccountStatus = "active"
	// AccountRestricted: the gateway needs more information before paying
	// out again (see RequirementsDue).
	AccountRestricted AccountStatus = "restricted"
	// AccountDisabled: switched off, by the gateway or by staff.
	AccountDisabled AccountStatus = "disabled"
)

// Recipient is who gets paid, in the app's own terms.
type Recipient struct {
	// OwnerType and OwnerID point at the app's record ("partner", "42").
	OwnerType string `json:"owner_type,omitempty"`
	OwnerID   string `json:"owner_id,omitempty"`
	Name      string `json:"name,omitempty"`
	Email     string `json:"email,omitempty"`
	// Country is an ISO code; Stripe needs it to open an account.
	Country  string `json:"country,omitempty"`
	Currency string `json:"currency,omitempty"`
}

// PayoutAccount is a recipient's account at one gateway.
type PayoutAccount struct {
	ID        string    `json:"id"`
	TenantID  string    `json:"tenant_id,omitempty"`
	GatewayID string    `json:"gateway_id"`
	Driver    string    `json:"driver"`
	Mode      Mode      `json:"mode"`
	Recipient Recipient `json:"recipient"`
	// GatewayRef is the account at the gateway (acct_…, a PayPal email).
	GatewayRef string        `json:"gateway_ref,omitempty"`
	Status     AccountStatus `json:"status"`
	// RequirementsDue is what the gateway still needs from the recipient.
	RequirementsDue []string `json:"requirements_due,omitempty"`
	StatusReason    string   `json:"status_reason,omitempty"`
	// Details are the driver's PayoutFields (bank details for manual
	// payouts). Secret ones are encrypted at rest and masked when read.
	Details   map[string]string `json:"details,omitempty"`
	Data      map[string]string `json:"data,omitempty"`
	CreatedAt time.Time         `json:"created_at"`
	UpdatedAt time.Time         `json:"updated_at"`
	Version   int               `json:"version"`
}

// Payout is one amount sent to one payout account.
type Payout struct {
	ID        string `json:"id"`
	TenantID  string `json:"tenant_id,omitempty"`
	AccountID string `json:"account_id"`
	GatewayID string `json:"gateway_id"`
	Driver    string `json:"driver"`
	Mode      Mode   `json:"mode"`
	BatchID   string `json:"batch_id,omitempty"`
	// Key makes SendPayout idempotent: a second request with the same key
	// returns this payout.
	Key         string       `json:"key"`
	Amount      int64        `json:"amount"`
	Currency    string       `json:"currency"`
	Reference   string       `json:"reference,omitempty"`
	Description string       `json:"description,omitempty"`
	Status      PayoutStatus `json:"status"`
	// Fee is what the gateway charged, when it says.
	Fee        int64  `json:"fee,omitempty"`
	GatewayRef string `json:"gateway_ref,omitempty"`
	// Attempts counts sends; a retry after a failure is a new attempt.
	Attempts      int    `json:"attempts"`
	FailureCode   string `json:"failure_code,omitempty"`
	FailureReason string `json:"failure_reason,omitempty"`
	// LastError is the latest error sending it (it stays pending and is
	// retried with the same attempt, which gateways deduplicate).
	LastError string `json:"last_error,omitempty"`
	// ApprovedBy is who approved the payout, for the audit log.
	ApprovedBy  string            `json:"approved_by,omitempty"`
	Metadata    map[string]string `json:"metadata,omitempty"`
	Data        map[string]string `json:"data,omitempty"`
	SubmittedAt time.Time         `json:"submitted_at,omitzero"`
	PaidAt      time.Time         `json:"paid_at,omitzero"`
	CreatedAt   time.Time         `json:"created_at"`
	UpdatedAt   time.Time         `json:"updated_at"`
	Version     int               `json:"version"`
}

// IdempotencyKey is the key drivers send to the gateway for the current
// attempt, so a send repeated after a network error pays once.
func (p *Payout) IdempotencyKey() string {
	return p.ID + "-" + itoa(p.Attempts)
}

// BatchStatus is where a payout batch stands.
type BatchStatus string

const (
	BatchDraft     BatchStatus = "draft"
	BatchSubmitted BatchStatus = "submitted"
	BatchCanceled  BatchStatus = "canceled"
)

// PayoutBatch is payouts approved and sent together.
type PayoutBatch struct {
	ID          string            `json:"id"`
	TenantID    string            `json:"tenant_id,omitempty"`
	GatewayID   string            `json:"gateway_id"`
	Mode        Mode              `json:"mode"`
	Status      BatchStatus       `json:"status"`
	Note        string            `json:"note,omitempty"`
	GatewayRef  string            `json:"gateway_ref,omitempty"`
	CreatedBy   string            `json:"created_by,omitempty"`
	ApprovedBy  string            `json:"approved_by,omitempty"`
	Data        map[string]string `json:"data,omitempty"`
	SubmittedAt time.Time         `json:"submitted_at,omitzero"`
	CreatedAt   time.Time         `json:"created_at"`
	UpdatedAt   time.Time         `json:"updated_at"`
	Version     int               `json:"version"`
}

// BatchSummary counts a batch's payouts per status.
type BatchSummary struct {
	Count    int                  `json:"count"`
	ByStatus map[PayoutStatus]int `json:"by_status"`
	Totals   map[string]int64     `json:"totals"` // per currency
	Paid     map[string]int64     `json:"paid"`   // per currency
}

// PayoutEvent is one entry in a payout's or account's history.
type PayoutEvent struct {
	ID string `json:"id"`
	// SubjectID is the payout, account or batch id.
	SubjectID string    `json:"subject_id"`
	Event     string    `json:"event"` // "created", "sent", "webhook", "sync", "marked_paid", ...
	From      string    `json:"from,omitempty"`
	To        string    `json:"to,omitempty"`
	Message   string    `json:"message,omitempty"`
	By        string    `json:"by,omitempty"`
	EventID   string    `json:"event_id,omitempty"`
	CreatedAt time.Time `json:"created_at"`
}

// ---- driver capabilities -----------------------------------------------------

// PayoutAccountUpdate is a gateway's word about a payout account.
type PayoutAccountUpdate struct {
	// GatewayRef identifies the account at the gateway (webhooks find the
	// account by it).
	GatewayRef      string
	Status          AccountStatus
	RequirementsDue []string
	Reason          string
	Data            map[string]string
}

// PayoutUpdate is a gateway's word about a payout.
type PayoutUpdate struct {
	// PayoutID is the manager's id when the gateway echoes it; otherwise
	// the payout is found by GatewayRef.
	PayoutID      string
	GatewayRef    string
	Status        PayoutStatus
	Fee           int64
	FailureCode   string
	FailureReason string
	Data          map[string]string
}

// Payouter is a gateway that can pay out.
type Payouter interface {
	// CreatePayoutAccount opens (or links) the recipient's account at the
	// gateway. Details hold the driver's PayoutFields, decrypted.
	CreatePayoutAccount(ctx context.Context, a *PayoutAccount) (*PayoutAccountUpdate, error)
	// SendPayout sends one payout. It must pass p.IdempotencyKey() to the
	// gateway when the gateway supports one.
	SendPayout(ctx context.Context, p *Payout, a *PayoutAccount) (*PayoutUpdate, error)
}

// PayoutAccountFetcher reads an account's status at the gateway.
type PayoutAccountFetcher interface {
	PayoutAccountStatus(ctx context.Context, a *PayoutAccount) (*PayoutAccountUpdate, error)
}

// PayoutOnboarder gives a link to the gateway's hosted onboarding (KYC).
type PayoutOnboarder interface {
	PayoutOnboardingLink(ctx context.Context, a *PayoutAccount, returnURL, refreshURL string) (string, error)
}

// PayoutStatusFetcher reads a payout's status at the gateway.
type PayoutStatusFetcher interface {
	PayoutStatus(ctx context.Context, p *Payout) (*PayoutUpdate, error)
}

// PayoutCanceler cancels a payout the gateway hasn't paid yet.
type PayoutCanceler interface {
	CancelPayout(ctx context.Context, p *Payout) (*PayoutUpdate, error)
}

// BatchPayouter sends many payouts in one call. Updates come back per
// payout (by PayoutID); payouts it doesn't mention stay as they are.
type BatchPayouter interface {
	SendPayoutBatch(ctx context.Context, b *PayoutBatch, payouts []*Payout, accounts map[string]*PayoutAccount) ([]*PayoutUpdate, error)
}

// ---- store ---------------------------------------------------------------------

// PayoutAccountQuery filters PayoutAccounts.
type PayoutAccountQuery struct {
	GatewayID string
	Status    AccountStatus
	OwnerType string
	OwnerID   string
	Mode      Mode
	Search    string
	// set by the manager
	TenantID   string
	AllTenants bool
	Page       int
	PerPage    int
}

// PayoutQuery filters Payouts.
type PayoutQuery struct {
	AccountID string
	GatewayID string
	BatchID   string
	Status    PayoutStatus
	Mode      Mode
	Reference string
	Search    string
	// Unsettled lists submitted payouts still pending or processing, for
	// SyncPayouts.
	Unsettled bool
	// set by the manager
	TenantID   string
	AllTenants bool
	Page       int
	PerPage    int
}

// PayoutBatchQuery filters PayoutBatches.
type PayoutBatchQuery struct {
	GatewayID  string
	Status     BatchStatus
	Mode       Mode
	TenantID   string
	AllTenants bool
	Page       int
	PerPage    int
}

// PayoutStore persists payout accounts, payouts, batches and their
// history. MemoryStore and SQLStore implement it.
type PayoutStore interface {
	CreatePayoutAccount(ctx context.Context, a *PayoutAccount) error
	// UpdatePayoutAccount saves a if its version is unchanged (then
	// increments it), else ErrVersionConflict.
	UpdatePayoutAccount(ctx context.Context, a *PayoutAccount) error
	PayoutAccount(ctx context.Context, id string) (*PayoutAccount, error)
	PayoutAccountByGatewayRef(ctx context.Context, gatewayID, ref string) (*PayoutAccount, error)
	PayoutAccounts(ctx context.Context, q PayoutAccountQuery) ([]*PayoutAccount, int, error)

	CreatePayout(ctx context.Context, p *Payout) error
	UpdatePayout(ctx context.Context, p *Payout) error
	Payout(ctx context.Context, id string) (*Payout, error)
	PayoutByKey(ctx context.Context, tenantID, key string) (*Payout, error)
	PayoutByGatewayRef(ctx context.Context, gatewayID, ref string) (*Payout, error)
	Payouts(ctx context.Context, q PayoutQuery) ([]*Payout, int, error)

	CreatePayoutBatch(ctx context.Context, b *PayoutBatch) error
	UpdatePayoutBatch(ctx context.Context, b *PayoutBatch) error
	PayoutBatch(ctx context.Context, id string) (*PayoutBatch, error)
	PayoutBatches(ctx context.Context, q PayoutBatchQuery) ([]*PayoutBatch, int, error)

	AddPayoutEvent(ctx context.Context, e *PayoutEvent) error
	PayoutEvents(ctx context.Context, subjectID string) ([]*PayoutEvent, error)
	// SeenPayoutEvent reports whether a gateway event id was already
	// recorded for the subject.
	SeenPayoutEvent(ctx context.Context, subjectID, eventID string) (bool, error)

	// ClearPayoutTestData deletes a tenant's test-mode accounts, payouts,
	// batches and their history.
	ClearPayoutTestData(ctx context.Context, tenantID string) (int, error)
}

// ---- memory store ----------------------------------------------------------------

type payoutMem struct {
	mu       sync.RWMutex
	accounts map[string]*PayoutAccount
	payouts  map[string]*Payout
	batches  map[string]*PayoutBatch
	events   map[string][]*PayoutEvent
}

func (s *MemoryStore) po() *payoutMem {
	s.poOnce.Do(func() {
		s.poMem = &payoutMem{accounts: map[string]*PayoutAccount{}, payouts: map[string]*Payout{},
			batches: map[string]*PayoutBatch{}, events: map[string][]*PayoutEvent{}}
	})
	return s.poMem
}

func page[T any](all []*T, pageN, perPage int) []*T {
	if perPage <= 0 {
		return all
	}
	if pageN < 1 {
		pageN = 1
	}
	from := (pageN - 1) * perPage
	if from >= len(all) {
		return nil
	}
	to := from + perPage
	if to > len(all) {
		to = len(all)
	}
	return all[from:to]
}

func (s *MemoryStore) CreatePayoutAccount(_ context.Context, a *PayoutAccount) error {
	m := s.po()
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.accounts[a.ID]; ok {
		return errors.New("payment: duplicate id")
	}
	m.accounts[a.ID] = jsonClone(a)
	return nil
}

func (s *MemoryStore) UpdatePayoutAccount(_ context.Context, a *PayoutAccount) error {
	m := s.po()
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, ok := m.accounts[a.ID]
	if !ok {
		return ErrNotFound
	}
	if cur.Version != a.Version {
		return ErrVersionConflict
	}
	a.Version++
	m.accounts[a.ID] = jsonClone(a)
	return nil
}

func (s *MemoryStore) PayoutAccount(_ context.Context, id string) (*PayoutAccount, error) {
	m := s.po()
	m.mu.RLock()
	defer m.mu.RUnlock()
	if a, ok := m.accounts[id]; ok {
		return jsonClone(a), nil
	}
	return nil, ErrNotFound
}

func (s *MemoryStore) PayoutAccountByGatewayRef(_ context.Context, gatewayID, ref string) (*PayoutAccount, error) {
	m := s.po()
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, a := range m.accounts {
		if ref != "" && a.GatewayID == gatewayID && a.GatewayRef == ref {
			return jsonClone(a), nil
		}
	}
	return nil, ErrNotFound
}

func (s *MemoryStore) PayoutAccounts(_ context.Context, q PayoutAccountQuery) ([]*PayoutAccount, int, error) {
	m := s.po()
	m.mu.RLock()
	var out []*PayoutAccount
	for _, a := range m.accounts {
		if (q.AllTenants || a.TenantID == q.TenantID) && (q.GatewayID == "" || a.GatewayID == q.GatewayID) &&
			(q.Status == "" || a.Status == q.Status) && (q.OwnerType == "" || a.Recipient.OwnerType == q.OwnerType) &&
			(q.OwnerID == "" || a.Recipient.OwnerID == q.OwnerID) && (q.Mode == "" || a.Mode == q.Mode) &&
			matches(q.Search, a.ID, a.GatewayRef, a.Recipient.Name, a.Recipient.Email, a.Recipient.OwnerID) {
			out = append(out, jsonClone(a))
		}
	}
	m.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		return out[i].ID > out[j].ID
	})
	return page(out, q.Page, q.PerPage), len(out), nil
}

func (s *MemoryStore) CreatePayout(_ context.Context, p *Payout) error {
	m := s.po()
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.payouts[p.ID]; ok {
		return errors.New("payment: duplicate id")
	}
	for _, x := range m.payouts {
		if x.TenantID == p.TenantID && x.Key == p.Key {
			return errDuplicateKey
		}
	}
	m.payouts[p.ID] = jsonClone(p)
	return nil
}

var errDuplicateKey = errors.New("payment: duplicate payout key")

func (s *MemoryStore) UpdatePayout(_ context.Context, p *Payout) error {
	m := s.po()
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, ok := m.payouts[p.ID]
	if !ok {
		return ErrNotFound
	}
	if cur.Version != p.Version {
		return ErrVersionConflict
	}
	p.Version++
	m.payouts[p.ID] = jsonClone(p)
	return nil
}

func (s *MemoryStore) Payout(_ context.Context, id string) (*Payout, error) {
	m := s.po()
	m.mu.RLock()
	defer m.mu.RUnlock()
	if p, ok := m.payouts[id]; ok {
		return jsonClone(p), nil
	}
	return nil, ErrNotFound
}

func (s *MemoryStore) PayoutByKey(_ context.Context, tenantID, key string) (*Payout, error) {
	m := s.po()
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, p := range m.payouts {
		if p.TenantID == tenantID && p.Key == key {
			return jsonClone(p), nil
		}
	}
	return nil, ErrNotFound
}

func (s *MemoryStore) PayoutByGatewayRef(_ context.Context, gatewayID, ref string) (*Payout, error) {
	m := s.po()
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, p := range m.payouts {
		if ref != "" && p.GatewayID == gatewayID && p.GatewayRef == ref {
			return jsonClone(p), nil
		}
	}
	return nil, ErrNotFound
}

func (s *MemoryStore) Payouts(_ context.Context, q PayoutQuery) ([]*Payout, int, error) {
	m := s.po()
	m.mu.RLock()
	var out []*Payout
	for _, p := range m.payouts {
		if (q.AllTenants || p.TenantID == q.TenantID) && (q.AccountID == "" || p.AccountID == q.AccountID) &&
			(q.GatewayID == "" || p.GatewayID == q.GatewayID) && (q.BatchID == "" || p.BatchID == q.BatchID) &&
			(q.Status == "" || p.Status == q.Status) && (q.Mode == "" || p.Mode == q.Mode) &&
			(q.Reference == "" || p.Reference == q.Reference) &&
			(!q.Unsettled || (!p.SubmittedAt.IsZero() && (p.Status == PayoutPending || p.Status == PayoutProcessing))) &&
			matches(q.Search, p.ID, p.Reference, p.GatewayRef, p.Key) {
			out = append(out, jsonClone(p))
		}
	}
	m.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool {
		if !out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].CreatedAt.After(out[j].CreatedAt)
		}
		return out[i].ID > out[j].ID
	})
	return page(out, q.Page, q.PerPage), len(out), nil
}

func (s *MemoryStore) CreatePayoutBatch(_ context.Context, b *PayoutBatch) error {
	m := s.po()
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.batches[b.ID]; ok {
		return errors.New("payment: duplicate id")
	}
	m.batches[b.ID] = jsonClone(b)
	return nil
}

func (s *MemoryStore) UpdatePayoutBatch(_ context.Context, b *PayoutBatch) error {
	m := s.po()
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, ok := m.batches[b.ID]
	if !ok {
		return ErrNotFound
	}
	if cur.Version != b.Version {
		return ErrVersionConflict
	}
	b.Version++
	m.batches[b.ID] = jsonClone(b)
	return nil
}

func (s *MemoryStore) PayoutBatch(_ context.Context, id string) (*PayoutBatch, error) {
	m := s.po()
	m.mu.RLock()
	defer m.mu.RUnlock()
	if b, ok := m.batches[id]; ok {
		return jsonClone(b), nil
	}
	return nil, ErrNotFound
}

func (s *MemoryStore) PayoutBatches(_ context.Context, q PayoutBatchQuery) ([]*PayoutBatch, int, error) {
	m := s.po()
	m.mu.RLock()
	var out []*PayoutBatch
	for _, b := range m.batches {
		if (q.AllTenants || b.TenantID == q.TenantID) && (q.GatewayID == "" || b.GatewayID == q.GatewayID) &&
			(q.Status == "" || b.Status == q.Status) && (q.Mode == "" || b.Mode == q.Mode) {
			out = append(out, jsonClone(b))
		}
	}
	m.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return page(out, q.Page, q.PerPage), len(out), nil
}

func (s *MemoryStore) AddPayoutEvent(_ context.Context, e *PayoutEvent) error {
	m := s.po()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.events[e.SubjectID] = append(m.events[e.SubjectID], jsonClone(e))
	return nil
}

func (s *MemoryStore) PayoutEvents(_ context.Context, subjectID string) ([]*PayoutEvent, error) {
	m := s.po()
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]*PayoutEvent, 0, len(m.events[subjectID]))
	for _, e := range m.events[subjectID] {
		out = append(out, jsonClone(e))
	}
	return out, nil
}

func (s *MemoryStore) SeenPayoutEvent(_ context.Context, subjectID, eventID string) (bool, error) {
	m := s.po()
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, e := range m.events[subjectID] {
		if eventID != "" && e.EventID == eventID {
			return true, nil
		}
	}
	return false, nil
}

func (s *MemoryStore) ClearPayoutTestData(_ context.Context, tenantID string) (int, error) {
	m := s.po()
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for id, p := range m.payouts {
		if p.TenantID == tenantID && p.Mode != ModeLive {
			delete(m.payouts, id)
			delete(m.events, id)
			n++
		}
	}
	for id, a := range m.accounts {
		if a.TenantID == tenantID && a.Mode != ModeLive {
			delete(m.accounts, id)
			delete(m.events, id)
		}
	}
	for id, b := range m.batches {
		if b.TenantID == tenantID && b.Mode != ModeLive {
			delete(m.batches, id)
			delete(m.events, id)
		}
	}
	return n, nil
}

func normCurrency(c string) string { return strings.ToUpper(strings.TrimSpace(c)) }
