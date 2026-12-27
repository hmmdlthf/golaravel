// SupportChat: the drop-in support chat. It shows one thread with its
// composer, or the earlier ones, and keeps them in the chat's language and
// direction. All state lives in a SupportChatController.

import 'dart:async';

// Flutter 3.47 deprecates this library for package:material_ui; it stays
// until the package's Flutter floor (3.22) can use the replacement.
// ignore: deprecated_member_use
import 'package:flutter/material.dart';

import 'chat_list.dart';
import 'chat_thread.dart';
import 'chat_voice.dart';
import 'client.dart';
import 'controller.dart';
import 'texts.dart';
import 'voice.dart';
import 'voice_plugins.dart';

export 'chat_thread.dart' show SupportSuggestion;

/// The support chat, for a screen or a sheet of the app.
///
/// It talks to the server through [client]. Its language is [language],
/// else the app's locale when the chat has it (see [supportLanguages]),
/// else English; Arabic is laid out right to left.
///
/// It opens in the conversation the user is in (see
/// [SupportChatController.recent]), else in a new one, which greets with
/// [hello], [intro] and the [suggestions] to tap. Its header has the
/// [title], a new chat, the earlier ones, and what the place it is shown in
/// can do: [onClose], and [onResize] while that place can be [big] or small.
///
/// Its colours are the theme's: `primary`, `surface`, `onSurface`,
/// `onSurfaceVariant`, `outlineVariant` and `error`.
///
/// Without a [controller] it makes one, starts it and disposes it. A given
/// [controller] is started when it has not loaded yet, and never disposed
/// here.
///
/// Voice notes are recorded with [recorder] and played with [player]; by
/// default [PluginVoiceRecorder] and [PluginVoicePlayer], made and disposed
/// here (given ones are never disposed here). The mic shows when the server
/// takes voice notes, the recorder is supported and the conversation
/// exists; microphone permission is asked for only when the mic is tapped,
/// and a denial hides the mic for the rest of this widget's life. A
/// recording stops itself at the server's length limit. A
/// `voice_unavailable` refusal hides the mic for the rest of this widget's
/// life.
class SupportChat extends StatefulWidget {
  const SupportChat({
    super.key,
    required this.client,
    this.language,
    this.controller,
    this.recorder,
    this.player,
    this.title,
    this.hello,
    this.intro,
    this.suggestions = const [],
    this.big = false,
    this.onResize,
    this.onClose,
  });

  final SupportClient client;
  final String? language;
  final SupportChatController? controller;
  final VoiceRecorder? recorder;
  final VoicePlayer? player;

  /// The header's text; "Support" when null.
  final String? title;

  /// What a new conversation greets with; the chat's own words when null.
  final String? hello;
  final String? intro;
  final List<SupportSuggestion> suggestions;

  /// The place the chat is in is at its larger size.
  final bool big;

  /// Changes that size; null leaves the button out.
  final VoidCallback? onResize;

  /// Closes the chat; null leaves the button out.
  final VoidCallback? onClose;

  @override
  State<SupportChat> createState() => _SupportChatState();
}

class _SupportChatState extends State<SupportChat> {
  SupportChatController? _owned;

  /// The controller this state has looked at starting, once per controller.
  SupportChatController? _started;

  /// The earlier conversations are shown, or the user's requests.
  bool _showEarlier = false;
  bool _showRequests = false;

  /// The user chose a conversation, so none is opened for them any more.
  bool _chose = false;

  /// Bumped for each conversation shown, so nothing of the last one stays.
  int _view = 0;

  final _text = TextEditingController();

  late SupportVoice _voice;
  VoiceRecorder? _ownedRecorder;
  VoicePlayer? _ownedPlayer;

  SupportChatController get _controller => widget.controller ?? _owned!;

  @override
  void initState() {
    super.initState();
    _makeVoice();
  }

  @override
  void didChangeDependencies() {
    super.didChangeDependencies();
    _ensureController();
  }

  @override
  void didUpdateWidget(SupportChat old) {
    super.didUpdateWidget(old);
    if (old.controller != widget.controller) {
      _showEarlier = false;
      _chose = false;
      _view++;
      final owned = _owned;
      if (widget.controller != null && owned != null) {
        // A given controller replaces ours. Disposed after this frame, once
        // the ListenableBuilder has moved its listener to the new one.
        _owned = null;
        WidgetsBinding.instance.addPostFrameCallback((_) => owned.dispose());
      }
      _ensureController();
    }
    if (old.client != widget.client || old.recorder != widget.recorder || old.player != widget.player) {
      // Disposed after this frame, once the thread has the new one.
      final voice = _voice, recorder = _ownedRecorder, player = _ownedPlayer;
      _ownedRecorder = null;
      _ownedPlayer = null;
      _makeVoice();
      WidgetsBinding.instance.addPostFrameCallback((_) {
        voice.dispose();
        recorder?.dispose();
        player?.dispose();
      });
    }
  }

