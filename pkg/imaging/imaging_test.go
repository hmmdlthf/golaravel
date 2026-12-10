package imaging_test

import (
	"bytes"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"testing"

	"github.com/golaravel/golaravel/pkg/imaging"
)

// picture is w×h with a red top-left pixel and blue elsewhere.
func picture(w, h int) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.NRGBA{0, 0, 255, 255})
		}
	}
	img.Set(0, 0, color.NRGBA{255, 0, 0, 255})
	return img
}

func encodePNG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func encodeJPEG(t *testing.T, img image.Image) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, &jpeg.Options{Quality: 95}); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// withOrientation puts an EXIF APP1 segment with the orientation tag right
// after the SOI marker.
func withOrientation(jpg []byte, o uint16, order binary.ByteOrder) []byte {
	tiff := make([]byte, 8+2+12+4)
	if order == binary.LittleEndian {
		copy(tiff, "II")
	} else {
		copy(tiff, "MM")
	}
	order.PutUint16(tiff[2:], 42)
	order.PutUint32(tiff[4:], 8)
	order.PutUint16(tiff[8:], 1)
	order.PutUint16(tiff[10:], 0x0112)
	order.PutUint16(tiff[12:], 3)
	order.PutUint32(tiff[14:], 1)
	order.PutUint16(tiff[18:], o)
	seg := append([]byte("Exif\x00\x00"), tiff...)
	app1 := []byte{0xFF, 0xE1, 0, 0}
	binary.BigEndian.PutUint16(app1[2:], uint16(len(seg)+2))
	out := append([]byte{}, jpg[:2]...)
	out = append(out, app1...)
	out = append(out, seg...)
	return append(out, jpg[2:]...)
}

func TestDecodeFormats(t *testing.T) {
	src := picture(40, 20)
	var g bytes.Buffer
	if err := gif.Encode(&g, src, nil); err != nil {
		t.Fatal(err)
	}
	var w bytes.Buffer
	if err := imaging.Encode(&w, src, imaging.WebP, 90); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		data []byte
		f    imaging.Format
	}{{encodePNG(t, src), imaging.PNG}, {encodeJPEG(t, src), imaging.JPEG}, {g.Bytes(), imaging.GIF}, {w.Bytes(), imaging.WebP}} {
		img, err := imaging.DecodeBytes(c.data, imaging.Limits{})
		if err != nil {
			t.Fatalf("%s: %v", c.f, err)
		}
		if img.Format != c.f || img.Width() != 40 || img.Height() != 20 || !img.Opaque {
			t.Fatalf("%s: %+v %dx%d", c.f, img.Format, img.Width(), img.Height())
		}
	}
	if _, err := imaging.DecodeBytes([]byte("<svg xmlns='http://www.w3.org/2000/svg'/>"), imaging.Limits{}); !errors.Is(err, imaging.ErrUnsupported) {
		t.Fatalf("svg: %v", err)
	}
	if _, err := imaging.DecodeBytes([]byte("\x89PNG\r\n\x1a\ngarbage"), imaging.Limits{}); !errors.Is(err, imaging.ErrUnsupported) {
		t.Fatalf("broken png: %v", err)
	}
}

func TestDecodeLimits(t *testing.T) {
	data := encodePNG(t, picture(300, 300))
	if _, err := imaging.DecodeBytes(data, imaging.Limits{MaxPixels: 10_000}); !errors.Is(err, imaging.ErrTooLarge) {
		t.Fatalf("pixels: %v", err)
	}
	if _, err := imaging.Decode(bytes.NewReader(data), imaging.Limits{MaxBytes: 100}); !errors.Is(err, imaging.ErrTooLarge) {
		t.Fatalf("bytes: %v", err)
	}
	// a bomb: a header claiming 100000×100000 pixels is refused before decoding
	bomb := encodePNG(t, picture(1, 1))
	binary.BigEndian.PutUint32(bomb[16:], 100000)
	binary.BigEndian.PutUint32(bomb[20:], 100000)
	binary.BigEndian.PutUint32(bomb[29:], crc32.ChecksumIEEE(bomb[12:29]))
	if _, err := imaging.DecodeBytes(bomb, imaging.Limits{}); !errors.Is(err, imaging.ErrTooLarge) {
		t.Fatalf("bomb: %v", err)
	}
}

