package brandkit

import (
	"fmt"
	"math"
	"strings"

	"github.com/hmmdlthf/golaravel/pkg/ai/photoprompt"
	"github.com/hmmdlthf/golaravel/pkg/artwork"
	"github.com/hmmdlthf/golaravel/pkg/imaging"
)

// The sizes of an Ad.
const (
	A5     = "a5"
	A4     = "a4"
	A3     = "a3"
	Square = "square"
	Tall   = "tall"
	Story  = "story"
	// The large ones have the Width and Height of the Ad.
	Banner    = "banner"
	RollUp    = "rollup"
	Billboard = "billboard"
)

// AdSizes are the sizes with a label for forms.
var AdSizes = []Choice{
	{A5, "Leaflet, A5"}, {A4, "Leaflet or poster, A4"}, {A3, "Poster, A3"},
	{Square, "Online post, square"}, {Tall, "Online post, tall"}, {Story, "Story or WhatsApp status"},
	{Banner, "Banner"}, {RollUp, "Roll-up stand"}, {Billboard, "Billboard"},
}

// The looks of an Ad.
const (
	PhotoAd = "photo" // the photo fills the upper part
	BoldAd  = "bold"  // everything on colour, the photo on a card
	CleanAd = "clean" // white and centred
)

// AdStyles are the looks with a label for forms.
var AdStyles = []Choice{{PhotoAd, "Large photo"}, {BoldAd, "Bold colour"}, {CleanAd, "Clean and white"}}

// postDPI makes the PNG of an online post exactly 1080 pixels wide.
const postDPI = 254

// Printed reports whether the size is for paper. Others are for screens.
func Printed(size string) bool { return size == A5 || size == A4 || size == A3 || Large(size) }

// Large reports whether the size is typed in: a banner, a roll-up stand or
// a billboard.
func Large(size string) bool { return size == Banner || size == RollUp || size == Billboard }

// The limits of large sizes, in centimetres.
const (
	MinLarge = 30
	MaxLarge = 3000
)

// LargeSize is the usual width and height of a large size in centimetres.
func LargeSize(size string) (w, h int) {
	switch size {
	case RollUp:
		return 85, 200
	case Billboard:
		return 610, 305 // 20 × 10 feet
	}
	return 180, 90 // 6 × 3 feet
}

// AdDPI is what to save the PNG of a size with.
func AdDPI(size string) float64 {
	if Large(size) {
		return 0 // depends on the design: use PreviewPNG
	}
	if Printed(size) {
		return 150
	}
	return postDPI
}

func adSize(size string) (w, h float64) {
	switch size {
	case A4:
		return 210, 297
	case A3:
		return 297, 420
	case Square:
		return 108, 108
	case Tall:
		return 108, 135
	case Story:
		return 108, 192
	}
	return 148, 210
}

// Item is what an Ad sells, as the app knows it now.
type Item struct {
	Name string
	// Price is written as it should be read, such as "Rs. 1,250".
	Price string
	// OldPrice is struck through beside Price. Optional.
	OldPrice string
	// Photo is a JPEG, PNG or WebP picture.
	Photo []byte
	// Link is the item's page, for the QR code. Optional.
	Link string
	// Text is a sentence about it, for an ad without a text of its own.
	Text string
	// Description helps an AI to picture it. It isn't printed.
	Description string
	// Code is what customers type or say to get an offer. It takes the
	// place of an empty Ad.Action.
	Code string
	// Terms are the conditions of an offer, such as "Until 31 December".
	// They are always printed.
	Terms string
}

// Ad is the design of a leaflet, poster or online post for one item.
type Ad struct {
	Size string `json:"size"`
	// Width and Height of a large size in centimetres. 0 is the usual one.
	Width  int `json:"width,omitempty"`
	Height int `json:"height,omitempty"`

	Style string `json:"style"`
	Color string `json:"color"`
	Serif bool   `json:"serif,omitempty"`

	// Headline is the large words. Empty is the item's name.
	Headline string `json:"headline,omitempty"`
	// Text is a sentence or two under them.
	Text string `json:"text,omitempty"`
	// Action is what to do now, such as "Order today".
	Action string `json:"action,omitempty"`
	// Price replaces the item's price, which otherwise is always the
	// current one.
	Price string `json:"price,omitempty"`

	HidePrice bool `json:"hide_price,omitempty"`
	HideLogo  bool `json:"hide_logo,omitempty"`
	// HideQR leaves the QR code out of a printed size. Online posts never
	// have one: people see them on the phone they would scan it with.
	HideQR bool `json:"hide_qr,omitempty"`
	// WholePhoto shows all of the photo instead of filling its place.
	WholePhoto bool `json:"whole_photo,omitempty"`
}

