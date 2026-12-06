package mcp

import (
	"context"
	"errors"
	"sort"
	"sync"
	"time"
)

// DefaultApprovalTTL is how long a pending approval waits for a decision,
// and how long an approved one stays usable.
const DefaultApprovalTTL = 10 * time.Minute

// ApprovalStatus is where an approval is in its life.
type ApprovalStatus string

const (
	ApprovalPending  ApprovalStatus = "pending"
	ApprovalApproved ApprovalStatus = "approved"
	ApprovalRejected ApprovalStatus = "rejected"
	ApprovalUsed     ApprovalStatus = "used" // the approved call ran
)

// Errors returned by approval stores and Server.Approve / Reject.
var (
	ErrApprovalNotFound   = errors.New("mcp: approval not found")
	ErrApprovalNotPending = errors.New("mcp: approval was already decided or expired")
	ErrApprovalNotUsable  = errors.New("mcp: approval is not approved, or expired or used")
	ErrApprovalForbidden  = errors.New("mcp: only the user who made the request can decide it")
)

// Approval is a tool call waiting for (or given) the user's approval in
// the app's own panel (ConfirmInPanel). It matches one caller, one tool
// and one exact set of arguments, and runs once.
type Approval struct {
	ID         string
	CallerKey  string
	Audience   string
	TenantID   string
	UserID     string
	ClientName string
	Tool       string
	ToolTitle  string
	ArgsHash   string
	Arguments  Args // for the approval page; may be summarised by the panel
	Summary    string
	Status     ApprovalStatus
	CreatedAt  time.Time
	ExpiresAt  time.Time
	DecidedAt  time.Time
	DecidedBy  string
}

// Expired reports whether the approval can no longer be decided or used.
func (a *Approval) Expired(now time.Time) bool { return !now.Before(a.ExpiresAt) }

// ApprovalFilter selects approvals for a panel's "AI requests" page.
// Empty fields match anything.
type ApprovalFilter struct {
	Audience string
	TenantID string
	UserID   string
}

// ApprovalStore keeps pending approvals. Decide and Consume must be atomic:
// an approval is decided once and used once.
type ApprovalStore interface {
	Create(ctx context.Context, a *Approval) error
	Get(ctx context.Context, id string) (*Approval, error) // ErrApprovalNotFound
	// Find returns the newest approval for this exact call that is not
	// used or expired, or nil.
	Find(ctx context.Context, callerKey, tool, argsHash string) (*Approval, error)
	// Decide moves a pending, unexpired approval to approved or rejected
	// (ErrApprovalNotPending otherwise). An approval stays usable until
	// expiresAt.
	Decide(ctx context.Context, id string, status ApprovalStatus, by string, at, expiresAt time.Time) error
	// Consume moves an approved, unexpired approval to used
	// (ErrApprovalNotUsable otherwise).
	Consume(ctx context.Context, id string, at time.Time) error
	// Pending lists undecided, unexpired approvals, newest first.
	Pending(ctx context.Context, f ApprovalFilter) ([]*Approval, error)
}

// MemoryApprovals keeps approvals in process memory.
type MemoryApprovals struct {
	mu   sync.Mutex
	byID map[string]*Approval
}

// NewMemoryApprovals returns an empty in-memory store.
func NewMemoryApprovals() *MemoryApprovals {
	return &MemoryApprovals{byID: map[string]*Approval{}}
}

func (m *MemoryApprovals) gc(now time.Time) {
	for id, a := range m.byID {
		if now.Sub(a.ExpiresAt) > time.Hour {
			delete(m.byID, id)
		}
	}
}

func (m *MemoryApprovals) Create(_ context.Context, a *Approval) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.gc(time.Now())
	cp := *a
	m.byID[a.ID] = &cp
	return nil
}

func (m *MemoryApprovals) Get(_ context.Context, id string) (*Approval, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.byID[id]
	if !ok {
		return nil, ErrApprovalNotFound
	}
	cp := *a
	return &cp, nil
}

func (m *MemoryApprovals) Find(_ context.Context, callerKey, tool, argsHash string) (*Approval, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	var best *Approval
	for _, a := range m.byID {
		if a.CallerKey != callerKey || a.Tool != tool || a.ArgsHash != argsHash || a.Status == ApprovalUsed || a.Expired(now) {
			continue
		}
		if best == nil || a.CreatedAt.After(best.CreatedAt) {
			best = a
		}
	}
	if best == nil {
		return nil, nil
	}
	cp := *best
	return &cp, nil
}

func (m *MemoryApprovals) Decide(_ context.Context, id string, status ApprovalStatus, by string, at, expiresAt time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.byID[id]
	if !ok {
		return ErrApprovalNotFound
	}
	if a.Status != ApprovalPending || a.Expired(at) {
		return ErrApprovalNotPending
	}
	a.Status, a.DecidedBy, a.DecidedAt, a.ExpiresAt = status, by, at, expiresAt
	return nil
}

func (m *MemoryApprovals) Consume(_ context.Context, id string, at time.Time) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	a, ok := m.byID[id]
	if !ok {
		return ErrApprovalNotFound
	}
	if a.Status != ApprovalApproved || a.Expired(at) {
		return ErrApprovalNotUsable
	}
	a.Status = ApprovalUsed
	return nil
}

func (m *MemoryApprovals) Pending(_ context.Context, f ApprovalFilter) ([]*Approval, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	var out []*Approval
	for _, a := range m.byID {
		if a.Status != ApprovalPending || a.Expired(now) ||
			(f.Audience != "" && a.Audience != f.Audience) ||
			(f.TenantID != "" && a.TenantID != f.TenantID) ||
			(f.UserID != "" && a.UserID != f.UserID) {
			continue
		}
		cp := *a
		out = append(out, &cp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}
