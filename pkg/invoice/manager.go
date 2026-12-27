package invoice

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/events"
	"github.com/hmmdlthf/golaravel/pkg/tenantscope"
)

// Events dispatched after a change, with an Event payload.
const (
	EventFinalized     = "invoice.finalized"
	EventPaid          = "invoice.paid"
	EventPaymentAdded  = "invoice.payment_recorded"
	EventPaymentUndone = "invoice.payment_undone"
	EventVoided        = "invoice.voided"
	EventUncollectible = "invoice.uncollectible"
	EventCredited      = "invoice.credited"
)

// Event is the payload of the invoice events. Listeners post to the
// ledger, send the invoice by email, and so on.
type Event struct {
	Invoice *Invoice
	// Payment is set on EventPaymentAdded and EventPaymentUndone (and on EventPaid when a payment
	// settled it).
	Payment *PaymentRecord
	// CreditNote is set on EventCredited.
	CreditNote *Invoice
}

// Dispatcher receives events. *events.Dispatcher satisfies it.
type Dispatcher interface {
	Dispatch(eventName string, payload any) error
}

type globalEvents struct{}

func (globalEvents) Dispatch(name string, payload any) error { return events.Dispatch(name, payload) }

// Options configure a Manager.
type Options struct {
	// Store keeps issuers and invoices. Defaults to a MemoryStore.
	Store Store
	// Tenancy keeps issuers and invoices per tenant (a reseller invoicing
	// its own customers), with the platform's under "". The scope comes
	// from the context: ForPlatform, ForTenant, privacy.WithTenantID, or
	// privacy.WithBypassTenancy for reads across tenants.
	Tenancy bool
	// Events receives invoice events. Defaults to the global dispatcher in
	// pkg/events.
	Events Dispatcher
	// Renderer turns an invoice into HTML. Defaults to the built-in
	// template.
	Renderer Renderer
	// PDF turns the HTML into a PDF. Optional; see ChromePDF.
	PDF PDFRenderer
	// Now defaults to time.Now.
	Now    func() time.Time
	Logger *slog.Logger
}

// Manager issues and settles invoices.
type Manager struct {
	store    Store
	tenancy  bool
	events   Dispatcher
	renderer Renderer
	pdf      PDFRenderer
	now      func() time.Time
	log      *slog.Logger
}

// New returns a Manager.
func New(opts Options) *Manager {
	if opts.Store == nil {
		opts.Store = NewMemoryStore()
	}
	if opts.Events == nil {
		opts.Events = globalEvents{}
	}
	if opts.Renderer == nil {
		opts.Renderer = DefaultRenderer()
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	return &Manager{store: opts.Store, tenancy: opts.Tenancy, events: opts.Events, renderer: opts.Renderer,
		pdf: opts.PDF, now: opts.Now, log: opts.Logger}
}

const scopePkg = "invoice"

// ForPlatform scopes invoice calls to the platform's own issuers and
// invoices.
func ForPlatform(ctx context.Context) context.Context { return tenantscope.Platform(ctx, scopePkg) }

// ForTenant scopes invoice calls to one tenant, winning over a tenancy
// bypass.
func ForTenant(ctx context.Context, tenantID string) context.Context {
	return tenantscope.For(ctx, scopePkg, tenantID)
}

func (m *Manager) scope(ctx context.Context) (tenantscope.Scope, error) {
	return tenantscope.Resolve(ctx, scopePkg, m.tenancy)
}

func (m *Manager) writeTenant(ctx context.Context) (string, error) {
	return tenantscope.Write(ctx, scopePkg, m.tenancy)
}

// NewID returns a random id with a prefix.
func NewID(prefix string) string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return prefix + "_" + hex.EncodeToString(b)
}

func (m *Manager) dispatch(ctx context.Context, name string, ev Event) {
	if err := m.events.Dispatch(name, ev); err != nil {
		m.log.ErrorContext(ctx, "invoice: event listener failed", "event", name, "invoice", ev.Invoice.ID, "error", err)
	}
}

// ---- issuers ---------------------------------------------------------------

