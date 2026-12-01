// Package qrcode draws QR codes: as SVG (crisp at any size, small, safe to
// inline in HTML), as PNG, or as a data: URI for an <img> or an API
// response. Use it for share links, app pairing, TOTP enrolment and the
// like.
//
//	svg, err := qrcode.SVG("https://example.com/r/ABC123")
//	uri, err := qrcode.DataURI("otpauth://totp/...", qrcode.Size(200))
package qrcode

import (
	"encoding/base64"
	"errors"
	"fmt"
	"image/color"
	"strings"

	qr "github.com/skip2/go-qrcode"
)

// Level is how much of the code can be damaged (or covered by a logo) and
// still scan: Low 7%, Medium 15%, Quartile 25%, High 30%.
type Level int

const (
	Medium Level = iota
	Low
	Quartile
	High
)

// MaxContent is the most bytes a code holds (version 40 at Low).
const MaxContent = 2953

type options struct {
	level    Level
	size     int
	fg, bg   string
	noBorder bool
}

// Option changes how a code is drawn.
type Option func(*options)

// WithLevel sets the error-correction level (default Medium).
func WithLevel(l Level) Option { return func(o *options) { o.level = l } }

// Size sets the width and height in pixels (default 256). For SVG it is
// only the default size: the image scales.
func Size(px int) Option { return func(o *options) { o.size = px } }

// Colors sets the dark and light colours as CSS hex (#rgb or #rrggbb;
// default black on white). Keep a strong contrast or phones won't scan it.
func Colors(dark, light string) Option {
	return func(o *options) { o.fg, o.bg = dark, light }
}

// NoBorder drops the quiet zone (4 modules of light around the code).
// Only do this when the page around it is already light.
func NoBorder() Option { return func(o *options) { o.noBorder = true } }

func build(content string, opts []Option) (*qr.QRCode, options, error) {
	o := options{size: 256, fg: "#000000", bg: "#ffffff"}
	for _, f := range opts {
		f(&o)
	}
	if content == "" {
		return nil, o, errors.New("qrcode: empty content")
	}
	if len(content) > MaxContent {
		return nil, o, fmt.Errorf("qrcode: content is %d bytes; at most %d fit", len(content), MaxContent)
	}
	if o.size <= 0 {
		return nil, o, errors.New("qrcode: size must be positive")
	}
	if _, err := parseHex(o.fg); err != nil {
		return nil, o, err
	}
	if _, err := parseHex(o.bg); err != nil {
		return nil, o, err
	}
	lvl := map[Level]qr.RecoveryLevel{Low: qr.Low, Medium: qr.Medium, Quartile: qr.High, High: qr.Highest}[o.level]
	q, err := qr.New(content, lvl)
	if err != nil {
		return nil, o, fmt.Errorf("qrcode: %w", err)
	}
	q.DisableBorder = o.noBorder
	return q, o, nil
}

// Matrix returns the code's modules (true = dark), quiet zone included
// unless NoBorder; for drawing it yourself, e.g. in a native app.
func Matrix(content string, opts ...Option) ([][]bool, error) {
	q, _, err := build(content, opts)
	if err != nil {
		return nil, err
	}
	return q.Bitmap(), nil
}

// SVG draws the code as an SVG document: one path, square modules, a
// viewBox in modules, so it scales cleanly.
func SVG(content string, opts ...Option) (string, error) {
	q, o, err := build(content, opts)
	if err != nil {
		return "", err
	}
	m := q.Bitmap()
	n := len(m)
	var d strings.Builder
	for y, row := range m {
		for x := 0; x < n; x++ {
			if !row[x] {
				continue
			}
			// Run-length the row so the path stays small.
			start := x
			for x < n && row[x] {
				x++
			}
			fmt.Fprintf(&d, "M%d %dh%dv1h-%dz", start, y, x-start, x-start)
		}
	}
	return fmt.Sprintf(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" width="%d" height="%d" shape-rendering="crispEdges"><rect width="100%%" height="100%%" fill="%s"/><path fill="%s" d="%s"/></svg>`,
		n, n, o.size, o.size, o.bg, o.fg, d.String()), nil
}

// PNG draws the code as a PNG of Size pixels.
func PNG(content string, opts ...Option) ([]byte, error) {
	q, o, err := build(content, opts)
	if err != nil {
		return nil, err
	}
	q.ForegroundColor, _ = parseHex(o.fg)
	q.BackgroundColor, _ = parseHex(o.bg)
	return q.PNG(o.size)
}

// DataURI returns the code as an SVG data: URI, ready for <img src>.
func DataURI(content string, opts ...Option) (string, error) {
	s, err := SVG(content, opts...)
	if err != nil {
		return "", err
	}
	return "data:image/svg+xml;base64," + base64.StdEncoding.EncodeToString([]byte(s)), nil
}

// PNGDataURI returns the code as a PNG data: URI, for clients that can't
// render SVG.
func PNGDataURI(content string, opts ...Option) (string, error) {
	b, err := PNG(content, opts...)
	if err != nil {
		return "", err
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(b), nil
}

func parseHex(s string) (color.RGBA, error) {
	h := strings.TrimPrefix(s, "#")
	if len(h) == 3 {
		h = string([]byte{h[0], h[0], h[1], h[1], h[2], h[2]})
	}
	var c color.RGBA
	if len(h) != 6 {
		return c, fmt.Errorf("qrcode: colour %q is not #rgb or #rrggbb", s)
	}
	if _, err := fmt.Sscanf(h, "%02x%02x%02x", &c.R, &c.G, &c.B); err != nil {
		return c, fmt.Errorf("qrcode: colour %q is not #rgb or #rrggbb", s)
	}
	c.A = 255
	return c, nil
}
