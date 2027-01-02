package brandkit

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"strings"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/artwork"
	"github.com/hmmdlthf/golaravel/pkg/imaging"
)

// The kinds of seals and stamps.
const (
	CompanySeal   = "company"   // a registered company: its name and number
	BusinessStamp = "business"  // anyone else, the number is optional
	SecretarySeal = "secretary" // the company secretary signs over it
	DirectorSeal  = "director"  // a director or manager signs over it
	AddressStamp  = "address"   // name, address and phone
	WordStamp     = "word"      // Paid, Received, Approved, with a date
	PictureSeal   = "picture"   // one the business already has, as a picture
)

// SealKinds are the kinds with a label for forms.
var SealKinds = []Choice{
	{CompanySeal, "Company seal"},
	{BusinessStamp, "Business stamp"},
	{SecretarySeal, "Secretary seal"},
	{DirectorSeal, "Director or manager seal"},
	{AddressStamp, "Address stamp"},
	{WordStamp, "Paid, Received or another word"},
	{PictureSeal, "Upload a seal you already have"},
}

// The shapes of a seal.
const (
	Round     = "round"
	Oval      = "oval"
	Rectangle = "rectangle"
)

// SealShapes are the shapes with a label for forms.
var SealShapes = []Choice{{Round, "Round"}, {Oval, "Oval"}, {Rectangle, "Rectangle"}}

// The width of a seal in millimetres.
const (
	MinSealSize = 20
	MaxSealSize = 80
)

// Seal is the design of a seal or stamp. It is one colour, as ink is.
type Seal struct {
	Kind  string `json:"kind"`
	Shape string `json:"shape"`
	Color string `json:"color"`
	// Size is the width in millimetres.
	Size  int  `json:"size"`
	Serif bool `json:"serif,omitempty"`
	// Name is the business on the seal. Empty means its registered name.
	Name string `json:"name,omitempty"`
	// Number is the registration number as printed, with its label.
	Number string `json:"number,omitempty"`
	// Middle is the big word or the role: "Common Seal", "Company
	// Secretary", "Paid".
	Middle string `json:"middle,omitempty"`
	// Person is who signs over the seal.
	Person string `json:"person,omitempty"`
	// Note is a line more: the address, "For and on behalf of".
	Note string `json:"note,omitempty"`
	// Date is "2006-01-02". Empty on a word stamp leaves room to write it.
	Date string `json:"date,omitempty"`
	// Logo puts the logo in the middle, in the colour of the seal.
	Logo bool `json:"logo,omitempty"`
	// Picture is a PictureSeal, a PNG from SealPicture.
	Picture []byte `json:"picture,omitempty"`
}

// SealPicture prepares a photo or scan of a seal: a PNG of at most 900
// pixels, cut to the ink, with its white background cleared, so that it can
// go over a signature.
func SealPicture(data []byte) ([]byte, error) {
	bad := &FieldError{"picture", "This picture can't be read. Upload a PNG, JPEG or WebP"}
	img, err := imaging.DecodeBytes(data, imaging.Limits{})
	if err != nil {
		return nil, bad
	}
	small := imaging.Resize(img, 900, 900, imaging.Fit)
	at := small.Bounds()
	out := image.NewNRGBA(image.Rect(0, 0, at.Dx(), at.Dy()))
	ink := image.Rectangle{}
	for y := range at.Dy() {
		for x := range at.Dx() {
			c := color.NRGBAModel.Convert(small.At(at.Min.X+x, at.Min.Y+y)).(color.NRGBA)
			// the paper is light and has little colour: clear it, softly at the edges
			light := int(min(c.R, c.G, c.B))
			if light > 200 {
				c.A = uint8(int(c.A) * max(0, 240-light) / 40)
			}
			out.SetNRGBA(x, y, c)
			if c.A > 40 {
				ink = ink.Union(image.Rect(x, y, x+1, y+1))
			}
		}
	}
	if ink.Empty() || ink.Dx() < 20 || ink.Dy() < 10 {
		return nil, &FieldError{"picture", "There is no seal to see on this picture"}
	}
	var b bytes.Buffer
	err = png.Encode(&b, out.SubImage(ink))
	return b.Bytes(), err
}

