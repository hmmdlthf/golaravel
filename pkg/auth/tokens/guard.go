package tokens

import (
	"errors"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/golaravel/golaravel/pkg/auth"
	"github.com/golaravel/golaravel/pkg/context"
)

// contextRecordKey holds the *Record of the access token that authenticated
// the request. It is set only by Guard.
const contextRecordKey = "auth_access_token"

var (
	// ErrInvalidToken is the one failure for an unknown id, a wrong secret, a
	// revoked or expired token and a missing user, so a caller cannot tell
	// them apart.
	ErrInvalidToken = errors.New("Invalid access token")
	// errNoCredentials means the request carries no access-token credentials;
	// MultiGuard simply tries the next guard.
	errNoCredentials = errors.New("Access token missing")
)

// dummyHash is compared against when the id is unknown, so the work done does
// not reveal whether the id exists.
var dummyHash = HashSecret("tokens: dummy secret")

// Guard returns a GuardFunc that authenticates "Authorization: Bearer
// <id>|<secret>" personal access tokens. A header of any other shape (a JWT,
// another scheme, none) is "no credentials" and falls through to the next
// guard in auth.MultiGuard. A successful call records last use best-effort.
func Guard(s Store, p auth.UserProvider) auth.GuardFunc {
	return func(c *context.Context) (auth.Authenticatable, error) {
		h := c.Header("Authorization")
		if !strings.HasPrefix(h, "Bearer ") {
			return nil, errNoCredentials
		}
		id, secret, ok := SplitToken(strings.TrimPrefix(h, "Bearer "))
		if !ok {
			return nil, errNoCredentials
		}
		if s == nil || p == nil {
			return nil, ErrInvalidToken
		}
		ctx := c.Request.Context()
		rec, hash, err := s.FindByID(ctx, id)
		if err != nil {
			if !errors.Is(err, ErrNotFound) {
				// A broken store is an operator problem, not a bad token. The
				// id and secret are never logged.
				log.Printf("tokens: access token lookup failed: %v", err)
			}
			hash = dummyHash
		}
		match := VerifySecret(secret, hash)
		if err != nil || !match {
			return nil, ErrInvalidToken
		}
		now := time.Now()
		if rec.RevokedAt != nil || (rec.ExpiresAt != nil && !rec.ExpiresAt.After(now)) {
			return nil, ErrInvalidToken
		}
		user, err := p.FindByID(rec.UserID)
		if err != nil {
			log.Printf("tokens: access token user lookup failed: %v", err)
			return nil, ErrInvalidToken
		}
		if user == nil {
			return nil, ErrInvalidToken
		}
		_ = s.Touch(ctx, rec.ID, now) // best-effort; never fails the request
		c.Set(contextRecordKey, &rec)
		return user, nil
	}
}

// Current returns the access token that authenticated the request, or nil
// when the request was not authenticated by Guard (JWT, session, anonymous).
func Current(c *context.Context) *Record {
	if v, ok := c.Get(contextRecordKey); ok {
		if r, ok := v.(*Record); ok {
			return r
		}
	}
	return nil
}

// Can reports whether the request may use ability. A login that is not an
// access token (JWT, session) is not limited by abilities; a token needs "*"
// or the exact ability.
func Can(c *context.Context, ability string) bool {
	r := Current(c)
	if r == nil {
		return true
	}
	for _, a := range r.Abilities {
		if a == "*" || a == ability {
			return true
		}
	}
	return false
}

// Require returns middleware that answers 401 when nobody is authenticated and
// 403 JSON {"message": "..."} when the token lacks ability.
func Require(ability string) context.HandlerFunc {
	return func(c *context.Context) error {
		if auth.User(c) == nil {
			c.AbortWithStatus(http.StatusUnauthorized)
			return c.JSON(http.StatusUnauthorized, map[string]string{"message": "Unauthenticated"})
		}
		if !Can(c, ability) {
			c.AbortWithStatus(http.StatusForbidden)
			return c.JSON(http.StatusForbidden, map[string]string{"message": "This access token lacks the required ability"})
		}
		return c.Next()
	}
}
