// GuideNavigator: the app's routes, as the walkthrough overlay sees them.

import 'package:flutter/foundation.dart';

/// What the app gives the overlay about its navigation, whatever router it
/// uses: the current path, a signal when it changes, and a way to open a
/// path. `SupportGuide` hands it to `GuideMarks.navigator`, through which
/// `GuideTarget.link` opens its path.
abstract class GuideNavigator {
  /// The current route path, without query or fragment, e.g. `/invoices/new`.
  String get path;

  /// Notifies when [path] changes.
  Listenable get changes;

  /// Opens [path] the way the app's router does.
  Future<void> open(String path);
}
