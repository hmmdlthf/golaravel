// Package proofs keeps the payments customers say they made on an invoice (a
// bank transfer, a cash deposit) until staff check them. The customer sends
// the amount, the reference and photos or PDFs of the receipts; staff accept,
// which records the payment on the invoice, or reject with a reason the
// customer sees. An invoice can have any number of them: one paid in three
// transfers has three proofs, each decided on its own.
//
//	m, _ := proofs.New(proofs.Options{Invoices: invoices, Store: store})
//	p, err := m.Submit(ctx, proofs.Submission{InvoiceID: inv.ID, CustomerID: tenant, Amount: 35000,
//		Reference: "BOC-778812", Files: []proofs.Upload{{Name: "slip.jpg", Data: data}}})
//	p, err = m.Accept(ctx, p.ID, 0, "staff@example.com") // or m.Reject(ctx, p.ID, "Not in our account", by)
package proofs

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/hmmdlthf/golaravel/pkg/events"
	"github.com/hmmdlthf/golaravel/pkg/invoice"
	"github.com/hmmdlthf/golaravel/pkg/payment"
	"github.com/hmmdlthf/golaravel/pkg/storage"
	"github.com/hmmdlthf/golaravel/pkg/tenantscope"
)

// Status is where a proof stands.
type Status string

const (
	Pending  Status = "pending"
	Accepted Status = "accepted"
	Rejected Status = "rejected"
)

// Events dispatched after a change; the payload is an Event.
const (
	EventSubmitted = "invoice.proof_submitted"
	EventAccepted  = "invoice.proof_accepted"
	EventRejected  = "invoice.proof_rejected"
)

// Event is the payload of the proof events.
type Event struct{ Proof *Proof }

// Kinds of error, for errors.Is. What Error() says can be shown to the user.
var (
	ErrNotFound   = errors.New("proofs: not found")
	ErrInvalid    = errors.New("proofs: invalid")
	ErrDuplicate  = errors.New("proofs: already sent")
	ErrNothingDue = errors.New("proofs: nothing left to pay")
	ErrDecided    = errors.New("proofs: already decided")
	ErrConflict   = errors.New("proofs: changed by someone else")
)

// Error is a refusal in words for the user, of one of the kinds above.
type Error struct {
	Kind    error
	Message string
}

func (e *Error) Error() string { return e.Message }
func (e *Error) Unwrap() error { return e.Kind }

func refuse(kind error, format string, args ...any) error {
	return &Error{Kind: kind, Message: fmt.Sprintf(format, args...)}
}

// File is a stored receipt.
type File struct {
	Name        string `json:"name"` // as the customer named it
	Path        string `json:"path"` // on the manager's disk
	ContentType string `json:"content_type"`
	Size        int64  `json:"size"`
}

// Proof is one payment a customer says they made on an invoice.
type Proof struct {
	ID            string `json:"id"`
	TenantID      string `json:"tenant_id,omitempty"` // whose invoice it is (invoice.Invoice.TenantID)
	InvoiceID     string `json:"invoice_id"`
	InvoiceNumber string `json:"invoice_number"`
	CustomerID    string `json:"customer_id"`
	CustomerName  string `json:"customer_name"`
	Currency      string `json:"currency"`
	// Amount is what the customer says they paid; AcceptedAmount what staff
	// recorded on the invoice. Both in minor units.
	Amount         int64     `json:"amount"`
	AcceptedAmount int64     `json:"accepted_amount,omitempty"`
	Method         string    `json:"method"`
	Reference      string    `json:"reference,omitempty"`
	Files          []File    `json:"files,omitempty"`
	Status         Status    `json:"status"`
	Reason         string    `json:"reason,omitempty"` // why it was rejected
	SubmittedBy    string    `json:"submitted_by,omitempty"`
	SubmittedAt    time.Time `json:"submitted_at"`
	ReviewedBy     string    `json:"reviewed_by,omitempty"`
	ReviewedAt     time.Time `json:"reviewed_at,omitzero"`
	Version        int       `json:"version"`
	// Key is unique among the proofs that count, so the same transfer can't
	// be sent twice for an invoice. A rejected proof gives its key back.
	Key string `json:"-"`
}

// PaymentRef is the Ref of the payment an accepted proof records.
func (p *Proof) PaymentRef() string { return "proof:" + p.ID }

// Upload is a receipt as the customer sent it.
type Upload struct {
	Name string
	Data []byte
}

