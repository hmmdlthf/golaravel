package notification

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/goccy/go-json"
)

// FCMDriver sends pushes through Firebase Cloud Messaging's HTTP v1 API. One
// Firebase project reaches Android apps, iOS apps (FCM forwards to APNs once
// the APNs key is uploaded in the Firebase console) and web apps using the
// Firebase JS SDK, so a single driver serves every installed app.
//
// It signs in with a service account (Firebase console: Project settings ›
// Service accounts › Generate new private key) and caches the access token.
// HTTP v1 takes one device per request, so a message with several Tokens
// is sent to each (a few at a time). Tokens FCM reports as gone are handed
// to OnInvalidToken, or removed from the DeviceStore set with
// RemoveInvalidFrom, so dead devices stop being tried.
type FCMDriver struct {
	projectID   string
	clientEmail string
	key         *rsa.PrivateKey
	tokenURI    string
	endpoint    string
	httpClient  *http.Client

	// OnInvalidToken is called for each token FCM says is unregistered or
	// invalid.
	OnInvalidToken func(ctx context.Context, token string)
	// Concurrency is how many tokens are sent at once (default 8).
	Concurrency int

	mu          sync.Mutex
	accessToken string
	expiry      time.Time
	now         func() time.Time
}

// ErrFCMInvalidToken marks a token FCM no longer accepts.
var ErrFCMInvalidToken = errors.New("fcm: token is unregistered or invalid")

type serviceAccount struct {
	Type        string `json:"type"`
	ProjectID   string `json:"project_id"`
	ClientEmail string `json:"client_email"`
	PrivateKey  string `json:"private_key"`
	TokenURI    string `json:"token_uri"`
}

// NewFCMDriver creates a driver from a service account JSON key file.
func NewFCMDriver(serviceAccountJSON []byte) (*FCMDriver, error) {
	var sa serviceAccount
	if err := json.Unmarshal(serviceAccountJSON, &sa); err != nil {
		return nil, fmt.Errorf("fcm: service account JSON: %w", err)
	}
	if sa.ProjectID == "" || sa.ClientEmail == "" || sa.PrivateKey == "" {
		return nil, errors.New("fcm: service account JSON needs project_id, client_email and private_key")
	}
	block, _ := pem.Decode([]byte(sa.PrivateKey))
	if block == nil {
		return nil, errors.New("fcm: service account private_key is not PEM")
	}
	var key *rsa.PrivateKey
	if k, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		rk, ok := k.(*rsa.PrivateKey)
		if !ok {
			return nil, errors.New("fcm: service account key is not RSA")
		}
		key = rk
	} else if rk, err2 := x509.ParsePKCS1PrivateKey(block.Bytes); err2 == nil {
		key = rk
	} else {
		return nil, fmt.Errorf("fcm: service account private_key: %w", err)
	}
	if sa.TokenURI == "" {
		sa.TokenURI = "https://oauth2.googleapis.com/token"
	}
	return &FCMDriver{
		projectID: sa.ProjectID, clientEmail: sa.ClientEmail, key: key, tokenURI: sa.TokenURI,
		endpoint:   "https://fcm.googleapis.com/v1/projects/" + url.PathEscape(sa.ProjectID) + "/messages:send",
		httpClient: &http.Client{Timeout: 10 * time.Second},
		now:        time.Now,
	}, nil
}

// RemoveInvalidFrom removes tokens FCM rejects from store.
func (d *FCMDriver) RemoveInvalidFrom(store DeviceStore) *FCMDriver {
	d.OnInvalidToken = func(ctx context.Context, token string) { _ = store.Remove(ctx, token) }
	return d
}

// SetHTTPClient replaces the HTTP client (proxies, tests).
func (d *FCMDriver) SetHTTPClient(c *http.Client) *FCMDriver {
	d.httpClient = c
	return d
}

// ProjectID returns the Firebase project.
func (d *FCMDriver) ProjectID() string { return d.projectID }

