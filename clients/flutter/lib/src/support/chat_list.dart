// The support chat's second screen: the user's earlier conversations, and
// what the user asked for.

// Flutter 3.47 deprecates this library for package:material_ui; it stays
// until the package's Flutter floor (3.22) can use the replacement.
// ignore: deprecated_member_use
import 'package:flutter/material.dart';

import 'chat_requests.dart';
import 'chat_thread.dart' show SupportErrorLine;
import 'controller.dart';
import 'texts.dart';

/// The user's tickets, newest first, each with its subject, last day and
/// status; and next to them the user's requests, when the server lists them.
class SupportTicketList extends StatelessWidget {
  const SupportTicketList({
    super.key,
    required this.controller,
    required this.lang,
    required this.onOpen,
    this.showRequests = false,
    this.onShowRequests,
  });

  final SupportChatController controller;
  final String lang;
  final ValueChanged<String> onOpen;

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
        if (tabs)
          Padding(
            padding: const EdgeInsets.fromLTRB(18, 4, 18, 8),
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
                          contentPadding: const EdgeInsets.symmetric(horizontal: 18),
                          title: Text(
                            ticket.subject,
                            maxLines: 1,
                            overflow: TextOverflow.ellipsis,
                            style: ticket.id == c.current?.id ? const TextStyle(fontWeight: FontWeight.w600) : null,
                          ),
                          subtitle: Text('${_day(context, ticket.updatedAt)}  ${supportStatus(lang, ticket.status)}'),
                          shape: Border(top: BorderSide(color: theme.colorScheme.outlineVariant)),
                          onTap: () => onOpen(ticket.id),
                        ),
                    ],
                  ),
          ),
      ],
    );
  }
}

/// When, in the app's own language and calendar.
String _day(BuildContext context, DateTime at) =>
    MaterialLocalizations.of(context).formatMediumDate(at.toLocal());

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
