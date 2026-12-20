# Auth shared layer Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Build `signed`, `tokens` (revocation, personal access tokens, routes), `impersonate`, `confirm` and an `Accounts` service in golaravel so gofilament and the apps stop carrying their own copies.

**Architecture:** Small packages under `pkg/auth/` composed bottom-up; `WorkflowController` ends as a thin adapter over `auth.Accounts`. Everything is additive. SQL stores follow `auth.SQLResetTokenStore`; every store has a memory twin.

**Tech Stack:** Go standard library, `database.Dialect` (SQLite, MySQL, Postgres), `github.com/mattn/go-sqlite3` in tests as the existing store tests do, existing `ratelimit`, `session`, `router`, `validation`.

**Spec:** `docs/superpowers/specs/2026-12-20-auth-shared-layer-design.md`

## Global Constraints

- Golaravel repo only; no change to gofilament or any app. Nothing public is removed, only deprecated.
- No new Go dependencies.
- Plain tokens and secrets are shown once; only hashes are stored. Access-token secret: 256 random bits, stored as SHA-256.
- Verification links emailed before the upgrade must still verify (legacy path stays until the next major version).
- JWT stays stateless unless a revocation store is configured; with none, behaviour is exactly today's.
- Revocation: token rejected if `jti` is listed or `iat` < (strictly) the user's valid-after time; store error fails closed and goes to an `OnError` hook (default `log.Printf`).
- Confirmation window default 15 minutes; token cap per user default 50; "last used" written at most once a minute per token.
- Impersonation starts by POST only; no nesting, no self, session-only.
- `Accounts` defaults reproduce today's throttling (`LoginAttempts` 5/min per email+IP, `TwoFactorAttempts` 5/5min, `ResetEmails` 3/15min) and today's routes, shapes and status codes.
- Each slice ends with docs (`docs/authentication-and-security.md`, plus `docs/signed-urls.md` or `docs/access-tokens.md`, `docs/README.md`) and an entry under `## [Unreleased]` in `CHANGELOG.md`, each page ending with what was not verified.

## Review Focus

- Verification link with an upper-case or padded email, and one with an extra query parameter added: must fail the signature, not panic.
- Two logouts of the same token, and a token whose `exp` has passed: the second is a no-op, and the revocation row is prunable.
- Password change by a caller using a personal access token: the caller's own token is revoked too (it is a credential), and the response says so instead of silently logging out.
- `DELETE /tokens/:id` for another user's token id: 404, never 403 (no existence leak).
- Impersonating a user whose account was deleted mid-session, and `Leave` when the original admin is gone: the session ends, no loop.

---

## Slice 1: `signed`

### Task 1: signing core

**Files:** Create `pkg/auth/signed/signed.go`, `pkg/auth/signed/signed_test.go`

**Interfaces:**
- Produces:
  - `func New(keys ...[]byte) *Signer` (first key signs, all verify)
  - `type Claims struct{ Subject string; Params url.Values; Expires time.Time }`
  - `func (s *Signer) Sign(purpose, subject string, ttl time.Duration, params url.Values) string` (query string with `s`, `exp`, `sig` plus params)
  - `func (s *Signer) URL(base, purpose, subject string, ttl time.Duration, params url.Values) string`
  - `func (s *Signer) Verify(rawURLOrQuery, purpose string) (*Claims, error)`
  - `var ErrBadSignature, ErrExpired, ErrPurpose, ErrMalformed error`

- [ ] **Step 1: Tests** in `signed_test.go`: `TestRoundTrip`, `TestTamperEachField` (subject, exp, each param, added param, removed param → `ErrBadSignature`), `TestWrongPurpose` (→ `ErrPurpose`; the purpose is not in the URL, so a link for "verify" verified as "unsubscribe" fails the signature check and returns `ErrPurpose`), `TestExpiredAtBoundary` (exp == now ok, exp == now-1s → `ErrExpired`), `TestKeyRotation` (signed with old key verifies after `New(newKey, oldKey)`), `TestMalformed` (empty, missing `sig`, non-numeric `exp` → `ErrMalformed`).
- [ ] **Step 2:** `go test ./pkg/auth/signed/` fails (package missing).
- [ ] **Step 3:** Implement. Per-purpose key = HMAC-SHA256(key, "golaravel:signed:"+purpose); signed data = subject, exp and params sorted by key, joined unambiguously (length-prefixed); compare with `subtle.ConstantTimeCompare`.
- [ ] **Step 4:** tests pass; `go vet ./pkg/auth/signed/`.
- [ ] **Step 5:** Commit `feat(auth): signed links`.

