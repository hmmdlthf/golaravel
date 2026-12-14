// SupportGuide: runs the support chat's walks over the whole app. It sits
// in MaterialApp.builder, above the Navigator, so its overlay draws over
// every route.

import 'dart:async';

import 'package:flutter/foundation.dart';
import 'package:flutter/widgets.dart';

import '../support/controller.dart';
import '../support/models.dart';
import '../support/texts.dart' show isRtlLanguage;
import 'client.dart';
import 'marks.dart';
import 'navigator.dart';
import 'overlay.dart';
import 'runner.dart';

/// Wraps the app so the support chat's walkthroughs run in it:
///
/// ```dart
/// final routes = GuideRouteObserver();
/// MaterialApp(
///   navigatorObservers: [routes],
///   builder: (context, child) => SupportGuide(
///     client: guideClient,
///     chat: chatController,
///     navigator: routes,
///     openChat: showChat,
///     closeChat: hideChat,
///     chatOpen: chatIsOpen,
///     child: child!,
///   ),
/// );
/// ```
///
/// It provides the [GuideMarks] the `GuideTarget`s register with, takes up
/// the user's open walk on start, starts or continues the walk a chat
/// answer carries, and draws the overlay over [child]. [chatOpen] tells it
/// when the chat is showing (the overlay then hides and waits); without
/// it, a chat shown as a popup route hides the overlay anyway. Paths in
/// [ignorePaths] (e.g. a chat route) do not end a walk.
class SupportGuide extends StatefulWidget {
  const SupportGuide({
    super.key,
    required this.client,
    required this.chat,
    required this.navigator,
    required this.child,
    this.openChat,
    this.closeChat,
    this.chatOpen,
    this.ignorePaths = const [],
  });

  final GuideClient client;

  /// The controller the app's support chat uses.
  final SupportChatController chat;

  /// The app's navigation, e.g. a [GuideRouteObserver].
  final GuideNavigator navigator;
  final Widget child;

  /// Shows the chat (when a walk needs an answer from the user).
  final VoidCallback? openChat;

  /// Hides the chat (when a walk starts or goes on from it).
  final VoidCallback? closeChat;

  /// Whether the chat is showing.
  final ValueListenable<bool>? chatOpen;

  /// Paths the app may go to mid-walk without ending it.
  final List<String> ignorePaths;

  @override
  State<SupportGuide> createState() => _SupportGuideState();
}

class _SupportGuideState extends State<SupportGuide> with WidgetsBindingObserver {
  final _marks = GuideMarks();
  late GuideWalkRunner _runner;

  // The last walk the chat carried, so the same walk is handed over once.
  String? _walkId;
  int _walkRev = 0;

  @override
  void initState() {
    super.initState();
    _marks.navigator = widget.navigator;
    _runner = _newRunner();
    _attach(widget.chat);
    widget.chatOpen?.addListener(_onChatOpen);
    if (widget.chatOpen != null) _runner.setChatOpen(widget.chatOpen!.value);
    WidgetsBinding.instance.addObserver(this);
    unawaited(_runner.start());
  }

  GuideWalkRunner _newRunner() => GuideWalkRunner(
        client: widget.client,
        marks: _marks,
        navigator: widget.navigator,
        chat: widget.chat,
        openChat: widget.openChat,
        closeChat: widget.closeChat,
        ignorePaths: widget.ignorePaths,
      );

  void _attach(SupportChatController chat) {
    final w = chat.walk;
    _walkId = w?.id;
    _walkRev = w?.rev ?? 0;
    chat.guideAttached = true;
    chat.addListener(_onChat);
  }

  void _detach(SupportChatController chat) {
    chat.removeListener(_onChat);
    // After the current work: the chat's listeners may rebuild widgets that
    // are being torn down with this one.
    scheduleMicrotask(() => chat.guideAttached = false);
  }

  @override
  void didUpdateWidget(SupportGuide old) {
    super.didUpdateWidget(old);
    if (old.client != widget.client || old.navigator != widget.navigator || old.chat != widget.chat) {
      _marks.navigator = widget.navigator;
      _runner.dispose();
      if (old.chat != widget.chat) {
        _detach(old.chat);
        _attach(widget.chat);
      }
      _runner = _newRunner();
      if (widget.chatOpen != null) _runner.setChatOpen(widget.chatOpen!.value);
      unawaited(_runner.start());
    } else {
      _runner
        ..openChat = widget.openChat
        ..closeChat = widget.closeChat
        ..ignorePaths = widget.ignorePaths;
    }
    if (old.chatOpen != widget.chatOpen) {
      old.chatOpen?.removeListener(_onChatOpen);
      widget.chatOpen?.addListener(_onChatOpen);
      _runner.setChatOpen(widget.chatOpen?.value ?? false);
    }
  }

  @override
  void dispose() {
    WidgetsBinding.instance.removeObserver(this);
    widget.chatOpen?.removeListener(_onChatOpen);
    _detach(widget.chat);
    _runner.dispose();
    _marks.dispose();
    super.dispose();
  }

  void _onChat() {
    final SupportWalk? w = widget.chat.walk;
    if (w == null || (w.id == _walkId && w.rev <= _walkRev)) return;
    _walkId = w.id;
    _walkRev = w.rev;
    _runner.onWalk(w);
  }

  void _onChatOpen() => _runner.setChatOpen(widget.chatOpen!.value);

  @override
  void didChangeAppLifecycleState(AppLifecycleState state) {
    switch (state) {
      case AppLifecycleState.resumed:
        _runner.setForeground(true);
      case AppLifecycleState.paused:
      case AppLifecycleState.hidden:
      case AppLifecycleState.detached:
        _runner.setForeground(false);
      case AppLifecycleState.inactive:
        break;
    }
  }

  @override
  Widget build(BuildContext context) {
    final stack = Stack(
      fit: StackFit.expand,
      children: [
        widget.child,
        Positioned.fill(
          child: ListenableBuilder(
            listenable: _runner,
            builder: (context, _) => GuideOverlay(
              view: _runner.view,
              stopLabel: _runner.labels['stop'] ?? 'Stop',
              onStop: _runner.stop,
              direction: isRtlLanguage(_runner.lang) ? TextDirection.rtl : TextDirection.ltr,
            ),
          ),
        ),
      ],
    );
    return GuideMarksScope(
      marks: _marks,
      child: Directionality.maybeOf(context) == null
          ? Directionality(textDirection: TextDirection.ltr, child: stack)
          : stack,
    );
  }
}
