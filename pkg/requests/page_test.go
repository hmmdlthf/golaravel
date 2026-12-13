package requests

import (
	"bytes"
	"context"
	"net/http"
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/golaravel/golaravel/pkg/middleware"
	"github.com/golaravel/golaravel/pkg/support"
)

func renderPage(t *testing.T, p PageProps) string {
	t.Helper()
	var buf bytes.Buffer
	if err := Page(p).Render(context.Background(), &buf); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

func TestPageRenders(t *testing.T) {
	out := renderPage(t, PageProps{Prefix: "/requests", Lang: "ar", Developer: true})
	for _, want := range []string{
		`id="gl-requests"`, `data-prefix="/requests"`, `data-lang="ar"`, `dir="rtl"`,
		`src="/requests/page.js"`, `href="/requests/page.css"`, `data-labels=`, `data-developer="1"`,
		`data-tab="waiting"`, `data-tab="decided"`,
		`data-tab="developer"`, `data-tab="refusals"`, `data-tab="rules"`, `data-tab="failed"`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("render lacks %s\n%s", want, out)
		}
	}

	plain := renderPage(t, PageProps{Prefix: "/requests/", Lang: "en"})
	for _, banned := range []string{`data-tab="developer"`, `data-tab="refusals"`, `data-tab="rules"`, `data-tab="failed"`, "gl-requests-tab-dev"} {
		if strings.Contains(plain, banned) {
			t.Errorf("a viewer who is not the developer got %s\n%s", banned, plain)
		}
	}
	for _, want := range []string{`dir="ltr"`, `data-developer="0"`, `data-prefix="/requests"`, `src="/requests/page.js"`, `data-tab="waiting"`} {
		if !strings.Contains(plain, want) {
			t.Errorf("render lacks %s\n%s", want, plain)
		}
	}
	if def := renderPage(t, PageProps{Prefix: "/requests"}); !strings.Contains(def, `data-lang="en"`) {
		t.Errorf("empty lang is not en: %s", def)
	}
	if unknown := renderPage(t, PageProps{Prefix: "/requests", Lang: "xx"}); !strings.Contains(unknown, `data-lang="en"`) || !strings.Contains(unknown, `dir="ltr"`) {
		t.Errorf("unknown lang is not English: %s", unknown)
	}
	if evil := renderPage(t, PageProps{Prefix: `"><script>alert(1)</script>`}); strings.Contains(evil, "<script>alert") {
		t.Errorf("prefix was not escaped: %s", evil)
	}
}

func TestPageLabels(t *testing.T) {
	en := pageLabels("en")
	if len(en) == 0 {
		t.Fatal("no English labels")
	}
	for lang := range support.SupportedLanguages {
		labels := pageLabels(lang)
		if len(labels) != len(en) {
			t.Errorf("language %s has %d labels, want %d", lang, len(labels), len(en))
		}
		for k := range en {
			if labels[k] == "" {
				t.Errorf("language %s lacks label %s", lang, k)
			}
		}
		// A language written out in pageTexts must write every key itself, so
		// a missing translation is not hidden by the English fallback.
		for k := range en {
			if pageTexts[lang][k] == "" {
				t.Errorf("language %s has no own text for %s", lang, k)
			}
		}
	}
	unknown := pageLabels("xx")
	for k, v := range en {
		if unknown[k] != v {
			t.Errorf("unknown language label %s = %q, want English %q", k, unknown[k], v)
		}
	}
	// Every state has a label, since the page names states with them.
	for _, s := range []State{StatePending, StateWithDeveloper, StateAccepted, StateQuoted, StateAgreed, StateDone, StateRejected, StateMerged} {
		if en["state_"+string(s)] == "" {
			t.Errorf("no label for state %s", s)
		}
	}
}