// NewAd is a design to start from.
func NewAd(b Business) Ad { return Ad{Size: A5, Style: PhotoAd, Color: brandColor(b)} }

// Clean trims the design, fills in what has a default, and checks it. A
// problem is a *FieldError.
func (a Ad) Clean(b Business) (Ad, error) {
	if a.Size = or(a.Size, A5); !has(AdSizes, a.Size) {
		return a, &FieldError{"size", "Choose one of the sizes"}
	}
	if a.Style = or(a.Style, PhotoAd); !has(AdStyles, a.Style) {
		return a, &FieldError{"style", "Choose one of the looks"}
	}
	if err := cleanColor("color", &a.Color, brandColor(b)); err != nil {
		return a, err
	}
	if !Large(a.Size) {
		a.Width, a.Height = 0, 0
	} else {
		w, h := LargeSize(a.Size)
		if a.Width == 0 {
			a.Width = w
		}
		if a.Height == 0 {
			a.Height = h
		}
		for _, side := range []struct {
			name string
			cm   int
		}{{"width", a.Width}, {"height", a.Height}} {
			if side.cm < MinLarge || side.cm > MaxLarge {
				return a, &FieldError{side.name, fmt.Sprintf("From %d to %d centimetres", MinLarge, MaxLarge)}
			}
		}
		if a.Width > 6*a.Height || a.Height > 4*a.Width {
			return a, &FieldError{"height", "Too narrow for a design. Check the width and the height"}
		}
	}
	return a, cleanText([]field{{"headline", &a.Headline, 80}, {"text", &a.Text, 240}, {"action", &a.Action, 40}, {"price", &a.Price, 40}})
}

// PriceOf is the price the ad shows for it, "" when it shows none.
func (a Ad) PriceOf(it Item) string {
	if a.HidePrice {
		return ""
	}
	return or(strings.TrimSpace(a.Price), strings.TrimSpace(it.Price))
}

// Scale is how many times larger the ad is than its page: 10 when a side
// is over 5 metres, which a PDF can't hold. Print shops expect that.
func (a Ad) Scale() int {
	if Large(a.Size) && max(a.Width, a.Height) > 500 {
		return 10
	}
	return 1
}

// size is the page in millimetres. a is clean.
func (a Ad) size() (w, h float64) {
	if Large(a.Size) {
		k := 10 / float64(a.Scale())
		return float64(a.Width) * k, float64(a.Height) * k
	}
	return adSize(a.Size)
}

// Draw is the ad in its real size, or a tenth of it (see Scale). Printed
// sizes reach Bleed over the edge.
func (a Ad) Draw(b Business, it Item) (*artwork.Page, error) {
	d, err := a.draw(b, it)
	if err != nil {
		return nil, err
	}
	return d.page, d.page.Err()
}

// textOf is the item's own text for an ad without one. A billboard has none:
// nobody has the time to read it.
func (a Ad) textOf(it Item) string {
	if a.Text == "" && a.Size != Billboard {
		return strings.TrimSpace(it.Text)
	}
	return a.Text
}

// maxPassing is how many words somebody driving past can read.
const maxPassing = 7

// Advice is what would make the ad work better: fewer words where people
// pass quickly, and a larger photo where it would look soft.
func (a Ad) Advice(b Business, it Item) ([]string, error) {
	d, err := a.draw(b, it)
	if err != nil {
		return nil, err
	}
	var out []string
	big, _ := d.headline()
	if n := len(strings.Fields(big + " " + d.Text)); d.Size == Billboard && n > maxPassing {
		out = append(out, fmt.Sprintf("Use at most %d words in the headline and the text: people drive past in a few seconds. It has %d now", maxPassing, n))
	}
	// what the eye can tell apart from where people stand
	need := map[string]float64{A5: 150, A4: 120, A3: 80, Banner: 30, RollUp: 50, Billboard: 9}[d.Size]
	if d.dpi > 0 && d.dpi < need {
		out = append(out, fmt.Sprintf("The photo is too small for this size and will look soft. Use one that is about %.1f times as wide", math.Ceil(need/d.dpi*10)/10))
	}
	return out, nil
}

