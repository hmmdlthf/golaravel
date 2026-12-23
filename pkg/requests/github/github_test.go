package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	glhttp "github.com/hmmdlthf/golaravel/pkg/http"
	"github.com/hmmdlthf/golaravel/pkg/requests"
)

const testToken = "ghp_SECRETTOKEN123"

// route answers one request; the key is "METHOD /path".
type route func(req *glhttp.Request) (*glhttp.Response, error)

// newTestTracker builds a tracker whose HTTP client answers from routes.
// A request nobody routed fails the test.
func newTestTracker(t *testing.T, routes map[string]route) (*Tracker, *glhttp.Client) {
	t.Helper()
	c := glhttp.NewClient()
	c.Fake(func(req *glhttp.Request) (*glhttp.Response, error) {
		key := req.Method() + " " + req.Raw().URL.Path
		h, ok := routes[key]
		if !ok {
			t.Errorf("unexpected request %s (%s)", key, req.URL())
			return glhttp.ResponseFactory(`{"message":"unrouted"}`, 500), nil
		}
		return h(req)
	})
	tr, err := New(Config{Repo: "acme/app", Token: testToken, WebhookSecret: "whsec", Client: c})
	if err != nil {
		t.Fatal(err)
	}
	return tr, c
}

func respond(body any, status ...any) route {
	return func(*glhttp.Request) (*glhttp.Response, error) {
		return glhttp.ResponseFactory(body, status...), nil
	}
}

func jsonBody(t *testing.T, req *glhttp.Request) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(req.Body(), &m); err != nil {
		t.Fatalf("body %q is not JSON: %v", req.Body(), err)
	}
	return m
}

func checkHeaders(t *testing.T, req *glhttp.Request) {
	t.Helper()
	if got := req.Header("Authorization"); got != "Bearer "+testToken {
		t.Errorf("Authorization = %q", got)
	}
	if got := req.Header("Accept"); got != "application/vnd.github+json" {
		t.Errorf("Accept = %q", got)
	}
	if got := req.Header("X-GitHub-Api-Version"); got != "2022-11-28" {
		t.Errorf("X-GitHub-Api-Version = %q", got)
	}
}

func TestNewValidates(t *testing.T) {
	for _, repo := range []string{"", "acme", "acme/", "/app", "acme/app/x", "ac me/app", "acme/a pp", "../app", "acme/..", "acme/app?x=1"} {
		if _, err := New(Config{Repo: repo, Token: "t"}); err == nil {
			t.Errorf("repo %q accepted", repo)
		}
	}
	if _, err := New(Config{Repo: "acme/app", Token: ""}); err == nil {
		t.Error("empty token accepted")
	}
	for _, base := range []string{"ftp://x", "http://ghe.test/api", "http://localhost.evil.test"} {
		if _, err := New(Config{Repo: "acme/app", Token: "t", BaseURL: base}); err == nil {
			t.Errorf("base URL %q accepted", base)
		}
	}
	for _, base := range []string{"http://localhost:8080", "http://127.0.0.1:9", "http://[::1]:9", "https://ghe.test"} {
		if _, err := New(Config{Repo: "acme/app", Token: "t", BaseURL: base}); err != nil {
			t.Errorf("base URL %q refused: %v", base, err)
		}
	}
	tr, err := New(Config{Repo: "acme/app", Token: "t"})
	if err != nil {
		t.Fatal(err)
	}
	if tr.baseURL != "https://api.github.com" {
		t.Errorf("default base = %q", tr.baseURL)
	}
	tr, err = New(Config{Repo: "acme/app", Token: "t", BaseURL: "https://ghe.test/api/v3//"})
	if err != nil {
		t.Fatal(err)
	}
	if tr.baseURL != "https://ghe.test/api/v3" {
		t.Errorf("trimmed base = %q", tr.baseURL)
	}
	var _ requests.Tracker = tr
	var _ requests.WebhookTracker = tr
}

