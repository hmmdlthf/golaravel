package payment

import (
	"context"
	"errors"
	"sort"
	"strings"
	"sync"
	"time"
)

// Disputes
//
// A dispute (chargeback) is a customer asking their bank to take a payment
// back. The gateway reports it by webhook; the manager records it, and the
// app answers it with RespondDispute before DueAt, or gives in with
// AcceptDispute. The payment keeps its status: a dispute that is lost is not
// a refund, and the money it cost is on the dispute.

// DisputeStatus is where a dispute stands.
type DisputeStatus string

const (
	// DisputeNeedsResponse: waiting for the seller's evidence, until DueAt.
	DisputeNeedsResponse DisputeStatus = "needs_response"
	// DisputeUnderReview: the evidence is with the bank.
	DisputeUnderReview DisputeStatus = "under_review"
	// DisputeWon: the seller keeps the money.
	DisputeWon DisputeStatus = "won"
	// DisputeLost: the customer keeps the money.
	DisputeLost DisputeStatus = "lost"
	// DisputePrevented: settled before it became a chargeback.
	DisputePrevented DisputeStatus = "prevented"
	// DisputeClosed: an inquiry that ended without a chargeback.
	DisputeClosed DisputeStatus = "closed"
)

// Label is a human name, for example "Needs response".
func (s DisputeStatus) Label() string { return Status(strings.ReplaceAll(string(s), "_", " ")).Label() }

// Open reports whether the dispute is still undecided.
func (s DisputeStatus) Open() bool { return s == DisputeNeedsResponse || s == DisputeUnderReview }

// ErrDisputed means the money of a payment is held by a dispute, or gone
// with one, so it can't be refunded too.
var ErrDisputed = errors.New("payment: the payment is disputed")

// Dispute is one dispute of a payment.
type Dispute struct {
	ID        string `json:"id"`
	TenantID  string `json:"tenant_id,omitempty"`
	PaymentID string `json:"payment_id"`
	// Reference and CustomerEmail are the payment's, for lists and search.
	Reference     string        `json:"reference,omitempty"`
	CustomerEmail string        `json:"customer_email,omitempty"`
	GatewayID     string        `json:"gateway_id"`
	Driver        string        `json:"driver"`
	GatewayRef    string        `json:"gateway_ref"` // the gateway's id
	Status        DisputeStatus `json:"status"`
	// Inquiry: the bank only asks for now; no money was taken back yet.
	Inquiry bool `json:"inquiry,omitempty"`
	// AtGateway: the customer asked the gateway for the money back, and not
	// their bank (Whop's Resolution Center). When it is lost, the gateway
	// refunds the payment.
	AtGateway bool   `json:"at_gateway,omitempty"`
	Amount    int64  `json:"amount"` // the disputed part, in minor units
	Currency  string `json:"currency"`
	// Fee is what the gateway charged for the dispute, when it says so.
	// FeeCurrency can differ from the payment's.
	Fee         int64  `json:"fee,omitempty"`
	FeeCurrency string `json:"fee_currency,omitempty"`
	// Reason is the gateway's word for it: fraudulent, product_not_received,
	// duplicate, subscription_canceled and so on. ReasonCode is the card
	// network's code.
	Reason     string `json:"reason,omitempty"`
	ReasonCode string `json:"reason_code,omitempty"`
	// DueAt is the last moment to respond.
	DueAt *time.Time `json:"due_at,omitempty"`
	// Evidence is what RespondDispute sent, without the files' contents.
	Evidence      *DisputeEvidence  `json:"evidence,omitempty"`
	SubmittedAt   *time.Time        `json:"submitted_at,omitempty"`
	FailureReason string            `json:"failure_reason,omitempty"` // why the gateway couldn't send the evidence
	Data          map[string]string `json:"data,omitempty"`           // driver-owned
	Mode          Mode              `json:"mode"`
	Version       int               `json:"version"`
	OpenedAt      time.Time         `json:"opened_at"`
	ClosedAt      *time.Time        `json:"closed_at,omitempty"`
	CreatedAt     time.Time         `json:"created_at"`
	UpdatedAt     time.Time         `json:"updated_at"`
}

// Money formats the disputed amount.
func (d *Dispute) Money() string { return FormatMoney(d.Amount, d.Currency) }

// Overdue reports whether the time to respond has passed.
func (d *Dispute) Overdue(now time.Time) bool {
	return d.Status == DisputeNeedsResponse && d.DueAt != nil && now.After(*d.DueAt)
}