// NewSeal is a design of the kind to start from.
func NewSeal(kind string, b Business) Seal {
	s := Seal{Kind: kind, Shape: Rectangle, Color: Ink, Size: 50}
	number := ""
	if n := strings.TrimSpace(b.CompanyNo); n != "" {
		number = "Reg. No. " + n
	}
	switch kind {
	case CompanySeal:
		s.Shape, s.Size, s.Middle, s.Number = Round, 40, "Common Seal", number
	case BusinessStamp:
		s.Shape, s.Size, s.Number = Round, 38, number
	case SecretarySeal:
		s.Note, s.Middle = "For and on behalf of", "Company Secretary"
	case DirectorSeal:
		s.Note, s.Middle = "For and on behalf of", "Director"
	case AddressStamp:
		s.Note, s.Number = strings.TrimSpace(strings.TrimSpace(b.Address)+"\n"+strings.TrimSpace(b.Phone)), number
	case WordStamp:
		s.Middle, s.Color, s.Size = "Paid", "#B91C1C", 45
	}
	return s
}

// Clean trims the design, fills in what has a default, and checks it. A
// problem is a *FieldError.
func (s Seal) Clean(b Business) (Seal, error) {
	if !has(SealKinds, s.Kind) {
		return s, &FieldError{"kind", "Choose what kind of seal this is"}
	}
	if s.Kind == PictureSeal {
		if s.Size == 0 {
			s.Size = 40
		}
		if s.Size < MinSealSize || s.Size > MaxSealSize {
			return s, &FieldError{"size", "A seal is between 20 and 80 millimetres wide"}
		}
		if _, err := imaging.DecodeBytes(s.Picture, imaging.Limits{}); err != nil {
			return s, &FieldError{"picture", "Upload a picture of the seal"}
		}
		return Seal{Kind: s.Kind, Size: s.Size, Picture: s.Picture}, nil
	}
	s.Picture = nil
	if s.Shape == "" {
		s.Shape = NewSeal(s.Kind, b).Shape
	}
	if !has(SealShapes, s.Shape) {
		return s, &FieldError{"shape", "Choose round, oval or rectangle"}
	}
	if s.Shape != Rectangle && s.Kind == AddressStamp {
		return s, &FieldError{"shape", "An address only fits on a rectangle"}
	}
	if s.Size == 0 {
		s.Size = NewSeal(s.Kind, b).Size
	}
	if s.Size < MinSealSize || s.Size > MaxSealSize {
		return s, &FieldError{"size", "A seal is between 20 and 80 millimetres wide"}
	}
	if err := cleanColor("color", &s.Color, Ink); err != nil {
		return s, err
	}
	if err := cleanText([]field{{"name", &s.Name, 120}, {"number", &s.Number, 60}, {"middle", &s.Middle, 60},
		{"person", &s.Person, 80}, {"note", &s.Note, 240}}); err != nil {
		return s, err
	}
	if s.Date = strings.TrimSpace(s.Date); s.Date != "" && !validDate(s.Date) {
		return s, &FieldError{"date", "Give the date as year-month-day"}
	}
	if s.name(b) == "" {
		return s, &FieldError{"name", "Give the name of the business"}
	}
	switch s.Kind {
	case CompanySeal:
		if s.Number == "" {
			return s, &FieldError{"number", "A company seal must show the company's registration number"}
		}
	case SecretarySeal, DirectorSeal, WordStamp:
		if s.Middle == "" {
			return s, &FieldError{"middle", "Give the word or the role on the seal"}
		}
	}
	return s, nil
}