func TestCreate(t *testing.T) {
	var saw bool
	tr, _ := newTestTracker(t, map[string]route{
		"POST /repos/acme/app/issues": func(req *glhttp.Request) (*glhttp.Response, error) {
			saw = true
			checkHeaders(t, req)
			b := jsonBody(t, req)
			if b["title"] != "T" || b["body"] != "B" {
				t.Errorf("body = %v", b)
			}
			if l, _ := b["labels"].([]any); len(l) != 2 || l[0] != "feature" || l[1] != "app" {
				t.Errorf("labels = %v", b["labels"])
			}
			return glhttp.ResponseFactory(map[string]any{
				"number": 7, "state": "open", "html_url": "https://github.com/acme/app/issues/7",
				"labels": []map[string]any{{"name": "feature"}, {"name": "app"}},
			}, 201), nil
		},
	})
	is, err := tr.Create(context.Background(), requests.NewIssue{Title: "T", Body: "B", Labels: []string{"feature", "app"}})
	if err != nil {
		t.Fatal(err)
	}
	if !saw || is.Number != 7 || !is.Open || is.URL != "https://github.com/acme/app/issues/7" || len(is.Labels) != 2 {
		t.Errorf("issue = %+v", is)
	}
}

func TestGetReadsFacts(t *testing.T) {
	tr, _ := newTestTracker(t, map[string]route{
		"GET /repos/acme/app/issues/5": func(req *glhttp.Request) (*glhttp.Response, error) {
			checkHeaders(t, req)
			return glhttp.ResponseFactory(map[string]any{
				"number": 5, "state": "closed", "state_reason": "not_planned", "html_url": "u",
				"labels": []map[string]any{{"name": "accepted"}}, "closed_by": map[string]any{"login": "dev"},
				"assignees": []map[string]any{{"login": "dev"}},
			}), nil
		},
		"GET /repos/acme/app/issues/5/comments": func(req *glhttp.Request) (*glhttp.Response, error) {
			q := req.Raw().URL.Query()
			if q.Get("per_page") != "100" || q.Get("page") != "1" {
				t.Errorf("query = %v", q)
			}
			return glhttp.ResponseFactory([]map[string]any{}), nil
		},
	})
	is, err := tr.Get(context.Background(), 5)
	if err != nil {
		t.Fatal(err)
	}
	if is.Open || is.CloseReason != "not_planned" || is.URL != "u" || len(is.Labels) != 1 || is.Labels[0] != "accepted" || !is.InProgress {
		t.Errorf("issue = %+v", is)
	}
}

func TestGetNotFound(t *testing.T) {
	for _, status := range []int{404, 410} {
		tr, _ := newTestTracker(t, map[string]route{
			"GET /repos/acme/app/issues/9": respond(`{"message":"Not Found"}`, status),
		})
		_, err := tr.Get(context.Background(), 9)
		if !errors.Is(err, requests.ErrNotFound) {
			t.Errorf("status %d: err = %v", status, err)
		}
	}
}

func comment(id int, body, login, assoc string) map[string]any {
	return map[string]any{"id": id, "body": body, "user": map[string]any{"login": login}, "author_association": assoc}
}

func TestGetReadsOnlyTrustedCommands(t *testing.T) {
	comments := []map[string]any{
		comment(1, "/quote 100", "m", "MEMBER"),
		comment(2, "/quote 1", "x", "NONE"),
		comment(3, "/quote 2", "y", "CONTRIBUTOR"),
		comment(4, "/reason because of x", "x", "NONE"),
		comment(5, "/reason too big", "other", "OWNER"), // not the closer
		comment(6, "thanks\n/reason  not now\nsecond line ", "dev", "COLLABORATOR"),
		comment(7, "/quote nonsense", "dev", "OWNER"),
	}
	tr, _ := newTestTracker(t, map[string]route{
		"GET /repos/acme/app/issues/5": respond(map[string]any{
			"number": 5, "state": "closed", "state_reason": "not_planned", "closed_by": map[string]any{"login": "dev"},
		}),
		"GET /repos/acme/app/issues/5/comments": func(*glhttp.Request) (*glhttp.Response, error) {
			return glhttp.ResponseFactory(comments), nil
		},
	})
	is, err := tr.Get(context.Background(), 5)
	if err != nil {
		t.Fatal(err)
	}
	if is.Quote == nil || is.Quote.Amount != 10000 || is.Quote.CommentID != 1 {
		t.Errorf("quote = %+v, want the MEMBER's 100", is.Quote)
	}
	// The closer's comment does not start with /reason (it starts with
	// "thanks"), so there is no reason yet.
	if is.Reason != "" {
		t.Errorf("reason = %q", is.Reason)
	}

	comments = append(comments,
		comment(8, "/reason  "+strings.Repeat("é", 600)+"  ", "dev", "OWNER"),
		comment(9, "/reasoning is sound", "dev", "OWNER"),
	)
	is, err = tr.Get(context.Background(), 5)
	if err != nil {
		t.Fatal(err)
	}
	if got := []rune(is.Reason); len(got) != 500 || got[0] != 'é' {
		t.Errorf("reason has %d runes: %.20q", len(got), is.Reason)
	}
}

