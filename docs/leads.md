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

## People who write to you

`Arrive` is for a form on a website: it adds the lead with a follow-up today and what they wrote. Someone whose phone number or email address is on the list already gets a note instead of a second lead, and is open again if they were lost.

```go
lead, isNew, err := l.Arrive(ctx, owner, leads.Lead{Name: "Lanka Hardware", Phone: "077 123 4567", Source: "Website", Campaign: campaignID}, "Please call after four")
```

## One message to many

```go
m, err := l.Mail(ctx, owner, leads.Mailing{Subject: "New prices", Text: "Hello {customer} …", By: "Nimal"}, list, 10*time.Minute)

n, err := l.Deliver(ctx, owner, 100, func(ctx context.Context, m *leads.Mailing, to *leads.Lead) error {
	return send(to.Email, m.Subject, m.Text) // your mailer, with a link for StopMail
})
```

- **Leads with an email address** get it with `Deliver`: call it every few minutes. It sends at most so many in 24 hours, the rest later, and none before the wait is over, so a mistake can be taken back with `Withhold` (one lead) or `Stop` (everyone it didn't go to yet).
- **Leads with only a phone number** wait for a person (`ToHand`). Call `Handed` when it was sent.
- `TextFor` puts the lead's name in place of `{customer}`.
- Closed leads, passed-on ones and whoever said no (`StopMail`) get none, also when that happened after the message was written. An address gets each message once.
