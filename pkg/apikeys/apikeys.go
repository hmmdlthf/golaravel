// Package apikeys sells an API: keys that belong to an account (a shop, a
// company) instead of a person, with scopes, a speed limit and one JSON shape
// for lists and errors.
//
//	keys, err := apikeys.New(apikeys.Config{
//		Store:  store, // tokens.NewSQLStore(db, dialect, "platform_api_keys")
//		Scopes: []apikeys.Scope{{Key: "products:read", Label: "See products"}},
//		Owner:  func(c *context.Context) string { return tenantOf(c) },
//		Enabled: func(ctx context.Context, owner string) bool { return planHasAPI(ctx, owner) },
//	})
//	api := keys.Routes(app.Router, "/api/v1")
//	api.GET("/products", "products:read", listProducts)
//
// Keys are kept by pkg/auth/tokens: only the SHA-256 of a secret is stored,
// and Create returns the plain key once.
package apikeys

import (
	stdcontext "context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/hmmdlthf/golaravel/pkg/auth"
	"github.com/hmmdlthf/golaravel/pkg/auth/tokens"
	"github.com/hmmdlthf/golaravel/pkg/context"
	"github.com/hmmdlthf/golaravel/pkg/ratelimit"
	"github.com/hmmdlthf/golaravel/pkg/router"
)

const (
	defaultPerMinute = 120
	defaultMaxKeys   = 20
	maxNameLength    = 100
)

// Errors of Create, with a text a person can read.
var (
	ErrName     = errors.New("Give the key a name of up to 100 characters.")
	ErrScopes   = errors.New("Choose at least one thing the key may do.")
	ErrExpiry   = errors.New("The key must end in the future.")
	ErrTooMany  = errors.New("There are too many keys. Delete one you no longer use first.")
	ErrNotFound = errors.New("The key does not exist.")
)

// Scope is one thing a key may do, such as "products:read".
type Scope struct {
	Key, Label, Description string
}

// Config configures Keys. Store, Scopes and Owner are required.
type Config struct {
	// Store keeps the keys. Give it a table of its own, apart from people's
	// access tokens: an account's id is stored where theirs is.
	Store tokens.Store
	// Scopes are all scopes a key can have.
	Scopes []Scope
	// Owner is the account a request is for, such as the tenant of its host.
	// A key of another account is refused. "" refuses every key.
	Owner func(c *context.Context) string
	// Enabled reports whether the account may use the API, usually whether
	// its plan has it. It is asked on every request, so an account that
	// leaves the plan loses access and gets it back with its keys intact.
	// nil: always.
	Enabled func(ctx stdcontext.Context, owner string) bool
	// PerMinute is how many requests a key may make a minute; 0 means 120.
	PerMinute int
	// MaxKeys is how many live keys an account may have; 0 means 20.
	MaxKeys int
}

// Keys creates, lists and checks the API keys of accounts.
type Keys struct {
	cfg    Config
	issuer *tokens.Issuer
	guard  auth.GuardFunc
}

// owner is the account a key belongs to, for tokens.Guard.
type owner string

func (o owner) GetAuthIdentifier() string { return string(o) }

// New checks the configuration.
func New(cfg Config) (*Keys, error) {
	if cfg.Store == nil || cfg.Owner == nil || len(cfg.Scopes) == 0 {
		return nil, errors.New("apikeys: Config needs Store, Owner and Scopes")
	}
	seen := map[string]bool{}
	for _, s := range cfg.Scopes {
		// "*" would pass every check of a scope
		if s.Key == "" || s.Key == "*" || seen[s.Key] {
			return nil, fmt.Errorf("apikeys: bad or repeated scope %q", s.Key)
		}
		seen[s.Key] = true
	}
	if cfg.PerMinute <= 0 {
		cfg.PerMinute = defaultPerMinute
	}
	if cfg.MaxKeys <= 0 {
		cfg.MaxKeys = defaultMaxKeys
	}
	return &Keys{cfg: cfg, issuer: tokens.NewIssuer(cfg.Store),
		guard: tokens.Guard(cfg.Store, auth.UserProviderFunc(func(id string) (auth.Authenticatable, error) { return owner(id), nil }))}, nil
}

// Scopes are all scopes a key can have.
func (k *Keys) Scopes() []Scope { return slices.Clone(k.cfg.Scopes) }

// PerMinute is how many requests a key may make a minute.
func (k *Keys) PerMinute() int { return k.cfg.PerMinute }

// Enabled reports whether the account may use the API now.
func (k *Keys) Enabled(ctx stdcontext.Context, account string) bool {
	return account != "" && (k.cfg.Enabled == nil || k.cfg.Enabled(ctx, account))
}

// Create makes a key for account. The returned plain key is the only copy.
// expires is zero for a key that does not end.
func (k *Keys) Create(ctx stdcontext.Context, account, name string, scopes []string, expires time.Time) (string, tokens.Record, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > maxNameLength {
		return "", tokens.Record{}, ErrName
	}
	var chosen []string
	for _, s := range scopes {
		if !slices.ContainsFunc(k.cfg.Scopes, func(known Scope) bool { return known.Key == s }) {
			return "", tokens.Record{}, fmt.Errorf("apikeys: unknown scope %q", s)
		}
		if !slices.Contains(chosen, s) {
			chosen = append(chosen, s)
		}
	}
	if len(chosen) == 0 {
		return "", tokens.Record{}, ErrScopes
	}
	now := time.Now()
	if !expires.IsZero() && !expires.After(now) {
		return "", tokens.Record{}, ErrExpiry
	}
	keys, err := k.List(ctx, account)
	if err != nil {
		return "", tokens.Record{}, err
	}
	live := 0
	for _, r := range keys {
		if !Expired(r, now) {
			live++
		}
	}
	// counting then creating is not atomic: two requests at once can end a
	// key over the limit, which does no harm
	if live >= k.cfg.MaxKeys {
		return "", tokens.Record{}, ErrTooMany
	}
	return k.issuer.Create(ctx, account, name, chosen, expires)
}

