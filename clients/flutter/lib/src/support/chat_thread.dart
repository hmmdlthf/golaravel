// The support chat's thread: the messages of one ticket (or of a new one),
// its state lines, and the composer.

import 'dart:async';

import 'package:flutter/foundation.dart' show defaultTargetPlatform;
// Flutter 3.47 deprecates this library for package:material_ui; it stays
// until the package's Flutter floor (3.22) can use the replacement.
// ignore: deprecated_member_use
import 'package:flutter/material.dart';
import 'package:flutter/rendering.dart' show RenderProxyBox;
import 'package:flutter/services.dart';

import '../errors.dart';
import 'chat_answer.dart';
import 'chat_questions.dart';
import 'chat_voice.dart';
import 'chat_work.dart';
import 'controller.dart';
import 'models.dart';
import 'texts.dart';
import 'turn.dart';

/// A question the chat offers in a new conversation, to tap instead of
/// typing it.
class SupportSuggestion {
  const SupportSuggestion(this.text, {this.icon = Icons.chat_bubble_outline});

  final String text;
  final IconData icon;
}

/// One thread and its composer, with voice notes through [voice]. An empty
/// one greets with [hello], [intro] and the [suggestions].
class SupportThreadView extends StatefulWidget {
  const SupportThreadView({
    super.key,
    required this.controller,
    required this.voice,
    required this.lang,
    required this.text,
    this.hello,
    this.intro,
    this.suggestions = const [],
  });

  final SupportChatController controller;
  final SupportVoice voice;
  final String lang;

  /// What the user is writing; it outlives this view.
  final TextEditingController text;
  final String? hello;
  final String? intro;
  final List<SupportSuggestion> suggestions;

  @override
  State<SupportThreadView> createState() => _SupportThreadViewState();
}

class _SupportThreadViewState extends State<SupportThreadView> with WidgetsBindingObserver {
  TextEditingController get _text => widget.text;
  final _scroll = ScrollController();
  final _growth = _Growth();

