package flutter

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/hmmdlthf/golaravel/pkg/context"
	"github.com/hmmdlthf/golaravel/pkg/router"
)

func offlineFS() fstest.MapFS {
	f := func(s string) *fstest.MapFile { return &fstest.MapFile{Data: []byte(s)} }
	return fstest.MapFS{
		"index.html":                       f(`<html><head><base href="$FLUTTER_BASE_HREF"></head><body>app</body></html>`),
		"main.dart.js":                     f("main"),
		"flutter_bootstrap.js":             f(`{"mainJsPath":"main.dart.js"}`),
		"flutter_service_worker.js":        f("theirs"),
		"assets/FontManifest.json":         f("[]"),
		"assets/NOTICES":                   f("licences"),
		"canvaskit/canvaskit.wasm":         f("engine"),
		"canvaskit/chromium/canvaskit.js":  f("engine"),
		"main.dart.js.symbols":             f("symbols"),
		".last_build_id":                   f("1"),
		"assets/packages/x/fonts/Icon.otf": f("font"),
	}
}

func getFrom(t *testing.T, o Options, url string) *httptest.ResponseRecorder {
	t.Helper()
	r := router.New()
	ServeWeb(r, o)
	w := httptest.NewRecorder()
	c := context.NewContext()
	c.Reset(w, httptest.NewRequest(http.MethodGet, url, nil))
	handlers := r.Match("GET", url, c)
	if handlers == nil {
		t.Fatalf("nothing serves %s", url)
	}
	c.SetHandlers(handlers)
	if err := c.Next(); err != nil {
		t.Fatal(err)
	}
	return w
}

// setting reads a constant the worker was given.
func setting(t *testing.T, worker, name string, into any) {
	t.Helper()
	m := regexp.MustCompile(`(?m)^const ` + name + ` = (.*?);( //.*)?$`).FindStringSubmatch(worker)
	if m == nil {
		t.Fatalf("the worker has no %s", name)
	}
	if err := json.Unmarshal([]byte(m[1]), into); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
}

func TestOffline_WorkerKeepsWhatTheAppNeedsToStart(t *testing.T) {
	o := Options{MountPath: "/app", FS: offlineFS(), FallbackSPA: true, Offline: true}
	w := getFrom(t, o, "/app/offline-worker.js")
	if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/javascript") {
		t.Fatalf("content type %q", ct)
	}
	if cc := w.Header().Get("Cache-Control"); !strings.Contains(cc, "no-store") {
		t.Fatalf("a release would not be noticed: %q", cc)
	}
	var build, mount string
	var files, pass []string
	setting(t, w.Body.String(), "BUILD", &build)
	setting(t, w.Body.String(), "MOUNT", &mount)
	setting(t, w.Body.String(), "FILES", &files)
	setting(t, w.Body.String(), "PASS", &pass)
	if mount != "/app/" || !slices.Equal(pass, []string{"api/"}) {
		t.Fatalf("mount %q, pass %v", mount, pass)
	}
	main := newBuildAssets(o.FS).hash("main.dart.js")
	want := []string{"assets/FontManifest.json", "assets/packages/x/fonts/Icon.otf", "flutter_bootstrap.js", "main.dart.js?v=" + main}
	if !slices.Equal(files, want) {
		t.Fatalf("files %v, want %v", files, want)
	}

	page := getFrom(t, o, "/app/")
	if got := page.Header().Get("X-Offline-Build"); got == "" || got != build {
		t.Fatalf("the page is of build %q, the worker of %q", got, build)
	}
	if !strings.Contains(page.Body.String(), "sw.register('offline-worker.js'") {
		t.Fatal("the page does not register the worker")
	}
}

func TestOffline_AReleaseIsAnotherBuild(t *testing.T) {
	build := func(fs fstest.MapFS) string {
		return getFrom(t, Options{MountPath: "/app", FS: fs, Offline: true}, "/app/").Header().Get("X-Offline-Build")
	}
	a, same, b := offlineFS(), offlineFS(), offlineFS()
	b["assets/packages/x/fonts/Icon.otf"].Data = []byte("another font")
	if build(a) != build(same) {
		t.Fatal("the same build has two names")
	}
	if build(a) == build(b) {
		t.Fatal("a changed font kept the build's name")
	}
}

func TestOffline_OffRemovesTheWorker(t *testing.T) {
	o := Options{MountPath: "/app", FS: offlineFS(), FallbackSPA: true}
	if page := getFrom(t, o, "/app/"); strings.Contains(page.Body.String(), "offline-worker") || page.Header().Get("X-Offline-Build") != "" {
		t.Fatal("offline is off, and the page still asks for it")
	}
	if w := getFrom(t, o, "/app/offline-worker.js").Body.String(); !strings.Contains(w, "registration.unregister()") {
		t.Fatalf("a worker of an earlier release would stay: %s", w)
	}
}
