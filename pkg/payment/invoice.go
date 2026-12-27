package payment

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// InvoiceRequest asks a gateway to bill a customer by email: the customer
// pays on the gateway's invoice page, on or after the day it arrives.
// Invoices with numbers and tax of your own are pkg/invoice.
type InvoiceRequest struct {
	CheckoutRequest           // Customer.Email is required
	DueAt           time.Time // zero: due straight away
	Memo            string    // a note to the customer, on the invoice
}

// GatewayInvoice is what a driver receives.
type GatewayInvoice struct {
	GatewayCheckout
	DueAt time.Time // zero: due straight away
	Memo  string
}

// Invoicer emails invoices and collects them on the gateway's page.
type Invoicer interface {
	// SendInvoice sends it. The session's action opens the invoice's page.
	// When it fails, no payable invoice may stay behind.
	SendInvoice(ctx context.Context, req *GatewayInvoice) (*Session, error)
	// VoidInvoice makes sure an unpaid invoice can't be paid anymore.
	VoidInvoice(ctx context.Context, p *Payment) (*Update, error)
}

// IsInvoice reports whether the payment was sent as an invoice.
func (p *Payment) IsInvoice() bool { return p.DueAt != nil }

// Overdue reports whether an invoice is unpaid after its due date.
func (p *Payment) Overdue(now time.Time) bool {
	return p.DueAt != nil && p.Status == StatusPending && now.After(*p.DueAt)
}

// SendInvoice emails the customer an invoice through the gateway. It is a
// payment like any other, pending until the customer pays: a declined card or
// a closed page leaves it open. Cancel voids it.
func (m *Manager) SendInvoice(ctx context.Context, gatewayID string, req InvoiceRequest) (*Payment, error) {
	if req.Customer.Email == "" {
		return nil, errors.New("payment: an invoice needs the customer's email")
	}
	return m.checkout(ctx, gatewayID, req.CheckoutRequest, &req)
}

func (m *Manager) voidInvoice(ctx context.Context, p *Payment) (*Payment, error) {
	gw, _, _, err := m.gateway(ctx, p.GatewayID, false)
	if err != nil {
		return nil, err
	}
	iv, ok := gw.(Invoicer)
	if !ok {
		return nil, fmt.Errorf("%w: voiding invoices", ErrNotSupported)
	}
	upd, err := iv.VoidInvoice(ctx, p)
	if err != nil {
		return nil, err
	}
	if upd == nil {
		upd = &Update{Status: StatusCanceled}
	}
	return m.applyLocked(ctx, p.ID, upd, "cancel", "Invoice voided")
}

// staysOpen reports whether an update is about one try to pay an invoice,
// and not about the invoice.
func staysOpen(p *Payment, upd *Update, source string) bool {
	return p.IsInvoice() && p.Status == StatusPending &&
		(upd.Status == StatusFailed || upd.Status == StatusExpired || upd.Status == StatusCanceled && source == "return")
}

// Lines returns the order lines, with shipping and tax, when they add up to
// the amount; otherwise nil, for one line with the total.
func (r *CheckoutRequest) Lines() []Item {
	if len(r.Items) == 0 || r.DiscountAmount != 0 {
		return nil
	}
	items := append([]Item{}, r.Items...)
	if r.ShippingAmount > 0 {
		items = append(items, Item{Name: "Shipping", Quantity: 1, UnitAmount: r.ShippingAmount})
	}
	if r.TaxAmount > 0 {
		items = append(items, Item{Name: "Tax", Quantity: 1, UnitAmount: r.TaxAmount})
	}
	var sum int64
	for _, it := range items {
		if it.Quantity <= 0 || it.UnitAmount < 0 {
			return nil
		}
		sum += it.UnitAmount * int64(it.Quantity)
	}
	if sum != r.Amount {
		return nil
	}
	return items
}
