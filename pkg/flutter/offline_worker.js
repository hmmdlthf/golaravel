// Keeps the app opening when the server can't be reached. Served by
// flutter.ServeWeb (Options.Offline), which fills in the lines below.
//
// Online nothing changes: the page and its files still come from the server,
// so a release shows on the next reload. The copies kept here are used when
// the server does not answer.
const BUILD = __BUILD__; // names this build's content
const MOUNT = __MOUNT__; // "/app/"
const FILES = __FILES__; // what the app needs to start, relative to MOUNT
const PASS = __PASS__; // paths under MOUNT that are never answered from here

const PREFIX = 'golaravel-app:' + MOUNT + ':';
const CACHE = PREFIX + BUILD;
const CDN = 'golaravel-cdn:' + MOUNT;
const WAIT = 5000; // a server silent for this long counts as unreachable
const names = new Set(FILES.map((f) => f.split('?')[0]));
const stale = new Set(); // clients that were given the kept page

// Flutter's engine and fonts, when the build takes them from Google. Their
// URLs carry a version, so a copy never goes out of date.
const fromCDN = (u) =>
  (u.hostname === 'www.gstatic.com' && u.pathname.startsWith('/flutter-canvaskit/')) ||
  u.hostname === 'fonts.gstatic.com';

// The rendering engine comes in several versions; only the one the browser
// asks for is kept.
const isEngine = (path) => path.startsWith('canvaskit/');

self.addEventListener('install', (e) => {
  self.skipWaiting();
  e.waitUntil(install());
});

async function install() {
  const cache = await caches.open(CACHE);
  const page = await fetch(MOUNT, { cache: 'no-store', credentials: 'same-origin' });
  if (!page.ok || page.headers.get('X-Offline-Build') !== BUILD) {
    throw new Error('the page belongs to another build'); // tried again on the next load
  }
  await cache.put(MOUNT, page);
  // 'no-cache' asks the server whether the browser's own copy is current
  await Promise.all(FILES.map(async (f) => {
    const res = await fetch(MOUNT + encodeURI(f), { cache: 'no-cache' });
    if (!res.ok) throw new Error(f + ': ' + res.status);
    await cache.put(MOUNT + encodeURI(f), res);
  }));
}

self.addEventListener('activate', (e) => {
  e.waitUntil((async () => {
    for (const name of await caches.keys()) {
      if (name.startsWith(PREFIX) && name !== CACHE) await caches.delete(name);
    }
    await self.clients.claim();
  })());
});

self.addEventListener('fetch', (e) => {
  const r = e.request;
  if (r.method !== 'GET' || r.headers.has('range')) return;
  const u = new URL(r.url);
  if (u.origin !== self.location.origin) {
    if (fromCDN(u)) e.respondWith(engine(r, CDN));
    return;
  }
  if (!u.pathname.startsWith(MOUNT)) return;
  const path = u.pathname.slice(MOUNT.length);
  if (PASS.some((p) => path.startsWith(p))) return;
  if (r.mode === 'navigate') {
    e.respondWith(page(e, path));
  } else if (names.has(plain(path)) || isEngine(path)) {
    e.respondWith(file(e, u, path));
  }
});

function plain(path) {
  try {
    return decodeURIComponent(path);
  } catch (_) {
    return path;
  }
}

// late gives up on a server that does not answer; the request itself goes on.
function late(promise) {
  promise.catch(() => {});
  return Promise.race([
    promise,
    new Promise((_, no) => setTimeout(() => no(new Error('no answer')), WAIT)),
  ]);
}

const gone = (res) => res.status >= 502 && res.status <= 504;

async function page(e, path) {
  const cache = await caches.open(CACHE);
  const kept = await cache.match(MOUNT);
  if (!kept) return fetch(e.request);
  try {
    const res = await late(fetch(e.request));
    if (!gone(res)) {
      if (path === '' && res.ok && res.headers.get('X-Offline-Build') === BUILD) {
        const copy = res.clone();
        e.waitUntil(cache.put(MOUNT, copy).catch(() => {}));
      }
      return res;
    }
  } catch (_) {}
  if (e.resultingClientId) stale.add(e.resultingClientId);
  return kept;
}

async function file(e, u, path) {
  const cache = await caches.open(CACHE);
  // a file asked for by its content (?v=) is only ever answered with that
  const kept = await cache.match(e.request, { ignoreSearch: !u.searchParams.has('v') });
  if (kept && (u.searchParams.has('v') || stale.has(e.clientId))) return kept;
  if (!kept) {
    const res = await fetch(e.request);
    if (res.ok && isEngine(path)) {
      const copy = res.clone();
      e.waitUntil(cache.put(e.request, copy).catch(() => {}));
    }
    return res;
  }
  try {
    const res = await late(fetch(e.request));
    return gone(res) ? kept : res;
  } catch (_) {
    return kept;
  }
}

async function engine(request, name) {
  const cache = await caches.open(name);
  const kept = await cache.match(request.url);
  if (kept) return kept;
  const res = await fetch(request);
  if (res.ok) await cache.put(request.url, res.clone()).catch(() => {});
  return res;
}

// The page says what it loaded: on a first visit that was before this worker
// ran, so the engine and fonts are picked up here.
self.addEventListener('message', (e) => {
  if (e.data && e.data.golaravelUsed) e.waitUntil(keep(e.data.golaravelUsed));
});

async function keep(urls) {
  const app = await caches.open(CACHE);
  const cdn = await caches.open(CDN);
  const used = new Set();
  for (const url of urls) {
    const u = new URL(url);
    let cache;
    if (u.origin === self.location.origin) {
      if (u.pathname.startsWith(MOUNT) && isEngine(u.pathname.slice(MOUNT.length))) cache = app;
    } else if (fromCDN(u)) {
      cache = cdn;
      used.add(url);
    }
    if (!cache || (await cache.match(url))) continue;
    try {
      const res = await fetch(url);
      if (res.ok) await cache.put(url, res);
    } catch (_) {}
  }
  // an engine the app no longer uses takes megabytes
  if ([...used].some((url) => url.includes('/flutter-canvaskit/'))) {
    for (const r of await cdn.keys()) {
      if (r.url.includes('/flutter-canvaskit/') && !used.has(r.url)) await cdn.delete(r);
    }
  }
}
