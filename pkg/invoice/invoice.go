// Package invoice issues invoices and credit notes: issuers with their own
// gapless number sequences, lines with tax (inclusive or exclusive, reverse
// charge), totals, payments against an invoice, a status machine, and HTML
// or PDF rendering.
//
//	m := invoice.New(invoice.Options{Store: store})
//	iss, _ := m.SaveIssuer(ctx, &invoice.Issuer{Name: "Acme Cloud Ltd", InvoicePrefix: "INV-", PaymentTermsDays: 14})
//	inv, _ := m.CreateDraft(ctx, invoice.Invoice{IssuerID: iss.ID, Currency: "USD",
//		Customer: invoice.Party{Name: "Globex", Email: "ap@globex.test"},
//		Lines: []invoice.Line{{Description: "Pro plan, March", Quantity: 3, UnitAmount: 2900, Tax: &invoice.Tax{Name: "VAT", Rate: 1500}}}})
//	inv, _ = m.Finalize(ctx, inv.ID)                       // INV-00001, status open
//	inv, _ = m.RecordPayment(ctx, inv.ID, invoice.PaymentRecord{Ref: "pay_123", Amount: inv.AmountDue})
//
// Amounts are integers in the currency's minor unit, as in pkg/payment.
// A finalized invoice is never edited or deleted: it is paid, voided,
// marked uncollectible, or corrected with a credit note.
package invoice

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

var (
	// ErrNotFound is returned for an issuer or invoice outside the caller's
	// scope or that does not exist.
	ErrNotFound = errors.New("invoice: not found")
	// ErrInvalid is returned for a malformed issuer, invoice or line.
	ErrInvalid = errors.New("invoice: invalid")
	// ErrStatus is returned when the invoice's status does not allow the
	// operation (editing a finalized invoice, paying a void one, ...).
	ErrStatus = errors.New("invoice: not allowed in this status")
	// ErrConflict is returned by stores when the invoice changed since it
	// was read. Manager methods retry; callers normally don't see it.
	ErrConflict = errors.New("invoice: changed concurrently")
	// ErrOverpaid is returned when a payment or credit is more than is due.
	ErrOverpaid = errors.New("invoice: more than the amount due")
)

// Status is an invoice's place in its life.
type Status string

const (
	// Draft invoices can be edited and deleted. They have no number.
	Draft Status = "draft"
	// Open invoices are issued and awaiting payment.
	Open Status = "open"
	// Paid invoices are settled (by payments and credit notes).
	Paid Status = "paid"
	// Void invoices were cancelled after issuing. They keep their number.
	Void Status = "void"
	// Uncollectible invoices are written off; a late payment still settles
	// them.
	Uncollectible Status = "uncollectible"
)

// Kind tells invoices and credit notes apart.
type Kind string

const (
	KindInvoice    Kind = "invoice"
	KindCreditNote Kind = "credit_note"
)

// Party is the customer an invoice is addressed to (or the issuer's own
// details, frozen on the invoice when it is finalized).
type Party struct {
	// ID is the app's own id for the customer (a tenant, a user).
	ID      string `json:"id,omitempty"`
	Name    string `json:"name"`
	Email   string `json:"email,omitempty"`
	Address string `json:"address,omitempty"`
	// TaxID is a VAT or GST number.
	TaxID   string `json:"tax_id,omitempty"`
	Country string `json:"country,omitempty"`
}

// Issuer is who issues invoices: the platform, a reseller, a distributor.
// Each issuer numbers its invoices and credit notes in its own sequences.
type Issuer struct {
	ID       string `json:"id"`
	TenantID string `json:"tenant_id,omitempty"`
	Party
	// InvoicePrefix and CreditNotePrefix start the numbers ("INV-",
	// "CN-"). They default to "INV-" and "CN-".
	InvoicePrefix    string `json:"invoice_prefix,omitempty"`
	CreditNotePrefix string `json:"credit_note_prefix,omitempty"`
	// Padding is the number of digits of the sequence (default 5:
	// INV-00042).
	Padding int `json:"padding,omitempty"`
	// YearlyReset restarts the sequences each year and puts the year in
	// the number: INV-2026-00001.
	YearlyReset bool `json:"yearly_reset,omitempty"`
	// PaymentTermsDays sets DueAt on finalized invoices (0: due on issue).
	PaymentTermsDays int `json:"payment_terms_days,omitempty"`
	// Footer is printed at the bottom (bank details, legal text).
	Footer    string            `json:"footer,omitempty"`
	LogoURL   string            `json:"logo_url,omitempty"`
	Meta      map[string]string `json:"meta,omitempty"`
	CreatedAt time.Time         `json:"created_at"`
	UpdatedAt time.Time         `json:"updated_at"`
}