// DisputeEvidence is the seller's side of the story. Fill in what fits the
// reason: tracking for something that didn't arrive, access logs for a
// digital product, the policy the customer agreed to for a cancellation.
// Empty CustomerName and CustomerEmail are taken from the payment.
type DisputeEvidence struct {
	CustomerName       string `json:"customer_name,omitempty"`
	CustomerEmail      string `json:"customer_email,omitempty"`
	CustomerIP         string `json:"customer_ip,omitempty"`
	BillingAddress     string `json:"billing_address,omitempty"`
	ProductDescription string `json:"product_description,omitempty"`
	// ServiceDate is when the customer got the service, as text.
	ServiceDate string `json:"service_date,omitempty"`
	// AccessLog shows the customer used a digital product.
	AccessLog string `json:"access_log,omitempty"`
	// RefundPolicy and CancellationPolicy say how the customer was shown
	// the policy before paying.
	RefundPolicy       string `json:"refund_policy,omitempty"`
	RefundRefusal      string `json:"refund_refusal,omitempty"` // why no refund is due
	CancellationPolicy string `json:"cancellation_policy,omitempty"`
	ShippingAddress    string `json:"shipping_address,omitempty"`
	ShippingCarrier    string `json:"shipping_carrier,omitempty"`
	ShippingDate       string `json:"shipping_date,omitempty"`
	TrackingNumber     string `json:"tracking_number,omitempty"`
	// Notes is anything else the bank should know.
	Notes string        `json:"notes,omitempty"`
	Files []DisputeFile `json:"files,omitempty"`
}

// DisputeFileKind says what a file shows.
type DisputeFileKind string

const (
	DisputeFileReceipt       DisputeFileKind = "receipt"
	DisputeFileCommunication DisputeFileKind = "communication" // messages with the customer
	DisputeFileShipping      DisputeFileKind = "shipping"      // proof of delivery
	DisputeFileService       DisputeFileKind = "service"       // proof a service was given
	DisputeFileRefunds       DisputeFileKind = "refund_policy"
	DisputeFileCancellation  DisputeFileKind = "cancellation_policy"
	DisputeFileOther         DisputeFileKind = "other"
)

// DisputeFile is a document in the evidence: a PDF, JPEG or PNG. Gateways
// take one file of a kind, or a few megabytes in all, so merge them.
type DisputeFile struct {
	Kind        DisputeFileKind `json:"kind"`
	Name        string          `json:"name"`
	ContentType string          `json:"content_type"`
	Data        []byte          `json:"-"`
}

func (e *DisputeEvidence) empty() bool {
	return e.CustomerIP+e.BillingAddress+e.ProductDescription+e.ServiceDate+e.AccessLog+e.RefundPolicy+e.RefundRefusal+
		e.CancellationPolicy+e.ShippingAddress+e.ShippingCarrier+e.ShippingDate+e.TrackingNumber+e.Notes == "" && len(e.Files) == 0
}

// DisputeUpdate is a verified fact about a dispute. Zero fields are unknown
// and leave the record as it is.
type DisputeUpdate struct {
	GatewayRef string
	// PaymentID, or else PaymentRef (the payment's GatewayRef), finds the
	// payment. A dispute of a payment made outside this app has neither.
	PaymentID     string
	PaymentRef    string
	Status        DisputeStatus
	Inquiry       bool // always the current state
	AtGateway     bool
	Amount        int64
	Currency      string
	Fee           int64
	FeeCurrency   string
	Reason        string
	ReasonCode    string
	DueAt         *time.Time
	SubmittedAt   *time.Time
	FailureReason string
	OpenedAt      time.Time
	Data          map[string]string
}

// DisputeAlertKind says what a DisputeAlertUpdate warns of.
type DisputeAlertKind string

const (
	// DisputeAlertFraud: the card's bank reported the payment as fraud. A
	// refund now usually avoids the dispute.
	DisputeAlertFraud DisputeAlertKind = "fraud"
	// DisputeAlertComplaint: the customer complained to their bank, and a
	// dispute follows unless the payment is refunded.
	DisputeAlertComplaint DisputeAlertKind = "complaint"
	// DisputeAlertResolved: the card network already refunded the customer.
	DisputeAlertResolved DisputeAlertKind = "resolved"
)

// DisputeAlertUpdate is an early warning about a payment.
type DisputeAlertUpdate struct {
	PaymentID  string
	PaymentRef string // the payment's GatewayRef
	Kind       DisputeAlertKind
	// Refunded: the gateway already refunded the payment because of it.
	Refunded bool
}

// Disputer is a gateway that lets the app answer disputes.
type Disputer interface {
	// FetchDispute reads a dispute's current state by its gateway id.
	FetchDispute(ctx context.Context, ref string) (*DisputeUpdate, error)
	// RespondDispute hands in the evidence for good. It must be safe to
	// repeat after an error.
	RespondDispute(ctx context.Context, d *Dispute, e *DisputeEvidence) (*DisputeUpdate, error)
	// AcceptDispute gives in: the customer keeps the money.
	AcceptDispute(ctx context.Context, d *Dispute) (*DisputeUpdate, error)
	// Disputes lists the gateway's disputes, newest first, from a cursor
	// (empty for the first page). next is empty on the last page.
	Disputes(ctx context.Context, cursor string) (list []*DisputeUpdate, next string, err error)
}

