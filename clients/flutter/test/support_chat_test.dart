import 'dart:async';

// Flutter 3.47 deprecates this library for package:material_ui; it stays
// until the package's Flutter floor (3.22) can use the replacement.
// ignore: deprecated_member_use
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:golaravel/golaravel.dart';
import 'package:golaravel/src/support/texts.dart';

import 'support/fake_support_client.dart';
import 'support/fake_voice.dart';

Future<FakeSupportClient> pumpChat(WidgetTester tester, FakeSupportClient srv, {String? language}) async {
  await tester.pumpWidget(MaterialApp(
    home: Scaffold(
      body: SupportChat(
        client: srv,
        language: language,
        recorder: FakeVoiceRecorder(isSupported: false),
        player: FakeVoicePlayer(),
      ),
    ),
  ));
  await tester.pumpAndSettle();
  return srv;
}

/// Opens ticket T1 from the list.
Future<void> openT1(WidgetTester tester) async {
  await tester.tap(find.text('Printer jams'));
  await tester.pumpAndSettle();
}

Future<void> type(WidgetTester tester, String text) async {
  await tester.enterText(find.byType(TextField), text);
  await tester.pump();
}

Future<void> tapSend(WidgetTester tester) async {
  await tester.tap(find.widgetWithText(FilledButton, 'Send'));
  await tester.pumpAndSettle();
}

VoidCallback? sendButton(WidgetTester tester) =>
    tester.widget<FilledButton>(find.widgetWithText(FilledButton, 'Send')).onPressed;

