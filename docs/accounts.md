# Accounts (`auth.Accounts`)

`auth.Accounts` is the account logic of sign-in without any HTTP: login, the two-factor challenge, setting
up and turning off two-factor authentication, registration, password reset, password change and email
verification. You pass plain values and switch on typed outcomes and errors.

## Why it exists

The JSON `WorkflowController` and server-rendered pages (for example gofilament's HTML panels) used to carry
their own copies of this logic, so they throttled differently, revoked differently and drifted apart. Now
there is one implementation. `WorkflowController` is a thin adapter over it (parse request, call `Accounts`,
map the result to JSON), and HTML transports call the same service:

```go
ctrl := auth.NewWorkflowController(cfg)
accounts := ctrl.Accounts() // the service the JSON routes use
jwt := ctrl.JWT()           // the manager that issues and verifies its tokens

// or build one for an HTML transport:
accounts := auth.NewAccounts(auth.AccountsConfig{
    Callbacks:       callbacks,          // same WorkflowCallbacks as the controller
    JWT:             jwt,                // nil: no token, the caller starts a session
    Revoker:         revocations,        // optional: ends older JWTs on a credential change
    PersonalTokens:  personalTokens,     // optional: RevokeAllForUser
    Sessions:        sessionManager,     // optional: DestroyUserSessions
    ChallengeSecret: secret,             // needed without an HMAC JWT manager
})
```

Sharing one `Accounts` (and one `Throttle`) between transports means a guesser cannot get a second budget by
switching from the JSON route to the HTML form.

## API walkthrough

```go
res, err := accounts.Login(ctx, email, password, clientIP)
switch res.Outcome {
case auth.LoginOK:            // res.User, res.Token (when a JWT manager is set)
case auth.LoginTwoFactor:     // res.Challenge: hand it to CompleteTwoFactor
case auth.LoginThrottled:     // res.RetryAfter; err is *ThrottledError or ErrThrottleStore
case auth.LoginBadCredentials: // err is ErrInvalidCredentials
case auth.LoginUnverified:    // only with AccountsConfig.RequireVerifiedEmail
}

res, err = accounts.CompleteTwoFactor(ctx, challenge, code, clientIP) // TOTP code or recovery code

secret, uri, recovery, err := accounts.BeginTwoFactor(ctx, userID)     // ErrTwoFactorAlreadyEnabled when on
err = accounts.ConfirmTwoFactor(ctx, userID, code)                      // or ConfirmTwoFactorWithRecovery
err = accounts.DisableTwoFactor(ctx, userID, password, code, clientIP)  // password OR a current TOTP code

res, err = accounts.Register(ctx, email, password, name)
err = accounts.BeginPasswordReset(ctx, email, clientIP)                 // uniform: unknown address returns nil
err = accounts.FinishPasswordReset(ctx, email, token, newPassword)
token, err := accounts.ChangePassword(ctx, userID, current, next, claims)
err = accounts.SendVerification(ctx, userID)
err = accounts.Verify(ctx, linkOrQuery)
```

Non-success outcomes are also reported as errors, so `errors.Is` works whichever way you branch. Callers
pass the client IP wherever a method takes `ip`; `WorkflowController` passes `c.ClientIP()`.

## Throttle contract

`auth.Throttle` (`NewThrottle(opts...)`, default in `AccountsConfig.Throttle`) owns the limits of the
guessing-prone paths. The defaults reproduce the controller's: `LoginAttempts` 5 per `LoginWindow` (1 minute,
per email and IP), `TwoFactorAttempts` 5 per `TwoFactorWindow` (5 minutes, per user), `ResetEmails` 3 per
`ResetWindow` (15 minutes, per address). They are the same package variables as before; changing them changes
the limits. `WithIPLimit(max, window)` adds a second per-IP cap across identifiers (off by default).

- `Check`/`Allow` decide **and count** the attempt in one atomic store `Hit` before the password or code is
  looked at, so concurrent guesses cannot exceed the limit. A denial carries the whole seconds to wait.
- `Reset` clears the counter after a success (login, 2FA, disable, change password). It is a no-op for
  `"reset"`: every reset-email request counts, so a success cannot lift the cap.
