package oauth_test

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"reflect"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/golaravel/golaravel/pkg/auth"
	"github.com/golaravel/golaravel/pkg/golaravel"
	"github.com/golaravel/golaravel/pkg/mcp"
	"github.com/golaravel/golaravel/pkg/mcp/oauth"
	"github.com/golaravel/golaravel/pkg/ratelimit"
)

const clientRedirect = "https://client.example/cb"

var totpMgr = auth.NewTOTPManager()

type env struct {
	t      *testing.T
	base   string // http://127.0.0.1:port
	app    *oauth.Server
	plat   *oauth.Server
	store  *oauth.MemoryStore
	totp   string // bob's secret
	audits []string
}

type users map[string]struct {
	pw, tenant, totp string
}

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// newEnv mounts two connectors on one app: /app/mcp and /platform/mcp,
// sharing one store.
func newEnv(t *testing.T, tweak func(*oauth.Options)) *env {
	t.Helper()
	_ = ratelimit.Clear()
	e := &env{t: t, store: oauth.NewMemoryStore()}
	e.totp, _ = totpMgr.GenerateSecret()
	us := users{"alice@x.test": {"pw-alice", "t1", ""}, "bob@x.test": {"pw-bob", "t1", e.totp}, "off@x.test": {"pw-off", "free", ""}}
	signIn := oauth.PasswordSignIn(oauth.PasswordSignInOptions{
		Secret: []byte(strings.Repeat("k", 32)),
		Check: func(ctx context.Context, r *http.Request, email, pw string) (*oauth.Identity, error) {
			u, ok := us[email]
			if !ok || u.pw != pw {
				return nil, errors.New("bad")
			}
			return &oauth.Identity{UserID: strings.Split(email, "@")[0], TenantID: u.tenant, Name: email}, nil
		},
		TOTPSecret: func(ctx context.Context, id *oauth.Identity) string { return us[id.Email].totp },
	})
	app := golaravel.New()
	for _, panel := range []string{"app", "platform"} {
		o := oauth.Options{
			Store: e.store, ResourcePath: "/" + panel + "/mcp", Base: "/" + panel, Panel: panel, SignIn: signIn, Logger: quiet(),
			Brand: func(*http.Request) oauth.Brand { return oauth.Brand{Name: "Acme", PrimaryColor: "#123456"} },
			Enabled: func(ctx context.Context, id *oauth.Identity) error {
				if id.TenantID == "free" {
					return errors.New("The AI connector is not in your plan.")
				}
				return nil
			},
		}
		if tweak != nil {
			tweak(&o)
		}
		as := oauth.New(o)
		srv := mcp.NewServer(mcp.Options{Authenticate: as.Authenticate, Logger: quiet()})
		srv.Register(mcp.Set{Tools: []mcp.Tool{{
			Name: "whoami", Annotations: mcp.Annotations{ReadOnly: true},
			Handle: func(ctx context.Context, c *mcp.Caller, a mcp.Args) (mcp.Result, error) {
				return mcp.Text(fmt.Sprintf("%s@%s via %s (%s)", c.UserID(), c.TenantID, c.ClientName, strings.Join(c.Scopes, ","))), nil
			},
		}}})
		oauth.MountConnector(app, as, srv)
		if panel == "app" {
			e.app = as
		} else {
			e.plat = as
		}
	}
	hs := httptest.NewServer(app)
	t.Cleanup(hs.Close)
	e.base = hs.URL
	return e
}

// browser follows redirects on our host only and keeps cookies.
func (e *env) browser() *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar, CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if !strings.HasPrefix(req.URL.String(), e.base) {
			return http.ErrUseLastResponse
		}
		return nil
	}}
}

func (e *env) getJSON(path string) map[string]any {
	e.t.Helper()
	res, err := http.Get(e.base + path)
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	var m map[string]any
	if res.StatusCode != 200 || json.NewDecoder(res.Body).Decode(&m) != nil {
		e.t.Fatalf("GET %s: %d", path, res.StatusCode)
	}
	return m
}

func (e *env) register(panel string, uris ...string) (string, int) {
	e.t.Helper()
	if len(uris) == 0 {
		uris = []string{clientRedirect}
	}
	body, _ := json.Marshal(map[string]any{"client_name": "Claude", "redirect_uris": uris})
	res, err := http.Post(e.base+"/"+panel+"/oauth/register", "application/json", strings.NewReader(string(body)))
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	var m map[string]any
	_ = json.NewDecoder(res.Body).Decode(&m)
	id, _ := m["client_id"].(string)
	return id, res.StatusCode
}

func pkce() (verifier, challenge string) {
	verifier = strings.Repeat("v", 20) + fmt.Sprint(time.Now().UnixNano()) + strings.Repeat("w", 20)
	sum := sha256.Sum256([]byte(verifier))
	return verifier, base64.RawURLEncoding.EncodeToString(sum[:])
}

