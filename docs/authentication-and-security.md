# Authentication & Security 🔒 (PRD §4.1)

GoLaravel includes pluggable multi-guard authentication (JWT Bearer tokens, HTTP-only Session cookies, and API Keys), modern cryptographic hashing (Argon2id and Bcrypt), authorization Gates & Policies, RFC 6238 TOTP two-factor authentication (2FA), turnkey auth workflows, and production security middlewares.

---

## 1. Password Hashing (`pkg/hash`)

GoLaravel supports both **Argon2id** and **Bcrypt** with automatic algorithm detection and constant-time verification:

```go
import "github.com/golaravel/golaravel/pkg/hash"

// Hash a password (defaults to Bcrypt with cost 10)
hashed, err := hash.Make("secretPassword123")

// Hash with Argon2id
argonHashed, err := hash.Argon2Make("secretPassword123")

// Verify password against either Bcrypt or Argon2id automatically:
valid := hash.Check("secretPassword123", hashed) // true
```

---

## 2. Multi-Guard Authentication (`pkg/auth`)

GoLaravel supports multiple pluggable authentication strategies that can be used standalone or chained via `MultiGuard`:

| Guard | Transport | Ideal For |
|---|---|---|
| `BearerGuard(jwt)` | `Authorization: Bearer <jwt>` | Flutter (Mobile, Desktop, Web) and Mobile APIs |
| `SessionGuard(provider, opts)` | Session cookie (`session.StartSession`) | Server-rendered sites with login forms (see below) |
| `CookieGuard(jwt, "session_name")` | HTTP-only Cookie | Server-rendered web apps & Micro-SSRs |
| `APIKeyGuard(validator, "X-API-Key")` | Header `X-API-Key` or `Authorization: ApiKey <key>` | Machine-to-machine & Developer APIs |
| `MultiGuard(guards...)` | Evaluates guards in fallback sequence | Unified endpoints supporting Mobile, Web, and CLI |

### MultiGuard Example:
```go
authMiddleware := auth.MultiGuard(
    auth.BearerGuardFunc(jwtManager),
    auth.CookieGuardFunc(jwtManager, "app_session"),
    auth.APIKeyGuardFunc(func(key string) (auth.Authenticatable, error) {
        return client.ApiKey.Query().Where(apikey.KeyEQ(key)).Only(ctx)
    }),
)

api := app.Group("/api", authMiddleware)
```

---

## 3. RFC 6238 TOTP Two-Factor Authentication (2FA)

GoLaravel includes a full RFC 6238 compliant TOTP engine compatible with Google Authenticator, Microsoft Authenticator, 1Password, and Authy.

### Setup and Code Verification:
```go
import "github.com/golaravel/golaravel/pkg/auth"

totp := auth.NewTOTPManager(auth.TOTPOptions{
    Issuer: "MyGoLaravelApp",
    Digits: 6,
    Period: 30 * time.Second,
    SkewWindow: 1, // Allows ±30s clock drift
})

// 1. Generate Base32 Secret Key
secret, _ := totp.GenerateSecret() // e.g. "JBSWY3DPEHPK3PXP"

// 2. Generate QR Code Provisioning URI
uri := totp.ProvisioningURI("alice@example.com", secret)
// Returns: otpauth://totp/MyGoLaravelApp:alice@example.com?secret=...&issuer=MyGoLaravelApp

// 3. Verify 6-digit TOTP code
valid := totp.VerifyCode(secret, "123456")

// 4. Generate Single-Use Emergency Recovery Codes
plainCodes, hashedCodes, err := totp.GenerateRecoveryCodes(8)

// 5. Verify and consume a recovery code (single-use guarantee)
ok, remainingHashedCodes := totp.VerifyRecoveryCode("a1b2c-3d4e5", hashedCodes)
```

---

## 4. Turnkey Auth Workflows & Controller

