package auth_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/golaravel/golaravel/pkg/auth"
)

func patRoute(e *adapterEnv, path string, h func(*golaravelContext) error) {
	e.app.Router.POST(path, func(c *golaravelContext) error {
		c.Set(auth.ContextUserKey, &auth.SimpleUser{ID: "u1"})
		return c.Next()
	}, h)
}

func TestAdapterAccessTokenCallerGetsNoJWTFromConfirmOrDisable(t *testing.T) {
	e := newAdapterEnv(t, func(c *auth.WorkflowConfig) { c.PersonalTokens = fakePAT{} })
	patRoute(e, "/pat/enable", e.ctrl.TwoFactorEnable)
	patRoute(e, "/pat/confirm", e.ctrl.TwoFactorConfirm)
	patRoute(e, "/pat/disable", e.ctrl.TwoFactorDisable)
	init := decode(t, e.post("/pat/enable", "", ""))
	code, _ := auth.NewTOTPManager().GenerateCode(init["secret"].(string))
	rec := e.post("/pat/confirm", fmt.Sprintf(`{"secret":"x","code":%q}`, code), "")
	b := decode(t, rec)
	if rec.Code != http.StatusOK || b["token"] != nil || b["access_token_revoked"] != true {
		t.Fatalf("confirm: %d %v", rec.Code, b)
	}
	rec = e.post("/pat/disable", `{"password":"`+adapterPass+`"}`, "")
	b = decode(t, rec)
	if rec.Code != http.StatusOK || b["token"] != nil || b["access_token_revoked"] != true {
		t.Fatalf("disable: %d %v", rec.Code, b)
	}
}

func TestAdapterJWTAccessor(t *testing.T) {
	e := newAdapterEnv(t, nil)
	if e.ctrl.JWT() == nil {
		t.Fatal("JWT() is nil")
	}
	if _, err := e.ctrl.JWT().VerifyToken(e.token(t)); err != nil {
		t.Fatalf("accessor manager must verify the controller's tokens: %v", err)
	}
}

type errRevoker struct{ auth.Revoker }

func (errRevoker) RevokeClaims(context.Context, *auth.JWTClaims) error {
	return errors.New("store down")
}

func TestAdapterLogoutFailureIs500(t *testing.T) {
	e := newAdapterEnv(t, func(c *auth.WorkflowConfig) { c.Revoker = errRevoker{memRev()} })
	if rec := e.post("/auth/logout", "", e.token(t)); rec.Code != http.StatusInternalServerError {
		t.Fatalf("logout: %d", rec.Code)
	}
}
