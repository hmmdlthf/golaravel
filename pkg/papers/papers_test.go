package papers

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/signing"
)

const shop = "tenant-1"

type env struct {
	*Book
	t      *testing.T
	now    time.Time
	events []string
}

func open(t *testing.T) *env {
	t.Helper()
	e := &env{t: t, now: time.Date(2027, 1, 2, 9, 0, 0, 0, time.UTC)}
	b, err := New(Options{Store: &MemoryStore{}, Key: []byte("k"), Now: func() time.Time { return e.now },
		Kinds: []Kind{{ID: "quotation", Label: "Quotation", When: Ready}, {ID: "letter", Label: "Letter", Code: "LTR", Written: true},
			{ID: "deal", Label: "Agreement", Code: "AGR", Written: true, Both: true}},
		Seals: func(context.Context, string) ([]Seal, error) {
			return []Seal{{ID: "s1", Name: "Company seal", Image: []byte("seal"), Width: 38}, {ID: "s2", Name: "Director", Image: []byte("dir")}}, nil
		},
		Vars: func(context.Context, string, *Document) (map[string]string, error) {
			return map[string]string{"company.name": "Lanka Cloud"}, nil
		},
		Starters: []Text{{ID: "bank", Kind: "letter", Name: "Bank letter", Title: "Open an account", Body: "We are {{company.name}}."}},
		Tell:     func(_ context.Context, _ string, x Event) { e.events = append(e.events, x.Name) }})
	if err != nil {
		t.Fatal(err)
	}
	e.Book = b
	return e
}

func (e *env) person(name, user, seal string, free ...string) *Person {
	e.t.Helper()
	p, err := e.SavePerson(ctx, shop, Person{Name: name, Role: "Director", UserID: user, Seal: seal})
	if err != nil {
		e.t.Fatal(err)
	}
	if p, err = e.SetInk(ctx, shop, p.ID, user, []byte("ink of "+name), free); err != nil {
		e.t.Fatal(err)
	}
	return p
}

var ctx = context.Background()

func TestOnlyThePersonAddsTheirSignature(t *testing.T) {
	e := open(t)
	p := e.person("Dana", "7", "", "quotation", "nonsense")
	if len(p.Free) != 1 {
		t.Errorf("free %v", p.Free)
	}
	for _, user := range []string{"", "8"} {
		if _, err := e.SetInk(ctx, shop, p.ID, user, []byte("x"), nil); !errors.Is(err, ErrNotYours) {
			t.Errorf("user %q: %v", user, err)
		}
	}
	p.Role = "Managing director"
	p, err := e.SavePerson(ctx, shop, *p)
	if err != nil || !p.Signed() {
		t.Fatalf("a new position keeps the signature: %v %v", p, err)
	}
	p.UserID = "8" // somebody else takes the place
	if p, err = e.SavePerson(ctx, shop, *p); err != nil || p.Signed() || p.Free != nil {
		t.Errorf("another user must not get the signature: %+v %v", p, err)
	}
	if _, err := e.Person(ctx, "tenant-2", p.ID); !errors.Is(err, ErrNotFound) {
		t.Error("another owner sees the person")
	}
}

