# Request queue: slice 2 of the AI support chatbot

Status: awaiting approval.
Parent design: `docs/superpowers/specs/2026-12-13-ai-support-chatbot-design.md`
(Part 1 describes the whole feature; this document is slice 2 of it).

## Intent

Slice 1 (released in v1.39.0) made the support chat real: the AI answers,
records bug reports and feature requests as "intakes", and hands over to a
person. An intake is recorded and then nothing happens to it.

Slice 2 turns intakes into a queue that people act on:

- the AI refuses what is out of bounds, before anything is queued;
- a feature request climbs an approval ladder to the developer;
- a bug report goes straight to the developer, ranked by severity;
- duplicates merge into one item with a count;
- an item that reaches the developer becomes a GitHub issue, and the
  developer decides there;
- every requester is told what happened, in their chat;
- pricing (quote, margins, who pays) is built, and off by default.

Why: end users can shape the product without the team triaging every message
by hand, and the developer gets one inbox (GitHub) across several apps.

## Goals

- A plain GoLaravel app can use the whole queue: routes plus one plain
  "requests" page.
- The chat package changes as little as possible; GoFilament keeps compiling.
- Runs on SQLite, MySQL and PostgreSQL, tested on all three from the start.
- Works with no GitHub configured (the developer then decides on the requests
  page) and with no AI provider (no duplicate detection; nothing else stops).

## Non-goals

- Collecting money. An accepted price is recorded; payment connects to
  `pkg/payment` later.
- AI building or fixing anything. The queue ends at "done", which the
  developer sets.
- GoFilament screens (slice 5), Flutter screens (slice 4), guide and do-it
  mode (slice 3).
- A "my requests" list for requesters. They get chat messages only.
- Boundary rules set by anyone but the developer.
- A general GitHub client package.

## Anti-goals

- A tenant name, user name, user's original words or a recording appearing in
  a GitHub issue or in another tenant's view.
- An approver seeing or acting on a request outside their own level.
- Anyone who is not a trusted member of the repository steering the queue
  through GitHub (a stranger commenting `/quote 0` on a public issue).
- A request or a status message being lost because GitHub, the AI provider or
  the process was down at that moment.
- The AI inventing a refusal reason that is not in the developer's rules.

## Decisions made with the product owner

1. **Screens:** routes plus one plain requests page (list, open, approve,
   reject, boundaries settings). Pricing is routes only.
2. **The ladder comes from the app.** For a requester the app says which
   stages sit above them (tenant user: tenant owner, super admin, developer).
   A request made higher up starts higher up.
3. **Approvers see only their own level:** the AI's summary plus the user's
   original words or recording, never the chat.
4. **Approve, or reject with a reason.** The requester is told in their chat
   either way. Rejecting ends the request.
5. **Bugs skip the ladder** and land with the developer, ranked by severity.
6. **Duplicates merge where levels meet.** Two tenants asking for the same
   thing are approved separately by their own owners and become one item with
   a count of 2 at the super admin. The AI judges sameness from summaries.
7. **The developer decides in GitHub.** An item becomes an issue the moment it
   reaches the developer. Closing as "not planned" rejects it; closing as
   "completed" marks it done; the label `accepted` means "approved, will be
   built". The issue carries only the AI's summary and details, size or
   severity, app name and version, and the request count.
8. **GitHub changes arrive by webhook**, with a scheduled check as fallback.
   One repository and one token per app, in config.
9. **Boundaries:** the developer edits what is allowed, what is refused and
   free text, on the requests page. The rules go into the AI's instructions.
   The AI refuses in the chat with the reason; nothing is queued; the refusal
   is logged.
10. **Pricing, off by default.** When on, the developer answers on the issue
    with `/quote 500` or `/quote free`. The quote travels back down; each
    level adds a margin or not, and either passes the price down or pays it
    themself; no level may go below the price from above. The item is agreed
    only when the payer accepts. Routes only.

## Approaches

- **A. Grow `pkg/support`.** One place, but that package is about 4,000 lines
  and GoFilament re-exports it. Rejected (also rejected in the parent design).
- **B. A new package `pkg/requests`, fed by the chat's events.** Chosen. The
  chat does not change shape, the queue is testable alone, and GoFilament's
  desk can drive the same package later.
- **C. B plus a separate `pkg/github`.** Nothing else needs a GitHub client
  yet. Rejected; the driver can be lifted out later.