  /// The newest message is out of sight.
  final _above = ValueNotifier(false);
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
    _scroll.addListener(() => _above.value = _scroll.offset > _nearEnd);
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
    _scroll.dispose();
    _above.dispose();
    _focus.dispose();
    super.dispose();
  }

  bool get _canSend =>
      widget.controller.config != null &&
      widget.controller.turn == null &&
      widget.controller.checkText(_text.text) == null;

  void _send() {
    if (!_canSend) return;
    final text = _text.text;
    _text.clear();
    _ask(text);
  }

  void _ask(String text) {
    unawaited(widget.controller.send(text));
    if (_scroll.hasClients) _scroll.jumpTo(0);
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
    final open = c.openQuestions;
    final asked = open == null || open.id == _closedQuestions || c.turn != null ? null : open;
    final turn = c.turn;
    final empty = c.thread.isEmpty && turn == null && ticket == null;
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        if (c.loading) const LinearProgressIndicator(minHeight: 2),
        Expanded(
          child: empty
              ? (c.loading ? const SizedBox.shrink() : _greeting(context))
              : Stack(children: [
                  Positioned.fill(child: _messages(c, turn, asked)),
                  PositionedDirectional(bottom: 8, start: 0, end: 0, child: Center(child: _jump(context))),
                ]),
        ),
        // Off while a SupportGuide runs the walk in this app.
        if (c.walkNotice) _Notice(t('walk_web')),
        if (ticket != null && ticket.isClosed) _Notice(t('resolved')),
        if (ticket != null && c.connectionKnown && !c.connected && !c.streamEnded) _Notice(t('reconnecting')),
        if (c.error != null) SupportErrorLine(controller: c, lang: widget.lang),
        ListenableBuilder(
          listenable: Listenable.merge([widget.voice, _text, _focus]),
          builder: (context, _) => _composer(Theme.of(context)),
        ),
      ],
    );
  }

  // Reversed, so it opens at the newest entry and stays there as entries
  // arrive.
  Widget _messages(SupportChatController c, SupportTurn? turn, SupportMessage? asked) {
    final last = c.thread.where((e) => !(e.message?.isSystem ?? false)).lastOrNull;
    // Ticks tell whether a person saw a message: the assistant always does.
    final person = (c.current?.isLive ?? false) || c.thread.any((e) => e.message?.isAgent ?? false);
    final question = c.lastQuestion;
    return ListView(
      controller: _scroll,
      reverse: true,
      physics: _HoldPlacePhysics(_growth),
      padding: const EdgeInsets.fromLTRB(18, 8, 18, 16),
      children: [
        if (asked != null)
          SupportQuestionCard(
            key: ValueKey('questions-${asked.id}'),
            questions: asked.questions,
            lang: widget.lang,
            maxLength: c.config?.maxMessageLen,
            onAnswer: _ask,
            onClose: () => setState(() => _closedQuestions = asked.id),
          ),
        if (c.unanswered != null)
          _NoAnswer(
            reason: t(c.unansweredError is GoLaravelNetworkError ? 'dropped' : 'error'),
            lang: widget.lang,
            onRetry: () => unawaited(c.askAgain()),
          ),
        if (turn != null && !turn.answered)
          _Growing(
            key: ObjectKey(turn),
            growth: _growth,
            child: Padding(padding: const EdgeInsets.only(top: 16), child: _LiveAnswer(turn, lang: widget.lang)),
          ),
        for (final e in c.thread.reversed)
          // The card asks the questions while they are open.
          if (asked == null || e.message?.id != asked.id || asked.intro.isNotEmpty || e.work != null)
            _EntryView(
              introOnly: asked != null && e.message?.id == asked.id,
              key: ValueKey(e.key),
              entry: e,
              tick: person ? c.tickOf(e) : null,
              voice: widget.voice,
              lang: widget.lang,
              maxMessageLen: c.config?.maxMessageLen,
              onRetry: () => unawaited(_retry(e)),
              onAgain: identical(e, last) && turn == null && c.unanswered == null && question != null
                  ? () => _ask(question)
                  : null,
            ),
      ],
    );
  }

  Widget _jump(BuildContext context) {
    final scheme = Theme.of(context).colorScheme;
    return ValueListenableBuilder(
      valueListenable: _above,
      builder: (context, above, _) => !above
          ? const SizedBox.shrink()
          : Material(
              color: scheme.surface,
              elevation: 3,
              shape: CircleBorder(side: BorderSide(color: scheme.outlineVariant)),
              child: IconButton(
                icon: const Icon(Icons.arrow_downward, size: 20),
                tooltip: t('jump'),
                onPressed: () => _scroll.jumpTo(0),
              ),
            ),
    );
  }

  /// What a new conversation shows: a question, what the chat can do, and
  /// what others ask.
  Widget _greeting(BuildContext context) {
    final theme = Theme.of(context);
    final scheme = theme.colorScheme;
    // The app's words may be in another language than the chat: they keep
    // their own direction, on the chat's side.
    final align = Directionality.of(context) == TextDirection.rtl ? TextAlign.right : TextAlign.left;
    Text say(String text, TextStyle? style) =>
        Text(text, style: style, textAlign: align, textDirection: directionOf(text));
    return LayoutBuilder(
      builder: (context, box) => SingleChildScrollView(
        padding: const EdgeInsets.fromLTRB(18, 8, 18, 12),
        child: ConstrainedBox(
          constraints: BoxConstraints(minHeight: box.maxHeight > 20 ? box.maxHeight - 20 : 0),
          child: Column(
            mainAxisAlignment: MainAxisAlignment.end,
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [
              Semantics(
                header: true,
                child: say(
                  widget.hello ?? t('hello'),
                  theme.textTheme.titleLarge?.copyWith(fontSize: 23, height: 1.2, fontWeight: FontWeight.w600),
                ),
              ),
              const SizedBox(height: 6),
              say(widget.intro ?? t('intro'),
                  theme.textTheme.bodyMedium?.copyWith(fontSize: 15, color: scheme.onSurfaceVariant)),
              const SizedBox(height: 16),
              for (final s in widget.suggestions)
                InkWell(
                  onTap: widget.controller.config == null ? null : () => _ask(s.text),
                  child: Container(
                    constraints: const BoxConstraints(minHeight: 48),
                    padding: const EdgeInsets.symmetric(vertical: 12, horizontal: 2),
                    decoration: BoxDecoration(border: Border(top: BorderSide(color: scheme.outlineVariant))),
                    child: Row(children: [
                      Icon(s.icon, size: 20, color: scheme.primary),
                      const SizedBox(width: 12),
                      Expanded(child: say(s.text, theme.textTheme.bodyMedium?.copyWith(fontSize: 15))),
                    ]),
                  ),
                ),
            ],
          ),
        ),
      ),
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
    final scheme = theme.colorScheme;
    final turn = c.turn;
    final ticket = c.current;
    const none = InputBorder.none;
    return Padding(
      padding: const EdgeInsets.fromLTRB(12, 4, 12, 12),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          if (tooLong)
            Padding(
              padding: const EdgeInsets.fromLTRB(8, 0, 8, 6),
              child: Text(t('too_long').replaceAll('{max}', '$max'), style: error),
            ),
          if (problem != null)
            Padding(padding: const EdgeInsets.fromLTRB(8, 0, 8, 6), child: Text(t(problem), style: error)),
          GestureDetector(
            behavior: HitTestBehavior.opaque,
            onTap: _focus.requestFocus,
            child: Container(
              // The border's width changes, not the field's size.
              padding: EdgeInsets.all(_focus.hasFocus ? 4 : 5),
              decoration: BoxDecoration(
                color: scheme.surface,
                border: Border.all(
                    color: _focus.hasFocus ? scheme.primary : scheme.outlineVariant, width: _focus.hasFocus ? 2 : 1),
                borderRadius: BorderRadius.circular(22),
              ),
              child: Column(
                crossAxisAlignment: CrossAxisAlignment.stretch,
                children: [
                  if (recording)
                    Padding(
                      padding: const EdgeInsets.fromLTRB(10, 9, 10, 4),
                      child: Text(_clock(voice.elapsed), style: theme.textTheme.bodyLarge),
                    )
                  else
                    TextField(
                      controller: _text,
                      focusNode: _focus,
                      enabled: c.config != null,
                      minLines: 1,
                      maxLines: 5,
                      textDirection: directionOf(_text.text),
                      keyboardType: TextInputType.multiline,
                      textInputAction: _action,
                      style: theme.textTheme.bodyLarge?.copyWith(fontSize: 16, height: 1.4),
                      decoration: InputDecoration(
                        hintText: t('placeholder'),
                        hintStyle: theme.textTheme.bodyLarge
                            ?.copyWith(fontSize: 16, height: 1.4, color: scheme.onSurfaceVariant),
                        isDense: true,
                        filled: false,
                        contentPadding: const EdgeInsets.fromLTRB(10, 9, 10, 4),
                        border: none,
                        enabledBorder: none,
                        focusedBorder: none,
                        disabledBorder: none,
                      ),
                      onEditingComplete: () {}, // keeps the focus for the next message
                      onSubmitted: (_) => _send(),
                    ),
                  Row(
                    children: [
                      Expanded(
                        child: Align(
                          alignment: AlignmentDirectional.centerStart,
                          child: ticket != null && !ticket.isLive
                              ? TextButton.icon(
                                  onPressed: _asking ? null : _talkToPerson,
                                  style: TextButton.styleFrom(
                                    foregroundColor: scheme.onSurfaceVariant,
                                    minimumSize: const Size(0, 44),
                                    padding: const EdgeInsets.symmetric(horizontal: 10),
                                    shape: const StadiumBorder(),
                                  ),
                                  icon: const Icon(Icons.person_outline, size: 20),
                                  label: Text(t('human'), overflow: TextOverflow.ellipsis),
                                )
                              : const SizedBox(height: 44),
                        ),
                      ),
                      // The counter shows within 10 % of the limit.
                      if (max != null && length * 10 >= max * 9)
                        Padding(
                          padding: const EdgeInsets.symmetric(horizontal: 8),
                          child: Text(
                            '$length/$max',
                            style: theme.textTheme.bodySmall?.copyWith(color: tooLong ? scheme.error : null),
                          ),
                        ),
                      if (recording)
                        IconButton(
                          icon: const Icon(Icons.stop),
                          color: scheme.error,
                          tooltip: t('stop'),
                          onPressed: () => unawaited(voice.stopRecording()),
                        )
                      else if (voice.micFor(c))
                        IconButton(
                          icon: const Icon(Icons.mic_none),
                          tooltip: t('record'),
                          onPressed: voice.busy || turn != null ? null : () => unawaited(voice.startRecording(c)),
                        ),
                      const SizedBox(width: 4),
                      IconButton.filled(
                        key: const Key('support-send'),
                        constraints: const BoxConstraints.tightFor(width: 44, height: 44),
                        icon: Icon(turn == null ? Icons.arrow_upward : Icons.stop_rounded, size: 22),
                        tooltip: t(turn == null ? 'send' : 'stop_reply'),
                        onPressed: turn == null
                            ? (_canSend && !recording ? _send : null)
                            : (turn.stopping ? null : () => unawaited(c.stop())),
                      ),
                    ],
                  ),
                ],
              ),
            ),
          ),
        ],
      ),
    );
  }
}

