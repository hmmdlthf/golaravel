package sales

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"html/template"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/artwork"
	"github.com/hmmdlthf/golaravel/pkg/auth/signed"
	"github.com/hmmdlthf/golaravel/pkg/brandkit"
	"github.com/hmmdlthf/golaravel/pkg/invoice"
	"github.com/hmmdlthf/golaravel/pkg/payment"
)

//go:embed page.html
var pageHTML string

var pageTemplate = template.Must(template.New("page").Parse(pageHTML))

// SiteOptions configure a Site. Sales, Key and Path are required.
type SiteOptions struct {
	Sales *Sales
	// Key signs the links.
	Key []byte
	// Path is where the app serves the Site, such as "/papers". Everything
	// under it goes to the Site too.
	Path string
	// LinkDays is how long a customer's link works (default 400).
	LinkDays int
	// OnAnswer runs after a customer answered a quote.
	OnAnswer func(ctx context.Context, owner string, q *Quote)
}

// Site is where customers open their quote or invoice: a page to read it,
// say yes or no, and download the PDF. A signed link is the permission, so
// it needs no signed-in user.
type Site struct {
	o    SiteOptions
	sign *signed.Signer
}

// Kinds of paper a link opens.
const (
	QuotePaper   = "quote"
	InvoicePaper = "invoice"
	creditPaper  = "credit"
)

const purpose = "sales-paper"

// NewSite checks the options.
func NewSite(o SiteOptions) (*Site, error) {
	if o.Sales == nil || len(o.Key) == 0 || !strings.HasPrefix(o.Path, "/") {
		return nil, errors.New("sales: Sales, Key and Path are required")
	}
	if o.LinkDays <= 0 {
		o.LinkDays = 400
	}
	o.Path = strings.TrimRight(o.Path, "/")
	return &Site{o, signed.New(o.Key)}, nil
}

func (s *Site) url(base, path, owner, kind, id string, more url.Values) string {
	v := url.Values{"o": {owner}, "k": {kind}}
	for k, x := range more {
		v[k] = x
	}
	return s.sign.URL(strings.TrimRight(base, "/")+s.o.Path+path, purpose, id, time.Duration(s.o.LinkDays)*24*time.Hour, v)
}

// Link is the page of a quote or invoice for its customer. base is the
// owner's address, such as "https://partner.example.com".
func (s *Site) Link(base, owner, kind, id string) string {
	return s.url(base, "", owner, kind, id, nil)
}

// PDF opens the paper as a file. base may be empty on the same host.
func (s *Site) PDF(base, owner, kind, id string) string {
	return s.url(base, "/pdf", owner, kind, id, nil)
}

// CreditPDF opens a credit note on an invoice.
func (s *Site) CreditPDF(base, owner, invoiceID, id string) string {
	return s.url(base, "/pdf", owner, creditPaper, invoiceID, url.Values{"c": {id}})
}

// paper is what a link names.
type paper struct {
	owner, kind string
	q           *Quote
	inv, credit *invoice.Invoice
	b           brandkit.Business
}

func (s *Site) find(ctx context.Context, c *signed.Claims) (*paper, error) {
	p := &paper{owner: c.Params.Get("o"), kind: c.Params.Get("k")}
	var err error
	if p.kind == QuotePaper {
		p.q, err = s.o.Sales.Quote(ctx, p.owner, c.Subject)
	} else {
		p.inv, err = s.o.Sales.Invoice(ctx, p.owner, c.Subject)
	}
	if err != nil {
		return nil, err
	}
	if p.kind == creditPaper {
		list, err := s.o.Sales.CreditNotes(ctx, p.owner, p.inv)
		if err != nil {
			return nil, err
		}
		for _, cn := range list {
			if cn.ID == c.Params.Get("c") {
				p.credit = cn
			}
		}
		if p.credit == nil {
			return nil, ErrNotFound
		}
	}
	p.b, err = s.o.Sales.o.Business(ctx, p.owner)
	return p, err
}

