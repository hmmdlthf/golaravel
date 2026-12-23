// The assistant's questions with answers to tap, the user's requests, and
// Enter and Shift+Enter in the composer.
import 'dart:convert';

import 'package:flutter/foundation.dart';
// Flutter 3.47 deprecates this library for package:material_ui; it stays
// until the package's Flutter floor (3.22) can use the replacement.
// ignore: deprecated_member_use
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:golaravel/golaravel.dart';
import 'package:golaravel/src/support/texts.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';

import 'support/fake_support_client.dart';
import 'support/fake_voice.dart';

const withRequests = SupportConfig(
  maxMessageLen: 4000,
  maxRecordingBytes: 1000,
  maxRecordingSeconds: 60,
  voice: false,
  requests: true,
);

SupportMessage asking(List<SupportQuestion> questions, {String intro = 'A few questions.'}) => SupportMessage(
      id: 'm2',
      ticketId: 'T1',
      senderType: 'ai',
      senderName: 'AI Assistant',
      content: '$intro\n\n1. Which widget?\n☐ Sales\n☐ Stock',
      intro: intro,
      questions: questions,
      createdAt: t0.add(const Duration(minutes: 1)),
    );

const which = SupportQuestion(text: 'Which widget?', options: ['Sales', 'Stock'], multiple: true);
const who = SupportQuestion(text: 'Who sees it?', options: ['Owners', 'Cashiers']);
const more = SupportQuestion(text: 'Anything else?');

