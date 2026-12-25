# Website visitors (`pkg/visits`)

Where visitors come from, what they look at, and at which step they stop, kept in the app's own database. Nothing goes
to a third party.

```go
store, _ := visits.NewSQLStore(db, database.Postgres, "") // or a prefix: "platform_"
_ = store.Migrate(ctx)                                    // or a migration of your own

rec, _ := visits.New(visits.Config{
	Store: store,
	Funnels: []visits.Funnel{{Key: "join", Name: "Join", Steps: []visits.Step{
		{Key: "came", Name: "Opened the page", Any: []visits.Match{{Kind: visits.Page, Name: "/join"}}},
		{Key: "began", Name: "Started the form", Any: []visits.Match{{Kind: visits.Start, Name: "join"}}},
		{Key: "applied", Name: "Applied", Any: []visits.Match{{Kind: visits.Goal, Name: "applied"}}},
	}}},
})
rec.Routes(app.Router) // GET /visits/visits.js, POST /visits, GET /visits/off and /on
rec.Start(ctx)         // deletes old visitors, daily
```

Print `rec.Tag()` in the head of the public pages. It is a small deferred script from the app itself, so a content
security policy of `'self'` is enough, and the pages can still be cached.

## What is recorded

| Kind | When | In the page |
|---|---|---|
| `page`, `leave` | a page is opened, and how long it was looked at | nothing |
| `section` | a part of the page came into view | `data-visit-section="prices"` |
| `click` | a button or link was pressed | `data-visit="choose:reseller"` |
| `start`, `field`, `submit` | a form was begun, a field was filled in, the button was pressed | `data-visit-form="join"` |
| `goal` | the server says so | `rec.Goal(ctx, request, "applied", who)` |

`Goal` also says who the visitor is, and `GoalFor(ctx, who, "approved")` records what happens to that person later, when
there is no browser. Until then a visitor is a random number.

A step counts everyone who reached it or a later one. Reports (`Funnel`, `Sources`, `Pages`, `Visitors`) are about
people who first came in the period asked for.

## Where people come from

Label the links in advertisements: `https://example.com/join?utm_source=facebook&utm_medium=ad&utm_campaign=december`.
Without a label it is the referring site's name, or `visits.Direct`. The first source known is kept.

## Privacy

- No IP address is stored, and nothing typed in a form is ever sent: only the names of the fields.
- The cookie is first-party, `HttpOnly` and `SameSite=Lax`, and lasts `CookieDays` (90).
- Global Privacy Control, Do Not Track, known bots and requests from other sites are left out.
- A visitor is deleted `KeepDays` (365) after the last visit, or at once with `Forget`.
- `PageName` names the pages that count: return `""` for the ones to leave out, such as a path with a token in it.
- `/visits/off` stops recording in that browser (for the team's own visits), `/visits/on` starts it again.

The admin screens are gofilament's `pkg/visitors`.
