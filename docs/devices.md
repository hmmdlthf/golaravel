# Devices 🖨️ (`pkg/devices`)

`pkg/devices` is the equipment a small business sells or lends to its customers: which printers, scanners and tills are in stock, which customer has which, and until when the warranty runs. It is made for many owners in one app, such as the partners of a SaaS.

```go
d, err := devices.New(devices.Options{Store: store, Location: colombo})
list, err := d.Add(ctx, owner, devices.Device{Kind: "Receipt printer", Model: "Epson TM-T82", Supplier: "Printer House"}, []string{"X7K1", "X7K2"}, 0)
x, err := d.Give(ctx, owner, list[0].ID, devices.Gift{To: devices.Holder{ID: "42", Name: "Kade Mart"}, Months: 12, By: "Kamal"})
x, err = d.Repair(ctx, owner, x.ID, "Kamal", "", "Paper jams")
x, err = d.Repaired(ctx, owner, x.ID, "Kamal", "", "New roller") // back at the customer
x, err = d.TakeBack(ctx, owner, x.ID, "Kamal", "", "")
```

[gofilament](https://github.com/golaravel/gofilament)'s `pkg/devices` has ready-made screens for it.

## Rules

- A device is **in stock**, **out** at a customer, in **repair** or **gone**. `Add` puts several of one model in stock at once, one for each serial number. If one of them is wrong, none is added.
- Two of the same model can't have the same serial number.
- `Give` sells or lends. The warranty is counted in months from that day: a year from 5 March ends on 4 March. Lent devices have none, and still belong to the owner.
- A customer's device in repair stays theirs, and `Repaired` brings it back to them.
- `Remove` needs a reason, and `Restore` undoes it. `Delete` is for mistakes, and refuses a device a customer has.
- Every step is in `Device.Log`, with the day and who wrote it.
- `Ending(x, 30)` finds customers whose warranty ends within 30 days, and `Counts` adds devices up by model.

Buying and selling aren't written in the books: use [`pkg/costs`](./costs.md) and [`pkg/sales`](./sales.md) for the money.

## Storage

`devices.NewSQLStore(db, dialect, prefix)` keeps everything as JSON in one table, `<prefix>device_records`, and `Migrate` creates it. `devices.MemoryStore` is for tests.
