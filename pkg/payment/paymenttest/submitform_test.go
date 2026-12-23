package paymenttest

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/hmmdlthf/golaravel/pkg/payment"
)

// The fake provider accepts forms only from a page on localhost, and like
// PayHere refuses the others with a 200 error page.
func TestSubmitForm(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/pay":
			if _, err := r.Cookie("s"); err != nil {
				w.WriteHeader(http.StatusForbidden)
			}
		case r.Referer() != "http://localhost/" || r.FormValue("order_id") != "p1":
			_, _ = w.Write([]byte("<script>x()</script><h1>Unauthorized payment request</h1><p>Unknown domain</p>"))
		default:
			http.SetCookie(w, &http.Cookie{Name: "s", Value: "1", Path: "/"})
			http.Redirect(w, r, "/pay", http.StatusFound)
		}
	}))
	defer srv.Close()
	form := &payment.Action{Type: payment.ActionPostForm, URL: srv.URL + "/checkout", Fields: map[string]string{"order_id": "p1"}}

	if err := SubmitForm(context.Background(), form, "http://localhost"); err != nil {
		t.Fatalf("from the registered domain: %v", err)
	}
	if err := SubmitForm(context.Background(), form, "https://example.com"); err == nil || !strings.Contains(err.Error(), "Unauthorized payment request Unknown domain") {
		t.Fatalf("from another domain: %v", err)
	}
}
