// GuideOverlay: draws a GuideView, the port of guide.js's show and place.
// The screen is dimmed with a hole around the target; the bubble sits
// below the hole (above when there is no room); touches outside the hole
// and the bubble are absorbed. It only paints: the runner scrolls the
// target into view before showing it.

import 'dart:math' as math;

// Flutter 3.47 deprecates this library for package:material_ui; it stays
// until the package's Flutter floor (3.22) can use the replacement.
// ignore: deprecated_member_use
import 'package:flutter/material.dart';
import 'package:flutter/rendering.dart';
import 'package:flutter/scheduler.dart';

import 'view.dart';

const _dim = Color(0x80000000);
const _pad = 6.0; // the hole's margin around the target
const _gap = 12.0; // between the hole and the bubble
const _margin = 8.0; // between the bubble and the screen's edges
const _width = 320.0;

/// Draws [view] over the app: put it above the app, filling the screen.
/// A null [view] draws nothing and blocks nothing.
class GuideOverlay extends StatelessWidget {
  const GuideOverlay({
    super.key,
    required this.view,
    required this.stopLabel,
    required this.onStop,
    required this.direction,
    this.bubbleKey,
  });

  final GuideView? view;

  /// The Stop button's text, from the walk's labels.
  final String stopLabel;

  /// Runs when the user taps Stop.
  final VoidCallback onStop;

  /// The walk's language's direction.
  final TextDirection direction;

  /// Put on the bubble, so its owner can tell touches on it from touches
  /// elsewhere (`SupportGuide`'s take-over).
  final GlobalKey? bubbleKey;

  @override
  Widget build(BuildContext context) {
    final v = view;
    if (v == null) return const SizedBox.shrink();
    return _GuideLayer(
      key: const Key('guide-layer'),
      view: v,
      direction: direction,
      child: KeyedSubtree(
        key: bubbleKey,
        child: Directionality(textDirection: direction, child: _Bubble(view: v, stopLabel: stopLabel, onStop: onStop)),
      ),
    );
  }
}

class _Bubble extends StatelessWidget {
  const _Bubble({required this.view, required this.stopLabel, required this.onStop});

  final GuideView view;
  final String stopLabel;
  final VoidCallback onStop;

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final v = view;
    Widget button(GuideButton b) {
      final key = Key('guide-${b.role}');
      return switch (b.role) {
        'close' => TextButton(key: key, onPressed: b.run, child: Text(b.text)),
        // Second choices beside the main one, as on the web.
        'do_it' || 'myself' => OutlinedButton(key: key, onPressed: b.run, child: Text(b.text)),
        _ => FilledButton(key: key, onPressed: b.run, child: Text(b.text)),
      };
    }

    return Material(
      key: const Key('guide-bubble'),
      elevation: 8,
      color: theme.colorScheme.surface,
      borderRadius: BorderRadius.circular(10),
      clipBehavior: Clip.antiAlias,
      child: SingleChildScrollView(
        padding: const EdgeInsets.fromLTRB(16, 14, 16, 14),
        child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            if (v.count.isNotEmpty)
              Padding(
                padding: const EdgeInsets.only(bottom: 4),
                child: Text(v.count, style: theme.textTheme.labelMedium),
              ),
            if (v.text.isNotEmpty) Padding(padding: const EdgeInsets.only(bottom: 12), child: Text(v.text)),
            if (v.list.isNotEmpty)
              Padding(
                padding: const EdgeInsetsDirectional.only(start: 8, bottom: 8),
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.stretch,
                  children: [for (final item in v.list) Text('• $item')],
                ),
              ),
            if (v.after.isNotEmpty) Padding(padding: const EdgeInsets.only(bottom: 12), child: Text(v.after)),
            Wrap(
              alignment: WrapAlignment.end,
              spacing: 8,
              runSpacing: 8,
              children: [
                for (final b in v.buttons) button(b),
                if (!v.free) TextButton(key: const Key('guide-stop'), onPressed: onStop, child: Text(stopLabel)),
              ],
            ),
          ],
        ),
      ),
    );
  }
}

/// Fills the screen: paints the dim, places the bubble (its child) and
/// decides which touches it absorbs.
class _GuideLayer extends SingleChildRenderObjectWidget {
  const _GuideLayer({super.key, required this.view, required this.direction, required Widget super.child});

  final GuideView view;
  final TextDirection direction;