func (s Seal) name(b Business) string { return or(s.Name, b.Legal()) }

// minSealText is the smallest text rubber still prints cleanly, in points.
const minSealText = 4

// Draw is the seal in its real size, transparent where there is no ink.
func (s Seal) Draw(b Business) (*artwork.Page, error) {
	s, err := s.Clean(b)
	if err != nil {
		return nil, err
	}
	if s.Kind == PictureSeal {
		img, err := imaging.DecodeBytes(s.Picture, imaging.Limits{})
		if err != nil {
			return nil, err
		}
		w := float64(s.Size)
		h := w * float64(img.Bounds().Dy()) / float64(img.Bounds().Dx())
		p := artwork.New(w, h)
		p.Image(s.Picture, 0, 0, w, h, artwork.Contain)
		return p, p.Err()
	}
	if s.Shape == Rectangle {
		return s.rectangle(b)
	}
	return s.round(b)
}

func (s Seal) date() string {
	if t, err := time.Parse(time.DateOnly, s.Date); err == nil {
		return t.Format("02 Jan 2006")
	}
	return ""
}

func (s Seal) tooSmall(field string) error {
	return &FieldError{field, "This is too long for a seal of this size. Make the seal larger or the text shorter, or use the other shape"}
}

func (s Seal) round(b Business) (*artwork.Page, error) {
	w := float64(s.Size)
	h := w
	if s.Shape == Oval {
		h = w * 0.68
	}
	p := artwork.New(w, h)
	cx, cy, rx, ry := w/2, h/2, w/2, h/2
	unit := h / 40 // lines and gaps follow the height
	band := 6.4 * unit
	p.Fill(artwork.Ring(cx, cy, rx, ry, 0.9*unit), s.Color)
	p.Fill(artwork.Ring(cx, cy, rx-1.6*unit, ry-1.6*unit, 0.3*unit), s.Color)
	in := 1.9*unit + band
	p.Fill(artwork.Ring(cx, cy, rx-in, ry-in, 0.4*unit), s.Color)

	// what runs along the bottom and what is in the middle
	bottom, bottomField := s.Number, "number"
	lines := []sealLine{{s.Middle, "middle", 9, true}, {s.Person, "person", 7, false}, {s.Note, "note", 6, false}, {s.date(), "date", 7, false}}
	if s.Kind == SecretarySeal || s.Kind == DirectorSeal {
		bottom, bottomField = s.Middle, "middle"
		lines = []sealLine{{s.Person, "person", 8, true}, {s.Number, "number", 6, false}, {s.date(), "date", 7, false}}
	}

	ring := artwork.Style{Size: 11 * unit, Bold: true, Serif: s.Serif, Color: s.Color, Align: artwork.Center, Spacing: 0.25 * unit}
	// letters stand in the middle of the band; capitals are 0.71 of the size
	draw := func(text, field string, degrees float64, low bool, st artwork.Style) error {
		text = strings.ToUpper(text)
		rise := func(st artwork.Style) float64 { return st.Size * 0.71 * 25.4 / 72 }
		edge := 1.9*unit + (band+rise(st))/2
		if low {
			edge = 1.9*unit + (band-rise(st))/2
		}
		st = st.Fit(text, artwork.ArcWidth(rx-edge, ry-edge, degrees))
		if st.Size < minSealText {
			return s.tooSmall(field)
		}
		edge = 1.9*unit + (band+rise(st))/2
		if low {
			edge = 1.9*unit + (band-rise(st))/2
		}
		p.TextOnCircle(text, cx, cy, rx-edge, ry-edge, low, st)
		return nil
	}
	top := 100.0
	if bottom == "" {
		top = 150
	} else {
		small := ring
		small.Size *= 0.82
		if err := draw(bottom, bottomField, 58, true, small); err != nil {
			return nil, err
		}
		for _, x := range []float64{-1, 1} { // between the two texts
			a := artwork.Star(0, 0, 1.3*unit)
			// 112° from the top
			dx, dy := (rx-1.9*unit-band/2)*0.927, (ry-1.9*unit-band/2)*0.375
			p.Fill(a.Move(cx+x*dx, cy+dy), s.Color)
		}
	}
	if err := draw(s.name(b), "name", top, false, ring); err != nil {
		return nil, err
	}

	// the middle
	rx, ry = rx-in-1.6*unit, ry-in-1.6*unit
	room := ry * 1.5
	if s.Logo && len(b.Logo) > 0 {
		logo, err := inked(b.Logo, s.Color)
		if err != nil {
			return nil, err
		}
		size := room
		if anyLine(lines) {
			size = room * 0.5
		}
		p.Image(logo, cx-rx*0.7, cy-room/2, rx*1.4, size, artwork.Contain)
		if size == room {
			return p, p.Err()
		}
		cy += room / 4
		room /= 2
	} else if !anyLine(lines) {
		p.Fill(artwork.Star(cx, cy, ry*0.6), s.Color)
	}
	return p, s.stack(p, lines, cx, cy, rx*1.62, room, unit)
}

