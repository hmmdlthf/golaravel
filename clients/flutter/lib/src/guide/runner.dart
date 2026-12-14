// GuideWalkRunner: the walk logic of pkg/guide/assets/guide.js, without
// widgets. It reads the screen through GuideMarks, talks to the server
// through GuideClient and publishes a GuideView for GuideOverlay.
//
// Map (guide.js names):
// - the walk:      start (startup), onWalk, _begin (arrive, begin), _replan,
//                  _getThere, _showNeed, _plan, _runNext, _afterPress,
//                  _checkControl, _mismatch, _stepDone, _end, _closing,
//                  _teardown; _onNavigation and routeChanged (page loads)
// - a step:        _perform (picks a performer by mode: _guideStep for
//                  "guide", _doStep for "do")
// - do-it mode:    runner_do.dart: _doStep, _userOnly, _recheck,
//                  _handOver, _act, _write, _confirmPress, _filledPairs,
//                  _postMode, _takeOver/_onTouch, _reusable, _doItForMe
// - the server:    _report, _flush, _post
//
// Safety: a control's value is never sent or stored; the one place one is
// read is _filledPairs, for the "Press it" bubble only. The plan's step
// values are dropped for private and custom controls. Only marks of the
// topmost route (GuideMarks.current) are reported or acted on. In do mode
// the runner decides from the mark, at the moment it acts, whether a
// control is a commit, private or custom; never from the plan. Only the
// user's tap on "Press it" lets it press a commit.

import 'dart:async';
import 'dart:math' as math;

import 'package:flutter/scheduler.dart';
import 'package:flutter/widgets.dart';

import '../errors.dart';
import '../support/controller.dart';
import '../support/models.dart';
import 'client.dart';
import 'marks.dart';
import 'models.dart';
import 'navigator.dart';
import 'view.dart';

part 'runner_do.dart';

/// English fallbacks; `GET /walk` sends the labels in the user's language
/// (guide.js's labels).
const guideLabels = <String, String>{
  'step': 'Step {n} of {m}',
  'stop': 'Stop',
  'take_me': 'Take me there',
  'need': 'I need a little more from you.',
  'tell_me': 'Tell me in the chat, then I will go on.',
  'your_turn': 'Your turn',
  'next': 'Next',
  'planning': 'Working out the next steps...',
  'ended': 'The walk has ended.',
  'do_it': 'Do it for me',
  'press_it': 'Press it',
  'myself': 'I will do it myself',
  'about_to_press': 'About to press: {label}',
  'close': 'Close',
};

const _poll = Duration(milliseconds: 100); // between looks for a missing control
const _maxSay = 200;

/// How a step ended, for the report and the done keys.
class _Outcome {
  const _Outcome(this.detail, {this.keep = false, this.kind = 'step'});

  final String detail;

  /// The report's kind: `step`, or `press` for a commit pressed after
  /// "Press it".
  final String kind;

  /// Adds the control to the walk's done keys.
  final bool keep;
}

const _complete = _Outcome('done', keep: true);

/// A performer carries out one step and calls finish once.
typedef _Finish = void Function(String by, _Outcome outcome);

/// What the overlay is doing, for route changes and the chat.
enum _Phase { none, there, planning, step, need }

/// The running walk (guide.js's state).
class _Walk {
  _Walk(this.info, {required this.mode, required this.server, required this.local, required this.page});

  SupportWalk info;
  String get id => info.id;
  int get rev => info.rev;
  String get title => info.title;
  String get path => info.path;

  /// The mode the overlay runs the walk in.
  String mode;

  /// The last mode the server gave.
  String server;

  /// `guide`: this app runs the walk as guide whatever the server's mode.
  String local;

  List<GuideStep> steps = const [];
  Map<String, String> kinds = const {};
  Set<String> userOnly = const {};
  Map<String, Object> planEls = const {};
  int index = 0;
  final done = <String>[];

  /// The path the walk last planned on (or led from); empty while it has
  /// only been on ignored paths.
  String page;

  /// A path change now is the walk's (a press, "Take me there", a link).
  bool expecting = false;

  /// Still getting to the walk's screen.
  bool there = false;

  /// The path of the last mismatch.
  String mismatch = '';

