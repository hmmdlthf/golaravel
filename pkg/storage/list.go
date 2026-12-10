package storage

import (
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// FileEntry is a stored file found by List.
type FileEntry struct {
	Path     string // relative to the disk, with forward slashes
	Size     int64
	Modified time.Time
}

// Lister is implemented by drivers that can list their files (local,
// memory and S3 disks).
type Lister interface {
	// List returns every file under dir ("" for the whole disk), at any
	// depth, sorted by path.
	List(dir string) ([]FileEntry, error)
}

// ErrNotListable is returned for a disk whose driver can't list files.
var ErrNotListable = errors.New("storage: this disk can't list its files")

// List returns every file under dir on the named disk ("" is the default
// disk), sorted by path.
func List(disk, dir string) ([]FileEntry, error) {
	d := Disk(disk)
	if d == nil || !HasDisk(disk) {
		return nil, fmt.Errorf("storage: disk %q is not configured", disk)
	}
	l, ok := d.(Lister)
	if !ok {
		return nil, ErrNotListable
	}
	return l.List(dir)
}

func cleanDir(dir string) string {
	dir = strings.Trim(path.Clean("/"+filepath.ToSlash(dir)), "/")
	if dir == "." {
		return ""
	}
	return dir
}

// List implements Lister.
func (d *LocalDriver) List(dir string) ([]FileEntry, error) {
	dir = cleanDir(dir)
	root := d.fullPath(dir)
	var out []FileEntry
	err := filepath.WalkDir(root, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return nil
			}
			return err
		}
		if e.IsDir() || !e.Type().IsRegular() {
			return nil
		}
		info, err := e.Info()
		if err != nil {
			return nil // removed meanwhile
		}
		rel, err := filepath.Rel(d.basePath, p)
		if err != nil {
			return err
		}
		out = append(out, FileEntry{Path: filepath.ToSlash(rel), Size: info.Size(), Modified: info.ModTime()})
		return nil
	})
	if errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, err
}