/// This close to the newest message, the thread follows it.
const _nearEnd = 60.0;

/// How much the answer being written grew since the thread was last laid out.
class _Growth {
  double? height;
  double by = 0;
}

/// Reports its child's growth to [growth].
class _Growing extends SingleChildRenderObjectWidget {
  const _Growing({super.key, required this.growth, required super.child});

  final _Growth growth;

  @override
  RenderObject createRenderObject(BuildContext context) => _RenderGrowing(growth..height = null);

  @override
  void updateRenderObject(BuildContext context, _RenderGrowing renderObject) => renderObject.growth = growth;
}

class _RenderGrowing extends RenderProxyBox {
  _RenderGrowing(this.growth);

  _Growth growth;

  @override
  void performLayout() {
    super.performLayout();
    final was = growth.height;
    if (was != null) growth.by += size.height - was;
    growth.height = size.height;
  }
}

/// Keeps what the user reads in its place while the answer below grows. At
/// the end of the thread it stays at the end.
class _HoldPlacePhysics extends ScrollPhysics {
  const _HoldPlacePhysics(this.growth, {super.parent});

  final _Growth growth;

  @override
  _HoldPlacePhysics applyTo(ScrollPhysics? ancestor) => _HoldPlacePhysics(growth, parent: buildParent(ancestor));