var notInName = regexp.MustCompile(`[^A-Za-z0-9]+`)

// File draws a paper as a PDF, such as to send it with an email.
func (s *Site) File(ctx context.Context, owner, kind, id string) (name string, data []byte, err error) {
	p, err := s.find(ctx, &signed.Claims{Subject: id, Params: url.Values{"o": {owner}, "k": {kind}}})
	if err != nil {
		return "", nil, err
	}
	return s.file(ctx, p)
}

func (s *Site) file(ctx context.Context, p *paper) (string, []byte, error) {
	var pages []*artwork.Page
	title := "Invoice"
	switch {
	case p.q != nil:
		set, err := s.o.Sales.Settings(ctx, p.owner)
		if err != nil {
			return "", nil, err
		}
		title, pages = "Quotation "+p.q.Number, s.o.Sales.QuotePages(p.q, p.b, set)
	case p.credit != nil:
		title, pages = "Credit note "+p.credit.Number, s.o.Sales.CreditPages(p.credit, p.inv, p.b)
	default:
		if p.inv.Number != "" {
			title += " " + p.inv.Number
		} else {
			title += " draft"
		}
		pages = s.o.Sales.InvoicePages(p.inv, p.b)
	}
	data, err := artwork.PDF(artwork.PDFOptions{Title: title}, pages...)
	return strings.Trim(strings.ToLower(notInName.ReplaceAllString(title, "-")), "-") + ".pdf", data, err
}

// ServeHTTP serves the pages and files. Mount it at Path and under it, for
// GET and POST.
func (s *Site) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", "private, no-store")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Robots-Tag", "noindex")
	h.Set("X-Content-Type-Options", "nosniff")
	claims, err := s.sign.Verify(r.URL.RawQuery, purpose)
	if err != nil {
		msg := "This link is not valid. Please ask for a new one."
		if errors.Is(err, signed.ErrExpired) {
			msg = "This link has expired. Please ask for a new one."
		}
		http.Error(w, msg, http.StatusForbidden)
		return
	}
	fail := func(err error) {
		slog.ErrorContext(r.Context(), "sales: page", "paper", claims.Subject, "error", err)
		http.Error(w, "This didn't work. Please try again.", http.StatusInternalServerError)
	}
	p, err := s.find(r.Context(), claims)
	if errors.Is(err, ErrNotFound) {
		http.Error(w, "This paper no longer exists.", http.StatusNotFound)
		return
	}
	if err != nil {
		fail(err)
		return
	}
	if strings.HasSuffix(r.URL.Path, "/pdf") {
		name, data, err := s.file(r.Context(), p)
		if err != nil {
			fail(err)
			return
		}
		h.Set("Content-Type", "application/pdf")
		h.Set("Content-Disposition", `inline; filename="`+name+`"`)
		h.Set("Content-Length", strconv.Itoa(len(data)))
		_, _ = w.Write(data)
		return
	}
	if p.inv != nil && p.inv.Status == invoice.Draft {
		http.Error(w, "This invoice isn't ready yet.", http.StatusNotFound)
		return
	}
	problem := ""
	if r.Method == http.MethodPost && p.q != nil {
		r.Body = http.MaxBytesReader(w, r.Body, 16<<10)
		yes := r.PostFormValue("answer") == "yes"
		by := strings.TrimSpace(r.PostFormValue("name"))
		switch {
		case r.PostFormValue("answer") != "yes" && r.PostFormValue("answer") != "no":
			problem = "Please choose yes or no."
		case yes && by == "":
			problem = "Please type your name to accept."
		default:
			q, err := s.o.Sales.Answer(r.Context(), p.owner, p.q.ID, yes, by, r.PostFormValue("reason"))
			if err == nil {
				if s.o.OnAnswer != nil {
					s.o.OnAnswer(r.Context(), p.owner, q)
				}
				http.Redirect(w, r, r.URL.RequestURI(), http.StatusSeeOther)
				return
			}
			if !errors.Is(err, ErrAnswered) && !errors.Is(err, ErrExpired) {
				fail(err)
				return
			}
			if p.q, err = s.o.Sales.Quote(r.Context(), p.owner, p.q.ID); err != nil {
				fail(err)
				return
			}
		}
	}
	var out bytes.Buffer
	if err := pageTemplate.Execute(&out, s.view(p, claims.Subject, problem)); err != nil {
		fail(err)
		return
	}
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; form-action 'self'; frame-ancestors 'none'; base-uri 'none'")
	if problem != "" {
		w.WriteHeader(http.StatusUnprocessableEntity)
	}
	_, _ = w.Write(out.Bytes())
}

