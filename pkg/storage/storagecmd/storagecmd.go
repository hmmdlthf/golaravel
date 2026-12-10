// Package storagecmd holds Artisan commands for stored files and images:
//
//	storage:usage [-disk public] [-dir t] [-depth 2]
//	images:rebuild [-dir t/42] [-dry-run]
//	images:prune [-dir t] [-older-than 24h] [-dry-run]
//
// The app says which images exist with an ImageSource (usually a few
// database queries); rebuild remakes their sizes and prune removes files
// none of them use:
//
//	reg := artisan.NewRegistry()
//	for _, c := range storagecmd.Commands(storagecmd.Config{Disk: "public", Dir: "t", Images: myImages}) {
//		reg.Register(c)
//	}
package storagecmd

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
	"time"

	"github.com/golaravel/golaravel/pkg/artisan"
	"github.com/golaravel/golaravel/pkg/imaging"
	"github.com/golaravel/golaravel/pkg/storage"
)

// Image is a stored image an app uses: its original's path on Disk and the
// sizes made for it.
type Image struct {
	Disk  string
	Path  string
	Sizes imaging.Sizes
}

// ImageSource calls yield for every stored image the app uses. Links and
// empty values must be left out (storagecmd skips values starting with
// http:, https:, / or data: as well).
type ImageSource func(ctx context.Context, yield func(Image) error) error

// Config configures the commands.
type Config struct {
	Disk   string      // default disk ("public" when empty)
	Dir    string      // default folder the commands look in ("" is the whole disk)
	Depth  int         // storage:usage grouping depth (default 2)
	Images ImageSource // required by images:rebuild and images:prune
	Out    io.Writer   // os.Stdout when nil
	// Context for the image source (context.Background when nil).
	Context func() context.Context
}

func (c Config) out() io.Writer {
	if c.Out != nil {
		return c.Out
	}
	return os.Stdout
}

func (c Config) ctx() context.Context {
	if c.Context != nil {
		return c.Context()
	}
	return context.Background()
}

func (c Config) disk() string {
	if c.Disk != "" {
		return c.Disk
	}
	return "public"
}

// Commands returns storage:usage, images:rebuild and images:prune.
func Commands(c Config) []*artisan.Command {
	return []*artisan.Command{
		{Name: "storage:usage", Description: "Show the space stored files use per folder", Run: c.Usage},
		{Name: "images:rebuild", Description: "Remake the sizes of every stored image", Run: c.Rebuild},
		{Name: "images:prune", Description: "Remove stored images nothing uses any more", Run: c.Prune},
	}
}

func isLink(v string) bool {
	return v == "" || strings.HasPrefix(v, "http:") || strings.HasPrefix(v, "https:") ||
		strings.HasPrefix(v, "/") || strings.HasPrefix(v, "data:")
}

func within(dir, p string) bool {
	dir = strings.Trim(dir, "/")
	return dir == "" || p == dir || strings.HasPrefix(p, dir+"/")
}

// Usage runs storage:usage.
func (c Config) Usage(args []string) error {
	fs := flag.NewFlagSet("storage:usage", flag.ContinueOnError)
	disk := fs.String("disk", c.disk(), "disk")
	dir := fs.String("dir", c.Dir, "folder")
	depth := fs.Int("depth", max(c.Depth, 2), "group by this many folder levels")
	if err := fs.Parse(args); err != nil {
		return err
	}
	rows, err := storage.Usage(*disk, *dir, *depth)
	if err != nil {
		return err
	}
	w := c.out()
	var total int64
	var files int
	for _, r := range rows {
		fmt.Fprintf(w, "%10s  %6d files  %s\n", HumanBytes(r.Bytes), r.Files, r.Folder)
		total += r.Bytes
		files += r.Files
	}
	fmt.Fprintf(w, "%10s  %6d files  total\n", HumanBytes(total), files)
	return nil
}

// Rebuild runs images:rebuild.
func (c Config) Rebuild(args []string) error {
	if c.Images == nil {
		return errors.New("images:rebuild: the app has no image source")
	}
	fs := flag.NewFlagSet("images:rebuild", flag.ContinueOnError)
	dir := fs.String("dir", c.Dir, "only images in this folder")
	dry := fs.Bool("dry-run", false, "list the images without rebuilding")
	if err := fs.Parse(args); err != nil {
		return err
	}
	w := c.out()
	var done, failed, skipped int
	err := c.Images(c.ctx(), func(im Image) error {
		if isLink(im.Path) || !within(*dir, im.Path) {
			return nil
		}
		disk := im.Disk
		if disk == "" {
			disk = c.disk()
		}
		if len(im.Sizes) == 0 || strings.EqualFold(path.Ext(im.Path), ".svg") {
			skipped++
			return nil
		}
		if *dry {
			fmt.Fprintf(w, "would rebuild %s\n", im.Path)
			done++
			return nil
		}
		if err := storage.RebuildImageSizes(disk, im.Path, im.Sizes); err != nil {
			fmt.Fprintf(w, "failed %s: %v\n", im.Path, err)
			failed++
			return nil
		}
		done++
		return nil
	})
	if err != nil {
		return err
	}
	fmt.Fprintf(w, "rebuilt %d images, %d failed, %d without sizes\n", done, failed, skipped)
	if failed > 0 {
		return fmt.Errorf("images:rebuild: %d images failed", failed)
	}
	return nil
}

// Prune runs images:prune.
func (c Config) Prune(args []string) error {
	if c.Images == nil {
		return errors.New("images:prune: the app has no image source")
	}
	fs := flag.NewFlagSet("images:prune", flag.ContinueOnError)
	disk := fs.String("disk", c.disk(), "disk")
	dir := fs.String("dir", c.Dir, "folder to sweep")
	older := fs.Duration("older-than", 24*time.Hour, "leave files newer than this")
	dry := fs.Bool("dry-run", false, "list what would be removed")
	force := fs.Bool("force", false, "sweep even when the app reports no images at all")
	if err := fs.Parse(args); err != nil {
		return err
	}
	used := map[string]bool{}
	err := c.Images(c.ctx(), func(im Image) error {
		d := im.Disk
		if d == "" {
			d = c.disk()
		}
		if d == *disk && !isLink(im.Path) {
			used[strings.TrimPrefix(path.Clean("/"+im.Path), "/")] = true
		}
		return nil
	})
	if err != nil {
		return err // never sweep with a partial list
	}
	if len(used) == 0 && !*force && !*dry {
		// most likely the wrong database: sweeping would remove everything
		return errors.New("images:prune: the app reports no images in use; check with -dry-run, then pass -force")
	}
	res, err := storage.PruneImages(*disk, *dir, storage.PruneOptions{
		Keep:      func(p string) bool { return used[p] },
		OlderThan: *older,
		DryRun:    *dry,
	})
	if err != nil {
		return err
	}
	w := c.out()
	verb := "removed"
	if *dry {
		verb = "would remove"
	}
	for _, p := range res.Removed {
		fmt.Fprintf(w, "%s %s\n", verb, p)
	}
	fmt.Fprintf(w, "%s %d files (%s); %d images in use\n", verb, len(res.Removed), HumanBytes(res.Bytes), res.Kept)
	return nil
}

// HumanBytes formats a byte count ("1.5 MB").
func HumanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGTPE"[exp])
}