  @override
  double adjustPositionForNewDimensions({
    required ScrollMetrics oldPosition,
    required ScrollMetrics newPosition,
    required bool isScrolling,
    required double velocity,
  }) {
    final by = growth.by;
    growth.by = 0;
    if (by != 0 && oldPosition.pixels > _nearEnd) return newPosition.pixels + by;
    return super.adjustPositionForNewDimensions(
        oldPosition: oldPosition, newPosition: newPosition, isScrolling: isScrolling, velocity: velocity);
  }
}

/// The assistant at work: its steps, then the answer as it is written.
class _LiveAnswer extends StatelessWidget {
  const _LiveAnswer(this.turn, {required this.lang});

  final SupportTurn turn;
  final String lang;

  @override
  Widget build(BuildContext context) {
    final work = turn.work;
    if (turn.text.isEmpty) return SupportStepList(turn.steps, working: true);
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        if (work != null) SupportWorkLine(work, lang: lang),
        SupportAnswerText(turn.text, writing: true),
      ],
    );
  }
}

/// Stands where the answer would be, when it did not arrive.
class _NoAnswer extends StatelessWidget {
  const _NoAnswer({required this.reason, required this.lang, required this.onRetry});

  final String reason;
  final String lang;
  final VoidCallback onRetry;

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context);
    final error = theme.colorScheme.error;
    return Semantics(
      liveRegion: true,
      container: true,
      child: Container(
        margin: const EdgeInsets.only(top: 16),
        padding: const EdgeInsets.fromLTRB(14, 12, 14, 12),
        decoration: BoxDecoration(border: Border.all(color: error), borderRadius: BorderRadius.circular(14)),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            Text(supportText(lang, 'no_reply'),
                style: theme.textTheme.bodyMedium?.copyWith(color: error, fontWeight: FontWeight.w600)),
            Text(reason),
            const SizedBox(height: 10),
            FilledButton(onPressed: onRetry, child: Text(supportText(lang, 'retry'))),
          ],
        ),
      ),
    );
  }
}

