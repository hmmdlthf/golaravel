package sales

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/books"
	"github.com/hmmdlthf/golaravel/pkg/invoice"
	"github.com/hmmdlthf/golaravel/pkg/records"
	"github.com/hmmdlthf/golaravel/pkg/taxes"
)

const creditPrefix = "CN-"

// Keys of an invoice's Meta.
const (
	metaPhone = "phone"
	metaBy    = "by"
	metaQuote = "quote"
	metaSent  = "sent"
)

// Who is the customer of an invoice.
func Who(inv *invoice.Invoice) Customer {
	c := inv.Customer
	return Customer{ID: c.ID, Name: c.Name, Phone: inv.Meta[metaPhone], Email: c.Email, Address: c.Address, TaxID: c.TaxID}
}

// PaperOf is an invoice as it was typed.
func PaperOf(inv *invoice.Invoice) Paper {
	p := Paper{Customer: Who(inv), Note: inv.Notes, Days: inv.TermsDays, By: inv.Meta[metaBy]}
	for _, l := range inv.Lines {
		p.Lines = append(p.Lines, Line{Name: l.Description, Quantity: l.Quantity, Price: l.UnitAmount})
		p.Discount += l.Discount
		p.Taxed = p.Taxed || l.Tax != nil
	}
	return p
}

// By, QuoteNumber and SentOn are who wrote an invoice, the number of the
// quote it came from, and the day it was sent last.
func By(inv *invoice.Invoice) string          { return inv.Meta[metaBy] }
func QuoteNumber(inv *invoice.Invoice) string { return inv.Meta[metaQuote] }
func SentOn(inv *invoice.Invoice) string      { return inv.Meta[metaSent] }

func explain(err error) error {
	switch {
	case errors.Is(err, invoice.ErrNotFound):
		return ErrNotFound
	case errors.Is(err, invoice.ErrConflict):
		return ErrConflict
	}
	return err
}

func scope(ctx context.Context, owner string) context.Context { return invoice.ForTenant(ctx, owner) }

// Invoices are the owner's, newest first, without credit notes.
func (s *Sales) Invoices(ctx context.Context, owner string) ([]*invoice.Invoice, error) {
	if owner == "" {
		return nil, ErrNotFound
	}
	list, _, err := s.o.Invoices.Invoices(scope(ctx, owner), invoice.Query{Kind: invoice.KindInvoice})
	return list, explain(err)
}

// Invoice is one of them.
func (s *Sales) Invoice(ctx context.Context, owner, id string) (*invoice.Invoice, error) {
	if owner == "" || id == "" {
		return nil, ErrNotFound
	}
	inv, err := s.o.Invoices.Invoice(scope(ctx, owner), id)
	if err != nil {
		return nil, explain(err)
	}
	if inv.Kind != invoice.KindInvoice {
		return nil, ErrNotFound
	}
	return inv, nil
}

// Overdue reports whether the day to pay is over.
func (s *Sales) Overdue(inv *invoice.Invoice) bool {
	return inv.Status == invoice.Open && !inv.DueAt.IsZero() && s.Day(inv.DueAt) < s.Today()
}

// issuer is the owner as it writes invoices now.
func (s *Sales) issuer(ctx context.Context, owner string, set Settings) (*invoice.Issuer, error) {
	b, err := s.o.Business(ctx, owner)
	if err != nil {
		return nil, err
	}
	return s.o.Invoices.SaveIssuer(scope(ctx, owner), &invoice.Issuer{ID: "sales:" + owner,
		Party:         invoice.Party{Name: cmp.Or(b.Legal(), "?"), Email: b.Email, Address: b.Address, TaxID: b.TaxNo},
		InvoicePrefix: set.InvoicePrefix, CreditNotePrefix: creditPrefix, PaymentTermsDays: set.PayDays, Footer: set.PayTo,
		Meta: map[string]string{"company_no": b.CompanyNo, metaPhone: b.Phone}})
}

func fill(inv *invoice.Invoice, p Paper, tax *invoice.Tax) {
	inv.Customer = invoice.Party{ID: p.Customer.ID, Name: p.Customer.Name, Email: p.Customer.Email, Address: p.Customer.Address, TaxID: p.Customer.TaxID}
	inv.Lines, inv.Notes, inv.TermsDays = p.lines(tax), p.Note, p.Days
	if inv.Meta == nil {
		inv.Meta = map[string]string{}
	}
	inv.Meta[metaPhone] = p.Customer.Phone
	inv.Meta[metaBy] = cmp.Or(inv.Meta[metaBy], p.By)
}

