package support

import (
	"bytes"
	"context"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/hmmdlthf/golaravel/pkg/middleware"
)

func renderWidget(t *testing.T, p WidgetProps) string {
	t.Helper()
	var buf bytes.Buffer
	if err := Widget(p).Render(context.Background(), &buf); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

func TestWidgetRender(t *testing.T) {
	out := renderWidget(t, WidgetProps{Endpoint: "/support", Lang: "ar"})
	for _, want := range []string{
		`id="gl-support"`, `data-endpoint="/support"`, `data-lang="ar"`, `dir="rtl"`,
		`src="/support/widget.js"`, `href="/support/widget.css"`, `aria-live="polite"`, `role="log"`,
		`gl-support-launcher`, `gl-support-human`, `gl-support-mic`, `data-labels=`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("render lacks %s\n%s", want, out)
		}
	}

	en := renderWidget(t, WidgetProps{Endpoint: "/support", Lang: "en"})
	if !strings.Contains(en, `dir="ltr"`) {
		t.Errorf("en is not ltr: %s", en)
	}
	def := renderWidget(t, WidgetProps{Endpoint: "/support"})
	if !strings.Contains(def, `data-lang="en"`) {
		t.Errorf("empty lang is not en: %s", def)
	}
	custom := renderWidget(t, WidgetProps{Endpoint: "/support", Title: "Help desk"})
	if !strings.Contains(custom, "Help desk") {
		t.Errorf("custom title missing")
	}

	evil := renderWidget(t, WidgetProps{Endpoint: `"><script>alert(1)</script>`})
	if strings.Contains(evil, "<script>alert") {
		t.Errorf("endpoint was not escaped: %s", evil)
	}
}

func TestWidgetLabels(t *testing.T) {
	keys := []string{"title", "placeholder", "send", "record", "stop", "human", "ai", "staff", "system", "you", "error",
		"tick_sent", "tick_delivered", "tick_read",
		"thinking", "stop_reply", "new_conversation", "conversations", "no_conversations", "bigger", "smaller", "close", "jump",
		"hello", "intro", "worked", "second_one", "second_other", "step_one", "step_other", "copy", "copied",
		"again", "retry", "no_reply", "offline", "stopped", "too_long", "rate_limited", "own_answer", "no_answer",
		"choose_several", "visitor_title", "visitor_intro", "visitor_notice", "contact", "contact_intro", "contact_name",
		"contact_phone", "contact_email", "contact_note", "contact_send", "contact_bad", "chat_limit"}
	for lang := range SupportedLanguages {
		labels := widgetLabels(lang)
		for _, k := range keys {
			if labels[k] == "" {
				t.Errorf("language %s lacks label %s", lang, k)
			}
		}
		if len(labels) != len(keys) {
			t.Errorf("language %s has %d labels, want %d", lang, len(labels), len(keys))
		}
	}
	unknown, en := widgetLabels("xx"), widgetLabels("en")
	for _, k := range keys {
		if unknown[k] != en[k] {
			t.Errorf("unknown language label %s = %q, want English %q", k, unknown[k], en[k])
		}
	}
}

// A new chat offers the application's own words and questions, as text.
func TestWidgetNewChat(t *testing.T) {
	out := renderWidget(t, WidgetProps{Endpoint: "/support", Intro: "I can explain a figure.", Suggestions: []Suggestion{
		{Text: "Which <b>students</b> owe?", Icon: "search"}, {Text: "What is new?"}, {Text: "Odd", Icon: "no-such-icon"},
	}})
	for _, want := range []string{"What are you looking for?", "I can explain a figure.", "Which &lt;b&gt;students&lt;/b&gt; owe?",
		widgetIcons["search"], "What is new?"} {
		if !strings.Contains(out, want) {
			t.Errorf("render lacks %q", want)
		}
	}
	// The launcher, and the two suggestions without an icon of their own.
	if n := strings.Count(out, widgetIcons["chat"]); n != 3 {
		t.Errorf("the chat icon shows %d times, want 3", n)
	}
	if plain := renderWidget(t, WidgetProps{Endpoint: "/support"}); strings.Contains(plain, "gl-support-suggestion") {
		t.Error("suggestions without any given")
	}
}

func TestWidgetAssetsServed(t *testing.T) {
	a := newApp(t)
	for path, ctype := range map[string]string{"/support/widget.js": "javascript", "/support/widget.css": "text/css"} {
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
		if w.Body.Len() == 0 {
			t.Errorf("%s: empty body", path)
		}
	}
	src, err := os.ReadFile("widget.js")
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(src, []byte("innerHTML")) {
		t.Error("widget.js must not use innerHTML")
	}
}

// The widget must send the CSRF token where pkg/middleware's CSRF looks for
// it: the meta tag's token or the XSRF-TOKEN cookie, in the X-XSRF-TOKEN header.
func TestWidgetCSRFMatchesMiddleware(t *testing.T) {
	js := string(widgetJS)
	for _, want := range []string{middleware.CSRFCookieName, middleware.CSRFHeaderName, `meta[name="csrf-token"]`} {
		if !strings.Contains(js, `"`+want+`"`) && !strings.Contains(js, `'`+want+`'`) {
			t.Errorf("widget.js does not use %q", want)
		}
	}
}