## Design

### Vocabulary

- **Item:** one thing in the queue: a feature request or a bug.
- **Source:** one requester's ask behind an item: which ticket, tenant and
  intake it came from, the user's original words, and the recording if any.
  An item has one source until duplicates merge into it. The count is the
  number of sources.
- **Stage:** one rung of the ladder: a name and a tenant, for example
  `{owner, acme}` or `{super_admin, ""}`. The developer stage is implicit and
  always last.
- **Approver:** a signed-in person and the stage they may act on.

### Item states

```
refused                         logged only; never queued
pending (at stage i)            waiting for that stage's approver
with_developer                  issue open, no decision yet
accepted                        developer said yes (label `accepted`)
quoted                          pricing on: a price is travelling down
agreed                          pricing on: every remaining payer accepted
done                            built or fixed
rejected                        by a stage or by the developer
merged                          folded into another item (MergedInto)
```

Allowed moves:

- feature intake: `pending` at the first stage of its ladder, or
  `with_developer` when the ladder is empty;
- bug intake: `with_developer`;
- `pending(i)` approve: `pending(i+1)`, or `with_developer` after the last
  stage; reject: `rejected`;
- `with_developer`: `accepted`, `rejected`, `done`; with pricing on, a
  feature may also go to `quoted`;
- `accepted`: `done`, `rejected`; with pricing on, a feature may still go to
  `quoted` (the developer changed their mind before building);
- `quoted`: `agreed`, or `rejected` (every branch declined or the developer
  closed it), or `done`;
- `agreed`: `done` or `rejected`;
- reopening moves `done`, or `rejected` by the developer, back to
  `with_developer`. A request rejected at a stage below the developer stays
  rejected;
- an open item becomes `merged` when it enters a stage where the same thing
  already waits (rules under Duplicates).

"The developer stage" below means the states `with_developer`, `accepted`,
`quoted` and `agreed`.

Every move is written to an audit trail (who, when, from, to, reason).

### How the chat feeds the queue

`pkg/support` gains the following. No exported name is removed or changes
signature, and the `Store` interface is untouched.

1. `Service.SetBoundaries(fn func(ctx, *Ticket) string)`: a hook returning
   the developer's rules as text for a ticket. When it returns text, the text
   is added to the assistant's instructions for that turn and the tool below
   is offered; when it returns nothing, the chat behaves as in v1.39.0. The
   tool list is therefore built per turn (today it is fixed).
2. A new AI tool, `refuse_request(summary, reason)`: the AI calls it when a
   feature request breaks the rules. It stores an intake of kind `feature`
   with status `refused` and the reason (`Intake.Reason`, new), and fires a
   new event, `IntakeRefusedEvent`. The existing `IntakeRecordedEvent` is not
   fired for refusals, so apps already listening to it see no change.
3. `Service.PostNotice(ctx, ticketID, text)`: stores a system message on a
   ticket from outside a turn, taking the per-ticket lock, so the queue can
   tell requesters what happened. It fires the usual `MessageAddedEvent`, so
   the widget shows it live.
4. `Intake.RecordingID` (new): the recording the request came from, if it was
   spoken. The voice path passes it down to where intakes are made.
5. `IntakeFilter.Since` (new): intakes created at or after a time, so the
   queue can catch up (below).
6. The SQL store's `Migrate` adds the two new intake columns to a table
   created by v1.39.0 (add the column when it is missing), on all three
   databases.

The queue does not reach into the chat for the AI provider or the token
budget: it is given its own `Provider` and `Budget` in its config, and an app
passes the same ones it gave the chat.

`requests.Attach(svc)` wires it up: it sets the boundaries hook and listens
for `IntakeRecordedEvent` and `IntakeRefusedEvent`.

The chat's listeners run while a ticket is locked, and a listener must not
call back into the chat for the same ticket. So the listener does one thing:
it writes the new item and its source to the queue's own store, marked as
needing work. Everything else happens in the worker (below).

**Nothing is lost between the chat and the queue.** The chat has already
saved the intake before the listener runs, and the two stores need not be the
same database, so the listener is only the fast path. The worker also catches
up: on each pass it lists intakes created since its last high-water mark
(with an overlap) and adds any the queue does not have. A source is unique
by intake ID, so adding twice does nothing.

### The worker and the outbox

