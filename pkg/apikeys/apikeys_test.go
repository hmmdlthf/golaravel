package apikeys_test

import (
	stdcontext "context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/apikeys"
	"github.com/hmmdlthf/golaravel/pkg/auth/tokens"
	"github.com/hmmdlthf/golaravel/pkg/context"
	"github.com/hmmdlthf/golaravel/pkg/golaravel"
)

type api struct {
	t    *testing.T
	keys *apikeys.Keys
	r    *golaravel.Engine
	off  map[string]bool
}

type item struct{ ID int64 }

// newAPI serves /v1/items (items:read) and POST /v1/items (items:write). The
// account of a request is its host.
func newAPI(t *testing.T, change func(*apikeys.Config)) *api {
	t.Helper()
	a := &api{t: t, off: map[string]bool{}, r: golaravel.New()}
	cfg := apikeys.Config{
		Store:   tokens.NewMemoryStore(),
		Scopes:  []apikeys.Scope{{Key: "items:read", Label: "See items"}, {Key: "items:write", Label: "Add items"}},
		Owner:   func(c *context.Context) string { return c.Request.Host },
		Enabled: func(_ stdcontext.Context, owner string) bool { return !a.off[owner] },
	}
	if change != nil {
		change(&cfg)
	}
	keys, err := apikeys.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	a.keys = keys
	routes := keys.Routes(a.r, "/v1")
	routes.GET("/items", "items:read", func(c *context.Context) error {
		p, err := apikeys.ReadPage(c)
		if err != nil {
			return apikeys.Invalid(c, err.Error())
		}
		var rows []item
		for id := p.After + 1; id <= 5 && len(rows) < p.Fetch(); id++ {
			rows = append(rows, item{id})
		}
		return apikeys.Send(c, p, rows, func(i item) int64 { return i.ID })
	})
	routes.POST("/items", "items:write", func(c *context.Context) error { return c.JSON(http.StatusCreated, "added") })
	return a
}

func (a *api) key(account string, scopes ...string) (string, tokens.Record) {
	a.t.Helper()
	plain, rec, err := a.keys.Create(stdcontext.Background(), account, "Website", scopes, time.Time{})
	if err != nil {
		a.t.Fatal(err)
	}
	return plain, rec
}

type answer struct {
	*httptest.ResponseRecorder
	Data  []item  `json:"data"`
	Next  *string `json:"next_cursor"`
	Error struct{ Code, Message string }
}

func (a *api) call(method, account, path, key string) answer {
	a.t.Helper()
	req := httptest.NewRequest(method, "http://"+account+path, nil)
	if key != "" {
		req.Header.Set("Authorization", "Bearer "+key)
	}
	out := answer{ResponseRecorder: httptest.NewRecorder()}
	a.r.ServeHTTP(out, req)
	_ = json.Unmarshal(out.Body.Bytes(), &out)
	return out
}

func (a *api) refused(got answer, status int, code string) {
	a.t.Helper()
	if got.Code != status || got.Error.Code != code || got.Error.Message == "" {
		a.t.Fatalf("got %d %s, want %d %s", got.Code, got.Body, status, code)
	}
}

func TestKeysOpenOnlyTheirAccountAndScopes(t *testing.T) {
	a := newAPI(t, nil)
	key, rec := a.key("shop-a", "items:read")

	if got := a.call("GET", "shop-a", "/v1/items", key); got.Code != 200 || len(got.Data) != 5 || got.Next != nil {
		t.Fatalf("a good key: %d %s", got.Code, got.Body)
	}
	a.refused(a.call("POST", "shop-a", "/v1/items", key), 403, "missing_scope")
	a.refused(a.call("GET", "shop-b", "/v1/items", key), 401, "invalid_key")
	a.refused(a.call("GET", "shop-a", "/v1/items", ""), 401, "invalid_key")
	a.refused(a.call("GET", "shop-a", "/v1/items", rec.ID+"|wrong"), 401, "invalid_key")

	// another account can neither see nor delete it
	ctx := stdcontext.Background()
	if _, err := a.keys.Find(ctx, "shop-b", rec.ID); !errors.Is(err, apikeys.ErrNotFound) {
		t.Fatalf("found by another account: %v", err)
	}
	if err := a.keys.Delete(ctx, "shop-b", rec.ID); !errors.Is(err, apikeys.ErrNotFound) {
		t.Fatalf("deleted by another account: %v", err)
	}
	if err := a.keys.Delete(ctx, "shop-a", rec.ID); err != nil {
		t.Fatal(err)
	}
	a.refused(a.call("GET", "shop-a", "/v1/items", key), 401, "invalid_key")
	if left, err := a.keys.List(ctx, "shop-a"); err != nil || len(left) != 0 {
		t.Fatalf("a deleted key is still listed: %v %v", left, err)
	}
}