### Task 2: single-use links

**Files:** Modify `signed.go`; Test `signed_test.go`

**Interfaces:**
- Produces: `type UsedStore interface{ Use(sig string, until time.Time) (first bool, err error) }`, `func NewMemoryUsed() *MemoryUsed`, `func (s *Signer) WithUsed(u UsedStore) *Signer`, `var ErrUsed error`.

- [ ] **Step 1:** Test `TestSingleUse`: second `Verify` of the same link → `ErrUsed`; a failed signature does not consume; entries drop after `until`.
- [ ] **Step 2:** fails; **Step 3:** implement (memory store with mutex and sweep on write; `Verify` calls `Use` only after the signature and expiry pass); **Step 4:** passes; **Step 5:** commit.

### Task 3: email verification on `signed`, docs

**Files:** Modify `pkg/auth/workflows.go` (`EmailVerificationBroker`), `pkg/auth/workflows_test.go`; Create `docs/signed-urls.md`; Modify `docs/authentication-and-security.md`, `docs/README.md`, `CHANGELOG.md`

**Interfaces:**
- Consumes: Task 1. Produces: unchanged public methods `GenerateSignedURL(baseURL, id, email string, ttl)` and `VerifySignature(id, email string, expires int64, signature string) bool`; new links use `signed` under purpose `"verify-email"` (keeping `id`, `hash`, `expires`, `signature` parameter names for the URL), old format still accepted.

- [ ] **Step 1:** Add `TestLegacyVerificationLinkStillVerifies` with a fixture URL generated by the current code (commit the fixture string and secret in the test), `TestNewLinkVerifies`, `TestEmailCaseAndPaddingNormalised`, `TestExtraParamRejected`.
- [ ] **Step 2:** run `go test ./pkg/auth/ -run Verification`: new-format tests fail.
- [ ] **Step 3:** Re-implement `GenerateSignedURL`/`VerifySignature` on `signed`; keep `computeSignature` as the deprecated legacy check inside `VerifySignature`.
- [ ] **Step 4:** `go test ./pkg/auth/...` passes, including every existing workflow test untouched.
- [ ] **Step 5:** Write the docs and changelog; commit `feat(auth): signed URLs; email verification uses them`.

---

## Slice 2: revocation, access tokens, routes

### Task 4: revocation store and the JWT hook

**Files:** Create `pkg/auth/tokens/revocation.go`, `revocation_sql.go`, `revocation_test.go`; Modify `pkg/auth/jwt.go`, `pkg/auth/jwt_hardening_test.go`

**Interfaces:**
- Produces in `auth`: `func (m *JWTManager) RevokedUsingErr(fn func(*JWTClaims) (bool, error)) *JWTManager` (error → `ErrTokenRevoked`); `type Revoker interface{ Check(*JWTClaims) (bool, error); RevokeClaims(ctx context.Context, c *JWTClaims) error; RevokeUser(ctx context.Context, userID string) error }`.
- Produces in `tokens`: `type RevocationStore interface{ RevokeToken(ctx, jti string, expires time.Time) error; RevokeUserBefore(ctx, userID string, t time.Time) error; IsRevoked(ctx, jti, userID string, issuedAt time.Time) (bool, error) }`; `func NewMemoryRevocationStore() RevocationStore`; `func NewSQLRevocationStore(db *sql.DB, d database.Dialect, table ...string) (*SQLRevocationStore, error)` with `Migrate(ctx)` and `PruneExpired(ctx)` (default table `token_revocations`); `func NewRevocations(s RevocationStore, onError func(error)) *Revocations` implementing `auth.Revoker` (`RevokeUser` = valid-after now, truncated to seconds).

- [ ] **Step 1: Tests** (one contract function run on memory and SQLite): `TestJTIRevoked`, `TestIssuedBeforeValidAfterRevoked`, `TestIssuedSameSecondNotRevoked`, `TestOtherUserUnaffected`, `TestStoreErrorFailsClosedAndReports`, `TestPruneKeepsLiveRows`; in `jwt_hardening_test.go` `TestRevokedUsingErr`.
- [ ] **Step 2:** fail; **Step 3:** implement; **Step 4:** `go test ./pkg/auth/...` passes; **Step 5:** commit.