func TestGetReasonKeepsTheRestOfTheComment(t *testing.T) {
	tr, _ := newTestTracker(t, map[string]route{
		"GET /repos/acme/app/issues/5": respond(map[string]any{
			"number": 5, "state": "closed", "state_reason": "not_planned", "closed_by": map[string]any{"login": "Dev"},
		}),
		"GET /repos/acme/app/issues/5/comments": respond([]map[string]any{
			comment(1, "/reason out of scope\nsee roadmap", "dev", "MEMBER"),
		}),
	})
	is, err := tr.Get(context.Background(), 5)
	if err != nil {
		t.Fatal(err)
	}
	if is.Reason != "out of scope\nsee roadmap" {
		t.Errorf("reason = %q", is.Reason)
	}
}

func TestGetOpenIssueHasNoReason(t *testing.T) {
	tr, _ := newTestTracker(t, map[string]route{
		"GET /repos/acme/app/issues/5": respond(map[string]any{"number": 5, "state": "open"}),
		"GET /repos/acme/app/issues/5/comments": respond([]map[string]any{
			comment(1, "/reason nope", "dev", "OWNER"),
		}),
	})
	is, err := tr.Get(context.Background(), 5)
	if err != nil {
		t.Fatal(err)
	}
	if !is.Open || is.Reason != "" || is.CloseReason != "" {
		t.Errorf("issue = %+v", is)
	}
}

func TestCommentsArePaged(t *testing.T) {
	var pages []string
	tr, _ := newTestTracker(t, map[string]route{
		"GET /repos/acme/app/issues/5": respond(map[string]any{"number": 5, "state": "open"}),
		"GET /repos/acme/app/issues/5/comments": func(req *glhttp.Request) (*glhttp.Response, error) {
			p := req.Raw().URL.Query().Get("page")
			pages = append(pages, p)
			var page int
			fmt.Sscan(p, &page)
			n := 100
			if page == 3 {
				n = 50
			}
			var cs []map[string]any
			for i := 0; i < n; i++ {
				body := "chatter"
				if page == 3 && i == 10 {
					body = "/quote 12.50"
				}
				cs = append(cs, comment((page-1)*100+i+1, body, "u", "OWNER"))
			}
			return glhttp.ResponseFactory(cs), nil
		},
	})
	is, err := tr.Get(context.Background(), 5)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(pages, ",") != "1,2,3" {
		t.Errorf("pages = %v", pages)
	}
	if is.Quote == nil || is.Quote.Amount != 1250 || is.Quote.CommentID != 211 {
		t.Errorf("quote = %+v", is.Quote)
	}
}

func TestUpdate(t *testing.T) {
	tr, _ := newTestTracker(t, map[string]route{
		"PATCH /repos/acme/app/issues/5": func(req *glhttp.Request) (*glhttp.Response, error) {
			checkHeaders(t, req)
			b := jsonBody(t, req)
			if len(b) != 1 || b["body"] != "new" {
				t.Errorf("body = %v", b)
			}
			return glhttp.ResponseFactory(map[string]any{"number": 5}), nil
		},
	})
	if err := tr.Update(context.Background(), 5, "new"); err != nil {
		t.Fatal(err)
	}
}