func (a Ad) draw(b Business, it Item) (*adDrawing, error) {
	a, err := a.Clean(b)
	if err != nil {
		return nil, err
	}
	if len(it.Photo) == 0 {
		return nil, &FieldError{"picture", "Add a photo to the product first, or upload a picture here"}
	}
	if _, err := imaging.DecodeBytes(it.Photo, imaging.Limits{}); err != nil {
		return nil, &FieldError{"picture", "The picture can't be read. Use a PNG or JPEG"}
	}
	for _, s := range []string{it.Name, a.PriceOf(it), it.OldPrice, it.Code, it.Terms, it.Text} {
		if !artwork.Drawable(s) {
			return nil, &FieldError{"headline", "The product's name, price or text has a sign that can't be printed, such as an emoji"}
		}
	}
	b.Name = or(b.Name, b.LegalName)
	if a.HideLogo || !readable(b.Logo) {
		b.Logo = nil
	}
	if a.Action == "" && it.Code != "" {
		a.Action = "Code: " + it.Code
	}
	a.Text = a.textOf(it)
	d := &adDrawing{Ad: a, b: b, it: it}
	d.w, d.h = a.size()
	// the unit is 1 on A5; every size and distance follows it
	d.u = min(d.w/148, d.h/175)
	if a.Size == Story { // read on a phone, with room to spare
		d.u *= 1.15
	}
	d.margin = 10 * d.u
	if a.Size == Story { // the app's own buttons cover the top and the bottom
		d.top, d.bottom = d.h*0.12, d.h*0.12
	}
	if a.Size == RollUp { // the foot of the stand is on the floor
		d.bottom = d.h * 0.05
	}
	d.page = sheet(d.w, d.h)
	if d.w > d.h*1.15 {
		d.wide()
		return d, nil
	}
	switch a.Style {
	case BoldAd:
		d.bold()
	case CleanAd:
		d.clean()
	default:
		d.photo()
	}
	return d, nil
}

func readable(logo []byte) bool {
	if len(logo) == 0 {
		return false
	}
	_, err := imaging.DecodeBytes(logo, imaging.Limits{})
	return err == nil
}

const mm = 25.4 / 72 // of a point

type adDrawing struct {
	Ad
	b           Business
	it          Item
	page        *artwork.Page
	w, h, u     float64
	margin      float64
	top, bottom float64
	dpi         float64 // of the photo in the real size
}

// picture draws the photo and notes how sharp it will be.
func (d *adDrawing) picture(x, y, w, h float64) {
	d.page.Image(d.it.Photo, x, y, w, h, d.fit())
	if img, err := imaging.DecodeBytes(d.it.Photo, imaging.Limits{}); err == nil && w > 0 && h > 0 {
		sw, sh := float64(img.Bounds().Dx()), float64(img.Bounds().Dy())
		k := max(w/sw, h/sh)
		if d.WholePhoto {
			k = min(w/sw, h/sh)
		}
		d.dpi = 25.4 / (k * float64(d.Scale()))
	}
}

// terms are the conditions of an offer.
func (d *adDrawing) terms(color string, width float64) words {
	w := d.block(d.it.Terms, d.style(9.5, color, false), width, 2, 0)
	if len(w.lines) > 0 {
		w.gap = 1 * d.u
	}
	return w
}

// words is a block of text that knows its height.
type words struct {
	lines []string
	st    artwork.Style
	gap   float64 // under it
}

func (d *adDrawing) style(size float64, color string, bold bool) artwork.Style {
	return artwork.Style{Size: size * d.u, Color: color, Bold: bold, Serif: d.Serif, Leading: 1.22}
}

// block breaks text to at most rows lines, making it smaller when needed.
func (d *adDrawing) block(text string, st artwork.Style, width float64, rows int, gap float64) words {
	if text == "" {
		return words{}
	}
	least := st.Size * 0.5
	lines := artwork.Lines(text, width, st)
	for (len(lines) > rows || tooWide(lines, width, st)) && st.Size > least {
		st.Size *= 0.95
		lines = artwork.Lines(text, width, st)
	}
	if tooWide(lines, width, st) { // one very long word
		for _, l := range lines {
			st = st.Fit(l, width)
		}
	}
	return words{lines, st, gap * d.u}
}

func tooWide(lines []string, width float64, st artwork.Style) bool {
	for _, l := range lines {
		if artwork.Width(l, st) > width+0.01 {
			return true
		}
	}
	return false
}

func (w words) step() float64 { return w.st.Size * mm * w.st.Leading }

func (w words) height() float64 {
	if len(w.lines) == 0 {
		return 0
	}
	return float64(len(w.lines))*w.step() + w.gap
}

// draw puts the block's top at y and returns where the next one starts.
func (w words) draw(page *artwork.Page, x, y float64) float64 {
	for i, l := range w.lines {
		page.Text(l, x, y+float64(i)*w.step()+w.st.Size*mm*0.98, w.st)
	}
	return y + w.height()
}

