import 'dart:async';
import 'dart:typed_data';

import 'package:flutter_test/flutter_test.dart';
import 'package:golaravel/golaravel.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';

final t0 = DateTime.utc(2026, 12, 14, 10);

SupportMessage msg(String id, String sender, {String? content, int minute = 0}) => SupportMessage(
      id: id,
      ticketId: 'T1',
      senderType: sender,
      senderName: sender == 'user' ? 'Ann' : 'AI Assistant',
      content: content ?? 'text $id',
      createdAt: t0.add(Duration(minutes: minute)),
    );

SupportTicket aTicket({String mode = 'ai', String status = 'open', List<SupportMessage> messages = const []}) =>
    SupportTicket(
      id: 'T1',
      subject: 'Printer jams',
      mode: mode,
      status: status,
      createdAt: t0,
      updatedAt: t0,
      messages: messages,
    );

/// A [SupportClient] whose routes answer from fields; every call is logged
/// in [calls]. [answers] are used in order by createTicket/sendMessage/
/// sendVoice: a [SendResult] (or a future of one) is returned, anything
/// else is thrown.
class FakeSupportClient extends SupportClient {
  FakeSupportClient()
      : super(
          baseUrl: Uri.parse('https://api.test/app/support'),
          client: MockClient((_) async => http.Response('unexpected', 500)),
          polling: false,
        );

  final calls = <String>[];
  SupportConfig cfg = const SupportConfig(
    maxMessageLen: 4000,
    maxRecordingBytes: 1000,
    maxRecordingSeconds: 60,
    voice: true,
  );
  List<SupportTicket> list = [];
  SupportTicket stored = aTicket();
  SupportTicket human = aTicket(mode: 'live', status: 'escalated');
  final answers = <Object>[];

  /// One per events() call; the test feeds them.
  final streams = <StreamController<TicketEvent>>[];
  int cancels = 0;

  Future<SendResult> _next() async {
    final a = answers.removeAt(0);
    if (a is SendResult) return a;
    if (a is Future<SendResult>) return a;
    throw a;
  }

  @override
  Future<SupportConfig> config() async {
    calls.add('config');
    return cfg;
  }

  @override
  Future<List<SupportTicket>> tickets() async {
    calls.add('tickets');
    return list;
  }

  @override
  Future<SupportTicket> ticket(String id) async {
    calls.add('ticket $id');
    return stored;
  }

  @override
  Future<SendResult> createTicket(String message, {String? language}) {
    calls.add('create $message $language');
    return _next();
  }

  @override
  Future<SendResult> sendMessage(String ticketId, String message) {
    calls.add('send $ticketId $message');
    return _next();
  }

  @override
  Future<SendResult> sendVoice(String ticketId, RecordedAudio audio, {String? language}) {
    calls.add('voice $ticketId ${audio.bytes.length}');
    return _next();
  }

  @override
  Future<SupportTicket> requestHuman(String ticketId) async {
    calls.add('human $ticketId');
    return human;
  }

  @override
  Stream<TicketEvent> events(String ticketId) {
    calls.add('events $ticketId');
    final c = StreamController<TicketEvent>(onCancel: () => cancels++);
    streams.add(c);
    return c.stream;
  }
}

/// Lets queued events and futures run.
Future<void> settle() => Future<void>.delayed(Duration.zero);

SendResult sent(SupportMessage? message, {SupportMessage? reply, String mode = 'ai', bool walk = false}) =>
    SendResult(message: message, reply: reply, mode: mode, status: 'open', walk: walk);

Future<SupportChatController> started(FakeSupportClient srv, {bool openT1 = true}) async {
  final c = SupportChatController(client: srv, language: 'si');
  await c.start();
  if (openT1) await c.open('T1');
  return c;
}

List<String> keys(SupportChatController c) => [for (final e in c.thread) e.key];