func TestClose(t *testing.T) {
	tr, _ := newTestTracker(t, map[string]route{
		"PATCH /repos/acme/app/issues/5": func(req *glhttp.Request) (*glhttp.Response, error) {
			checkHeaders(t, req)
			b := jsonBody(t, req)
			if b["state"] != "closed" || b["state_reason"] != "not_planned" || len(b) != 2 {
				t.Errorf("body = %v", b)
			}
			return glhttp.ResponseFactory(map[string]any{"number": 5}), nil
		},
	})
	if err := tr.Close(context.Background(), 5, "not_planned"); err != nil {
		t.Fatal(err)
	}
	if err := tr.Close(context.Background(), 5, "anything else"); err == nil {
		t.Error("an unknown close reason was sent")
	}
}

func TestAddLabelAndComment(t *testing.T) {
	var labelled, commented bool
	tr, _ := newTestTracker(t, map[string]route{
		"POST /repos/acme/app/issues/5/labels": func(req *glhttp.Request) (*glhttp.Response, error) {
			checkHeaders(t, req)
			b := jsonBody(t, req)
			if l, _ := b["labels"].([]any); len(l) != 1 || l[0] != "agreed" {
				t.Errorf("labels body = %v", b)
			}
			labelled = true
			return glhttp.ResponseFactory([]map[string]any{{"name": "agreed"}}), nil
		},
		"POST /repos/acme/app/issues/5/comments": func(req *glhttp.Request) (*glhttp.Response, error) {
			checkHeaders(t, req)
			if b := jsonBody(t, req); b["body"] != "hello" || len(b) != 1 {
				t.Errorf("comment body = %v", b)
			}
			commented = true
			return glhttp.ResponseFactory(map[string]any{"id": 1}, 201), nil
		},
	})
	if err := tr.AddLabel(context.Background(), 5, "agreed"); err != nil {
		t.Fatal(err)
	}
	if err := tr.Comment(context.Background(), 5, "hello"); err != nil {
		t.Fatal(err)
	}
	if !labelled || !commented {
		t.Error("a call was not made")
	}
}

func issueEntry(n int, body string, pr bool) map[string]any {
	m := map[string]any{"number": n, "state": "open", "body": body, "html_url": fmt.Sprintf("u%d", n), "author_association": "OWNER"}
	if pr {
		m["pull_request"] = map[string]any{"url": "x"}
	}
	return m
}

func TestFindMatchesTheWholeMarker(t *testing.T) {
	marker := requests.Marker("REQ-1")
	tr, _ := newTestTracker(t, map[string]route{
		"GET /repos/acme/app/issues": func(req *glhttp.Request) (*glhttp.Response, error) {
			checkHeaders(t, req)
			q := req.Raw().URL.Query()
			for k, v := range map[string]string{"state": "all", "sort": "created", "direction": "desc", "per_page": "100", "page": "1", "since": "2026-12-13T10:00:00Z"} {
				if q.Get(k) != v {
					t.Errorf("query %s = %q, want %q", k, q.Get(k), v)
				}
			}
			return glhttp.ResponseFactory([]map[string]any{
				issueEntry(4, "mentions REQ-1 in passing", false),
				issueEntry(3, "<!-- golaravel-request:REQ-10 -->", false),
				issueEntry(2, marker, true), // a pull request: skipped
				issueEntry(1, "text\n\n"+marker, false),
			}), nil
		},
	})
	since := mustTime(t, "2026-12-13T10:00:00Z")
	is, err := tr.Find(context.Background(), marker, since)
	if err != nil {
		t.Fatal(err)
	}
	if is == nil || is.Number != 1 || is.URL != "u1" || !is.Open {
		t.Errorf("issue = %+v", is)
	}
}

func TestFindSkipsPullRequests(t *testing.T) {
	marker := requests.Marker("REQ-1")
	tr, _ := newTestTracker(t, map[string]route{
		"GET /repos/acme/app/issues": respond([]map[string]any{issueEntry(2, marker, true)}),
	})
	is, err := tr.Find(context.Background(), marker, mustTime(t, "2026-12-13T10:00:00Z"))
	if err != nil || is != nil {
		t.Errorf("is = %+v, err = %v; want nil, nil", is, err)
	}
}

