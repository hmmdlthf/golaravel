package paneltheme

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"
)

// Picture draws a small panel in the theme as a PNG: side menu, top bar, two
// cards, a chart and a button. Empty colours are drawn as base's. It has no
// text, so it needs no fonts.
func (t Theme) Picture(width, height int, base Theme) ([]byte, error) {
	width, height = max(80, min(width, 1600)), max(60, min(height, 1200))
	pick := func(v ...string) rgb {
		for _, s := range v {
			if c, ok := parse(s); ok {
				return c
			}
		}
		return white
	}
	mode := t.Mode
	if mode == "" {
		mode = base.Mode
	}
	var bg, card, text, side, sideText, top, topText rgb
	if mode == "dark" {
		bg = pick(t.DarkBackground, base.DarkBackground, "#0F172A")
		card = pick(t.DarkSurface, base.DarkSurface, "#1E293B")
		text = pick(t.DarkText, base.DarkText, "#F8FAFC")
		side = pick(t.DarkSidebar, card.String())
		sideText = pick(t.DarkSidebarText, text.String())
		top, topText = card, text
	} else {
		bg = pick(t.Background, base.Background, "#F8FAFC")
		card = pick(t.Surface, base.Surface, "#FFFFFF")
		text = pick(t.Text, base.Text, "#0F172A")
		side = pick(t.Sidebar, card.String())
		sideText = pick(t.SidebarText, text.String())
		top = pick(t.Topbar, card.String())
		topText = pick(t.TopbarText, text.String())
	}
	primary := pick(t.Primary, base.Primary, "#4F46E5")
	accent := pick(t.Accent, base.Accent, "#7C3AED")
	radius := 10
	if t.Radius != nil {
		radius = *t.Radius
	} else if base.Radius != nil {
		radius = *base.Radius
	}
	shape := t.ButtonShape
	if shape == "" {
		shape = base.ButtonShape
	}

	// drawn on a 400 x 300 board, scaled to the size asked for
	c := canvas{img: image.NewRGBA(image.Rect(0, 0, width, height)), sx: float64(width) / 400, sy: float64(height) / 300}
	r := float64(radius)
	line := func(on, ink rgb) rgb { return on.mix(ink, 0.12) }
	c.box(0, 0, 400, 300, 0, bg)
	c.box(0, 0, 96, 300, 0, side)
	c.box(95, 0, 1, 300, 0, line(side, sideText))
	c.box(96, 0, 304, 36, 0, top)
	c.box(96, 35, 304, 1, 0, line(top, topText))
	c.box(12, 11, 16, 16, 5, primary)
	c.box(34, 16, 44, 6, 3, sideText)
	for i := range 6 {
		y := 48 + float64(i)*24
		ink, on := side.mix(sideText, 0.6), sideText
		if i == 1 {
			// the selected entry, as the admin draws it
			hue := primary
			if contrast(side, white) > readableLine || contrast(primary, side) < readableLine {
				hue = sideText
			}
			c.box(8, y-6, 80, 20, min(r, 10), side.mix(hue, 0.16))
			ink, on = hue, hue
		}
		c.box(16, y, 8, 8, 2, ink)
		c.box(30, y+1, 34+float64((i*13)%20), 6, 3, on.mix(side, 0.25))
	}
	c.box(112, 15, 70, 7, 3, topText)
	c.box(374, 10, 16, 16, 8, accent)

	muted := card.mix(text, 0.45)
	for i := range 2 {
		x := 112 + float64(i)*140
		c.box(x, 50, 130, 58, r, line(card, text))
		c.box(x+1, 51, 128, 56, r-1, card)
		c.box(x+12, 62, 46, 5, 2, muted)
		c.box(x+12, 78, 64, 12, 3, text)
		c.box(x+100, 62, 18, 18, 5, card.mix([]rgb{primary, accent}[i], 0.25))
	}
	c.box(112, 122, 270, 164, r, line(card, text))
	c.box(113, 123, 268, 162, r-1, card)
	c.box(126, 136, 80, 8, 3, text)
	br := min(r, 10)
	switch shape {
	case "pill":
		br = 10
	case "square":
		br = 0
	}
	c.box(312, 132, 56, 20, br, primary)
	c.box(324, 139, 32, 5, 2, white)
	for i, h := range []float64{34, 58, 46, 78, 62, 92, 70} {
		hue := primary
		if i%2 == 1 {
			hue = accent
		}
		c.box(130+float64(i)*35, 272-h, 20, h, min(r/3, 5), card.mix(hue, 0.85))
	}
	var b bytes.Buffer
	err := png.Encode(&b, c.img)
	return b.Bytes(), err
}

type canvas struct {
	img    *image.RGBA
	sx, sy float64
}

// box fills a rounded rectangle, with smooth edges.
func (c canvas) box(x, y, w, h, r float64, col rgb) {
	x, w, y, h = x*c.sx, w*c.sx, y*c.sy, h*c.sy
	r = max(0, min(r*min(c.sx, c.sy), w/2, h/2))
	b := c.img.Bounds()
	for py := max(0, int(y)); py < min(b.Max.Y, int(math.Ceil(y+h))); py++ {
		for px := max(0, int(x)); px < min(b.Max.X, int(math.Ceil(x+w))); px++ {
			// distance from the pixel's middle to the shape's edge
			dx := math.Abs(float64(px)+0.5-(x+w/2)) - (w/2 - r)
			dy := math.Abs(float64(py)+0.5-(y+h/2)) - (h/2 - r)
			d := math.Hypot(max(dx, 0), max(dy, 0)) + min(max(dx, dy), 0) - r
			cover := max(0, min(1, 0.5-d))
			if cover == 0 {
				continue
			}
			old := c.img.RGBAAt(px, py)
			m := rgb{old.R, old.G, old.B}.mix(col, cover)
			c.img.SetRGBA(px, py, color.RGBA{m.r, m.g, m.b, 255})
		}
	}
}
