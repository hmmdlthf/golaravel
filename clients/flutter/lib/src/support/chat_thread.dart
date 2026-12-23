// The support chat's thread: the messages of one ticket (or of a new one),
// its state lines, and the composer.

import 'dart:async';

import 'package:flutter/foundation.dart' show defaultTargetPlatform;
// Flutter 3.47 deprecates this library for package:material_ui; it stays
// until the package's Flutter floor (3.22) can use the replacement.
// ignore: deprecated_member_use
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import '../errors.dart';
import 'chat_questions.dart';
import 'chat_voice.dart';
import 'controller.dart';
import 'models.dart';
import 'texts.dart';

/// One thread and its composer, with voice notes through [voice].
class SupportThreadView extends StatefulWidget {
  const SupportThreadView({
    super.key,
    required this.controller,
    required this.voice,
    required this.lang,
    required this.onBack,
    this.onRequests,
  });

  final SupportChatController controller;
  final SupportVoice voice;
  final String lang;
  final VoidCallback onBack;

  /// Opens the user's requests; its button shows when the server lists them.
  final VoidCallback? onRequests;

  @override
  State<SupportThreadView> createState() => _SupportThreadViewState();
}

class _SupportThreadViewState extends State<SupportThreadView> with WidgetsBindingObserver {
  final _text = TextEditingController();
  late final _focus = FocusNode(onKeyEvent: _onKey);

  /// The message whose questions the user closed without answering.
  String? _closedQuestions;

  /// A "talk to a person" request is in flight.
  bool _asking = false;

  String t(String key) => supportText(widget.lang, key);

  @override
  void initState() {
    super.initState();
    WidgetsBinding.instance.addObserver(this);
    final life = WidgetsBinding.instance.lifecycleState;
    widget.controller.viewing = life == null || life == AppLifecycleState.resumed;
  }

  @override
  void didUpdateWidget(SupportThreadView old) {
    super.didUpdateWidget(old);
    if (identical(old.controller, widget.controller)) return;
    widget.controller.viewing = old.controller.viewing;
    old.controller.viewing = false;
  }

  /// A message is seen only while the app is in front.
  @override
  void didChangeAppLifecycleState(AppLifecycleState state) =>
      widget.controller.viewing = state == AppLifecycleState.resumed;