type sealLine struct {
	text, field string
	size        float64
	bold        bool
}

func anyLine(lines []sealLine) bool {
	for _, l := range lines {
		if l.text != "" {
			return true
		}
	}
	return false
}

// stack centres lines around cy, smaller when they need it.
func (s Seal) stack(p *artwork.Page, lines []sealLine, cx, cy, width, height, unit float64) error {
	type row struct {
		text, field string
		st          artwork.Style
	}
	for scale := 1.0; ; scale *= 0.94 {
		var rows []row
		total := 0.0
		fits := true
		for _, l := range lines {
			if l.text == "" {
				continue
			}
			st := artwork.Style{Size: l.size * unit * scale, Bold: l.bold, Serif: s.Serif, Color: s.Color, Align: artwork.Center}
			text := l.text
			if l.bold {
				text = strings.ToUpper(text)
			}
			for _, t := range artwork.Lines(text, width, st) {
				if artwork.Width(t, st) > width {
					fits = false
				}
				rows = append(rows, row{t, l.field, st})
				total += lineHeight(st)
			}
		}
		if fits && total <= height {
			y := cy - total/2
			for _, r := range rows {
				p.Text(r.text, cx, y+lineHeight(r.st)*0.76, r.st)
				y += lineHeight(r.st)
			}
			return p.Err()
		}
		for _, r := range rows {
			if r.st.Size < minSealText {
				return s.tooSmall(r.field)
			}
		}
	}
}

func lineHeight(st artwork.Style) float64 { return st.Size * 1.28 * 25.4 / 72 }

