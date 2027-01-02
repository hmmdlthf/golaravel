package signing

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image"
	"image/color"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/brandkit"
	"github.com/hmmdlthf/golaravel/pkg/storage"
)

func scribble(t *testing.T, bg color.Color) []byte {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 600, 200))
	for y := range 200 {
		for x := range 600 {
			img.Set(x, y, bg)
		}
	}
	for x := 100; x < 300; x++ {
		for d := range 4 {
			img.Set(x, 50+x/4+d, color.Black)
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestInk(t *testing.T) {
	for name, bg := range map[string]color.Color{"white": color.White, "nothing": color.Transparent} {
		raw := scribble(t, bg)
		out, err := Ink([]byte("data:image/png;base64," + base64.StdEncoding.EncodeToString(raw)))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		img, err := png.Decode(bytes.NewReader(out))
		if err != nil || img.Bounds().Dx() > 220 || img.Bounds().Dy() > 80 {
			t.Fatalf("%s: not cut to the ink: %v %v", name, img.Bounds(), err)
		}
		if _, _, _, a := img.At(0, 0).RGBA(); a != 0 {
			t.Errorf("%s: the background is not clear", name)
		}
	}
	blank := image.NewNRGBA(image.Rect(0, 0, 300, 100))
	var b bytes.Buffer
	_ = png.Encode(&b, blank)
	for name, data := range map[string][]byte{"blank": b.Bytes(), "empty": nil, "junk": []byte("data:image/png;base64,!!"), "gif": []byte("GIF89a....")} {
		if _, err := Ink(data); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestRules(t *testing.T) {
	want := map[Rule][3]bool{"": {true, true, true}, Choice: {true, true, true}, Electronic: {true, true, false},
		DrawnOnly: {true, false, false}, OnPaper: {false, false, true}, "other": {}}
	for r, w := range want {
		if got := [3]bool{r.Allows(Drawn), r.Allows(Typed), r.Allows(Paper)}; got != w {
			t.Errorf("%q allows %v, want %v", r, got, w)
		}
	}
	if Rule("other").Valid() || !Rule("").Valid() || Choice.Allows("stamp") {
		t.Error("unknown rules and ways")
	}
}

func TestHTMLIsSafe(t *testing.T) {
	out := string(HTML("# Title\n\n<script>x</script>\n\n[a](javascript:x)\n\n| A | B |\n|---|---|\n| 1 | 2 |"))
	if strings.Contains(out, "<script") || strings.Contains(out, "javascript:") || !strings.Contains(out, "<table>") {
		t.Fatal(out)
	}
}

type env struct {
	doc  Document
	got  []*Signature
	err  error
	site *Site
	disk *storage.MemoryDriver
}

func newEnv(t *testing.T, rule Rule) *env {
	t.Helper()
	e := &env{doc: Document{Title: "Agreement", Body: "# Agreement\n\n1.1 Be kind.", From: "Acme", Rule: rule,
		Parties: []Party{{Label: "For Acme"}, {Label: "For Lanka", Signer: true}}}, disk: storage.NewMemoryDriver()}
	t.Cleanup(storage.Swap("private", e.disk))
	var err error
	e.site, err = NewSite(SiteOptions{Key: []byte("k"), Path: "/sign", Disk: "private",
		Load: func(_ context.Context, r Ref) (*Document, error) {
			if r.ID != "a1" || r.Scope != "shop" {
				return nil, ErrNotFound
			}
			d := e.doc
			return &d, nil
		},
		Sign: func(_ context.Context, r Ref, _ *Document, s *Signature) error {
			if e.err != nil {
				return e.err
			}
			if r.UserID != "u1" {
				t.Errorf("user %q", r.UserID)
			}
			e.got = append(e.got, s)
			return nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func (e *env) link() string {
	return e.site.Link("", Ref{ID: "a1", Scope: "shop", UserID: "u1", Name: "Nimal"}, time.Hour)
}

func (e *env) post(t *testing.T, link string, fields map[string]string, files map[string][]byte) *httptest.ResponseRecorder {
	t.Helper()
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	if _, ok := fields["doc"]; !ok {
		_ = w.WriteField("doc", Hash(e.doc.Body))
	}
	for k, v := range fields {
		_ = w.WriteField(k, v)
	}
	for name, data := range files {
		f, _ := w.CreateFormFile("files", name)
		_, _ = f.Write(data)
	}
	_ = w.Close()
	r := httptest.NewRequest("POST", link, &b)
	r.Header.Set("Content-Type", w.FormDataContentType())
	rec := httptest.NewRecorder()
	e.site.ServeHTTP(rec, r)
	return rec
}

func (e *env) get(link string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	e.site.ServeHTTP(rec, httptest.NewRequest("GET", link, nil))
	return rec
}

func TestPageAndLinks(t *testing.T) {
	e := newEnv(t, Choice)
	body := e.get(e.link()).Body.String()
	for _, want := range []string{"<h1>Agreement</h1>", "1.1 Be kind.", `dir="auto"`, `value="drawn"`, `value="typed"`, `value="paper"`, Code(e.doc.Body), "For Lanka", `value="Nimal"`} {
		if !strings.Contains(body, want) {
			t.Errorf("the page has no %q", want)
		}
	}
	if rec := e.get(strings.Replace(e.link(), "o=shop", "o=other", 1)); rec.Code != 403 {
		t.Errorf("a changed link: %d", rec.Code)
	}
	if rec := e.get(e.site.Link("", Ref{ID: "a2", Scope: "shop"}, time.Hour)); rec.Code != 404 {
		t.Errorf("no document: %d", rec.Code)
	}
	if rec := e.get(e.site.Link("", Ref{ID: "a1", Scope: "shop"}, -time.Hour)); rec.Code != 403 || !strings.Contains(rec.Body.String(), "expired") {
		t.Errorf("an old link: %d %s", rec.Code, rec.Body)
	}
	read := e.site.Link("", Ref{ID: "a1", Scope: "shop", UserID: "u1", ReadOnly: true}, time.Hour)
	if b := e.get(read).Body.String(); strings.Contains(b, "<form") {
		t.Error("a reading link shows the form")
	}
	if rec := e.post(t, read, map[string]string{"way": "typed", "name": "Nimal", "agree": "1"}, nil); rec.Code != 422 || len(e.got) != 0 {
		t.Errorf("signed with a reading link: %d", rec.Code)
	}
	e.doc.Rule = OnPaper
	if b := e.get(e.link()).Body.String(); strings.Contains(b, "<canvas") || !strings.Contains(b, `type="file"`) {
		t.Error("paper only shows a pad, or no file field")
	}
}

func TestSigning(t *testing.T) {
	e := newEnv(t, Choice)
	pad := "data:image/png;base64," + base64.StdEncoding.EncodeToString(scribble(t, color.Transparent))
	bad := []map[string]string{
		{"way": "typed", "agree": "1"},                  // no name
		{"way": "typed", "name": "Nimal"},               // no tick
		{"way": "drawn", "name": "Nimal", "agree": "1"}, // no drawing
		{"way": "paper", "name": "Nimal", "agree": "1"}, // no files
		{"way": "stamp", "name": "Nimal", "agree": "1"},
		{"way": "typed", "name": "Nimal", "agree": "1", "doc": Hash("an older text")},
	}
	for i, f := range bad {
		if rec := e.post(t, e.link(), f, nil); rec.Code != 422 || len(e.got) != 0 {
			t.Errorf("bad form %d: %d", i, rec.Code)
		}
	}
	if rec := e.post(t, e.link(), map[string]string{"way": "drawn", "name": " Nimal  Perera", "agree": "1", "drawing": pad}, nil); rec.Code != 303 {
		t.Fatalf("drawn: %d %s", rec.Code, rec.Body)
	}
	if s := e.got[0]; s.Way != Drawn || s.Name != "Nimal Perera" || len(s.Image) == 0 || s.DocHash != Hash(e.doc.Body) || s.Consent != ConsentScreen || s.IP == "" {
		t.Errorf("drawn: %+v", s)
	}
	e.doc.Parties[1].Signature, e.doc.State = e.got[0], Done
	if b := e.get(e.link()).Body.String(); !strings.Contains(b, `src="data:image/png;base64,`) || strings.Contains(b, "<form") {
		t.Error("the signed page doesn't show the signature, or still asks")
	}
}

func TestPaper(t *testing.T) {
	e := newEnv(t, OnPaper)
	form := map[string]string{"way": "paper", "name": "Nimal", "agree": "1"}
	if rec := e.post(t, e.link(), form, map[string][]byte{"x.pdf": []byte("<html>not a pdf")}); rec.Code != 422 {
		t.Errorf("a wrong file: %d", rec.Code)
	}
	if rec := e.post(t, e.link(), map[string]string{"way": "typed", "name": "Nimal", "agree": "1"}, nil); rec.Code != 422 {
		t.Errorf("typed on a paper only document: %d", rec.Code)
	}
	e.err = Problem("Not now.")
	rec := e.post(t, e.link(), form, map[string][]byte{"page 1.pdf": []byte("%PDF-1.7 x")})
	if rec.Code != 422 || !strings.Contains(rec.Body.String(), "Not now.") || len(e.disk.Files("", true)) != 0 {
		t.Errorf("refused: %d, files left %v", rec.Code, e.disk.Files("", true))
	}
	e.err = nil
	if rec := e.post(t, e.link(), form, map[string][]byte{"page 1.pdf": []byte("%PDF-1.7 x")}); rec.Code != 303 {
		t.Fatalf("paper: %d %s", rec.Code, rec.Body)
	}
	f := e.got[0].Files[0]
	if f.Type != "application/pdf" || f.Name != "page 1.pdf" || f.SHA256 == "" || strings.Contains(f.Path, "page") {
		t.Errorf("file %+v", f)
	}
	link := e.site.FileLink("", f, time.Hour)
	if rec := e.get(link); rec.Code != 200 || rec.Header().Get("Content-Type") != "application/pdf" || rec.Body.String() != "%PDF-1.7 x" {
		t.Errorf("opening the file: %d", rec.Code)
	}
	e.doc.Copies, e.doc.State = []File{f}, Checking
	if b := e.get(e.link()).Body.String(); !strings.Contains(b, "The signed copy") || !strings.Contains(b, "page 1.pdf") {
		t.Error("the page doesn't show the copy")
	}
	if rec := e.get(strings.Replace(link, "application%2Fpdf", "text%2Fhtml", 1)); rec.Code != http.StatusForbidden {
		t.Errorf("a changed file link: %d", rec.Code)
	}
}

func TestPageOnLetterhead(t *testing.T) {
	e := newEnv(t, Choice)
	b := brandkit.Business{Name: "Acme", CompanyNo: "PV 1", Phone: "011 234", Address: "1 Lake Road, Colombo"}
	sheet, err := brandkit.NewHeader(b).Sheet(b, "Agreement")
	if err != nil {
		t.Fatal(err)
	}
	ink, err := Ink(scribble(t, color.White))
	if err != nil {
		t.Fatal(err)
	}
	seal, err := brandkit.NewSeal(brandkit.CompanySeal, b).Draw(b)
	if err != nil {
		t.Fatal(err)
	}
	png, err := seal.PNG(200)
	if err != nil {
		t.Fatal(err)
	}
	at := time.Date(2027, 1, 2, 9, 0, 0, 0, time.UTC)
	e.doc.Body += strings.Repeat("\n\n1.2 A clause that says what both sides promise each other, long enough for two lines of the paper.", 40)
	e.doc.Sheet = sheet
	e.doc.Parties[0] = Party{Label: "For Acme", Signatures: []*Signature{{Way: Saved, Name: "Dana Perera", Role: "Director", Image: ink, At: at, IP: "9.9.9.9"}, {Name: "Sam Silva", Role: "Secretary"}},
		Stamps: []Stamp{{Name: "Company seal", Image: png, Width: 38}}}
	w := httptest.NewRecorder()
	e.site.ServeHTTP(w, httptest.NewRequest(http.MethodGet, e.site.Link("", Ref{ID: "a1", Scope: "shop"}, time.Hour), nil))
	page := w.Body.String()
	for _, want := range []string{`class="lh-head"`, "@page:first", "Dana Perera", "Sam Silva", `alt="Company seal"`, `id="byhand"`, "Signed electronically"} {
		if !strings.Contains(page, want) {
			t.Errorf("no %q on the page", want)
		}
	}
	if strings.Contains(page, `class="from"`) || strings.Contains(page, "9.9.9.9") || strings.Contains(page, "ZgotmplZ") {
		t.Error("the plain name, or an address, is on the page")
	}
	if Choice.Allows(Saved) || Electronic.Allows(Saved) {
		t.Error("a page must not take a saved signature")
	}
	if out := os.Getenv("SIGNING_OUT"); out != "" {
		_ = os.WriteFile(out, w.Body.Bytes(), 0o600)
	}
}

func TestInkFromAPhoto(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 400, 200))
	for y := range 200 {
		for x := range 400 {
			g := uint8(190 - x/8)
			img.Set(x, y, color.RGBA{g, g, g, 255})
			if x > 100 && x < 300 && y > 95 && y < 102 {
				img.Set(x, y, color.RGBA{20, 20, 60, 255})
			}
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	out, err := Ink(b.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	got, err := png.Decode(bytes.NewReader(out))
	if err != nil {
		t.Fatal(err)
	}
	if r := got.Bounds(); r.Dy() > 30 || r.Dx() < 190 || r.Dx() > 230 {
		t.Errorf("the paper is part of it: %v", r)
	}
}
