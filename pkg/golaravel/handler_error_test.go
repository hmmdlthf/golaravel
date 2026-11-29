package golaravel

import (
	"bytes"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	gcontext "github.com/golaravel/golaravel/pkg/context"
)

// captureLog points the default slog logger at a buffer for the test.
func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	prev := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(prev) })
	return &buf
}

func TestEngine_HandlerError_Returns500JSONAndLogs(t *testing.T) {
	logs := captureLog(t)
	app := New()
	app.GET("/boom", func(c *gcontext.Context) error {
		return errors.New("boom: secret sql detail")
	})

	w := httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/boom", nil))

	if w.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500 (body %q)", w.Code, w.Body.String())
	}
	if ct := w.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		t.Fatalf("Content-Type = %q, want JSON", ct)
	}
	if got := w.Body.String(); got != `{"error":"Internal Server Error"}`+"\n" {
		t.Fatalf("body = %q", got)
	}
	if strings.Contains(w.Body.String(), "secret") {
		t.Fatal("error detail leaked to the client")
	}
	if l := logs.String(); !strings.Contains(l, "boom: secret sql detail") || !strings.Contains(l, "/boom") {
		t.Fatalf("error not logged with path: %q", l)
	}
}

func TestEngine_HandlerError_AfterWriteKeepsResponse(t *testing.T) {
	logs := captureLog(t)
	app := New()
	app.GET("/partial", func(c *gcontext.Context) error {
		return c.AbortWithError(http.StatusForbidden, errors.New("nope"))
	})
	app.GET("/written", func(c *gcontext.Context) error {
		_ = c.JSON(http.StatusOK, map[string]string{"ok": "1"})
		return errors.New("late")
	})

	w := httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/partial", nil))
	if w.Code != http.StatusForbidden || w.Body.Len() != 0 {
		t.Fatalf("/partial: status %d body %q, want 403 and no body", w.Code, w.Body.String())
	}
	if strings.Contains(logs.String(), "level=ERROR") {
		t.Fatalf("an answered 403 was logged as an error: %q", logs.String())
	}

	w = httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/written", nil))
	if w.Code != http.StatusOK || w.Body.String() != `{"ok":"1"}`+"\n" {
		t.Fatalf("/written: status %d body %q", w.Code, w.Body.String())
	}
	if !strings.Contains(logs.String(), "level=ERROR") || !strings.Contains(logs.String(), "late") {
		t.Fatalf("error after a 2xx body not logged as an error: %q", logs.String())
	}
}

func TestEngine_HandlerError_FromMiddleware(t *testing.T) {
	captureLog(t)
	app := New()
	app.Use(func(c *gcontext.Context) error { return errors.New("mw failed") })
	app.GET("/x", func(c *gcontext.Context) error { return c.String(http.StatusOK, "x") })

	w := httptest.NewRecorder()
	app.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/x", nil))
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", w.Code)
	}
}