GoLaravel provides pre-packaged authentication endpoints out of the box (Login, Registration, TOTP 2FA challenge, Password Resets, Email Verification, and 2FA management):

### Scaffolding with Artisan:
```bash
artisan make:auth
```
This scaffolds `app/handlers/auth_workflow_controller.go` connected to your database.

### Mounting Workflow Endpoints:
```go
ctrl := auth.NewWorkflowController(auth.WorkflowConfig{
    SecretKey: "your-32-byte-secret-key-goes-here",
    AppName:   "GoLaravel SaaS",
    AppURL:    "http://localhost:8080",
    Callbacks: auth.WorkflowCallbacks{
        FindByEmail: func(ctx context.Context, email string) (auth.AuthenticatableUser, error) {
            return client.User.Query().Where(user.EmailEQ(email)).Only(ctx)
        },
        FindByID: func(ctx context.Context, id string) (auth.AuthenticatableUser, error) {
            return client.User.Get(ctx, parseID(id))
        },
        CreateUser: func(ctx context.Context, email, pwdHash, name string) (auth.AuthenticatableUser, error) {
            return client.User.Create().SetEmail(email).SetPassword(pwdHash).SetName(name).Save(ctx)
        },
        UpdatePassword: func(ctx context.Context, id, newPwdHash string) error {
            return client.User.UpdateOneID(parseID(id)).SetPassword(newPwdHash).Exec(ctx)
        },
        EnableTwoFactor: func(ctx context.Context, id, secret string, recoveryCodes []string) error {
            return client.User.UpdateOneID(parseID(id)).
                SetTwoFactorSecret(secret).
                SetTwoFactorRecoveryCodes(strings.Join(recoveryCodes, ",")).
                Exec(ctx)
        },
    },
})

// Mount all pre-packaged endpoints:
ctrl.RegisterRoutes(app.Router, "/auth")
```

### Endpoints Generated:
| Endpoint | Method | Description |
|---|---|---|
| `/auth/register` | `POST` | Registers a new user and returns JWT token |
| `/auth/login` | `POST` | Validates credentials; returns `two_factor: true` & challenge token if 2FA enabled |
| `/auth/two-factor-challenge`| `POST` | Verifies TOTP code or Recovery Code; issues final JWT token |
| `/auth/two-factor/enable` | `POST` | Generates 2FA secret, QR code URI, and recovery codes; `409` when 2FA is already on (disable it first) |
| `/auth/two-factor/confirm`| `POST` | Confirms code and activates 2FA; ends older tokens and sessions and answers a fresh `token` |
| `/auth/two-factor/disable`| `POST` | Disables 2FA given the password or a current code (`password` / `code`); answers a fresh `token` |
| `/auth/change-password` | `POST` | `current_password` and `password`; ends older tokens and sessions, answers a fresh `token` |
| `/auth/forgot-password` | `POST` | Generates reset token and dispatches reset notification |
| `/auth/reset-password` | `POST` | Validates reset token and updates password |
| `/auth/verify-email` | `GET` | Validates HMAC signature and marks email as verified |
| `/auth/logout` | `POST` | Answers the logout message; with `WorkflowConfig.Revoker` set it also revokes the caller's JWT (a failed revoke is a 500). Without one it revokes nothing. |

These routes are a thin adapter over [`auth.Accounts`](./accounts.md), the service that owns login, two-factor,
reset, change password and verification, so HTML transports can share it. Behaviour to know:

- A rate-limit store failure **fails closed**: login, the 2FA challenge, disable and the reset request answer
  `503` instead of letting the attempt through. Throttled requests keep the `429` body and `Retry-After`.
  A successful login resets the login counter.
- `POST /auth/two-factor/enable` answers `409` while 2FA is on (before, it issued a new secret). Disable with
  the password or a current code first.
- Resetting a password answers one `422` for a wrong token, an unknown address and a vanished user.
- Changing the password, or enabling or disabling 2FA, ends the user's older tokens and sessions, the
  caller's own included; the answer carries a fresh token (session callers get a new session). If ending
  them fails, the change stands and the answer is a `500` with a message, never a quiet `200`.

