package storage_test

import (
	"bytes"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/golaravel/golaravel/pkg/imaging"
	"github.com/golaravel/golaravel/pkg/storage"
)

func photo(t *testing.T, w, h int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.Set(x, y, color.RGBA{uint8(x), uint8(y), 128, 255})
		}
	}
	var b bytes.Buffer
	if err := jpeg.Encode(&b, img, nil); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestPutImage(t *testing.T) {
	storage.RegisterDisk("img-mem", storage.NewMemoryDriver("/files"))
	d := storage.Disk("img-mem")
	data := photo(t, 1200, 800)

	st, err := storage.PutImage("img-mem", "t/acme/products", data, storage.ImageOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(st.Path, "t/acme/products/") || !strings.HasSuffix(st.Path, ".jpg") || st.Width != 1200 || st.Format != imaging.JPEG {
		t.Fatalf("original: %+v", st)
	}
	if got, _ := d.Get(st.Path); !bytes.Equal(got, data) {
		t.Fatal("original changed")
	}
	// 160, 480, 960 made; 1600 is wider than the photo
	if len(st.Sizes) != 3 || st.Sizes[0].Name != "thumb" || st.Sizes[2].Width != 960 {
		t.Fatalf("sizes: %+v", st.Sizes)
	}
	for _, s := range st.Sizes {
		if s.Path != storage.ImageSizePath(st.Path, s.Name) || !d.Exists(s.Path) {
			t.Fatalf("size %s at %s", s.Name, s.Path)
		}
	}
	if got := storage.ImageSizes("img-mem", st.Path, imaging.DefaultSizes); strings.Join(got, ",") != "thumb,small,medium" {
		t.Fatalf("ImageSizes: %v", got)
	}
	if u := storage.ImageSizeURL("img-mem", st.Path, "small"); !strings.HasSuffix(u, "@small.webp") {
		t.Fatalf("small URL: %s", u)
	}
	if u := storage.ImageSizeURL("img-mem", st.Path, "large"); !strings.HasSuffix(u, ".jpg") {
		t.Fatalf("missing size falls back to the original: %s", u)
	}
	if ss := storage.SrcSet("img-mem", st.Path, imaging.DefaultSizes, st.Width); !strings.Contains(ss, "@thumb.webp 160w") || !strings.HasSuffix(ss, ".jpg 1200w") {
		t.Fatalf("srcset: %s", ss)
	}

	// rebuild with other sizes: icons replace the photo sizes
	if err := storage.RebuildImageSizes("img-mem", st.Path, imaging.IconSizes); err != nil {
		t.Fatal(err)
	}
	if got := storage.ImageSizes("img-mem", st.Path, imaging.DefaultSizes); strings.Join(got, ",") != "thumb,small,large" {
		t.Fatalf("after rebuild: %v (medium is not an icon size)", got)
	}
	if err := storage.RebuildImageSizes("img-mem", st.Path, imaging.DefaultSizes); err != nil {
		t.Fatal(err)
	}

	if err := storage.DeleteImage("img-mem", st.Path); err != nil {
		t.Fatal(err)
	}
	for _, p := range append([]string{st.Path}, st.Sizes[0].Path, st.Sizes[2].Path) {
		if d.Exists(p) {
			t.Fatalf("%s left after DeleteImage", p)
		}
	}
	if err := storage.DeleteImage("img-mem", st.Path); err != nil {
		t.Fatalf("deleting twice: %v", err)
	}

	// not an image, whatever the name
	if _, err := storage.PutImage("img-mem", "x", []byte("<?php echo 1; ?>"), storage.ImageOptions{}); !errors.Is(err, imaging.ErrUnsupported) {
		t.Fatalf("php: %v", err)
	}
	// custom sizes and name; none made when the image is small
	small, err := storage.PutImage("img-mem", "x", photo(t, 100, 50), storage.ImageOptions{Name: "logo", Sizes: imaging.DefaultSizes})
	if err != nil || small.Path != "x/logo.jpg" || len(small.Sizes) != 0 {
		t.Fatalf("small: %v %+v", err, small)
	}
}

func TestServeImmutableNames(t *testing.T) {
	dir := t.TempDir()
	dm := storage.NewDiskManager()
	pub, err := storage.NewLocalDriver(dir, "/storage/public")
	if err != nil {
		t.Fatal(err)
	}
	pub.SetVisibility(storage.VisibilityPublic)
	dm.RegisterDisk("public", pub)
	name := strings.Repeat("a", 40)
	for _, p := range []string{name + ".jpg", name + "@thumb.webp", "logo.png"} {
		if err := pub.Put(p, photo(t, 2, 2)); err != nil {
			t.Fatal(err)
		}
	}
	for p, want := range map[string]string{
		name + ".jpg":        "immutable",
		name + "@thumb.webp": "immutable",
		"logo.png":           "max-age=3600",
	} {
		rec := httptest.NewRecorder()
		dm.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/storage/public/"+p, nil))
		if rec.Code != http.StatusOK || !strings.Contains(rec.Header().Get("Cache-Control"), want) {
			t.Fatalf("%s: %d %q", p, rec.Code, rec.Header().Get("Cache-Control"))
		}
	}
}