Side effects never run inside a request handler or a listener. Each one is a
row in an outbox table, written in the same transaction as the state change
that caused it:

- `dedupe`: look for the same thing at the item's stage;
- `notify`: post a chat message to one source's ticket;
- `issue_create`, `issue_update`, `issue_comment`: GitHub.

`Queue.Work(ctx)` processes due rows once; `Queue.Run(ctx)` calls it in a
loop until the context ends. An app starts `Run` in a goroutine or calls
`Work` from the scheduler. A row that fails is retried with a growing delay
and its error is reported through an error event; after a set number of
tries it is parked and shown on the requests page for the developer. Rows
for one item are processed in order.

Several app instances may run the worker at once. A row is claimed before
it is worked (a conditional update that sets a holder and a lease time, which
works on all three databases); a lease that runs out frees the row. Creating
an issue must be safe to repeat: the issue body carries a hidden marker with
the item ID, and a retry after an unknown outcome looks the issue up by that
marker before creating another. A chat notice carries the outbox row's ID so
a repeat is not posted twice.

This is what keeps a request or a message from being lost when GitHub, the
AI or the process is down.

### The ladder and approvers

Configuration, all hooks:

- `Ladder func(ctx, ticket *support.Ticket) []Stage`: the stages above the
  requester, lowest first, without the developer. Nil or empty means the
  request goes straight to the developer. It is read once, when the item is
  created, and stored on the source.
- `Approver func(c) (*Approver, error)`: for the routes. `Approver{ID, Name,
  Stage, TenantID string, Developer bool}`. A person may act on an item when
  the item waits at a stage with the same name and either the approver's
  tenant is empty or equals the stage's tenant. `Developer` grants the
  developer views.

What each person may open:

- a stage approver: items waiting at their stage, and, read-only, items their
  stage already decided (approved onwards or rejected);
- the developer: every item that reached the developer stage, in any state,
  including rejected and merged ones, and the refusal log.

An item a person may not open gives the same 404 as an ID that does not
exist, as in slice 1.

### Duplicates

When an item enters a stage (including when it is created), the worker looks
for a merge target among open items of the same kind:

- at a stage below the developer: items waiting at the same stage (same name
  and tenant) whose remaining ladder above that stage is identical. Two
  requests whose ladders differ higher up are not merged there; they can
  still meet later;
- at the developer stage: items in `with_developer` or `accepted`. Items
  that are `quoted`, `agreed`, `done` or `rejected` are never merge targets,
  so a new request never joins a price that is already travelling.

It narrows the candidates with a keyword search on summaries, then asks the
AI provider one question: is the new summary the same request as any of
these, and which one. Only summaries and details are sent, never original
words or names.

- A match: the newer item becomes `merged`, its sources move to the older
  item, the count rises, and each moved requester is told their request was
  joined to an existing one. If the older item has an issue, it gets a `+1`
  comment and its body's count is updated. If the newer item already had an
  issue, that issue gets a comment linking the older one and is closed.
- No provider, a provider error or over budget: no merge; the item carries
  on. The call spends from the token budget the queue was given, keyed by the
  tenant (or one shared key at a shared stage).
- A person can also merge by hand: a stage approver between two items
  waiting at their stage, the developer between two items at the developer
  stage, under the same rules. Splitting a wrong merge is not in this slice.

### GitHub

Behind an interface (`Tracker`), with one real driver (`requests/github`,
over `pkg/http`) and a fake for tests:

- **Create:** title is the summary; the body has the details, kind, size or
  severity, app name and version, the count, and a hidden marker with the item
  ID. Labels: `bug` or `feature`, and the severity or size.
- **Inbound, by webhook** (`POST {prefix}/github/webhook`, verified with the
  `X-Hub-Signature-256` HMAC and a shared secret; unsigned or wrongly signed
  requests are refused). GitHub cannot be stopped from doing something the
  state machine does not expect, so the rule is: **for an item at the
  developer stage, the issue decides.** One function turns the issue's
  current facts (open or closed, close reason, labels, the latest trusted
  `/quote`) into the item's state, and both the webhook and the fallback
  check call it:
  - closed as completed: `done`, from any developer-stage state;
  - closed as not planned: `rejected`, from any developer-stage state. The
    reason shown to requesters is a fixed sentence, plus the text of the
    closer's last comment that starts with `/reason`, if there is one;
  - reopened: `with_developer`, then the rules below apply again;
  - open with the label `accepted` and no quote: `accepted`;
  - open with a trusted `/quote <amount>` (pricing on, a feature): `quoted`,
    unless the item is already `agreed` at that same amount;
  - `/quote free` is the same as the label `accepted`: no price, no walk.
  Something that cannot apply gets one explanatory comment on the issue and
  changes nothing: `/quote` when pricing is off or on a bug, a second
  different `/quote` after the item is `agreed`, any event on the issue of a
  `merged` item (the comment links the surviving issue).
