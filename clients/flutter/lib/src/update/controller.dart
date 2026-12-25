import 'dart:async';
import 'dart:convert';

import 'package:flutter/foundation.dart';
import 'package:flutter/scheduler.dart';
import 'package:flutter/widgets.dart';
import 'package:http/http.dart' as http;

import '../features.dart' show HeadersBuilder;
import 'page_stub.dart' if (dart.library.js_interop) 'page_web.dart' as page;

/// A newer version than the one running (`appupdate.CheckResult` in Go).
@immutable
class AppUpdate {
  const AppUpdate({
    this.required = false,
    this.version = '',
    this.buildId = '',
    this.title = '',
    this.message = '',
    this.notes = '',
    this.url = '',
  });

  factory AppUpdate.fromJson(Map<String, dynamic> json) {
    String text(String key) => json[key] is String ? json[key] as String : '';
    return AppUpdate(
      required: json['force_update'] == true,
      version: text('latest_version'),
      buildId: text('build_id'),
      title: text('title'),
      message: text('message'),
      notes: text('release_notes'),
      url: text('update_url'),
    );
  }

  /// The app can't be used until it is updated.
  final bool required;
  final String version, buildId, title, message, notes;

  /// Where an installed app gets the new version; empty in a browser.
  final String url;

  String get _key => '$version|$buildId|$required';
}

/// Asks the server whether a newer version of this app is out
/// (`pkg/appupdate`), and holds the answer back while the user is in the
/// middle of something. [AppUpdateGate] shows it.
///
/// In a browser the running version is the page's (`flutter.ServeWeb` writes
/// it there) and updating is a reload. An installed app gives its [version]
/// and [build], or is built with
/// `--dart-define=APP_VERSION=1.4.0 --dart-define=APP_BUILD=14`, and updating
/// opens the address the server gives.
class AppUpdateController extends ChangeNotifier with WidgetsBindingObserver {
  AppUpdateController({
    required this.url,
    this.app = '',
    String? version,
    int? build,
    String? buildId,
    String? platform,
    this.headers,
    http.Client? client,
    this.openUrl,
    Future<void> Function()? reload,
    this.interval = const Duration(minutes: 5),
    this.remindAfter = const Duration(hours: 4),
    this.settle = const Duration(seconds: 2),
  })  : platform = platform ?? (kIsWeb ? 'web' : defaultTargetPlatform.name.toLowerCase()),
        version = version ?? page.pageMeta('app-version') ?? const String.fromEnvironment('APP_VERSION'),
        build = build ?? const int.fromEnvironment('APP_BUILD'),
        buildId = buildId ?? page.pageMeta('app-build-id') ?? '',
        _reload = reload ?? page.reloadPage,
        _client = client ?? http.Client(),
        _ownClient = client == null;

  /// The check route, e.g. `https://shop.example.com/api/app-update`.
  final Uri url;

  /// Which of the server's apps this is, when it has several.
  final String app;
  final String platform, version, buildId;
  final int build;
  final HeadersBuilder? headers;

  /// Opens [AppUpdate.url]: a store page or a download. False when it can't;
  /// the user then sees the address.
  final Future<bool> Function(String url)? openUrl;

  /// How often to ask, until the server says otherwise.
  final Duration interval;

  /// "Later" hides the message this long.
  final Duration remindAfter;

  /// How long after the last [hold] ends the message waits, so that it does
  /// not appear between two steps of the same work.
  final Duration settle;

  /// Called just before the page reloads, e.g. to put the screen the user is
  /// on in the address, so that the new version opens there.
  VoidCallback? beforeReload;

  final Future<void> Function() _reload;
  final http.Client _client;
  final bool _ownClient;

  bool get isWeb => platform == 'web';

  AppUpdate? _found;
  Duration? _serverInterval;
  Timer? _poll, _settling, _reminder;
  DateTime? _lastCheck;
  String? _laterKey;
  int _holds = 0;
  bool _started = false, _disposed = false, _applying = false, _unreachable = false;
  Future<bool>? _checking;
  String? _failedUrl;

  /// The newer version, whether it is shown now or not.
  AppUpdate? get found => _found;

  /// The update to show now: null when there is none, while something is
  /// unfinished ([hold]), or after [later].
  AppUpdate? get shown {
    final f = _found;
    if (f == null || _holds > 0 || _settling != null) return null;
    if (!f.required && _laterKey == f._key) return null;
    return f;
  }

  /// The reload is under way.
  bool get applying => _applying;

  /// The address of the new version, when this device couldn't open it.
  String? get failedUrl => _failedUrl;

  /// The server did not answer when the user pressed the button, so nothing
  /// was reloaded.
  bool get unreachable => _unreachable;

  /// Whether something keeps the message back.
  bool get held => _holds > 0;

  /// Starts asking: now, every [interval], and when the user comes back.
  void start() {
    if (_started || _disposed) return;
    // nothing to compare: an app that doesn't know its version
    if (version.isEmpty && buildId.isEmpty && build == 0) return;
    _started = true;
    WidgetsBinding.instance.addObserver(this);
    unawaited(check());
  }

