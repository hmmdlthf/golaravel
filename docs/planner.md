# Day plan and leave 🗓️ (`pkg/planner`)

`pkg/planner` is the days of a small team: who does what when, together with what other parts of the app already know has to be done, and who is on leave. It is made for many owners in one app, such as the partners of a SaaS.

```go
p, err := planner.New(planner.Options{Store: store, Location: colombo, Also: []planner.Source{planner.LeadFollowUps(leads)}})
t, err := p.Add(ctx, owner, planner.Task{Kind: planner.Visit, Title: "Install the printer", Day: "2026-12-28", Time: "10:00", UserID: "7"})
list, err := p.Plan(ctx, owner)                         // everyone's: what is open by day, then what was done
_, err = p.Done(ctx, owner, t.ID, "Nimal", "It prints") // a repeating task comes back by itself
```

[gofilament](https://github.com/golaravel/gofilament)'s `pkg/planner` has ready-made screens for it.

## Rules

- A **task** is something to do, a visit or a call, on a day and perhaps at a time, for one person or nobody yet.
- A task that **repeats** every day, week or month has its next one as soon as it is done. Days that were missed are skipped. A task of the 31st is on the last day of a shorter month.
- A `Source` adds what the app knows, such as `LeadFollowUps` for [`pkg/leads`](./leads.md). Its lines stay where they come from: finish them there.
- `Item.Late` says the day has passed, and `Item.Away` that whoever should do it is on leave.
- `Morning` gives each person's tasks of today and those that are late, once a day, for an email. Lines from a `Source` are left out, because they usually have a reminder of their own.
- `GiveAll` hands over everything somebody still has to do.

## Leave

```go
err = p.SaveRules(ctx, owner, planner.Rules{Days: map[string]float64{"annual": 14, "casual": 7}, Rest: []time.Weekday{time.Sunday}})
l, err := p.Ask(ctx, owner, planner.Leave{UserID: "7", Type: "annual", From: "2027-01-04", To: "2027-01-06"})
l, err = p.Decide(ctx, owner, l.ID, true, "Kamal", "Enjoy")
b, err := p.Balances(ctx, owner, "7", 2027) // days they can take, took and asked for
```

- Days nobody works (`Rules.Rest`) take no leave. Half a day is for one day only.
- Too much leave is not refused: `Balance.Left` goes below zero, and whoever decides sees it.
- Who asked can take leave back until it starts.
- `Options.Types` are the kinds of leave. The law about leave differs by country, so the owner says how many days there are.

## Unpaid leave on the payslip

```go
pr, err := payroll.New(payroll.Options{Store: store, Unpaid: p.UnpaidDays})
```

Drafts of a monthly salary are then lower for approved unpaid leave, by the days of that month. What is filled in by hand comes on top. A payslip that is paid doesn't change any more.

## Storage

`planner.NewSQLStore(db, dialect, prefix)` keeps everything in one table, `<prefix>planner_records`, on SQLite, MySQL and Postgres. Call `Migrate`, or create the table yourself as for [`pkg/payroll`](./payroll.md).