func authorizeURL(base, panel, clientID, challenge string, extra url.Values) string {
	q := url.Values{"client_id": {clientID}, "redirect_uri": {clientRedirect}, "response_type": {"code"},
		"code_challenge": {challenge}, "code_challenge_method": {"S256"}, "state": {"st8"}, "scope": {"read write"}}
	for k, v := range extra {
		q[k] = v
	}
	return base + "/" + panel + "/oauth/authorize?" + q.Encode()
}

var reCSRF = regexp.MustCompile(`name="csrf_token" value="([^"]+)"`)
var rePending = regexp.MustCompile(`name="pending" value="([^"]+)"`)

func read(t *testing.T, res *http.Response) string {
	t.Helper()
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return string(b)
}

func csrfOf(t *testing.T, page string) string {
	t.Helper()
	m := reCSRF.FindStringSubmatch(page)
	if m == nil {
		t.Fatalf("no csrf token in page: %.400s", page)
	}
	return m[1]
}

// signIn opens the authorize URL, signs in and returns the consent page.
func (e *env) signIn(b *http.Client, authURL, email, pw string) string {
	e.t.Helper()
	res, err := b.Get(authURL)
	if err != nil {
		e.t.Fatal(err)
	}
	page := read(e.t, res)
	if !strings.Contains(page, `name="signin_step" value="password"`) {
		e.t.Fatalf("no sign-in form: %.400s", page)
	}
	res, err = b.PostForm(authURL, url.Values{"csrf_token": {csrfOf(e.t, page)}, "signin_step": {"password"}, "email": {email}, "password": {pw}})
	if err != nil {
		e.t.Fatal(err)
	}
	return read(e.t, res)
}

// decide posts the consent decision and returns the redirect to the client.
func (e *env) decide(b *http.Client, authURL, consent, decision string) *url.URL {
	e.t.Helper()
	res, err := b.PostForm(authURL, url.Values{"csrf_token": {csrfOf(e.t, consent)}, "decision": {decision}})
	if err != nil {
		e.t.Fatal(err)
	}
	read(e.t, res)
	if res.StatusCode != http.StatusFound {
		e.t.Fatalf("decision: %d", res.StatusCode)
	}
	u, _ := url.Parse(res.Header.Get("Location"))
	return u
}

// connect runs the whole browser part and returns the code.
func (e *env) connect(panel, clientID, challenge, email, pw string) string {
	e.t.Helper()
	b := e.browser()
	au := authorizeURL(e.base, panel, clientID, challenge, nil)
	consent := e.signIn(b, au, email, pw)
	if !strings.Contains(consent, "Connect Claude?") {
		e.t.Fatalf("no consent page: %.600s", consent)
	}
	u := e.decide(b, au, consent, "allow")
	if !strings.HasPrefix(u.String(), clientRedirect) || u.Query().Get("state") != "st8" || u.Query().Get("iss") != e.base+"/"+panel {
		e.t.Fatalf("redirect %s", u)
	}
	return u.Query().Get("code")
}

func (e *env) token(panel string, form url.Values) (map[string]any, int) {
	e.t.Helper()
	res, err := http.PostForm(e.base+"/"+panel+"/oauth/token", form)
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	var m map[string]any
	_ = json.NewDecoder(res.Body).Decode(&m)
	if res.Header.Get("Cache-Control") != "no-store" {
		e.t.Error("token response is cacheable")
	}
	return m, res.StatusCode
}

func (e *env) exchange(panel, clientID, code, verifier string) (access, refresh string, m map[string]any, status int) {
	e.t.Helper()
	m, status = e.token(panel, url.Values{"grant_type": {"authorization_code"}, "code": {code}, "client_id": {clientID},
		"redirect_uri": {clientRedirect}, "code_verifier": {verifier}})
	access, _ = m["access_token"].(string)
	refresh, _ = m["refresh_token"].(string)
	return
}

