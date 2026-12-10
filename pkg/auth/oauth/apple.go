package oauth

import (
	stdctx "context"
	"crypto"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/goccy/go-json"
	"github.com/golaravel/golaravel/pkg/auth"
	"github.com/golaravel/golaravel/pkg/context"
)

// AppleConfig configures Sign in with Apple. Everything comes from the Apple
// developer account: Certificates, Identifiers & Profiles.
type AppleConfig struct {
	// ClientID is the Services ID for web sign-in (for example
	// "com.example.shop.web"); native iOS sign-in uses the app's bundle ID,
	// listed in ExtraClientIDs.
	ClientID string
	// TeamID is the 10-character Apple team ID.
	TeamID string
	// KeyID and PrivateKey are a "Sign in with Apple" key: its ID and the
	// downloaded .p8 file (PEM).
	KeyID      string
	PrivateKey []byte
	// RedirectURL must be HTTPS and registered on the Services ID.
	RedirectURL string
	// Scopes default to "name email".
	Scopes []string
	// ExtraClientIDs are other audiences accepted in ID tokens (the iOS
	// bundle ID for native sign-in).
	ExtraClientIDs []string
}

// AppleProvider implements Sign in with Apple for the web (a redirect with
// the response posted back to RedirectURL) and checks ID tokens from the
// native iOS flow.
//
// Apple posts the callback from appleid.apple.com, a cross-site POST, so the
// state cookie is SameSite=None and Secure: the site must be served over
// HTTPS. Apple sends the person's name only the first time they sign in to
// the app; store it then.
type AppleProvider struct {
	cfg        AppleConfig
	key        crypto.Signer
	httpClient *http.Client
	ids        *IDTokenVerifier
	authURL    string
	tokenURL   string
	stateTTL   time.Duration
}

const appleStateCookie = "oauth_apple_state"

// NewAppleProvider checks the configuration and parses the key.
func NewAppleProvider(cfg AppleConfig) (*AppleProvider, error) {
	if cfg.ClientID == "" || cfg.TeamID == "" || cfg.KeyID == "" || len(cfg.PrivateKey) == 0 {
		return nil, errors.New("oauth: Apple needs ClientID, TeamID, KeyID and PrivateKey")
	}
	key, err := auth.ParsePrivateKeyPEM(cfg.PrivateKey)
	if err != nil {
		return nil, fmt.Errorf("oauth: Apple private key: %w", err)
	}
	if len(cfg.Scopes) == 0 {
		cfg.Scopes = []string{"name", "email"}
	}
	client := &http.Client{Timeout: 15 * time.Second}
	ids := AppleIDTokens(append([]string{cfg.ClientID}, cfg.ExtraClientIDs...)...)
	ids.HTTPClient = client
	return &AppleProvider{
		cfg: cfg, key: key, httpClient: client, ids: ids,
		authURL:  "https://appleid.apple.com/auth/authorize",
		tokenURL: "https://appleid.apple.com/auth/token",
		stateTTL: 10 * time.Minute,
	}, nil
}

// Name returns "apple".
func (p *AppleProvider) Name() string { return "apple" }

// Scopes replaces the requested scopes.
func (p *AppleProvider) Scopes(scopes ...string) Provider {
	p.cfg.Scopes = scopes
	return p
}

// With is accepted for the Provider interface; Apple takes no extra
// authorization parameters that matter here.
func (p *AppleProvider) With(map[string]string) Provider { return p }

// Stateless is not supported: the state cookie is what ties the posted
// callback to the browser that started it.
func (p *AppleProvider) Stateless() Provider { return p }

// WithPKCE is a no-op: Apple's web flow uses a client secret.
func (p *AppleProvider) WithPKCE() Provider { return p }

// SetHTTPClient replaces the client used for token and key requests.
func (p *AppleProvider) SetHTTPClient(client *http.Client) Provider {
	p.httpClient = client
	p.ids.HTTPClient = client
	return p
}

// GetAuthURL returns the authorization URL for a state (the nonce is the
// state; Redirect uses a separate random nonce).
func (p *AppleProvider) GetAuthURL(state string) string { return p.authURLFor(state, state) }

func (p *AppleProvider) authURLFor(state, nonce string) string {
	q := url.Values{
		"client_id":     {p.cfg.ClientID},
		"redirect_uri":  {p.cfg.RedirectURL},
		"response_type": {"code"},
		"state":         {state},
		"nonce":         {nonce},
	}
	if len(p.cfg.Scopes) > 0 {
		q.Set("scope", strings.Join(p.cfg.Scopes, " "))
		// Apple only returns the name and email with a posted response
		q.Set("response_mode", "form_post")
	}
	return p.authURL + "?" + q.Encode()
}

// Redirect sends the browser to Apple.
func (p *AppleProvider) Redirect(c *context.Context) error {
	state, nonce := randomToken(), randomToken()
	http.SetCookie(c.Response.ResponseWriter, &http.Cookie{
		Name: appleStateCookie, Value: state + "." + nonce, Path: "/",
		MaxAge: int(p.stateTTL / time.Second), HttpOnly: true,
		Secure: true, SameSite: http.SameSiteNoneMode,
	})
	return c.Redirect(http.StatusFound, p.authURLFor(state, nonce))
}

