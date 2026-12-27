# Costs and suppliers 🧾 (`pkg/costs`)

`pkg/costs` is what a small business spends: rent, a supplier's bill, the petrol an employee paid. It is made for many owners in one app, such as the partners of a SaaS. The counterpart for what a business sells is [`pkg/sales`](./sales.md).

[gofilament](https://github.com/golaravel/gofilament)'s `pkg/costs` has ready-made screens for it.

```go
store, _ := costs.NewSQLStore(db, database.Postgres, "own_") // one table, own_cost_records
c, err := costs.New(costs.Options{Store: store, Books: b, Currency: currencyOf, Location: colombo})

// paid at once, in cash
x, err := c.Save(ctx, owner, costs.Cost{Supplier: "Dialog", For: "6400", Amount: 2_500_00}, &costs.Payment{Money: books.Cash})

// a bill to pay later, in two parts
x, err = c.Save(ctx, owner, costs.Cost{Supplier: "Printer House", For: "6800", Amount: 85_000_00, Due: "2027-01-15"}, nil)
x, err = c.Pay(ctx, owner, x.ID, costs.Payment{Amount: 40_000_00, Money: books.Bank})
x, err = c.Pay(ctx, owner, x.ID, costs.Payment{Money: books.Bank}) // the rest
```

- **`Categories`** are what a cost can be for: the expense accounts of the owner's books. **`MoneyAccounts`** are where a payment can come from. `OwnMoney` is the business owner's own pocket.
- **Tax kept back:** `Payment.Held` is the part of a payment that goes to the tax office instead. It needs `taxes.Accounts()` in the chart, see [`pkg/taxes`](./taxes.md).
- **`Claim`** writes down what an employee paid for the business. It counts when it is approved (`Approve`), and is paid back like a bill. `Decline` needs a reason. Employees change and delete only claims of their own that nobody decided on.
- **`Repeat`** writes the same cost every month, quarter or year, such as the rent. Call `Run(ctx, owner)` every hour for each owner.
- **`Summary`** says what is owed, what is late, what falls due in the next 7 days and how many claims wait.
- **The same bill twice**: a supplier's bill number is taken once.
- **The books** follow by themselves. A change is the opposite of the old entry and a new one, so nothing disappears. When the books can't be written, the cost is saved all the same and `Run` catches up.
- A `*costs.FieldError` is a mistake to show to the person who typed.
- **Receipts:** `Cost.File` is where the app keeps the photo. The package doesn't open it.

Costs are in the owner's own currency. For a bill in another one, use `books.MoneyOut`.
