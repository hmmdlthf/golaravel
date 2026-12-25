# Accounting 📚 (`pkg/books`)

`pkg/books` keeps the accounts of a business on top of the [double-entry ledger](./ledger.md): a chart of accounts, a journal of every movement of money, and the reports made from it. Your app can have one set of books, or one for the platform and one for each tenant.

[gofilament](https://github.com/golaravel/gofilament)'s `pkg/accounting` has ready-made screens for it.

## 1. Setup

```go
store, _ := ledger.NewSQLStore(db, database.Postgres, "books_") // tables of their own, apart from other ledgers
settings, _ := books.NewSQLSettings(db, database.Postgres)      // books_settings
_ = store.Migrate(ctx)
_ = settings.Migrate(ctx)

b := books.New(books.Options{
	Ledger:   ledger.New(ledger.Options{Store: store, Tenancy: true}),
	Settings: settings,
	Chart: func(owner string) []books.Account { // "" is the platform
		return books.WithAccounts(books.DefaultChart(), books.Account{Code: "5000", Name: "AI provider", Type: ledger.Expense, Direct: true})
	},
	Defaults: func(ctx context.Context, owner string) books.Settings { return books.Settings{Base: "LKR"} },
})
ctx = books.ForPlatform(ctx) // or books.ForTenant(ctx, id)
```

Accounts are created the first time they are used. Never drop an account that has entries from the chart, or change its type. The owner can rename accounts, hide them and add their own (`UpdateSettings`).

## 2. Money in and out

```go
b.MoneyOut(ctx, books.Movement{For: "6000", Money: books.Bank, Amount: 4900, Currency: "USD", Party: "Hetzner"})
b.Bill(ctx, books.Movement{For: "6600", Amount: 25000_00, Currency: "LKR", Party: "Lawyer"})                // a cost now, paid later
b.MoneyOut(ctx, books.Movement{For: books.Payable, Money: books.Bank, Amount: 25000_00, Currency: "LKR"})   // paying it
b.MoneyIn(ctx, books.Movement{For: books.OwnerIn, Money: books.Bank, Amount: 100000_00, Currency: "LKR"})
b.Transfer(ctx, books.Transfer{From: books.Gateways, To: books.Bank, Amount: 9700, Currency: "USD", Fee: 300})
b.Journal(ctx, books.Entry{Description: "Opening balance", Lines: []books.Line{...}})
b.Reverse(ctx, entryID, "typed twice", "Sara")
```

- Errors that wrap `ErrInvalid`, `ErrLocked` or `ErrNotFound` are for the person who typed: show `books.Message(err)`.
- A dollar bill paid from a rupee account has two amounts: `Amount` and `Currency` for the bill, `MoneyAmount` and `MoneyCurrency` for what left the account.

## 3. Invoices

`SyncInvoice` records an [invoice](./invoices.md) and everything that happened to it since: payments, credit notes, refunds, voiding, and that it will never be paid. It compares the invoice with the books and adds what is missing. So call it on every invoice event, and again from time to time to catch up on missed ones. Nothing is recorded twice.

```go
rules := books.InvoiceRules{
	CreditNote: invoices.Invoice,
	Refunded:   books.PaymentRefunds(payments),
	Line:       func(of *invoice.Invoice, ln invoice.Line) string { return books.Sales },
	Money:      func(inv *invoice.Invoice, p invoice.PaymentRecord) string { return books.Bank },
}
n, err := b.SyncInvoice(ctx, inv, rules)
```

Set `Bought` in the books of the one who *received* the invoice: it counts as a cost and as owed.

## 4. Your own events

```go
b.Post(ctx, books.Entry{Key: "ai:2026-12-25", Auto: true, Date: day, Description: "AI use", Lines: []books.Line{
	{Account: "5000", Debit: 120, Currency: "USD"}, {Account: "2100", Credit: 120, Currency: "USD"}}})
```

A `Key` is recorded once, whatever is posted under it later. `Auto` entries can't be undone by hand: correct what they came from.

## 5. Reports

`ProfitAndLoss`, `BalanceSheet`, `TrialBalance`, `Months`, `Balances`, `AccountLines` and `Entries` (the journal).

Every entry keeps its own currency. Reports take a currency to show alone, or `""` to turn everything into the owner's base currency at the rate of the report's last day. Rates come from the settings, or `Options.LiveRate`. Currencies without a rate are left out and named in `Report.Missing`: tell the reader. Money moved between currencies goes through the "Currency exchange" account, whose balance is what the exchange cost.

## 6. Closing a period

With `Settings.LockedThrough` set, nothing can be typed on or before that day. An automatic entry that belongs there is dated the first open day, and its `Moved` says the day it is for.
