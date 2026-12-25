// Flutter 3.47 deprecates this library for package:material_ui; it stays
// until the package's Flutter floor (3.22) can use the replacement.
// ignore: deprecated_member_use
import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import 'controller.dart';

/// A button of an [AppNoticeBar].
class AppNoticeAction {
  const AppNoticeAction(this.label, this.onPressed);

  final String label;

  /// Null: shown, but can't be pressed now.
  final VoidCallback? onPressed;
}

/// A message across the top of an app, with a main button and optional quiet
/// ones. It takes its own height, so it covers nothing. It knows nothing
/// about updates: use it for any news the user can act on or put away.
class AppNoticeBar extends StatelessWidget {
  const AppNoticeBar({
    super.key,
    required this.title,
    this.message = '',
    this.icon = Icons.info_outline,
    this.action,
    this.others = const [],
  });

  final String title, message;
  final IconData icon;

  /// The main button.
  final AppNoticeAction? action;

  /// Quiet buttons, before the main one.
  final List<AppNoticeAction> others;

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context), colors = theme.colorScheme;
    final text = Semantics(
      liveRegion: true,
      child: Column(crossAxisAlignment: CrossAxisAlignment.start, mainAxisSize: MainAxisSize.min, children: [
        Text(title, style: theme.textTheme.titleSmall?.copyWith(color: colors.onPrimaryContainer)),
        if (message.isNotEmpty)
          Text(message, style: theme.textTheme.bodySmall?.copyWith(color: colors.onPrimaryContainer)),
      ]),
    );
    final buttons = Wrap(spacing: 4, crossAxisAlignment: WrapCrossAlignment.center, children: [
      for (final o in others)
        TextButton(
          onPressed: o.onPressed,
          style: TextButton.styleFrom(foregroundColor: colors.onPrimaryContainer),
          child: Text(o.label),
        ),
      if (action != null) FilledButton(onPressed: action!.onPressed, child: Text(action!.label)),
    ]);
    return Material(
      color: colors.primaryContainer,
      child: SafeArea(
        bottom: false,
        child: Padding(
          padding: const EdgeInsets.symmetric(horizontal: 16, vertical: 8),
          child: LayoutBuilder(builder: (context, box) {
            final lead = [Icon(icon, size: 20, color: colors.onPrimaryContainer), const SizedBox(width: 12)];
            if (box.maxWidth >= 560) {
              return Row(children: [...lead, Expanded(child: text), const SizedBox(width: 12), buttons]);
            }
            return Column(mainAxisSize: MainAxisSize.min, crossAxisAlignment: CrossAxisAlignment.end, children: [
              Row(children: [...lead, Expanded(child: text)]),
              const SizedBox(height: 4),
              buttons,
            ]);
          }),
        ),
      ),
    );
  }
}

/// Shows [updates] around an app: a bar above [child] when a new version can
/// be used, and a screen instead of it when the update is required. Place it
/// in `MaterialApp.builder`:
///
/// ```dart
/// MaterialApp(
///   navigatorObservers: [AppUpdateRouteObserver(updates)],
///   builder: (context, child) => AppUpdateGate(updates: updates, child: child!),
/// );
/// ```
class AppUpdateGate extends StatelessWidget {
  const AppUpdateGate({super.key, required this.updates, required this.child, this.translate});

  final AppUpdateController updates;
  final Widget child;

  /// Translates the words, which are given in English.
  final String Function(String english)? translate;

  /// The words shown, for an app's translations. The server's `appupdate`
  /// package has the same defaults for its own.
  static const words = [
    'A new version is ready',
    'Reload to start using it.',
    'Update the app to get the latest improvements.',
    'Update to continue',
    'This version of the app no longer works. Install the new one to continue.',
    'Reload to start using the new version.',
    'Reload',
    'Reloading…',
    'Later',
    'Update',
    'Check again',
    'Get the new version from this address:',
    'Copy address',
    'Ask the person who set up this app for the new version.',
    'No answer from the server. Try again when you are online.',
  ];

  String _t(String english) => translate?.call(english) ?? english;

