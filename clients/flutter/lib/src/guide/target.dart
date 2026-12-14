// GuideTarget marks one control for walkthroughs (the web's data-guide);
// GuideStatus marks the screen's short result message (data-guide-status).

// The constructors' `key` is the control's key for the server, as the plan
// names it (a String), so they take no widget Key.
// ignore_for_file: use_key_in_widget_constructors

import 'dart:async';

import 'package:flutter/widgets.dart';

import 'marks.dart';
import 'models.dart';

enum _Kind { text, choice, checkbox, button, link, custom }

/// Marks one control so walkthroughs can point at it, and, in do-it mode,
/// fill, choose, tick or press it. One constructor per kind, because the
/// kind and the value cannot be read from an arbitrary child.
///
/// `key` is the control's key for the server: 1 to 64 of
/// `A-Z a-z 0-9 _ . : -`, unique on the screen (a bad or repeated key is
/// skipped). `label` is what the overlay calls it, cut to 80. Without one,
/// a button, link or text field uses the first `Semantics` label or `Text`
/// under the child (never what is typed in the field). A choice, checkbox
/// or custom control uses only a `Semantics` label, never its `Text`,
/// which can be its value: pass `label` for those.
///
/// A `private` control (or one with an obscured `EditableText` inside, such
/// as a password field) is never read or written: the user fills it.
class GuideTarget extends StatefulWidget {
  /// A text field written through [controller]. [kind] is `text`, `number`,
  /// `date` or `textarea`; the plan's value is written as it is. [onFill]
  /// replaces the plain write: store the value your own way and return
  /// false to refuse it (the step goes to the user). A date field that only
  /// opens a picker and has no [onFill] must be [GuideTarget.custom].
  const GuideTarget.text({
    required String key,
    required TextEditingController this.controller,
    required Widget this.child,
    this.kind = 'text',
    this.label,
    this.private = false,
    this.onFill,
  })  : assert(kind == 'text' || kind == 'number' || kind == 'date' || kind == 'textarea'),
        guideKey = key,
        _type = _Kind.text,
        choices = const [],
        value = null,
        onChoose = null,
        checked = false,
        onChanged = null,
        onPressed = null,
        buttonBuilder = null,
        path = '',
        linkBuilder = null,
        safe = false,
        commit = false;

  /// A `select` or `radio` ([kind]) of [choices], given as their visible
  /// labels; [value] is the chosen one. [onChoose] is called with the label
  /// to choose.
  const GuideTarget.choice({
    required String key,
    required this.choices,
    required this.value,
    required void Function(String label) this.onChoose,
    required Widget this.child,
    this.kind = 'select',
    this.label,
    this.private = false,
  })  : assert(kind == 'select' || kind == 'radio'),
        guideKey = key,
        _type = _Kind.choice,
        controller = null,
        onFill = null,
        checked = false,
        onChanged = null,
        onPressed = null,
        buttonBuilder = null,
        path = '',
        linkBuilder = null,
        safe = false,
        commit = false;

  /// A checkbox or switch: [value] is whether it is ticked; [onChanged]
  /// ticks or unticks it.
  const GuideTarget.checkbox({
    required String key,
    required bool value,
    required void Function(bool) this.onChanged,
    required Widget this.child,
    this.label,
    this.private = false,
  })  : guideKey = key,
        _type = _Kind.checkbox,
        kind = 'checkbox',
        checked = value,
        controller = null,
        onFill = null,
        choices = const [],
        value = null,
        onChoose = null,
        onPressed = null,
        buttonBuilder = null,
        path = '',
        linkBuilder = null,
        safe = false,
        commit = false;

  /// A button. Give the button the `onPressed` that [builder] gets, so the
  /// walk sees the user's presses. A null [onPressed] means disabled. It is
  /// a commit (the overlay never presses it without the user's "Press it")
  /// unless [safe]: never set [safe] on something that saves, sends, pays
  /// or deletes.
  const GuideTarget.button({
    required String key,
    required this.onPressed,
    required Widget Function(BuildContext context, VoidCallback? onPressed) builder,
    this.safe = false,
    this.label,
  })  : guideKey = key,
        _type = _Kind.button,
        kind = 'button',
        buttonBuilder = builder,
        child = null,
        private = false,
        controller = null,
        onFill = null,
        choices = const [],
        value = null,
        onChoose = null,
        checked = false,
        onChanged = null,
        path = '',
        linkBuilder = null,
        commit = false;

