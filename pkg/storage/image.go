package storage

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"

	"github.com/golaravel/golaravel/pkg/imaging"
)

// StoredImage is an image saved by PutImage: the original and its sizes.
type StoredImage struct {
	// Path of the original, as uploaded (the value to keep in a record).
	Path string
	// Format of the original.
	Format imaging.Format
	// Width and Height of the original, upright.
	Width, Height int
	// Bytes of the original.
	Bytes int64
	// Sizes made, smallest first.
	Sizes []StoredSize
}

// StoredSize is one size of a StoredImage.
type StoredSize struct {
	Name          string
	Path          string
	Width, Height int
	Bytes         int64
}

// ImageOptions are how PutImage stores an image.
type ImageOptions struct {
	// Sizes to make (imaging.DefaultSizes when nil; none when empty but
	// not nil).
	Sizes imaging.Sizes
	// Quality of the sizes (0 = imaging.DefaultQuality).
	Quality int
	// Limits of what is decoded.
	Limits imaging.Limits
	// Name is the original's file name without extension (random when
	// empty).
	Name string
}

// PutImage stores an image in dir on disk (the default disk when empty):
// the original under a random name with the extension of its real format,
// and each size of opts.Sizes beside it as "<name>@<size>.webp" (see
// ImageSizePath). Anything that isn't a JPEG, PNG, GIF or WebP image is
// refused with imaging.ErrUnsupported, whatever its name says. If a size
// can't be written, the files already written are removed.
func PutImage(disk, dir string, data []byte, opts ImageOptions) (*StoredImage, error) {
	d := Disk(diskName(disk)...)
	if d == nil {
		return nil, ErrDiskNotFound
	}
	img, err := imaging.DecodeBytes(data, opts.Limits)
	if err != nil {
		return nil, err
	}
	sizes := opts.Sizes
	if sizes == nil {
		sizes = imaging.DefaultSizes
	}
	rendered, err := imaging.Render(img, sizes, opts.Quality)
	if err != nil {
		return nil, err
	}
	name := opts.Name
	if name == "" {
		name = randomString(40)
	}
	orig := joinPath(dir, name+"."+img.Format.Ext())
	out := &StoredImage{Path: orig, Format: img.Format, Width: img.Width(), Height: img.Height(), Bytes: int64(len(data))}
	if err := d.Put(orig, data); err != nil {
		return nil, err
	}
	for _, r := range rendered {
		p := ImageSizePath(orig, r.Size.Name)
		if err := d.Put(p, r.Data); err != nil {
			_ = DeleteImage(disk, orig, sizes)
			return nil, err
		}
		out.Sizes = append(out.Sizes, StoredSize{Name: r.Size.Name, Path: p, Width: r.Width, Height: r.Height, Bytes: int64(len(r.Data))})
	}
	return out, nil
}

// RebuildImageSizes makes the sizes of the image already stored at
// original again, for when the sizes change: every size of sizes is
// rewritten, and sizes of the original that are no longer in the set are
// deleted. Not an image (an SVG): nothing is done.
func RebuildImageSizes(disk, original string, sizes imaging.Sizes, opts ...ImageOptions) error {
	d := Disk(diskName(disk)...)
	if d == nil {
		return ErrDiskNotFound
	}
	data, err := d.Get(original)
	if err != nil {
		return err
	}
	var o ImageOptions
	if len(opts) > 0 {
		o = opts[0]
	}
	img, err := imaging.DecodeBytes(data, o.Limits)
	if errors.Is(err, imaging.ErrUnsupported) {
		return nil
	}
	if err != nil {
		return err
	}
	rendered, err := imaging.Render(img, sizes, o.Quality)
	if err != nil {
		return err
	}
	made := map[string]bool{}
	for _, r := range rendered {
		if err := d.Put(ImageSizePath(original, r.Size.Name), r.Data); err != nil {
			return err
		}
		made[r.Size.Name] = true
	}
	for _, name := range knownSizeNames(imaging.DefaultSizes, imaging.IconSizes, sizes) {
		if p := ImageSizePath(original, name); !made[name] && d.Exists(p) {
			if err := d.Delete(p); err != nil && !errors.Is(err, ErrFileNotFound) {
				return err
			}
		}
	}
	return nil
}