// SaveIssuer creates or updates an issuer. Invoices already finalized keep
// the details they were issued with.
func (m *Manager) SaveIssuer(ctx context.Context, iss *Issuer) (*Issuer, error) {
	t, err := m.writeTenant(ctx)
	if err != nil {
		return nil, err
	}
	c := *iss
	c.Name = strings.TrimSpace(c.Name)
	if c.Name == "" {
		return nil, fmt.Errorf("%w: the issuer needs a name", ErrInvalid)
	}
	if c.InvoicePrefix == "" {
		c.InvoicePrefix = "INV-"
	}
	if c.CreditNotePrefix == "" {
		c.CreditNotePrefix = "CN-"
	}
	if c.InvoicePrefix == c.CreditNotePrefix {
		return nil, fmt.Errorf("%w: invoices and credit notes need different prefixes", ErrInvalid)
	}
	if c.Padding < 0 || c.Padding > 12 || c.PaymentTermsDays < 0 {
		return nil, fmt.Errorf("%w: padding or payment terms", ErrInvalid)
	}
	now := m.now()
	if c.ID == "" {
		c.ID = NewID("iss")
		c.CreatedAt = now
	} else if prev, err := m.store.Issuer(ctx, c.ID); err == nil {
		if prev.TenantID != t {
			return nil, ErrNotFound
		}
		c.CreatedAt = prev.CreatedAt
	} else if !errors.Is(err, ErrNotFound) {
		return nil, err
	} else {
		c.CreatedAt = now
	}
	c.TenantID, c.UpdatedAt = t, now
	if err := m.store.SaveIssuer(ctx, &c); err != nil {
		return nil, err
	}
	return &c, nil
}

// Issuer returns an issuer by id.
func (m *Manager) Issuer(ctx context.Context, id string) (*Issuer, error) {
	s, err := m.scope(ctx)
	if err != nil {
		return nil, err
	}
	iss, err := m.store.Issuer(ctx, id)
	if err != nil {
		return nil, err
	}
	if !s.Owns(iss.TenantID) {
		return nil, ErrNotFound
	}
	return iss, nil
}

// Issuers lists the scope's issuers.
func (m *Manager) Issuers(ctx context.Context) ([]*Issuer, error) {
	s, err := m.scope(ctx)
	if err != nil {
		return nil, err
	}
	return m.store.Issuers(ctx, s.Tenant, s.All)
}

// ---- drafts ----------------------------------------------------------------

// CreateDraft stores a new draft invoice, computing its totals.
func (m *Manager) CreateDraft(ctx context.Context, inv Invoice) (*Invoice, error) {
	t, err := m.writeTenant(ctx)
	if err != nil {
		return nil, err
	}
	iss, err := m.Issuer(ForTenant(ctx, t), inv.IssuerID)
	if err != nil {
		return nil, fmt.Errorf("issuer %q: %w", inv.IssuerID, err)
	}
	if inv.Kind == "" {
		inv.Kind = KindInvoice
	}
	if inv.Kind != KindInvoice {
		return nil, fmt.Errorf("%w: create credit notes with CreditNote", ErrInvalid)
	}
	if inv.ID == "" {
		inv.ID = NewID("inv")
	}
	inv.TenantID, inv.IssuerID, inv.Status, inv.Number = t, iss.ID, Draft, ""
	inv.AmountPaid, inv.AmountCredited, inv.Payments, inv.Undone, inv.CreditNotes, inv.Issuer = 0, 0, nil, nil, nil, nil
	inv.IssuedAt, inv.DueAt, inv.PaidAt, inv.VoidedAt = time.Time{}, time.Time{}, time.Time{}, time.Time{}
	if err := inv.compute(); err != nil {
		return nil, err
	}
	now := m.now()
	inv.CreatedAt, inv.UpdatedAt, inv.Version = now, now, 0
	if err := m.store.Create(ctx, &inv); err != nil {
		return nil, err
	}
	return &inv, nil
}

// UpdateDraft changes a draft: edit lines, customer, notes in fn. Totals
// are recomputed.
func (m *Manager) UpdateDraft(ctx context.Context, id string, fn func(inv *Invoice) error) (*Invoice, error) {
	return m.change(ctx, id, func(inv *Invoice) error {
		if inv.Status != Draft {
			return fmt.Errorf("%w: only drafts can be edited (this one is %s)", ErrStatus, inv.Status)
		}
		keep := *inv
		if err := fn(inv); err != nil {
			return err
		}
		inv.ID, inv.TenantID, inv.IssuerID, inv.Kind, inv.Status = keep.ID, keep.TenantID, keep.IssuerID, keep.Kind, Draft
		inv.Number, inv.CreatedAt, inv.Version = "", keep.CreatedAt, keep.Version
		return inv.compute()
	})
}