  /// Stops asking, until [start].
  void stop() {
    if (_started) WidgetsBinding.instance.removeObserver(this);
    _started = false;
    _poll?.cancel();
    _settling?.cancel();
    _settling = null;
    _reminder?.cancel();
    _laterKey = null;
  }

  /// Keeps the message back while the user has unfinished work that a reload
  /// would lose, such as a sale. Call the result once it is done.
  VoidCallback hold() {
    _holds++;
    _settling?.cancel();
    _settling = null;
    _changed();
    var released = false;
    return () {
      if (released || _disposed) return;
      released = true;
      if (--_holds > 0 || !_started) return;
      _settling = Timer(settle, () {
        _settling = null;
        _changed();
      });
    };
  }

  /// Asks the server now. False when it can't be reached: what is known
  /// stays.
  Future<bool> check() => _checking ??= _check().whenComplete(() => _checking = null);

  Future<bool> _check() async {
    if (_disposed) return false;
    _lastCheck = DateTime.now();
    try {
      final resp = await _client.get(
        url.replace(queryParameters: {
          ...url.queryParameters,
          'platform': platform,
          if (app.isNotEmpty) 'app': app,
          if (version.isNotEmpty) 'version': version,
          if (build > 0) 'build': '$build',
          if (buildId.isNotEmpty) 'build_id': buildId,
        }),
        headers: {if (headers != null) ...await headers!(), 'Accept': 'application/json'},
      ).timeout(const Duration(seconds: 20));
      final json = resp.statusCode == 200 ? jsonDecode(utf8.decode(resp.bodyBytes)) : null;
      if (json is! Map<String, dynamic>) return false;
      if (!_disposed) {
        final seconds = json['check_interval_seconds'];
        if (seconds is int && seconds > 0) _serverInterval = Duration(seconds: seconds);
        _set(json['update_available'] == true ? AppUpdate.fromJson(json) : null);
      }
      return true;
    } catch (_) {
      // offline, or the server is restarting with the new version
      return false;
    } finally {
      if (_started && !_disposed) {
        _poll?.cancel();
        _poll = Timer(_serverInterval ?? interval, check);
      }
    }
  }

  void _set(AppUpdate? update) {
    if (update?._key == _found?._key) return;
    _found = update;
    _failedUrl = null;
    _unreachable = false;
    _changed();
  }

  /// Hides the message for [remindAfter]. A required update stays.
  void later() {
    final f = _found;
    if (f == null || f.required) return;
    _laterKey = f._key;
    _reminder?.cancel();
    _reminder = Timer(remindAfter, () {
      _laterKey = null;
      _changed();
    });
    _changed();
  }

  /// Updates: reloads the page, or opens where the new version is. A page is
  /// only reloaded when the server answers: without it the reload would fail,
  /// or bring the old version back from the device.
  Future<void> apply() async {
    final f = _found;
    if (f == null || _applying) return;
    _applying = true;
    _failedUrl = null;
    _unreachable = false;
    _changed();
    try {
      if (isWeb) {
        if (await check()) {
          beforeReload?.call();
          await _reload();
        } else {
          _unreachable = true;
        }
      } else if (f.url.isNotEmpty && !(await openUrl?.call(f.url) ?? false)) {
        _failedUrl = f.url;
      }
    } catch (_) {
      if (f.url.isNotEmpty) _failedUrl = f.url;
    } finally {
      _applying = false;
      _changed();
    }
  }

  @override
  void didChangeAppLifecycleState(AppLifecycleState state) {
    if (state != AppLifecycleState.resumed) return;
    final last = _lastCheck;
    // switching windows back and forth is not a reason to ask each time
    if (last != null && DateTime.now().difference(last) < const Duration(minutes: 1)) return;
    unawaited(check());
  }

  void _changed() {
    if (_disposed) return;
    // a screen may call hold() while it is being built, when nothing above
    // it can be drawn again yet
    if (SchedulerBinding.instance.schedulerPhase == SchedulerPhase.persistentCallbacks) {
      SchedulerBinding.instance.addPostFrameCallback((_) {
        if (!_disposed) notifyListeners();
      });
      return;
    }
    notifyListeners();
  }

  @override
  void dispose() {
    stop();
    _disposed = true;
    if (_ownClient) _client.close();
    super.dispose();
  }
}

/// Holds the update message back while a dialog, sheet or menu is open: what
/// is typed in it would be lost by a reload. One per navigator, in
/// `navigatorObservers`.
class AppUpdateRouteObserver extends NavigatorObserver {
  AppUpdateRouteObserver(this.updates);

  final AppUpdateController updates;
  final _open = <Route<dynamic>, VoidCallback>{};

  void _add(Route<dynamic>? route) {
    if (route is PopupRoute) _open.putIfAbsent(route, updates.hold);
  }

  void _remove(Route<dynamic>? route) => _open.remove(route)?.call();

  @override
  void didPush(Route<dynamic> route, Route<dynamic>? previousRoute) => _add(route);

  @override
  void didPop(Route<dynamic> route, Route<dynamic>? previousRoute) => _remove(route);

  @override
  void didRemove(Route<dynamic> route, Route<dynamic>? previousRoute) => _remove(route);

  @override
  void didReplace({Route<dynamic>? newRoute, Route<dynamic>? oldRoute}) {
    _add(newRoute);
    _remove(oldRoute);
  }
}
