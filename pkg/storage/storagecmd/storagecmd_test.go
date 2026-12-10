package storagecmd_test

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/golaravel/golaravel/pkg/imaging"
	"github.com/golaravel/golaravel/pkg/storage"
	"github.com/golaravel/golaravel/pkg/storage/storagecmd"
)

func pic(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 500, 300))
	for i := range img.Pix {
		img.Pix[i] = 200
	}
	img.Set(1, 1, color.Black)
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestCommands(t *testing.T) {
	root := t.TempDir()
	local, err := storage.NewLocalDriver(root, "/s", "k")
	if err != nil {
		t.Fatal(err)
	}
	storage.RegisterDisk("cmd-disk", local)
	a, _ := storage.PutImage("cmd-disk", "t/1/products", pic(t), storage.ImageOptions{})
	b, _ := storage.PutImage("cmd-disk", "t/2/products", pic(t), storage.ImageOptions{})
	old := time.Now().Add(-72 * time.Hour)
	_ = filepath.Walk(root, func(p string, _ os.FileInfo, _ error) error { return os.Chtimes(p, old, old) })

	var images []storagecmd.Image
	var out bytes.Buffer
	cfg := storagecmd.Config{Disk: "cmd-disk", Dir: "t", Out: &out,
		Images: func(_ context.Context, yield func(storagecmd.Image) error) error {
			for _, im := range images {
				if err := yield(im); err != nil {
					return err
				}
			}
			return nil
		}}
	cmds := map[string]func([]string) error{}
	for _, c := range storagecmd.Commands(cfg) {
		cmds[c.Name] = c.Run
	}

	if err := cmds["storage:usage"](nil); err != nil {
		t.Fatal(err)
	}
	if s := out.String(); !strings.Contains(s, "t/1") || !strings.Contains(s, "t/2") || !strings.Contains(s, "total") {
		t.Fatalf("usage:\n%s", s)
	}

	// rebuild remakes a removed size; links are skipped
	_ = local.Delete(storage.ImageSizePath(a.Path, "thumb"))
	images = []storagecmd.Image{{Path: a.Path, Sizes: imaging.DefaultSizes}, {Path: "https://cdn.test/x.jpg", Sizes: imaging.DefaultSizes}}
	out.Reset()
	if err := cmds["images:rebuild"]([]string{"-dir", "t/1"}); err != nil {
		t.Fatal(err)
	}
	if !local.Exists(storage.ImageSizePath(a.Path, "thumb")) || !strings.Contains(out.String(), "rebuilt 1 images") {
		t.Fatalf("rebuild: %s", out.String())
	}

	// prune refuses when the app reports nothing, then removes b only
	images = nil
	if err := cmds["images:prune"](nil); err == nil {
		t.Fatal("prune with no images in use must refuse")
	}
	images = []storagecmd.Image{{Path: a.Path}}
	out.Reset()
	if err := cmds["images:prune"]([]string{"-dry-run"}); err != nil || !local.Exists(b.Path) || !strings.Contains(out.String(), "would remove") {
		t.Fatalf("dry run: %v %s", err, out.String())
	}
	if err := cmds["images:prune"](nil); err != nil {
		t.Fatal(err)
	}
	if local.Exists(b.Path) || local.Exists(storage.ImageSizePath(b.Path, "small")) || !local.Exists(a.Path) {
		t.Fatalf("prune: %s", out.String())
	}
	if storagecmd.HumanBytes(1536) != "1.5 KB" || storagecmd.HumanBytes(10) != "10 B" {
		t.Fatal("HumanBytes")
	}
}
