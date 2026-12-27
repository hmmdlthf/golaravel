// Client for pkg/support's user routes (support.Mount), for apps that sign
// in with bearer tokens. UI-free; SupportChat is built on it.

import 'dart:async';
import 'dart:convert';
import 'dart:typed_data';

import 'package:flutter/foundation.dart' show kIsWeb;
import 'package:http/http.dart' as http;
import 'package:http_parser/http_parser.dart' show MediaType;

import '../errors.dart';
import '../features.dart' show HeadersBuilder;
import '../http_json.dart';
import 'events.dart';
import 'models.dart';
import 'turn.dart';

/// Talks to the support chat routes mounted at [baseUrl].
///
/// ```dart
/// final support = SupportClient(
///   baseUrl: Uri.parse('https://pos.example.com/app/support'),
///   headers: () async => {'Authorization': 'Bearer ${await token()}'},
/// );
/// final config = await support.config();
/// final sent = await support.createTicket('My printer jams', language: 'en');
/// ```
///
/// [headers] is called afresh for every request, so a refreshed token is
/// used at once; nothing is stored. Failures throw [GoLaravelHttpError]
/// (the server's `error` code, and `retryAfter` from a 429) or
/// [GoLaravelNetworkError] (offline, DNS, TLS, [timeout]).
class SupportClient {
  SupportClient({
    required this.baseUrl,
    HeadersBuilder? headers,
    http.Client? client,
    this.timeout = const Duration(seconds: 30),
    this.pollInterval = const Duration(seconds: 5),
    bool? polling,
  })  : _headers = headers,
        _client = client ?? http.Client(),
        _ownsClient = client == null,
        polling = polling ?? kIsWeb;

  /// Where `support.Mount` serves the routes, e.g. `https://host/app/support`.
  final Uri baseUrl;

  /// Per request, for the answer to start and to finish arriving.
  final Duration timeout;

  /// How often live updates poll when they cannot stream.
  final Duration pollInterval;

  /// Live updates poll instead of streaming. Defaults to true on the web.
  final bool polling;

  final HeadersBuilder? _headers;
  final http.Client _client;
  final bool _ownsClient;

  /// The limits the server checks, and whether voice notes are accepted.
  Future<SupportConfig> config() async {
    final json = await _json('GET', '/config');
    return parseJson(() => SupportConfig.fromJson(json));
  }

  /// The user's tickets, newest first, without their messages.
  Future<List<SupportTicket>> tickets() async {
    final json = await _json('GET', '/tickets');
    return parseJson(() {
      final list = json['tickets'] as List? ?? const [];
      return [for (final t in list) SupportTicket.fromJson((t as Map).cast<String, dynamic>())];
    });
  }

  /// What the user asked for, newest first, and how far each request is.
  /// A 404 `not_found` when the server has no request queue; see
  /// [SupportConfig.requests].
  Future<List<SupportRequest>> requests() async {
    final json = await _json('GET', '/requests');
    return parseJson(() {
      final list = json['requests'] as List? ?? const [];
      return [for (final r in list) SupportRequest.fromJson((r as Map).cast<String, dynamic>())];
    });
  }

  /// One ticket with its messages.
  Future<SupportTicket> ticket(String id) async => _ticket(await _json('GET', '/tickets/${pathSegment(id)}'));

  /// Starts a conversation with [message]; [language] (e.g. `ar`) is the
  /// ticket's language. The result carries the whole new ticket.
  ///
  /// With [onProgress] the server also reports what the assistant does and
  /// the answer as it is written; a server that cannot answers as usual, and
  /// nothing is reported. The answer may then take as long as it needs:
  /// [timeout] is for each silence, not for the whole. Completing [abort]
  /// drops the connection; the server finishes the answer all the same.
  Future<SendResult> createTicket(
    String message, {
    String? language,
    void Function(SupportProgress)? onProgress,
    Future<void>? abort,
  }) =>
      _turn('/tickets', {'message': message, if (language != null) 'language': language}, onProgress, abort);

  /// Sends [message] to the ticket. [onProgress] and [abort] are as for
  /// [createTicket].
  Future<SendResult> sendMessage(
    String ticketId,
    String message, {
    void Function(SupportProgress)? onProgress,
    Future<void>? abort,
  }) =>
      _turn('/tickets/${pathSegment(ticketId)}/messages', {'message': message}, onProgress, abort);