// User completes the callback Apple posted to RedirectURL.
func (p *AppleProvider) User(c *context.Context) (*User, error) {
	if e := c.FormValue("error"); e != "" {
		return nil, fmt.Errorf("oauth: Apple sign-in failed: %s", e)
	}
	cookie, err := c.Cookie(appleStateCookie)
	http.SetCookie(c.Response.ResponseWriter, &http.Cookie{Name: appleStateCookie, Value: "", Path: "/",
		MaxAge: -1, HttpOnly: true, Secure: true, SameSite: http.SameSiteNoneMode})
	wantState, nonce, ok := strings.Cut(cookie, ".")
	state := c.FormValue("state")
	if err != nil || !ok || state == "" || subtle.ConstantTimeCompare([]byte(state), []byte(wantState)) != 1 {
		return nil, ErrInvalidState
	}
	code := c.FormValue("code")
	if code == "" {
		return nil, ErrMissingCode
	}
	tok, err := p.exchange(c.Request.Context(), url.Values{
		"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {p.cfg.RedirectURL},
	}, p.cfg.ClientID)
	if err != nil {
		return nil, err
	}
	idToken, _ := tok.Raw["id_token"].(string)
	u, err := p.UserFromIDToken(c.Request.Context(), idToken, nonce)
	if err != nil {
		return nil, err
	}
	u.Token, u.RefreshToken, u.ExpiresIn = tok.AccessToken, tok.RefreshToken, tok.ExpiresIn
	applyAppleName(u, c.FormValue("user"))
	return u, nil
}

// applyAppleName reads the "user" JSON Apple posts on the first sign-in.
func applyAppleName(u *User, raw string) {
	if raw == "" {
		return
	}
	var first struct {
		Name struct {
			FirstName string `json:"firstName"`
			LastName  string `json:"lastName"`
		} `json:"name"`
	}
	if json.Unmarshal([]byte(raw), &first) != nil {
		return
	}
	name := strings.TrimSpace(first.Name.FirstName + " " + first.Name.LastName)
	if name != "" {
		u.Name = name
		u.Nickname = strings.TrimSpace(first.Name.FirstName)
	}
}

// UserFromToken treats token as an Apple ID token (native sign-in, no
// nonce check). Prefer UserFromIDToken with the nonce the app used.
func (p *AppleProvider) UserFromToken(token string) (*User, error) {
	return p.UserFromIDToken(stdctx.Background(), token, "")
}

// UserFromIDToken verifies an Apple ID token. For native iOS sign-in pass
// the nonce the app put in its request (Apple returns the value the app
// sent, which is usually the SHA-256 of a random string).
func (p *AppleProvider) UserFromIDToken(ctx stdctx.Context, idToken, nonce string) (*User, error) {
	if idToken == "" {
		return nil, ErrIDToken
	}
	claims, err := p.ids.Verify(ctx, idToken, nonce)
	if err != nil {
		return nil, err
	}
	u := userFromClaims("apple", claims)
	// Apple's relay addresses ("…@privaterelay.appleid.com") are verified
	// and deliver to the person; is_private_email marks them.
	return u, nil
}

// ExchangeNativeCode exchanges an authorization code from the iOS SDK; its
// client ID is the app's bundle ID.
func (p *AppleProvider) ExchangeNativeCode(ctx stdctx.Context, code, bundleID string) (*Token, error) {
	return p.exchange(ctx, url.Values{"grant_type": {"authorization_code"}, "code": {code}}, bundleID)
}

// RefreshToken checks a refresh token with Apple (Apple does not issue new
// access tokens for anything but checking the person is still signed in).
func (p *AppleProvider) RefreshToken(refreshToken string) (*Token, error) {
	return p.exchange(stdctx.Background(), url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refreshToken}}, p.cfg.ClientID)
}

// ClientSecret returns the signed JWT Apple takes as the client secret.
func (p *AppleProvider) ClientSecret(clientID string) (string, error) {
	m, err := auth.NewJWTManagerWithKey(p.key, p.cfg.KeyID, 5*time.Minute)
	if err != nil {
		return "", err
	}
	return m.Issuer(p.cfg.TeamID).Audience("https://appleid.apple.com").GenerateToken(clientID)
}

func (p *AppleProvider) exchange(ctx stdctx.Context, form url.Values, clientID string) (*Token, error) {
	secret, err := p.ClientSecret(clientID)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrTokenExchange, err)
	}
	form.Set("client_id", clientID)
	form.Set("client_secret", secret)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrTokenExchange, err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	resp, err := p.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrTokenExchange, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrTokenExchange, err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%w: status %d: %s", ErrTokenExchange, resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var raw map[string]any
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrTokenExchange, err)
	}
	t := &Token{Raw: raw}
	t.AccessToken, _ = raw["access_token"].(string)
	t.TokenType, _ = raw["token_type"].(string)
	t.RefreshToken, _ = raw["refresh_token"].(string)
	if exp, ok := raw["expires_in"].(float64); ok {
		t.ExpiresIn = int64(exp)
	}
	return t, nil
}

func randomToken() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
