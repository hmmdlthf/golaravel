package artwork

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math"
	"strconv"
	"strings"

	"golang.org/x/image/draw"
	"golang.org/x/image/vector"

	"github.com/hmmdlthf/golaravel/pkg/imaging"
	"github.com/hmmdlthf/golaravel/pkg/qrcode"
)

// picture is a photo or logo on a page.
type picture struct {
	img    *image.NRGBA
	opaque bool
}

// FitMode says how a picture fills its place.
type FitMode uint8

const (
	// Contain shows the whole picture, centred.
	Contain FitMode = iota
	// Cover fills the place and cuts off what is left over.
	Cover
)

// maxPicture is the longest side a picture keeps, in pixels: enough for A3
// at 300 dots per inch.
const maxPicture = 5000

// Image draws a JPEG, PNG or WebP picture into the box.
func (p *Page) Image(data []byte, x, y, w, h float64, fit FitMode) {
	img, err := imaging.DecodeBytes(data, imaging.Limits{})
	if err != nil {
		p.fail(fmt.Errorf("artwork: picture: %w", err))
		return
	}
	src := img.Bounds()
	if src.Empty() || !(w > 0) || !(h > 0) {
		p.fail(errors.New("artwork: an empty picture"))
		return
	}
	sw, sh := float64(src.Dx()), float64(src.Dy())
	at := box{x, y, w, h}
	if fit == Contain {
		k := min(w/sw, h/sh)
		at = box{x + (w-sw*k)/2, y + (h-sh*k)/2, sw * k, sh * k}
	} else {
		k := max(w/sw, h/sh)
		cw, ch := max(1, int(math.Round(w/k))), max(1, int(math.Round(h/k)))
		left, top := src.Min.X+(src.Dx()-cw)/2, src.Min.Y+(src.Dy()-ch)/2
		src = image.Rect(left, top, left+cw, top+ch).Intersect(src)
	}
	k := min(1, maxPicture/float64(max(src.Dx(), src.Dy())))
	out := image.NewNRGBA(image.Rect(0, 0, max(1, int(float64(src.Dx())*k)), max(1, int(float64(src.Dy())*k))))
	if k == 1 && img.Opaque { // without transparency both formats hold the same bytes, and RGBA is much faster
		draw.Draw(&image.RGBA{Pix: out.Pix, Stride: out.Stride, Rect: out.Rect}, out.Bounds(), img.Image, src.Min, draw.Src)
	} else if k == 1 {
		draw.Draw(out, out.Bounds(), img, src.Min, draw.Src)
	} else {
		draw.CatmullRom.Scale(out, out.Bounds(), img, src, draw.Src, nil)
	}
	p.items = append(p.items, item{pic: &picture{img: out, opaque: out.Opaque()}, box: at})
}

// QR draws a QR code of content with the white border scanners need, side
// millimetres wide together.
func (p *Page) QR(content string, x, y, side float64, dark, light string) {
	m, err := qrcode.Matrix(content)
	if err != nil {
		p.fail(err)
		return
	}
	k := side / float64(len(m)) // the border is part of the code
	var path Path
	for r, row := range m {
		for c := 0; c < len(row); c++ {
			if !row[c] {
				continue
			}
			from := c // one shape for a run of squares, without seams
			for c < len(row) && row[c] {
				c++
			}
			path = append(path, Rect(x+float64(from)*k, y+float64(r)*k, float64(c-from)*k, k*1.01)...)
		}
	}
	p.Fill(Rect(x, y, side, side), light)
	p.Fill(path, dark)
}

// encoded is the picture as a small file.
func (pic *picture) encoded() ([]byte, string, error) {
	var b bytes.Buffer
	if pic.opaque {
		err := jpeg.Encode(&b, pic.img, &jpeg.Options{Quality: 92})
		return b.Bytes(), "image/jpeg", err
	}
	err := png.Encode(&b, pic.img)
	return b.Bytes(), "image/png", err
}

// num writes a length: four digits are a ten-thousandth of a millimetre.
func num(v float64) string {
	s := strconv.FormatFloat(v, 'f', 4, 64)
	s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	if s == "-0" || s == "" {
		return "0"
	}
	return s
}