// DeleteDraft removes a draft. Finalized invoices are never deleted.
func (m *Manager) DeleteDraft(ctx context.Context, id string) error {
	inv, err := m.Invoice(ctx, id)
	if err != nil {
		return err
	}
	if inv.Status != Draft {
		return fmt.Errorf("%w: only drafts can be deleted; void it instead", ErrStatus)
	}
	return m.store.DeleteDraft(ctx, id)
}

// ---- lifecycle -------------------------------------------------------------

// Finalize issues a draft: it gets the next number of its issuer, the
// issuer's details are frozen on it, and it becomes open (or paid at once
// when nothing is due).
func (m *Manager) Finalize(ctx context.Context, id string) (*Invoice, error) {
	inv, err := m.Invoice(ctx, id)
	if err != nil {
		return nil, err
	}
	if inv.Status != Draft {
		return nil, fmt.Errorf("%w: %s is already %s", ErrStatus, inv.Number, inv.Status)
	}
	if len(inv.Lines) == 0 {
		return nil, fmt.Errorf("%w: an invoice needs at least one line", ErrInvalid)
	}
	iss, err := m.store.Issuer(ctx, inv.IssuerID)
	if err != nil {
		return nil, err
	}
	if err := m.issue(ctx, inv, iss); err != nil {
		return nil, err
	}
	m.dispatch(ctx, EventFinalized, Event{Invoice: inv})
	if inv.Status == Paid {
		m.dispatch(ctx, EventPaid, Event{Invoice: inv})
	}
	return inv, nil
}

// issue numbers and stores a draft (or a new credit note).
func (m *Manager) issue(ctx context.Context, inv *Invoice, iss *Issuer) error {
	now := m.now()
	snap := *iss
	inv.Issuer = &snap
	inv.IssuedAt, inv.UpdatedAt = now, now
	terms := iss.PaymentTermsDays
	if inv.TermsDays != nil {
		terms = max(*inv.TermsDays, 0)
	}
	inv.DueAt = now.AddDate(0, 0, terms)
	if err := inv.compute(); err != nil {
		return err
	}
	inv.Status = Open
	if inv.Kind == KindCreditNote {
		// a credit note is settled when issued
		inv.AmountDue, inv.DueAt = 0, time.Time{}
	}
	if inv.AmountDue <= 0 {
		inv.Status, inv.PaidAt = Paid, now
	}
	year := now.UTC().Year()
	return m.store.Finalize(ctx, inv, iss.series(inv.Kind, year), func(seq int64) string {
		return iss.number(inv.Kind, year, seq)
	})
}

// RecordPayment adds money received to an open (or uncollectible)
// invoice. A payment whose Ref is already recorded changes nothing, so a
// replayed webhook is harmless. When nothing is left due, it is paid.
func (m *Manager) RecordPayment(ctx context.Context, id string, p PaymentRecord) (*Invoice, error) {
	p.Ref = strings.TrimSpace(p.Ref)
	if p.Ref == "" || p.Amount <= 0 {
		return nil, fmt.Errorf("%w: a payment needs a ref and a positive amount", ErrInvalid)
	}
	if p.At.IsZero() {
		p.At = m.now()
	}
	var added bool
	inv, err := m.change(ctx, id, func(inv *Invoice) error {
		added = false
		for _, prev := range inv.Payments {
			if prev.Ref == p.Ref {
				return nil
			}
		}
		if inv.Status != Open && inv.Status != Uncollectible {
			return fmt.Errorf("%w: can't pay a %s invoice", ErrStatus, inv.Status)
		}
		if p.Amount > inv.AmountDue {
			return fmt.Errorf("%w: %d paid, %d due", ErrOverpaid, p.Amount, inv.AmountDue)
		}
		inv.Payments = append(inv.Payments, p)
		inv.AmountPaid += p.Amount
		inv.AmountDue -= p.Amount
		if inv.AmountDue == 0 {
			inv.Status, inv.PaidAt = Paid, p.At
		}
		added = true
		return nil
	})
	if err != nil || !added {
		return inv, err
	}
	m.dispatch(ctx, EventPaymentAdded, Event{Invoice: inv, Payment: &p})
	if inv.Status == Paid {
		m.dispatch(ctx, EventPaid, Event{Invoice: inv, Payment: &p})
	}
	return inv, nil
}