To make JWTs revocable, add personal access tokens and mount token routes, see [Access tokens](./access-tokens.md).

For admins signing in as another user on a session, see [Impersonation](./impersonation.md).

To ask for the password again before sensitive actions, see [Password confirmation](./password-confirmation.md).

---

## 5. Authorization Gates & Policies

Define fine-grained permission checks using Gates:

```go
// Define a gate
auth.Define("edit-invoice", func(user auth.Authenticatable, args ...any) bool {
	if len(args) == 0 {
		return false
	}
	inv := args[0].(*app.Invoice)
	return inv.OwnerID == user.GetAuthIdentifier()
})

// Check permission inside a handler:
func UpdateInvoice(c *golaravel.Context) error {
	user := auth.User(c)
	if auth.Denies("edit-invoice", user, currentInvoice) {
		return c.String(403, "Forbidden")
	}
	// ...
}
```

Generate a policy using Artisan:
```bash
artisan make:policy InvoicePolicy
```

---

## 6. Built-in Security Middlewares

```go
import "github.com/golaravel/golaravel/pkg/middleware"

// Global recovery from panics (prevents crashes, logs stack trace, returns 500)
app.Use(middleware.Recovery())

// Secure HTTP Headers (HSTS, X-Content-Type-Options: nosniff, X-Frame-Options)
app.Use(middleware.SecureHeaders())

// Cross-Origin Resource Sharing (CORS)
app.Use(middleware.CORS(middleware.DefaultCORS()))

// Double Submit Cookie CSRF verification
app.Use(middleware.CSRF())

// Sliding-window rate limiting per client IP (60 requests/minute)
app.Use(ratelimit.ThrottleMax(60, time.Minute)) // see docs/rate-limiting-and-throttling.md
```

## Session login for server-rendered sites