  /// A link to [path], opened through `GuideMarks.navigator` (set by
  /// `SupportGuide`) when the `onTap` that [builder] gets runs. A commit
  /// only with [commit].
  const GuideTarget.link({
    required String key,
    required this.path,
    required Widget Function(BuildContext context, VoidCallback onTap) builder,
    this.commit = false,
    this.label,
  })  : guideKey = key,
        _type = _Kind.link,
        kind = 'link',
        linkBuilder = builder,
        child = null,
        private = false,
        controller = null,
        onFill = null,
        choices = const [],
        value = null,
        onChoose = null,
        checked = false,
        onChanged = null,
        onPressed = null,
        buttonBuilder = null,
        safe = false;

  /// A control the user always does themselves; the overlay only points at
  /// it.
  const GuideTarget.custom({required String key, required Widget this.child, this.label})
      : guideKey = key,
        _type = _Kind.custom,
        kind = 'custom',
        private = false,
        controller = null,
        onFill = null,
        choices = const [],
        value = null,
        onChoose = null,
        checked = false,
        onChanged = null,
        onPressed = null,
        buttonBuilder = null,
        path = '',
        linkBuilder = null,
        safe = false,
        commit = false;

  /// The control's key for the server.
  final String guideKey;
  final _Kind _type;

  /// The kind on the wire.
  final String kind;
  final String? label;
  final bool private;
  final Widget? child;

  final TextEditingController? controller;
  final bool Function(String value)? onFill;

  final List<String> choices;
  final String? value;
  final void Function(String label)? onChoose;

  final bool checked;
  final void Function(bool)? onChanged;

  final VoidCallback? onPressed;
  final Widget Function(BuildContext context, VoidCallback? onPressed)? buttonBuilder;
  final bool safe;

  final String path;
  final Widget Function(BuildContext context, VoidCallback onTap)? linkBuilder;
  final bool commit;

  @override
  State<GuideTarget> createState() => _GuideTargetState();
}

class _GuideTargetState extends State<GuideTarget> implements GuideMark {
  final _done = StreamController<void>.broadcast(sync: true);
  GuideMarks? _marks;

  // Text: the text last seen, and whether the user changed it since focus
  // last left the field.
  String _lastText = '';
  bool _dirty = false;

  // Choice and checkbox: the value a write asked for, so the rebuild it
  // causes is not taken for the user's change.
  bool _expecting = false;
  Object? _expected;

  @override
  void initState() {
    super.initState();
    _listen(widget.controller);
  }

  @override
  void didChangeDependencies() {
    super.didChangeDependencies();
    final m = GuideMarksScope.of(context);
    if (m != _marks) {
      _marks?.detach(this);
      _marks = m;
      m?.attach(this);
    }
  }

  @override
  void didUpdateWidget(GuideTarget old) {
    super.didUpdateWidget(old);
    if (old.controller != widget.controller) {
      old.controller?.removeListener(_onText);
      _listen(widget.controller);
    }
    final was = old._type == _Kind.checkbox ? old.checked : old.value;
    final now = widget._type == _Kind.checkbox ? widget.checked : widget.value;
    if ((widget._type == _Kind.choice || widget._type == _Kind.checkbox) && was != now) {
      if (_expecting && now == _expected) {
        _expecting = false;
      } else {
        _userDone();
      }
    }
    _marks?.changed();
  }

  @override
  void dispose() {
    widget.controller?.removeListener(_onText);
    _marks?.detach(this);
    _done.close();
    super.dispose();
  }

  void _listen(TextEditingController? c) {
    if (c == null) return;
    _lastText = c.text;
    _dirty = false;
    c.addListener(_onText);
  }

  void _onText() {
    final t = widget.controller!.text;
    if (t == _lastText) return;
    _lastText = t;
    _dirty = true;
  }

  void _onFocus(bool focused) {
    if (focused || !_dirty) return;
    _dirty = false;
    _userDone();
  }

  void _userDone() {
    if (!_done.isClosed) _done.add(null);
  }

  void _userPress() {
    widget.onPressed?.call();
    _userDone();
  }

  void _userTap() {
    _open();
    _userDone();
  }

  bool _open() {
    final nav = _marks?.navigator;
    if (nav == null) {
      assert(() {
        debugPrint('guide: GuideTarget.link ${widget.guideKey} has no GuideNavigator (no SupportGuide above it)');
        return true;
      }());
      return false;
    }
    unawaited(nav.open(widget.path));
    return true;
  }

