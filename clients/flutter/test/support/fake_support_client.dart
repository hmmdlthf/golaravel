// A SupportClient fake for the controller and widget tests: routes answer
// from fields, every call is logged, event streams are fed by the test.
import 'dart:async';
import 'dart:typed_data';

import 'package:flutter/foundation.dart' show Key;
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

SupportTicket aTicket({String mode = 'ai', String status = 'open', List<SupportMessage> messages = const [], SupportReceipts? receipts}) =>
    SupportTicket(
      id: 'T1',
      subject: 'Printer jams',
      mode: mode,
      status: status,
      createdAt: t0,
      updatedAt: t0,
      receipts: receipts,
      messages: messages,
    );

/// A [SupportClient] whose routes answer from fields; every call is logged
/// in [calls]. [answers] are used in order by createTicket/sendMessage/
/// sendVoice: a [SendResult] (or a future of one) is returned, anything
/// else is thrown.
///
/// With [httpClient], sendVoice and recording really go over HTTP to it, so
/// a test can check the request; without, sendVoice answers from [answers]
/// and recording fails with a 500.
class FakeSupportClient extends SupportClient {
  FakeSupportClient({http.Client? httpClient})
      : _overHttp = httpClient != null,
        super(
          baseUrl: Uri.parse('https://api.test/app/support'),
          client: httpClient ?? MockClient((_) async => http.Response('unexpected', 500)),
          polling: false,
        );

  final bool _overHttp;

  final calls = <String>[];
  SupportConfig cfg = const SupportConfig(
    maxMessageLen: 4000,
    maxRecordingBytes: 1000,
    maxRecordingSeconds: 60,
    voice: true,
  );
  List<SupportTicket> list = [];
  List<SupportRequest> asked = [];
  final requestsErrors = <Object>[];
  SupportTicket stored = aTicket();
  SupportTicket human = aTicket(mode: 'live', status: 'escalated');
  final answers = <Object>[];

  /// Thrown, in order, by config() before it answers.
  final configErrors = <Object>[];

  /// Thrown, in order, by tickets() before it answers.
  final ticketsErrors = <Object>[];

  /// When set, ticket() waits for it before answering.
  Future<void>? ticketGate;

  /// When set, requestHuman waits for it before answering.
  Future<void>? humanGate;

  /// One per events() call; the test feeds them.
  final streams = <StreamController<TicketEvent>>[];
  int cancels = 0;

  /// What the last send reports to: a test calls it as the server would.
  void Function(SupportProgress)? progress;

  /// Whether stopReply finds an answer to stop.
  bool stops = true;

  /// The last send's connection was dropped by the caller.
  bool aborted = false;

  Future<SendResult> _next([void Function(SupportProgress)? onProgress, Future<void>? abort]) async {
    progress = onProgress;
    aborted = false;
    unawaited(abort?.then((_) => aborted = true));
    final a = answers.removeAt(0);
    if (a is SendResult) return a;
    if (a is Future<SendResult>) return a;
    throw a;
  }

  @override
  Future<SupportConfig> config() async {
    calls.add('config');
    if (configErrors.isNotEmpty) throw configErrors.removeAt(0);
    return cfg;
  }

  @override
  Future<List<SupportTicket>> tickets() async {
    calls.add('tickets');
    if (ticketsErrors.isNotEmpty) throw ticketsErrors.removeAt(0);
    return list;
  }

  @override
  Future<List<SupportRequest>> requests() async {
    calls.add('requests');
    if (requestsErrors.isNotEmpty) throw requestsErrors.removeAt(0);
    return asked;
  }

  @override
  Future<SupportTicket> ticket(String id) async {
    calls.add('ticket $id');
    final gate = ticketGate;
    if (gate != null) await gate;
    return stored;
  }

  @override
  Future<SendResult> createTicket(String message,
      {String? language, void Function(SupportProgress)? onProgress, Future<void>? abort}) {
    calls.add('create $message $language');
    return _next(onProgress, abort);
  }

  @override
  Future<SendResult> sendMessage(String ticketId, String message,
      {void Function(SupportProgress)? onProgress, Future<void>? abort}) {
    calls.add('send $ticketId $message');
    return _next(onProgress, abort);
  }

  @override
  Future<SendResult> sendVoice(String ticketId, RecordedAudio audio,
      {String? language, void Function(SupportProgress)? onProgress, Future<void>? abort}) {
    calls.add('voice $ticketId ${audio.bytes.length}');
    return _overHttp ? super.sendVoice(ticketId, audio, language: language) : _next(onProgress, abort);
  }

  @override
  Future<bool> stopReply(String ticketId) async {
    calls.add('stop $ticketId');
    return stops;
  }

  @override
  Future<Uint8List> recording(String recordingId) {
    calls.add('recording $recordingId');
    return super.recording(recordingId);
  }

  @override
  Future<SupportTicket> requestHuman(String ticketId) async {
    calls.add('human $ticketId');
    final gate = humanGate;
    if (gate != null) await gate;
    return human;
  }

  /// Thrown, in order, by markReceipt.
  final receiptErrors = <Object>[];

  @override
  Future<void> markReceipt(String ticketId, String messageId, {required bool read}) async {
    calls.add('${read ? 'read' : 'delivered'} $ticketId $messageId');
    if (receiptErrors.isNotEmpty) throw receiptErrors.removeAt(0);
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

SendResult sent(SupportMessage? message, {SupportMessage? reply, String mode = 'ai', SupportWalk? walk}) =>
    SendResult(message: message, reply: reply, mode: mode, status: 'open', walk: walk);

/// Opens ticket T1 from the earlier chats.
Future<void> openT1(WidgetTester tester, {String lang = 'en'}) async {
  await tester.tap(find.byTooltip(supportText(lang, 'conversations')));
  await tester.pumpAndSettle();
  await tester.tap(find.text('Printer jams'));
  await tester.pumpAndSettle();
}

/// The round button that sends, or stops the answer.
final sendButton = find.byKey(const Key('support-send'));
