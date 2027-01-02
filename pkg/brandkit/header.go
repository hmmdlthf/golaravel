package brandkit

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"html"
	"html/template"
	"image"
	"image/color"
	"image/png"
	"slices"
	"strings"

	"github.com/hmmdlthf/golaravel/pkg/artwork"
	"github.com/hmmdlthf/golaravel/pkg/imaging"
)

// The details a header or a footer can show.
const (
	DetailPhone     = "phone"
	DetailEmail     = "email"
	DetailWebsite   = "website"
	DetailAddress   = "address"
	DetailLegalName = "legal_name"
	DetailCompanyNo = "company_no"
	DetailTaxNo     = "tax_no"
)

// Details are the details with a label for forms.
var Details = []Choice{{DetailPhone, "Phone"}, {DetailEmail, "Email"}, {DetailWebsite, "Website"}, {DetailAddress, "Address"},
	{DetailLegalName, "Registered name"}, {DetailCompanyNo, "Registration number"}, {DetailTaxNo, "Tax number"}}

// What is printed pale behind the text.
const (
	MarkName = "name"
	MarkLogo = "logo"
)

// Marks are the choices with a label for forms. Empty is none.
var Marks = []Choice{{MarkName, "The business name, across the page"}, {MarkLogo, "The logo, in the middle"}}

// The room left for a header that is already on the paper, in millimetres.
const (
	MinRoom     = 10
	MaxRoom     = 120
	DefaultRoom = 45
)

// Header is what the documents of a business carry on every page: the head
// with its name, logo and details, the foot, and what is pale behind the
// text. The same design makes the sheets a browser prints (Sheet) and the
// empty paper to write on (Draw, DOCX).
//
// The JSON names it shares with Paper mean the same.
type Header struct {
	Style string `json:"style"`
	Color string `json:"color"`
	// Color2 is what the colour turns into towards the right, on a Band.
	Color2 string `json:"color2,omitempty"`
	// Accent is the colour of the label and the line under the name. Empty:
	// one that goes with the rest.
	Accent   string `json:"accent,omitempty"`
	Serif    bool   `json:"serif,omitempty"`
	HideLogo bool   `json:"hide_logo,omitempty"`
	// BareLogo leaves out the white square behind the logo on a Band.
	BareLogo bool `json:"bare_logo,omitempty"`
	// Title replaces the name of the business at the top.
	Title   string `json:"title,omitempty"`
	Tagline string `json:"tagline,omitempty"`
	// Label says what the paper is, such as "Proposal". Empty: what the
	// document says it is.
	Label string `json:"label,omitempty"`

	// Top and Bottom are the Details shown in the head and the foot. nil is
	// the usual ones of the style; an empty list is none.
	Top    []string `json:"top"`
	Bottom []string `json:"bottom"`
	// These replace what the business has, when they are given.
	Phone   string `json:"phone,omitempty"`
	Email   string `json:"email,omitempty"`
	Website string `json:"website,omitempty"`
	Address string `json:"address,omitempty"`

	// Mark is one of Marks, pale behind the text.
	Mark string `json:"mark,omitempty"`
	// Corner puts the logo pale in the bottom right corner.
	Corner bool `json:"corner,omitempty"`
	// NoNumbers leaves out the page numbers.
	NoNumbers bool `json:"no_numbers,omitempty"`
	// FirstOnly leaves the small head off the pages after the first.
	FirstOnly bool `json:"first_only,omitempty"`

	// Preprinted is for paper that already has the head on it: nothing is
	// printed, and Room millimetres stay free at the top.
	Preprinted bool `json:"preprinted,omitempty"`
	Room       int  `json:"room,omitempty"`
}

// NewHeader is a design to start from.
func NewHeader(b Business) Header {
	return Header{Style: Band, Color: brandColor(b)}
}

