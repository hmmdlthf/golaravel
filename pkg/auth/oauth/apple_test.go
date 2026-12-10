package oauth

import (
	stdctx "context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/goccy/go-json"
	"github.com/golaravel/golaravel/pkg/auth"
	"github.com/golaravel/golaravel/pkg/context"
)

// fakeIssuer signs ID tokens with an RSA key and serves its JWKS.
type fakeIssuer struct {
	key *rsa.PrivateKey
	kid string
}

func newFakeIssuer(t *testing.T, kid string) *fakeIssuer {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return &fakeIssuer{key: k, kid: kid}
}

func (f *fakeIssuer) jwks() []byte {
	b64 := base64.RawURLEncoding
	e := big.NewInt(int64(f.key.E)).Bytes()
	raw, _ := json.Marshal(map[string]any{"keys": []map[string]string{{
		"kty": "RSA", "kid": f.kid, "use": "sig", "alg": "RS256",
		"n": b64.EncodeToString(f.key.N.Bytes()), "e": b64.EncodeToString(e),
	}}})
	return raw
}

func (f *fakeIssuer) sign(t *testing.T, claims map[string]any) string {
	t.Helper()
	b64 := base64.RawURLEncoding
	h, _ := json.Marshal(map[string]string{"alg": "RS256", "kid": f.kid, "typ": "JWT"})
	p, _ := json.Marshal(claims)
	msg := b64.EncodeToString(h) + "." + b64.EncodeToString(p)
	sum := sha256.Sum256([]byte(msg))
	sig, err := rsa.SignPKCS1v15(rand.Reader, f.key, crypto.SHA256, sum[:])
	if err != nil {
		t.Fatal(err)
	}
	return msg + "." + b64.EncodeToString(sig)
}

func baseClaims(iss, aud, nonce string) map[string]any {
	now := time.Now().Unix()
	c := map[string]any{"iss": iss, "aud": aud, "sub": "001234.abcd", "iat": now, "exp": now + 600,
		"email": "x1y2@privaterelay.appleid.com", "email_verified": "true", "is_private_email": "true"}
	if nonce != "" {
		c["nonce"] = nonce
	}
	return c
}

func TestIDTokenVerifierChecks(t *testing.T) {
	iss := newFakeIssuer(t, "k1")
	var mu sync.Mutex
	fetches := 0
	keys := iss.jwks()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		fetches++
		body := keys
		mu.Unlock()
		_, _ = w.Write(body)
	}))
	defer srv.Close()

	v := NewIDTokenVerifier(srv.URL, []string{"https://issuer.test"}, "client-a", "client-b")
	ctx := stdctx.Background()

	good := iss.sign(t, baseClaims("https://issuer.test", "client-b", "n1"))
	claims, err := v.Verify(ctx, good, "n1")
	if err != nil || claims["sub"] != "001234.abcd" {
		t.Fatalf("good token: %v %v", claims, err)
	}
	// audience as an array
	c := baseClaims("https://issuer.test", "", "")
	c["aud"] = []string{"other", "client-a"}
	if _, err := v.Verify(ctx, iss.sign(t, c), ""); err != nil {
		t.Fatalf("array audience: %v", err)
	}

	bad := map[string]map[string]any{
		"wrong issuer":   baseClaims("https://evil.test", "client-a", ""),
		"wrong audience": baseClaims("https://issuer.test", "client-z", ""),
	}
	expired := baseClaims("https://issuer.test", "client-a", "")
	expired["exp"] = time.Now().Add(-10 * time.Minute).Unix()
	bad["expired"] = expired
	for name, cl := range bad {
		if _, err := v.Verify(ctx, iss.sign(t, cl), ""); !errors.Is(err, ErrIDToken) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := v.Verify(ctx, good, "other-nonce"); !errors.Is(err, ErrIDToken) {
		t.Errorf("nonce mismatch: %v", err)
	}
	// signed by a key the issuer does not publish
	stranger := newFakeIssuer(t, "k1")
	if _, err := v.Verify(ctx, stranger.sign(t, baseClaims("https://issuer.test", "client-a", "")), ""); !errors.Is(err, ErrIDToken) {
		t.Errorf("foreign key: %v", err)
	}

	// key rotation: a token with a new kid triggers one re-fetch
	rotated := newFakeIssuer(t, "k2")
	mu.Lock()
	keys = rotated.jwks()
	mu.Unlock()
	v.tried = time.Time{} // allow the re-fetch now
	if _, err := v.Verify(ctx, rotated.sign(t, baseClaims("https://issuer.test", "client-a", "")), ""); err != nil {
		t.Fatalf("rotated key: %v", err)
	}
	mu.Lock()
	defer mu.Unlock()
	if fetches > 3 {
		t.Fatalf("fetched keys %d times", fetches)
	}
}

func appleKeyPEM(t *testing.T) (*ecdsa.PrivateKey, []byte) {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(k)
	if err != nil {
		t.Fatal(err)
	}
	return k, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
}