  @override
  Widget build(BuildContext context) => switch (widget._type) {
        _Kind.button => widget.buttonBuilder!(context, widget.onPressed == null ? null : _userPress),
        _Kind.link => widget.linkBuilder!(context, _userTap),
        _Kind.text => Focus(
            canRequestFocus: false,
            skipTraversal: true,
            includeSemantics: false,
            onFocusChange: _onFocus,
            child: widget.child!,
          ),
        _ => widget.child!,
      };

  // ---- GuideMark ----

  @override
  String get key => widget.guideKey;

  @override
  String get kind => widget.kind;

  @override
  bool get custom => widget._type == _Kind.custom;

  @override
  String get path => widget._type == _Kind.link ? widget.path : '';

  @override
  String get label => cleanText(widget.label ?? firstText(context as Element, semantics: true, text: _ownText), maxLabel);

  // Only a button's, a link's or a field's own text names it (a field's
  // typing is skipped); a choice's, checkbox's or custom child's text can
  // be its value (guide.js labelOf).
  bool get _ownText => switch (widget._type) {
        _Kind.button || _Kind.link || _Kind.text => true,
        _ => false,
      };

  @override
  bool get commit => switch (widget._type) {
        _Kind.button => !widget.safe,
        _Kind.link => widget.commit,
        _ => false,
      };

  @override
  bool get private => widget.private || _obscured();

  bool _obscured() {
    var found = false;
    void visit(Element e) {
      if (found) return;
      final w = e.widget;
      if (w is EditableText && w.obscureText) {
        found = true;
        return;
      }
      e.visitChildElements(visit);
    }

    if (mounted) (context as Element).visitChildElements(visit);
    return found;
  }

  @override
  List<String> get choices {
    if (widget._type != _Kind.choice || private) return const [];
    final out = [
      for (final c in widget.choices)
        if (cleanText(c, maxLabel).isNotEmpty) cleanText(c, maxLabel),
    ];
    return out.length > maxChoices ? const [] : List.unmodifiable(out);
  }

  @override
  Rect? rect() {
    if (!mounted) return null;
    final box = context.findRenderObject();
    if (box is! RenderBox || !box.attached || !box.hasSize) return null;
    return box.localToGlobal(Offset.zero) & box.size;
  }

  @override
  bool get enabled => widget._type != _Kind.button || widget.onPressed != null;

  @override
  Object get identity => this;

  @override
  Stream<void> get userDone => _done.stream;

  @override
  Future<String> write(GuideStep step) async {
    if (!mounted || private) return 'user';
    switch (widget._type) {
      case _Kind.text:
        if (step.verb != 'fill') return 'user';
        final fill = widget.onFill;
        if (fill != null) {
          if (!fill(step.value)) return 'refused';
          // The app may have written the controller itself: that text is
          // the overlay's, not the user's.
          _lastText = widget.controller!.text;
          _dirty = false;
          return '';
        }
        _lastText = step.value;
        widget.controller!.value = TextEditingValue(
          text: step.value,
          selection: TextSelection.collapsed(offset: step.value.length),
        );
        return '';
      case _Kind.choice:
        if (step.verb != 'choose') return 'user';
        final matches = [
          for (final c in widget.choices)
            if (cleanText(c, maxLabel) == step.value) c,
        ];
        if (matches.length != 1) return 'user';
        _expectChange(matches.single, widget.value);
        widget.onChoose!(matches.single);
        return '';
      case _Kind.checkbox:
        if (step.verb != 'check' && step.verb != 'uncheck') return 'user';
        final on = step.verb == 'check';
        _expectChange(on, widget.checked);
        widget.onChanged!(on);
        return '';
      case _Kind.button:
      case _Kind.link:
      case _Kind.custom:
        return 'user';
    }
  }

  void _expectChange(Object to, Object? from) {
    _expecting = to != from;
    _expected = to;
  }

  @override
  String shownValue() {
    if (!mounted || private) return '';
    return switch (widget._type) {
      _Kind.text => widget.controller!.text,
      _Kind.choice => widget.value ?? '',
      _Kind.checkbox => widget.checked ? '✓' : '✗',
      _ => '',
    };
  }

  @override
  bool press() {
    if (!mounted) return false;
    switch (widget._type) {
      case _Kind.button:
        final on = widget.onPressed;
        if (on == null) return false;
        on();
        return true;
      case _Kind.link:
        return _open();
      default:
        return false;
    }
  }
}

/// Marks the screen's short result message, e.g. "Invoice saved" (the
/// web's `data-guide-status`). The plan request carries the text of the
/// first `Text` under it, cut to 300.
class GuideStatus extends StatelessWidget {
  const GuideStatus({super.key, required this.child});

  final Widget child;

  @override
  Widget build(BuildContext context) => child;
}
