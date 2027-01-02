package flutter

import (
	"bytes"
	"html"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/hmmdlthf/golaravel/pkg/context"
	"github.com/hmmdlthf/golaravel/pkg/router"
	"github.com/hmmdlthf/golaravel/pkg/seo"
)

func init() {
	_ = mime.AddExtensionType(".wasm", "application/wasm")
	_ = mime.AddExtensionType(".otf", "font/otf")
	_ = mime.AddExtensionType(".ttf", "font/ttf")
	_ = mime.AddExtensionType(".woff", "font/woff")
	_ = mime.AddExtensionType(".woff2", "font/woff2")
	_ = mime.AddExtensionType(".json", "application/json")
	_ = mime.AddExtensionType(".bin", "application/octet-stream")
	_ = mime.AddExtensionType(".frag", "text/plain")
}

// Options defines configuration for serving Flutter Web applications from GoLaravel.
type Options struct {
	MountPath     string        // e.g. "/" or "/app"
	DistDir       string        // path to flutter build/web directory
	FS            fs.FS         // the build itself (index.html at its root), e.g. an embed.FS; used instead of DistDir
	FallbackSPA   bool          // fallback non-file routes to index.html for Flutter Web client routing
	LoadingConfig LoadingConfig // visual pre-Flutter HTML/CSS loading screen configuration
	Version       string        // application semantic version (e.g. "1.4.0")
	BuildID       string        // deployed build identifier / timestamp

	// PageUsing is what the page says about itself, per request: its title,
	// icon and link preview, instead of the build's. For apps served to
	// several brands, by host for example. nil keeps the build's.
	PageUsing func(c *context.Context) seo.Page
	// LoadingUsing changes the loading screen per request (its name, logo
	// and colours). cfg is a copy of LoadingConfig.
	LoadingUsing func(c *context.Context, cfg *LoadingConfig)

	// Offline lets the app open when the server can't be reached: the
	// browser keeps the page and the build after the first visit. Browsers
	// allow it over https (and on localhost). Switching it off again removes
	// what was kept. The app's data is the app's to keep: see OfflineStore,
	// Mirror and Outbox in clients/flutter.
	Offline bool
	// OfflinePass are the paths under MountPath that belong to the server
	// and not to the app, such as "api/" (the default) and downloads: they
	// are never answered with the kept page.
	OfflinePass []string
}

// DefaultOptions provides default settings for Flutter Web serving.
func DefaultOptions() Options {
	return Options{
		MountPath:     "/app",
		DistDir:       "client/build/web",
		FallbackSPA:   true,
		LoadingConfig: DefaultLoadingConfig(),
	}
}

// findDistDir searches for the Flutter Web build directory across common workspace locations.
func findDistDir(configured string) string {
	candidates := []string{
		configured,
		filepath.Join("example", "client", "build", "web"),
		filepath.Join("client", "build", "web"),
	}
	for _, c := range candidates {
		if c == "" {
			continue
		}
		if info, err := os.Stat(filepath.Join(c, "index.html")); err == nil && !info.IsDir() {
			return c
		}
	}
	return configured
}

// flutterWorker is where flutter_bootstrap.js asks for Flutter's service
// worker: the setting with its values. The loader above it in the same file
// reads the setting under that name (serviceWorkerSettings:e) and must keep
// it. With both renamed they still match, and on a browser that has the
// offline worker, Flutter's worker replaces it and reloads every open page.
var flutterWorker = regexp.MustCompile(`serviceWorkerSettings:\s*\{`)