// SendPush sends msg to its Token, each of its Tokens, or its Topic. It
// returns an error when a send failed for a reason other than a dead token;
// dead tokens go to OnInvalidToken.
func (d *FCMDriver) SendPush(ctx context.Context, msg *PushMessage) error {
	var targets []string
	if msg.Token != "" {
		targets = append(targets, msg.Token)
	}
	for _, t := range msg.Tokens {
		if t != "" && t != msg.Token {
			targets = append(targets, t)
		}
	}
	if len(targets) == 0 {
		if msg.Topic == "" {
			return errors.New("fcm: message has no token or topic")
		}
		return d.sendOne(ctx, msg, "", msg.Topic)
	}

	n := d.Concurrency
	if n <= 0 {
		n = 8
	}
	sem := make(chan struct{}, n)
	var mu sync.Mutex
	var errs []error
	var wg sync.WaitGroup
	for _, tok := range targets {
		wg.Add(1)
		sem <- struct{}{}
		go func(tok string) {
			defer wg.Done()
			defer func() { <-sem }()
			err := d.sendOne(ctx, msg, tok, "")
			if errors.Is(err, ErrFCMInvalidToken) {
				if d.OnInvalidToken != nil {
					d.OnInvalidToken(ctx, tok)
				}
				return
			}
			if err != nil {
				mu.Lock()
				errs = append(errs, err)
				mu.Unlock()
			}
		}(tok)
	}
	wg.Wait()
	return errors.Join(errs...)
}

// fcmMessage builds the v1 message body.
func fcmMessage(msg *PushMessage, token, topic string) map[string]any {
	m := map[string]any{}
	if token != "" {
		m["token"] = token
	} else {
		m["topic"] = topic
	}
	if msg.Title != "" || msg.Body != "" || msg.ImageURL != "" {
		n := map[string]any{"title": msg.Title, "body": msg.Body}
		if msg.ImageURL != "" {
			n["image"] = msg.ImageURL
		}
		m["notification"] = n
	}
	if len(msg.Data) > 0 {
		// FCM data values must be strings
		data := make(map[string]string, len(msg.Data))
		for k, v := range msg.Data {
			switch s := v.(type) {
			case string:
				data[k] = s
			case nil:
				data[k] = ""
			default:
				if raw, err := json.Marshal(s); err == nil {
					data[k] = string(raw)
				} else {
					data[k] = fmt.Sprint(s)
				}
			}
		}
		m["data"] = data
	}
	android := map[string]any{"priority": "high"}
	an := map[string]any{}
	if msg.Sound != "" {
		an["sound"] = msg.Sound
	}
	if msg.ClickAction != "" {
		an["click_action"] = msg.ClickAction
	}
	if len(an) > 0 {
		android["notification"] = an
	}
	m["android"] = android
	aps := map[string]any{}
	if msg.Sound != "" {
		aps["sound"] = msg.Sound
	}
	if msg.Badge > 0 {
		aps["badge"] = msg.Badge
	}
	if len(aps) > 0 {
		m["apns"] = map[string]any{"payload": map[string]any{"aps": aps}}
	}
	if strings.HasPrefix(msg.ClickAction, "https://") {
		m["webpush"] = map[string]any{"fcm_options": map[string]any{"link": msg.ClickAction}}
	}
	return map[string]any{"message": m}
}

func (d *FCMDriver) sendOne(ctx context.Context, msg *PushMessage, token, topic string) error {
	body, err := json.Marshal(fcmMessage(msg, token, topic))
	if err != nil {
		return err
	}
	for attempt := 0; ; attempt++ {
		access, err := d.token(ctx)
		if err != nil {
			return err
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.endpoint, bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Bearer "+access)
		req.Header.Set("Content-Type", "application/json")
		resp, err := d.httpClient.Do(req)
		if err != nil {
			if attempt == 0 {
				continue
			}
			return fmt.Errorf("fcm: request failed: %w", err)
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			return nil
		}
		fe := parseFCMError(resp.StatusCode, raw)
		if fe.invalidToken() {
			return fmt.Errorf("%w: %s", ErrFCMInvalidToken, fe.Error())
		}
		if attempt == 0 {
			switch {
			case resp.StatusCode == http.StatusUnauthorized:
				d.forgetToken()
				continue
			case resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode >= 500:
				wait := time.Second
				if s, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && s > 0 && s <= 5 {
					wait = time.Duration(s) * time.Second
				}
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-time.After(wait):
				}
				continue
			}
		}
		return fe
	}
}

