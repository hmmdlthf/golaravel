// GuideMarks: the registry of the GuideTarget marks on screen, read the way
// guide.js reads data-guide marks (marked, describe, statusText).

import 'package:flutter/rendering.dart';
import 'package:flutter/scheduler.dart';
import 'package:flutter/widgets.dart';

import 'models.dart';
import 'navigator.dart';
import 'target.dart' show GuideStatus;

/// The server's limits on a reported page.
const maxControls = 150;
const maxLabel = 80;
const maxChoices = 50;
const maxStatus = 300;

final _keyRe = RegExp(r'^[A-Za-z0-9_.:-]{1,64}$');

/// One marked control, as the overlay reads and acts on it. Every value is
/// read from the marked widget at the moment it is asked for, never from a
/// plan.
abstract class GuideMark {
  /// The mark's key (1 to 64 of `A-Z a-z 0-9 _ . : -`).
  String get key;

  /// `text`, `number`, `date`, `textarea`, `select`, `radio`, `checkbox`,
  /// `button`, `link` or `custom`.
  String get kind;

  /// At most 80 characters; never what the user typed.
  String get label;

  /// Pressing it saves, sends or deletes: a `button` unless `safe`, a `link`
  /// only with `commit`.
  bool get commit;

  /// Its value is never read or written: marked so, or an obscured field.
  bool get private;

  /// A `select`'s or `radio`'s choices, at most 50 of at most 80
  /// characters; empty when private or when it has more.
  List<String> get choices;

  /// The user does it; the overlay never writes it.
  bool get custom => kind == 'custom';

  /// A `link`'s path; empty for other kinds.
  String get path;

  /// Where it is on screen, in global coordinates; null when not laid out.
  Rect? rect();

  /// Do-it mode: fills, chooses or ticks as [step] says. Answers `''` when
  /// written, `'refused'` when the app's `onFill` said no, and `'user'`
  /// when the user has to do it (private, custom, a press, or a value the
  /// control cannot take).
  Future<String> write(GuideStep step);

  /// What the control shows now, for do-it's "About to press" list only
  /// (on screen, never sent or stored): a field's text, the chosen label,
  /// `✓` or `✗` for a checkbox. Empty for private and custom controls,
  /// buttons and links.
  String shownValue();

  /// Runs a button's handler or opens a link's path, without counting as
  /// the user's press. False when there is nothing to press. It does not
  /// check [commit]: the caller must.
  bool press();

  /// Guide mode: fires when the user completed this control themselves.
  Stream<void> get userDone;

  /// Stable for the marked element, to tell "the same control".
  Object get identity;

  /// The marked widget's place in the tree.
  BuildContext get context;

  /// Whether the user can act on it now (false for a button without a
  /// handler).
  bool get enabled;
}

/// The marks on screen. `SupportGuide` provides one through
/// [GuideMarksScope]; each `GuideTarget` registers itself with it.
/// Notifies (after the frame) when marks come, go or change.
class GuideMarks extends ChangeNotifier {
  final _marks = <GuideMark>{};
  final _warned = <String>{};
  bool _notifyScheduled = false;
  bool _disposed = false;

  /// Opens `GuideTarget.link` paths; set by `SupportGuide`.
  GuideNavigator? navigator;

  /// Registers [mark]; called by `GuideTarget`.
  void attach(GuideMark mark) {
    _marks.add(mark);
    changed();
  }

  /// Unregisters [mark]; called by `GuideTarget`.
  void detach(GuideMark mark) {
    if (_marks.remove(mark)) changed();
  }

  /// Says a mark changed; listeners hear of it after the current frame.
  void changed() {
    if (_notifyScheduled || _disposed) return;
    _notifyScheduled = true;
    SchedulerBinding.instance.addPostFrameCallback((_) {
      _notifyScheduled = false;
      if (!_disposed) notifyListeners();
    });
    SchedulerBinding.instance.ensureVisualUpdate();
  }

  @override
  void dispose() {
    _disposed = true;
    super.dispose();
  }

  /// The marks the user can see and use in the topmost route, in tree
  /// order: valid keys only, the first mark per key, at most 150.
  List<GuideMark> current() {
    final out = <GuideMark>[];
    final seen = <String>{};
    for (final m in _ordered()) {
      if (out.length >= maxControls) break;
      if (!_keyRe.hasMatch(m.key)) {
        _warn('key', 'skipped a GuideTarget whose key is not 1 to 64 of A-Z a-z 0-9 _ . : -');
        continue;
      }
      if (!_usable(m)) continue;
      if (!seen.add(m.key)) {
        _warn('dup:${m.key}', 'skipped a second GuideTarget with the key ${m.key}');
        continue;
      }
      out.add(m);
    }
    return out;
  }