  @override
  void dispose() {
    WidgetsBinding.instance.removeObserver(this);
    widget.controller.viewing = false;
    widget.voice.leaveThread();
    _text.dispose();
    _focus.dispose();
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

  /// Enter sends and Shift+Enter starts a new line. Enter that ends an input
  /// method's composition is left to it.
  KeyEventResult _onKey(FocusNode node, KeyEvent event) {
    final enter = event.logicalKey == LogicalKeyboardKey.enter || event.logicalKey == LogicalKeyboardKey.numpadEnter;
    if (!enter || event is KeyUpEvent || _text.value.isComposingRangeValid) return KeyEventResult.ignored;
    if (HardwareKeyboard.instance.isShiftPressed) {
      final v = _text.value;
      final at = v.selection.isValid ? v.selection : TextSelection.collapsed(offset: v.text.length);
      setState(() {
        _text.value = TextEditingValue(
          text: v.text.replaceRange(at.start, at.end, '\n'),
          selection: TextSelection.collapsed(offset: at.start + 1),
        );
      });
    } else if (event is KeyDownEvent) {
      _send();
    }
    return KeyEventResult.handled;
  }

  /// On a phone the keyboard's own key sends. Elsewhere the field takes new
  /// lines and [_onKey] sends: a "send" action would also take Shift+Enter
  /// on the web.
  static TextInputAction get _action => switch (defaultTargetPlatform) {
        TargetPlatform.android || TargetPlatform.iOS => TextInputAction.send,
        _ => TextInputAction.newline,
      };

  /// Sends a failed entry again; a voice note's refusal may hide the mic.
  Future<void> _retry(ChatEntry e) async {
    await widget.controller.retry(e);
    if (mounted) widget.voice.noteResult(e);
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
    final open = c.openQuestions;
    final asked = open == null || open.id == _closedQuestions ? null : open;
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
            if (widget.onRequests != null && c.config?.requests == true)
              IconButton(icon: const Icon(Icons.checklist), tooltip: t('requests'), onPressed: widget.onRequests),
            if (ticket != null && !ticket.isLive)
              TextButton(onPressed: _asking ? null : _talkToPerson, child: Text(t('human'))),
          ],
        ),
        if (c.loading) const LinearProgressIndicator(),
        Expanded(
          // Reversed, so it opens at the newest entry and stays there as
          // entries arrive.
          child: ListView(
            reverse: true,
            padding: const EdgeInsets.all(12),
            children: [
              if (asked != null)
                SupportQuestionCard(
                  key: ValueKey('questions-${asked.id}'),
                  questions: asked.questions,
                  lang: widget.lang,
                  maxLength: c.config?.maxMessageLen,
                  onAnswer: (text) => unawaited(c.send(text)),
                  onClose: () => setState(() => _closedQuestions = asked.id),
                ),
              for (final e in c.thread.reversed)
                // The card asks the questions while they are open.
                if (asked == null || e.message?.id != asked.id || asked.intro.isNotEmpty)
                  _EntryView(
                    introOnly: asked != null && e.message?.id == asked.id,
                    key: ValueKey(e.key),
                    entry: e,
                    tick: c.tickOf(e),
                    voice: widget.voice,
                    lang: widget.lang,
                    maxMessageLen: c.config?.maxMessageLen,
                    onRetry: () => unawaited(_retry(e)),
                  ),
            ],
          ),
        ),
        // Off while a SupportGuide runs the walk in this app.
        if (c.walkNotice) _Notice(t('walk_web')),
        if (ticket != null && ticket.isClosed) _Notice(t('resolved')),
        if (ticket != null && c.connectionKnown && !c.connected && !c.streamEnded) _Notice(t('reconnecting')),
        if (c.error != null) SupportErrorLine(controller: c, lang: widget.lang),
        ListenableBuilder(listenable: widget.voice, builder: (context, _) => _composer(theme)),
      ],
    );
  }

  Widget _composer(ThemeData theme) {
    final c = widget.controller;
    final voice = widget.voice;
    final recording = voice.recording;
    final max = c.config?.maxMessageLen;
    final length = _text.text.runes.length;
    final tooLong = c.checkText(_text.text) == LimitProblem.tooLong;
    final error = TextStyle(color: theme.colorScheme.error);
    final problem = voice.problem;
    return Padding(
      padding: const EdgeInsets.fromLTRB(12, 4, 12, 12),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          if (tooLong) Text(t('too_long').replaceAll('{max}', '$max'), style: error),
          if (problem != null) Text(t(problem), style: error),
          Row(
            children: [
              Expanded(
                child: recording
                    ? Text(_clock(voice.elapsed), style: theme.textTheme.bodyLarge)
                    : TextField(
                        controller: _text,
                        focusNode: _focus,
                        enabled: c.config != null,
                        minLines: 1,
                        maxLines: 5,
                        keyboardType: TextInputType.multiline,
                        textInputAction: _action,
                        decoration: InputDecoration(hintText: t('placeholder')),
                        onChanged: (_) => setState(() {}),
                        onSubmitted: (_) => _send(),
                      ),
              ),
              if (recording)
                IconButton(
                  icon: const Icon(Icons.stop),
                  tooltip: t('stop'),
                  onPressed: () => unawaited(voice.stopRecording()),
                )
              else if (voice.micFor(c))
                IconButton(
                  icon: const Icon(Icons.mic),
                  tooltip: t('record'),
                  onPressed: voice.busy ? null : () => unawaited(voice.startRecording(c)),
                ),
              const SizedBox(width: 8),
              FilledButton(onPressed: _canSend && !recording ? _send : null, child: Text(t('send'))),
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

/// Seconds as `m:ss`, e.g. `1:05`.
String _clock(int seconds) => '${seconds ~/ 60}:${(seconds % 60).toString().padLeft(2, '0')}';

/// One line of the thread: who sent it, what it says, a voice note's play
/// control, and for a failed send why and a Retry.
class _EntryView extends StatelessWidget {
  const _EntryView({
    super.key,
    required this.entry,
    required this.voice,
    required this.lang,
    required this.maxMessageLen,
    required this.onRetry,
    this.tick,
    this.introOnly = false,
  });

  final ChatEntry entry;

  /// How far the user's message got; null shows no ticks.
  final SupportTick? tick;
  final SupportVoice voice;
  final String lang;
  final int? maxMessageLen;
  final VoidCallback onRetry;

  /// Shows only what the message says before its questions.
  final bool introOnly;

  /// Why the send failed, when the user can tell what to do about it.
  String? _reason() {
    String t(String key) => supportText(lang, key);
    final err = entry.error;
    final retryAfter = entry.retryAfter;
    if (retryAfter != null) return t('rate_limited').replaceAll('{seconds}', '$retryAfter');
    if (err is GoLaravelNetworkError) return t('offline');
    if (err is GoLaravelHttpError) {
      switch (err.code) {
        case 'message_too_long':
          return maxMessageLen == null ? null : t('too_long').replaceAll('{max}', '$maxMessageLen');
        case 'recording_too_large':
          return t('recording_too_large');
        case 'recording_too_long':
          return t('recording_too_long');
        case 'voice_unavailable':
          return err.message.isEmpty ? t('voice_unavailable') : err.message;
      }
    }
    return null;
  }

  String _content(SupportMessage? m) {
    if (m == null) return entry.text ?? '';
    if (introOnly) return m.intro;
    return m.questions.isEmpty ? m.content : m.content.replaceAll('\u2610 ', '- ');
  }

  String _sender(SupportMessage? m) {
    String t(String key) => supportText(lang, key);
    if (m == null || m.isUser) return t('you');
    if (m.isAi) return t('ai');
    if (m.isAgent) return m.senderName.isEmpty ? t('staff') : '${t('staff')} · ${m.senderName}';
    return m.senderName;
  }

  @override
  Widget build(BuildContext context) {
    String t(String key) => supportText(lang, key);
    final theme = Theme.of(context);
    final m = entry.message;
    // A line of the conversation itself, not something anyone said.
    if (m != null && m.isSystem) return _SystemLine(m.content);
    final mine = m == null || m.isUser;
    final failed = entry.state == EntryState.failed;
    final reason = failed ? _reason() : null;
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
          // As wide as the text, with the ticks at its end.
          child: IntrinsicWidth(
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.start,
              mainAxisSize: MainAxisSize.min,
              children: [
                Text(_sender(m), style: theme.textTheme.labelSmall),
                if (m != null && m.hasAudio)
                  _PlayControl(voice: voice, recordingId: m.recordingId!, lang: lang)
                else if (m == null && entry.audio != null)
                  const Icon(Icons.mic, size: 20),
                Text(_content(m)),
                if (tick != null)
                  Align(
                    alignment: AlignmentDirectional.centerEnd,
                    child: SupportTickMark(tick!, label: supportText(lang, 'tick_${tick!.name}')),
                  ),
                if (failed) ...[
                  Text(t('failed'), style: error),
                  if (reason != null) Text(reason, style: error),
                  TextButton(onPressed: onRetry, child: Text(t('retry'))),
                ],
              ],
            ),
          ),
        ),
      ),
    );
  }
}

