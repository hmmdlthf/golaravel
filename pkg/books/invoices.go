package books

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/invoice"
	"github.com/hmmdlthf/golaravel/pkg/ledger"
	"github.com/hmmdlthf/golaravel/pkg/payment"
)

// InvoiceRules say which accounts an invoice goes to. The zero value fits an
// invoice the owner of the books issued.
type InvoiceRules struct {
	// Bought is set for an invoice the owner received instead of issued.
	Bought bool
	// Party is what customers owe (default Receivable), or what the owner
	// owes on bought ones (default Payable).
	Party string
	// Line is the account of a line: income, or for a bought invoice what
	// it was for. of is the invoice itself, also for a credit note's lines.
	// Default Sales, and "6800" for bought ones.
	Line func(of *invoice.Invoice, ln invoice.Line) string
	// Tax is where tax goes: default TaxDue. For a bought invoice the
	// default is part of the line's cost; set TaxPaid when the owner
	// claims it back.
	Tax string
	// Money is the account a payment went through (default Bank).
	Money func(inv *invoice.Invoice, p invoice.PaymentRecord) string
	// CreditNote loads a credit note by id. Without it credit notes are
	// not recorded.
	CreditNote func(ctx context.Context, id string) (*invoice.Invoice, error)
	// Refunded, when set, tells how much of a payment was given back so
	// far, and when last.
	Refunded func(ctx context.Context, p invoice.PaymentRecord) (amount int64, at time.Time, err error)
}

func (r *InvoiceRules) defaults() {
	if r.Party == "" {
		r.Party = Receivable
		if r.Bought {
			r.Party = Payable
		}
	}
	if r.Tax == "" && !r.Bought {
		r.Tax = TaxDue
	}
	if r.Line == nil {
		code := Sales
		if r.Bought {
			code = "6800"
		}
		r.Line = func(*invoice.Invoice, invoice.Line) string { return code }
	}
	if r.Money == nil {
		r.Money = func(*invoice.Invoice, invoice.PaymentRecord) string { return Bank }
	}
}

const (
	metaRefund = "refund_of"
	metaAmount = "amount"
)

// InvoiceRef is the Ref of every entry about an invoice.
func InvoiceRef(id string) string { return "invoice:" + id }

// SyncInvoice records what the books don't have yet about an invoice: the
// invoice itself, credit notes, payments, refunds, and that it was voided or
// given up on. It works from the invoice as it is now, so call it on every
// invoice event and again from time to time: whatever was missed is caught
// up, and nothing is recorded twice. It returns how many entries it made.
func (b *Books) SyncInvoice(ctx context.Context, inv *invoice.Invoice, r InvoiceRules) (int, error) {
	if inv.Kind == invoice.KindCreditNote || inv.Status == invoice.Draft || inv.IssuedAt.IsZero() {
		return 0, nil
	}
	r.defaults()
	s := &invoiceSync{b: b, inv: inv, r: r, sign: 1, net: map[string]int64{}, refunded: map[string]int64{}}
	if r.Bought {
		s.sign = -1
	}
	if err := s.load(ctx); err != nil {
		return 0, err
	}
	err := s.run(ctx)
	return s.made, err
}

type invoiceSync struct {
	b    *Books
	inv  *invoice.Invoice
	r    InvoiceRules
	sign int64 // 1 for the seller's books, -1 for the buyer's
	made int

	keys     map[string]bool
	net      map[string]int64 // by account: what is recorded on this invoice
	refunded map[string]int64 // by payment: refunds recorded
	writeOff int              // write-off entries recorded
}

func (s *invoiceSync) load(ctx context.Context) error {
	s.keys = map[string]bool{}
	txs, _, err := s.b.l.Transactions(ctx, ledger.TxQuery{Ref: InvoiceRef(s.inv.ID)})
	if err != nil || len(txs) == 0 {
		return err
	}
	byID, _, err := s.b.names(ctx)
	if err != nil {
		return err
	}
	for _, tx := range txs {
		s.count(tx, byID)
	}
	return nil
}

func (s *invoiceSync) count(tx *ledger.Transaction, byID map[string]Account) {
	s.keys[tx.Key] = true
	for _, e := range tx.Entries {
		s.net[byID[e.AccountID].Code] += e.Amount
	}
	if ref := tx.Meta[metaRefund]; ref != "" {
		n, _ := strconv.ParseInt(tx.Meta[metaAmount], 10, 64)
		s.refunded[ref] += n
	}
	if tx.Meta["write_off"] != "" {
		s.writeOff++
	}
}