type fcmError struct {
	Status    int
	Code      string // e.g. "NOT_FOUND"
	ErrorCode string // FCM's own code, e.g. "UNREGISTERED"
	Message   string
	TokenBad  bool
}

func (e *fcmError) Error() string {
	code := e.ErrorCode
	if code == "" {
		code = e.Code
	}
	return fmt.Sprintf("fcm: status %d %s: %s", e.Status, code, e.Message)
}

func (e *fcmError) invalidToken() bool {
	return e.ErrorCode == "UNREGISTERED" || e.TokenBad ||
		(e.Status == http.StatusNotFound && e.ErrorCode == "")
}

func parseFCMError(status int, raw []byte) *fcmError {
	var body struct {
		Error struct {
			Message string `json:"message"`
			Status  string `json:"status"`
			Details []struct {
				Type            string `json:"@type"`
				ErrorCode       string `json:"errorCode"`
				FieldViolations []struct {
					Field string `json:"field"`
				} `json:"fieldViolations"`
			} `json:"details"`
		} `json:"error"`
	}
	fe := &fcmError{Status: status}
	if json.Unmarshal(raw, &body) != nil {
		fe.Message = strings.TrimSpace(string(raw))
		return fe
	}
	fe.Code, fe.Message = body.Error.Status, body.Error.Message
	for _, det := range body.Error.Details {
		if det.ErrorCode != "" {
			fe.ErrorCode = det.ErrorCode
		}
		for _, v := range det.FieldViolations {
			if v.Field == "message.token" {
				fe.TokenBad = true
			}
		}
	}
	return fe
}

func (d *FCMDriver) forgetToken() {
	d.mu.Lock()
	d.accessToken = ""
	d.mu.Unlock()
}

// token returns a cached access token, fetching a new one a minute before
// the old one expires.
func (d *FCMDriver) token(ctx context.Context) (string, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	now := d.now()
	if d.accessToken != "" && now.Before(d.expiry.Add(-time.Minute)) {
		return d.accessToken, nil
	}
	assertion, err := d.assertion(now)
	if err != nil {
		return "", err
	}
	form := url.Values{"grant_type": {"urn:ietf:params:oauth:grant-type:jwt-bearer"}, "assertion": {assertion}}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.tokenURI, strings.NewReader(form.Encode()))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := d.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("fcm: getting an access token: %w", err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("fcm: getting an access token: status %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}
	var tok struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int64  `json:"expires_in"`
	}
	if err := json.Unmarshal(raw, &tok); err != nil || tok.AccessToken == "" {
		return "", errors.New("fcm: token response had no access_token")
	}
	if tok.ExpiresIn <= 0 {
		tok.ExpiresIn = 3600
	}
	d.accessToken, d.expiry = tok.AccessToken, now.Add(time.Duration(tok.ExpiresIn)*time.Second)
	return d.accessToken, nil
}

// assertion is the RS256 JWT a service account trades for an access token.
func (d *FCMDriver) assertion(now time.Time) (string, error) {
	b64 := base64.RawURLEncoding
	header, _ := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT"})
	claims, _ := json.Marshal(map[string]any{
		"iss":   d.clientEmail,
		"scope": "https://www.googleapis.com/auth/firebase.messaging",
		"aud":   d.tokenURI,
		"iat":   now.Unix(),
		"exp":   now.Add(time.Hour).Unix(),
	})
	msg := b64.EncodeToString(header) + "." + b64.EncodeToString(claims)
	sum := sha256.Sum256([]byte(msg))
	sig, err := rsa.SignPKCS1v15(rand.Reader, d.key, crypto.SHA256, sum[:])
	if err != nil {
		return "", fmt.Errorf("fcm: signing the token request: %w", err)
	}
	return msg + "." + b64.EncodeToString(sig), nil
}
