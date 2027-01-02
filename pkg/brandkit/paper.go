package brandkit

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"html"
	"net/url"
	"strconv"
	"strings"

	"github.com/hmmdlthf/golaravel/pkg/artwork"
	"github.com/hmmdlthf/golaravel/pkg/imaging"
)

// The kinds of business papers.
const (
	Card       = "card"
	Letterhead = "letterhead"
	Envelope   = "envelope"
	Signature  = "signature" // under an email
)

// PaperKinds are the kinds with a label for forms.
var PaperKinds = []Choice{
	{Card, "Business card"},
	{Letterhead, "Letterhead"},
	{Envelope, "Envelope"},
	{Signature, "Email signature"},
}

// The looks of papers.
const (
	Classic = "classic" // a line of colour, the logo beside the text
	Band    = "band"    // a wide area of colour
	Minimal = "minimal" // text only, centred, with the logo above it
)

// PaperStyles are the looks with a label for forms.
var PaperStyles = []Choice{{Classic, "Classic"}, {Band, "Colour band"}, {Minimal, "Minimal"}}

// The sizes of a business card, in millimetres.
const (
	Card85 = "85x55"
	Card90 = "90x50"
)

// CardSizes are the sizes with a label for forms.
var CardSizes = []Choice{{Card90, "90 × 50 mm"}, {Card85, "85 × 55 mm"}}

// Bleed is how far papers with colour at the edge reach over it, in
// millimetres. Pass it to artwork.PDFOptions for a print shop.
const Bleed = 3

// Paper is the design of a business paper.
type Paper struct {
	Kind  string `json:"kind"`
	Style string `json:"style"`
	Color string `json:"color"`
	Serif bool   `json:"serif,omitempty"`
	// Size is the size of a card.
	Size string `json:"size,omitempty"`
	// HideLogo writes the name without the logo.
	HideLogo bool `json:"hide_logo,omitempty"`

	// Who a card or an email signature is for.
	Person string `json:"person,omitempty"`
	Role   string `json:"role,omitempty"`
	// These replace what the business has, when they are given.
	Phone   string `json:"phone,omitempty"`
	Email   string `json:"email,omitempty"`
	Website string `json:"website,omitempty"`
	Address string `json:"address,omitempty"`
	// Tagline is a short line under the name.
	Tagline string `json:"tagline,omitempty"`
	// QR is what a card's QR code opens. Empty is no code.
	QR string `json:"qr,omitempty"`
}

// NewPaper is a design of the kind to start from.
func NewPaper(kind string, b Business) Paper {
	p := Paper{Kind: kind, Style: Classic, Color: brandColor(b)}
	if kind == Card {
		p.Size, p.QR = Card90, webAddress(b.Website)
	}
	return p
}

// Clean trims the design, fills in what has a default, and checks it. A
// problem is a *FieldError.
func (p Paper) Clean(b Business) (Paper, error) {
	if !has(PaperKinds, p.Kind) {
		return p, &FieldError{"kind", "Choose what to make"}
	}
	if p.Style = or(p.Style, Classic); !has(PaperStyles, p.Style) {
		return p, &FieldError{"style", "Choose one of the looks"}
	}
	if p.Kind == Card {
		if p.Size = or(p.Size, Card90); !has(CardSizes, p.Size) {
			return p, &FieldError{"size", "Choose one of the sizes"}
		}
	} else {
		p.Size, p.QR = "", ""
	}
	if err := cleanColor("color", &p.Color, brandColor(b)); err != nil {
		return p, err
	}
	if err := cleanText([]field{{"person", &p.Person, 80}, {"role", &p.Role, 80}, {"phone", &p.Phone, 80}, {"email", &p.Email, 120},
		{"website", &p.Website, 120}, {"address", &p.Address, 240}, {"tagline", &p.Tagline, 120}}); err != nil {
		return p, err
	}
	if p.QR = strings.TrimSpace(p.QR); len(p.QR) > 300 {
		return p, &FieldError{"qr", "Keep the link under 300 letters, or phones can't scan it"}
	}
	if or(b.Name, b.LegalName) == "" {
		return p, &FieldError{"name", "Give the name of the business"}
	}
	if p.Kind == Signature && p.Person == "" {
		return p, &FieldError{"person", "Give the name of the person who writes the emails"}
	}
	return p, nil
}

func webAddress(s string) string {
	s = strings.TrimSpace(s)
	if s == "" || strings.Contains(s, "://") {
		return s
	}
	return "https://" + s
}

