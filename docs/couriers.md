# Outside couriers

`pkg/courier` sends parcels with courier services through their own APIs. A `Courier` keeps nothing: your app stores the
account's settings (encrypt the ones whose `Field` is `Secret`) and the parcel numbers it booked.

```go
k := koombiyo.New(koombiyo.Options{})
account := courier.Settings{"api_key": "…", "password": "…"}
if err := k.Check(ctx, account); err != nil { … } // are the keys right?

free, err := k.Numbers(ctx, account)              // waybills this account may use
place, ok := courier.Guess(k.Places(), address)   // show it to a person before using it
number, err := k.Book(ctx, account, courier.Parcel{Number: free[0], Reference: "SO-12", Place: place, Collect: 250000, …})
t, err := k.Track(ctx, account, number)           // t.State, t.Label, t.Charge
```

- A `courier.Error` is a message for the user. `courier.ErrUnsure` means there was no answer and the parcel may have been
  booked: `Track` its number before booking again.
- `Numberer`, `Labeler`, `Collector`, `Receiver` and `Notifier` are what only some couriers can do.
- A notification only says which parcel changed. Always `Track` it: Koombiyo doesn't sign what it sends.
- A status the courier added since is `Moving` with its own name in `Label`, so it never counts as delivered.

## Koombiyo

Koombiyo gives its API documentation only to merchants. The driver follows two published clients of the API, the npm
packages `koombiyo-delivery-sdk` 0.1.4 (Clients' API v2) and `koombiyo-sdk` 1.2.4 (the older API). It has only been run
against `couriertest`, so check these with a real account first:

- whether a parcel that is paid already may be booked with cash on delivery of 0 (the published rule is Rs. 100 to
  Rs. 500,000);
- the names and ids of the statuses, above all of delivered and returned;
- that sign-in works from your server: Koombiyo refuses it from a country other than the account's.

Phone numbers must be Sri Lankan. `places.tsv` holds Koombiyo's city ids (see `PLACES-LICENSE`).

`couriertest.NewKoombiyo` is a stand-in server for tests.
