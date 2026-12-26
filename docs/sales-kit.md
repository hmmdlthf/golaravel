# Sales kit 💬 (`pkg/saleskit`)

`pkg/saleskit` keeps the messages people sell with: a first hello, an answer about prices, a reminder. The link and the prices in them are placeholders, so a new price reaches every message.

[gofilament](https://github.com/golaravel/gofilament)'s `pkg/saleskit` has a ready-made screen for it.

```go
store, _ := saleskit.NewSQLStore(db, database.Postgres) // one table, sales_messages
_ = store.Migrate(ctx)

kit := saleskit.New(store)
m, err := kit.Save(ctx, owner, saleskit.Message{Title: "First hello", Text: "Hello! Prices start at {price}.\n{link}"})
text := saleskit.Fill(m.Text, map[string]string{"price": "Rs. 2,900", "link": "https://example.com/?ref=NIMAL"})
```

- **Owner** is the company or person whose messages they are. Nobody reads another owner's.
- **`Fill`** leaves out a line whose placeholder has an empty value, so nobody sends "Prices start at ." A placeholder it doesn't know stays; `Unknown` finds those while someone is writing.
- To change a message, read it with `Message`, change it and `Save` it. `ErrConflict` means someone else was quicker, a `*saleskit.FieldError` is a mistake to show.
- The table is a list of JSON records by owner (`pkg/records`), as in `pkg/leads`.

For a printed price sheet, see `brandkit.PriceList` in [Seals, business papers and artwork](./brand-kit.md).
