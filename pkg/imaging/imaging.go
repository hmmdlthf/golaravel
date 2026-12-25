// Package imaging decodes uploaded images safely, turns phone photos the
// right way up, resizes them and encodes the result as WebP, JPEG or PNG.
//
// It is what storage.PutImage uses to keep an upload together with a few
// smaller, optimised sizes:
//
//	img, err := imaging.Decode(r, imaging.Limits{})
//	small := imaging.Resize(img.Image, 480, 480, imaging.Fit)
//	err = imaging.Encode(w, small, imaging.WebP, 0)
//
// Only JPEG, PNG, GIF (the first frame) and WebP are read. The pixel count
// is checked from the header before the image is decoded, so a small file
// that would decode to gigabytes (a decompression bomb) is refused.
// Encoding never copies metadata: the sizes carry no GPS position or
// camera data.
package imaging

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/gif"
	"image/jpeg"
	"image/png"
	"io"
	"sync"

	"github.com/gen2brain/webp"
	xdraw "golang.org/x/image/draw"
)

// Format is an image file format.
type Format string

// Formats read and written.
const (
	JPEG Format = "jpeg"
	PNG  Format = "png"
	GIF  Format = "gif"
	WebP Format = "webp"
)

// Ext is the file extension of the format, without the dot.
func (f Format) Ext() string {
	if f == JPEG {
		return "jpg"
	}
	return string(f)
}

// MimeType is the format's media type.
func (f Format) MimeType() string { return "image/" + string(f) }

// Errors returned by Decode.
var (
	ErrUnsupported = errors.New("imaging: not a JPEG, PNG, GIF or WebP image")
	ErrTooLarge    = errors.New("imaging: image is too large")
)

// Limits bound what Decode accepts. Zero values mean the defaults.
type Limits struct {
	// MaxBytes is the largest file read (default 20 MB).
	MaxBytes int64
	// MaxPixels is the largest width × height decoded (default 50 MP).
	MaxPixels int
}

const (
	defaultMaxBytes  = 20 << 20
	defaultMaxPixels = 50_000_000
)

func (l Limits) withDefaults() Limits {
	if l.MaxBytes <= 0 {
		l.MaxBytes = defaultMaxBytes
	}
	if l.MaxPixels <= 0 {
		l.MaxPixels = defaultMaxPixels
	}
	return l
}

// Image is a decoded image.
type Image struct {
	// Image is upright: a JPEG's EXIF orientation has been applied.
	image.Image
	// Format is the format of the file read.
	Format Format
	// Animated is set for a GIF or WebP with more than one frame (Image is
	// the first).
	Animated bool
	// Opaque reports whether every pixel is fully opaque.
	Opaque bool
}

// Width and Height of the upright image.
func (i *Image) Width() int  { return i.Bounds().Dx() }
func (i *Image) Height() int { return i.Bounds().Dy() }

// Sniff reports the format of data from its first bytes ("" when it is none
// of the formats read).
func Sniff(head []byte) Format {
	switch {
	case len(head) >= 3 && head[0] == 0xFF && head[1] == 0xD8 && head[2] == 0xFF:
		return JPEG
	case bytes.HasPrefix(head, []byte("\x89PNG\r\n\x1a\n")):
		return PNG
	case bytes.HasPrefix(head, []byte("GIF87a")), bytes.HasPrefix(head, []byte("GIF89a")):
		return GIF
	case len(head) >= 12 && string(head[0:4]) == "RIFF" && string(head[8:12]) == "WEBP":
		return WebP
	}
	return ""
}

// decodeSlots limits how many images are decoded at once in the process: a
// 50 MP photo takes about 200 MB while it is resized.
var decodeSlots = make(chan struct{}, 2)

// SetConcurrency sets how many images may be decoded at once (default 2).
// Call it before the first Decode.
func SetConcurrency(n int) {
	if n < 1 {
		n = 1
	}
	decodeSlots = make(chan struct{}, n)
}

var decodeMu sync.Mutex // guards decodeSlots swaps in tests

