# Gateway accounts opened for shops

With `pkg/payment/merchants` a platform gets payment gateway accounts for its shops. The shop fills in one form, the
platform opens the account, and the keys go straight onto the shop's own gateway. Customers then pay the shop directly:
the platform never has the money.

```go
st, _ := merchants.NewSQLStore(db, dialect, "platform_") // platform_merchant_applications
m, err := merchants.New(merchants.Options{Payments: payments, Store: st, Encrypter: encrypter})

a, err := m.Submit(ctx, merchants.Request{TenantID: shopID, Driver: "payhere", Details: form, By: userID})
```

`Fields(driver)` are the questions; `DefaultFields` asks what gateway companies commonly want. Identity and bank account
numbers are encrypted and shown masked. `Reveal` returns them in the clear for staff.

| Status | Meaning |
| --- | --- |
| `submitted` | with the platform |
| `in_review` | with the provider |
| `needs_info` | the shop has to add something (`Message`), then `Resubmit` |
| `approved` | the account is open and the shop's gateway (`GatewayID`) is on |
| `rejected` | no account |

## By hand

Staff open the account at the provider, record how it goes with `SetStatus`, and finish with `Approve`:

```go
a, err = m.Approve(ctx, a.ID, merchants.Approval{Mode: payment.ModeLive, By: staffID,
	Settings: map[string]string{"merchant_id": id, "merchant_secret": secret}})
```

The keys are checked like any others (complete, live, accepted by the provider when it has a connection test) and are
stored only on the gateway, encrypted. The sandbox steps of the go-live checklist are recorded as done by whoever
approved, with the application as the reason.

## By API

A provider that opens accounts by API implements `Provider`:

```go
type Provider interface {
	Open(ctx context.Context, a *Application) (*Update, error)
	Status(ctx context.Context, a *Application) (*Update, error)
}
```

Give it in `Options.Providers` under the driver's name and call `Sync` regularly. An `Update` with `Approved` and the
new account's `Settings` finishes the application without anyone touching the keys. `TestProvider` does this for the
test gateway.
