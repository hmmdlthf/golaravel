package storage_test

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/golaravel/golaravel/pkg/storage"
)

func paths(files []storage.FileEntry) []string {
	var out []string
	for _, f := range files {
		out = append(out, f.Path)
	}
	return out
}

func TestListLocalAndMemory(t *testing.T) {
	local, err := storage.NewLocalDriver(t.TempDir(), "/s", "k")
	if err != nil {
		t.Fatal(err)
	}
	for name, d := range map[string]storage.Driver{"local": local, "memory": storage.NewMemoryDriver("/m")} {
		for _, p := range []string{"t/1/a.jpg", "t/1/sub/b.png", "t/2/c.jpg", "other/d.txt"} {
			if err := d.Put(p, []byte("12345")); err != nil {
				t.Fatal(err)
			}
		}
		l := d.(storage.Lister)
		got, err := l.List("t")
		if err != nil {
			t.Fatal(err)
		}
		if want := []string{"t/1/a.jpg", "t/1/sub/b.png", "t/2/c.jpg"}; !reflect.DeepEqual(paths(got), want) {
			t.Fatalf("%s: %v", name, paths(got))
		}
		if got[0].Size != 5 || got[0].Modified.IsZero() {
			t.Fatalf("%s entry: %+v", name, got[0])
		}
		if all, _ := l.List(""); len(all) != 4 {
			t.Fatalf("%s whole disk: %v", name, paths(all))
		}
		if none, err := l.List("missing"); err != nil || len(none) != 0 {
			t.Fatalf("%s missing folder: %v %v", name, none, err)
		}
		if esc, _ := l.List("../.."); len(esc) != 4 { // cleaned to the disk's root
			t.Fatalf("%s escape: %v", name, paths(esc))
		}
	}
}

func TestListS3Pages(t *testing.T) {
	var queries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		queries = append(queries, r.URL.Path+"?"+r.URL.RawQuery)
		if r.URL.Query().Get("list-type") != "2" || r.Header.Get("Authorization") == "" {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if r.URL.Query().Get("continuation-token") == "" {
			fmt.Fprint(w, `<ListBucketResult><IsTruncated>true</IsTruncated><NextContinuationToken>p2</NextContinuationToken>
<Contents><Key>t/1/b.jpg</Key><Size>7</Size><LastModified>2026-12-01T10:00:00.000Z</LastModified></Contents>
<Contents><Key>t/1/</Key><Size>0</Size></Contents></ListBucketResult>`)
			return
		}
		fmt.Fprint(w, `<ListBucketResult><IsTruncated>false</IsTruncated>
<Contents><Key>t/1/a.jpg</Key><Size>3</Size><LastModified>2026-12-02T10:00:00Z</LastModified></Contents></ListBucketResult>`)
	}))
	defer srv.Close()
	d, err := storage.NewS3Driver(storage.S3Config{Bucket: "b", Endpoint: srv.URL, UsePathStyle: true, AccessKey: "a", SecretKey: "s"})
	if err != nil {
		t.Fatal(err)
	}
	got, err := d.List("t/1")
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"t/1/a.jpg", "t/1/b.jpg"}; !reflect.DeepEqual(paths(got), want) || got[1].Size != 7 || got[1].Modified.Year() != 2026 {
		t.Fatalf("s3 list: %+v", got)
	}
	if len(queries) != 2 || !strings.HasPrefix(queries[0], "/b/?") || !strings.Contains(queries[0], "prefix=t%2F1%2F") {
		t.Fatalf("requests: %v", queries)
	}
}

func TestUsage(t *testing.T) {
	storage.RegisterDisk("usage-mem", storage.NewMemoryDriver("/u"))
	d := storage.Disk("usage-mem")
	_ = d.Put("t/1/a.jpg", bytes.Repeat([]byte("x"), 100))
	_ = d.Put("t/1/sub/b.jpg", bytes.Repeat([]byte("x"), 50))
	_ = d.Put("t/2/c.jpg", bytes.Repeat([]byte("x"), 10))
	_ = d.Put("t/loose.txt", []byte("x"))
	rows, err := storage.Usage("usage-mem", "t", 2)
	if err != nil {
		t.Fatal(err)
	}
	want := []storage.FolderUsage{{Folder: "t/1", Bytes: 150, Files: 2}, {Folder: "t/2", Bytes: 10, Files: 1}, {Folder: "t", Bytes: 1, Files: 1}}
	if !reflect.DeepEqual(rows, want) {
		t.Fatalf("usage: %+v", rows)
	}
	if total, _ := storage.Usage("usage-mem", "t", 0); len(total) != 1 || total[0].Bytes != 161 {
		t.Fatalf("total: %+v", total)
	}
	if _, err := storage.Usage("no-such-disk", "", 1); err == nil {
		t.Fatal("unknown disk")
	}
}

func TestPruneImages(t *testing.T) {
	root := t.TempDir()
	local, err := storage.NewLocalDriver(root, "/p", "k")
	if err != nil {
		t.Fatal(err)
	}
	storage.RegisterDisk("prune-local", local)
	used, _ := storage.PutImage("prune-local", "t/1/products", photo(t, 600, 400), storage.ImageOptions{})
	unused, _ := storage.PutImage("prune-local", "t/1/products", photo(t, 600, 400), storage.ImageOptions{})
	_ = local.Put("t/1/products/gone@thumb.webp", []byte("size of a removed original"))
	_ = local.Put("tmp-uploads/x/y.jpg", []byte("being uploaded"))
	fresh, _ := storage.PutImage("prune-local", "t/1/products", photo(t, 600, 400), storage.ImageOptions{})

	old := time.Now().Add(-48 * time.Hour)
	for _, p := range []string{used.Path, unused.Path, "t/1/products/gone@thumb.webp", "tmp-uploads/x/y.jpg"} {
		_ = os.Chtimes(filepath.Join(root, p), old, old)
	}
	for _, s := range append(used.Sizes, unused.Sizes...) {
		_ = os.Chtimes(filepath.Join(root, s.Path), old, old)
	}
	keep := func(p string) bool { return p == used.Path }

	dry, err := storage.PruneImages("prune-local", "", storage.PruneOptions{Keep: keep, DryRun: true})
	if err != nil {
		t.Fatal(err)
	}
	if !local.Exists(unused.Path) || len(dry.Removed) == 0 {
		t.Fatalf("dry run: %+v", dry)
	}
	res, err := storage.PruneImages("prune-local", "", storage.PruneOptions{Keep: keep})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(res.Removed, dry.Removed) || res.Kept != 1 || res.Bytes <= 0 {
		t.Fatalf("prune: %+v (dry %+v)", res, dry.Removed)
	}
	// the unused image and its sizes, and the size whose original is gone
	if local.Exists(unused.Path) || local.Exists(unused.Sizes[0].Path) || local.Exists("t/1/products/gone@thumb.webp") {
		t.Fatalf("left: %v", res.Removed)
	}
	// the used image, the fresh upload and the temporary area stay
	for _, p := range []string{used.Path, used.Sizes[0].Path, fresh.Path, fresh.Sizes[0].Path, "tmp-uploads/x/y.jpg"} {
		if !local.Exists(p) {
			t.Fatalf("%s removed", p)
		}
	}
	if _, err := storage.PruneImages("prune-local", "", storage.PruneOptions{}); err == nil {
		t.Fatal("Keep is required")
	}
}
