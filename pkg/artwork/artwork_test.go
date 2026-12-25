package artwork_test

import (
	"bytes"
	"encoding/xml"
	"image/png"
	"io"
	"math"
	"strings"
	"testing"

	"github.com/hmmdlthf/golaravel/pkg/artwork"
)

func alphaAt(t *testing.T, p *artwork.Page, x, y float64) uint8 {
	t.Helper()
	img, err := p.Raster(254) // 10 dots a millimetre
	if err != nil {
		t.Fatal(err)
	}
	return img.RGBAAt(int(x*10), int(y*10)).A
}

func TestRingsAndFramesHaveHoles(t *testing.T) {
	p := artwork.New(40, 20)
	p.Fill(artwork.Ring(10, 10, 10, 10, 2), "#FF0000")
	p.Fill(artwork.Frame(20, 0, 20, 20, 3, 2), "#00FF00")
	for _, c := range []struct {
		x, y float64
		want uint8
	}{{1, 10, 255}, {10, 10, 0}, {21, 10, 255}, {30, 10, 0}, {0.2, 0.2, 0}} {
		if got := alphaAt(t, p, c.x, c.y); got != c.want {
			t.Errorf("at %g, %g: alpha %d, want %d", c.x, c.y, got, c.want)
		}
	}
}

func TestPlaceCutDropsTheBleed(t *testing.T) {
	card := artwork.New(10, 10)
	card.Fill(artwork.Rect(-3, -3, 16, 16), "#000000")
	whole, cut := artwork.New(30, 30), artwork.New(30, 30)
	whole.Place(card, 10, 10)
	cut.PlaceCut(card, 10, 10)
	if alphaAt(t, whole, 8, 15) != 255 || alphaAt(t, cut, 8, 15) != 0 || alphaAt(t, cut, 15, 15) != 255 {
		t.Error("Place keeps the bleed, PlaceCut cuts it off")
	}
	svg, err := cut.SVG()
	if err != nil || !bytes.Contains(svg, []byte(`clip-path="url(#c1)"`)) {
		t.Errorf("the SVG isn't cut: %v", err)
	}
}

func TestText(t *testing.T) {
	small, large := artwork.Style{Size: 10}, artwork.Style{Size: 20}
	if a, b := artwork.Width("Clay & Co", small), artwork.Width("Clay & Co", large); math.Abs(b-2*a) > 0.001 || a <= 0 {
		t.Errorf("widths %g and %g", a, b)
	}
	if w := artwork.Width("A long name", large.Fit("A long name", 12)); w > 12.001 || w < 11.9 {
		t.Errorf("fitted to %g mm, not 12", w)
	}
	if got := artwork.Lines("one two three\nfour", artwork.Width("one two", small), small); strings.Join(got, "|") != "one two|three|four" {
		t.Errorf("lines %q", got)
	}
	for _, s := range []string{"Clay & Co", "සමාගම", "நிறுவனம்", "شركة", "Ünïcödé Ω Ж"} {
		if !artwork.Drawable(s) {
			t.Errorf("%q can be drawn", s)
		}
	}
	if artwork.Drawable("Hi 😀") {
		t.Error("an emoji can't be drawn")
	}
}

func TestTextOnCircleStaysInItsHalf(t *testing.T) {
	for _, low := range []bool{false, true} {
		p := artwork.New(40, 40)
		p.TextOnCircle("COMPANY", 20, 20, 15, 15, low, artwork.Style{Size: 10})
		img, err := p.Raster(127)
		if err != nil {
			t.Fatal(err)
		}
		top, bottom := 0, 0
		for y := range 200 {
			for x := range 200 {
				if img.RGBAAt(x, y).A > 0 {
					if y < 100 {
						top++
					} else {
						bottom++
					}
				}
			}
		}
		if low != (bottom > 0) || low == (top > 0) {
			t.Errorf("low %v: %d dots above, %d below the middle", low, top, bottom)
		}
	}
}

func TestSaves(t *testing.T) {
	pic := artwork.New(5, 5)
	pic.Fill(artwork.Ellipse(2.5, 2.5, 2, 2), "#123456")
	logo, err := pic.PNG(300)
	if err != nil {
		t.Fatal(err)
	}
	p := artwork.New(90, 50)
	p.Fill(artwork.Rect(0, 0, 90, 50, 2), "#FFFFFF")
	p.Text("Clay & Co", 5, 10, artwork.Style{Size: 12})
	p.Image(logo, 5, 20, 10, 10, artwork.Contain)
	p.QR("https://clay.example", 60, 20, 20, "#000000", "#FFFFFF")

	svg, err := p.SVG()
	if err != nil {
		t.Fatal(err)
	}
	for d := xml.NewDecoder(bytes.NewReader(svg)); ; {
		if _, err := d.Token(); err == io.EOF {
			break
		} else if err != nil {
			t.Fatalf("the SVG is broken: %v", err)
		}
	}
	if !bytes.Contains(svg, []byte(`width="90mm" height="50mm"`)) || bytes.Contains(svg, []byte("<text")) {
		t.Error("the SVG has its real size, and shapes instead of letters")
	}

	data, err := p.PreviewPNG(450)
	if err != nil {
		t.Fatal(err)
	}
	if img, err := png.Decode(bytes.NewReader(data)); err != nil || img.Bounds().Dx() != 450 || img.Bounds().Dy() != 250 {
		t.Errorf("preview %v, %v", img, err)
	}

	pdf, err := p.PDF(artwork.PDFOptions{Title: "Card", Bleed: 3})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"%PDF-", "/MediaBox [0 0 272.126 158.7402]", "/TrimBox [8.5039 8.5039 263.622 150.2362]", "/SMask", "%%EOF"} {
		if !bytes.Contains(pdf, []byte(want)) {
			t.Errorf("the PDF has no %s", want)
		}
	}
	if _, err := p.PNG(1e6); err == nil {
		t.Error("a picture of this size must be refused")
	}
}

func TestTheFirstProblemIsKept(t *testing.T) {
	p := artwork.New(10, 10)
	p.Fill(artwork.Rect(0, 0, 1, 1), "red")
	p.Image([]byte("no picture"), 0, 0, 1, 1, artwork.Cover)
	if _, err := p.SVG(); err == nil || !strings.Contains(err.Error(), "red") {
		t.Errorf("got %v", err)
	}
	if _, err := artwork.New(0, 10).PNG(100); err == nil {
		t.Error("a page needs a width")
	}
}

func TestReadableOn(t *testing.T) {
	if artwork.ReadableOn("#1F3A8A") != "#FFFFFF" || artwork.ReadableOn("#FDE68A") != "#000000" {
		t.Error("white on dark blue, black on light yellow")
	}
}
