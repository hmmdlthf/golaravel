// Package artwork draws things meant for print and sharing (seals, business
// cards, letterheads, leaflets) once, and saves them as SVG, PNG or PDF.
//
// A Page is measured in millimetres from its top left corner. Everything on
// it is a filled shape or a picture; text becomes shapes when it is drawn,
// so a file looks the same on every computer and at every size, and whoever
// prints it needs no fonts. Letters of Latin, Greek, Cyrillic, Sinhala,
// Tamil and Arabic scripts are shaped with the bundled Noto fonts.
//
//	p := artwork.New(90, 50)
//	p.Fill(artwork.Rect(0, 0, 90, 50), "#FFFFFF")
//	p.Text("Clay & Co", 8, 20, artwork.Style{Size: 14, Bold: true, Color: "#1D3F94"})
//	pdf, err := p.PDF(artwork.PDFOptions{Bleed: 3})
package artwork

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Page is a drawing of W × H millimetres. Shapes may reach over the edges:
// PDFOptions.Bleed keeps some of that for the cutter, the rest is cut off.
type Page struct {
	W, H  float64
	items []item
	err   error
}

// item is a filled shape, or a picture when pic is set.
type item struct {
	path  Path
	color rgb
	pic   *picture
	box   box  // the picture's place
	clip  *box // what of it is seen, nil is everything
}

type box struct{ x, y, w, h float64 }

// New returns an empty page. Without a background it is transparent in SVG
// and PNG files.
func New(width, height float64) *Page {
	p := &Page{W: width, H: height}
	if !(width > 0) || !(height > 0) || width > 100_000 || height > 100_000 {
		p.fail(fmt.Errorf("artwork: a page can't be %g × %g mm", width, height))
	}
	return p
}

// fail keeps the first problem, which the save functions return. Drawing
// calls need no error checks that way.
func (p *Page) fail(err error) {
	if p.err == nil {
		p.err = err
	}
}

// Err is the first problem of the drawing calls so far.
func (p *Page) Err() error { return p.err }

// Fill draws path in a "#RRGGBB" colour. Where a path covers itself the
// other way round it leaves a hole, as Ring does.
func (p *Page) Fill(path Path, color string) {
	c, err := parseColor(color)
	if err != nil {
		p.fail(err)
		return
	}
	if len(path) > 0 {
		p.items = append(p.items, item{path: path, color: c})
	}
}

// Blend fills a rectangle with a colour that turns into another from left to
// right.
func (p *Page) Blend(x, y, w, h float64, from, to string) {
	const steps = 96
	for i := range steps {
		// each one reaches under the next, so there are no seams
		at := w * float64(i) / steps
		p.Fill(Rect(x+at, y, min(w-at, w*2/steps), h), Mix(from, to, float64(i)/(steps-1)))
	}
}

// Turn rotates what is drawn so far clockwise around cx, cy, in degrees.
// Pictures only move: they stay upright.
func (p *Page) Turn(degrees, cx, cy float64) {
	for i, it := range p.items {
		if it.pic != nil {
			c := Path{{op: moveTo, p: [3]pt{{it.box.x + it.box.w/2, it.box.y + it.box.h/2}}}}.Turn(degrees, cx, cy)[0].p[0]
			p.items[i].box.x, p.items[i].box.y = c.x-it.box.w/2, c.y-it.box.h/2
			continue
		}
		p.items[i].path = it.path.Turn(degrees, cx, cy)
	}
}

// Place copies the drawing of another page, with its top left corner at x, y.
func (p *Page) Place(other *Page, x, y float64) { p.place(other, x, y, false) }

// PlaceCut is Place without what reaches over the edges of the other page.
func (p *Page) PlaceCut(other *Page, x, y float64) { p.place(other, x, y, true) }

