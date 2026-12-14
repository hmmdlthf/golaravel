// The support chat's ticket list: the user's conversations, and a way to
// start a new one.

// Flutter 3.47 deprecates this library for package:material_ui; it stays
// until the package's Flutter floor (3.22) can use the replacement.
// ignore: deprecated_member_use
import 'package:flutter/material.dart';

import 'chat_thread.dart' show SupportErrorLine;
import 'controller.dart';
import 'texts.dart';

/// The user's tickets, newest first, each with its subject and status.
class SupportTicketList extends StatelessWidget {
  const SupportTicketList({
    super.key,
    required this.controller,
    required this.lang,
    required this.onOpen,
    required this.onNew,
  });

  final SupportChatController controller;
  final String lang;
  final ValueChanged<String> onOpen;
  final VoidCallback onNew;

  @override
  Widget build(BuildContext context) {
    final c = controller;
    String t(String key) => supportText(lang, key);
    final theme = Theme.of(context);
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        Padding(
          padding: const EdgeInsetsDirectional.fromSTEB(16, 8, 8, 8),
          child: Row(
            children: [
              Expanded(child: Text(t('conversations'), style: theme.textTheme.titleMedium)),
              TextButton.icon(onPressed: onNew, icon: const Icon(Icons.add), label: Text(t('new_conversation'))),
            ],
          ),
        ),
        if (c.loading) const LinearProgressIndicator(),
        if (c.error != null) SupportErrorLine(controller: c, lang: lang),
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
