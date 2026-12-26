package payroll

import (
	"cmp"
	"fmt"
	"strings"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/artwork"
	"github.com/hmmdlthf/golaravel/pkg/brandkit"
	"github.com/hmmdlthf/golaravel/pkg/payment"
)

func dayName(day string) string {
	t, err := time.Parse(dayLayout, day)
	if err != nil {
		return day
	}
	return t.Format("2 January 2006")
}


func percent(rate int64) string { return quantity(float64(rate)/100) + "%" }

// Page draws a payslip on A4 for the employee: what they earned, what was
// taken off and why, what they got, and what the employer paid on top.
func (s *Payslip) Page(b brandkit.Business) *artwork.Page {
	const left, right, width = 20.0, 190.0, 170.0
	ink := cmp.Or(b.Color, brandkit.Ink)
	if !artwork.ValidColor(ink) {
		ink = brandkit.Ink
	}
	p := artwork.New(210, 297)
	text := artwork.Style{Size: 10, Color: "#1F2937"}
	soft := artwork.Style{Size: 9, Color: "#4B5563"}
	bold := artwork.Style{Size: 10, Bold: true, Color: "#111827"}
	rightOf := func(st artwork.Style) artwork.Style { st.Align = artwork.Right; return st }
	amount := func(n int64) string {
		return strings.TrimSpace(strings.TrimPrefix(payment.FormatMoney(n, s.Person.Currency), s.Person.Currency))
	}
	rule := func(y float64) { p.Fill(artwork.Rect(left, y, width, 0.25), "#D1D5DB") }

	y := 26.0
	title := artwork.Style{Size: 17, Bold: true, Color: ink}
	nameWidth := width - 45
	if len(b.Logo) > 0 {
		p.Image(b.Logo, left, 16, 18, 18, artwork.Contain)
		p.Text(b.Legal(), left+23, y, title.Fit(b.Legal(), nameWidth-23))
	} else {
		p.Text(b.Legal(), left, y, title.Fit(b.Legal(), nameWidth))
	}
	p.Text("Payslip", right, y, artwork.Style{Size: 17, Color: "#111827", Align: artwork.Right})
	y = 41
	if a := strings.Join(strings.Fields(strings.ReplaceAll(b.Address, "\n", ", ")), " "); a != "" {
		y = p.Paragraph(strings.ReplaceAll(a, ",,", ","), left, y, width-45, soft)
	}
	p.Text(monthName(s.Month), right, 41, artwork.Style{Size: 12, Bold: true, Color: "#111827", Align: artwork.Right})
	y = max(y, 46) + 4
	rule(y)
	y += 8

	who := [][2]string{{"Name", s.Person.Name}, {"Work", s.Person.Title}, {"ID card", s.Person.IDNo}, {"Member number", s.Person.MemberNo}}
	how := [][2]string{{"Paid on", dayName(s.PaidOn)}, {"Paid to", s.Person.Bank}, {"Reference", s.Reference}}
	if !s.Paid {
		how = [][2]string{{"Status", "Not paid yet"}, {"Paid to", s.Person.Bank}}
	}
	pairs := func(list [][2]string, x float64) float64 {
		at := y
		for _, l := range list {
			if strings.TrimSpace(l[1]) == "" {
				continue
			}
			p.Text(l[0], x, at, soft)
			at = p.Paragraph(strings.ReplaceAll(l[1], "\n", ", "), x+30, at, 52, text) + 1.2
		}
		return at
	}
	y = max(pairs(who, left), pairs(how, left+88)) + 5

	head := func(name string) {
		p.Fill(artwork.Rect(left, y-5, width, 8, 1), "#F3F4F6")
		p.Text(name, left+3, y+0.4, bold)
		p.Text(s.Person.Currency, right-3, y+0.4, rightOf(soft))
		y += 9
	}
	line := func(name string, n int64, st artwork.Style) {
		p.Text(name, left+3, y, st.Fit(name, width-50))
		p.Text(amount(n), right-3, y, rightOf(st))
		y += 6.5
	}
	total := func(name string, n int64) {
		rule(y - 4)
		y += 1
		line(name, n, bold)
		y += 5
	}
	head("Earned")
	for _, l := range s.Sheet.Lines {
		if l.Kind != Deduction && l.Kind != kindAdvance {
			line(l.Name, l.Amount, text)
		}
	}
	total("Total earned", s.Sheet.Gross)
	off := s.Sheet.Gross - s.Sheet.Net
	if off != 0 {
		head("Taken off")
		for _, x := range s.Sheet.Shares {
			if x.Employee != 0 {
				line(fmt.Sprintf("%s, %s of %s", x.Name, percent(x.Rate), amount(s.Sheet.Counted)), x.Employee, text)
			}
		}
		if s.Sheet.Tax != 0 {
			line(s.Sheet.TaxName, s.Sheet.Tax, text)
		}
		for _, l := range s.Sheet.Lines {
			if l.Kind == Deduction || l.Kind == kindAdvance {
				line(l.Name, -l.Amount, text)
			}
		}
		total("Total taken off", off)
	}
	p.Fill(artwork.Rect(left, y-6, width, 14, 2), ink)
	on := artwork.ReadableOn(ink)
	p.Text("You get", left+5, y+3, artwork.Style{Size: 13, Bold: true, Color: on})
	p.Text(s.Person.Currency+" "+amount(s.Sheet.Net), right-5, y+3, artwork.Style{Size: 13, Bold: true, Color: on, Align: artwork.Right})
	y += 20
	var paysMore bool
	for _, x := range s.Sheet.Shares {
		paysMore = paysMore || x.Employer != 0
	}
	if paysMore {
		head("Your employer also paid for you")
		for _, x := range s.Sheet.Shares {
			if x.Employer != 0 {
				line(fmt.Sprintf("%s, %s of %s", x.Name, percent(x.EmpRate), amount(s.Sheet.Counted)), x.Employer, text)
			}
		}
		y += 3
	}
	if n := strings.TrimSpace(s.Input.Note); n != "" {
		p.Paragraph(n, left, y+2, width, soft)
	}
	contact := strings.Join(filled(b.Phone, b.Email, b.Website), "  ·  ")
	p.Text(contact, 105, 285, artwork.Style{Size: 8, Color: "#6B7280", Align: artwork.Center})
	return p
}

func filled(list ...string) []string {
	out := list[:0]
	for _, s := range list {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// PDF is Page as a file.
func (s *Payslip) PDF(b brandkit.Business) ([]byte, error) {
	return s.Page(b).PDF(artwork.PDFOptions{Title: "Payslip " + monthName(s.Month) + ", " + s.Person.Name})
}