  /// Keys the overlay filled on this page, for the "Press it" list.
  final filled = <String>[];
}

/// Runs the walks of one app: takes them up from `GET /walk` and from the
/// chat, plans each screen, shows one step at a time and reports what
/// happened. `SupportGuide` owns one; [view] is what `GuideOverlay` draws.
class GuideWalkRunner extends ChangeNotifier {
  GuideWalkRunner({
    required this.client,
    required this.marks,
    required GuideNavigator navigator,
    required this.chat,
    this.openChat,
    this.closeChat,
    this.ignorePaths = const [],
    this.mismatchWait = const Duration(seconds: 3),
    this.doBeat = const Duration(milliseconds: 350),
    this.stepSettle = const Duration(milliseconds: 300),
    this.pressSettle = const Duration(milliseconds: 1500),
  })  : _navigator = navigator,
        _lastPath = navigator.path {
    navigator.changes.addListener(_onNavigation);
  }

  final GuideClient client;
  final GuideMarks marks;

  /// The app's navigation. Setting another one (e.g. a wrapper the app
  /// built again) moves the walk's listener to it and keeps the walk; a
  /// different path there is taken as a navigation.
  GuideNavigator get navigator => _navigator;
  GuideNavigator _navigator;
  set navigator(GuideNavigator n) {
    if (identical(n, _navigator)) return;
    _navigator.changes.removeListener(_onNavigation);
    _navigator = n;
    marks.navigator = n;
    if (_disposed) return;
    n.changes.addListener(_onNavigation);
    if (!_samePath(n.path, _lastPath)) _onNavigation();
  }
  final SupportChatController chat;

  /// Shows the chat (for a `need`), and gives it back after a walk.
  VoidCallback? openChat;

  /// Hides the chat when a walk starts or goes on from it.
  VoidCallback? closeChat;

  /// Paths the app may go to without ending the walk (e.g. a chat route).
  List<String> ignorePaths;

  /// How long a missing step control may take to appear.
  final Duration mismatchWait;

  /// How long do-it shows a step before it acts.
  final Duration doBeat;

  /// After a press, before the next step shows.
  final Duration stepSettle;

  /// After a press that was the plan's last step, before planning again.
  final Duration pressSettle;

  final _labels = Map<String, String>.of(guideLabels);
  String _lang = '';
  GuideSwitch _switch = GuideSwitch.guide;
  bool _ready = false;
  bool _off = false;
  SupportWalk? _pending;

  _Walk? _w;
  GuideView? _view;
  _Phase _phase = _Phase.none;
  int _planSeq = 0;
  bool _planning = false;

  /// What to show again when the overlay may act again (chat closed, back
  /// from an ignored path).
  VoidCallback? _resume;
  bool _replanOnWake = false;
  bool _chatOpen = false;
  bool _chatKnown = false;
  bool _ignored = false;
  bool _bare = false; // the topmost route has no marks: a popup over the step
  bool _foreground = true;
  bool _minimized = false; // the walk closed the chat

  // Do-it (runner_do.dart).
  _Doing? _doing; // the do-it step about to be done: its beat, or "Press it"
  _Doing? _acting; // a write on its way: its answer finishes the step
  bool _userTurn = false; // a do-it step was handed to the user
  bool _switching = false; // a "Do it for me" request is on its way
  bool _touched = false; // the user touched the app while it was

  String _lastPath;
  bool _navScheduled = false;
  Set<Object> _seen = const {}; // the marks the last plan or getThere saw

  final _timers = <Timer>{};
  Timer? _routeTimer;
  final _subs = <StreamSubscription<void>>[];

  final _reports = <GuideAction>[];
  bool _flushScheduled = false;
  Future<void> _sending = Future.value();
  bool _disposed = false;

  /// What the overlay shows; null for nothing (no walk, the chat open, an
  /// ignored path, a popup without marks).
  GuideView? get view => _chatOpen || _ignored || _bare ? null : _view;

  /// The overlay's texts: the server's, else English.
  Map<String, String> get labels => Map.unmodifiable(_labels);

  /// The labels' language.
  String get lang => _lang.isNotEmpty ? _lang : chat.language;

  /// The running walk; null when there is none.
  SupportWalk? get walk => _w?.info;

