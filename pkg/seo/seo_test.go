package seo

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"strings"
	"testing"
)

const doc = `<!DOCTYPE html>
<html><HEAD>
  <base href="/app/">
  <meta charset="UTF-8">
  <Title>GoPOS & co</Title>
  <meta content="old words" name="Description">
  <meta property="og:image" content="/old.webp"><meta property="og:image:width" content="5">
  <link rel="shortcut icon" href="/old.ico">
  <link rel="stylesheet" href="/a.css">
  <script>var t = '<title>kept</title></head>';</script>
</HEAD>
<body><title>also kept</title></body></html>`

func TestApplyReplacesWhatItSets(t *testing.T) {
	out := string(Apply([]byte(doc), Page{
		Title: `Tom's "Shop" </title><script>`, Description: "New\n  words", URL: "https://shop.test/",
		Image: "https://shop.test/share.jpg", ImageWidth: 1200, ImageHeight: 630, Icon: "/icon.png",
		Verify: Verification{Google: "abc"},
	}))
	for _, want := range []string{
		`<title>Tom&#39;s &#34;Shop&#34; &lt;/title&gt;&lt;script&gt;</title>`,
		`<meta name="description" content="New words">`,
		`<meta property="og:title" content="Tom&#39;s`,
		`<meta property="og:type" content="website">`,
		`<meta property="og:image" content="https://shop.test/share.jpg">`,
		`<meta property="og:image:width" content="1200">`,
		`<link rel="canonical" href="https://shop.test/">`,
		`<link rel="icon" href="/icon.png">`,
		`<meta name="google-site-verification" content="abc">`,
		// everything else stays
		`<base href="/app/">`, `<link rel="stylesheet" href="/a.css">`,
		`<script>var t = '<title>kept</title></head>';</script>`,
		"</HEAD>\n<body><title>also kept</title></body></html>",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %s", want)
		}
	}
	for _, gone := range []string{"GoPOS", "old words", "/old.webp", `content="5"`, "/old.ico"} {
		if strings.Contains(out, gone) {
			t.Errorf("still has %s", gone)
		}
	}
	if strings.Index(out, "charset") > strings.Index(out, "og:title") {
		t.Error("the charset must stay first")
	}
	if t.Failed() {
		t.Log(out)
	}
}

func TestApplyLeavesOtherDocumentsAlone(t *testing.T) {
	for _, d := range []string{"", "plain", "<p>no head</p>", "<html><head><title>cut"} {
		if got := string(Apply([]byte(d), Page{Title: "x"})); got != d {
			t.Errorf("%q became %q", d, got)
		}
	}
	if got := string(Apply([]byte(doc), Page{})); got != doc {
		t.Error("an empty page changes nothing")
	}
	if got := string(Apply([]byte(doc), Page{Icon: "/i.png"})); !strings.Contains(got, "GoPOS & co") || !strings.Contains(got, "old words") {
		t.Errorf("only the icon was set:\n%s", got)
	}
}

func TestCode(t *testing.T) {
	for in, want := range map[string]string{
		" abc_-1 ": "abc_-1",
		`<meta name="google-site-verification" content="xyz=" />`: "xyz=",
		`<script>`: "",
	} {
		if got := Code(in); got != want {
			t.Errorf("Code(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestAbsolute(t *testing.T) {
	for in, want := range map[string]string{
		"/storage/a.png":        "https://shop.test/storage/a.png",
		"https://cdn.test/a":    "https://cdn.test/a",
		"":                      "",
		"data:image/png;base64": "data:image/png;base64",
	} {
		if got := Absolute("https://shop.test", in); got != want {
			t.Errorf("Absolute(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestShareImage(t *testing.T) {
	red := color.RGBA{200, 0, 0, 255}
	for _, c := range []struct {
		name  string
		w, h  int
		edges bool // the picture reaches the corners
	}{{"wide", 1600, 900, true}, {"small wide", 800, 420, true}, {"square", 1000, 1000, false}, {"logo", 200, 80, false}} {
		img := image.NewRGBA(image.Rect(0, 0, c.w, c.h))
		for i := 0; i < len(img.Pix); i += 4 {
			img.Pix[i], img.Pix[i+3] = 200, 255
		}
		data, err := ShareImage(img, nil)
		if err != nil {
			t.Fatal(err)
		}
		out, err := jpeg.Decode(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		if out.Bounds().Dx() != ShareWidth || out.Bounds().Dy() != ShareHeight {
			t.Errorf("%s: %v", c.name, out.Bounds())
		}
		near := func(x, y int, want color.RGBA) bool {
			r, g, _, _ := out.At(x, y).RGBA()
			return abs(int(r>>8)-int(want.R)) < 12 && abs(int(g>>8)-int(want.G)) < 12
		}
		if !near(600, 315, red) || near(2, 2, red) != c.edges {
			t.Errorf("%s: wrong picture", c.name)
		}
	}
}

func abs(n int) int {
	if n < 0 {
		return -n
	}
	return n
}