// DisputeQuery filters Disputes. TenantID and AllTenants are set by the
// manager from the call's scope.
type DisputeQuery struct {
	TenantID   string
	AllTenants bool
	PaymentID  string
	GatewayID  string
	Status     DisputeStatus
	Open       bool // only undecided ones
	Mode       Mode
	Search     string
	Page       int
	PerPage    int
}

// DisputeStore keeps disputes. MemoryStore and SQLStore implement it.
type DisputeStore interface {
	// CreateDispute fails when the gateway's dispute is already stored.
	CreateDispute(ctx context.Context, d *Dispute) error
	// UpdateDispute saves d if its Version is still the stored one, and
	// raises it; otherwise it returns ErrVersionConflict.
	UpdateDispute(ctx context.Context, d *Dispute) error
	Dispute(ctx context.Context, id string) (*Dispute, error)
	DisputeByGatewayRef(ctx context.Context, gatewayID, ref string) (*Dispute, error)
	// Disputes lists newest first.
	Disputes(ctx context.Context, q DisputeQuery) ([]*Dispute, int, error)
	ClearDisputeTestData(ctx context.Context, tenantID string) (int, error)
}

// ---- memory store ---------------------------------------------------------------

type disputeMem struct {
	mu   sync.RWMutex
	rows map[string]*Dispute
}

func (s *MemoryStore) CreateDispute(_ context.Context, d *Dispute) error {
	m := &s.disputes
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, x := range m.rows {
		if x.ID == d.ID || x.GatewayID == d.GatewayID && x.GatewayRef == d.GatewayRef {
			return errors.New("payment: duplicate dispute")
		}
	}
	if m.rows == nil {
		m.rows = map[string]*Dispute{}
	}
	m.rows[d.ID] = jsonClone(d)
	return nil
}

func (s *MemoryStore) UpdateDispute(_ context.Context, d *Dispute) error {
	m := &s.disputes
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, ok := m.rows[d.ID]
	if !ok {
		return ErrNotFound
	}
	if cur.Version != d.Version {
		return ErrVersionConflict
	}
	d.Version++
	m.rows[d.ID] = jsonClone(d)
	return nil
}

func (s *MemoryStore) Dispute(_ context.Context, id string) (*Dispute, error) {
	m := &s.disputes
	m.mu.RLock()
	defer m.mu.RUnlock()
	if d, ok := m.rows[id]; ok {
		return jsonClone(d), nil
	}
	return nil, ErrNotFound
}

func (s *MemoryStore) DisputeByGatewayRef(_ context.Context, gatewayID, ref string) (*Dispute, error) {
	m := &s.disputes
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, d := range m.rows {
		if ref != "" && d.GatewayID == gatewayID && d.GatewayRef == ref {
			return jsonClone(d), nil
		}
	}
	return nil, ErrNotFound
}

func (s *MemoryStore) Disputes(_ context.Context, q DisputeQuery) ([]*Dispute, int, error) {
	m := &s.disputes
	m.mu.RLock()
	var out []*Dispute
	for _, d := range m.rows {
		if (q.AllTenants || d.TenantID == q.TenantID) && (q.PaymentID == "" || d.PaymentID == q.PaymentID) &&
			(q.GatewayID == "" || d.GatewayID == q.GatewayID) && (q.Status == "" || d.Status == q.Status) &&
			(!q.Open || d.Status.Open()) && (q.Mode == "" || d.Mode == q.Mode) &&
			matches(q.Search, d.ID, d.PaymentID, d.GatewayRef, d.Reference, d.CustomerEmail) {
			out = append(out, jsonClone(d))
		}
	}
	m.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool {
		if !out[i].OpenedAt.Equal(out[j].OpenedAt) {
			return out[i].OpenedAt.After(out[j].OpenedAt)
		}
		return out[i].ID > out[j].ID
	})
	return page(out, q.Page, q.PerPage), len(out), nil
}

func (s *MemoryStore) ClearDisputeTestData(_ context.Context, tenantID string) (int, error) {
	m := &s.disputes
	m.mu.Lock()
	defer m.mu.Unlock()
	n := 0
	for id, d := range m.rows {
		if d.TenantID == tenantID && d.Mode != ModeLive {
			delete(m.rows, id)
			n++
		}
	}
	return n, nil
}

// GatewayDisputer is a Disputer whose customers can also complain at the
// gateway itself. Those disputes are AtGateway.
type GatewayDisputer interface {
	// GatewayDisputes lists them, newest first, as Disputer.Disputes does.
	GatewayDisputes(ctx context.Context, cursor string) ([]*DisputeUpdate, string, error)
	// AskCustomer asks the customer for more.
	AskCustomer(ctx context.Context, d *Dispute, message string) (*DisputeUpdate, error)
}