// SVG saves the page as a vector picture with its size in millimetres.
func (p *Page) SVG() ([]byte, error) {
	if p.err != nil {
		return nil, p.err
	}
	var b bytes.Buffer
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" width="%smm" height="%smm" viewBox="0 0 %s %s">`,
		num(p.W), num(p.H), num(p.W), num(p.H))
	clips := map[box]int{}
	for _, it := range p.items {
		clip := ""
		if it.clip != nil {
			id, ok := clips[*it.clip]
			if !ok {
				id = len(clips) + 1
				clips[*it.clip] = id
				fmt.Fprintf(&b, `<clipPath id="c%d"><rect x="%s" y="%s" width="%s" height="%s"/></clipPath>`, id,
					num(it.clip.x), num(it.clip.y), num(it.clip.w), num(it.clip.h))
			}
			clip = fmt.Sprintf(` clip-path="url(#c%d)"`, id)
		}
		if it.pic != nil {
			data, mime, err := it.pic.encoded()
			if err != nil {
				return nil, err
			}
			fmt.Fprintf(&b, `<image%s x="%s" y="%s" width="%s" height="%s" preserveAspectRatio="none" href="data:%s;base64,%s"/>`,
				clip, num(it.box.x), num(it.box.y), num(it.box.w), num(it.box.h), mime, base64.StdEncoding.EncodeToString(data))
			continue
		}
		fmt.Fprintf(&b, `<path%s fill="%s" d="`, clip, it.color)
		for i, s := range it.path {
			if s.op == moveTo && i > 0 {
				b.WriteByte('Z')
			}
			b.WriteByte("MLQC"[s.op])
			for j := range s.points() {
				if j > 0 {
					b.WriteByte(' ')
				}
				b.WriteString(num(s.p[j].x) + " " + num(s.p[j].y))
			}
		}
		b.WriteString(`Z"/>`)
	}
	b.WriteString("</svg>")
	return b.Bytes(), nil
}

// MaxPixels is the largest PNG a page makes.
const MaxPixels = 60_000_000

// PNG saves the page as a picture with dpi dots per inch. What nothing is
// drawn on stays transparent.
func (p *Page) PNG(dpi float64) ([]byte, error) {
	img, err := p.Raster(dpi)
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	err = (&png.Encoder{CompressionLevel: png.BestSpeed}).Encode(&b, img)
	return b.Bytes(), err
}

// PreviewPNG is a PNG whose longest side is side pixels.
func (p *Page) PreviewPNG(side int) ([]byte, error) {
	return p.PNG(float64(side) * 25.4 / max(p.W, p.H))
}

// Raster draws the page with dpi dots per inch.
func (p *Page) Raster(dpi float64) (*image.RGBA, error) {
	if p.err != nil {
		return nil, p.err
	}
	k := dpi / 25.4
	fw, fh := math.Round(p.W*k), math.Round(p.H*k)
	if !(k > 0) || fw < 1 || fh < 1 || fw*fh > MaxPixels {
		return nil, fmt.Errorf("artwork: %g × %g mm at %g dots per inch is not a picture that can be made", p.W, p.H, dpi)
	}
	w, h := int(fw), int(fh)
	whole := image.NewRGBA(image.Rect(0, 0, w, h))
	pixels := func(b box) image.Rectangle {
		return image.Rect(int(math.Round(b.x*k)), int(math.Round(b.y*k)), int(math.Round((b.x+b.w)*k)), int(math.Round((b.y+b.h)*k)))
	}
	for _, it := range p.items {
		dst := whole
		if it.clip != nil {
			dst = whole.SubImage(pixels(*it.clip)).(*image.RGBA)
			if dst.Rect.Empty() {
				continue
			}
		}
		if it.pic != nil {
			at := pixels(it.box)
			if !at.Empty() {
				draw.CatmullRom.Scale(dst, at, it.pic.img, it.pic.img.Bounds(), draw.Over, nil)
			}
			continue
		}
		fillPath(dst, it.path, k, it.color)
	}
	return whole, nil
}

