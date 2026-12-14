// GuideView: what the overlay shows, as the walk runner publishes it (the
// options of guide.js's show).

import 'package:flutter/foundation.dart';

import 'marks.dart';

/// A button in the overlay's bubble.
@immutable
class GuideButton {
  const GuideButton({required this.text, required this.run, required this.role});

  /// The button's text, from the walk's labels.
  final String text;

  /// Runs when the user taps it.
  final VoidCallback run;

  /// `do_it`, `next`, `take_me`, `press_it`, `myself` or `close`; the
  /// button's key is `Key('guide-<role>')`.
  final String role;
}

/// One state of the overlay: the control it highlights and the bubble.
@immutable
class GuideView {
  const GuideView({
    this.target,
    this.count = '',
    this.text = '',
    this.list = const [],
    this.after = '',
    this.buttons = const [],
    this.dimAll = false,
    this.free = false,
  });

  /// The highlighted control; everything else is dimmed and blocked.
  final GuideMark? target;

  /// The bubble's heading ("Step 2 of 5", or the walk's title).
  final String count;

  /// The bubble's text.
  final String text;

  /// Lines shown as bullets under [text].
  final List<String> list;

  /// Text under [list].
  final String after;

  /// The bubble's buttons, before Stop.
  final List<GuideButton> buttons;

  /// Dims and blocks the whole screen, with no hole (planning, "Take me
  /// there").
  final bool dimAll;

  /// Nothing dimmed or blocked, and no Stop (`need`, the closing bubble).
  final bool free;
}
