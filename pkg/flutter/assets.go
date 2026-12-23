package flutter

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"
)

// buildFileTypes are the parts of a Flutter Web build that decide how long it
// takes to start. The value says whether the type is worth compressing.
var buildFileTypes = map[string]bool{
	".js": true, ".mjs": true, ".json": true, ".wasm": true, ".css": true, ".svg": true,
	".otf": true, ".ttf": true, ".bin": true, ".frag": true, ".symbols": true,
	".woff": false, ".woff2": false,
}

const (
	cacheForever    = "public, max-age=31536000, immutable"
	cacheRevalidate = "no-cache"
)

// buildAssets serves the files of a web build with an ETag of their content,
// compressed for browsers that accept it.
type buildAssets struct {
	fsys  fs.FS
	mu    sync.Mutex
	files map[string]*buildFile
}

type buildFile struct {
	modTime time.Time
	size    int64
	hash    string
	gzipped []byte // nil until first asked for, or when it saves nothing
	tried   bool
}

func newBuildAssets(fsys fs.FS) *buildAssets {
	return &buildAssets{fsys: fsys, files: map[string]*buildFile{}}
}

// load returns the plain content of name and what is known about it. The
// content is nil when it was not needed: for a hash or a compressed copy that
// is already there. The file is examined again when it changed on disk.
func (a *buildAssets) load(name string, compress, hashOnly bool) ([]byte, buildFile, error) {
	info, err := fs.Stat(a.fsys, name)
	if err != nil {
		return nil, buildFile{}, err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	f := a.files[name]
	fresh := f != nil && f.size == info.Size() && f.modTime.Equal(info.ModTime())
	if fresh && (hashOnly || compress && f.gzipped != nil) {
		return nil, *f, nil
	}
	content, err := fs.ReadFile(a.fsys, name)
	if err != nil {
		return nil, buildFile{}, err
	}
	if !fresh {
		sum := sha256.Sum256(content)
		f = &buildFile{modTime: info.ModTime(), size: info.Size(), hash: hex.EncodeToString(sum[:8])}
		a.files[name] = f
	}
	if compress && !f.tried {
		f.tried = true
		var buf bytes.Buffer
		zw := gzip.NewWriter(&buf)
		_, werr := zw.Write(content)
		if cerr := zw.Close(); werr == nil && cerr == nil && buf.Len() < len(content) {
			f.gzipped = buf.Bytes()
		}
	}
	return content, *f, nil
}

// hash returns the content hash of name, or "" when there is no such file.
func (a *buildAssets) hash(name string) string {
	_, f, err := a.load(name, false, true)
	if err != nil {
		return ""
	}
	return f.hash
}

// serve writes the build file name and reports whether it did; other file
// types are left to the caller.
//
// A request that names the current content (?v=<hash>) may be kept for good.
// Any other is checked with the server each time, which costs a 304 and not
// the file.
func (a *buildAssets) serve(w http.ResponseWriter, r *http.Request, name string) bool {
	ext := path.Ext(name)
	compressible, known := buildFileTypes[ext]
	if !known {
		return false
	}
	// a range is a part of the plain file
	compress := compressible && r.Header.Get("Range") == "" && acceptsGzip(r.Header.Get("Accept-Encoding"))
	content, f, err := a.load(name, compress, false)
	if err != nil {
		return false
	}

	h := w.Header()
	if t := mime.TypeByExtension(ext); t != "" {
		h.Set("Content-Type", t)
	}
	h.Set("Cache-Control", cacheRevalidate)
	if r.URL.Query().Get("v") == f.hash {
		h.Set("Cache-Control", cacheForever)
	}
	if compressible {
		h.Add("Vary", "Accept-Encoding")
	}
	etag := f.hash
	if compress && f.gzipped != nil {
		content = f.gzipped
		etag += "-gz"
		h.Set("Content-Encoding", "gzip")
	}
	h.Set("ETag", `"`+etag+`"`)
	// no Last-Modified: after a rollback the older file would look unchanged
	http.ServeContent(w, r, name, time.Time{}, bytes.NewReader(content))
	return true
}

// acceptsGzip reads an Accept-Encoding header.
func acceptsGzip(header string) bool {
	for _, part := range strings.Split(header, ",") {
		coding, params, _ := strings.Cut(part, ";")
		if !strings.EqualFold(strings.TrimSpace(coding), "gzip") {
			continue
		}
		q := strings.ReplaceAll(strings.TrimSpace(params), " ", "")
		return strings.TrimRight(strings.TrimPrefix(q, "q="), "0.") != "" || q == ""
	}
	return false
}
