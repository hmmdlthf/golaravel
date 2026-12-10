package notification

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/goccy/go-json"
)

type fakeFCM struct {
	t          *testing.T
	pub        *rsa.PublicKey
	srv        *httptest.Server
	tokenCalls atomic.Int32
	mu         sync.Mutex
	sent       []map[string]any
	// behaviour per device token
	dead      map[string]bool
	fail5xx   atomic.Int32 // fail this many sends with 503 first
	reject401 atomic.Int32 // answer this many sends with 401 first
}

func newFakeFCM(t *testing.T) (*fakeFCM, []byte) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	der, _ := x509.MarshalPKCS8PrivateKey(key)
	f := &fakeFCM{t: t, pub: &key.PublicKey, dead: map[string]bool{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/token", f.handleToken)
	mux.HandleFunc("/v1/projects/demo-proj/messages:send", f.handleSend)
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	sa, _ := json.Marshal(map[string]string{
		"type": "service_account", "project_id": "demo-proj",
		"client_email": "push@demo-proj.iam.gserviceaccount.com",
		"private_key":  string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})),
		"token_uri":    f.srv.URL + "/token",
	})
	return f, sa
}

func (f *fakeFCM) handleToken(w http.ResponseWriter, r *http.Request) {
	f.tokenCalls.Add(1)
	_ = r.ParseForm()
	if r.PostForm.Get("grant_type") != "urn:ietf:params:oauth:grant-type:jwt-bearer" {
		http.Error(w, "bad grant", 400)
		return
	}
	parts := strings.Split(r.PostForm.Get("assertion"), ".")
	if len(parts) != 3 {
		http.Error(w, "bad assertion", 400)
		return
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	sig, _ := base64.RawURLEncoding.DecodeString(parts[2])
	if rsa.VerifyPKCS1v15(f.pub, crypto.SHA256, sum[:], sig) != nil {
		http.Error(w, "bad signature", 401)
		return
	}
	claims, _ := base64.RawURLEncoding.DecodeString(parts[1])
	var c map[string]any
	_ = json.Unmarshal(claims, &c)
	if c["scope"] != "https://www.googleapis.com/auth/firebase.messaging" || c["iss"] != "push@demo-proj.iam.gserviceaccount.com" {
		http.Error(w, "bad claims", 400)
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "ya29.test", "expires_in": 3599, "token_type": "Bearer"})
}

func (f *fakeFCM) handleSend(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Bearer ya29.test" {
		http.Error(w, "no auth", 401)
		return
	}
	if f.reject401.Load() > 0 {
		f.reject401.Add(-1)
		http.Error(w, `{"error":{"status":"UNAUTHENTICATED","message":"expired"}}`, 401)
		return
	}
	if f.fail5xx.Load() > 0 {
		f.fail5xx.Add(-1)
		w.Header().Set("Retry-After", "1")
		http.Error(w, `{"error":{"status":"UNAVAILABLE","message":"try later"}}`, 503)
		return
	}
	var body struct {
		Message map[string]any `json:"message"`
	}
	_ = json.NewDecoder(r.Body).Decode(&body)
	tok, _ := body.Message["token"].(string)
	if f.dead[tok] {
		w.WriteHeader(404)
		_, _ = w.Write([]byte(`{"error":{"code":404,"status":"NOT_FOUND","message":"Requested entity was not found.",
			"details":[{"@type":"type.googleapis.com/google.firebase.fcm.v1.FcmError","errorCode":"UNREGISTERED"}]}}`))
		return
	}
	if tok == "malformed" {
		w.WriteHeader(400)
		_, _ = w.Write([]byte(`{"error":{"code":400,"status":"INVALID_ARGUMENT","message":"The registration token is not a valid FCM registration token",
			"details":[{"@type":"type.googleapis.com/google.firebase.fcm.v1.FcmError","errorCode":"INVALID_ARGUMENT"},
			{"@type":"type.googleapis.com/google.rpc.BadRequest","fieldViolations":[{"field":"message.token"}]}]}}`))
		return
	}
	if tok == "bad-payload" {
		w.WriteHeader(400)
		_, _ = w.Write([]byte(`{"error":{"code":400,"status":"INVALID_ARGUMENT","message":"bad data",
			"details":[{"@type":"type.googleapis.com/google.firebase.fcm.v1.FcmError","errorCode":"INVALID_ARGUMENT"}]}}`))
		return
	}
	f.mu.Lock()
	f.sent = append(f.sent, body.Message)
	f.mu.Unlock()
	_, _ = w.Write([]byte(`{"name":"projects/demo-proj/messages/1"}`))
}

