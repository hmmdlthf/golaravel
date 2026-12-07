package oauth

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/golaravel/golaravel/pkg/auth"
	"github.com/golaravel/golaravel/pkg/mcp"
	"github.com/golaravel/golaravel/pkg/ratelimit"
)

// Defaults for Options.
const (
	DefaultAccessTTL     = time.Hour
	DefaultRefreshTTL    = 60 * 24 * time.Hour
	DefaultCodeTTL       = 5 * time.Minute
	DefaultRegisterLimit = 20 // registrations per IP per hour
	ClientUnusedTTL      = 30 * 24 * time.Hour
)

// Identity is who signed in on the authorize page.
type Identity struct {
	UserID   string
	TenantID string
	Name     string // shown on the consent page
	Email    string
}

// Brand is how the sign-in and consent pages and the discovery metadata
// present the app.
type Brand struct {
	Name         string
	LogoURL      string
	IconURL      string
	PrimaryColor string // CSS hex
	WebsiteURL   string
	PoweredBy    string
}

// Area is a part of the app an AI connection may be given, e.g. a menu
// group ("sales", "Sales") or a module ("themes", "Themes").
type Area struct {
	Key    string `json:"key"`
	Label  string `json:"label"`
	Change bool   `json:"change,omitempty"` // the AI may also change things here
}

// Options configures a Server: the OAuth 2.1 authorization server for one
// connector URL.
type Options struct {
	Store Store // required
	// ResourcePath is the connector's path, e.g. "/app/mcp" (required).
	// The audience of its tokens is <origin><ResourcePath>.
	ResourcePath string
	// Base is the issuer's path, e.g. "/app"; the endpoints are
	// <Base>/oauth/{register,authorize,token,revoke}. "" = the host root.
	Base string
	// Panel is stored on tokens (for Connected apps pages and audits).
	Panel string
	// Scopes the connector offers; default ["read", "write"].
	Scopes []string
	// AliasPaths are more paths the same connector is served at (e.g.
	// "/mcp" for a host's main panel). A token is issued for the URL the
	// AI app connected to and works at every path of the connector.
	AliasPaths []string

	// SignIn returns who is signed in, or renders a sign-in page (or a
	// redirect to one that comes back to r's URL) and returns false.
	// Required; PasswordSignIn is a ready one.
	SignIn func(w http.ResponseWriter, r *http.Request) (*Identity, bool)
	// Consent renders the consent page; nil uses the built-in page.
	Consent func(w http.ResponseWriter, r *http.Request, v ConsentView)
	// Brand presents the app; nil uses Options.Panel or "this app".
	Brand func(r *http.Request) Brand
	// Enabled is checked when the user signs in to connect: an error (the
	// AI connector is not in the plan) is shown and nothing is granted.
	Enabled func(ctx context.Context, id *Identity) error
	// Areas lists the areas the signed-in user's AI could use, offered as
	// checkboxes on the consent page (all ticked; the unticked ones are
	// stored on the connection as AreasOff), and an optional notice shown
	// above them (e.g. "AI is switched off for your role"). nil: no areas.
	Areas func(r *http.Request, id *Identity) (areas []Area, notice string)
	// User loads the token's user for mcp.Caller; an error refuses the
	// call (disabled user). nil uses auth.SimpleUser{ID: UserID}.
	User func(ctx context.Context, t *Token) (auth.Authenticatable, error)

	AccessTTL     time.Duration // default 1 hour
	RefreshTTL    time.Duration // default 60 days, renewed on each refresh
	CodeTTL       time.Duration // default 5 minutes
	RegisterLimit int           // client registrations per IP per hour, default 20
	// ClientIP returns the caller's IP; nil uses what Mount recorded (the
	// app's trusted-proxy rules) or RemoteAddr.
	ClientIP func(r *http.Request) string
	Logger   *slog.Logger
}

// Server is the OAuth 2.1 authorization server of one connector: discovery
// (RFC 9728, RFC 8414), dynamic client registration (RFC 7591), the
// authorization code flow with PKCE S256, refresh rotation with reuse
// detection, and revocation (RFC 7009). It also authenticates the
// connector's MCP requests (Authenticate).
type Server struct {
	o Options
}

