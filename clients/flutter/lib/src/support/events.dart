// Live updates of one ticket: pkg/broadcast's SSE stream (sse.go) with
// reconnect, and polling where the stream cannot work.

import 'dart:async';
import 'dart:convert';

import '../errors.dart';
import 'models.dart';

/// Something that happened to a ticket, from `SupportClient.events`.
sealed class TicketEvent {
  const TicketEvent();
}

/// A message was added: the user's, the AI's, staff's or the system's.
class MessageEvent extends TicketEvent {
  const MessageEvent(this.message);

  final SupportMessage message;
}

/// The ticket's mode or status changed.
class TicketStateEvent extends TicketEvent {
  const TicketStateEvent(this.mode, this.status);

  /// `ai` or `live`.
  final String mode;
  final String status;
}

/// A message reached, or was seen by, one side.
class ReceiptsEvent extends TicketEvent {
  const ReceiptsEvent(this.receipts);

  final SupportReceipts receipts;
}

/// The whole ticket, re-read after a reconnect or by a poll. Anything missed
/// while not connected is in it.
class ResyncEvent extends TicketEvent {
  const ResyncEvent(this.ticket);

  final SupportTicket ticket;
}

/// Updates arrive ([live]) or not: the stream connected or dropped, or,
/// while polling, a poll succeeded or failed. Sent on changes only.
class ConnectionEvent extends TicketEvent {
  const ConnectionEvent(this.live);

  final bool live;
}

/// One server-sent event.
class SseEvent {
  const SseEvent(this.event, this.data);

  /// The `event:` field; `message` when there was none.
  final String event;

  /// The `data:` lines, joined with `\n`.
  final String data;
}

/// Reads server-sent events from UTF-8 [bytes]: `\n` or `\r\n` line ends,
/// multi-line `data:` joined with `\n`, `:` comments ignored. An event not
/// finished by a blank line when the stream ends is dropped.
///
/// Pausing or cancelling the result pauses or cancels [bytes] at once, so
/// cancelling closes the response.
Stream<SseEvent> parseSse(Stream<List<int>> bytes) => Stream<SseEvent>.eventTransformed(
    bytes.transform(utf8.decoder).transform(const LineSplitter()), (sink) => _SseFramer(sink));

/// Turns lines into [SseEvent]s, synchronously.
class _SseFramer implements EventSink<String> {
  _SseFramer(this._out);

  final EventSink<SseEvent> _out;
  var _event = '';
  final _data = <String>[];

  @override
  void add(String line) {
    if (line.isEmpty) {
      if (_data.isNotEmpty) _out.add(SseEvent(_event.isEmpty ? 'message' : _event, _data.join('\n')));
      _event = '';
      _data.clear();
      return;
    }
    if (line.startsWith(':')) return;
    final colon = line.indexOf(':');
    final field = colon < 0 ? line : line.substring(0, colon);
    var value = colon < 0 ? '' : line.substring(colon + 1);
    if (value.startsWith(' ')) value = value.substring(1);
    switch (field) {
      case 'event':
        _event = value;
      case 'data':
        _data.add(value);
    }
  }

  @override
  void addError(Object error, [StackTrace? stackTrace]) => _out.addError(error, stackTrace);

  @override
  void close() => _out.close();
}

/// Waits before reconnect [attempt] (from 0): 1, 2, 4, 8, 16, then 30 s.
Duration eventsBackoff(int attempt) => Duration(seconds: attempt >= 5 ? 30 : 1 << attempt);

/// The engine behind `SupportClient.events`; not exported.
///
/// [open] starts one streamed request and resolves to its body; it throws
/// [GoLaravelHttpError] for a non-2xx answer. Its `abort` completes when
/// the attempt is dropped (cancel, timeout, reconnect): the request should
/// stop then, even before its headers arrive. [resync] re-reads the ticket:
/// on every `connected`, then every [resyncInterval] while connected, so a
/// connection that died without closing still brings new messages.
/// Work starts on listen and stops on cancel, which closes the response.
Stream<TicketEvent> ticketEvents({
  required Future<Stream<List<int>>> Function(Future<void> abort) open,
  required Future<SupportTicket> Function() resync,
  required bool polling,
  required Duration pollInterval,
  Duration connectTimeout = const Duration(seconds: 10),
  Duration resyncInterval = const Duration(seconds: 60),
  Duration Function(int attempt) backoff = eventsBackoff,
}) =>
    _TicketEvents(open, resync, polling, pollInterval, connectTimeout, resyncInterval, backoff)._out.stream;

class _TicketEvents {
  _TicketEvents(this._open, this._resync, this._polling, this._pollInterval, this._connectTimeout,
      this._resyncInterval, this._backoff) {
    _out = StreamController<TicketEvent>(onListen: _start, onCancel: _stop);
  }

  final Future<Stream<List<int>>> Function(Future<void> abort) _open;
  final Future<SupportTicket> Function() _resync;
  final bool _polling;
  final Duration _pollInterval;
  final Duration _connectTimeout;
  final Duration _resyncInterval;
  final Duration Function(int attempt) _backoff;
  late final StreamController<TicketEvent> _out;

  /// Cancelled, or ended by an error.
  bool _closed = false;

  /// Bumped whenever a connection is dropped, so its late callbacks are
  /// ignored.
  int _gen = 0;
  StreamSubscription<SseEvent>? _sub;

  /// Completed to abort the current attempt's request.
  Completer<void>? _abort;

  /// The connect timeout, the backoff wait, the poll wait or, while
  /// connected, the wait for the next resync.
  Timer? _timer;

  /// The last [ConnectionEvent] sent.
  bool? _live;

  /// The current attempt got `connected`.
  bool _connected = false;

