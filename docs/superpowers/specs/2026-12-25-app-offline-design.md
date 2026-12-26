# An app that opens and works offline

## Why

A till in a shop loses its connection. Until now an app served by `flutter.ServeWeb` could not even open then: the page
is never cached, and everything on screen comes from the server. `pkg/offline` syncs records both sides edit, but it
asks every entity to be change-logged. A till needs two simpler things: a copy of what it sells, and a safe place for
the sales it made.

## Approaches

1. **Put the till on `pkg/offline`.** Products as the till shows them are a query over eight tables (prices, stock,
   barcodes, tax), and a sale goes through a service that prices it, takes stock and posts it. Neither is an entity.
   Every write path to those tables would have to keep a change log.
2. **A second download of everything, with an ETag.** Simple, but one sold item changes the whole list, so every till
   would fetch the whole list every few minutes.
3. **Chosen: three small parts that do one thing each.** They need no change to an app's tables and can be used alone.

## The parts

| Part | Where | Does |
|---|---|---|
| The app opens | `flutter.Options.Offline` | A service worker for the mount path keeps the page and the build |
| Lists on the device | `pkg/mirror` + Dart `Mirror` | The device sends a digest per part, the server answers with the parts that differ |
| Unsent work | Dart `Outbox` | Kept on the device until accepted, retried by itself, never dropped |
| Storage | Dart `OfflineStore` | IndexedDB on the web, files elsewhere; `lastKnown` keeps the last answer of a request |

## Rules

- Online, nothing changes: the page and its files come from the server, so a release shows on the next reload. The copy
  is used when the server does not answer within five seconds, or a gateway answers 502 to 504.
- The page and the files kept always belong to one build.
- API paths are never answered from the copy.
- Switching `Offline` off removes the worker and the copies from browsers that have them.
- An outbox entry may arrive twice, so the server must recognise its id.

## Not included

Files the app shows from outside the build (product photos), and signing in without the server.