  /// Sends a voice note. The server transcribes it; a 503 `voice_unavailable`
  /// error carries the server's notice as its message. An [audio] whose
  /// `mimeType` is not a media type throws [ArgumentError]. [onProgress] and
  /// [abort] are as for [createTicket].
  Future<SendResult> sendVoice(
    String ticketId,
    RecordedAudio audio, {
    String? language,
    void Function(SupportProgress)? onProgress,
    Future<void>? abort,
  }) async {
    final MediaType type;
    try {
      type = MediaType.parse(audio.mimeType);
    } on FormatException {
      throw ArgumentError.value(audio.mimeType, 'audio.mimeType', 'not a media type');
    }
    final req = http.AbortableMultipartRequest('POST', _url('/tickets/${pathSegment(ticketId)}/voice'),
        abortTrigger: abort)
      ..headers.addAll(await _requestHeaders())
      ..fields['duration'] = (audio.duration.inMicroseconds / Duration.microsecondsPerSecond).toString()
      ..files.add(http.MultipartFile.fromBytes('audio', audio.bytes,
          filename: 'voice.${type.subtype}', contentType: type));
    if (language != null) req.fields['language'] = language;
    return _follow(req, onProgress);
  }

  /// Stops the answer being written on the ticket; what is written of it
  /// stays. False when there was none to stop: it is finished, or another of
  /// the server's processes writes it.
  Future<bool> stopReply(String ticketId) async =>
      (await _json('POST', '/tickets/${pathSegment(ticketId)}/stop'))['stopped'] == true;

  /// Hands the ticket to a person.
  Future<SupportTicket> requestHuman(String ticketId) async =>
      _ticket(await _json('POST', '/tickets/${pathSegment(ticketId)}/human'));

  /// Tells the server that the ticket's messages up to [messageId] reached
  /// this device or, with [read], that the user saw them.
  Future<void> markReceipt(String ticketId, String messageId, {required bool read}) async {
    await _json('POST', '/tickets/${pathSegment(ticketId)}/receipt', {'message_id': messageId, 'read': read});
  }

  /// A voice note's audio, fetched with [headers]. Always under [baseUrl],
  /// whatever `audio_url` a message carried.
  Future<Uint8List> recording(String recordingId) async {
    final resp = await _send(
        http.Request('GET', recordingUrl(recordingId))..headers.addAll(await _requestHeaders(accept: 'audio/*, */*')));
    checkStatus(resp);
    return resp.bodyBytes;
  }

  /// Where [recording] fetches from. It needs the auth headers: no token is
  /// ever put in a URL.
  Uri recordingUrl(String recordingId) => _url('/recordings/${pathSegment(recordingId)}');

  /// Live updates of the ticket. Single-subscription: work starts on listen
  /// and stops on cancel, which closes the connection.
  ///
  /// Streams `GET {baseUrl}/events` (server-sent events) and emits
  /// [ConnectionEvent]s as it connects and drops. A dropped stream
  /// reconnects after 1, 2, 4, 8, 16, then every 30 s. After each connect,
  /// the first included, and every 60 s while connected, a [ResyncEvent]
  /// carries the whole ticket, so nothing missed is lost, even on a
  /// connection that died without closing. With no `connected` within
  /// 10 s, after 3 failed attempts in a row, or when [polling] is set, it
  /// polls the ticket at once and then every [pollInterval] instead, each
  /// poll a [ResyncEvent]; a poll that works or fails is a
  /// [ConnectionEvent] when that changes. A 401, 403 or 404 ends the stream
  /// with that [GoLaravelHttpError]; nothing is retried.
  Stream<TicketEvent> events(String ticketId) => ticketEvents(
        open: (abort) => _openEvents(ticketId, abort),
        resync: () => ticket(ticketId),
        polling: polling,
        pollInterval: pollInterval,
      );

  /// Closes the HTTP client if this created it.
  void close() {
    if (_ownsClient) _client.close();
  }

  Uri _url(String path) => urlUnder(baseUrl, path);

  Future<Map<String, String>> _requestHeaders({String accept = 'application/json'}) =>
      requestHeaders(_headers, accept: accept);

  Future<Map<String, dynamic>> _json(String method, String path, [Map<String, Object?>? body]) async =>
      decodeJson(await _send(await jsonRequest(_headers, method, _url(path), body)));