/// Seconds as `m:ss`, e.g. `1:05`.
String _clock(int seconds) => '${seconds ~/ 60}:${(seconds % 60).toString().padLeft(2, '0')}';

/// One entry of the thread: the user's words in a bubble at the end, a
/// person's in one at the start, the assistant's across the whole width; a
/// voice note's play control; and for a failed send why, and a Retry.
class _EntryView extends StatelessWidget {
  const _EntryView({
    super.key,
    required this.entry,
    required this.voice,
    required this.lang,
    required this.maxMessageLen,
    required this.onRetry,
    this.tick,
    this.onAgain,
    this.introOnly = false,
  });

  final ChatEntry entry;

  /// How far the user's message got; null shows no ticks.
  final SupportTick? tick;
  final SupportVoice voice;
  final String lang;
  final int? maxMessageLen;
  final VoidCallback onRetry;

  /// Asks the question before this answer once more; null without a button.
  final VoidCallback? onAgain;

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
    final scheme = theme.colorScheme;
    final error = theme.textTheme.bodySmall?.copyWith(color: scheme.error);
    final content = _content(m);
    final work = entry.work;
    final spoken = m != null && m.hasAudio ? _PlayControl(voice: voice, recordingId: m.recordingId!, lang: lang) : null;
    if (m != null && m.isAi) {
      return Semantics(
        label: _sender(m),
        container: true,
        // Read out once it is all there, not word by word.
        liveRegion: work != null,
        child: Padding(
          padding: const EdgeInsets.only(top: 16),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [
              if (work != null) SupportWorkLine(work, lang: lang),
              if (spoken != null) spoken,
              if (content.isNotEmpty) SupportAnswerText(content),
              if (!introOnly && m.questions.isEmpty) _Actions(text: content, lang: lang, onAgain: onAgain),
            ],
          ),
        ),
      );
    }
    const round = Radius.circular(18), tail = Radius.circular(5);
    final tint = mine
        ? Color.alphaBlend(scheme.primary.withAlpha(theme.brightness == Brightness.dark ? 64 : 30), scheme.surface)
        : (theme.brightness == Brightness.dark ? const Color(0xFF143524) : const Color(0xFFE7F6EC));
    return Padding(
      padding: const EdgeInsets.only(top: 16),
      child: LayoutBuilder(
        builder: (context, box) => Column(
          crossAxisAlignment: mine ? CrossAxisAlignment.end : CrossAxisAlignment.start,
          children: [
            Semantics(
              label: mine ? _sender(m) : null,
              container: true,
              child: Opacity(
                opacity: entry.state == EntryState.sending && m == null ? 0.6 : 1,
                child: Container(
                  padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 9),
                  constraints: BoxConstraints(maxWidth: box.maxWidth * 0.84),
                  decoration: BoxDecoration(
                    color: tint,
                    borderRadius: BorderRadiusDirectional.only(
                      topStart: round,
                      topEnd: round,
                      bottomStart: mine ? round : tail,
                      bottomEnd: mine ? tail : round,
                    ),
                  ),
                  // As wide as the text, with the ticks at its end.
                  child: IntrinsicWidth(
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      mainAxisSize: MainAxisSize.min,
                      children: [
                        if (!mine)
                          Text(_sender(m),
                              style: theme.textTheme.bodySmall?.copyWith(fontSize: 13, fontWeight: FontWeight.w600)),
                        if (spoken != null) spoken,
                        if (m == null && entry.audio != null) const Icon(Icons.mic, size: 20),
                        if (content.isNotEmpty)
                          Text(content,
                              textDirection: directionOf(content),
                              style: theme.textTheme.bodyMedium?.copyWith(fontSize: 15, height: 1.45)),
                        if (tick != null)
                          Align(
                            alignment: AlignmentDirectional.centerEnd,
                            child: SupportTickMark(tick!, label: supportText(lang, 'tick_${tick!.name}')),
                          ),
                      ],
                    ),
                  ),
                ),
              ),
            ),
            if (failed) ...[
              const SizedBox(height: 4),
              Text(t('failed'), style: error?.copyWith(fontWeight: FontWeight.w600)),
              if (reason != null) Text(reason, style: error, textAlign: TextAlign.end),
              TextButton(onPressed: onRetry, child: Text(t('retry'))),
            ],
          ],
        ),
      ),
    );
  }
}