  @override
  void dispose() {
    _owned?.dispose();
    _text.dispose();
    _voice.dispose();
    _ownedRecorder?.dispose();
    _ownedPlayer?.dispose();
    super.dispose();
  }

  void _makeVoice() {
    _voice = SupportVoice(
      client: widget.client,
      recorder: widget.recorder ?? (_ownedRecorder = PluginVoiceRecorder()),
      player: widget.player ?? (_ownedPlayer = PluginVoicePlayer()),
    );
  }

  void _ensureController() {
    if (widget.controller == null) {
      _owned ??= SupportChatController(client: widget.client, language: _language(context));
    }
    final c = _controller;
    if (identical(c, _started)) return;
    _started = c;
    // Not now: starting notifies the controller's listeners, which may be
    // widgets being built.
    scheduleMicrotask(() {
      if (mounted && identical(c, _controller) && c.config == null && !c.loading) unawaited(_start(c));
    });
  }

  Future<void> _start(SupportChatController c) async {
    await c.start();
    final recent = c.recent;
    if (!mounted || !identical(c, _controller) || _chose || recent == null) return;
    if (c.current == null && c.thread.isEmpty) await c.open(recent.id);
  }

  String _language(BuildContext context) {
    final given = widget.language;
    if (given != null) return given;
    final locale = Localizations.maybeLocaleOf(context)?.languageCode;
    return supportLanguages.contains(locale) ? locale! : 'en';
  }

  void _show(void Function() change) => setState(() {
        _chose = true;
        _showEarlier = false;
        _view++;
        change();
      });

  void _open(String ticketId) {
    if (ticketId == _controller.current?.id) return setState(() => _showEarlier = false);
    _show(() => unawaited(_controller.open(ticketId)));
  }

  void _new() => _show(_controller.newConversation);

  /// Shows the user's requests or the conversations, freshly loaded.
  void _earlier({required bool requests}) {
    setState(() {
      _chose = true;
      _showEarlier = true;
      _showRequests = requests;
    });
    unawaited(requests ? _controller.loadRequests() : _controller.loadTickets());
  }

  @override
  Widget build(BuildContext context) {
    final lang = _language(context);
    final c = _controller;
    return Directionality(
      textDirection: isRtlLanguage(lang) ? TextDirection.rtl : TextDirection.ltr,
      child: Material(
        type: MaterialType.transparency,
        child: ListenableBuilder(
          listenable: c,
          builder: (context, _) => Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [
              _header(context, lang),
              Expanded(
                child: _showEarlier
                    ? SupportTicketList(
                        controller: c,
                        lang: lang,
                        onOpen: _open,
                        showRequests: _showRequests,
                        onShowRequests: (on) => _earlier(requests: on),
                      )
                    : SupportThreadView(
                        key: ValueKey(_view),
                        controller: c,
                        voice: _voice,
                        lang: lang,
                        text: _text,
                        hello: widget.hello,
                        intro: widget.intro,
                        suggestions: widget.suggestions,
                      ),
              ),
            ],
          ),
        ),
      ),
    );
  }

  Widget _header(BuildContext context, String lang) {
    final theme = Theme.of(context);
    String t(String key) => supportText(lang, key);
    Widget button(IconData icon, String key, VoidCallback onPressed) => IconButton(
          icon: Icon(icon, size: 22),
          color: theme.colorScheme.onSurfaceVariant,
          tooltip: t(key),
          onPressed: onPressed,
        );
    return Padding(
      padding: EdgeInsetsDirectional.fromSTEB(_showEarlier ? 6 : 18, 6, 8, 4),
      child: Row(children: [
        if (_showEarlier)
          IconButton(
            icon: const BackButtonIcon(),
            tooltip: t('back'),
            onPressed: () => setState(() => _showEarlier = false),
          ),
        Expanded(
          child: Text(
            _showEarlier && !_showRequests ? t('conversations') : widget.title ?? t('title'),
            style: theme.textTheme.titleMedium?.copyWith(fontSize: 16, fontWeight: FontWeight.w600),
            maxLines: 1,
            overflow: TextOverflow.ellipsis,
          ),
        ),
        button(Icons.add, 'new_conversation', _new),
        if (!_showEarlier) button(Icons.history, 'conversations', () => _earlier(requests: false)),
        if (!_showEarlier && _controller.config?.requests == true)
          button(Icons.checklist, 'requests', () => _earlier(requests: true)),
        if (widget.onResize != null)
          button(widget.big ? Icons.close_fullscreen : Icons.open_in_full, widget.big ? 'smaller' : 'bigger',
              widget.onResize!),
        if (widget.onClose != null) button(Icons.close, 'close', widget.onClose!),
      ]),
    );
  }
}
