// GuideNavigator: the app's routes, as the walkthrough overlay sees them.

import 'dart:async';

import 'package:flutter/widgets.dart';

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

/// A [GuideNavigator] for apps that use `Navigator` named routes: add it to
/// `MaterialApp.navigatorObservers` and give it to `SupportGuide`.
///
/// [path] is the name of the topmost named route, without query or
/// fragment ([initialPath] before there is one), so unnamed popups
/// (dialogs, sheets, menus) keep the page's path. [changes] notifies, after
/// the current frame's work, on every route change, a popup's too: a
/// notification with the same [path] tells the walk the topmost route
/// changed. [open] pushes the named route.
class GuideRouteObserver extends NavigatorObserver implements GuideNavigator {
  GuideRouteObserver({String initialPath = '/'}) : _initial = initialPath;

  final String _initial;
  final _routes = <Route<dynamic>>[];
  final _changes = _Changes();
  bool _scheduled = false;

  @override
  String get path {
    for (final r in _routes.reversed) {
      final name = r.settings.name;
      if (name != null && name.isNotEmpty) return stripPath(name);
    }
    return _initial;
  }

  @override
  Listenable get changes => _changes;

  @override
  Future<void> open(String path) async {
    final nav = navigator;
    if (nav == null) return;
    // pushNamed's future completes when the route is popped: not awaited.
    unawaited(nav.pushNamed<Object?>(path));
  }

  @override
  void didPush(Route<dynamic> route, Route<dynamic>? previousRoute) {
    _routes.add(route);
    _changed();
  }

  @override
  void didPop(Route<dynamic> route, Route<dynamic>? previousRoute) {
    _routes.remove(route);
    _changed();
  }

  @override
  void didRemove(Route<dynamic> route, Route<dynamic>? previousRoute) {
    _routes.remove(route);
    _changed();
  }

  @override
  void didReplace({Route<dynamic>? newRoute, Route<dynamic>? oldRoute}) {
    final i = oldRoute == null ? -1 : _routes.indexOf(oldRoute);
    if (newRoute != null) {
      if (i >= 0) {
        _routes[i] = newRoute;
      } else {
        _routes.add(newRoute);
      }
    } else if (i >= 0) {
      _routes.removeAt(i);
    }
    _changed();
  }

  // The navigator reports routes while it builds: listeners hear of them
  // once that work is over.
  void _changed() {
    if (_scheduled) return;
    _scheduled = true;
    scheduleMicrotask(() {
      _scheduled = false;
      _changes.ping();
    });
  }
}

class _Changes extends ChangeNotifier {
  void ping() => notifyListeners();
}

/// [path] without its query or fragment.
String stripPath(String path) {
  final i = path.indexOf(RegExp('[?#]'));
  return i < 0 ? path : path.substring(0, i);
}