void main() {
  test('start loads config then tickets', () async {
    final srv = FakeSupportClient()..list = [aTicket()];
    final c = SupportChatController(client: srv);
    var notified = 0;
    c.addListener(() => notified++);
    expect(c.config, isNull);
    final f = c.start();
    expect(c.loading, isTrue);
    await f;
    expect(srv.calls, ['config', 'tickets']);
    expect(c.config!.maxMessageLen, 4000);
    expect(c.tickets.single.id, 'T1');
    expect(c.loading, isFalse);
    expect(c.error, isNull);
    expect(notified, greaterThan(0));
  });

  test('first send creates ticket and subscribes', () async {
    final srv = FakeSupportClient();
    final c = await started(srv, openT1: false);
    final user = msg('m1', 'user', content: 'My printer jams');
    final reply = msg('m2', 'ai', minute: 1);
    srv.answers.add(SendResult(
      mode: 'ai',
      status: 'open',
      reply: reply,
      ticket: aTicket(messages: [user]),
    ));
    final f = c.send('My printer jams');
    expect(c.thread.single.state, EntryState.sending);
    expect(c.thread.single.text, 'My printer jams');
    await f;
    expect(srv.calls, ['config', 'tickets', 'create My printer jams si', 'events T1']);
    expect(c.current!.id, 'T1');
    expect(c.tickets.map((t) => t.id), ['T1']);
    expect(keys(c), ['m1', 'm2']);
    expect(c.thread.every((e) => e.state == EntryState.sent), isTrue);

    srv.streams.single.add(const ConnectionEvent(true));
    await settle();
    expect(c.connected, isTrue);

    // The next send goes to the ticket.
    srv.answers.add(sent(msg('m3', 'user', minute: 2)));
    await c.send('again');
    expect(srv.calls.last, 'send T1 again');
    expect(keys(c), ['m1', 'm2', 'm3']);
  });

  test('dedupes by message id across answer, event and resync', () async {
    final srv = FakeSupportClient()..stored = aTicket(messages: [msg('m1', 'user')]);
    final c = await started(srv);
    expect(keys(c), ['m1']);
    final user = msg('m2', 'user', minute: 1);
    final reply = msg('m3', 'ai', minute: 2);
    srv.answers.add(sent(user, reply: reply));
    await c.send('text m2');
    expect(keys(c), ['m1', 'm2', 'm3']);

    final events = srv.streams.single;
    events.add(MessageEvent(user));
    events.add(MessageEvent(reply));
    await settle();
    expect(keys(c), ['m1', 'm2', 'm3']);

    // A resync with the reply again, plus one missed message; out of order.
    events.add(ResyncEvent(aTicket(messages: [msg('m4', 'agent', minute: 3), reply, msg('m1', 'user'), user])));
    await settle();
    expect(keys(c), ['m1', 'm2', 'm3', 'm4']);
    expect(c.thread.every((e) => e.state == EntryState.sent), isTrue);

    // An event racing ahead of its own send answer still shows once.
    final own = msg('m5', 'user', minute: 4);
    final pending = Completer<SendResult>();
    srv.answers.add(pending.future);
    final f = c.send('text m5');
    events.add(MessageEvent(own));
    await settle();
    pending.complete(sent(own));
    await f;
    expect(keys(c), ['m1', 'm2', 'm3', 'm4', 'm5']);
  });

  test('resync keeps sending and failed entries after the server messages', () async {
    final srv = FakeSupportClient();
    final c = await started(srv);
    srv.answers.add(GoLaravelNetworkError('offline'));
    await c.send('lost');
    srv.streams.single.add(ResyncEvent(aTicket(messages: [msg('m1', 'user')])));
    await settle();
    expect(keys(c).first, 'm1');
    expect(c.thread.last.state, EntryState.failed);
    expect(c.thread.last.text, 'lost');
  });

  test('failed send keeps text and retries', () async {
    final srv = FakeSupportClient();
    final c = await started(srv);
    srv.answers.add(GoLaravelNetworkError('connection refused'));
    await c.send('hello');
    final e = c.thread.single;
    expect(e.state, EntryState.failed);
    expect(e.text, 'hello');
    expect(e.error, isA<GoLaravelNetworkError>());

    srv.answers.add(sent(msg('m1', 'user', content: 'hello')));
    await c.retry(e);
    expect(srv.calls.where((s) => s == 'send T1 hello'), hasLength(2));
    expect(c.thread.single.state, EntryState.sent);
    expect(c.thread.single.key, 'm1');
    expect(c.thread.single.error, isNull);
  });

  test('a 429 keeps retryAfter; any error fails the entry', () async {
    final srv = FakeSupportClient();
    final c = await started(srv);
    srv.answers.add(GoLaravelHttpError(429, 'rate_limited', '', 30));
    await c.send('one');
    expect(c.thread.single.state, EntryState.failed);
    expect(c.thread.single.retryAfter, 30);

    srv.answers.add(TypeError()); // a malformed body
    await c.send('two');
    expect(c.thread.last.state, EntryState.failed);
    expect(c.thread.last.error, isA<TypeError>());
  });

  test('length limit counts runes', () async {
    final srv = FakeSupportClient()
      ..cfg = const SupportConfig(maxMessageLen: 3, maxRecordingBytes: 10, maxRecordingSeconds: 2, voice: true);
    final c = await started(srv);
    expect('👍👍👍'.length, 6);
    expect(c.checkText('👍👍👍'), isNull);
    expect(c.checkText('👍👍👍👍'), LimitProblem.tooLong);
    expect(c.checkText('   '), LimitProblem.empty);
    expect(c.checkText(''), LimitProblem.empty);

    await c.send('👍👍👍👍');
    await c.send('   ');
    expect(c.thread, isEmpty);
    expect(srv.calls.where((s) => s.startsWith('send')), isEmpty);

    RecordedAudio audio(int bytes, int ms) =>
        RecordedAudio(bytes: Uint8List(bytes), mimeType: 'audio/mp4', duration: Duration(milliseconds: ms));
    expect(c.checkAudio(audio(10, 2000)), isNull);
    expect(c.checkAudio(audio(11, 2000)), LimitProblem.recordingTooLarge);
    expect(c.checkAudio(audio(10, 2001)), LimitProblem.recordingTooLong);
    await c.sendVoice(audio(11, 1000));
    expect(srv.calls.where((s) => s.startsWith('voice')), isEmpty);

    srv.answers.add(sent(msg('m1', 'user')));
    await c.sendVoice(audio(10, 1000));
    expect(srv.calls.last, 'voice T1 10');
    expect(c.thread.single.state, EntryState.sent);
  });

  test('walk sets notice once and never exposes path', () async {
    final srv = FakeSupportClient();
    final c = await started(srv);
    expect(c.walkNotice, isFalse);
    SendResult walked(String id) => SendResult.fromJson({
          'message': {'id': id, 'sender_type': 'user', 'content': 'show me', 'created_at': '2026-12-14T10:00:00Z'},
          'reply': {'id': '$id-r', 'sender_type': 'ai', 'content': 'Here you go', 'created_at': '2026-12-14T10:00:01Z'},
          'ticket': {'mode': 'ai', 'status': 'open'},
          'walk': {'id': 'w1', 'path': '/secret/invoices/new', 'steps': []},
        });
    srv.answers.add(walked('m1'));
    await c.send('show me');
    expect(c.walkNotice, isTrue);
    srv.answers.add(walked('m2'));
    await c.send('show me');
    expect(c.walkNotice, isTrue);
    for (final e in c.thread) {
      expect('${e.text} ${e.message?.content}', isNot(contains('/secret')));
    }

    c.newConversation();
    expect(c.walkNotice, isFalse);
  });

  test('talk to a person sets live mode', () async {
    final srv = FakeSupportClient()..list = [aTicket()];
    final c = await started(srv);
    expect(c.current!.isLive, isFalse);
    await c.talkToPerson();
    expect(srv.calls.last, 'human T1');
    expect(c.current!.isLive, isTrue);
    expect(c.current!.status, 'escalated');
    expect(c.tickets.single.isLive, isTrue);

    srv.streams.single.add(const TicketStateEvent('ai', 'open'));
    await settle();
    expect(c.current!.isLive, isFalse);
  });

  test('stream error marks not live', () async {
    final srv = FakeSupportClient();
    final c = await started(srv);
    srv.streams.single.add(const ConnectionEvent(true));
    await settle();
    expect(c.connected, isTrue);
    srv.streams.single.addError(GoLaravelHttpError(401, 'unauthorized'));
    await settle();
    expect(c.connected, isFalse);
    expect(c.error, isA<GoLaravelHttpError>());
  });

  test('switching ticket, closing and disposing cancel the event stream', () async {
    final srv = FakeSupportClient();
    final c = await started(srv);
    await c.open('T1');
    expect(srv.streams, hasLength(2));
    expect(srv.cancels, 1);
    c.closeThread();
    expect(c.current, isNull);
    expect(c.thread, isEmpty);
    await settle();
    expect(srv.cancels, 2);

    await c.open('T1');
    c.dispose();
    await settle();
    expect(srv.cancels, 3);
    // Late events after dispose notify nobody and do not throw.
    srv.streams.last.add(const ConnectionEvent(true));
    await settle();
  });
}