func height(list ...words) float64 {
	h := 0.0
	for _, w := range list {
		h += w.height()
	}
	return h
}

// headline is the large words and, when they aren't the item's name, the
// name for a smaller line.
func (d *adDrawing) headline() (big, name string) {
	name = strings.TrimSpace(d.it.Name)
	if d.Headline == "" || strings.EqualFold(d.Headline, name) {
		return or(d.Headline, name), ""
	}
	return d.Headline, name
}

// contact is the line at the bottom. It names the business where no logo
// does; the clean look has the name at the top.
func (d *adDrawing) contact() string {
	name := d.b.Name
	if len(d.b.Logo) > 0 || d.Style == CleanAd {
		name = ""
	}
	return joined("   |   ", name, d.b.Phone, bareWeb(d.b.Website))
}

func (d *adDrawing) qr() string {
	if d.HideQR || !Printed(d.Size) || d.Size == Billboard || len(d.it.Link) > 300 { // nobody scans while driving
		return ""
	}
	return webAddress(d.it.Link)
}

func (d *adDrawing) fit() artwork.FitMode {
	if d.WholePhoto {
		return artwork.Contain
	}
	return artwork.Cover
}

// price draws the price with the old one struck through beside it, its top
// at y. x is its left end, or its middle when centred. It returns its height.
func (d *adDrawing) price(x, y, width float64, color, soft string, center bool, draw bool) float64 {
	now := d.PriceOf(d.it)
	if now == "" {
		return 0
	}
	st := d.style(d.priceSize(), color, true)
	old := ""
	if d.Price == "" && d.it.OldPrice != "" {
		old = d.it.OldPrice
	}
	small, gap := d.style(15, soft, false), 4*d.u
	total := func() float64 {
		w := artwork.Width(now, st)
		if old != "" {
			w += gap + artwork.Width(old, small)
		}
		return w
	}
	if t := total(); t > width {
		st.Size, small.Size, gap = st.Size*width/t, small.Size*width/t, gap*width/t
	}
	h := st.Size * mm * 1.2
	if !draw {
		return h
	}
	if center {
		x -= total() / 2
	}
	base := y + st.Size*mm*0.95
	d.page.Text(now, x, base, st)
	if old != "" {
		x += artwork.Width(now, st) + gap
		d.page.Text(old, x, base, small)
		d.page.Fill(artwork.Rect(x-0.6*d.u, base-small.Size*mm*0.33, artwork.Width(old, small)+1.2*d.u, 0.55*d.u), soft)
	}
	return h
}

// button is the call to act, a pill with its left end at x or its middle
// there when centred. It returns its height.
func (d *adDrawing) button(x, y float64, back, text string, center, draw bool) float64 {
	if d.Action == "" {
		return 0
	}
	st := d.style(13, text, true)
	h := 9 * d.u
	if !draw {
		return h
	}
	w := artwork.Width(d.Action, st) + 10*d.u
	if limit := d.w - 2*d.margin; w > limit {
		st, w = st.Fit(d.Action, limit-10*d.u), limit
	}
	if center {
		x -= w / 2
	}
	d.page.Fill(artwork.Rect(x, y, w, h, h/2), back)
	st.Align = artwork.Center
	d.page.Text(d.Action, x+w/2, y+h/2+st.Size*mm*0.34, st)
	return h
}