  /// The mode the walk runs in here: `do` only when the server says do,
  /// the switch allows it and the user has not taken the walk back
  /// ([local]); else `guide`.
  String get mode => _w?.mode ?? 'guide';

  /// `guide` when this app runs the walk as guide whatever the server's
  /// mode (the user took it back, or it was adopted on start); else empty.
  String get local => _w?.local ?? '';

  /// The user pressed a key or touched the app outside the bubble
  /// (`SupportGuide` calls this). During do-it it gives the walk back to
  /// the user: guide mode from the current step on.
  void userInput() => _guard(_onTouch);

  // ---- entry points ----

  /// Asks the server for the switch, the labels and an open walk, and takes
  /// that walk up as adopted (a do walk runs as guide here until the user
  /// asks for do-it).
  Future<void> start() async {
    GuideState? s;
    try {
      s = await client.walk(ticketId: chat.current?.id, lang: chat.language);
    } catch (_) {
      s = null;
    }
    if (_disposed) return;
    _ready = true;
    _guard(() {
      if (s != null) {
        if (s.sw == GuideSwitch.off) {
          _off = true;
          _pending = null;
          return;
        }
        _switch = s.sw;
        _labels.addAll(s.labels);
        _lang = s.lang;
      }
      final p = _pending;
      _pending = null;
      if (p != null) return onWalk(p);
      final w = s?.walk;
      if (w == null || !w.isOpen) return;
      _begin(w, adopted: true);
    });
  }

  /// A walk the chat announced: a new walk starts (the chat is closed); a
  /// known walk with a higher rev plans again, or shows its need when
  /// paused.
  void onWalk(SupportWalk w) => _guard(() {
        if (_off || _disposed || w.id.isEmpty) return;
        if (!_ready) {
          _pending = w;
          return;
        }
        if (w.state.isNotEmpty && !w.isOpen) return;
        final s = _w;
        if (s == null || s.id != w.id) return _begin(w, fromChat: true);
        if (w.rev <= s.rev) return;
        // A chat turn that switched the server from guide to do is the
        // user's own request for do-it: it lifts the local guide override.
        if (s.local == 'guide' && s.server == 'guide' && w.mode == 'do') s.local = '';
        s.info = w;
        if (w.mode.isNotEmpty) s.server = w.mode;
        s.mode = _modeOf(s.server, s.local);
        if (w.state == 'paused') return _showNeed(_needLabels(w.need));
        _minimize(); // the chat had the walk's need; the screen has it again
        if (_held) {
          _replanOnWake = true;
          return;
        }
        _replan();
      });

  /// Stop: ends the walk as `stopped`.
  void stop() => _guard(() => _end('stopped'));

  /// The chat opened or closed. While it is open the overlay shows nothing
  /// and takes no action; when it closes the current step shows again, or
  /// the walk plans again if a chat turn changed it.
  void setChatOpen(bool open) => _guard(() {
        _chatKnown = true;
        if (open == _chatOpen) return;
        _chatOpen = open;
        if (open) {
          _hold();
        } else {
          _wake();
        }
        _notify();
      });

  /// The app went to the background ([fg] false) or came back.
  void setForeground(bool fg) => _guard(() {
        if (fg == _foreground) return;
        _foreground = fg;
        // In the background no write or press happens (a beat that ends
        // there waits). Back in front, a do-it step that was about to act
        // starts again: it re-checks its control, waits a beat, then acts.
        final d = _doing;
        if (fg && _w?.mode == 'do' && _phase == _Phase.step && !_held && d != null && !d.confirm) _runNext();
      });

  /// The topmost route changed and the path did not (a dialog, sheet or
  /// menu opened or closed). With [GuideRouteObserver] this is called for
  /// you. A route without marks hides the overlay and keeps the step; one
  /// with other marks than planned plans again, after [stepSettle].
  void routeChanged() => _guard(() {
        final s = _w;
        if (s == null || _ignored || _held) return;
        if (_phase == _Phase.none || (_phase == _Phase.need && !_bare)) return;
        // A route that shows no marks over a marked screen hides the
        // overlay until it is known what it is.
        // One that was hidden stays so until the settle decides.
        if (_seen.isNotEmpty && marks.current().isEmpty) _goBare();
        _routeTimer?.cancel();
        _routeTimer = Timer(stepSettle, () => _guard(_routeSettled));
      });