  /// Attempts in a row that ended without `connected`.
  int _failures = 0;

  /// Reconnects since the last `connected`; picks the backoff.
  int _attempt = 0;

  void _start() {
    if (_polling) {
      _pollNow();
    } else {
      _connect();
    }
  }

  Future<void> _stop() {
    _closed = true;
    _drop();
    // Cancelling does not wait for the connection's own cancel: that future
    // may belong to the root zone (Future._nullFuture), so a caller awaiting
    // this one in another zone would never see it complete.
    return Future<void>.value();
  }

  void _emit(TicketEvent e) {
    if (!_closed) _out.add(e);
  }

  void _setLive(bool live) {
    if (_live == live) return;
    _live = live;
    _emit(ConnectionEvent(live));
  }

  void _fail(Object err) {
    _drop();
    _closed = true;
    _out.addError(err);
    unawaited(_out.close());
  }

  static bool _fatal(Object err) => err is GoLaravelHttpError && const {401, 403, 404}.contains(err.status);

  static Duration _atLeast(Duration wait, Object err) {
    final ra = err is GoLaravelHttpError ? err.retryAfter : null;
    return ra != null && Duration(seconds: ra) > wait ? Duration(seconds: ra) : wait;
  }

  /// Drops the connection or the pending timer.
  void _drop() {
    _gen++;
    _timer?.cancel();
    _timer = null;
    final sub = _sub;
    _sub = null;
    unawaited(sub?.cancel());
    final abort = _abort;
    _abort = null;
    if (abort != null && !abort.isCompleted) abort.complete();
  }

  void _connect() {
    if (_closed) return;
    final gen = ++_gen;
    _connected = false;
    // Covers both the response headers and the first `connected` event.
    _timer = Timer(_connectTimeout, () {
      if (gen != _gen) return;
      _drop();
      _setLive(false);
      _pollNow();
    });
    final abort = _abort = Completer<void>();
    unawaited(_open(abort.future).then((body) {
      if (_closed || gen != _gen) {
        unawaited(body.listen(null).cancel()); // too late: close it
        return;
      }
      _sub = parseSse(body).listen(
        (e) => _onSse(gen, e),
        onError: (Object err) => _ended(gen, err),
        onDone: () => _ended(gen, null),
        cancelOnError: true,
      );
    }, onError: (Object err) => _ended(gen, err)));
  }

  void _onSse(int gen, SseEvent e) {
    if (gen != _gen || _closed) return;
    switch (e.event) {
      case 'connected':
        _timer?.cancel();
        _timer = null;
        _connected = true;
        _failures = 0;
        _setLive(true);
        // The ticket was read before this stream opened, or before a drop:
        // re-read it, so a message stored in between is not missed.
        unawaited(_resyncNow(gen));
      case 'message':
        final json = _object(e.data);
        if (json == null) return;
        try {
          _emit(MessageEvent(SupportMessage.fromJson(json)));
        } catch (_) {
          // Malformed: dropped; the next resync carries the message.
        }
      case 'receipts':
        final json = _object(e.data);
        if (json == null) return;
        try {
          _emit(ReceiptsEvent(SupportReceipts.fromJson(json)));
        } catch (_) {
          // Malformed: dropped; the next resync carries them.
        }
      case 'ticket':
        final json = _object(e.data);
        final mode = json?['mode'], status = json?['status'];
        if (mode is! String || status is! String) return; // malformed: dropped
        _emit(TicketStateEvent(mode, status));
    }
  }

  /// Re-reads the ticket after `connected`, then again every
  /// [_resyncInterval] while connected. Events that arrive meanwhile are
  /// held back until the [ResyncEvent] is out, so it cannot hide them.
  Future<void> _resyncNow(int gen) async {
    if (gen != _gen || _closed) return;
    final sub = _sub;
    sub?.pause();
    try {
      final ticket = await _resync();
      if (gen != _gen || _closed) return;
      // Only a working read resets the backoff: a stream that connects
      // while the read keeps failing must not reconnect every second.
      _attempt = 0;
      _emit(ResyncEvent(ticket));
      sub?.resume();
      _timer = Timer(_resyncInterval, () => unawaited(_resyncNow(gen)));
    } catch (err) {
      if (gen != _gen || _closed) return;
      _ended(gen, err); // reconnect, which re-reads again
    }
  }

  /// The connection ended: by [err], or by the server closing it.
  void _ended(int gen, Object? err) {
    if (gen != _gen || _closed) return;
    if (err != null && _fatal(err)) {
      _fail(err);
      return;
    }
    _drop();
    _setLive(false);
    if (!_connected && ++_failures >= 3) {
      _pollNow();
      return;
    }
    final wait = _backoff(_attempt++);
    _timer = Timer(err == null ? wait : _atLeast(wait, err), _connect);
  }

  /// Polls the ticket now, then every [_pollInterval].
  void _pollNow() => unawaited(_pollOnce());

  /// Schedules the next poll after [wait].
  void _poll(Duration wait) {
    if (_closed) return;
    _timer = Timer(wait, _pollNow);
  }

  Future<void> _pollOnce() async {
    if (_closed) return;
    var next = _pollInterval;
    try {
      final ticket = await _resync();
      if (_closed) return;
      _setLive(true);
      _emit(ResyncEvent(ticket));
    } catch (err) {
      if (_closed) return;
      if (_fatal(err)) {
        _fail(err);
        return;
      }
      _setLive(false);
      next = _atLeast(next, err); // network or server trouble: keep polling
    }
    _poll(next);
  }

  static Map<String, dynamic>? _object(String data) {
    try {
      final json = jsonDecode(data);
      return json is Map ? json.cast<String, dynamic>() : null;
    } catch (_) {
      return null;
    }
  }
}
