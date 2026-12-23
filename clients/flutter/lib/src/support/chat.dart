// SupportChat: the drop-in support chat. It shows the user's tickets, or
// one thread with its composer, and keeps them in the chat's language and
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

/// The support chat, for a screen or a sheet of the app.
///
/// It talks to the server through [client]. Its language is [language],
/// else the app's locale when the chat has it (see [supportLanguages]),
/// else English; Arabic is laid out right to left.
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
  });

  final SupportClient client;
  final String? language;
  final SupportChatController? controller;
  final VoiceRecorder? recorder;
  final VoicePlayer? player;

  @override
  State<SupportChat> createState() => _SupportChatState();
}

class _SupportChatState extends State<SupportChat> {
  SupportChatController? _owned;

  /// The controller this state has looked at starting, once per controller.
  SupportChatController? _started;

  /// A thread is shown: the user opened a ticket or started a new one. A new
  /// one has no current ticket until its first send.
  bool _inThread = false;

  /// The first screen shows the user's requests, not the conversations.
  bool _showRequests = false;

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
      _inThread = false;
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
      if (mounted && identical(c, _controller) && c.config == null && !c.loading) unawaited(c.start());
    });
  }

  String _language(BuildContext context) {
    final given = widget.language;
    if (given != null) return given;
    final locale = Localizations.maybeLocaleOf(context)?.languageCode;
    return supportLanguages.contains(locale) ? locale! : 'en';
  }

  void _open(String ticketId) {
    setState(() => _inThread = true);
    unawaited(_controller.open(ticketId));
  }

  void _new() {
    setState(() => _inThread = true);
    _controller.newConversation();
  }

  void _back() {
    setState(() => _inThread = false);
    _controller.closeThread();
  }

  /// Shows the user's requests, freshly loaded, or the conversations.
  void _setShowRequests(bool show) {
    if (_inThread || _controller.current != null) _back();
    setState(() => _showRequests = show);
    if (show) unawaited(_controller.loadRequests());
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
          builder: (context, _) => _inThread || c.current != null
              ? SupportThreadView(
                  controller: c, voice: _voice, lang: lang, onBack: _back, onRequests: () => _setShowRequests(true))
              : SupportTicketList(
                  controller: c,
                  lang: lang,
                  onOpen: _open,
                  onNew: _new,
                  showRequests: _showRequests,
                  onShowRequests: _setShowRequests,
                ),
        ),
      ),
    );
  }
}
