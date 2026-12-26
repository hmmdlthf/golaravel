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
	if p := (Ad{Size: Story}).PicturePrompt(b, it, "in-use", "  on a\nwooden table "); p.Key != "in-use" || p.Height != 1800 || !strings.HasSuffix(p.Text, "\non a wooden table") {
		t.Fatalf("one picture: %+v", p)
	}
	if p := (Ad{}).PicturePrompt(b, it, "nonsense", ""); p.Key != PictureLooks()[0].Value || strings.Contains(p.Text, "WISH") {
		t.Fatalf("the usual look: %+v", p)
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

func TestLargeAds(t *testing.T) {
	b := Business{Name: "Clay & Co", Phone: "077 123 4567"}
	for _, c := range []struct {
		a     Ad
		w, h  float64
		scale int
	}{
		{Ad{Size: Banner}, 1800, 900, 1},
		{Ad{Size: RollUp}, 850, 2000, 1},
		{Ad{Size: Billboard}, 610, 305, 10}, // a tenth: a PDF holds 5 metres
		{Ad{Size: Banner, Width: 500, Height: 100}, 5000, 1000, 1},
		{Ad{Size: Banner, Width: 501, Height: 100}, 501, 100, 10},
		{Ad{Size: A4, Width: 500, Height: 100}, 210, 297, 1},
	} {
		p, err := c.a.Draw(b, cake(t))
		if err != nil {
			t.Fatal(err)
		}
		clean, _ := c.a.Clean(b)
		if p.W != c.w || p.H != c.h || clean.Scale() != c.scale {
			t.Errorf("%+v: %g × %g at 1:%d", c.a, p.W, p.H, clean.Scale())
		}
		if _, err := p.PDF(artwork.PDFOptions{Bleed: Bleed}); err != nil {
			t.Error(err)
		}
	}
	for field, a := range map[string]Ad{
		"width": {Size: Banner, Width: 5}, "height": {Size: Banner, Width: 2000, Height: 100},
	} {
		var problem *FieldError
		if _, err := a.Clean(b); !errors.As(err, &problem) || problem.Field != field {
			t.Errorf("%s: %v", field, err)
		}
	}
	if _, err := (Ad{Size: Banner, Height: 4000}).Clean(b); err == nil {
		t.Error("a banner 40 metres high")
	}
}

func TestAdAdvice(t *testing.T) {
	b := Business{Name: "Clay & Co"}
	advice := func(a Ad, wide int) string {
		t.Helper()
		var pic bytes.Buffer
		if err := jpeg.Encode(&pic, image.NewGray(image.Rect(0, 0, wide, wide)), nil); err != nil {
			t.Fatal(err)
		}
		it := cake(t)
		it.Photo = pic.Bytes()
		list, err := a.Advice(b, it)
		if err != nil {
			t.Fatal(err)
		}
		return strings.Join(list, "\n")
	}
	if got := advice(Ad{Size: Billboard, Headline: "Six words are read in passing"}, 1500); got != "" {
		t.Errorf("a good billboard: %s", got)
	}
	if got := advice(Ad{Size: Billboard, Headline: "Six words are read in passing", Text: "Three too many"}, 1500); !strings.Contains(got, "at most 7 words") || !strings.Contains(got, "It has 9 now") {
		t.Errorf("many words: %s", got)
	}
	for _, c := range []struct {
		size string
		wide int
		soft bool
	}{{A5, 400, true}, {A5, 1200, false}, {A3, 600, true}, {Billboard, 300, true}, {Square, 200, false}} {
		if got := advice(Ad{Size: c.size}, c.wide); strings.Contains(got, "too small") != c.soft {
			t.Errorf("%s with %d pixels: %q", c.size, c.wide, got)
		}
	}
}

func TestOffers(t *testing.T) {
	b := Business{Name: "Clay & Co"}
	it := Item{Name: "All pots", Price: "20% off", Photo: photo(t), Code: "POT20", Terms: "Until 31 December"}
	draw := func(a Ad, it Item) string {
		t.Helper()
		p, err := a.Draw(b, it)
		if err != nil {
			t.Fatal(err)
		}
		png, err := p.PreviewPNG(300)
		if err != nil {
			t.Fatal(err)
		}
		return string(png)
	}
	for _, size := range []string{A5, Square, Banner} {
		for _, style := range AdStyles {
			a := Ad{Size: size, Style: style.Value}
			noCode, noTerms := it, it
			noCode.Code, noTerms.Terms = "", ""
			if whole := draw(a, it); whole == draw(a, noCode) || whole == draw(a, noTerms) {
				t.Errorf("%s %s leaves out the code or the terms", size, style.Value)
			}
			a.Action = "Code: POT20"
			if draw(a, it) != draw(a, noCode) {
				t.Errorf("%s %s: the code isn't in place of the button", size, style.Value)
			}
		}
	}
	text := (Ad{Size: Billboard}).DesignPrompt(b, it).Text
	for _, want := range []string{"Design one finished billboard", "610 × 305 cm, landscape", "POT20", "Until 31 December"} {
		if !strings.Contains(text, want) {
			t.Errorf("the prompt lacks %q:\n%s", want, text)
		}
	}
	it.Text = "For every room"
	if draw(Ad{Text: it.Text}, it) != draw(Ad{}, it) || draw(Ad{Text: "Ours"}, it) == draw(Ad{}, it) {
		t.Error("the item's text isn't in place of an empty one")
	}
	if text := (Ad{}).DesignPrompt(b, it).Text; !strings.Contains(text, "- Text: For every room") {
		t.Error("the prompt lacks the item's text")
	}
	if text := (Ad{Size: Billboard}).DesignPrompt(b, it).Text; strings.Contains(text, "For every room") {
		t.Error("a billboard gets a text nobody asked for")
	}
	it.Terms = "🎂"
	if _, err := (Ad{}).Draw(b, it); err == nil {
		t.Error("terms that can't be printed")
	}
}
