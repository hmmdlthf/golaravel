package artwork

import (
	"bytes"
	"embed"
	"fmt"
	"math"
	"strings"
	"sync"

	"github.com/go-text/typesetting/di"
	"github.com/go-text/typesetting/font"
	ot "github.com/go-text/typesetting/font/opentype"
	"github.com/go-text/typesetting/language"
	"github.com/go-text/typesetting/shaping"
	"golang.org/x/image/math/fixed"
)

//go:embed fonts/*.ttf fonts/OFL.txt
var fontFiles embed.FS

// Align says which part of a line sits at x.
type Align uint8

const (
	Left Align = iota
	Center
	Right
)

// Style is how text looks. Size is in points (1/72 inch), as in any editor.
type Style struct {
	Size  float64
	Bold  bool
	Serif bool
	// Color is "#RRGGBB"; empty is black.
	Color string
	Align Align
	// Spacing is extra room between letters, in millimetres. It is left out
	// of scripts whose letters join.
	Spacing float64
	// Leading is the distance between lines of Paragraph as a multiple of
	// Size (0: 1.35).
	Leading float64
}

func (s Style) leading() float64 {
	if s.Leading > 0 {
		return s.Leading * s.Size * mmPerPt
	}
	return 1.35 * s.Size * mmPerPt
}

const (
	mmPerPt = 25.4 / 72
	// letters are shaped at this size and scaled, so that the layout does
	// not depend on the size
	shapeSize = 1000
)

// typesetter shapes text. Faces and the shaper keep caches, hence the lock.
var typesetter struct {
	sync.Mutex
	hb    shaping.HarfbuzzShaper
	seg   shaping.Segmenter
	faces map[string]*font.Face
}

type fontList []*font.Face

// ResolveFace is the first font with a letter for r.
func (l fontList) ResolveFace(r rune) *font.Face {
	for _, f := range l {
		if _, ok := f.NominalGlyph(r); ok {
			return f
		}
	}
	return l[0]
}

func fontsFor(s Style) (fontList, error) {
	names := []string{"NotoSans", "NotoSansSinhala", "NotoSansTamil", "NotoNaskhArabic"}
	if s.Serif {
		names[0] = "NotoSerif"
	}
	weight := "Regular"
	if s.Bold {
		weight = "Bold"
	}
	var out fontList
	for _, n := range names {
		n += "-" + weight
		face := typesetter.faces[n]
		if face == nil {
			data, err := fontFiles.ReadFile("fonts/" + n + ".ttf")
			if err != nil {
				return nil, err
			}
			if face, err = font.ParseTTF(bytes.NewReader(data)); err != nil {
				return nil, fmt.Errorf("artwork: font %s: %w", n, err)
			}
			if typesetter.faces == nil {
				typesetter.faces = map[string]*font.Face{}
			}
			typesetter.faces[n] = face
		}
		out = append(out, face)
	}
	return out, nil
}

// cluster is the letters that belong together: an accent, a Sinhala vowel
// sign or a ligature stays with its letter when text runs around a circle.
type cluster struct {
	path    Path // around the start of the baseline, in mm
	advance float64
}

// line is shaped text from left to right as it is seen.
type line struct {
	clusters []cluster
	width    float64
	missing  bool // a letter no font has
}

func shapeLine(text string, s Style) (line, error) {
	typesetter.Lock()
	defer typesetter.Unlock()
	var out line
	if text = strings.Join(strings.Fields(text), " "); text == "" {
		return out, nil
	}
	if !(s.Size > 0) {
		return out, fmt.Errorf("artwork: text needs a size")
	}
	fonts, err := fontsFor(s)
	if err != nil {
		return out, err
	}
	runes := []rune(text)
	var runs []shaping.Output
	for _, part := range typesetter.seg.Split(shaping.Input{Text: runes, RunEnd: len(runes), Direction: di.DirectionLTR,
		Size: fixed.I(shapeSize), Language: language.NewLanguage("en")}, fonts) {
		runs = append(runs, typesetter.hb.Shape(part))
	}
	em := s.Size * mmPerPt
	unit := em / shapeSize / 64
	for _, run := range visualOrder(runs) {
		scale := em / float64(run.Face.Upem())
		gap := s.Spacing
		if run.Direction.Progression() == di.TowardTopLeft {
			gap = 0 // Arabic letters join
		}
		last := -1
		for _, g := range run.Glyphs {
			if g.ClusterIndex != last {
				out.clusters = append(out.clusters, cluster{})
				last = g.ClusterIndex
				out.clusters[len(out.clusters)-1].advance = gap
			}
			if g.GlyphID == 0 {
				out.missing = true
			}
			c := &out.clusters[len(out.clusters)-1]
			if o, ok := run.Face.GlyphData(g.GlyphID).(font.GlyphOutline); ok {
				c.path = append(c.path, outline(o, c.advance-gap+float64(g.XOffset)*unit, -float64(g.YOffset)*unit, scale)...)
			}
			c.advance += float64(g.Advance) * unit
		}
	}
	for i := range out.clusters {
		out.width += out.clusters[i].advance
	}
	if s.Spacing != 0 && len(out.clusters) > 0 {
		out.width -= s.Spacing // none after the last letter
	}
	return out, nil
}

// outline is a letter in mm; font units go up, pages down.
func outline(o font.GlyphOutline, x, y, scale float64) Path {
	var out Path
	for _, seg := range o.Segments {
		s := segment{op: map[ot.SegmentOp]op{ot.SegmentOpMoveTo: moveTo, ot.SegmentOpLineTo: lineTo,
			ot.SegmentOpQuadTo: quadTo, ot.SegmentOpCubeTo: cubeTo}[seg.Op]}
		for i := range s.points() {
			s.p[i] = pt{x + float64(seg.Args[i].X)*scale, y - float64(seg.Args[i].Y)*scale}
		}
		out = append(out, s)
	}
	return out
}