func TestOrientation(t *testing.T) {
	jpg := encodeJPEG(t, picture(40, 20))
	for _, order := range []binary.ByteOrder{binary.LittleEndian, binary.BigEndian} {
		for o := 1; o <= 8; o++ {
			data := withOrientation(jpg, uint16(o), order)
			if got := imaging.JPEGOrientation(data); got != o {
				t.Fatalf("orientation %d read as %d", o, got)
			}
			img, err := imaging.DecodeBytes(data, imaging.Limits{})
			if err != nil {
				t.Fatal(err)
			}
			w, h := 40, 20
			if o >= 5 {
				w, h = 20, 40
			}
			if img.Width() != w || img.Height() != h {
				t.Fatalf("orientation %d: %dx%d", o, img.Width(), img.Height())
			}
		}
	}
	// 6 = turned 90° clockwise: the red top-left corner goes top-right
	img := imaging.Orient(picture(4, 2), 6)
	if r, _, _, _ := img.At(1, 0).RGBA(); r>>8 != 255 {
		t.Fatalf("orientation 6 put the corner elsewhere")
	}
	if imaging.JPEGOrientation([]byte("not a jpeg")) != 1 {
		t.Fatal("non-JPEG orientation")
	}
}

func TestResize(t *testing.T) {
	src := picture(400, 200)
	if b := imaging.Resize(src, 100, 100, imaging.Fit).Bounds(); b.Dx() != 100 || b.Dy() != 50 {
		t.Fatalf("fit: %v", b)
	}
	if b := imaging.Resize(src, 100, 100, imaging.Cover).Bounds(); b.Dx() != 100 || b.Dy() != 100 {
		t.Fatalf("cover: %v", b)
	}
	if b := imaging.Resize(src, 160, 0, imaging.Fit).Bounds(); b.Dx() != 160 || b.Dy() != 80 {
		t.Fatalf("width only: %v", b)
	}
	if got := imaging.Resize(src, 1000, 1000, imaging.Fit); got != image.Image(src) {
		t.Fatal("fit enlarged")
	}
	if b := imaging.Resize(picture(50, 50), 100, 100, imaging.Cover).Bounds(); b.Dx() != 50 {
		t.Fatalf("cover enlarged: %v", b)
	}
}

func TestRender(t *testing.T) {
	img, err := imaging.DecodeBytes(encodeJPEG(t, picture(1000, 500)), imaging.Limits{})
	if err != nil {
		t.Fatal(err)
	}
	out, err := imaging.Render(img, imaging.DefaultSizes, 0)
	if err != nil {
		t.Fatal(err)
	}
	// large (1600) is wider than the photo: skipped
	if len(out) != 3 || out[0].Size.Name != "thumb" || out[0].Width != 160 || out[2].Size.Name != "medium" || out[2].Width != 960 {
		t.Fatalf("sizes: %+v", out)
	}
	for _, r := range out {
		if imaging.Sniff(r.Data) != imaging.WebP {
			t.Fatalf("%s is not WebP", r.Size.Name)
		}
	}
	// a transparent icon: square sizes, lossless, transparency kept
	icon := image.NewNRGBA(image.Rect(0, 0, 600, 400))
	icon.Set(300, 200, color.NRGBA{255, 0, 0, 255})
	ii, err := imaging.DecodeBytes(encodePNG(t, icon), imaging.Limits{})
	if err != nil || ii.Opaque {
		t.Fatalf("icon: %v opaque=%v", err, ii != nil && ii.Opaque)
	}
	io, err := imaging.Render(ii, imaging.IconSizes, 0)
	if err != nil || len(io) != 3 || io[0].Width != 64 || io[0].Height != 64 {
		t.Fatalf("icon sizes: %v %+v", err, io)
	}
	back, err := imaging.DecodeBytes(io[0].Data, imaging.Limits{})
	if err != nil || back.Opaque {
		t.Fatalf("icon lost transparency: %v", err)
	}
}

func TestEncodeJPEGFlattens(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 4, 4)) // fully transparent
	var b bytes.Buffer
	if err := imaging.Encode(&b, img, imaging.JPEG, 90); err != nil {
		t.Fatal(err)
	}
	out, err := jpeg.Decode(&b)
	if err != nil {
		t.Fatal(err)
	}
	if r, g, bl, _ := out.At(1, 1).RGBA(); r>>8 < 250 || g>>8 < 250 || bl>>8 < 250 {
		t.Fatalf("transparent JPEG not white: %d %d %d", r>>8, g>>8, bl>>8)
	}
}
