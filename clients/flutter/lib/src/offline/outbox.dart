import 'dart:async';
import 'dart:convert';
import 'dart:math';

import 'package:flutter/foundation.dart';

import '../errors.dart';
import 'store.dart';

/// Something the server has yet to be told.
class OutboxEntry {
  OutboxEntry({
    required this.id,
    required this.payload,
    required this.createdAt,
    this.attempts = 0,
    this.error,
    this.refused = false,
  });

  factory OutboxEntry.fromJson(Map<String, dynamic> m) => OutboxEntry(
        id: m['id'] as String,
        payload: Map<String, dynamic>.from(m['payload'] as Map),
        createdAt: DateTime.parse(m['created_at'] as String).toLocal(),
        attempts: (m['attempts'] as num?)?.toInt() ?? 0,
        error: m['error'] as String?,
        refused: m['refused'] == true,
      );

  /// Sent along, so the server can tell a repeat from something new.
  final String id;
  final Map<String, dynamic> payload;
  final DateTime createdAt;
  final int attempts;

  /// What went wrong last time.
  final String? error;

  /// The server said no: it is not sent again by itself.
  final bool refused;

  OutboxEntry _failed(String error, {required bool refused}) => OutboxEntry(
      id: id, payload: payload, createdAt: createdAt, attempts: attempts + 1, error: error, refused: refused);

  Map<String, dynamic> toJson() => {
        'id': id,
        'payload': payload,
        'created_at': createdAt.toUtc().toIso8601String(),
        'attempts': attempts,
        if (error != null) 'error': error,
        if (refused) 'refused': true,
      };
}

/// What a failed send means for the entry and for the rest.
enum OutboxFailure {
  /// The server was not reached: the rest waits too.
  unreachable,

  /// The server wants the user to sign in first: the rest waits too.
  signIn,

  /// The server failed on this entry: it is tried again later, the rest now.
  failed,

  /// The server said no: it stays until someone retries or removes it.
  refused,
}

/// What a round of sending did.
class OutboxReport {
  const OutboxReport({this.sent = 0, this.refused = 0, this.remaining = 0});

  final int sent, refused, remaining;
}

/// Things to send that must not be lost: they are kept on the device until
/// the server has accepted them, across restarts. Nothing is ever dropped by
/// itself, a refusal included.
///
/// The connection may break after the server did the work and before it could
/// say so. An entry can therefore arrive twice, and the server must know it
/// by its [OutboxEntry.id].
///
/// ```dart
/// final outbox = Outbox(
///   store: store, name: 'sales',
///   send: (e) => api.post('/checkout', e.payload),
/// );
/// await outbox.load();
/// outbox.start();
/// await outbox.add(id, sale);   // on the device once this completes
/// ```
class Outbox extends ChangeNotifier {
  Outbox({
    required this.store,
    required this.name,
    required this.send,
    this.classify = classifyFailure,
    this.message = _message,
    this.firstRetry = const Duration(seconds: 5),
    this.maxRetry = const Duration(minutes: 2),
    Random? random,
  }) : _random = random ?? Random();

  final OfflineStore store;
  final String name;
  final Future<void> Function(OutboxEntry entry) send;
  final OutboxFailure Function(Object error) classify;

  /// The text of a failure, as [OutboxEntry.error] keeps it.
  final String Function(Object error) message;

  /// The wait after a failed round; it doubles up to [maxRetry].
  final Duration firstRetry, maxRetry;
  final Random _random;

  final Map<String, OutboxEntry> _entries = {};
  Future<OutboxReport>? _sending;
  bool _started = false, _disposed = false, _needsSignIn = false;
  int _rounds = 0;
  Timer? _timer;
  StreamSubscription<void>? _online;

  String get _prefix => 'outbox/$name/';

  /// Everything not accepted yet, oldest first.
  List<OutboxEntry> get entries => _entries.values.toList()
    ..sort((a, b) {
      final t = a.createdAt.compareTo(b.createdAt);
      return t != 0 ? t : a.id.compareTo(b.id);
    });

  int get length => _entries.length;
  bool get isEmpty => _entries.isEmpty;
  bool get isSending => _sending != null;

  /// Sending waits until the user signs in; [sync] tries again.
  bool get needsSignIn => _needsSignIn;

