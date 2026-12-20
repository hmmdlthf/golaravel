package tokens

import (
	"errors"
	"log"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/golaravel/golaravel/pkg/auth"
	"github.com/golaravel/golaravel/pkg/context"
	"github.com/golaravel/golaravel/pkg/router"
	"github.com/golaravel/golaravel/pkg/session"
	"github.com/golaravel/golaravel/pkg/validation"
)

const (
	defaultMaxPerUser = 50
	maxNameLength     = 255
	maxAbilities      = 100
	// maxExpiresIn caps expires_in at ten years, in seconds.
	maxExpiresIn = int64(10 * 365 * 24 * 3600)
)

// RouteConfig configures RegisterRoutes.
type RouteConfig struct {
	// Store and Issuer hold the personal access tokens. Required.
	Store  Store
	Issuer *Issuer
	// Revoker revokes JWTs for logout-everywhere (tokens.Revocations). Optional.
	Revoker auth.Revoker
	// JWT issues the fresh token logout-everywhere returns to a JWT caller.
	// Optional; without it that caller gets no new token.
	JWT *auth.JWTManager
	// Sessions ends the user's other sessions on logout-everywhere. Optional.
	Sessions *session.Manager
	// Guard authenticates every route (for example auth.MultiGuard over a JWT
	// guard, a session guard and tokens.Guard). Required: the routes never
	// run unauthenticated.
	Guard context.HandlerFunc
	// Confirm, when set, also wraps DELETE /tokens and POST /logout-everywhere
	// (for example a password-confirmation middleware).
	Confirm context.HandlerFunc
	// AllowedAbilities lists the abilities a token may be given. Empty means
	// any ability is accepted.
	AllowedAbilities []string
	// MaxPerUser caps a user's live tokens; 0 means 50.
	MaxPerUser int
}

type routes struct{ cfg RouteConfig }

// RegisterRoutes mounts the access-token routes under prefix (default
// "/auth"): GET /tokens, POST /tokens, DELETE /tokens/:id, DELETE /tokens and
// POST /logout-everywhere. It panics when Store, Issuer or Guard is missing,
// so a misconfiguration can never leave the routes open.
func RegisterRoutes(r router.RouteRegistrar, cfg RouteConfig, prefix ...string) {
	if cfg.Store == nil || cfg.Issuer == nil || cfg.Guard == nil {
		panic("tokens: RouteConfig needs Store, Issuer and Guard")
	}
	if cfg.MaxPerUser <= 0 {
		cfg.MaxPerUser = defaultMaxPerUser
	}
	p := "/auth"
	if len(prefix) > 0 && prefix[0] != "" {
		p = prefix[0]
	}
	h := &routes{cfg: cfg}
	bulk := []context.HandlerFunc{cfg.Guard}
	if cfg.Confirm != nil {
		bulk = append(bulk, cfg.Confirm)
	}
	g := r.Group(p)
	g.GET("/tokens", cfg.Guard, h.list)
	g.POST("/tokens", cfg.Guard, h.create)
	g.DELETE("/tokens/:id", cfg.Guard, h.revoke)
	g.DELETE("/tokens", append(bulk[:len(bulk):len(bulk)], h.revokeAll)...)
	g.POST("/logout-everywhere", append(bulk[:len(bulk):len(bulk)], h.logoutEverywhere)...)
}

// tokenView is the only shape a token takes in a response: no secret, no hash.
func tokenView(r Record) map[string]any {
	ts := func(t *time.Time) any {
		if t == nil {
			return nil
		}
		return t.UTC().Format(time.RFC3339)
	}
	abilities := r.Abilities
	if abilities == nil {
		abilities = []string{}
	}
	return map[string]any{
		"id": r.ID, "name": r.Name, "abilities": abilities,
		"last_used_at": ts(r.LastUsedAt), "expires_at": ts(r.ExpiresAt),
		"created_at": r.CreatedAt.UTC().Format(time.RFC3339),
	}
}

func message(c *context.Context, status int, msg string) error {
	return c.JSON(status, map[string]string{"message": msg})
}

// serverError logs err (never a secret) and answers a generic 500.
func serverError(c *context.Context, what string, err error) error {
	log.Printf("tokens: %s: %v", what, err)
	return message(c, http.StatusInternalServerError, "Something went wrong; please try again.")
}

func userID(c *context.Context) (string, bool) {
	u := auth.User(c)
	if u == nil || u.GetAuthIdentifier() == "" {
		return "", false
	}
	return u.GetAuthIdentifier(), true
}

