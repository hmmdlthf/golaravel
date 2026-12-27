// What the assistant is doing, step by step, and what it did.

// Flutter 3.47 deprecates this library for package:material_ui; it stays
// until the package's Flutter floor (3.22) can use the replacement.
// ignore: deprecated_member_use
import 'package:flutter/material.dart';

import 'texts.dart';
import 'turn.dart';

/// The steps so far: done ones with a tick and, while [working], the last
/// with a pulsing dot.
class SupportStepList extends StatelessWidget {
  const SupportStepList(this.steps, {super.key, required this.working});

  final List<SupportStep> steps;
  final bool working;

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final muted = theme.textTheme.bodyMedium?.copyWith(fontSize: 14, color: theme.colorScheme.onSurfaceVariant);
    final done = theme.brightness == Brightness.dark ? const Color(0xFF5FD08A) : const Color(0xFF16803C);
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      mainAxisSize: MainAxisSize.min,
      children: [
        for (final (i, s) in steps.indexed)
          Padding(
            padding: const EdgeInsets.symmetric(vertical: 3.5),
            child: Row(
              crossAxisAlignment: CrossAxisAlignment.start,
              children: [
                SizedBox(
                  width: 18,
                  height: 20,
                  child: Center(
                    child: working && i == steps.length - 1
                        ? const _PulsingDot()
                        : Icon(Icons.check_rounded, size: 17, color: done),
                  ),
                ),
                const SizedBox(width: 9),
                Expanded(
                  child: Text(
                    s.label,
                    style: working && i == steps.length - 1
                        ? muted?.copyWith(fontWeight: FontWeight.w500, color: theme.colorScheme.onSurface)
                        : muted,
                  ),
                ),
              ],
            ),
          ),
      ],
    );
  }
}

class _PulsingDot extends StatefulWidget {
  const _PulsingDot();

  @override
  State<_PulsingDot> createState() => _PulsingDotState();
}

class _PulsingDotState extends State<_PulsingDot> with SingleTickerProviderStateMixin {
  late final _pulse = AnimationController(vsync: this, duration: const Duration(milliseconds: 600), value: 1);

  @override
  void didChangeDependencies() {
    super.didChangeDependencies();
    if (MediaQuery.maybeDisableAnimationsOf(context) ?? false) {
      _pulse.value = 1;
    } else if (!_pulse.isAnimating) {
      _pulse.repeat(min: 0.45, max: 1, reverse: true);
    }
  }

  @override
  void dispose() {
    _pulse.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) => FadeTransition(
        opacity: _pulse,
        child: Container(
          width: 10,
          height: 10,
          decoration: BoxDecoration(color: Theme.of(context).colorScheme.primary, shape: BoxShape.circle),
        ),
      );
}

/// One line, "Worked for 4 seconds, 3 steps", that opens to the steps.
class SupportWorkLine extends StatefulWidget {
  const SupportWorkLine(this.work, {super.key, required this.lang});

  final SupportWork work;
  final String lang;

  @override
  State<SupportWorkLine> createState() => _SupportWorkLineState();
}

class _SupportWorkLineState extends State<SupportWorkLine> {
  bool _open = false;

  String _count(String key, int n) =>
      supportText(widget.lang, '${key}_${n == 1 ? 'one' : 'other'}').replaceAll('{n}', '$n');

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final work = widget.work;
    final seconds = (work.elapsed.inMilliseconds / 1000).round();
    final color = theme.colorScheme.onSurfaceVariant;
    return Column(
      crossAxisAlignment: CrossAxisAlignment.start,
      mainAxisSize: MainAxisSize.min,
      children: [
        Semantics(
          button: true,
          expanded: _open,
          child: InkWell(
            borderRadius: BorderRadius.circular(8),
            onTap: () => setState(() => _open = !_open),
            child: ConstrainedBox(
              constraints: const BoxConstraints(minHeight: 36),
              child: Row(
                mainAxisSize: MainAxisSize.min,
                children: [
                  Flexible(
                    child: Text(
                      supportText(widget.lang, 'worked')
                          .replaceAll('{time}', _count('second', seconds < 1 ? 1 : seconds))
                          .replaceAll('{steps}', _count('step', work.steps.length)),
                      style: theme.textTheme.bodyMedium?.copyWith(fontSize: 14, color: color),
                    ),
                  ),
                  Icon(_open ? Icons.expand_more : Icons.chevron_right, size: 18, color: color),
                ],
              ),
            ),
          ),
        ),
        if (_open)
          Padding(
            padding: const EdgeInsets.only(bottom: 6),
            child: SupportStepList(work.steps, working: false),
          ),
      ],
    );
  }
}
