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
import 'events.dart';
import 'models.dart';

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
    return _parse(() => SupportConfig.fromJson(json));
  }

  /// The user's tickets, newest first, without their messages.
  Future<List<SupportTicket>> tickets() async {
    final json = await _json('GET', '/tickets');
    return _parse(() {
      final list = json['tickets'] as List? ?? const [];
      return [for (final t in list) SupportTicket.fromJson((t as Map).cast<String, dynamic>())];
    });
  }

  /// One ticket with its messages.
  Future<SupportTicket> ticket(String id) async => _ticket(await _json('GET', '/tickets/${_seg(id)}'));

  /// Starts a conversation with [message]; [language] (e.g. `ar`) is the
  /// ticket's language. The result carries the whole new ticket.
  Future<SendResult> createTicket(String message, {String? language}) async => _sent(
      await _json('POST', '/tickets', {'message': message, if (language != null) 'language': language}));

  /// Sends [message] to the ticket.
  Future<SendResult> sendMessage(String ticketId, String message) async =>
      _sent(await _json('POST', '/tickets/${_seg(ticketId)}/messages', {'message': message}));

  /// Sends a voice note. The server transcribes it; a 503 `voice_unavailable`
  /// error carries the server's notice as its message. An [audio] whose
  /// `mimeType` is not a media type throws [ArgumentError].
  Future<SendResult> sendVoice(String ticketId, RecordedAudio audio, {String? language}) async {
    final MediaType type;
    try {
      type = MediaType.parse(audio.mimeType);
    } on FormatException {
      throw ArgumentError.value(audio.mimeType, 'audio.mimeType', 'not a media type');
    }
    final req = http.MultipartRequest('POST', _url('/tickets/${_seg(ticketId)}/voice'))
      ..headers.addAll(await _requestHeaders())
      ..fields['duration'] = (audio.duration.inMicroseconds / Duration.microsecondsPerSecond).toString()
      ..files.add(http.MultipartFile.fromBytes('audio', audio.bytes,
          filename: 'voice.${type.subtype}', contentType: type));
    if (language != null) req.fields['language'] = language;
    return _sent(_decode(await _send(req)));
  }

  /// Hands the ticket to a person.
  Future<SupportTicket> requestHuman(String ticketId) async =>
      _ticket(await _json('POST', '/tickets/${_seg(ticketId)}/human'));

  /// A voice note's audio, fetched with [headers]. Always under [baseUrl],
  /// whatever `audio_url` a message carried.
  Future<Uint8List> recording(String recordingId) async {
    final resp = await _send(
        http.Request('GET', recordingUrl(recordingId))..headers.addAll(await _requestHeaders(accept: 'audio/*, */*')));
    if (resp.statusCode < 200 || resp.statusCode >= 300) _decode(resp); // throws
    return resp.bodyBytes;
  }

  /// Where [recording] fetches from. It needs the auth headers: no token is
  /// ever put in a URL.
  Uri recordingUrl(String recordingId) => _url('/recordings/${_seg(recordingId)}');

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

  Uri _url(String path) => Uri.parse('${baseUrl.toString().replaceAll(RegExp(r'/+$'), '')}$path');

  static String _seg(String id) => Uri.encodeComponent(id);

  Future<Map<String, String>> _requestHeaders({String accept = 'application/json'}) async => {
        if (_headers != null) ...await _headers(),
        'Accept': accept,
      };

  Future<Map<String, dynamic>> _json(String method, String path, [Map<String, Object?>? body]) async {
    final req = http.Request(method, _url(path))..headers.addAll(await _requestHeaders());
    if (body != null) {
      req.headers['Content-Type'] = 'application/json';
      req.body = jsonEncode(body);
    }
    return _decode(await _send(req));
  }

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
      _decode(body); // throws: not 2xx
    }
    return resp.stream;
  }

  Future<http.Response> _send(http.BaseRequest req) async {
    try {
      return await http.Response.fromStream(await _client.send(req).timeout(timeout)).timeout(timeout);
    } catch (err) {
      throw GoLaravelNetworkError(err);
    }
  }

  /// The JSON object of a 2xx answer; otherwise throws its error.
  static Map<String, dynamic> _decode(http.Response resp) {
    Object? json;
    try {
      json = resp.bodyBytes.isEmpty ? null : jsonDecode(utf8.decode(resp.bodyBytes));
    } catch (_) {
      json = null;
    }
    if (resp.statusCode < 200 || resp.statusCode >= 300) {
      final e = json is Map ? json : const {};
      final code = e['error'], notice = e['notice'], message = e['message'];
      final ra = int.tryParse(resp.headers['retry-after'] ?? '');
      throw GoLaravelHttpError(
        resp.statusCode,
        code is String ? code : 'http_error',
        notice is String ? notice : (message is String ? message : ''),
        ra != null && ra > 0 ? ra : null,
      );
    }
    if (json is! Map) throw GoLaravelHttpError(resp.statusCode, 'bad_response', 'expected a JSON object');
    return json.cast<String, dynamic>();
  }

  static SupportTicket _ticket(Map<String, dynamic> json) {
    final t = json['ticket'];
    if (t is! Map) throw GoLaravelHttpError(200, 'bad_response', 'expected a ticket');
    return _parse(() => SupportTicket.fromJson(t.cast<String, dynamic>()));
  }

  static SendResult _sent(Map<String, dynamic> json) => _parse(() => SendResult.fromJson(json));

  /// Runs a fromJson; a body of the wrong shape is a `bad_response`
  /// [GoLaravelHttpError], not a TypeError.
  static T _parse<T>(T Function() fromJson) {
    try {
      return fromJson();
    } on TypeError catch (err) {
      throw GoLaravelHttpError(200, 'bad_response', '$err');
    } on FormatException catch (err) {
      throw GoLaravelHttpError(200, 'bad_response', err.message);
    }
  }
}