// Submission is a payment to report.
type Submission struct {
	InvoiceID string
	// CustomerID must be the invoice's customer when it is set. Leave it empty
	// only when the caller has checked who may pay the invoice.
	CustomerID string
	Amount     int64  // minor units; 0 is all that is left to pay
	Method     string // default "bank_transfer"
	Reference  string // a reference or a file is required
	Files      []Upload
	By         string
}

// Options configure a Manager.
type Options struct {
	Invoices *invoice.Manager // required
	Store    Store            // default NewMemoryStore
	// Tenancy is the invoice manager's own setting: proofs follow the scope
	// of ctx (invoice.ForPlatform, invoice.ForTenant) as invoices do.
	Tenancy bool
	// Disk names the storage disk of the receipts; default "local". It should
	// be private. Dir is the folder on it, default "payment-proofs".
	Disk, Dir string
	MaxFiles  int   // per proof, default 3
	MaxBytes  int64 // per file, default 10 MB
	// Events receives the proof events; default the global dispatcher.
	Events invoice.Dispatcher
	Now    func() time.Time
	Logger *slog.Logger
}

// Manager takes and decides proofs.
type Manager struct{ o Options }

type globalEvents struct{}

func (globalEvents) Dispatch(name string, payload any) error { return events.Dispatch(name, payload) }

