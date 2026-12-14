import 'dart:async';
import 'dart:convert';
import 'dart:typed_data';

import 'package:flutter/foundation.dart' show kIsWeb;
import 'package:flutter_test/flutter_test.dart';
import 'package:golaravel/golaravel.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';

final base = Uri.parse('https://api.test/app/support');

Map<String, Object?> msg(String id, String sender, {String? recordingId}) => {
      'id': id,
      'ticket_id': 'T1',
      'sender_type': sender,
      'sender_name': sender == 'user' ? 'Ann' : 'AI Assistant',
      if (sender == 'ai') 'sender_role': 'ai_concierge',
      'content': 'text $id',
      'created_at': '2026-12-14T10:00:00.123456789Z',
      if (recordingId != null) 'recording_id': recordingId,
      if (recordingId != null) 'audio_url': '/support/recordings/$recordingId',
    };

Map<String, Object?> ticketJson({String mode = 'ai', String status = 'open', List<Object?>? messages}) => {
      'id': 'T1',
      'tenant_id': 'acme',
      'subject': 'Printer jams',
      'mode': mode,
      'status': status,
      'created_at': '2026-12-14T10:00:00Z',
      'updated_at': '2026-12-14T10:05:00+05:30',
      'resolved_at': null,
      if (messages != null) 'messages': messages,
    };

/// Answers every request with [respond] and records it.
class FakeSupport {
  FakeSupport(this.respond);

  final FutureOr<http.Response> Function(http.Request req) respond;
  final requests = <http.Request>[];

  late final client = MockClient((req) async {
    requests.add(req);
    return respond(req);
  });
}

http.Response answer(Object? body, [int status = 200, Map<String, String> headers = const {}]) =>
    http.Response(jsonEncode(body), status, headers: {'content-type': 'application/json', ...headers});

SupportClient open(FakeSupport srv, {HeadersBuilder? headers, Duration timeout = const Duration(seconds: 30)}) =>
    SupportClient(baseUrl: base, client: srv.client, headers: headers, timeout: timeout);

