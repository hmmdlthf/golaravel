package github

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/golaravel/golaravel/pkg/requests"
)

// Webhook checks a webhook call and returns the issue it is about. The call
// must carry X-Hub-Signature-256: "sha256=" and the hex HMAC-SHA256 of the raw
// body under the webhook secret. An empty secret refuses every call. Events
// other than issues and issue_comment, and events about pull requests, are not
// relevant. It never puts the secret or the signature in an error.
func (t *Tracker) Webhook(h http.Header, body []byte) (issue int, relevant bool, err error) {
	if len(body) > maxResponseBytes {
		return 0, false, errors.New("github: webhook body is too large")
	}
	if !t.signed(h.Get("X-Hub-Signature-256"), body) {
		return 0, false, requests.ErrBadSignature
	}
	switch h.Get("X-GitHub-Event") {
	case "issues", "issue_comment":
	default:
		return 0, false, nil
	}
	var ev struct {
		Issue *struct {
			Number      int             `json:"number"`
			PullRequest json.RawMessage `json:"pull_request"`
		} `json:"issue"`
	}
	if err := json.Unmarshal(body, &ev); err != nil {
		return 0, false, errors.New("github: webhook body is not valid JSON")
	}
	if ev.Issue == nil || ev.Issue.Number <= 0 {
		return 0, false, fmt.Errorf("github: webhook has no issue number")
	}
	if isPullRequest(ev.Issue.PullRequest) {
		return 0, false, nil
	}
	return ev.Issue.Number, true, nil
}

// signed compares the header with the HMAC of the body in constant time.
func (t *Tracker) signed(header string, body []byte) bool {
	if t.secret == "" {
		return false
	}
	hexSig, ok := strings.CutPrefix(header, "sha256=")
	if !ok {
		return false
	}
	got, err := hex.DecodeString(hexSig)
	if err != nil {
		return false
	}
	mac := hmac.New(sha256.New, []byte(t.secret))
	mac.Write(body)
	return hmac.Equal(got, mac.Sum(nil))
}