/// What happened in the conversation, e.g. that a person answers from here
/// on: centred, at its place among the messages.
class _SystemLine extends StatelessWidget {
  const _SystemLine(this.text);

  final String text;

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    return Center(
      child: Container(
        margin: const EdgeInsets.symmetric(vertical: 8),
        padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 6),
        constraints: const BoxConstraints(maxWidth: 480),
        decoration: BoxDecoration(
          border: Border.all(color: theme.colorScheme.outlineVariant),
          borderRadius: BorderRadius.circular(12),
        ),
        child: Text(
          text,
          textAlign: TextAlign.center,
          style: theme.textTheme.bodySmall?.copyWith(color: theme.colorScheme.onSurfaceVariant),
        ),
      ),
    );
  }
}

/// The ticks of one message: one when sent, two when delivered, two blue ones
/// when seen. [label] is what a screen reader and the tooltip say.
class SupportTickMark extends StatelessWidget {
  const SupportTickMark(this.tick, {required this.label, super.key});

  final SupportTick tick;
  final String label;

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final blue = theme.brightness == Brightness.dark ? const Color(0xFF53BDEB) : const Color(0xFF0277BD);
    return Tooltip(
      message: label,
      excludeFromSemantics: true,
      child: Icon(
        tick == SupportTick.sent ? Icons.done : Icons.done_all,
        size: 16,
        color: tick == SupportTick.read ? blue : theme.colorScheme.onSurfaceVariant,
        semanticLabel: label,
      ),
    );
  }
}

/// Play/pause for one voice note.
class _PlayControl extends StatelessWidget {
  const _PlayControl({required this.voice, required this.recordingId, required this.lang});

  final SupportVoice voice;
  final String recordingId;
  final String lang;

  @override
  Widget build(BuildContext context) => ListenableBuilder(
        listenable: voice,
        builder: (context, _) {
          final on = voice.isPlaying(recordingId);
          return Row(
            mainAxisSize: MainAxisSize.min,
            children: [
              IconButton(
                icon: Icon(on ? Icons.pause : Icons.play_arrow),
                tooltip: supportText(lang, on ? 'pause' : 'play'),
                onPressed: () => unawaited(voice.toggle(recordingId)),
              ),
              if (voice.playFailed(recordingId))
                Flexible(
                  child: Text(
                    supportText(lang, 'error'),
                    style: TextStyle(color: Theme.of(context).colorScheme.error),
                  ),
                ),
            ],
          );
        },
      );
}

/// The controller's last failure, with a Retry while the limits have not
/// loaded (nothing can be sent until they do).
class SupportErrorLine extends StatelessWidget {
  const SupportErrorLine({super.key, required this.controller, required this.lang});

  final SupportChatController controller;
  final String lang;

  @override
  Widget build(BuildContext context) {
    final c = controller;
    return Padding(
      padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 4),
      child: Row(
        mainAxisAlignment: MainAxisAlignment.center,
        children: [
          Flexible(
            child: Text(supportText(lang, 'error'), style: TextStyle(color: Theme.of(context).colorScheme.error)),
          ),
          if (c.startFailed && !c.loading)
            TextButton(onPressed: () => unawaited(c.start()), child: Text(supportText(lang, 'retry'))),
        ],
      ),
    );
  }
}

/// A one-line state of the thread, e.g. "handed to a person".
class _Notice extends StatelessWidget {
  const _Notice(this.text);

  final String text;

  @override
  Widget build(BuildContext context) => Padding(
        padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 4),
        child: Text(
          text,
          textAlign: TextAlign.center,
          style: Theme.of(context).textTheme.bodySmall,
        ),
      );
}
