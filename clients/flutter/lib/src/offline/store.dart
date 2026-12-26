import 'dart:async';
import 'dart:convert';

import 'package:http/http.dart' as http;

import '../errors.dart';
import 'store_io.dart' if (dart.library.js_interop) 'store_web.dart' as platform;

/// Text kept on the device under keys, for what the app needs without the
/// server: IndexedDB on the web, files elsewhere. It holds far more than
/// shared_preferences does on the web (5 MB for the whole site), and every
/// tab writes its own keys without touching another's.
///
/// What is kept is not encrypted. For records with their own history and
/// conflicts, use [SyncClient].
abstract interface class OfflineStore {
  /// The device's own store. [name] keeps apps on one origin apart.
  factory OfflineStore([String name]) = platform.PlatformOfflineStore;

  Future<String?> read(String key);

  /// Everything whose key starts with [prefix].
  Future<Map<String, String>> readAll(String prefix);

  /// Writes every key of [changes]; null removes one. Completes once the
  /// text is on the device, and throws when it could not be kept.
  Future<void> write(Map<String, String?> changes);
}

/// Keeps nothing across restarts. Useful in tests.
class MemoryOfflineStore implements OfflineStore {
  final Map<String, String> values = {};

  @override
  Future<String?> read(String key) async => values[key];

  @override
  Future<Map<String, String>> readAll(String prefix) async => {
        for (final e in values.entries)
          if (e.key.startsWith(prefix)) e.key: e.value
      };

  @override
  Future<void> write(Map<String, String?> changes) async {
    changes.forEach((k, v) => v == null ? values.remove(k) : values[k] = v);
  }
}

/// Fires when the device is connected to a network again. It says nothing
/// about the server, so it is a reason to try and not a result. Only the web
/// reports it; elsewhere the retries of [Outbox] and [Mirror] do the work.
Stream<void> get connectionRestored => platform.connectionRestored;

/// Whether [error] means that the server was not reached, rather than that
/// it said no.
bool isUnreachable(Object error) => switch (error) {
      GoLaravelNetworkError() || http.ClientException() || TimeoutException() => true,
      GoLaravelHttpError(:final status) => status >= 502 && status <= 504,
      // SocketException and HandshakeException, which the web does not have
      _ => platform.isUnreachable(error),
    };

/// An answer of the server, or the last one it gave.
class OfflineAnswer {
  const OfflineAnswer(this.data, this.at, {this.isOld = false});

  final Map<String, dynamic> data;

  /// When the server gave it, by the device's clock.
  final DateTime at;

  /// True when the server could not be reached now.
  final bool isOld;
}

/// A part of another store: its keys start with [prefix] there.
class _Under implements OfflineStore {
  _Under(this.store, this.prefix);

  final OfflineStore store;
  final String prefix;

  @override
  Future<String?> read(String key) => store.read('$prefix$key');

  @override
  Future<Map<String, String>> readAll(String p) async =>
      {for (final e in (await store.readAll('$prefix$p')).entries) e.key.substring(prefix.length): e.value};

  @override
  Future<void> write(Map<String, String?> changes) =>
      store.write({for (final e in changes.entries) '$prefix${e.key}': e.value});
}

extension OfflineAnswers on OfflineStore {
  /// The part of this store whose keys start with [prefix], as a store of
  /// its own. For what belongs together and goes together, such as all that
  /// a signed-in user may see: `store.under('user-7/').clear()`.
  OfflineStore under(String prefix) => _Under(this, prefix);

  /// Removes everything.
  Future<void> clear() async => write({for (final k in (await readAll('')).keys) k: null});

  /// Asks the server with [ask] and keeps the answer under [key]. When the
  /// server can't be reached, the kept answer is returned instead; without
  /// one the error is rethrown, as is any refusal.
  ///
  /// With a kept answer the server gets [patience] to reply: a connection
  /// that is up but leads nowhere would otherwise hold the app for minutes.
  Future<OfflineAnswer> lastKnown(
    String key,
    Future<Map<String, dynamic>> Function() ask, {
    bool Function(Object error) unreachable = isUnreachable,
    Duration patience = const Duration(seconds: 8),
  }) async {
    final kept = await lastAnswer(key);
    try {
      final asked = ask();
      final data = await (kept == null ? asked : asked.timeout(patience));
      final now = DateTime.now();
      try {
        await write({
          key: json.encode({'at': now.toUtc().toIso8601String(), 'data': data})
        });
      } catch (_) {
        // a full disk must not stop an app that is online
      }
      return OfflineAnswer(data, now);
    } catch (e) {
      if (kept != null && (e is TimeoutException || unreachable(e))) return kept;
      rethrow;
    }
  }

  /// The answer kept under [key] by [lastKnown], without asking.
  Future<OfflineAnswer?> lastAnswer(String key) async {
    try {
      final raw = await read(key);
      if (raw == null) return null;
      final m = json.decode(raw) as Map<String, dynamic>;
      return OfflineAnswer(Map<String, dynamic>.from(m['data'] as Map), DateTime.parse(m['at'] as String).toLocal(),
          isOld: true);
    } catch (_) {
      return null;
    }
  }
}