// visualOrder puts runs in the order they are seen: neighbouring
// right-to-left runs swap places.
func visualOrder(runs []shaping.Output) []shaping.Output {
	rtl := func(i int) bool { return runs[i].Direction.Progression() == di.TowardTopLeft }
	for i := 0; i < len(runs); i++ {
		j := i
		for j < len(runs) && rtl(j) {
			j++
		}
		for a, b := i, j-1; a < b; a, b = a+1, b-1 {
			runs[a], runs[b] = runs[b], runs[a]
		}
		if j > i {
			i = j
		}
	}
	return runs
}

// Width is how wide a line of text is, in millimetres.
func Width(text string, s Style) float64 {
	l, _ := shapeLine(text, s)
	return l.width
}

// Drawable reports whether the bundled fonts have every letter of text.
// Others, such as emoji, would be drawn as an empty box.
func Drawable(text string) bool {
	l, err := shapeLine(text, Style{Size: 10})
	return err == nil && !l.missing
}

// Fit returns s with the largest size that keeps text within width, never
// larger than it was.
func (s Style) Fit(text string, width float64) Style {
	if w := Width(text, s); w > width && w > 0 {
		s.Size *= width / w
		s.Spacing *= width / w
	}
	return s
}

func (p *Page) colorOf(s Style) string {
	if s.Color == "" {
		return "#000000"
	}
	return s.Color
}

// Text draws one line with its baseline at y.
func (p *Page) Text(text string, x, y float64, s Style) {
	l, err := shapeLine(text, s)
	if err != nil {
		p.fail(err)
		return
	}
	switch s.Align {
	case Center:
		x -= l.width / 2
	case Right:
		x -= l.width
	}
	var path Path
	for _, c := range l.clusters {
		path = append(path, c.path.Move(x, y)...)
		x += c.advance
	}
	p.Fill(path, p.colorOf(s))
}

// Lines breaks text to width. Line breaks of the text are kept; a word
// that is too wide alone gets a line of its own.
func Lines(text string, width float64, s Style) []string {
	var out []string
	for _, part := range strings.Split(strings.TrimSpace(strings.ReplaceAll(text, "\r\n", "\n")), "\n") {
		cur := ""
		for _, w := range strings.Fields(part) {
			if next := strings.TrimSpace(cur + " " + w); cur == "" || Width(next, s) <= width {
				cur = next
			} else {
				out = append(out, cur)
				cur = w
			}
		}
		if cur != "" {
			out = append(out, cur)
		}
	}
	return out
}

// Paragraph draws text broken to width, the first baseline at y, and
// returns the baseline the next line would have.
func (p *Page) Paragraph(text string, x, y, width float64, s Style) float64 {
	for _, l := range Lines(text, width, s) {
		p.Text(l, x, y, s.Fit(l, width))
		y += s.leading()
	}
	return y
}

// TextOnCircle draws one line around the circle of radius r, its middle at
// the top, or at the bottom, where it reads from left to right too. The
// baseline is on the circle at the top; at the bottom the letters stand on
// it from inside. rx and ry may differ: then it is an ellipse.
func (p *Page) TextOnCircle(text string, cx, cy, rx, ry float64, bottom bool, s Style) {
	l, err := shapeLine(text, s)
	if err != nil {
		p.fail(err)
		return
	}
	var path Path
	at := -l.width / 2 // along the line, 0 in the middle
	arc := newArc(rx, ry)
	for _, c := range l.clusters {
		mid := at + c.advance/2
		at += c.advance
		a := arc.angle(math.Abs(mid)) // from the top, clockwise
		if mid < 0 {
			a = -a
		}
		sin, cos := math.Sincos(a)
		x, y := cx+rx*sin, cy-ry*cos
		turn := math.Atan2(ry*sin, rx*cos) * 180 / math.Pi
		if bottom {
			y, turn = cy+ry*cos, -turn
		}
		path = append(path, c.path.Move(x-c.advance/2, y).Turn(turn, x, y)...)
	}
	p.Fill(path, p.colorOf(s))
}

// ArcWidth is the length of the upper part of an ellipse, degrees to each
// side of its top: the room TextOnCircle has.
func ArcWidth(rx, ry, degrees float64) float64 {
	a := newArc(rx, ry)
	return 2 * a.length[int(max(0, min(degrees, 180))/180*float64(len(a.length)-1))]
}

// arc measures an ellipse from its top.
type arc struct{ length []float64 }

func newArc(rx, ry float64) arc {
	const steps = 1440
	out := arc{make([]float64, steps+1)}
	for i := 1; i <= steps; i++ {
		s0, c0 := math.Sincos(float64(i-1) * math.Pi / steps)
		s1, c1 := math.Sincos(float64(i) * math.Pi / steps)
		out.length[i] = out.length[i-1] + math.Hypot(rx*(s1-s0), ry*(c1-c0))
	}
	return out
}

// angle is how far around the ellipse a length from the top reaches.
func (a arc) angle(length float64) float64 {
	n := len(a.length) - 1
	for i := 1; i <= n; i++ {
		if a.length[i] >= length {
			part := (length - a.length[i-1]) / (a.length[i] - a.length[i-1])
			return (float64(i-1) + part) * math.Pi / float64(n)
		}
	}
	return math.Pi
}
