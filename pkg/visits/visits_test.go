package visits

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"

	"github.com/hmmdlthf/golaravel/pkg/database"
	"github.com/hmmdlthf/golaravel/pkg/golaravel"
	"github.com/hmmdlthf/golaravel/pkg/ratelimit"
)

var ctx = context.Background()

const phone = "Mozilla/5.0 (iPhone; CPU iPhone OS 19_0 like Mac OS X) Mobile/15E148"

type site_ struct {
	t   *testing.T
	app *golaravel.Engine
	rec *Recorder
	now time.Time
}

func newSite(t *testing.T) *site_ {
	t.Helper()
	ratelimit.SetStore(ratelimit.NewMemoryStore())
	db, err := sql.Open("sqlite3", filepath.Join(t.TempDir(), "visits.db"))
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	store, err := NewSQLStore(db, database.SQLite, "x_")
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := store.Migrate(ctx); err != nil {
			t.Fatal(err)
		}
	}
	s := &site_{t: t, now: time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)}
	s.rec, err = New(Config{Store: store, Insecure: true, Now: func() time.Time { return s.now },
		PageName: func(p string) string {
			if strings.HasPrefix(p, "/secret") {
				return ""
			}
			return p
		},
		Funnels: []Funnel{{Key: "join", Name: "Join", Steps: []Step{
			{Key: "came", Any: []Match{{Page, "/join"}, {Page, "/join/*"}}},
			{Key: "form", Any: []Match{{Page, "/join/apply"}}},
			{Key: "began", Any: []Match{{Start, "apply"}}},
			{Key: "sent", Any: []Match{{Goal, "applied"}}},
			{Key: "approved", Any: []Match{{Goal, "approved"}}},
		}}}})
	if err != nil {
		t.Fatal(err)
	}
	s.app = golaravel.New()
	s.rec.Routes(s.app.Router)
	return s
}

// send reports events (JSON) as a browser with the cookie, and returns the
// cookie it has afterwards.
func (s *site_) send(cookie, path, query, referrer, events string, head ...string) string {
	s.t.Helper()
	body := fmt.Sprintf(`{"p":%q,"q":%q,"r":%q,"e":[%s]}`, path, query, referrer, events)
	req := httptest.NewRequest("POST", "http://shop.example/visits", strings.NewReader(body))
	req.Header.Set("User-Agent", phone)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	if cookie != "" {
		req.Header.Set("Cookie", "visit="+cookie)
	}
	for i := 0; i+1 < len(head); i += 2 {
		req.Header.Set(head[i], head[i+1])
	}
	w := httptest.NewRecorder()
	s.app.ServeHTTP(w, req)
	if w.Code != http.StatusNoContent {
		s.t.Fatalf("report: %d %s", w.Code, w.Body)
	}
	for _, c := range w.Result().Cookies() {
		if c.Name == "visit" {
			if !c.HttpOnly || c.SameSite != http.SameSiteLaxMode {
				s.t.Errorf("cookie: %+v", c)
			}
			return c.Value
		}
	}
	return cookie
}

func (s *site_) steps(q Query) string {
	s.t.Helper()
	list, err := s.rec.Funnel(ctx, "join", q)
	if err != nil {
		s.t.Fatal(err)
	}
	var out []string
	for _, c := range list {
		out = append(out, fmt.Sprintf("%s %d/%d", c.Key, c.Reached, c.Stopped))
	}
	return strings.Join(out, ", ")
}

const opened = `{"k":"page","n":"/"}`

