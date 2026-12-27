// Answers as they are written: the client's stream, the controller's turn,
// and what the chat shows of it.
import 'dart:async';
import 'dart:convert';

import 'package:fake_async/fake_async.dart';
// Flutter 3.47 deprecates this library for package:material_ui; it stays
// until the package's Flutter floor (3.22) can use the replacement.
// ignore: deprecated_member_use
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:golaravel/golaravel.dart';
import 'package:golaravel/src/support/chat_answer.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';

import 'support/fake_support_client.dart';
import 'support/fake_voice.dart';

const lookUp = SupportStep('find_screen', 'Looking for the right screen');

SupportStored stored(SupportMessage m, {String ticket = 'T1'}) =>
    SupportStored(message: m, ticketId: ticket, mode: 'ai', status: 'open');

Future<SupportChatController> opened(FakeSupportClient srv) async {
  final c = SupportChatController(client: srv);
  await c.start();
  await c.open('T1');
  return c;
}

void main() {
  group('client', () {
    SupportClient over(Stream<List<int>> Function() body,
            {String type = 'text/event-stream', int status = 200, Duration timeout = const Duration(seconds: 30)}) =>
        SupportClient(
          baseUrl: Uri.parse('https://api.test/support'),
          timeout: timeout,
          client: MockClient.streaming((req, _) async {
            expect(req.headers['Accept'], 'text/event-stream');
            return http.StreamedResponse(body(), status, headers: {'content-type': type});
          }),
        );
    String event(String name, Object data) => 'event: $name\ndata: ${jsonEncode(data)}\n\n';
    final question = {'id': 'm1', 'sender_type': 'user', 'content': 'hi', 'created_at': '2026-12-14T10:00:00Z'};
    final reply = {'id': 'm2', 'sender_type': 'ai', 'content': 'Hello', 'created_at': '2026-12-14T10:00:01Z'};
    final ticket = {'id': 'T1', 'mode': 'ai', 'status': 'open'};
    final state = {'mode': 'ai', 'status': 'open'}; // a send answers with no ID

    test('reports each event, then answers', () async {
      final got = <SupportProgress>[];
      final r = await over(() => Stream.value(utf8.encode([
            event('message', {'message': question, 'ticket': ticket}),
            event('step', {'kind': 'thinking', 'label': 'Thinking'}),
            ': still here\n\n',
            event('text', {'text': 'Not this'}),
            event('clear', {}),
            event('something_new', {'a': 1}),
            event('text', {'text': 'Hello'}),
            event('done', {'message': question, 'reply': reply, 'ticket': state}),
          ].join()))).sendMessage('T1', 'hi', onProgress: got.add);
      expect(got.map((p) => p.runtimeType),
          [SupportStored, SupportStep, SupportText, SupportTextCleared, SupportText]);
      expect((got.first as SupportStored).ticketId, 'T1');
      expect(r.reply!.content, 'Hello');
    });

    test('a server that does not stream answers as before', () async {
      final got = <SupportProgress>[];
      final r = await over(
              () => Stream.value(utf8.encode(jsonEncode({'message': question, 'reply': reply, 'ticket': state}))),
              type: 'application/json')
          .sendMessage('T1', 'hi', onProgress: got.add);
      expect(got, isEmpty);
      expect(r.reply!.content, 'Hello');
    });

    test('a refusal, an error event and a cut connection are told apart', () async {
      await expectLater(
          over(() => Stream.value(utf8.encode('{"error":"message_too_long"}')), type: 'application/json', status: 422)
              .sendMessage('T1', 'hi', onProgress: (_) {}),
          throwsA(isA<GoLaravelHttpError>().having((e) => e.code, 'code', 'message_too_long')));
      await expectLater(
          over(() => Stream.value(utf8.encode(event('error', {'error': 'server_error'}))))
              .sendMessage('T1', 'hi', onProgress: (_) {}),
          throwsA(isA<GoLaravelHttpError>().having((e) => e.code, 'code', 'server_error')));
      await expectLater(
          over(() => Stream.value(utf8.encode(event('text', {'text': 'Hel'}))))
              .sendMessage('T1', 'hi', onProgress: (_) {}),
          throwsA(isA<GoLaravelNetworkError>()));
    });

    test('the timeout is for each silence, not for the whole answer', () {
      fakeAsync((async) {
        final body = StreamController<List<int>>();
        SendResult? r;
        Object? err;
        over(() => body.stream).sendMessage('T1', 'hi', onProgress: (_) {}).then((v) {
          r = v;
        }, onError: (Object e) {
          err = e;
        });
        for (var i = 0; i < 6; i++) {
          async.elapse(const Duration(seconds: 15));
          body.add(utf8.encode(': still here\n\n'));
        }
        body.add(utf8.encode(event('done', {'message': question, 'reply': reply, 'ticket': state})));
        async.flushMicrotasks();
        expect((r?.reply?.content, err), ('Hello', null));
      });
    });

    test('a silent connection counts as cut', () async {
      await expectLater(
          over(() => StreamController<List<int>>().stream, timeout: const Duration(milliseconds: 20))
              .sendMessage('T1', 'hi', onProgress: (_) {}),
          throwsA(isA<GoLaravelNetworkError>()));
    });
  });

  group('controller', () {
    test('a turn shows its steps, then its text; the stored answer keeps the steps', () async {
      final srv = FakeSupportClient();
      final c = await opened(srv);
      final answer = Completer<SendResult>();
      srv.answers.add(answer.future);
      final f = c.send('hi');
      expect(c.turn!.steps.single.label, 'Thinking'); // at once, before the server says so
      await settle();
      final question = msg('m1', 'user', content: 'hi');
      srv.progress!(stored(question));
      srv.progress!(const SupportStep('thinking', 'Thinking'));
      srv.progress!(lookUp);
      expect(c.turn!.steps.map((s) => s.kind), ['thinking', 'find_screen']);
      expect(c.thread.single.key, 'm1');
      srv.progress!(const SupportText('Let me'));
      srv.progress!(const SupportTextCleared());
      expect(c.turn!.text, '');
      srv.progress!(const SupportText('Open '));
      srv.progress!(const SupportText('it'));
      expect(c.turn!.text, 'Open it');

      // The live updates may bring the stored answer first.
      final reply = msg('m2', 'ai', content: 'Open it', minute: 1);
      srv.streams.single.add(MessageEvent(reply));
      await settle();
      expect(c.turn!.answered, isTrue);
      srv.progress!(const SupportText('late'));
      answer.complete(sent(question, reply: reply));
      await f;
      expect(c.turn, isNull);
      expect([for (final e in c.thread) e.key], ['m1', 'm2']);
      expect(c.thread.last.work!.steps, hasLength(2));

      srv.streams.single.add(ResyncEvent(aTicket(messages: [question, reply])));
      await settle();
      expect(c.thread.last.work, isNotNull);
    });

    test('no turn shows while a person answers', () async {
      final srv = FakeSupportClient()..stored = aTicket(mode: 'live');
      final c = await opened(srv);
      srv.answers.add(sent(msg('m1', 'user', content: 'hi')));
      final f = c.send('hi');
      expect(c.turn, isNull);
      await f;
      expect(c.unanswered, isNull);
    });

    test('stop waits until the question is stored', () async {
      final srv = FakeSupportClient();
      final c = await opened(srv);
      final answer = Completer<SendResult>();
      srv.answers.add(answer.future);
      final f = c.send('hi');
      await settle();
      await c.stop();
      expect(c.turn!.stopping, isTrue);
      expect(srv.calls, isNot(contains('stop T1')));
      final question = msg('m1', 'user', content: 'hi');
      srv.progress!(stored(question));
      await settle();
      expect(srv.calls, contains('stop T1'));
      expect(srv.aborted, isFalse); // the server says how it ended
      answer.complete(sent(question, reply: msg('m2', 'ai', minute: 1)));
      await f;
      expect(c.thread, hasLength(2));
      expect(c.turn, isNull);
    });

    test('an answer the server cannot stop is left; its own copy replaces what was there', () async {
      final srv = FakeSupportClient()..stops = false;
      final c = await opened(srv);
      final answer = Completer<SendResult>();
      srv.answers.add(answer.future);
      unawaited(c.send('hi'));
      await settle();
      final question = msg('m1', 'user', content: 'hi');
      srv.progress!(stored(question));
      srv.progress!(const SupportText('Half an ans'));
      await c.stop();
      await settle();
      expect(srv.aborted, isTrue);
      expect(c.turn, isNull);
      expect([for (final e in c.thread) e.message!.content], ['hi', 'Half an ans', 'You stopped this answer.']);
      answer.completeError(GoLaravelNetworkError('aborted'));
      await settle();
      expect(c.unanswered, isNull);

      // A poll before the answer is stored keeps them.
      srv.streams.single.add(ResyncEvent(aTicket(messages: [question])));
      await settle();
      expect(c.thread, hasLength(3));
      srv.streams.single.add(MessageEvent(msg('m2', 'ai', content: 'Half an answer', minute: 1)));
      await settle();
      expect([for (final e in c.thread) e.message!.content], ['hi', 'Half an answer']);
    });

    test('a cut connection waits for the answer the server finishes', () async {
      final srv = FakeSupportClient();
      final c = await opened(srv);
      final question = msg('m1', 'user', content: 'hi');
      final answer = Completer<SendResult>();
      srv.answers.add(answer.future);
      final f = c.send('hi');
      await settle();
      srv.progress!(stored(question));
      srv.progress!(const SupportText('Ope'));
      srv.stored = aTicket(messages: [question]);
      answer.completeError(GoLaravelNetworkError('cut'));
      await f;
      expect(c.turn, isNotNull);
      expect(c.turn!.text, '');
      expect(c.thread.single.state, EntryState.sent);
      srv.streams.single.add(MessageEvent(msg('m2', 'ai', minute: 1)));
      await settle();
      expect(c.turn, isNull);
      expect(c.unanswered, isNull);
      c.dispose();
    });

    test('an answer that never comes can be asked for again', () {
      fakeAsync((async) {
        final srv = FakeSupportClient();
        final c = SupportChatController(client: srv);
        c.start().then((_) => c.open('T1'));
        async.flushMicrotasks();
        final question = msg('m1', 'user', content: 'hi');
        final answer = Completer<SendResult>();
        srv.answers.add(answer.future);
        c.send('hi');
        async.flushMicrotasks();
        srv.progress!(stored(question));
        srv.stored = aTicket(messages: [question]);
        answer.completeError(GoLaravelNetworkError('cut'));
        async.elapse(const Duration(seconds: 119));
        expect(c.turn, isNotNull);
        async.elapse(const Duration(seconds: 2));
        expect(c.turn, isNull);
        expect(c.unanswered!.id, 'm1');
        expect(c.unansweredError, isA<GoLaravelNetworkError>());

        // Asked again: first looked for, then sent once more.
        srv.answers.add(sent(msg('m3', 'user', content: 'hi', minute: 3), reply: msg('m4', 'ai', minute: 4)));
        c.askAgain();
        async.flushMicrotasks();
        expect(srv.calls.where((s) => s == 'send T1 hi'), hasLength(2));
        expect(c.unanswered, isNull);
        expect([for (final e in c.thread) e.key], ['m3', 'm4']);
        c.dispose();
      });
    });

    test('asking again finds the answer that came meanwhile', () async {
      final srv = FakeSupportClient();
      final c = await opened(srv);
      final question = msg('m1', 'user', content: 'hi');
      final answer = Completer<SendResult>();
      srv.answers.add(answer.future);
      final f = c.send('hi');
      await settle();
      srv.progress!(stored(question));
      answer.completeError(GoLaravelHttpError(500, 'server_error'));
      await f;
      expect(c.unanswered!.id, 'm1');
      srv.stored = aTicket(messages: [question, msg('m2', 'ai', minute: 1)]);
      await c.askAgain();
      expect(srv.calls.where((s) => s == 'send T1 hi'), hasLength(1));
      expect([for (final e in c.thread) e.key], ['m1', 'm2']);
      expect(c.turn, isNull);
    });

    test('the first message of a new ticket survives a cut connection', () async {
      final srv = FakeSupportClient();
      final c = SupportChatController(client: srv);
      await c.start();
      final question = msg('m1', 'user', content: 'hi');
      final answer = Completer<SendResult>();
      srv.answers.add(answer.future);
      final f = c.send('hi');
      await settle();
      srv.progress!(stored(question));
      srv.stored = aTicket(messages: [question, msg('m2', 'ai', minute: 1)]);
      answer.completeError(GoLaravelNetworkError('cut'));
      await f;
      expect(c.current!.id, 'T1');
      expect([for (final e in c.thread) e.key], ['m1', 'm2']);
      expect(c.turn, isNull);
      expect(srv.streams, hasLength(1));
    });

    test('opening a ticket whose question was just sent waits for its answer', () async {
      final now = DateTime.now();
      final srv = FakeSupportClient()
        ..stored = aTicket(messages: [
          SupportMessage(
              id: 'm1', ticketId: 'T1', senderType: 'user', senderName: 'Ann', content: 'hi', createdAt: now)
        ]);
      final c = await opened(srv);
      expect(c.turn, isNotNull);
      c.newConversation();
      expect(c.turn, isNull);
      c.dispose();
    });

    test('recent is the newest conversation of the last hours, or one with a person', () async {
      SupportTicket t(String id, Duration ago, {String mode = 'ai', String status = 'open'}) => SupportTicket(
          id: id, subject: id, mode: mode, status: status, createdAt: t0, updatedAt: DateTime.now().subtract(ago));
      final srv = FakeSupportClient();
      final c = SupportChatController(client: srv);
      Future<String?> recent(List<SupportTicket> list) async {
        srv.list = list;
        await c.loadTickets();
        return c.recent?.id;
      }

      const h = Duration(hours: 1), d = Duration(days: 1);
      expect(await recent([]), isNull);
      expect(await recent([t('old', d)]), isNull);
      expect(await recent([t('a', h * 5), t('b', h * 2), t('c', h, status: 'closed')]), 'b');
      expect(await recent([t('live', d * 3, mode: 'live')]), 'live');
      expect(await recent([t('live', d * 3, mode: 'live', status: 'resolved')]), isNull);
    });
  });

  group('answer text', () {
    List<String> blocks(String s) =>
        [for (final b in answerBlocks(s)) '${b.gap ? '| ' : ''}${b.marker == null ? '' : '${b.marker} '}${b.text}'];

    test('paragraphs, lists and headings', () {
      expect(blocks('One\ntwo\n\nThree\n- a\n- b\n  more\n1. x\n2) y\n# Head\nafter'), [
        '| One\ntwo',
        '| Three',
        '| • a',
        '• b\nmore',
        '| 1. x',
        '2. y',
        '| **Head**',
        '| after',
      ]);
    });

    test('bold, whole or half written', () {
      expect(boldSpans('Open **Who owes** now').map((s) => (s as TextSpan).text), ['Open ', 'Who owes', ' now']);
      expect(boldSpans('2 ** 3 ** 4').map((s) => (s as TextSpan).text), ['2 ** 3 ** 4']);
      expect(withoutOpenBold('Open **Who ow'), 'Open Who ow');
      expect(withoutOpenBold('Open **Who owes*'), 'Open Who owes');
      expect(withoutOpenBold('**a**\nb **c**'), '**a**\nb **c**');
    });

    test('direction is that of the first letter', () {
      expect(directionOf('123 abc'), TextDirection.ltr);
      expect(directionOf('- مرحبا abc'), TextDirection.rtl);
      expect(directionOf('123'), isNull);
      expect(directionOf('ஆதரவு'), TextDirection.ltr);
    });
  });

  group('chat', () {
    Future<void> pump(WidgetTester tester, FakeSupportClient srv, {SupportChat? chat}) async {
      await tester.pumpWidget(MaterialApp(
        home: Scaffold(
          body: chat ??
              SupportChat(client: srv, recorder: FakeVoiceRecorder(isSupported: false), player: FakeVoicePlayer()),
        ),
      ));
      await tester.pumpAndSettle();
    }

    testWidgets('greets, and a suggestion is one tap', (tester) async {
      var closed = 0, resized = 0;
      final srv = FakeSupportClient();
      await pump(tester, srv,
          chat: SupportChat(
            client: srv,
            recorder: FakeVoiceRecorder(isSupported: false),
            player: FakeVoicePlayer(),
            title: 'Help',
            hello: 'Hello there',
            intro: 'Ask me',
            suggestions: const [SupportSuggestion('Who owes money?', icon: Icons.search)],
            onClose: () => closed++,
            onResize: () => resized++,
          ));
      for (final s in ['Help', 'Hello there', 'Ask me']) {
        expect(find.text(s), findsOneWidget, reason: s);
      }
      await tester.tap(find.byTooltip('Close'));
      await tester.tap(find.byTooltip('Make bigger'));
      expect((closed, resized), (1, 1));
      srv.answers.add(SendResult(
          mode: 'ai',
          status: 'open',
          ticket: aTicket(
              messages: [msg('m1', 'user', content: 'Who owes money?'), msg('m2', 'ai', content: 'These', minute: 1)])));
      await tester.tap(find.text('Who owes money?'));
      await tester.pumpAndSettle();
      expect(srv.calls, contains('create Who owes money? en'));
      expect(find.text('These'), findsOneWidget);
      expect(find.text('Hello there'), findsNothing);
    });

    testWidgets('shows the steps, the text as it comes, a stop button, then what it did', (tester) async {
      final srv = FakeSupportClient()..list = [aTicket()];
      await pump(tester, srv);
      await openT1(tester);
      final answer = Completer<SendResult>();
      srv.answers.add(answer.future);
      await tester.enterText(find.byType(TextField), 'who owes?');
      await tester.pump();
      await tester.tap(sendButton);
      await tester.pump();
      expect(find.text('Thinking'), findsOneWidget);
      expect(find.byTooltip('Stop'), findsOneWidget);
      final question = msg('m1', 'user', content: 'who owes?');
      srv.progress!(stored(question));
      srv.progress!(lookUp);
      await tester.pump();
      expect(find.text('Looking for the right screen'), findsOneWidget);
      expect(find.byIcon(Icons.check_rounded), findsOneWidget); // thinking is done

      // The user can write on, but Enter keeps the text.
      await tester.enterText(find.byType(TextField), 'next');
      await tester.sendKeyEvent(LogicalKeyboardKey.enter);
      await tester.pump();
      expect(find.text('next'), findsOneWidget);
      expect(srv.calls.where((s) => s.startsWith('send')), hasLength(1));

      srv.progress!(const SupportText('Open **Who ow'));
      await tester.pump();
      expect(find.textContaining('Open Who ow'), findsOneWidget);
      expect(find.textContaining('**'), findsNothing);
      expect(find.text('Worked for 1 second, 2 steps'), findsOneWidget);

      await tester.tap(find.byTooltip('Stop'));
      await tester.pump();
      expect(srv.calls, contains('stop T1'));
      answer.complete(sent(question, reply: msg('m2', 'ai', content: 'Open **Who owes**', minute: 1)));
      await tester.pumpAndSettle();
      expect(find.text('Open Who owes'), findsOneWidget);
      expect(find.byTooltip('Send'), findsOneWidget);

      expect(find.text('Looking for the right screen'), findsNothing);
      await tester.tap(find.text('Worked for 1 second, 2 steps'));
      await tester.pumpAndSettle();
      expect(find.text('Looking for the right screen'), findsOneWidget);
    });

    testWidgets('an answer can be copied and asked again', (tester) async {
      final srv = FakeSupportClient()
        ..list = [aTicket()]
        ..stored = aTicket(
            messages: [msg('m1', 'user', content: 'who?'), msg('m2', 'ai', content: 'You **do**', minute: 1)]);
      Object? copied;
      tester.binding.defaultBinaryMessenger.setMockMethodCallHandler(SystemChannels.platform, (call) async {
        if (call.method == 'Clipboard.setData') copied = (call.arguments as Map)['text'];
        return null;
      });
      addTearDown(
          () => tester.binding.defaultBinaryMessenger.setMockMethodCallHandler(SystemChannels.platform, null));
      await pump(tester, srv);
      await openT1(tester);
      await tester.tap(find.byTooltip('Copy'));
      await tester.pump();
      expect(copied, 'You **do**');
      expect(find.byTooltip('Copied'), findsOneWidget);
      await tester.pump(const Duration(seconds: 3));
      srv.answers.add(sent(msg('m3', 'user', content: 'who?', minute: 2), reply: msg('m4', 'ai', minute: 3)));
      await tester.tap(find.byTooltip('Ask again'));
      await tester.pumpAndSettle();
      expect(srv.calls, contains('send T1 who?'));
      expect(find.byTooltip('Copy'), findsNWidgets(2));
      expect(find.byTooltip('Ask again'), findsOneWidget); // on the last one
    });

    testWidgets('a lost answer says so and offers another try', (tester) async {
      final srv = FakeSupportClient()..list = [aTicket()];
      await pump(tester, srv);
      await openT1(tester);
      final answer = Completer<SendResult>();
      srv.answers.add(answer.future);
      await tester.enterText(find.byType(TextField), 'hi');
      await tester.pump();
      await tester.tap(sendButton);
      await tester.pump();
      final question = msg('m1', 'user', content: 'hi');
      srv.progress!(stored(question));
      srv.stored = aTicket(messages: [question]);
      answer.completeError(GoLaravelHttpError(500, 'server_error'));
      await tester.pumpAndSettle();
      expect(find.text('The answer didn’t arrive'), findsOneWidget);
      srv.answers.add(sent(msg('m3', 'user', content: 'hi', minute: 2), reply: msg('m4', 'ai', content: 'Yes', minute: 3)));
      await tester.tap(find.text('Try again'));
      await tester.pumpAndSettle();
      expect(find.text('The answer didn’t arrive'), findsNothing);
      expect(find.text('Yes'), findsOneWidget);
      expect(find.text('hi'), findsOneWidget);
    });

    testWidgets('what is read stays in place while the answer grows; a button goes to the end', (tester) async {
      final srv = FakeSupportClient()
        ..list = [aTicket()]
        ..stored = aTicket(messages: [
          for (var i = 0; i < 30; i++) msg('m$i', i.isEven ? 'user' : 'ai', content: 'line $i', minute: i),
        ]);
      await pump(tester, srv);
      await openT1(tester);
      final answer = Completer<SendResult>();
      srv.answers.add(answer.future);
      await tester.enterText(find.byType(TextField), 'more');
      await tester.pump();
      await tester.tap(sendButton);
      await tester.pump();
      srv.progress!(stored(msg('q', 'user', content: 'more', minute: 40)));
      srv.progress!(const SupportText('A start'));
      await tester.pump();
      expect(find.textContaining('A start'), findsOneWidget);
      expect(find.byTooltip('Jump to the newest'), findsNothing);

      await tester.drag(find.byType(ListView), const Offset(0, 150));
      await tester.pump();
      await tester.pump(const Duration(seconds: 1));
      final before = tester.getTopLeft(find.text('line 28')).dy;
      srv.progress!(const SupportText('\n\nand more\n\nand more\n\nand more'));
      await tester.pump();
      expect(tester.getTopLeft(find.text('line 28')).dy, moreOrLessEquals(before, epsilon: 0.5));

      await tester.tap(find.byTooltip('Jump to the newest'));
      await tester.pump();
      await tester.pump();
      srv.progress!(const SupportText('\n\nthe end'));
      await tester.pump();
      expect(tester.getBottomLeft(find.textContaining('the end')).dy,
          lessThan(tester.getTopLeft(find.byType(TextField)).dy));
      answer.complete(sent(msg('q', 'user', content: 'more', minute: 40), reply: msg('r', 'ai', minute: 41)));
      await tester.pumpAndSettle();
    });

    testWidgets('goes on with a conversation of the last hours', (tester) async {
      final now = DateTime.now();
      final srv = FakeSupportClient()
        ..list = [
          SupportTicket(id: 'T1', subject: 'Printer jams', mode: 'ai', status: 'open', createdAt: now, updatedAt: now)
        ]
        ..stored = aTicket(messages: [msg('m1', 'user', content: 'It jams'), msg('m2', 'ai', minute: 1)]);
      await pump(tester, srv);
      expect(find.text('It jams'), findsOneWidget);
    });

    testWidgets('fits a narrow phone in every language, with large text', (tester) async {
      tester.view.physicalSize = const Size(320, 560);
      tester.view.devicePixelRatio = 1;
      addTearDown(tester.view.reset);
      for (final lang in supportLanguages) {
        await tester.pumpWidget(const SizedBox());
        final srv = FakeSupportClient()
          ..list = [aTicket()]
          ..stored = aTicket(messages: [
            msg('m1', 'user', content: 'x' * 90),
            msg('m2', 'ai', content: '- one\n- two', minute: 1),
            msg('m3', 'system', content: 'A person will answer here soon enough', minute: 2),
          ]);
        await pump(tester, srv,
            chat: SupportChat(
              client: srv,
              language: lang,
              recorder: FakeVoiceRecorder(),
              player: FakeVoicePlayer(),
              onClose: () {},
              onResize: () {},
            ));
        await openT1(tester, lang: lang);
        expect(find.text('two'), findsOneWidget, reason: lang);
      }
    });
  });
}
