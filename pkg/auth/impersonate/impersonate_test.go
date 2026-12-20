package impersonate

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/golaravel/golaravel/pkg/auth"
	"github.com/golaravel/golaravel/pkg/context"
	"github.com/golaravel/golaravel/pkg/session"
)

type app struct {
	mgr *session.Manager
	jar []*http.Cookie
}

func newApp() *app {
	return &app{mgr: session.NewManager(session.Config{Driver: session.NewMemoryDriver(), SecretKey: "test-key"})}
}

func (a *app) do(method string, handlers ...context.HandlerFunc) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	r := httptest.NewRequest(method, "/x", nil)
	for _, ck := range a.jar {
		r.AddCookie(ck)
	}
	c := context.NewContext()
	c.Reset(w, r)
	c.SetHandlers(append([]context.HandlerFunc{session.StartSession(a.mgr)}, handlers...))
	_ = c.Next()
	if cks := w.Result().Cookies(); len(cks) > 0 {
		a.jar = cks
	}
	return w
}

var users = map[string]bool{"1": true, "2": true, "3": true}

func provider() auth.UserProvider {
	return auth.UserProviderFunc(func(id string) (auth.Authenticatable, error) {
		if users[id] {
			return &auth.SimpleUser{ID: id}, nil
		}
		return nil, errors.New("missing")
	})
}

func allow(a, t auth.Authenticatable) bool { return true }

// loginAs logs user id in and returns the app.
func loginAs(t *testing.T, id string) *app {
	a := newApp()
	a.do("POST", func(c *context.Context) error { return auth.Login(c, &auth.SimpleUser{ID: id}) })
	return a
}

func uid(c *context.Context) string { return auth.SessionUserID(c) }

func TestStartRules(t *testing.T) {
	cases := []struct {
		name   string
		mgr    *Manager
		login  string
		target string
		want   error
	}{
		{"nil Can denies", &Manager{Users: provider()}, "1", "2", ErrForbidden},
		{"unauthenticated", &Manager{Can: allow, Users: provider()}, "", "2", ErrForbidden},
		{"self", &Manager{Can: allow, Users: provider()}, "1", "1", ErrSelf},
		{"missing target", &Manager{Can: allow, Users: provider()}, "1", "99", ErrNotFound},
		{"Can false", &Manager{Can: func(a, b auth.Authenticatable) bool { return false }, Users: provider()}, "1", "2", ErrForbidden},
		{"nil Users", &Manager{Can: allow}, "1", "2", ErrForbidden},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a := newApp()
			if tc.login != "" {
				a.do("POST", func(c *context.Context) error { return auth.Login(c, &auth.SimpleUser{ID: tc.login}) })
			}
			called := false
			tc.mgr.OnChange = func(_, _ auth.Authenticatable, _ bool) { called = true }
			var got error
			a.do("POST", func(c *context.Context) error {
				got = tc.mgr.Start(c, tc.target)
				if tc.login != "" && uid(c) != tc.login {
					t.Fatalf("session user changed on failure: %s", uid(c))
				}
				return nil
			})
			if !errors.Is(got, tc.want) {
				t.Fatalf("got %v want %v", got, tc.want)
			}
			if called {
				t.Fatal("OnChange called on failure")
			}
		})
	}
}

func TestNoSession(t *testing.T) {
	w := httptest.NewRecorder()
	c := context.NewContext()
	c.Reset(w, httptest.NewRequest("POST", "/", nil))
	m := &Manager{Can: allow, Users: provider()}
	if err := m.Start(c, "2"); !errors.Is(err, ErrNoSession) {
		t.Fatalf("start: %v", err)
	}
	if err := m.Leave(c); !errors.Is(err, ErrNoSession) {
		t.Fatalf("leave: %v", err)
	}
}