// photo: the picture fills the upper part, the words are on white under it
// and the contacts on a strip of colour at the bottom.
func (d *adDrawing) photo() {
	page, m := d.page, d.margin
	on := artwork.ReadableOn(d.Color)
	strip := 0.0
	if d.contact() != "" || d.bottom > 0 {
		strip = 13*d.u + d.bottom
		page.Fill(artwork.Rect(-Bleed, d.h-strip, d.w+2*Bleed, strip+Bleed), d.Color)
		st := d.style(12, on, true)
		st.Align = artwork.Center
		page.Text(d.contact(), d.w/2, d.h-strip+6.5*d.u+st.Size*mm*0.35, st.Fit(d.contact(), d.w-2*m))
	}
	width, qr := d.w-2*m, 0.0
	if d.qr() != "" {
		qr = 30 * d.u
		width -= qr + 5*d.u
	}
	big, name := d.headline()
	head := d.block(big, d.style(27, dark, true), width, 2, 2)
	list := []words{head, d.block(name, d.style(14, d.Color, true), width, 1, 2), d.block(d.Text, d.style(12, "#4B5563", false), width, 3, 3)}
	if artwork.ReadableOn(d.Color) != "#FFFFFF" { // a pale colour can't be read on white
		list[1].st.Color = dark
	}
	priceColor := list[1].st.Color
	if name == "" {
		priceColor = d.Color
		if artwork.ReadableOn(d.Color) != "#FFFFFF" {
			priceColor = dark
		}
	}
	price, act := d.price(0, 0, width, "", "", false, false), d.button(0, 0, "", "", false, false)
	inline := d.inline(width)
	info := height(list...) + price
	if act > 0 && !inline {
		info += act + 3*d.u
	}
	terms := d.terms(grey, width)
	if len(terms.lines) > 0 {
		info += terms.height() + 2*d.u
	}
	info = max(info, qr) + 15*d.u
	end := d.h - strip - info // of the photo
	page.Fill(artwork.Rect(-Bleed, -Bleed, d.w+2*Bleed, end+Bleed), "#F3F4F6")
	d.picture(-Bleed, -Bleed, d.w+2*Bleed, end+Bleed)
	page.Fill(artwork.Rect(-Bleed, end, d.w+2*Bleed, 1.6*d.u), d.Color)
	if len(d.b.Logo) > 0 {
		plate(page, d.b.Logo, m, m+d.top, 22*d.u)
	}
	y := end + 8*d.u
	if qr > 0 {
		page.QR(d.qr(), d.w-m-qr, end+7*d.u, qr, "#000000", "#FFFFFF")
	}
	for _, w := range list {
		y = w.draw(page, m, y)
	}
	if inline {
		x := m + d.priceWidth() + 6*d.u
		d.button(x, y+(price-act)/2, d.Color, on, false, true)
	}
	y += d.price(m, y, width, priceColor, grey, false, true)
	if act > 0 && !inline {
		y += 3*d.u + d.button(m, y+3*d.u, d.Color, on, false, true)
	}
	terms.draw(page, m, y+2*d.u)
}

// priceSize is larger for an offer: how much is off matters most.
func (d *adDrawing) priceSize() float64 {
	if d.it.Code != "" || d.it.Terms != "" {
		return 42
	}
	return 30
}

func (d *adDrawing) priceWidth() float64 {
	w := artwork.Width(d.PriceOf(d.it), d.style(d.priceSize(), "", true))
	if d.Price == "" && d.it.OldPrice != "" {
		w += 4*d.u + artwork.Width(d.it.OldPrice, d.style(15, "", false))
	}
	return w
}

// inline reports whether the button goes beside the price: on a post,
// where that leaves more room for the picture.
func (d *adDrawing) inline(width float64) bool {
	return d.Action != "" && d.PriceOf(d.it) != "" && !Printed(d.Size) &&
		d.priceWidth()+artwork.Width(d.Action, d.style(13, "", true))+16*d.u <= width
}

// bold: everything on the colour, the picture on a white card between the
// words and the price.
func (d *adDrawing) bold() {
	page, m := d.page, d.margin
	page.Fill(artwork.Rect(-Bleed, -Bleed, d.w+2*Bleed, d.h+2*Bleed), d.Color)
	on := artwork.ReadableOn(d.Color)
	y := m + d.top
	width := d.w - 2*m
	if len(d.b.Logo) > 0 {
		side := 20 * d.u
		plate(page, d.b.Logo, d.w-m-side, y, side)
		width -= side + 5*d.u
	}
	big, name := d.headline()
	head := d.block(big, d.style(32, on, true), width, 3, 2)
	text := d.block(d.Text, d.style(13, on, false), width, 3, 0)
	y = max(text.draw(page, m, head.draw(page, m, y)), y+20*d.u) + 6*d.u

	// from the bottom up
	end := d.h - m - d.bottom
	if c := d.contact(); c != "" {
		st := d.style(12, on, true)
		page.Text(c, m, end, st.Fit(c, d.w-2*m))
		end -= 9 * d.u
	}
	width, qr := d.w-2*m, 0.0
	if d.qr() != "" {
		qr = 28 * d.u
		width -= qr + 5*d.u
	}
	label := d.block(name, d.style(16, on, true), width, 2, 1)
	price, act := d.price(0, 0, width, "", "", false, false), d.button(0, 0, "", "", false, false)
	info, inline := label.height()+price, d.inline(width)
	if act > 0 && !inline {
		info += act + 2*d.u
	}
	terms := d.terms(on, width)
	if len(terms.lines) > 0 {
		info += terms.height() + 2*d.u
	}
	info = max(info, qr)
	top := end - info
	if qr > 0 {
		page.QR(d.qr(), d.w-m-qr, top, qr, "#000000", "#FFFFFF")
	}
	at := label.draw(page, m, top)
	if inline {
		d.button(m+d.priceWidth()+6*d.u, at+(price-act)/2, on, artwork.ReadableOn(on), false, true)
	}
	at += d.price(m, at, width, on, on, false, true)
	if act > 0 && !inline {
		at += 2*d.u + d.button(m, at+2*d.u, on, artwork.ReadableOn(on), false, true)
	}
	terms.draw(page, m, at+2*d.u)

	box := top - 6*d.u - y
	page.Fill(artwork.Rect(m, y, d.w-2*m, box, 4*d.u), "#FFFFFF")
	pad := 2.5 * d.u
	d.picture(m+pad, y+pad, d.w-2*m-2*pad, box-2*pad)
}

