package landing

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

const good = `Here is your page:

` + "```html" + `
<!DOCTYPE html>
<html lang="si-LK"><head><meta charset="utf-8"><title>Tills by {{name}} Kandy</title><meta name="description" content="A till that works">
<link rel="preconnect" href="https://fonts.example"><style>body{font-family:Georgia,serif}.top{background:url({{picture:till}})}</style></head>
<body class="x" style="--form-button:#123456"><header><img src="{{logo}}" alt="{{name}}"><nav><a href="{{call}}">{{phone}}</a> <a href="{{start}}">Start</a>
<a href="https://www.facebook.com/kandytech" data-x="1">Facebook</a></nav></header>
<!-- a remark --><h1>Bill <em>faster</em></h1><img src="{{picture:till}}" alt="A till">
<svg viewBox="0 0 10 10"><linearGradient id="g"><stop offset="0"/></linearGradient><path d="M0 0h10"/></svg>
<details><summary>Menu</summary><a href="#form">Write</a></details>
<section id="form"><p>{{form}}</p></section><div>{{prices}}</div></body></html>
` + "```\nTell me what to change! <3"

var rules = Rules{Pictures: []string{"till", "photo-1"}}

func ownPage(o *Own) *Page {
	return &Page{Name: "Kandy <Tech>", Headline: "Tills", Color: "#0a7d55", Own: o, Lang: o.Lang, WhatsApp: "https://wa.me/94771234567",
		Pictures: map[string]string{"till": "/pics/till.jpg", "photo-1": `/x") } bad`}, Contact: Contact{Phone: "077 123"},
		Plans: []Plan{{Name: "Pro", Price: "Rs. 6,500", Period: "a month"}},
		Form:  &Form{Title: "Write to us", Privacy: "Only we read it.", Fields: []Field{{Name: "phone", Label: "Phone", Required: true}}}}
}

func TestOwnPage(t *testing.T) {
	o, r := Check(good, rules)
	if o == nil || len(r.Problems)+len(r.Notes) > 0 {
		t.Fatalf("refused: %+v", r)
	}
	now := time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)
	var got map[string]string
	s := New(Options{Key: "k", Now: func() time.Time { return now }, Submit: func(_ context.Context, _ *http.Request, _ *Page, v map[string]string) error { got = v; return nil }})
	page := ownPage(o)
	w := httptest.NewRecorder()
	s.Serve(w, httptest.NewRequest("GET", "/start", nil), page)
	body := w.Body.String()
	for word, n := range map[string]int{`<html lang="si-LK" dir="ltr">`: 1, "<title>Tills by Kandy</title>": 1, "url(/pics/till.jpg)": 1, `src="/pics/till.jpg"`: 1, "<strong>Kandy &lt;Tech&gt;</strong>": 1,
		`href="tel:077123">077 123<`: 1, `<a href="#form">Start`: 1, `target="_blank"`: 1, "nofollow": 1, "data-x": 0, "a remark": 0, "preconnect": 0, `viewBox="0 0 10 10"`: 1, "<linearGradient": 1,
		`id="form"`: 1, `<div><div class="lp-form" id="form">`: 1, "Rs. 6,500": 1, "{{": 0, "ZgotmplZ": 0, "යවන්න": 1, "Tell me": 0, `class="x"`: 1} {
		if c := strings.Count(body, word); c != n {
			t.Errorf("%q is there %d times, want %d", word, c, n)
		}
	}
	if t.Failed() {
		t.Log(body)
	}
	csp := w.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "default-src 'none'") || strings.Contains(csp, "script-src") || strings.Contains(csp, "https:") || !strings.Contains(csp, "frame-ancestors 'none'") {
		t.Error("the browser may do too much:", csp)
	}

	// the form is the same as on a ready-made page
	token := regexp.MustCompile(`name="form_token" value="([^"]+)"`).FindStringSubmatch(body)[1]
	now = now.Add(time.Minute)
	post := func(phone string) *httptest.ResponseRecorder {
		q := httptest.NewRequest("POST", "/start", strings.NewReader(url.Values{"form_token": {token}, "phone": {phone}}.Encode()))
		q.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		s.Serve(w, q, page)
		return w
	}
	if w := post(""); w.Code != 422 || !strings.Contains(w.Body.String(), "කරුණාකර මෙය පුරවන්න.") || !strings.Contains(w.Body.String(), "<em>faster</em>") {
		t.Errorf("a mistake: %d %s", w.Code, w.Body)
	}
	if w := post("077"); w.Code != http.StatusSeeOther || got["phone"] != "077" {
		t.Errorf("sent: %d %v", w.Code, got)
	}

	// only looked at
	w = httptest.NewRecorder()
	s.Look(w, httptest.NewRequest("GET", "/draft", nil), page)
	if !strings.Contains(w.Body.String(), "disabled>") || w.Header().Get("X-Robots-Tag") != "noindex" || !strings.Contains(w.Header().Get("Content-Security-Policy"), "frame-ancestors 'self'") {
		t.Errorf("a look: %v", w.Header())
	}
	w = httptest.NewRecorder()
	LookBoth(w, httptest.NewRequest("GET", "/both", nil), "Look", "/draft?a=1&b=2")
	if strings.Count(w.Body.String(), `src="/draft?a=1&amp;b=2"`) != 2 {
		t.Error(w.Body)
	}
	page.Logo = "https://cdn.example.com/a.png"
	w = httptest.NewRecorder()
	s.Serve(w, httptest.NewRequest("GET", "/start", nil), page)
	if !strings.Contains(w.Header().Get("Content-Security-Policy"), "data: https://cdn.example.com;") {
		t.Error("their logo is blocked:", w.Header())
	}
}

