package papers

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hmmdlthf/golaravel/pkg/signing"
)

func TestSite(t *testing.T) {
	e := open(t)
	site, err := e.Site(SiteOptions{Key: []byte("k"), Path: "/papers",
		From:     func(context.Context, string) (string, string, error) { return "Lanka Cloud", "#112233", nil },
		CheckURL: func(_ context.Context, _, code string) string { return "https://shop.test/check/" + code }})
	if err != nil {
		t.Fatal(err)
	}
	d, err := e.Save(ctx, shop, Document{Kind: "deal", Title: "Website", Body: "We make it.", Check: true, Other: &Side{Name: "Ruwan Silva", Rule: signing.Electronic}}, "Dana")
	if err != nil {
		t.Fatal(err)
	}
	do := func(method, link, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, link, strings.NewReader(body))
		r.Header.Set("Content-Type", "multipart/form-data; boundary=xx")
		w := httptest.NewRecorder()
		site.ServeHTTP(w, r)
		return w
	}
	read, sign := site.ReadLink("", shop, d.ID), site.SignLink("", shop, d)
	if w := do("GET", read, ""); w.Code != 200 || !strings.Contains(w.Body.String(), "Draft, not signed yet") || strings.Contains(w.Body.String(), "<form") {
		t.Errorf("a draft to read: %d %s", w.Code, w.Body)
	}
	if w := do("GET", sign, ""); w.Code != http.StatusNotFound {
		t.Errorf("the other side sees a draft: %d", w.Code)
	}
	if d, err = e.Finish(ctx, shop, d.ID, "Dana"); err != nil || d.State != Issued {
		t.Fatalf("%v %v", d, err)
	}
	w := do("GET", sign, "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "<form") || !strings.Contains(w.Body.String(), "shop.test/check/") {
		t.Fatalf("to sign: %d %s", w.Code, w.Body)
	}
	_, hash, _ := strings.Cut(w.Body.String(), `name="doc" value="`)
	hash, _, _ = strings.Cut(hash, `"`)
	form := ""
	for k, v := range map[string]string{"doc": hash, "way": "typed", "name": "Ruwan Silva", "role": "Owner", "agree": "1"} {
		form += "--xx\r\nContent-Disposition: form-data; name=\"" + k + "\"\r\n\r\n" + v + "\r\n"
	}
	form += "--xx--\r\n"
	if w = do("POST", read, form); w.Code == http.StatusSeeOther {
		t.Error("signed with a link to read")
	}
	if w = do("POST", sign, form); w.Code != http.StatusSeeOther {
		t.Fatalf("signing: %d %s", w.Code, w.Body)
	}
	if d, _ = e.Document(ctx, shop, d.ID); !d.OtherSigned() {
		t.Error("not signed")
	}
}