// draft stores a draft, or returns the one with that id.
func (s *Sales) draft(ctx context.Context, owner, id string, p Paper, tax *invoice.Tax, ref, quote string) (*invoice.Invoice, error) {
	if inv, err := s.Invoice(ctx, owner, id); err == nil || !errors.Is(err, ErrNotFound) {
		return inv, err
	}
	set, err := s.Settings(ctx, owner)
	if err != nil {
		return nil, err
	}
	iss, err := s.issuer(ctx, owner, set)
	if err != nil {
		return nil, err
	}
	cur, err := s.o.Currency(ctx, owner)
	if err != nil {
		return nil, err
	}
	inv := invoice.Invoice{ID: id, IssuerID: iss.ID, Currency: cur, Ref: ref, Meta: map[string]string{}}
	if quote != "" {
		inv.Meta[metaQuote] = quote
	}
	fill(&inv, p, tax)
	out, err := s.o.Invoices.CreateDraft(scope(ctx, owner), inv)
	return out, explain(err)
}

// SaveInvoice writes a draft invoice (id "") or changes one that has no
// number yet.
func (s *Sales) SaveInvoice(ctx context.Context, owner, id string, p Paper) (*invoice.Invoice, error) {
	if owner == "" {
		return nil, ErrNotFound
	}
	if err := p.check(); err != nil {
		return nil, err
	}
	set, err := s.Settings(ctx, owner)
	if err != nil {
		return nil, err
	}
	tax := set.tax()
	if id == "" {
		return s.draft(ctx, owner, "inv_"+newID(), p, tax, "", "")
	}
	if _, err := s.Invoice(ctx, owner, id); err != nil {
		return nil, err
	}
	inv, err := s.o.Invoices.UpdateDraft(scope(ctx, owner), id, func(inv *invoice.Invoice) error {
		if tax == nil || !p.Taxed {
			tax = nil
		} else if i := slices.IndexFunc(inv.Lines, func(l invoice.Line) bool { return l.Tax != nil }); i >= 0 {
			tax = inv.Lines[i].Tax // as the quote promised
		}
		fill(inv, p, tax)
		return nil
	})
	if errors.Is(err, invoice.ErrStatus) {
		return nil, invalid("name", "this invoice has its number, so it can't change. Cancel it and write a new one")
	}
	return inv, explain(err)
}

// DeleteInvoice removes a draft.
func (s *Sales) DeleteInvoice(ctx context.Context, owner, id string) error {
	inv, err := s.Invoice(ctx, owner, id)
	if err != nil {
		return err
	}
	err = s.o.Invoices.DeleteDraft(scope(ctx, owner), id)
	if errors.Is(err, invoice.ErrStatus) {
		return invalid("name", "this invoice has its number, so it stays. You can cancel it")
	}
	if err != nil {
		return explain(err)
	}
	if quote, ok := strings.CutPrefix(inv.Ref, "quote:"); ok {
		_, err = s.change(ctx, owner, quote, func(q *Quote) error {
			if q.InvoiceID == id {
				q.Status, q.InvoiceID = Accepted, ""
			}
			return nil
		})
		if errors.Is(err, ErrNotFound) {
			err = nil
		}
	}
	return err
}

// Issue gives a draft its number. From now on the customer owes it, and it
// can't be changed.
func (s *Sales) Issue(ctx context.Context, owner, id string) (*invoice.Invoice, error) {
	if _, err := s.Invoice(ctx, owner, id); err != nil {
		return nil, err
	}
	set, err := s.Settings(ctx, owner)
	if err != nil {
		return nil, err
	}
	// the address or number may have changed since the draft
	if _, err := s.issuer(ctx, owner, set); err != nil {
		return nil, err
	}
	return s.booked(ctx, owner, id, func(ctx context.Context) (*invoice.Invoice, error) {
		inv, err := s.o.Invoices.Finalize(ctx, id)
		if errors.Is(err, invoice.ErrStatus) || errors.Is(err, invoice.ErrConflict) {
			// a second click: it has its number
			if now, e := s.o.Invoices.Invoice(ctx, id); e == nil && now.Status != invoice.Draft {
				return now, nil
			}
		}
		return inv, err
	})
}

func holdsTax(list []books.Account) bool {
	return slices.ContainsFunc(list, func(a books.Account) bool { return a.Code == taxes.HeldAccount })
}

// HoldsTax says whether a Payment to this owner may have Held: their books
// have the account for it.
func (s *Sales) HoldsTax(ctx context.Context, owner string) bool {
	if s.o.Books == nil {
		return false
	}
	list, err := s.o.Books.Accounts(s.o.Scope(ctx, owner))
	return err == nil && holdsTax(list)
}