func TestOwnPageRefused(t *testing.T) {
	page := func(inside string) string {
		return "<!DOCTYPE html><html><head><title>x</title></head><body><h1>Hi</h1><div>{{form}}</div>" + inside + "</body></html>"
	}
	if o, r := Check(page(""), rules); o == nil {
		t.Fatal(r)
	}
	for in, want := range map[string]string{
		page(`<script>alert(1)</script>`):                                     "<script>",
		page(`<p onclick="x()">a</p>`):                                        "onclick",
		page(`<svg onload="x()"></svg>`):                                      "onload",
		page(`<svg><script>x()</script></svg>`):                               "<script>",
		page(`<svg><foreignObject><p>x</p></foreignObject></svg>`):            "foreignObject",
		page(`<math><mi>x</mi></math>`):                                       "<math>",
		page(`<iframe src="https://evil.test"></iframe>`):                     "<iframe>",
		page(`<form action="/login"><input type="password"></form>`):          "<form>",
		page(`<button>Buy</button>`):                                          "<button>",
		page(`<a href="javascript:alert(1)">a</a>`):                           "javascript:",
		page("<a href=\"java\nscript:alert(1)\">a</a>"):                       "isn't allowed",
		page(`<a href="https://evil.test">a</a>`):                             "evil.test",
		page(`<a href="https://facebook.com.evil.test">a</a>`):                "evil.test",
		page(`<a href="https://facebook.com@evil.test">a</a>`):                "evil.test",
		page(`<a href="https://google.com/url?q=x">a</a>`):                    "google.com",
		page(`<a href="//facebook.com">a</a>`):                                "isn't allowed",
		page(`<a href="/partner/logout">a</a>`):                               "/partner/logout",
		page(`<a href="tel:0771234567">a</a>`):                                "{{call}}",
		page(`<a href="https://wa.me/94771234567">a</a>`):                     "{{whatsapp}}",
		page(`<a href="mailto:a@b.lk">a</a>`):                                 "{{mail}}",
		page(`<img src="https://evil.test/a.png">`):                           "{{picture:till}}",
		page(`<img src="{{picture:cat}}">`):                                   "no picture called cat",
		page(`<img src="data:text/html,x">`):                                  "isn't one of yours",
		page(`<style>@import "https://evil.test/a.css";</style>`):             "@import",
		page(`<style>@\69mport "https://evil.test/a.css";</style>`):           "@import",
		page(`<style>a{background:url( "https://evil.test/a" )}</style>`):     "evil.test",
		page(`<style>a{background:u\72l(//evil.test/a)}</style>`):             "evil.test",
		page(`<p style="background:url(https://evil.test/a)">a</p>`):          "evil.test",
		page(`<link rel="stylesheet" href="https://fonts.googleapis.com/x">`): "stylesheet",
		page(`{{form}}`):                        "2 times",
		page(`{{phnoe}}`):                       "{{phnoe}}",
		page(`{{call}}`):                        "is for links",
		page(`<a href="#x">{{prices}}</a>`):     "inside <a>",
		"<html><body><h1>Hi</h1></body></html>": "form is missing",
		"no page at all":                        "no page",
		page(strings.Repeat("x", MaxOwn)):       "too large",
	} {
		o, r := Check(in, rules)
		if o != nil || !slices.ContainsFunc(r.Problems, func(p string) bool { return strings.Contains(p, want) }) {
			t.Errorf("%.200s\nwant %q, got %q", in, want, r.Problems)
		}
		if o == nil && !strings.Contains(r.ToFix(), "- "+r.Problems[0]) {
			t.Error("nothing for the AI")
		}
	}
	if o, r := Check(page("<p>Only Rs. 2,900 a month</p>"), rules); o == nil || len(r.Notes) != 1 {
		t.Errorf("a typed price: %+v", r)
	}
}