  @override
  void dispose() {
    _disposed = true;
    _navigator.changes.removeListener(_onNavigation);
    _reset(); // forgets the walk without telling the server
    super.dispose();
  }

  // ---- helpers ----

  void _guard(void Function() fn) {
    try {
      fn();
    } catch (e, st) {
      FlutterError.reportError(FlutterErrorDetails(exception: e, stack: st, library: 'golaravel guide'));
      _fail();
    }
  }

  /// Ends the walk as failed; whatever throws on the way, the overlay is
  /// gone afterwards.
  void _fail() {
    try {
      if (_w != null) _end('failed');
    } catch (_) {
      // the teardown below still runs
    } finally {
      try {
        _teardown();
      } catch (_) {
        // nothing more to do
      }
    }
  }

  void _notify() {
    if (!_disposed) notifyListeners();
  }

  String _text(String key, [Map<String, Object> vars = const {}]) {
    var s = _labels[key] ?? key;
    vars.forEach((k, v) => s = s.split('{$k}').join('$v'));
    return s;
  }

  static String _trim(String p) => p.length > 1 ? p.replaceAll(RegExp(r'/+$'), '') : p;

  static bool _samePath(String a, String b) => _trim(stripPath(a)) == _trim(stripPath(b));

  bool _isIgnored(String p) => ignorePaths.any((i) => _samePath(i, p));

  String get _path => stripPath(navigator.path);

  /// The overlay may not act: the chat is open or the app is on an ignored
  /// path.
  bool get _held => _chatOpen || _ignored;

  void _later(Duration d, VoidCallback fn) {
    if (_disposed) return;
    late Timer t;
    t = Timer(d, () {
      _timers.remove(t);
      if (!_disposed) _guard(fn);
    });
    _timers.add(t);
  }

  void _listen(Stream<void> stream, VoidCallback fn) {
    _subs.add(stream.listen((_) => _guard(fn)));
  }

  /// Removes the current step's listeners and timers.
  void _clearStep() {
    for (final t in _timers) {
      t.cancel();
    }
    _timers.clear();
    // Not awaited: a sync broadcast stream's cancel may never complete.
    for (final s in _subs) {
      unawaited(s.cancel());
    }
    _subs.clear();
    _doing = null; // a do-it beat still pending finds itself cancelled
    _userTurn = false;
  }

  void _show(GuideView v) {
    _view = v;
    final target = v.target;
    if (target != null && !_held && target.context.mounted) {
      unawaited(Scrollable.ensureVisible(target.context, alignment: 0.5).catchError((Object _) {}));
    }
    _notify();
  }

  String _modeOf(String m, String local) => m == 'do' && _switch == GuideSwitch.all && local != 'guide' ? 'do' : 'guide';

  void _minimize() {
    if (_chatKnown && !_chatOpen) return;
    _minimized = true;
    closeChat?.call();
  }

  void _restore() {
    if (!_minimized) return;
    _minimized = false;
    if (_chatKnown && _chatOpen) return;
    openChat?.call();
  }

  /// The overlay stops acting (the chat opened, an ignored path).
  void _hold() {
    _clearStep();
    _routeTimer?.cancel();
    _bare = false;
  }

  /// The overlay may act again: re-plans after a new rev, else shows again
  /// what it was showing.
  void _wake() {
    if (_held || _w == null) return;
    if (_replanOnWake) {
      _replanOnWake = false;
      return _replan();
    }
    if (_planning) return; // the plan's answer goes on
    _resume?.call();
  }

  Set<Object> _identities(List<GuideMark> list) => {for (final m in list) m.identity};

  // ---- the server ----

  /// Queues an action: only fixed words and a control key, never a label,
  /// a value or screen text. Sent after the current work, in batches.
  void _report(String kind, String control, String verb, String by, String detail) {
    _reports.add(GuideAction(kind: kind, control: control, verb: verb, by: by, detail: detail));
    if (_flushScheduled) return;
    _flushScheduled = true;
    scheduleMicrotask(_flush);
  }