func newTestDriver(t *testing.T) (*fakeFCM, *FCMDriver) {
	f, sa := newFakeFCM(t)
	d, err := NewFCMDriver(sa)
	if err != nil {
		t.Fatal(err)
	}
	d.endpoint = f.srv.URL + "/v1/projects/demo-proj/messages:send"
	return f, d
}

func TestFCMDriverSendsV1Messages(t *testing.T) {
	f, d := newTestDriver(t)
	ctx := context.Background()
	err := d.SendPush(ctx, &PushMessage{
		Tokens: []string{"dev-a", "dev-b"}, Title: "Your code", Body: "123456",
		Data:  map[string]any{"code": "123456", "n": 3, "meta": map[string]any{"x": 1}},
		Sound: "default", Badge: 2, ClickAction: "https://shop.test/account",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := d.SendPush(ctx, &PushMessage{Topic: "promos", Title: "Sale"}); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.sent) != 3 {
		t.Fatalf("sent %d messages", len(f.sent))
	}
	if f.tokenCalls.Load() != 1 {
		t.Fatalf("access token fetched %d times, want 1 (cached)", f.tokenCalls.Load())
	}
	var m map[string]any
	for _, s := range f.sent {
		if s["token"] == "dev-a" {
			m = s
		}
	}
	data := m["data"].(map[string]any)
	if data["code"] != "123456" || data["n"] != "3" || data["meta"] != `{"x":1}` {
		t.Fatalf("data = %v", data)
	}
	if m["notification"].(map[string]any)["title"] != "Your code" {
		t.Fatalf("notification = %v", m["notification"])
	}
	aps := m["apns"].(map[string]any)["payload"].(map[string]any)["aps"].(map[string]any)
	if aps["badge"] != float64(2) || aps["sound"] != "default" {
		t.Fatalf("aps = %v", aps)
	}
	if m["webpush"].(map[string]any)["fcm_options"].(map[string]any)["link"] != "https://shop.test/account" {
		t.Fatalf("webpush = %v", m["webpush"])
	}
	if f.sent[2]["topic"] != "promos" {
		t.Fatalf("topic message = %v", f.sent[2])
	}
}

func TestFCMDriverDropsDeadTokens(t *testing.T) {
	f, d := newTestDriver(t)
	ctx := context.Background()
	f.dead["gone"] = true
	store := NewMemoryDeviceStore()
	for _, tok := range []string{"gone", "malformed", "alive"} {
		_ = store.Register(ctx, Device{Token: tok, Platform: "android", Subject: "42"})
	}
	d.RemoveInvalidFrom(store)
	if err := d.SendPush(ctx, &PushMessage{Tokens: []string{"gone", "malformed", "alive"}, Title: "x"}); err != nil {
		t.Fatalf("dead tokens should not fail the send: %v", err)
	}
	left, _ := store.Devices(ctx, "42")
	if len(left) != 1 || left[0].Token != "alive" {
		t.Fatalf("devices left = %v", left)
	}
	// a bad payload is a real error and the token is kept
	_ = store.Register(ctx, Device{Token: "bad-payload", Subject: "42"})
	if err := d.SendPush(ctx, &PushMessage{Token: "bad-payload", Title: "x"}); err == nil {
		t.Fatal("want an error for a bad payload")
	}
	if left, _ := store.Devices(ctx, "42"); len(left) != 2 {
		t.Fatalf("bad-payload token removed: %v", left)
	}
}

func TestFCMDriverRetries(t *testing.T) {
	f, d := newTestDriver(t)
	ctx := context.Background()
	f.reject401.Store(1)
	if err := d.SendPush(ctx, &PushMessage{Token: "a", Title: "x"}); err != nil {
		t.Fatalf("after 401: %v", err)
	}
	if f.tokenCalls.Load() != 2 {
		t.Fatalf("401 should refresh the access token, fetched %d", f.tokenCalls.Load())
	}
	f.fail5xx.Store(1)
	if err := d.SendPush(ctx, &PushMessage{Token: "b", Title: "x"}); err != nil {
		t.Fatalf("after one 503: %v", err)
	}
	f.fail5xx.Store(2)
	if err := d.SendPush(ctx, &PushMessage{Token: "c", Title: "x"}); err == nil || !strings.Contains(err.Error(), "503") {
		t.Fatalf("after two 503s: %v", err)
	}
	if err := d.SendPush(ctx, &PushMessage{Title: "x"}); err == nil {
		t.Fatal("want an error with no target")
	}
}

func TestNewFCMDriverRejectsBadKeys(t *testing.T) {
	for _, raw := range []string{`{}`, `not json`, `{"project_id":"p","client_email":"e","private_key":"nope"}`} {
		if _, err := NewFCMDriver([]byte(raw)); err == nil {
			t.Errorf("%s accepted", raw)
		}
	}
}