void main() {
  test('config parses limits', () async {
    final srv = FakeSupport((_) => answer({
          'max_message_len': 4000,
          'max_recording_bytes': 5242880,
          'max_recording_seconds': 120,
          'voice': true,
        }));
    final c = open(srv);
    final cfg = await c.config();
    expect(cfg.maxMessageLen, 4000);
    expect(cfg.maxRecordingBytes, 5242880);
    expect(cfg.maxRecordingSeconds, 120.0);
    expect(cfg.voice, isTrue);
    expect(srv.requests.single.method, 'GET');
    expect(srv.requests.single.url.toString(), 'https://api.test/app/support/config');
    expect(srv.requests.single.headers['Accept'], 'application/json');
  });

  test('tickets and ticket parse the list and one ticket', () async {
    final srv = FakeSupport((req) => req.url.path.endsWith('/tickets')
        ? answer({
            'tickets': [ticketJson()]
          })
        : answer({'ticket': ticketJson(mode: 'live', status: 'resolved', messages: [msg('m1', 'user')])}));
    final c = open(srv);
    final list = await c.tickets();
    expect(list.single.id, 'T1');
    expect(list.single.subject, 'Printer jams');
    expect(list.single.messages, isEmpty);
    expect(list.single.createdAt, DateTime.utc(2026, 12, 14, 10));
    expect(list.single.updatedAt, DateTime.utc(2026, 12, 14, 4, 35));

    final t = await c.ticket('T1');
    expect(srv.requests.last.url.toString(), 'https://api.test/app/support/tickets/T1');
    expect(t.isLive, isTrue);
    expect(t.isClosed, isTrue);
    expect(t.messages.single.isUser, isTrue);
    final at = t.messages.single.createdAt; // Go sends nanoseconds
    expect(at.isUtc, isTrue);
    expect([at.hour, at.second, at.millisecond], [10, 0, 123]);
  });

  test('createTicket posts message and language', () async {
    final srv = FakeSupport((_) => answer({
          'ticket': ticketJson(messages: [msg('m1', 'user'), msg('m2', 'ai')]),
          'reply': msg('m2', 'ai'),
          'walk': {'id': 'w1', 'path': '/admin/secret'},
        }, 201));
    final c = open(srv);
    final result = await c.createTicket('hi', language: 'ar');

    final req = srv.requests.single;
    expect(req.method, 'POST');
    expect(req.url.toString(), 'https://api.test/app/support/tickets');
    expect(req.headers['Content-Type'], startsWith('application/json'));
    expect(req.headers['Accept'], 'application/json');
    expect(jsonDecode(req.body), {'message': 'hi', 'language': 'ar'});

    expect(result.ticket!.messages.length, 2);
    expect(result.reply!.isAi, isTrue);
    expect(result.reply!.senderRole, 'ai_concierge');
    expect(result.walk!.id, 'w1');
    expect(result.walk!.need, isEmpty);
    expect(result.mode, 'ai');
    expect(result.status, 'open');
  });

  test('createTicket without a language sends only the message; no walk', () async {
    final srv = FakeSupport((_) => answer({'ticket': ticketJson(messages: [msg('m1', 'user')]), 'reply': null}, 201));
    final result = await open(srv).createTicket('hi');
    expect(jsonDecode(srv.requests.single.body), {'message': 'hi'});
    expect(result.reply, isNull);
    expect(result.walk, isNull);
  });

  test('sendMessage parses message, reply and ticket state', () async {
    final srv = FakeSupport((_) => answer({
          'message': msg('m3', 'user'),
          'reply': msg('m4', 'agent'),
          'ticket': {'mode': 'live', 'status': 'escalated'},
        }));
    final result = await open(srv).sendMessage('T1', 'where is it?');

    final req = srv.requests.single;
    expect(req.method, 'POST');
    expect(req.url.toString(), 'https://api.test/app/support/tickets/T1/messages');
    expect(jsonDecode(req.body), {'message': 'where is it?'});

    expect(result.message!.id, 'm3');
    expect(result.message!.isUser, isTrue);
    expect(result.reply!.isAgent, isTrue);
    expect(result.mode, 'live');
    expect(result.status, 'escalated');
    expect(result.ticket, isNull); // only the state came back
    expect(result.walk, isNull);
  });

  test('sendVoice sends multipart', () async {
    final srv = FakeSupport((_) => answer({
          'message': msg('m5', 'user', recordingId: 'r1'),
          'reply': msg('m6', 'ai'),
          'ticket': {'mode': 'ai', 'status': 'open'},
        }));
    final audio = RecordedAudio(
      bytes: Uint8List.fromList([1, 2, 3, 4]),
      mimeType: 'audio/mp4',
      duration: const Duration(milliseconds: 3500),
    );
    final result = await open(srv).sendVoice('T1', audio, language: 'ta');

    final req = srv.requests.single;
    expect(req.method, 'POST');
    expect(req.url.toString(), 'https://api.test/app/support/tickets/T1/voice');
    expect(req.headers['Content-Type'], startsWith('multipart/form-data; boundary='));
    expect(req.headers['Accept'], 'application/json');
    final body = utf8.decode(req.bodyBytes, allowMalformed: true);
    final lower = body.toLowerCase();
    expect(lower, contains('name="audio"; filename="voice.mp4"'));
    expect(lower, contains('content-type: audio/mp4'));
    expect(body, contains('\x01\x02\x03\x04'));
    expect(body, contains('name="duration"\r\n\r\n3.5\r\n'));
    expect(body, contains('name="language"\r\n\r\nta\r\n'));

    expect(result.message!.hasAudio, isTrue);
    expect(result.message!.recordingId, 'r1');
    expect(result.reply!.isAi, isTrue);
  });

  test('requestHuman posts and returns the ticket', () async {
    final srv = FakeSupport((_) => answer({
          'ticket': ticketJson(mode: 'live', status: 'escalated', messages: [msg('m7', 'system')])
        }));
    final t = await open(srv).requestHuman('T1');
    expect(srv.requests.single.method, 'POST');
    expect(srv.requests.single.url.toString(), 'https://api.test/app/support/tickets/T1/human');
    expect(t.isLive, isTrue);
    expect(t.isClosed, isFalse);
    expect(t.messages.single.isSystem, isTrue);
  });

  test('builds headers per request', () async {
    final srv = FakeSupport((_) => answer({'tickets': <Object?>[]}));
    var calls = 0;
    final c = open(srv, headers: () async {
      calls++;
      return {'Authorization': 'Bearer t$calls'};
    });
    await c.tickets();
    await c.tickets();
    expect(calls, 2);
    expect(srv.requests[0].headers['Authorization'], 'Bearer t1');
    expect(srv.requests[1].headers['Authorization'], 'Bearer t2');
  });

  test('maps errors', () async {
    late http.Response next;
    Object? thrown;
    final srv = FakeSupport((_) {
      final t = thrown;
      if (t != null) throw t;
      return next;
    });
    final c = open(srv);

    next = answer({'error': 'message_too_long'}, 422);
    await expectLater(
        c.sendMessage('T1', 'x'),
        throwsA(isA<GoLaravelHttpError>()
            .having((e) => e.status, 'status', 422)
            .having((e) => e.code, 'code', 'message_too_long')
            .having((e) => e.transient, 'transient', isFalse)));

    next = answer({'error': 'rate_limited'}, 429, {'retry-after': '7'});
    await expectLater(
        c.sendMessage('T1', 'x'),
        throwsA(isA<GoLaravelHttpError>()
            .having((e) => e.retryAfter, 'retryAfter', 7)
            .having((e) => e.transient, 'transient', isTrue)));

    next = answer({'error': 'voice_unavailable', 'notice': 'Voice is off'}, 503);
    final audio = RecordedAudio(bytes: Uint8List(1), mimeType: 'audio/webm', duration: const Duration(seconds: 1));
    await expectLater(
        c.sendVoice('T1', audio),
        throwsA(isA<GoLaravelHttpError>()
            .having((e) => e.status, 'status', 503)
            .having((e) => e.code, 'code', 'voice_unavailable')
            .having((e) => e.message, 'message', 'Voice is off')));

    next = http.Response('<html>bad gateway</html>', 502);
    await expectLater(
        c.config(),
        throwsA(isA<GoLaravelHttpError>()
            .having((e) => e.status, 'status', 502)
            .having((e) => e.code, 'code', 'http_error')));

    // Fields of the wrong type fall back instead of throwing a TypeError.
    next = answer({'error': 42, 'notice': {'text': 'x'}, 'message': 'Plain words'}, 500);
    await expectLater(
        c.config(),
        throwsA(isA<GoLaravelHttpError>()
            .having((e) => e.code, 'code', 'http_error')
            .having((e) => e.message, 'message', 'Plain words')));
    next = answer({'error': 'bad_input', 'notice': 7, 'message': false}, 400);
    await expectLater(
        c.config(),
        throwsA(isA<GoLaravelHttpError>()
            .having((e) => e.code, 'code', 'bad_input')
            .having((e) => e.message, 'message', '')));

    thrown = http.ClientException('connection refused');
    await expectLater(c.tickets(), throwsA(isA<GoLaravelNetworkError>()));
  });

  test('a timeout is a network error', () async {
    final srv = FakeSupport((_) => Completer<http.Response>().future); // never answers
    final c = open(srv, timeout: const Duration(milliseconds: 20));
    await expectLater(
        c.config(),
        throwsA(isA<GoLaravelNetworkError>().having((e) => e.cause, 'cause', isA<TimeoutException>())));
  });

  test('recording uses own base url, not audio_url', () async {
    final audio = Uint8List.fromList([9, 8, 7]);
    final srv = FakeSupport((req) => req.url.path.endsWith('/tickets/T1')
        ? answer({'ticket': ticketJson(messages: [msg('m5', 'user', recordingId: 'r1')])})
        : http.Response.bytes(audio, 200, headers: {'content-type': 'audio/mp4'}));
    final c = open(srv, headers: () => {'Authorization': 'Bearer tok'});

    final t = await c.ticket('T1');
    final m = t.messages.single;
    expect(m.hasAudio, isTrue);
    final bytes = await c.recording(m.recordingId!);

    final req = srv.requests.last;
    expect(req.method, 'GET');
    expect(req.url.toString(), 'https://api.test/app/support/recordings/r1');
    expect(req.headers['Authorization'], 'Bearer tok');
    expect(req.headers['Accept'], 'audio/*, */*');
    expect(bytes, audio);
    expect(c.recordingUrl('r1'), Uri.parse('https://api.test/app/support/recordings/r1'));
  });

  test('a 2xx body of the wrong shape is a bad_response error', () async {
    final badResponse = isA<GoLaravelHttpError>().having((e) => e.code, 'code', 'bad_response');
    final srv = FakeSupport((req) => switch (req.url.path) {
          '/app/support/config' => answer({'max_message_len': 'lots'}),
          '/app/support/tickets' when req.method == 'GET' => answer({'tickets': 'none'}),
          '/app/support/tickets' => answer({'message': {'id': 7}}),
          _ => answer({'ticket': {'id': 'T1', 'created_at': 'yesterday'}}),
        });
    final c = open(srv);
    await expectLater(c.config(), throwsA(badResponse));
    await expectLater(c.tickets(), throwsA(badResponse));
    await expectLater(c.createTicket('hi'), throwsA(badResponse));
    await expectLater(c.ticket('T1'), throwsA(badResponse));
  });

  test('a voice note with a bad mime type throws ArgumentError, sends nothing', () async {
    final srv = FakeSupport((_) => answer({}));
    final audio = RecordedAudio(bytes: Uint8List(3), mimeType: 'not a type', duration: const Duration(seconds: 1));
    await expectLater(open(srv).sendVoice('T1', audio), throwsArgumentError);
    expect(srv.requests, isEmpty);
  });

  test('a trailing slash on the base url is not doubled; ids are escaped', () async {
    final srv = FakeSupport((_) => answer({'ticket': ticketJson()}));
    final c = SupportClient(baseUrl: Uri.parse('https://api.test/app/support/'), client: srv.client);
    await c.ticket('a/b');
    expect(srv.requests.single.url.toString(), 'https://api.test/app/support/tickets/a%2Fb');
    expect(c.recordingUrl('r1').toString(), 'https://api.test/app/support/recordings/r1');
  });

  test('polling defaults to the web setting; options are kept', () {
    final c = SupportClient(baseUrl: base, client: FakeSupport((_) => answer({})).client);
    expect(c.polling, kIsWeb);
    expect(c.pollInterval, const Duration(seconds: 5));
    expect(c.timeout, const Duration(seconds: 30));
    final p = SupportClient(baseUrl: base, polling: true, pollInterval: const Duration(seconds: 2));
    expect(p.polling, isTrue);
    expect(p.pollInterval, const Duration(seconds: 2));
    p.close();
  });
}
