import 'package:web/web.dart' as web;

/// What the page the app was served in says about itself.
String? pageMeta(String name) => web.document.querySelector('meta[name="$name"]')?.getAttribute('content');

/// Loads the page again. The server sends the newest build.
Future<void> reloadPage() async => web.window.location.reload();