- **Who is trusted:** a slash command counts only when the commenter's
  association with the repository is owner, member or collaborator. Closing
  and labelling already need triage rights on GitHub.
- **Fallback check:** `Queue.Sync(ctx)` reads the current state of every item
  with an open issue and applies the same rules, so a missed webhook is
  repaired. Applying the same change twice does nothing.
- **Config:** repository (`owner/name`), token, webhook secret, the name of
  the accepted label. The token is never logged or put in an error.
- **No tracker configured:** the developer's decisions (accept, reject, done,
  quote) are made on the requests page and through the routes.

### Boundaries

One settings record per app: `Allowed` and `Refused` (lists of short rules)
and `Notes` (free text). Only an approver with `Developer` may read or change
it. The instructions hook turns it into a short block for the AI: what may
be requested, what must be refused, to refuse in the chat with the matching
rule as the reason, and to call `refuse_request`. With no rules saved, the AI
gets no block and no `refuse_request` tool, and behaves as in slice 1.

Refusals appear in a log on the requests page (summary, reason, when, tenant),
visible to the developer.

### Pricing

Off unless `Pricing.Enabled`. Currency is one config value. Amounts are
whole minor units (cents). Bugs are never priced.

- With pricing on, the developer still has both answers: the label
  `accepted` (or `/quote free`) means no charge and the item is `accepted`
  as usual; `/quote <amount>` starts the walk below.
- The quote walks each source's ladder downwards. Each stage makes one
  decision, stored once per item and stage:
  - `pass` with a price not below the price from above (the difference is
    its margin);
  - `pay`: the stage takes the cost itself. This is the commitment; there is
    no second confirmation. Stages below are skipped and the requester is
    told the request was approved, with no price;
  - `decline`: the branch below this stage drops out.
  A stage shared by several sources (the super admin) decides once for all
  of them.
- If every stage on a source's way down passed, the requester sees the final
  price in their chat and accepts or declines.
- A source that declined, or sits below a stage that declined, drops out of
  the item and is told. The item is `agreed` when every remaining source has
  a payer (a stage that chose `pay`, or a requester who accepted), and
  `rejected` when no source remains.
- The developer's quote is per source: each requesting branch is quoted the
  same price.
- `agreed` adds the label `agreed` to the issue. Nothing is charged.

With pricing off, none of the pricing routes exist and `quoted` and `agreed`
are never reached.

### Telling people

- **Requesters:** a chat message on every change that concerns them:
  received, approved at a stage, rejected (with the reason), joined to an
  existing request, with the developer, accepted, price to accept, done.
  Messages are fixed sentences in the six supported languages with an English
  fallback, chosen by the ticket's language.
- **Approvers:** the package fires events (`ItemArrived{Item, Stage}`,
  `ItemChanged`, `Error`) through `OnEvent`; the app sends mail, Slack or push.

### Routes

`requests.Mount(r, prefix, queue, Options{Approver, User, ...})`. JSON
throughout. Rate limits as in slice 1.

For approvers:

- `GET {prefix}/items`: the items waiting at my stage; the developer may also
  filter by state.
- `GET {prefix}/items/{id}`: summary, details, kind, size or severity, count,
  history, and for each source I may see: original words and whether it has a
  recording.
- `GET {prefix}/items/{id}/sources/{sid}/recording`: the audio.
- `POST {prefix}/items/{id}/approve`, `.../reject` (`reason` required).
- `POST {prefix}/items/{id}/merge` (`into`).

For the developer:

- `GET`, `PUT {prefix}/boundaries`.
- `GET {prefix}/refusals`.
- `GET {prefix}/outbox` (parked rows), `POST {prefix}/outbox/{id}/retry`.
- Without a tracker: `POST {prefix}/items/{id}/accept`, `.../done`,
  `.../reject`, `.../reopen`. With a tracker these four are refused, because
  the issue decides.

