# Reports People Make Themselves (`pkg/reporting`)

Users choose what a report is about, its columns, groups, totals and filters, and save it as a template. They run it for
any period. It is made in the background and its result is kept, so opening it again costs nothing.

gofilament's `pkg/reportgallery` has the screens.

## What a report can be about

The app declares **sources**. Users only ever see the labels; every SQL expression is yours, and everything users type is
sent as a parameter.

```go
sales := reporting.Source{
    Key: "sales", Label: "Sales", Rows: "Bills", Subject: "Sales", Permission: "sales",
    From:  "bills b LEFT JOIN customers c ON c.id = b.customer_id",
    Where: "b.cancelled_at IS NULL",
    Dates: []string{"sold"}, // what the period is for; none: "as it is now"
    Fields: []reporting.Field{
        {Key: "sold", Label: "Sold at", Type: reporting.DateTime, SQL: "b.sold_at"},
        {Key: "customer", Label: "Customer", Type: reporting.Text, SQL: "c.name", Identity: "c.id"},
        {Key: "amount", Label: "Amount", Type: reporting.Money, SQL: "b.amount"},
        {Key: "margin", Label: "Margin %", Type: reporting.Percent, Measure: true, Permission: "costs",
            SQL: "SUM(b.amount - b.cost) * 100 / NULLIF(SUM(b.amount), 0)"},
    },
}
```

- A join must not repeat rows, or totals count them twice.
- `Identity` keeps two customers with the same name apart.
- `Measure` is for what can't be added up, such as a percentage: the SQL is over all rows of a group.
- `Values` is a query with one column named `v`: the choices in a filter.
- `Permission` is for the app to check, on a source or a single field. This package doesn't check it.

## Templates

```go
reporting.Template{
    Name: "Best customers", Source: "sales", Period: reporting.Period{Preset: reporting.LastMonth},
    Groups:  []reporting.Group{{Field: "customer"}},
    Columns: []reporting.Column{{Field: reporting.RowCount}, {Field: "amount", Total: reporting.Sum}, {Field: "margin"}},
    Sort:    []reporting.Sort{{Column: 1, Desc: true}},
    Top:     20,
}
```

- Up to three levels of groups, each with its own totals. Dates group by day, week, month, quarter, year, day of the week
  or hour.
- `Details` lists every row under its group.
- `Share` shows a column as a part of the grand total.
- A filter with `Ask` is filled in by whoever runs the report, such as the branch.
- Totals are always over everything that fits, also with `Top` or when the rows were cropped.

Put the app's own templates in `Options.Ready`. `New` checks them, so a wrong one fails at start and not for a user.

## Running

```go
reports, err := reporting.New(reporting.Options{
    DB: db, Dialect: database.Postgres, Sources: sources, Ready: ready,
    Read: func(ctx context.Context, owner string, fn func(context.Context, reporting.Queryer) error) error {
        // a read-only transaction that only sees this tenant
    },
    Done: func(ctx context.Context, r reporting.Run) { /* tell r.By it is ready */ },
})
err = reports.Migrate(ctx)
go reports.Work(ctx)

run, err := reports.Start(ctx, tenantID, reporting.Request{Template: id, Period: reporting.Period{Preset: reporting.Today}})
```

`Start` only puts the report in the queue. What keeps one owner from slowing down the others:

| Option | Usual | |
|---|---|---|
| `Workers` | 2 | reports made at a time in a process |
| `PerOwner` | 1 | of them for one owner; the owner that waited longest goes first |
| `Limits.PerHour`, `PerDay` | 30, 150 | reports an owner may start ([rate limits](./rate-limiting-and-throttling.md)) |
| `Limits.Waiting` | 5 | in the queue at one time |
| `Timeout` | 2 minutes | for one report; the query is stopped |
| `MaxRows` | 20,000 | rows in one report; more are left out and `Cropped` is set |
| `Keep`, `KeepRuns` | 30 days, 200 | results kept of an owner |

The queue is a table, not [`pkg/queue`](./queues-and-scheduling.md): its memory driver forgets jobs when the app restarts,
and it doesn't take turns between owners. A report that was being made when the app stopped is made again.

Asking for a report that is already waiting gives that one back.

`Start` returns a `Problem` (show its text) or a `*Busy` (answer 429 with `RetryAfter`). `Page` reads 100 lines of a result.
A `Row` with a `Level` is the line over a group, with its totals.

Use `REPEATABLE READ` in `Read` if totals and rows must come from the same moment: they are read by several queries.
SQLite, MySQL and Postgres are supported. Tests run on SQLite and were run on Postgres; MySQL is not tested.