func unauthenticated(c *context.Context) error {
	c.Abort()
	return message(c, http.StatusUnauthorized, "Unauthenticated")
}

func live(r Record, now time.Time) bool {
	return r.RevokedAt == nil && (r.ExpiresAt == nil || r.ExpiresAt.After(now))
}

func (h *routes) list(c *context.Context) error {
	uid, ok := userID(c)
	if !ok {
		return unauthenticated(c)
	}
	recs, err := h.cfg.Store.ListByUser(c.Request.Context(), uid)
	if err != nil {
		return serverError(c, "list access tokens", err)
	}
	out := make([]map[string]any, 0, len(recs))
	for _, r := range recs {
		if r.RevokedAt == nil {
			out = append(out, tokenView(r))
		}
	}
	return c.JSON(http.StatusOK, map[string]any{"tokens": out})
}

type createRequest struct {
	Name      string   `json:"name"`
	Abilities []string `json:"abilities"`
	ExpiresIn *int64   `json:"expires_in"`

	allowed       []string
	parentExpires *time.Time // expiry of the access token making the request
}

func (r *createRequest) Validate(v *validation.Validator) {
	r.Name = strings.TrimSpace(r.Name)
	v.Required("name", r.Name).
		Rule("name", "The name may not be greater than 255 characters.", utf8.RuneCountInString(r.Name) <= maxNameLength)
	v.Rule("abilities", "Too many abilities.", len(r.Abilities) <= maxAbilities)
	for _, a := range r.Abilities {
		switch {
		case a == "" || utf8.RuneCountInString(a) > maxNameLength:
			v.AddError("abilities", "An ability must be 1 to 255 characters.")
		case len(r.allowed) > 0 && !contains(r.allowed, a):
			v.AddError("abilities", "The ability "+quote(a)+" is not allowed.")
		}
	}
	if r.ExpiresIn != nil {
		v.Rule("expires_in", "The expires in must be a positive number of seconds.", *r.ExpiresIn > 0).
			Rule("expires_in", "The expires in may not be more than 10 years.", *r.ExpiresIn <= maxExpiresIn)
		// A token created by an expiring token cannot outlive it.
		if r.parentExpires != nil && *r.ExpiresIn > 0 && *r.ExpiresIn <= maxExpiresIn {
			v.Rule("expires_in", "The token cannot outlive the access token that creates it.",
				time.Now().Add(time.Duration(*r.ExpiresIn)*time.Second).Unix() <= r.parentExpires.Unix())
		}
	}
}