func TestFindPagesAndStops(t *testing.T) {
	marker := requests.Marker("REQ-1")
	full := func(page int) []map[string]any {
		var out []map[string]any
		for i := 0; i < 100; i++ {
			out = append(out, issueEntry(page*1000+i, "other", false))
		}
		return out
	}
	t.Run("found on page 3", func(t *testing.T) {
		var pages []string
		tr, _ := newTestTracker(t, map[string]route{
			"GET /repos/acme/app/issues": func(req *glhttp.Request) (*glhttp.Response, error) {
				p := req.Raw().URL.Query().Get("page")
				pages = append(pages, p)
				if p == "3" {
					return glhttp.ResponseFactory([]map[string]any{issueEntry(9, marker, false)}), nil
				}
				var n int
				fmt.Sscan(p, &n)
				return glhttp.ResponseFactory(full(n)), nil
			},
		})
		is, err := tr.Find(context.Background(), marker, mustTime(t, "2026-12-13T10:00:00Z"))
		if err != nil || is == nil || is.Number != 9 {
			t.Fatalf("is = %+v, err = %v", is, err)
		}
		if strings.Join(pages, ",") != "1,2,3" {
			t.Errorf("pages = %v", pages)
		}
	})
	t.Run("gives up after 10 pages", func(t *testing.T) {
		var calls int
		tr, _ := newTestTracker(t, map[string]route{
			"GET /repos/acme/app/issues": func(req *glhttp.Request) (*glhttp.Response, error) {
				calls++
				return glhttp.ResponseFactory(full(calls)), nil
			},
		})
		is, err := tr.Find(context.Background(), marker, mustTime(t, "2026-12-13T10:00:00Z"))
		if err != nil || is != nil {
			t.Errorf("is = %+v, err = %v", is, err)
		}
		if calls != 10 {
			t.Errorf("calls = %d", calls)
		}
	})
}

func TestErrorsNeverContainTheToken(t *testing.T) {
	ctx := context.Background()
	for _, status := range []int{401, 403, 404, 422, 500} {
		// GitHub echoing the credential back must not reach the error.
		msg := fmt.Sprintf(`{"message":"bad credentials %s here"}`, testToken)
		tr, _ := newTestTracker(t, map[string]route{
			"POST /repos/acme/app/issues":            respond(msg, status),
			"GET /repos/acme/app/issues/1":           respond(msg, status),
			"PATCH /repos/acme/app/issues/1":         respond(msg, status),
			"POST /repos/acme/app/issues/1/comments": respond(msg, status),
			"POST /repos/acme/app/issues/1/labels":   respond(msg, status),
			"GET /repos/acme/app/issues":             respond(msg, status),
		})
		errs := map[string]error{}
		_, errs["create"] = tr.Create(ctx, requests.NewIssue{Title: "t"})
		_, errs["get"] = tr.Get(ctx, 1)
		errs["update"] = tr.Update(ctx, 1, "b")
		errs["close"] = tr.Close(ctx, 1, "not_planned")
		errs["comment"] = tr.Comment(ctx, 1, "c")
		errs["label"] = tr.AddLabel(ctx, 1, "l")
		_, errs["find"] = tr.Find(ctx, "m", mustTime(t, "2026-12-13T10:00:00Z"))
		for op, err := range errs {
			if err == nil {
				t.Errorf("%d %s: no error", status, op)
				continue
			}
			if strings.Contains(err.Error(), testToken) {
				t.Errorf("%d %s: error contains the token: %v", status, op, err)
			}
			if !strings.Contains(err.Error(), fmt.Sprint(status)) {
				t.Errorf("%d %s: error does not name the status: %v", status, op, err)
			}
		}
	}

	t.Run("transport error", func(t *testing.T) {
		c := glhttp.NewClient()
		c.Fake(func(req *glhttp.Request) (*glhttp.Response, error) {
			// A transport error that echoes the request, as net/http does.
			return nil, fmt.Errorf(`Post "%s?access_token=%s": dial tcp: refused (Authorization: Bearer %s)`, req.URL(), testToken, testToken)
		})
		tr, err := New(Config{Repo: "acme/app", Token: testToken, WebhookSecret: "whsec", Client: c})
		if err != nil {
			t.Fatal(err)
		}
		err = tr.Comment(ctx, 1, "c")
		if err == nil {
			t.Fatal("no error")
		}
		if strings.Contains(err.Error(), testToken) || strings.Contains(err.Error(), "access_token") {
			t.Errorf("error leaks: %v", err)
		}
		if !strings.Contains(err.Error(), "POST") || !strings.Contains(err.Error(), "/repos/acme/app/issues/1/comments") {
			t.Errorf("error lost the method and path: %v", err)
		}
	})

	t.Run("a rejected token in a message about the secret", func(t *testing.T) {
		tr, _ := newTestTracker(t, map[string]route{
			"GET /repos/acme/app/issues/1": respond(`{"message":"whsec leaked"}`, 500),
		})
		_, err := tr.Get(ctx, 1)
		if err == nil || strings.Contains(err.Error(), "whsec") {
			t.Errorf("err = %v", err)
		}
	})
}

