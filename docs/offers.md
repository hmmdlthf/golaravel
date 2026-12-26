# Shop Offers (pkg/offers)

`pkg/offers` works out what a line of a bill costs when the shop has offers on it: seasonal, members only, or always on. It is only the rules. The app loads its offers from wherever it keeps them and passes them in.

```go
list := []offers.Offer{
	{ID: 1, Name: "Winter savers", Kind: offers.Price, Value: 14.99, Schedule: offers.Schedule{Ends: newYear}},
	{ID: 2, Name: "Members", Kind: offers.Percent, Value: 5, Audience: offers.Audience{Members: true}},
}
line := offers.Line{UnitPrice: 23.95, Qty: 1, Floor: 12}
if best, ok := offers.Best(list, offers.Buyer{Member: true}, line, time.Now().In(shopZone)); ok {
	fmt.Println(best.Offer.Name, best.Discount) // Winter savers 8.96
}
```

## Kinds

| Kind | What it does | Fields |
|---|---|---|
| `Percent` | A percentage off each | `Value` |
| `Amount` | An amount off each | `Value` |
| `Price` | Each costs this much | `Value` |
| `Bundle` | "3 for 10.00" | `Buy` = 3, `Value` = 10 |
| `BuyGet` | "Buy 2, get 1 free" | `Buy` = 2, `Free` = 1 |

`Kind.PerItem` tells the first three, which lower the price of a single item, from the last two. `Offer.Each` is that lower price, for a price tag or a product page.

`Offer.Check` says in one sentence what is wrong with an offer.

## Rules

- Offers never add up: a line gets the one that saves the most. Of equal ones, the first in the list.
- No offer takes a line below `Line.Floor`, the lowest price the shop allows.
- Discounts are for the whole line and rounded to two decimals.

## Who may have it

The zero `Audience` is everyone. `Members` limits it to members, `Levels` to members of those levels. Whether a membership is still valid is for the app to decide before it sets `Buyer.Member`.

## When it is on

The zero `Schedule` is always. `Starts` and `Ends` are moments, `Days` are days of the week, and `From` and `Until` are hours of the day in minutes after midnight. Hours that run past midnight belong to the day they started on.

`Schedule.Window` gives the stretch an offer is on now, or the next one. A till that works offline can keep that window with its prices, and know by itself when an offer starts and stops. `Over` is true once an offer is never on again, for example to list printed prices to take down.

Pass times in the shop's own time zone: days and hours are read from it.