  void _flush() {
    _flushScheduled = false;
    final s = _w;
    if (s == null) {
      _reports.clear();
      return;
    }
    final list = List.of(_reports);
    _reports.clear();
    _post(s.id, list);
  }

  /// Sends [list] for walk [id], at most [GuideClient.maxActions] a
  /// request, one request after the other.
  void _post(String id, List<GuideAction> list) {
    for (var i = 0; i < list.length; i += GuideClient.maxActions) {
      final batch = list.sublist(i, math.min(i + GuideClient.maxActions, list.length));
      _sending = _sending.then((_) async {
        try {
          await client.actions(id, batch);
        } on GoLaravelHttpError catch (e) {
          if (_disposed) return;
          if (e.status == 404) {
            _guard(() => _gone(id));
          } else if (e.status == 429) {
            _guard(() => _endIf(id, 'failed'));
          }
        } catch (_) {
          // a lost report is not worth ending the walk for
        }
      });
    }
  }

  // ---- ending ----

  /// Forgets the walk and removes the overlay, without telling the server.
  void _reset() {
    _clearStep();
    _routeTimer?.cancel();
    _view = null;
    _w = null;
    _phase = _Phase.none;
    _reports.clear();
    _planSeq++;
    _planning = false;
    _resume = null;
    _replanOnWake = false;
    _bare = false;
    _seen = const {};
    _acting = null;
    _switching = false;
    _touched = false;
  }

  void _teardown() {
    _reset();
    _notify();
    _restore();
  }

  /// The walk ended elsewhere (404): quietly.
  void _gone(String id) {
    if (_w?.id == id) _teardown();
  }

  /// Tears the overlay down first, then tells the server (the reports
  /// still queued go first).
  void _end(String name) {
    final s = _w;
    if (s == null) return;
    final id = s.id;
    final list = List.of(_reports);
    _reports.clear();
    if (name == 'left') _minimized = false; // the user went elsewhere: the chat stays as it is
    _teardown();
    _post(id, list);
    _sending = _sending.then((_) => client.end(id, name).catchError((Object _) {}));
  }

  void _endIf(String id, String name) {
    if (_w?.id == id) _end(name);
  }

  /// Shows the stuck plan's say line after the walk ended (the server ended
  /// it and told the chat). Nothing is dimmed; Close removes the bubble.
  void _closing(String say) {
    final title = _w?.title ?? '';
    _reset();
    final line = cleanText(say, _maxSay);
    if (line.isEmpty) {
      _notify();
      return _restore();
    }
    _show(GuideView(
      count: title.isNotEmpty ? title : _text('ended'),
      text: line,
      free: true,
      buttons: [GuideButton(text: _text('close'), role: 'close', run: () => _guard(_teardown))],
    ));
  }

  // ---- the walk ----

  void _begin(SupportWalk w, {bool adopted = false, bool fromChat = false}) {
    _reset();
    final local = adopted && w.mode == 'do' ? 'guide' : '';
    _ignored = _isIgnored(_path);
    final s = _w = _Walk(
      w,
      mode: _modeOf(w.mode, local),
      server: w.mode,
      local: local,
      page: _ignored ? '' : _path,
    );
    if (fromChat) _minimize();
    if (_w != s) return; // closing the chat ended it
    if (w.state == 'paused') return _showNeed(_needLabels(w.need));
    _resume = _go;
    _go();
  }

  /// Plans on the walk's screen, else leads there. [settle]: the screen
  /// may still be building.
  void _go({bool settle = false}) {
    if (_samePath(_path, _w!.path)) return settle ? _planWhenBuilt() : _plan();
    _getThere();
  }

  /// After a new rev: still getting there, the walk keeps leading to the
  /// screen; on it (or past it), it plans.
  void _replan() {
    final s = _w!;
    if (s.there && !_samePath(_path, s.path)) return _getThere();
    _plan();
  }