  @override
  Widget build(BuildContext context) {
    return ListenableBuilder(
      listenable: updates,
      // the app keeps its place in the tree, and so its state, whatever shows
      builder: (context, _) {
        final update = updates.shown;
        final required = update != null && update.required;
        final bar = update != null && !required;
        return Stack(fit: StackFit.expand, children: [
          ExcludeFocus(
            excluding: required,
            child: Offstage(
              offstage: required,
              child: TickerMode(
                enabled: !required,
                child: Column(children: [
                  if (bar) KeyedSubtree(key: const ValueKey('update'), child: _bar(update)),
                  // its own container: an app's routes hide what was drawn before
                  // them from screen readers, which would be the bar
                  Expanded(key: const ValueKey('app'), child: Semantics(container: true, child: _below(bar))),
                ]),
              ),
            ),
          ),
          if (required) _Required(update: update, updates: updates, translate: _t),
        ]);
      },
    );
  }

  /// [child] with the size it has left, clear of the status bar the message
  /// already covers.
  Widget _below(bool bar) => LayoutBuilder(
        builder: (context, box) {
          final media = MediaQuery.of(context);
          return MediaQuery(
            data: (bar ? media.removePadding(removeTop: true) : media).copyWith(size: box.biggest),
            child: child,
          );
        },
      );

  Widget _bar(AppUpdate update) {
    final address = updates.failedUrl;
    final web = updates.isWeb;
    return AppNoticeBar(
      icon: Icons.system_update_alt,
      title: _t(update.title.isEmpty ? words[0] : update.title),
      message: address != null
          ? '${_t('Get the new version from this address:')} $address'
          : _t(updates.unreachable
              ? 'No answer from the server. Try again when you are online.'
              : update.message.isEmpty
                  ? words[web ? 1 : 2]
                  : update.message),
      others: [AppNoticeAction(_t('Later'), updates.applying ? null : updates.later)],
      action: _updateAction(updates, update, _t),
    );
  }
}

AppNoticeAction? _updateAction(AppUpdateController updates, AppUpdate update, String Function(String) t) {
  final address = updates.failedUrl;
  if (address != null) {
    return AppNoticeAction(t('Copy address'), () => Clipboard.setData(ClipboardData(text: address)));
  }
  if (updates.isWeb) {
    return updates.applying ? AppNoticeAction(t('Reloading…'), null) : AppNoticeAction(t('Reload'), updates.apply);
  }
  return update.url.isEmpty ? null : AppNoticeAction(t('Update'), updates.applying ? null : updates.apply);
}

/// The whole window: this version can't be used any more.
class _Required extends StatelessWidget {
  const _Required({required this.update, required this.updates, required this.translate});

  final AppUpdate update;
  final AppUpdateController updates;
  final String Function(String) translate;

  @override
  Widget build(BuildContext context) {
    final theme = Theme.of(context), t = translate;
    final action = _updateAction(updates, update, t);
    final address = updates.failedUrl;
    final message = updates.unreachable
        ? 'No answer from the server. Try again when you are online.'
        : update.message.isNotEmpty
            ? update.message
            : updates.isWeb
                ? 'Reload to start using the new version.'
                : 'This version of the app no longer works. Install the new one to continue.';
    return Material(
      color: theme.colorScheme.surface,
      child: SafeArea(
        child: Center(
          child: SingleChildScrollView(
            padding: const EdgeInsets.all(24),
            child: ConstrainedBox(
              constraints: const BoxConstraints(maxWidth: 420),
              child: Column(mainAxisSize: MainAxisSize.min, children: [
                Icon(Icons.system_update_alt, size: 48, color: theme.colorScheme.primary),
                const SizedBox(height: 16),
                Text(t(update.title.isEmpty ? 'Update to continue' : update.title),
                    textAlign: TextAlign.center, style: theme.textTheme.headlineSmall),
                const SizedBox(height: 8),
                Text(t(message), textAlign: TextAlign.center),
                if (update.notes.isNotEmpty) ...[
                  const SizedBox(height: 16),
                  Text(update.notes, style: theme.textTheme.bodySmall),
                ],
                if (address != null) ...[
                  const SizedBox(height: 16),
                  Text(t('Get the new version from this address:'), textAlign: TextAlign.center),
                  Text(address, textAlign: TextAlign.center, style: theme.textTheme.titleSmall),
                ],
                if (action == null) ...[
                  const SizedBox(height: 16),
                  Text(t('Ask the person who set up this app for the new version.'), textAlign: TextAlign.center),
                ],
                const SizedBox(height: 24),
                if (action != null) FilledButton(onPressed: action.onPressed, child: Text(action.label)),
                const SizedBox(height: 8),
                TextButton(onPressed: updates.check, child: Text(t('Check again'))),
              ]),
            ),
          ),
        ),
      ),
    );
  }
}