Pricing on:

- `POST {prefix}/items/{id}/quote` (developer, without a tracker).
- `POST {prefix}/items/{id}/price` (a stage: `pass` with an amount, `pay`,
  or `decline`).
- `POST {prefix}/mine/{id}/accept`, `.../decline` (the requester, identified
  by the `User` hook, when the price reached them).

GitHub: `POST {prefix}/github/webhook`.

Which sources an approver may see: at a tenant stage, that tenant's; at a
shared stage, all sources' original words and recordings. The developer sees
summaries, details and counts, and the refusal log, not original words or
recordings.

### The requests page

`requests.Page(props)`: one templ component with one plain JavaScript file
and one stylesheet, served by the package like the chat widget. It shows:

- a list of items waiting for me, with kind, size or severity and count;
- an item: summary, details, the requesters' words, a player for recordings,
  history, and approve / reject (with a reason) / merge;
- for the developer: boundary rules editor, the refusal log, items with the
  developer (with a link to the issue), and parked outbox rows with a retry
  button.

Text reaches the page as text only. Labels in the six languages.

### Storage

`requests.Store` with a memory store and an SQL store (`database.Dialect`,
table prefix, `Migrate`), one shared contract test run against both, and the
integration module running it on SQLite, MySQL and PostgreSQL.

Tables: items, sources, history, stage prices, settings, outbox. State
changes and their outbox rows are written in one transaction. Two approvers
acting on one item at the same moment: the second gets a conflict (409), by a
state check inside the transaction.

## Safety rules

- Access is checked in the handlers and the store, never in the AI's
  instructions.
- What goes to GitHub is built from the AI's summary and details only. The
  AI's tool descriptions tell it to keep names of people and companies out of
  them.
- The webhook is refused unless its signature verifies. Slash commands count
  only from trusted repository members.
- The duplicate check sends summaries and details only.
- Tokens and secrets never reach a log line, an error, an event or a browser.
- Unknown and refused IDs give the same 404.

## Testing

- State machine: every allowed move and every refused one.
- Ladder: starts at the right stage; skips to the developer; approver access
  by stage and tenant.
- Duplicates: merge at a tenant stage, at a shared stage, at the developer;
  no provider; provider error.
- Outbox: retry, parking, order per item, nothing lost when the tracker fails
  between a state change and its issue call.
- GitHub driver against a fake HTTP client; webhook signature (good, bad,
  missing); every inbound event; untrusted `/quote`; `Sync` repairing a missed
  event; the same event twice.
- Privacy: an issue body and a duplicate-check request never contain a
  tenant name, a user name or original words (asserted on the fake's
  recorded requests).
- Pricing: floor per level, pay at a level, requester accepts, a branch
  declines, all decline, pricing off hides the routes.
- Routes: same 404 for unknown and refused; 409 on a double decision.
- Page: in a real browser, as in slice 1.
- An opt-in live test against a real GitHub repository, like `TestLive`.

## Left to the builder

- File layout inside `pkg/requests`, type and method names not fixed above.
- The exact wording of chat messages and page labels.
- The keyword narrowing before the duplicate check, and how many candidates
  are sent.
- Retry delays and the number of tries before a row is parked.
- The look of the requests page.

## Designer's calls (not yet challenged)

1. The developer's quote is the same price for each requesting branch of a
   merged item.
2. A shared stage (the super admin) sets its margin once for all branches.
3. A wrong merge cannot be split in this slice; merging by hand is possible.
4. With no GitHub configured, the developer decides on the requests page.
5. The developer does not see requesters' original words or recordings, only
   the AI's summary and details.
6. Rejection reasons from GitHub reach requesters only through a `/reason`
   comment; otherwise a fixed sentence.
7. Reopening an issue brings the item back to "with the developer".
8. Side effects go through an outbox and a worker the app must start.
9. Bugs are never priced.
10. A free quote is free for everyone: no level below may add a price.
11. A level that chooses to pay has committed; there is no second "accept".
12. For an item with the developer, the GitHub issue always wins over the
    app's own state.
13. A new request never joins an item whose price is already travelling or
    agreed; it stays a separate item.
14. Two requests merge below the developer only when the rest of their
    ladders is the same.
15. Refusals fire a new event, so apps listening for recorded requests are
    not told about them.