// heldRef ends the Ref of a payment that is tax the customer kept back, after
// the Ref of the money it came with.
const heldRef = "-held"

// Pay records money the customer paid.
func (s *Sales) Pay(ctx context.Context, owner, id string, p Payment) (*invoice.Invoice, error) {
	inv, err := s.Invoice(ctx, owner, id)
	if err != nil {
		return nil, err
	}
	if inv.Status != invoice.Open && inv.Status != invoice.Uncollectible {
		return nil, invalid("amount", "nothing is owed on this invoice")
	}
	if p.Amount <= 0 {
		return nil, invalid("amount", "type how much was paid")
	}
	if p.Amount > inv.AmountDue {
		return nil, invalid("amount", "that is more than is owed")
	}
	if p.Held < 0 || p.Held >= p.Amount {
		return nil, invalid("held", "the tax is a part of the payment")
	}
	p.Date = cmp.Or(p.Date, s.Today())
	at, err := time.ParseInLocation(dayLayout, p.Date, s.o.Location)
	if err != nil {
		return nil, invalid("date", "choose a date")
	}
	if p.Date > s.Today() {
		return nil, invalid("date", "that day hasn't come yet")
	}
	if s.o.Books != nil {
		list, err := s.o.Books.Accounts(s.o.Scope(ctx, owner))
		if err != nil {
			return nil, err
		}
		if !slices.ContainsFunc(list, func(a books.Account) bool { return a.Code == p.Money && a.Money }) {
			return nil, invalid("money", "choose where the money went")
		}
		if p.Held > 0 && !holdsTax(list) {
			return nil, invalid("held", "your accounting has no account for tax customers keep back")
		}
	}
	return s.booked(ctx, owner, id, func(ctx context.Context) (*invoice.Invoice, error) {
		r := invoice.PaymentRecord{Ref: newID(), Amount: p.Amount - p.Held, Method: p.Money, At: at.Add(12 * time.Hour), Note: short(p.Reference, 100)}
		inv, err := s.o.Invoices.RecordPayment(ctx, id, r)
		if err != nil || p.Held == 0 {
			return inv, err
		}
		r.Ref, r.Amount, r.Method = r.Ref+heldRef, p.Held, taxes.HeldAccount
		return s.o.Invoices.RecordPayment(ctx, id, r)
	})
}

// UndoPayment takes back the last payment, one that was typed by mistake.
func (s *Sales) UndoPayment(ctx context.Context, owner, id string) (*invoice.Invoice, error) {
	inv, err := s.Invoice(ctx, owner, id)
	if err != nil {
		return nil, err
	}
	if len(inv.Payments) == 0 {
		return nil, invalid("amount", "there is no payment to take back")
	}
	ref := inv.Payments[len(inv.Payments)-1].Ref
	return s.booked(ctx, owner, id, func(ctx context.Context) (*invoice.Invoice, error) {
		if of, held := strings.CutSuffix(ref, heldRef); held { // the money that came with it too
			if _, err := s.o.Invoices.UndoPayment(ctx, id, ref); err != nil {
				return nil, err
			}
			ref = of
		}
		return s.o.Invoices.UndoPayment(ctx, id, ref)
	})
}

// Credit lowers what is owed on an open invoice with a credit note: amount is
// what the customer pays less, tax included.
func (s *Sales) Credit(ctx context.Context, owner, id string, amount int64, reason string) (*invoice.Invoice, error) {
	inv, err := s.Invoice(ctx, owner, id)
	if err != nil {
		return nil, err
	}
	if inv.Status != invoice.Open {
		return nil, invalid("amount", "nothing is owed on this invoice")
	}
	if amount <= 0 || amount > inv.AmountDue {
		return nil, invalid("amount", "type an amount up to what is owed")
	}
	line := invoice.Line{Description: "Taken off invoice " + inv.Number, Amount: amount}
	if i := slices.IndexFunc(inv.Lines, func(l invoice.Line) bool { return l.Tax != nil }); i >= 0 {
		t := *inv.Lines[i].Tax
		t.Inclusive = true
		line.Tax = &t
	}
	return s.booked(ctx, owner, id, func(ctx context.Context) (*invoice.Invoice, error) {
		inv, _, err := s.o.Invoices.CreditNote(ctx, id, []invoice.Line{line}, short(reason, 500))
		return inv, err
	})
}