// Clean trims the design, fills in what has a default, and checks it. A
// problem is a *FieldError.
func (h Header) Clean(b Business) (Header, error) {
	if h.Style = or(h.Style, Classic); !has(PaperStyles, h.Style) {
		return h, &FieldError{"style", "Choose one of the looks"}
	}
	if err := cleanColor("color", &h.Color, brandColor(b)); err != nil {
		return h, err
	}
	for name, v := range map[string]*string{"color2": &h.Color2, "accent": &h.Accent} {
		if strings.TrimSpace(*v) == "" {
			*v = ""
		} else if err := cleanColor(name, v, ""); err != nil {
			return h, err
		}
	}
	if err := cleanText([]field{{"title", &h.Title, 120}, {"tagline", &h.Tagline, 120}, {"label", &h.Label, 40}, {"phone", &h.Phone, 120},
		{"email", &h.Email, 120}, {"website", &h.Website, 120}, {"address", &h.Address, 240}}); err != nil {
		return h, err
	}
	for name, list := range map[string]*[]string{"top": &h.Top, "bottom": &h.Bottom} {
		if *list == nil {
			continue
		}
		clean := []string{} // in the usual order, each once
		for _, c := range Details {
			if slices.Contains(*list, c.Value) {
				clean = append(clean, c.Value)
			}
		}
		for _, v := range *list {
			if !has(Details, v) {
				return h, &FieldError{name, "Choose from the list"}
			}
		}
		*list = clean
	}
	if h.Mark != "" && !has(Marks, h.Mark) {
		return h, &FieldError{"mark", "Choose from the list"}
	}
	if h.Preprinted {
		if h.Room == 0 {
			h.Room = DefaultRoom
		}
		if h.Room < MinRoom || h.Room > MaxRoom {
			return h, &FieldError{"room", fmt.Sprintf("Leave between %d and %d millimetres free", MinRoom, MaxRoom)}
		}
	} else {
		h.Room = 0
	}
	if or(h.Title, b.Name, b.LegalName) == "" {
		return h, &FieldError{"title", "Give the name of the business"}
	}
	return h, nil
}

const sheetW, sheetH, sheetSide = 210.0, 297.0, 18.0

// details are the chosen ones as lines of text.
func (h Header) details(b Business, chosen []string) []string {
	all := map[string]string{DetailPhone: or(h.Phone, b.Phone), DetailEmail: or(h.Email, b.Email), DetailWebsite: bareWeb(or(h.Website, b.Website)),
		DetailAddress: oneLine(or(h.Address, b.Address)), DetailLegalName: b.Legal()}
	if no := strings.TrimSpace(b.CompanyNo); no != "" {
		all[DetailCompanyNo] = "Reg. No. " + no
	}
	if no := strings.TrimSpace(b.TaxNo); no != "" {
		all[DetailTaxNo] = "Tax No. " + no
	}
	var out []string
	for _, c := range chosen {
		if all[c] != "" {
			out = append(out, oneLine(all[c]))
		}
	}
	return out
}

func (h Header) top() []string {
	switch {
	case h.Top != nil:
		return h.Top
	case h.Style == Minimal:
		return nil
	}
	return []string{DetailPhone, DetailEmail, DetailWebsite, DetailAddress}
}

func (h Header) bottom() []string {
	switch {
	case h.Bottom != nil:
		return h.Bottom
	case h.Style == Minimal:
		return []string{DetailPhone, DetailEmail, DetailWebsite, DetailAddress, DetailLegalName, DetailCompanyNo, DetailTaxNo}
	}
	return []string{DetailLegalName, DetailCompanyNo, DetailTaxNo}
}

// Shown are the details in the head and the foot, with the usual ones where
// nothing was chosen.
func (h Header) Shown() (top, bottom []string) { return h.top(), h.bottom() }

func (h Header) paper() Paper { return Paper{Style: h.Style, Color: h.Color, Serif: h.Serif} }

func (h Header) name(b Business) string { return or(h.Title, b.Name, b.LegalName) }

func (h Header) logo(b Business) []byte {
	if h.HideLogo {
		return nil
	}
	return b.Logo
}

// accent is the colour of the label, and of text in that colour on ground.
func (h Header) accent(ground string) string {
	if h.Accent != "" {
		return h.Accent
	}
	if h.Style == Band {
		return artwork.ReadableOn(ground)
	}
	return h.Color
}

// pill draws the label with its right end at x and its middle at y.
func (h Header) pill(page *artwork.Page, label string, x, y, size float64, ground string) {
	label = strings.ToUpper(label)
	back := h.accent(ground)
	st := h.paper().bold(size, artwork.ReadableOn(back))
	st.Spacing = size * 0.02
	st = st.Fit(label, 60)
	tall := st.Size * 0.72
	w := artwork.Width(label, st) + tall*1.5
	page.Fill(artwork.Rect(x-w, y-tall/2, w, tall, tall/2), back)
	st.Align = artwork.Center
	page.Text(label, x-w/2, y+st.Size*0.71*25.4/72/2, st)
}