// clean: white and centred, the whole layout around the picture.
func (d *adDrawing) clean() {
	page, m, mid := d.page, d.margin, d.w/2
	strong := d.Color
	if artwork.ReadableOn(d.Color) != "#FFFFFF" {
		strong = dark
	}
	y := m + d.top
	if len(d.b.Logo) > 0 {
		page.Image(d.b.Logo, mid-25*d.u, y, 50*d.u, 16*d.u, artwork.Contain)
		y += 21 * d.u
	} else {
		st := centered(d.style(13, strong, true))
		page.Text(d.b.Name, mid, y+4*d.u, st.Fit(d.b.Name, d.w-2*m))
		y += 10 * d.u
	}
	end := d.h - m - d.bottom
	if c := d.contact(); c != "" {
		st := centered(d.style(11, grey, false))
		page.Text(c, mid, end, st.Fit(c, d.w-2*m))
		end -= 7 * d.u
	}
	if d.qr() != "" {
		side := 24 * d.u
		page.QR(d.qr(), mid-side/2, end-side, side, "#000000", "#FFFFFF")
		end -= side + 1*d.u
	}
	width := d.w - 2*m
	big, name := d.headline()
	list := []words{d.block(big, d.style(26, dark, true), width, 2, 2), d.block(name, d.style(14, strong, false), width, 1, 2),
		d.block(d.Text, d.style(12, "#4B5563", false), width, 3, 3)}
	price, act := d.price(0, 0, width, "", "", true, false), d.button(0, 0, "", "", true, false)
	info := height(list...) + price
	if act > 0 {
		info += act + 3*d.u
	}
	terms := d.terms(grey, width)
	terms.st = centered(terms.st)
	if len(terms.lines) > 0 {
		info += terms.height() + 2*d.u
	}
	at := end - info - 3*d.u
	d.picture(m, y, width, at-y-6*d.u)
	page.Fill(artwork.Rect(mid-8*d.u, at-3*d.u, 16*d.u, 0.7*d.u), d.Color)
	for _, w := range list {
		w.st = centered(w.st)
		at = w.draw(page, mid, at)
	}
	at += d.price(mid, at, width, strong, grey, true, true)
	if act > 0 {
		at += 3*d.u + d.button(mid, at+3*d.u, d.Color, artwork.ReadableOn(d.Color), true, true)
	}
	terms.draw(page, mid, at+2*d.u)
}

