import 'dart:async';
import 'dart:typed_data';

import 'package:flutter_test/flutter_test.dart';
import 'package:golaravel/golaravel.dart';

import 'support/fake_support_client.dart';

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

  test('own message broadcast during the AI turn joins its pending send', () async {
    final srv = FakeSupportClient();
    final c = await started(srv);
    final own = msg('m1', 'user', content: 'hello');
    final reply = msg('m2', 'ai', minute: 1);
    final pending = Completer<SendResult>();
    srv.answers.add(pending.future);
    final f = c.send('hello');
    await settle();
    expect(keys(c), hasLength(1));

    // The server broadcasts the stored message before the send answers.
    final events = srv.streams.single;
    events.add(MessageEvent(own));
    await settle();
    expect(keys(c), ['m1']);
    expect(c.thread.single.state, EntryState.sending);
    expect(c.thread.single.message?.id, 'm1');

    // A resync (or web poll) during the turn keeps the one entry too.
    events.add(ResyncEvent(aTicket(messages: [own])));
    await settle();
    expect(keys(c), ['m1']);
    expect(c.thread.single.text, 'hello');

    pending.complete(sent(own, reply: reply));
    await f;
    expect(keys(c), ['m1', 'm2']);
    expect(c.thread.every((e) => e.state == EntryState.sent), isTrue);
  });

  test('own voice note broadcast before its send answers shows once', () async {
    final srv = FakeSupportClient();
    final c = await started(srv);
    final pending = Completer<SendResult>();
    srv.answers.add(pending.future);
    final f = c.sendVoice(RecordedAudio(bytes: Uint8List(10), mimeType: 'audio/mp4', duration: const Duration(seconds: 1)));
    await settle();
    final note = SupportMessage(
      id: 'v1',
      ticketId: 'T1',
      senderType: 'user',
      senderName: 'Ann',
      content: 'the transcript',
      createdAt: t0,
      recordingId: 'r1',
    );
    srv.streams.single.add(MessageEvent(note));
    await settle();
    expect(keys(c), ['v1']);
    expect(c.thread.single.audio, isNotNull);

    pending.complete(sent(note));
    await f;
    expect(keys(c), ['v1']);
    expect(c.thread.single.state, EntryState.sent);
  });

  test('a send that failed but was stored turns sent when its copy arrives', () async {
    final srv = FakeSupportClient();
    final c = await started(srv);
    srv.answers.add(GoLaravelNetworkError('timed out')); // the server stored it anyway
    await c.send('hello');
    expect(c.thread.single.state, EntryState.failed);

    srv.streams.single.add(MessageEvent(msg('m1', 'user', content: 'hello')));
    await settle();
    expect(keys(c), ['m1']);
    expect(c.thread.single.state, EntryState.sent);
    expect(c.thread.single.error, isNull);

    // The same by resync.
    srv.answers.add(GoLaravelNetworkError('timed out'));
    await c.send('again');
    expect(c.thread.last.state, EntryState.failed);
    srv.streams.single.add(ResyncEvent(aTicket(messages: [
      msg('m1', 'user', content: 'hello'),
      msg('m2', 'user', content: 'again', minute: 1),
    ])));
    await settle();
    expect(keys(c), ['m1', 'm2']);
    expect(c.thread.every((e) => e.state == EntryState.sent), isTrue);
  });

  test('a send whose copy arrived is not failed by a late error', () async {
    final srv = FakeSupportClient();
    final c = await started(srv);
    final pending = Completer<SendResult>();
    srv.answers.add(pending.future);
    final f = c.send('hello');
    await settle();
    srv.streams.single.add(MessageEvent(msg('m1', 'user', content: 'hello')));
    await settle();
    pending.completeError(GoLaravelNetworkError('timed out'));
    await f;
    expect(keys(c), ['m1']);
    expect(c.thread.single.state, EntryState.sent);
  });

  test('the same text sent twice and stored out of order keeps both', () async {
    final srv = FakeSupportClient();
    final c = await started(srv);
    final first = Completer<SendResult>(), second = Completer<SendResult>();
    srv.answers.addAll([first.future, second.future]);
    final f1 = c.send('hi');
    final f2 = c.send('hi');
    await settle();
    // The second send was stored first, so its copy joins the first entry.
    final m1 = msg('m1', 'user', content: 'hi'), m2 = msg('m2', 'user', content: 'hi', minute: 1);
    srv.streams.single
      ..add(MessageEvent(m1))
      ..add(MessageEvent(m2));
    await settle();
    expect(keys(c), ['m1', 'm2']);

    first.complete(sent(m2));
    await f1;
    second.complete(sent(m1));
    await f2;
    expect(keys(c), ['m2', 'm1']);
    expect(c.thread.every((e) => e.state == EntryState.sent), isTrue);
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

  SupportWalk aWalk({int rev = 1}) => SupportWalk.fromJson({
        'id': 'w1',
        'rev': rev,
        'screen': 'invoices.new',
        'title': 'New invoice',
        'path': '/invoices/new',
        'mode': 'guide',
        'state': 'active',
      });

  test("an answer's walk is kept and cleared by newConversation", () async {
    final srv = FakeSupportClient();
    final c = await started(srv);
    expect(c.walk, isNull);
    var notified = 0;
    c.addListener(() => notified++);

    srv.answers.add(sent(msg('m1', 'user'), walk: aWalk()));
    await c.send('text m1');
    expect(c.walk!.id, 'w1');
    expect(c.walk!.rev, 1);
    expect(c.walk!.need, isEmpty);
    expect(notified, greaterThan(0));

    // An answer without a walk keeps the last one; a new rev replaces it.
    srv.answers.add(sent(msg('m2', 'user', minute: 1)));
    await c.send('text m2');
    expect(c.walk!.rev, 1);
    srv.answers.add(sent(msg('m3', 'user', minute: 2), walk: aWalk(rev: 2)));
    await c.send('text m3');
    expect(c.walk!.rev, 2);

    c.newConversation();
    expect(c.walk, isNull);
  });

  test('receipts: the tick of a message only moves forward, and an answer means it was read', () async {
    final srv = FakeSupportClient()
      ..stored = aTicket(mode: 'live', messages: [msg('m1', 'user'), msg('m2', 'user', minute: 2)],
          receipts: SupportReceipts(staffReadAt: t0, staffDeliveredAt: t0));
    final c = await started(srv);
    List<SupportTick?> ticks() => [for (final e in c.thread) c.tickOf(e)];
    expect(ticks(), [SupportTick.read, SupportTick.sent]);
    final t2 = t0.add(const Duration(minutes: 2));
    srv.streams.single.add(ReceiptsEvent(SupportReceipts(staffDeliveredAt: t2)));
    await settle();
    expect(ticks(), [SupportTick.read, SupportTick.delivered]);
    srv.streams.single.add(ResyncEvent(srv.stored)); // read before that
    await settle();
    expect(ticks(), [SupportTick.read, SupportTick.delivered]);
    srv.streams.single.add(MessageEvent(msg('m3', 'agent', minute: 3)));
    await settle();
    expect(ticks(), [SupportTick.read, SupportTick.read, null]);
  });

  test('receipts: a person\'s message is acknowledged once, and again after a failure', () async {
    final srv = FakeSupportClient()
      ..stored = aTicket(mode: 'live', messages: [msg('m1', 'agent')], receipts: const SupportReceipts());
    final c = await started(srv);
    List<String> acks() => srv.calls.where((s) => s.endsWith(' m1')).toList();
    expect(acks(), ['delivered T1 m1']);
    srv.receiptErrors.add(GoLaravelNetworkError('offline'));
    c.viewing = true;
    await settle();
    srv.streams.single.add(ResyncEvent(srv.stored));
    await settle();
    srv.streams.single.add(ResyncEvent(srv.stored));
    await settle();
    expect(acks(), ['delivered T1 m1', 'read T1 m1', 'read T1 m1']);
  });

  test('receipts: a server that keeps none gets none, and no ticks show', () async {
    final srv = FakeSupportClient()..stored = aTicket(mode: 'live', messages: [msg('m1', 'user'), msg('m2', 'agent')]);
    final c = await started(srv);
    c.viewing = true;
    expect(srv.calls.where((s) => s.startsWith('read') || s.startsWith('delivered')), isEmpty);
    expect(c.tickOf(c.thread.first), isNull);
  });

  test('the line about the hand-off follows the assistant\'s reply', () async {
    final srv = FakeSupportClient()..stored = aTicket();
    final c = await started(srv);
    srv.answers.add(SendResult(
      message: msg('m1', 'user', content: 'a person please'),
      reply: msg('m2', 'ai', minute: 1),
      notice: msg('m3', 'system', minute: 2),
      mode: 'live',
      status: 'escalated',
    ));
    await c.send('a person please');
    expect(keys(c), ['m1', 'm2', 'm3']);
  });

  test('walkNotice stays off when a guide is attached', () async {
    final srv = FakeSupportClient();
    final c = await started(srv);
    var notified = 0;
    c.addListener(() => notified++);
    c.guideAttached = true;
    expect(c.guideAttached, isTrue);
    expect(notified, 1);
    c.guideAttached = true;
    expect(notified, 1);

    srv.answers.add(sent(msg('m1', 'user'), walk: aWalk()));
    await c.send('text m1');
    expect(c.walk, isNotNull);
    expect(c.walkNotice, isFalse);

    c.guideAttached = false;
    expect(c.walkNotice, isTrue);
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

  test('connectionKnown waits for the first connection event or error', () async {
    final srv = FakeSupportClient();
    final c = await started(srv);
    expect(c.connectionKnown, isFalse);
    srv.streams.single.add(const ConnectionEvent(false));
    await settle();
    expect(c.connectionKnown, isTrue);
    expect(c.connected, isFalse);

    await c.open('T1');
    expect(c.connectionKnown, isFalse);
    srv.streams.last.addError(GoLaravelNetworkError('down'));
    await settle();
    expect(c.connectionKnown, isTrue);

    c.closeThread();
    expect(c.connectionKnown, isFalse);
  });

  test('streamEnded is set when the event stream errors or closes', () async {
    final srv = FakeSupportClient();
    final c = await started(srv);
    expect(c.streamEnded, isFalse);
    srv.streams.single.addError(GoLaravelHttpError(401, 'unauthorized'));
    await srv.streams.single.close();
    await settle();
    expect(c.streamEnded, isTrue);
    expect(c.connected, isFalse);

    await c.open('T1');
    expect(c.streamEnded, isFalse);
    await srv.streams.last.close(); // closed without an error
    await settle();
    expect(c.streamEnded, isTrue);
    expect(c.error, isNull);
  });

  test('a failed start keeps its error until a start succeeds', () async {
    final srv = FakeSupportClient()..configErrors.add(GoLaravelNetworkError('down'));
    final c = SupportChatController(client: srv);
    await c.start();
    expect(c.config, isNull);
    expect(c.error, isA<GoLaravelNetworkError>());
    c.newConversation();
    expect(c.error, isA<GoLaravelNetworkError>());

    await c.start();
    expect(srv.calls, ['config', 'config', 'tickets']);
    expect(c.config, isNotNull);
    expect(c.error, isNull);
    c.newConversation();
    expect(c.error, isNull);
  });

  test('a ticket list that fails to load is a failed start, with Retry', () async {
    final srv = FakeSupportClient()
      ..list = [aTicket()]
      ..ticketsErrors.add(GoLaravelNetworkError('down'));
    final c = SupportChatController(client: srv);
    await c.start();
    expect(c.config, isNotNull); // sending works meanwhile
    expect(c.startFailed, isTrue);
    expect(c.error, isA<GoLaravelNetworkError>());
    c.closeThread();
    expect(c.error, isA<GoLaravelNetworkError>(), reason: 'kept for its Retry');

    await c.start();
    expect(c.startFailed, isFalse);
    expect(c.error, isNull);
    expect(c.tickets.single.id, 'T1');
  });

  test('loading stays on while open is loading, whatever start does', () async {
    final srv = FakeSupportClient();
    final c = SupportChatController(client: srv);
    final gate = Completer<void>();
    srv.ticketGate = gate.future;
    final opening = c.open('T1');
    await c.start();
    expect(c.loading, isTrue, reason: 'open is still waiting');
    gate.complete();
    await opening;
    expect(c.loading, isFalse);
  });

  test('a second send while the first creates the ticket goes to that ticket', () async {
    final srv = FakeSupportClient();
    final c = await started(srv, openT1: false);
    final created = Completer<SendResult>();
    srv.answers
      ..add(created.future)
      ..add(sent(msg('m3', 'user', minute: 2)));
    final first = c.send('My printer jams');
    final second = c.send('It is a laser printer');
    await settle();
    expect(srv.calls.where((x) => x.startsWith('create')), hasLength(1));

    created.complete(SendResult(mode: 'ai', status: 'open', ticket: aTicket(messages: [msg('m1', 'user')])));
    await first;
    await second;
    expect(srv.calls.where((x) => x.startsWith('create')), hasLength(1));
    expect(srv.calls.last, 'send T1 It is a laser printer');
    expect(keys(c), ['m1', 'm3']);
  });

  test('an answer that arrives after leaving the thread is dropped', () async {
    final srv = FakeSupportClient();
    final c = await started(srv);
    final late = Completer<SendResult>();
    srv.answers.add(late.future);
    final f = c.send('still there?');
    await settle();
    c.closeThread();
    late.complete(sent(msg('m9', 'user'), reply: msg('m10', 'ai', minute: 1)));
    await f;
    expect(c.current, isNull);
    expect(c.thread, isEmpty);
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