  /// Leads to the walk's screen: a marked link to it is highlighted, or the
  /// bubble offers "Take me there".
  void _getThere() {
    _clearStep();
    final s = _w!;
    s.there = true;
    _phase = _Phase.there;
    _resume = _getThere;
    if (_held || _bare) return; // a markless popup: shown again when it closes
    s.page = _path;
    final now = marks.current();
    _seen = _identities(now);
    GuideMark? link;
    for (final m in now) {
      if (m.kind == 'link' && _samePath(m.path, s.path)) {
        link = m;
        break;
      }
    }
    if (link == null) {
      return _show(GuideView(
        count: s.title,
        dimAll: true,
        buttons: [GuideButton(text: _text('take_me'), role: 'take_me', run: () => _guard(_takeMe))],
      ));
    }
    final key = link.key;
    _show(GuideView(target: link, count: s.title, text: _text('your_turn')));
    _listen(link.userDone, () {
      s.expecting = true;
      if (!s.done.contains(key)) s.done.add(key);
      _report('step', key, 'press', 'user', 'done');
      // A tap that opens nothing leaves nothing pending.
      _later(pressSettle, () => s.expecting = false);
    });
  }

  void _takeMe() {
    final s = _w;
    if (s == null || _phase != _Phase.there) return;
    s.expecting = true;
    unawaited(_navigator.open(s.path).catchError((Object _) {}));
    // An open that changes nothing leaves nothing pending.
    _later(pressSettle, () => s.expecting = false);
  }

  /// The labels of the controls [keys] names, read from the screen now;
  /// a key with no mark on screen shows as itself.
  List<String> _needLabels(List<String> keys) {
    final byKey = {for (final m in marks.current()) m.key: m.label};
    return [for (final k in keys) (byKey[k] ?? '').isNotEmpty ? byKey[k]! : k];
  }

  /// The walk waits on the chat: the bubble lists what is needed, nothing
  /// is dimmed, and the chat is opened.
  void _showNeed(List<String> need, {bool open = true}) {
    _clearStep();
    _phase = _Phase.need;
    _resume = () => _showNeed(need, open: false);
    if (_held) return;
    if (_bare) {
      // A markless popup: shown again when it closes, and the chat opened
      // then (it was never shown for this need).
      if (open) _resume = () => _showNeed(need);
      return;
    }
    _show(GuideView(count: _text('need'), list: need, after: _text('tell_me'), free: true));
    if (open) {
      _minimized = false;
      if (!(_chatKnown && _chatOpen)) openChat?.call();
    }
  }

  /// Plans the current screen. [afterPress]: the plan that follows a press
  /// (the plan's last step); a path change until its answer is shown is
  /// the press's (a save that navigates once a slow request is done).
  void _plan({bool afterPress = false}) {
    _clearStep();
    final s = _w!;
    final seq = ++_planSeq;
    _planning = false;
    _phase = _Phase.planning;
    // Held (the chat, a markless popup): it resumes as the same plan, so a
    // post-press plan still owns the press's path change.
    _resume = afterPress ? () => _plan(afterPress: true) : _plan;
    if (_held || _bare) return; // a markless popup: shown again when it closes
    s.there = false;
    final path = _path;
    if (!_samePath(s.page, path)) {
      s.mismatch = '';
      s.filled.clear();
    }
    s.page = path;
    // No path change happened since: a later one is not the walk's, unless
    // the press this plan follows has not shown its effect yet.
    if (!afterPress) s.expecting = false;
    _show(GuideView(count: s.title, text: _text('planning'), dimAll: true));
    final list = marks.current();
    _seen = _identities(list);
    final page = marks.page(path, List.of(s.done));
    final kinds = <String, String>{};
    final userOnly = <String>{};
    for (final c in page.controls) {
      kinds[c.key] = c.kind;
      if (c.private || c.kind == 'custom') userOnly.add(c.key);
    }
    final els = {for (final m in list) m.key: m.identity};
    _planning = true;
    unawaited(client.plan(s.id, page).then(
          (p) => _guard(() {
            if (_disposed || _w != s || seq != _planSeq) return; // ended or planned again meanwhile
            _planning = false;
            // The path changed and the navigation is not handled yet: this
            // answer is for the old screen, never shown on the new one.
            if (!_samePath(path, _path) && !_isIgnored(_path)) return;
            s.expecting = false; // the answer shows: a later path change is not the walk's
            switch (p.result) {
              case 'steps':
                // A value for a control reported private or custom is
                // dropped (the server refuses one; belt and braces).
                s.steps = [
                  for (final st in p.steps)
                    userOnly.contains(st.control) ? GuideStep(control: st.control, verb: st.verb, say: st.say) : st,
                ];
                s.kinds = kinds;
                s.userOnly = userOnly;
                s.planEls = els;
                s.index = 0;
                return _runNext();
              case 'done':
                return _teardown(); // the server ended the walk and told the chat
              case 'stuck':
                return _closing(p.say); // the server ended it; the say line shows here too
              case 'need':
                final labels = {for (final c in page.controls) c.key: c.label};
                return _showNeed([
                  for (final k in p.need)
                    if (labels.containsKey(k)) labels[k]!.isNotEmpty ? labels[k]! : k,
                ]);
            }
            _end('failed');
          }),
          onError: (Object e) => _guard(() {
            if (_disposed || _w != s || seq != _planSeq) return;
            _planning = false;
            if (e is GoLaravelHttpError && (e.status == 404 || e.status == 503)) return _teardown();
            _end('failed');
          }),
        ));
  }

