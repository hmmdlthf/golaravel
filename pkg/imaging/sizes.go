package imaging

import (
	"bytes"
	"sort"
)

// Size is a named size an image is saved in.
type Size struct {
	// Name is used in file names (<name>@<Size.Name>.webp) and URLs.
	Name string
	// Width and Height bound the result (0 = no limit on that side).
	Width, Height int
	// Mode is Fit (default) or Cover.
	Mode Mode
}

// Sizes is a set of sizes.
type Sizes []Size

// DefaultSizes suit product photos and banners: 160, 480, 960 and 1600
// pixels wide. Sizes are by width, as an HTML srcset describes them.
var DefaultSizes = Sizes{
	{Name: "thumb", Width: 160},
	{Name: "small", Width: 480},
	{Name: "medium", Width: 960},
	{Name: "large", Width: 1600},
}

// IconSizes suit square app icons and favicons (cropped to a square).
var IconSizes = Sizes{
	{Name: "thumb", Width: 64, Height: 64, Mode: Cover},
	{Name: "small", Width: 192, Height: 192, Mode: Cover},
	{Name: "large", Width: 512, Height: 512, Mode: Cover},
}

// Rendered is one size made by Render.
type Rendered struct {
	Size          Size
	Width, Height int
	Data          []byte
	Format        Format
}

// Render makes every size of img that is smaller than img itself, as WebP
// (lossless for images with transparency that are at most 512 pixels a
// side, such as icons). A Fit size the image already fits in is skipped,
// so a small logo gets no copies bigger than itself. The result is ordered
// by width.
func Render(img *Image, sizes Sizes, quality int) ([]Rendered, error) {
	var out []Rendered
	bw, bh := img.Width(), img.Height()
	for _, s := range sizes {
		mode := s.Mode
		if mode == "" {
			mode = Fit
		}
		if mode == Fit && (s.Width <= 0 || bw <= s.Width) && (s.Height <= 0 || bh <= s.Height) {
			continue
		}
		r := Resize(img.Image, s.Width, s.Height, mode)
		b := r.Bounds()
		lossless := !img.Opaque && b.Dx() <= 512 && b.Dy() <= 512
		var buf bytes.Buffer
		if err := Encode(&buf, r, WebP, quality, lossless); err != nil {
			return nil, err
		}
		out = append(out, Rendered{Size: s, Width: b.Dx(), Height: b.Dy(), Data: buf.Bytes(), Format: WebP})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Width < out[j].Width })
	return out, nil
}
