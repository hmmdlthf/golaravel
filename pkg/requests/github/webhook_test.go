package github

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/golaravel/golaravel/pkg/requests"
)

func mustTime(t *testing.T, s string) time.Time {
	t.Helper()
	v, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func sign(secret string, body []byte) string {
	m := hmac.New(sha256.New, []byte(secret))
	m.Write(body)
	return "sha256=" + hex.EncodeToString(m.Sum(nil))
}

func hook(event, sig string) http.Header {
	h := http.Header{}
	if event != "" {
		h.Set("X-GitHub-Event", event)
	}
	if sig != "" {
		h.Set("X-Hub-Signature-256", sig)
	}
	return h
}

func TestWebhookSignature(t *testing.T) {
	body := []byte(`{"issue":{"number":12}}`)
	tr, err := New(Config{Repo: "acme/app", Token: "t", WebhookSecret: "whsec"})
	if err != nil {
		t.Fatal(err)
	}
	good := sign("whsec", body)
	if n, rel, err := tr.Webhook(hook("issues", good), body); err != nil || !rel || n != 12 {
		t.Errorf("good: n=%d rel=%v err=%v", n, rel, err)
	}
	bad := map[string]string{
		"wrong secret": sign("other", body),
		"missing":      "",
		"wrong prefix": "sha1=" + strings.TrimPrefix(good, "sha256="),
		"no prefix":    strings.TrimPrefix(good, "sha256="),
		"not hex":      "sha256=zz",
		"truncated":    good[:len(good)-2],
	}
	for name, sig := range bad {
		_, rel, err := tr.Webhook(hook("issues", sig), body)
		if !errors.Is(err, requests.ErrBadSignature) || rel {
			t.Errorf("%s: rel=%v err=%v", name, rel, err)
		}
	}
	// The signature covers the body: a changed body fails.
	if _, _, err := tr.Webhook(hook("issues", good), []byte(`{"issue":{"number":13}}`)); !errors.Is(err, requests.ErrBadSignature) {
		t.Errorf("tampered body: %v", err)
	}
	// An empty configured secret refuses everything, even a signature made
	// with the empty key.
	open, err := New(Config{Repo: "acme/app", Token: "t"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := open.Webhook(hook("issues", sign("", body)), body); !errors.Is(err, requests.ErrBadSignature) {
		t.Errorf("empty secret: %v", err)
	}
}

func TestWebhookEvents(t *testing.T) {
	tr, err := New(Config{Repo: "acme/app", Token: "t", WebhookSecret: "whsec"})
	if err != nil {
		t.Fatal(err)
	}
	call := func(event, body string) (int, bool, error) {
		return tr.Webhook(hook(event, sign("whsec", []byte(body))), []byte(body))
	}
	if n, rel, err := call("issues", `{"action":"closed","issue":{"number":4}}`); err != nil || !rel || n != 4 {
		t.Errorf("issues: %d %v %v", n, rel, err)
	}
	if n, rel, err := call("issue_comment", `{"action":"created","issue":{"number":5},"comment":{"id":1}}`); err != nil || !rel || n != 5 {
		t.Errorf("issue_comment: %d %v %v", n, rel, err)
	}
	if _, rel, err := call("issue_comment", `{"issue":{"number":6,"pull_request":{"url":"x"}}}`); err != nil || rel {
		t.Errorf("pull request comment: rel=%v err=%v", rel, err)
	}
	if _, rel, err := call("issues", `{"issue":{"number":6,"pull_request":{"url":"x"}}}`); err != nil || rel {
		t.Errorf("pull request issue: rel=%v err=%v", rel, err)
	}
	if _, rel, err := call("ping", `{"zen":"x"}`); err != nil || rel {
		t.Errorf("ping: rel=%v err=%v", rel, err)
	}
	if _, rel, err := call("push", `not json at all`); err != nil || rel {
		t.Errorf("unknown event: rel=%v err=%v", rel, err)
	}
	if _, rel, err := call("", `{}`); err != nil || rel {
		t.Errorf("no event header: rel=%v err=%v", rel, err)
	}
	for _, body := range []string{`{not json`, `{"issue":{}}`, `{}`} {
		if _, rel, err := call("issues", body); err == nil || rel {
			t.Errorf("body %q: rel=%v err=%v", body, rel, err)
		}
	}
	// A body over 1 MiB is an error, even when it is signed.
	big := `{"issue":{"number":1},"pad":"` + strings.Repeat("x", maxResponseBytes) + `"}`
	if _, rel, err := call("issues", big); err == nil || rel {
		t.Errorf("oversized: rel=%v err=%v", rel, err)
	}
}

func TestWebhookErrorsHideTheSecret(t *testing.T) {
	tr, _ := New(Config{Repo: "acme/app", Token: "tok-123", WebhookSecret: "whsec-456"})
	body := []byte(`{}`)
	_, _, err := tr.Webhook(hook("issues", sign("whsec-456", body)), body)
	if err == nil {
		t.Fatal("expected error")
	}
	for _, s := range []string{"whsec-456", "tok-123", sign("whsec-456", body)} {
		if strings.Contains(err.Error(), s) {
			t.Errorf("error leaks %q: %v", s, err)
		}
	}
}