func (s Seal) rectangle(b Business) (*artwork.Page, error) {
	w := float64(s.Size)
	unit := w / 50
	pad := 3.2 * unit
	inner := w - 2*pad
	type row struct {
		text, field string
		size        float64
		bold        bool
		space       float64 // above the row, in units
		line        bool    // a line to sign or write on
	}
	name := s.name(b)
	var rows []row
	switch s.Kind {
	case SecretarySeal, DirectorSeal:
		rows = []row{{s.Note, "note", 7, false, 0, false}, {name, "name", 10, true, 0, false},
			{"", "", 0, false, 9, true}, {s.Person, "person", 8, true, 0, false}, {s.Middle, "middle", 8, false, 0, false},
			{s.Number, "number", 7, false, 0, false}, {s.date(), "date", 7, false, 0, false}}
	case WordStamp:
		rows = []row{{strings.ToUpper(s.Middle), "middle", 26, true, 0, false}, {s.date(), "date", 11, true, 0, false},
			{name, "name", 7.5, false, 0.6, false}, {s.Number, "number", 6.5, false, 0, false}, {s.Note, "note", 6.5, false, 0, false}}
		if s.Date == "" {
			rows[1] = row{"", "", 0, false, 5, true}
		}
	default:
		rows = []row{{name, "name", 11, true, 0, false}, {s.Middle, "middle", 8.5, false, 0, false}, {s.Person, "person", 8, false, 0, false},
			{s.Note, "note", 8, false, 0.4, false}, {s.Number, "number", 7.5, false, 0.4, false}, {s.date(), "date", 7.5, false, 0, false}}
	}

	// draw on a page without a frame first: its height follows the text
	body := artwork.New(w, 1000)
	y := pad
	if s.Logo && len(b.Logo) > 0 {
		logo, err := inked(b.Logo, s.Color)
		if err != nil {
			return nil, err
		}
		body.Image(logo, pad, y, inner, 11*unit, artwork.Contain)
		y += 12 * unit
	}
	for _, r := range rows {
		if r.line {
			y += r.space * unit
			body.Fill(artwork.Rect(w/2-inner*0.36, y, inner*0.72, 0.25*unit), s.Color)
			y += 0.8 * unit
			continue
		}
		if r.text == "" {
			continue
		}
		y += r.space * unit
		st := artwork.Style{Size: r.size * unit, Bold: r.bold, Serif: s.Serif, Color: s.Color, Align: artwork.Center}
		for _, t := range artwork.Lines(r.text, inner, st) {
			fit := st.Fit(t, inner)
			if fit.Size < minSealText {
				return nil, s.tooSmall(r.field)
			}
			body.Text(t, w/2, y+lineHeight(st)*0.76, fit)
			y += lineHeight(st)
		}
	}
	h := y + pad*0.9
	p := artwork.New(w, h)
	p.Fill(artwork.Frame(0, 0, w, h, 2*unit, 0.9*unit), s.Color)
	if s.Kind != AddressStamp {
		p.Fill(artwork.Frame(1.5*unit, 1.5*unit, w-3*unit, h-3*unit, 1*unit, 0.3*unit), s.Color)
	}
	p.Place(body, 0, 0)
	return p, p.Err()
}

// inked is a logo in one colour, as a stamp prints it: its dark parts. A
// logo that is light on a transparent background keeps its shape instead.
func inked(logo []byte, ink string) ([]byte, error) {
	img, err := imaging.DecodeBytes(logo, imaging.Limits{})
	if err != nil {
		return nil, &FieldError{"logo", "The logo can't be read. Upload it again as a PNG or JPEG"}
	}
	small := imaging.Resize(img, 1200, 1200, imaging.Fit)
	var c [3]uint8
	if _, err := fmt.Sscanf(ink, "#%02X%02X%02X", &c[0], &c[1], &c[2]); err != nil {
		return nil, err
	}
	at := small.Bounds()
	out := image.NewNRGBA(image.Rect(0, 0, at.Dx(), at.Dy()))
	// first how dark each point is, then the ink
	solid, dark := 0, 0
	for i := 0; i < len(out.Pix); i += 4 {
		x, y := (i/4)%at.Dx(), (i/4)/at.Dx()
		v := color.NRGBAModel.Convert(small.At(at.Min.X+x, at.Min.Y+y)).(color.NRGBA)
		d := max(0, min(255, (215-(299*int(v.R)+587*int(v.G)+114*int(v.B))/1000)*3))
		solid += int(v.A)
		dark += d * int(v.A) / 255
		out.Pix[i], out.Pix[i+3] = uint8(d), v.A
	}
	light := !img.Opaque && dark*10 < solid
	for i := 0; i < len(out.Pix); i += 4 {
		a := int(out.Pix[i+3])
		if !light {
			a = a * int(out.Pix[i]) / 255
		}
		copy(out.Pix[i:], []uint8{c[0], c[1], c[2], uint8(a)})
	}
	var buf bytes.Buffer
	err = png.Encode(&buf, out)
	return buf.Bytes(), err
}
