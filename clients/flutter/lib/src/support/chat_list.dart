// The support chat's first screen: the user's conversations, a way to start
// a new one, and what the user asked for.

// Flutter 3.47 deprecates this library for package:material_ui; it stays
// until the package's Flutter floor (3.22) can use the replacement.
// ignore: deprecated_member_use
import 'package:flutter/material.dart';

import 'chat_requests.dart';
import 'chat_thread.dart' show SupportErrorLine;
import 'controller.dart';
import 'texts.dart';

/// The user's tickets, newest first, each with its subject and status; and
/// next to them the user's requests, when the server lists them.
class SupportTicketList extends StatelessWidget {
  const SupportTicketList({
    super.key,
    required this.controller,
    required this.lang,
    required this.onOpen,
    required this.onNew,
    this.showRequests = false,
    this.onShowRequests,
  });

  final SupportChatController controller;
  final String lang;
  final ValueChanged<String> onOpen;
  final VoidCallback onNew;

  /// The requests are shown instead of the conversations.
  final bool showRequests;
  final ValueChanged<bool>? onShowRequests;

  @override
  Widget build(BuildContext context) {
    final c = controller;
    String t(String key) => supportText(lang, key);
    final theme = Theme.of(context);
    final tabs = c.config?.requests == true && onShowRequests != null;
    final requests = tabs && showRequests;
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        Padding(
          padding: const EdgeInsetsDirectional.fromSTEB(16, 8, 8, 8),
          child: Row(
            children: [
              if (tabs) ...[
                Expanded(
                  child: Wrap(
                    spacing: 8,
                    children: [
                      _Tab(
                          label: t('conversations'),
                          icon: Icons.forum_outlined,
                          selected: !requests,
                          onTap: () => onShowRequests!(false)),
                      _Tab(
                          label: t('requests'),
                          icon: Icons.checklist,
                          selected: requests,
                          onTap: () => onShowRequests!(true)),
                    ],
                  ),
                ),
                IconButton(onPressed: onNew, icon: const Icon(Icons.add), tooltip: t('new_conversation')),
              ] else ...[
                Expanded(child: Text(t('conversations'), style: theme.textTheme.titleMedium)),
                Flexible(
                  child: TextButton.icon(onPressed: onNew, icon: const Icon(Icons.add), label: Text(t('new_conversation'))),
                ),
              ],
            ],
          ),
        ),
        if (c.loading) const LinearProgressIndicator(),
        if (c.error != null) SupportErrorLine(controller: c, lang: lang),
        if (requests)
          Expanded(child: SupportRequestList(controller: c, lang: lang, onOpen: onOpen))
        else
          Expanded(
            child: c.tickets.isEmpty
                ? Center(child: c.loading ? null : Text(t('no_conversations')))
                : ListView(
                    children: [
                      for (final ticket in c.tickets)
                        ListTile(
                          title: Text(ticket.subject, maxLines: 1, overflow: TextOverflow.ellipsis),
                          subtitle: Text(supportStatus(lang, ticket.status)),
                          onTap: () => onOpen(ticket.id),
                        ),
                    ],
                  ),
          ),
      ],
    );
  }
}

/// One of the two lists of the first screen.
class _Tab extends StatelessWidget {
  const _Tab({required this.label, required this.icon, required this.selected, required this.onTap});

  final String label;
  final IconData icon;
  final bool selected;
  final VoidCallback onTap;

  @override
  Widget build(BuildContext context) => ChoiceChip(
        avatar: Icon(icon, size: 18),
        label: Text(label),
        selected: selected,
        showCheckmark: false,
        onSelected: (_) => onTap(),
      );
}