// ground fills the head of a Band.
func (h Header) ground(page *artwork.Page) {
	page.Blend(-Bleed, -Bleed, page.W+2*Bleed, page.H+Bleed, h.Color, or(h.Color2, h.Color))
}

// head is the top of the first page.
func (h Header) head(b Business, label string) *artwork.Page {
	p := h.paper()
	label = or(h.Label, label)
	lines := h.details(b, h.top())
	name, logo := h.name(b), h.logo(b)
	const line = 4.0
	if h.Style == Minimal {
		tall := 20.0
		if len(logo) > 0 {
			tall += 15
		}
		if h.Tagline != "" {
			tall += 5
		}
		small := centered(p.text(8, grey))
		rows := artwork.Lines(strings.Join(lines, "   |   "), sheetW-2*sheetSide, small)
		tall += float64(len(rows)) * line
		if label != "" {
			tall += 9
		}
		page := artwork.New(sheetW, tall)
		y := 15.0
		if len(logo) > 0 {
			page.Image(logo, sheetW/2-25, 8, 50, 15, artwork.Contain)
			y = 31
		}
		page.Text(name, sheetW/2, y, centered(p.bold(18, dark)).Fit(name, sheetW-2*sheetSide))
		if h.Tagline != "" {
			y += 5
			page.Text(h.Tagline, sheetW/2, y, centered(p.text(9.5, h.accent(""))).Fit(h.Tagline, sheetW-2*sheetSide))
		}
		y += 5
		for _, r := range rows {
			page.Text(r, sheetW/2, y, small.Fit(r, sheetW-2*sheetSide))
			y += line
		}
		if label != "" {
			w := centered(p.bold(11, h.accent("")))
			w.Spacing = 0.4
			page.Text(strings.ToUpper(label), sheetW/2, y+4, w.Fit(label, sheetW-2*sheetSide))
		}
		return page
	}

	// the details are on the right, the name and the logo on the left
	const right = 70.0
	text, tag := dark, h.accent("")
	if h.Style == Band {
		text = artwork.ReadableOn(artwork.Mix(h.Color, or(h.Color2, h.Color), 0.5))
		tag = text
		if h.Accent != "" && h.Accent != h.Color {
			tag = h.Accent
		}
	}
	st := p.text(8.5, text)
	st.Align = artwork.Right
	var rows []string
	for _, l := range lines {
		rows = append(rows, artwork.Lines(l, right, st)...)
	}
	block := float64(len(rows)) * line
	if label != "" {
		block += 8.5
		if len(rows) > 0 {
			block += 2.5
		}
	}
	tall := max(38, block+18)
	page := artwork.New(sheetW, tall)
	mid := tall / 2
	switch h.Style {
	case Band:
		h.ground(page)
	default:
		page.Fill(artwork.Rect(-Bleed, -Bleed, sheetW+2*Bleed, 3.5+Bleed), h.Color)
		page.Fill(artwork.Rect(sheetSide, tall-1.4, sheetW-2*sheetSide, 0.35), h.Color)
		mid = (3.5 + tall - 1.4) / 2
	}
	x := sheetSide
	if len(logo) > 0 {
		const side = 23.0
		if h.Style == Band && !h.BareLogo {
			plate(page, logo, x, mid-side/2, side)
			x += side + 6
		} else {
			w, _ := logoSize(logo, 42, side)
			page.Image(logo, x, mid-side/2, w, side, artwork.Contain)
			x += w + 6
		}
	}
	room := sheetW - sheetSide - x
	if len(rows) > 0 || label != "" {
		room -= right + 4
	}
	nst := p.bold(20, text)
	names := artwork.Lines(name, room, nst)
	if len(names) > 1 {
		nst = p.bold(15, text)
		names = artwork.Lines(name, room, nst)
	}
	leading := nst.Size * 0.44
	var tags []string
	tst := p.text(10, tag)
	if h.Tagline != "" {
		tags = artwork.Lines(h.Tagline, room, tst)
	}
	total := float64(len(names))*leading + float64(len(tags))*4.6
	y := mid - total/2 + leading*0.72
	for _, l := range names {
		page.Text(l, x, y, nst.Fit(l, room))
		y += leading
	}
	y += 0.4
	for _, l := range tags {
		page.Text(l, x, y-leading+4.6, tst.Fit(l, room))
		y += 4.6
	}
	y = mid - block/2
	if label != "" {
		h.pill(page, label, sheetW-sheetSide, y+4.25, 11.5, or(h.Color2, h.Color))
		y += 11
	}
	for _, l := range rows {
		page.Text(l, sheetW-sheetSide, y+2.9, st.Fit(l, right))
		y += line
	}
	return page
}