func TestStartLeaveNestedRegenerateAndHook(t *testing.T) {
	a := loginAs(t, "1")
	var events []bool
	var actorID, targetID string
	m := &Manager{Can: allow, Users: provider(), OnChange: func(ac, tg auth.Authenticatable, leaving bool) {
		events = append(events, leaving)
		actorID, targetID = ac.GetAuthIdentifier(), tg.GetAuthIdentifier()
	}}

	var before string
	a.do("GET", func(c *context.Context) error { before = session.FromContext(c).ID(); return nil })
	a.do("POST", func(c *context.Context) error {
		if err := m.Start(c, "2"); err != nil {
			t.Fatal(err)
		}
		if session.FromContext(c).ID() == before {
			t.Fatal("session id not regenerated on start")
		}
		if uid(c) != "2" || ImpersonatorID(c) != "1" {
			t.Fatalf("user %s impersonator %s", uid(c), ImpersonatorID(c))
		}
		return nil
	})
	if len(events) != 1 || events[0] || actorID != "1" || targetID != "2" {
		t.Fatalf("start events %v %s %s", events, actorID, targetID)
	}
	// Next request: state persisted; nested start refused.
	a.do("POST", func(c *context.Context) error {
		if ImpersonatorID(c) != "1" || uid(c) != "2" {
			t.Fatal("state not persisted")
		}
		if err := m.Start(c, "3"); !errors.Is(err, ErrNested) {
			t.Fatalf("nested: %v", err)
		}
		return nil
	})
	if len(events) != 1 {
		t.Fatal("OnChange on failed nested start")
	}
	var mid string
	a.do("GET", func(c *context.Context) error { mid = session.FromContext(c).ID(); return nil })
	a.do("POST", func(c *context.Context) error {
		if err := m.Leave(c); err != nil {
			t.Fatal(err)
		}
		if session.FromContext(c).ID() == mid {
			t.Fatal("session id not regenerated on leave")
		}
		if uid(c) != "1" || ImpersonatorID(c) != "" {
			t.Fatalf("after leave: %s %q", uid(c), ImpersonatorID(c))
		}
		return nil
	})
	if len(events) != 2 || !events[1] || actorID != "1" || targetID != "2" {
		t.Fatalf("leave events %v %s %s", events, actorID, targetID)
	}
}

func TestLeaveNotImpersonatingIsNoop(t *testing.T) {
	a := loginAs(t, "1")
	called := false
	m := &Manager{Can: allow, Users: provider(), OnChange: func(_, _ auth.Authenticatable, _ bool) { called = true }}
	a.do("POST", func(c *context.Context) error {
		if err := m.Leave(c); err != nil {
			t.Fatal(err)
		}
		if uid(c) != "1" {
			t.Fatal("user changed")
		}
		return nil
	})
	if called {
		t.Fatal("OnChange on no-op leave")
	}
}

func TestLeaveWhenAdminGoneEndsSession(t *testing.T) {
	a := loginAs(t, "7") // admin 7 is not loadable later
	users["7"] = true
	m := &Manager{Can: allow, Users: provider()}
	a.do("POST", func(c *context.Context) error { return m.Start(c, "2") })
	delete(users, "7")
	called := false
	m.OnChange = func(_, _ auth.Authenticatable, _ bool) { called = true }
	a.do("POST", func(c *context.Context) error {
		if err := m.Leave(c); !errors.Is(err, ErrNotFound) {
			t.Fatalf("got %v", err)
		}
		return nil
	})
	a.do("GET", func(c *context.Context) error {
		if uid(c) != "" || ImpersonatorID(c) != "" {
			t.Fatalf("session not ended: %q %q", uid(c), ImpersonatorID(c))
		}
		return nil
	})
	if called {
		t.Fatal("OnChange on failed leave")
	}
	// Calling Leave again is a plain no-op: no loop.
	a.do("POST", func(c *context.Context) error {
		if err := m.Leave(c); err != nil {
			t.Fatal(err)
		}
		return nil
	})
}

func TestBlockWhileImpersonating(t *testing.T) {
	a := loginAs(t, "1")
	m := &Manager{Can: allow, Users: provider()}
	ok := func(c *context.Context) error { return c.String(200, "ok") }
	// Not impersonating: everything passes.
	if w := a.do("POST", BlockWhileImpersonating(), ok); w.Code != 200 {
		t.Fatalf("not impersonating: %d", w.Code)
	}
	a.do("POST", func(c *context.Context) error { return m.Start(c, "2") })
	for _, meth := range []string{"GET", "HEAD", "OPTIONS"} {
		if w := a.do(meth, BlockWhileImpersonating(), ok); w.Code != 200 {
			t.Fatalf("%s blocked: %d", meth, w.Code)
		}
	}
	for _, meth := range []string{"POST", "PUT", "PATCH", "DELETE"} {
		w := a.do(meth, BlockWhileImpersonating(), ok)
		if w.Code != 403 || w.Body.String() == "ok" {
			t.Fatalf("%s: %d %s", meth, w.Code, w.Body.String())
		}
		if ct := w.Header().Get("Content-Type"); ct == "" || ct[:16] != "application/json" {
			t.Fatalf("content-type %q", ct)
		}
	}
}