void main() {
  testWidgets('shows list then opens thread', (tester) async {
    final srv = FakeSupportClient()
      ..list = [aTicket()]
      ..stored = aTicket(messages: [
        msg('m1', 'user', content: 'It jams'),
        msg('m2', 'ai', content: 'Try this', minute: 1),
      ]);
    await pumpChat(tester, srv);
    expect(srv.calls, ['config', 'tickets']);
    expect(find.text('Conversations'), findsOneWidget);
    expect(find.text('New conversation'), findsOneWidget);
    expect(find.text('Printer jams'), findsOneWidget);
    expect(find.text('Open'), findsOneWidget); // the status, localized

    await openT1(tester);
    expect(srv.calls, contains('ticket T1'));
    expect(find.text('It jams'), findsOneWidget);
    expect(find.text('Try this'), findsOneWidget);
    expect(find.text('You'), findsOneWidget);
    expect(find.text('Assistant'), findsOneWidget);

    await tester.tap(find.byTooltip('Back'));
    await tester.pumpAndSettle();
    expect(find.text('Conversations'), findsOneWidget);
    expect(find.text('It jams'), findsNothing);
  });

  testWidgets('sends text and shows reply', (tester) async {
    final srv = await pumpChat(tester, FakeSupportClient());
    expect(find.text('No conversations yet.'), findsOneWidget);
    await tester.tap(find.text('New conversation'));
    await tester.pumpAndSettle();

    srv.answers.add(SendResult(
      mode: 'ai',
      status: 'open',
      reply: msg('m2', 'ai', content: 'Turn it off and on', minute: 1),
      ticket: aTicket(messages: [msg('m1', 'user', content: 'My printer jams')]),
    ));
    await type(tester, 'My printer jams');
    await tapSend(tester);
    expect(srv.calls, contains('create My printer jams en'));
    expect(find.text('My printer jams'), findsOneWidget); // in the thread, not the cleared field
    expect(find.text('Turn it off and on'), findsOneWidget);
    expect(tester.widget<TextField>(find.byType(TextField)).controller!.text, isEmpty);
  });

  testWidgets('failed message shows retry', (tester) async {
    final srv = await pumpChat(tester, FakeSupportClient()..list = [aTicket()]);
    await openT1(tester);
    srv.answers.add(GoLaravelNetworkError('connection refused'));
    await type(tester, 'hello');
    await tapSend(tester);
    expect(find.text('hello'), findsOneWidget);
    expect(find.text('Not sent'), findsOneWidget);
    expect(find.text('No connection. Tap Retry when you are back online.'), findsOneWidget);

    srv.answers.add(sent(msg('m1', 'user', content: 'hello')));
    await tester.tap(find.text('Retry'));
    await tester.pumpAndSettle();
    expect(srv.calls.where((s) => s == 'send T1 hello'), hasLength(2));
    expect(find.text('hello'), findsOneWidget);
    expect(find.text('Not sent'), findsNothing);
    expect(find.text('Retry'), findsNothing);
  });

  testWidgets('rate limited send shows the seconds', (tester) async {
    final srv = await pumpChat(tester, FakeSupportClient()..list = [aTicket()]);
    await openT1(tester);
    srv.answers.add(GoLaravelHttpError(429, 'rate_limited', '', 30));
    await type(tester, 'hello');
    await tapSend(tester);
    expect(find.text('Not sent'), findsOneWidget);
    expect(find.text('Too many messages. Try again in 30 seconds.'), findsOneWidget);
    expect(find.text('Retry'), findsOneWidget);
  });

  testWidgets('blocks over-long text', (tester) async {
    final srv = FakeSupportClient()
      ..cfg = const SupportConfig(maxMessageLen: 10, maxRecordingBytes: 1000, maxRecordingSeconds: 60, voice: false);
    await pumpChat(tester, srv);
    await tester.tap(find.text('New conversation'));
    await tester.pumpAndSettle();
    expect(sendButton(tester), isNull); // empty

    await type(tester, 'abcdefgh'); // 8 of 10: no counter yet
    expect(sendButton(tester), isNotNull);
    expect(find.text('8/10'), findsNothing);

    await type(tester, '👍👍👍👍👍👍👍👍👍👍'); // 10 code points, 20 UTF-16 units
    expect(sendButton(tester), isNotNull);
    expect(find.text('10/10'), findsOneWidget);
    expect(find.textContaining('too long'), findsNothing);

    await type(tester, 'abcdefghijk');
    expect(sendButton(tester), isNull);
    expect(find.text('11/10'), findsOneWidget);
    expect(find.text('This message is too long. The limit is 10 characters.'), findsOneWidget);
    await tester.tap(find.widgetWithText(FilledButton, 'Send'));
    await tester.pumpAndSettle();
    expect(srv.calls.where((s) => s.startsWith('create')), isEmpty);
  });

  testWidgets('composer is disabled until config loads', (tester) async {
    final gate = Completer<void>();
    final srv = _SlowConfigClient(gate.future);
    await tester.pumpWidget(MaterialApp(
      home: Scaffold(body: SupportChat(client: srv, recorder: FakeVoiceRecorder(), player: FakeVoicePlayer())),
    ));
    await tester.pump();
    await tester.tap(find.text('New conversation'));
    await tester.pump();
    expect(tester.widget<TextField>(find.byType(TextField)).enabled, isFalse);
    gate.complete();
    await tester.pumpAndSettle();
    expect(tester.widget<TextField>(find.byType(TextField)).enabled, isTrue);
  });

  testWidgets('arabic is rtl', (tester) async {
    await pumpChat(tester, FakeSupportClient(), language: 'ar');
    expect(find.text('المحادثات'), findsOneWidget);
    await tester.tap(find.text('محادثة جديدة'));
    await tester.pumpAndSettle();
    expect(find.text('إرسال'), findsOneWidget);
    expect(Directionality.of(tester.element(find.text('إرسال'))), TextDirection.rtl);
  });

  testWidgets('walk shows web line without path', (tester) async {
    final srv = await pumpChat(tester, FakeSupportClient()..list = [aTicket()]);
    await openT1(tester);
    expect(find.text('The step-by-step guide for this works in the web app.'), findsNothing);
    srv.answers.add(SendResult.fromJson({
      'message': {'id': 'm1', 'sender_type': 'user', 'content': 'show me', 'created_at': '2026-12-14T10:00:00Z'},
      'reply': {'id': 'm2', 'sender_type': 'ai', 'content': 'Here you go', 'created_at': '2026-12-14T10:00:01Z'},
      'ticket': {'mode': 'ai', 'status': 'open'},
      'walk': {'id': 'w1', 'path': '/secret/invoices/new', 'steps': []},
    }));
    await type(tester, 'show me');
    await tapSend(tester);
    expect(find.text('Here you go'), findsOneWidget);
    expect(find.text('The step-by-step guide for this works in the web app.'), findsOneWidget);
    expect(find.textContaining('/secret'), findsNothing);
  });

  testWidgets('talk to a person hides the action; the reply comes under the line that announced it', (tester) async {
    final gate = Completer<void>();
    final srv = await pumpChat(tester, FakeSupportClient()..list = [aTicket()]);
    srv.humanGate = gate.future;
    const handedOff = 'A person from the support team will answer here.';
    srv.human = aTicket(mode: 'live', status: 'escalated', messages: [msg('m1', 'system', content: handedOff)]);
    await openT1(tester);
    expect(find.text(handedOff), findsNothing);
    final talk = find.widgetWithText(TextButton, 'Talk to a person');
    expect(tester.widget<TextButton>(talk).onPressed, isNotNull);

    await tester.tap(talk);
    await tester.pump();
    expect(tester.widget<TextButton>(talk).onPressed, isNull); // in flight
    await tester.tap(talk, warnIfMissed: false);
    await tester.pump();

    gate.complete();
    await tester.pumpAndSettle();
    expect(srv.calls.where((s) => s == 'human T1'), hasLength(1));
    expect(find.text('Talk to a person'), findsNothing);
    expect(find.text(handedOff), findsOneWidget);

    srv.streams.single.add(MessageEvent(msg('m2', 'agent', content: 'Hi, Sam here', minute: 1)));
    await tester.pumpAndSettle();
    expect(find.text(handedOff), findsOneWidget);
    expect(tester.getTopLeft(find.text('Hi, Sam here')).dy, greaterThan(tester.getBottomLeft(find.text(handedOff)).dy));
  });

  testWidgets('ticks: one when sent, two when delivered, blue when seen', (tester) async {
    final srv = FakeSupportClient()
      ..list = [aTicket()]
      ..stored = aTicket(mode: 'live', messages: [msg('m1', 'user')], receipts: const SupportReceipts());
    await pumpChat(tester, srv);
    await openT1(tester);
    Icon tick() => tester.widget<Icon>(find.byWidgetPredicate((w) => w is Icon && w.size == 16));
    expect((tick().icon, tick().semanticLabel), (Icons.done, 'Sent'));

    srv.streams.single.add(ReceiptsEvent(SupportReceipts(staffDeliveredAt: t0)));
    await tester.pumpAndSettle();
    expect((tick().icon, tick().semanticLabel), (Icons.done_all, 'Delivered'));
    final grey = tick().color;

    srv.streams.single.add(ReceiptsEvent(SupportReceipts(staffDeliveredAt: t0, staffReadAt: t0)));
    await tester.pumpAndSettle();
    expect((tick().icon, tick().semanticLabel), (Icons.done_all, 'Seen'));
    expect(tick().color, isNot(grey));
  });

  testWidgets('a reply is seen only while the thread is open in front', (tester) async {
    addTearDown(() => tester.binding.handleAppLifecycleStateChanged(AppLifecycleState.resumed));
    final srv = FakeSupportClient()
      ..list = [aTicket()]
      ..stored = aTicket(mode: 'live', receipts: const SupportReceipts());
    await pumpChat(tester, srv);
    await openT1(tester);
    tester.binding.handleAppLifecycleStateChanged(AppLifecycleState.inactive);
    srv.streams.single.add(MessageEvent(msg('m1', 'agent')));
    await tester.pumpAndSettle();
    expect(srv.calls.last, 'delivered T1 m1');
    tester.binding.handleAppLifecycleStateChanged(AppLifecycleState.resumed);
    await tester.pumpAndSettle();
    expect(srv.calls.last, 'read T1 m1');
  });

  testWidgets('resolved ticket shows resolved line', (tester) async {
    final srv = FakeSupportClient()
      ..list = [aTicket(status: 'resolved')]
      ..stored = aTicket(status: 'resolved');
    await pumpChat(tester, srv);
    await openT1(tester);
    expect(find.text('This conversation is resolved.'), findsOneWidget);
  });

  testWidgets('reconnecting shows only after the connection was known', (tester) async {
    final srv = await pumpChat(tester, FakeSupportClient()..list = [aTicket()]);
    await openT1(tester);
    expect(find.text('Reconnecting...'), findsNothing); // not connected yet, but no event either
    srv.streams.single.add(const ConnectionEvent(true));
    await tester.pumpAndSettle();
    expect(find.text('Reconnecting...'), findsNothing);
    srv.streams.single.add(const ConnectionEvent(false));
    await tester.pumpAndSettle();
    expect(find.text('Reconnecting...'), findsOneWidget);
    srv.streams.single.add(const ConnectionEvent(true));
    await tester.pumpAndSettle();
    expect(find.text('Reconnecting...'), findsNothing);
  });

  testWidgets('no reconnecting hint after the stream ends', (tester) async {
    final srv = await pumpChat(tester, FakeSupportClient()..list = [aTicket()]);
    await openT1(tester);
    srv.streams.single.add(const ConnectionEvent(true));
    await tester.pumpAndSettle();
    srv.streams.single.addError(GoLaravelHttpError(401, 'unauthorized'));
    unawaited(srv.streams.single.close());
    await tester.pumpAndSettle();
    expect(find.text('Reconnecting...'), findsNothing);
    expect(find.text('Something went wrong. Please try again.'), findsOneWidget);
  });

  testWidgets('failed start offers retry', (tester) async {
    final srv = FakeSupportClient()..configErrors.add(GoLaravelNetworkError('down'));
    await pumpChat(tester, srv);
    expect(find.text('Something went wrong. Please try again.'), findsOneWidget);
    expect(find.text('Retry'), findsOneWidget);

    await tester.tap(find.text('New conversation'));
    await tester.pumpAndSettle();
    expect(tester.widget<TextField>(find.byType(TextField)).enabled, isFalse);
    expect(find.text('Something went wrong. Please try again.'), findsOneWidget); // not cleared
    await tester.tap(find.text('Retry'));
    await tester.pumpAndSettle();
    expect(srv.calls, ['config', 'config', 'tickets']);
    expect(tester.widget<TextField>(find.byType(TextField)).enabled, isTrue);
    expect(find.text('Something went wrong. Please try again.'), findsNothing);
    expect(find.text('Retry'), findsNothing);
  });

  testWidgets('thread opens at the newest message', (tester) async {
    final srv = FakeSupportClient()
      ..list = [aTicket()]
      ..stored = aTicket(messages: [for (var i = 0; i < 40; i++) msg('m$i', i.isEven ? 'user' : 'ai', minute: i)]);
    await pumpChat(tester, srv);
    await openT1(tester);
    expect(find.text('text m39'), findsOneWidget);
    expect(find.text('text m0'), findsNothing); // far above, not built

    srv.streams.single.add(MessageEvent(msg('m40', 'ai', minute: 40)));
    await tester.pumpAndSettle();
    expect(find.text('text m40'), findsOneWidget);
  });

  testWidgets('a server refusal for length shows the limit', (tester) async {
    final srv = await pumpChat(tester, FakeSupportClient()..list = [aTicket()]);
    await openT1(tester);
    srv.answers.add(GoLaravelHttpError(422, 'message_too_long'));
    await type(tester, 'hello');
    await tapSend(tester);
    expect(find.text('Not sent'), findsOneWidget);
    expect(find.text('This message is too long. The limit is 4000 characters.'), findsOneWidget);
  });

  testWidgets('staff messages carry the sender name', (tester) async {
    final staff = SupportMessage(
      id: 'm1',
      ticketId: 'T1',
      senderType: 'agent',
      senderName: 'Nimal',
      content: 'On it',
      createdAt: t0,
    );
    final srv = FakeSupportClient()
      ..list = [aTicket()]
      ..stored = aTicket(mode: 'live', messages: [staff, msg('m2', 'system', content: 'Escalated', minute: 1)]);
    await pumpChat(tester, srv);
    await openT1(tester);
    expect(find.text('Support team · Nimal'), findsOneWidget);
    expect(find.text('Escalated'), findsOneWidget);
  });

  testWidgets('uses a given controller and leaves it undisposed', (tester) async {
    final srv = FakeSupportClient()..list = [aTicket()];
    final c = SupportChatController(client: srv, language: 'de');
    await tester.pumpWidget(MaterialApp(
      home: SupportChat(
        client: srv,
        controller: c,
        language: 'de',
        recorder: FakeVoiceRecorder(),
        player: FakeVoicePlayer(),
      ),
    ));
    await tester.pumpAndSettle();
    expect(srv.calls, ['config', 'tickets']); // started for us
    expect(find.text('Unterhaltungen'), findsOneWidget);
    await tester.pumpWidget(const SizedBox());
    c.addListener(() {}); // throws if disposed
    c.dispose();
  });

  test('every language has every key', () {
    expect(supportLanguages, ['en', 'si', 'ta', 'ar', 'es', 'de']);
    final keys = supportTexts['en']!.keys.toSet();
    expect(keys, containsAll(['title', 'send', 'human', 'too_long', 'walk_web', 'voice_unavailable']));
    for (final lang in supportLanguages) {
      final texts = supportTexts[lang]!;
      expect(texts.keys.toSet(), keys, reason: lang);
      for (final k in keys) {
        expect(texts[k], isNotEmpty, reason: '$lang.$k');
      }
      expect(texts['too_long'], contains('{max}'), reason: lang);
      expect(texts['rate_limited'], contains('{seconds}'), reason: lang);
      expect(texts['offline'], contains(texts['retry']!), reason: lang); // names the button
    }
    expect(supportTexts.keys.toSet(), supportLanguages.toSet());
  });

  test('supportText falls back to English; statuses; only Arabic is rtl', () {
    expect(supportText('de', 'send'), 'Senden');
    expect(supportText('fr', 'send'), 'Send');
    expect(supportText('en', 'walk_web'), 'The step-by-step guide for this works in the web app.');
    expect(isRtlLanguage('ar'), isTrue);
    expect(supportStatus('de', 'resolved'), 'Gelöst');
    expect(supportStatus('en', 'escalated'), 'Escalated');
    expect(supportStatus('ar', 'archived'), 'archived'); // unknown: as sent
    expect(supportLanguages.where(isRtlLanguage), ['ar']);
  });
}

/// Answers config only when [gate] completes.
class _SlowConfigClient extends FakeSupportClient {
  _SlowConfigClient(this.gate);
  final Future<void> gate;

  @override
  Future<SupportConfig> config() async {
    await gate;
    return super.config();
  }
}