// New returns a Manager.
func New(o Options) (*Manager, error) {
	if o.Invoices == nil {
		return nil, errors.New("proofs: Options.Invoices is required")
	}
	if o.Store == nil {
		o.Store = NewMemoryStore()
	}
	if o.Disk == "" {
		o.Disk = "local"
	}
	if o.Dir = strings.Trim(o.Dir, "/"); o.Dir == "" {
		o.Dir = "payment-proofs"
	}
	if o.MaxFiles <= 0 {
		o.MaxFiles = 3
	}
	if o.MaxBytes <= 0 {
		o.MaxBytes = 10 << 20
	}
	if o.Events == nil {
		o.Events = globalEvents{}
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	return &Manager{o: o}, nil
}

// MaxFiles is how many receipts a proof can have, MaxBytes how large each is.
func (m *Manager) MaxFiles() int   { return m.o.MaxFiles }
func (m *Manager) MaxBytes() int64 { return m.o.MaxBytes }

func (m *Manager) dispatch(ctx context.Context, name string, p *Proof) {
	if err := m.o.Events.Dispatch(name, Event{Proof: p}); err != nil {
		m.o.Logger.ErrorContext(ctx, "proofs: event listener failed", "event", name, "proof", p.ID, "error", err)
	}
}

// ---- customers ---------------------------------------------------------------

// fileTypes are the receipts taken, by content, with their extension.
var fileTypes = map[string]string{"image/jpeg": ".jpg", "image/png": ".png", "image/webp": ".webp", "application/pdf": ".pdf"}

// Submit stores a payment the customer made on an open invoice, for staff to
// check. Nothing is paid yet. What waits already counts: the proofs waiting on
// an invoice never add up to more than is due.
func (m *Manager) Submit(ctx context.Context, s Submission) (*Proof, error) {
	inv, err := m.o.Invoices.Invoice(ctx, s.InvoiceID)
	if errors.Is(err, invoice.ErrNotFound) || err == nil && s.CustomerID != "" && inv.Customer.ID != s.CustomerID {
		return nil, refuse(ErrNotFound, "The invoice is not available.")
	}
	if err != nil {
		return nil, err
	}
	s.Reference = strings.Join(strings.Fields(s.Reference), " ")
	if utf8.RuneCountInString(s.Reference) > 100 {
		return nil, refuse(ErrInvalid, "The reference can be up to 100 characters.")
	}
	if s.Reference == "" && len(s.Files) == 0 {
		return nil, refuse(ErrInvalid, "Attach the receipt, or enter its reference.")
	}
	if len(s.Files) > m.o.MaxFiles {
		return nil, refuse(ErrInvalid, "Attach up to %d files.", m.o.MaxFiles)
	}
	if s.Amount < 0 {
		return nil, refuse(ErrInvalid, "Enter the amount you paid.")
	}
	waiting, err := m.Waiting(ctx, inv.ID)
	if err != nil {
		return nil, err
	}
	left := inv.AmountDue - waiting
	if inv.Kind != invoice.KindInvoice || inv.Status != invoice.Open && inv.Status != invoice.Uncollectible || left <= 0 {
		return nil, refuse(ErrNothingDue, "Nothing is left to pay on this invoice.")
	}
	if s.Amount == 0 {
		s.Amount = left
	}
	if s.Amount > left {
		return nil, refuse(ErrInvalid, "Only %s is left to pay on this invoice.", payment.FormatMoney(left, inv.Currency))
	}
	if s.Method == "" {
		s.Method = "bank_transfer"
	}

	p := &Proof{ID: invoice.NewID("prf"), TenantID: inv.TenantID, InvoiceID: inv.ID, InvoiceNumber: inv.Number,
		CustomerID: inv.Customer.ID, CustomerName: inv.Customer.Name, Currency: inv.Currency, Amount: s.Amount, Method: s.Method,
		Reference: s.Reference, Status: Pending, SubmittedBy: s.By, SubmittedAt: m.o.Now().UTC()}
	sum := sha256.New()
	for i, f := range s.Files {
		if len(f.Data) == 0 {
			return nil, refuse(ErrInvalid, "%s is empty.", displayName(f.Name))
		}
		if int64(len(f.Data)) > m.o.MaxBytes {
			return nil, refuse(ErrInvalid, "%s is too large; a file can be up to %d MB.", displayName(f.Name), m.o.MaxBytes>>20)
		}
		ct := http.DetectContentType(f.Data)
		ext, ok := fileTypes[ct]
		if !ok {
			return nil, refuse(ErrInvalid, "%s is not a JPEG, PNG or WebP photo or a PDF.", displayName(f.Name))
		}
		p.Files = append(p.Files, File{Name: displayName(f.Name), ContentType: ct, Size: int64(len(f.Data)),
			Path: fmt.Sprintf("%s/%s/%s-%d%s", m.o.Dir, inv.ID, p.ID, i+1, ext)})
		sum.Write(f.Data)
	}
	if s.Reference != "" {
		sum.Reset()
		sum.Write([]byte("ref:" + strings.ToLower(strings.ReplaceAll(s.Reference, " ", ""))))
	}
	p.Key = inv.ID + ":" + hex.EncodeToString(sum.Sum(nil))

	var disk storage.Driver
	if len(p.Files) > 0 {
		if disk = storage.Disk(m.o.Disk); disk == nil {
			return nil, fmt.Errorf("proofs: storage disk %q is not configured", m.o.Disk)
		}
	}
	undo := func() {
		for _, f := range p.Files {
			_ = disk.Delete(f.Path)
		}
	}
	for i, f := range p.Files {
		if err := disk.PutReader(f.Path, bytes.NewReader(s.Files[i].Data)); err != nil {
			undo()
			return nil, fmt.Errorf("proofs: storing a receipt: %w", err)
		}
	}
	if err := m.o.Store.Create(ctx, p); err != nil {
		undo()
		if errors.Is(err, ErrDuplicate) {
			return nil, refuse(ErrDuplicate, "This payment was sent before.")
		}
		return nil, err
	}
	m.dispatch(ctx, EventSubmitted, p)
	return p, nil
}

// displayName is a file name safe to show: no folders or control characters,
// at most 100 characters.
func displayName(name string) string {
	name = name[strings.LastIndexAny(name, `/\`)+1:]
	name = strings.TrimSpace(strings.Map(func(r rune) rune {
		if r == utf8.RuneError || !unicode.IsPrint(r) {
			return -1
		}
		return r
	}, name))
	if r := []rune(name); len(r) > 100 {
		name = string(r[:100])
	}
	if name == "" {
		return "Receipt"
	}
	return name
}

// ---- staff -------------------------------------------------------------------

// Accept records the payment on the invoice and marks the proof accepted.
// amount is what really arrived, in minor units; 0 is the proof's own amount.
//
// The payment is recorded first, once per proof, so accepting twice, two staff
// at once, or a crash halfway never pays twice or loses a payment.
func (m *Manager) Accept(ctx context.Context, id string, amount int64, by string) (*Proof, error) {
	p, err := m.Proof(ctx, id)
	if err != nil {
		return nil, err
	}
	if p.Status != Pending {
		return nil, decided(p)
	}
	inv, err := m.o.Invoices.Invoice(ctx, p.InvoiceID)
	if err != nil {
		return nil, err
	}
	if amount < 0 {
		return nil, refuse(ErrInvalid, "Enter the amount that arrived.")
	}
	if amount == 0 {
		amount = p.Amount
	}
	if recorded(inv, p) == 0 { // else an earlier try got as far as the payment
		if inv.Status != invoice.Open && inv.Status != invoice.Uncollectible {
			return nil, refuse(ErrNothingDue, "The invoice is %s, so it can't take this payment. If the money arrived, refund it, then reject this.", inv.Status)
		}
		if amount > inv.AmountDue {
			return nil, refuse(ErrInvalid, "Only %s is left to pay on this invoice.", payment.FormatMoney(inv.AmountDue, inv.Currency))
		}
	}
	note := "Confirmed by " + by
	if p.Reference != "" {
		note = "Reference " + p.Reference + ". " + note
	}
	inv, err = m.o.Invoices.RecordPayment(ctx, p.InvoiceID, invoice.PaymentRecord{Ref: p.PaymentRef(), Amount: amount,
		Method: p.Method, At: m.o.Now().UTC(), Note: note})
	if errors.Is(err, invoice.ErrOverpaid) || errors.Is(err, invoice.ErrStatus) {
		return nil, refuse(ErrConflict, "The invoice changed meanwhile. Check what is left to pay and try again.")
	}
	if err != nil {
		return nil, err
	}
	// the payment stands, whatever a second person did to the proof meanwhile
	for try := 0; ; try++ {
		if p.Status == Accepted {
			return p, nil
		}
		p.Status, p.AcceptedAmount, p.Reason = Accepted, recorded(inv, p), ""
		p.ReviewedBy, p.ReviewedAt = by, m.o.Now().UTC()
		if err = m.o.Store.Update(ctx, p); err == nil {
			m.dispatch(ctx, EventAccepted, p)
			return p, nil
		}
		if !errors.Is(err, ErrConflict) || try == 5 {
			return nil, err
		}
		if p, err = m.Proof(ctx, id); err != nil {
			return nil, err
		}
	}
}

// recorded is the amount already on the invoice for a proof.
func recorded(inv *invoice.Invoice, p *Proof) int64 {
	for _, pr := range inv.Payments {
		if pr.Ref == p.PaymentRef() {
			return pr.Amount
		}
	}
	return 0
}

func decided(p *Proof) error {
	return refuse(ErrDecided, "This payment was already %s.", p.Status)
}

// Reject turns a proof down. The reason is required; the customer sees it and
// can send the payment again.
func (m *Manager) Reject(ctx context.Context, id, reason, by string) (*Proof, error) {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return nil, refuse(ErrInvalid, "Say why, so the customer knows what to do.")
	}
	if utf8.RuneCountInString(reason) > 500 {
		return nil, refuse(ErrInvalid, "The reason can be up to 500 characters.")
	}
	p, err := m.Proof(ctx, id)
	if err != nil {
		return nil, err
	}
	if p.Status != Pending {
		return nil, decided(p)
	}
	inv, err := m.o.Invoices.Invoice(ctx, p.InvoiceID)
	if err != nil {
		return nil, err
	}
	if recorded(inv, p) > 0 { // accepted, but that was cut short
		return nil, refuse(ErrDecided, "This payment is already on the invoice. Accept it to finish.")
	}
	p.Status, p.Reason, p.ReviewedBy, p.ReviewedAt, p.Key = Rejected, reason, by, m.o.Now().UTC(), p.ID
	if err := m.o.Store.Update(ctx, p); err != nil {
		if errors.Is(err, ErrConflict) {
			return nil, refuse(ErrDecided, "Someone else just decided this payment.")
		}
		return nil, err
	}
	m.dispatch(ctx, EventRejected, p)
	return p, nil
}

// ---- reads -------------------------------------------------------------------

// Proof loads one proof.
func (m *Manager) Proof(ctx context.Context, id string) (*Proof, error) {
	sc, err := tenantscope.Resolve(ctx, "invoice", m.o.Tenancy)
	if err != nil {
		return nil, err
	}
	p, err := m.o.Store.Get(ctx, id)
	if errors.Is(err, ErrNotFound) || err == nil && !sc.Owns(p.TenantID) {
		return nil, refuse(ErrNotFound, "The payment is not available.")
	}
	return p, err
}

// Proofs lists proofs, those waiting first and then newest first, and how many
// match.
func (m *Manager) Proofs(ctx context.Context, q Query) ([]*Proof, int, error) {
	sc, err := tenantscope.Resolve(ctx, "invoice", m.o.Tenancy)
	if err != nil {
		return nil, 0, err
	}
	q.TenantID, q.AllTenants = sc.Tenant, sc.All
	return m.o.Store.List(ctx, q)
}

// Waiting is the sum of an invoice's proofs that nobody decided yet.
func (m *Manager) Waiting(ctx context.Context, invoiceID string) (int64, error) {
	by, err := m.waiting(ctx, Query{InvoiceIDs: []string{invoiceID}})
	return by[invoiceID].Amount, err
}

// Totals are proofs that wait on one invoice.
type Totals struct {
	Count  int
	Amount int64
}

// WaitingByInvoice is what waits on each of the invoices given; one with
// nothing waiting is left out.
func (m *Manager) WaitingByInvoice(ctx context.Context, invoiceIDs ...string) (map[string]Totals, error) {
	if len(invoiceIDs) == 0 {
		return nil, nil
	}
	return m.waiting(ctx, Query{InvoiceIDs: invoiceIDs})
}

// WaitingByCustomer is what waits on each of a customer's invoices.
func (m *Manager) WaitingByCustomer(ctx context.Context, customerID string) (map[string]Totals, error) {
	return m.waiting(ctx, Query{CustomerID: customerID})
}

func (m *Manager) waiting(ctx context.Context, q Query) (map[string]Totals, error) {
	q.Status = Pending
	list, _, err := m.Proofs(ctx, q)
	if err != nil {
		return nil, err
	}
	out := map[string]Totals{}
	for _, p := range list {
		t := out[p.InvoiceID]
		t.Count++
		t.Amount += p.Amount
		out[p.InvoiceID] = t
	}
	return out, nil
}

// FileURL is a link to a receipt that works for ttl ("" when there is none).
// Give it only to someone who may see the proof.
func (m *Manager) FileURL(f File, ttl time.Duration) string {
	u, err := storage.DisplayURL(f.Path, ttl, m.o.Disk)
	if err != nil {
		m.o.Logger.Error("proofs: linking a receipt", "path", f.Path, "error", err)
		return ""
	}
	return u
}

// OpenFile opens receipt n (from 0) of a proof. The caller closes it.
func (m *Manager) OpenFile(ctx context.Context, id string, n int) (io.ReadCloser, File, error) {
	p, err := m.Proof(ctx, id)
	if err != nil {
		return nil, File{}, err
	}
	if n < 0 || n >= len(p.Files) {
		return nil, File{}, refuse(ErrNotFound, "The receipt is not available.")
	}
	disk := storage.Disk(m.o.Disk)
	if disk == nil {
		return nil, File{}, fmt.Errorf("proofs: storage disk %q is not configured", m.o.Disk)
	}
	r, err := disk.GetStream(p.Files[n].Path)
	return r, p.Files[n], err
}

// ---- stores ------------------------------------------------------------------

// Query filters Proofs. Empty fields match anything; Limit 0 is no limit.
type Query struct {
	InvoiceIDs []string
	CustomerID string
	Status     Status
	Search     string // in the invoice number, customer name and reference
	Limit      int
	Offset     int

	// set by the manager from the scope of ctx
	TenantID   string
	AllTenants bool
}

// Store keeps proofs.
type Store interface {
	// Create stores a new proof; ErrDuplicate when its Key is taken.
	Create(ctx context.Context, p *Proof) error
	// Update saves p if its Version is still the stored one and adds one to
	// it; else ErrConflict.
	Update(ctx context.Context, p *Proof) error
	Get(ctx context.Context, id string) (*Proof, error)
	// List returns the proofs of a query, pending first, then newest first,
	// and how many match without Limit and Offset.
	List(ctx context.Context, q Query) ([]*Proof, int, error)
}

func (p *Proof) search() string {
	return strings.ToLower(p.InvoiceNumber + " " + p.CustomerName + " " + p.Reference)
}

func (q Query) matches(p *Proof) bool {
	return (q.AllTenants || p.TenantID == q.TenantID) &&
		(len(q.InvoiceIDs) == 0 || slices.Contains(q.InvoiceIDs, p.InvoiceID)) &&
		(q.CustomerID == "" || p.CustomerID == q.CustomerID) &&
		(q.Status == "" || p.Status == q.Status) &&
		strings.Contains(p.search(), strings.ToLower(strings.TrimSpace(q.Search)))
}
