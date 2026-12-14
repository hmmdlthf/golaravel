// The JSON plumbing SupportClient and GuideClient share: URLs under a base,
// per-request headers, sending with a timeout, and the error mapping. Not
// exported.

import 'dart:convert';

import 'package:http/http.dart' as http;

import 'errors.dart';
import 'features.dart' show HeadersBuilder;

/// [path] under [base], whatever trailing slashes [base] has.
Uri urlUnder(Uri base, String path) => Uri.parse('${base.toString().replaceAll(RegExp(r'/+$'), '')}$path');

/// [id] as one path segment.
String pathSegment(String id) => Uri.encodeComponent(id);

/// The app's headers, built afresh, and [accept].
Future<Map<String, String>> requestHeaders(HeadersBuilder? headers, {String accept = 'application/json'}) async => {
      if (headers != null) ...await headers(),
      'Accept': accept,
    };

/// A JSON request: [body], when given, is encoded with its content type.
Future<http.Request> jsonRequest(HeadersBuilder? headers, String method, Uri url, [Map<String, Object?>? body]) async {
  final req = http.Request(method, url)..headers.addAll(await requestHeaders(headers));
  if (body != null) {
    req.headers['Content-Type'] = 'application/json';
    req.body = jsonEncode(body);
  }
  return req;
}

/// Sends [req], waiting at most [timeout] for the answer to start and again
/// to finish arriving. Any failure is a [GoLaravelNetworkError].
Future<http.Response> sendRequest(http.Client client, http.BaseRequest req, Duration timeout) async {
  try {
    return await http.Response.fromStream(await client.send(req).timeout(timeout)).timeout(timeout);
  } catch (err) {
    throw GoLaravelNetworkError(err);
  }
}

/// Throws the [GoLaravelHttpError] of an answer that is not 2xx: the body's
/// `error` code, its `notice` (else `message`), and Retry-After.
void checkStatus(http.Response resp) {
  if (resp.statusCode >= 200 && resp.statusCode < 300) return;
  final e = _body(resp);
  final m = e is Map ? e : const {};
  final code = m['error'], notice = m['notice'], message = m['message'];
  final ra = int.tryParse(resp.headers['retry-after'] ?? '');
  throw GoLaravelHttpError(
    resp.statusCode,
    code is String ? code : 'http_error',
    notice is String ? notice : (message is String ? message : ''),
    ra != null && ra > 0 ? ra : null,
  );
}

/// The JSON object of a 2xx answer; otherwise throws its error.
Map<String, dynamic> decodeJson(http.Response resp) {
  checkStatus(resp);
  final json = _body(resp);
  if (json is! Map) throw GoLaravelHttpError(resp.statusCode, 'bad_response', 'expected a JSON object');
  return json.cast<String, dynamic>();
}

/// Runs a fromJson; a body of the wrong shape is a `bad_response`
/// [GoLaravelHttpError], not a TypeError.
T parseJson<T>(T Function() fromJson) {
  try {
    return fromJson();
  } on TypeError catch (err) {
    throw GoLaravelHttpError(200, 'bad_response', '$err');
  } on FormatException catch (err) {
    throw GoLaravelHttpError(200, 'bad_response', err.message);
  }
}

Object? _body(http.Response resp) {
  try {
    return resp.bodyBytes.isEmpty ? null : jsonDecode(utf8.decode(resp.bodyBytes));
  } catch (_) {
    return null;
  }
}