// later is the small head of the pages after the first.
func (h Header) later(b Business, label string) *artwork.Page {
	const tall = 13.0
	p := h.paper()
	page := artwork.New(sheetW, tall)
	name := h.name(b)
	label = strings.ToUpper(or(h.Label, label))
	text := grey
	switch h.Style {
	case Band:
		h.ground(page)
		text = artwork.ReadableOn(artwork.Mix(h.Color, or(h.Color2, h.Color), 0.5))
	case Minimal:
		page.Text(name, sheetW/2, 9, centered(p.bold(10, text)).Fit(name, 120))
		return page
	default:
		page.Fill(artwork.Rect(-Bleed, -Bleed, sheetW+2*Bleed, 2+Bleed), h.Color)
	}
	page.Text(name, sheetSide, 8.3, p.bold(10, text).Fit(name, 110))
	st := p.text(8.5, text)
	st.Align = artwork.Right
	page.Text(label, sheetW-sheetSide, 8.3, st.Fit(label, 60))
	return page
}

// numbersRoom is the height of the line with the page numbers.
const numbersRoom = 9.0

// foot is the bottom of every page, with room under it for the page numbers.
func (h Header) foot(b Business) *artwork.Page {
	p := h.paper()
	st := centered(p.text(7.5, grey))
	lines := artwork.Lines(strings.Join(h.details(b, h.bottom()), "   |   "), sheetW-2*sheetSide, st)
	page := artwork.New(sheetW, 5+float64(len(lines))*3.6+numbersRoom)
	if len(lines) > 0 {
		page.Fill(artwork.Rect(sheetSide, 1, sheetW-2*sheetSide, 0.25), h.Color)
	}
	y := 5.6
	for _, l := range lines {
		l = strings.Trim(l, " |")
		page.Text(l, sheetW/2, y, st.Fit(l, sheetW-2*sheetSide))
		y += 3.6
	}
	return page
}

// behind is what is pale behind the text, nil for nothing.
func (h Header) behind(b Business) (*artwork.Page, error) {
	const w, tall = sheetW, 200.0
	page := artwork.New(w, tall)
	drawn := false
	if h.Mark == MarkName {
		name := strings.ToUpper(h.name(b))
		st := centered(h.paper().bold(60, artwork.Mix(h.Color, "#FFFFFF", 0.93)))
		lines := artwork.Lines(name, 200, st)
		y := tall/2 - float64(len(lines)-1)*12 + 7
		for _, l := range lines {
			page.Text(l, w/2, y, st.Fit(l, 200))
			y += 24
		}
		page.Turn(-35, w/2, tall/2)
		drawn = true
	}
	if len(b.Logo) > 0 && (h.Mark == MarkLogo || h.Corner) {
		pale, err := faded(b.Logo, 0.08)
		if err != nil {
			return nil, err
		}
		if h.Mark == MarkLogo {
			page.Image(pale, w/2-45, tall/2-45, 90, 90, artwork.Contain)
		}
		if h.Corner {
			page.Image(pale, w-62, tall-54, 56, 50, artwork.Contain)
		}
		drawn = true
	}
	if !drawn {
		return nil, nil
	}
	return page, page.Err()
}

// faded is a picture with only a share of its strength.
func faded(data []byte, share float64) ([]byte, error) {
	img, err := imaging.DecodeBytes(data, imaging.Limits{})
	if err != nil {
		return nil, &FieldError{"logo", "The logo can't be read. Upload it again as a PNG or JPEG"}
	}
	small := imaging.Resize(img, 700, 700, imaging.Fit)
	at := small.Bounds()
	out := image.NewNRGBA(image.Rect(0, 0, at.Dx(), at.Dy()))
	for y := range at.Dy() {
		for x := range at.Dx() {
			c := color.NRGBAModel.Convert(small.At(at.Min.X+x, at.Min.Y+y)).(color.NRGBA)
			if c.R > 245 && c.G > 245 && c.B > 245 { // the white of a logo saved without a clear background
				c.A = 0
			}
			c.A = uint8(float64(c.A)*share + 0.5)
			out.SetNRGBA(x, y, c)
		}
	}
	var b bytes.Buffer
	err = png.Encode(&b, out)
	return b.Bytes(), err
}

