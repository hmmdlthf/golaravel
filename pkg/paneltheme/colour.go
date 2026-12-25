package paneltheme

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

type rgb struct{ r, g, b uint8 }

func (c rgb) String() string { return fmt.Sprintf("#%02X%02X%02X", c.r, c.g, c.b) }

// parse reads "#RGB" and "#RRGGBB", with or without the "#".
func parse(s string) (rgb, bool) {
	s = strings.TrimPrefix(strings.TrimSpace(s), "#")
	if len(s) == 3 {
		s = string([]byte{s[0], s[0], s[1], s[1], s[2], s[2]})
	}
	if len(s) != 6 {
		return rgb{}, false
	}
	n, err := strconv.ParseUint(s, 16, 32)
	if err != nil {
		return rgb{}, false
	}
	return rgb{uint8(n >> 16), uint8(n >> 8), uint8(n)}, true
}

func (c rgb) luminance() float64 {
	f := func(v uint8) float64 {
		x := float64(v) / 255
		if x <= 0.04045 {
			return x / 12.92
		}
		return math.Pow((x+0.055)/1.055, 2.4)
	}
	return 0.2126*f(c.r) + 0.7152*f(c.g) + 0.0722*f(c.b)
}

// mix moves c towards o: 0 is c, 1 is o.
func (c rgb) mix(o rgb, by float64) rgb {
	f := func(a, b uint8) uint8 { return uint8(math.Round(float64(a) + (float64(b)-float64(a))*by)) }
	return rgb{f(c.r, o.r), f(c.g, o.g), f(c.b, o.b)}
}

// Contrast is the WCAG contrast of two colours, from 1 to 21 (0 when one is
// not a colour). Body text needs 4.5.
func Contrast(a, b string) float64 {
	x, ok1 := parse(a)
	y, ok2 := parse(b)
	if !ok1 || !ok2 {
		return 0
	}
	return contrast(x, y)
}

func contrast(a, b rgb) float64 {
	x, y := a.luminance(), b.luminance()
	if x < y {
		x, y = y, x
	}
	return (x + 0.05) / (y + 0.05)
}

var (
	white = rgb{255, 255, 255}
	black = rgb{0, 0, 0}
)

// darkenFor darkens c until it reads on "on".
func darkenFor(c, on string, want float64) string {
	from, ok1 := parse(c)
	bg, ok2 := parse(on)
	if !ok1 || !ok2 {
		return c
	}
	for i := 0; i <= 50; i++ {
		if m := from.mix(black, float64(i)/50); contrast(m, bg) >= want {
			return m.String()
		}
	}
	return black.String()
}

// inkFor returns text when it reads on every background given, else text
// moved towards black or white until it does. Without text it is near black
// or near white. Backgrounds that are empty don't count; without any, text
// stays as it is.
func inkFor(text string, backgrounds ...string) string {
	var bgs []rgb
	for _, b := range backgrounds {
		if c, ok := parse(b); ok {
			bgs = append(bgs, c)
		}
	}
	if len(bgs) == 0 {
		return text
	}
	worst := func(c rgb) float64 {
		w := 21.0
		for _, b := range bgs {
			w = min(w, contrast(c, b))
		}
		return w
	}
	end := white
	if worst(black) >= worst(white) {
		end = black
	}
	from, ok := parse(text)
	if !ok {
		from = end.mix(bgs[0], 0.1)
	}
	for i := 0; i <= 20; i++ {
		if m := from.mix(end, float64(i)/20); worst(m) >= readableText {
			return m.String()
		}
	}
	return end.String()
}
