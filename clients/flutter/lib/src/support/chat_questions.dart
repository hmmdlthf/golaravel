// The assistant's questions as a card: one question at a time, with its
// suggested answers to tap. All answers go out as one message.

// Flutter 3.47 deprecates this library for package:material_ui; it stays
// until the package's Flutter floor (3.22) can use the replacement.
// ignore: deprecated_member_use
import 'package:flutter/material.dart';

import 'models.dart';
import 'texts.dart';

/// Asks [questions] one by one and gives [onAnswer] the answers as one text:
/// the answer alone for one question, else each question with its answer
/// below it.
class SupportQuestionCard extends StatefulWidget {
  const SupportQuestionCard({
    super.key,
    required this.questions,
    required this.lang,
    required this.maxLength,
    required this.onAnswer,
    required this.onClose,
  });

  final List<SupportQuestion> questions;
  final String lang;

  /// The longest text the server takes, in code points; null when unknown.
  final int? maxLength;
  final ValueChanged<String> onAnswer;

  /// The user closed the card, or skipped every question.
  final VoidCallback onClose;

  @override
  State<SupportQuestionCard> createState() => _SupportQuestionCardState();
}

class _SupportQuestionCardState extends State<SupportQuestionCard> with AutomaticKeepAliveClientMixin {
  int _at = 0;
  bool _tooLong = false;
  final _own = TextEditingController();

  /// Per question: the options chosen, and the answer typed.
  late final _chosen = [for (final _ in widget.questions) <String>{}];
  late final _typed = [for (final _ in widget.questions) ''];

  @override
  bool get wantKeepAlive => true; // the answers survive scrolling away

  @override
  void dispose() {
    _own.dispose();
    super.dispose();
  }

  String t(String key) => supportText(widget.lang, key);

  SupportQuestion get _question => widget.questions[_at];
  bool get _last => _at == widget.questions.length - 1;

  void _goTo(int i) => setState(() {
        _at = i;
        _tooLong = false;
        _own.text = _typed[i];
      });

  /// The answer to question [i]: options in the order they are shown, then
  /// the user's own words; "" when it was skipped.
  String _answer(int i) => [
        for (final o in widget.questions[i].options)
          if (_chosen[i].contains(o)) o,
        if (_typed[i].trim().isNotEmpty) _typed[i].trim(),
      ].join(', ');

  void _next() {
    if (!_last) return _goTo(_at + 1);
    final answers = [for (var i = 0; i < widget.questions.length; i++) _answer(i)];
    if (answers.every((a) => a.isEmpty)) return widget.onClose();
    final text = answers.length == 1
        ? answers.single
        : [
            for (var i = 0; i < answers.length; i++)
              '${widget.questions[i].text}\n${answers[i].isEmpty ? t('no_answer') : answers[i]}',
          ].join('\n\n');
    final max = widget.maxLength;
    if (max != null && text.runes.length > max) {
      setState(() => _tooLong = true);
      return;
    }
    widget.onAnswer(text);
  }

  void _pick(String option) {
    final chosen = _chosen[_at];
    if (_question.multiple) {
      setState(() => chosen.contains(option) ? chosen.remove(option) : chosen.add(option));
      return;
    }
    // One answer: the option replaces whatever was there, and moves on.
    chosen
      ..clear()
      ..add(option);
    _typed[_at] = '';
    _next();
    if (mounted) setState(() {});
  }

  void _type(String text) => setState(() {
        _typed[_at] = text;
        if (!_question.multiple && text.trim().isNotEmpty) _chosen[_at].clear();
      });

  void _skip() {
    _chosen[_at].clear();
    _typed[_at] = '';
    _next();
  }