// dedupe drops repeated abilities, keeping the first of each.
func dedupe(in []string) []string {
	out := make([]string, 0, len(in))
	for _, a := range in {
		if !contains(out, a) {
			out = append(out, a)
		}
	}
	return out
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func quote(s string) string {
	if r := []rune(s); len(r) > 40 {
		s = string(r[:40]) + "..."
	}
	return `"` + s + `"`
}

// holds reports whether the token has every one of the abilities ("*" holds all).
func holds(rec *Record, abilities []string) bool {
	if contains(rec.Abilities, "*") {
		return true
	}
	for _, a := range abilities {
		if !contains(rec.Abilities, a) {
			return false
		}
	}
	return true
}

func (h *routes) create(c *context.Context) error {
	uid, ok := userID(c)
	if !ok {
		return unauthenticated(c)
	}
	req := createRequest{allowed: h.cfg.AllowedAbilities}
	cur := Current(c)
	if cur != nil {
		req.parentExpires = cur.ExpiresAt
	}
	if !validation.ValidateAndRespond(c, &req) {
		return nil
	}
	// A token may only hand out what it holds itself.
	req.Abilities = dedupe(req.Abilities)
	if cur != nil && !holds(cur, req.Abilities) {
		return message(c, http.StatusForbidden, "This access token cannot create a token with abilities it does not have.")
	}
	ctx := c.Request.Context()
	// Only live tokens count: revoked and expired ones do not use up the cap.
	// Counting then creating is not atomic, so concurrent requests can overshoot
	// the cap by a few tokens; that is accepted.
	recs, err := h.cfg.Store.ListByUser(ctx, uid)
	if err != nil {
		return serverError(c, "count access tokens", err)
	}
	now, n := time.Now(), 0
	for _, r := range recs {
		if live(r, now) {
			n++
		}
	}
	if n >= h.cfg.MaxPerUser {
		return c.JSON(http.StatusUnprocessableEntity, map[string]any{
			"message": "The given data was invalid.",
			"errors":  map[string][]string{"token": {"You have reached the maximum number of access tokens."}},
		})
	}
	var expires time.Time
	if req.ExpiresIn != nil {
		expires = now.Add(time.Duration(*req.ExpiresIn) * time.Second)
	} else if req.parentExpires != nil {
		expires = *req.parentExpires // clamp: never outlive the creating token
	}
	plain, rec, err := h.cfg.Issuer.Create(ctx, uid, req.Name, req.Abilities, expires)
	if err != nil {
		return serverError(c, "create access token", err)
	}
	// The one and only time the plain token is shown.
	return c.JSON(http.StatusCreated, map[string]any{"token": plain, "access_token": tokenView(rec)})
}

func (h *routes) revoke(c *context.Context) error {
	uid, ok := userID(c)
	if !ok {
		return unauthenticated(c)
	}
	found, err := h.cfg.Store.Revoke(c.Request.Context(), uid, c.Param("id"))
	if err != nil {
		return serverError(c, "revoke access token", err)
	}
	if !found {
		// Same answer for someone else's token and for one that never existed.
		return message(c, http.StatusNotFound, "Token not found.")
	}
	return message(c, http.StatusOK, "Token revoked.")
}

// needsFullAccess answers 403 when the request is authenticated by an access
// token that does not hold "*". Bulk routes need a non-token login or such a
// token. It returns true when it has answered.
func needsFullAccess(c *context.Context) (bool, error) {
	if cur := Current(c); cur != nil && !contains(cur.Abilities, "*") {
		c.Abort()
		return true, message(c, http.StatusForbidden, "This route needs a full-access login or an access token with the * ability.")
	}
	return false, nil
}

func (h *routes) revokeAll(c *context.Context) error {
	uid, ok := userID(c)
	if !ok {
		return unauthenticated(c)
	}
	if done, err := needsFullAccess(c); done {
		return err
	}
	if err := h.cfg.Store.RevokeAllForUser(c.Request.Context(), uid); err != nil {
		return serverError(c, "revoke all access tokens", err)
	}
	return c.JSON(http.StatusOK, map[string]any{
		"message":               "All tokens revoked.",
		"revoked_current_token": Current(c) != nil,
	})
}

// logoutEverywhere ends every login of the user: JWTs issued before now,
// every access token and every other session. The caller keeps working: a JWT
// caller gets a fresh JWT, a session caller keeps its session, an access-token
// caller loses the token (it is a credential too) and is told so. Any failure
// is a 500 and never a success body. Sessions are ended first, so that
// failure changes nothing; a failure of a later step may leave earlier ones done.
func (h *routes) logoutEverywhere(c *context.Context) error {
	uid, ok := userID(c)
	if !ok {
		return unauthenticated(c)
	}
	if done, err := needsFullAccess(c); done {
		return err
	}
	ctx := c.Request.Context()
	// Sessions first: a failure here changes nothing. A driver that cannot
	// list sessions by user is skipped, as auth.Accounts does.
	if h.cfg.Sessions != nil {
		var except []string
		if s := session.FromContext(c); s != nil && s.ID() != "" {
			except = append(except, s.ID())
		}
		if err := h.cfg.Sessions.DestroyUserSessions(uid, except...); err != nil && !errors.Is(err, session.ErrUserSessionsUnsupported) {
			return serverError(c, "end sessions", err)
		}
	}
	if h.cfg.Revoker != nil {
		if err := h.cfg.Revoker.RevokeUser(ctx, uid); err != nil {
			return serverError(c, "revoke user JWTs", err)
		}
	}
	if err := h.cfg.Store.RevokeAllForUser(ctx, uid); err != nil {
		return serverError(c, "revoke all access tokens", err)
	}
	resp := map[string]any{"message": "Logged out everywhere."}
	switch {
	case Current(c) != nil:
		resp["message"] = "Logged out everywhere. This access token was revoked too."
		resp["revoked_current_token"] = true
	case auth.Claims(c) != nil && h.cfg.JWT != nil:
		// Issued after the cut: the cut is whole seconds and a token from the
		// same second survives, so this one is valid.
		fresh, err := h.cfg.JWT.GenerateToken(uid)
		if err != nil {
			return serverError(c, "issue fresh JWT", err)
		}
		resp["token"] = fresh
	}
	return c.JSON(http.StatusOK, resp)
}
