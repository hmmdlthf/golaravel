# WhatsApp from Each Owner's Own Number (pkg/whatsapp)

The app connects its number, and each of its customers connects theirs, the way they set up a payment gateway. Nobody's messages
go out from someone else's number: an owner without one has no WhatsApp.

```go
store, err := whatsapp.NewSQLStore(db, database.Postgres, "app_")
err = store.Migrate(ctx) // or a migration of your own
accounts, err := whatsapp.New(whatsapp.Options{Store: store, Encrypter: session.NewEncrypter("whatsapp:" + appKey)})
accounts.Start(ctx, 15*time.Minute) // notices when Meta approves the message

account, err := accounts.Save(ctx, shopID, "meta", map[string]string{"phone_number_id": "…", "account_id": "…", "token": "…"})
err = accounts.Test(ctx, shopID, "+94771234567", "en")
```

- `Save` checks the details with the provider before it keeps them. What is wrong is a `*whatsapp.Problem` with the field. Secrets
  are encrypted and never returned.
- `Save` also hands in the message template (`whatsapp.Notification`, in English and Arabic), because a business may only write
  first with a template Meta approved. That can take up to a day; until then `Ready` is false. Somebody whose language has no
  template gets the English one.
- When the token or the number stops working, `Account.Problem` says so in plain words until it works again.

## In the notification center

```go
center.Options{Channels: []center.Channel{
	accounts.Channel(
		func(audience, owner string) string { return owner }, // whose number writes to them
		func(ctx context.Context, to center.To, p center.Person) string { return international(p.Phone) },
	),
}}
```

Owners without a working number aren't offered WhatsApp in their settings. See [notification-center.md](notification-center.md).

## Another provider

`whatsapp.Provider` has a key, a label, the fields to type and a function that opens a `Connection`: `SendWhatsApp`, `Connect` to
check the details and `Prepare` for the template. Put it in `Options.Providers` beside `whatsapp.Meta()`.

## Tests

`whatsapptest.New()` is a stand-in for Meta; `whatsapp.MetaAt(server.URL)` talks to it. The package follows Meta's documentation of
the Cloud API (v26.0).
