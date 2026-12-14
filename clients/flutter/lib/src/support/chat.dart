// SupportChat: the drop-in support chat. It shows the user's tickets, or
// one thread with its composer, and keeps them in the chat's language and
// direction. All state lives in a SupportChatController.

import 'dart:async';

import 'package:flutter/material.dart';

import 'chat_list.dart';
import 'chat_thread.dart';
import 'client.dart';
import 'controller.dart';
import 'texts.dart';

/// The support chat, for a screen or a sheet of the app.
///
/// It talks to the server through [client]. Its language is [language],
/// else the app's locale when the chat has it (see [supportLanguages]),
/// else English; Arabic is laid out right to left.
///
/// Without a [controller] it makes one, starts it and disposes it. A given
/// [controller] is started when it has not loaded yet, and never disposed
/// here.
class SupportChat extends StatefulWidget {
  const SupportChat({super.key, required this.client, this.language, this.controller});

  final SupportClient client;
  final String? language;
  final SupportChatController? controller;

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

  SupportChatController get _controller => widget.controller ?? _owned!;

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
  }

  @override
  void dispose() {
    _owned?.dispose();
    super.dispose();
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
              ? SupportThreadView(controller: c, lang: lang, onBack: _back)
              : SupportTicketList(controller: c, lang: lang, onOpen: _open, onNew: _new),
        ),
      ),
    );
  }
}