// parts are the drawings of a design that is clean. behind may be nil.
func (h Header) parts(b Business, label string) (head, later, foot, behind *artwork.Page, err error) {
	if logo := b.Logo; len(logo) > 0 {
		if _, err := imaging.DecodeBytes(logo, imaging.Limits{}); err != nil {
			return nil, nil, nil, nil, &FieldError{"logo", "The logo can't be read. Upload it again as a PNG or JPEG"}
		}
	}
	head, later, foot = h.head(b, label), h.later(b, label), h.foot(b)
	if behind, err = h.behind(b); err != nil {
		return
	}
	for _, p := range []*artwork.Page{head, later, foot} {
		if p.Err() != nil {
			return nil, nil, nil, nil, p.Err()
		}
	}
	return
}

// Draw is the empty paper: the first page, and the page after it. Paper
// with the head already on it is a white page with a line where the text
// starts.
func (h Header) Draw(b Business, label string) ([]*artwork.Page, error) {
	h, err := h.Clean(b)
	if err != nil {
		return nil, err
	}
	first, next := sheet(sheetW, sheetH), sheet(sheetW, sheetH)
	if h.Preprinted {
		for i := 0.0; i < 29; i++ {
			first.Fill(artwork.Rect(sheetSide+i*6, float64(h.Room), 3, 0.3), "#9CA3AF")
		}
		note := fmt.Sprintf("%d mm", h.Room)
		first.Text(note, sheetW/2, float64(h.Room)/2, centered(artwork.Style{Size: 14, Color: "#9CA3AF"}))
		return []*artwork.Page{first, next}, first.Err()
	}
	head, later, foot, behind, err := h.parts(b, label)
	if err != nil {
		return nil, err
	}
	for i, page := range []*artwork.Page{first, next} {
		if behind != nil {
			page.Place(behind, 0, behindTop)
		}
		if i == 0 {
			page.Place(head, 0, 0)
		} else if !h.FirstOnly {
			page.Place(later, 0, 0)
		}
		page.Place(foot, 0, sheetH-foot.H)
	}
	return []*artwork.Page{first, next}, first.Err()
}

const behindTop = 62.0

// DOCX is a Word file to write on the paper: the first page has the head,
// the ones after it the small one.
func (h Header) DOCX(b Business, label string) ([]byte, error) {
	h, err := h.Clean(b)
	if err != nil {
		return nil, err
	}
	pages, err := h.Draw(b, label)
	if err != nil {
		return nil, err
	}
	if h.Preprinted {
		white := sheet(sheetW, sheetH)
		return docx([]*artwork.Page{white, white}, float64(h.Room), 20, 25)
	}
	return docx(pages, h.head(b, label).H+8, 20, h.foot(b).H+3)
}

// Sheet is a header ready for a page that a browser shows and prints. Put
// CSS in its <style>, and the rest in the <body>:
//
//	<article class="lh">{{.Sheet.Behind}}{{.Sheet.Head}}<div class="lh-in">…</div>{{.Sheet.Foot}}</article>
//
// On paper the head is on the first page, the small one on those after it,
// and the foot with the page numbers on all. That needs a browser that can
// draw in the margins: Chrome, Edge, Android's and the apps built on them.
// Others print the head on the first page and the foot after the text.
type Sheet struct {
	head, later, foot, behind   string // pictures as data URIs
	headMM, laterMM, footMM     float64
	room                        int // of paper that has its own head
	numbers, later1, preprinted bool
	alt                         string
}

