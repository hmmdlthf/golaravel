package auth_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/golaravel/golaravel/pkg/auth"
	"github.com/golaravel/golaravel/pkg/auth/tokens"
	"github.com/golaravel/golaravel/pkg/golaravel"
)

// failingRevocationStore fails every revoke; checks pass.
type failingRevocationStore struct{ tokens.RevocationStore }

func (failingRevocationStore) RevokeToken(context.Context, string, time.Time) error {
	return errors.New("store down")
}

// logoutApp builds an app with the workflow routes and registers one user,
// returning the app and that user's bearer token.
func logoutApp(t *testing.T, revoker auth.Revoker) (*golaravel.Engine, string) {
	t.Helper()
	users := map[string]*auth.SimpleWorkflowUser{}
	ctrl := auth.NewWorkflowController(auth.WorkflowConfig{
		SecretKey: "workflow-secret-test-32-chars!!",
		Revoker:   revoker,
		Callbacks: auth.WorkflowCallbacks{
			FindByEmail: func(ctx context.Context, email string) (auth.AuthenticatableUser, error) {
				if u, ok := users[email]; ok {
					return u, nil
				}
				return nil, nil
			},
			CreateUser: func(ctx context.Context, email, hash, name string) (auth.AuthenticatableUser, error) {
				u := &auth.SimpleWorkflowUser{ID: fmt.Sprintf("usr_%d", len(users)+1), Email: email, PasswordHash: hash}
				users[email] = u
				return u, nil
			},
		},
	})
	app := golaravel.New()
	ctrl.RegisterRoutes(app.Router, "/auth")

	w := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/auth/register", bytes.NewReader([]byte(`{"name":"Jane","email":"jane@example.com","password":"securePassword123"}`)))
	req.Header.Set("Content-Type", "application/json")
	app.ServeHTTP(w, req)
	var resp map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	token, _ := resp["token"].(string)
	if w.Code != http.StatusCreated || token == "" {
		t.Fatalf("register: %d %s", w.Code, w.Body.String())
	}
	return app, token
}

// call hits a protected route with the bearer token.
func call(app *golaravel.Engine, token string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/auth/logout", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	app.ServeHTTP(w, req)
	return w
}

// probe uses a different protected route to see whether a token still passes the guard.
func probe(app *golaravel.Engine, token string) int {
	w := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/auth/two-factor/enable", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	app.ServeHTTP(w, req)
	return w.Code
}

func memRevoker() auth.Revoker {
	return tokens.NewRevocations(tokens.NewMemoryRevocationStore(), func(error) {})
}

func TestLogoutRevokesToken(t *testing.T) {
	app, token := logoutApp(t, memRevoker())
	if c := probe(app, token); c == http.StatusUnauthorized {
		t.Fatalf("token should work before logout, got %d", c)
	}
	w := call(app, token)
	if w.Code != http.StatusOK || !bytes.Contains(w.Body.Bytes(), []byte("Successfully logged out.")) {
		t.Fatalf("logout: %d %s", w.Code, w.Body.String())
	}
	if c := probe(app, token); c != http.StatusUnauthorized {
		t.Fatalf("revoked token must be 401, got %d", c)
	}
}

func TestLogoutWithoutRevokerAsToday(t *testing.T) {
	app, token := logoutApp(t, nil)
	w := call(app, token)
	if w.Code != http.StatusOK || !bytes.Contains(w.Body.Bytes(), []byte("Successfully logged out.")) {
		t.Fatalf("logout: %d %s", w.Code, w.Body.String())
	}
	if c := probe(app, token); c == http.StatusUnauthorized {
		t.Fatalf("without a revoker the token keeps working, got %d", c)
	}
}

func TestSecondLogoutIsNoop(t *testing.T) {
	app, token := logoutApp(t, memRevoker())
	if w := call(app, token); w.Code != http.StatusOK {
		t.Fatalf("first logout: %d", w.Code)
	}
	if w := call(app, token); w.Code != http.StatusUnauthorized {
		t.Fatalf("second logout must be 401 (revoked), got %d: %s", w.Code, w.Body.String())
	}
}

func TestLogoutRevokeErrorIs500(t *testing.T) {
	store := failingRevocationStore{tokens.NewMemoryRevocationStore()}
	app, token := logoutApp(t, tokens.NewRevocations(store, func(error) {}))
	w := call(app, token)
	if w.Code != http.StatusInternalServerError {
		t.Fatalf("want 500, got %d: %s", w.Code, w.Body.String())
	}
	var body map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || body["message"] == "" {
		t.Fatalf("want JSON message, got %s", w.Body.String())
	}
	if bytes.Contains(w.Body.Bytes(), []byte("Successfully")) {
		t.Fatal("must not report success")
	}
}
