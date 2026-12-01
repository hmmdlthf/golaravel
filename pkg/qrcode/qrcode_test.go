package qrcode

import (
	"bytes"
	"image/png"
	"strings"
	"testing"
)

func TestSVG(t *testing.T) {
	s, err := SVG("https://example.com/r/ABC123", Colors("#123", "#fafafa"), Size(120))
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`<svg `, `viewBox="0 0 `, `width="120"`, `fill="#fafafa"`, `fill="#123"`, `<path `} {
		if !strings.Contains(s, want) {
			t.Fatalf("svg lacks %q: %s", want, s[:200])
		}
	}
	m, _ := Matrix("https://example.com/r/ABC123")
	nb, _ := Matrix("https://example.com/r/ABC123", NoBorder())
	if len(m) != len(nb)+8 {
		t.Fatalf("border: %d vs %d", len(m), len(nb))
	}
	// Finder pattern: top-left 7x7 dark ring inside the 4-module quiet zone.
	if m[3][3] || !m[4][4] || !m[4][10] || m[5][5] || !m[6][6] {
		t.Fatal("no finder pattern")
	}
}

func TestPNG(t *testing.T) {
	b, err := PNG("hello", Size(64))
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	if img.Bounds().Dx() != 64 {
		t.Fatalf("width %d", img.Bounds().Dx())
	}
	u, err := PNGDataURI("hello")
	if err != nil || !strings.HasPrefix(u, "data:image/png;base64,") {
		t.Fatal(u, err)
	}
	u, err = DataURI("hello")
	if err != nil || !strings.HasPrefix(u, "data:image/svg+xml;base64,") {
		t.Fatal(u, err)
	}
}

func TestErrors(t *testing.T) {
	if _, err := SVG(""); err == nil {
		t.Fatal("empty content")
	}
	if _, err := SVG(strings.Repeat("x", MaxContent+1)); err == nil {
		t.Fatal("too long")
	}
	if _, err := SVG("x", Colors("red", "#fff")); err == nil {
		t.Fatal("bad colour")
	}
	if _, err := PNG("x", Size(0)); err == nil {
		t.Fatal("bad size")
	}
	for _, l := range []Level{Low, Medium, Quartile, High} {
		if _, err := SVG("x", WithLevel(l)); err != nil {
			t.Fatal(err)
		}
	}
}