// UndoPayment takes back a payment that was recorded by mistake: the amount
// is due again. It is for payments people type in, not for giving money back.
func (m *Manager) UndoPayment(ctx context.Context, id, ref string) (*Invoice, error) {
	var gone PaymentRecord
	inv, err := m.change(ctx, id, func(inv *Invoice) error {
		i := slices.IndexFunc(inv.Payments, func(p PaymentRecord) bool { return p.Ref == ref })
		if i < 0 {
			return fmt.Errorf("%w: no such payment", ErrNotFound)
		}
		if inv.Status != Open && inv.Status != Paid && inv.Status != Uncollectible {
			return fmt.Errorf("%w: the invoice is %s", ErrStatus, inv.Status)
		}
		gone = inv.Payments[i]
		inv.Payments = slices.Delete(inv.Payments, i, i+1)
		inv.Undone = append(inv.Undone, gone)
		inv.AmountPaid -= gone.Amount
		inv.AmountDue = max(inv.Total-inv.AmountPaid-inv.AmountCredited, 0)
		if inv.Status == Paid && inv.AmountDue > 0 {
			inv.Status, inv.PaidAt = Open, time.Time{}
		}
		return nil
	})
	if err == nil {
		m.dispatch(ctx, EventPaymentUndone, Event{Invoice: inv, Payment: &gone})
	}
	return inv, err
}

// Void cancels an open invoice that has no payments. It keeps its number.
// A paid invoice is corrected with a credit note instead.
func (m *Manager) Void(ctx context.Context, id, reason string) (*Invoice, error) {
	inv, err := m.change(ctx, id, func(inv *Invoice) error {
		if inv.Status != Open && inv.Status != Uncollectible {
			return fmt.Errorf("%w: can't void a %s invoice", ErrStatus, inv.Status)
		}
		if inv.AmountPaid > 0 {
			return fmt.Errorf("%w: it has payments; issue a credit note instead", ErrStatus)
		}
		inv.Status, inv.VoidedAt, inv.StatusReason = Void, m.now(), reason
		return nil
	})
	if err == nil {
		m.dispatch(ctx, EventVoided, Event{Invoice: inv})
	}
	return inv, err
}

// MarkUncollectible writes off an open invoice. A later payment still
// settles it.
func (m *Manager) MarkUncollectible(ctx context.Context, id, reason string) (*Invoice, error) {
	inv, err := m.change(ctx, id, func(inv *Invoice) error {
		if inv.Status != Open {
			return fmt.Errorf("%w: only open invoices can be written off", ErrStatus)
		}
		inv.Status, inv.StatusReason = Uncollectible, reason
		return nil
	})
	if err == nil {
		m.dispatch(ctx, EventUncollectible, Event{Invoice: inv})
	}
	return inv, err
}

