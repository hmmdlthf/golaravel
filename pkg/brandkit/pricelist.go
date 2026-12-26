package brandkit

import (
	"strings"

	"github.com/hmmdlthf/golaravel/pkg/artwork"
	"github.com/hmmdlthf/golaravel/pkg/imaging"
)

// PriceList is one A4 page with what a business sells and for how much: the
// plans or packages side by side, what comes on top, and how to reach the
// business.
type PriceList struct {
	Title string `json:"title"` // "Prices"
	Intro string `json:"intro,omitempty"`
	// Plans are the packages, one to MaxPlans.
	Plans []PricePlan `json:"plans"`
	// Terms are printed under the plans: tax, setup fees, the day the prices
	// are of.
	Terms string `json:"terms,omitempty"`
	// QR is a link to scan, QRText what it is for.
	QR     string `json:"qr,omitempty"`
	QRText string `json:"qr_text,omitempty"`
	// Color is "#RRGGBB"; empty is the business's.
	Color string `json:"color,omitempty"`
}

// PricePlan is one of them.
type PricePlan struct {
	Name string `json:"name"`
	// Price and Period as they should be read: "Rs. 4,900", "a month".
	Price    string   `json:"price"`
	Period   string   `json:"period,omitempty"`
	Text     string   `json:"text,omitempty"`
	Features []string `json:"features,omitempty"`
	// Featured makes it stand out.
	Featured bool `json:"featured,omitempty"`
}

// MaxPlans is how many plans a price list has room for.
const MaxPlans = 9

// Clean trims the list and fills in what was left out. Its error is a
// *FieldError.
func (l PriceList) Clean(b Business) (PriceList, error) {
	fields := []field{{"title", &l.Title, 60}, {"intro", &l.Intro, 300}, {"terms", &l.Terms, 600}, {"qr", &l.QR, 300}, {"qr_text", &l.QRText, 60}}
	l.Plans = append([]PricePlan(nil), l.Plans...)
	for i := range l.Plans {
		p := &l.Plans[i]
		p.Features = append([]string(nil), p.Features...)
		fields = append(fields, field{"plans", &p.Name, 60}, field{"plans", &p.Price, 40}, field{"plans", &p.Period, 40}, field{"plans", &p.Text, 300})
		for j := range p.Features {
			fields = append(fields, field{"plans", &p.Features[j], 120})
		}
	}
	if err := cleanText(fields); err != nil {
		return l, err
	}
	l.Title = or(l.Title, "Prices")
	if len(l.Plans) == 0 {
		return l, &FieldError{"plans", "Add something with a price"}
	}
	if len(l.Plans) > MaxPlans {
		return l, &FieldError{"plans", "There is no room for so many on one page"}
	}
	for _, p := range l.Plans {
		if p.Name == "" || p.Price == "" {
			return l, &FieldError{"plans", "Each needs a name and a price"}
		}
	}
	return l, cleanColor("color", &l.Color, brandColor(b))
}