### Task 5: logout really revokes

**Files:** Modify `pkg/auth/controller.go` (`WorkflowConfig.Revoker auth.Revoker`, `Logout`), `pkg/auth/controller_test.go` (or the existing workflow test file)

- [ ] **Step 1: Tests:** `TestLogoutRevokesToken` (token works, logout, same token → 401), `TestLogoutWithoutRevokerAsToday` (200, token still works), `TestSecondLogoutIsNoop`.
- [ ] **Step 2–4:** the controller sets `jwt.RevokedUsingErr(cfg.Revoker.Check)` when a revoker is configured; `Logout` calls `RevokeClaims(ctx, auth.Claims(c))` and still answers `{"message": "Successfully logged out."}`.
- [ ] **Step 5:** commit.

### Task 6: access-token store and issuer

**Files:** Create `pkg/auth/tokens/tokens.go`, `tokens_sql.go`, `tokens_test.go`

**Interfaces:**
- Produces: `type Record struct{ ID, UserID, Name string; Abilities []string; LastUsedAt, ExpiresAt, RevokedAt *time.Time; CreatedAt time.Time }`; `type Store interface{ Create(ctx, r Record, secretHash string) error; FindByID(ctx, id string) (Record, string, error); ListByUser(ctx, userID string) ([]Record, error); Touch(ctx, id string, at time.Time) error; Revoke(ctx, userID, id string) (bool, error); RevokeAllForUser(ctx, userID string) error; PruneExpired(ctx) error }`; `NewMemoryStore()`; `NewSQLStore(db, d, table ...string)` (default `access_tokens`, `Migrate`); `func NewIssuer(s Store) *Issuer`; `func (i *Issuer) Create(ctx, userID, name string, abilities []string, expires time.Time) (plain string, Record, error)` (plain is `<id>|<secret>`); `ErrNotFound`.

