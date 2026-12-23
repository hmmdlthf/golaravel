import 'signal_stub.dart' if (dart.library.js_interop) 'signal_web.dart';

/// The loading screen GoLaravel puts in the page before a Flutter web app
/// starts (`flutter.LoadingConfig` in Go).
///
/// It leaves by itself on the app's first frame. An app whose first frame is
/// only another loader (it still has to fetch its data) keeps the page's
/// screen instead:
///
/// ```dart
/// AppLoading.hold();      // before the first frame, e.g. in initState
/// AppLoading.release();   // when there is something to show
/// ```
///
/// Does nothing off the web, or on a page without a loading screen.
abstract final class AppLoading {
  /// Keeps the loading screen after the first frame, until [release].
  static void hold() => signal('gfl-app-loading');

  /// Fades the loading screen out.
  static void release() => signal('gfl-app-ready');
}