// CreditNote issues a credit note against a finalized invoice: lines nil
// credits everything not yet credited. On an open invoice it lowers what
// is due (paying it when nothing is left); on a paid one it is credit the
// customer is owed, to refund or use later.
func (m *Manager) CreditNote(ctx context.Context, invoiceID string, lines []Line, reason string) (*Invoice, *Invoice, error) {
	orig, err := m.Invoice(ctx, invoiceID)
	if err != nil {
		return nil, nil, err
	}
	if orig.Kind != KindInvoice || orig.Status == Draft || orig.Status == Void {
		return nil, nil, fmt.Errorf("%w: credit notes are for issued invoices (this one is %s)", ErrStatus, orig.Status)
	}
	cn := Invoice{
		ID: NewID("cn"), TenantID: orig.TenantID, IssuerID: orig.IssuerID, Kind: KindCreditNote, Currency: orig.Currency,
		Customer: orig.Customer, ReverseCharge: orig.ReverseCharge, Notes: reason, Ref: orig.Ref, CreditFor: orig.ID,
		Lines: lines,
	}
	if lines == nil {
		remaining := orig.Total - orig.AmountCredited
		if remaining <= 0 {
			return nil, nil, fmt.Errorf("%w: the invoice is fully credited", ErrOverpaid)
		}
		if orig.AmountCredited == 0 {
			cn.Lines = append([]Line(nil), orig.Lines...)
		} else {
			// what is left, as one line (tax already included)
			cn.Lines = []Line{{Description: "Credit for " + orig.Number, Amount: remaining}}
		}
	}
	if err := cn.compute(); err != nil {
		return nil, nil, err
	}
	if cn.Total > orig.Total-orig.AmountCredited {
		return nil, nil, fmt.Errorf("%w: credit %d, creditable %d", ErrOverpaid, cn.Total, orig.Total-orig.AmountCredited)
	}
	now := m.now()
	cn.CreatedAt, cn.AmountDue = now, 0
	iss, err := m.store.Issuer(ctx, orig.IssuerID)
	if err != nil {
		return nil, nil, err
	}
	// The credit note is stored as a draft first, then numbered; then the
	// invoice is credited. A crash in between leaves a draft credit note
	// that can be finalized or deleted, never a half-credited invoice.
	cn.Status = Draft
	if err := m.store.Create(ctx, &cn); err != nil {
		return nil, nil, err
	}
	if err := m.issue(ctx, &cn, iss); err != nil {
		return nil, nil, err
	}
	paidNow := false
	inv, err := m.change(ctx, orig.ID, func(inv *Invoice) error {
		paidNow = false
		inv.AmountCredited += cn.Total
		inv.CreditNotes = append(inv.CreditNotes, cn.ID)
		inv.AmountDue = inv.Total - inv.AmountPaid - inv.AmountCredited
		if inv.AmountDue < 0 {
			inv.AmountDue = 0 // credited after payment: the customer is owed a refund
		}
		if inv.AmountDue == 0 && (inv.Status == Open || inv.Status == Uncollectible) {
			inv.Status, inv.PaidAt, paidNow = Paid, now, true
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	m.dispatch(ctx, EventCredited, Event{Invoice: inv, CreditNote: &cn})
	if paidNow {
		m.dispatch(ctx, EventPaid, Event{Invoice: inv})
	}
	return inv, &cn, nil
}

// change applies fn to an invoice and stores it, retrying when it changed
// concurrently.
func (m *Manager) change(ctx context.Context, id string, fn func(inv *Invoice) error) (*Invoice, error) {
	for attempt := 0; ; attempt++ {
		inv, err := m.Invoice(ctx, id)
		if err != nil {
			return nil, err
		}
		before := inv.Version
		if err := fn(inv); err != nil {
			return nil, err
		}
		if inv.Version != before {
			return nil, fmt.Errorf("invoice: version changed inside an update")
		}
		inv.UpdatedAt = m.now()
		err = m.store.Update(ctx, inv)
		if errors.Is(err, ErrConflict) && attempt < 5 {
			continue
		}
		if err != nil {
			return nil, err
		}
		return inv, nil
	}
}

// SetMeta changes keys of an invoice's Meta, in any status: notes of the app
// that are not part of the paper. An empty value removes the key.
func (m *Manager) SetMeta(ctx context.Context, id string, meta map[string]string) (*Invoice, error) {
	return m.change(ctx, id, func(inv *Invoice) error {
		out := maps.Clone(inv.Meta)
		if out == nil {
			out = map[string]string{}
		}
		for k, v := range meta {
			if out[k] = v; v == "" {
				delete(out, k)
			}
		}
		inv.Meta = out
		return nil
	})
}

// ---- reading ---------------------------------------------------------------

// Invoice returns an invoice or credit note by id.
func (m *Manager) Invoice(ctx context.Context, id string) (*Invoice, error) {
	s, err := m.scope(ctx)
	if err != nil {
		return nil, err
	}
	inv, err := m.store.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if !s.Owns(inv.TenantID) {
		return nil, ErrNotFound
	}
	return inv, nil
}

// Query filters Invoices.
type Query struct {
	IssuerID   string
	CustomerID string
	Kind       Kind
	Status     Status
	Ref        string
	// Overdue lists open invoices past their due date (as of Now).
	Overdue bool
	Now     time.Time
	Limit   int
	Offset  int
	// set by the manager
	TenantID   string
	AllTenants bool
}

// Invoices lists invoices, newest first, and the total count.
func (m *Manager) Invoices(ctx context.Context, q Query) ([]*Invoice, int, error) {
	s, err := m.scope(ctx)
	if err != nil {
		return nil, 0, err
	}
	q.TenantID, q.AllTenants = s.Tenant, s.All
	if q.Overdue {
		q.Status = Open
		if q.Now.IsZero() {
			q.Now = m.now()
		}
	}
	return m.store.List(ctx, q)
}
