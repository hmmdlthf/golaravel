// Package github is the GitHub driver for the request queue's issue tracker.
// It creates, reads, updates, comments on, labels, closes and finds issues
// over GitHub's REST API and checks webhook signatures. It is the only code in
// the request queue that talks to GitHub.
//
// Only people GitHub calls an owner, member or collaborator of the repository
// can give commands (/quote, /reason) or own an issue Find returns. The
// token's account must therefore be an owner, member or collaborator of the
// repository, or Find will not see the issues the queue creates.
package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	glhttp "github.com/hmmdlthf/golaravel/pkg/http"
	"github.com/hmmdlthf/golaravel/pkg/requests"
)

const (
	defaultBaseURL = "https://api.github.com"
	defaultTimeout = 30 * time.Second

	// maxResponseBytes caps every response read (and every webhook body).
	maxResponseBytes = 1 << 20

	perPage      = 100
	maxFindPages = 10  // Find looks at the newest 1000 issues at most
	maxPages     = 100 // comments of one issue: 10000 at most
	maxReasonLen = 500 // runes
	maxMessage   = 300 // runes of GitHub's message kept in an error
)

// Config configures the driver.
type Config struct {
	Repo          string // "owner/name"
	Token         string
	WebhookSecret string
	BaseURL       string        // default "https://api.github.com"
	Timeout       time.Duration // default 30s
	Client        *glhttp.Client
}

// Tracker is the GitHub issue tracker. It implements requests.Tracker and
// requests.WebhookTracker.
type Tracker struct {
	repo    string
	token   string
	secret  string
	baseURL string
	timeout time.Duration
	client  *glhttp.Client
}

var (
	_ requests.Tracker        = (*Tracker)(nil)
	_ requests.WebhookTracker = (*Tracker)(nil)
)

// New checks the configuration and returns the driver.
func New(cfg Config) (*Tracker, error) {
	if !validRepo(cfg.Repo) {
		return nil, errors.New(`github: Repo must be "owner/name"`)
	}
	if strings.TrimSpace(cfg.Token) == "" {
		return nil, errors.New("github: Token is required")
	}
	base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if base == "" {
		base = defaultBaseURL
	}
	if u, err := url.Parse(base); err != nil || u.Host == "" ||
		(u.Scheme != "https" && !(u.Scheme == "http" && isLoopback(u.Hostname()))) {
		return nil, errors.New("github: BaseURL must be https (http only for localhost)")
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = defaultTimeout
	}
	client := cfg.Client
	if client == nil {
		client = glhttp.NewClient()
	}
	return &Tracker{
		repo: cfg.Repo, token: cfg.Token, secret: cfg.WebhookSecret,
		baseURL: base, timeout: timeout, client: client,
	}, nil
}

func isLoopback(host string) bool {
	return host == "localhost" || host == "127.0.0.1" || host == "::1"
}

// validRepo accepts exactly "owner/name", each part made of the characters
// GitHub allows, so a repo can never change the shape of a request path.
func validRepo(repo string) bool {
	owner, name, ok := strings.Cut(repo, "/")
	if !ok {
		return false
	}
	for _, part := range []string{owner, name} {
		if part == "" || part == "." || part == ".." {
			return false
		}
		for _, r := range part {
			switch {
			case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			default:
				return false
			}
		}
	}
	return true
}

// ---- wire types ----

type apiIssue struct {
	Number      int             `json:"number"`
	State       string          `json:"state"`
	StateReason string          `json:"state_reason"`
	HTMLURL     string          `json:"html_url"`
	Body        string          `json:"body"`
	Labels      []apiLabel      `json:"labels"`
	Association string          `json:"author_association"`
	ClosedBy    *apiUser        `json:"closed_by"`
	Assignees   []apiUser       `json:"assignees"`
	PullRequest json.RawMessage `json:"pull_request"`
}

type apiLabel struct {
	Name string `json:"name"`
}

type apiUser struct {
	Login string `json:"login"`
}

type apiComment struct {
	ID                int64    `json:"id"`
	Body              string   `json:"body"`
	User              *apiUser `json:"user"`
	AuthorAssociation string   `json:"author_association"`
}

func isPullRequest(raw json.RawMessage) bool {
	s := strings.TrimSpace(string(raw))
	return s != "" && s != "null"
}

// issueOf turns the wire form into a requests.Issue (without quote or reason).
func issueOf(a *apiIssue) *requests.Issue {
	is := &requests.Issue{Number: a.Number, URL: a.HTMLURL, Open: a.State == "open", InProgress: len(a.Assignees) > 0}
	if !is.Open {
		switch a.StateReason {
		case "completed":
			is.CloseReason = "completed"
		case "not_planned", "duplicate":
			is.CloseReason = "not_planned"
		}
	}
	for _, l := range a.Labels {
		is.Labels = append(is.Labels, l.Name)
	}
	return is
}

