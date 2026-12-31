package flutter

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/hmmdlthf/golaravel/pkg/context"
	"github.com/hmmdlthf/golaravel/pkg/router"
	"github.com/hmmdlthf/golaravel/pkg/seo"
)

func TestFlutter_ServeWeb(t *testing.T) {
	// Create mock web dist directory
	tmpDir, err := os.MkdirTemp("", "flutter_web_dist_*")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmpDir)

	indexHTML := `<!DOCTYPE html><html><head><title>Flutter Web</title></head><body>Flutter App Body</body></html>`
	if err := os.WriteFile(filepath.Join(tmpDir, "index.html"), []byte(indexHTML), 0644); err != nil {
		t.Fatal(err)
	}

	mainDartJS := `console.log("Flutter engine loaded");`
	if err := os.WriteFile(filepath.Join(tmpDir, "main.dart.js"), []byte(mainDartJS), 0644); err != nil {
		t.Fatal(err)
	}

	r := router.New()
	ServeWeb(r, Options{
		MountPath:   "/app",
		DistDir:     tmpDir,
		FallbackSPA: true,
	})

	// 1. Test fetching static asset
	w1 := httptest.NewRecorder()
	req1 := httptest.NewRequest(http.MethodGet, "/app/main.dart.js", nil)
	c1 := context.NewContext()
	c1.Reset(w1, req1)
	handlers := r.Match("GET", "/app/main.dart.js", c1)
	if handlers == nil {
		t.Fatal("expected match for /app/main.dart.js")
	}
	c1.SetHandlers(handlers)
	_ = c1.Next()

	if !strings.Contains(w1.Body.String(), `console.log("Flutter engine loaded")`) {
		t.Fatalf("expected main.dart.js content, got %s", w1.Body.String())
	}

	// 2. Test SPA fallback for client-side route (/app/dashboard/settings)
	w2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodGet, "/app/dashboard/settings", nil)
	c2 := context.NewContext()
	c2.Reset(w2, req2)
	handlers2 := r.Match("GET", "/app/dashboard/settings", c2)
	if handlers2 == nil {
		t.Fatal("expected match for /app/dashboard/settings")
	}
	c2.SetHandlers(handlers2)
	_ = c2.Next()

	if !strings.Contains(w2.Body.String(), "<title>Flutter Web</title>") {
		t.Fatalf("expected fallback to index.html, got %s", w2.Body.String())
	}
}

// serve requests path from a ServeWeb router with the given request headers.
func serve(t *testing.T, r *router.Router, path string, headers map[string]string) *http.Response {
	t.Helper()
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	c := context.NewContext()
	c.Reset(w, req)
	handlers := r.Match("GET", req.URL.Path, c)
	if handlers == nil {
		t.Fatalf("no route for %s", path)
	}
	c.SetHandlers(handlers)
	if err := c.Next(); err != nil {
		t.Fatal(err)
	}
	return w.Result()
}

