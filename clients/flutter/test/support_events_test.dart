import 'dart:async';
import 'dart:convert';
import 'dart:math' show min;

import 'package:fake_async/fake_async.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:golaravel/golaravel.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';

final base = Uri.parse('https://api.test/app/support');

Map<String, Object?> msg(String id) => {
      'id': id,
      'ticket_id': 'T1',
      'sender_type': 'ai',
      'sender_name': 'AI Assistant',
      'content': 'text $id',
      'created_at': '2026-12-14T10:00:00Z',
    };

Map<String, Object?> ticketJson() => {
      'id': 'T1',
      'subject': 'Printer jams',
      'mode': 'ai',
      'status': 'open',
      'created_at': '2026-12-14T10:00:00Z',
      'updated_at': '2026-12-14T10:05:00Z',
      'messages': [msg('m1')],
    };

/// A stand-in for the support routes: `/events` answers with a stream the
/// test writes to (or with [events]); `/tickets/T1` with the ticket.
class FakeEvents {
  FakeEvents({this.events});

  /// Answers the n-th `/events` request (from 0). Null: an open stream,
  /// whose controller is added to [bodies].
  http.StreamedResponse Function(int n)? events;

  /// Status of the ticket answer.
  int ticketStatus = 200;

  /// The ticket request fails like a dropped network.
  bool offline = false;

  final requests = <http.BaseRequest>[];
  final bodies = <StreamController<List<int>>>[];
  int _events = 0;

  List<String> get paths => [for (final r in requests) r.url.path];

  late final client = MockClient.streaming((req, _) async {
    requests.add(req);
    if (req.url.path.endsWith('/events')) {
      final n = _events++;
      final answer = events?.call(n);
      if (answer != null) return answer;
      final body = StreamController<List<int>>();
      bodies.add(body);
      return http.StreamedResponse(body.stream, 200, headers: {'content-type': 'text/event-stream'});
    }
    if (offline) throw http.ClientException('connection reset');
    return json(ticketStatus == 200 ? {'ticket': ticketJson()} : {'error': 'unauthenticated'}, ticketStatus);
  });
}

http.StreamedResponse json(Object body, int status) => http.StreamedResponse(
    Stream.value(utf8.encode(jsonEncode(body))), status,
    headers: {'content-type': 'application/json'});

void send(StreamController<List<int>> body, String event, Object data) =>
    body.add(utf8.encode('event: $event\ndata: ${jsonEncode(data)}\n\n'));

const connected = {'channel': 'private-support.ticket.T1'};

SupportClient open(FakeEvents srv, {bool polling = false, HeadersBuilder? headers}) => SupportClient(
      baseUrl: base,
      client: srv.client,
      headers: headers,
      polling: polling,
      pollInterval: const Duration(seconds: 5),
    );

Matcher live(bool v) => isA<ConnectionEvent>().having((e) => e.live, 'live', v);
final resync = isA<ResyncEvent>().having((e) => e.ticket.id, 'ticket.id', 'T1');