func (s *invoiceSync) who() string {
	if s.r.Bought {
		if s.inv.Issuer != nil {
			return s.inv.Issuer.Name
		}
		return ""
	}
	return s.inv.Customer.Name
}

func (s *invoiceSync) key(part string) string {
	key := InvoiceRef(s.inv.ID) + ":" + part
	if len(key) > 191 {
		h := sha256.Sum256([]byte(part))
		key = InvoiceRef(s.inv.ID) + ":" + hex.EncodeToString(h[:])
	}
	return key
}

func (s *invoiceSync) has(part string) bool { return s.keys[s.key(part)] }

// post records an entry whose amounts are from the seller's side.
func (s *invoiceSync) post(ctx context.Context, part string, at time.Time, desc string, amounts []amount, meta map[string]string) error {
	key := s.key(part)
	if s.keys[key] {
		return nil
	}
	e := Entry{Key: key, Date: at, Ref: InvoiceRef(s.inv.ID), Party: s.who(), Reference: s.inv.Number, Meta: meta, Auto: true,
		Description: desc}
	sums := map[string]int64{}
	for _, a := range amounts {
		sums[a.account] += a.n
		e.Lines = append(e.Lines, signed(a.account, s.sign*a.n, s.inv.Currency, ""))
	}
	empty := true
	for _, n := range sums {
		empty = empty && n == 0
	}
	if empty {
		return nil
	}
	tx, err := s.b.Post(ctx, e)
	if err != nil {
		return fmt.Errorf("books: %s of invoice %s: %w", part, s.inv.ID, err)
	}
	if !tx.Duplicate {
		s.made++
	}
	s.keys[key] = true
	for code, n := range sums {
		s.net[code] += s.sign * n
	}
	return nil
}

type amount struct {
	account string
	n       int64 // above zero: a debit in the seller's books
}

// lines are the income (or cost) side of an invoice or credit note, below
// zero as income is.
func (s *invoiceSync) lines(doc *invoice.Invoice) []amount {
	var out []amount
	left := doc.Total
	add := func(code string, n int64) {
		out, left = append(out, amount{code, -n}), left-n
	}
	if doc != s.inv && doc.TaxTotal == 0 && s.inv.TaxTotal > 0 && len(doc.Lines) == 1 && s.inv.Total > 0 &&
		doc.Lines[0].Description == "Credit for "+s.inv.Number {
		// golaravel credits what is left of an invoice as one line with
		// the tax inside: take it from where the invoice put it
		for _, ln := range s.inv.Lines {
			add(s.r.Line(s.inv, ln), share(doc.Total, ln.Net, s.inv.Total))
			add(s.taxOf(ln), share(doc.Total, ln.TaxAmount, s.inv.Total))
		}
	} else {
		for _, ln := range doc.Lines {
			add(s.r.Line(s.inv, ln), ln.Net)
			add(s.taxOf(ln), ln.TaxAmount)
		}
	}
	if left != 0 && len(out) > 0 {
		add(out[0].account, left) // rounding
	}
	return out
}

func (s *invoiceSync) taxOf(ln invoice.Line) string {
	if s.r.Tax != "" {
		return s.r.Tax
	}
	return s.r.Line(s.inv, ln)
}

func share(total, part, of int64) int64 {
	return int64(float64(total)*float64(part)/float64(of) + 0.5)
}

