// The assistant's words: paragraphs, bullets, numbered lists and bold, as
// the web widget shows them, whole or while they are being written.

// Flutter 3.47 deprecates this library for package:material_ui; it stays
// until the package's Flutter floor (3.22) can use the replacement.
// ignore: deprecated_member_use
import 'package:flutter/material.dart';

/// One paragraph, or one item of a list when [marker] is set.
@visibleForTesting
class AnswerBlock {
  AnswerBlock(this.marker, this.text, {this.gap = true});

  /// `•`, or a number with its dot; null for a paragraph.
  final String? marker;
  String text;

  /// Stands apart from the block above; the items of one list do not.
  final bool gap;
}

final _item = RegExp(r'^\s*(?:[-*\u2022]|(\d{1,3})[.)])\s+(.*)$');
final _heading = RegExp(r'^#{1,6}\s+(.*)$');
final _bold = RegExp(r'\*\*([^\s*](?:[^*\n]*[^\s*])?)\*\*');

/// Splits [text] into its blocks. A heading is a bold paragraph.
@visibleForTesting
List<AnswerBlock> answerBlocks(String text) {
  final blocks = <AnswerBlock>[];
  var gap = true; // a blank line came before, or a heading
  for (final line in text.split('\n')) {
    if (line.trim().isEmpty) {
      gap = true;
      continue;
    }
    final item = _item.firstMatch(line);
    final heading = _heading.firstMatch(line);
    if (item != null) {
      final number = item[1];
      final last = blocks.lastOrNull?.marker;
      final same = last != null && (last == '•') == (number == null);
      blocks.add(AnswerBlock(number == null ? '•' : '$number.', item[2]!, gap: !same));
    } else if (heading != null) {
      blocks.add(AnswerBlock(null, '**${heading[1]!.replaceAll('**', '')}**'));
      gap = true;
      continue;
    } else if (!gap && blocks.isNotEmpty) {
      blocks.last.text += '\n${blocks.last.marker == null ? line : line.trim()}';
    } else {
      blocks.add(AnswerBlock(null, line));
    }
    gap = false;
  }
  return blocks;
}

/// [text] with its `**bold**` words bold.
List<InlineSpan> boldSpans(String text) {
  final spans = <InlineSpan>[];
  var at = 0;
  for (final m in _bold.allMatches(text)) {
    if (m.start > at) spans.add(TextSpan(text: text.substring(at, m.start)));
    spans.add(TextSpan(text: m[1], style: const TextStyle(fontWeight: FontWeight.w600)));
    at = m.end;
  }
  if (at < text.length) spans.add(TextSpan(text: text.substring(at)));
  return spans;
}

/// [text] without the stars of a bold word still being written.
@visibleForTesting
String withoutOpenBold(String text) {
  final at = text.lastIndexOf('\n') + 1;
  // One star is half of a pair on its way.
  var last = text.substring(at).replaceFirstMapped(RegExp(r'([^*])\*$'), (m) => m[1]!);
  if ('**'.allMatches(last).length.isOdd) {
    last = last.replaceFirstMapped(RegExp(r'\*\*([^*]*)$'), (m) => m[1]!);
  }
  return text.substring(0, at) + last;
}

/// The direction [text] is written in: that of its first letter, whatever
/// the chat's own is.
TextDirection? directionOf(String text) {
  final m = RegExp('[A-Za-z\u00c0-\u02af\u0370-\u058f\u0900-\u1fff\u0590-\u08ff\ufb1d-\ufdff\ufe70-\ufeff]').firstMatch(text);
  if (m == null) return null;
  return RegExp('[\u0590-\u08ff\ufb1d-\ufdff\ufe70-\ufeff]').hasMatch(m[0]!) ? TextDirection.rtl : TextDirection.ltr;
}

/// An answer of the assistant: paragraphs, lists and bold words, in the
/// direction it is written in. While it is [writing], a caret follows it.
class SupportAnswerText extends StatelessWidget {
  const SupportAnswerText(this.text, {super.key, this.writing = false, this.style});

  final String text;

  /// The text's style; the chat's own when null.
  final TextStyle? style;
  final bool writing;

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final style = this.style ?? theme.textTheme.bodyMedium?.copyWith(fontSize: 15, height: 1.55);
    final blocks = answerBlocks(writing ? withoutOpenBold(text) : text);
    final direction = directionOf(text) ?? Directionality.of(context);
    return Directionality(
      textDirection: direction,
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        mainAxisSize: MainAxisSize.min,
        children: [
          for (final (i, b) in blocks.indexed)
            Padding(
              padding: EdgeInsets.only(top: i == 0 ? 0 : (b.gap ? 10 : 5)),
              child: _line(b, style, writing && i == blocks.length - 1 ? theme.colorScheme.primary : null),
            ),
        ],
      ),
    );
  }

  Widget _line(AnswerBlock b, TextStyle? style, Color? caret) {
    final body = Text.rich(
      TextSpan(children: [
        ...boldSpans(b.text),
        if (caret != null)
          WidgetSpan(
            alignment: PlaceholderAlignment.middle,
            child: Container(
              width: 8,
              height: 16,
              margin: const EdgeInsetsDirectional.only(start: 3),
              decoration: BoxDecoration(color: caret, borderRadius: BorderRadius.circular(2)),
            ),
          ),
      ]),
      style: style,
    );
    if (b.marker == null) return body;
    return Row(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        ConstrainedBox(constraints: const BoxConstraints(minWidth: 22), child: Text('${b.marker} ', style: style)),
        Expanded(child: body),
      ],
    );
  }
}