// ---- requests ----

// apiError is a non-2xx answer. Its text names the status and GitHub's
// message and nothing else.
type apiError struct {
	method, path string
	status       int
	message      string
}

func (e *apiError) Error() string {
	s := fmt.Sprintf("github: %s %s: %d %s", e.method, e.path, e.status, statusText(e.status))
	if e.message != "" {
		s += ": " + e.message
	}
	return s
}

func statusText(code int) string {
	switch code {
	case 401:
		return "Unauthorized"
	case 403:
		return "Forbidden"
	case 404:
		return "Not Found"
	case 410:
		return "Gone"
	case 422:
		return "Unprocessable Entity"
	case 429:
		return "Too Many Requests"
	}
	return "error"
}

// scrub removes the token and the webhook secret from text that came from
// outside, and cuts it to a sensible length.
func (t *Tracker) scrub(s string) string {
	for _, secret := range []string{t.token, t.secret} {
		if secret != "" {
			s = strings.ReplaceAll(s, secret, "***")
		}
	}
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) > maxMessage {
		s = string([]rune(s)[:maxMessage])
	}
	return s
}

// do sends one request and decodes a 2xx answer into out (when not nil). An
// error never carries the token: a transport failure keeps the method and
// the path and nothing else.
func (t *Tracker) do(ctx context.Context, method, path string, query map[string]string, body, out any) error {
	req := t.client.Request().
		WithContext(ctx).
		Timeout(t.timeout).
		MaxResponseSize(maxResponseBytes).
		WithToken(t.token).
		WithHeader("Accept", "application/vnd.github+json").
		WithHeader("X-GitHub-Api-Version", "2022-11-28")
	if len(query) > 0 {
		req = req.WithQuery(query)
	}
	var (
		resp *glhttp.Response
		err  error
	)
	if body != nil {
		resp, err = req.Send(method, t.baseURL+path, body)
	} else {
		resp, err = req.Send(method, t.baseURL+path)
	}
	if err != nil {
		switch {
		case ctx.Err() != nil:
			return fmt.Errorf("github: %s %s: %w", method, path, ctx.Err())
		case errors.Is(err, glhttp.ErrResponseTooLarge):
			return fmt.Errorf("github: %s %s: %w", method, path, glhttp.ErrResponseTooLarge)
		}
		return fmt.Errorf("github: %s %s: request failed", method, path)
	}
	if resp == nil {
		return fmt.Errorf("github: %s %s: no response", method, path)
	}
	raw := resp.Body()
	if len(raw) > maxResponseBytes {
		return fmt.Errorf("github: %s %s: %w", method, path, glhttp.ErrResponseTooLarge)
	}
	if code := resp.StatusCode(); code < 200 || code >= 300 {
		var m struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(raw, &m)
		return &apiError{method: method, path: path, status: code, message: t.scrub(m.Message)}
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("github: %s %s: the answer is not valid JSON", method, path)
	}
	return nil
}

func (t *Tracker) issuePath(number int, suffix string) (string, error) {
	if number <= 0 {
		return "", fmt.Errorf("github: invalid issue number %d", number)
	}
	return "/repos/" + t.repo + "/issues/" + strconv.Itoa(number) + suffix, nil
}

// ---- Tracker ----

// Create opens an issue.
func (t *Tracker) Create(ctx context.Context, in requests.NewIssue) (*requests.Issue, error) {
	body := map[string]any{"title": in.Title, "body": in.Body, "labels": in.Labels}
	if in.Labels == nil {
		body["labels"] = []string{}
	}
	var a apiIssue
	if err := t.do(ctx, "POST", "/repos/"+t.repo+"/issues", nil, body, &a); err != nil {
		return nil, err
	}
	if a.Number <= 0 {
		return nil, errors.New("github: POST issue: the answer has no issue number")
	}
	return issueOf(&a), nil
}

// Get reads an issue: its state, labels, whether someone is assigned, the latest trusted /quote and the
// closer's latest trusted /reason. A missing issue wraps requests.ErrNotFound.
func (t *Tracker) Get(ctx context.Context, number int) (*requests.Issue, error) {
	path, err := t.issuePath(number, "")
	if err != nil {
		return nil, err
	}
	var a apiIssue
	if err := t.do(ctx, "GET", path, nil, nil, &a); err != nil {
		var ae *apiError
		if errors.As(err, &ae) && (ae.status == 404 || ae.status == 410) {
			return nil, fmt.Errorf("%w: %w", requests.ErrNotFound, err)
		}
		return nil, err
	}
	is := issueOf(&a)
	if is.Number == 0 {
		is.Number = number
	}
	comments, err := t.comments(ctx, number)
	if err != nil {
		return nil, err
	}
	closer := ""
	if !is.Open && a.ClosedBy != nil {
		closer = a.ClosedBy.Login
	}
	for _, c := range comments {
		if !trusted(c.AuthorAssociation) {
			continue
		}
		if q, ok := requests.ParseQuote(c.Body); ok {
			q.CommentID = c.ID
			is.Quote = &q
		}
		if closer != "" && c.User != nil && strings.EqualFold(c.User.Login, closer) {
			if reason, ok := reasonOf(c.Body); ok {
				is.Reason = reason
			}
		}
	}
	return is, nil
}