func TestPlace(t *testing.T) {
	e := open(t)
	on := On{Kind: "quotation", Ref: "q1", Title: "Q-1", Text: "total 100", By: "Kamal"}
	if x, err := e.Place(ctx, shop, on); x != nil || err != nil {
		t.Fatalf("nobody signs yet: %v %v", x, err)
	}
	dana, sam := e.person("Dana", "7", "s2", "quotation"), e.person("Sam", "9", "")
	if _, err := e.SaveRule(ctx, shop, Rule{Kind: "quotation", People: []string{dana.ID, sam.ID}, Seals: []string{"s1"}, When: Ready}); err != nil {
		t.Fatal(err)
	}
	x, err := e.Place(ctx, shop, on)
	if err != nil || x.Signed() || len(x.Seals) != 0 || x.Marks[0].Image == "" || x.Marks[1].Image != "" {
		t.Fatalf("Sam didn't allow it, so the seals wait: %+v %v", x, err)
	}
	if _, err := e.SetInk(ctx, shop, sam.ID, "9", nil, []string{"quotation"}); err != nil {
		t.Fatal(err)
	}
	x, err = e.Place(ctx, shop, on)
	if err != nil || !x.Signed() || len(x.Seals) != 2 {
		t.Fatalf("%+v %v", x, err)
	}
	e.now = e.now.Add(time.Hour)
	if y, err := e.Place(ctx, shop, on); err != nil || y.ID != x.ID || !y.At.Equal(x.At) {
		t.Errorf("the same document twice: %+v %v", y, err)
	}
	sigs, stamps, err := e.Marks(ctx, shop, x.ID)
	if err != nil || len(sigs) != 2 || string(sigs[0].Image) != "ink of Dana" || sigs[0].Way != signing.Saved || len(stamps) != 2 || string(stamps[0].Image) != "seal" {
		t.Errorf("%v %v %v", sigs, stamps, err)
	}
	// taken back: the old document keeps it, a new one doesn't get it
	if _, err := e.RemoveInk(ctx, shop, dana.ID); err != nil {
		t.Fatal(err)
	}
	if sigs, _, _ := e.Marks(ctx, shop, x.ID); len(sigs[0].Image) == 0 {
		t.Error("the signed document lost its signature")
	}
	on.Ref = "q2"
	if y, err := e.Place(ctx, shop, on); err != nil || y.Marks[0].Image != "" || len(y.Seals) != 0 {
		t.Errorf("%+v %v", y, err)
	}
	if log, err := e.Log(ctx, shop); err != nil || len(log) != 3 || log[0].Ref != "q2" {
		t.Errorf("log %d %v", len(log), err)
	}
}