// Tax is a tax applied to a line.
type Tax struct {
	Name string `json:"name"`
	// Rate in basis points: 1500 is 15%, 825 is 8.25%.
	Rate int `json:"rate"`
	// Inclusive means the line amount already includes the tax.
	Inclusive bool `json:"inclusive,omitempty"`
}

// Percent is the rate for people: "15%", "8.25%".
func (t Tax) Percent() string {
	s := fmt.Sprintf("%d.%02d", t.Rate/100, t.Rate%100)
	s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	return s + "%"
}

// Line is one line of an invoice.
type Line struct {
	Description string `json:"description"`
	// Quantity defaults to 1.
	Quantity int64 `json:"quantity"`
	// UnitAmount is the price of one; the line amount is Quantity ×
	// UnitAmount. Set Amount instead (with UnitAmount zero) for a line
	// computed elsewhere, such as a prorated charge.
	UnitAmount int64 `json:"unit_amount"`
	Amount     int64 `json:"amount"`
	// Discount is taken off the amount before tax.
	Discount int64 `json:"discount,omitempty"`
	Tax      *Tax  `json:"tax,omitempty"`
	// PeriodStart and PeriodEnd are the service period, for subscriptions.
	PeriodStart time.Time `json:"period_start,omitzero"`
	PeriodEnd   time.Time `json:"period_end,omitzero"`
	// Ref points at what is billed ("subscription:sub_1").
	Ref  string            `json:"ref,omitempty"`
	Meta map[string]string `json:"meta,omitempty"`

	// Computed when the invoice is saved.
	Net       int64 `json:"net"`        // excluding tax
	TaxAmount int64 `json:"tax_amount"` // tax on the line
	Total     int64 `json:"total"`      // Net + TaxAmount
}

// TaxTotal is the tax of all lines with the same tax.
type TaxTotal struct {
	Tax
	// Taxable is the net amount the tax applies to.
	Taxable int64 `json:"taxable"`
	Amount  int64 `json:"amount"`
}

// PaymentRecord is money received against an invoice.
type PaymentRecord struct {
	// Ref identifies the payment (a pkg/payment id, a bank reference). A
	// payment with a Ref already recorded is not counted twice.
	Ref    string    `json:"ref"`
	Amount int64     `json:"amount"`
	Method string    `json:"method,omitempty"`
	At     time.Time `json:"at"`
	Note   string    `json:"note,omitempty"`
}

// Invoice is an invoice or a credit note.
type Invoice struct {
	ID       string `json:"id"`
	TenantID string `json:"tenant_id,omitempty"`
	IssuerID string `json:"issuer_id"`
	Kind     Kind   `json:"kind"`
	// Number is set when the invoice is finalized.
	Number   string `json:"number,omitempty"`
	Status   Status `json:"status"`
	Currency string `json:"currency"`
	Customer Party  `json:"customer"`
	// Issuer is the issuer's details as of finalizing, so later changes
	// to the issuer don't alter issued invoices.
	Issuer *Issuer `json:"issuer,omitempty"`
	Lines  []Line  `json:"lines"`
	// ReverseCharge charges no tax and prints a note that the customer
	// accounts for it (B2B sales across EU borders, for example).
	ReverseCharge bool   `json:"reverse_charge,omitempty"`
	Notes         string `json:"notes,omitempty"`
	// Ref points at what the invoice is for ("subscription:sub_1").
	Ref string `json:"ref,omitempty"`
	// CreditFor is, on a credit note, the invoice it credits.
	CreditFor string `json:"credit_for,omitempty"`

	Subtotal int64      `json:"subtotal"` // sum of line Net
	TaxTotal int64      `json:"tax_total"`
	Total    int64      `json:"total"`
	Taxes    []TaxTotal `json:"taxes,omitempty"`
	// AmountPaid and AmountCredited (by credit notes) settle the invoice;
	// AmountDue is what is left.
	AmountPaid     int64           `json:"amount_paid"`
	AmountCredited int64           `json:"amount_credited"`
	AmountDue      int64           `json:"amount_due"`
	Payments       []PaymentRecord `json:"payments,omitempty"`
	// Undone are payments that were recorded by mistake and taken back
	// (Manager.UndoPayment).
	Undone []PaymentRecord `json:"undone,omitempty"`
	// CreditNotes lists the ids of credit notes issued against it.
	CreditNotes []string `json:"credit_notes,omitempty"`

	// TermsDays is how many days this invoice gives to pay, instead of its
	// issuer's PaymentTermsDays.
	TermsDays *int `json:"terms_days,omitempty"`

	IssuedAt     time.Time         `json:"issued_at,omitzero"`
	DueAt        time.Time         `json:"due_at,omitzero"`
	PaidAt       time.Time         `json:"paid_at,omitzero"`
	VoidedAt     time.Time         `json:"voided_at,omitzero"`
	StatusReason string            `json:"status_reason,omitempty"`
	Meta         map[string]string `json:"meta,omitempty"`
	CreatedAt    time.Time         `json:"created_at"`
	UpdatedAt    time.Time         `json:"updated_at"`
	Version      int               `json:"version"`
}