For HTML sites with a login form, keep the login in the session (like Laravel's `web` guard)
instead of issuing a JWT. `auth.Login` regenerates the session id (the old one is deleted, so
session fixation can't work), stores the user id and renews the CSRF token. `auth.Logout`
flushes and deletes the session and issues a new CSRF token. `auth.SessionGuard` loads the
user through your `UserProvider`, so `auth.User(c)` works with cookies.

```go
mgr := session.NewManager(session.Config{Driver: drv, SecretKey: os.Getenv("APP_KEY")})
users := auth.UserProviderFunc(func(id string) (auth.Authenticatable, error) {
    return client.User.Get(ctx, mustAtoi(id))
})

web := app.Group("/", session.StartSession(mgr), session.VerifyCSRFToken())
web.POST("/login", func(c *context.Context) error {
    u, err := findAndCheckPassword(c) // your credential check (hash.Check)
    if err != nil {
        return c.Redirect(http.StatusSeeOther, "/login?error=1")
    }
    if err := auth.Login(c, u); err != nil {
        return err
    }
    return c.Redirect(http.StatusSeeOther, "/dashboard")
})
web.POST("/logout", func(c *context.Context) error {
    _ = auth.Logout(c)
    return c.Redirect(http.StatusSeeOther, "/login")
})

admin := web.Group("/dashboard", auth.SessionGuard(users, auth.SessionGuardOptions{RedirectTo: "/login"}))
```

Without `RedirectTo` the guard answers `401` JSON. `auth.SessionGuardFunc(users)` plugs into
`MultiGuard`. A user the provider no longer finds is logged out.

**Log out other devices.** `auth.LogoutOtherDevices(c)` ends every other session of the
logged-in user, for example after a password change. `mgr.DestroyUserSessions(userID)` ends all
of them (for example when an admin disables an account). This works with the memory, file, SQL
and Redis drivers; the cookie driver returns `session.ErrUserSessionsUnsupported`, because those
sessions live only in the browser.

## Password reset tokens across restarts and instances

By default, password reset tokens are kept in memory. A restart, or a second instance, breaks
any reset that's still pending. Store them in a shared cache instead:

```go
store := cache.NewRedisStore(rc) // or cache.NewSQLStore(...)
ctrl := auth.NewWorkflowController(auth.WorkflowConfig{
    SecretKey:   os.Getenv("APP_KEY"),
    ResetTokens: auth.CacheResetTokenStore(store),
})
// Or directly:
broker := auth.NewPasswordResetBrokerWithStore(auth.CacheResetTokenStore(store), time.Hour)
```

Only a hash of each token is stored, and cache keys use a hash of the email address.

Or keep them in a table, like Laravel's `password_reset_tokens` (SQLite, including the pure-Go
`modernc.org/sqlite`, MySQL or Postgres). The table stores the email and the token hash:

```go
resets, err := auth.NewSQLResetTokenStore(db, database.SQLite) // table "password_reset_tokens"
if err := resets.Migrate(ctx); err != nil { ... }
ctrl := auth.NewWorkflowController(auth.WorkflowConfig{SecretKey: key, ResetTokens: resets})
// Optionally, from the scheduler: resets.PruneExpired(ctx)
```

To use your own storage, implement `auth.ResetTokenStore`.

## JWT with public/private keys (RS256, ES256, EdDSA)

`auth.NewJWTManager(secret, ttl)` signs with a shared secret (HS256), so every service that checks
tokens can also mint them. Sign with a private key instead, so other services only need the public
key:

```go
priv, _ := auth.ParsePrivateKeyPEM(pemBytes)               // RSA (2048+), P-256 ECDSA or Ed25519
jwt, err := auth.NewJWTManagerWithKey(priv, "2026-06", 24*time.Hour) // "2026-06" = key id (kid)
jwt.Issuer("auth.example.com").Audience("api")

// Publish the public keys for other services:
app.GET("/.well-known/jwks.json", func(c *context.Context) error {
    keys, _ := jwt.JWKS()
    c.SetHeader("Content-Type", "application/json")
    return c.String(200, "%s", keys)
})
```

On a service that only verifies tokens:

```go
verifier, err := auth.NewJWTVerifierFromJWKS(jwksBytes) // or auth.NewJWTVerifier(publicKey, "2026-06")
verifier.Issuer("auth.example.com").Audience("api")
claims, err := verifier.VerifyToken(token) // GenerateToken returns ErrNoSigningKey here
```

Things to know:

- **Choosing the algorithm:** it follows the key type: RSA → RS256, P-256 → ES256, Ed25519 → EdDSA.
  RSA keys smaller than 2048 bits and other elliptic curves are refused.
- **The token never chooses the algorithm.** A key-based manager rejects HS256 tokens (which blocks
  the classic attack of using the public key as an HMAC secret), and a secret manager rejects
  key-signed tokens.
- **Rotation:** sign with the new key and keep accepting the old one with
  `jwt.AcceptKey(oldPublicKey, "2026-01")` until its tokens expire. Tokens carry their key id
  (`kid`), and a token is only checked against the key it names. `JWKS()` lists every accepted key.
- The ES256 signature format is checked against the example in RFC 7515, so tokens work with other
  JWT libraries.

## Verification codes and links (`pkg/auth/verify`)

One broker proves that someone controls an email address, a phone number or an installed app, whatever
flow needs it. The **purpose** tells the flows apart:

- `VerifyContact`: checks the address on an account.
- `SignIn`: passwordless sign-in.
- `ResetPassword`: proves ownership before a password is replaced.
- `ChangeContact`: confirms a new email address or phone number.

A code issued for one purpose is never accepted for another.

```go
b := verify.New(verify.Options{
	Secret:  os.Getenv("APP_KEY"),
	Store:   verify.CacheStore(cache.DefaultStore()), // shared across instances
	LinkTTL: 24 * time.Hour,                          // links can outlive codes
}).
	Sender(verify.Email, verify.MailSender{Driver: mailer, From: "shop@example.com"}).
	Sender(verify.SMS, verify.SMSSender{Driver: smsDriver}).
	Sender(verify.WhatsApp, verify.WhatsAppSender{Driver: waDriver, Template: "auth_code", Language: "en"}).
	Sender(verify.App, verify.AppSender{Driver: pushDriver, Devices: deviceStore})

ch, err := b.Start(ctx, verify.Request{
	Purpose: verify.VerifyContact, Channel: verify.Email, Address: user.Email, Subject: user.ID,
	LinkURL: "https://shop.example.com/account/verify", Data: map[string]string{"app": "Demo Store"},
})
// ch.Masked = "j•••@example.com", ch.RetryAt = when "Send again" may be pressed

res, err := b.CheckCode(ctx, verify.VerifyContact, verify.Email, user.Email, form.Code)
// or from the link: res, err := b.CheckLink(ctx, r.URL.Query().Get("token"))
if err == nil && res.Matches(user.Email) {
	markVerified(user) // the proof is for the address the code went to
}
```

- **Codes** are 6 digits by default. They're stored only as HMACs, work for 10 minutes, and allow 5 wrong
  guesses. Spaces, dashes and full-width digits typed or pasted into a code are ignored.
- **Starting again** replaces the earlier code and link. A new code can be sent after 60 seconds, and at
  most 5 an hour go to one address. The limits return a `*ThrottleError` with `RetryAt`.
- **Links** are single use and signed. `PeekLink` reads one without using it up, so a GET can ask
  "Continue as j•••@example.com?" and the POST that follows calls `CheckLink`. Mail scanners open links,
  so a GET alone should never sign anyone in.
- **Phone numbers** must be E.164 (`+94771234567`; `0094…` is accepted). Local numbers are refused rather
  than guessed.
- **Senders** wrap `mail.Driver` and the notification `SMSDriver`, `WhatsAppDriver` and `PushDriver`. The
  provider (an SMS gateway, the WhatsApp Business API, FCM) is the driver the app passes in. For
  development, use the `Log*` drivers. `Broker.Channels()` lists the channels that have a sender, so a
  sign-in screen offers only those.
- `MemoryStore` serves a single process. With several instances, use `CacheStore` over Redis or the SQL
  cache.

## Signed links and email verification

`EmailVerificationBroker` signs verification links with `pkg/auth/signed` (purpose `verify-email`). The URL
still carries `id`, `hash`, `expires` and `signature`, so handlers that read those parameters keep working.
`VerifySignature` checks the expiry first, then the new signature, then the deprecated legacy signature, so
links emailed before the upgrade stay valid until they expire. The email is hashed exactly as given: an
upper-case or padded address, or a link with a changed parameter, fails the signature (it does not panic).
For links of your own, see [Signed URLs](./signed-urls.md).

**Not verified:** gofilament and gopos were not re-tested against the new links; only this repository's tests
ran. SQL stores are not involved here, so MySQL and Postgres do not apply.

## Revocation and access tokens

With a `Revoker` (`tokens.NewRevocations(store, nil)`) set on `WorkflowConfig`, every verified JWT is checked
against the revocation store, `Logout` revokes the caller's token, and a store error rejects the token (fail
closed). With none, JWTs stay stateless and logout revokes nothing. Personal access tokens, the `/auth/tokens`
routes and `POST /auth/logout-everywhere` are described in [Access tokens](./access-tokens.md), including the
whole-second granularity of "valid after" (a token issued in the same second as the cut survives it).

**Not verified:** MySQL and Postgres were not executed for the SQL stores, and gofilament and the apps were not
re-tested.

## Accounts

`auth.Accounts` and the workflow routes built on it are described in [Accounts](./accounts.md), including the
throttle contract, the outcome and error table, revocation limits and what was not verified.