  /// Shows the next step, or plans again when the plan is used up.
  void _runNext() {
    _clearStep();
    final s = _w!;
    s.expecting = false;
    _phase = _Phase.step;
    _resume = _runNext;
    if (_held || _bare) return; // a markless popup: shown again when it closes
    if (s.index >= s.steps.length) return _plan();
    // A do-it write of this very step is on its way: its answer finishes
    // the step, so it is never done twice.
    final a = _acting;
    if (a != null && identical(a.steps, s.steps) && a.index == s.index) return;
    final st = s.steps[s.index];
    _checkControl(st, (m) => _perform(st, m));
  }

  /// Waits a beat after a press: the next step after [stepSettle], or a
  /// fresh plan after [pressSettle]. A path change meanwhile plans at once.
  void _afterPress() {
    final s = _w!;
    if (s.index < s.steps.length) return _later(stepSettle, _runNext);
    // Held before the settle is up: resumes as the post-press plan.
    _resume = () => _plan(afterPress: true);
    _later(pressSettle, _resume!);
  }

  /// Finds the step's control in the topmost route, of the kind planned,
  /// waiting up to [mismatchWait] for it. In do mode it must also be the
  /// very control the plan was made for.
  void _checkControl(GuideStep st, void Function(GuideMark m) ok) {
    final s = _w!;
    var waited = Duration.zero;
    var waiting = false;
    void attempt() {
      final m = marks.find(st.control);
      if (m != null && _sameControl(st, m)) return ok(m);
      if (waited < mismatchWait) {
        if (!waiting) {
          waiting = true;
          _show(GuideView(count: s.title, text: _text('planning')));
        }
        final d = mismatchWait - waited < _poll ? mismatchWait - waited : _poll;
        waited += d;
        return _later(d, attempt);
      }
      _mismatch(st, m != null ? 'changed' : 'missing');
    }

    attempt();
  }

  bool _sameControl(GuideStep st, GuideMark m) {
    final s = _w!;
    if (m.kind != s.kinds[st.control]) return false;
    return s.mode != 'do' || identical(s.planEls[st.control], m.identity);
  }

  /// The first mismatch on a path asks for a fresh plan; a second one on
  /// the same path ends the walk.
  void _mismatch(GuideStep st, String detail) {
    final s = _w!;
    _report('mismatch', st.control, st.verb, 'user', detail);
    if (_samePath(s.mismatch, _path)) return _end('mismatch');
    s.mismatch = _path;
    _plan();
  }

  /// The one place a step is carried out, by the mode's performer.
  void _perform(GuideStep st, GuideMark m) {
    final run = _w!.mode == 'do' ? _doStep : _guideStep;
    run(st, m, (by, outcome) => _stepDone(st, by, outcome));
  }

  /// Highlights the control and waits for the user: the mark says when
  /// they completed it (a press ran its handler, a fill changed and lost
  /// focus, a choose or tick changed). Next moves on, reported as skipped.
  void _guideStep(GuideStep st, GuideMark m, _Finish finish) {
    final s = _w!;
    var finished = false;
    void done(_Outcome o) {
      if (finished) return;
      finished = true;
      finish('user', o);
    }

    _show(GuideView(
      target: m,
      count: _text('step', {'n': s.index + 1, 'm': s.steps.length}),
      text: st.say,
      buttons: [
        if (s.mode == 'guide' && _switch == GuideSwitch.all)
          GuideButton(text: _text('do_it'), role: 'do_it', run: () => _guard(_doItForMe)),
        if (st.verb != 'press') GuideButton(text: _text('next'), role: 'next', run: () => _guard(() => done(const _Outcome('skipped')))),
      ],
    ));
    _listen(m.userDone, () => done(_complete));
  }