// ServeWeb registers routes to serve a Flutter Web build from GoLaravel.
//
// The build's code and fonts are sent compressed and carry an ETag, and
// main.dart.js is requested by its content hash, so a browser downloads each
// version of the app once and reloads start from its cache. index.html is
// never cached: a new release shows on the next reload.
func ServeWeb(r *router.Router, opts ...Options) {
	config := DefaultOptions()
	if len(opts) > 0 {
		config = opts[0]
	}

	mount := config.MountPath
	if !strings.HasPrefix(mount, "/") {
		mount = "/" + mount
	}
	mount = strings.TrimSuffix(mount, "/")

	fsys, source := config.FS, "the embedded build"
	if fsys == nil {
		source = findDistDir(config.DistDir)
		fsys = os.DirFS(source)
	}
	assets := newBuildAssets(fsys)
	fileServer := http.StripPrefix(mount, http.FileServerFS(fsys))
	noStore := func(c *context.Context) {
		c.SetHeader("Cache-Control", "no-cache, no-store, must-revalidate")
		c.SetHeader("Pragma", "no-cache")
		c.SetHeader("Expires", "0")
	}

	base := mount + "/"
	pass := config.OfflinePass
	if pass == nil {
		pass = []string{"api/"}
	}

	serveIndex := func(c *context.Context) error {
		content, err := fs.ReadFile(fsys, "index.html")
		if err != nil {
			return c.String(http.StatusNotFound, "Flutter Web index.html not found in: %s", source)
		}

		// Adjust <base href="..."> if mounted under a sub-path like /app/
		for _, built := range []string{`<base href="/">`, `<base href="$FLUTTER_BASE_HREF">`} {
			content = bytes.Replace(content, []byte(built), []byte(`<base href="`+base+`">`), 1)
		}

		// Inject version and build-id meta tags if configured
		if config.Version != "" || config.BuildID != "" {
			metaTags := ""
			if config.Version != "" {
				metaTags += `<meta name="app-version" content="` + html.EscapeString(config.Version) + `">`
				c.SetHeader("X-App-Version", config.Version)
			}
			if config.BuildID != "" {
				metaTags += `<meta name="app-build-id" content="` + html.EscapeString(config.BuildID) + `">`
				c.SetHeader("X-App-Build-ID", config.BuildID)
			}
			if strings.Contains(string(content), "<head>") {
				content = bytes.Replace(content, []byte("<head>"), []byte("<head>\n  "+metaTags), 1)
			}
		}

		if config.PageUsing != nil {
			content = seo.Apply(content, config.PageUsing(c))
		}

		// Inject customizable pre-loader screen into index.html
		loading := config.LoadingConfig
		if config.LoadingUsing != nil {
			config.LoadingUsing(c, &loading)
		}
		if loading.Enabled {
			content = InjectLoadingScreen(content, loading)
		}
		if config.Offline {
			build, _, err := offlineBuild(assets)
			if err != nil {
				return err
			}
			c.SetHeader(offlineBuildHeader, build)
			content = injectOfflineScript(content)
		}

		noStore(c)
		return c.Bytes(http.StatusOK, "text/html; charset=utf-8", content)
	}

	// 1. If mounted on sub-path (e.g. /app), register /app to redirect to /app/
	if mount != "" {
		r.GET(mount, func(c *context.Context) error {
			return c.Redirect(http.StatusMovedPermanently, mount+"/")
		})
	}

	// 2. Catch-all route for Flutter Web (handles /app/, /app/main.dart.js, /app/settings, etc.)
	routePath := mount + "/*filepath"
	if mount == "" {
		routePath = "/*filepath"
	}

	r.GET(routePath, func(c *context.Context) error {
		name := strings.TrimPrefix(path.Clean("/"+c.Param("filepath")), "/")
		if name == "" || name == "index.html" {
			return serveIndex(c)
		}
		if name == offlineWorkerName {
			script := offlineOffFor(base)
			if config.Offline {
				var err error
				if script, err = offlineWorkerFor(assets, base, pass); err != nil {
					return err
				}
			}
			noStore(c)
			return c.Bytes(http.StatusOK, "application/javascript; charset=utf-8", script)
		}

		if info, err := fs.Stat(fsys, name); err == nil && !info.IsDir() {
			// flutter_bootstrap.js asks for main.dart.js by its content, and
			// must not register Flutter's service worker (Options.Offline has its own)
			if name == "flutter_bootstrap.js" {
				content, err := fs.ReadFile(fsys, name)
				if err != nil {
					return err
				}
				if hash := assets.hash("main.dart.js"); hash != "" {
					content = bytes.ReplaceAll(content, []byte(`"mainJsPath":"main.dart.js"`), []byte(`"mainJsPath":"main.dart.js?v=`+hash+`"`))
				}
				content = flutterWorker.ReplaceAll(content, []byte(`/* disabled */ _swSettings: {`))
				noStore(c)
				return c.Bytes(http.StatusOK, "application/javascript; charset=utf-8", content)
			}
			if !assets.serve(&c.Response, c.Request, name) {
				fileServer.ServeHTTP(&c.Response, c.Request)
			}
			return nil
		}

		// Fallback to index.html for Flutter client-side SPA routing
		if config.FallbackSPA {
			return serveIndex(c)
		}

		return c.String(http.StatusNotFound, "Flutter Web asset '%s' not found", name)
	})
}
