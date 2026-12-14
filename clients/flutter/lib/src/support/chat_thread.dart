// The support chat's thread: the messages of one ticket (or of a new one),
// its state lines, and the composer.

import 'dart:async';

import 'package:flutter/material.dart';

import '../errors.dart';
import 'controller.dart';
import 'models.dart';
import 'texts.dart';

/// One thread and its composer.
class SupportThreadView extends StatefulWidget {
  const SupportThreadView({super.key, required this.controller, required this.lang, required this.onBack});

  final SupportChatController controller;
  final String lang;
  final VoidCallback onBack;

  @override
  State<SupportThreadView> createState() => _SupportThreadViewState();
}

class _SupportThreadViewState extends State<SupportThreadView> {
  final _text = TextEditingController();

  /// A "talk to a person" request is in flight.
  bool _asking = false;

  String t(String key) => supportText(widget.lang, key);

  @override
  void dispose() {
    _text.dispose();
    super.dispose();
  }

  bool get _canSend => widget.controller.config != null && widget.controller.checkText(_text.text) == null;

  void _send() {
    if (!_canSend) return;
    final text = _text.text;
    _text.clear();
    setState(() {});
    unawaited(widget.controller.send(text));
  }

  Future<void> _talkToPerson() async {
    setState(() => _asking = true);
    try {
      await widget.controller.talkToPerson();
    } finally {
      if (mounted) setState(() => _asking = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final c = widget.controller;
    final ticket = c.current;
    final theme = Theme.of(context);
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        Row(
          children: [
            IconButton(icon: const BackButtonIcon(), tooltip: t('back'), onPressed: widget.onBack),
            Expanded(
              child: Text(
                ticket?.subject ?? t('new_conversation'),
                style: theme.textTheme.titleMedium,
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
              ),
            ),
            if (ticket != null && !ticket.isLive)
              TextButton(onPressed: _asking ? null : _talkToPerson, child: Text(t('human'))),
          ],
        ),
        if (c.loading) const LinearProgressIndicator(),
        Expanded(
          child: ListView(
            padding: const EdgeInsets.all(12),
            children: [
              for (final e in c.thread)
                _EntryView(key: ValueKey(e.key), entry: e, lang: widget.lang, onRetry: () => c.retry(e)),
            ],
          ),
        ),
        if (c.walkNotice) _Notice(t('walk_web')),
        if (ticket != null && ticket.isLive) _Notice(t('handed_off')),
        if (ticket != null && ticket.isClosed) _Notice(t('resolved')),
        if (ticket != null && c.connectionKnown && !c.connected) _Notice(t('reconnecting')),
        if (c.error != null) _Notice(t('error'), color: theme.colorScheme.error),
        _composer(theme),
      ],
    );
  }

  Widget _composer(ThemeData theme) {
    final c = widget.controller;
    final max = c.config?.maxMessageLen;
    final length = _text.text.runes.length;
    final tooLong = c.checkText(_text.text) == LimitProblem.tooLong;
    return Padding(
      padding: const EdgeInsets.fromLTRB(12, 4, 12, 12),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          if (tooLong)
            Text(t('too_long').replaceAll('{max}', '$max'), style: TextStyle(color: theme.colorScheme.error)),
          Row(
            children: [
              Expanded(
                child: TextField(
                  controller: _text,
                  enabled: c.config != null,
                  minLines: 1,
                  maxLines: 5,
                  textInputAction: TextInputAction.send,
                  decoration: InputDecoration(hintText: t('placeholder')),
                  onChanged: (_) => setState(() {}),
                  onSubmitted: (_) => _send(),
                ),
              ),
              const SizedBox(width: 8),
              FilledButton(onPressed: _canSend ? _send : null, child: Text(t('send'))),
            ],
          ),
          // The counter shows within 10 % of the limit.
          if (max != null && length * 10 >= max * 9)
            Text(
              '$length/$max',
              textAlign: TextAlign.end,
              style: theme.textTheme.bodySmall?.copyWith(color: tooLong ? theme.colorScheme.error : null),
            ),
        ],
      ),
    );
  }
}

/// One line of the thread: who sent it, what it says, and for a failed send
/// why and a Retry.
class _EntryView extends StatelessWidget {
  const _EntryView({super.key, required this.entry, required this.lang, required this.onRetry});

  final ChatEntry entry;
  final String lang;
  final VoidCallback onRetry;

  String _sender(SupportMessage? m) {
    String t(String key) => supportText(lang, key);
    if (m == null || m.isUser) return t('you');
    if (m.isAi) return t('ai');
    if (m.isAgent) return m.senderName.isEmpty ? t('staff') : '${t('staff')} · ${m.senderName}';
    if (m.isSystem) return t('system');
    return m.senderName;
  }

  @override
  Widget build(BuildContext context) {
    String t(String key) => supportText(lang, key);
    final theme = Theme.of(context);
    final m = entry.message;
    final mine = m == null || m.isUser;
    final failed = entry.state == EntryState.failed;
    final retryAfter = entry.retryAfter;
    final error = TextStyle(color: theme.colorScheme.error);
    return Align(
      alignment: mine ? AlignmentDirectional.centerEnd : AlignmentDirectional.centerStart,
      child: Container(
        margin: const EdgeInsets.symmetric(vertical: 4),
        padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 8),
        constraints: const BoxConstraints(maxWidth: 480),
        decoration: BoxDecoration(
          color: mine ? theme.colorScheme.primaryContainer : theme.colorScheme.surfaceContainerHighest,
          borderRadius: BorderRadius.circular(12),
        ),
        child: Opacity(
          opacity: entry.state == EntryState.sending ? 0.6 : 1,
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.start,
            mainAxisSize: MainAxisSize.min,
            children: [
              Text(_sender(m), style: theme.textTheme.labelSmall),
              Text(m?.content ?? entry.text ?? ''),
              if (failed) ...[
                Text(t('failed'), style: error),
                if (retryAfter != null)
                  Text(t('rate_limited').replaceAll('{seconds}', '$retryAfter'), style: error)
                else if (entry.error is GoLaravelNetworkError)
                  Text(t('offline'), style: error),
                TextButton(onPressed: onRetry, child: Text(t('retry'))),
              ],
            ],
          ),
        ),
      ),
    );
  }
}

/// A one-line state of the thread, e.g. "handed to a person".
class _Notice extends StatelessWidget {
  const _Notice(this.text, {this.color});

  final String text;
  final Color? color;

  @override
  Widget build(BuildContext context) => Padding(
        padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 4),
        child: Text(
          text,
          textAlign: TextAlign.center,
          style: Theme.of(context).textTheme.bodySmall?.copyWith(color: color),
        ),
      );
}