- A rate-limit store failure **denies** the attempt (`ErrThrottleStore`; fail closed). The JSON routes answer
  it with `503`. Before this layer a failing store let guessing through.

## Outcomes and errors

| Result | Meaning | JSON route answer |
|---|---|---|
| `LoginOK` | authenticated | `200` with token and user |
| `LoginTwoFactor` | password right, second factor due | `200 {"two_factor": true, "two_factor_token"}` |
| `LoginThrottled` / `*ThrottledError` | over the limit | `429`, `Retry-After`, `{"error": "Too Many Attempts", "message", "retry_after"}` |
| `ErrThrottleStore` | limiter store down | `503 {"error": "Service Unavailable", "message"}` |
| `ErrInvalidCredentials` | unknown user or wrong password (same result, same time) | `401 {"error": "Unauthorized", "message": "Invalid email or password"}` |
| `ErrEmailUnverified` | right password, unverified email (opt-in) | not used by the routes |
| `ErrInvalidChallenge` | challenge missing, expired, forged, or 2FA turned off since | `401` |
| `ErrInvalidCode` | wrong, replayed or used code | `422` with the field errors the controller always sent |
| `ErrNoPendingTwoFactor` | confirm without a live setup | `422` |
| `ErrTwoFactorAlreadyEnabled` | begin while 2FA is on | `409`: disable with proof first |
| `ErrPasswordResetTokenInvalid` | wrong, unknown, used, expired token, or the user is gone | `422` (one answer for all) |
| `ErrEmailVerificationInvalid` | the link does not prove itself, for any reason | `403` (one answer for all) |
| `*InvalidInputError` (`ErrInvalidInput`) | validation: field and message | `422` |
| `ErrEmailTaken` | registration with a taken address | `422` |
| `ErrRevocationFailed` | the change was applied, ending older credentials failed | `500 {"message": ...}` |
| `ErrLookupNotConfigured`, `ErrCallbackNotConfigured`, `ErrChallengeNotConfigured`, `ErrVerificationNotConfigured` | missing wiring: Accounts refuses rather than pretend | `500` |

## Revocation semantics

After a credential changes (password change or reset, 2FA enabled or disabled) `Accounts` ends the user's
older credentials: JWTs (`Revoker.RevokeUser`), personal access tokens (`PersonalTokens.RevokeAllForUser`)
and sessions (`Sessions.DestroyUserSessions`). Every target is attempted; failures are joined under
`ErrRevocationFailed`. It is told a user id, not the current credential, so **the caller's own credentials
end too**.

`RevokeUser` cuts at whole seconds ("valid after"): a token issued in the **same second** as the cut
survives it. `ChangePassword` therefore also revokes the caller's exact token by its `jti` when it gets the
claims, and `WorkflowController` does the same after confirming or disabling 2FA. A different token of the
same user minted in that second, which is not the caller's, can still work for up to that second. Revocation
is opt-in: with no `Revoker` JWTs stay stateless and revoke nothing.

Revocation is only read where a `JWTManager` was told to check it: call `jwt.RevokedUsingErr(revocations.Check)`
on every manager that verifies tokens (the controller's, `ctrl.JWT()`, already does; see
[Access tokens](./access-tokens.md)), or the revocations written here are never read by your own guards.

Known limitation: an impersonating session (see [Impersonation](./impersonation.md)) is indexed under the
target user's id, so revoking the admin's credentials does not end an in-flight impersonating session.

Recommendation: gate two-factor enable/confirm and token creation with `confirm.Require`
([Password confirmation](./password-confirmation.md)); a stolen JWT could otherwise start them without the
password.

`ErrRevocationFailed` does not undo the change. The controller answers `500` with a message saying so, logs
it, and never answers a quiet `200`.

## The transport must reissue

Because the caller's own credentials end, the transport must give them a new one, or they are logged out by
their own action:

- Bearer callers: `ChangePassword` returns a fresh JWT. After `ConfirmTwoFactor` and `DisableTwoFactor` the
  transport issues one with the JWT manager. `WorkflowController` puts it in the answer as `"token"`.
- Session callers (a session guard in front of the handler): after `DestroyUserSessions` the transport calls
  `auth.Login(c, user)` to start a **new** session. The controller does this and sets no `"token"`.