// wide: a banner or billboard, the words on the left and the picture on
// the right.
func (d *adDrawing) wide() {
	d.u = d.h / 100
	page, m := d.page, 8*d.u
	d.margin = m
	back, strong, soft, pill := "#FFFFFF", d.Color, "#4B5563", d.Color
	if artwork.ReadableOn(d.Color) != "#FFFFFF" { // a pale colour can't be read on white
		strong = dark
	}
	head := dark
	if d.Style == BoldAd {
		back = d.Color
		head = artwork.ReadableOn(back)
		strong, soft, pill = head, head, head
	}
	page.Fill(artwork.Rect(-Bleed, -Bleed, d.w+2*Bleed, d.h+2*Bleed), back)

	side := min(d.w*0.46, d.h*1.25) // of the picture
	left := d.w - side
	switch d.Style {
	case BoldAd:
		page.Fill(artwork.Rect(left, m, side-m, d.h-2*m, 4*d.u), "#FFFFFF")
		d.picture(left+2*d.u, m+2*d.u, side-m-4*d.u, d.h-2*m-4*d.u)
	case CleanAd:
		d.picture(left, m, side-m, d.h-2*m)
	default:
		page.Fill(artwork.Rect(left, -Bleed, side+Bleed, d.h+2*Bleed), "#F3F4F6")
		d.picture(left, -Bleed, side+Bleed, d.h+2*Bleed)
		page.Fill(artwork.Rect(left-1.5*d.u, -Bleed, 1.5*d.u, d.h+2*Bleed), d.Color)
	}

	if qr := d.qr(); qr != "" { // on the corner of the picture, so the words keep their room
		q, in := 27*d.u, 3*d.u
		if d.Style != PhotoAd {
			in = 5 * d.u
		}
		foot := d.h - in
		if d.Style != PhotoAd {
			foot -= m
		}
		page.QR(qr, left+in, foot-q, q, "#000000", "#FFFFFF")
	}
	width := left - 2*m
	// the contacts at the bottom, the logo or the name at the top
	end := d.h - m
	if contact := joined("   |   ", d.b.Phone, bareWeb(d.b.Website)); contact != "" {
		st := d.style(22, strong, true).Fit(contact, width)
		page.Text(contact, m, end, st)
		end -= st.Size*mm + 4*d.u
	}
	y := m
	if len(d.b.Logo) > 0 {
		plate(page, d.b.Logo, m, y, 17*d.u)
		y += 20 * d.u
	} else {
		st := d.style(17, strong, true)
		page.Text(d.b.Name, m, y+st.Size*mm*0.8, st.Fit(d.b.Name, width))
		y += 9 * d.u
	}

	big, name := d.headline()
	// a very long banner has the price beside the words
	x, first, second := m, width, width
	long := width > 2.2*d.h && d.PriceOf(d.it) != ""
	if long {
		first = width * 0.56
		second = width - first - m
		x = m + first + m
	}
	u, low, high := d.u, 0.3, 1.6
	for step := 0; ; step++ { // as large as the room allows, found by halving
		const steps = 6
		k := (low + high) / 2
		switch step {
		case 0:
			k = high
		case steps:
			k = low
		}
		d.u = u * k
		list := []words{d.block(big, d.style(40, head, true), first, 2, 2), d.block(name, d.style(20, strong, true), first, 1, 1),
			d.block(d.Text, d.style(17, soft, false), first, 2, 2)}
		terms := d.terms(soft, second)
		price, act := d.price(0, 0, second, "", "", false, false), d.button(0, 0, "", "", false, false)
		told, sold := height(list...), price
		if act > 0 {
			sold += act + 2*d.u
		}
		if len(terms.lines) > 0 {
			sold += terms.height() + 2*d.u
		}
		if step < steps {
			if max(told, sold) > end-y || !long && told+sold > end-y {
				high = k
				continue
			}
			if step > 0 {
				low = k
				continue
			}
		}
		at := y + (end-y-told)/2
		if !long {
			at -= sold / 2
		}
		for _, w := range list {
			at = w.draw(page, m, at)
		}
		if long {
			at = y + (end-y-sold)/2
		}
		at += d.price(x, at, second, strong, soft, false, true)
		if act > 0 {
			at += 2*d.u + d.button(x, at+2*d.u, pill, artwork.ReadableOn(pill), false, true)
		}
		terms.draw(page, x, at+2*d.u)
		d.u = u
		return
	}
}

// pictures are how the photo of an ad can look, for PicturePrompts.
var pictures = []photoprompt.Style{
	{Key: "studio", Name: "Plain studio", Summary: "The product alone on a plain background, easy to put words beside.",
		Scene: "The product stands alone in a photo studio.", Background: "Plain and even, in a light tone that goes with {brand}.",
		Light: "Soft light from the side with a gentle shadow.", Camera: "Eye level, the whole product in view.", Mood: "Calm and tidy."},
	{Key: "in-use", Name: "In use", Summary: "The product where people use it at home, at work or outside.",
		Scene: "The product in a real place where it is used, ready to use.", Background: "The place, softly out of focus.",
		Light: "Natural daylight.", Camera: "Close, slightly from above.", Props: "One or two everyday things that belong to the place.", Mood: "Warm and lively."},
	{Key: "bold", Name: "Strong colour", Summary: "The product in front of the colour of your brand, for a poster that is seen from far.",
		Scene: "The product stands on a simple block in front of a wall.", Background: "One flat colour, {brand}, on the wall and the block.",
		Light: "Bright and direct, with a clear shadow.", Camera: "Slightly from below, so the product looks large.", Mood: "Confident and modern."},
}

