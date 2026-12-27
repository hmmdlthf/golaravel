# Quotes and invoices 🧾 (`pkg/sales`)

`pkg/sales` is for a small business that bills its own work and goods: setup, training, a printer, support by the year. It is made for many owners in one app, such as the partners of a SaaS. To bill the app's own subscriptions, use [`pkg/invoice`](./invoices.md) directly.

[gofilament](https://github.com/golaravel/gofilament)'s `pkg/sales` has ready-made screens for it.

```go
store, _ := sales.NewSQLStore(db, database.Postgres, "own_")     // one table, own_sales_records
invoices, _ := invoice.NewSQLStore(db, database.Postgres, "own_") // tables of its own, apart from the app's invoices

s, err := sales.New(sales.Options{
	Store: store, Invoices: invoice.New(invoice.Options{Store: invoices, Tenancy: true}),
	Books: b, Business: businessOf, Currency: currencyOf, Location: colombo,
})

q, err := s.SaveQuote(ctx, owner, sales.Quote{Paper: sales.Paper{
	Customer: sales.Customer{Name: "Lanka Hardware", Phone: "077 123 4567"},
	Lines:    []sales.Line{{Name: "Setup and training", Quantity: 1, Price: 15_000_00}},
}})
inv, err := s.Bill(ctx, owner, q.ID, "Kamal")  // a draft, to look at
inv, err = s.Issue(ctx, owner, inv.ID)         // it has a number now, and can't change
inv, err = s.Pay(ctx, owner, inv.ID, sales.Payment{Amount: inv.AmountDue, Money: books.Bank})
```

- **Owner** is whose papers they are. Nobody reads another owner's.
- **`Settings`** have what the numbers start with, how long a quote stands, days to pay, the bank account, and the tax. The tax is added to papers that are `Taxed`.
- **A mistake can be undone**: `UndoPayment` takes the last payment back, `Credit` lowers what is owed with a credit note, `Cancel` takes back an invoice nothing was paid on, and `GiveUp` writes it off.
- **`Run(ctx, owner)`** writes the drafts of the repeating invoices whose day has come. Call it every hour for each owner, and tell them about what it returns.
- **The books** get every invoice, payment and credit note by themselves. When they can't be written, the customer's paper goes on all the same and `Run` catches up.
- **Tax the customer kept back:** `Payment.Held` is the part they pay to the tax office for you. The invoice is paid all the same. It needs `taxes.Accounts()` in the chart, see [`pkg/taxes`](./taxes.md).
- A `*sales.FieldError` is a mistake to show to the person who typed.

## The customer's page

```go
site, err := sales.NewSite(sales.SiteOptions{Sales: s, Key: key, Path: "/papers", OnAnswer: tellTheOwner})
mux.Handle("/papers", site)
mux.Handle("/papers/", site)

link := site.Link("https://partner.example.com", owner, sales.QuotePaper, q.ID)
```

The signed link is the permission. The customer reads the paper, says yes or no to a quote, sees how to pay an invoice, and downloads the PDF. There is no JavaScript and there are no cookies. Drafts of invoices don't open.

An invoice with tax, from a business with a tax number, says "Tax invoice". Some countries ask for a layout or numbers of their own: check yours.