// Draw is the page. Everything is always on it: when there is much to say,
// the letters get smaller.
func (l PriceList) Draw(b Business) (*artwork.Page, error) {
	l, err := l.Clean(b)
	if err != nil {
		return nil, err
	}
	if len(b.Logo) > 0 {
		if _, err := imaging.DecodeBytes(b.Logo, imaging.Limits{}); err != nil {
			return nil, &FieldError{"logo", "The logo can't be read. Upload it again as a PNG or JPEG"}
		}
	}
	const w, h, side = 210.0, 297.0, 16.0
	page := sheet(w, h)
	var pen Paper // the same letters as the other papers

	// who it is from
	page.Fill(artwork.Rect(-Bleed, -Bleed, w+2*Bleed, 40+Bleed), l.Color)
	on, x := artwork.ReadableOn(l.Color), side
	if len(b.Logo) > 0 {
		plate(page, b.Logo, x, 9, 22)
		x += 28
	}
	page.Text(b.Name, x, 21, pen.bold(22, on).Fit(b.Name, w-side-x))
	page.Text(l.Title, x, 29.5, pen.text(13, on).Fit(l.Title, w-side-x))
	y := 52.0
	if l.Intro != "" {
		y = page.Paragraph(l.Intro, side, y, w-2*side, pen.text(11, dark)) + 2
	}

	// how to reach them, from the foot up
	foot := h - 40.0
	page.Fill(artwork.Rect(side, foot, w-2*side, 0.35), l.Color)
	right := w - side
	if l.QR != "" {
		page.QR(l.QR, right-28, foot+4, 28, "#000000", "#FFFFFF")
		right -= 32
		if l.QRText != "" {
			st := pen.bold(9, dark)
			st.Align = artwork.Right
			page.Paragraph(l.QRText, right, foot+18, 45, st)
			right -= 48
		}
	}
	cy := page.Paragraph(b.Name, side, foot+9, right-side, pen.bold(11, dark))
	for _, c := range []string{joined("   |   ", b.Phone, b.Email), b.Website, oneLine(b.Address)} {
		if c != "" {
			cy = page.Paragraph(c, side, cy, right-side, pen.text(9, dark))
		}
	}
	bottom := foot - 4
	if l.Terms != "" {
		st := pen.text(8.5, grey)
		bottom -= float64(len(artwork.Lines(l.Terms, w-2*side, st))) * lineOf(st)
		page.Paragraph(l.Terms, side, bottom+3, w-2*side, st)
		bottom -= 3
	}

	// the plans, in rows of up to three
	cols := len(l.Plans)
	if cols == 4 {
		cols = 2
	}
	cols = min(cols, 3)
	const gap = 5.0
	cw := (w - 2*side - float64(cols-1)*gap) / float64(cols)
	rowHeights := func(k float64) (heights []float64, sum float64) {
		for i := 0; i < len(l.Plans); i += cols {
			row := 0.0
			for _, p := range l.Plans[i:min(i+cols, len(l.Plans))] {
				row = max(row, l.plan(nil, p, 0, 0, cw, 0, k))
			}
			heights = append(heights, row)
			sum += row
		}
		return heights, sum + gap*float64(len(heights)-1)
	}
	k := 1.0
	heights, sum := rowHeights(k)
	if room := bottom - y; sum > room {
		for low, high := 0.25, 1.0; high-low > 0.03; { // the largest that fits
			mid := (low + high) / 2
			if got, sum := rowHeights(mid); sum <= room {
				k, heights, low = mid, got, mid
			} else {
				high = mid
			}
		}
	}
	for r, height := range heights {
		for c, p := range l.Plans[r*cols : min((r+1)*cols, len(l.Plans))] {
			l.plan(page, p, side+float64(c)*(cw+gap), y, cw, height, k)
		}
		y += height + gap
	}
	return page, page.Err()
}

// plan draws one plan, its letters k times their usual size, and returns how
// high it is. A nil page only measures.
func (l PriceList) plan(page *artwork.Page, p PricePlan, x, y, w, h, k float64) float64 {
	const pad = 5.0
	var pen Paper
	in, top := w-2*pad, y
	if page != nil {
		edge, line := "#D1D5DB", 0.3
		if p.Featured {
			edge, line = l.Color, 0.9
		}
		page.Fill(artwork.Rect(x, y, w, h, 3), edge)
		page.Fill(artwork.Rect(x+line, y+line, w-2*line, h-2*line, 3-line), "#FFFFFF")
	}
	write := func(text string, at float64, st artwork.Style) float64 {
		if page != nil {
			return page.Paragraph(text, x+pad, at, in, st)
		}
		return at + float64(len(artwork.Lines(text, in, st)))*lineOf(st)
	}
	y += 5 + 5*k
	y = write(p.Name, y, pen.bold(13*k, l.Color)) + 3.5*k
	price := pen.bold(19*k, dark).Fit(p.Price, in)
	y = write(p.Price, y, price) - lineOf(price)*0.2
	if p.Period != "" {
		y = write(p.Period, y, pen.text(9.5*k, grey)) + 1.5*k
	}
	if p.Text != "" {
		y = write(p.Text, y+1.5*k, pen.text(9.5*k, dark))
	}
	y += 2.5 * k
	st := pen.text(9*k, dark)
	for _, f := range p.Features {
		if page != nil {
			page.Fill(artwork.Ellipse(x+pad+0.9*k, y-1.05*k, 0.8*k, 0.8*k), l.Color)
			y = page.Paragraph(f, x+pad+4*k, y, in-4*k, st) + 0.7*k
		} else {
			y += float64(len(artwork.Lines(f, in-4*k, st)))*lineOf(st) + 0.7*k
		}
	}
	return y - top + 1
}

// lineOf is how far apart the lines of a paragraph are.
func lineOf(s artwork.Style) float64 { return 1.35 * s.Size * 25.4 / 72 }

// PriceListName is a file name for the page of a business.
func PriceListName(b Business) string {
	name := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			return r
		case r >= 'A' && r <= 'Z':
			return r + 'a' - 'A'
		}
		return '-'
	}, b.Name)
	return strings.Trim(strings.Join(strings.FieldsFunc(name, func(r rune) bool { return r == '-' }), "-")+"-prices", "-") + ".pdf"
}
