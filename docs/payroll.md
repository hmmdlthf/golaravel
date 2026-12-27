# Salaries 💵 (`pkg/payroll`)

`pkg/payroll` pays the people of a small business: what each earns, salary advances, monthly payslips, and the contributions and salary tax the employer owes on them. What is paid goes into the business's [books](./books.md). Every call is limited to one owner, usually a tenant id.

[gofilament](https://github.com/golaravel/gofilament)'s `pkg/payroll` has ready-made screens for it.

## 1. Setup

```go
store, _ := payroll.NewSQLStore(db, database.Postgres) // one table, payroll_records
_ = store.Migrate(ctx)

pr, err := payroll.New(payroll.Options{
	Store: store,
	Books: b, // nil: nothing is recorded in books
	Rules: func(ctx context.Context, owner string) payroll.Rules { return payroll.SriLanka() },
})
```

Add `payroll.Accounts()` to the books' chart: `books.WithAccounts(books.DefaultChart(), payroll.Accounts()...)`.

## 2. A month

```go
p, err := pr.SavePerson(ctx, owner, payroll.Person{Name: "Nimal", Currency: "LKR", Pay: 80_000_00, Contributions: true, Taxed: true})
a, err := pr.GiveAdvance(ctx, owner, payroll.Advance{PersonID: p.ID, Amount: 10_000_00}, payroll.Payment{Money: books.Cash})

n, err := pr.MakePayslips(ctx, owner, "2026-12") // drafts, for everyone who worked that month and has none
list, err := pr.Payslips(ctx, owner)
s, err := pr.FillPayslip(ctx, owner, list[0].ID, payroll.Input{Hours: 6, Items: []payroll.Item{{Name: "Commission", Kind: payroll.Allowance, Amount: 5_000_00}}})
s, err = pr.Pay(ctx, owner, s.ID, payroll.Payment{Money: books.Bank, Reference: "TX 12", By: "Olive"})
pdf, err := s.PDF(business) // brandkit.Business

dues, err := pr.Dues(ctx, owner) // EPF, ETF, APIT per month, and the day each is due
err = pr.PayDue(ctx, owner, dues[0].ID(), payroll.Payment{Money: books.Bank})
```

- A draft follows the person's salary and advances until it is paid. `Pay` fixes it. `UndoPay`, `UndoAdvance` and `UndoDue` record the opposite in the books.
- Salaries are per month or per day. Someone who starts or leaves during a month gets the days they were employed; an unpaid day takes off one day of that month.
- An advance is taken back by the next payslips: all of it, or `Monthly` at a time, never more than what is left of the salary.
- A `*payroll.FieldError` is a mistake to show to the person who typed. `ErrConflict` means someone else changed the record first.

| `Item.Kind` | For | Contributions | Tax |
|---|---|---|---|
| `Allowance` | allowances, commission | yes | yes |
| `Extra` | overtime, bonus | no | yes |
| `Refund` | expenses paid back | no | no |
| `Deduction` | taken off after both | | |

## 3. In the books

| | Debit | Credit |
|---|---|---|
| Advance | 1350 Salary advances | bank or cash |
| Payslip | 6200 Salaries, 6210 Employer's contributions | 2250 To pay, 1350 advances taken back, bank or cash |
| Contributions and tax | 2250 To pay | bank or cash |

These entries are made by the app: they are undone here, not in the journal.

## 4. Rules

`Rules` are data: funds with the employee's and employer's rates, and monthly tax tables by the month they start. `SriLanka()` has:

- EPF 8% and 12% and ETF 3%, by the last working day of the next month. They count on the salary, allowances and commission, not on overtime, bonuses or repaid expenses.
- APIT by the monthly table for people with one job (tax-free up to Rs 150,000 since April 2025), by the 15th of the month after the salary was paid.

- Gratuity: half a month's salary for each full year (14 days' pay for people paid by the day) after five full years, within 30 days of leaving. The law asks it of employers with 15 people or more.

Public holidays are not known to the due dates. Not included: the table for yearly bonuses and other special cases (type the tax of that payslip in `Input.Tax`), higher EPF rates than the minimum and allowances that count for the gratuity. The lists below are spreadsheets with the columns the offices ask for, not files made for their upload pages. When rates change, add a `TaxTable` with the month it starts.

## 5. Lists for the offices

```go
err = pr.SaveEmployer(ctx, owner, payroll.Employer{Zone: "A", Number: "12345"}) // in the EPF
sheet, err := pr.DueSheet(ctx, owner, dues[0].ID()) // everyone in it: number, name, earnings, contributions

returns, err := pr.Returns(ctx, owner) // the half-yearly ETF list and the yearly salary tax, each with its last day
sheets, err := pr.ReturnSheets(ctx, owner, returns[0].ID)

leaving, people, err := pr.Leavings(ctx, owner) // the gratuity of everyone, on today's salary
```

- Lists hold paid payslips only. The salary tax counts in the month the salary was paid.
- They are `taxes.Sheet`s: a name, a header and rows of text, ready for a spreadsheet.
- `Leavings` needs each person's first day. `Amount` is also given before someone is entitled, as what to put aside. `people` is the most the owner employed at once in the last twelve months.