// ImageSizePath is where PutImage keeps size of the image at original:
// "p/abc.jpg" → "p/abc@thumb.webp".
func ImageSizePath(original, size string) string {
	if original == "" || size == "" {
		return original
	}
	ext := path.Ext(original)
	return strings.TrimSuffix(original, ext) + "@" + size + ".webp"
}

// ImageSizes reports which of sizes exist for the image at original, in
// the order given.
func ImageSizes(disk, original string, sizes imaging.Sizes) []string {
	d := Disk(diskName(disk)...)
	if d == nil || original == "" {
		return nil
	}
	var out []string
	for _, s := range sizes {
		if d.Exists(ImageSizePath(original, s.Name)) {
			out = append(out, s.Name)
		}
	}
	return out
}

// ImageSizeURL is the URL of size of the image at original, or of the
// original when that size was not made (the image was smaller).
func ImageSizeURL(disk, original, size string) string {
	d := Disk(diskName(disk)...)
	if d == nil || original == "" {
		return ""
	}
	if size != "" {
		if p := ImageSizePath(original, size); d.Exists(p) {
			return d.URL(p)
		}
	}
	return d.URL(original)
}

// DeleteImage removes the image at original and its sizes: those of
// imaging.DefaultSizes and imaging.IconSizes, and of any sizes given.
// Missing files are not an error.
func DeleteImage(disk, original string, sizes ...imaging.Sizes) error {
	d := Disk(diskName(disk)...)
	if d == nil {
		return ErrDiskNotFound
	}
	if original == "" {
		return nil
	}
	var first error
	del := func(p string) {
		if err := d.Delete(p); err != nil && !errors.Is(err, ErrFileNotFound) && first == nil {
			first = err
		}
	}
	del(original)
	for _, name := range knownSizeNames(append([]imaging.Sizes{imaging.DefaultSizes, imaging.IconSizes}, sizes...)...) {
		if p := ImageSizePath(original, name); d.Exists(p) {
			del(p)
		}
	}
	return first
}

func knownSizeNames(sets ...imaging.Sizes) []string {
	seen := map[string]bool{}
	var out []string
	for _, set := range sets {
		for _, s := range set {
			if !seen[s.Name] {
				seen[s.Name] = true
				out = append(out, s.Name)
			}
		}
	}
	return out
}

func diskName(disk string) []string {
	if disk == "" {
		return nil
	}
	return []string{disk}
}

// SrcSet is an HTML srcset of the sizes of the image at original that
// exist, plus the original as the largest ("" when only the original
// exists).
func SrcSet(disk, original string, sizes imaging.Sizes, originalWidth int) string {
	d := Disk(diskName(disk)...)
	if d == nil || original == "" {
		return ""
	}
	var parts []string
	for _, s := range sizes {
		p := ImageSizePath(original, s.Name)
		if !d.Exists(p) {
			continue
		}
		w := s.Width
		if w <= 0 {
			w = s.Height
		}
		parts = append(parts, fmt.Sprintf("%s %dw", d.URL(p), w))
	}
	if len(parts) == 0 {
		return ""
	}
	if originalWidth > 0 {
		parts = append(parts, fmt.Sprintf("%s %dw", d.URL(original), originalWidth))
	}
	return strings.Join(parts, ", ")
}

// PutImage stores the uploaded file as an image with its sizes (see the
// package function PutImage).
func (f *UploadedFile) PutImage(disk, dir string, opts ImageOptions) (*StoredImage, error) {
	if f == nil || f.header == nil {
		return nil, ErrNoFile
	}
	r, err := f.header.Open()
	if err != nil {
		return nil, err
	}
	defer r.Close()
	limits := opts.Limits
	max := limits.MaxBytes
	if max <= 0 {
		max = 20 << 20
	}
	var buf bytes.Buffer
	if _, err := buf.ReadFrom(io.LimitReader(r, max+1)); err != nil {
		return nil, err
	}
	if int64(buf.Len()) > max {
		return nil, imaging.ErrTooLarge
	}
	return PutImage(disk, dir, buf.Bytes(), opts)
}