func text(t *testing.T, r io.Reader) string {
	t.Helper()
	b, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestFlutter_ServeWebDownloadsTheAppOnce(t *testing.T) {
	js := strings.Repeat(`console.log("app");`, 200)
	build := fstest.MapFS{
		"index.html":           {Data: []byte(`<html><head><base href="$FLUTTER_BASE_HREF"></head><body></body></html>`)},
		"flutter_bootstrap.js": {Data: []byte(`load({serviceWorkerSettings: {}, "mainJsPath":"main.dart.js"})`)},
		"main.dart.js":         {Data: []byte(js)},
		"icons/a.png":          {Data: []byte("png")},
	}
	r := router.New()
	ServeWeb(r, Options{MountPath: "/app", FS: build, FallbackSPA: true, BuildID: "b1"})

	index := serve(t, r, "/app/", nil)
	if !strings.Contains(index.Header.Get("Cache-Control"), "no-store") || !strings.Contains(text(t, index.Body), `<base href="/app/">`) {
		t.Fatal("index.html must not be cached and needs the mount path as its base")
	}

	boot := text(t, serve(t, r, "/app/flutter_bootstrap.js", nil).Body)
	m := regexp.MustCompile(`main\.dart\.js\?v=[0-9a-f]+`).FindString(boot)
	if m == "" || strings.Contains(boot, "serviceWorkerSettings:") {
		t.Fatalf("bootstrap = %s", boot)
	}

	gz := serve(t, r, "/app/"+m, map[string]string{"Accept-Encoding": "gzip, deflate, br"})
	if gz.Header.Get("Content-Encoding") != "gzip" || !strings.Contains(gz.Header.Get("Cache-Control"), "immutable") {
		t.Fatalf("headers = %v", gz.Header)
	}
	zr, err := gzip.NewReader(gz.Body)
	if err != nil {
		t.Fatal(err)
	}
	if text(t, zr) != js {
		t.Fatal("the compressed app differs from the build")
	}

	// a browser that takes no gzip, and one that refuses it
	for _, accept := range []string{"", "br", "gzip;q=0"} {
		plain := serve(t, r, "/app/"+m, map[string]string{"Accept-Encoding": accept})
		if plain.Header.Get("Content-Encoding") != "" || text(t, plain.Body) != js {
			t.Fatalf("Accept-Encoding %q got %v", accept, plain.Header)
		}
	}
	part := serve(t, r, "/app/"+m, map[string]string{"Accept-Encoding": "gzip", "Range": "bytes=0-6"})
	if part.StatusCode != http.StatusPartialContent || text(t, part.Body) != "console" {
		t.Fatalf("range: %d", part.StatusCode)
	}

	// without the content's own address it is checked every time, for free
	for _, path := range []string{"/app/main.dart.js", "/app/main.dart.js?v=older"} {
		first := serve(t, r, path, map[string]string{"Accept-Encoding": "gzip"})
		if first.Header.Get("Cache-Control") != "no-cache" {
			t.Fatalf("%s: Cache-Control = %q", path, first.Header.Get("Cache-Control"))
		}
		again := serve(t, r, path, map[string]string{"Accept-Encoding": "gzip", "If-None-Match": first.Header.Get("ETag")})
		if again.StatusCode != http.StatusNotModified {
			t.Fatalf("%s: second request = %d, want 304", path, again.StatusCode)
		}
	}

	if got := text(t, serve(t, r, "/app/icons/a.png", nil).Body); got != "png" {
		t.Fatalf("other files: %q", got)
	}

	// a new build on disk gets a new address
	build["main.dart.js"] = &fstest.MapFile{Data: []byte(js + "//2")}
	if strings.Contains(text(t, serve(t, r, "/app/flutter_bootstrap.js", nil).Body), m+`"`) {
		t.Fatal("a changed app kept its old address")
	}
}

func TestFlutter_PagePerRequest(t *testing.T) {
	build := fstest.MapFS{"index.html": {Data: []byte(`<html><head><base href="/"><title>Platform</title><link rel="icon" href="favicon.png"></head><body></body></html>`)}}
	r := router.New()
	ServeWeb(r, Options{
		MountPath: "/app", FS: build, FallbackSPA: true,
		LoadingConfig: LoadingConfig{Enabled: true, BrandName: "Platform", PrimaryColor: "#111111"},
		PageUsing: func(c *context.Context) seo.Page {
			if c.Request.Host != "shop.test" {
				return seo.Page{}
			}
			return seo.Page{Title: "Tom's", Icon: "/tom.png"}
		},
		LoadingUsing: func(c *context.Context, cfg *LoadingConfig) {
			if c.Request.Host == "shop.test" {
				cfg.BrandName, cfg.PrimaryColor = `<b>Tom's</b>`, `red;}</style>`
			}
		},
	})
	get := func(host string) string {
		return text(t, serve(t, r, "http://"+host+"/app/", nil).Body)
	}
	shop := get("shop.test")
	for _, want := range []string{"<title>Tom&#39;s</title>", `<link rel="icon" href="/tom.png">`, `<base href="/app/">`, "&lt;b&gt;Tom&#39;s&lt;/b&gt;"} {
		if !strings.Contains(shop, want) {
			t.Errorf("missing %s in\n%s", want, shop)
		}
	}
	if strings.Contains(shop, "Platform") || strings.Contains(shop, "red;}") || strings.Contains(shop, "favicon.png") {
		t.Errorf("the platform's page or an unsafe colour is left:\n%s", shop)
	}
	if other := get("app.test"); !strings.Contains(other, "<title>Platform</title>") || strings.Contains(other, "Tom") || !strings.Contains(other, "#111111") {
		t.Errorf("another host changed:\n%s", other)
	}
}

// The loader Flutter puts at the top of flutter_bootstrap.js reads
// serviceWorkerSettings under that name too. Renaming both leaves them
// matched: on a browser that has the offline worker, the loader then replaces
// it with Flutter's own, which reloads every open page of the app, again and
// again.
func TestServeWeb_FlutterNeverRegistersItsWorker(t *testing.T) {
	const loader = `(()=>{async load({serviceWorkerSettings:e,onEntrypointLoaded:s}={}){e&&await worker.loadServiceWorker(e)}})();`
	r := router.New()
	ServeWeb(r, Options{MountPath: "/app", Offline: true, FS: fstest.MapFS{
		"index.html": {Data: []byte(`<html><head></head><body></body></html>`)},
		"flutter_bootstrap.js": {Data: []byte(loader + `
_flutter.loader.load({
  serviceWorkerSettings: {
    serviceWorkerVersion: "4249450740"
  }
});`)},
	}})
	body := text(t, serve(t, r, "/app/flutter_bootstrap.js", nil).Body)
	if !strings.HasPrefix(body, loader) {
		t.Errorf("the loader was changed: %s", body)
	}
	if call := strings.TrimPrefix(body, loader); strings.Contains(call, "serviceWorkerSettings:") {
		t.Errorf("the page still asks for Flutter's worker: %s", call)
	}
}
