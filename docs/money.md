# Money (pkg/money)

`pkg/money` knows the world's currencies, converts amounts between them with daily exchange rates,
rounds converted prices and formats them. It is built for showing prices in a shopper's currency;
it does not charge in other currencies.

## Currencies

```go
c, ok := money.Lookup("jpy") // Currency{Code: "JPY", Symbol: "¥", Decimals: 0}, true
```

`Lookup` covers the active ISO 4217 codes and ignores case. Use it to validate codes people type.

## Converting

Rates are quoted as units per US dollar. Any pair converts through the dollar:

```go
r := money.Rates{PerUSD: map[string]float64{"LKR": 300, "EUR": 0.9}, FetchedAt: published}
v, ok := r.Convert(3000, "LKR", "EUR") // 9, true
```

`Convert` reports `false` when either rate is missing, zero or negative: show the original amount
then. Check `r.Fresh(time.Now(), 72*time.Hour)` before using a snapshot; never show a price from a
rate that is days old.

## Rounding and formatting

| Mode | `Round(12.20, "USD", mode)` | Notes |
|------|-----------------------------|-------|
| `money.RoundNone` (`"none"`) | 12.20 | The currency's own decimals |
| `money.RoundWhole` (`"whole"`) | 13 | Always up |
| `money.Round99` (`"99"`) | 12.99 | Up to the next .99; whole units for JPY and other currencies without cents |

Zero and negative amounts are only rounded to the currency's decimals. Round item prices; convert
totals exactly, or they will not add up.

`money.Format(1234.5, "USD")` gives `USD 1,234.50`; `Format(1234.4, "JPY")` gives `JPY 1,234`.

## Daily rates

```go
store := money.NewSQLStore(db, database.Postgres, "exchange_rates")
_ = store.Migrate(ctx) // or create the table in your own migrations
rates := money.NewSyncer(money.NewOpenERAPI("", nil), store, slog.Default())
rates.Start(ctx, 24*time.Hour, 24*time.Hour) // load, sync now if older than a day, then daily
snap := rates.Current()                      // from memory; never calls the network
```

The table is `(currency, per_usd, fetched_at, source)`. `Start` loads the stored snapshot and returns
at once, syncing in the background when the snapshot is older than `staleAfter`; only when nothing is
stored does it wait for the first sync (up to the 15 second HTTP timeout). It then syncs every interval
until `ctx` ends, and an hour after a sync that failed. A failed fetch is logged and the old rates stay;
if only saving fails, the fetched rates are still served from memory.

`NewOpenERAPI` reads ExchangeRate-API's free, keyless feed
(`https://open.er-api.com/v6/latest/USD`, updated daily). It refuses the whole answer on an HTTP error,
a `"result"` other than `success`, a base other than USD, a missing USD rate, any zero, negative or
infinite rate, or fewer than 10 rates.

**Credit required:** the feed's terms ask every page that shows converted prices to carry the text
"Rates by ExchangeRate-API" linking to https://www.exchangerate-api.com.

Write your own `Provider` (one `Fetch(ctx) (Rates, error)` method) for another source.