Future<FakeSupportClient> pump(WidgetTester tester, FakeSupportClient srv, {String language = 'en'}) async {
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

/// Opens ticket T1, whose last message asks [questions].
Future<FakeSupportClient> pumpQuestions(WidgetTester tester, List<SupportQuestion> questions) async {
  final srv = FakeSupportClient()
    ..list = [aTicket()]
    ..stored = aTicket(messages: [msg('m1', 'user', content: 'More widgets'), asking(questions)]);
  await pump(tester, srv);
  await tester.tap(find.text('Printer jams'));
  await tester.pumpAndSettle();
  return srv;
}

Finder get composer => find.widgetWithText(TextField, 'Type your message');
Finder get ownAnswer => find.widgetWithText(TextField, 'Type your own answer');

Future<void> tap(WidgetTester tester, Finder f) async {
  await tester.ensureVisible(f);
  await tester.tap(f);
  await tester.pumpAndSettle();
}

SupportRequest request(String state, int step, {String? reason, String id = 'REQ-1'}) => SupportRequest(
      id: id,
      ticketId: 'T1',
      kind: 'feature',
      summary: 'Dark mode',
      state: state,
      step: step,
      steps: 5,
      reason: reason,
      createdAt: t0,
      updatedAt: t0,
    );

void main() {
  testWidgets('one question with one answer sends on tap', (tester) async {
    final srv = await pumpQuestions(tester, [who]);
    expect(find.text('A few questions.'), findsOneWidget);
    expect(find.text('Who sees it?'), findsOneWidget);
    expect(find.textContaining('Question 1'), findsNothing);
    srv.answers
        .add(sent(msg('m3', 'user', content: 'Owners', minute: 2), reply: msg('m4', 'ai', content: 'OK', minute: 3)));
    await tap(tester, find.text('Owners'));
    expect(srv.calls, contains('send T1 Owners'));
    expect(ownAnswer, findsNothing);
    expect(find.text('OK'), findsOneWidget);
    // Answered, the message shows its questions as text.
    expect(find.text('A few questions.\n\n1. Which widget?\n- Sales\n- Stock'), findsOneWidget);
  });

  testWidgets('several questions are asked one by one and sent together', (tester) async {
    final srv = await pumpQuestions(tester, [which, who, more]);
    expect(find.text('Question 1 of 3'), findsOneWidget);
    expect(find.text('Who sees it?'), findsNothing);
    expect(tester.widget<FilledButton>(find.widgetWithText(FilledButton, 'Next')).onPressed, isNull);
    await tap(tester, find.text('Stock'));
    await tap(tester, find.text('Sales'));
    await tester.enterText(ownAnswer, 'New customers');
    await tester.pump();
    await tap(tester, find.text('Next'));

    expect(find.text('Question 2 of 3'), findsOneWidget);
    await tap(tester, find.text('Cashiers')); // moves on by itself
    expect(find.text('Question 3 of 3'), findsOneWidget);
    await tap(tester, find.text('Back').last);
    await tap(tester, find.text('Owners')); // changes the answer
    srv.answers.add(sent(null));
    await tap(tester, find.text('Skip'));
    expect(
      srv.calls.last,
      'send T1 Which widget?\nSales, Stock, New customers\n\nWho sees it?\nOwners\n\nAnything else?\n(no answer)',
    );
  });

  testWidgets('a typed answer replaces the option', (tester) async {
    final srv = await pumpQuestions(tester, [who, more]);
    await tap(tester, find.text('Owners'));
    await tap(tester, find.text('Back').last);
    await tester.enterText(ownAnswer, 'Everyone');
    await tester.testTextInput.receiveAction(TextInputAction.next);
    await tester.pumpAndSettle();
    await tester.enterText(ownAnswer, 'No');
    srv.answers.add(sent(null));
    await tester.testTextInput.receiveAction(TextInputAction.send);
    await tester.pumpAndSettle();
    expect(srv.calls.last, 'send T1 Who sees it?\nEveryone\n\nAnything else?\nNo');
  });

  testWidgets('closing or skipping the questions sends nothing', (tester) async {
    final srv = await pumpQuestions(tester, [who]);
    await tap(tester, find.byTooltip('Close the questions'));
    expect(ownAnswer, findsNothing);
    expect(find.textContaining('1. Which widget?'), findsOneWidget); // as text again
    expect(composer, findsOneWidget);
    expect(srv.calls.where((c) => c.startsWith('send')), isEmpty);
  });

  testWidgets('a message typed in the composer closes the questions', (tester) async {
    final srv = await pumpQuestions(tester, [who]);
    srv.answers.add(sent(msg('m3', 'user', content: 'Never mind', minute: 2)));
    await tester.enterText(composer, 'Never mind');
    await tester.pump();
    await tap(tester, find.widgetWithText(FilledButton, 'Send').last);
    expect(srv.calls, contains('send T1 Never mind'));
    expect(ownAnswer, findsNothing);
  });

  testWidgets('no question card once a person answers', (tester) async {
    final srv = FakeSupportClient()
      ..list = [aTicket()]
      ..stored = aTicket(mode: 'live', messages: [
        asking([who])
      ]);
    await pump(tester, srv);
    await tester.tap(find.text('Printer jams'));
    await tester.pumpAndSettle();
    expect(ownAnswer, findsNothing);
  });

  group('Enter', () {
    for (final platform in [TargetPlatform.linux, TargetPlatform.android]) {
      testWidgets('sends and Shift+Enter starts a new line on ${platform.name}', (tester) async {
        debugDefaultTargetPlatformOverride = platform;
        try {
          final srv = await pump(tester, FakeSupportClient()..list = [aTicket()]);
          await tester.tap(find.text('Printer jams'));
          await tester.pumpAndSettle();
          final field = tester.widget<TextField>(composer);
          expect(
              field.textInputAction, platform == TargetPlatform.linux ? TextInputAction.newline : TextInputAction.send);
          await tester.enterText(composer, 'first');
          await tester.sendKeyDownEvent(LogicalKeyboardKey.shiftLeft);
          await tester.sendKeyEvent(LogicalKeyboardKey.enter);
          await tester.sendKeyUpEvent(LogicalKeyboardKey.shiftLeft);
          await tester.pump();
          expect(field.controller!.text, 'first\n');
          expect(field.controller!.selection.baseOffset, 6);
          expect(srv.calls.where((c) => c.startsWith('send')), isEmpty);

          await tester.enterText(composer, 'first\nsecond');
          srv.answers.add(sent(null));
          await tester.sendKeyEvent(LogicalKeyboardKey.enter);
          await tester.pumpAndSettle();
          expect(srv.calls.last, 'send T1 first\nsecond');
          expect(field.controller!.text, isEmpty);
        } finally {
          debugDefaultTargetPlatformOverride = null;
        }
      });
    }

    testWidgets('that ends a composition is left alone', (tester) async {
      final srv = await pump(tester, FakeSupportClient()..list = [aTicket()]);
      await tester.tap(find.text('Printer jams'));
      await tester.pumpAndSettle();
      await tester.showKeyboard(composer);
      tester.testTextInput.updateEditingValue(const TextEditingValue(
          text: 'にほ', selection: TextSelection.collapsed(offset: 2), composing: TextRange(start: 0, end: 2)));
      await tester.pump();
      await tester.sendKeyEvent(LogicalKeyboardKey.enter);
      expect(srv.calls.where((c) => c.startsWith('send')), isEmpty);
    });
  });

  group('requests', () {
    testWidgets('are not offered by a server that has none', (tester) async {
      await pump(tester, FakeSupportClient()..list = [aTicket()]);
      expect(find.text('Requests'), findsNothing);
      await tester.tap(find.text('Printer jams'));
      await tester.pumpAndSettle();
      expect(find.byTooltip('Requests'), findsNothing);
    });

    testWidgets('show how far each one is', (tester) async {
      final srv = await pump(
          tester,
          FakeSupportClient()
            ..cfg = withRequests
            ..list = [aTicket()]
            ..asked = [request('in_progress', 4), request('rejected', 2, reason: 'too niche', id: 'REQ-2')]);
      expect(srv.calls, isNot(contains('requests'))); // only when opened
      await tap(tester, find.text('Requests'));
      expect(srv.calls, contains('requests'));
      expect(find.text('Dark mode'), findsNWidgets(2));
      expect(find.text('In progress'), findsOneWidget);
      expect(find.text('Step 4 of 5'), findsOneWidget);
      expect(find.text('Declined'), findsOneWidget);
      expect(find.text('Reason: too niche'), findsOneWidget);

      await tap(tester, find.text('Dark mode').first);
      for (final s in ['Sent', 'With the developers', 'Planned', 'Done']) {
        expect(find.text(s), findsOneWidget, reason: s);
      }
      expect(find.byIcon(Icons.check_circle), findsNWidgets(3));
      expect(find.byIcon(Icons.radio_button_checked), findsOneWidget);
      await tap(tester, find.text('Open the conversation'));
      expect(srv.calls, contains('ticket T1'));

      // From a conversation, its button leads back to the requests.
      await tap(tester, find.byTooltip('Requests'));
      expect(find.text('Declined'), findsOneWidget);
      expect(srv.calls.where((c) => c == 'requests'), hasLength(2));
      await tap(tester, find.text('Conversations'));
      expect(find.text('Printer jams'), findsOneWidget);
    });

    testWidgets('empty and failed lists say so', (tester) async {
      final srv = await pump(
          tester,
          FakeSupportClient()
            ..cfg = withRequests
            ..requestsErrors.add(GoLaravelNetworkError('down')));
      await tap(tester, find.text('Requests'));
      expect(find.text('Something went wrong. Please try again.'), findsOneWidget);
      await tap(tester, find.text('Retry'));
      expect(find.textContaining('Nothing requested yet.'), findsOneWidget);
      expect(srv.calls.where((c) => c == 'requests'), hasLength(2));
    });

    testWidgets('fit a narrow screen in every language', (tester) async {
      tester.view.physicalSize = const Size(320, 560);
      tester.view.devicePixelRatio = 1;
      addTearDown(tester.view.reset);
      for (final lang in supportLanguages) {
        await tester.pumpWidget(const SizedBox());
        await pump(
            tester,
            FakeSupportClient()
              ..cfg = withRequests
              ..asked = [for (var i = 1; i <= 5; i++) request('accepted', i, id: 'REQ-$i')],
            language: lang);
        await tap(tester, find.text(supportText(lang, 'requests')));
        await tap(tester, find.text('Dark mode').first);
        expect(find.text(supportText(lang, 'step_5')), findsWidgets, reason: lang);
      }
    });
  });

  test('every text exists in every language', () {
    final keys = supportTexts['en']!.keys.toSet();
    for (final lang in supportLanguages) {
      expect(supportTexts[lang]!.keys.toSet(), keys, reason: lang);
    }
  });

  test('reads questions and requests from the server', () async {
    final client = SupportClient(
      baseUrl: Uri.parse('https://api.test/help'),
      client: MockClient((req) async {
        expect(req.url.path, '/help/requests');
        return http.Response(
            jsonEncode({
              'requests': [
                {
                  'id': 'REQ-1', 'ticket_id': 'T1', 'kind': 'bug', 'summary': 'Broken', 'state': 'rejected', //
                  'step': 2, 'steps': 5, 'reason': 'no', 'created_at': '2026-12-14T10:00:00Z',
                  'updated_at': '2026-12-14T11:00:00Z',
                },
              ],
            }),
            200,
            headers: {'content-type': 'application/json'});
      }),
    );
    final r = (await client.requests()).single;
    expect([r.id, r.isBug, r.isRejected, r.step, r.steps, r.reason], ['REQ-1', true, true, 2, 5, 'no']);

    final m = SupportMessage.fromJson({
      'id': 'm1', 'sender_type': 'ai', 'content': 'Hi.\n\n1. A?\n- x', 'created_at': '2026-12-14T10:00:00Z', //
      'intro': 'Hi.',
      'questions': [
        {
          'text': 'A?',
          'options': ['x'],
          'multiple': false
        },
        {'text': 'B?'},
      ],
    });
    expect(m.intro, 'Hi.');
    expect([for (final q in m.questions) '${q.text} ${q.options} ${q.multiple}'], ['A? [x] false', 'B? [] false']);
  });
}
