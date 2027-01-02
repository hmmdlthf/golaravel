package paymenttest

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/payment"
)

func TestUnreachable(t *testing.T) {
	for status, down := range map[int]bool{400: false, 401: false, 403: false, 500: false, 502: true, 503: true, 504: true, 522: true} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
			_, _ = w.Write([]byte("Something went wrong"))
		}))
		if err := (payment.Call{Gateway: "x", URL: srv.URL}).Do(context.Background(), nil); err == nil || Unreachable(err) != down {
			t.Errorf("API status %d: %v, down %v", status, err, !down)
		}
		if err := SubmitForm(context.Background(), &payment.Action{URL: srv.URL}, "http://localhost"); err == nil || Unreachable(err) != down {
			t.Errorf("form status %d: %v, down %v", status, err, !down)
		}
		srv.Close()
		if err := (payment.Call{Gateway: "x", URL: srv.URL}).Do(context.Background(), nil); !Unreachable(err) {
			t.Errorf("closed server: %v", err)
		}
	}

	paused := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte("<!doctype html><title>Sandbox temporarily unavailable | PayHere</title>"))
	}))
	defer paused.Close()
	if err := (payment.Call{Gateway: "x", URL: paused.URL}).Do(context.Background(), nil); !Unreachable(err) {
		t.Errorf("paused API: %v", err)
	}
	if err := SubmitForm(context.Background(), &payment.Action{URL: paused.URL}, "http://localhost"); !Unreachable(err) {
		t.Errorf("paused checkout page: %v", err)
	}

	hang := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { <-hang }))
	defer srv.Close()
	defer close(hang)
	err := (payment.Call{Gateway: "x", URL: srv.URL, Client: &http.Client{Timeout: 50 * time.Millisecond}}).Do(context.Background(), nil)
	if !Unreachable(err) {
		t.Errorf("timeout: %v", err)
	}
}
