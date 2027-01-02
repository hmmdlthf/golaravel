package whatsapp

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/hmmdlthf/golaravel/pkg/notification"
)

func TestCloud(t *testing.T) {
	var got []map[string]any
	var answer func(w http.ResponseWriter, body map[string]any)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/123/messages" || r.Header.Get("Authorization") != "Bearer secret" {
			t.Errorf("request to %s with %q", r.URL.Path, r.Header.Get("Authorization"))
		}
		body := map[string]any{}
		_ = json.NewDecoder(r.Body).Decode(&body)
		got = append(got, body)
		if answer != nil {
			answer(w, body)
		}
	}))
	defer srv.Close()
	d := &Cloud{PhoneID: "123", Token: "secret", Endpoint: srv.URL}
	ctx := context.Background()

	if err := d.SendWhatsApp(ctx, &notification.WhatsAppMessage{To: "+94 77-123 4567", Template: "update", Language: "en", Params: []string{"Hello", "World"}}); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(got[0])
	want := `{"messaging_product":"whatsapp","recipient_type":"individual","template":{"components":[{"parameters":[{"text":"Hello","type":"text"},{"text":"World","type":"text"}],"type":"body"}],"language":{"code":"en"},"name":"update"},"to":"94771234567","type":"template"}`
	if string(raw) != want {
		t.Errorf("sent\n%s\nwant\n%s", raw, want)
	}

	// a template that isn't there in Arabic goes out in English
	got = nil
	answer = func(w http.ResponseWriter, body map[string]any) {
		if body["template"].(map[string]any)["language"].(map[string]any)["code"] == "ar" {
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"error":{"message":"Template does not exist","code":132001}}`)
		}
	}
	if err := d.SendWhatsApp(ctx, &notification.WhatsAppMessage{To: "94771234567", Template: "update", Language: "ar"}); err != nil || len(got) != 2 {
		t.Errorf("fallback language: %v, %d requests", err, len(got))
	}

	for _, c := range []struct {
		status    int
		body      string
		permanent bool
	}{
		{400, `{"error":{"message":"(#131026) Undeliverable","code":131026,"error_data":{"details":"Not on WhatsApp"}}}`, true},
		{400, `{"error":{"code":130429}}`, false}, {500, `oops`, false}, {429, ``, false},
	} {
		answer = func(w http.ResponseWriter, _ map[string]any) {
			w.WriteHeader(c.status)
			_, _ = io.WriteString(w, c.body)
		}
		var e *Error
		if err := d.SendWhatsApp(ctx, &notification.WhatsAppMessage{To: "1", Body: "x"}); !errors.As(err, &e) || e.Permanent() != c.permanent {
			t.Errorf("status %d %s: %v", c.status, c.body, err)
		}
	}
}
