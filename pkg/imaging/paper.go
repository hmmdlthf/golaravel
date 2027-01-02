package imaging

import (
	"image"
	"image/color"
	"slices"
)

// ClearPaper takes the paper away from a photo or a scan of something written
// or stamped on paper: what is left is the ink in its own colour, on nothing.
// The paper may be grey and darker on one side, as photos are. A picture that
// already has a clear background stays as it is.
func ClearPaper(src image.Image) *image.NRGBA {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	out := image.NewNRGBA(image.Rect(0, 0, w, h))
	clear := 0
	for y := range h {
		for x := range w {
			c := color.NRGBAModel.Convert(src.At(b.Min.X+x, b.Min.Y+y)).(color.NRGBA)
			if c.A < 128 {
				clear++
			}
			out.SetNRGBA(x, y, c)
		}
	}
	if clear*20 > w*h || w == 0 || h == 0 {
		return out
	}

	// the paper's colour in each part of the picture: what most of its bright
	// points have
	const parts = 12
	light := func(x0, y0, x1, y1 int) (c [3]float64) {
		var all [3][]uint8
		step := max(1, (x1-x0)*(y1-y0)/4000)
		for i := 0; i < (x1-x0)*(y1-y0); i += step {
			p := out.PixOffset(x0+i%(x1-x0), y0+i/(x1-x0))
			for k := range 3 {
				all[k] = append(all[k], out.Pix[p+k])
			}
		}
		for k := range 3 {
			slices.Sort(all[k])
			c[k] = max(1, float64(all[k][len(all[k])*8/10]))
		}
		return c
	}
	whole := light(0, 0, w, h)
	var paper [parts][parts][3]float64
	for j := range parts {
		for i := range parts {
			x0, y0 := i*w/parts, j*h/parts
			c := light(x0, y0, max(x0+1, (i+1)*w/parts), max(y0+1, (j+1)*h/parts))
			for k := range 3 {
				if c[k] < whole[k]*0.45 { // covered with ink
					c = whole
					break
				}
			}
			paper[j][i] = c
		}
	}
	at := func(x, y, k int) float64 { // smooth from part to part
		fx, fy := (float64(x)+0.5)*parts/float64(w)-0.5, (float64(y)+0.5)*parts/float64(h)-0.5
		i, j := min(max(int(fx), 0), parts-2), min(max(int(fy), 0), parts-2)
		tx, ty := min(max(fx-float64(i), 0), 1), min(max(fy-float64(j), 0), 1)
		return (paper[j][i][k]*(1-tx)+paper[j][i+1][k]*tx)*(1-ty) + (paper[j+1][i][k]*(1-tx)+paper[j+1][i+1][k]*tx)*ty
	}
	for y := range h {
		for x := range w {
			p := out.PixOffset(x, y)
			var c [3]float64
			least := 1.0
			for k := range 3 {
				c[k] = min(1, float64(out.Pix[p+k])/at(x, y, k))
				least = min(least, c[k])
			}
			a := min(1, max(0, (0.9-least)/0.3))
			for k := range 3 {
				v := 0.0
				if a > 0 { // without the paper that shines through
					v = min(1, max(0, (c[k]-(1-a))/a))
				}
				out.Pix[p+k] = uint8(v*255 + 0.5)
			}
			out.Pix[p+3] = uint8(a*float64(out.Pix[p+3]) + 0.5)
		}
	}
	return out
}
