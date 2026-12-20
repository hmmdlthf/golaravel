package tokens_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/golaravel/golaravel/pkg/auth"
	"github.com/golaravel/golaravel/pkg/auth/tokens"
	gctx "github.com/golaravel/golaravel/pkg/context"
	"github.com/golaravel/golaravel/pkg/golaravel"
	"github.com/golaravel/golaravel/pkg/session"
)

func TestRequire401And403AreJSON(t *testing.T) {
	app := golaravel.New()
	app.Router.GET("/anon", tokens.Require("x"), func(c *gctx.Context) error { return c.String(200, "ok") })
	store := tokens.NewMemoryStore()
	p := auth.UserProviderFunc(func(id string) (auth.Authenticatable, error) { return &auth.SimpleUser{ID: id}, nil })
	plain, _, err := tokens.NewIssuer(store).Create(context.Background(), "u1", "t", []string{"y"}, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	app.Router.GET("/lacking", auth.MultiGuard(tokens.Guard(store, p)), tokens.Require("x"), func(c *gctx.Context) error { return c.String(200, "ok") })
	for path, want := range map[string]int{"/anon": 401, "/lacking": 403} {
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, func() *http.Request {
			r := httptest.NewRequest("GET", path, nil)
			if path == "/lacking" {
				r.Header.Set("Authorization", "Bearer "+plain)
			}
			return r
		}())
		res := rec.Result()
		if res.StatusCode != want || !strings.Contains(res.Header.Get("Content-Type"), "application/json") {
			t.Fatalf("%s: %d %q", path, res.StatusCode, res.Header.Get("Content-Type"))
		}
	}
}

type failingRevStore struct{ tokens.RevocationStore }

func (failingRevStore) RevokeToken(context.Context, string, time.Time) error {
	return errors.New("store down")
}

func TestRevokeClaimsReportsToOnError(t *testing.T) {
	var got error
	r := tokens.NewRevocations(failingRevStore{tokens.NewMemoryRevocationStore()}, func(err error) { got = err })
	if err := r.RevokeClaims(context.Background(), &auth.JWTClaims{Jti: "j", Exp: time.Now().Add(time.Hour).Unix()}); err == nil || got == nil {
		t.Fatalf("err=%v onError=%v", err, got)
	}
	_ = http.StatusOK
}

type failingUserDriver struct{ session.UserSessionDriver }

func (failingUserDriver) DestroyUser(string, ...string) error {
	return errors.New("session store down")
}

type plainDriver struct{ session.Driver }

func sessMgr(d session.Driver) *session.Manager {
	return session.NewManager(session.Config{Driver: d, SecretKey: "session-secret-test-32-characters"})
}

// A session failure must not leave the user half logged out: it runs first.
func TestLogoutEverywhereSessionFailureChangesNothing(t *testing.T) {
	e := newRouteEnv(t, func(c *tokens.RouteConfig) {
		c.Sessions = sessMgr(failingUserDriver{session.NewMemoryDriver()})
	})
	plain, _ := e.issue(t, "u1", []string{"*"})
	w, _ := e.do("POST", "/auth/logout-everywhere", "", "X-User", "u1")
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("code %d %s", w.Code, w.Body)
	}
	if w, _ := e.do("GET", "/auth/tokens", "", "Authorization", "Bearer "+plain); w.Code != 200 {
		t.Fatalf("access token was revoked although the request failed: %d", w.Code)
	}
}

// A driver that cannot list sessions by user is skipped (as auth.Accounts
// does): everything else is still revoked.
func TestLogoutEverywhereUnsupportedDriverIsSkipped(t *testing.T) {
	e := newRouteEnv(t, func(c *tokens.RouteConfig) { c.Sessions = sessMgr(plainDriver{session.NewMemoryDriver()}) })
	plain, _ := e.issue(t, "u1", []string{"*"})
	w, _ := e.do("POST", "/auth/logout-everywhere", "", "X-User", "u1")
	if w.Code != 200 {
		t.Fatalf("code %d %s", w.Code, w.Body)
	}
	if w, _ := e.do("GET", "/auth/tokens", "", "Authorization", "Bearer "+plain); w.Code != 401 {
		t.Fatalf("access token survived: %d", w.Code)
	}
}