func (p *Page) place(other *Page, x, y float64, cut bool) {
	if other.err != nil {
		p.fail(other.err)
	}
	for _, it := range other.items {
		if cut {
			b := box{0, 0, other.W, other.H}
			if it.clip != nil {
				b = b.and(*it.clip)
			}
			it.clip = &b
		}
		if it.clip != nil {
			b := *it.clip
			b.x, b.y = b.x+x, b.y+y
			it.clip = &b
		}
		it.path = it.path.Move(x, y)
		it.box.x, it.box.y = it.box.x+x, it.box.y+y
		p.items = append(p.items, it)
	}
}

// and is what two boxes share.
func (b box) and(o box) box {
	x, y := max(b.x, o.x), max(b.y, o.y)
	return box{x, y, max(0, min(b.x+b.w, o.x+o.w)-x), max(0, min(b.y+b.h, o.y+o.h)-y)}
}

type op uint8

const (
	moveTo op = iota
	lineTo
	quadTo
	cubeTo
)

type pt struct{ x, y float64 }

// segment is one step of an outline; quadTo uses two points and cubeTo three.
type segment struct {
	op op
	p  [3]pt
}

func (s segment) points() int { return [...]int{1, 1, 2, 3}[s.op] }

// Path is one or more closed outlines.
type Path []segment

func (p Path) each(fn func(pt) pt) Path {
	out := make(Path, len(p))
	for i, s := range p {
		for j := range s.points() {
			s.p[j] = fn(s.p[j])
		}
		out[i] = s
	}
	return out
}

// Move shifts the path.
func (p Path) Move(dx, dy float64) Path {
	return p.each(func(a pt) pt { return pt{a.x + dx, a.y + dy} })
}

// Turn rotates the path clockwise around cx, cy, in degrees.
func (p Path) Turn(degrees, cx, cy float64) Path {
	sin, cos := math.Sincos(degrees * math.Pi / 180)
	return p.each(func(a pt) pt {
		x, y := a.x-cx, a.y-cy
		return pt{cx + x*cos - y*sin, cy + x*sin + y*cos}
	})
}

// Rect is a rectangle, with round corners when a radius is given.
func Rect(x, y, w, h float64, radius ...float64) Path {
	r := 0.0
	if len(radius) > 0 {
		r = max(0, min(radius[0], w/2, h/2))
	}
	if r == 0 {
		return Polygon(x, y, x+w, y, x+w, y+h, x, y+h)
	}
	k := r * (1 - kappa)
	return Path{
		{op: moveTo, p: [3]pt{{x + r, y}}},
		{op: lineTo, p: [3]pt{{x + w - r, y}}},
		{op: cubeTo, p: [3]pt{{x + w - k, y}, {x + w, y + k}, {x + w, y + r}}},
		{op: lineTo, p: [3]pt{{x + w, y + h - r}}},
		{op: cubeTo, p: [3]pt{{x + w, y + h - k}, {x + w - k, y + h}, {x + w - r, y + h}}},
		{op: lineTo, p: [3]pt{{x + r, y + h}}},
		{op: cubeTo, p: [3]pt{{x + k, y + h}, {x, y + h - k}, {x, y + h - r}}},
		{op: lineTo, p: [3]pt{{x, y + r}}},
		{op: cubeTo, p: [3]pt{{x, y + k}, {x + k, y}, {x + r, y}}},
	}
}

// Polygon joins the corners x1, y1, x2, y2, ...
func Polygon(xy ...float64) Path {
	var out Path
	for i := 0; i+1 < len(xy); i += 2 {
		o := lineTo
		if i == 0 {
			o = moveTo
		}
		out = append(out, segment{op: o, p: [3]pt{{xy[i], xy[i+1]}}})
	}
	return out
}

// kappa places the control points of a quarter circle.
const kappa = 0.5522847498

// Ellipse is an ellipse around cx, cy.
func Ellipse(cx, cy, rx, ry float64) Path {
	kx, ky := rx*kappa, ry*kappa
	return Path{
		{op: moveTo, p: [3]pt{{cx, cy - ry}}},
		{op: cubeTo, p: [3]pt{{cx + kx, cy - ry}, {cx + rx, cy - ky}, {cx + rx, cy}}},
		{op: cubeTo, p: [3]pt{{cx + rx, cy + ky}, {cx + kx, cy + ry}, {cx, cy + ry}}},
		{op: cubeTo, p: [3]pt{{cx - kx, cy + ry}, {cx - rx, cy + ky}, {cx - rx, cy}}},
		{op: cubeTo, p: [3]pt{{cx - rx, cy - ky}, {cx - kx, cy - ry}, {cx, cy - ry}}},
	}
}