func TestAppleWebSignIn(t *testing.T) {
	iss := newFakeIssuer(t, "apple-1")
	ecKey, pemKey := appleKeyPEM(t)
	var nonce string
	var gotSecret url.Values

	mux := http.NewServeMux()
	mux.HandleFunc("/auth/keys", func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(iss.jwks()) })
	mux.HandleFunc("/auth/token", func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		gotSecret = r.PostForm
		if r.PostForm.Get("code") != "the-code" {
			http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
			return
		}
		id := iss.sign(t, baseClaims("https://appleid.apple.com", "com.example.web", nonce))
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "at", "refresh_token": "rt", "expires_in": 3600, "id_token": id})
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	p, err := NewAppleProvider(AppleConfig{ClientID: "com.example.web", TeamID: "TEAM123456", KeyID: "KEY123",
		PrivateKey: pemKey, RedirectURL: "https://shop.test/auth/apple/callback"})
	if err != nil {
		t.Fatal(err)
	}
	p.authURL, p.tokenURL, p.ids.JWKSURL = srv.URL+"/auth/authorize", srv.URL+"/auth/token", srv.URL+"/auth/keys"

	// 1. redirect
	w := httptest.NewRecorder()
	c := context.NewContext()
	c.Reset(w, httptest.NewRequest("GET", "/auth/apple", nil))
	if err := p.Redirect(c); err != nil {
		t.Fatal(err)
	}
	loc, _ := url.Parse(w.Header().Get("Location"))
	q := loc.Query()
	if q.Get("response_mode") != "form_post" || q.Get("scope") != "name email" || q.Get("client_id") != "com.example.web" {
		t.Fatalf("auth url = %s", loc)
	}
	nonce = q.Get("nonce")
	var state *http.Cookie
	for _, ck := range w.Result().Cookies() {
		if ck.Name == appleStateCookie {
			state = ck
		}
	}
	if state == nil || state.SameSite != http.SameSiteNoneMode || !state.Secure {
		t.Fatalf("state cookie = %+v", state)
	}

	// 2. Apple posts back
	post := func(form url.Values, withCookie bool) (*User, error) {
		r := httptest.NewRequest("POST", "/auth/apple/callback", strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		if withCookie {
			r.AddCookie(&http.Cookie{Name: appleStateCookie, Value: state.Value})
		}
		cc := context.NewContext()
		cc.Reset(httptest.NewRecorder(), r)
		return p.User(cc)
	}
	form := url.Values{"state": {q.Get("state")}, "code": {"the-code"},
		"user": {`{"name":{"firstName":"Jane","lastName":"Perera"},"email":"x1y2@privaterelay.appleid.com"}`}}
	if _, err := post(form, false); !errors.Is(err, ErrInvalidState) {
		t.Fatalf("no cookie: %v", err)
	}
	u, err := post(form, true)
	if err != nil {
		t.Fatal(err)
	}
	if u.ID != "001234.abcd" || !u.EmailVerified || u.Name != "Jane Perera" || u.RefreshToken != "rt" || u.Provider != "apple" {
		t.Fatalf("user = %+v", u)
	}

	// the client secret is an ES256 JWT for Apple, signed with the key
	ver, err := auth.NewJWTVerifier(&ecKey.PublicKey, "KEY123")
	if err != nil {
		t.Fatal(err)
	}
	claims, err := ver.Issuer("TEAM123456").Audience("https://appleid.apple.com").VerifyToken(gotSecret.Get("client_secret"))
	if err != nil || claims.Sub != "com.example.web" {
		t.Fatalf("client secret: %+v %v", claims, err)
	}

	// a forged state is refused
	form.Set("state", "nope")
	if _, err := post(form, true); !errors.Is(err, ErrInvalidState) {
		t.Fatalf("forged state: %v", err)
	}
}

func TestAppleNativeIDToken(t *testing.T) {
	iss := newFakeIssuer(t, "apple-1")
	_, pemKey := appleKeyPEM(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(iss.jwks()) }))
	defer srv.Close()
	p, err := NewAppleProvider(AppleConfig{ClientID: "com.example.web", TeamID: "T", KeyID: "K", PrivateKey: pemKey,
		ExtraClientIDs: []string{"com.example.ios"}})
	if err != nil {
		t.Fatal(err)
	}
	p.ids.JWKSURL = srv.URL
	tok := iss.sign(t, baseClaims("https://appleid.apple.com", "com.example.ios", "hashed-nonce"))
	u, err := p.UserFromIDToken(stdctx.Background(), tok, "hashed-nonce")
	if err != nil || u.Email != "x1y2@privaterelay.appleid.com" {
		t.Fatalf("native: %+v %v", u, err)
	}
	if _, err := NewAppleProvider(AppleConfig{ClientID: "x"}); err == nil {
		t.Fatal("incomplete config accepted")
	}
}

func TestGoogleIDTokenAndVerifiedFlags(t *testing.T) {
	iss := newFakeIssuer(t, "g1")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write(iss.jwks()) }))
	defer srv.Close()
	g := NewGoogleProvider(Config{ClientID: "web.apps.googleusercontent.com"})
	g.idOnce.Do(func() {
		g.ids = GoogleIDTokens("web.apps.googleusercontent.com", "android.apps.googleusercontent.com")
		g.ids.JWKSURL = srv.URL
	})
	c := baseClaims("https://accounts.google.com", "android.apps.googleusercontent.com", "")
	c["email"], c["email_verified"], c["name"] = "jane@gmail.com", true, "Jane"
	u, err := g.UserFromIDToken(stdctx.Background(), iss.sign(t, c), "")
	if err != nil || !u.EmailVerified || u.Email != "jane@gmail.com" || u.Provider != "google" {
		t.Fatalf("google id token: %+v %v", u, err)
	}

	raw := map[string]any{"email_verified": "false"}
	if claimBool(raw, "email_verified") || !claimBool(map[string]any{"v": true}, "v") {
		t.Fatal("claimBool")
	}
}
