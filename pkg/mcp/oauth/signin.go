package oauth

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"html/template"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/golaravel/golaravel/pkg/auth"
	"github.com/golaravel/golaravel/pkg/ratelimit"
)

// PasswordSignInOptions configures PasswordSignIn.
type PasswordSignInOptions struct {
	// Secret signs the short sign-in cookie; at least 32 random bytes,
	// the same on every instance. Required.
	Secret []byte
	// Check verifies an email and password; an error means they are wrong
	// (its text is not shown). Required.
	Check func(ctx context.Context, r *http.Request, email, password string) (*Identity, error)
	// TOTPSecret returns the user's TOTP secret, or "" without 2FA.
	TOTPSecret func(ctx context.Context, id *Identity) string
	TOTP       *auth.TOTPManager // default auth.NewTOTPManager()
	Brand      func(r *http.Request) Brand
	// TTL is how long the sign-in lasts for connecting (default 15 minutes).
	TTL time.Duration
	// MaxAttempts per IP and email in 15 minutes (default 5).
	MaxAttempts int
}

const signinCookie = "mcp_oauth_signin"

// PasswordSignIn is a ready Options.SignIn: an email and password form,
// then a TOTP code when the user has two-factor authentication. The
// sign-in is kept in a signed cookie for TTL, only for connecting apps;
// it does not sign the user in to the app. Apps with their own sign-in
// (a panel session) should pass a SignIn that uses it instead.
func PasswordSignIn(o PasswordSignInOptions) func(w http.ResponseWriter, r *http.Request) (*Identity, bool) {
	if len(o.Secret) < 32 || o.Check == nil {
		panic("oauth: PasswordSignIn needs a Secret of at least 32 bytes and Check")
	}
	if o.TOTP == nil {
		o.TOTP = auth.NewTOTPManager()
	}
	if o.TTL <= 0 {
		o.TTL = 15 * time.Minute
	}
	if o.MaxAttempts <= 0 {
		o.MaxAttempts = 5
	}
	return func(w http.ResponseWriter, r *http.Request) (*Identity, bool) {
		if c, err := r.Cookie(signinCookie); err == nil {
			if id, ok := verifySigned(o.Secret, c.Value, "signin"); ok {
				return id, true
			}
		}
		brand := Brand{Name: "this app"}
		if o.Brand != nil {
			brand = o.Brand(r)
		}
		dir := path.Dir(r.URL.Path) + "/"
		v := signinView{Action: r.URL.RequestURI(), CSRFField: csrfField, CSRFToken: setCSRF(w, r, dir), Brand: brand}
		show := func(status int) {
			secureHeaders(w)
			RenderPage(w, status, brand, "Sign in", signinBody, v)
		}
		if r.Method != http.MethodPost {
			show(http.StatusOK)
			return nil, false
		}
		step := r.PostFormValue("signin_step")
		if step == "" {
			show(http.StatusOK)
			return nil, false
		}
		if !checkCSRF(r) {
			v.Error = "This page expired. Please sign in again."
			show(http.StatusOK)
			return nil, false
		}
		ctx := r.Context()
		done := func(id *Identity) (*Identity, bool) {
			http.SetCookie(w, &http.Cookie{Name: signinCookie, Value: sign(o.Secret, id, "signin", o.TTL), Path: dir,
				HttpOnly: true, Secure: isHTTPS(r), SameSite: http.SameSiteLaxMode, MaxAge: int(o.TTL.Seconds())})
			http.Redirect(w, r, r.URL.RequestURI(), http.StatusSeeOther)
			return nil, false
		}
		throttled := func(email string) bool {
			res, err := ratelimit.Hit("mcp-oauth:signin:"+ClientIP(r)+":"+strings.ToLower(email), o.MaxAttempts, 15*time.Minute)
			return err == nil && !res.Allowed
		}

		switch step {
		case "password":
			email := strings.TrimSpace(r.PostFormValue("email"))
			v.Email = email
			if throttled(email) {
				v.Error = "Too many attempts. Try again in a few minutes."
				show(http.StatusTooManyRequests)
				return nil, false
			}
			id, err := o.Check(ctx, r, email, r.PostFormValue("password"))
			if err != nil || id == nil || id.UserID == "" {
				v.Error = "Wrong email or password."
				show(http.StatusOK)
				return nil, false
			}
			if id.Email == "" {
				id.Email = email
			}
			if o.TOTPSecret != nil && o.TOTPSecret(ctx, id) != "" {
				v.Pending = sign(o.Secret, id, "totp", 5*time.Minute)
				show(http.StatusOK)
				return nil, false
			}
			return done(id)
		case "totp":
			id, ok := verifySigned(o.Secret, r.PostFormValue("pending"), "totp")
			if !ok {
				v.Error = "The sign-in expired. Please sign in again."
				show(http.StatusOK)
				return nil, false
			}
			v.Pending = r.PostFormValue("pending")
			if throttled(id.Email) {
				v.Error = "Too many attempts. Try again in a few minutes."
				show(http.StatusTooManyRequests)
				return nil, false
			}
			secret := ""
			if o.TOTPSecret != nil {
				secret = o.TOTPSecret(ctx, id)
			}
			if secret == "" || !o.TOTP.VerifyCode(secret, strings.ReplaceAll(r.PostFormValue("code"), " ", "")) {
				v.Error = "Wrong code."
				show(http.StatusOK)
				return nil, false
			}
			return done(id)
		}
		show(http.StatusBadRequest)
		return nil, false
	}
}