// PicturePrompts are texts to paste into an image AI for a new photo of the
// item that fits the ad. No AI is used here.
func (a Ad) PicturePrompts(b Business, it Item) []Prompt {
	a, _ = a.Clean(b)
	w, h := 1600, 1600
	if a.Style == PhotoAd && a.Size != Square && a.Size != Tall {
		h = 1280
		if a.Size == Story {
			h = 1800
		}
	}
	out := make([]Prompt, len(pictures))
	for i, s := range pictures {
		out[i] = Prompt{Key: s.Key, Width: w, Height: h, Name: s.Name, About: s.Summary, Text: photoprompt.Build(s, photoprompt.Subject{Name: it.Name, Description: it.Description},
			photoprompt.Look{Colors: map[string]string{"brand": a.Color}, Width: w, Height: h})}
	}
	return out
}

// PictureLooks are the keys of PicturePrompts with a label for forms.
func PictureLooks() []Choice {
	out := make([]Choice, len(pictures))
	for i, s := range pictures {
		out[i] = Choice{s.Key, s.Name}
	}
	return out
}

// PicturePrompt is one of PicturePrompts, the first one for an unknown look,
// with what the user asks for in their own words (may be empty).
func (a Ad) PicturePrompt(b Business, it Item, look, wish string) Prompt {
	list := a.PicturePrompts(b, it)
	p := list[0]
	for _, x := range list {
		if x.Key == look {
			p = x
		}
	}
	if wish = strings.Join(strings.Fields(wish), " "); wish != "" {
		if r := []rune(wish); len(r) > maxWish {
			wish = string(r[:maxWish])
		}
		p.Text += "\n\nWISH OF THE SHOP (follow it as far as the rules allow)\n" + wish
	}
	return p
}

const maxWish = 300

// Prompt is a text to paste into an AI.
type Prompt struct {
	Name, About, Text string
	// Key names a picture's look. Width and Height are its size in pixels.
	Key           string
	Width, Height int
}

// DesignPrompt is a text to paste into an image AI that makes the whole
// ad, words included. AIs misspell words and change prices, so somebody has
// to read what comes back.
func (a Ad) DesignPrompt(b Business, it Item) Prompt {
	a, _ = a.Clean(b)
	w, h := a.size()
	what, size := "poster or leaflet for printing", fmt.Sprintf("%g × %g mm, portrait. Make it at least %d × %d pixels", w, h, int(w/25.4*200), int(h/25.4*200))
	if Large(a.Size) {
		shape := "landscape"
		if h > w {
			shape = "portrait"
		}
		what, size = map[string]string{Banner: "banner", RollUp: "roll-up stand", Billboard: "billboard"}[a.Size], fmt.Sprintf("%d × %d cm, %s. Make it as many pixels as you can, in exactly this shape", a.Width, a.Height, shape)
	}
	if !Printed(a.Size) {
		what, size = "post for social media", fmt.Sprintf("%d × %d pixels", int(w*10), int(h*10))
	}
	d := adDrawing{Ad: a, it: it}
	big, name := d.headline()
	var s strings.Builder
	fmt.Fprintf(&s, "Design one finished %s.\n\nSIZE\n%s.\n\nWORDS\nUse exactly these words, spelled as here, and no others:\n", what, size)
	for _, l := range [][2]string{{"Headline", big}, {"Product", name}, {"Text", a.textOf(it)}, {"Price", a.PriceOf(it)}, {"Button", or(a.Action, it.Code)}, {"Conditions", it.Terms},
		{"Business", or(b.Name, b.LegalName)}, {"Contact", joined(", ", b.Phone, bareWeb(b.Website))}} {
		if l[1] != "" {
			fmt.Fprintf(&s, "- %s: %s\n", l[0], l[1])
		}
	}
	look := map[string]string{PhotoAd: "A large photo of the product fills the upper part, the words are under it.",
		BoldAd: "Everything is on one strong colour, with the product on a white card.", CleanAd: "White, calm and centred, with plenty of empty space."}[a.Style]
	fmt.Fprintf(&s, "\nLOOK\n%s The main colour is %s. The headline is the largest text, then the price.\n", look, a.Color)
	if desc := strings.TrimSpace(it.Description); desc != "" {
		if r := []rune(desc); len(r) > 800 {
			desc = string(r[:800])
		}
		fmt.Fprintf(&s, "\nABOUT THE PRODUCT (for the picture, not to be written)\n%s\n", desc)
	}
	s.WriteString(`
RULES
- I attach a photo of the real product and my logo. Keep both exactly as they are.
- No other offers, dates, claims, awards or phone numbers.
- Keep words away from the edges, and easy to read from a distance.`)
	return Prompt{Name: "The whole design", About: "The AI writes the words too. Check every word and the price before you use it.", Text: s.String()}
}
