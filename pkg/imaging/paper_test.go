package imaging

import (
	"image"
	"image/color"
	"testing"
)

func TestClearPaper(t *testing.T) {
	// grey paper that gets darker to the right, with blue ink on both sides
	img := image.NewNRGBA(image.Rect(0, 0, 400, 200))
	for y := range 200 {
		for x := range 400 {
			g := uint8(215 - x/4)
			c := color.NRGBA{g, g, g - 10, 255}
			if (x > 40 && x < 60 || x > 340 && x < 360) && y > 50 && y < 150 {
				c = color.NRGBA{20, 30, 120, 255}
			}
			img.SetNRGBA(x, y, c)
		}
	}
	out := ClearPaper(img)
	for _, p := range []image.Point{{5, 5}, {200, 100}, {395, 195}, {300, 20}} {
		if a := out.NRGBAAt(p.X, p.Y).A; a != 0 {
			t.Errorf("paper at %v is still there: %d", p, a)
		}
	}
	for _, p := range []image.Point{{50, 100}, {350, 100}} {
		if c := out.NRGBAAt(p.X, p.Y); c.A != 255 || c.B < c.R+50 {
			t.Errorf("ink at %v: %v", p, c)
		}
	}
	// a clear background stays
	for y := range 200 {
		for x := range 200 {
			img.SetNRGBA(x, y, color.NRGBA{})
		}
	}
	if c := ClearPaper(img).NRGBAAt(300, 100); c != img.NRGBAAt(300, 100) {
		t.Error(c)
	}
}