  void _stepDone(GuideStep st, String by, _Outcome o) {
    _clearStep();
    final s = _w!;
    if (o.keep && !s.done.contains(st.control)) s.done.add(st.control);
    s.index++;
    _report(o.kind, st.control, st.verb, by, o.detail);
    if (st.verb == 'press') {
      // A press may change the screen: until that is known, a path change
      // is the walk's.
      s.expecting = true;
      return _afterPress();
    }
    _runNext();
  }

  // ---- navigation ----

  void _onNavigation() {
    if (_navScheduled || _disposed) return;
    _navScheduled = true;
    // After the next frame: the new screen (or popup) has built and its
    // marks are registered, so a plan never reads the old screen; and a
    // mark's press, which runs its handler before it says it was done, has
    // been heard first.
    SchedulerBinding.instance.addPostFrameCallback((_) {
      _navScheduled = false;
      if (!_disposed) _guard(_navigated);
    });
    SchedulerBinding.instance.ensureVisualUpdate();
  }

  void _navigated() {
    final p = _path;
    final was = _lastPath;
    _lastPath = p;
    final s = _w;
    if (s == null) {
      _ignored = _isIgnored(p);
      return;
    }
    if (_samePath(p, was)) return routeChanged();
    if (_isIgnored(p)) {
      if (!_ignored) {
        _ignored = true;
        _hold();
        _notify();
      }
      return;
    }
    final wasIgnored = _ignored;
    _ignored = false;
    _routeTimer?.cancel();
    _bare = false;
    _notify();
    if (s.page.isEmpty) return _go(settle: true); // the walk started on an ignored path
    if (s.there) {
      if (_samePath(p, s.path)) return _planWhenBuilt();
      if (s.expecting) return _getThere(); // still on the way
      if (wasIgnored && _samePath(p, s.page)) return _wake();
      return _end('left');
    }
    if (s.expecting) return _planWhenBuilt();
    if (wasIgnored && _samePath(p, s.page)) return _wake();
    _end('left');
  }

  /// A popup with nothing marked (a menu, a picker) is over the screen:
  /// the overlay hides and no timer runs (no mismatch, no plan against the
  /// popup); the step's listener stays, so the user can finish it in the
  /// popup.
  void _goBare() {
    _bare = true;
    for (final t in _timers) {
      t.cancel();
    }
    _timers.clear();
    _notify();
  }

  /// Plans once the new screen's marks are there: a route may take a frame
  /// or two to lay out (a push transition measures it offstage first). A
  /// screen with no marks is planned after [stepSettle].
  void _planWhenBuilt() {
    _clearStep();
    final s = _w!;
    // A plan on its way is for the screen before: its answer is dropped.
    _planSeq++;
    _planning = false;
    _phase = _Phase.planning;
    _resume = _plan;
    if (_held || _bare) return; // a markless popup: shown again when it closes
    _show(GuideView(count: s.title, text: _text('planning'), dimAll: true));
    var waited = Duration.zero;
    void check() {
      if (waited >= stepSettle || marks.current().isNotEmpty) return _plan();
      waited += _poll;
      _later(_poll, check);
    }

    check();
  }

  void _routeSettled() {
    final s = _w;
    if (s == null || _held) return;
    final now = _identities(marks.current());
    if (now.isEmpty && _seen.isNotEmpty) return _goBare();
    final wasBare = _bare;
    _bare = false;
    _notify();
    if (now.length == _seen.length && now.containsAll(_seen)) {
      // The screen as planned. A step whose listener is still on goes on as
      // it was; what was held while the popup was open runs now (a plan
      // answer that came meanwhile is shown, never run against the popup).
      if (wasBare && _subs.isEmpty && !_planning) _resume?.call();
      return;
    }
    if (s.there) return _getThere();
    _plan();
  }
}
