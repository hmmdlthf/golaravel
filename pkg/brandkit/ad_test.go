package brandkit

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"strings"
	"testing"

	"github.com/hmmdlthf/golaravel/pkg/artwork"
)

func photo(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 40, 30))
	for i := range img.Pix {
		img.Pix[i] = 255
	}
	for x := range 40 {
		img.Set(x, 15, color.RGBA{200, 20, 20, 255})
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, nil); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func cake(t *testing.T) Item {
	return Item{Name: "Butter cake, 1 kg", Price: "Rs. 1,250", OldPrice: "Rs. 1,500", Photo: photo(t), Link: "https://clay.example/products/cake"}
}

func TestAdDrawsEverySizeAndLook(t *testing.T) {
	b := Business{Name: "Clay & Co", Phone: "077 123 4567", Website: "clay.example", Color: "#FACC15"}
	for _, size := range AdSizes {
		for _, style := range AdStyles {
			for name, a := range map[string]Ad{
				"full":  {Headline: "Baked fresh every morning", Text: strings.Repeat("Soft and rich. ", 16), Action: "Order today"},
				"bare":  {HidePrice: true, HideQR: true, HideLogo: true, WholePhoto: true},
				"long":  {Headline: strings.Repeat("W", 80), Price: strings.Repeat("9", 40), Action: strings.Repeat("W", 40)},
				"සිංහල": {Headline: "නැවුම් බටර් කේක්", Text: "සෑම උදෑසනකම", Serif: true},
			} {
				a.Size, a.Style = size.Value, style.Value
				p, err := a.Draw(b, cake(t))
				if err != nil {
					t.Fatalf("%s %s %s: %v", size.Value, style.Value, name, err)
				}
				if !Printed(size.Value) {
					img, err := p.Raster(AdDPI(size.Value))
					if err != nil {
						t.Fatal(err)
					}
					if img.Bounds().Dx() != 1080 {
						t.Errorf("%s is %d pixels wide, want 1080", size.Value, img.Bounds().Dx())
					}
				}
			}
		}
	}
}

func TestAdPrice(t *testing.T) {
	it := cake(t)
	if got := (Ad{}).PriceOf(it); got != "Rs. 1,250" {
		t.Errorf("price = %q", got)
	}
	if got := (Ad{Price: "Rs. 999"}).PriceOf(it); got != "Rs. 999" {
		t.Errorf("typed price = %q", got)
	}
	if got := (Ad{Price: "Rs. 999", HidePrice: true}).PriceOf(it); got != "" {
		t.Errorf("hidden price = %q", got)
	}
}

func TestAdProblems(t *testing.T) {
	b, it := Business{Name: "Clay & Co"}, cake(t)
	noPhoto, badPhoto, emoji := it, it, it
	noPhoto.Photo, badPhoto.Photo, emoji.Name = nil, []byte("GIF?"), "Cake 🎂"
	for want, c := range map[string]struct {
		ad Ad
		it Item
	}{
		"size":     {Ad{Size: "a0"}, it},
		"style":    {Ad{Style: "loud"}, it},
		"color":    {Ad{Color: "red"}, it},
		"text":     {Ad{Text: strings.Repeat("a", 241)}, it},
		"picture":  {Ad{}, noPhoto},
		"picture ": {Ad{}, badPhoto},
		"headline": {Ad{}, emoji},
	} {
		_, err := c.ad.Draw(b, c.it)
		var bad *FieldError
		if !errors.As(err, &bad) || bad.Field != strings.TrimSpace(want) {
			t.Errorf("%s: %v", want, err)
		}
	}
}

func TestAdQROnlyOnPaper(t *testing.T) {
	d := adDrawing{Ad: Ad{Size: A4}, it: cake(t)}
	if d.qr() == "" {
		t.Error("a poster has no QR code")
	}
	if d.Size = Story; d.qr() != "" {
		t.Error("a story has a QR code")
	}
	if d.Size, d.HideQR = A4, true; d.qr() != "" {
		t.Error("the QR code can't be left out")
	}
}

func TestAdPrompts(t *testing.T) {
	b, it := Business{Name: "Clay & Co", Phone: "077 123 4567", Color: "#b45309"}, cake(t)
	it.Description = "With real butter."
	p := Ad{Size: Square, Headline: "Fresh today", HidePrice: true}.DesignPrompt(b, it).Text
	for _, want := range []string{"1080 × 1080 pixels", "Headline: Fresh today", "Product: Butter cake, 1 kg", "077 123 4567", "#B45309", "With real butter."} {
		if !strings.Contains(p, want) {
			t.Errorf("the prompt misses %q:\n%s", want, p)
		}
	}
	if strings.Contains(p, "1,250") {
		t.Error("the prompt has the hidden price")
	}
	list := Ad{}.PicturePrompts(b, it)
	if len(list) != 3 || !strings.Contains(list[2].Text, "#B45309") || !strings.Contains(list[0].Text, "No added text") {
		t.Errorf("picture prompts = %+v", list)
	}
}

func TestAdBleeds(t *testing.T) {
	p, err := Ad{Style: BoldAd}.Draw(Business{Name: "Clay"}, cake(t))
	if err != nil {
		t.Fatal(err)
	}
	pdf, err := p.PDF(artwork.PDFOptions{Bleed: Bleed})
	if err != nil || !bytes.HasPrefix(pdf, []byte("%PDF")) {
		t.Fatalf("pdf: %v", err)
	}
}