type signinView struct {
	Brand     Brand
	Action    string
	CSRFField string
	CSRFToken string
	Email     string
	Pending   string
	Error     string
}

var signinBody = template.Must(template.New("signin").Parse(`<h1>Sign in to connect an AI app</h1>
{{if .Error}}<div class="err" role="alert">{{.Error}}</div>{{end}}
<form method="post" action="{{.Action}}">
<input type="hidden" name="{{.CSRFField}}" value="{{.CSRFToken}}">
{{if .Pending}}
<input type="hidden" name="signin_step" value="totp"><input type="hidden" name="pending" value="{{.Pending}}">
<p>Enter the code from your authenticator app.</p>
<label for="code">Code</label><input id="code" name="code" type="text" inputmode="numeric" autocomplete="one-time-code" required autofocus>
{{else}}
<input type="hidden" name="signin_step" value="password">
<label for="email">Email</label><input id="email" name="email" type="email" value="{{.Email}}" autocomplete="username" required autofocus>
<label for="password">Password</label><input id="password" name="password" type="password" autocomplete="current-password" required>
{{end}}
<div class="actions"><button type="submit" class="primary">Continue</button></div>
</form>`))

type signed struct {
	Identity
	Purpose string `json:"p"`
	Exp     int64  `json:"e"`
}

func sign(secret []byte, id *Identity, purpose string, ttl time.Duration) string {
	raw, _ := json.Marshal(signed{Identity: *id, Purpose: purpose, Exp: time.Now().Add(ttl).Unix()})
	payload := base64.RawURLEncoding.EncodeToString(raw)
	return payload + "." + base64.RawURLEncoding.EncodeToString(mac(secret, payload))
}

func mac(secret []byte, payload string) []byte {
	m := hmac.New(sha256.New, secret)
	m.Write([]byte("golaravel-mcp-oauth\x00" + payload))
	return m.Sum(nil)
}

func verifySigned(secret []byte, v, purpose string) (*Identity, bool) {
	payload, sig, ok := strings.Cut(v, ".")
	if !ok {
		return nil, false
	}
	got, err := base64.RawURLEncoding.DecodeString(sig)
	if err != nil || !hmac.Equal(got, mac(secret, payload)) {
		return nil, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return nil, false
	}
	var s signed
	if json.Unmarshal(raw, &s) != nil || s.Purpose != purpose || time.Now().Unix() >= s.Exp || s.UserID == "" {
		return nil, false
	}
	return &s.Identity, true
}
