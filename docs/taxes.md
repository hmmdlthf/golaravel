# Taxes of a small business 🏛️ (`pkg/taxes`)

`pkg/taxes` works out what a small business owes the tax office from its [books](./books.md), and makes a file with everything for its accountant. It is made for many owners in one app, such as the partners of a SaaS.

```go
b := books.New(books.Options{Chart: func(owner string) []books.Account {
	return books.WithAccounts(books.DefaultChart(), taxes.Accounts()...)
}})
t, err := taxes.New(taxes.Options{Books: b, Rules: func(ctx context.Context, owner string) taxes.Rules { return taxes.SriLanka() }})

list, err := t.Periods(ctx, owner)                                    // the newest first
err = t.Pay(ctx, owner, list[0].ID, taxes.Payment{Money: books.Bank}) // all of what is left, or Amount
err = t.Undo(ctx, owner, list[0].ID, "Olive")
sheets, err := t.Sheets(ctx, owner, list[0].ID)                       // the totals and every invoice and bill behind them
all, err := t.ForAccountant(ctx, owner, from, to)
```

[gofilament](https://github.com/golaravel/gofilament)'s `pkg/taxes` has ready-made screens for it.

## Three taxes

| `Kind` | What | Period | Accounts |
|---|---|---|---|
| `VAT` | charged on sales, less what was paid on costs | a month or a quarter | 2200 and 1300 |
| `Kept` | kept back from people the business paid (`costs.Payment.Held`) | a month | 2210 |
| `Held` | kept back by customers (`sales.Payment.Held`), to take off the income tax | a tax year | 1310 |

- Nothing is stored. Everything follows from the entries in the books, also the ones typed by hand, so it is always up to date.
- More VAT to claim than was charged is carried on to the next periods.
- A payment to the tax office that somebody typed in the journal pays the oldest periods first.
- Only entries in the currency of the books count.

## Rules

`Rules` say how long a VAT period is, when to pay, and when the tax year starts. `SriLanka()` is a VAT return each quarter by the end of the month after it, tax kept back by the 15th of the next month, and a tax year from April. Whether a business has to register, what is exempt and how much to keep back are for its owner and accountant to say.

## For the accountant

`ForAccountant` is a list of `Sheet`s: a note to read first, the journal, the trial balance, profit and loss, the balance sheet, and the lists of the three taxes. Write them to a spreadsheet, such as with gofilament's `xlsx.Workbook`. A `Sheet` is text: amounts look like `1234.50` and dates like `2026-12-31`.
