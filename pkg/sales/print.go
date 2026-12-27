package sales

import (
	"cmp"
	"fmt"
	"strings"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/artwork"
	"github.com/hmmdlthf/golaravel/pkg/brandkit"
	"github.com/hmmdlthf/golaravel/pkg/invoice"
	"github.com/hmmdlthf/golaravel/pkg/payment"
	"github.com/hmmdlthf/golaravel/pkg/taxes"
)

// document is a quote, invoice or credit note as it is printed.
type document struct {
	title, number string
	from          brandkit.Business
	to            Customer
	facts         [][2]string
	inv           *invoice.Invoice // lines and sums
	after         [][2]string      // below the total: paid, credited
	due           string           // the label of the big number
	owed          int64
	notes         [][2]string // a heading and its text
	draft         bool
}

func dayName(day string) string {
	t, err := time.Parse(dayLayout, day)
	if err != nil {
		return day
	}
	return t.Format("2 January 2006")
}

func amount(n int64, currency string) string {
	return strings.TrimSpace(strings.TrimPrefix(payment.FormatMoney(n, currency), currency))
}

func (d *document) taxTitle(name string) string {
	if d.inv.TaxTotal > 0 && d.from.TaxNo != "" {
		return "Tax " + strings.ToLower(name)
	}
	return name
}

// QuotePages draws a quote on A4 for the customer.
func (s *Sales) QuotePages(q *Quote, b brandkit.Business, set Settings) []*artwork.Page {
	d := &document{title: "Quotation", number: q.Number, from: b, to: q.Customer, inv: q.Sums, due: "Total", owed: q.Sums.Total}
	d.facts = [][2]string{{"Date", dayName(s.Day(q.CreatedAt))}, {"Valid until", dayName(q.Until)}, {"Written by", q.By}}
	if q.Plus != "" {
		d.notes = append(d.notes, [2]string{"On top of this", q.Plus})
	}
	d.notes = append(d.notes, [2]string{"Note", q.Note}, [2]string{"Terms", set.Terms})
	return d.pages()
}

// InvoicePages draws an invoice. What it says about the owner is as it was
// when the invoice got its number; b has the logo and colours.
func (s *Sales) InvoicePages(inv *invoice.Invoice, b brandkit.Business) []*artwork.Page {
	d := &document{title: "Invoice", number: inv.Number, from: b, to: Who(inv), inv: inv, due: "To pay", owed: inv.AmountDue}
	payTo := ""
	if iss := inv.Issuer; iss != nil {
		d.from.LegalName, d.from.Address, d.from.TaxNo, d.from.CompanyNo = iss.Name, iss.Address, iss.TaxID, iss.Meta["company_no"]
		d.from.Email, d.from.Phone = cmp.Or(iss.Email, b.Email), cmp.Or(iss.Meta[metaPhone], b.Phone)
		payTo = iss.Footer
	}
	d.title = d.taxTitle("Invoice")
	d.draft = inv.Status == invoice.Draft
	d.facts = [][2]string{{"Date", dayName(s.Day(inv.IssuedAt))}, {"Pay by", dayName(s.Day(inv.DueAt))}, {"Quotation", QuoteNumber(inv)}}
	cur := inv.Currency
	for _, p := range inv.Payments {
		what := "Paid on "
		if p.Method == taxes.HeldAccount {
			what = "Tax you kept back on "
		}
		d.after = append(d.after, [2]string{what + dayName(s.Day(p.At)), amount(-p.Amount, cur)})
	}
	if inv.AmountCredited > 0 {
		d.after = append(d.after, [2]string{"Taken off", amount(-inv.AmountCredited, cur)})
	}
	switch inv.Status {
	case invoice.Void:
		d.title, d.due, d.owed = "Canceled invoice", "Nothing to pay", 0
	case invoice.Paid:
		d.due = "Left to pay"
	default:
		if inv.AmountDue > 0 {
			d.notes = append(d.notes, [2]string{"How to pay", payTo})
		}
	}
	d.notes = append(d.notes, [2]string{"Note", inv.Notes})
	return d.pages()
}

