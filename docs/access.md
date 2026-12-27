# Access on request

`pkg/access` is for a feature that accounts get one by one, because it costs money or isn't ready for everybody. An account
asks, the people who run the app say yes or no, and they can take it back. For what a plan includes, use
[pkg/features](tenant-features-and-settings.md).

```go
store, err := access.NewStore(db, database.Postgres, "feature_access")
err = store.Migrate(ctx) // or your own migration

news, err := store.Ask(ctx, tenantID, "ai-pictures", user.Email) // news: tell your staff
err = store.Decide(ctx, tenantID, "ai-pictures", access.Granted, staff.Email)

if !store.Allows(ctx, tenantID, "ai-pictures") { ... }
```

- Asking twice is one request, and asking never takes access away. A refused account may ask again.
- `Decide` also works for an account that never asked. `access.Refused` takes access back.
- `Allows` says no when the database can't be read. Check it where the work is done, not only where the button is drawn.
- `List` has the waiting requests first. gofilament's `pkg/access` is a screen for them.
