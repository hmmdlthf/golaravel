# Campaigns 📣 (`pkg/campaigns`)

`pkg/campaigns` gives each post, ad, leaflet or event a link of its own, and counts what it brings. An owner is the company whose campaigns they are.

```go
store, _ := campaigns.NewSQLStore(db, database.Postgres) // one table, campaigns
c := campaigns.New(store)

x, err := c.Save(ctx, owner, campaigns.Campaign{Name: "Christmas post", Where: "Facebook", Cost: 500000, Currency: "LKR"})
// x.Code is "christmas-post": the link is https://example.com/start/christmas-post

x, err = c.ByCode(ctx, owner, "christmas-post") // when someone opens it
err = c.Count(ctx, owner, x.ID, campaigns.Opened)
n, err := c.Counts(ctx, owner) // n[x.ID][campaigns.Opened]
```

- **A code never changes**, not even with a new name: links are printed. `Ended` only says that it is over; the link still works.
- **Only numbers are kept**, nothing about who opened a link. Leave programs out with `visits.IsBot`.
- `Page` and `SavePage` keep what an owner decided about its page: on or off, its own headline and text. [`pkg/landing`](./landing-pages.md) shows it, and [`pkg/leads`](./leads.md) keeps who left their details, with the campaign's ID in `Lead.Campaign`.
- A `*campaigns.FieldError` is a mistake to show to the person who typed.

## Pages an owner made itself

```go
x, err := c.AddOwn(ctx, owner, "Christmas page", "Nimal", html) // a draft; check the HTML with landing.Check first
err = c.Publish(ctx, owner, x.ID)                               // everyone sees it; "" is back to the ready-made page
x, html, err := c.Shown(ctx, owner)                             // nil: the ready-made page

all, err := c.AllOwns(ctx)                                      // for the people who run the app
err = c.TakeDown(ctx, owner, x.ID, "The prices aren't true", false) // true: this owner can't publish any more, until AllowOwn
```

An owner keeps at most `MaxOwns` pages. One that was taken down can't be published again.