  /// The current mark with [key], or null.
  GuideMark? find(String key) {
    for (final m in current()) {
      if (m.key == key) return m;
    }
    return null;
  }

  /// The text of the first [GuideStatus] in the topmost route, cut to 300;
  /// empty when there is none.
  String status() {
    final root = WidgetsBinding.instance.rootElement;
    if (root == null) return '';
    Element? found;
    void visit(Element e) {
      if (found != null) return;
      if (e.widget is GuideStatus && _inCurrentRoute(e)) {
        found = e;
        return;
      }
      e.visitChildElements(visit);
    }

    visit(root);
    return found == null ? '' : cleanText(firstText(found!), maxStatus);
  }

  /// The screen as the plan request reports it.
  GuidePage page(String path, List<String> done) => GuidePage(
        path: path,
        done: done,
        status: status(),
        controls: [
          for (final m in current())
            GuideControl(
              key: m.key,
              label: m.label,
              kind: m.kind,
              choices: m.private ? const [] : m.choices,
              commit: m.commit,
              private: m.private,
            ),
        ],
      );

  /// The registered marks in tree order (registration order when there is
  /// no root element to walk).
  List<GuideMark> _ordered() {
    final byElement = <Element, GuideMark>{
      for (final m in _marks)
        if (m.context.mounted) m.context as Element: m,
    };
    final root = WidgetsBinding.instance.rootElement;
    if (root == null) return byElement.values.toList();
    final out = <GuideMark>[];
    void visit(Element e) {
      if (out.length == byElement.length) return;
      final m = byElement[e];
      if (m != null) out.add(m);
      e.visitChildElements(visit);
    }

    visit(root);
    return out;
  }

  bool _usable(GuideMark m) {
    final ctx = m.context;
    if (!ctx.mounted || !m.enabled || !_inCurrentRoute(ctx)) return false;
    final box = ctx.findRenderObject();
    if (box is! RenderBox || !box.attached || !box.hasSize || box.size.isEmpty) return false;
    for (RenderObject? r = box; r != null; r = r.parent) {
      if (r is RenderOffstage && r.offstage) return false;
    }
    return true;
  }

  void _warn(String what, String msg) {
    assert(() {
      if (_warned.add(what)) debugPrint('guide: $msg');
      return true;
    }());
  }
}

bool _inCurrentRoute(BuildContext context) => ModalRoute.of(context)?.isCurrent ?? true;

/// Provides [marks] to the `GuideTarget`s below it.
class GuideMarksScope extends InheritedWidget {
  const GuideMarksScope({super.key, required this.marks, required super.child});

  final GuideMarks marks;

  /// The nearest [GuideMarks], or null outside a scope.
  static GuideMarks? of(BuildContext context) => context.dependOnInheritedWidgetOfExactType<GuideMarksScope>()?.marks;

  @override
  bool updateShouldNotify(GuideMarksScope oldWidget) => oldWidget.marks != marks;
}

final _space = RegExp(r'[\x00-\x20\x7f-\x9f  ]+');

/// [s] with control characters and runs of white space as one space,
/// trimmed and cut to [max] characters.
String cleanText(String s, int max) {
  final t = s.replaceAll(_space, ' ').trim();
  final chars = t.runes;
  return chars.length > max ? String.fromCharCodes(chars.take(max)) : t;
}

/// The data of the first `Text` under [e] (not [e] itself), never looking
/// inside an `EditableText`, where the user's typing is; or, when
/// [semantics], also the label of a `Semantics` met first. With [text]
/// false, only a `Semantics` label is taken, never a `Text`.
String firstText(Element e, {bool semantics = false, bool text = true}) {
  String? found;
  void visit(Element c) {
    if (found != null) return;
    final w = c.widget;
    if (w is EditableText) return;
    if (semantics && w is Semantics && (w.properties.label ?? '').trim().isNotEmpty) {
      found = w.properties.label;
      return;
    }
    if (text && w is Text) {
      final t = w.data ?? w.textSpan?.toPlainText() ?? '';
      if (t.trim().isNotEmpty) {
        found = t;
        return;
      }
    }
    c.visitChildElements(visit);
  }

  e.visitChildElements(visit);
  return found ?? '';
}