  /// The usual meaning of an error.
  static OutboxFailure classifyFailure(Object e) {
    if (isUnreachable(e)) return OutboxFailure.unreachable;
    if (e is GoLaravelHttpError) {
      if (e.status == 401) return OutboxFailure.signIn;
      return e.transient ? OutboxFailure.failed : OutboxFailure.refused;
    }
    return OutboxFailure.failed;
  }

  static String _message(Object e) => e is GoLaravelHttpError && e.message.isNotEmpty ? e.message : '$e';

  /// Reads what the device kept.
  Future<void> load() async {
    await _read();
    _changed();
  }

  Future<void> _read() async {
    final before = _entries.keys.toSet();
    final kept = await store.readAll(_prefix);
    // gone from the store: another tab sent it. What was added while reading
    // may not be in it yet.
    _entries.removeWhere((id, _) => before.contains(id));
    for (final e in kept.entries) {
      try {
        final entry = OutboxEntry.fromJson(json.decode(e.value) as Map<String, dynamic>);
        _entries[entry.id] = entry;
      } catch (err) {
        // never seen, never sent: at least say so
        debugPrint('Outbox $name: ${e.key} cannot be read: $err');
      }
    }
  }

  /// Keeps [payload] until the server accepts it. It is on the device once
  /// this completes; it throws when it could not be kept.
  Future<OutboxEntry> add(String id, Map<String, dynamic> payload, {DateTime? createdAt}) async {
    final entry = OutboxEntry(id: id, payload: payload, createdAt: createdAt ?? DateTime.now());
    await store.write({'$_prefix$id': json.encode(entry.toJson())});
    _entries[id] = entry;
    _changed();
    _plan();
    return entry;
  }

  /// Gives an entry up. The server is not told.
  Future<void> remove(String id) async {
    await store.write({'$_prefix$id': null});
    _entries.remove(id);
    _changed();
  }

  /// Sends what is waiting, oldest first. [refused] also sends what the
  /// server refused before.
  Future<OutboxReport> sync({bool refused = false}) async {
    final running = _sending;
    if (running != null) {
      final report = await running;
      if (!refused) return report;
    }
    return _sending ??= _sync(refused).whenComplete(() {
      _sending = null;
      _changed();
      _plan();
    });
  }

  Future<OutboxReport> _sync(bool refused) async {
    _timer?.cancel();
    var sent = 0, no = 0, troubled = false;
    try {
      await _read(); // another tab may have sent or added some
      _changed();
      final todo = entries.where((e) => refused || !e.refused).toList();
      rounds:
      for (final entry in todo) {
        try {
          await send(entry);
          await store.write({'$_prefix${entry.id}': null});
          _entries.remove(entry.id);
          _needsSignIn = false;
          sent++;
        } catch (e) {
          final what = classify(e);
          if (what == OutboxFailure.unreachable || what == OutboxFailure.signIn) {
            troubled = true;
            _needsSignIn = what == OutboxFailure.signIn;
            break rounds;
          }
          final isNo = what == OutboxFailure.refused;
          if (isNo) no++;
          troubled = troubled || !isNo;
          final next = entry._failed(message(e), refused: isNo);
          _entries[entry.id] = next;
          await store.write({'$_prefix${entry.id}': json.encode(next.toJson())});
        }
        _changed();
      }
    } catch (_) {
      troubled = true; // the store failed: what is in it is still there
    }
    _rounds = troubled ? _rounds + 1 : 0;
    return OutboxReport(sent: sent, refused: no, remaining: length);
  }

  /// Sends now and from then on by itself: soon after something is added,
  /// again after a failure, and when the device is connected again.
  void start() {
    if (_started) return;
    _started = true;
    _online = connectionRestored.listen((_) {
      _rounds = 0;
      sync().ignore();
    });
    sync().ignore();
  }

  void stop() {
    _started = false;
    _timer?.cancel();
    _online?.cancel();
  }

  void _plan() {
    _timer?.cancel();
    if (!_started || _disposed || _needsSignIn || isSending) return;
    if (!_entries.values.any((e) => !e.refused)) return;
    final double = firstRetry.inMilliseconds * pow(2, min(max(_rounds - 1, 0), 16));
    final wait = min(double.toInt(), maxRetry.inMilliseconds);
    // spread out, or every till of a shop returns at the same moment
    _timer = Timer(Duration(milliseconds: wait ~/ 2 + _random.nextInt(wait ~/ 2 + 1)), () => sync().ignore());
  }

  void _changed() {
    if (!_disposed) notifyListeners();
  }

  @override
  void dispose() {
    stop();
    _disposed = true;
    super.dispose();
  }
}
