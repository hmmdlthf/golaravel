// What the user asked for in the chat, and how far each request is.

import 'dart:async';

// Flutter 3.47 deprecates this library for package:material_ui; it stays
// until the package's Flutter floor (3.22) can use the replacement.
// ignore: deprecated_member_use
import 'package:flutter/material.dart';

import 'controller.dart';
import 'models.dart';
import 'texts.dart';

/// The user's requests, newest first, each with its steps from sent to done.
class SupportRequestList extends StatelessWidget {
  const SupportRequestList({super.key, required this.controller, required this.lang, required this.onOpen});

  final SupportChatController controller;
  final String lang;

  /// Opens the conversation a request was made in.
  final ValueChanged<String> onOpen;

  @override
  Widget build(BuildContext context) {
    final c = controller;
    String t(String key) => supportText(lang, key);
    final theme = Theme.of(context);
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        if (c.requestsLoading) const LinearProgressIndicator(),
        if (c.requestsError != null)
          Row(
            mainAxisAlignment: MainAxisAlignment.center,
            children: [
              Flexible(child: Text(t('error'), style: TextStyle(color: theme.colorScheme.error))),
              TextButton(onPressed: () => unawaited(c.loadRequests()), child: Text(t('retry'))),
            ],
          ),
        Expanded(
          child: c.requests.isEmpty
              ? Center(
                  child: c.requestsLoading || c.requestsError != null
                      ? null
                      : Padding(
                          padding: const EdgeInsets.all(24),
                          child: Text(t('no_requests'), textAlign: TextAlign.center),
                        ),
                )
              : RefreshIndicator(
                  onRefresh: c.loadRequests,
                  child: ListView(
                    padding: const EdgeInsets.fromLTRB(12, 0, 12, 12),
                    physics: const AlwaysScrollableScrollPhysics(),
                    children: [
                      for (final r in c.requests)
                        _RequestCard(key: ValueKey(r.id), request: r, lang: lang, onOpen: onOpen),
                    ],
                  ),
                ),
        ),
      ],
    );
  }
}

/// One request: what it is about and a bar of its steps; a tap opens the
/// steps by name.
class _RequestCard extends StatefulWidget {
  const _RequestCard({super.key, required this.request, required this.lang, required this.onOpen});

  final SupportRequest request;
  final String lang;
  final ValueChanged<String> onOpen;

  @override
  State<_RequestCard> createState() => _RequestCardState();
}

class _RequestCardState extends State<_RequestCard> {
  bool _open = false;

  String t(String key) => supportText(widget.lang, key);

  /// Where the request stands, in words.
  String get _state {
    final r = widget.request;
    return switch (r.state) {
      'pending' || 'quoted' || 'agreed' || 'rejected' => t('request_${r.state}'),
      _ => t('step_${r.step}'),
    };
  }

  @override
  Widget build(BuildContext context) {
    final r = widget.request;
    final theme = Theme.of(context);
    final scheme = theme.colorScheme;
    final reached = r.isRejected ? scheme.error : scheme.primary;
    final muted = theme.textTheme.bodySmall?.copyWith(color: scheme.onSurfaceVariant);
    return Card.outlined(
      margin: const EdgeInsets.only(top: 8),
      clipBehavior: Clip.antiAlias,
      child: InkWell(
        onTap: () => setState(() => _open = !_open),
        child: Padding(
          padding: const EdgeInsets.all(12),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [
              Row(
                crossAxisAlignment: CrossAxisAlignment.start,
                children: [
                  Icon(r.isBug ? Icons.bug_report_outlined : Icons.lightbulb_outline,
                      size: 20, semanticLabel: t(r.isBug ? 'bug' : 'feature')),
                  const SizedBox(width: 10),
                  Expanded(
                    child: Text(r.summary,
                        style: theme.textTheme.titleSmall,
                        maxLines: _open ? null : 2,
                        overflow: _open ? null : TextOverflow.ellipsis),
                  ),
                  Icon(_open ? Icons.expand_less : Icons.expand_more, size: 20),
                ],
              ),
              const SizedBox(height: 10),
              Row(
                children: [
                  for (var i = 1; i <= r.steps; i++) ...[
                    if (i > 1) const SizedBox(width: 4),
                    Expanded(
                      child: Container(
                        height: 5,
                        decoration: BoxDecoration(
                          color: i <= r.step ? reached : scheme.surfaceContainerHighest,
                          borderRadius: BorderRadius.circular(3),
                        ),
                      ),
                    ),
                  ],
                ],
              ),
              const SizedBox(height: 6),
              Row(
                children: [
                  Expanded(
                    child: Text(_state,
                        style: theme.textTheme.labelLarge?.copyWith(color: r.isRejected ? scheme.error : null)),
                  ),
                  if (!r.isRejected)
                    Text(t('step_of').replaceAll('{step}', '${r.step}').replaceAll('{steps}', '${r.steps}'),
                        style: muted),
                ],
              ),
              if (r.reason != null) Text(t('reason').replaceAll('{reason}', r.reason!), style: muted),
              if (_open) ...[
                const SizedBox(height: 8),
                for (var i = 1; i <= r.steps; i++) _step(i, theme),
                Wrap(
                  alignment: WrapAlignment.spaceBetween,
                  crossAxisAlignment: WrapCrossAlignment.center,
                  children: [
                    Text(MaterialLocalizations.of(context).formatShortDate(r.createdAt.toLocal()), style: muted),
                    if (r.ticketId.isNotEmpty)
                      TextButton(onPressed: () => widget.onOpen(r.ticketId), child: Text(t('open_conversation'))),
                  ],
                ),
              ],
            ],
          ),
        ),
      ),
    );
  }

  Widget _step(int i, ThemeData theme) {
    final r = widget.request;
    final scheme = theme.colorScheme;
    final passed = i < r.step || (i == r.step && (r.isDone || r.isRejected));
    final now = i == r.step && !passed;
    return Padding(
      padding: const EdgeInsets.symmetric(vertical: 4),
      child: Row(
        children: [
          Icon(
            passed
                ? Icons.check_circle
                : now
                    ? Icons.radio_button_checked
                    : Icons.radio_button_unchecked,
            size: 18,
            color: i <= r.step ? scheme.primary : scheme.outline,
          ),
          const SizedBox(width: 10),
          Expanded(
            child: Text(
              t('step_$i'),
              style: theme.textTheme.bodyMedium?.copyWith(
                fontWeight: now ? FontWeight.w600 : null,
                color: i <= r.step ? null : scheme.onSurfaceVariant,
              ),
            ),
          ),
        ],
      ),
    );
  }
}
