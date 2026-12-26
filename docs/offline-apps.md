# Apps That Work Offline 📴

For an app that must keep working when the connection drops, such as a till. Three parts, each of use alone. For
records that are edited on both sides, see [Offline-First Sync](./offline-sync.md).

## 1. The app opens

```go
flutter.ServeWeb(app.Router, flutter.Options{
	MountPath: "/app", DistDir: "client/build/web", FallbackSPA: true,
	Offline: true,
})
```

After the first visit the browser keeps the page and the build, and opens them when the server can't be reached. While
it can, everything still comes from the server, so a release shows on the next reload. Browsers allow this over https
and on localhost only.

- The service worker is `<mount>/offline-worker.js`. It controls the mount path and nothing beside it.
- `OfflinePass` lists the paths under the mount that belong to the server (default `api/`).
- Setting `Offline` back to false removes the worker and its copies on the next visit.
- Flutter's engine and fonts are kept too when the build takes them from Google (the default). Build with
  `--no-web-resources-cdn` to serve them yourself.

## 2. What the app shows

`Mirror` keeps a copy of a list on the device and in memory. The server side is one line over any query:

```go
import "github.com/hmmdlthf/golaravel/pkg/mirror"

app.POST("/api/offline/items", func(c *context.Context) error {
	rows, err := itemsFor(c) // all of them
	if err != nil {
		return err
	}
	return mirror.Serve(c, rows, func(i Item) string { return strconv.FormatInt(i.ID, 10) })
})
```

```dart
final store = OfflineStore();
final items = Mirror(
  store: store,
  name: 'items-$branchId',
  fromJson: Item.fromJson,
  fetch: (have) => api.post('/api/offline/items', have),
);
await items.load(); // what the device has
items.start();      // refresh now, every five minutes, and when the connection is back
items.rows;         // search these
```

The rows are divided into 128 parts by their key. The device sends the digest of each part, and gets the parts that
differ. The query runs on every refresh, so this suits lists of up to some tens of thousands of rows.

For a single answer, such as the settings of the signed-in user, `store.lastKnown('settings', () => api.get('/settings'))`
returns the server's answer, or the last one it gave when it can't be reached.

What is kept is not encrypted. Give each user's copies a part of the store (`store.under('user-7/')`) and `clear()` it
when they sign out.

## 3. What the app sends

```dart
final outbox = Outbox(
  store: store,
  name: 'sales',
  send: (entry) => api.post('/api/checkout', entry.payload),
);
await outbox.load();
outbox.start();

await outbox.add(saleId, sale); // on the device once this completes; throws when it could not be kept
```

Entries are sent oldest first, soon after they are added, again after a failure (5 seconds, doubling to 2 minutes), and
when the connection is back. What happens to an entry depends on the error (`classify` changes this):

| The server | The entry | The rest |
|---|---|---|
| can't be reached | waits | waits |
| wants a sign-in (401) | waits; `needsSignIn` is true until `sync()` succeeds | waits |
| fails (5xx, 429) | is tried again later | goes on |
| refuses (other 4xx) | stays with the reason in `error` until `sync(refused: true)` or `remove` | goes on |

**The same entry can arrive twice**: the connection may break after the server did the work. Send the entry's id and
have the server return the first result when it knows it.