// fillPath draws only the part of the page the path touches.
func fillPath(dst *image.RGBA, path Path, k float64, c rgb) {
	lo, hi := pt{math.Inf(1), math.Inf(1)}, pt{math.Inf(-1), math.Inf(-1)}
	for _, s := range path {
		for i := range s.points() {
			lo.x, lo.y = min(lo.x, s.p[i].x), min(lo.y, s.p[i].y)
			hi.x, hi.y = max(hi.x, s.p[i].x), max(hi.y, s.p[i].y)
		}
	}
	at := image.Rect(int(math.Floor(lo.x*k)), int(math.Floor(lo.y*k)), int(math.Ceil(hi.x*k))+1, int(math.Ceil(hi.y*k))+1).Intersect(dst.Bounds())
	if at.Empty() {
		return
	}
	ras := vector.NewRasterizer(at.Dx(), at.Dy())
	xy := func(a pt) (float32, float32) {
		return float32(a.x*k - float64(at.Min.X)), float32(a.y*k - float64(at.Min.Y))
	}
	for i, s := range path {
		x1, y1 := xy(s.p[0])
		switch s.op {
		case moveTo:
			if i > 0 {
				ras.ClosePath()
			}
			ras.MoveTo(x1, y1)
		case lineTo:
			ras.LineTo(x1, y1)
		case quadTo:
			x2, y2 := xy(s.p[1])
			ras.QuadTo(x1, y1, x2, y2)
		case cubeTo:
			x2, y2 := xy(s.p[1])
			x3, y3 := xy(s.p[2])
			ras.CubeTo(x1, y1, x2, y2, x3, y3)
		}
	}
	ras.ClosePath()
	ras.Draw(dst, at, image.NewUniform(color.RGBA{c.r, c.g, c.b, 255}), image.Point{})
}

// PDFOptions are how a page is saved for a printer.
type PDFOptions struct {
	Title string
	// Bleed keeps this many millimetres of what reaches over the edges, for
	// the cutter. The file says where to cut.
	Bleed float64
	// Scale makes the file smaller than the real size, as printers of large
	// boards ask for: 0.1 is one to ten (0: 1).
	Scale float64
}

// PDF saves the page as a one-page vector PDF in its real size.
func (p *Page) PDF(o PDFOptions) ([]byte, error) { return PDF(o, p) }

// PDF saves pages as one file.
func PDF(o PDFOptions, pages ...*Page) ([]byte, error) {
	if o.Scale == 0 {
		o.Scale = 1
	}
	if len(pages) == 0 || !(o.Scale > 0) || o.Bleed < 0 {
		return nil, errors.New("artwork: a PDF needs a page, and a scale above 0")
	}
	f := &pdfFile{images: map[*picture]int{}}
	catalog, tree, info := f.reserve(), f.reserve(), f.reserve()
	var kids []string
	for _, p := range pages {
		if p.err != nil {
			return nil, p.err
		}
		id, err := f.page(p, tree, o)
		if err != nil {
			return nil, err
		}
		kids = append(kids, fmt.Sprintf("%d 0 R", id))
	}
	f.set(catalog, fmt.Sprintf("<< /Type /Catalog /Pages %d 0 R >>", tree), nil)
	f.set(tree, fmt.Sprintf("<< /Type /Pages /Count %d /Kids [%s] >>", len(kids), strings.Join(kids, " ")), nil)
	f.set(info, "<< /Title "+pdfText(o.Title)+" >>", nil)
	return f.bytes(catalog, info), nil
}

type pdfObject struct {
	dict string
	data []byte
}

type pdfFile struct {
	objects []pdfObject
	images  map[*picture]int // a picture used often is stored once
}

func (f *pdfFile) reserve() int {
	f.objects = append(f.objects, pdfObject{})
	return len(f.objects)
}

func (f *pdfFile) set(id int, dict string, data []byte) { f.objects[id-1] = pdfObject{dict, data} }

// stream adds data; dict is the inside of its dictionary without the length.
func (f *pdfFile) stream(dict string, data []byte) int {
	id := f.reserve()
	f.set(id, fmt.Sprintf("<< %s /Length %d >>", dict, len(data)), data)
	return id
}

func deflate(data []byte) []byte {
	var b bytes.Buffer
	z := zlib.NewWriter(&b)
	_, _ = z.Write(data) // a buffer takes everything
	_ = z.Close()
	return b.Bytes()
}

func (f *pdfFile) image(pic *picture) (id int, err error) {
	if id, ok := f.images[pic]; ok {
		return id, nil
	}
	defer func() { f.images[pic] = id }()
	size := pic.img.Bounds()
	head := fmt.Sprintf("/Type /XObject /Subtype /Image /Width %d /Height %d /BitsPerComponent 8", size.Dx(), size.Dy())
	if pic.opaque {
		data, _, err := pic.encoded()
		if err != nil {
			return 0, err
		}
		return f.stream(head+" /ColorSpace /DeviceRGB /Filter /DCTDecode", data), nil
	}
	n := size.Dx() * size.Dy()
	colors, alpha := make([]byte, 0, 3*n), make([]byte, 0, n)
	for i := 0; i < len(pic.img.Pix); i += 4 {
		colors = append(colors, pic.img.Pix[i:i+3]...)
		alpha = append(alpha, pic.img.Pix[i+3])
	}
	mask := f.stream(head+" /ColorSpace /DeviceGray /Filter /FlateDecode", deflate(alpha))
	return f.stream(fmt.Sprintf("%s /ColorSpace /DeviceRGB /Filter /FlateDecode /SMask %d 0 R", head, mask), deflate(colors)), nil
}

