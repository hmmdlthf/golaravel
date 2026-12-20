package tokens_test

import (
	"bytes"
	"context"
	"errors"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/golaravel/golaravel/pkg/auth"
	"github.com/golaravel/golaravel/pkg/auth/tokens"
	gctx "github.com/golaravel/golaravel/pkg/context"
)

func provider() auth.UserProvider {
	return auth.UserProviderFunc(func(id string) (auth.Authenticatable, error) {
		if id == "u1" {
			return &auth.SimpleUser{ID: "u1"}, nil
		}
		return nil, nil
	})
}

// run sends one request with the given Authorization header through handlers.
func run(header string, handlers ...gctx.HandlerFunc) (*httptest.ResponseRecorder, *gctx.Context) {
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/x", nil)
	if header != "" {
		r.Header.Set("Authorization", header)
	}
	c := gctx.NewContext()
	c.Reset(w, r)
	c.SetHandlers(handlers)
	_ = c.Next()
	return w, c
}

func ok(c *gctx.Context) error { return c.String(http.StatusOK, "OK") }

func issue(t *testing.T, s tokens.Store, abilities []string, exp time.Time) (string, tokens.Record) {
	t.Helper()
	plain, rec, err := tokens.NewIssuer(s).Create(context.Background(), "u1", "t", abilities, exp)
	if err != nil {
		t.Fatal(err)
	}
	return plain, rec
}

func TestGuardAcceptsValid(t *testing.T) {
	s := tokens.NewMemoryStore()
	plain, rec := issue(t, s, []string{"read"}, time.Time{})
	var gotRec *tokens.Record
	var gotUser auth.Authenticatable
	w, _ := run("Bearer "+plain, auth.MultiGuard(tokens.Guard(s, provider())), func(c *gctx.Context) error {
		gotRec, gotUser = tokens.Current(c), auth.User(c)
		return ok(c)
	})
	if w.Code != 200 || gotUser == nil || gotUser.GetAuthIdentifier() != "u1" {
		t.Fatalf("code=%d user=%v", w.Code, gotUser)
	}
	if gotRec == nil || gotRec.ID != rec.ID {
		t.Fatalf("Current = %+v", gotRec)
	}
}

func TestGuardRejectsRevokedExpiredUnknownAndBadSecret(t *testing.T) {
	s := tokens.NewMemoryStore()
	good, rec := issue(t, s, nil, time.Time{})
	_, secret, _ := tokens.SplitToken(good)
	revoked, rrec := issue(t, s, nil, time.Time{})
	if _, err := s.Revoke(context.Background(), "u1", rrec.ID); err != nil {
		t.Fatal(err)
	}
	// An already-expired row (Issuer refuses a past expiry, so write it directly).
	past := time.Now().Add(-time.Hour)
	if err := s.Create(context.Background(), tokens.Record{ID: "exp1", UserID: "u1", ExpiresAt: &past, CreatedAt: time.Now()}, tokens.HashSecret("sec")); err != nil {
		t.Fatal(err)
	}
	// A token of a user that no longer exists.
	if err := s.Create(context.Background(), tokens.Record{ID: "ghost", UserID: "gone", CreatedAt: time.Now()}, tokens.HashSecret("sec")); err != nil {
		t.Fatal(err)
	}
	cases := map[string]string{
		"revoked":    revoked,
		"expired":    "exp1|sec",
		"unknown":    "nosuchid|" + secret,
		"bad secret": rec.ID + "|wrong",
		"no user":    "ghost|sec",
	}
	g := tokens.Guard(s, provider())
	var wantErr error
	var wantBody string
	for name, h := range cases {
		if u, err := g(ctxWith("Bearer " + h)); u != nil || err == nil {
			t.Fatalf("%s: user=%v err=%v", name, u, err)
		} else if wantErr == nil {
			wantErr = err
		} else if err != wantErr {
			t.Fatalf("%s: error differs: %v vs %v", name, err, wantErr)
		}
		w, _ := run("Bearer "+h, auth.MultiGuard(g), ok)
		if w.Code != 401 {
			t.Fatalf("%s: code %d", name, w.Code)
		}
		if wantBody == "" {
			wantBody = w.Body.String()
		} else if w.Body.String() != wantBody {
			t.Fatalf("%s: body differs: %q vs %q", name, w.Body.String(), wantBody)
		}
	}
}

func ctxWith(header string) *gctx.Context {
	r := httptest.NewRequest("GET", "/x", nil)
	r.Header.Set("Authorization", header)
	c := gctx.NewContext()
	c.Reset(httptest.NewRecorder(), r)
	return c
}

func TestGuardInMultiGuardFallsThroughToJWT(t *testing.T) {
	s := tokens.NewMemoryStore()
	plain, _ := issue(t, s, nil, time.Time{})
	jwt := auth.NewJWTManager("multi-guard-secret-32-bytes-long!", time.Hour)
	tok, _ := jwt.GenerateToken("jwtuser")
	multi := auth.MultiGuard(tokens.Guard(s, provider()), auth.BearerGuardFunc(jwt))

	var id string
	var rec *tokens.Record
	h := func(c *gctx.Context) error {
		id = auth.User(c).GetAuthIdentifier()
		rec = tokens.Current(c)
		return ok(c)
	}
	if w, _ := run("Bearer "+tok, multi, h); w.Code != 200 || id != "jwtuser" || rec != nil {
		t.Fatalf("jwt: code=%d id=%q rec=%v", w.Code, id, rec)
	}
	if w, _ := run("Bearer "+plain, multi, h); w.Code != 200 || id != "u1" || rec == nil {
		t.Fatalf("pat: code=%d id=%q rec=%v", w.Code, id, rec)
	}
	for _, hd := range []string{"", "Bearer ", "Basic abc", "Bearer a|b|c", "Bearer |x"} {
		if w, _ := run(hd, multi, ok); w.Code != 401 {
			t.Fatalf("%q: code %d", hd, w.Code)
		}
	}
}