type viewLine struct{ What, Amount string }

type view struct {
	Title, From, Phone, Email, Customer, Color, On string
	Lines, Sums                                    []viewLine
	TotalName, Total, State, Plus, Note, PayTo     string
	Good, Ask                                      bool
	Problem, PDF                                   string
}

func (s *Site) view(p *paper, id, problem string) view {
	v := view{From: p.b.Legal(), Phone: p.b.Phone, Email: p.b.Email, Color: p.b.Color, Problem: problem, PDF: s.PDF("", p.owner, p.kind, id)}
	if !artwork.ValidColor(v.Color) {
		v.Color = brandkit.Ink
	}
	v.On = artwork.ReadableOn(v.Color)
	inv := p.inv
	if p.q != nil {
		inv = p.q.Sums
	}
	money := func(n int64) string { return payment.FormatMoney(n, inv.Currency) }
	var given int64
	for _, l := range inv.Lines {
		what := l.Description
		if l.Quantity > 1 {
			what = strconv.FormatInt(l.Quantity, 10) + " × " + what
		}
		v.Lines = append(v.Lines, viewLine{what, money(l.Amount)})
		given += l.Discount
	}
	if given > 0 {
		v.Sums = append(v.Sums, viewLine{"Discount", money(-given)})
	}
	for _, t := range inv.Taxes {
		if t.Amount > 0 {
			v.Sums = append(v.Sums, viewLine{t.Name + " " + t.Percent(), money(t.Amount)})
		}
	}
	if q := p.q; q != nil {
		v.Title, v.Customer, v.TotalName, v.Total, v.Plus, v.Note = "Quotation "+q.Number, q.Customer.Name, "Total", money(inv.Total), q.Plus, q.Note
		switch {
		case q.Status == Accepted || q.Status == Billed:
			v.State, v.Good = "Accepted. Thank you!", true
		case q.Status == Declined:
			v.State = "You said no to this quotation."
		case s.o.Sales.Expired(q):
			v.State = "This quotation was valid until " + dayName(q.Until) + ". Please ask for a new one."
		default:
			v.State, v.Ask = "Valid until "+dayName(q.Until), true
		}
		return v
	}
	v.Title, v.Customer, v.Note = "Invoice "+inv.Number, inv.Customer.Name, inv.Notes
	v.TotalName, v.Total = "To pay", money(inv.AmountDue)
	if inv.AmountPaid+inv.AmountCredited > 0 {
		v.Sums = append(v.Sums, viewLine{"Total", money(inv.Total)})
	}
	if inv.AmountPaid > 0 {
		v.Sums = append(v.Sums, viewLine{"Paid", money(-inv.AmountPaid)})
	}
	if inv.AmountCredited > 0 {
		v.Sums = append(v.Sums, viewLine{"Taken off", money(-inv.AmountCredited)})
	}
	switch {
	case inv.Status == invoice.Void:
		v.State, v.Total = "This invoice was canceled. There is nothing to pay.", money(0)
	case inv.AmountDue == 0:
		v.State, v.Good = "Paid. Thank you!", true
	default:
		v.State = "Please pay by " + dayName(s.o.Sales.Day(inv.DueAt))
		if inv.Issuer != nil {
			v.PayTo = inv.Issuer.Footer
		}
	}
	return v
}
