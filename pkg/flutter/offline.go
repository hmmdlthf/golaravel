package flutter

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"path"
	"strings"
)

// offlineWorkerName is the service worker's file under the mount path. Its
// place decides what it controls: the app, and nothing beside it.
const offlineWorkerName = "offline-worker.js"

// offlineBuildHeader tells the worker which build a page belongs to.
const offlineBuildHeader = "X-Offline-Build"

//go:embed offline_worker.js
var offlineWorker string

// offlineOff replaces a worker an earlier release installed, once
// Options.Offline is off again: it removes the copies and itself.
const offlineOff = `self.addEventListener('install', () => self.skipWaiting());
self.addEventListener('activate', (e) => e.waitUntil((async () => {
  for (const name of await caches.keys()) {
    if (name.startsWith('golaravel-app:' + MOUNT + ':') || name === 'golaravel-cdn:' + MOUNT) await caches.delete(name);
  }
  await self.registration.unregister();
})()));
`

// offlineScript registers the worker once the app has started, and tells it
// what the page loaded. It asks the browser not to clear the app's data when
// the device runs low on space.
const offlineScript = `<script>
(function () {
  var sw = navigator.serviceWorker;
  if (!sw) return;
  function used() {
    var urls = performance.getEntriesByType('resource').map(function (r) { return r.name; });
    sw.ready.then(function (reg) { reg.active.postMessage({ golaravelUsed: urls }); });
  }
  addEventListener('load', function () {
    sw.register('offline-worker.js', { updateViaCache: 'none' }).then(function () {
      if (navigator.storage && navigator.storage.persist) navigator.storage.persist();
      [2000, 15000, 60000].forEach(function (ms) { setTimeout(used, ms); });
      sw.addEventListener('controllerchange', used);
    }).catch(function () {});
  });
})();
</script>
`

// offlineBuild lists what a build needs to start without the server, and
// names that content.
func offlineBuild(assets *buildAssets) (build string, files []string, err error) {
	sum := sha256.New()
	sum.Write([]byte(offlineWorker))
	err = fs.WalkDir(assets.fsys, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			// several rendering engines of which a browser uses one: the
			// worker keeps that one when it is asked for
			if name == "canvaskit" {
				return fs.SkipDir
			}
			return nil
		}
		if !offlineFile(name) {
			return nil
		}
		hash := assets.hash(name)
		sum.Write([]byte(name + "\x00" + hash + "\x00"))
		switch name {
		case "index.html": // kept as the page
			return nil
		case "main.dart.js":
			name += "?v=" + hash
		}
		files = append(files, name)
		return nil
	})
	return hex.EncodeToString(sum.Sum(nil)[:8]), files, err
}

func offlineFile(name string) bool {
	base := path.Base(name)
	switch {
	case strings.HasPrefix(base, "."), base == "NOTICES", base == "flutter_service_worker.js", base == offlineWorkerName:
		return false
	}
	switch path.Ext(base) {
	case ".symbols", ".map", ".deps":
		return false
	}
	return true
}

// offlineWorkerFor is the worker's script for the build mounted at base
// ("/app/").
func offlineWorkerFor(assets *buildAssets, base string, pass []string) ([]byte, error) {
	build, files, err := offlineBuild(assets)
	if err != nil {
		return nil, err
	}
	out := offlineWorker
	for _, v := range []struct {
		name  string
		value any
	}{{"__BUILD__", build}, {"__MOUNT__", base}, {"__FILES__", append([]string{}, files...)}, {"__PASS__", append([]string{}, pass...)}} {
		js, err := json.Marshal(v.value)
		if err != nil {
			return nil, err
		}
		out = strings.Replace(out, v.name, string(js), 1)
	}
	return []byte(out), nil
}

// offlineOffFor is the script that takes the worker away again.
func offlineOffFor(base string) []byte {
	js, _ := json.Marshal(base)
	return []byte("const MOUNT = " + string(js) + ";\n" + offlineOff)
}

func injectOfflineScript(page []byte) []byte {
	if i := bytes.LastIndex(page, []byte("</body>")); i >= 0 {
		return append(append(append([]byte{}, page[:i]...), offlineScript...), page[i:]...)
	}
	return append(append([]byte{}, page...), offlineScript...)
}
