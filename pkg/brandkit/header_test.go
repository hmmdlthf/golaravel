package brandkit

import (
	"archive/zip"
	"bytes"
	"errors"
	"os"
	"strings"
	"testing"

	"github.com/hmmdlthf/golaravel/pkg/artwork"
)

func demoLogo(t *testing.T) []byte {
	t.Helper()
	p := artwork.New(40, 40)
	p.Fill(artwork.Rect(2, 2, 36, 36, 9), "#F97316")
	p.Fill(artwork.Star(20, 20, 13), "#FFFFFF")
	png, err := p.PNG(200)
	if err != nil {
		t.Fatal(err)
	}
	return png
}

func demoBusiness(t *testing.T) Business {
	return Business{Name: "Lanka Cloud Works", LegalName: "Lanka Cloud Works (Pvt) Ltd", CompanyNo: "PV 00123456", TaxNo: "123456789-7000",
		Phone: "+94 11 234 5678", Email: "hello@example.com", Website: "https://www.example.com/", Address: "12 Lake Road,\nColombo 03", Color: "#1E0554", Logo: demoLogo(t)}
}

func TestHeader(t *testing.T) {
	b := demoBusiness(t)
	designs := map[string]Header{
		"blend":   {Style: Band, Color: "#1E0554", Color2: "#7A1E8C", Accent: "#F97316", Tagline: "Software for shops", Mark: MarkName, Corner: true},
		"classic": {Style: Classic, Tagline: "Software for shops", Mark: MarkLogo},
		"minimal": {Style: Minimal, Serif: true, Top: []string{DetailWebsite, DetailPhone}, Bottom: []string{}},
		"long":    {Style: Band, Title: "The Very Long Name Of A Trading And Manufacturing Company Of Colombo", Top: []string{}, HideLogo: true},
		"sinhala": {Style: Classic, Title: "ලංකා ක්ලවුඩ්", Tagline: "தமிழ்"},
	}
	for name, h := range designs {
		pages, err := h.Draw(b, "Proposal")
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(pages) != 2 || pages[0].W != 210 || pages[0].H != 297 {
			t.Errorf("%s: pages %v", name, pages)
		}
		s, err := h.Sheet(b, "Proposal")
		if err != nil {
			t.Fatal(name, err)
		}
		css := string(s.CSS(`C-1"}</style>`))
		for _, want := range []string{"@page:first", "counter(pages)", `C-1\"} /style `} {
			if !strings.Contains(css, want) {
				t.Errorf("%s: css has no %q", name, want)
			}
		}
		if strings.Contains(css, "</") {
			t.Errorf("%s: css can end the style", name)
		}
		if !strings.Contains(string(s.Head()), `alt="`) || (s.Behind() == "") != (h.Mark == "" && !h.Corner) {
			t.Errorf("%s: head %.80s, behind %.80s", name, s.Head(), s.Behind())
		}
		if dir := os.Getenv("HEADER_OUT"); dir != "" { // to look at
			for i, p := range pages {
				png, err := p.PreviewPNG(1100)
				if err != nil {
					t.Fatal(err)
				}
				_ = os.WriteFile(dir+"/"+name+string(rune('1'+i))+".png", png, 0o600)
			}
			body := strings.Repeat("<p>Dear customer, this is a paragraph that is long enough to fill more than one line of the paper it is printed on.</p>", 40)
			_ = os.WriteFile(dir+"/"+name+".html", []byte(`<!doctype html><style>body{margin:0;font:11pt/1.5 sans-serif}`+string(s.CSS("Ref 12"))+`</style><article class="lh">`+
				string(s.Behind()+s.Head())+`<div class="lh-in">`+body+`</div>`+string(s.Foot())+`</article>`), 0o600)
		}
	}
}

func TestHeaderDetails(t *testing.T) {
	b := demoBusiness(t)
	h := Header{Top: []string{DetailTaxNo, DetailPhone}, Phone: "077 000 0000"}
	h, err := h.Clean(b)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(h.details(b, h.top()), "|"); got != "077 000 0000|Tax No. 123456789-7000" {
		t.Errorf("details %q", got)
	}
	if got := strings.Join(h.details(b, h.bottom()), "|"); got != "Lanka Cloud Works (Pvt) Ltd|Reg. No. PV 00123456|Tax No. 123456789-7000" {
		t.Errorf("foot %q", got)
	}
	for field, bad := range map[string]Header{"style": {Style: "x"}, "color2": {Color2: "red"}, "top": {Top: []string{"x"}}, "mark": {Mark: "x"},
		"room": {Preprinted: true, Room: 5}, "tagline": {Tagline: "😀"}} {
		var f *FieldError
		if _, err := bad.Clean(b); !errors.As(err, &f) || f.Field != field {
			t.Errorf("%s: %v", field, err)
		}
	}
}

func TestHeaderPreprinted(t *testing.T) {
	s, err := Header{Preprinted: true}.Sheet(demoBusiness(t), "")
	if err != nil {
		t.Fatal(err)
	}
	if s.Head() != "" || s.Foot() != "" || !strings.Contains(string(s.CSS("")), "@page:first{margin-top:45.0mm") {
		t.Error("paper with its own head must stay empty")
	}
}

func TestHeaderDOCX(t *testing.T) {
	data, err := NewHeader(demoBusiness(t)).DOCX(demoBusiness(t), "Letter")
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
	for _, want := range []string{"word/header1.xml", "word/header2.xml", "word/media/letterhead2.png", "word/_rels/header2.xml.rels"} {
		if !strings.Contains(names, want) {
			t.Errorf("no %s in %s", want, names)
		}
	}
}

func TestPictureSeal(t *testing.T) {
	scan := artwork.New(60, 40)
	scan.Fill(artwork.Rect(0, 0, 60, 40), "#FFFFFF")
	scan.Fill(artwork.Ring(30, 20, 15, 15, 3), "#1F3A8A")
	png, err := scan.PNG(200)
	if err != nil {
		t.Fatal(err)
	}
	pic, err := SealPicture(png)
	if err != nil {
		t.Fatal(err)
	}
	page, err := Seal{Kind: PictureSeal, Picture: pic}.Draw(Business{})
	if err != nil {
		t.Fatal(err)
	}
	img, err := page.Raster(200)
	if err != nil {
		t.Fatal(err)
	}
	if page.W != 40 || page.H < 39 || page.H > 41 {
		t.Errorf("not cut to the ink: %g × %g", page.W, page.H)
	}
	if _, _, _, a := img.At(img.Bounds().Dx()/2, img.Bounds().Dy()/2).RGBA(); a != 0 {
		t.Error("the paper in the middle is still there")
	}
	var f *FieldError
	if _, err := SealPicture([]byte("x")); !errors.As(err, &f) || f.Field != "picture" {
		t.Error(err)
	}
	if _, err := (Seal{Kind: PictureSeal}).Clean(Business{}); !errors.As(err, &f) || f.Field != "picture" {
		t.Error(err)
	}
}