  /// Opens the event stream with fresh headers. No [timeout]: the stream's
  /// own 10 s wait for `connected` covers the answer too, and [abort] stops
  /// the request when the attempt is dropped.
  Future<Stream<List<int>>> _openEvents(String ticketId, Future<void> abort) async {
    final url = _url('/events').replace(queryParameters: {'channel': 'private-support.ticket.$ticketId'});
    final req = http.AbortableRequest('GET', url, abortTrigger: abort)
      ..headers.addAll(await _requestHeaders())
      ..headers['Accept'] = 'text/event-stream';
    final http.StreamedResponse resp;
    try {
      resp = await _client.send(req);
    } catch (err) {
      throw GoLaravelNetworkError(err);
    }
    if (resp.statusCode < 200 || resp.statusCode >= 300) {
      final http.Response body;
      try {
        body = await http.Response.fromStream(resp).timeout(timeout);
      } catch (err) {
        throw GoLaravelNetworkError(err);
      }
      checkStatus(body);
    }
    return resp.stream;
  }

  Future<SendResult> _turn(String path, Map<String, Object?> body, void Function(SupportProgress)? onProgress,
      Future<void>? abort) async {
    final json = await jsonRequest(_headers, 'POST', _url(path), body);
    return _follow(
        http.AbortableRequest('POST', json.url, abortTrigger: abort)
          ..headers.addAll(json.headers)
          ..bodyBytes = json.bodyBytes,
        onProgress);
  }

  /// Sends [req], which starts a turn, and reports to [onProgress] until the
  /// server says how it ended.
  Future<SendResult> _follow(http.BaseRequest req, void Function(SupportProgress)? onProgress) async {
    if (onProgress == null) return _sent(decodeJson(await _send(req)));
    req.headers['Accept'] = 'text/event-stream';
    final http.StreamedResponse resp;
    try {
      resp = await _client.send(req).timeout(timeout);
    } catch (err) {
      throw GoLaravelNetworkError(err);
    }
    if (!(resp.headers['content-type'] ?? '').startsWith('text/event-stream')) {
      final http.Response whole;
      try {
        whole = await http.Response.fromStream(resp).timeout(timeout);
      } catch (err) {
        throw GoLaravelNetworkError(err);
      }
      return _sent(decodeJson(whole));
    }
    final events = StreamIterator(parseSse(resp.stream.timeout(timeout)));
    try {
      while (true) {
        final bool more;
        try {
          more = await events.moveNext();
        } catch (err) {
          throw GoLaravelNetworkError(err);
        }
        if (!more) throw GoLaravelNetworkError('the answer ended early');
        final e = events.current;
        final json = parseJson(() => (jsonDecode(e.data) as Map).cast<String, dynamic>());
        if (e.event == 'done') return _sent(json);
        if (e.event == 'error') {
          throw GoLaravelHttpError(500, json['error'] as String? ?? 'http_error', json['notice'] as String? ?? '');
        }
        final p = parseJson(() => _progress(e.event, json));
        if (p != null) onProgress(p);
      }
    } finally {
      unawaited(events.cancel());
    }
  }

  /// The progress event [event] carries; null for one this version does not
  /// know.
  static SupportProgress? _progress(String event, Map<String, dynamic> json) {
    switch (event) {
      case 'message':
        final t = json['ticket'] as Map;
        return SupportStored(
          message: SupportMessage.fromJson((json['message'] as Map).cast<String, dynamic>()),
          ticketId: t['id'] as String,
          mode: t['mode'] as String? ?? '',
          status: t['status'] as String? ?? '',
        );
      case 'step':
        return SupportStep(json['kind'] as String? ?? '', json['label'] as String? ?? '');
      case 'text':
        return SupportText(json['text'] as String? ?? '');
      case 'clear':
        return const SupportTextCleared();
    }
    return null;
  }

  Future<http.Response> _send(http.BaseRequest req) => sendRequest(_client, req, timeout);

  static SupportTicket _ticket(Map<String, dynamic> json) {
    final t = json['ticket'];
    if (t is! Map) throw GoLaravelHttpError(200, 'bad_response', 'expected a ticket');
    return parseJson(() => SupportTicket.fromJson(t.cast<String, dynamic>()));
  }

  static SendResult _sent(Map<String, dynamic> json) => parseJson(() => SendResult.fromJson(json));
}