  @override
  RenderObject createRenderObject(BuildContext context) => _RenderGuideLayer(view, direction);

  @override
  void updateRenderObject(BuildContext context, _RenderGuideLayer renderObject) {
    renderObject
      ..view = view
      ..direction = direction;
  }
}

class _RenderGuideLayer extends RenderShiftedBox {
  _RenderGuideLayer(this._view, this._direction) : super(null);

  GuideView _view;
  set view(GuideView v) {
    if (identical(v, _view)) return;
    _view = v;
    markNeedsPaint();
  }

  TextDirection _direction;
  set direction(TextDirection d) {
    if (d == _direction) return;
    _direction = d;
    markNeedsPaint();
  }

  Rect? _paintedFor; // the target's global rect at the last paint
  bool _checkScheduled = false;

  /// Touches outside the hole and the bubble are absorbed.
  bool get _blocks => !_view.free && (_view.target != null || _view.dimAll);

  /// The target's global rect, read now.
  Rect? _targetRect() => _view.dimAll ? null : _view.target?.rect();

  /// The hole in local coordinates, or null when there is none.
  Rect? _hole() {
    final r = _targetRect();
    if (r == null || !attached) return null;
    return Rect.fromPoints(globalToLocal(r.topLeft), globalToLocal(r.bottomRight)).inflate(_pad);
  }

  @override
  void performLayout() {
    size = constraints.biggest;
    child?.layout(
      BoxConstraints(
        maxWidth: math.max(0, math.min(_width, size.width - 2 * _margin)),
        maxHeight: math.max(0, size.height - 2 * _margin),
      ),
      parentUsesSize: true,
    );
  }

  /// Puts the bubble below [hole] (above when there is no room), at the
  /// top when [GuideView.free], else at the bottom. Done at paint time: the
  /// target's place may only be read once every box is laid out.
  void _place(Rect? hole) {
    final child = this.child;
    if (child == null) return;
    final b = child.size;
    double x;
    double y;
    if (hole != null) {
      y = hole.bottom + _gap;
      if (y + b.height > size.height - _margin) y = hole.top - _gap - b.height;
      if (y < _margin) y = size.height - b.height - _margin;
      x = _direction == TextDirection.rtl ? hole.right - _pad - b.width : hole.left + _pad;
    } else if (_view.free) {
      x = (size.width - b.width) / 2;
      y = _margin;
    } else {
      x = (size.width - b.width) / 2;
      y = size.height - b.height - 3 * _margin;
    }
    x = x.clamp(_margin, math.max(_margin, size.width - b.width - _margin)).toDouble();
    y = y.clamp(_margin, math.max(_margin, size.height - b.height - _margin)).toDouble();
    (child.parentData! as BoxParentData).offset = Offset(x, y);
  }

  @override
  void paint(PaintingContext context, Offset offset) {
    _paintedFor = _targetRect();
    final hole = _hole();
    _place(hole);
    if (_blocks) {
      final screen = offset & size;
      final paint = Paint()..color = _dim;
      if (hole == null) {
        context.canvas.drawRect(screen, paint);
      } else {
        context.canvas.drawPath(
          Path()
            ..fillType = PathFillType.evenOdd
            ..addRect(screen)
            ..addRRect(RRect.fromRectAndRadius(hole.shift(offset), const Radius.circular(8))),
          paint,
        );
      }
    }
    super.paint(context, offset);
    _followTarget();
  }

  /// After each frame while a target shows, paints again if the target
  /// moved (a scroll, a resize), so the hole and the bubble follow it. The
  /// check rides on frames that happen anyway: it never asks for one while
  /// the target stays put.
  void _followTarget() {
    if (_view.target == null || _checkScheduled) return;
    _checkScheduled = true;
    SchedulerBinding.instance.addPostFrameCallback(_checkTarget);
  }

  void _checkTarget(Duration _) {
    _checkScheduled = false;
    if (!attached) return;
    if (_targetRect() != _paintedFor) {
      markNeedsPaint(); // paint checks again
    } else {
      _followTarget();
    }
  }

  @override
  bool hitTest(BoxHitTestResult result, {required Offset position}) {
    if (!size.contains(position)) return false;
    if (hitTestChildren(result, position: position)) return true;
    if (!_blocks) return false;
    if (_hole()?.contains(position) ?? false) return false;
    result.add(BoxHitTestEntry(this, position));
    return true;
  }
}
