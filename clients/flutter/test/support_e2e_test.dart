// End-to-end: SupportClient against the real support chat (pkg/support),
// served by pkg/support/internal/e2eserver with a scripted AI and a fixed
// voice transcript. The client uses the app mount (/api/support); the web
// mount (/support) is the one that broadcasts. Needs Go; runs when
// GOLARAVEL_E2E=1. GOLARAVEL_GO overrides the go binary.
import 'dart:convert';
import 'dart:io';
import 'dart:typed_data';

import 'package:flutter_test/flutter_test.dart';
import 'package:golaravel/golaravel.dart';
import 'package:http/http.dart' as http;

import 'support/go_server.dart';

final enabled = Platform.environment['GOLARAVEL_E2E'] == '1';

// The fixture's scripted texts (pkg/support/internal/e2eserver/main.go).
const aiReply = 'Thanks, we are looking into it.';
const transcript = 'my printer jams on every receipt';
const staffReply = 'Hi, I am Sam from support.';

/// Waits until [done] holds, checking every 20 ms; fails after [within].
Future<void> until(bool Function() done, String what, {Duration within = const Duration(seconds: 3)}) async {
  final end = DateTime.now().add(within);
  while (!done()) {
    if (DateTime.now().isAfter(end)) fail('timed out waiting for $what');
    await Future<void>.delayed(const Duration(milliseconds: 20));
  }
}

void main() {
  late GoServer server;
  final clients = <SupportClient>[];

  setUpAll(() async {
    if (!enabled) return;
    server = await GoServer.start(package: './pkg/support/internal/e2eserver');
  });

  tearDownAll(() async {
    if (enabled) await server.stop();
  });

  tearDown(() {
    for (final c in clients) {
      c.close();
    }
    clients.clear();
  });

  SupportClient app(String? user) {
    final c = SupportClient(
      baseUrl: server.base.resolve('/api/support'),
      headers: user == null ? null : () => {'Authorization': 'Bearer $user'},
      polling: false,
    );
    clients.add(c);
    return c;
  }

  group('support chat against the Go server', () {
    test('config loads', () async {
      final config = await app('u1').config();
      expect(config.maxMessageLen, 4000);
      expect(config.maxRecordingBytes, 10 << 20);
      expect(config.maxRecordingSeconds, 120);
      expect(config.voice, isTrue);
    });

    test('ticket, live events once each, staff reply, voice note and its recording', () async {
      final c = app('u1');
      final created = await c.createTicket('My printer jams', language: 'en');
      final ticket = created.ticket!;
      expect(created.reply?.content, aiReply);
      expect(ticket.messages.map((m) => m.senderType), ['user', 'ai']);

      final events = <TicketEvent>[];
      Object? streamError;
      final sub = c.events(ticket.id).listen(events.add, onError: (Object e) => streamError = e);
      addTearDown(sub.cancel);
      await until(() => events.any((e) => e is ConnectionEvent && e.live), 'connected');

      List<SupportMessage> seen() => [for (final e in events) if (e is MessageEvent) e.message];
      int count(String id) => seen().where((m) => m.id == id).length;

      // A message and the AI's reply each arrive exactly once.
      final sent = await c.sendMessage(ticket.id, 'Still jams');
      final ids = [sent.message!.id, sent.reply!.id];
      await until(() => ids.every((id) => count(id) > 0), 'the sent message and the reply');

      // Staff answer: the ticket goes live and the agent's message arrives.
      final r = await http.post(server.base.resolve('/test/tickets/${ticket.id}/staff-reply'));
      expect(r.statusCode, 200, reason: r.body);
      final staffId = (jsonDecode(r.body) as Map)['id'] as String;
      await until(() => count(staffId) > 0, 'the staff message');
      // One ordered stream: a duplicate of the earlier two would have come
      // before the staff message, so no fixed wait is needed.
      for (final id in ids) {
        expect(count(id), 1, reason: id);
      }
      final staff = seen().firstWhere((m) => m.id == staffId);
      expect(staff.isAgent, isTrue);
      expect(staff.content, staffReply);
      expect(events.whereType<TicketStateEvent>().map((e) => e.mode), contains('live'));

      // A voice note is transcribed; its audio comes back through the client.
      final audio = Uint8List.fromList([0x4f, 0x67, 0x67, 0x53, 0, 2, 1, 2, 3, 4]);
      final voice = await c.sendVoice(
          ticket.id, RecordedAudio(bytes: audio, mimeType: 'audio/ogg', duration: const Duration(milliseconds: 1500)));
      final note = voice.message!;
      expect(note.content, transcript);
      expect(note.hasAudio, isTrue);
      expect(voice.reply, isNull); // live: a person answers
      await until(() => count(note.id) > 0, 'the voice note');
      expect(seen().firstWhere((m) => m.id == note.id).recordingId, note.recordingId);
      expect(await c.recording(note.recordingId!), audio);

      // Ticks: seeing the staff message moves the receipts, over the stream.
      await c.markReceipt(ticket.id, staffId, read: true);
      await until(() => events.any((e) => e is ReceiptsEvent && e.receipts.userReadAt == staff.createdAt), 'the receipt');

      // Nothing arrived twice, and the stream never failed.
      final all = seen().map((m) => m.id).toList();
      expect(all.toSet().length, all.length, reason: '$all');
      expect(streamError, isNull);

      // The stored ticket agrees.
      final stored = await c.ticket(ticket.id);
      expect(stored.isLive, isTrue);
      expect(stored.messages.map((m) => m.id), containsAll([...ids, staffId, note.id]));

      // Stop listening before tearDown closes the client (the tear-down
      // above only covers a failure part way).
      await sub.cancel();
    });

    test('an answer arrives live: stored, thinking, its text, then the same reply as ever', () async {
      final c = app('u3');
      final got = <SupportProgress>[];
      final created = await c.createTicket('My printer jams', language: 'en', onProgress: got.add);
      final id = created.ticket!.id;
      expect((got.first as SupportStored).ticketId, id);
      expect((got.first as SupportStored).message.content, 'My printer jams');
      expect(got.whereType<SupportStep>().map((s) => (s.kind, s.label)), [('thinking', 'Thinking')]);
      expect(got.whereType<SupportText>().map((t) => t.text).join(), aiReply);
      expect(created.reply!.content, aiReply);
      expect(created.ticket!.messages.map((m) => m.senderType), ['user', 'ai']);

      got.clear();
      final audio = Uint8List.fromList([0x4f, 0x67, 0x67, 0x53, 0, 2, 1, 2, 3, 4]);
      final voice = await c.sendVoice(
          id, RecordedAudio(bytes: audio, mimeType: 'audio/ogg', duration: const Duration(seconds: 1)),
          onProgress: got.add);
      expect((got.first as SupportStored).message.content, transcript);
      expect(voice.reply!.content, aiReply);
      expect(await c.stopReply(id), isFalse); // nothing is being written
    });

    test('another user gets 404 on the ticket and 403 on its events; no bearer is 401', () async {
      final created = await app('u1').createTicket('Private question');
      final id = created.ticket!.id;
      final other = app('u2');

      await expectLater(other.ticket(id), throwsA(isA<GoLaravelHttpError>().having((e) => e.status, 'status', 404)));
      await expectLater(
          other.events(id), emitsError(isA<GoLaravelHttpError>().having((e) => e.status, 'status', 403)));
      await expectLater(app(null).config(), throwsA(isA<GoLaravelHttpError>().having((e) => e.status, 'status', 401)));
    });
  }, skip: enabled ? false : 'set GOLARAVEL_E2E=1 to run');
}
