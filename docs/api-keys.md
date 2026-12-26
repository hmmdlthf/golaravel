# API keys (`pkg/apikeys`)

For an API that customers use from their own programs. A key belongs to an **account** (a shop, a company), not
to a person, so it keeps working when staff change. For keys of one user, see [Access tokens](./access-tokens.md);
both keep keys the same way.

```go
store, _ := tokens.NewSQLStore(db, database.Postgres, "platform_api_keys") // a table of its own
keys, err := apikeys.New(apikeys.Config{
	Store: store,
	Scopes: []apikeys.Scope{
		{Key: "products:read", Label: "See products"},
		{Key: "customers:write", Label: "Add customers"},
	},
	Owner:   func(c *context.Context) string { return tenantID(c) },
	Enabled: func(ctx context.Context, owner string) bool { return planHasAPI(ctx, owner) },
})

api := keys.Routes(app.Router, "/api/v1")
api.GET("/products", "products:read", func(c *context.Context) error {
	page, err := apikeys.ReadPage(c) // ?limit= and ?cursor=
	if err != nil {
		return apikeys.Invalid(c, err.Error())
	}
	rows := productsAfter(page.After, page.Fetch()) // ordered by id
	return apikeys.Send(c, page, rows, func(p Product) int64 { return p.ID })
})
```

Create the table with `store.Migrate(ctx)` or a migration of your own.

- **`Owner`** says which account a request is for, usually the tenant of its host. A key of another account gets 401.
- **`Enabled`** is asked on every request, so an account that leaves the plan loses access at once. Its keys work
  again when it comes back.
- **Every route names a scope.** `Routes` puts the check in front of each one. An unknown scope panics at start.
  `""` accepts any key.
- **`Create`** returns the plain key once; only a SHA-256 is stored. `Delete` stops a key at once.
- **Limits:** 120 requests a minute per key (`PerMinute`) and 20 live keys per account (`MaxKeys`). With several
  servers, give `pkg/ratelimit` a shared store.

## What callers see

They send `Authorization: Bearer <key>`. Lists are `{"data": [...], "next_cursor": "812"}`; `next_cursor` is
`null` on the last page. Errors are `{"error": {"code": "...", "message": "..."}}`:

| Status | Code | When |
|---|---|---|
| 401 | `invalid_key` | No key, or a wrong, deleted or expired one, or another account's |
| 403 | `not_in_plan` | `Enabled` said no |
| 403 | `missing_scope` | The key does not have the route's scope |
| 404 | `not_found` | `apikeys.NotFound` |
| 422 | `invalid` | `apikeys.Invalid` |
| 429 | `too_many_requests` | Over the speed limit; `Retry-After` says for how long |

gofilament's `pkg/apikeys` is the screen where an account makes and deletes its keys.
