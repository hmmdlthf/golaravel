# Goals and commission 🎯 (`pkg/goals`)

`pkg/goals` gives the people who sell for a small business a goal for each month, and works out their commission from what they sold. It is made for many owners in one app, such as the partners of a SaaS.

```go
g, err := goals.New(goals.Options{Store: store, Sales: goals.WonLeads(leads, colombo), Location: colombo})
err = g.Save(ctx, owner, userID, goals.Terms{
	From: "2026-12", Goal: 5, // five sales a month, from December on
	Each: 1_000_00, Rate: 1000, // Rs 1,000 a sale, and 10% of what it is worth
	Bonus: 5_000_00, Currency: "LKR", // on top when the goal is reached
})
list, err := g.Month(ctx, owner, "2026-12") // everyone: their sales, commission and bonus
mine, err := g.Of(ctx, owner, userID, "2026-01")
```

[gofilament](https://github.com/golaravel/gofilament)'s `pkg/goals` has ready-made screens for it.

## Rules

- **Terms** count from a month on, until new ones. They can be changed for this month and later ones. Months that are over keep what was agreed, except that the very first terms may start earlier.
- **Sales** come from the app. `WonLeads` takes them from [`pkg/leads`](./leads.md): a lead is sold on the day it was won, by whoever looked after it, and is worth its value. `Sale.Proof` says whether the lead really signed up or somebody marked it as won. Show it to whoever pays.
- A **rate** only counts for sales in the currency of the terms.

## On the payslip

```go
pr, err := payroll.New(payroll.Options{Store: store, Earned: g.Earned})
```

Drafts then have a line "Commission for December 2026", and "Goal bonus for December 2026" when the goal was reached. The person on the payroll needs the same `UserID` and currency.

- Each sale is paid once, also when a lead is opened and won again.
- What comes in after a month was paid is on the next payslip.
- Nothing is taken back when a paid sale goes away. Take it off by hand if you agreed on that.
- A commission counts for contributions such as EPF; a goal bonus is only taxed.

`Options.Earned` takes any other earning too: give each a `Key`, and it is paid once.

## Storage

`goals.NewSQLStore(db, dialect, prefix)` keeps everything in one table, `<prefix>goal_records`, on SQLite, MySQL and Postgres. Call `Migrate`, or create the table yourself as for [`pkg/payroll`](./payroll.md).