// List is the account's keys, newest first, without the deleted ones.
func (k *Keys) List(ctx stdcontext.Context, account string) ([]tokens.Record, error) {
	all, err := k.cfg.Store.ListByUser(ctx, account)
	if err != nil {
		return nil, err
	}
	out := slices.DeleteFunc(all, func(r tokens.Record) bool { return r.RevokedAt != nil })
	slices.Reverse(out)
	return out, nil
}

// Find is one of the account's keys, or ErrNotFound.
func (k *Keys) Find(ctx stdcontext.Context, account, id string) (tokens.Record, error) {
	r, _, err := k.cfg.Store.FindByID(ctx, id)
	if errors.Is(err, tokens.ErrNotFound) || err == nil && (r.UserID != account || r.RevokedAt != nil) {
		return tokens.Record{}, ErrNotFound
	}
	return r, err
}

// Delete stops one of the account's keys at once.
func (k *Keys) Delete(ctx stdcontext.Context, account, id string) error {
	found, err := k.cfg.Store.Revoke(ctx, account, id)
	if err == nil && !found {
		return ErrNotFound
	}
	return err
}

// Expired reports whether the key's end has passed.
func Expired(r tokens.Record, now time.Time) bool {
	return r.ExpiresAt != nil && !r.ExpiresAt.After(now)
}

// Current is the key the request came with (nil outside the API).
func Current(c *context.Context) *tokens.Record { return tokens.Current(c) }

// Protect returns middleware that lets a request through when it carries a
// live key of the account it is for, the account may use the API, the key has
// scope and it is not over its speed limit. scope "" accepts any key.
func (k *Keys) Protect(scope string) context.HandlerFunc {
	if scope != "" && !slices.ContainsFunc(k.cfg.Scopes, func(s Scope) bool { return s.Key == scope }) {
		// a route nobody could be given access to
		panic(fmt.Sprintf("apikeys: unknown scope %q", scope))
	}
	return func(c *context.Context) error {
		refuse := func(status int, code, message string) error {
			c.Abort()
			return Fail(c, status, code, message)
		}
		account := k.cfg.Owner(c)
		who, err := k.guard(c)
		if err != nil || account == "" || who.GetAuthIdentifier() != account {
			c.SetHeader("WWW-Authenticate", "Bearer")
			return refuse(http.StatusUnauthorized, "invalid_key", "Send a valid API key in the header Authorization: Bearer <key>.")
		}
		if !k.Enabled(c.Request.Context(), account) {
			return refuse(http.StatusForbidden, "not_in_plan", "The API is not in this account's plan.")
		}
		key := Current(c)
		res, err := ratelimit.Hit("apikey:"+key.ID, k.cfg.PerMinute, time.Minute)
		if err == nil { // a broken limiter does not stop the API
			c.SetHeader("X-RateLimit-Limit", strconv.Itoa(res.Limit))
			c.SetHeader("X-RateLimit-Remaining", strconv.Itoa(res.Remaining))
			c.SetHeader("X-RateLimit-Reset", strconv.FormatInt(res.ResetTime.Unix(), 10))
			if !res.Allowed {
				wait := max(1, int(math.Ceil(res.RetryAfter.Seconds())))
				c.SetHeader("Retry-After", strconv.Itoa(wait))
				return refuse(http.StatusTooManyRequests, "too_many_requests", fmt.Sprintf("Too many requests. Try again in %d seconds.", wait))
			}
		}
		if scope != "" && !slices.Contains(key.Abilities, scope) {
			return refuse(http.StatusForbidden, "missing_scope", fmt.Sprintf("This API key may not use %s.", scope))
		}
		return c.Next()
	}
}

// Routes are the API's routes under prefix. Every one is behind Protect and
// names the scope it needs, so none can be left open by mistake.
type Routes struct {
	keys  *Keys
	group *router.RouteGroup
}

// Routes starts an API under prefix, such as "/api/v1".
func (k *Keys) Routes(r router.RouteRegistrar, prefix string) *Routes {
	return &Routes{keys: k, group: r.Group(prefix)}
}

// GET adds a route that needs scope ("": any key).
func (r *Routes) GET(path, scope string, h context.HandlerFunc) {
	r.group.GET(path, r.keys.Protect(scope), h)
}

// POST adds a route that needs scope ("": any key).
func (r *Routes) POST(path, scope string, h context.HandlerFunc) {
	r.group.POST(path, r.keys.Protect(scope), h)
}

// PATCH adds a route that needs scope ("": any key).
func (r *Routes) PATCH(path, scope string, h context.HandlerFunc) {
	r.group.PATCH(path, r.keys.Protect(scope), h)
}

// DELETE adds a route that needs scope ("": any key).
func (r *Routes) DELETE(path, scope string, h context.HandlerFunc) {
	r.group.DELETE(path, r.keys.Protect(scope), h)
}