// New returns a server. It panics without a Store, ResourcePath or SignIn:
// those are programming errors.
func New(o Options) *Server {
	if o.Store == nil || o.ResourcePath == "" || o.SignIn == nil {
		panic("oauth: Options.Store, ResourcePath and SignIn are required")
	}
	o.Base = strings.TrimSuffix(o.Base, "/")
	if len(o.Scopes) == 0 {
		o.Scopes = []string{mcp.ScopeRead, mcp.ScopeWrite}
	}
	if o.AccessTTL <= 0 {
		o.AccessTTL = DefaultAccessTTL
	}
	if o.RefreshTTL <= 0 {
		o.RefreshTTL = DefaultRefreshTTL
	}
	if o.CodeTTL <= 0 {
		o.CodeTTL = DefaultCodeTTL
	}
	if o.RegisterLimit <= 0 {
		o.RegisterLimit = DefaultRegisterLimit
	}
	return &Server{o: o}
}

// Store is the server's store, for Connected apps pages.
func (s *Server) Store() Store { return s.o.Store }

func (s *Server) logger() *slog.Logger {
	if s.o.Logger != nil {
		return s.o.Logger
	}
	return slog.Default()
}

// Audience is the connector URL tokens are bound to, for r's host.
func (s *Server) Audience(r *http.Request) string { return mcp.RequestOrigin(r) + s.o.ResourcePath }

// Audiences are every URL of the connector on r's host: Audience and the
// alias paths.
func (s *Server) Audiences(r *http.Request) []string {
	origin := mcp.RequestOrigin(r)
	out := []string{origin + s.o.ResourcePath}
	for _, a := range s.o.AliasPaths {
		out = append(out, origin+a)
	}
	return out
}

// AliasPaths are the connector's alias paths.
func (s *Server) AliasPaths() []string { return slices.Clone(s.o.AliasPaths) }

func (s *Server) isAudience(r *http.Request, aud string) bool {
	return slices.Contains(s.Audiences(r), strings.TrimSuffix(aud, "/"))
}

// prmPathFor is the protected resource metadata path of connector path p.
func prmPathFor(p string) string { return "/.well-known/oauth-protected-resource" + p }

// Issuer is the authorization server's identifier, for r's host.
func (s *Server) Issuer(r *http.Request) string { return mcp.RequestOrigin(r) + s.o.Base }

func (s *Server) endpoint(r *http.Request, name string) string { return s.Issuer(r) + "/oauth/" + name }

// Paths of the discovery documents and endpoints, for Mount.
func (s *Server) ProtectedResourcePath() string {
	return "/.well-known/oauth-protected-resource" + s.o.ResourcePath
}
func (s *Server) AuthServerMetadataPath() string {
	return "/.well-known/oauth-authorization-server" + s.o.Base
}
func (s *Server) EndpointPath(name string) string { return s.o.Base + "/oauth/" + name }

func (s *Server) brand(r *http.Request) Brand {
	var b Brand
	if s.o.Brand != nil {
		b = s.o.Brand(r)
	}
	if strings.TrimSpace(b.Name) == "" {
		b.Name = s.o.Panel
	}
	if strings.TrimSpace(b.Name) == "" {
		b.Name = "this app"
	}
	return b
}

type ipKey struct{}

func (s *Server) clientIP(r *http.Request) string {
	if s.o.ClientIP != nil {
		return s.o.ClientIP(r)
	}
	return ClientIP(r)
}

// ClientIP is the IP Mount recorded for r (the app's trusted-proxy rules),
// else RemoteAddr's host.
func ClientIP(r *http.Request) string {
	if ip, ok := r.Context().Value(ipKey{}).(string); ok && ip != "" {
		return ip
	}
	if h, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return h
	}
	return r.RemoteAddr
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func oauthError(w http.ResponseWriter, status int, code, desc string) {
	m := map[string]string{"error": code}
	if desc != "" {
		m["error_description"] = desc
	}
	writeJSON(w, status, m)
}

// ---- discovery ----

// ServeProtectedResource serves RFC 9728 metadata for the connector.
func (s *Server) ServeProtectedResource(w http.ResponseWriter, r *http.Request) {
	b := s.brand(r)
	resource := s.Audience(r)
	for _, a := range s.o.AliasPaths {
		if r.URL.Path == prmPathFor(a) {
			resource = mcp.RequestOrigin(r) + a
		}
	}
	meta := map[string]any{
		"resource":                 resource,
		"authorization_servers":    []string{s.Issuer(r)},
		"bearer_methods_supported": []string{"header"},
		"scopes_supported":         s.o.Scopes,
		"resource_name":            b.Name,
	}
	if b.WebsiteURL != "" {
		meta["resource_documentation"] = b.WebsiteURL
	}
	if logo := firstNonEmpty(b.IconURL, b.LogoURL); logo != "" {
		meta["logo_uri"] = logo
	}
	w.Header().Set("Access-Control-Allow-Origin", "*")
	writeJSON(w, http.StatusOK, meta)
}