func TestThePlanDecidesOnEveryRequest(t *testing.T) {
	a := newAPI(t, nil)
	key, _ := a.key("shop-a", "items:read")
	a.off["shop-a"] = true
	a.refused(a.call("GET", "shop-a", "/v1/items", key), 403, "not_in_plan")
	a.off["shop-a"] = false
	if got := a.call("GET", "shop-a", "/v1/items", key); got.Code != 200 {
		t.Fatalf("the key did not come back with the plan: %d", got.Code)
	}
}

func TestSpeedLimitIsPerKey(t *testing.T) {
	a := newAPI(t, func(c *apikeys.Config) { c.PerMinute = 2 })
	one, _ := a.key("shop-a", "items:read")
	two, _ := a.key("shop-a", "items:read")
	for range 2 {
		if got := a.call("GET", "shop-a", "/v1/items", one); got.Code != 200 {
			t.Fatalf("within the limit: %d", got.Code)
		}
	}
	got := a.call("GET", "shop-a", "/v1/items", one)
	a.refused(got, 429, "too_many_requests")
	if got.Header().Get("Retry-After") == "" || got.Header().Get("X-RateLimit-Limit") != "2" {
		t.Fatalf("headers: %v", got.Header())
	}
	if got := a.call("GET", "shop-a", "/v1/items", two); got.Code != 200 {
		t.Fatalf("another key was slowed down too: %d", got.Code)
	}
}

func TestPages(t *testing.T) {
	a := newAPI(t, nil)
	key, _ := a.key("shop-a", "items:read")
	var seen []int64
	path := "/v1/items?limit=2"
	for range 3 {
		got := a.call("GET", "shop-a", path, key)
		for _, i := range got.Data {
			seen = append(seen, i.ID)
		}
		if got.Next == nil {
			break
		}
		path = "/v1/items?limit=2&cursor=" + *got.Next
	}
	if len(seen) != 5 || seen[0] != 1 || seen[4] != 5 {
		t.Fatalf("walked %v", seen)
	}
	for _, bad := range []string{"limit=0", "limit=101", "limit=x", "cursor=x", "cursor=-1"} {
		a.refused(a.call("GET", "shop-a", "/v1/items?"+bad, key), 422, "invalid")
	}
}

func TestCreateChecks(t *testing.T) {
	a := newAPI(t, func(c *apikeys.Config) { c.MaxKeys = 1 })
	ctx, read := stdcontext.Background(), []string{"items:read"}
	for name, c := range map[string]struct {
		name    string
		scopes  []string
		expires time.Time
	}{
		"no name":      {" ", read, time.Time{}},
		"long name":    {strings.Repeat("a", 101), read, time.Time{}},
		"no scopes":    {"Website", nil, time.Time{}},
		"every scope":  {"Website", []string{"*"}, time.Time{}},
		"already over": {"Website", read, time.Now().Add(-time.Hour)},
	} {
		if _, _, err := a.keys.Create(ctx, "shop-a", c.name, c.scopes, c.expires); err == nil {
			t.Errorf("%s: made a key", name)
		}
	}
	a.key("shop-a", "items:read")
	if _, _, err := a.keys.Create(ctx, "shop-a", "Second", read, time.Time{}); !errors.Is(err, apikeys.ErrTooMany) {
		t.Fatalf("over the limit: %v", err)
	}
	a.key("shop-b", "items:read") // the limit is per account
}

func TestConfiguration(t *testing.T) {
	ok := apikeys.Config{Store: tokens.NewMemoryStore(), Owner: func(*context.Context) string { return "a" }, Scopes: []apikeys.Scope{{Key: "x"}}}
	star, twice, none := ok, ok, ok
	star.Scopes = []apikeys.Scope{{Key: "*"}}
	twice.Scopes = []apikeys.Scope{{Key: "x"}, {Key: "x"}}
	none.Owner = nil
	for name, cfg := range map[string]apikeys.Config{"star": star, "twice": twice, "no owner": none} {
		if _, err := apikeys.New(cfg); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	keys, err := apikeys.New(ok)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if recover() == nil {
			t.Error("a route with an unknown scope was accepted")
		}
	}()
	keys.Protect("y")
}
