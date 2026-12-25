package seo

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"

	"github.com/hmmdlthf/golaravel/pkg/imaging"
)

// The size messaging apps and social networks show a link's picture in.
const (
	ShareWidth  = 1200
	ShareHeight = 630
)

// ShareImage makes a link preview's picture: a JPEG of 1200 × 630 pixels,
// which every messaging app shows and which stays small enough for WhatsApp.
// A picture about that shape fills it, with a little cut off the edges. Any
// other (a logo, a square product photo) is shown whole on background (nil:
// white).
func ShareImage(img image.Image, background color.Color) ([]byte, error) {
	if background == nil {
		background = color.White
	}
	canvas := image.NewRGBA(image.Rect(0, 0, ShareWidth, ShareHeight))
	draw.Draw(canvas, canvas.Bounds(), image.NewUniform(background), image.Point{}, draw.Src)

	b := img.Bounds()
	mode, w, h := imaging.Fit, ShareWidth, ShareHeight
	if ratio := float64(b.Dx()) / float64(max(1, b.Dy())); ratio >= 1.45 && ratio <= 2.4 && b.Dx() >= ShareWidth/2 {
		mode = imaging.Cover
	} else if b.Dx() < ShareWidth/2 {
		// a small logo isn't enlarged; leave it some air
		w, h = ShareWidth*3/4, ShareHeight*3/4
	}
	img = imaging.Resize(img, w, h, mode)
	if mode == imaging.Cover && img.Bounds().Dx() < ShareWidth {
		img = imaging.Enlarge(img, ShareWidth, ShareHeight)
	}
	r := img.Bounds()
	at := image.Pt((ShareWidth-r.Dx())/2, (ShareHeight-r.Dy())/2)
	draw.Draw(canvas, r.Sub(r.Min).Add(at), img, r.Min, draw.Over)

	var buf bytes.Buffer
	if err := imaging.Encode(&buf, canvas, imaging.JPEG, 82); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
