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

/// The whole ticket, re-read after a reconnect or by a poll. Anything missed
/// while not connected is in it.
class ResyncEvent extends TicketEvent {
  const ResyncEvent(this.ticket);

  final SupportTicket ticket;
}

/// The stream connected ([live]) or dropped. Not sent while polling.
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
Stream<SseEvent> parseSse(Stream<List<int>> bytes) async* {
  var event = '';
  final data = <String>[];
  await for (final line in bytes.transform(utf8.decoder).transform(const LineSplitter())) {
    if (line.isEmpty) {
      if (data.isNotEmpty) yield SseEvent(event.isEmpty ? 'message' : event, data.join('\n'));
      event = '';
      data.clear();
      continue;
    }
    if (line.startsWith(':')) continue;
    final colon = line.indexOf(':');
    final field = colon < 0 ? line : line.substring(0, colon);
    var value = colon < 0 ? '' : line.substring(colon + 1);
    if (value.startsWith(' ')) value = value.substring(1);
    switch (field) {
      case 'event':
        event = value;
      case 'data':
        data.add(value);
    }
  }
}

/// Waits before reconnect [attempt] (from 0): 1, 2, 4, 8, 16, then 30 s.
Duration eventsBackoff(int attempt) => Duration(seconds: attempt >= 5 ? 30 : 1 << attempt);

/// The engine behind `SupportClient.events`; not exported.
///
/// [open] starts one streamed request and resolves to its body; it throws
/// [GoLaravelHttpError] for a non-2xx answer. [resync] re-reads the ticket.
/// Work starts on listen and stops on cancel, which closes the response.
Stream<TicketEvent> ticketEvents({
  required Future<Stream<List<int>>> Function() open,
  required Future<SupportTicket> Function() resync,
  required bool polling,
  required Duration pollInterval,
  Duration connectTimeout = const Duration(seconds: 10),
  Duration Function(int attempt) backoff = eventsBackoff,
}) =>
    _TicketEvents(open, resync, polling, pollInterval, connectTimeout, backoff)._out.stream;

class _TicketEvents {
  _TicketEvents(this._open, this._resync, this._polling, this._pollInterval, this._connectTimeout, this._backoff) {
    _out = StreamController<TicketEvent>(onListen: _start, onCancel: _stop);
  }

  final Future<Stream<List<int>>> Function() _open;
  final Future<SupportTicket> Function() _resync;
  final bool _polling;
  final Duration _pollInterval;
  final Duration _connectTimeout;
  final Duration Function(int attempt) _backoff;
  late final StreamController<TicketEvent> _out;

  /// Cancelled, or ended by an error.
  bool _closed = false;

  /// Bumped whenever a connection is dropped, so its late callbacks are
  /// ignored.
  int _gen = 0;
  StreamSubscription<SseEvent>? _sub;

  /// The connect timeout, the backoff wait or the poll wait.
  Timer? _timer;

  /// The last [ConnectionEvent] sent.
  bool? _live;

  /// The current attempt got `connected`.
  bool _connected = false;
  bool _everConnected = false;

  /// Attempts in a row that ended without `connected`.
  int _failures = 0;

  /// Reconnects since the last `connected`; picks the backoff.
  int _attempt = 0;

  void _start() {
    if (_polling) {
      _poll(_pollInterval);
    } else {
      _connect();
    }
  }

  Future<void> _stop() async {
    _closed = true;
    await _drop();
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
    unawaited(_drop());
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
  Future<void> _drop() async {
    _gen++;
    _timer?.cancel();
    _timer = null;
    final sub = _sub;
    _sub = null;
    await sub?.cancel();
  }

  void _connect() {
    if (_closed) return;
    final gen = ++_gen;
    _connected = false;
    // Covers both the response headers and the first `connected` event.
    _timer = Timer(_connectTimeout, () {
      if (gen != _gen) return;
      unawaited(_drop());
      _setLive(false);
      _poll(_pollInterval);
    });
    unawaited(_open().then((body) {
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
        _attempt = 0;
        _setLive(true);
        if (_everConnected) unawaited(_resyncNow(gen));
        _everConnected = true;
      case 'message':
        final json = _object(e.data);
        if (json == null) return;
        try {
          _emit(MessageEvent(SupportMessage.fromJson(json)));
        } catch (_) {
          // Malformed: dropped; the next resync carries the message.
        }
      case 'ticket':
        final json = _object(e.data);
        if (json == null) return;
        _emit(TicketStateEvent(_str(json['mode']), _str(json['status'])));
    }
  }

  /// Re-reads the ticket after a reconnect. Events that arrive meanwhile are
  /// held back until the [ResyncEvent] is out, so it cannot hide them.
  Future<void> _resyncNow(int gen) async {
    final sub = _sub;
    sub?.pause();
    try {
      final ticket = await _resync();
      if (gen != _gen || _closed) return;
      _emit(ResyncEvent(ticket));
      sub?.resume();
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
    unawaited(_drop());
    _setLive(false);
    if (!_connected && ++_failures >= 3) {
      _poll(_pollInterval);
      return;
    }
    final wait = _backoff(_attempt++);
    _timer = Timer(err == null ? wait : _atLeast(wait, err), _connect);
  }

  /// Polls the ticket every [_pollInterval], starting after [wait].
  void _poll(Duration wait) {
    if (_closed) return;
    _timer = Timer(wait, () async {
      var next = _pollInterval;
      try {
        final ticket = await _resync();
        if (_closed) return;
        _emit(ResyncEvent(ticket));
      } catch (err) {
        if (_closed) return;
        if (_fatal(err)) {
          _fail(err);
          return;
        }
        next = _atLeast(next, err); // network or server trouble: keep polling
      }
      _poll(next);
    });
  }

  static String _str(Object? v) => v is String ? v : '';

  static Map<String, dynamic>? _object(String data) {
    try {
      final json = jsonDecode(data);
      return json is Map ? json.cast<String, dynamic>() : null;
    } catch (_) {
      return null;
    }
  }
}