func TestRateLimitIsAnOrdinaryError(t *testing.T) {
	tr, _ := newTestTracker(t, map[string]route{
		"GET /repos/acme/app/issues/1": respond(`{"message":"API rate limit exceeded"}`, 403,
			map[string]string{"X-RateLimit-Remaining": "0", "X-RateLimit-Reset": "1700000000"}),
	})
	_, err := tr.Get(context.Background(), 1)
	if err == nil || errors.Is(err, requests.ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(err.Error(), "403") || !strings.Contains(err.Error(), "API rate limit exceeded") {
		t.Errorf("err = %v", err)
	}
}

func TestOversizedResponseIsAnError(t *testing.T) {
	big := `{"number":1,"state":"open","pad":"` + strings.Repeat("x", maxResponseBytes) + `"}`
	tr, _ := newTestTracker(t, map[string]route{
		"GET /repos/acme/app/issues/1": respond(big),
	})
	if _, err := tr.Get(context.Background(), 1); err == nil {
		t.Error("a response over 1 MiB was accepted")
	}
}

func TestMalformedResponseIsAnError(t *testing.T) {
	tr, _ := newTestTracker(t, map[string]route{
		"GET /repos/acme/app/issues/1": respond(`<html>`),
		"POST /repos/acme/app/issues":  respond(`{`, 201),
	})
	if _, err := tr.Get(context.Background(), 1); err == nil {
		t.Error("Get accepted junk")
	}
	if _, err := tr.Create(context.Background(), requests.NewIssue{Title: "t"}); err == nil {
		t.Error("Create accepted junk")
	}
}

func TestFindIgnoresOutsiders(t *testing.T) {
	marker := requests.Marker("REQ-1")
	outsider := issueEntry(5, marker, false)
	outsider["author_association"] = "NONE"
	contributor := issueEntry(4, marker, false)
	contributor["author_association"] = "CONTRIBUTOR"
	entries := []map[string]any{outsider, contributor, issueEntry(2, marker, false)}
	tr, _ := newTestTracker(t, map[string]route{
		"GET /repos/acme/app/issues": func(*glhttp.Request) (*glhttp.Response, error) {
			return glhttp.ResponseFactory(entries), nil
		},
	})
	since := mustTime(t, "2026-12-13T10:00:00Z")
	is, err := tr.Find(context.Background(), marker, since)
	if err != nil || is == nil || is.Number != 2 {
		t.Fatalf("is = %+v, err = %v; want the trusted issue 2", is, err)
	}
	entries = entries[:2]
	is, err = tr.Find(context.Background(), marker, since)
	if err != nil || is != nil {
		t.Errorf("only outsiders: is = %+v, err = %v; want nil, nil", is, err)
	}
}

func TestCommentsPastTheCapAreAnError(t *testing.T) {
	var calls int
	tr, _ := newTestTracker(t, map[string]route{
		"GET /repos/acme/app/issues/5": respond(map[string]any{"number": 5, "state": "open"}),
		"GET /repos/acme/app/issues/5/comments": func(*glhttp.Request) (*glhttp.Response, error) {
			calls++
			var cs []map[string]any
			for i := 0; i < 100; i++ {
				cs = append(cs, comment(calls*100+i, "chatter", "u", "OWNER"))
			}
			return glhttp.ResponseFactory(cs), nil
		},
	})
	if _, err := tr.Get(context.Background(), 5); err == nil {
		t.Error("a possibly stale quote was returned")
	}
	if calls != 100 {
		t.Errorf("calls = %d", calls)
	}
}