func TestPageAssetsServed(t *testing.T) {
	a := newHTTPApp(t, newFixture(t, ladderOf(ownerT1), nil), Options{})
	for path, ctype := range map[string]string{"/requests/page.js": "javascript", "/requests/page.css": "text/css"} {
		w := a.do(http.MethodGet, path, nil, nil)
		if w.Code != http.StatusOK {
			t.Fatalf("%s: status %d", path, w.Code)
		}
		if !strings.Contains(w.Header().Get("Content-Type"), ctype) {
			t.Errorf("%s: content type %q", path, w.Header().Get("Content-Type"))
		}
		if w.Header().Get("Cache-Control") != "public, max-age=3600" {
			t.Errorf("%s: cache control %q", path, w.Header().Get("Cache-Control"))
		}
		if w.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s: no nosniff", path)
		}
		if w.Body.Len() < 500 {
			t.Errorf("%s: body is only %d bytes, the page is not written", path, w.Body.Len())
		}
	}
}

// The script builds everything it shows from server text with createElement
// and textContent only.
func TestPageScriptIsSafe(t *testing.T) {
	src, err := os.ReadFile("page.js")
	if err != nil {
		t.Fatal(err)
	}
	for _, banned := range []string{"innerHTML", "outerHTML", "insertAdjacentHTML", "document.write", "eval(", "new Function", "setTimeout(\"", "onclick=", "srcdoc"} {
		if bytes.Contains(src, []byte(banned)) {
			t.Errorf("page.js must not use %s", banned)
		}
	}
	if !bytes.Contains(src, []byte("https://")) {
		t.Error("page.js does not check that issue links start with https://")
	}
	css, err := os.ReadFile("page.css")
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(css, []byte("@import")) || bytes.Contains(css, []byte("url(http")) {
		t.Error("page.css must not load anything from elsewhere")
	}
}

// The page sends the CSRF token where pkg/middleware's CSRF looks for it.
func TestPageCSRFMatchesMiddleware(t *testing.T) {
	js := string(pageJS)
	for _, want := range []string{middleware.CSRFCookieName, middleware.CSRFHeaderName, `meta[name="csrf-token"]`} {
		if !strings.Contains(js, `"`+want+`"`) && !strings.Contains(js, `'`+want+`'`) {
			t.Errorf("page.js does not use %q", want)
		}
	}
}

// Every text the script asks for exists in the English table, and no class
// name is built from server text.
func TestPageScriptLabelsExist(t *testing.T) {
	src, err := os.ReadFile("page.js")
	if err != nil {
		t.Fatal(err)
	}
	en := pageLabels("en")
	found := 0
	for _, m := range regexp.MustCompile(`label\("([a-z_]+)"\)`).FindAllStringSubmatch(string(src), -1) {
		found++
		if en[m[1]] == "" {
			t.Errorf("page.js uses label(%q), which has no English text", m[1])
		}
	}
	if found < 20 {
		t.Errorf("found only %d label() uses; the pattern is wrong", found)
	}
	for _, m := range regexp.MustCompile(`labels\["([a-z_]+)"\]`).FindAllStringSubmatch(string(src), -1) {
		if en[m[1]] == "" {
			t.Errorf("page.js uses labels[%q], which has no English text", m[1])
		}
	}
	for _, bad := range []string{`"gl-requests-kind-" + (item.kind`, `"gl-requests-state-" + item.state`} {
		if strings.Contains(string(src), bad) {
			t.Errorf("page.js builds a class from server text: %s", bad)
		}
	}
}

// The developer's state filter offers every state a developer item can be in,
// and Reopen is offered only where it can succeed.
func TestPageDeveloperFilterAndReopen(t *testing.T) {
	src := string(pageJS)
	m := regexp.MustCompile(`var states = \[([^\]]*)\];`).FindStringSubmatch(src)
	if m == nil {
		t.Fatal("no developer state filter in page.js")
	}
	for _, s := range []State{StateWithDeveloper, StateAccepted, StateQuoted, StateAgreed, StateDone, StateRejected, StateMerged} {
		if !strings.Contains(m[1], `"`+string(s)+`"`) {
			t.Errorf("the filter lacks %s: %s", s, m[1])
		}
	}
	line := regexp.MustCompile(`(?m)^.*actionButton\("reopen".*$`).FindString(src)
	if !strings.Contains(line, `item.state === "done"`) || !strings.Contains(line, `item.rejected_by === "developer"`) || strings.Contains(line, "!==") {
		t.Errorf("reopen is offered where it cannot succeed: %s", line)
	}
}