func (f *pdfFile) page(p *Page, tree int, o PDFOptions) (int, error) {
	k := o.Scale / mmPerPt // points per mm
	w, h := (p.W+2*o.Bleed)*k, (p.H+2*o.Bleed)*k
	var b, images strings.Builder
	// from here on the page is in mm, down from its top left corner
	fmt.Fprintf(&b, "%s 0 0 %s %s %s cm\n", strconv.FormatFloat(k, 'f', 8, 64), strconv.FormatFloat(-k, 'f', 8, 64), num(o.Bleed*k), num(h-o.Bleed*k))
	for _, it := range p.items {
		if it.clip != nil {
			fmt.Fprintf(&b, "q %s %s %s %s re W n\n", num(it.clip.x), num(it.clip.y), num(it.clip.w), num(it.clip.h))
		}
		if it.pic != nil {
			id, err := f.image(it.pic)
			if err != nil {
				return 0, err
			}
			fmt.Fprintf(&images, "/I%d %d 0 R ", id, id)
			fmt.Fprintf(&b, "q %s 0 0 %s %s %s cm /I%d Do Q\n", num(it.box.w), num(-it.box.h), num(it.box.x), num(it.box.y+it.box.h), id)
			if it.clip != nil {
				b.WriteString("Q\n")
			}
			continue
		}
		part := func(v uint8) string { return num(float64(v) / 255) }
		fmt.Fprintf(&b, "%s %s %s rg\n", part(it.color.r), part(it.color.g), part(it.color.b))
		var at pt
		xy := func(a pt) { b.WriteString(num(a.x) + " " + num(a.y) + " ") }
		for i, s := range it.path {
			switch s.op {
			case moveTo:
				if i > 0 {
					b.WriteString("h ")
				}
				xy(s.p[0])
				b.WriteString("m\n")
			case lineTo:
				xy(s.p[0])
				b.WriteString("l\n")
			case quadTo: // PDF only knows cubic curves
				c, to := s.p[0], s.p[1]
				xy(pt{at.x + 2*(c.x-at.x)/3, at.y + 2*(c.y-at.y)/3})
				xy(pt{to.x + 2*(c.x-to.x)/3, to.y + 2*(c.y-to.y)/3})
				xy(to)
				b.WriteString("c\n")
			case cubeTo:
				xy(s.p[0])
				xy(s.p[1])
				xy(s.p[2])
				b.WriteString("c\n")
			}
			at = s.p[s.points()-1]
		}
		b.WriteString("h f\n")
		if it.clip != nil {
			b.WriteString("Q\n")
		}
	}
	content := f.stream("/Filter /FlateDecode", deflate([]byte(b.String())))
	id := f.reserve()
	cut := o.Bleed * k
	f.set(id, fmt.Sprintf("<< /Type /Page /Parent %d 0 R /MediaBox [0 0 %s %s] /BleedBox [0 0 %s %s] /TrimBox [%s %s %s %s] /Resources << /XObject << %s>> >> /Contents %d 0 R >>",
		tree, num(w), num(h), num(w), num(h), num(cut), num(cut), num(w-cut), num(h-cut), images.String(), content), nil)
	return id, nil
}

func (f *pdfFile) bytes(catalog, info int) []byte {
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n%\xE2\xE3\xCF\xD3\n")
	at := make([]int, len(f.objects))
	for i, o := range f.objects {
		at[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\n", i+1, o.dict)
		if o.data != nil {
			b.WriteString("stream\n")
			b.Write(o.data)
			b.WriteString("\nendstream\n")
		}
		b.WriteString("endobj\n")
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(f.objects)+1)
	for _, n := range at {
		fmt.Fprintf(&b, "%010d 00000 n \n", n)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root %d 0 R /Info %d 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(f.objects)+1, catalog, info, xref)
	return b.Bytes()
}

// pdfText is a string any reader shows, in UTF-16.
func pdfText(s string) string {
	var b strings.Builder
	b.WriteString("<FEFF")
	for _, r := range s {
		if r > 0xFFFF {
			r -= 0x10000
			fmt.Fprintf(&b, "%04X%04X", 0xD800+(r>>10), 0xDC00+(r&0x3FF))
		} else {
			fmt.Fprintf(&b, "%04X", r)
		}
	}
	return b.String() + ">"
}