func TestWidgetGuideAttribute(t *testing.T) {
	out := renderWidget(t, WidgetProps{Endpoint: "/support", Guide: "/support/guide"})
	if !strings.Contains(out, `data-guide-endpoint="/support/guide"`) {
		t.Errorf("render lacks data-guide-endpoint:\n%s", out)
	}
	none := renderWidget(t, WidgetProps{Endpoint: "/support"})
	if strings.Contains(none, "data-guide") {
		t.Errorf("no guide still renders an attribute:\n%s", none)
	}
}

// Bold words in the assistant's answers show as bold, and anything else in an
// answer stays text. Runs the widget's own function in Node.
func TestWidgetPaintsBoldWords(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	js := string(widgetJS)
	from := strings.Index(js, "  function paintAnswer(")
	to := strings.Index(js, "  function addLine(")
	if from < 0 || to < from {
		t.Fatal("paintAnswer is not in widget.js")
	}
	for in, want := range map[string]string{
		"Open **Who owes** or **Students**.": "Open |<Who owes>| or |<Students>|.",
		"**A** and\n- **B, by age** shows":   "<A>| and\n- |<B, by age>| shows",
		"no bold here":                       "no bold here",
		"2 ** 3 ** 4":                        "2 ** 3 ** 4",
		"left **open":                        "left **open",
		"**two\nlines**":                     "**two\nlines**",
		"**<img src=x>**":                    "<<img src=x>>",
		"":                                   "",
	} {
		script := `const visitor = false;
const document = {
  createTextNode: (s) => s,
  createElement: (n) => { if (n !== "strong") throw new Error(n); return { kids: [], appendChild(k) { this.kids.push(k); } }; },
};
` + js[from:to] + `
const el = { kids: [], appendChild(k) { this.kids.push(k); } };
paintAnswer(el, process.argv[1]);
process.stdout.write(el.kids.map((k) => typeof k === "string" ? k : "<" + k.kids.join("") + ">").join("|"));`
		out, err := exec.Command(node, "-e", script, "--", in).CombinedOutput()
		if err != nil {
			t.Fatalf("%q: %v\n%s", in, err, out)
		}
		if string(out) != want {
			t.Errorf("%q: got %q, want %q", in, out, want)
		}
	}
}

// An answer for visitors links pages of the website, and of no other.
func TestWidgetLinksOwnPages(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	js := string(widgetJS)
	from, to := strings.Index(js, "  function paintAnswer("), strings.Index(js, "  function addLine(")
	for in, want := range map[string]string{
		"See [Blue mug](https://tea.example/shop/mug).":    "See |<a https://tea.example/shop/mug Blue mug>|.",
		"[Cart](/shop/cart) or https://tea.example/a?b=1.": "<a https://tea.example/shop/cart Cart>| or |<a https://tea.example/a?b=1 https://tea.example/a?b=1>|.",
		"**[Mug](/mug)**":                   "<strong <a https://tea.example/mug Mug>>",
		"[Win](https://evil.example/x) now": "[Win](https://evil.example/x) now",
		"[x](javascript:alert(1))":          "[x](javascript:alert(1))",
		"[x](//evil.example)":               "[x](//evil.example)",
		"https://tea.example.evil.example/": "https://tea.example.evil.example/",
	} {
		script := `const visitor = true, location = { href: "https://tea.example/", origin: "https://tea.example" };
const element = (n) => ({ n, kids: [], appendChild(k) { this.kids.push(k); } });
const document = { createTextNode: (s) => s, createElement: element };
` + js[from:to] + `
const show = (k) => typeof k === "string" ? k : "<" + k.n + " " + (k.href ? k.href + " " : "") + k.kids.map(show).join("") + ">";
const el = element("p");
paintAnswer(el, process.argv[1]);
process.stdout.write(el.kids.map(show).join("|"));`
		out, err := exec.Command(node, "-e", script, "--", in).CombinedOutput()
		if err != nil {
			t.Fatalf("%q: %v\n%s", in, err, out)
		}
		if string(out) != want {
			t.Errorf("%q: got %q, want %q", in, out, want)
		}
	}
}

func TestWidgetForVisitors(t *testing.T) {
	out := renderWidget(t, WidgetProps{Endpoint: "/chat", Visitor: true})
	for _, want := range []string{`data-visitor="1"`, "Chat with us", "An AI answers and can make mistakes."} {
		if !strings.Contains(out, want) {
			t.Errorf("render lacks %q", want)
		}
	}
	if strings.Contains(out, "gl-support-mic") {
		t.Error("visitors have a microphone")
	}
	if users := renderWidget(t, WidgetProps{Endpoint: "/support"}); strings.Contains(users, "data-visitor") || strings.Contains(users, "gl-support-notice") {
		t.Error("the chat for users changed")
	}
}
