# Impersonation

`pkg/auth/impersonate` lets an authorised user (usually an admin) sign in as another user on a golaravel
**session** and switch back. It gives you the logic only: no routes, no banner, no pages.

## Wiring

```go
im := &impersonate.Manager{
    Users: users, // your auth.UserProvider
    Can: func(actor, target auth.Authenticatable) bool {
        return isAdmin(actor) && !isAdmin(target)
    },
    OnChange: func(actor, target auth.Authenticatable, leaving bool) {
        audit.Log(actor.GetAuthIdentifier(), target.GetAuthIdentifier(), leaving)
    },
}

web := r.Group("", session.StartSession(sessions), auth.SessionGuard(users))
web.POST("/impersonate/:id", func(c *context.Context) error {
    if err := im.Start(c, c.Param("id")); err != nil {
        return c.String(http.StatusForbidden, "Not allowed")
    }
    return c.Redirect(http.StatusSeeOther, "/")
})
web.POST("/impersonate-leave", func(c *context.Context) error {
    if err := im.Leave(c); errors.Is(err, impersonate.ErrNotFound) {
        return c.Redirect(http.StatusSeeOther, "/login") // original admin is gone, session ended
    } else if err != nil {
        return err
    }
    return c.Redirect(http.StatusSeeOther, "/")
})

// Routes that change credentials:
web.POST("/password", impersonate.BlockWhileImpersonating(), changePassword)

// The turnkey credential routes (change-password, two-factor enable/confirm/disable, ...) and the token
// routes (create, delete, logout-everywhere) behave the same way behind a guarded group:
block := app.Router.Group("", impersonate.BlockWhileImpersonating())
ctrl.RegisterRoutes(block, "/auth")                 // *auth.WorkflowController
tokens.RegisterRoutes(block, tokensCfg, "/auth")    // tokens.RouteConfig
```

`impersonate.ImpersonatorID(c)` returns the admin's id while impersonating (use it for a banner), else `""`.

## Rules

- `Can` is required: a nil `Can` denies everyone (`ErrForbidden`).
- The actor must be authenticated, else `ErrForbidden`.
- No nesting (`ErrNested`), no impersonating yourself (`ErrSelf`).
- A target that does not load is `ErrNotFound`; a `Can` that says no is `ErrForbidden`. The two differ on
  purpose: the actor is already an authenticated, authorised-type user. The target is loaded before `Can` runs
  because `Can` needs it.
- The session id is regenerated on `Start` and on `Leave` (through `auth.Login`), and the impersonator id is
  stored in the session.
- `Leave` when not impersonating does nothing and returns nil. If the original account no longer loads, the
  session is ended and `ErrNotFound` is returned; a repeat `Leave` is then a no-op, so there is no redirect loop.
- `OnChange` runs once after a successful start (`leaving=false`) and once after a successful leave
  (`leaving=true`), never on failure. Start and leave are logged with ids only.
- `ErrNoSession` is returned when `session.StartSession` did not run.

## Security notes

- Session only. Do not offer this for JWT or personal access tokens: nothing here issues them for other users.
- Call `Start` and `Leave` from **POST** handlers only (they change state, and CSRF middleware should cover
  them). The package registers no routes. A GET confirm page, as gofilament has, stays in gofilament.
- Put `BlockWhileImpersonating()` on password, two-factor and email-change routes. It answers non-GET/HEAD/OPTIONS
  requests with `403 {"message": "..."}` while impersonating.
- Audit through `OnChange`.
- **Known limitation:** an impersonating session is indexed under the TARGET user's id. Revoking the ADMIN's
  credentials (password change or reset, logout-everywhere) therefore does not end an in-flight impersonating
  session, and `Leave` restores the admin afterwards. Ending such sessions on an admin credential change is a
  follow-up.

## What was not verified

- gofilament has not been migrated to this package and its panel was not re-tested against it.
- Only the memory session driver was tested; the cookie driver, whose sessions cannot be destroyed server-side,
  was not.
