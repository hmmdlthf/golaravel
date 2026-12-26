import 'dart:async';
import 'dart:convert';

import 'package:flutter/foundation.dart';

import 'store.dart';

/// A read-only copy of a list of the server (Go: pkg/mirror), such as the
/// products a till sells, kept on the device and in memory. A refresh fetches
/// only what changed.
///
/// ```dart
/// final items = Mirror(
///   store: store, name: 'items-1', fromJson: Item.fromJson,
///   fetch: (have) async => await api.send('POST', '/offline/items', have),
/// );
/// await items.load();   // what the device has
/// items.start();        // refresh now, then every five minutes
/// ```
class Mirror<T> extends ChangeNotifier {
  Mirror({
    required this.store,
    required this.name,
    required this.fetch,
    required this.fromJson,
    this.every = const Duration(minutes: 5),
  });

  final OfflineStore store;

  /// What the copy is of. A list that depends on something, such as a
  /// branch, has it in its name.
  final String name;

  /// Posts what the device has to the server and returns its answer.
  final Future<Map<String, dynamic>> Function(Map<String, dynamic> have) fetch;
  final T Function(Map<String, dynamic> row) fromJson;
  final Duration every;

  final Map<String, ({String digest, List<T> rows})> _parts = {};
  List<T>? _rows;
  DateTime? _at;
  Object? _error;
  Future<void>? _refreshing;
  Timer? _timer;
  StreamSubscription<void>? _online;
  bool _disposed = false;

  String get _prefix => 'mirror/$name/';
  String get _meta => 'mirror-at/$name';

  /// The rows, in no particular order.
  List<T> get rows => _rows ??= [for (final p in _parts.values) ...p.rows];

  /// When the copy last matched the server; null when there is no copy yet.
  DateTime? get refreshedAt => _at;
  bool get isReady => _at != null;

  /// Why the last refresh failed; null when it did not.
  Object? get error => _error;

  /// Reads the copy the device has.
  Future<void> load() async {
    final at = DateTime.tryParse(await store.read(_meta) ?? '');
    if (at == null) return;
    final kept = await store.readAll(_prefix);
    final parts = <String, ({String digest, List<T> rows})>{};
    for (final e in kept.entries) {
      try {
        parts[e.key.substring(_prefix.length)] = _part(json.decode(e.value) as Map);
      } catch (_) {
        // unreadable: without its digest the next refresh fetches it again
      }
    }
    if (_at != null) return; // a refresh was faster
    _parts
      ..clear()
      ..addAll(parts);
    _at = at.toLocal();
    _changed();
  }

  ({String digest, List<T> rows}) _part(Map m) => (
        digest: '${m['digest']}',
        rows: [for (final r in m['rows'] as List) fromJson(Map<String, dynamic>.from(r as Map))],
      );

  /// Brings the copy up to date. Throws what [fetch] throws, and leaves the
  /// copy as it is then.
  Future<void> refresh() => _refreshing ??= _refresh().whenComplete(() => _refreshing = null);

  Future<void> _refresh() async {
    try {
      final res = await fetch({
        'have': {for (final e in _parts.entries) e.key: e.value.digest}
      });
      final names = {for (final n in res['parts'] as List) '$n'};
      final changed = Map<String, dynamic>.from(res['changed'] as Map? ?? const {});
      final parts = {for (final e in changed.entries) e.key: _part(e.value as Map)};
      final gone = _parts.keys.where((n) => !names.contains(n)).toList();
      final now = DateTime.now();

      gone.forEach(_parts.remove);
      _parts.addAll(parts);
      _at = now;
      _error = null;
      _changed();
      // in one go: parts and their digests must not get out of step
      await store.write({
        for (final n in gone) '$_prefix$n': null,
        for (final e in changed.entries) '$_prefix${e.key}': json.encode(e.value),
        _meta: now.toUtc().toIso8601String(),
      });
    } catch (e) {
      _error = e;
      _changed();
      rethrow;
    }
  }

  /// Refreshes now, every [every], and when the device is connected again.
  /// Failures are kept in [error].
  void start() {
    stop();
    void go() => refresh().ignore();
    _timer = Timer.periodic(every, (_) => go());
    _online = connectionRestored.listen((_) => go());
    go();
  }

  void stop() {
    _timer?.cancel();
    _online?.cancel();
    _timer = null;
    _online = null;
  }

  /// Removes the copy from the device.
  Future<void> clear() async {
    _parts.clear();
    _at = null;
    _changed();
    await store.write({_meta: null, for (final k in (await store.readAll(_prefix)).keys) k: null});
  }

  void _changed() {
    _rows = null;
    if (!_disposed) notifyListeners();
  }

  @override
  void dispose() {
    _disposed = true;
    stop();
    super.dispose();
  }
}
