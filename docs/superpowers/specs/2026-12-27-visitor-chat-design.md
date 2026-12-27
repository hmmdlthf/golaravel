# AI chat for visitors of a public page

Asked for by Althaf on 2026-12-27: the AI chat should also work on a SaaS's public pages, for people who are not signed in.
The visitor never pays. The owner of the page pays: the platform for its own landing page, a customer of the platform for
the pages that belong to them. It needs limits, and rules for what it can and cannot do.

## What exists

`pkg/support` is a chat for signed-in users: `Mount` needs an identity, a service has one budget and one set of tools, and
the assistant records bugs and feature requests and hands over to staff. None of that fits a stranger on a landing page.
`pkg/ai/credits` can already charge an account, or the app itself (`PaidBy`).

## Approaches

1. **Mount the existing chat with a made-up user.** Little code, but visitors get the tools of signed-in users, all pages
   share one budget, and nothing stops a script from spending the owner's credits.
2. **A new package.** Clean, but a second copy of the turn, the widget, streaming and the store.
3. **A visitor service in `pkg/support` (chosen).** The same turn, store, streaming and widget, with its own routes, tools,
   prompt and limits. What belongs to one website (who pays, facts, rules, tools) comes with each request.

## Who pays

The app gives a `VisitorSite` for each request: its ID, the budget and the account the budget is asked with. A site without
a budget has no assistant, so a forgotten setting never spends anyone's money. When the credits are gone the visitor is not
told about credits: they are asked to leave their details.

## Limits (defaults, each can be set)

| Limit | Default |
|---|---|
| Length of a message | 1,000 characters |
| Messages of one visitor | 6 a minute, 30 a day |
| Messages from one address on the internet | 12 a minute, 60 a day |
| Messages on one website | 30 a minute, 200 a day |
| Messages in one conversation | 30 |
| Length of an answer | 1,500 tokens |
| Contact details left from one address | 5 an hour |

The day limits of a visitor and a website are counted from the stored messages, so a restart does not reset them. The budget
comes on top. When a person answers, the day limits do not apply.

## Can and cannot

Can: answer about this website from the facts the owner gives and from read-only tools of the app (product search, say), ask
a question with answers to press, and take a name with a phone number or email address so a person can get back.

Cannot: see orders, accounts or anything of other visitors; promise prices, discounts or delivery that the facts do not
give; do other work (homework, code, texts); take card numbers or passwords; change anything. It is not offered the tools
for bugs, features and walks, and a call to one is refused. Voice messages are off.

## Who the visitor is

A random value in an HttpOnly cookie, set with the first message and not before, so a page view sets nothing. The store
keeps only its hash. Requests that change something must come from the page's own origin. The page can be cached: it holds no
token. An address on the internet is used only for the short-lived counters.

## A person

There is no live hand-off, as nobody may be there. "Talk to a person" shows a form for contact details, which works without
AI too. Staff see the conversation marked as waiting, and the assistant keeps answering until somebody of the staff writes in
the chat. From then on only people answer, until the conversation is resolved.

## Keeping apart

Conversations live in tables of their own (a prefix), with the site's ID as tenant. A conversation is found only with the
cookie and on the site it began on. Old ones are deleted with `SQLStore.DeleteBefore`.

## Where it goes

- **golaravel**: `support.NewVisitorService`, `support.MountVisitors`, `VisitorSite`, `WidgetProps.Visitor`.
- **gofilament**: the inbox (`support.NewSupportResource`) learns to show website chats: contact details, and a reply that
  takes over from the assistant.
- **gopos**: its own public pages, paid by the platform; and the online stores and landing pages of shops, paid from the
  shop's credits, off until the shop turns it on, with its own facts, rules and messages a day.
