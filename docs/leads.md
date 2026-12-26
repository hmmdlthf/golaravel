# Leads 📇 (`pkg/leads`)

`pkg/leads` keeps the businesses or people that may become customers: who they are, how far the talks have got, what was said, and when to get back to them.

[gofilament](https://github.com/golaravel/gofilament)'s `pkg/leads` has ready-made screens for it.

```go
store, _ := leads.NewSQLStore(db, database.Postgres) // one table, leads
_ = store.Migrate(ctx)

l, err := leads.New(leads.Options{Store: store, Location: colombo})
lead, err := l.Add(ctx, owner, leads.Lead{Name: "Lanka Hardware", Phone: "077 123 4567", NextAt: "2026-12-28", Next: "Show the demo"}, "Nimal")
lead, err = l.Note(ctx, owner, lead.ID, "Nimal", "Call", "Wants a printer too", "2026-12-30")
lead, err = l.Offer(ctx, owner, lead.ID, "Nimal", "Pro, LKR 4,900.00 a month", 4_900_00, "LKR")
why := l.Due(lead) // "Follow up today", or "" when nobody needs to do anything
```

- **Owner** is the company whose list it is. Nobody reads another owner's leads.
- **Stages** are new, contacted, shown, offer sent, won and lost. `Options.Stages` replaces the ones between new and won.
- **`Won(ctx, owner, customerID, phone, email)`** closes the lead that became a customer. Call it when someone signs up: `077 123 4567` and `+94 77 123 4567` are the same phone. It returns nil when no open lead matches.
- **`Remind(ctx, owner)`** gives the leads whose follow-up day has come, each once for a day chosen. Call it as often as you like and email the result. Days more than two days ago are left out.
- **`Pass(ctx, owner, id, to, by)`** gives a lead to another owner, without the notes. `Passed` says how far they got.
- A lead that nothing happened with for `QuietDays` (7) and that has no follow-up day is due as well.
- `Lead.Kind` tells several lists of one owner apart. `Lead.UserID` is who looks after it: who may see what is up to the app.
- A `*leads.FieldError` is a mistake to show to the person who typed. `ErrConflict` means someone else changed the lead first.

The table is a plain list of JSON records by owner (`pkg/records`), which `pkg/payroll` uses too.
