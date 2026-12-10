package oauth

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"time"

	"github.com/goccy/go-json"
	"github.com/golaravel/golaravel/pkg/auth"
)

// ErrIDToken is returned for an ID token that fails any check.
var ErrIDToken = errors.New("oauth: invalid ID token")

// IDTokenVerifier checks OpenID Connect ID tokens (Google, Apple, any OIDC
// provider): the signature against the provider's published keys (fetched
// from JWKSURL, cached and re-fetched when a token names a key it has not
// seen), the expiry, the issuer, the audience and, when given, the nonce.
//
// Native apps sign in with the platform SDK (Sign in with Apple on iOS,
// Google Sign-In on Android) and send the ID token to the server; Verify is
// how the server trusts it.
type IDTokenVerifier struct {
	JWKSURL   string
	Issuers   []string
	Audiences []string
	// Leeway allows for clock skew (default 60 seconds).
	Leeway     time.Duration
	HTTPClient *http.Client
	// CacheFor is how long fetched keys are trusted (default 1 hour).
	CacheFor time.Duration
	Now      func() time.Time

	mu      sync.Mutex
	keys    *auth.JWTManager
	fetched time.Time
	tried   time.Time
}

// NewIDTokenVerifier creates a verifier for one provider.
func NewIDTokenVerifier(jwksURL string, issuers []string, audiences ...string) *IDTokenVerifier {
	return &IDTokenVerifier{JWKSURL: jwksURL, Issuers: issuers, Audiences: audiences}
}

// GoogleIDTokens verifies Google ID tokens for the given OAuth client IDs
// (the web client and any Android / iOS clients).
func GoogleIDTokens(clientIDs ...string) *IDTokenVerifier {
	return NewIDTokenVerifier("https://www.googleapis.com/oauth2/v3/certs",
		[]string{"https://accounts.google.com", "accounts.google.com"}, clientIDs...)
}

// AppleIDTokens verifies Sign in with Apple ID tokens for the given client
// IDs (the web Services ID and the iOS bundle ID).
func AppleIDTokens(clientIDs ...string) *IDTokenVerifier {
	return NewIDTokenVerifier("https://appleid.apple.com/auth/keys",
		[]string{"https://appleid.apple.com"}, clientIDs...)
}

// Verify checks token and returns its claims. nonce, when not empty, must
// equal the token's nonce claim.
func (v *IDTokenVerifier) Verify(ctx context.Context, token, nonce string) (map[string]any, error) {
	payload, err := v.verifySignature(ctx, token)
	if err != nil {
		return nil, err
	}
	var claims map[string]any
	if err := json.Unmarshal(payload, &claims); err != nil {
		return nil, ErrIDToken
	}
	now := time.Now()
	if v.Now != nil {
		now = v.Now()
	}
	leeway := v.Leeway
	if leeway <= 0 {
		leeway = time.Minute
	}
	exp, ok := claims["exp"].(float64)
	if !ok || now.After(time.Unix(int64(exp), 0).Add(leeway)) {
		return nil, fmt.Errorf("%w: expired", ErrIDToken)
	}
	if iat, ok := claims["iat"].(float64); ok && time.Unix(int64(iat), 0).After(now.Add(leeway)) {
		return nil, fmt.Errorf("%w: issued in the future", ErrIDToken)
	}
	iss, _ := claims["iss"].(string)
	if !contains(v.Issuers, iss) {
		return nil, fmt.Errorf("%w: issuer %q", ErrIDToken, iss)
	}
	if !audienceOK(claims["aud"], v.Audiences) {
		return nil, fmt.Errorf("%w: audience", ErrIDToken)
	}
	if nonce != "" {
		if got, _ := claims["nonce"].(string); got != nonce {
			return nil, fmt.Errorf("%w: nonce", ErrIDToken)
		}
	}
	if sub, _ := claims["sub"].(string); sub == "" {
		return nil, fmt.Errorf("%w: no subject", ErrIDToken)
	}
	return claims, nil
}

func (v *IDTokenVerifier) verifySignature(ctx context.Context, token string) ([]byte, error) {
	keys, err := v.keySet(ctx, false)
	if err != nil {
		return nil, err
	}
	if payload, err := keys.VerifySigned(token); err == nil {
		return payload, nil
	}
	// The provider may have rotated its keys: fetch once more (at most once
	// a minute) and retry.
	keys, err = v.keySet(ctx, true)
	if err != nil {
		return nil, ErrIDToken
	}
	payload, err := keys.VerifySigned(token)
	if err != nil {
		return nil, ErrIDToken
	}
	return payload, nil
}

func (v *IDTokenVerifier) keySet(ctx context.Context, refresh bool) (*auth.JWTManager, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	cacheFor := v.CacheFor
	if cacheFor <= 0 {
		cacheFor = time.Hour
	}
	now := time.Now()
	fresh := v.keys != nil && now.Sub(v.fetched) < cacheFor
	if fresh && (!refresh || now.Sub(v.tried) < time.Minute) {
		return v.keys, nil
	}
	if v.keys != nil && now.Sub(v.tried) < time.Minute {
		return v.keys, nil
	}
	v.tried = now
	client := v.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, v.JWKSURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		if v.keys != nil {
			return v.keys, nil
		}
		return nil, fmt.Errorf("oauth: fetching signing keys: %w", err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil || resp.StatusCode != http.StatusOK {
		if v.keys != nil {
			return v.keys, nil
		}
		return nil, fmt.Errorf("oauth: fetching signing keys: status %d", resp.StatusCode)
	}
	keys, err := auth.NewJWTVerifierFromJWKS(body)
	if err != nil {
		if v.keys != nil {
			return v.keys, nil
		}
		return nil, err
	}
	v.keys, v.fetched = keys, now
	return keys, nil
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func audienceOK(aud any, allowed []string) bool {
	switch a := aud.(type) {
	case string:
		return contains(allowed, a)
	case []any:
		for _, x := range a {
			if s, ok := x.(string); ok && contains(allowed, s) {
				return true
			}
		}
	}
	return false
}

// userFromClaims maps OIDC ID token claims to a User.
func userFromClaims(provider string, claims map[string]any) *User {
	str := func(k string) string { s, _ := claims[k].(string); return s }
	u := &User{
		ID:            str("sub"),
		Email:         str("email"),
		EmailVerified: claimBool(claims, "email_verified"),
		Name:          str("name"),
		Nickname:      str("given_name"),
		Avatar:        str("picture"),
		Raw:           claims,
		Provider:      provider,
	}
	if u.Nickname == "" {
		u.Nickname = u.Name
	}
	return u
}

// UserFromIDToken verifies a Google ID token (from Google Sign-In in an app)
// and returns the user. The token's audience must be this provider's client
// ID or one of extraClientIDs (the Android / iOS client IDs).
func (p *GoogleProvider) UserFromIDToken(ctx context.Context, idToken, nonce string, extraClientIDs ...string) (*User, error) {
	p.idOnce.Do(func() {
		p.ids = GoogleIDTokens(append([]string{p.config.ClientID}, extraClientIDs...)...)
		p.ids.HTTPClient = p.httpClient
	})
	claims, err := p.ids.Verify(ctx, idToken, nonce)
	if err != nil {
		return nil, err
	}
	u := userFromClaims(p.name, claims)
	u.Token = idToken
	return u, nil
}
