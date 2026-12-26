import 'dart:async';
import 'dart:js_interop';

import 'package:web/web.dart' as web;

import 'store.dart';

Stream<void> get connectionRestored =>
    const web.EventStreamProvider<web.Event>('online').forTarget(web.window).map((_) {});

bool isUnreachable(Object error) => false;

/// IndexedDB.
class PlatformOfflineStore implements OfflineStore {
  PlatformOfflineStore([this.name = 'golaravel-offline-data']);

  final String name;
  static const _table = 'values';

  Future<web.IDBDatabase>? _opened;

  Future<web.IDBDatabase> _open() => _opened ??= () {
        final c = Completer<web.IDBDatabase>();
        final r = web.window.indexedDB.open(name, 1);
        r.onupgradeneeded = ((web.Event _) {
          (r.result as web.IDBDatabase).createObjectStore(_table);
        }).toJS;
        r.onsuccess = ((web.Event _) {
          final db = r.result as web.IDBDatabase;
          // the browser may close it (storage cleared): open it again then
          db.onclose = ((web.Event _) => _opened = null).toJS;
          c.complete(db);
        }).toJS;
        r.onerror = ((web.Event _) => c.completeError(StateError('IndexedDB $name: ${r.error?.message}'))).toJS;
        return c.future;
      }()
          .catchError((Object e) {
        _opened = null;
        throw e;
      });

  @override
  Future<String?> read(String key) async {
    final db = await _open();
    final v = await _done(db.transaction(_table.toJS, 'readonly').objectStore(_table).get(key.toJS));
    return (v as JSString?)?.toDart;
  }

  @override
  Future<Map<String, String>> readAll(String prefix) async {
    final db = await _open();
    final table = db.transaction(_table.toJS, 'readonly').objectStore(_table);
    final range = web.IDBKeyRange.bound(prefix.toJS, '$prefix\uffff'.toJS);
    // both in one transaction, so they list the same keys in the same order
    final keys = _done(table.getAllKeys(range));
    final values = _done(table.getAll(range));
    final k = (await keys as JSArray).toDart, v = (await values as JSArray).toDart;
    return {for (var i = 0; i < k.length; i++) (k[i] as JSString).toDart: (v[i] as JSString).toDart};
  }

  @override
  Future<void> write(Map<String, String?> changes) async {
    if (changes.isEmpty) return;
    final db = await _open();
    final tx = db.transaction(_table.toJS, 'readwrite');
    final table = tx.objectStore(_table);
    changes.forEach((k, v) => v == null ? table.delete(k.toJS) : table.put(v.toJS, k.toJS));
    final c = Completer<void>();
    tx.oncomplete = ((web.Event _) => c.complete()).toJS;
    tx.onabort = ((web.Event _) => c.completeError(StateError('IndexedDB $name: ${tx.error?.message}'))).toJS;
    return c.future;
  }

  static Future<JSAny?> _done(web.IDBRequest r) {
    final c = Completer<JSAny?>();
    r.onsuccess = ((web.Event _) => c.complete(r.result)).toJS;
    r.onerror = ((web.Event _) => c.completeError(StateError('IndexedDB: ${r.error?.message}'))).toJS;
    return c.future;
  }
}