// Cancel takes back an invoice nothing was paid on. It keeps its number.
func (s *Sales) Cancel(ctx context.Context, owner, id, reason string) (*invoice.Invoice, error) {
	inv, err := s.Invoice(ctx, owner, id)
	if err != nil {
		return nil, err
	}
	if inv.AmountPaid > 0 {
		return nil, invalid("reason", "there is a payment on this invoice. Take the payment back first")
	}
	if inv.Status != invoice.Open && inv.Status != invoice.Uncollectible {
		return nil, invalid("reason", "only an invoice that is owed can be canceled")
	}
	return s.booked(ctx, owner, id, func(ctx context.Context) (*invoice.Invoice, error) {
		return s.o.Invoices.Void(ctx, id, short(reason, 500))
	})
}

// GiveUp says the customer will never pay: it becomes a cost. A payment that
// comes after all can still be recorded.
func (s *Sales) GiveUp(ctx context.Context, owner, id, reason string) (*invoice.Invoice, error) {
	inv, err := s.Invoice(ctx, owner, id)
	if err != nil {
		return nil, err
	}
	if inv.Status != invoice.Open {
		return nil, invalid("reason", "nothing is owed on this invoice")
	}
	return s.booked(ctx, owner, id, func(ctx context.Context) (*invoice.Invoice, error) {
		return s.o.Invoices.MarkUncollectible(ctx, id, short(reason, 500))
	})
}

// InvoiceSent says the customer has it, or was reminded.
func (s *Sales) InvoiceSent(ctx context.Context, owner, id string) error {
	if _, err := s.Invoice(ctx, owner, id); err != nil {
		return err
	}
	_, err := s.o.Invoices.SetMeta(scope(ctx, owner), id, map[string]string{metaSent: s.Today()})
	return explain(err)
}

// CreditNotes are the credit notes on an invoice.
func (s *Sales) CreditNotes(ctx context.Context, owner string, inv *invoice.Invoice) ([]*invoice.Invoice, error) {
	var out []*invoice.Invoice
	for _, id := range inv.CreditNotes {
		cn, err := s.o.Invoices.Invoice(scope(ctx, owner), id)
		if err != nil {
			return nil, explain(err)
		}
		out = append(out, cn)
	}
	return out, nil
}

// ---- the books ------------------------------------------------------------------

// booked changes an invoice and brings the books up to date. When the books
// can't follow now, Run tries again: the invoice is on a list until they do.
func (s *Sales) booked(ctx context.Context, owner, id string, fn func(context.Context) (*invoice.Invoice, error)) (*invoice.Invoice, error) {
	if s.o.Books != nil {
		err := s.o.Store.Put(ctx, records.Record{Owner: owner, Kind: kindUnbooked, ID: id, Body: []byte("{}")})
		if err != nil && !errors.Is(err, ErrConflict) {
			return nil, err
		}
	}
	inv, err := fn(scope(ctx, owner))
	if err != nil {
		return nil, explain(err) // Run finds nothing to do
	}
	if err := s.book(ctx, owner, inv); err != nil {
		s.logError(ctx, "the books", inv.ID, err)
	}
	return inv, nil
}

func (s *Sales) book(ctx context.Context, owner string, inv *invoice.Invoice) error {
	if s.o.Books == nil {
		return nil
	}
	_, err := s.o.Books.SyncInvoice(s.o.Scope(ctx, owner), inv, books.InvoiceRules{
		Money: func(_ *invoice.Invoice, p invoice.PaymentRecord) string { return cmp.Or(p.Method, books.Bank) },
		CreditNote: func(ctx context.Context, id string) (*invoice.Invoice, error) {
			return s.o.Invoices.Invoice(scope(ctx, owner), id)
		}})
	if err != nil {
		return err
	}
	r, err := s.o.Store.Get(ctx, owner, kindUnbooked, inv.ID)
	if err == nil {
		err = s.o.Store.Delete(ctx, r)
	}
	if errors.Is(err, ErrNotFound) || errors.Is(err, ErrConflict) {
		return nil
	}
	return err
}

func (s *Sales) catchUp(ctx context.Context, owner string) error {
	if s.o.Books == nil {
		return nil
	}
	list, err := s.o.Store.List(ctx, owner, kindUnbooked)
	if err != nil {
		return err
	}
	var errs []error
	for _, r := range list {
		inv, err := s.Invoice(ctx, owner, r.ID)
		if errors.Is(err, ErrNotFound) {
			err = s.o.Store.Delete(ctx, r)
		} else if err == nil {
			err = s.book(ctx, owner, inv)
		}
		if err != nil && !errors.Is(err, ErrConflict) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