// Overdue reports whether an open invoice is past its due date.
func (inv *Invoice) Overdue(now time.Time) bool {
	return inv.Status == Open && !inv.DueAt.IsZero() && now.After(inv.DueAt)
}

// Title is "Invoice" or "Credit note".
func (inv *Invoice) Title() string {
	if inv.Kind == KindCreditNote {
		return "Credit note"
	}
	return "Invoice"
}

// Compute fills in the line amounts and totals of an invoice that is not
// stored, such as what a quote comes to. The Manager does it for its own.
func (inv *Invoice) Compute() error { return inv.compute() }

// compute fills line amounts and the invoice totals.
func (inv *Invoice) compute() error {
	inv.Currency = strings.ToUpper(strings.TrimSpace(inv.Currency))
	if len(inv.Currency) != 3 {
		return fmt.Errorf("%w: currency %q", ErrInvalid, inv.Currency)
	}
	inv.Subtotal, inv.TaxTotal, inv.Total, inv.Taxes = 0, 0, 0, nil
	type taxKey struct {
		name      string
		rate      int
		inclusive bool
	}
	byTax := map[taxKey]int{}
	for i := range inv.Lines {
		ln := &inv.Lines[i]
		if strings.TrimSpace(ln.Description) == "" {
			return fmt.Errorf("%w: line %d has no description", ErrInvalid, i+1)
		}
		if ln.Quantity == 0 {
			ln.Quantity = 1
		}
		if ln.Quantity < 0 {
			return fmt.Errorf("%w: line %d quantity is negative", ErrInvalid, i+1)
		}
		base := ln.Amount
		if ln.UnitAmount != 0 {
			base = ln.Quantity * ln.UnitAmount
			ln.Amount = base
		}
		if ln.Discount < 0 || (base >= 0 && ln.Discount > base) {
			return fmt.Errorf("%w: line %d discount", ErrInvalid, i+1)
		}
		base -= ln.Discount
		ln.Net, ln.TaxAmount = base, 0
		if t := ln.Tax; t != nil {
			if t.Rate < 0 || t.Rate > 100_00 {
				return fmt.Errorf("%w: line %d tax rate %d", ErrInvalid, i+1, t.Rate)
			}
			switch {
			case inv.ReverseCharge:
				if t.Inclusive {
					ln.Net = roundDiv(base*10000, int64(10000+t.Rate))
				}
			case t.Inclusive:
				ln.Net = roundDiv(base*10000, int64(10000+t.Rate))
				ln.TaxAmount = base - ln.Net
			default:
				ln.TaxAmount = roundDiv(base*int64(t.Rate), 10000)
			}
			k := taxKey{t.Name, t.Rate, t.Inclusive}
			j, ok := byTax[k]
			if !ok {
				j = len(inv.Taxes)
				byTax[k] = j
				inv.Taxes = append(inv.Taxes, TaxTotal{Tax: *t})
			}
			inv.Taxes[j].Taxable += ln.Net
			inv.Taxes[j].Amount += ln.TaxAmount
		}
		ln.Total = ln.Net + ln.TaxAmount
		inv.Subtotal += ln.Net
		inv.TaxTotal += ln.TaxAmount
	}
	inv.Total = inv.Subtotal + inv.TaxTotal
	if inv.Kind == KindCreditNote && inv.Total <= 0 {
		return fmt.Errorf("%w: a credit note must credit a positive amount", ErrInvalid)
	}
	if inv.Total < 0 {
		return fmt.Errorf("%w: the total is negative; issue a credit note instead", ErrInvalid)
	}
	inv.AmountDue = inv.Total - inv.AmountPaid - inv.AmountCredited
	return nil
}

// roundDiv divides rounding half away from zero.
func roundDiv(a, b int64) int64 {
	if b < 0 {
		a, b = -a, -b
	}
	if a >= 0 {
		return (a + b/2) / b
	}
	return -((-a + b/2) / b)
}

// number formats a sequence number for the issuer.
func (iss *Issuer) number(kind Kind, year int, seq int64) string {
	prefix := iss.InvoicePrefix
	if kind == KindCreditNote {
		prefix = iss.CreditNotePrefix
	}
	pad := iss.Padding
	if pad <= 0 {
		pad = 5
	}
	n := fmt.Sprintf("%0*d", pad, seq)
	if iss.YearlyReset {
		return fmt.Sprintf("%s%d-%s", prefix, year, n)
	}
	return prefix + n
}

// series names a number sequence: kind, and the year when it resets.
func (iss *Issuer) series(kind Kind, year int) string {
	if iss.YearlyReset {
		return fmt.Sprintf("%s:%d", kind, year)
	}
	return string(kind)
}