func TestGuardTouchesLastUsed(t *testing.T) {
	s := tokens.NewMemoryStore()
	plain, rec := issue(t, s, nil, time.Time{})
	if w, _ := run("Bearer "+plain, auth.MultiGuard(tokens.Guard(s, provider())), ok); w.Code != 200 {
		t.Fatal(w.Code)
	}
	got, _, err := s.FindByID(context.Background(), rec.ID)
	if err != nil || got.LastUsedAt == nil {
		t.Fatalf("last used not set: %+v %v", got, err)
	}
}

func TestRequireAbility(t *testing.T) {
	s := tokens.NewMemoryStore()
	plain, _ := issue(t, s, []string{"posts:read"}, time.Time{})
	jwt := auth.NewJWTManager("multi-guard-secret-32-bytes-long!", time.Hour)
	tok, _ := jwt.GenerateToken("jwtuser")
	chain := func(hd, ability string) *httptest.ResponseRecorder {
		w, _ := run(hd, auth.MultiGuard(tokens.Guard(s, provider()), auth.BearerGuardFunc(jwt)), tokens.Require(ability), ok)
		return w
	}
	if w := chain("Bearer "+plain, "posts:read"); w.Code != 200 {
		t.Fatalf("held: %d", w.Code)
	}
	w := chain("Bearer "+plain, "posts:write")
	if w.Code != 403 || w.Body.String() == "" || w.Header().Get("Content-Type") == "" {
		t.Fatalf("missing: %d %q", w.Code, w.Body.String())
	}
	if w := chain("Bearer "+tok, "posts:write"); w.Code != 200 {
		t.Fatalf("jwt must not be limited: %d", w.Code)
	}
	// No authenticated user at all: 401.
	if w, _ := run("", tokens.Require("x"), ok); w.Code != 401 {
		t.Fatalf("anon: %d", w.Code)
	}
}

func TestWildcard(t *testing.T) {
	s := tokens.NewMemoryStore()
	star, _ := issue(t, s, []string{"*"}, time.Time{})
	none, _ := issue(t, s, nil, time.Time{})
	exact, _ := issue(t, s, []string{"a"}, time.Time{})
	can := func(hd, ability string) bool {
		var r bool
		run("Bearer "+hd, auth.MultiGuard(tokens.Guard(s, provider())), func(c *gctx.Context) error {
			r = tokens.Can(c, ability)
			return ok(c)
		})
		return r
	}
	if !can(star, "anything") || !can(star, "b") {
		t.Fatal("* must match all")
	}
	if can(none, "a") || !can(exact, "a") || can(exact, "A") || can(exact, "ab") {
		t.Fatal("exact matching only")
	}
	if tokens.Can(gctx.NewContext(), "x") != true {
		t.Fatal("non-token login must pass")
	}
}

// errStoreFind fails FindByID with a non-ErrNotFound error.
type errStoreFind struct {
	tokens.Store
	err error
}

func (e errStoreFind) FindByID(context.Context, string) (tokens.Record, string, error) {
	return tokens.Record{}, "", e.err
}

func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	return &buf
}

func TestGuardLogsStoreErrorsWithoutSecret(t *testing.T) {
	s := tokens.NewMemoryStore()
	plain, rec := issue(t, s, nil, time.Time{})
	_, secret, _ := tokens.SplitToken(plain)

	buf := captureLog(t)
	bad := errStoreFind{Store: s, err: errors.New("connection refused")}
	w, c := run("Bearer "+plain, auth.MultiGuard(tokens.Guard(bad, provider())), ok)
	if w.Code != 401 || auth.User(c) != nil {
		t.Fatalf("store error must reject: %d", w.Code)
	}
	if _, err := tokens.Guard(bad, provider())(c); !errors.Is(err, tokens.ErrInvalidToken) {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(buf.String(), "connection refused") {
		t.Fatalf("store error not logged: %q", buf.String())
	}
	if strings.Contains(buf.String(), secret) || strings.Contains(buf.String(), rec.ID) {
		t.Fatalf("log leaks the id or secret: %q", buf.String())
	}

	// An unknown id (ErrNotFound) is normal and not logged.
	buf.Reset()
	run("Bearer nope|"+secret, auth.MultiGuard(tokens.Guard(s, provider())), ok)
	if buf.Len() != 0 {
		t.Fatalf("ErrNotFound logged: %q", buf.String())
	}

	// A failing user provider is logged too.
	buf.Reset()
	failing := auth.UserProviderFunc(func(string) (auth.Authenticatable, error) { return nil, errors.New("users db down") })
	w, _ = run("Bearer "+plain, auth.MultiGuard(tokens.Guard(s, failing)), ok)
	if w.Code != 401 || !strings.Contains(buf.String(), "users db down") || strings.Contains(buf.String(), secret) {
		t.Fatalf("provider error: %d %q", w.Code, buf.String())
	}
}
