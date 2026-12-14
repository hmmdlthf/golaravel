// Client for pkg/guide's routes (guide.Mount), for apps that sign in with
// bearer tokens. UI-free; the walkthrough overlay is built on it.

import 'package:http/http.dart' as http;

import '../errors.dart';
import '../features.dart' show HeadersBuilder;
import '../http_json.dart';
import '../support/models.dart';
import 'models.dart';

/// Talks to the guide routes mounted at [baseUrl].
///
/// ```dart
/// final guide = GuideClient(
///   baseUrl: Uri.parse('https://pos.example.com/app/guide'),
///   headers: () async => {'Authorization': 'Bearer ${await token()}'},
/// );
/// final state = await guide.walk(lang: 'en');
/// ```
///
/// [headers] is called afresh for every request; nothing is stored, and no
/// token is put in a URL. Failures throw [GoLaravelHttpError] (the server's
/// `error` code, e.g. `not_found` for a walk that ended or a switch turned
/// off, and `retryAfter` from a 429) or [GoLaravelNetworkError] (offline,
/// DNS, TLS, [timeout]).
class GuideClient {
  GuideClient({
    required this.baseUrl,
    HeadersBuilder? headers,
    http.Client? client,
    this.timeout = const Duration(seconds: 30),
  })  : _headers = headers,
        _client = client ?? http.Client(),
        _ownsClient = client == null;

  /// Most actions one [actions] call sends, as the server allows.
  static const maxActions = 50;

  /// Where `guide.Mount` serves the routes, e.g. `https://host/app/guide`.
  final Uri baseUrl;

  /// Per request, for the answer to start and to finish arriving.
  final Duration timeout;

  final HeadersBuilder? _headers;
  final http.Client _client;
  final bool _ownsClient;

  /// The switch, the user's walk on their open ticket (or on [ticketId] when
  /// it is theirs and open), and the overlay's labels in [lang].
  Future<GuideState> walk({String? ticketId, String? lang}) async {
    final query = {if (ticketId != null) 'ticket': ticketId, if (lang != null) 'lang': lang};
    var url = urlUnder(baseUrl, '/walk');
    if (query.isNotEmpty) url = url.replace(queryParameters: query);
    final json = await _json('GET', url);
    return parseJson(() => GuideState.fromJson(json));
  }

  /// Reports the screen and returns what to do next on it.
  Future<GuidePlan> plan(String walkId, GuidePage page) async {
    final json = await _json('POST', _walkUrl(walkId, '/plan'), page.toJson());
    return parseJson(() => GuidePlan.fromJson(json));
  }

  /// Reports what happened. More than [maxActions] throws [ArgumentError]
  /// and sends nothing.
  Future<void> actions(String walkId, List<GuideAction> list) async {
    if (list.length > maxActions) {
      throw ArgumentError.value(list.length, 'list', 'at most $maxActions actions per request');
    }
    await _none('POST', _walkUrl(walkId, '/actions'), {
      'actions': [for (final a in list) a.toJson()],
    });
  }

  /// Switches the walk to [mode] (`guide` or `do`); returns it as it is now.
  Future<SupportWalk> mode(String walkId, String mode) async {
    final json = await _json('POST', _walkUrl(walkId, '/mode'), {'mode': mode});
    return parseJson(() => SupportWalk.fromJson(json));
  }

  /// Ends the walk as [state], e.g. `done`, `stopped`, `left`, `mismatch`.
  Future<void> end(String walkId, String state) => _none('POST', _walkUrl(walkId, '/end'), {'state': state});

  /// Closes the HTTP client if this created it.
  void close() {
    if (_ownsClient) _client.close();
  }

  Uri _walkUrl(String id, String suffix) => urlUnder(baseUrl, '/walks/${pathSegment(id)}$suffix');

  Future<http.Response> _send(String method, Uri url, Map<String, Object?>? body) async =>
      sendRequest(_client, await jsonRequest(_headers, method, url, body), timeout);

  Future<Map<String, dynamic>> _json(String method, Uri url, [Map<String, Object?>? body]) async =>
      decodeJson(await _send(method, url, body));

  /// A request answered with no body (204).
  Future<void> _none(String method, Uri url, Map<String, Object?> body) async =>
      checkStatus(await _send(method, url, body));
}