- [ ] **Step 1: Tests** on both stores: `TestCreateStoresOnlyHash` (secret never appears in any stored column), `TestRevokeOnlyOwn` (other user's id → false), `TestRevokeAllForUser`, `TestPruneExpired`, `TestTouchThrottledToOneMinute`.
- [ ] **Step 2–4:** implement; ids are 16 random hex bytes; **Step 5:** commit.

### Task 7: guard and abilities

**Files:** Create `pkg/auth/tokens/guard.go`, `guard_test.go`

**Interfaces:**
- Produces: `func Guard(s Store, p auth.UserProvider) auth.GuardFunc`; `func Current(c *context.Context) *Record`; `func Can(c *context.Context, ability string) bool` (true for a non-token login; `*` matches all); `func Require(ability string) context.HandlerFunc` (403 JSON `{"message": "..."}`).

- [ ] **Step 1: Tests:** `TestGuardAcceptsValid`, `TestGuardRejectsRevokedExpiredUnknownAndBadSecret` (constant-time compare), `TestGuardInMultiGuardFallsThroughToJWT`, `TestRequireAbility`, `TestWildcard`.
- [ ] **Step 2–5:** implement and commit.

### Task 8: token routes, slice 2 docs

**Files:** Create `pkg/auth/tokens/routes.go`, `routes_test.go`, `docs/access-tokens.md`; Modify `docs/authentication-and-security.md`, `docs/README.md`, `CHANGELOG.md`

**Interfaces:**
- Consumes: Tasks 4–7. Produces: `type RouteConfig struct{ Store Store; Issuer *Issuer; Revoker auth.Revoker; JWT *auth.JWTManager; Sessions *session.Manager; Guard context.HandlerFunc; Confirm context.HandlerFunc; AllowedAbilities []string; MaxPerUser int }` and `func RegisterRoutes(r router.RouteRegistrar, cfg RouteConfig, prefix ...string)` for the five routes in the spec's table (`/tokens`, `/logout-everywhere`; `Confirm`, when set, wraps the two bulk routes).

- [ ] **Step 1: Tests:** `TestListNeverReturnsSecret`, `TestCreateShowsPlainOnce`, `TestUnknownAbility422`, `TestCap50`, `TestRevokeAnotherUsersToken404`, `TestTokenCannotGrantAbilitiesItLacks`, `TestDeleteAllNeedsConfirmWhenSet`, `TestLogoutEverywhereKeepsCallerWithFreshJWT`, `TestLogoutEverywhereEndsOtherSessions`.
- [ ] **Step 2–4:** implement with `validation` 422 bags; the logout-everywhere handler calls `Revoker.RevokeUser`, `Store.RevokeAllForUser`, `Sessions.DestroyUserSessions(userID, currentID)` and issues a JWT after the cut.
- [ ] **Step 5:** docs, changelog, commit.

---

## Slice 3: `impersonate`

### Task 9: package, docs

**Files:** Create `pkg/auth/impersonate/impersonate.go`, `impersonate_test.go`, `docs/impersonation.md`; Modify `docs/README.md`, `CHANGELOG.md`

**Interfaces:**
- Produces: `type Manager struct{ Can func(actor, target auth.Authenticatable) bool; OnChange func(actor, target auth.Authenticatable, leaving bool); Users auth.UserProvider }`; `func (m *Manager) Start(c *context.Context, targetID string) error`; `func (m *Manager) Leave(c *context.Context) error`; `func ImpersonatorID(c *context.Context) string`; `func BlockWhileImpersonating() context.HandlerFunc`; errors `ErrForbidden, ErrNested, ErrSelf, ErrNoSession, ErrNotFound`.

- [ ] **Step 1: Tests**, one per rule (use `pkg/filament/impersonation.go` in `../gofilament` as the checklist): nil `Can` denies everyone, nested, self, target missing, `Leave` when the admin is gone ends the session, `OnChange` called on both start and leave, session id regenerated, `BlockWhileImpersonating` blocks non-GET.
- [ ] **Step 2–4:** implement over `auth.Login` and a session key; **Step 5:** docs and commit.

---

## Slice 4: `confirm`

### Task 10: confirmation for sessions and JWT

**Files:** Create `pkg/auth/confirm/confirm.go`, `confirm_test.go`, `docs/password-confirmation.md`

**Interfaces:**
- Consumes: Task 1. Produces: `type Checker func(user auth.Authenticatable, password string) bool`; `type Config struct{ Window time.Duration; Signer *signed.Signer; RedirectTo string }`; `func Confirm(c *context.Context, user auth.Authenticatable, password string, check Checker) error` (`ErrBadPassword`); `func Require(cfg Config) context.HandlerFunc` (423 JSON, or redirect when `RedirectTo` set); `func RegisterRoute(r router.RouteRegistrar, cfg Config, check Checker, prefix ...string)` for `POST /auth/confirm-password` returning a `signed` proof bound to the caller's `jti` (or the access-token id), header `X-Password-Confirmation`.

- [ ] **Step 1: Tests:** `TestSessionConfirmWithinWindow`, `TestExpiresAfterWindow`, `TestWrongPasswordThrottled`, `TestProofBoundToJti` (another token's proof rejected), `TestProofExpires`.
- [ ] **Step 2–5:** implement, docs, commit.

### Task 11: gate the bulk token routes

**Files:** Modify `pkg/auth/tokens/routes_test.go`; docs `docs/access-tokens.md`

- [ ] **Step 1:** Test `TestBulkRoutesBehindRequire` using `confirm.Require`: 423 before confirmation, 200 after. **Step 2–4:** no code beyond wiring in the test if Task 8 took `Confirm` as middleware; fix gaps found. **Step 5:** commit `docs(auth): confirm gates token bulk routes`.

---

## Slice 5: `Accounts`

### Task 12: `Throttle`

**Files:** Create `pkg/auth/throttle.go`, `throttle_test.go`; Modify `pkg/auth/workflow_guard.go`

**Interfaces:**
- Produces: `type Throttle struct{ ... }`, `func NewThrottle(opts ...ThrottleOption) *Throttle`, `func (t *Throttle) Allow(kind, identifier, ip string) (ok bool, retryAfter time.Duration)`, `func (t *Throttle) Fail(kind, identifier, ip string)`, `func (t *Throttle) Reset(kind, identifier, ip string)`, `func WithIPLimit(max int, window time.Duration) ThrottleOption`. Kinds: `"login"`, `"2fa"`, `"reset"`. Defaults read the existing globals at call time.

- [ ] **Step 1: Tests:** `TestDefaultsMatchControllerLimits` (5th failure allowed, 6th blocked; window from `LoginWindow`), `TestChangingGlobalsChangesLimits`, `TestIPLimitOptIn` (off by default), `TestResetClearsFailures`.
- [ ] **Step 2–4:** implement over `ratelimit.Status` (same key hashing as `throttleKey`); keep the old helpers as thin calls so the existing tests pass. **Step 5:** commit.

### Task 13: `Accounts` login and 2FA

**Files:** Create `pkg/auth/accounts.go`, `accounts_login.go`, `accounts_login_test.go`; Modify `pkg/auth/controller.go` (`WorkflowCallbacks` gains optional `FindByLogin func(ctx, identifier string) (AuthenticatableUser, error)`)

**Interfaces:**
- Produces: `type AccountsConfig struct{ Callbacks WorkflowCallbacks; JWT *JWTManager; TOTP *TOTPManager; Throttle *Throttle; Revoker Revoker; PersonalTokens interface{ RevokeAllForUser(ctx, userID string) error }; Sessions *session.Manager; ResetTokens ResetTokenStore; Signer *signed.Signer; AppName, AppURL string }`; `func NewAccounts(cfg AccountsConfig) *Accounts`; `func (a *Accounts) Login(ctx, identifier, password, ip string) (LoginResult, error)` where `LoginResult{ Outcome LoginOutcome; Token string; Challenge string; RetryAfter time.Duration; User AuthenticatableUser }` and `LoginOutcome` is one of `LoginOK, LoginTwoFactor, LoginThrottled, LoginUnverified, LoginBadCredentials`; `CompleteTwoFactor(ctx, challenge, code, ip string) (LoginResult, error)`; `BeginTwoFactor(ctx, userID string) (secret, uri string, recovery []string, err error)`; `ConfirmTwoFactor(ctx, userID, code string) error`; `DisableTwoFactor(ctx, userID string) error`.

- [ ] **Step 1: Tests**, ported as behaviour assertions of today's controller: one per `LoginOutcome`, 2FA replay of the same TOTP step rejected, recovery code single use, enabling/disabling 2FA calls `Revoker.RevokeUser`.
- [ ] **Step 2–4:** implement by moving the decision code out of `controller.go` (not copying; the controller changes in Task 15). **Step 5:** commit.

### Task 14: `Accounts` reset, verification, password change

**Files:** Create `pkg/auth/accounts_credentials.go`, `accounts_credentials_test.go`

**Interfaces:**
- Produces: `Register(ctx, email, password, name string) (LoginResult, error)`; `BeginPasswordReset(ctx, email, ip string) error` (always nil for unknown emails; throttled by `"reset"`); `FinishPasswordReset(ctx, email, token, newPassword string) error`; `ChangePassword(ctx, userID, current, next string, claims *JWTClaims) (newToken string, err error)`; `SendVerification(ctx, userID string) error`; `Verify(ctx, rawURL string) error`.

- [ ] **Step 1: Tests:** reset ends other sessions and all access tokens and logs nobody in; `ChangePassword` returns a JWT issued after the cut and revokes the old one, also when the caller used an access token (Review Focus); unknown email indistinguishable from known; `Verify` accepts legacy links.
- [ ] **Step 2–5:** implement and commit.

### Task 15: `WorkflowController` becomes the adapter; docs

**Files:** Modify `pkg/auth/controller.go`, `pkg/auth/example_test.go` if present; `docs/authentication-and-security.md`, `CHANGELOG.md`

- [ ] **Step 1:** Run `go test ./pkg/auth/...` now: green baseline (existing controller tests are the proof and must not be edited).
- [ ] **Step 2:** Rewrite each handler body to parse, call `Accounts`, and map `LoginOutcome`/errors to the same JSON and status codes as before. `NewWorkflowController` builds an `Accounts` from `WorkflowConfig` (new optional fields `Revoker`, `Throttle`).
- [ ] **Step 3:** `go test ./pkg/auth/... ./integration/...` passes with no edits to existing tests; `go vet ./...`.
- [ ] **Step 4:** Document `Accounts`, the throttle options and the "revocation is opt-in; without a store logout revokes nothing" warning; run the whole suite with `go test ./...`.
- [ ] **Step 5:** commit `feat(auth): Accounts service; WorkflowController is an adapter`.

## Self-review notes

Coverage: signed (T1–3), revocation and logout (T4–5), tokens, guard, routes (T6–8), impersonate (T9), confirm (T10–11), Accounts and adapter (T12–15). The SQL stores for MySQL and Postgres run in `integration/` by adding the same contract function to `integration/stores_test.go` inside Tasks 4 and 6.
