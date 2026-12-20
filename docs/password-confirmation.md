# Password confirmation

`pkg/auth/confirm` asks a signed-in user for their password again before a sensitive action (change email, delete account, create a token). It works for sessions and for JWT or access-token clients.

## Session flow

```go
cfg := confirm.Config{Window: 15 * time.Minute, RedirectTo: "/confirm-password"}

// POST /confirm-password
func(c *context.Context) error {
    err := confirm.Confirm(c, auth.User(c), password, checker)
    // ErrBadPassword -> 422, ErrThrottled -> 429
}

r.Post("/account/delete", confirm.Require(cfg), deleteAccount)
```

`Confirm` verifies the password with your `Checker` and stamps the time (and the user id) in the session. `Require` passes while the stamp is younger than `Window` (default 15 minutes). Otherwise it answers `423` with `{"message": "Password confirmation required."}`, or, when `RedirectTo` is set and the client accepts HTML, redirects with `303`.

## Token flow (JWT)

```go
cfg := confirm.Config{Signer: signed.New(key), Guard: jwtGuard}
confirm.RegisterRoute(r, cfg, checker) // POST /auth/confirm-password
```

The route must sit behind your guard, so you pass it as `Config.Guard`; registration panics without a Guard or a Signer. Send `{"password": "..."}`. The answer is `{"confirmation": "<proof>", "expires_in": 900}`. The proof is shown once. The client sends it as the header `X-Password-Confirmation`, and `Require` accepts it only if it is unexpired, correctly signed (purpose `password-confirm`) and bound to the id that `Binding(c)` returns for that request. A proof made for another token is rejected. An empty binding never matches a proof.

## Binding for access tokens

`confirm` does not import `tokens`. The default `Binding` is the JWT `jti`. Apps using personal access tokens bind to the token record id:

```go
cfg.Binding = func(c *context.Context) string {
    if t := tokens.Current(c); t != nil {
        return t.ID
    }
    if cl := auth.Claims(c); cl != nil {
        return cl.Jti // JWT caller; without this a JWT caller always gets ""
    }
    return ""
}
```

When `Binding` returns `""` (a session caller) only the session stamp counts.

## Gate the escalation routes

A stolen JWT can start two-factor setup (`two-factor/enable`, `confirm`) or mint access tokens
(`POST /auth/tokens`) without the password. Apps should put `confirm.Require` in front of those routes (for
`WorkflowController` mount them behind your own group, as for `tokens.RouteConfig.Confirm`).

## Wiring rules

- `Require` must sit behind your auth guard. A request with no authenticated user is never treated as confirmed: it gets `423`, not `401`.
- `Binding` must be unique per credential. The user id is also mixed into the signed subject, so a proof cannot move between users even if a binding were shared.
- Flush the session on logout so a stamp does not outlive the sign-in.

## Brute-force limits

Attempts, in `Confirm` and on the route, count per user id against `auth.LoginAttempts` per `auth.LoginWindow` (5 per minute by default, the same variables as login). Over the limit `Confirm` returns `ErrThrottled` even for the right password, and the route answers `429` with `Retry-After`. Every attempt is recorded first through the store's atomic `Hit`, and the decision comes from that result, so parallel guesses cannot exceed the limit. If the store fails, the attempt is denied without checking the password (`ErrUnavailable`; the route answers `503`). Every attempt counts toward the limit until a correct password resets the counter. The counter lives in the configured `ratelimit` store, so use a shared store across instances. The password is never logged or echoed.

## What was not verified

- Only the in-process memory rate-limit store was exercised; a shared store (Redis) was not.
- The `tokens.Current` binding example is documentation only; it is not compiled in a test.
- `Confirm` stamps with `time.Now`; `Config.Now` affects `Require` and the route only, so a fake clock must start near real time.
- No end-to-end run through the real router and a real guard.