// CreditPages draws a credit note on an invoice.
func (s *Sales) CreditPages(cn, of *invoice.Invoice, b brandkit.Business) []*artwork.Page {
	d := &document{title: "Credit note", number: cn.Number, from: b, to: Who(of), inv: cn, due: "Taken off", owed: cn.Total,
		facts: [][2]string{{"Date", dayName(s.Day(cn.IssuedAt))}, {"For invoice", of.Number}, {"Of", dayName(s.Day(of.IssuedAt))}},
		notes: [][2]string{{"Why", cn.Notes}}}
	if iss := cn.Issuer; iss != nil {
		d.from.LegalName, d.from.Address, d.from.TaxNo, d.from.CompanyNo = iss.Name, iss.Address, iss.TaxID, iss.Meta["company_no"]
	}
	d.title = d.taxTitle("Credit note")
	return d.pages()
}

const (
	left, right, width = 20.0, 190.0, 170.0
	bottom             = 272.0
)

func (d *document) pages() []*artwork.Page {
	ink := cmp.Or(d.from.Color, brandkit.Ink)
	if !artwork.ValidColor(ink) {
		ink = brandkit.Ink
	}
	text := artwork.Style{Size: 10, Color: "#1F2937"}
	soft := artwork.Style{Size: 9, Color: "#4B5563"}
	bold := artwork.Style{Size: 10, Bold: true, Color: "#111827"}
	end := func(st artwork.Style) artwork.Style { st.Align = artwork.Right; return st }
	cur := d.inv.Currency

	var all []*artwork.Page
	var p *artwork.Page
	y := 0.0
	rule := func(at float64) { p.Fill(artwork.Rect(left, at, width, 0.25), "#D1D5DB") }
	fresh := func() {
		p = artwork.New(210, 297)
		all = append(all, p)
		y = 22
		if len(all) > 1 {
			p.Text(strings.TrimSpace(d.title+" "+d.number)+", continued", left, y, soft)
			y += 8
		}
	}
	room := func(need float64) bool {
		if y+need <= bottom {
			return false
		}
		fresh()
		return true
	}
	fresh()

	// who writes
	b := d.from
	y = 26
	nameAt, nameWidth := left, width-62
	if len(b.Logo) > 0 {
		p.Image(b.Logo, left, 16, 18, 18, artwork.Contain)
		nameAt, nameWidth = left+23, nameWidth-23
	}
	name := artwork.Style{Size: 16, Bold: true, Color: ink}
	p.Text(b.Legal(), nameAt, y, name.Fit(b.Legal(), nameWidth))
	p.Text(d.title, right, y, artwork.Style{Size: 16, Color: "#111827", Align: artwork.Right}.Fit(d.title, 58))
	p.Text(d.number, right, 33, end(bold))
	if d.draft {
		p.Text("Draft, not valid yet", right, 33, artwork.Style{Size: 10, Bold: true, Color: "#B91C1C", Align: artwork.Right})
	}
	y = 41
	oneLine := func(t string) string {
		var parts []string
		for _, l := range strings.Split(t, "\n") {
			if l = strings.Trim(strings.TrimSpace(l), ","); l != "" {
				parts = append(parts, l)
			}
		}
		return strings.Join(parts, ", ")
	}
	ids := ""
	if b.TaxNo != "" {
		ids = "Tax number " + b.TaxNo
	}
	if b.CompanyNo != "" {
		ids = strings.Join(filled(ids, "Company number "+b.CompanyNo), "  ·  ")
	}
	for _, l := range filled(oneLine(b.Address), strings.Join(filled(b.Phone, b.Email, b.Website), "  ·  "), ids) {
		y = p.Paragraph(l, left, y, width, soft)
	}
	y += 1
	rule(y)
	y += 8

	// who for, and when
	top := y
	p.Text("For", left, y, soft)
	y = p.Paragraph(d.to.Name, left, y+5.5, 85, bold)
	taxID := ""
	if d.to.TaxID != "" {
		taxID = "Tax number " + d.to.TaxID
	}
	for _, l := range filled(oneLine(d.to.Address), d.to.Phone, d.to.Email, taxID) {
		y = p.Paragraph(l, left, y, 85, text)
	}
	at := top
	for _, f := range d.facts {
		if strings.TrimSpace(f[1]) == "" {
			continue
		}
		p.Text(f[0], left+98, at, soft)
		p.Text(f[1], right, at, end(text).Fit(f[1], 45))
		at += 6
	}
	y = max(y, at) + 5

	head := func() {
		p.Fill(artwork.Rect(left, y-5, width, 8, 1), "#F3F4F6")
		p.Text("What", left+3, y+0.4, bold)
		p.Text("Quantity", left+110, y+0.4, end(bold))
		p.Text("Each", left+137, y+0.4, end(bold))
		p.Text(cur, right-3, y+0.4, end(bold))
		y += 9
	}
	head()
	var given int64
	for _, l := range d.inv.Lines {
		lines := artwork.Lines(l.Description, 85, text)
		if room(float64(len(lines))*4.8 + 4) {
			head()
		}
		p.Text(fmt.Sprint(l.Quantity), left+110, y, end(text))
		each := l.UnitAmount
		sum := l.Amount
		if each == 0 && l.Quantity == 1 {
			each = sum
		}
		p.Text(amount(each, cur), left+137, y, end(text))
		p.Text(amount(sum, cur), right-3, y, end(text))
		y = p.Paragraph(l.Description, left+3, y, 85, text) + 2
		given += l.Discount
	}
	sumLine := func(name, v string, st artwork.Style) {
		room(8)
		p.Text(name, left+85, y, st.Fit(name, 50))
		p.Text(v, right-3, y, end(st))
		y += 6
	}
	rule(y - 3)
	y += 2.5
	if given > 0 {
		sumLine("Discount", amount(-given, cur), text)
	}
	if d.inv.TaxTotal > 0 {
		sumLine("Total before tax", amount(d.inv.Subtotal, cur), text)
		for _, t := range d.inv.Taxes {
			sumLine(t.Name+" "+t.Percent(), amount(t.Amount, cur), text)
		}
	}
	if len(d.after) > 0 {
		sumLine("Total", amount(d.inv.Total, cur), bold)
		for _, a := range d.after {
			sumLine(a[0], a[1], text)
		}
	}
	room(18)
	y += 1.5
	p.Fill(artwork.Rect(left+80, y-4, width-80, 12, 2), ink)
	on := artwork.Style{Size: 12, Bold: true, Color: artwork.ReadableOn(ink)}
	p.Text(d.due, left+85, y+3.6, on.Fit(d.due, 42))
	p.Text(cur+" "+amount(d.owed, cur), right-5, y+3.6, end(on))
	y += 19

	for _, n := range d.notes {
		if strings.TrimSpace(n[1]) == "" {
			continue
		}
		lines := artwork.Lines(n[1], width, text)
		room(min(float64(len(lines)), 4)*4.8 + 6)
		p.Text(n[0], left, y, bold)
		y += 5.2
		for _, l := range lines {
			room(5)
			p.Text(l, left, y, text.Fit(l, width))
			y += 4.8
		}
		y += 4
	}
	for i, p := range all {
		if len(all) > 1 {
			p.Text(fmt.Sprintf("Page %d of %d", i+1, len(all)), 105, 287, artwork.Style{Size: 8, Color: "#6B7280", Align: artwork.Center})
		}
	}
	return all
}

func filled(list ...string) []string {
	var out []string
	for _, s := range list {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}