// Ring is the line of an ellipse, width thick, inside rx and ry.
func Ring(cx, cy, rx, ry, width float64) Path {
	return Ellipse(cx, cy, rx, ry).without(Ellipse(cx, cy, max(0, rx-width), max(0, ry-width)))
}

// Frame is the line of a rectangle, width thick, inside its edges.
func Frame(x, y, w, h, radius, width float64) Path {
	return Rect(x, y, w, h, radius).without(Rect(x+width, y+width, max(0, w-2*width), max(0, h-2*width), max(0, radius-width)))
}

// Star is a five-pointed star.
func Star(cx, cy, r float64) Path {
	var xy []float64
	for i := range 10 {
		d := r
		if i%2 == 1 {
			d = r * 0.4
		}
		sin, cos := math.Sincos(float64(i) * math.Pi / 5)
		xy = append(xy, cx+d*sin, cy-d*cos)
	}
	return Polygon(xy...)
}

// without cuts hole, one outline inside p, out of p.
func (p Path) without(hole Path) Path {
	if len(hole) == 0 {
		return p
	}
	// the hole's outline the other way round
	end := func(s segment) pt { return s.p[s.points()-1] }
	out := append(append(Path{}, p...), segment{op: moveTo, p: [3]pt{end(hole[len(hole)-1])}})
	for i := len(hole) - 1; i > 0; i-- {
		s, to := hole[i], end(hole[i-1])
		switch s.op {
		case quadTo:
			s.p = [3]pt{s.p[0], to}
		case cubeTo:
			s.p = [3]pt{s.p[1], s.p[0], to}
		default:
			s.p = [3]pt{to}
		}
		out = append(out, s)
	}
	return out
}

type rgb struct{ r, g, b uint8 }

func (c rgb) String() string { return fmt.Sprintf("#%02X%02X%02X", c.r, c.g, c.b) }

func parseColor(s string) (rgb, error) {
	h, ok := strings.CutPrefix(strings.TrimSpace(s), "#")
	if n, err := strconv.ParseUint(h, 16, 32); ok && err == nil && len(h) == 6 {
		return rgb{uint8(n >> 16), uint8(n >> 8), uint8(n)}, nil
	}
	return rgb{}, fmt.Errorf("artwork: %q is not a colour like #1D3F94", s)
}

// ValidColor reports whether s is a colour a page can be drawn in.
func ValidColor(s string) bool { _, err := parseColor(s); return err == nil }

// Mix is the colour between two others: share 0 is a, 1 is b. A colour that
// can't be read gives the other one.
func Mix(a, b string, share float64) string {
	x, errA := parseColor(a)
	y, errB := parseColor(b)
	if errA != nil {
		return b
	}
	if errB != nil {
		return a
	}
	share = max(0, min(1, share))
	mix := func(p, q uint8) uint8 { return uint8(math.Round(float64(p) + (float64(q)-float64(p))*share)) }
	return rgb{mix(x.r, y.r), mix(x.g, y.g), mix(x.b, y.b)}.String()
}

// ReadableOn is black or white, whichever is easier to read on color.
func ReadableOn(color string) string {
	c, err := parseColor(color)
	if err != nil {
		return "#000000"
	}
	lin := func(v uint8) float64 {
		f := float64(v) / 255
		if f <= 0.04045 {
			return f / 12.92
		}
		return math.Pow((f+0.055)/1.055, 2.4)
	}
	if 0.2126*lin(c.r)+0.7152*lin(c.g)+0.0722*lin(c.b) > 0.179 {
		return "#000000"
	}
	return "#FFFFFF"
}