// ServeAuthServerMetadata serves RFC 8414 metadata.
func (s *Server) ServeAuthServerMetadata(w http.ResponseWriter, r *http.Request) {
	b := s.brand(r)
	meta := map[string]any{
		"issuer":                                         s.Issuer(r),
		"authorization_endpoint":                         s.endpoint(r, "authorize"),
		"token_endpoint":                                 s.endpoint(r, "token"),
		"registration_endpoint":                          s.endpoint(r, "register"),
		"revocation_endpoint":                            s.endpoint(r, "revoke"),
		"response_types_supported":                       []string{"code"},
		"response_modes_supported":                       []string{"query"},
		"grant_types_supported":                          []string{"authorization_code", "refresh_token"},
		"token_endpoint_auth_methods_supported":          []string{"none"},
		"revocation_endpoint_auth_methods_supported":     []string{"none"},
		"code_challenge_methods_supported":               []string{"S256"},
		"scopes_supported":                               s.o.Scopes,
		"authorization_response_iss_parameter_supported": true,
		"service_name":                                   b.Name,
	}
	if b.WebsiteURL != "" {
		meta["service_documentation"] = b.WebsiteURL
	}
	if logo := firstNonEmpty(b.IconURL, b.LogoURL); logo != "" {
		meta["logo_uri"] = logo
	}
	w.Header().Set("Access-Control-Allow-Origin", "*")
	writeJSON(w, http.StatusOK, meta)
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

// ---- registration ----

// ValidRedirectURI accepts https URLs, and http on a loopback host (apps
// on the user's machine), without a fragment or user info.
func ValidRedirectURI(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.Fragment != "" || u.User != nil || raw != strings.TrimSpace(raw) {
		return false
	}
	switch u.Scheme {
	case "https":
		return true
	case "http":
		h := strings.ToLower(u.Hostname())
		return h == "localhost" || h == "127.0.0.1" || h == "::1"
	}
	return false
}

// ServeRegister handles dynamic client registration (RFC 7591). Every
// client is public: it authenticates with PKCE, not a secret.
func (s *Server) ServeRegister(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	if r.Method != http.MethodPost {
		oauthError(w, http.StatusMethodNotAllowed, "invalid_request", "POST required")
		return
	}
	ip := s.clientIP(r)
	if res, err := ratelimit.Hit("mcp-oauth:register:"+ip, s.o.RegisterLimit, time.Hour); err == nil && !res.Allowed {
		w.Header().Set("Retry-After", fmt.Sprint(int(res.RetryAfter.Seconds())+1))
		oauthError(w, http.StatusTooManyRequests, "too_many_requests", "too many client registrations from this address; try later")
		return
	}
	var req struct {
		ClientName   string   `json:"client_name"`
		RedirectURIs []string `json:"redirect_uris"`
		GrantTypes   []string `json:"grant_types"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 64<<10)).Decode(&req); err != nil {
		oauthError(w, http.StatusBadRequest, "invalid_client_metadata", "body must be JSON client metadata")
		return
	}
	if len(req.RedirectURIs) == 0 || len(req.RedirectURIs) > 10 {
		oauthError(w, http.StatusBadRequest, "invalid_redirect_uri", "send 1 to 10 redirect_uris")
		return
	}
	for _, u := range req.RedirectURIs {
		if !ValidRedirectURI(u) {
			oauthError(w, http.StatusBadRequest, "invalid_redirect_uri", "redirect URIs must be https, or http on localhost: "+u)
			return
		}
	}
	for _, g := range req.GrantTypes {
		if g != "authorization_code" && g != "refresh_token" {
			oauthError(w, http.StatusBadRequest, "invalid_client_metadata", "unsupported grant type "+g)
			return
		}
	}
	name := strings.TrimSpace(req.ClientName)
	if r := []rune(name); len(r) > 100 {
		name = string(r[:100])
	}
	if name == "" {
		name = "AI app"
	}
	now := time.Now()
	c := &Client{ClientID: randomString(clientPrefix, 18), ClientName: name, RedirectURIs: req.RedirectURIs, CreatedIP: ip, CreatedAt: now}
	if err := s.o.Store.CreateClient(r.Context(), c); err != nil {
		s.logger().Error("mcp oauth: registering client", "error", err)
		oauthError(w, http.StatusInternalServerError, "server_error", "")
		return
	}
	s.logger().Info("mcp oauth: client registered", "client_id", c.ClientID, "client_name", name, "ip", ip)
	writeJSON(w, http.StatusCreated, map[string]any{
		"client_id":                  c.ClientID,
		"client_id_issued_at":        now.Unix(),
		"client_name":                c.ClientName,
		"redirect_uris":              c.RedirectURIs,
		"token_endpoint_auth_method": "none",
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
	})
}

// ---- authorize ----

type authRequest struct {
	audience    string
	client      *Client
	redirectURI string
	state       string
	challenge   string
	scopes      []string
}

// parseAuthorize validates the request. A client or redirect problem is
// shown to the user (never redirected); other problems go back to the
// client as an error redirect.
func (s *Server) parseAuthorize(w http.ResponseWriter, r *http.Request) (*authRequest, bool) {
	q := r.URL.Query()
	c, err := s.o.Store.Client(r.Context(), q.Get("client_id"))
	if err != nil {
		s.errorPage(w, r, http.StatusBadRequest, "This app is not registered here. Remove the connector in the AI app and add it again.")
		return nil, false
	}
	ru := q.Get("redirect_uri")
	if ru == "" && len(c.RedirectURIs) == 1 {
		ru = c.RedirectURIs[0]
	}
	if !slices.Contains(c.RedirectURIs, ru) {
		s.errorPage(w, r, http.StatusBadRequest, "The app's redirect address does not match its registration.")
		return nil, false
	}
	a := &authRequest{client: c, redirectURI: ru, state: q.Get("state"), challenge: q.Get("code_challenge")}
	fail := func(code, desc string) (*authRequest, bool) {
		s.redirectError(w, r, a, code, desc)
		return nil, false
	}
	if q.Get("response_type") != "code" {
		return fail("unsupported_response_type", "only response_type=code is supported")
	}
	if q.Get("code_challenge_method") != "S256" || len(a.challenge) < 43 || len(a.challenge) > 128 {
		return fail("invalid_request", "PKCE with code_challenge_method=S256 is required")
	}
	a.audience = s.Audience(r)
	if res := q.Get("resource"); res != "" {
		if !s.isAudience(r, res) {
			return fail("invalid_target", "resource must be "+s.Audience(r))
		}
		a.audience = strings.TrimSuffix(res, "/")
	}
	if scope := strings.TrimSpace(q.Get("scope")); scope == "" {
		a.scopes = slices.Clone(s.o.Scopes)
	} else {
		for _, sc := range strings.Fields(scope) {
			if !slices.Contains(s.o.Scopes, sc) {
				return fail("invalid_scope", "unknown scope "+sc+"; supported: "+strings.Join(s.o.Scopes, " "))
			}
			if !slices.Contains(a.scopes, sc) {
				a.scopes = append(a.scopes, sc)
			}
		}
	}
	return a, true
}

func (s *Server) redirectError(w http.ResponseWriter, r *http.Request, a *authRequest, code, desc string) {
	u, _ := url.Parse(a.redirectURI)
	p := u.Query()
	p.Set("error", code)
	if desc != "" {
		p.Set("error_description", desc)
	}
	if a.state != "" {
		p.Set("state", a.state)
	}
	p.Set("iss", s.Issuer(r))
	u.RawQuery = p.Encode()
	http.Redirect(w, r, u.String(), http.StatusFound)
}

// ServeAuthorize shows the sign-in and consent pages (GET) and records the
// decision (POST).
func (s *Server) ServeAuthorize(w http.ResponseWriter, r *http.Request) {
	secureHeaders(w)
	if r.Method != http.MethodGet && r.Method != http.MethodPost {
		w.Header().Set("Allow", "GET, POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	a, ok := s.parseAuthorize(w, r)
	if !ok {
		return
	}
	id, ok := s.o.SignIn(w, r)
	if !ok {
		return
	}
	if id == nil || id.UserID == "" {
		s.errorPage(w, r, http.StatusForbidden, "You are not signed in.")
		return
	}
	view := ConsentView{
		Brand: s.brand(r), ClientName: a.client.ClientName, RedirectHost: hostOf(a.redirectURI),
		Identity: *id, Scopes: a.scopes, CanChange: slices.Contains(a.scopes, mcp.ScopeWrite),
		Action: r.URL.RequestURI(), CSRFField: csrfField,
	}
	if s.o.Enabled != nil {
		if err := s.o.Enabled(r.Context(), id); err != nil {
			view.Disabled = err.Error()
		}
	}
	if s.o.Areas != nil && view.Disabled == "" {
		view.Areas, view.Notice = s.o.Areas(r, id)
		if !view.CanChange {
			for i := range view.Areas {
				view.Areas[i].Change = false
			}
		}
	}

	if r.Method == http.MethodGet || r.PostFormValue("decision") == "" {
		view.CSRFToken = setCSRF(w, r, s.cookiePath())
		s.renderConsent(w, r, view)
		return
	}
	if !checkCSRF(r) {
		view.CSRFToken = setCSRF(w, r, s.cookiePath())
		view.Error = "This page expired. Check the details and choose again."
		s.renderConsent(w, r, view)
		return
	}
	if r.PostFormValue("decision") != "allow" {
		s.logger().Info("mcp oauth: access denied by user", "client_id", a.client.ClientID, "user", id.UserID, "tenant", id.TenantID)
		s.redirectError(w, r, a, "access_denied", "the user denied access")
		return
	}
	if view.Disabled != "" {
		s.redirectError(w, r, a, "access_denied", view.Disabled)
		return
	}
	// The areas the user unticked (only those offered count).
	var areasOff []string
	ticked := map[string]bool{}
	for _, k := range r.PostForm["area"] {
		ticked[k] = true
	}
	for _, ar := range view.Areas {
		if !ticked[ar.Key] {
			areasOff = append(areasOff, ar.Key)
		}
	}
	code := randomString(codePrefix, 32)
	if err := s.o.Store.CreateCode(r.Context(), &AuthCode{
		CodeHash: Hash(code), ClientID: a.client.ClientID, Audience: a.audience, TenantID: id.TenantID, UserID: id.UserID,
		Scopes: a.scopes, CodeChallenge: a.challenge, RedirectURI: a.redirectURI, ExpiresAt: time.Now().Add(s.o.CodeTTL),
		AreasOff: areasOff,
	}); err != nil {
		s.logger().Error("mcp oauth: saving code", "error", err)
		s.redirectError(w, r, a, "server_error", "")
		return
	}
	clearCSRF(w, r, s.cookiePath())
	u, _ := url.Parse(a.redirectURI)
	p := u.Query()
	p.Set("code", code)
	if a.state != "" {
		p.Set("state", a.state)
	}
	p.Set("iss", s.Issuer(r))
	u.RawQuery = p.Encode()
	s.logger().Info("mcp oauth: access granted", "client_id", a.client.ClientID, "client_name", a.client.ClientName,
		"user", id.UserID, "tenant", id.TenantID, "scopes", joinScopes(a.scopes))
	http.Redirect(w, r, u.String(), http.StatusFound)
}

func (s *Server) cookiePath() string { return s.o.Base + "/oauth/" }

func hostOf(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	return u.Host
}

// ---- token ----

func verifyPKCE(verifier, challenge string) bool {
	if len(verifier) < 43 || len(verifier) > 128 {
		return false
	}
	sum := sha256.Sum256([]byte(verifier))
	return subtle.ConstantTimeCompare([]byte(base64.RawURLEncoding.EncodeToString(sum[:])), []byte(challenge)) == 1
}

// ServeToken exchanges an authorization code (with its PKCE verifier) or
// a refresh token for tokens. Refreshing rotates the refresh token;
// presenting a replaced refresh token again revokes the connection.
func (s *Server) ServeToken(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	if r.Method != http.MethodPost {
		oauthError(w, http.StatusMethodNotAllowed, "invalid_request", "POST required")
		return
	}
	form, err := readForm(r)
	if err != nil {
		oauthError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	switch form.Get("grant_type") {
	case "authorization_code":
		s.exchangeCode(w, r, form)
	case "refresh_token":
		s.refresh(w, r, form)
	default:
		oauthError(w, http.StatusBadRequest, "unsupported_grant_type", "use authorization_code or refresh_token")
	}
}

// readForm reads an x-www-form-urlencoded body (or JSON, which some
// clients send).
func readForm(r *http.Request) (url.Values, error) {
	r.Body = http.MaxBytesReader(nil, r.Body, 64<<10)
	if strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		var m map[string]any
		if err := json.NewDecoder(r.Body).Decode(&m); err != nil {
			return nil, errors.New("invalid JSON body")
		}
		v := url.Values{}
		for k, x := range m {
			if s, ok := x.(string); ok {
				v.Set(k, s)
			}
		}
		return v, nil
	}
	if err := r.ParseForm(); err != nil {
		return nil, errors.New("invalid form body")
	}
	return r.PostForm, nil
}

func (s *Server) exchangeCode(w http.ResponseWriter, r *http.Request, f url.Values) {
	ctx := r.Context()
	now := time.Now()
	code, err := s.o.Store.ConsumeCode(ctx, Hash(f.Get("code")), now)
	if errors.Is(err, ErrCodeUsed) {
		s.logger().Warn("mcp oauth: authorization code reused", "client_id", code.ClientID, "user", code.UserID)
		oauthError(w, http.StatusBadRequest, "invalid_grant", "authorization code already used")
		return
	}
	if err != nil {
		oauthError(w, http.StatusBadRequest, "invalid_grant", "unknown authorization code")
		return
	}
	switch {
	case now.After(code.ExpiresAt):
		oauthError(w, http.StatusBadRequest, "invalid_grant", "authorization code expired")
	case f.Get("client_id") != code.ClientID:
		oauthError(w, http.StatusBadRequest, "invalid_grant", "client_id does not match the code")
	case f.Get("redirect_uri") != "" && f.Get("redirect_uri") != code.RedirectURI:
		oauthError(w, http.StatusBadRequest, "invalid_grant", "redirect_uri does not match the authorization request")
	case !verifyPKCE(f.Get("code_verifier"), code.CodeChallenge):
		oauthError(w, http.StatusBadRequest, "invalid_grant", "PKCE verification failed")
	case !s.isAudience(r, code.Audience):
		oauthError(w, http.StatusBadRequest, "invalid_grant", "the code was issued for another connector")
	case f.Get("resource") != "" && strings.TrimSuffix(f.Get("resource"), "/") != code.Audience:
		oauthError(w, http.StatusBadRequest, "invalid_target", "resource must be "+code.Audience)
	default:
		access, refresh := randomString(accessPrefix, 32), randomString(refreshPrefix, 32)
		t := &Token{
			ID: randomString("", 16), ClientID: code.ClientID, Audience: code.Audience, Panel: s.o.Panel,
			TenantID: code.TenantID, UserID: code.UserID, Scopes: code.Scopes, AreasOff: code.AreasOff,
			AccessHash: Hash(access), AccessExpiresAt: now.Add(s.o.AccessTTL),
			RefreshHash: Hash(refresh), RefreshExpiresAt: now.Add(s.o.RefreshTTL),
			CreatedAt: now, LastUsedAt: now, LastIP: s.clientIP(r),
		}
		if c, err := s.o.Store.Client(ctx, code.ClientID); err == nil {
			t.Label = c.ClientName
		}
		if err := s.o.Store.CreateToken(ctx, t); err != nil {
			s.logger().Error("mcp oauth: saving token", "error", err)
			oauthError(w, http.StatusInternalServerError, "server_error", "")
			return
		}
		_ = s.o.Store.TouchClient(ctx, code.ClientID, now)
		s.writeTokens(w, access, refresh, t.Scopes)
	}
}

func (s *Server) writeTokens(w http.ResponseWriter, access, refresh string, scopes []string) {
	writeJSON(w, http.StatusOK, map[string]any{
		"access_token":  access,
		"token_type":    "Bearer",
		"expires_in":    int(s.o.AccessTTL.Seconds()),
		"refresh_token": refresh,
		"scope":         joinScopes(scopes),
	})
}

func (s *Server) refresh(w http.ResponseWriter, r *http.Request, f url.Values) {
	ctx := r.Context()
	now := time.Now()
	old := Hash(f.Get("refresh_token"))
	t, reused, err := s.o.Store.TokenByRefresh(ctx, old)
	if err != nil {
		oauthError(w, http.StatusBadRequest, "invalid_grant", "unknown refresh token")
		return
	}
	if reused {
		s.revokeReused(ctx, t)
		oauthError(w, http.StatusBadRequest, "invalid_grant", "refresh token was already used; the connection is revoked, connect the app again")
		return
	}
	switch {
	case !t.RevokedAt.IsZero():
		oauthError(w, http.StatusBadRequest, "invalid_grant", "the connection was revoked; connect the app again")
		return
	case !now.Before(t.RefreshExpiresAt):
		oauthError(w, http.StatusBadRequest, "invalid_grant", "refresh token expired; connect the app again")
		return
	case f.Get("client_id") != "" && f.Get("client_id") != t.ClientID:
		oauthError(w, http.StatusBadRequest, "invalid_grant", "client_id does not match the token")
		return
	case !s.isAudience(r, t.Audience):
		oauthError(w, http.StatusBadRequest, "invalid_grant", "the token was issued for another connector")
		return
	}
	if sc := strings.Fields(f.Get("scope")); len(sc) > 0 {
		for _, x := range sc {
			if !t.HasScope(x) {
				oauthError(w, http.StatusBadRequest, "invalid_scope", "a refresh cannot add scope "+x)
				return
			}
		}
	}
	access, refresh := randomString(accessPrefix, 32), randomString(refreshPrefix, 32)
	err = s.o.Store.RotateToken(ctx, t.ID, old, Rotation{
		AccessHash: Hash(access), AccessExpiresAt: now.Add(s.o.AccessTTL),
		RefreshHash: Hash(refresh), RefreshExpiresAt: now.Add(s.o.RefreshTTL), At: now,
	})
	if errors.Is(err, ErrConflict) {
		// Another request rotated it first with the same refresh token.
		s.revokeReused(ctx, t)
		oauthError(w, http.StatusBadRequest, "invalid_grant", "refresh token was already used; the connection is revoked, connect the app again")
		return
	}
	if err != nil {
		s.logger().Error("mcp oauth: rotating token", "error", err)
		oauthError(w, http.StatusInternalServerError, "server_error", "")
		return
	}
	_ = s.o.Store.TouchClient(ctx, t.ClientID, now)
	s.writeTokens(w, access, refresh, t.Scopes)
}

func (s *Server) revokeReused(ctx context.Context, t *Token) {
	s.logger().Warn("mcp oauth: refresh token reused; revoking the connection", "token", t.ID, "client_id", t.ClientID, "user", t.UserID, "tenant", t.TenantID)
	_ = s.o.Store.RevokeToken(context.WithoutCancel(ctx), t.ID, time.Now())
}

// ServeRevoke revokes a token (RFC 7009): the whole connection, whether
// the access or the refresh token is sent. It always answers 200.
func (s *Server) ServeRevoke(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	if r.Method != http.MethodPost {
		oauthError(w, http.StatusMethodNotAllowed, "invalid_request", "POST required")
		return
	}
	f, err := readForm(r)
	if err != nil {
		oauthError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	h := Hash(f.Get("token"))
	t, err := s.o.Store.TokenByAccess(r.Context(), h)
	if err != nil {
		t, _, err = s.o.Store.TokenByRefresh(r.Context(), h)
	}
	if err == nil && (f.Get("client_id") == "" || f.Get("client_id") == t.ClientID) {
		_ = s.o.Store.RevokeToken(r.Context(), t.ID, time.Now())
		s.logger().Info("mcp oauth: token revoked by client", "token", t.ID, "client_id", t.ClientID, "user", t.UserID)
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
}

// ---- authenticating MCP requests ----

// Errors from Authenticate.
var (
	ErrNoToken       = errors.New("no bearer token")
	ErrInvalidToken  = errors.New("invalid token")
	ErrTokenExpired  = errors.New("token expired")
	ErrTokenRevoked  = errors.New("token revoked")
	ErrWrongAudience = errors.New("token was issued for another connector")
)

// Authenticate checks the request's bearer token for this connector and
// returns the caller; use it as mcp.Options.Authenticate. The caller's
// Values hold "panel" and "token" (*Token).
func (s *Server) Authenticate(r *http.Request) (*mcp.Caller, error) {
	raw, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	raw = strings.TrimSpace(raw)
	if !ok || raw == "" {
		return nil, ErrNoToken
	}
	ctx := r.Context()
	t, err := s.o.Store.TokenByAccess(ctx, Hash(raw))
	if errors.Is(err, ErrNotFound) {
		return nil, ErrInvalidToken
	}
	if err != nil {
		return nil, err
	}
	now := time.Now()
	switch {
	case !t.RevokedAt.IsZero():
		return nil, ErrTokenRevoked
	case !t.AccessExpiresAt.IsZero() && !now.Before(t.AccessExpiresAt):
		return nil, ErrTokenExpired
	case !s.isAudience(r, t.Audience):
		return nil, ErrWrongAudience
	}
	var user auth.Authenticatable = &auth.SimpleUser{ID: t.UserID}
	if s.o.User != nil {
		if user, err = s.o.User(ctx, t); err != nil {
			return nil, err
		}
	}
	if ip := s.clientIP(r); now.Sub(t.LastUsedAt) > time.Minute || ip != t.LastIP {
		_ = s.o.Store.TouchToken(context.WithoutCancel(ctx), t.ID, now, ip)
	}
	return &mcp.Caller{
		User: user, TenantID: t.TenantID, Audience: t.Audience, Scopes: t.Scopes,
		ClientID: t.ClientID, ClientName: t.ClientName, TokenID: t.ID,
		Values: map[string]any{"panel": t.Panel, "token": t, "areas_off": t.AreasOff},
	}, nil
}

// StaticToken asks for a token made by hand on a Connected apps page, for
// AI apps without OAuth (Cursor, Gemini CLI, Claude Code).
type StaticToken struct {
	Identity  Identity
	Audience  string // the connector URL; Server.Audience(r) for the current host
	Scopes    []string
	Label     string    // shown as the app's name, e.g. "Cursor on my laptop"
	AreasOff  []string  // areas this token may not use
	ExpiresAt time.Time // zero = never; prefer an expiry
}

// CreateStaticToken stores the token and returns its secret, which is
// shown once.
func (s *Server) CreateStaticToken(ctx context.Context, st StaticToken) (secret string, t *Token, err error) {
	if st.Identity.UserID == "" || st.Audience == "" {
		return "", nil, errors.New("oauth: static token needs a user and an audience")
	}
	if len(st.Scopes) == 0 {
		st.Scopes = []string{mcp.ScopeRead}
	}
	for _, sc := range st.Scopes {
		if !slices.Contains(s.o.Scopes, sc) {
			return "", nil, fmt.Errorf("oauth: unknown scope %q", sc)
		}
	}
	label := strings.TrimSpace(st.Label)
	if label == "" {
		label = "Personal token"
	}
	secret = randomString(staticPrefix, 32)
	now := time.Now()
	t = &Token{
		ID: randomString("", 16), ClientID: StaticClientID, Audience: st.Audience, Panel: s.o.Panel,
		TenantID: st.Identity.TenantID, UserID: st.Identity.UserID, Scopes: st.Scopes, AreasOff: st.AreasOff,
		AccessHash: Hash(secret), AccessExpiresAt: st.ExpiresAt, Label: label, CreatedAt: now,
	}
	if err := s.o.Store.CreateToken(ctx, t); err != nil {
		return "", nil, err
	}
	t.ClientName = label
	return secret, t, nil
}

// Revoke revokes connection id of userID (a "Connected apps" page). An
// admin page that may revoke anyone's connections uses Store().RevokeToken.
func (s *Server) Revoke(ctx context.Context, id, userID string) error {
	t, err := s.o.Store.Token(ctx, id)
	if err != nil {
		return err
	}
	if t.UserID != userID {
		return ErrNotFound
	}
	return s.o.Store.RevokeToken(ctx, id, time.Now())
}

// SetAreasOff changes the areas connection id of userID may not use
// (Connected apps page). An admin page uses Store().SetAreasOff.
func (s *Server) SetAreasOff(ctx context.Context, id, userID string, areasOff []string) error {
	t, err := s.o.Store.Token(ctx, id)
	if err != nil {
		return err
	}
	if t.UserID != userID {
		return ErrNotFound
	}
	return s.o.Store.SetAreasOff(ctx, id, areasOff)
}

// AreasOff returns the areas the caller's connection may not use.
func AreasOff(c *mcp.Caller) []string {
	if c == nil || c.Values == nil {
		return nil
	}
	a, _ := c.Values["areas_off"].([]string)
	return a
}

// Prune deletes expired codes, connections that ended more than 30 days
// ago and clients unused for 30 days. Run it daily from the scheduler.
func (s *Server) Prune(ctx context.Context) error {
	now := time.Now()
	return s.o.Store.Prune(ctx, now, now.Add(-ClientUnusedTTL), now.Add(-ClientUnusedTTL))
}