// Sheet draws the header for a document. label says what the document is,
// unless the design has its own.
func (h Header) Sheet(b Business, label string) (*Sheet, error) {
	h, err := h.Clean(b)
	if err != nil {
		return nil, err
	}
	s := &Sheet{numbers: !h.NoNumbers, later1: !h.FirstOnly, alt: strings.Join(append([]string{h.name(b)}, h.details(b, h.top())...), ", ")}
	if h.Preprinted {
		s.preprinted, s.room = true, h.Room
		return s, nil
	}
	head, later, foot, behind, err := h.parts(b, label)
	if err != nil {
		return nil, err
	}
	s.headMM, s.laterMM, s.footMM = head.H, later.H, foot.H
	for page, to := range map[*artwork.Page]*string{head: &s.head, later: &s.later, foot: &s.foot, behind: &s.behind} {
		if page == nil {
			continue
		}
		svg, err := page.SVG()
		if err != nil {
			return nil, err
		}
		*to = "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString(svg)
	}
	return s, nil
}

func cssText(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < ' ' || r == '<' || r == '>' {
			return ' '
		}
		return r
	}, s)
	return strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(s)
}

// CSS lays the document out on the screen and on A4 paper. code is printed
// small at the bottom left of every page, such as a document's code.
func (s *Sheet) CSS(code string) template.CSS {
	var b strings.Builder
	b.WriteString(`.lh{position:relative;isolation:isolate;padding:0!important;overflow:hidden}
.lh-head{display:block;width:100%;height:auto}.lh-behind{position:absolute;z-index:-1;left:0;right:0;top:160px;width:100%;pointer-events:none}
.lh-in{padding:28px 20px}.lh-foot{display:block;width:100%;height:auto;margin-top:12px}
@media (min-width:640px){.lh-in{padding:36px 64px 28px}}
`)
	content := `""`
	if code != "" || s.numbers {
		content = ""
		if code != "" {
			content = `"` + cssText(code) + `"`
		}
		if s.numbers {
			if content != "" {
				content += ` "     " `
			}
			content += `counter(page) " / " counter(pages)`
		}
	}
	top, bottom := 18.0, 16.0
	if !s.preprinted {
		bottom = s.footMM + 3
		if s.later1 {
			top = s.laterMM + 7
		}
	}
	b.WriteString(fmt.Sprintf(`@page{size:A4;margin:%.1fmm 0 %.1fmm;`, top, bottom))
	if s.later != "" && s.later1 {
		fmt.Fprintf(&b, `@top-center{content:"";width:210mm;height:%.1fmm;background:url(%s) 0 0/210mm %.1fmm no-repeat}`, top, s.later, s.laterMM)
	}
	fmt.Fprintf(&b, `@bottom-center{content:%s;width:210mm;height:%.1fmm;box-sizing:border-box;padding-bottom:4mm;vertical-align:bottom;text-align:center;font:8pt sans-serif;color:#6b7280;`, content, bottom)
	if s.foot != "" {
		fmt.Fprintf(&b, `background:url(%s) 0 3mm/210mm %.1fmm no-repeat`, s.foot, s.footMM)
	}
	first := 0.0
	if s.preprinted {
		first = float64(s.room)
	}
	fmt.Fprintf(&b, `}}
@page:first{margin-top:%.1fmm;@top-center{content:none}}
@media print{.lh{border:0!important;max-width:none;overflow:visible}.lh-in{padding:8mm %.0fmm 0}.lh-head{width:210mm}.lh-behind{position:fixed;top:%.0fmm;width:210mm}.lh-foot{display:none}
*{print-color-adjust:exact;-webkit-print-color-adjust:exact}}
@supports (-moz-appearance:none){@media print{.lh-foot{display:block;width:210mm}}}
`, first, sheetSide, behindTop-20)
	if s.preprinted {
		b.WriteString("@media print{.lh-in{padding-top:0}}\n")
	}
	return template.CSS(b.String()) // #nosec G203 -- numbers, drawings made here and cssText
}

func (s *Sheet) img(class, src, alt string) template.HTML {
	if src == "" {
		return ""
	}
	return template.HTML(`<img class="` + class + `" src="` + src + `" alt="` + html.EscapeString(alt) + `">`) // #nosec G203 -- drawn here, escaped
}

// Head is the head of the first page.
func (s *Sheet) Head() template.HTML { return s.img("lh-head", s.head, s.alt) }

// Behind is what is pale behind the text. It comes before the Head.
func (s *Sheet) Behind() template.HTML { return s.img("lh-behind", s.behind, "") }

// Foot is the foot as the screen shows it, under the text.
func (s *Sheet) Foot() template.HTML { return s.img("lh-foot", s.foot, "") }