func TestFunnelSourcesAndJourney(t *testing.T) {
	s := newSite(t)
	// from an ad: reads, opens the form, fills in a little and leaves
	a := s.send("", "/join", "utm_source=Facebook&utm_medium=Ad&utm_campaign=Jan students", "https://l.facebook.com/", opened)
	if len(a) != 26 {
		t.Fatalf("no visitor number: %q", a)
	}
	s.now = s.now.Add(time.Minute)
	s.send(a, "/join", "", "", `{"k":"section","n":"earnings"},{"k":"click","n":"apply:agent"},{"k":"leave","n":"","s":40}`)
	s.send(a, "/join/apply", "", "http://shop.example/join", opened+`,{"k":"start","n":"apply"},{"k":"field","n":"apply","v":"phone"}`)
	// from Google, only looks; its page arrives without a query
	b := s.send("", "/join/", "", "https://www.google.lk/", opened)
	// goes straight to the form and is accepted
	c := s.send("", "/join/apply", "", "", opened)
	// never comes near
	s.send("", "/pricing", "", "", opened)

	req := httptest.NewRequest("POST", "/join/apply", nil)
	req.Header.Set("Cookie", "visit="+c)
	if err := s.rec.Goal(ctx, req, "applied", Who{"partner", "p1", "Kandy Tech"}); err != nil {
		t.Fatal(err)
	}
	if got, want := s.steps(Query{}), "came 3/1, form 2/0, began 2/1, sent 1/1, approved 0/0"; got != want {
		t.Fatalf("steps:\n got %s\nwant %s", got, want)
	}
	// approved days later, without a browser; someone unknown changes nothing
	s.now = s.now.Add(72 * time.Hour)
	for _, id := range []string{"p1", "nobody"} {
		if err := s.rec.GoalFor(ctx, Who{Kind: "partner", ID: id}, "approved"); err != nil {
			t.Fatal(err)
		}
	}
	if got, want := s.steps(Query{}), "came 3/1, form 2/0, began 2/1, sent 1/0, approved 1/1"; got != want {
		t.Fatalf("steps:\n got %s\nwant %s", got, want)
	}
	if got := s.steps(Query{Source: "facebook"}); !strings.HasPrefix(got, "came 1/0, form 1/0, began 1/1") {
		t.Fatalf("facebook: %s", got)
	}
	if got := s.steps(Query{From: s.now}); !strings.HasPrefix(got, "came 0/0") {
		t.Fatalf("later: %s", got)
	}

	src, err := s.rec.Sources(ctx, "join", Query{})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := fmt.Sprint(src), "[{direct   [1 1 1 1 1]} {facebook ad Jan students [1 1 1 0 0]} {google link  [1 0 0 0 0]}]"; got != want {
		t.Fatalf("sources:\n got %s\nwant %s", got, want)
	}

	pages, err := s.rec.Pages(ctx, Query{})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := fmt.Sprint(pages), "[{/join 2 2 1 40} {/join/apply 2 2 2 0} {/pricing 1 1 1 0}]"; got != want {
		t.Fatalf("pages:\n got %s\nwant %s", got, want)
	}

	list, n, err := s.rec.Visitors(ctx, VisitorQuery{Funnel: "join", StoppedAt: "began"})
	if err != nil || n != 1 || list[0].ID != a || list[0].Reached != 3 || list[0].Device != "phone" || list[0].Landing != "/join" {
		t.Fatalf("stopped at began: %+v %d %v", list, n, err)
	}
	if list, n, err = s.rec.Visitors(ctx, VisitorQuery{Known: true, Search: "KANDY"}); err != nil || n != 1 || list[0].Who.ID != "p1" {
		t.Fatalf("known: %+v %d %v", list, n, err)
	}
	if _, n, err = s.rec.Visitors(ctx, VisitorQuery{Limit: 1, Offset: 1}); err != nil || n != 4 {
		t.Fatalf("all: %d %v", n, err)
	}
	if _, n, _ = s.rec.Visitors(ctx, VisitorQuery{Search: "%"}); n != 0 {
		t.Fatalf("a wildcard matched %d", n)
	}
	v, events, err := s.rec.Visitor(ctx, a, "join")
	if err != nil || v.Reached != 3 || len(events) != 7 || events[0].Kind != Page {
		t.Fatalf("visitor: %+v %+v %v", v, events, err)
	}

	if err := s.rec.Forget(ctx, a); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.rec.Visitor(ctx, a, ""); err != ErrNotFound {
		t.Fatalf("forgotten: %v", err)
	}
	// b's year is over; c came back when it was approved
	s.now = time.Date(2027, 12, 27, 9, 0, 0, 0, time.UTC)
	if err := s.rec.Prune(ctx); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.rec.Visitor(ctx, b, ""); err != ErrNotFound {
		t.Fatalf("pruned: %v", err)
	}
	if _, _, err := s.rec.Visitor(ctx, c, ""); err != nil {
		t.Fatalf("still kept: %v", err)
	}
}