// trusted reports whether a comment's author may give commands. Only GitHub's
// own author_association decides; a bot counts like anyone else.
func trusted(association string) bool {
	switch association {
	case "OWNER", "MEMBER", "COLLABORATOR":
		return true
	}
	return false
}

// reasonOf reads a comment that starts with /reason: the text after the
// command, trimmed, at most 500 runes.
func reasonOf(body string) (string, bool) {
	body = strings.TrimLeft(body, " \t\r\n")
	rest, ok := strings.CutPrefix(body, "/reason")
	if !ok {
		return "", false
	}
	if rest != "" && !strings.ContainsRune(" \t\r\n", rune(rest[0])) {
		return "", false // "/reasoning"
	}
	rest = strings.TrimSpace(rest)
	if utf8.RuneCountInString(rest) > maxReasonLen {
		rest = string([]rune(rest)[:maxReasonLen])
	}
	return rest, true
}

// comments reads every comment of an issue, oldest first.
func (t *Tracker) comments(ctx context.Context, number int) ([]apiComment, error) {
	path, err := t.issuePath(number, "/comments")
	if err != nil {
		return nil, err
	}
	var all []apiComment
	for page := 1; ; page++ {
		var got []apiComment
		q := map[string]string{"per_page": strconv.Itoa(perPage), "page": strconv.Itoa(page)}
		if err := t.do(ctx, "GET", path, q, nil, &got); err != nil {
			return nil, err
		}
		all = append(all, got...)
		if len(got) < perPage {
			break
		}
		if page == maxPages {
			return nil, fmt.Errorf("github: GET %s: more than %d comments", path, maxPages*perPage)
		}
	}
	return all, nil
}

// Update replaces the body of an issue.
func (t *Tracker) Update(ctx context.Context, number int, body string) error {
	path, err := t.issuePath(number, "")
	if err != nil {
		return err
	}
	return t.do(ctx, "PATCH", path, nil, map[string]any{"body": body}, nil)
}

// AddLabel adds one label to an issue.
func (t *Tracker) AddLabel(ctx context.Context, number int, label string) error {
	path, err := t.issuePath(number, "/labels")
	if err != nil {
		return err
	}
	return t.do(ctx, "POST", path, nil, map[string]any{"labels": []string{label}}, nil)
}

// Comment adds a comment to an issue.
func (t *Tracker) Comment(ctx context.Context, number int, text string) error {
	path, err := t.issuePath(number, "/comments")
	if err != nil {
		return err
	}
	return t.do(ctx, "POST", path, nil, map[string]any{"body": text}, nil)
}

// Close closes an issue. The reason is "not_planned" (or "completed").
func (t *Tracker) Close(ctx context.Context, number int, reason string) error {
	if reason != "not_planned" && reason != "completed" {
		return fmt.Errorf("github: unknown close reason %q", reason)
	}
	path, err := t.issuePath(number, "")
	if err != nil {
		return err
	}
	return t.do(ctx, "PATCH", path, nil, map[string]any{"state": "closed", "state_reason": reason}, nil)
}

// Find looks for the issue that carries marker, the whole delimited marker
// the queue wrote and not a bare ID, among the issues touched since the given
// time, newest first, skipping pull requests. It reads at most 10 pages and
// returns nil, nil when nothing matches.
func (t *Tracker) Find(ctx context.Context, marker string, since time.Time) (*requests.Issue, error) {
	if strings.TrimSpace(marker) == "" {
		return nil, errors.New("github: Find needs a marker")
	}
	path := "/repos/" + t.repo + "/issues"
	for page := 1; page <= maxFindPages; page++ {
		q := map[string]string{
			"state": "all", "sort": "created", "direction": "desc",
			"per_page": strconv.Itoa(perPage), "page": strconv.Itoa(page),
		}
		if !since.IsZero() {
			q["since"] = since.UTC().Format(time.RFC3339)
		}
		var got []apiIssue
		if err := t.do(ctx, "GET", path, q, nil, &got); err != nil {
			return nil, err
		}
		for i := range got {
			if isPullRequest(got[i].PullRequest) {
				continue
			}
			// An outsider can copy a marker into their own issue; only
			// issues by the repository's people count.
			if !trusted(got[i].Association) {
				continue
			}
			if strings.Contains(got[i].Body, marker) {
				return issueOf(&got[i]), nil
			}
		}
		if len(got) < perPage {
			break
		}
	}
	return nil, nil
}