// Decode reads an image within l. The file's format comes from its bytes,
// never its name.
func Decode(r io.Reader, l Limits) (*Image, error) {
	l = l.withDefaults()
	data, err := io.ReadAll(io.LimitReader(r, l.MaxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > l.MaxBytes {
		return nil, fmt.Errorf("%w: over %d MB", ErrTooLarge, l.MaxBytes>>20)
	}
	return DecodeBytes(data, l)
}

// DecodeBytes is Decode for data already in memory.
func DecodeBytes(data []byte, l Limits) (*Image, error) {
	l = l.withDefaults()
	f := Sniff(data)
	if f == "" {
		return nil, ErrUnsupported
	}
	cfg, err := decodeConfig(f, data)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnsupported, err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 {
		return nil, ErrUnsupported
	}
	if cfg.Width > l.MaxPixels/cfg.Height {
		return nil, fmt.Errorf("%w: %d×%d pixels", ErrTooLarge, cfg.Width, cfg.Height)
	}

	decodeMu.Lock()
	slots := decodeSlots
	decodeMu.Unlock()
	slots <- struct{}{}
	defer func() { <-slots }()

	out := &Image{Format: f}
	switch f {
	case JPEG:
		out.Image, err = jpeg.Decode(bytes.NewReader(data))
		if err == nil {
			out.Image = Orient(out.Image, JPEGOrientation(data))
		}
	case PNG:
		out.Image, err = png.Decode(bytes.NewReader(data))
	case GIF:
		var g *gif.GIF
		g, err = gif.DecodeAll(bytes.NewReader(data))
		if err == nil {
			if len(g.Image) == 0 {
				return nil, ErrUnsupported
			}
			out.Animated = len(g.Image) > 1
			first := image.NewRGBA(image.Rect(0, 0, g.Config.Width, g.Config.Height))
			draw.Draw(first, g.Image[0].Bounds(), g.Image[0], g.Image[0].Bounds().Min, draw.Over)
			out.Image = first
		}
	case WebP:
		var w *webp.WEBP
		w, err = webp.DecodeAll(bytes.NewReader(data))
		if err == nil {
			if len(w.Image) == 0 {
				return nil, ErrUnsupported
			}
			out.Animated = len(w.Image) > 1
			out.Image = w.Image[0]
		}
	}
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnsupported, err)
	}
	out.Opaque = isOpaque(out.Image)
	return out, nil
}

func decodeConfig(f Format, data []byte) (image.Config, error) {
	r := bufio.NewReader(bytes.NewReader(data))
	switch f {
	case JPEG:
		return jpeg.DecodeConfig(r)
	case PNG:
		return png.DecodeConfig(r)
	case GIF:
		return gif.DecodeConfig(r)
	case WebP:
		return webp.DecodeConfig(r)
	}
	return image.Config{}, ErrUnsupported
}

func isOpaque(img image.Image) bool {
	if o, ok := img.(interface{ Opaque() bool }); ok {
		return o.Opaque()
	}
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if _, _, _, a := img.At(x, y).RGBA(); a != 0xffff {
				return false
			}
		}
	}
	return true
}

// Mode is how Resize fits an image into a box.
type Mode string

const (
	// Fit scales the image to fit inside the box, keeping its shape.
	Fit Mode = "fit"
	// Cover scales the image to cover the box and crops the overflow from
	// the centre, so the result is exactly the box.
	Cover Mode = "cover"
)

// Resize scales img into a w × h box (0 = no limit on that side). It never
// enlarges: an image already inside the box is returned as it is.
func Resize(img image.Image, w, h int, mode Mode) image.Image {
	b := img.Bounds()
	sw, sh := b.Dx(), b.Dy()
	if sw == 0 || sh == 0 || (w <= 0 && h <= 0) {
		return img
	}
	if w <= 0 {
		w = sw * h / sh
	}
	if h <= 0 {
		h = sh * w / sw
	}
	src := b
	if mode == Cover {
		// crop the source to the box's shape, from the centre
		if sw*h > sh*w { // wider than the box
			cw := sh * w / h
			x := b.Min.X + (sw-cw)/2
			src = image.Rect(x, b.Min.Y, x+cw, b.Max.Y)
		} else {
			ch := sw * h / w
			y := b.Min.Y + (sh-ch)/2
			src = image.Rect(b.Min.X, y, b.Max.X, y+ch)
		}
		if src.Dx() <= w && src.Dy() <= h {
			w, h = src.Dx(), src.Dy()
		}
	} else {
		// fit inside the box, keeping the shape
		if sw <= w && sh <= h {
			return img
		}
		if sw*h > sh*w {
			h = max(1, sh*w/sw)
		} else {
			w = max(1, sw*h/sh)
		}
	}
	if src == b && w == sw && h == sh {
		return img
	}
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), img, src, xdraw.Src, nil)
	return dst
}

// Enlarge scales img to exactly w × h pixels, which Resize never does.
func Enlarge(img image.Image, w, h int) image.Image {
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), img, img.Bounds(), xdraw.Src, nil)
	return dst
}

// DefaultQuality is the lossy quality Encode uses when quality is 0.
const DefaultQuality = 80

// Encode writes img in format f. quality (1–100, 0 = DefaultQuality) applies
// to WebP and JPEG; a JPEG gets a white background where img is
// transparent. lossless asks for lossless WebP (icons, logos).
func Encode(w io.Writer, img image.Image, f Format, quality int, lossless ...bool) error {
	if quality <= 0 || quality > 100 {
		quality = DefaultQuality
	}
	switch f {
	case WebP:
		return webp.Encode(w, img, webp.Options{Quality: quality, Method: 4, Lossless: len(lossless) > 0 && lossless[0]})
	case JPEG:
		return jpeg.Encode(w, flatten(img), &jpeg.Options{Quality: quality})
	case PNG:
		enc := png.Encoder{CompressionLevel: png.BestCompression}
		return enc.Encode(w, img)
	}
	return fmt.Errorf("imaging: can't write %q", f)
}

// flatten draws img on white (JPEG has no transparency).
func flatten(img image.Image) image.Image {
	if isOpaque(img) {
		return img
	}
	b := img.Bounds()
	dst := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(dst, dst.Bounds(), image.White, image.Point{}, draw.Src)
	draw.Draw(dst, dst.Bounds(), img, b.Min, draw.Over)
	return dst
}