void main() {
  test('parses sse framing', () async {
    const raw = ': hello\r\n'
        'event: connected\r\n'
        'data: {"channel":"c"}\r\n'
        '\r\n'
        'data: line one\n'
        'data:line two\n'
        '\n'
        'event: ticket\n'
        ': keep-alive\n'
        'data: {"mode":"live","status":"open"}\n'
        '\n'
        'data: café ✓ ශ්‍රී\r\n'
        '\r\n'
        'event: partial\n'
        'data: never finished\n';
    final bytes = utf8.encode(raw);
    // Three bytes a chunk: lines, CRLFs and multi-byte characters all split.
    final chunks = [for (var i = 0; i < bytes.length; i += 3) bytes.sublist(i, min(i + 3, bytes.length))];
    final got = await parseSse(Stream.fromIterable(chunks)).toList();
    expect([for (final e in got) [e.event, e.data]], [
      ['connected', '{"channel":"c"}'],
      ['message', 'line one\nline two'],
      ['ticket', '{"mode":"live","status":"open"}'],
      ['message', 'café ✓ ශ්‍රී'],
    ]);
  });

  test('emits message and ticket events', () {
    fakeAsync((async) {
      final srv = FakeEvents();
      final got = <TicketEvent>[];
      open(srv, headers: () => {'Authorization': 'Bearer t'}).events('T1').listen(got.add);
      async.flushMicrotasks();

      final req = srv.requests.single;
      expect(req.method, 'GET');
      expect(req.url.path, '/app/support/events');
      expect(req.url.queryParameters['channel'], 'private-support.ticket.T1');
      expect(req.headers['Accept'], 'text/event-stream');
      expect(req.headers['Authorization'], 'Bearer t');

      final body = srv.bodies.single;
      send(body, 'connected', connected);
      send(body, 'message', msg('m2'));
      send(body, 'typing', {'who': 'agent'}); // unknown: ignored
      send(body, 'ticket', {'mode': 'live'}); // malformed: dropped
      send(body, 'ticket', {'mode': 'live', 'status': 'escalated'});
      async.flushMicrotasks();

      // connected re-reads the ticket; the events follow its resync.
      expect(got, [
        live(true),
        resync,
        isA<MessageEvent>()
            .having((e) => e.message.id, 'id', 'm2')
            .having((e) => e.message.content, 'content', 'text m2'),
        isA<TicketStateEvent>().having((e) => e.mode, 'mode', 'live').having((e) => e.status, 'status', 'escalated'),
      ]);

      // Connected in time: the 10 s fallback does not fire.
      async.elapse(const Duration(seconds: 59));
      expect(srv.paths, ['/app/support/events', '/app/support/tickets/T1']);
      expect(body.hasListener, isTrue);
    });
  });

  test('resyncs on every connected, the first included', () {
    fakeAsync((async) {
      final srv = FakeEvents();
      final got = <TicketEvent>[];
      open(srv).events('T1').listen(got.add);
      async.flushMicrotasks();

      // The ticket was read before subscribing; a reply stored in between
      // would be lost without this first resync.
      send(srv.bodies[0], 'connected', connected);
      async.flushMicrotasks();
      expect(srv.paths, ['/app/support/events', '/app/support/tickets/T1']);
      expect(got, [live(true), resync]);

      srv.bodies[0].close(); // a proxy dropped the stream
      async.flushMicrotasks();
      expect(got, [live(true), resync, live(false)]);

      async.elapse(const Duration(milliseconds: 999));
      expect(srv.requests, hasLength(2)); // backoff: 1 s
      async.elapse(const Duration(milliseconds: 1));
      expect(srv.paths, ['/app/support/events', '/app/support/tickets/T1', '/app/support/events']);

      // A reply sent while the ticket is re-read comes after the resync.
      send(srv.bodies[1], 'connected', connected);
      send(srv.bodies[1], 'message', msg('m3'));
      async.flushMicrotasks();
      expect(srv.paths.last, '/app/support/tickets/T1');
      expect(got, [
        live(true),
        resync,
        live(false),
        live(true),
        resync,
        isA<MessageEvent>().having((e) => e.message.id, 'id', 'm3'),
      ]);
    });
  });

  test('resyncs every 60 s while connected; a drop stops it', () {
    fakeAsync((async) {
      final srv = FakeEvents();
      final got = <TicketEvent>[];
      open(srv).events('T1').listen(got.add);
      async.flushMicrotasks();
      send(srv.bodies.single, 'connected', connected);
      async.flushMicrotasks();
      expect(got, [live(true), resync]);
      List<String> reads() => [for (final p in srv.paths) if (p.endsWith('/tickets/T1')) p];

      // The stream goes silent without closing, as a dead connection does:
      // the ticket is still re-read every 60 s.
      async.elapse(const Duration(seconds: 59));
      expect(reads(), hasLength(1));
      async.elapse(const Duration(seconds: 1));
      expect(reads(), hasLength(2));
      async.elapse(const Duration(seconds: 120));
      expect(reads(), hasLength(4)); // at 0, 60, 120 and 180 s
      expect(got, [live(true), resync, resync, resync, resync]);
      expect(srv.paths.where((p) => p.endsWith('/events')), hasLength(1)); // no reconnect
      expect(srv.bodies.single.hasListener, isTrue);

      // Live messages still come through between resyncs.
      send(srv.bodies.single, 'message', msg('m9'));
      async.flushMicrotasks();
      expect(got.last, isA<MessageEvent>().having((e) => e.message.id, 'id', 'm9'));

      // Dropped: no more resyncs on this connection; the next connected
      // starts them again.
      srv.bodies.single.close();
      async.flushMicrotasks();
      expect(got.last, live(false));
      async.elapse(const Duration(seconds: 1)); // the reconnect
      expect(reads(), hasLength(4));
      send(srv.bodies[1], 'connected', connected);
      async.flushMicrotasks();
      expect(reads(), hasLength(5));
      async.elapse(const Duration(seconds: 60));
      expect(reads(), hasLength(6));
    });
  });

  test('backoff resets after connected and doubles while failing', () {
    fakeAsync((async) {
      final srv = FakeEvents();
      open(srv).events('T1').listen((_) {});
      async.flushMicrotasks();
      // Connected each time, so the attempts never count as failures; the
      // backoff resets after every connected.
      for (var i = 0; i < 3; i++) {
        send(srv.bodies[i], 'connected', connected);
        async.flushMicrotasks();
        srv.bodies[i].close();
        async.flushMicrotasks();
        async.elapse(const Duration(seconds: 1));
        async.flushMicrotasks();
      }
      expect(srv.paths.where((p) => p.endsWith('/events')), hasLength(4));

      // Without connected, failures back off 1 s then 2 s.
      final failing = FakeEvents(events: (_) => json({'error': 'oops'}, 500));
      open(failing).events('T1').listen((_) {});
      async.flushMicrotasks();
      expect(failing.requests, hasLength(1));
      async.elapse(const Duration(seconds: 1));
      expect(failing.requests, hasLength(2));
      async.elapse(const Duration(milliseconds: 1999));
      expect(failing.requests, hasLength(2));
      async.elapse(const Duration(milliseconds: 1));
      // The third failure also starts polling; count the stream attempts.
      expect(failing.paths.where((p) => p.endsWith('/events')), hasLength(3));
    });
  });

  test('backoff keeps growing while the ticket read fails after connected', () {
    fakeAsync((async) {
      final srv = FakeEvents()..ticketStatus = 500;
      open(srv).events('T1').listen((_) {}, onError: (_) {});
      async.flushMicrotasks();
      int streams() => srv.paths.where((p) => p.endsWith('/events')).length;
      // Each time: connected, the read fails, the stream is dropped.
      for (final wait in const [1, 2, 4]) {
        send(srv.bodies.last, 'connected', connected);
        async.flushMicrotasks();
        final before = streams();
        async.elapse(Duration(milliseconds: wait * 1000 - 1));
        expect(streams(), before, reason: 'not before $wait s');
        async.elapse(const Duration(milliseconds: 1));
        expect(streams(), before + 1, reason: 'after $wait s');
      }
      // A working read resets it.
      srv.ticketStatus = 200;
      send(srv.bodies.last, 'connected', connected);
      async.flushMicrotasks();
      srv.bodies.last.close();
      async.flushMicrotasks();
      final before = streams();
      async.elapse(const Duration(seconds: 1));
      expect(streams(), before + 1);
    });
  });

  test('falls back to polling when connected never arrives', () {
    fakeAsync((async) {
      final srv = FakeEvents();
      final got = <TicketEvent>[];
      open(srv).events('T1').listen(got.add);
      async.flushMicrotasks();

      async.elapse(const Duration(seconds: 9));
      expect(srv.requests, hasLength(1));
      expect(srv.bodies.single.hasListener, isTrue);

      async.elapse(const Duration(seconds: 1)); // 10 s without connected
      expect(srv.bodies.single.hasListener, isFalse); // the stream is closed
      // The first poll goes out at once.
      expect(srv.paths, ['/app/support/events', '/app/support/tickets/T1']);
      expect(got, [live(false), live(true), resync]);

      async.elapse(const Duration(seconds: 4));
      expect(srv.requests, hasLength(2));
      async.elapse(const Duration(seconds: 1));
      expect(srv.paths, ['/app/support/events', '/app/support/tickets/T1', '/app/support/tickets/T1']);
      expect(got, [live(false), live(true), resync, resync]);

      // A late connected on the dropped stream changes nothing.
      expect(() => send(srv.bodies.single, 'connected', connected), returnsNormally);
      async.flushMicrotasks();
      expect(got, [live(false), live(true), resync, resync]);
    });
  });

  test('falls back to polling after three failed attempts', () {
    fakeAsync((async) {
      final srv = FakeEvents(events: (_) => json({'error': 'oops'}, 500));
      final got = <TicketEvent>[];
      open(srv).events('T1').listen(got.add);
      async.elapse(const Duration(milliseconds: 2999));
      expect(srv.paths, List.filled(2, '/app/support/events'));
      async.elapse(const Duration(milliseconds: 1)); // attempts at 0, 1 and 3 s
      // The third failure switches to polling, which polls at once.
      expect(srv.paths, [...List.filled(3, '/app/support/events'), '/app/support/tickets/T1']);

      async.elapse(const Duration(seconds: 60));
      expect(srv.paths.where((p) => p.endsWith('/events')), hasLength(3));
      expect(srv.paths.where((p) => p.endsWith('/tickets/T1')), hasLength(13)); // at 3, 8, ..., 63 s
      expect(got.take(2), [live(false), live(true)]);
      expect(got.skip(2), everyElement(resync));
    });
  });

  test('polls on web setting', () {
    fakeAsync((async) {
      final srv = FakeEvents();
      final got = <TicketEvent>[];
      open(srv, polling: true).events('T1').listen(got.add, onError: (Object e) => fail('$e'));
      async.flushMicrotasks(); // polls at once
      expect(got, [live(true), resync]);

      srv.offline = true; // network errors keep polling
      async.elapse(const Duration(seconds: 5));
      expect(got, [live(true), resync, live(false)]);
      async.elapse(const Duration(seconds: 5));
      expect(got, [live(true), resync, live(false)]); // no repeat
      srv.offline = false;
      async.elapse(const Duration(seconds: 5));
      expect(got, [live(true), resync, live(false), live(true), resync]);

      expect(srv.paths, List.filled(4, '/app/support/tickets/T1')); // at 0, 5, 10, 15 s
      expect(srv.requests.every((r) => r.headers['Accept'] == 'application/json'), isTrue);
    });
  });

  test('stops on 401 without retrying', () {
    fakeAsync((async) {
      final srv = FakeEvents(events: (_) => json({'error': 'unauthenticated'}, 401));
      final errors = <Object>[];
      var done = false;
      open(srv).events('T1').listen((_) {}, onError: errors.add, onDone: () => done = true);
      async.flushMicrotasks();

      expect(errors.single, isA<GoLaravelHttpError>().having((e) => e.status, 'status', 401).having((e) => e.code, 'code', 'unauthenticated'));
      expect(done, isTrue);
      async.elapse(const Duration(minutes: 5));
      expect(srv.requests, hasLength(1));
    });
  });

  test('stops on 403 while polling', () {
    fakeAsync((async) {
      final srv = FakeEvents()..ticketStatus = 403;
      final errors = <Object>[];
      var done = false;
      open(srv, polling: true).events('T1').listen((_) {}, onError: errors.add, onDone: () => done = true);
      async.flushMicrotasks(); // the first poll goes out at once

      expect(errors.single, isA<GoLaravelHttpError>().having((e) => e.status, 'status', 403));
      expect(done, isTrue);
      async.elapse(const Duration(minutes: 5));
      expect(srv.requests, hasLength(1));
    });
  });

  test('dropping an attempt aborts its request', () {
    fakeAsync((async) {
      final srv = FakeEvents();
      final sub = open(srv).events('T1').listen((_) {});
      async.flushMicrotasks();
      final req = srv.requests.single as http.Abortable;
      var aborted = false;
      req.abortTrigger!.then((_) => aborted = true);
      async.flushMicrotasks();
      expect(aborted, isFalse);

      // The 10 s wait for `connected` runs out: that attempt is aborted.
      async.elapse(const Duration(seconds: 10));
      expect(aborted, isTrue);
      unawaited(sub.cancel());
      async.flushMicrotasks();
    });
  });

  test('cancel closes the connection', () {
    fakeAsync((async) {
      final srv = FakeEvents();
      final sub = open(srv).events('T1').listen((_) {});
      async.flushMicrotasks();
      send(srv.bodies.single, 'connected', connected);
      async.flushMicrotasks();
      expect(srv.bodies.single.hasListener, isTrue);

      var cancelled = false;
      sub.cancel().then((_) => cancelled = true);
      async.flushMicrotasks();
      expect(srv.bodies.single.hasListener, isFalse);
      expect(cancelled, isTrue); // cancel does not wait for another event
      // Neither a reconnect nor a periodic resync after cancel.
      async.elapse(const Duration(minutes: 5));
      expect(srv.paths, ['/app/support/events', '/app/support/tickets/T1']);
    });
  });
}
