import 'dart:async';
import 'dart:convert';
import 'dart:typed_data';

// Flutter 3.47 deprecates this library for package:material_ui; it stays
// until the package's Flutter floor (3.22) can use the replacement.
// ignore: deprecated_member_use
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:golaravel/golaravel.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';

import 'support/fake_support_client.dart';
import 'support/fake_voice.dart';

const record = 'Record a voice message';
const stopRecording = 'Stop recording';

Future<void> pumpVoice(
  WidgetTester tester,
  FakeSupportClient srv,
  FakeVoiceRecorder recorder, {
  FakeVoicePlayer? player,
}) async {
  await tester.pumpWidget(MaterialApp(
    home: Scaffold(
      body: SupportChat(client: srv, recorder: recorder, player: player ?? FakeVoicePlayer()),
    ),
  ));
  await tester.pumpAndSettle();
}

Future<void> openT1(WidgetTester tester) async {
  await tester.tap(find.text('Printer jams'));
  await tester.pumpAndSettle();
}

SupportConfig voiceConfig({bool voice = true, double maxSeconds = 60}) =>
    SupportConfig(maxMessageLen: 4000, maxRecordingBytes: 1000, maxRecordingSeconds: maxSeconds, voice: voice);

SupportMessage voiceMsg(String id, String recordingId, {int minute = 0}) => SupportMessage(
      id: id,
      ticketId: 'T1',
      senderType: 'user',
      senderName: 'Ann',
      content: 'transcript $id',
      createdAt: t0.add(Duration(minutes: minute)),
      recordingId: recordingId,
    );

/// The play/pause control of the voice note whose transcript is [text].
Finder controlOf(String text) => find.descendant(
      of: find.ancestor(of: find.text(text), matching: find.byType(Column)).first,
      matching: find.byType(IconButton),
    );

/// Records with the mic, then stops.
Future<void> recordAndStop(WidgetTester tester) async {
  await tester.tap(find.byTooltip(record));
  await tester.pump();
  await tester.tap(find.byTooltip(stopRecording));
  await tester.pumpAndSettle();
}