// List implements Lister.
func (d *MemoryDriver) List(dir string) ([]FileEntry, error) {
	prefix := memKey(dir)
	if prefix != "" {
		prefix += "/"
	}
	d.mu.RLock()
	defer d.mu.RUnlock()
	var out []FileEntry
	for k, f := range d.files {
		if strings.HasPrefix(k, prefix) {
			out = append(out, FileEntry{Path: k, Size: int64(len(f.data)), Modified: f.modified})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

// List implements Lister with S3 ListObjectsV2, a page at a time.
func (d *S3Driver) List(dir string) ([]FileEntry, error) {
	prefix := cleanDir(dir)
	if prefix != "" {
		prefix += "/"
	}
	var out []FileEntry
	token := ""
	for {
		u, err := d.buildURL("")
		if err != nil {
			return nil, err
		}
		if d.isPathStyle {
			u.Path = strings.TrimRight(u.Path, "/") + "/"
		} else {
			u.Path = "/"
		}
		q := url.Values{"list-type": {"2"}}
		if prefix != "" {
			q.Set("prefix", prefix)
		}
		if token != "" {
			q.Set("continuation-token", token)
		}
		u.RawQuery = q.Encode()
		req, err := http.NewRequest(http.MethodGet, u.String(), nil)
		if err != nil {
			return nil, err
		}
		SignS3Request(req, nil, d.cfg.AccessKey, d.cfg.SecretKey, d.cfg.Region, "s3", time.Now())
		resp, err := d.client.Do(req)
		if err != nil {
			return nil, err
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
		resp.Body.Close()
		if err != nil {
			return nil, err
		}
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("storage: s3 list failed with status %d", resp.StatusCode)
		}
		var page struct {
			Contents []struct {
				Key          string `xml:"Key"`
				Size         int64  `xml:"Size"`
				LastModified string `xml:"LastModified"`
			} `xml:"Contents"`
			IsTruncated           bool   `xml:"IsTruncated"`
			NextContinuationToken string `xml:"NextContinuationToken"`
		}
		if err := xml.Unmarshal(body, &page); err != nil {
			return nil, fmt.Errorf("storage: s3 list: %w", err)
		}
		for _, c := range page.Contents {
			if strings.HasSuffix(c.Key, "/") {
				continue // a folder marker
			}
			t, _ := time.Parse(time.RFC3339, c.LastModified)
			out = append(out, FileEntry{Path: c.Key, Size: c.Size, Modified: t})
		}
		if !page.IsTruncated || page.NextContinuationToken == "" {
			break
		}
		token = page.NextContinuationToken
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

// FolderUsage is the space used by one folder (Usage).
type FolderUsage struct {
	Folder string
	Bytes  int64
	Files  int
}

// Usage adds up the files under dir per folder, grouping paths by their
// first depth segments (depth 2 for "t/<tenant>"; 0 is one total for dir).
// Sorted by bytes, largest first.
func Usage(disk, dir string, depth int) ([]FolderUsage, error) {
	files, err := List(disk, dir)
	if err != nil {
		return nil, err
	}
	by := map[string]*FolderUsage{}
	for _, f := range files {
		key := cleanDir(dir)
		if depth > 0 {
			parts := strings.Split(f.Path, "/")
			if len(parts)-1 < depth { // a file above the grouping depth
				key = path.Dir(f.Path)
			} else {
				key = strings.Join(parts[:depth], "/")
			}
		}
		u := by[key]
		if u == nil {
			u = &FolderUsage{Folder: key}
			by[key] = u
		}
		u.Bytes += f.Size
		u.Files++
	}
	out := make([]FolderUsage, 0, len(by))
	for _, u := range by {
		out = append(out, *u)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Bytes != out[j].Bytes {
			return out[i].Bytes > out[j].Bytes
		}
		return out[i].Folder < out[j].Folder
	})
	return out, nil
}

// PruneOptions configures PruneImages.
type PruneOptions struct {
	// Keep reports whether an original is still used (by a database row).
	// Required.
	Keep func(original string) bool
	// OlderThan protects recent files (default 24 hours), so an upload
	// being saved is never removed.
	OlderThan time.Duration
	// DryRun reports what would be removed without removing it.
	DryRun bool
}

// PruneResult lists what PruneImages removed (or would remove).
type PruneResult struct {
	Removed []string
	Bytes   int64
	Kept    int // originals still used
}

// PruneImages removes the images under dir that nothing uses any more:
// originals Keep refuses go with their sizes, and sizes whose original is
// gone go too. Files newer than OlderThan and the temporary upload area
// (tmp-uploads/) are left alone.
func PruneImages(disk, dir string, opts PruneOptions) (PruneResult, error) {
	var res PruneResult
	if opts.Keep == nil {
		return res, errors.New("storage: PruneImages needs Keep")
	}
	if opts.OlderThan <= 0 {
		opts.OlderThan = 24 * time.Hour
	}
	files, err := List(disk, dir)
	if err != nil {
		return res, err
	}
	cutoff := time.Now().Add(-opts.OlderThan)
	d := Disk(disk)

	// originals by folder and name without extension, to match sizes
	// ("a/x@thumb.webp" belongs to "a/x.<ext>")
	type key struct{ dir, stem string }
	originals := map[key]FileEntry{}
	var sizes []FileEntry
	for _, f := range files {
		if strings.HasPrefix(f.Path, "tmp-uploads/") {
			continue
		}
		base := path.Base(f.Path)
		stem := strings.TrimSuffix(base, path.Ext(base))
		if i := strings.LastIndexByte(stem, '@'); i > 0 {
			sizes = append(sizes, f)
			continue
		}
		originals[key{path.Dir(f.Path), stem}] = f
	}
	remove := func(f FileEntry) {
		if !opts.DryRun {
			if err := d.Delete(f.Path); err != nil && !errors.Is(err, ErrFileNotFound) {
				return
			}
		}
		res.Removed = append(res.Removed, f.Path)
		res.Bytes += f.Size
	}
	gone := map[key]bool{}
	for k, f := range originals {
		if opts.Keep(f.Path) {
			res.Kept++
			continue
		}
		if f.Modified.After(cutoff) {
			continue
		}
		gone[k] = true
		remove(f)
	}
	for _, f := range sizes {
		base := path.Base(f.Path)
		stem := strings.TrimSuffix(base, path.Ext(base))
		k := key{path.Dir(f.Path), stem[:strings.LastIndexByte(stem, '@')]}
		if _, has := originals[k]; has && !gone[k] {
			continue
		}
		if !gone[k] && f.Modified.After(cutoff) {
			continue
		}
		remove(f)
	}
	sort.Strings(res.Removed)
	return res, nil
}
