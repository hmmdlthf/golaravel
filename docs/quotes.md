# Quotation requests 💬 (`pkg/quotes`)

`pkg/quotes` is for things that have no price for everyone. A customer asks for a quotation, people write one, the ones who must approve it do ([`pkg/approval`](./approval.md)), and the customer accepts it, says no or asks for a change. It is made for many owners in one app, such as the tenants of a SaaS.

```go
q, err := quotes.New(quotes.Options{Store: store, Maker: makeOrder, Tell: sendMails, Extras: taxes, Location: zone})

x, err := q.Ask(ctx, owner, quotes.Request{
	Customer: quotes.Customer{Name: "Kade Mart", Email: "kade@example.com"},
	Lines:    []quotes.Line{{Item: "7", Name: "Website", Quantity: 1, List: 150_000_00}}, // List: the usual price
	Message:  "By March?",
})
x.Lines[0].Price = 140_000_00
x, err = q.Save(ctx, owner, *x, kamal)           // the customer doesn't see it yet
x, err = q.Send(ctx, owner, x.ID, kamal)         // to the first approval, or to the customer
x, err = q.Approve(ctx, owner, x.ID, nimal, "")  // the last approval sends it
x, err = q.Accept(ctx, owner, x.ID, "K. Perera") // makes the order
```

For quotes that partners write for companies, without requests or approvals, see [`pkg/sales`](./sales.md).

[gofilament](https://github.com/golaravel/gofilament)'s `pkg/quotes` has ready-made screens for it.

## States

| State | What it means |
| --- | --- |
| `asked` | The customer asked, nobody has written it |
| `writing` | Being written, or taken back to change it |
| `approval` | Waits for an approval |
| `returned` | An approver sent it back with a reason |
| `sent` | The customer has it |
| `change` | The customer asked for a change |
| `expired` | Sent and not answered by `Until`. `Extend` or `Send` it again |
| `accepted`, `declined`, `closed` | The end |

## Rules

- `Settings` has the approval stages, how many days a quotation can be accepted (30), and the note a new one starts with. Without stages, `Send` goes to the customer at once.
- `Save` on a quotation that waits for an approval, or that the customer has, takes it back. It needs its approvals again, so nobody receives prices that weren't approved.
- **Never show `List`, `Private` or `Log` to the customer**, and show the prices only while the state is `sent`, `accepted`, `declined` or `expired`.
- `Accept` calls `Options.Maker` for the order. When that fails nothing changes. Roll back, then keep the customer's yes with `AcceptWith` and the reason; `Make` tries again.
- `Tell` says what happened: a new request, whose approval is next, sent, answered. Send the messages after your transaction has been saved.
- `Extras` are the taxes, worked out again with each `Save` and `Send`.

## Texts, repeating prices and extras

- `Sections` are Markdown texts above the prices, or below them with `Below`.
- `Line.Every` is how many months one payment covers: 0 once, 1 a month, 12 a year. `Total` is what is paid once and
  `TotalEvery(1)` each month. `Periods` lists which there are. Give an `Extra` the same `Every` when a tax is on them.
- `Line.Optional` is an extra that counts once the customer picked it (`Yes.Extras`).
- `AcceptAs` takes a drawn signature, or the copy that was signed by hand with who kept it.
- `Options.Sign` puts the owner's signatures on what the customer gets ([`pkg/papers`](./papers.md)). A change takes
  them off.
- An approval looks at `Worth`: what is paid once, the first year of the rest, and every extra.

## Starting from another one

```go
q, err := quotes.Start(ctx, owner, quotes.From{Quote: old.ID, Customer: kade, Today: true}, kamal) // today's prices
ready, err := quotes.Keep(ctx, owner, q.ID, "Website for a shop")                                  // without the customer
q, err = quotes.Start(ctx, owner, quotes.From{Ready: ready.ID, Customer: kade}, kamal)
```

The copy has its own number and needs its own approvals.

## Storage

`quotes.NewSQLStore(db, dialect, prefix)` keeps everything as JSON in one table, `<prefix>quote_records`, and `Migrate` creates it. `quotes.MemoryStore` is for tests.