void main() {
  testWidgets('mic hidden when voice is off', (tester) async {
    final srv = FakeSupportClient()
      ..cfg = voiceConfig(voice: false)
      ..list = [aTicket()];
    final rec = FakeVoiceRecorder();
    await pumpVoice(tester, srv, rec);
    await openT1(tester);
    expect(find.byTooltip(record), findsNothing);
    expect(rec.calls, isNot(contains('supported'))); // no permission asked for nothing
  });

  testWidgets('mic hidden when recorder unsupported', (tester) async {
    final rec = FakeVoiceRecorder(isSupported: false);
    await pumpVoice(tester, FakeSupportClient()..list = [aTicket()], rec);
    await openT1(tester);
    expect(rec.calls, contains('supported'));
    expect(find.byTooltip(record), findsNothing);
  });

  testWidgets('mic hidden before the conversation exists', (tester) async {
    final srv = FakeSupportClient();
    final rec = FakeVoiceRecorder();
    await pumpVoice(tester, srv, rec);
    await tester.tap(find.text('New conversation'));
    await tester.pumpAndSettle();
    expect(find.byTooltip(record), findsNothing);

    srv.answers.add(SendResult(
      mode: 'ai',
      status: 'open',
      ticket: aTicket(messages: [msg('m1', 'user', content: 'My printer jams')]),
    ));
    await tester.enterText(find.byType(TextField), 'My printer jams');
    await tester.pump(); // Send turns on once the text is in
    await tester.tap(find.widgetWithText(FilledButton, 'Send'));
    await tester.pumpAndSettle();
    expect(find.byTooltip(record), findsOneWidget); // the conversation exists now
  });

  testWidgets('records and sends voice', (tester) async {
    http.Request? posted;
    final srv = FakeSupportClient(
      httpClient: MockClient((req) async {
        posted = req;
        return http.Response(
          jsonEncode({
            'message': {
              'id': 'm9',
              'ticket_id': 'T1',
              'sender_type': 'user',
              'content': 'my voice transcript',
              'recording_id': 'R9',
              'created_at': '2026-12-14T10:05:00Z',
            },
            'ticket': {'mode': 'ai', 'status': 'open'},
          }),
          201,
          headers: {'content-type': 'application/json'},
        );
      }),
    )..list = [aTicket()];
    final rec = FakeVoiceRecorder();
    await tester.pumpWidget(MaterialApp(
      home: Scaffold(
        body: SupportChat(client: srv, recorder: rec, player: FakeVoicePlayer(), language: 'de'),
      ),
    ));
    await tester.pumpAndSettle();
    await openT1(tester);

    await tester.tap(find.byTooltip('Sprachnachricht aufnehmen'));
    await tester.pump();
    expect(rec.calls, contains('start'));
    expect(find.byTooltip('Sprachnachricht aufnehmen'), findsNothing);
    await tester.pump(const Duration(seconds: 1));
    expect(find.text('0:01'), findsOneWidget); // elapsed

    await tester.tap(find.byTooltip('Aufnahme beenden'));
    await tester.pumpAndSettle();
    expect(rec.calls, containsAllInOrder(['start', 'stop']));
    final req = posted!;
    expect(req.method, 'POST');
    expect(req.url.path, '/app/support/tickets/T1/voice');
    expect(req.headers['content-type'], startsWith('multipart/form-data'));
    final body = latin1.decode(req.bodyBytes);
    expect(body, contains('name="audio"'));
    expect(body, contains('content-type: audio/mp4'));
    expect(body, contains('fake-aac-bytes'));
    expect(body, contains('name="language"\r\n\r\nde'));
    expect(body, contains('name="duration"\r\n\r\n1.0'));
    expect(find.text('my voice transcript'), findsOneWidget);
    expect(find.byTooltip('Abspielen'), findsOneWidget); // its play control
    expect(find.byTooltip('Sprachnachricht aufnehmen'), findsOneWidget); // ready again
  });

  testWidgets('stops at max seconds', (tester) async {
    final srv = FakeSupportClient()
      ..cfg = voiceConfig(maxSeconds: 2)
      ..list = [aTicket()];
    final rec = FakeVoiceRecorder();
    await pumpVoice(tester, srv, rec);
    await openT1(tester);
    srv.answers.add(sent(voiceMsg('m9', 'R9')));

    await tester.tap(find.byTooltip(record));
    await tester.pump();
    await tester.pump(const Duration(seconds: 1));
    expect(rec.calls, isNot(contains('stop')));
    await tester.pump(const Duration(seconds: 1));
    expect(rec.calls, contains('stop'));
    await tester.pumpAndSettle();
    expect(srv.calls, contains('voice T1 14'));
    expect(find.byTooltip(stopRecording), findsNothing);
  });

  testWidgets('refuses too-large recording without sending', (tester) async {
    final srv = FakeSupportClient()..list = [aTicket()]; // max 1000 bytes
    final rec = FakeVoiceRecorder(
      audio: RecordedAudio(bytes: Uint8List(2000), mimeType: 'audio/mp4', duration: const Duration(seconds: 3)),
    );
    await pumpVoice(tester, srv, rec);
    await openT1(tester);
    await recordAndStop(tester);
    expect(rec.calls, contains('stop'));
    expect(srv.calls.where((s) => s.startsWith('voice')), isEmpty);
    expect(find.text('This recording is too large to send.'), findsOneWidget);
    expect(find.byTooltip(record), findsOneWidget); // can try again
  });

  testWidgets('refuses too-long recording without sending', (tester) async {
    final srv = FakeSupportClient()
      ..cfg = voiceConfig(maxSeconds: 2)
      ..list = [aTicket()];
    final rec = FakeVoiceRecorder(
      audio: RecordedAudio(bytes: Uint8List(10), mimeType: 'audio/mp4', duration: const Duration(seconds: 3)),
    );
    await pumpVoice(tester, srv, rec);
    await openT1(tester);
    await recordAndStop(tester);
    expect(srv.calls.where((s) => s.startsWith('voice')), isEmpty);
    expect(find.text('This recording is too long to send.'), findsOneWidget);
  });

  testWidgets('voice unavailable shows notice and hides mic', (tester) async {
    final srv = FakeSupportClient()..list = [aTicket()];
    await pumpVoice(tester, srv, FakeVoiceRecorder());
    await openT1(tester);
    srv.answers.add(GoLaravelHttpError(503, 'voice_unavailable', 'Voice notes are paused tonight.'));
    await recordAndStop(tester);
    expect(srv.calls, contains('voice T1 14'));
    expect(find.text('Voice notes are paused tonight.'), findsOneWidget);
    expect(find.byTooltip(record), findsNothing);

    // For the rest of the widget's life, in every thread.
    await tester.tap(find.byTooltip('Back'));
    await tester.pumpAndSettle();
    await openT1(tester);
    expect(find.byTooltip(record), findsNothing);
  });

  testWidgets('voice unavailable without a notice shows the voice_unavailable text', (tester) async {
    final srv = FakeSupportClient()..list = [aTicket()];
    await pumpVoice(tester, srv, FakeVoiceRecorder());
    await openT1(tester);
    srv.answers.add(GoLaravelHttpError(503, 'voice_unavailable'));
    await recordAndStop(tester);
    expect(find.text('Voice messages are not available.'), findsOneWidget);
    expect(find.byTooltip(record), findsNothing);
  });

  testWidgets('leaving the thread while recording cancels it', (tester) async {
    final srv = FakeSupportClient()..list = [aTicket()];
    final rec = FakeVoiceRecorder();
    await pumpVoice(tester, srv, rec);
    await openT1(tester);
    await tester.tap(find.byTooltip(record));
    await tester.pump();
    await tester.tap(find.byTooltip('Back'));
    await tester.pumpAndSettle();
    expect(rec.calls, contains('cancel'));
    expect(rec.calls, isNot(contains('stop')));
    expect(srv.calls.where((s) => s.startsWith('voice')), isEmpty);
  });

  testWidgets('permission is asked on mic tap, never on thread open', (tester) async {
    final srv = FakeSupportClient()..list = [aTicket()];
    final rec = FakeVoiceRecorder();
    await pumpVoice(tester, srv, rec);
    await openT1(tester);
    expect(find.byTooltip(record), findsOneWidget);
    expect(rec.calls, ['supported']); // no permission request yet
    srv.answers.add(sent(voiceMsg('m9', 'R9')));

    await tester.tap(find.byTooltip(record));
    await tester.pump();
    expect(rec.calls, ['supported', 'permission', 'start']);
    await tester.tap(find.byTooltip(stopRecording));
    await tester.pumpAndSettle();
  });

  testWidgets('denied microphone shows the line and hides the mic in every thread', (tester) async {
    final srv = FakeSupportClient()..list = [aTicket()];
    final rec = FakeVoiceRecorder(permitted: false);
    await pumpVoice(tester, srv, rec);
    await openT1(tester);
    await tester.tap(find.byTooltip(record));
    await tester.pumpAndSettle();
    expect(rec.calls, isNot(contains('start')));
    expect(
      find.text('Microphone access is off. Allow it in your device settings to send voice messages.'),
      findsOneWidget,
    );
    expect(find.byTooltip(record), findsNothing);

    await tester.tap(find.byTooltip('Back'));
    await tester.pumpAndSettle();
    await openT1(tester);
    expect(find.byTooltip(record), findsNothing);
    expect(rec.calls.where((s) => s == 'permission'), hasLength(1));
  });

  testWidgets('the mic waits while a stopped recording is handed over', (tester) async {
    final srv = FakeSupportClient()..list = [aTicket()];
    final gate = Completer<void>();
    final rec = FakeVoiceRecorder()..stopGate = gate.future;
    await pumpVoice(tester, srv, rec);
    await openT1(tester);
    srv.answers.add(sent(voiceMsg('m9', 'R9')));

    await tester.tap(find.byTooltip(record));
    await tester.pump();
    await tester.tap(find.byTooltip(stopRecording));
    await tester.pump(); // stop is pending
    final mic = find.widgetWithIcon(IconButton, Icons.mic);
    expect(tester.widget<IconButton>(mic).onPressed, isNull);
    await tester.tap(mic, warnIfMissed: false);
    await tester.pump();
    expect(rec.calls.where((s) => s == 'start'), hasLength(1));

    gate.complete();
    await tester.pumpAndSettle();
    expect(srv.calls, contains('voice T1 14'));
    expect(tester.widget<IconButton>(mic).onPressed, isNotNull);
  });

  testWidgets('leaving while a recording is stopped shows nothing in the next thread', (tester) async {
    final srv = FakeSupportClient()..list = [aTicket()];
    final gate = Completer<void>();
    final rec = FakeVoiceRecorder()
      ..audio = null // would be an error line
      ..stopGate = gate.future;
    await pumpVoice(tester, srv, rec);
    await openT1(tester);
    await tester.tap(find.byTooltip(record));
    await tester.pump();
    await tester.tap(find.byTooltip(stopRecording));
    await tester.pump(); // stop is pending

    await tester.tap(find.byTooltip('Back'));
    await tester.pumpAndSettle();
    await openT1(tester);
    gate.complete();
    await tester.pumpAndSettle();
    expect(find.text('Something went wrong. Please try again.'), findsNothing);
    final mic = find.widgetWithIcon(IconButton, Icons.mic);
    expect(tester.widget<IconButton>(mic).onPressed, isNotNull);
  });

  testWidgets('nothing recorded shows the error line', (tester) async {
    final srv = FakeSupportClient()..list = [aTicket()];
    final rec = FakeVoiceRecorder()..audio = null;
    await pumpVoice(tester, srv, rec);
    await openT1(tester);
    await recordAndStop(tester);
    expect(srv.calls.where((s) => s.startsWith('voice')), isEmpty);
    expect(find.text('Something went wrong. Please try again.'), findsOneWidget);
  });

  testWidgets('leaving the thread stops playback', (tester) async {
    final srv = FakeSupportClient(
      httpClient: MockClient((req) async => http.Response.bytes([0, 0, 0, 24, ...ascii.encode('ftypM4A ')], 200)),
    )
      ..list = [aTicket()]
      ..stored = aTicket(messages: [voiceMsg('m1', 'R1')]);
    final player = FakeVoicePlayer();
    await pumpVoice(tester, srv, FakeVoiceRecorder(), player: player);
    await openT1(tester);
    await tester.tap(controlOf('transcript m1'));
    await tester.pumpAndSettle();
    expect(player.played, hasLength(1));
    expect(player.stops, 0);

    await tester.tap(find.byTooltip('Back'));
    await tester.pumpAndSettle();
    expect(player.stops, 1);
  });

  testWidgets('plays recording through client bytes', (tester) async {
    final r1 = Uint8List.fromList([0, 0, 0, 24, ...ascii.encode('ftypM4A '), 1, 2, 3]);
    final r2 = Uint8List.fromList([...ascii.encode('OggS'), 0, 2, 0, 0]);
    final gets = <String>[];
    final srv = FakeSupportClient(
      httpClient: MockClient((req) async {
        gets.add('${req.method} ${req.url.path}');
        expect(req.url.queryParameters, isEmpty); // no token in the URL
        final bytes = req.url.path.endsWith('/R1') ? r1 : r2;
        return http.Response.bytes(bytes, 200, headers: {'content-type': 'application/octet-stream'});
      }),
    )
      ..list = [aTicket()]
      ..stored = aTicket(messages: [voiceMsg('m1', 'R1'), voiceMsg('m2', 'R2', minute: 1)]);
    final player = FakeVoicePlayer();
    await pumpVoice(tester, srv, FakeVoiceRecorder(), player: player);
    await openT1(tester);
    expect(find.byTooltip('Play'), findsNWidgets(2));

    await tester.tap(controlOf('transcript m1'));
    await tester.pumpAndSettle();
    expect(gets, ['GET /app/support/recordings/R1']);
    expect(player.played.single.$1, r1);
    expect(player.played.single.$2, 'audio/mp4');
    expect(find.byTooltip('Pause'), findsOneWidget);

    await tester.tap(find.byTooltip('Pause'));
    await tester.pumpAndSettle();
    expect(player.stops, 1);
    expect(find.byTooltip('Pause'), findsNothing);

    // Again: from the cache, no second fetch.
    await tester.tap(controlOf('transcript m1'));
    await tester.pumpAndSettle();
    expect(gets, hasLength(1));
    expect(player.played, hasLength(2));

    // Another recording: only one plays at a time.
    await tester.tap(controlOf('transcript m2'));
    await tester.pumpAndSettle();
    expect(gets.last, 'GET /app/support/recordings/R2');
    expect(player.played.last.$2, 'audio/ogg');
    expect(find.byTooltip('Pause'), findsOneWidget);
    expect(find.descendant(of: controlOf('transcript m1'), matching: find.byIcon(Icons.play_arrow)), findsOneWidget);

    player.finish();
    await tester.pumpAndSettle();
    expect(find.byTooltip('Pause'), findsNothing);
    expect(find.byTooltip('Play'), findsNWidgets(2));
  });

  test('audio type is read from the bytes', () {
    Uint8List b(List<int> x) => Uint8List.fromList(x);
    expect(audioMimeType(b([0, 0, 0, 32, ...ascii.encode('ftypM4A ')])), 'audio/mp4');
    expect(audioMimeType(b(ascii.encode('OggS\x00\x02'))), 'audio/ogg');
    expect(audioMimeType(b([0x1A, 0x45, 0xDF, 0xA3, 1])), 'audio/webm');
    expect(audioMimeType(b([...ascii.encode('RIFF'), 0, 0, 0, 0, ...ascii.encode('WAVE')])), 'audio/wav');
    expect(audioMimeType(b(ascii.encode('ID3\x04'))), 'audio/mpeg');
    expect(audioMimeType(b([0xFF, 0xFB, 0x90])), 'audio/mpeg');
    expect(audioMimeType(b([0xFF, 0xF1, 0x50])), 'audio/aac');
    expect(audioMimeType(b([1, 2])), 'application/octet-stream');
  });
}