func TestLetter(t *testing.T) {
	e := open(t)
	dana, sam := e.person("Dana", "7", ""), e.person("Sam", "9", "")
	if _, err := e.SaveRule(ctx, shop, Rule{Kind: "letter", People: []string{dana.ID, sam.ID}, Seals: []string{"s1"}, When: Approved, Format: "ACME/LTR/{year}/{n:3}"}); err != nil {
		t.Fatal(err)
	}
	text, err := e.TextByID(ctx, shop, "bank")
	if err != nil {
		t.Fatal(err)
	}
	d, err := e.Save(ctx, shop, Document{Kind: "letter", Title: text.Title, Body: text.Body + " Ref {{number}} of {{date}}. {{amount}}", Check: true}, "Kamal")
	if err != nil || !strings.Contains(d.Body, "Lanka Cloud") {
		t.Fatalf("%+v %v", d, err)
	}
	var f *FieldError
	if _, err := e.Finish(ctx, shop, d.ID, "Kamal"); !errors.As(err, &f) || !strings.Contains(f.Message, "amount") || strings.Contains(f.Message, "number") {
		t.Fatalf("something is missing: %v", err)
	}
	d.Body = strings.ReplaceAll(d.Body, "{{amount}}", "100")
	if d, err = e.Save(ctx, shop, *d, "Kamal"); err != nil {
		t.Fatal(err)
	}
	if d, err = e.Finish(ctx, shop, d.ID, "Kamal"); err != nil || d.State != Waiting || d.Number != "ACME/LTR/2027/001" || !strings.HasSuffix(d.Body, "Ref ACME/LTR/2027/001 of 2 January 2027. 100") {
		t.Fatalf("%+v %v", d, err)
	}
	if _, err := e.Approve(ctx, shop, d.ID, "8"); !errors.Is(err, ErrState) {
		t.Errorf("a stranger approved: %v", err)
	}
	if d, err = e.Approve(ctx, shop, d.ID, "7"); err != nil || d.State != Waiting || d.Placed != "" {
		t.Fatalf("%+v %v", d, err)
	}
	// a change in between: Dana has to approve again
	d.Body += " More."
	if d, err = e.Save(ctx, shop, *d, "Kamal"); err != nil || d.State != Draft || len(d.Approvals) != 0 {
		t.Fatalf("%+v %v", d, err)
	}
	if d, err = e.Finish(ctx, shop, d.ID, "Kamal"); err != nil || d.Number != "ACME/LTR/2027/001" {
		t.Fatalf("the number stays: %+v %v", d, err)
	}
	for _, user := range []string{"9", "7"} {
		if d, err = e.Approve(ctx, shop, d.ID, user); err != nil {
			t.Fatal(err)
		}
	}
	if d.State != Issued || d.Placed == "" {
		t.Fatalf("%+v", d)
	}
	if got := strings.Join(e.events, " "); got != "waiting waiting waiting waiting issued" {
		t.Errorf("events %s", got)
	}
	page, err := e.Page(ctx, shop, d, "Lanka Cloud", "https://x.test/check?d=1")
	if err != nil || len(page.Parties) != 1 || len(page.Parties[0].Signatures) != 2 || len(page.Parties[0].Stamps) != 1 || !strings.Contains(string(page.End), "<svg") {
		t.Errorf("%+v %v", page, err)
	}

	check := func(code string) string {
		w := httptest.NewRecorder()
		e.Check(func(r *http.Request) string { return r.URL.Query().Get("d") }, func(context.Context, string) (string, error) { return "Lanka Cloud (Pvt) Ltd", nil }).
			ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/check?d="+code, nil))
		return w.Body.String()
	}
	code := e.CheckCode(shop, d.ID)
	if s := check(code); !strings.Contains(s, "is real") || !strings.Contains(s, "ACME/LTR/2027/001") || strings.Contains(s, "Dana") || strings.Contains(s, "account") {
		t.Errorf("check page: %s", s)
	}
	if s := check(code[:len(code)-1] + "_"); !strings.Contains(s, "be found") {
		t.Error("a wrong code opens a document")
	}
	if err := e.Delete(ctx, shop, d.ID); !errors.Is(err, ErrState) {
		t.Errorf("a letter with a number is kept: %v", err)
	}
	c, err := e.Copy(ctx, shop, d.ID, "Kamal")
	if err != nil || c.Number != "" || c.State != Draft || c.Placed != "" || !strings.Contains(c.Body, "{{number}}") {
		t.Fatalf("copy %+v %v", c, err)
	}
	if d, err = e.Cancel(ctx, shop, d.ID, "Kamal", "Wrong address"); err != nil || d.State != Cancelled {
		t.Fatal(err)
	}
	if s := check(code); !strings.Contains(s, "no longer valid") {
		t.Errorf("check page: %s", s)
	}
}

func TestBothSides(t *testing.T) {
	e := open(t)
	dana := e.person("Dana", "7", "", "deal")
	if _, err := e.SaveRule(ctx, shop, Rule{Kind: "deal", People: []string{dana.ID}, When: Ready}); err != nil {
		t.Fatal(err)
	}
	d, err := e.Save(ctx, shop, Document{Kind: "deal", Title: "Website", Body: "With {{other.name}}.", Other: &Side{Name: "Kade Mart"}}, "Kamal")
	if err != nil {
		t.Fatal(err)
	}
	if d, err = e.Finish(ctx, shop, d.ID, "Kamal"); err != nil || d.State != Issued || d.Number != "AGR/2027/001" || d.Body != "With Kade Mart." {
		t.Fatalf("%+v %v", d, err)
	}
	paper := &signing.Signature{Way: signing.Paper, Name: "K. Perera", Files: []signing.File{{Path: "x"}}}
	if d, err = e.Sign(ctx, shop, d.ID, paper); err != nil || !d.Checking() || d.OtherSigned() {
		t.Fatalf("%+v %v", d, err)
	}
	if d, err = e.ConfirmPaper(ctx, shop, d.ID, "Kamal", "Page 2 is missing"); err != nil || d.Other.Signature != nil || d.Other.Reason == "" {
		t.Fatalf("%+v %v", d, err)
	}
	if d, err = e.Sign(ctx, shop, d.ID, &signing.Signature{Way: signing.Typed, Name: "K. Perera"}); err != nil || !d.OtherSigned() {
		t.Fatalf("%+v %v", d, err)
	}
	if _, err := e.Save(ctx, shop, *d, "Kamal"); !errors.Is(err, ErrState) {
		t.Errorf("both signed it, so it can't change: %v", err)
	}
	page, err := e.Page(ctx, shop, d, "Lanka Cloud", "")
	if err != nil || page.State != signing.Done || len(page.Parties) != 2 || page.Plain {
		t.Errorf("%+v %v", page, err)
	}
}