func TestPrompt(t *testing.T) {
	b := Brief{Name: "Kandy Tech", What: "tills", For: "cafés", Style: "calm", Lang: "ta", Language: "Tamil", Prices: true, Start: true, Theme: "night",
		Facts: []Point{{"Offline", "It keeps\nbilling."}}, Pictures: []Picture{{"till", "The till"}}}
	p := Prompt(b)
	for _, w := range []string{"<html lang=\"ta\">", "{{form}}", "{{prices}}", "{{start}}", "{{picture:till}}: The till", "Offline: It keeps billing.", "blue-black", "They have no logo"} {
		if !strings.Contains(p, w) {
			t.Errorf("no %q in\n%s", w, p)
		}
	}
	if strings.Contains(p, "%!") {
		t.Error(p)
	}
	b.Wish = "more blue"
	all := Prompts(b, "<!DOCTYPE html><html><body><p>100% mine</p></body></html>")
	if len(all) != 5 || strings.Contains(all[0].Text, "blue-black") || !strings.Contains(all[3].Text, "blue-black") || !strings.Contains(all[4].Text, "different: more blue") ||
		!strings.Contains(all[4].Text, "<p>100% mine</p>") {
		t.Errorf("%d prompts: %+v", len(all), all)
	}
	for _, x := range all {
		if strings.Contains(x.Text, "%!") || !strings.Contains(x.Text, "more blue") {
			t.Error(x)
		}
	}
	for _, th := range Themes() {
		if lookWords[th.ID] == "" {
			t.Error("no words for", th.ID)
		}
	}
}

func TestThemes(t *testing.T) {
	s := New(Options{Key: "k", Submit: func(context.Context, *http.Request, *Page, map[string]string) error { return nil }})
	show := func(p *Page) (string, http.Header) {
		w := httptest.NewRecorder()
		s.Serve(w, httptest.NewRequest("GET", "/", nil), p)
		return w.Body.String(), w.Header()
	}
	p := ownPage(&Own{})
	p.Own, p.Lang, p.Points, p.About = nil, "ar", []Point{{"A point", "x"}}, Point{Text: "Who we are"}
	for _, th := range Themes() {
		p.Theme = th.ID
		body, h := show(p)
		if !strings.Contains(body, `class="theme-`+th.ID+`"`) || !strings.Contains(body, `dir="rtl"`) || !strings.Contains(h.Get("Content-Security-Policy"), cssHash(th.css)) {
			t.Error(th.ID, h)
		}
		if (strings.Index(body, "Rs. 6,500") < strings.Index(body, "A point")) != (th.ID == "prices") {
			t.Error(th.ID, "the order")
		}
	}
	p.Theme, p.Parts = "gone", []string{PartQuestions, PartAbout}
	body, _ := show(p)
	if !strings.Contains(body, "theme-clean") || strings.Contains(body, "A point") || !strings.Contains(body, "Who we are") || !strings.Contains(body, "<form") {
		t.Error("the parts:", body)
	}
}

func TestSay(t *testing.T) {
	for lang, m := range words {
		if len(m) != len(words["si"]) {
			t.Error(lang, "misses words")
		}
		for en := range words["si"] {
			if m[en] == "" {
				t.Error(lang, en)
			}
		}
	}
}
