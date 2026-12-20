# Auth shared layer: signed links, access tokens, impersonation, password confirmation, accounts service

Status: awaiting approval.
Scope: the golaravel repository only. Adoption by gofilament and the other apps is listed at the end and
gets its own design per repository.

## Intent

golaravel has the pieces of a login system (JWT, sessions, TOTP, password reset, email verification), but
the flows around them are written more than once, and a few expected things are missing or wrong:

- `WorkflowController.Logout` only answers "Successfully logged out". It revokes nothing.
- The HMAC link signing inside `EmailVerificationBroker` can't be used for anything else, so five places
  sign links by hand: golaravel itself, `gofilament-saas/saas/links.go`, `gopos/app/site/links.go`,
  `gopos/app/site/signup.go` (the signup guard), and `goplesk/internal/auth` (not a golaravel app).
- There are no revocable, scoped personal access tokens (Laravel Sanctum's job). Apps use API keys and
  validate them themselves.
- Impersonation exists only inside gofilament (`pkg/filament/impersonation.go`, 158 lines), and it is not
  panel-specific.
- There is no "confirm your password again" step before a sensitive action (Laravel's `password.confirm`).
- The decisions behind 2FA, password reset, email verification and login throttling are written twice:
  once as JSON in `WorkflowController` (`pkg/auth/controller.go`) and once as HTML pages in gofilament
  (`pkg/filament/accounts.go`, `registration.go`, `login_throttle.go`). `gopos/app/accountsetup` is a
  third copy of "set your password from a link".

The principle behind the work: each feature lives in one layer. If it belongs to golaravel, it is written in
golaravel and the layers above it use it. gofilament, gofilament-saas, gopos and goplesk-saas are built on
golaravel and should not carry their own copy of anything golaravel can own.

## Goals

- One signing tool for any signed link, which email verification then uses.
- Logout, password change and "log out everywhere" really end JWT logins, when the app opts in to a store.
- Personal access tokens that a user can create, list and revoke, scoped by abilities.
- Impersonation as a golaravel package, with the same rules gofilament has today.
- A password confirmation step for both session and JWT clients.
- One `Accounts` service that owns the decisions of register, login, 2FA, reset and verification. The JSON
  controller becomes a thin adapter over it, and gofilament's pages can become adapters later.
- Every slice is additive and released on its own, so apps adopt one piece at a time.

## Non-goals

- Passkeys / WebAuthn, magic-link login, refresh-token rotation, an OAuth server (`pkg/mcp/oauth` and
  `pkg/auth/oauth` already cover their cases). `signed` makes magic links cheap to add later.
- Impersonating over JWT or personal access tokens. Impersonation is session-only, as in gofilament today.
- Changing gofilament, gofilament-saas, gopos, goplesk-saas or any other app in this work.
- HTML pages and forms. They stay in the layers that own UI.

## Anti-goals (a failure even if it technically works)

- Breaking links already emailed. Existing verification links must keep verifying after the upgrade.
- Making JWT stateful for everyone. Without a store configured, behaviour is exactly today's.
- A third copy of any flow. If the JSON controller grows a feature, that feature lives in `Accounts` first.
- New dependencies. The standard library and what `go.mod` already holds are enough.

## Constraints

- Go, standard library first. SQL stores follow the existing pattern (`auth.SQLResetTokenStore`): a
  `database.Dialect`, `Migrate(ctx)`, a validated table name, SQLite, MySQL and Postgres.
- Every store has an in-memory implementation for tests and single-process apps.
- Secrets at rest are hashes. Plain tokens are shown once.
- gofilament pins golaravel through a `replace` line and other apps pin older versions
  (gofilament-saas v1.33.0, goplesk-saas v1.17.2). Every public change is additive; nothing is removed,
  only deprecated, so a bump is safe.
- Each slice ships as a minor release with a changelog entry and docs.

## Approaches considered

1. **Add the features to `WorkflowController` only.** Fastest, but it makes a third copy next to gofilament's
   and does nothing for the hand-signed links. Rejected: it breaks the principle this work exists for.
2. **Primitives only** (`signed`, tokens, `confirm`, `impersonate`). Lowest risk, each sibling adopts one
   piece. But the flow logic (reset, 2FA, verification, throttling) stays duplicated until someone extracts it.
3. **One `Accounts` service only.** Removes the most code, but it is the largest change, touches existing
   behaviour and has nothing to stand on yet.

**Chosen: primitives first, then the service on top of them, in slices (2 then 3).** Decided with the owner.
Each slice releases on its own, and the later ones are built from the earlier ones.

## Design

Order of slices: 1 `signed`, 2 tokens and revocation, 3 `impersonate`, 4 `confirm`, 5 `Accounts`.

### Slice 1: `pkg/auth/signed`

One tool to sign and verify any link or token string.

- `signed.New(keys ...[]byte)`: the first key signs, all keys verify (key rotation).
- `Sign(purpose, subject string, ttl time.Duration, params url.Values) string` returns a query string.
  `URL(base, purpose, subject, ttl, params)` returns a full URL.
- `Verify(rawURLOrQuery, purpose string) (*Claims, error)`. `Claims` holds `Subject`, `Params`, `Expires`.
  Errors: `ErrBadSignature`, `ErrExpired`, `ErrPurpose`, `ErrMalformed`. Comparison is constant time.
- The signing key for a purpose is derived from the key and the purpose, so a link made for one purpose never
  verifies as another (domain separation, as `TwoFactorChallengeBroker` already does for its challenge tokens).
- `Params` are part of the signed data. Changing or adding a parameter breaks the signature.
- Optional single use: `signed.Options{Used: UsedStore}` where `UsedStore` marks a signature as spent until it
  expires. The default has none; apps that want one-time links pass the memory or cache-backed one.
- `EmailVerificationBroker` is reimplemented on top of `signed`. Its public methods and its URL format
  (`id`, `hash`, `expires`, `signature`) stay. Links created before the upgrade must still verify, so the old
  signature check remains as a legacy path (deprecated, removed no earlier than the next major version).

### Slice 2: tokens and revocation, `pkg/auth/tokens`

Two things, built on one store.

**Revocation of JWTs** (fixes logout). Opt in with `WorkflowConfig.Revocations` and `jwt.RevokedUsing(rev.Check)`.

- `Revocations` store: `RevokeToken(jti, expires)`, `RevokeUserBefore(userID, t)`, `Check(claims) bool`.
- A token is revoked if its `jti` is on the list (kept only until its own expiry) or its `iat` is earlier than
  (`<`) the user's "valid after" time. The second rule is what "log out everywhere" and "password changed" use.
  `iat` has one-second resolution, so a token issued in the same second as the change is not revoked (a known
  one-second window, stated in the docs); a login right after a reset therefore works.
- What a credential change does (reset, password change, 2FA enable or disable): it sets "valid after" to now,
  revokes all of the user's personal access tokens, and ends the user's other sessions
  (`LogoutOtherDevices`). A password *change* by a logged-in caller keeps the caller's own login: the response
  carries a fresh JWT (or the session stays) issued after the cut. A password *reset* keeps nobody logged in.
- If the store errors during `Check`, the token is rejected (fail closed) and the error goes to an `OnError`
  hook (default: `log.Printf`). The additive form is `RevokedUsingErr(func(*JWTClaims) (bool, error))`;
  `RevokedUsing` stays as is.
- Management over HTTP: see "Token routes" below (shipped, optional to mount).
- `WorkflowController.Logout` revokes the current `jti`. Password reset, password change, and enabling or
  disabling 2FA call `RevokeUserBefore`. With no store configured, logout answers as today and the docs say
  plainly that it revokes nothing.
- The check runs on each verified token. An optional short in-process cache is off by default, because a
  cache means a revoked token still works for its duration; the docs state the trade-off.

**Personal access tokens.**

- `tokens.Issuer.Create(userID, name string, abilities []string, expires time.Time) (plain string, Record, error)`.
  The plain token is `<id>|<secret>`; only a SHA-256 of the secret is stored (the secret has 256 bits of
  randomness, so a fast hash is correct here, unlike passwords).
- `Record`: id, user id, name, abilities, last used at, expires at, revoked at, created at.
- `tokens.Guard(store, provider)` is a `GuardFunc` that plugs into `MultiGuard`, reading
  `Authorization: Bearer <id|secret>`. It records "last used" (written at most once a minute per token).
- `tokens.Can(c, "orders:read")` and `tokens.Require("orders:read")` middleware. Ability `*` means all.
  A JWT login is not limited by abilities.
- `Store`: `Create`, `FindByID`, `ListByUser`, `Touch`, `Revoke`, `RevokeAllForUser`, `PruneExpired`. SQL and memory.

### Token routes (part of slice 2)

`tokens.RegisterRoutes(r router.RouteRegistrar, cfg tokens.RouteConfig, prefix ...string)`, optional to mount
(default prefix `/auth`), all behind the caller's guard (JWT or session):

| Route | What it does |
|---|---|
| `GET /tokens` | Lists the caller's tokens (name, abilities, last used, expires; never the secret) |
| `POST /tokens` | Creates a token from `name`, `abilities`, optional `expires_in`; returns the plain token once |
| `DELETE /tokens/:id` | Revokes one of the caller's tokens (404 for anyone else's) |
| `DELETE /tokens` | Revokes all of the caller's tokens; behind `confirm.Require` once slice 4 exists |
| `POST /logout-everywhere` | Sets "valid after" to now, revokes all tokens, ends other sessions; keeps the caller's login with a fresh JWT; behind `confirm.Require` once slice 4 exists |

- `RouteConfig` holds the `Issuer`, `Revocations`, an `AllowedAbilities` list (unknown abilities are rejected with
  422; empty means any) and a cap on tokens per user (default 50).
- A token created through a personal access token cannot create tokens with abilities it lacks.
- Responses use the same JSON shapes and 422 error bag as `WorkflowController`.
- Tests: ownership (cannot list or revoke another user's token), secret shown once, ability validation, and
  the confirm gate once slice 4 lands.

### Slice 3: `pkg/auth/impersonate`

Moved from gofilament, without the panel.

- `impersonate.Manager{Can func(actor, target Authenticatable) bool, OnChange func(actor, target, leaving bool)}`.
  `Can` is required: with it nil nobody can impersonate (same rule as gofilament).
- `Start(c, target)`, `Leave(c)`, `ImpersonatorID(c)`. State is a key in the golaravel session, so it works with
  every session driver and uses `auth.Login` (session id regenerated, CSRF renewed).
- `BlockWhileImpersonating` middleware for routes an impersonator must not use (password, 2FA, email change).
- Rules kept from gofilament: no nested impersonation, no impersonating yourself, if the original account is
  gone then the session ends, and the start and the leave are logged and reported to `OnChange`.
- Starting is a state-changing request: the manager requires POST, and does not offer a GET start. (gofilament
  accepts GET behind a confirm page; that page stays in gofilament.)

### Slice 4: `pkg/auth/confirm`

- Session clients: `confirm.Confirm(c, user, password, checker)` records the time in the session.
  `confirm.Require(window)` middleware answers 423 (JSON) or redirects (if configured) when the last
  confirmation is older than the window (default 15 minutes; Laravel's 3 hours is too long for an API).
- JWT and token clients: `POST /auth/confirm-password` returns a proof made with `signed`, bound to the
  caller's `jti`, valid for the window. The client sends it as `X-Password-Confirmation`. `Require` accepts
  either form.
- `Accounts` uses it for disabling 2FA, changing the password, deleting tokens in bulk and similar.

### Slice 5: `Accounts` service

`auth.Accounts` owns the decisions. It takes callbacks (a superset of today's `WorkflowCallbacks`), the
stores from earlier slices, a `Throttle` and the existing brokers.

- Methods, each returning a typed result and no HTTP: `Register`, `Login` (outcome: authenticated,
  two-factor required with a challenge, throttled with retry-after, unverified), `CompleteTwoFactor`,
  `BeginTwoFactor`, `ConfirmTwoFactor`, `DisableTwoFactor`, `BeginPasswordReset`, `FinishPasswordReset`,
  `SendVerification`, `Verify`, `ChangePassword`.
- `Throttle` is exported and, by default, reproduces today's controller exactly (`pkg/auth/workflow_guard.go`:
  per email plus IP, 5 failures a minute for login, 5 per 5 minutes for 2FA, 3 emails per 15 minutes for reset),
  and the existing globals (`LoginAttempts` and the others) stay the configuration surface. No new 429s appear
  by default. gofilament's behaviour (per-name and a separate per-IP limit, see `login_throttle.go`) is
  available as options, so a panel can drop its copy later. TOTP replay protection (`totpReplay`) moves inside.
- The callback set is a superset of `WorkflowCallbacks`, shaped with gofilament's needs in view (I read
  `pkg/filament/accounts.go`, `registration.go` and `login_throttle.go` for this): users are found by a login
  identifier through `FindByLogin(ctx, identifier)` (email by default, a name for panels), and recovery-code
  and registration hooks are optional. No gofilament code changes.
- Side effects that belong to the decision live here: a successful reset or password change calls
  `RevokeUserBefore`, enabling 2FA does the same for other devices.
- `WorkflowController` is rewritten as an adapter over `Accounts`. Its routes, request and response shapes and
  status codes do not change. The existing controller tests run unchanged and are the proof.
- Moves in this slice, not before: it needs slices 1, 2 and 4.

## Testing

- Each package gets unit tests on the memory store and the same contract tests on SQLite (pure-Go
  `modernc.org/sqlite`, as the other SQL stores do). MySQL and Postgres run in the `integration/` module like
  the existing stores.
- `signed`: tampering with each field, wrong purpose, expiry at the boundary, key rotation, single use.
  A fixture of an old-format verification link proves the legacy path.
- Revocation: logout ends that token and no other; `RevokeUserBefore` ends older tokens and not newer ones.
- Impersonation: the table of rules above, using gofilament's behaviours as the checklist.
- Slice 5: the unchanged `WorkflowController` tests, plus a test per `Accounts` outcome.

## Documentation

Each slice updates `docs/authentication-and-security.md` and adds a page where it needs one
(`docs/signed-urls.md`, `docs/access-tokens.md`), updates `docs/README.md`, and adds an entry under
`## [Unreleased]` in `CHANGELOG.md`. Each page ends with what was not verified.

## Adoption after this work (not part of it)

Each gets its own design and its own bump:

| Repo | What it can drop |
|---|---|
| gofilament | `impersonation.go`, `login_throttle.go`, the 2FA/reset/verify decisions in `accounts.go` and `registration.go` (pages stay) |
| gofilament-saas | `saas/links.go` signing |
| gopos | `site/links.go`, the signup guard's signing, `accountsetup` on top of reset/`signed` |
| goplesk-saas | check for hand-rolled session or link code |

`gofilament-popovers` and `gofilament-colpick` carry old full copies of `pkg/filament`; they are treated as
stale. `goplesk` and `printbridge` do not use golaravel. Version pins differ widely, so each adoption starts
with a golaravel bump.

## Calls made by the designer (not yet challenged)

- Revocation is opt-in and checks the store on every token by default; the cache is optional and off.
- Personal access tokens use a fast SHA-256 of a 256-bit secret, not argon2.
- Confirmation window defaults to 15 minutes.
- Impersonation starts by POST only in golaravel.
- Token "last used" is written at most once a minute per token.
- The old verification signature path stays until the next major version.
- No new Go dependencies.

## Left to the builder

Names of tables and columns (defaults `access_tokens`, `token_revocations`), exact method signatures, the
`UsedStore` implementation details, and the order of work inside a slice.