// whoami calls the connector's tool; it returns the text, or the HTTP
// status when the request is refused.
func (e *env) whoami(panel, token string) (string, int, http.Header) {
	e.t.Helper()
	req, _ := http.NewRequest(http.MethodPost, e.base+"/"+panel+"/mcp",
		strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"whoami","arguments":{}}}`))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	var out struct {
		Result struct {
			Content []struct{ Text string } `json:"content"`
		} `json:"result"`
	}
	_ = json.NewDecoder(res.Body).Decode(&out)
	if len(out.Result.Content) == 0 {
		return "", res.StatusCode, res.Header
	}
	return out.Result.Content[0].Text, res.StatusCode, res.Header
}

func TestDiscovery(t *testing.T) {
	e := newEnv(t, nil)
	prm := e.getJSON("/.well-known/oauth-protected-resource/app/mcp")
	if prm["resource"] != e.base+"/app/mcp" || prm["authorization_servers"].([]any)[0] != e.base+"/app" || prm["resource_name"] != "Acme" {
		t.Fatalf("prm %v", prm)
	}
	for _, p := range []string{"/.well-known/oauth-authorization-server/app", "/app/.well-known/oauth-authorization-server"} {
		as := e.getJSON(p)
		if as["issuer"] != e.base+"/app" || as["token_endpoint"] != e.base+"/app/oauth/token" || as["registration_endpoint"] != e.base+"/app/oauth/register" ||
			as["code_challenge_methods_supported"].([]any)[0] != "S256" || as["revocation_endpoint"] != e.base+"/app/oauth/revoke" {
			t.Fatalf("%s: %v", p, as)
		}
	}
	// The connector's 401 points at its own metadata.
	_, status, h := e.whoami("app", "nope")
	if status != 401 || !strings.Contains(h.Get("WWW-Authenticate"), `resource_metadata="`+e.base+`/.well-known/oauth-protected-resource/app/mcp"`) {
		t.Fatalf("challenge %d %q", status, h.Get("WWW-Authenticate"))
	}
}

func TestFullFlowWithRefreshRotationAndReuse(t *testing.T) {
	e := newEnv(t, nil)
	cid, status := e.register("app")
	if status != 201 || !strings.HasPrefix(cid, "mcpc_") {
		t.Fatalf("register %d %s", status, cid)
	}
	verifier, challenge := pkce()
	code := e.connect("app", cid, challenge, "alice@x.test", "pw-alice")
	access, refresh, m, status := e.exchange("app", cid, code, verifier)
	if status != 200 || !strings.HasPrefix(access, "mcpa_") || !strings.HasPrefix(refresh, "mcpr_") || m["token_type"] != "Bearer" || m["scope"] != "read write" || m["expires_in"] != float64(3600) {
		t.Fatalf("exchange %d %v", status, m)
	}
	if got, _, _ := e.whoami("app", access); got != "alice@t1 via Claude (read,write)" {
		t.Fatalf("whoami %q", got)
	}

	// The code works once.
	if _, _, m, status := e.exchange("app", cid, code, verifier); status != 400 || m["error"] != "invalid_grant" {
		t.Fatalf("code reuse %d %v", status, m)
	}

	// Refresh rotates both tokens; the old access token stops working.
	m, status = e.token("app", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}, "client_id": {cid}})
	access2, _ := m["access_token"].(string)
	refresh2, _ := m["refresh_token"].(string)
	if status != 200 || access2 == access || refresh2 == refresh || refresh2 == "" {
		t.Fatalf("refresh %d %v", status, m)
	}
	if _, st, _ := e.whoami("app", access); st != 401 {
		t.Fatalf("old access after refresh: %d", st)
	}
	if got, _, _ := e.whoami("app", access2); !strings.HasPrefix(got, "alice@t1") {
		t.Fatalf("new access %q", got)
	}

	// Presenting the replaced refresh token again revokes the connection.
	m, status = e.token("app", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}, "client_id": {cid}})
	if status != 400 || !strings.Contains(fmt.Sprint(m["error_description"]), "revoked") {
		t.Fatalf("reuse %d %v", status, m)
	}
	if _, st, _ := e.whoami("app", access2); st != 401 {
		t.Fatalf("access after reuse: %d", st)
	}
	if _, status = e.token("app", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh2}}); status != 400 {
		t.Fatalf("refresh after reuse: %d", status)
	}
	toks, _ := e.store.Tokens(context.Background(), oauth.TokenFilter{UserID: "alice"})
	if len(toks) != 1 || toks[0].RevokedAt.IsZero() || toks[0].Panel != "app" || toks[0].ClientName != "Claude" {
		t.Fatalf("stored %+v", toks)
	}
}

func TestRevocationEndpoint(t *testing.T) {
	e := newEnv(t, nil)
	cid, _ := e.register("app")
	v, ch := pkce()
	access, refresh, _, _ := e.exchange("app", cid, e.connect("app", cid, ch, "alice@x.test", "pw-alice"), v)
	res, _ := http.PostForm(e.base+"/app/oauth/revoke", url.Values{"token": {refresh}, "client_id": {cid}})
	if res.StatusCode != 200 {
		t.Fatalf("revoke %d", res.StatusCode)
	}
	if _, st, _ := e.whoami("app", access); st != 401 {
		t.Fatalf("access after revoke: %d", st)
	}
	// Unknown tokens also answer 200 (RFC 7009).
	if res, _ := http.PostForm(e.base+"/app/oauth/revoke", url.Values{"token": {"nope"}}); res.StatusCode != 200 {
		t.Fatalf("unknown: %d", res.StatusCode)
	}
}

func TestPKCEFailures(t *testing.T) {
	e := newEnv(t, nil)
	cid, _ := e.register("app")
	v, ch := pkce()
	for name, verifier := range map[string]string{"wrong": strings.Repeat("x", 50), "missing": "", "short": "abc"} {
		code := e.connect("app", cid, ch, "alice@x.test", "pw-alice")
		if _, _, m, st := e.exchange("app", cid, code, verifier); st != 400 || m["error"] != "invalid_grant" {
			t.Fatalf("%s: %d %v", name, st, m)
		}
	}
	// A failed exchange burns the code.
	code := e.connect("app", cid, ch, "alice@x.test", "pw-alice")
	e.exchange("app", cid, code, "x")
	if _, _, _, st := e.exchange("app", cid, code, v); st != 400 {
		t.Fatalf("code reusable after a failed exchange: %d", st)
	}

	// The authorize request must use S256.
	b := e.browser()
	for name, extra := range map[string]url.Values{
		"plain":    {"code_challenge_method": {"plain"}},
		"none":     {"code_challenge_method": {""}},
		"short":    {"code_challenge": {"abc"}},
		"token":    {"response_type": {"token"}},
		"scope":    {"scope": {"admin"}},
		"resource": {"resource": {"https://evil.example/mcp"}},
	} {
		res, err := b.Get(authorizeURL(e.base, "app", cid, ch, extra))
		if err != nil {
			t.Fatal(err)
		}
		read(t, res)
		loc, _ := url.Parse(res.Header.Get("Location"))
		if res.StatusCode != 302 || !strings.HasPrefix(loc.String(), clientRedirect) || loc.Query().Get("error") == "" || loc.Query().Get("state") != "st8" {
			t.Fatalf("%s: %d %s", name, res.StatusCode, loc)
		}
	}
}

func TestCodeExpiryAndClientMismatch(t *testing.T) {
	e := newEnv(t, func(o *oauth.Options) { o.CodeTTL = 100 * time.Millisecond })
	cid, _ := e.register("app")
	other, _ := e.register("app")
	v, ch := pkce()
	code := e.connect("app", cid, ch, "alice@x.test", "pw-alice")
	if _, _, m, st := e.exchange("app", other, code, v); st != 400 || !strings.Contains(fmt.Sprint(m["error_description"]), "client_id") {
		t.Fatalf("other client: %d %v", st, m)
	}
	code = e.connect("app", cid, ch, "alice@x.test", "pw-alice")
	time.Sleep(150 * time.Millisecond)
	if _, _, m, st := e.exchange("app", cid, code, v); st != 400 || !strings.Contains(fmt.Sprint(m["error_description"]), "expired") {
		t.Fatalf("expired: %d %v", st, m)
	}
}

func TestAudienceBinding(t *testing.T) {
	e := newEnv(t, nil)
	cid, _ := e.register("app")
	v, ch := pkce()
	access, refresh, _, _ := e.exchange("app", cid, e.connect("app", cid, ch, "alice@x.test", "pw-alice"), v)

	// A token for /app/mcp does not work on /platform/mcp...
	if _, st, _ := e.whoami("platform", access); st != 401 {
		t.Fatalf("other connector: %d", st)
	}
	// ...nor can it be refreshed there, nor a code exchanged there.
	if m, st := e.token("platform", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}}); st != 400 || !strings.Contains(fmt.Sprint(m["error_description"]), "another connector") {
		t.Fatalf("refresh elsewhere: %d %v", st, m)
	}
	code := e.connect("app", cid, ch, "alice@x.test", "pw-alice")
	if _, _, m, st := e.exchange("platform", cid, code, v); st != 400 || !strings.Contains(fmt.Sprint(m["error_description"]), "another connector") {
		t.Fatalf("code elsewhere: %d %v", st, m)
	}
	// Another host (custom domain) is another audience.
	req, _ := http.NewRequest(http.MethodPost, e.base+"/app/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	req.Host = "shop.example.com"
	req.Header.Set("Authorization", "Bearer "+access)
	res, _ := http.DefaultClient.Do(req)
	if res.StatusCode != 401 {
		t.Fatalf("other host: %d", res.StatusCode)
	}
	// The matching resource parameter is accepted.
	code = e.connect("app", cid, ch, "alice@x.test", "pw-alice")
	if _, st := e.token("app", url.Values{"grant_type": {"authorization_code"}, "code": {code}, "client_id": {cid},
		"code_verifier": {v}, "resource": {e.base + "/app/mcp"}}); st != 200 {
		t.Fatalf("resource: %d", st)
	}
}

func TestAccessTokenExpiry(t *testing.T) {
	e := newEnv(t, func(o *oauth.Options) { o.AccessTTL = 100 * time.Millisecond; o.RefreshTTL = 300 * time.Millisecond })
	cid, _ := e.register("app")
	v, ch := pkce()
	access, refresh, _, _ := e.exchange("app", cid, e.connect("app", cid, ch, "alice@x.test", "pw-alice"), v)
	time.Sleep(150 * time.Millisecond)
	if _, st, _ := e.whoami("app", access); st != 401 {
		t.Fatalf("expired access: %d", st)
	}
	m, st := e.token("app", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}})
	if st != 200 {
		t.Fatalf("refresh %d %v", st, m)
	}
	time.Sleep(350 * time.Millisecond)
	if m, st := e.token("app", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {m["refresh_token"].(string)}}); st != 400 || !strings.Contains(fmt.Sprint(m["error_description"]), "expired") {
		t.Fatalf("expired refresh: %d %v", st, m)
	}
}

func TestConsentProtections(t *testing.T) {
	e := newEnv(t, nil)
	cid, _ := e.register("app")
	_, ch := pkce()
	au := authorizeURL(e.base, "app", cid, ch, nil)

	// Pages cannot be framed or cached.
	res, _ := http.Get(au)
	read(t, res)
	if res.Header.Get("X-Frame-Options") != "DENY" || res.Header.Get("Cache-Control") != "no-store" || !strings.Contains(res.Header.Get("Content-Security-Policy"), "frame-ancestors 'none'") {
		t.Fatalf("headers %v", res.Header)
	}

	b := e.browser()
	consent := e.signIn(b, au, "alice@x.test", "pw-alice")
	if !strings.Contains(consent, "make changes") || !strings.Contains(consent, "client.example") {
		t.Fatalf("consent page: %.600s", consent)
	}
	// Without the CSRF token nothing is granted.
	res, _ = b.PostForm(au, url.Values{"decision": {"allow"}})
	page := read(t, res)
	if res.StatusCode != 200 || !strings.Contains(page, "expired") {
		t.Fatalf("no csrf: %d %.300s", res.StatusCode, page)
	}
	res, _ = b.PostForm(au, url.Values{"decision": {"allow"}, "csrf_token": {strings.Repeat("a", 32)}})
	if read(t, res); res.StatusCode != 200 {
		t.Fatalf("wrong csrf: %d", res.StatusCode)
	}
	// A cross-site POST has no cookies at all (SameSite=Lax).
	res, _ = http.PostForm(au, url.Values{"decision": {"allow"}, "csrf_token": {csrfOf(t, consent)}})
	if body := read(t, res); res.StatusCode != 200 || !strings.Contains(body, "signin_step") {
		t.Fatalf("cookie-less post: %d", res.StatusCode)
	}
	// Deny goes back with access_denied.
	if u := e.decide(b, au, consent, "deny"); u.Query().Get("error") != "access_denied" || u.Query().Get("code") != "" {
		t.Fatalf("deny %s", u)
	}

	// Read-only requests say so.
	ro := authorizeURL(e.base, "app", cid, ch, url.Values{"scope": {"read"}})
	res, _ = b.Get(ro)
	if page := read(t, res); strings.Contains(page, "make changes") {
		t.Fatal("read-only consent offers changes")
	}

	// Unknown clients and mismatched redirects get a page, never a redirect.
	for name, u := range map[string]string{
		"client":   authorizeURL(e.base, "app", "nope", ch, nil),
		"redirect": authorizeURL(e.base, "app", cid, ch, url.Values{"redirect_uri": {"https://evil.example/cb"}}),
	} {
		res, _ := b.Get(u)
		read(t, res)
		if res.StatusCode != 400 || res.Header.Get("Location") != "" {
			t.Fatalf("%s: %d %s", name, res.StatusCode, res.Header.Get("Location"))
		}
	}
}

func TestEnabledAtSignIn(t *testing.T) {
	e := newEnv(t, nil)
	cid, _ := e.register("app")
	_, ch := pkce()
	au := authorizeURL(e.base, "app", cid, ch, nil)
	b := e.browser()
	consent := e.signIn(b, au, "off@x.test", "pw-off")
	if !strings.Contains(consent, "not in your plan") || strings.Contains(consent, `value="allow"`) {
		t.Fatalf("disabled consent: %.600s", consent)
	}
	if u := e.decide(b, au, consent, "allow"); u.Query().Get("error") != "access_denied" || u.Query().Get("code") != "" {
		t.Fatalf("forced allow: %s", u)
	}
}

func TestSignInFailuresAndTwoFactor(t *testing.T) {
	e := newEnv(t, nil)
	cid, _ := e.register("app")
	v, ch := pkce()
	au := authorizeURL(e.base, "app", cid, ch, nil)

	b := e.browser()
	if page := e.signIn(b, au, "alice@x.test", "wrong"); !strings.Contains(page, "Wrong email or password") {
		t.Fatalf("wrong password: %.300s", page)
	}

	// Bob has 2FA: password, then a code.
	page := e.signIn(b, au, "bob@x.test", "pw-bob")
	pending := rePending.FindStringSubmatch(page)
	if pending == nil {
		t.Fatalf("no code step: %.400s", page)
	}
	post := func(code string) string {
		res, _ := b.PostForm(au, url.Values{"csrf_token": {csrfOf(t, page)}, "signin_step": {"totp"}, "pending": {pending[1]}, "code": {code}})
		return read(t, res)
	}
	if p := post("000000"); !strings.Contains(p, "Wrong code") {
		t.Fatalf("wrong code: %.300s", p)
	}
	// A forged pending token does not skip the password.
	res, _ := b.PostForm(au, url.Values{"csrf_token": {csrfOf(t, page)}, "signin_step": {"totp"}, "pending": {"eyJ1IjoiYm9iIn0.AAAA"}, "code": {"1"}})
	if p := read(t, res); !strings.Contains(p, "expired") {
		t.Fatalf("forged pending: %.300s", p)
	}
	code, _ := totpMgr.GenerateCode(e.totp)
	consent := post(code)
	if !strings.Contains(consent, "Connect Claude?") {
		t.Fatalf("after code: %.400s", consent)
	}
	u := e.decide(b, au, consent, "allow")
	if access, _, _, st := e.exchange("app", cid, u.Query().Get("code"), v); st != 200 {
		t.Fatalf("exchange %d", st)
	} else if got, _, _ := e.whoami("app", access); !strings.HasPrefix(got, "bob@t1") {
		t.Fatalf("whoami %q", got)
	}
}

func TestSignInThrottle(t *testing.T) {
	e := newEnv(t, nil)
	cid, _ := e.register("app")
	_, ch := pkce()
	au := authorizeURL(e.base, "app", cid, ch, nil)
	b := e.browser()
	for i := 0; i < 5; i++ {
		e.signIn(b, au, "alice@x.test", "wrong")
	}
	if page := e.signIn(b, au, "alice@x.test", "pw-alice"); !strings.Contains(page, "Too many attempts") {
		t.Fatalf("not throttled: %.300s", page)
	}
}

func TestRegistration(t *testing.T) {
	e := newEnv(t, func(o *oauth.Options) { o.RegisterLimit = 3 })
	for _, bad := range [][]string{
		{"http://evil.example/cb"}, {"https://a.example/cb#frag"}, {"javascript:alert(1)"}, {"cursor://cb"}, strings.Split(strings.Repeat("https://a.example/cb ", 11), " ")[:11],
		{"https://user:pw@a.example/cb"},
	} {
		if _, st := e.register("app", bad...); st != 400 {
			t.Fatalf("%v accepted: %d", bad, st)
		}
		_ = ratelimit.Clear()
	}
	_ = ratelimit.Clear()
	for _, good := range []string{"https://claude.ai/api/mcp/auth_callback", "http://localhost:6274/cb", "http://127.0.0.1:33418/", "http://[::1]:8080/cb"} {
		if _, st := e.register("app", good); st != 201 {
			t.Fatalf("%s refused: %d", good, st)
		}
		_ = ratelimit.Clear()
	}
	for i := 0; i < 3; i++ {
		if _, st := e.register("app"); st != 201 {
			t.Fatalf("register %d: %d", i, st)
		}
	}
	if _, st := e.register("app"); st != http.StatusTooManyRequests {
		t.Fatalf("rate limit: %d", st)
	}
}

func TestStaticTokens(t *testing.T) {
	e := newEnv(t, nil)
	ctx := context.Background()
	alice := oauth.Identity{UserID: "alice", TenantID: "t1"}
	secret, tok, err := e.app.CreateStaticToken(ctx, oauth.StaticToken{Identity: alice, Audience: e.base + "/app/mcp", Scopes: []string{"read"}, Label: "Cursor"})
	if err != nil || !strings.HasPrefix(secret, "mcps_") || !tok.Static() {
		t.Fatalf("%v %+v", err, tok)
	}
	if got, _, _ := e.whoami("app", secret); got != "alice@t1 via Cursor (read)" {
		t.Fatalf("whoami %q", got)
	}
	if _, st, _ := e.whoami("platform", secret); st != 401 {
		t.Fatalf("other connector: %d", st)
	}
	if _, _, err := e.app.CreateStaticToken(ctx, oauth.StaticToken{Identity: alice, Audience: "x", Scopes: []string{"admin"}}); err == nil {
		t.Fatal("unknown scope accepted")
	}
	// Expired static tokens stop working.
	expired, _, _ := e.app.CreateStaticToken(ctx, oauth.StaticToken{Identity: alice, Audience: e.base + "/app/mcp", ExpiresAt: time.Now().Add(-time.Second)})
	if _, st, _ := e.whoami("app", expired); st != 401 {
		t.Fatalf("expired static: %d", st)
	}
	// Only the owner revokes from their Connected apps page.
	if err := e.app.Revoke(ctx, tok.ID, "mallory"); !errors.Is(err, oauth.ErrNotFound) {
		t.Fatalf("other user revoked: %v", err)
	}
	if err := e.app.Revoke(ctx, tok.ID, "alice"); err != nil {
		t.Fatal(err)
	}
	if _, st, _ := e.whoami("app", secret); st != 401 {
		t.Fatalf("revoked static: %d", st)
	}
	// A static token cannot be refreshed.
	if _, st := e.token("app", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {secret}}); st != 400 {
		t.Fatalf("refresh static: %d", st)
	}
}

func TestUserHookAndLastUse(t *testing.T) {
	disabled := map[string]bool{}
	e := newEnv(t, func(o *oauth.Options) {
		o.User = func(ctx context.Context, t *oauth.Token) (auth.Authenticatable, error) {
			if disabled[t.UserID] {
				return nil, errors.New("user is disabled")
			}
			return &auth.SimpleUser{ID: t.UserID, Email: t.UserID + "@x.test"}, nil
		}
	})
	secret, tok, _ := e.app.CreateStaticToken(context.Background(), oauth.StaticToken{Identity: oauth.Identity{UserID: "alice"}, Audience: e.base + "/app/mcp"})
	if got, _, _ := e.whoami("app", secret); !strings.HasPrefix(got, "alice@") {
		t.Fatalf("%q", got)
	}
	got, _ := e.store.Token(context.Background(), tok.ID)
	if got.LastIP != "127.0.0.1" || got.LastUsedAt.IsZero() {
		t.Fatalf("last use %+v", got)
	}
	disabled["alice"] = true
	if _, st, _ := e.whoami("app", secret); st != 401 {
		t.Fatalf("disabled user: %d", st)
	}
}

func TestPrune(t *testing.T) {
	e := newEnv(t, nil)
	if err := e.app.Prune(context.Background()); err != nil {
		t.Fatal(err)
	}
}

func TestNewPanicsWithoutRequiredOptions(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("no panic")
		}
	}()
	oauth.New(oauth.Options{})
}

func TestAliasPath(t *testing.T) {
	e := newEnv(t, func(o *oauth.Options) {
		if o.Panel == "app" {
			o.AliasPaths = []string{"/mcp"}
		}
	})
	prm := e.getJSON("/.well-known/oauth-protected-resource/mcp")
	if prm["resource"] != e.base+"/mcp" || prm["authorization_servers"].([]any)[0] != e.base+"/app" {
		t.Fatalf("alias prm %v", prm)
	}
	if as := e.getJSON("/.well-known/oauth-authorization-server"); as["issuer"] != e.base+"/app" {
		t.Fatalf("root metadata %v", as)
	}
	// The challenge at the alias points at the alias's metadata.
	req, _ := http.NewRequest(http.MethodPost, e.base+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}`))
	res, _ := http.DefaultClient.Do(req)
	read(t, res)
	if res.StatusCode != 401 || !strings.Contains(res.Header.Get("WWW-Authenticate"), e.base+"/.well-known/oauth-protected-resource/mcp") {
		t.Fatalf("alias challenge %d %q", res.StatusCode, res.Header.Get("WWW-Authenticate"))
	}

	// An app that connected to /mcp gets a token for /mcp that works at
	// both paths of the connector, and nowhere else.
	cid, _ := e.register("app")
	v, ch := pkce()
	b := e.browser()
	au := authorizeURL(e.base, "app", cid, ch, url.Values{"resource": {e.base + "/mcp"}})
	u := e.decide(b, au, e.signIn(b, au, "alice@x.test", "pw-alice"), "allow")
	m, st := e.token("app", url.Values{"grant_type": {"authorization_code"}, "code": {u.Query().Get("code")}, "client_id": {cid},
		"code_verifier": {v}, "resource": {e.base + "/mcp"}})
	access, _ := m["access_token"].(string)
	if st != 200 || access == "" {
		t.Fatalf("token %d %v", st, m)
	}
	toks, _ := e.store.Tokens(context.Background(), oauth.TokenFilter{UserID: "alice"})
	if len(toks) != 1 || toks[0].Audience != e.base+"/mcp" {
		t.Fatalf("audience %+v", toks)
	}
	for _, path := range []string{"/mcp", "/app/mcp"} {
		req, _ := http.NewRequest(http.MethodPost, e.base+path, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"whoami"}}`))
		req.Header.Set("Authorization", "Bearer "+access)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		if body := read(t, res); res.StatusCode != 200 || !strings.Contains(body, "alice@t1") {
			t.Fatalf("%s: %d %s", path, res.StatusCode, body)
		}
	}
	if _, st, _ := e.whoami("platform", access); st != 401 {
		t.Fatalf("platform accepted an app token: %d", st)
	}
	// A resource that is neither the connector nor its alias is refused.
	res, _ = b.Get(authorizeURL(e.base, "app", cid, ch, url.Values{"resource": {e.base + "/other"}}))
	read(t, res)
	if loc, _ := url.Parse(res.Header.Get("Location")); loc.Query().Get("error") != "invalid_target" {
		t.Fatalf("other resource: %s", loc)
	}
	// The platform connector has no alias.
	if r, _ := http.Get(e.base + "/.well-known/oauth-protected-resource/platform/mcp"); r.StatusCode != 200 {
		t.Fatalf("platform prm %d", r.StatusCode)
	}
}

func TestConsentAreas(t *testing.T) {
	e := newEnv(t, func(o *oauth.Options) {
		o.Areas = func(r *http.Request, id *oauth.Identity) ([]oauth.Area, string) {
			if id.UserID == "bob" {
				return nil, "AI is switched off for your role."
			}
			return []oauth.Area{{Key: "sales", Label: "Sales", Change: true}, {Key: "finance", Label: "Finance"}}, ""
		}
	})
	cid, _ := e.register("app")
	v, ch := pkce()
	b := e.browser()
	au := authorizeURL(e.base, "app", cid, ch, nil)
	consent := e.signIn(b, au, "alice@x.test", "pw-alice")
	for _, want := range []string{`name="area" value="sales"`, `name="area" value="finance"`, "Sales <span", "(see and change)", "only in the areas you tick"} {
		if !strings.Contains(consent, want) {
			t.Fatalf("consent lacks %q: %.1200s", want, consent)
		}
	}
	// Untick Finance.
	res, err := b.PostForm(au, url.Values{"csrf_token": {csrfOf(t, consent)}, "decision": {"allow"}, "area": {"sales"}})
	if err != nil {
		t.Fatal(err)
	}
	read(t, res)
	loc, _ := url.Parse(res.Header.Get("Location"))
	access, refresh, _, st := e.exchange("app", cid, loc.Query().Get("code"), v)
	if st != 200 {
		t.Fatalf("exchange %d", st)
	}
	tok, _ := e.store.TokenByAccess(context.Background(), oauth.Hash(access))
	if !reflect.DeepEqual(tok.AreasOff, []string{"finance"}) {
		t.Fatalf("areas off %v", tok.AreasOff)
	}
	req := httptest.NewRequest(http.MethodPost, e.base+"/app/mcp", nil)
	req.Host = strings.TrimPrefix(e.base, "http://")
	req.Header.Set("Authorization", "Bearer "+access)
	c, err := e.app.Authenticate(req)
	if err != nil || !reflect.DeepEqual(oauth.AreasOff(c), []string{"finance"}) {
		t.Fatalf("caller areas %v %v", c, err)
	}
	// Refreshing keeps them; the user can change them later, others cannot.
	if _, st := e.token("app", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}}); st != 200 {
		t.Fatalf("refresh %d", st)
	}
	if err := e.app.SetAreasOff(context.Background(), tok.ID, "mallory", nil); !errors.Is(err, oauth.ErrNotFound) {
		t.Fatalf("other user: %v", err)
	}
	if err := e.app.SetAreasOff(context.Background(), tok.ID, "alice", nil); err != nil {
		t.Fatal(err)
	}
	if tok, _ := e.store.Token(context.Background(), tok.ID); tok.AreasOff != nil {
		t.Fatalf("after set %v", tok.AreasOff)
	}

	// Read-only connections offer no changes; a notice replaces the areas.
	ro := authorizeURL(e.base, "app", cid, ch, url.Values{"scope": {"read"}})
	res, _ = b.Get(ro)
	if page := read(t, res); strings.Contains(page, "(see and change)") {
		t.Fatal("read-only consent offers changes")
	}
	nb := e.browser()
	if page := e.signIn(nb, ro, "bob@x.test", "pw-bob"); strings.Contains(page, "Connect Claude?") {
		t.Fatalf("bob has 2FA, expected the code step: %.300s", page)
	}
}

func TestStaticTokenAreas(t *testing.T) {
	e := newEnv(t, nil)
	_, tok, err := e.app.CreateStaticToken(context.Background(), oauth.StaticToken{Identity: oauth.Identity{UserID: "alice"},
		Audience: e.base + "/app/mcp", AreasOff: []string{"finance"}})
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := e.store.Token(context.Background(), tok.ID); !reflect.DeepEqual(got.AreasOff, []string{"finance"}) {
		t.Fatalf("%v", got.AreasOff)
	}
}
