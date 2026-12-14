// SupportGuide: runs the support chat's walks over the whole app. It sits
// in MaterialApp.builder, above the Navigator, so its overlay draws over
// every route.

import 'dart:async';

import 'package:flutter/foundation.dart';
import 'package:flutter/services.dart';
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
///
/// During do-it, any touch on the app outside the overlay's bubble, or a
/// key press (not in the bubble), gives the walk back to the user: it goes
/// on in guide mode from the current step.
///
/// Give it the same [client], [chat] and [navigator] instances on every
/// build: create them once (top-level, or in a `State`), not inside
/// `builder`. A new [client] or [chat] starts the walk runner again (it
/// takes the walk up afresh from `GET /walk`, losing the current step). A
/// new [navigator] is tolerated, the walk moves over to it, but it is
/// cheaper not to build one each time.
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

  /// The guide routes' client; the same instance on every build.
  final GuideClient client;

  /// The controller the app's support chat uses; the same instance on
  /// every build.
  final SupportChatController chat;

  /// The app's navigation, e.g. a [GuideRouteObserver]; best the same
  /// instance on every build.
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
  final _bubble = GlobalKey();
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
    HardwareKeyboard.instance.addHandler(_onKey);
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

  // How many SupportGuides are attached to each chat: one replaced by
  // another on the same chat (its dispose after the new one's initState)
  // leaves the chat attached.
  static final _attached = Expando<int>('guideAttached');

  void _attach(SupportChatController chat) {
    final w = chat.walk;
    _walkId = w?.id;
    _walkRev = w?.rev ?? 0;
    _attached[chat] = (_attached[chat] ?? 0) + 1;
    chat.guideAttached = true;
    chat.addListener(_onChat);
  }

  void _detach(SupportChatController chat) {
    chat.removeListener(_onChat);
    final n = (_attached[chat] ?? 1) - 1;
    _attached[chat] = n > 0 ? n : null;
    // After the current work: the chat's listeners may rebuild widgets that
    // are being torn down with this one. Only when no other SupportGuide
    // attached meanwhile.
    scheduleMicrotask(() {
      if (_attached[chat] == null) chat.guideAttached = false;
    });
  }

  @override
  void didUpdateWidget(SupportGuide old) {
    super.didUpdateWidget(old);
    if (old.client != widget.client || old.chat != widget.chat) {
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
      // Only the navigator is new (e.g. a wrapper built again): the walk
      // moves over to it and keeps its step.
      _runner
        ..navigator = widget.navigator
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
    HardwareKeyboard.instance.removeHandler(_onKey);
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

  // Take-over: a Listener around the app and the overlay sees every
  // pointer down (the overlay's dim absorbs them, the Listener still hears
  // them); one on the bubble is not a take-over. Keys come from
  // HardwareKeyboard; one while focus is in the bubble is not either. The
  // runner decides whether a do-it step is pending.
  void _onPointerDown(PointerDownEvent e) {
    final box = _bubble.currentContext?.findRenderObject();
    if (box is RenderBox && box.attached && box.hasSize) {
      if ((box.localToGlobal(Offset.zero) & box.size).contains(e.position)) return;
    }
    _runner.userInput();
  }

  bool _onKey(KeyEvent e) {
    if (e is KeyDownEvent && !_inBubble(FocusManager.instance.primaryFocus?.context)) _runner.userInput();
    return false; // the key goes on to the app
  }

  bool _inBubble(BuildContext? c) {
    final bubble = _bubble.currentContext;
    if (c == null || bubble == null) return false;
    if (c == bubble) return true;
    var found = false;
    c.visitAncestorElements((e) {
      found = e == bubble;
      return !found;
    });
    return found;
  }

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
              bubbleKey: _bubble,
            ),
          ),
        ),
      ],
    );
    final listened = Listener(behavior: HitTestBehavior.translucent, onPointerDown: _onPointerDown, child: stack);
    return GuideMarksScope(
      marks: _marks,
      child: Directionality.maybeOf(context) == null
          ? Directionality(textDirection: TextDirection.ltr, child: listened)
          : listened,
    );
  }
}
