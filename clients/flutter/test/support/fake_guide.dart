// Fakes for the walk runner and SupportGuide tests: a GuideClient whose
// routes answer from fields and log every call, and a GuideNavigator the
// test drives.
import 'dart:async';

import 'package:flutter/foundation.dart';
import 'package:golaravel/golaravel.dart';
import 'package:http/http.dart' as http;
import 'package:http/testing.dart';

SupportWalk aWalk({
  String id = 'w1',
  int rev = 1,
  String path = '/invoices/new',
  String mode = 'guide',
  String state = 'active',
  List<String> need = const [],
}) =>
    SupportWalk(
      id: id,
      rev: rev,
      screen: 'invoices.new',
      title: 'New invoice',
      path: path,
      mode: mode,
      state: state,
      need: need,
    );

GuideStep step(String control, String verb, {String value = '', String say = ''}) =>
    GuideStep(control: control, verb: verb, value: value, say: say);

GuidePlan steps(List<GuideStep> list) => GuidePlan(result: 'steps', steps: list);

/// A [GuideClient] whose routes answer from fields; [calls] logs them.
/// [plans] answer `plan` in order: a [GuidePlan] is returned, anything else
/// thrown; with none left the plan never answers.
class FakeGuideClient extends GuideClient {
  FakeGuideClient()
      : super(
          baseUrl: Uri.parse('https://api.test/app/guide'),
          client: MockClient((_) async => http.Response('unexpected', 500)),
        );

  GuideState state = const GuideState(sw: GuideSwitch.all, labels: {}, lang: 'en');
  Object? walkError;
  final plans = <Object>[];

  /// Answers `mode` in order: a [SupportWalk] or a `Future<SupportWalk>` is
  /// returned, anything else thrown; with none left it answers the walk in
  /// the mode asked for.
  final modes = <Object>[];
  final pages = <GuidePage>[];
  final batches = <List<GuideAction>>[];
  final calls = <String>[];

  List<GuideAction> get actionsSent => [for (final b in batches) ...b];

  @override
  Future<GuideState> walk({String? ticketId, String? lang}) async {
    calls.add('walk $ticketId $lang');
    final e = walkError;
    if (e != null) throw e;
    return state;
  }

  @override
  Future<GuidePlan> plan(String walkId, GuidePage page) async {
    calls.add('plan $walkId ${page.path}');
    pages.add(page);
    if (plans.isEmpty) return Completer<GuidePlan>().future;
    final a = plans.removeAt(0);
    if (a is GuidePlan) return a;
    if (a is Future<GuidePlan>) return a;
    throw a;
  }

  @override
  Future<void> actions(String walkId, List<GuideAction> list) async {
    if (list.length > GuideClient.maxActions) throw ArgumentError('too many');
    calls.add('actions $walkId ${list.length}');
    batches.add(list);
  }

  @override
  Future<SupportWalk> mode(String walkId, String mode) async {
    calls.add('mode $walkId $mode');
    if (modes.isEmpty) return aWalk(id: walkId, mode: mode);
    final a = modes.removeAt(0);
    if (a is SupportWalk) return a;
    if (a is Future<SupportWalk>) return a;
    throw a;
  }

  @override
  Future<void> end(String walkId, String state) async {
    calls.add('end $walkId $state');
  }

  List<String> get ends => [for (final c in calls) if (c.startsWith('end ')) c];
  int get planCount => pages.length;
}

/// A [GuideNavigator] the test drives: [go] is the app's own navigation;
/// [open] (the walk's) follows the path unless [follow] is off.
class FakeNav implements GuideNavigator {
  FakeNav(this._path);

  String _path;
  final _changes = ValueNotifier<int>(0);
  final opened = <String>[];
  bool follow = true;

  @override
  String get path => _path;

  @override
  Listenable get changes => _changes;

  /// Navigates to [p], as the app's own navigation does.
  void go(String p) {
    _path = p;
    _changes.value++;
  }

  /// The topmost route changed, the path did not (a popup).
  void bump() => _changes.value++;

  @override
  Future<void> open(String p) async {
    opened.add(p);
    if (follow) go(p);
  }
}