  @override
  Widget build(BuildContext context) {
    super.build(context);
    final theme = Theme.of(context);
    final q = _question;
    final total = widget.questions.length;
    final answered = _answer(_at).isNotEmpty;
    return Container(
      margin: const EdgeInsets.only(top: 8, bottom: 4),
      padding: const EdgeInsetsDirectional.fromSTEB(16, 4, 4, 12),
      decoration: BoxDecoration(
        color: theme.colorScheme.surface,
        border: Border.all(color: theme.colorScheme.outlineVariant),
        borderRadius: BorderRadius.circular(16),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        mainAxisSize: MainAxisSize.min,
        children: [
          Row(
            children: [
              Expanded(
                child: Text(
                  total > 1 ? t('question_of').replaceAll('{n}', '${_at + 1}').replaceAll('{total}', '$total') : '',
                  style: theme.textTheme.labelMedium?.copyWith(color: theme.colorScheme.onSurfaceVariant),
                ),
              ),
              IconButton(icon: const Icon(Icons.close, size: 18), tooltip: t('dismiss'), onPressed: widget.onClose),
            ],
          ),
          Padding(
            padding: const EdgeInsetsDirectional.only(end: 12),
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.stretch,
              children: [
                Text(q.text, style: theme.textTheme.titleSmall),
                if (q.multiple)
                  Text(t('choose_several'),
                      style: theme.textTheme.bodySmall?.copyWith(color: theme.colorScheme.onSurfaceVariant)),
                const SizedBox(height: 8),
                for (final o in q.options)
                  _Option(
                    text: o,
                    multiple: q.multiple,
                    chosen: _chosen[_at].contains(o),
                    onTap: () => _pick(o),
                  ),
                TextField(
                  controller: _own,
                  minLines: 1,
                  maxLines: 3,
                  keyboardType: TextInputType.text,
                  textInputAction: _last ? TextInputAction.send : TextInputAction.next,
                  decoration: InputDecoration(hintText: t('own_answer'), isDense: true),
                  onChanged: _type,
                  onEditingComplete: () {}, // keeps the focus for the next question
                  onSubmitted: (_) {
                    if (_answer(_at).isNotEmpty) _next();
                  },
                ),
                if (_tooLong)
                  Padding(
                    padding: const EdgeInsets.only(top: 4),
                    child: Text(t('too_long').replaceAll('{max}', '${widget.maxLength}'),
                        style: TextStyle(color: theme.colorScheme.error)),
                  ),
                const SizedBox(height: 8),
                Row(
                  children: [
                    if (_at > 0) TextButton(onPressed: () => _goTo(_at - 1), child: Text(t('back'))),
                    const Spacer(),
                    TextButton(onPressed: _skip, child: Text(t('skip'))),
                    const SizedBox(width: 8),
                    FilledButton.tonal(onPressed: answered ? _next : null, child: Text(t(_last ? 'send' : 'next'))),
                  ],
                ),
              ],
            ),
          ),
        ],
      ),
    );
  }
}

/// One suggested answer.
class _Option extends StatelessWidget {
  const _Option({required this.text, required this.multiple, required this.chosen, required this.onTap});

  final String text;
  final bool multiple;
  final bool chosen;
  final VoidCallback onTap;

  @override
  Widget build(BuildContext context) {
    final scheme = Theme.of(context).colorScheme;
    return Padding(
      padding: const EdgeInsets.only(bottom: 6),
      child: Semantics(
        button: true,
        selected: chosen,
        child: Material(
          color: chosen ? scheme.secondaryContainer : scheme.surfaceContainerHigh,
          borderRadius: BorderRadius.circular(10),
          child: InkWell(
            borderRadius: BorderRadius.circular(10),
            onTap: onTap,
            child: Padding(
              padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 10),
              child: Row(
                children: [
                  if (multiple) ...[
                    Icon(chosen ? Icons.check_box : Icons.check_box_outline_blank, size: 20),
                    const SizedBox(width: 10),
                  ],
                  Expanded(child: Text(text)),
                  if (!multiple) Icon(chosen ? Icons.check : Icons.chevron_right, size: 18),
                ],
              ),
            ),
          ),
        ),
      ),
    );
  }
}