func (s *invoiceSync) run(ctx context.Context) error {
	inv, party := s.inv, s.r.Party
	if inv.Status == invoice.Void {
		return s.void(ctx)
	}
	from := " to "
	if s.r.Bought {
		from = " from "
	}
	name := s.who()
	if name != "" {
		from += name
	} else {
		from = ""
	}
	if err := s.post(ctx, "issued", inv.IssuedAt, "Invoice "+inv.Number+from,
		append([]amount{{party, inv.Total}}, s.lines(inv)...), nil); err != nil {
		return err
	}
	for _, p := range inv.Payments {
		if err := s.post(ctx, "pay:"+p.Ref, p.At, "Payment of invoice "+inv.Number,
			[]amount{{s.r.Money(inv, p), p.Amount}, {party, -p.Amount}}, nil); err != nil {
			return err
		}
	}
	for _, p := range inv.Undone {
		// it counts again as never paid, on the day it was said to be
		if !s.has("pay:" + p.Ref) {
			continue
		}
		if err := s.post(ctx, "unpay:"+p.Ref, p.At, "Payment of invoice "+inv.Number+" taken back",
			[]amount{{party, p.Amount}, {s.r.Money(inv, p), -p.Amount}}, nil); err != nil {
			return err
		}
	}
	var errs []error
	if s.r.CreditNote != nil {
		for _, id := range inv.CreditNotes {
			if err := s.credit(ctx, id); err != nil {
				errs = append(errs, err)
			}
		}
	}
	if s.r.Refunded != nil {
		for _, p := range inv.Payments {
			if err := s.refund(ctx, p); err != nil {
				errs = append(errs, err)
			}
		}
	}
	if !s.r.Bought {
		if err := s.badDebt(ctx); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// void undoes whatever is recorded.
func (s *invoiceSync) void(ctx context.Context) error {
	var undo []amount
	for code, n := range s.net {
		if n != 0 {
			undo = append(undo, amount{code, -n * s.sign})
		}
	}
	at := s.inv.VoidedAt
	if at.IsZero() {
		at = s.inv.UpdatedAt
	}
	return s.post(ctx, "void", at, "Invoice "+s.inv.Number+" canceled", undo, nil)
}

func (s *invoiceSync) credit(ctx context.Context, id string) error {
	if s.keys[InvoiceRef(s.inv.ID)+":credit:"+id] {
		return nil
	}
	cn, err := s.r.CreditNote(ctx, id)
	if err != nil {
		return fmt.Errorf("books: credit note %s: %w", id, err)
	}
	out := s.lines(cn)
	for i := range out {
		out[i].n = -out[i].n
	}
	// what was already refunded without this credit note is settled by it
	settled := min(s.sign*s.net[Refunds], cn.Total)
	if settled > 0 {
		out = append(out, amount{Refunds, -settled})
	} else {
		settled = 0
	}
	out = append(out, amount{s.r.Party, settled - cn.Total})
	return s.post(ctx, "credit:"+id, cn.IssuedAt, "Credit note "+cn.Number+" for invoice "+s.inv.Number, out, nil)
}

func (s *invoiceSync) refund(ctx context.Context, p invoice.PaymentRecord) error {
	total, at, err := s.r.Refunded(ctx, p)
	if err != nil {
		return fmt.Errorf("books: refunds of payment %s: %w", p.Ref, err)
	}
	n := min(total, p.Amount) - s.refunded[p.Ref]
	if n <= 0 {
		return nil
	}
	// the customer was owed it (a credit note), or it is given back as is
	owed := min(max(-s.sign*s.net[s.r.Party], 0), n)
	return s.post(ctx, "refund:"+p.Ref+":"+itoa(total), at, "Refund of invoice "+s.inv.Number,
		[]amount{{s.r.Party, owed}, {Refunds, n - owed}, {s.r.Money(s.inv, p), -n}},
		map[string]string{metaRefund: p.Ref, metaAmount: itoa(n)})
}

// badDebt moves what will never be paid from "owed" to a cost, and back
// when it is paid after all.
func (s *invoiceSync) badDebt(ctx context.Context) error {
	var want int64
	if s.inv.Status == invoice.Uncollectible {
		want = s.inv.AmountDue
	}
	n := want - s.net[BadDebts]
	if n == 0 {
		return nil
	}
	desc := "Invoice " + s.inv.Number + " will not be paid"
	if n < 0 {
		desc = "Invoice " + s.inv.Number + " was paid after all"
	}
	return s.post(ctx, "writeoff:"+strconv.Itoa(s.writeOff+1), s.inv.UpdatedAt, desc,
		[]amount{{BadDebts, n}, {s.r.Party, -n}}, map[string]string{"write_off": "1"})
}

// PaymentRefunds is an InvoiceRules.Refunded that looks payments up by the
// Ref they were recorded with. Payments made another way have no refunds.
func PaymentRefunds(m *payment.Manager) func(context.Context, invoice.PaymentRecord) (int64, time.Time, error) {
	return func(ctx context.Context, r invoice.PaymentRecord) (int64, time.Time, error) {
		p, err := m.Payment(ctx, r.Ref)
		if errors.Is(err, payment.ErrNotFound) {
			return 0, time.Time{}, nil
		}
		if err != nil {
			return 0, time.Time{}, err
		}
		return p.Refunded, p.UpdatedAt, nil
	}
}
