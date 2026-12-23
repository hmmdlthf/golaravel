import 'package:web/web.dart' as web;

/// Sends [event] to the page's loading screen.
void signal(String event) => web.window.dispatchEvent(web.Event(event));