func TestStartersAndNumbers(t *testing.T) {
	e := open(t)
	x, err := e.SaveText(ctx, shop, Text{ID: "bank", Kind: "letter", Name: "Our bank letter", Body: "Dear bank"})
	if err != nil {
		t.Fatal(err)
	}
	all, err := e.Texts(ctx, shop, "letter")
	if err != nil || len(all) != 1 || all[0].Starter || all[0].Name != x.Name {
		t.Errorf("%+v %v", all, err)
	}
	if err := e.DeleteText(ctx, shop, "bank"); err != nil {
		t.Fatal(err)
	}
	if all, _ := e.Texts(ctx, shop, ""); len(all) != 0 {
		t.Error("a deleted starter is still there")
	}
	if all, _ := e.Texts(ctx, "tenant-2", ""); len(all) != 1 || !all[0].Starter {
		t.Error("the starter is gone for others")
	}
	if Number("A/{year}/{n:3}", 2027, 7) != "A/2027/007" || Number("A-{n}", 2027, 12) != "A-12" {
		t.Error("numbers")
	}
	for _, bad := range []string{"A", "{n}{n}", "{x}/{n}", "{n}<b>"} {
		if checkFormat(bad) == nil {
			t.Errorf("format %q", bad)
		}
	}
}

func TestImportAndFacts(t *testing.T) {
	e := open(t)
	e.o.Facts = func(_ context.Context, _ string, d *Document) ([]Fact, error) { return []Fact{{"Name", d.About}}, nil }
	in := Document{Kind: "letter", Number: "OLD/7", Title: "Service letter", Date: "2025-03-01", Body: "secret text", Old: "id=1&qr=2", Facts: []Fact{{"Employee", "N. Silva"}}}
	d, err := e.Import(ctx, shop, in, "Kamal")
	if err != nil {
		t.Fatal(err)
	}
	if again, err := e.Import(ctx, shop, in, "Kamal"); err != nil || again.ID != d.ID {
		t.Errorf("twice: %v %v", again, err)
	}
	if got, err := e.ByOld(ctx, shop, "id=1&qr=2"); err != nil || got.ID != d.ID {
		t.Errorf("%v %v", got, err)
	}
	if _, err := e.ByOld(ctx, shop, ""); !errors.Is(err, ErrNotFound) {
		t.Error(err)
	}
	w := httptest.NewRecorder()
	e.Check(func(*http.Request) string { return e.CheckCode(shop, d.ID) }, func(context.Context, string) (string, error) { return "Acme", nil }).
		ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
	if s := w.Body.String(); !strings.Contains(s, "N. Silva") || strings.Contains(s, "secret") {
		t.Error(s)
	}
	n, err := e.Save(ctx, shop, Document{Kind: "letter", Title: "x", Body: "y", About: "M. Khan"}, "Kamal")
	if err != nil {
		t.Fatal(err)
	}
	if n, err = e.Finish(ctx, shop, n.ID, "Kamal"); err != nil || len(n.Facts) != 1 || n.Facts[0].Value != "M. Khan" {
		t.Errorf("%+v %v", n, err)
	}
}