func bareWeb(s string) string {
	s = strings.TrimPrefix(strings.TrimPrefix(strings.TrimSpace(s), "https://"), "http://")
	return strings.TrimSuffix(s, "/")
}

// merged is the business with what the paper replaces.
func (p Paper) merged(b Business) Business {
	b.Name = or(b.Name, b.LegalName)
	b.Phone, b.Email = or(p.Phone, b.Phone), or(p.Email, b.Email)
	b.Website, b.Address = bareWeb(or(p.Website, b.Website)), or(p.Address, b.Address)
	if p.HideLogo {
		b.Logo, b.LogoURL = nil, ""
	}
	return b
}

func oneLine(s string) string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if l = strings.Trim(strings.TrimSpace(l), ","); l != "" {
			out = append(out, l)
		}
	}
	return strings.Join(out, ", ")
}

func joined(sep string, v ...string) string {
	var out []string
	for _, s := range v {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return strings.Join(out, sep)
}

// registration is the line the law asks for on letters in many countries:
// the registered name with its number.
func registration(b Business) string {
	no, tax := "", ""
	if b.CompanyNo != "" {
		no = "Reg. No. " + b.CompanyNo
	}
	if b.TaxNo != "" {
		tax = "Tax No. " + b.TaxNo
	}
	legal := b.Legal()
	if no == "" && tax == "" && legal == b.Name {
		return ""
	}
	return joined("   |   ", legal, no, tax)
}

const (
	dark = "#1F2937"
	grey = "#6B7280"
)

// Draw is the paper's pages in their real size: a card has a front and a
// back. An email signature isn't printed; see SignatureHTML.
func (p Paper) Draw(b Business) ([]*artwork.Page, error) {
	p, err := p.Clean(b)
	if err != nil {
		return nil, err
	}
	b = p.merged(b)
	if len(b.Logo) > 0 {
		if _, err := imaging.DecodeBytes(b.Logo, imaging.Limits{}); err != nil {
			return nil, &FieldError{"logo", "The logo can't be read. Upload it again as a PNG or JPEG"}
		}
	}
	var pages []*artwork.Page
	switch p.Kind {
	case Card:
		pages = []*artwork.Page{p.cardFront(b), p.cardBack(b)}
	case Letterhead:
		pages = []*artwork.Page{p.letterhead(b)}
	case Envelope:
		pages = []*artwork.Page{p.envelope(b)}
	default:
		return nil, errors.New("brandkit: an email signature is not drawn, see SignatureHTML")
	}
	for _, page := range pages {
		if page.Err() != nil {
			return nil, page.Err()
		}
	}
	return pages, nil
}

func (p Paper) text(size float64, color string) artwork.Style {
	return artwork.Style{Size: size, Color: color, Serif: p.Serif}
}

func (p Paper) bold(size float64, color string) artwork.Style {
	s := p.text(size, color)
	s.Bold = true
	return s
}

func centered(s artwork.Style) artwork.Style { s.Align = artwork.Center; return s }

// sheet is a white page; the white and colours at the edge reach over it.
func sheet(w, h float64) *artwork.Page {
	page := artwork.New(w, h)
	page.Fill(artwork.Rect(-Bleed, -Bleed, w+2*Bleed, h+2*Bleed), "#FFFFFF")
	return page
}

// logoSize is how large the logo is inside a box: it keeps its shape.
func logoSize(logo []byte, w, h float64) (float64, float64) {
	img, err := imaging.DecodeBytes(logo, imaging.Limits{})
	if err != nil || img.Bounds().Empty() {
		return w, h
	}
	iw, ih := float64(img.Bounds().Dx()), float64(img.Bounds().Dy())
	k := min(w/iw, h/ih)
	return iw * k, ih * k
}

// plate puts the logo on white, so that it shows on any colour.
func plate(page *artwork.Page, logo []byte, x, y, side float64) {
	page.Fill(artwork.Rect(x, y, side, side, side*0.14), "#FFFFFF")
	page.Image(logo, x+side*0.12, y+side*0.12, side*0.76, side*0.76, artwork.Contain)
}

func (p Paper) cardFront(b Business) *artwork.Page {
	w, h := 90.0, 50.0
	if p.Size == Card85 {
		w, h = 85, 55
	}
	page := sheet(w, h)
	contact := []string{b.Phone, b.Email, b.Website, oneLine(b.Address)}
	title, under := or(p.Person, b.Name), p.Role
	if p.Person == "" {
		under = p.Tagline
	}
	if p.Style == Minimal {
		y := 13.0
		if len(b.Logo) > 0 {
			page.Image(b.Logo, w/2-12, 5, 24, 9, artwork.Contain)
			y = 20.5
		}
		page.Text(title, w/2, y, centered(p.bold(13, dark)).Fit(title, w-14))
		y += 4.6
		page.Text(under, w/2, y, centered(p.text(8, p.Color)).Fit(under, w-14))
		page.Fill(artwork.Rect(w/2-5, y+2.4, 10, 0.4), p.Color)
		y += 7.4
		for _, l := range []string{joined("   |   ", b.Phone, b.Email), b.Website, oneLine(b.Address)} {
			if l != "" {
				y = page.Paragraph(l, w/2, y, w-14, centered(p.text(7, dark)))
			}
		}
		return page
	}

	left, right := 7.0, w-7
	titleColor, underColor := dark, p.Color
	y := 0.0
	if p.Style == Band {
		page.Fill(artwork.Rect(-Bleed, -Bleed, w+2*Bleed, h*0.42+Bleed), p.Color)
		on := artwork.ReadableOn(p.Color)
		titleColor, underColor = on, on
		x := left
		if len(b.Logo) > 0 {
			plate(page, b.Logo, w-7-13, h*0.21-6.5, 13)
			right = w - 23
		}
		page.Text(title, x, h*0.21+0.6, p.bold(14, titleColor).Fit(title, right-x))
		page.Text(under, x, h*0.21+5.6, p.text(8.5, underColor).Fit(under, right-x))
		y = h*0.42 + 7.5
		right = w - 7
	} else {
		page.Fill(artwork.Rect(-Bleed, -Bleed, 2.5+Bleed, h+2*Bleed), p.Color)
		if len(b.Logo) > 0 {
			lw, lh := logoSize(b.Logo, 26, 13)
			page.Image(b.Logo, w-7-lw, 6, lw, lh, artwork.Contain)
			right = w - 7 - lw - 3
		}
		page.Text(title, left, 12, p.bold(14, titleColor).Fit(title, right-left))
		page.Text(under, left, 17, p.text(8.5, underColor).Fit(under, right-left))
		right = w - 7
		y = h - 24
	}
	if p.QR != "" {
		const side = 18
		page.QR(p.QR, w-5-side, h-4-side, side, "#000000", "#FFFFFF")
		right = w - 5 - side - 2
	}
	st := p.text(7.5, dark)
	for _, l := range contact {
		if l == "" {
			continue
		}
		page.Fill(artwork.Ellipse(left+0.7, y-0.95, 0.7, 0.7), p.Color)
		y = page.Paragraph(l, left+3.4, y, right-left-3.4, st) + 0.4
	}
	return page
}

func (p Paper) cardBack(b Business) *artwork.Page {
	w, h := 90.0, 50.0
	if p.Size == Card85 {
		w, h = 85, 55
	}
	page := sheet(w, h)
	name, line := dark, p.Color
	if p.Style != Minimal {
		page.Fill(artwork.Rect(-Bleed, -Bleed, w+2*Bleed, h+2*Bleed), p.Color)
		name = artwork.ReadableOn(p.Color)
		line = name
	}
	y := h/2 + 2
	if len(b.Logo) > 0 {
		if p.Style == Minimal {
			page.Image(b.Logo, w/2-20, h/2-15, 40, 17, artwork.Contain)
		} else {
			plate(page, b.Logo, w/2-9, h/2-16, 18)
		}
		y = h/2 + 10
	}
	page.Text(b.Name, w/2, y, centered(p.bold(17, name)).Fit(b.Name, w-16))
	page.Text(p.Tagline, w/2, y+6, centered(p.text(8.5, line)).Fit(p.Tagline, w-40))
	if p.Style == Minimal && p.QR != "" { // the front has no room for it
		page.QR(p.QR, w-3-17, h-3-17, 17, "#000000", "#FFFFFF")
	}
	return page
}

func (p Paper) letterhead(b Business) *artwork.Page {
	const w, h, side = 210.0, 297.0, 20.0
	page := sheet(w, h)
	x := side
	switch p.Style {
	case Minimal:
		y := 21.0
		if len(b.Logo) > 0 {
			page.Image(b.Logo, w/2-25, 9, 50, 16, artwork.Contain)
			y = 33
		}
		page.Text(b.Name, w/2, y, centered(p.bold(17, dark)).Fit(b.Name, w-2*side))
		page.Text(p.Tagline, w/2, y+5.5, centered(p.text(9, p.Color)).Fit(p.Tagline, w-2*side))
	case Band:
		page.Fill(artwork.Rect(-Bleed, -Bleed, w+2*Bleed, 34+Bleed), p.Color)
		on := artwork.ReadableOn(p.Color)
		if len(b.Logo) > 0 {
			plate(page, b.Logo, x, 7, 20)
			x += 26
		}
		p.nameBeside(page, b, x, 17, w-side-x-62, on, on)
		p.contactRight(page, b, w-side, on)
	default:
		page.Fill(artwork.Rect(-Bleed, -Bleed, w+2*Bleed, 4+Bleed), p.Color)
		if len(b.Logo) > 0 {
			lw, _ := logoSize(b.Logo, 40, 19)
			page.Image(b.Logo, x, 11, lw, 19, artwork.Contain)
			x += lw + 5
		}
		p.nameBeside(page, b, x, 20, w-side-x-62, dark, p.Color)
		p.contactRight(page, b, w-side, dark)
		page.Fill(artwork.Rect(side, 36, w-2*side, 0.35), p.Color)
	}
	// the foot
	page.Fill(artwork.Rect(side, h-20, w-2*side, 0.25), p.Color)
	y := h - 15.0
	small := centered(p.text(7.5, grey))
	if p.Style == Minimal {
		if l := joined("   |   ", b.Phone, b.Email, b.Website, oneLine(b.Address)); l != "" {
			y = page.Paragraph(l, w/2, y, w-2*side, small)
		}
	}
	page.Paragraph(registration(b), w/2, y, w-2*side, small)
	return page
}

func (p Paper) nameBeside(page *artwork.Page, b Business, x, y, width float64, name, tag string) {
	st := p.bold(18, name)
	if lines := artwork.Lines(b.Name, width, st); len(lines) > 1 {
		st = p.bold(14, name)
		y -= 2.5
	}
	y = page.Paragraph(b.Name, x, y, width, st)
	if p.Tagline != "" {
		page.Paragraph(p.Tagline, x, y-st.Size*0.1, width, p.text(9, tag))
	}
}

func (p Paper) contactRight(page *artwork.Page, b Business, x float64, color string) {
	st := p.text(8, color)
	st.Align = artwork.Right
	var lines []string
	for _, l := range []string{b.Phone, b.Email, b.Website} {
		if l != "" {
			lines = append(lines, l)
		}
	}
	lines = append(lines, artwork.Lines(b.Address, 58, st)...)
	y := 20.5 - float64(len(lines)-1)*3.9/2
	for _, l := range lines {
		page.Text(l, x, y, st.Fit(l, 60))
		y += 3.9
	}
}

func (p Paper) envelope(b Business) *artwork.Page {
	const w, h = 220.0, 110.0 // DL
	page := sheet(w, h)
	x, y := 12.0, 16.0
	name, tag := dark, grey
	if p.Style == Band {
		page.Fill(artwork.Rect(-Bleed, h-8, w+2*Bleed, 8+Bleed), p.Color)
	} else if p.Style == Classic {
		page.Fill(artwork.Rect(-Bleed, -Bleed, 4+Bleed, h+2*Bleed), p.Color)
	}
	if len(b.Logo) > 0 {
		lw, _ := logoSize(b.Logo, 26, 15)
		page.Image(b.Logo, x, 9, lw, 15, artwork.Contain)
		x += lw + 4
	}
	y = page.Paragraph(b.Name, x, y, 90, p.bold(12, name))
	for _, l := range []string{b.Address, joined("   |   ", b.Phone, b.Website)} {
		if l != "" {
			y = page.Paragraph(l, x, y-0.6, 90, p.text(8, tag))
		}
	}
	return page
}

// CardSheet puts as many of the same card on A4 as fit, with marks to cut
// along, for printing at home. The second page is the back, in the right
// place for printing on both sides along the long edge.
func CardSheet(front, back *artwork.Page) []*artwork.Page {
	const w, h = 210.0, 297.0
	cols, rows := int((w-10)/front.W), int((h-10)/front.H)
	left, top := (w-float64(cols)*front.W)/2, (h-float64(rows)*front.H)/2
	var out []*artwork.Page
	for _, card := range []*artwork.Page{front, back} {
		if card == nil {
			continue
		}
		page := artwork.New(w, h)
		page.Fill(artwork.Rect(0, 0, w, h), "#FFFFFF")
		for r := range rows {
			for c := range cols {
				page.PlaceCut(card, left+float64(c)*card.W, top+float64(r)*card.H)
			}
		}
		aw, ah := float64(cols)*card.W, float64(rows)*card.H
		for c := range cols + 1 {
			x := left + float64(c)*card.W - 0.05
			page.Fill(artwork.Rect(x, top-4, 0.1, 3), "#000000")
			page.Fill(artwork.Rect(x, top+ah+1, 0.1, 3), "#000000")
		}
		for r := range rows + 1 {
			y := top + float64(r)*card.H - 0.05
			page.Fill(artwork.Rect(left-4, y, 3, 0.1), "#000000")
			page.Fill(artwork.Rect(left+aw+1, y, 3, 0.1), "#000000")
		}
		out = append(out, page)
	}
	return out
}

// LetterheadDOCX is a Word file to write letters in: the letterhead sits
// behind the text of every page.
func LetterheadDOCX(page *artwork.Page) ([]byte, error) {
	return docx([]*artwork.Page{page}, 48, 20, 28)
}

// docx is a Word file with pages[0] behind the text of every page, or of the
// first one when there is a second for the rest.
func docx(pages []*artwork.Page, top, side, bottom float64) ([]byte, error) {
	page := pages[0]
	const emu = 36000 // per mm
	twip := func(mm float64) int { return int(mm*1440/25.4 + 0.5) }
	w, h := int(page.W*emu), int(page.H*emu)
	head := `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n"
	const ns = ` xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main" xmlns:r="http://schemas.openxmlformats.org/officeDocument/2006/relationships"`
	const rel = "http://schemas.openxmlformats.org/officeDocument/2006/relationships/"
	types, rels, refs, title := "", "", "", ""
	var files []struct{ name, body string }
	add := func(name, body string) { files = append(files, struct{ name, body string }{name, body}) }
	for i, p := range pages {
		picture, err := p.PNG(220)
		if err != nil {
			return nil, err
		}
		n, no, kind := i+1, "", "default"
		if i > 0 {
			no = strconv.Itoa(n)
		}
		if len(pages) > 1 && i == 0 {
			kind, title = "first", "<w:titlePg/>"
		}
		types += fmt.Sprintf(`<Override PartName="/word/header%d.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.header+xml"/>`, n)
		rels += fmt.Sprintf(`<Relationship Id="rId%d" Type="%sheader" Target="header%d.xml"/>`, n, rel, n)
		refs += fmt.Sprintf(`<w:headerReference w:type="%s" r:id="rId%d"/>`, kind, n)
		add(fmt.Sprintf("word/_rels/header%d.xml.rels", n), head+`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="`+rel+fmt.Sprintf(`image" Target="media/letterhead%s.png"/></Relationships>`, no))
		add(fmt.Sprintf("word/header%d.xml", n), head+fmt.Sprintf(`<w:hdr%s xmlns:wp="http://schemas.openxmlformats.org/drawingml/2006/wordprocessingDrawing" xmlns:a="http://schemas.openxmlformats.org/drawingml/2006/main" xmlns:pic="http://schemas.openxmlformats.org/drawingml/2006/picture"><w:p><w:r><w:drawing><wp:anchor distT="0" distB="0" distL="0" distR="0" simplePos="0" relativeHeight="0" behindDoc="1" locked="1" layoutInCell="1" allowOverlap="1"><wp:simplePos x="0" y="0"/><wp:positionH relativeFrom="page"><wp:posOffset>0</wp:posOffset></wp:positionH><wp:positionV relativeFrom="page"><wp:posOffset>0</wp:posOffset></wp:positionV><wp:extent cx="%d" cy="%d"/><wp:wrapNone/><wp:docPr id="1" name="Letterhead"/><a:graphic><a:graphicData uri="http://schemas.openxmlformats.org/drawingml/2006/picture"><pic:pic><pic:nvPicPr><pic:cNvPr id="1" name="Letterhead"/><pic:cNvPicPr/></pic:nvPicPr><pic:blipFill><a:blip r:embed="rId1"/><a:stretch><a:fillRect/></a:stretch></pic:blipFill><pic:spPr><a:xfrm><a:off x="0" y="0"/><a:ext cx="%d" cy="%d"/></a:xfrm><a:prstGeom prst="rect"><a:avLst/></a:prstGeom></pic:spPr></pic:pic></a:graphicData></a:graphic></wp:anchor></w:drawing></w:r></w:p></w:hdr>`, ns, w, h, w, h))
		add(fmt.Sprintf("word/media/letterhead%s.png", no), string(picture))
	}
	add("[Content_Types].xml", head+`<Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"><Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/><Default Extension="png" ContentType="image/png"/><Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/>`+types+`</Types>`)
	add("_rels/.rels", head+`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"><Relationship Id="rId1" Type="`+rel+`officeDocument" Target="word/document.xml"/></Relationships>`)
	add("word/_rels/document.xml.rels", head+`<Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">`+rels+`</Relationships>`)
	add("word/document.xml", head+fmt.Sprintf(`<w:document%s><w:body><w:p/><w:sectPr>%s<w:pgSz w:w="%d" w:h="%d"/><w:pgMar w:top="%d" w:right="%d" w:bottom="%d" w:left="%d" w:header="0" w:footer="0" w:gutter="0"/>%s</w:sectPr></w:body></w:document>`,
		ns, refs, twip(page.W), twip(page.H), twip(top), twip(side), twip(bottom), twip(side), title))
	files = append(files[len(pages)*3:], files[:len(pages)*3]...) // the types first, as Word writes them
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for _, f := range files {
		w, err := z.Create(f.name)
		if err != nil {
			return nil, err
		}
		if _, err := w.Write([]byte(f.body)); err != nil {
			return nil, err
		}
	}
	err := z.Close()
	return b.Bytes(), err
}

// SignatureHTML is the signature to paste into an email program: a table
// with its styles inside, as email programs need. The logo is shown from
// Business.LogoURL.
func (p Paper) SignatureHTML(b Business) (string, error) {
	p, err := p.Clean(b)
	if err != nil {
		return "", err
	}
	b = p.merged(b)
	e := html.EscapeString
	link := func(href, text string) string {
		return `<a href="` + e(href) + `" style="color:` + dark + `;text-decoration:none">` + e(text) + `</a>`
	}
	font := "Arial,Helvetica,sans-serif"
	if p.Serif {
		font = "Georgia,'Times New Roman',serif"
	}
	var s strings.Builder
	align := ""
	if p.Style == Minimal {
		align = ";text-align:center"
	}
	fmt.Fprintf(&s, `<table cellpadding="0" cellspacing="0" border="0" style="font-family:%s;font-size:13px;line-height:1.5;color:%s"><tr>`, font, dark)
	if u, err := url.Parse(b.LogoURL); err == nil && (u.Scheme == "https" || u.Scheme == "http") {
		img := `<img src="` + e(b.LogoURL) + `" alt="` + e(b.Name) + `" width="72" style="display:inline-block;width:72px;height:auto;border:0">`
		if p.Style == Minimal {
			fmt.Fprintf(&s, `<td style="padding:0 0 8px;text-align:center">%s</td></tr><tr>`, img)
		} else {
			fmt.Fprintf(&s, `<td style="padding:4px 16px 4px 0;vertical-align:middle">%s</td>`, img)
		}
	}
	line := "border-left:3px solid " + p.Color + ";padding:2px 0 2px 16px"
	switch p.Style {
	case Band:
		line = "background:" + p.Color + ";color:" + artwork.ReadableOn(p.Color) + ";padding:12px 18px;border-radius:6px"
	case Minimal:
		line = "border-top:1px solid " + p.Color + ";padding:8px 0 0"
	}
	fmt.Fprintf(&s, `<td style="%s%s"><strong style="font-size:16px">%s</strong><br>%s`, line, align, e(p.Person), e(joined(", ", p.Role, b.Name)))
	var parts []string
	if b.Phone != "" {
		parts = append(parts, link("tel:"+strings.Join(strings.FieldsFunc(b.Phone, func(r rune) bool { return !strings.ContainsRune("+0123456789", r) }), ""), b.Phone))
	}
	if b.Email != "" {
		parts = append(parts, link("mailto:"+b.Email, b.Email))
	}
	if b.Website != "" {
		parts = append(parts, link(webAddress(b.Website), b.Website))
	}
	if len(parts) > 0 {
		s.WriteString("<br>" + strings.Join(parts, " &nbsp;|&nbsp; "))
	}
	for _, l := range []string{oneLine(b.Address), p.Tagline} {
		if l != "" {
			s.WriteString("<br>" + e(l))
		}
	}
	s.WriteString("</td></tr></table>")
	out := s.String()
	if p.Style == Band { // links in the band take its text colour
		out = strings.ReplaceAll(out, "color:"+dark+";text-decoration", "color:"+artwork.ReadableOn(p.Color)+";text-decoration")
	}
	return out, nil
}
