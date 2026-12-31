# Contracts 📄 (`pkg/contracts`)

`pkg/contracts` is the work a business does for a customer over time, and how it is invoiced: a support plan every month, hosting by the year, a project paid in stages. It also keeps the licences, domain names and other things customers have until a day. It is made for many owners in one app, such as the tenants of a SaaS.

```go
c, err := contracts.New(contracts.Options{Store: store, Biller: invoices, Time: minutes, Location: zone})

x, err := c.Save(ctx, owner, contracts.Contract{
	Name: "Support", Customer: contracts.Customer{ID: "42", Name: "Kade Mart"},
	Kind: contracts.Repeats, Months: 1, Next: "2027-01-01",
	Lines:   []contracts.Line{{Item: "7", Name: "Support", Quantity: 1, Price: 15_000_00}},
	Minutes: 10 * 60, Rate: 4_000_00, Keep: true, // 10 hours included, more at 4,000.00 an hour
}, "Kamal")

x, err = c.Bill(ctx, owner, x.ID, "Kamal") // January's invoice; the next is due on 1 February
```

[gofilament](https://github.com/golaravel/gofilament)'s `pkg/contracts` has ready-made screens for it.

## The invoices are yours

The package decides what goes on an invoice and when. Making it is up to the app, with a `Biller`:

- `Bill` makes the invoice and returns its id, number and total. When it fails, the contract stays as it was.
- `Covered` is called when work was included, so that there is no invoice.
- Both get `Upto`: mark the work until that day, so that `Options.Time` doesn't count it again. This is also needed when nothing extra is charged.

Give `NewSQLStore` a `db` that runs in your transaction, and make the invoice in the same one. Then the two change together, or not at all.

## Rules

- **Repeats**: one invoice every 1, 2, 3, 6, 12, 24 or 36 months, for the months that begin on that day. A contract of the 31st is invoiced on the last day of shorter months. If several invoices are due, each `Bill` makes one, the oldest first.
- **Stages**: one invoice for each stage after `StageDone`. An invoiced stage keeps its price and can't be taken out.
- **Included hours** are for the time between two invoices. What was worked above them is on the next invoice, at `Rate` an hour. With `Keep`, hours that weren't used are added to the next months, once, and never more than one term's hours.
- `End` with a `Term` renews by itself: the end moves on by the term. Without a term the contract ends.
- `Pause` stops the invoices. After `Resume`, the months in between aren't invoiced.
- `Stop` ends it on a day, today or later. `Settle` then deals with the last hours. `Reopen` takes it back.
- `Raise` changes the prices of the coming invoices by some percent.
- `Delete` is for mistakes and refuses a contract with invoices.
- Every step is in `Contract.Log`, with the day and who did it.

## Invoices without a button

`Waiting` returns the contracts with `Auto` that have an invoice due. Call `Bill` for each, in a transaction of its own, until it returns `ErrNothing`. When it fails, roll back and write the reason with `Failed`, so that the owner sees it on the contract.

## Licences

A `Licence` is something a customer has until a day: a key, a domain name, hosting, a certificate. `NewKey` makes a key, `Renew` adds months, and `Block` takes it away for a reason. A licence with a `ContractID` stops counting (`Held`) while that contract is paused or has ended.

`Remind` returns the contracts and licences that end or renew soon, each once for the same day.

## Numbers

`Sum` adds the contracts up: how many are active, what they bring in a month, what is new and lost this month, and which stages are still to be invoiced.

## Storage

`contracts.NewSQLStore(db, dialect, prefix)` keeps everything as JSON in one table, `<prefix>contract_records`, and `Migrate` creates it. `contracts.MemoryStore` is for tests.
