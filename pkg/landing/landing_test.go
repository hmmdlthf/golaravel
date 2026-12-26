package landing

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestServe(t *testing.T) {
	now := time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)
	var got []map[string]string
	s := New(Options{Key: "k", PerHour: 2, Now: func() time.Time { return now },
		Submit: func(_ context.Context, _ *http.Request, _ *Page, v map[string]string) error {
			if v["phone"] == "1" {
				return FieldErrors{"phone": "That is not a phone number."}
			}
			got = append(got, v)
			return nil
		}})
	page := &Page{Name: "Kandy <Tech>", Headline: "Tills for shops", Color: "#ffee00", Contact: Contact{Phone: "077 123"},
		Form: &Form{Title: "Write to us", Privacy: "Only we read it.", PrivacyURL: "https://example.com/privacy", Thanks: "We call today.", Fields: []Field{
			{Name: "name", Label: "Your name", Required: true}, {Name: "phone", Label: "Phone", Type: "tel", Required: true},
			{Name: "email", Label: "Email", Type: "email"}, {Name: "kind", Label: "Kind", Options: []string{"Shop", "Café"}}}}}
	do := func(method, target string, form url.Values) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, target, strings.NewReader(form.Encode()))
		if form != nil {
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		w := httptest.NewRecorder()
		s.Serve(w, r, page)
		return w
	}
	w := do("GET", "/start", nil)
	body := w.Body.String()
	if w.Code != 200 || strings.Contains(body, "<Tech>") || !strings.Contains(body, `href="tel:077123"`) || strings.Contains(body, "ZgotmplZ") {
		t.Fatalf("page: %d\n%s", w.Code, body)
	}
	if !strings.Contains(body, `Only we read it. <a href="https://example.com/privacy">Privacy policy</a>`) {
		t.Error("no way to the privacy policy")
	}
	if strings.Contains(body, "#ffee00") {
		t.Error("white text on yellow")
	}
	token := regexp.MustCompile(`name="form_token" value="([^"]+)"`).FindStringSubmatch(body)[1]
	form := func(kv ...string) url.Values {
		v := url.Values{"form_token": {token}, "name": {"Nimal"}, "phone": {"0771234567"}}
		for i := 0; i < len(kv); i += 2 {
			v.Set(kv[i], kv[i+1])
		}
		return v
	}
	refused := func(why, want string, v url.Values) {
		t.Helper()
		w := do("POST", "/start", v)
		if w.Code == http.StatusSeeOther || !strings.Contains(w.Body.String(), want) {
			t.Errorf("%s: %d %s", why, w.Code, w.Body)
		}
	}
	refused("a program", "That was quick", form())
	now = now.Add(time.Minute)
	refused("no name", "Please fill this in.", form("name", " "))
	refused("a bad address", "not an email address", form("email", "x"))
	refused("not on the list", "Please choose one.", form("kind", "Bank"))
	refused("the trap", "Please check the form", form("website", "http://spam"))
	refused("a made-up token", "open for a long time", form("form_token", "1.2"))
	if len(got) != 0 {
		t.Fatalf("took %v", got)
	}
	refused("the app says no", "not a phone number", form("phone", "1"))
	w = do("POST", "/start?x=1", form("email", "n@example.com", "kind", "Café", "extra", "no"))
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/start?sent=1#form" || len(got) != 1 || got[0]["kind"] != "Café" || got[0]["extra"] != "" {
		t.Fatalf("sent: %d %v %v", w.Code, w.Header(), got)
	}
	if b := do("GET", "/start?sent=1", nil).Body.String(); !strings.Contains(b, "We call today.") || strings.Contains(b, "<form") {
		t.Error("no thanks")
	}
	refused("the third in an hour", "a few times already", form())
	now = now.Add(13 * time.Hour)
	refused("an old page", "open for a long time", form())
}