func TestWhatIsNotRecorded(t *testing.T) {
	s := newSite(t)
	count := func() int {
		t.Helper()
		_, n, err := s.rec.Visitors(ctx, VisitorQuery{})
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	for name, h := range map[string][]string{
		"privacy control": {"Sec-GPC", "1"}, "do not track": {"DNT", "1"}, "opted out": {"Cookie", "visit_off=1"},
		"bot": {"User-Agent", "Googlebot/2.1"}, "another site": {"Sec-Fetch-Site", "cross-site"},
	} {
		if ck := s.send("", "/join", "", "", opened, h...); ck != "" || count() != 0 {
			t.Errorf("%s: recorded", name)
		}
	}
	s.send("", "/secret/token", "", "", opened)
	s.send("", "/join", "", "", `{"k":"click","n":"x"}`) // never got a number
	if count() != 0 {
		t.Fatal("recorded")
	}

	// a browser can't claim a goal, an odd name or a number of its own making
	id := s.send("mine", "/join", "", "", opened+`,{"k":"goal","n":"applied"},{"k":"click","n":"<script>"},{"k":"field","n":"apply","v":"a@b.lk"}`)
	if id == "mine" {
		t.Fatal("took the browser's number")
	}
	_, events, err := s.rec.Visitor(ctx, id, "")
	if err != nil || len(events) != 1 {
		t.Fatalf("%+v %v", events, err)
	}
	// opting out clears the number
	w := httptest.NewRecorder()
	s.app.ServeHTTP(w, httptest.NewRequest("GET", "/visits/off", nil))
	if c := fmt.Sprint(w.Result().Cookies()); w.Code != 200 || !strings.Contains(c, "visit_off=1") || !strings.Contains(c, "visit=;") {
		t.Fatalf("off: %d %s", w.Code, c)
	}
}

func TestSource(t *testing.T) {
	for _, c := range [][4]string{ // query, referrer, source, medium
		{"", "", "direct", ""},
		{"", "http://shop.example/x", "direct", ""},
		{"", "https://www.google.co.uk/", "google", "link"},
		{"", "https://t.co/", "x", "link"},
		{"", "https://blog.example/post", "blog.example", "link"},
		{"", "https://notgoogle.example/", "notgoogle.example", "link"},
		{"?gclid=1", "https://www.google.com/", "google", "ad"},
		{"fbclid=1", "https://l.instagram.com/", "instagram", "link"},
		{"utm_source=Flyer", "https://www.google.com/", "flyer", ""},
	} {
		if s, m, _ := source(c[0], c[1], "shop.example:8080"); s != c[2] || m != c[3] {
			t.Errorf("%v: %q %q", c, s, m)
		}
	}
}

func TestScript(t *testing.T) {
	s := newSite(t)
	w := httptest.NewRecorder()
	src := strings.Split(string(s.rec.Tag()), `"`)[1]
	s.app.ServeHTTP(w, httptest.NewRequest("GET", src, nil))
	if w.Code != 200 || !strings.Contains(w.Header().Get("Cache-Control"), "immutable") || !strings.Contains(w.Body.String(), "data-visit-form") {
		t.Fatalf("%s: %d %v", src, w.Code, w.Header())
	}
}