- A caller on a personal access token passes no JWT claims; that token is revoked and **no JWT is minted**
  for it (a token limited to some abilities must not become a full login). The answer carries only
  `"access_token_revoked": true`; the caller logs in again.

## What runs in process memory

Three pieces of state live in the memory of one process:

- The TOTP replay map (a code is accepted once per time step).
- The per-user lock around redeeming a recovery code, and the per-email lock around a reset.
- The pending two-factor setup between `BeginTwoFactor` and `ConfirmTwoFactor` (15 minutes), including the
  plain recovery codes shown at begin.

With **several instances** this means: a begin and its confirm must hit the same instance (or use sticky
routing); a TOTP code can be replayed once on another instance; and two instances can race on a reset token
or a recovery code. For multi-instance deployments make the stores do the arbitration: use a
`ResetTokenStore` whose `Delete` is atomic (single point of truth for consuming a reset token), and make
`UpdateRecoveryCodes` a compare-and-swap on the stored codes so one code cannot be consumed twice. Use a
shared rate-limit store (Redis) so the throttle holds across instances.

## Behaviour differences from the old controller

The JSON routes, bodies and status codes are unchanged for legitimate flows. Deliberate differences:

- A rate-limit store failure answers `503` (fail closed) instead of letting the attempt through.
- Every attempt is counted before it is checked, and a successful login resets the login counter.
- `POST /auth/two-factor/enable` while 2FA is on answers `409`; disable it with proof first.
- The reset finish answers the same `422` for a wrong token, an unknown address and a vanished user (it used
  to answer `404 User not found` for the last, which revealed who has an account).
- `GET /auth/verify-email`: every invalid link is one `403`. Unknown extra parameters (`utm_*`, click
  tracking) are ignored (the signature covers `id`, `hash` and `expires`), but a repeated or missing one of the
  four known parameters, or a link for a user who changed address, does not verify. A missing
  `MarkEmailVerified` callback or its error is a `500` (it used to be ignored). An `AppURL` with a query keeps
  it and the path is appended to the URL's path. An empty `SecretKey` cannot sign links: the verification
  mail request answers `500` (`ErrVerificationNotConfigured`).
- Clients must adopt the `token` returned by 2FA confirm/disable and change-password (older tokens are
  revoked when a Revoker or access tokens are configured).
- The challenge endpoint answers `401 "Two-factor challenge token expired or invalid"` also when the user is
  gone or 2FA was turned off since. The `code` field falls back to a recovery code (trimmed), and the 2FA
  counter resets on success.
- Enable needs `FindByID` (`500` without it). Disable refuses a code proof when the stored secret is empty
  (only the password can prove it then).
- Missing callbacks now answer `500` where they used to pretend success: `CreateUser` (register),
  `UpdatePassword` (reset), `EnableTwoFactor` (confirm), `DisableTwoFactor`, `MarkEmailVerified`, and
  `FindByID`/`FindByEmail`. Forgot-password with neither `FindByEmail` nor `FindByLogin` is a `500` (it used
  to mail any address).
- When revoking fails during 2FA confirm, the `500` body includes `recovery_codes`: 2FA is already on and
  they are the only copy.
- Confirming 2FA uses the secret `enable` issued (kept by `Accounts`); the `secret` field of the request is
  still required but ignored. A client that generated its own secret is refused.
- Recovery codes shown at enable are the ones stored and shown again at confirm (it used to generate a new
  set at confirm).
- Missing callbacks (`CreateUser`, `UpdatePassword`, `EnableTwoFactor`, `MarkEmailVerified`) are a `500`,
  not a pretend success.
- New route `POST /auth/change-password` (`current_password`, `password`).
- `WorkflowCallbacks.FindByLogin`, when set, is used by login.

## What was not verified

- MySQL and Postgres SQL stores (reset tokens, revocations, personal access tokens) were never executed; only
  SQLite was.
- gofilament, gopos, gofilament-saas and goplesk-saas were not migrated to `Accounts` or re-tested.
- The cookie session driver was not tested (it cannot list a user's sessions, so
  `DestroyUserSessions` is skipped for it and other devices keep their cookies).
- The Redis rate-limit store's atomicity was not exercised; only the in-memory store was.
- Multi-instance behaviour of the replay map, locks and pending setups is documented, not tested.