/// What the user can do with an answer.
class _Actions extends StatefulWidget {
  const _Actions({required this.text, required this.lang, this.onAgain});

  final String text;
  final String lang;
  final VoidCallback? onAgain;

  @override
  State<_Actions> createState() => _ActionsState();
}

class _ActionsState extends State<_Actions> {
  Timer? _copied;

  @override
  void dispose() {
    _copied?.cancel();
    super.dispose();
  }

  void _copy() {
    unawaited(Clipboard.setData(ClipboardData(text: widget.text)));
    _copied?.cancel();
    setState(() => _copied = Timer(const Duration(seconds: 2), () => setState(() => _copied = null)));
  }

  @override
  Widget build(BuildContext context) {
    String t(String key) => supportText(widget.lang, key);
    final color = Theme.of(context).colorScheme.onSurfaceVariant;
    final copied = _copied != null;
    return Transform.translate(
      // The icons, not their touch areas, line up with the text.
      offset: Offset(Directionality.of(context) == TextDirection.rtl ? 12 : -12, 0),
      child: Row(children: [
        IconButton(
          icon: Icon(copied ? Icons.check : Icons.copy_rounded, size: 18),
          color: color,
          tooltip: t(copied ? 'copied' : 'copy'),
          onPressed: _copy,
        ),
        if (widget.onAgain != null)
          IconButton(
            icon: const Icon(Icons.refresh_rounded, size: 20),
            color: color,
            tooltip: t('again'),
            onPressed: widget.onAgain,
          ),
      ]),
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
    final line = Expanded(child: Divider(color: theme.colorScheme.outlineVariant));
    return Padding(
      padding: const EdgeInsets.only(top: 16),
      child: LayoutBuilder(
        builder: (context, box) => Row(children: [
          line,
          Container(
            padding: const EdgeInsets.symmetric(horizontal: 10),
            constraints: BoxConstraints(maxWidth: box.maxWidth * 0.8),
            child: Text(
              text,
              textAlign: TextAlign.center,
              style: theme.textTheme.bodyMedium?.copyWith(fontSize: 14, color: theme.colorScheme.onSurfaceVariant),
            ),
          ),
          line,
        ]),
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
