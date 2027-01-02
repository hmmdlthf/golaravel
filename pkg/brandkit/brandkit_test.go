package brandkit_test

import (
	"archive/zip"
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/hmmdlthf/golaravel/pkg/artwork"
	"github.com/hmmdlthf/golaravel/pkg/brandkit"
)

func shop(t *testing.T) brandkit.Business {
	t.Helper()
	p := artwork.New(20, 20)
	p.Fill(artwork.Ellipse(10, 10, 9, 9), "#C2410C")
	logo, err := p.PNG(200)
	if err != nil {
		t.Fatal(err)
	}
	return brandkit.Business{Name: "Clay & Co", LegalName: "Clay & Co (Pvt) Ltd", CompanyNo: "PV 00123456", TaxNo: "134567890-7000",
		Address: "12 Galle Road,\nColombo 03", Phone: "+94 77 123 4567", Email: "hello@clay.example", Website: "https://clay.example/",
		Color: "#9A3412", Logo: logo, LogoURL: "https://clay.example/logo.png"}
}

func field(t *testing.T, err error) string {
	t.Helper()
	var f *brandkit.FieldError
	if !errors.As(err, &f) || !errors.Is(err, brandkit.ErrInvalid) {
		t.Fatalf("got %v, want a FieldError", err)
	}
	return f.Field
}

func TestEverySealStartsReady(t *testing.T) {
	b := shop(t)
	for _, k := range brandkit.SealKinds {
		for _, logo := range []bool{false, true} {
			s := brandkit.NewSeal(k.Value, b)
			s.Logo = logo
			if k.Value == brandkit.PictureSeal {
				s.Size = 40
				var err error
				if s.Picture, err = brandkit.SealPicture(b.Logo); err != nil {
					t.Fatal(err)
				}
			}
			p, err := s.Draw(b)
			if err != nil {
				t.Errorf("%s: %v", k.Value, err)
				continue
			}
			if p.W != float64(s.Size) {
				t.Errorf("%s is %g mm wide, not %d", k.Value, p.W, s.Size)
			}
			if _, err := p.SVG(); err != nil {
				t.Errorf("%s: %v", k.Value, err)
			}
		}
	}
}

func TestSealRules(t *testing.T) {
	b := shop(t)
	company := brandkit.NewSeal(brandkit.CompanySeal, b)
	for name, c := range map[string]struct {
		change func(*brandkit.Seal)
		field  string
	}{
		"no number":     {func(s *brandkit.Seal) { s.Number = "" }, "number"},
		"kind":          {func(s *brandkit.Seal) { s.Kind = "police" }, "kind"},
		"shape":         {func(s *brandkit.Seal) { s.Shape = "heart" }, "shape"},
		"too wide":      {func(s *brandkit.Seal) { s.Size = 200 }, "size"},
		"colour":        {func(s *brandkit.Seal) { s.Color = "blue" }, "color"},
		"emoji":         {func(s *brandkit.Seal) { s.Middle = "😀" }, "middle"},
		"date":          {func(s *brandkit.Seal) { s.Date = "tomorrow" }, "date"},
		"long name":     {func(s *brandkit.Seal) { s.Name = strings.Repeat("Long name ", 11) }, "name"},
		"round address": {func(s *brandkit.Seal) { s.Kind = brandkit.AddressStamp }, "shape"},
		"no word":       {func(s *brandkit.Seal) { s.Kind, s.Middle = brandkit.WordStamp, "" }, "middle"},
	} {
		s := company
		c.change(&s)
		if _, err := s.Draw(b); err == nil {
			t.Errorf("%s: must be refused", name)
		} else if got := field(t, err); got != c.field {
			t.Errorf("%s: the problem is at %q, want %q", name, got, c.field)
		}
	}

	// someone without a company has a stamp without a number
	b.CompanyNo = ""
	if _, err := brandkit.NewSeal(brandkit.BusinessStamp, b).Draw(b); err != nil {
		t.Error(err)
	}
	if _, err := company.Draw(brandkit.Business{}); err == nil || field(t, err) != "name" {
		t.Errorf("no name: %v", err)
	}
}

func TestPapers(t *testing.T) {
	full := shop(t)
	bare := brandkit.Business{Name: "Clay"}
	for _, b := range []brandkit.Business{full, bare} {
		for _, k := range brandkit.PaperKinds {
			for _, st := range brandkit.PaperStyles {
				p := brandkit.NewPaper(k.Value, b)
				p.Style, p.Person = st.Value, "Nimal Perera"
				if k.Value == brandkit.Signature {
					if _, err := p.SignatureHTML(b); err != nil {
						t.Errorf("%s %s: %v", k.Value, st.Value, err)
					}
					continue
				}
				pages, err := p.Draw(b)
				if err != nil {
					t.Errorf("%s %s: %v", k.Value, st.Value, err)
					continue
				}
				if want := map[string]int{brandkit.Card: 2}[k.Value]; want != 0 && len(pages) != want {
					t.Errorf("%s has %d pages", k.Value, len(pages))
				}
				if _, err := artwork.PDF(artwork.PDFOptions{Bleed: brandkit.Bleed}, pages...); err != nil {
					t.Error(err)
				}
			}
		}
	}
	p := brandkit.NewPaper(brandkit.Card, full)
	p.Size = "10x10"
	if _, err := p.Draw(full); err == nil || field(t, err) != "size" {
		t.Errorf("size: %v", err)
	}
	full.Logo = []byte("broken")
	if _, err := brandkit.NewPaper(brandkit.Letterhead, full).Draw(full); err == nil || field(t, err) != "logo" {
		t.Errorf("logo: %v", err)
	}
}

func TestCardSheetIsA4(t *testing.T) {
	b := shop(t)
	pages, err := brandkit.NewPaper(brandkit.Card, b).Draw(b)
	if err != nil {
		t.Fatal(err)
	}
	sheets := brandkit.CardSheet(pages[0], pages[1])
	if len(sheets) != 2 || sheets[0].W != 210 || sheets[0].H != 297 || sheets[1].Err() != nil {
		t.Errorf("%d sheets", len(sheets))
	}
}

func TestLetterheadDOCX(t *testing.T) {
	b := shop(t)
	pages, err := brandkit.NewPaper(brandkit.Letterhead, b).Draw(b)
	if err != nil {
		t.Fatal(err)
	}
	data, err := brandkit.LetterheadDOCX(pages[0])
	if err != nil {
		t.Fatal(err)
	}
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	names := ""
	for _, f := range z.File {
		names += f.Name + " "
	}
	if !strings.HasPrefix(names, "[Content_Types].xml ") || !strings.Contains(names, "word/header1.xml") || !strings.Contains(names, "word/media/letterhead.png") {
		t.Errorf("files: %s", names)
	}
}

func TestSignatureEscapes(t *testing.T) {
	b := shop(t)
	b.LogoURL = "javascript:alert(1)"
	p := brandkit.NewPaper(brandkit.Signature, b)
	if _, err := p.SignatureHTML(b); err == nil || field(t, err) != "person" {
		t.Errorf("no person: %v", err)
	}
	p.Person = `<script>"x"`
	html, err := p.SignatureHTML(b)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(html, "<script>") || strings.Contains(html, "javascript:") {
		t.Errorf("unsafe: %s", html)
	}
	if !strings.Contains(html, "Clay &amp; Co") || !strings.Contains(html, `href="tel:+94771234567"`) || !strings.Contains(html, `href="https://clay.example"`) {
		t.Errorf("missing parts: %s", html)
	}
}
