# Access tokens and revocation (`pkg/auth/tokens`)

Two things for APIs: **revoking JWTs** (logout that really logs out) and **personal access tokens** (long-lived
tokens a user creates for scripts and integrations, with abilities). Both are optional; with nothing configured,
JWTs stay stateless exactly as before.

## Revoking JWTs

```go
revStore := tokens.NewMemoryRevocationStore() // or tokens.NewSQLRevocationStore(db, database.Postgres) + Migrate
revocations := tokens.NewRevocations(revStore, nil) // nil: store failures go to log.Printf

ctrl := auth.NewWorkflowController(auth.WorkflowConfig{
    SecretKey: secret,
    Revoker:   revocations, // Logout now revokes the caller's token
    // ...
})
```

- A verified JWT is rejected when its `jti` is listed or its `iat` is earlier than the user's "valid after"
  time. If the store errors, the token is rejected (fail closed) and the error goes to the `onError` hook.
- `WorkflowController.Logout` revokes the caller's `jti` until its own expiry. Without a `Revoker` it only
  answers the message and revokes nothing (as before). A failed revoke answers 500, never "logged out".
- **Every `JWTManager` that verifies tokens must call `RevokedUsingErr(revocations.Check)`.** The controller
  does it for its own manager (`ctrl.JWT()` returns it). A manager you build yourself for `auth.BearerGuardFunc`,
  `RouteConfig.JWT` or `BearerGuard` does not, so revocations would be written but never read by that guard:

  ```go
  jwt := auth.NewJWTManager(secret, 24*time.Hour)
  jwt.RevokedUsingErr(revocations.Check) // without this the guards below accept revoked tokens
  guard := auth.BearerGuardFunc(jwt, users) // or tokens.RouteConfig{JWT: jwt, ...}
  // or reuse the controller's: jwt := ctrl.JWT()
  ```
- `JWTManager.RevokedUsingErr(fn)` is the lower-level hook (`RevokedUsing` stays as it is).
- Call `PruneExpired` on the store now and then (a scheduled job) to delete rows whose token has expired.
- **Granularity:** "valid after" is whole seconds and the check is strict, so a token issued in the **same
  second** as the cut survives it. That is also why the fresh JWT from logout-everywhere (below) is valid.

## Personal access tokens

```go
store := tokens.NewMemoryStore() // or tokens.NewSQLStore(db, database.Postgres) + Migrate
issuer := tokens.NewIssuer(store)

plain, rec, err := issuer.Create(ctx, "42", "deploy script", []string{"orders:read"}, time.Time{})
// plain is "<id>|<secret>": show it to the user once. Only SHA-256(secret) is stored.
```

Use `tokens.Guard` next to your other guards. It reads `Authorization: Bearer <id>|<secret>`; a header of
any other shape (a JWT, say) is skipped and the next guard runs:

```go
api := app.Group("/api", auth.MultiGuard(
    tokens.Guard(store, users),
    auth.BearerGuardFunc(jwt, users),
    auth.SessionGuardFunc(users),
))
api.GET("/orders", tokens.Require("orders:read"), listOrders)
```

- Every failure (unknown id, wrong secret, revoked, expired, missing user) is the same `ErrInvalidToken`, and an
  unknown id costs the same work as a wrong secret. A store or user-lookup error other than "not found" is
  logged (never with the id or secret) and still answers as an invalid token.
- "Last used" is written at most once a minute per token.
- **Abilities:** a string list. `*` means all. `tokens.Can(c, "orders:read")` and `tokens.Require(...)`
  limit access tokens only; a JWT or session login is not limited by abilities. `tokens.Current(c)` returns the
  token record (nil for other logins).

## Routes

```go
tokens.RegisterRoutes(app.Router, tokens.RouteConfig{
    Store:            store,
    Issuer:           issuer,
    Revoker:          revocations,
    JWT:              jwt,
    Sessions:         sessionManager, // optional
    Guard:            auth.MultiGuard(tokens.Guard(store, users), auth.BearerGuardFunc(jwt, users), auth.SessionGuardFunc(users)),
    Confirm:          confirm.Require(confirmCfg), // optional: gates the two bulk routes
    AllowedAbilities: []string{"orders:read", "orders:write"}, // empty: any ability
    MaxPerUser:       50,
}) // default prefix /auth; pass another as the last argument
```

To gate the bulk routes with password confirmation (see `docs/password-confirmation.md`), bind proofs to the access-token record id:

```go
confirmCfg := confirm.Config{
    Signer: signed.New(key),
    Guard:  guard, // same guard as above; authenticates POST /auth/confirm-password
    Binding: func(c *context.Context) string {
        if t := tokens.Current(c); t != nil {
            return t.ID // tokens.Record.ID
        }
        if cl := auth.Claims(c); cl != nil {
            return cl.Jti // JWT caller
        }
        return "" // session caller: only the session stamp counts
    },
}
confirm.RegisterRoute(app.Router, confirmCfg, checker)
```

Unconfirmed, `DELETE /auth/tokens` and `POST /auth/logout-everywhere` answer `423` and change nothing. A session caller confirms with `confirm.Confirm`; an access-token caller (which needs `*` for these routes) posts its password to `/auth/confirm-password` and sends the proof as `X-Password-Confirmation`. A proof is valid for the token that earned it only.

| Route | What it does |
|---|---|
| `GET /auth/tokens` | Lists the caller's tokens: id, name, abilities, last used, expires, created. Never the secret or its hash. Revoked tokens are left out. |
| `POST /auth/tokens` | Body `name` (required, 255 max), `abilities`, optional `expires_in` in seconds (positive, at most 10 years; omitted means never). Answers 201 with `token`, the plain token, once. |
| `DELETE /auth/tokens/:id` | Revokes one of the caller's tokens. 404 for another user's token, identical to an unknown id. |
| `DELETE /auth/tokens` | Revokes all of the caller's tokens (behind `Confirm` when set). |
| `POST /auth/logout-everywhere` | See below (behind `Confirm` when set). |

All routes sit behind `Guard`; `RegisterRoutes` panics if `Store`, `Issuer` or `Guard` is missing.
Validation failures use the same 422 error bag as the workflow controller; an unknown ability, a missing
name and a token cap hit are 422, a store failure is a generic 500 JSON message (the cause is logged).

- **The cap** (`MaxPerUser`, default 50) counts only live tokens: revoked and expired ones do not count, so a
  user who revoked many tokens can still create new ones. The count and the create are separate steps, so
  concurrent requests can overshoot the cap by a few tokens. That is accepted.
- **No escalation.** A request authenticated by an access token is limited in three ways: (1) it may only
  create tokens whose abilities are a subset of its own (a `*` token may grant anything), otherwise 403;
  (2) a token it creates cannot outlive it: with `expires_in` omitted the new token expires when the creating
  token does, and an explicit `expires_in` past that moment is a 422 on `expires_in` (a never-expiring token
  can mint never-expiring tokens); (3) `DELETE /tokens` and `POST /logout-everywhere` need a non-token login
  (session or JWT) or a token holding `*`, any other token gets 403 and nothing changes. Listing, creating
  (under rules 1 and 2) and revoking single tokens of its own user work for any token. Session and JWT callers
  are not limited. Names are trimmed and repeated abilities are dropped.

### Logout everywhere

`POST /auth/logout-everywhere` first ends the user's other sessions (`Sessions.DestroyUserSessions`, keeping
the current session when the request has one; a JWT caller has none, so all sessions end), then calls
`Revoker.RevokeUser` (every JWT issued before now) and revokes all of the user's access tokens. Then:

- **JWT caller:** the response carries a fresh `token`, issued after the cut.
- **Session caller:** the current session stays.
- **Access-token caller:** the token itself is revoked too, and the response says
  `"revoked_current_token": true`; there is no fresh token.

Any store failure is a 500 JSON message, never a success body. Sessions run first, so a session failure
changes nothing; a later failure can leave earlier steps done. A session driver that cannot end sessions by
user (the cookie driver, `session.ErrUserSessionsUnsupported`) is skipped, as `auth.Accounts` does, and the
rest is still revoked. **One-second window:** an old JWT issued in the same wall-clock second as the cut survives it, because "valid after" is whole seconds and the comparison is strict. The fresh token returned to a JWT caller is valid for the same reason.

## Security notes

- The secret is 256 random bits; a fast hash is right for it (unlike passwords). The plain token exists only
  in the creation response. Treat it like a password: send it over TLS only, keep it out of logs and URLs.
- Give tokens the fewest abilities they need and an expiry where you can. Revoke on suspicion.
- Protect `DELETE /tokens` and `/logout-everywhere` with a password-confirmation middleware via `Confirm`.
- Another user's token id answers 404, never 403, so ids cannot be probed.
- With several instances use the SQL stores; the memory stores are per process and lost on restart.

## What was not verified

- MySQL and Postgres were not executed for the SQL stores (SQLite only, in this repository's tests).
- gofilament and the apps were not re-tested against these packages.
- The bulk routes are tested with the real `confirm.Require` and `confirm.RegisterRoute` (memory stores, in process); a multi-instance deployment needs a shared `ratelimit` store for the confirmation throttle.
