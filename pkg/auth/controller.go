package auth

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	gcontext "github.com/golaravel/golaravel/pkg/context"
	"github.com/golaravel/golaravel/pkg/router"
	"github.com/golaravel/golaravel/pkg/session"
	"github.com/golaravel/golaravel/pkg/validation"
)

// AuthenticatableUser extends Authenticatable with fields required for turnkey auth workflows.
type AuthenticatableUser interface {
	Authenticatable
	GetEmail() string
	GetPasswordHash() string
	IsTwoFactorEnabled() bool
	GetTwoFactorSecret() string
	GetRecoveryCodes() []string
	IsEmailVerified() bool
}

// SimpleWorkflowUser provides an in-memory/default implementation of AuthenticatableUser.
type SimpleWorkflowUser struct {
	ID               string
	Email            string
	PasswordHash     string
	TwoFactorEnabled bool
	TwoFactorSecret  string
	RecoveryCodes    []string
	EmailVerified    bool
}

func (u *SimpleWorkflowUser) GetAuthIdentifier() string  { return u.ID }
func (u *SimpleWorkflowUser) GetEmail() string           { return u.Email }
func (u *SimpleWorkflowUser) GetPasswordHash() string    { return u.PasswordHash }
func (u *SimpleWorkflowUser) IsTwoFactorEnabled() bool   { return u.TwoFactorEnabled }
func (u *SimpleWorkflowUser) GetTwoFactorSecret() string { return u.TwoFactorSecret }
func (u *SimpleWorkflowUser) GetRecoveryCodes() []string { return u.RecoveryCodes }
func (u *SimpleWorkflowUser) IsEmailVerified() bool      { return u.EmailVerified }

// WorkflowCallbacks defines user persistence hooks for Ent ORM or custom databases.
type WorkflowCallbacks struct {
	// FindByLogin finds a user by the login identifier the user typed
	// (an email by default, a name for panels). Optional: auth.Accounts
	// falls back to FindByEmail when it is nil. Accounts.Login uses it for
	// non-email logins; the JSON login route still requires an email.
	FindByLogin         func(ctx context.Context, identifier string) (AuthenticatableUser, error)
	FindByEmail         func(ctx context.Context, email string) (AuthenticatableUser, error)
	FindByID            func(ctx context.Context, id string) (AuthenticatableUser, error)
	CreateUser          func(ctx context.Context, email, passwordHash, name string) (AuthenticatableUser, error)
	UpdatePassword      func(ctx context.Context, id, newPasswordHash string) error
	EnableTwoFactor     func(ctx context.Context, id, secret string, recoveryCodes []string) error
	DisableTwoFactor    func(ctx context.Context, id string) error
	UpdateRecoveryCodes func(ctx context.Context, id string, remainingCodes []string) error
	MarkEmailVerified   func(ctx context.Context, id string) error
}

// WorkflowController manages pre-packaged authentication and 2FA endpoints.
//
// It is a thin HTTP adapter: it parses the request, calls auth.Accounts
// (which owns throttling, credential checks, two-factor, reset, verification
// and the revocation that follows a credential change) and maps Accounts'
// typed outcomes and errors to JSON and status codes. gofilament and other
// transports call the same Accounts through Accounts().
type WorkflowController struct {
	jwt      *JWTManager
	accounts *Accounts
	revoker  Revoker
	// personalTokens is true when Accounts revokes personal access tokens on
	// a credential change (WorkflowConfig.PersonalTokens set).
	personalTokens bool
	// passwordResets is the broker Accounts uses (same store); kept because
	// an existing test reads ctrl.passwordResets.
	passwordResets *PasswordResetBroker
}

// WorkflowConfig configures the turnkey WorkflowController.
type WorkflowConfig struct {
	SecretKey string
	AppName   string
	AppURL    string
	Callbacks WorkflowCallbacks
	// ResetTokens stores password reset tokens; default in memory (lost
	// on restart, per process). See CacheResetTokenStore.
	ResetTokens ResetTokenStore
	// Revoker, when set, makes tokens revocable: every verified token is
	// checked with Revoker.Check and Logout revokes the caller's token
	// (pkg/auth/tokens.Revocations is the store-backed implementation).
	// When nil, behaviour is exactly as before: JWTs stay stateless, a
	// token keeps working after logout and Logout only answers the message.
	Revoker Revoker
	// Throttle sets the limits of the guessing-prone routes. Default:
	// NewThrottle() (LoginAttempts, TwoFactorAttempts, ResetEmails). A limiter
	// store failure answers 503 (fail closed).
	Throttle *Throttle
	// PersonalTokens, when set, has its tokens revoked when a credential
	// changes (any store with this method, such as a pkg/auth/tokens.Store).
	PersonalTokens interface {
		RevokeAllForUser(ctx context.Context, userID string) error
	}
	// Sessions, when set, ends the user's server-side sessions when a
	// credential changes. Callers that sit behind a session guard then get a
	// new session (see ChangePassword).
	Sessions *session.Manager
}

// NewWorkflowController instantiates a turnkey authentication controller.
func NewWorkflowController(cfg WorkflowConfig) *WorkflowController {
	if cfg.AppName == "" {
		cfg.AppName = "GoLaravel"
	}
	if cfg.AppURL == "" {
		cfg.AppURL = "http://localhost:8080"
	}

	jwt := NewJWTManager(cfg.SecretKey, 24*time.Hour)
	if cfg.Revoker != nil {
		jwt.RevokedUsingErr(cfg.Revoker.Check)
	}

	accounts := NewAccounts(AccountsConfig{
		Callbacks:       cfg.Callbacks,
		JWT:             jwt,
		Throttle:        cfg.Throttle,
		Revoker:         cfg.Revoker,
		PersonalTokens:  cfg.PersonalTokens,
		Sessions:        cfg.Sessions,
		ResetTokens:     cfg.ResetTokens,
		AppName:         cfg.AppName,
		AppURL:          cfg.AppURL,
		ChallengeSecret: cfg.SecretKey,
	})
	return &WorkflowController{
		jwt:            jwt,
		accounts:       accounts,
		revoker:        cfg.Revoker,
		personalTokens: cfg.PersonalTokens != nil,
		passwordResets: accounts.passwordResets,
	}
}

// Accounts returns the service the controller delegates to, so other
// transports (HTML pages, CLI) can share its throttling and state.
func (ctrl *WorkflowController) Accounts() *Accounts { return ctrl.accounts }

// JWT returns the manager that issues and verifies the controller's tokens.
// Other guards that verify these tokens must use it, or a manager with the
// same secret on which RevokedUsingErr(revocations.Check) was called.
func (ctrl *WorkflowController) JWT() *JWTManager { return ctrl.jwt }

// RegisterRoutes registers the pre-packaged authentication workflow routes on a router group.
func (ctrl *WorkflowController) RegisterRoutes(r router.RouteRegistrar, prefix ...string) {
	p := "/auth"
	if len(prefix) > 0 && prefix[0] != "" {
		p = prefix[0]
	}

	group := r.Group(p)
	group.POST("/register", ctrl.Register)
	group.POST("/login", ctrl.Login)
	group.POST("/two-factor-challenge", ctrl.TwoFactorChallenge)
	group.POST("/forgot-password", ctrl.ForgotPassword)
	group.POST("/reset-password", ctrl.ResetPassword)
	group.GET("/verify-email", ctrl.VerifyEmail)

	// Protected routes (require JWT Bearer)
	authMiddleware := BearerGuard(ctrl.jwt)
	group.POST("/logout", authMiddleware, ctrl.Logout)
	group.POST("/change-password", authMiddleware, ctrl.ChangePassword)
	group.POST("/email/verification-notification", authMiddleware, ctrl.SendEmailVerification)
	group.POST("/two-factor/enable", authMiddleware, ctrl.TwoFactorEnable)
	group.POST("/two-factor/confirm", authMiddleware, ctrl.TwoFactorConfirm)
	group.POST("/two-factor/disable", authMiddleware, ctrl.TwoFactorDisable)
}

// --- Request DTOs ---

type RegisterRequest struct {
	Name     string `json:"name"`
	Email    string `json:"email"`
	Password string `json:"password"`
}

func (r *RegisterRequest) Validate(v *validation.Validator) {
	v.Required("name", r.Name).
		Required("email", r.Email).
		Email("email", r.Email).
		Required("password", r.Password).
		MinLength("password", r.Password, 8).
		// bcrypt only uses the first 72 bytes and refuses longer input.
		Rule("password", "The password may not be longer than 72 bytes.", len(r.Password) <= 72)
}

type LoginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

func (r *LoginRequest) Validate(v *validation.Validator) {
	v.Required("email", r.Email).
		Email("email", r.Email).
		Required("password", r.Password)
}

type TwoFactorChallengeRequest struct {
	TwoFactorToken string `json:"two_factor_token"`
	Code           string `json:"code"`
	RecoveryCode   string `json:"recovery_code"`
}

func (r *TwoFactorChallengeRequest) Validate(v *validation.Validator) {
	v.Required("two_factor_token", r.TwoFactorToken)
	if r.Code == "" && r.RecoveryCode == "" {
		v.Required("code", "") // Will report code is required
	}
}

type ForgotPasswordRequest struct {
	Email string `json:"email"`
}

func (r *ForgotPasswordRequest) Validate(v *validation.Validator) {
	v.Required("email", r.Email).Email("email", r.Email)
}

type ResetPasswordRequest struct {
	Email    string `json:"email"`
	Token    string `json:"token"`
	Password string `json:"password"`
}

func (r *ResetPasswordRequest) Validate(v *validation.Validator) {
	v.Required("email", r.Email).
		Email("email", r.Email).
		Required("token", r.Token).
		Required("password", r.Password).
		MinLength("password", r.Password, 8).
		// bcrypt only uses the first 72 bytes and refuses longer input.
		Rule("password", "The password may not be longer than 72 bytes.", len(r.Password) <= 72)
}

type TwoFactorConfirmRequest struct {
	Code   string `json:"code"`
	Secret string `json:"secret"`
}

func (r *TwoFactorConfirmRequest) Validate(v *validation.Validator) {
	v.Required("code", r.Code).
		Required("secret", r.Secret)
}

type ChangePasswordRequest struct {
	CurrentPassword string `json:"current_password"`
	Password        string `json:"password"`
}

func (r *ChangePasswordRequest) Validate(v *validation.Validator) {
	v.Required("current_password", r.CurrentPassword).
		Required("password", r.Password).
		MinLength("password", r.Password, 8).
		Rule("password", "The password may not be longer than 72 bytes.", len(r.Password) <= 72)
}

// --- Response helpers ---

func userBody(u AuthenticatableUser) map[string]any {
	return map[string]any{"id": u.GetAuthIdentifier(), "email": u.GetEmail()}
}

func validationBody(message string, field string, msgs ...string) map[string]any {
	return map[string]any{"message": message, "errors": map[string][]string{field: msgs}}
}

// common answers the errors every Accounts call can return the same way and
// reports whether it did. Throttled requests keep the controller's 429 body
// and Retry-After header; a failing limiter store fails closed with 503.
func (ctrl *WorkflowController) common(c *gcontext.Context, err error) (error, bool) {
	var te *ThrottledError
	switch {
	case errors.As(err, &te):
		secs := retrySeconds(te.RetryAfter)
		c.SetHeader("Retry-After", strconv.Itoa(secs))
		return c.JSON(http.StatusTooManyRequests, map[string]any{
			"error":       "Too Many Attempts",
			"message":     "Too many attempts. Please try again in " + strconv.Itoa(secs) + " seconds.",
			"retry_after": secs,
		}), true
	case errors.Is(err, ErrThrottleStore):
		slog.Error("auth: rate limit store unavailable; refusing the request", "error", err)
		return c.JSON(http.StatusServiceUnavailable, map[string]string{
			"error":   "Service Unavailable",
			"message": "The service is temporarily unable to process this request. Please try again shortly.",
		}), true
	case errors.Is(err, ErrLookupNotConfigured):
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "User lookup not configured"}), true
	case errors.Is(err, ErrChallengeNotConfigured):
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "Failed to issue 2FA challenge"}), true
	case errors.Is(err, ErrInvalidInput):
		var ie *InvalidInputError
		if errors.As(err, &ie) {
			return c.JSON(http.StatusUnprocessableEntity, validationBody("The given data was invalid.", ie.Field, ie.Message)), true
		}
		return c.JSON(http.StatusUnprocessableEntity, map[string]string{"message": "The given data was invalid."}), true
	case errors.Is(err, ErrRevocationFailed):
		return ctrl.revocationFailed(c, err, nil), true
	case errors.Is(err, ErrCallbackNotConfigured), errors.Is(err, ErrVerificationNotConfigured):
		slog.Error("auth: workflow is not fully configured", "error", err)
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "Internal error"}), true
	}
	return nil, false
}

// revocationFailed answers 500: the credential change WAS applied, but ending
// the user's older tokens or sessions failed, so the caller must not assume
// they are signed out elsewhere. extra is merged into the body.
func (ctrl *WorkflowController) revocationFailed(c *gcontext.Context, err error, extra map[string]any) error {
	slog.Error("auth: credential change applied but revoking older credentials failed", "error", err)
	body := map[string]any{
		"message": "Your change was saved, but older sign-ins could not be revoked. Please sign in again and try signing out other devices.",
	}
	for k, v := range extra {
		body[k] = v
	}
	return c.JSON(http.StatusInternalServerError, body)
}

func internalError(c *gcontext.Context, what string, err error) error {
	slog.Error("auth: "+what, "error", err)
	return c.JSON(http.StatusInternalServerError, map[string]string{"error": "Internal error"})
}

// isSessionCaller reports whether the request is authenticated by a server
// session (a session guard in front of the handler) rather than a bearer token.
func isSessionCaller(c *gcontext.Context) bool {
	return Claims(c) == nil && session.FromContext(c) != nil
}

// reissue gives the caller a fresh credential after Accounts ended all of
// the user's older ones (its documented contract: the caller's own included).
// Session callers get a new session; bearer callers get a new JWT, and their
// exact token is revoked too (the revocation cut is whole seconds, so a token
// minted in the same second would otherwise survive it). The returned token is
// empty for session callers.
func (ctrl *WorkflowController) reissue(c *gcontext.Context, userID string) (string, error) {
	if isSessionCaller(c) {
		u := User(c)
		if u == nil {
			return "", ErrUserNotFound
		}
		return "", Login(c, u)
	}
	if Claims(c) == nil {
		// An access-token caller: no JWT is minted for it (a token limited
		// to some abilities must not turn into a full login).
		return "", nil
	}
	if claims := Claims(c); claims != nil && ctrl.revoker != nil {
		if err := ctrl.revoker.RevokeClaims(c.Context(), claims); err != nil {
			return "", errors.Join(ErrRevocationFailed, err)
		}
	}
	return ctrl.jwt.GenerateToken(userID)
}

// --- Handlers ---

// Register handles user registration.
func (ctrl *WorkflowController) Register(c *gcontext.Context) error {
	var req RegisterRequest
	if !validation.ValidateAndRespond(c, &req) {
		return nil
	}

	res, err := ctrl.accounts.Register(c.Context(), req.Email, req.Password, req.Name)
	if err != nil {
		if errors.Is(err, ErrEmailTaken) {
			return c.JSON(http.StatusUnprocessableEntity, validationBody("The given data was invalid.", "email", "The email has already been taken."))
		}
		if e, ok := ctrl.common(c, err); ok {
			return e
		}
		slog.Error("auth: registration failed", "error", err)
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "Registration failed"})
	}
	return c.JSON(http.StatusCreated, map[string]any{
		"token": res.Token,
		"user":  userBody(res.User),
	})
}

// Login authenticates credentials, initiating a 2FA challenge if enabled.
func (ctrl *WorkflowController) Login(c *gcontext.Context) error {
	var req LoginRequest
	if !validation.ValidateAndRespond(c, &req) {
		return nil
	}

	res, err := ctrl.accounts.Login(c.Context(), req.Email, req.Password, c.ClientIP())
	if err != nil {
		if errors.Is(err, ErrInvalidCredentials) {
			return c.JSON(http.StatusUnauthorized, map[string]string{
				"error":   "Unauthorized",
				"message": "Invalid email or password",
			})
		}
		if e, ok := ctrl.common(c, err); ok {
			return e
		}
		slog.Error("auth: login failed", "error", err)
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "Failed to issue token"})
	}

	if res.Outcome == LoginTwoFactor {
		return c.JSON(http.StatusOK, map[string]any{
			"two_factor":       true,
			"two_factor_token": res.Challenge,
		})
	}
	return c.JSON(http.StatusOK, map[string]any{
		"two_factor": false,
		"token":      res.Token,
		"user":       userBody(res.User),
	})
}

// TwoFactorChallenge verifies a TOTP code or recovery code and issues the final JWT.
func (ctrl *WorkflowController) TwoFactorChallenge(c *gcontext.Context) error {
	var req TwoFactorChallengeRequest
	if !validation.ValidateAndRespond(c, &req) {
		return nil
	}

	code, field := req.Code, "code"
	if code == "" {
		code, field = req.RecoveryCode, "recovery_code"
	}
	res, err := ctrl.accounts.CompleteTwoFactor(c.Context(), req.TwoFactorToken, code, c.ClientIP())
	if err != nil {
		switch {
		case errors.Is(err, ErrInvalidChallenge):
			return c.JSON(http.StatusUnauthorized, map[string]string{
				"error":   "Unauthorized",
				"message": "Two-factor challenge token expired or invalid",
			})
		case errors.Is(err, ErrInvalidCode):
			if field == "recovery_code" {
				return c.JSON(http.StatusUnprocessableEntity, validationBody("The provided recovery code was invalid.", "recovery_code", "The recovery code was invalid or already used."))
			}
			return c.JSON(http.StatusUnprocessableEntity, validationBody("The provided two-factor authentication code was invalid.", "code", "The two-factor authentication code was invalid."))
		case errors.Is(err, ErrCallbackNotConfigured):
			return c.JSON(http.StatusInternalServerError, map[string]string{"error": "Recovery codes cannot be consumed (UpdateRecoveryCodes not configured)"})
		}
		if e, ok := ctrl.common(c, err); ok {
			return e
		}
		return internalError(c, "two-factor challenge failed", err)
	}
	return c.JSON(http.StatusOK, map[string]any{
		"token": res.Token,
		"user":  userBody(res.User),
	})
}

// TwoFactorEnable initiates 2FA setup by generating a secret, QR provisioning URI, and recovery codes.
//
// It answers 409 when two-factor authentication is already on: disable it
// (with a password or code) before starting a new setup.
func (ctrl *WorkflowController) TwoFactorEnable(c *gcontext.Context) error {
	user := User(c)
	if user == nil {
		return c.JSON(http.StatusUnauthorized, map[string]string{"error": "Unauthorized"})
	}

	secret, qrURI, plainCodes, err := ctrl.accounts.BeginTwoFactor(c.Context(), user.GetAuthIdentifier())
	if err != nil {
		switch {
		case errors.Is(err, ErrTwoFactorAlreadyEnabled):
			return c.JSON(http.StatusConflict, map[string]string{
				"error":   "Conflict",
				"message": "Two-factor authentication is already enabled. Disable it first (confirm with your password or a current code) to set it up again.",
			})
		case errors.Is(err, ErrUserNotFound):
			return c.JSON(http.StatusUnauthorized, map[string]string{"error": "Unauthorized"})
		}
		if e, ok := ctrl.common(c, err); ok {
			return e
		}
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "Failed to generate 2FA secret"})
	}

	return c.JSON(http.StatusOK, map[string]any{
		"secret":         secret,
		"qr_uri":         qrURI,
		"recovery_codes": plainCodes,
	})
}

// TwoFactorConfirm confirms the 2FA setup with a valid TOTP code and activates 2FA on the user account.
//
// The secret is the one TwoFactorEnable issued (kept by Accounts for 15
// minutes in this process); the "secret" request field is still required for
// compatibility but is not trusted. The recovery codes in the answer are the
// ones stored. Because Accounts ends the user's older tokens and sessions, the
// answer carries a fresh "token" (bearer callers); session callers get a new
// session.
func (ctrl *WorkflowController) TwoFactorConfirm(c *gcontext.Context) error {
	var req TwoFactorConfirmRequest
	if !validation.ValidateAndRespond(c, &req) {
		return nil
	}

	user := User(c)
	if user == nil {
		return c.JSON(http.StatusUnauthorized, map[string]string{"error": "Unauthorized"})
	}
	id := user.GetAuthIdentifier()

	codes, err := ctrl.accounts.ConfirmTwoFactorWithRecovery(c.Context(), id, req.Code)
	if err != nil {
		switch {
		case errors.Is(err, ErrInvalidCode):
			return c.JSON(http.StatusUnprocessableEntity, validationBody("The provided two-factor confirmation code was invalid.", "code", "The two-factor confirmation code was invalid."))
		case errors.Is(err, ErrNoPendingTwoFactor):
			return c.JSON(http.StatusUnprocessableEntity, validationBody("No two-factor setup is in progress. Start again with the enable step.", "code", "No two-factor setup is in progress."))
		case errors.Is(err, ErrRevocationFailed):
			// 2FA is on and these codes are the only copy: hand them over.
			return ctrl.revocationFailed(c, err, map[string]any{"recovery_codes": codes})
		}
		if e, ok := ctrl.common(c, err); ok {
			return e
		}
		return internalError(c, "two-factor confirm failed", err)
	}

	token, err := ctrl.reissue(c, id)
	if err != nil {
		if errors.Is(err, ErrRevocationFailed) {
			return ctrl.revocationFailed(c, err, map[string]any{"recovery_codes": codes})
		}
		return internalError(c, "reissue after two-factor confirm failed", err)
	}
	body := map[string]any{
		"message":        "Two-factor authentication confirmed and enabled.",
		"recovery_codes": codes,
	}
	ctrl.addFresh(c, body, token)
	return c.JSON(http.StatusOK, body)
}

// addFresh puts the reissued bearer token in body. A caller with neither a
// JWT nor a session used a personal access token: it gets no token, only
// "access_token_revoked": true, and must log in again.
func (ctrl *WorkflowController) addFresh(c *gcontext.Context, body map[string]any, token string) {
	if isSessionCaller(c) {
		return
	}
	if Claims(c) == nil {
		body["access_token_revoked"] = true
		return
	}
	body["token"] = token
}

// TwoFactorDisable turns off 2FA for the authenticated user.
//
// It requires the current password or a current 2FA code (recovery codes do
// not count), so a stolen access token alone cannot remove the second
// factor. The answer carries a fresh "token" (see TwoFactorConfirm).
func (ctrl *WorkflowController) TwoFactorDisable(c *gcontext.Context) error {
	user := User(c)
	if user == nil {
		return c.JSON(http.StatusUnauthorized, map[string]string{"error": "Unauthorized"})
	}
	var req struct {
		Password string `json:"password"`
		Code     string `json:"code"`
	}
	_ = c.BindJSON(&req)
	id := user.GetAuthIdentifier()

	if err := ctrl.accounts.DisableTwoFactor(c.Context(), id, req.Password, req.Code, c.ClientIP()); err != nil {
		switch {
		case errors.Is(err, ErrInvalidCode):
			return c.JSON(http.StatusUnprocessableEntity, validationBody("Confirm with your password or a current two-factor code.", "password", "The password or code is incorrect."))
		case errors.Is(err, ErrUserNotFound):
			return c.JSON(http.StatusUnauthorized, map[string]string{"error": "Unauthorized"})
		}
		if e, ok := ctrl.common(c, err); ok {
			return e
		}
		return internalError(c, "two-factor disable failed", err)
	}

	token, err := ctrl.reissue(c, id)
	if err != nil {
		if errors.Is(err, ErrRevocationFailed) {
			return ctrl.revocationFailed(c, err, nil)
		}
		return internalError(c, "reissue after two-factor disable failed", err)
	}
	body := map[string]any{"message": "Two-factor authentication disabled."}
	ctrl.addFresh(c, body, token)
	return c.JSON(http.StatusOK, body)
}

// ChangePassword replaces the signed-in user's password. The request carries
// "current_password" and "password". Every older token and session of the
// user is ended; the answer carries a fresh "token" (bearer callers), or the
// caller gets a new session (session callers). A caller that used a
// personal access token is told ("access_token_revoked") that it no longer works.
func (ctrl *WorkflowController) ChangePassword(c *gcontext.Context) error {
	var req ChangePasswordRequest
	if !validation.ValidateAndRespond(c, &req) {
		return nil
	}
	user := User(c)
	if user == nil {
		return c.JSON(http.StatusUnauthorized, map[string]string{"error": "Unauthorized"})
	}

	token, err := ctrl.accounts.ChangePassword(c.Context(), user.GetAuthIdentifier(), req.CurrentPassword, req.Password, Claims(c))
	if err != nil {
		switch {
		case errors.Is(err, ErrInvalidCredentials):
			return c.JSON(http.StatusUnprocessableEntity, validationBody("The provided password does not match your current password.", "current_password", "The password is incorrect."))
		case errors.Is(err, ErrUserNotFound):
			return c.JSON(http.StatusUnauthorized, map[string]string{"error": "Unauthorized"})
		}
		if e, ok := ctrl.common(c, err); ok {
			return e
		}
		return internalError(c, "change password failed", err)
	}

	body := map[string]any{"message": "Your password has been changed."}
	if isSessionCaller(c) {
		// Accounts ended the caller's session too: start a new one.
		if err := Login(c, user); err != nil {
			return internalError(c, "new session after password change failed", err)
		}
		return c.JSON(http.StatusOK, body)
	}
	ctrl.addFresh(c, body, token)
	return c.JSON(http.StatusOK, body)
}

// ForgotPassword generates a reset token and sends a reset email.
//
// Only addresses that belong to an account get mail; the answer is the same
// either way so the endpoint does not reveal who has one.
func (ctrl *WorkflowController) ForgotPassword(c *gcontext.Context) error {
	var req ForgotPasswordRequest
	if !validation.ValidateAndRespond(c, &req) {
		return nil
	}

	if err := ctrl.accounts.BeginPasswordReset(c.Context(), req.Email, c.ClientIP()); err != nil {
		if e, ok := ctrl.common(c, err); ok {
			return e
		}
		slog.Error("auth: password reset request failed", "error", err)
		return c.JSON(http.StatusInternalServerError, map[string]string{"error": "Failed to create reset token"})
	}
	return c.JSON(http.StatusOK, map[string]string{"message": "We have emailed your password reset link."})
}

// ResetPassword validates the token and updates the password.
//
// A wrong, used or expired token, an address with no account and a user that
// has gone are all the same 422 answer.
func (ctrl *WorkflowController) ResetPassword(c *gcontext.Context) error {
	var req ResetPasswordRequest
	if !validation.ValidateAndRespond(c, &req) {
		return nil
	}

	if err := ctrl.accounts.FinishPasswordReset(c.Context(), req.Email, req.Token, req.Password); err != nil {
		if errors.Is(err, ErrPasswordResetTokenInvalid) {
			return c.JSON(http.StatusUnprocessableEntity, validationBody("This password reset token is invalid.", "token", "This password reset token is invalid."))
		}
		if e, ok := ctrl.common(c, err); ok {
			return e
		}
		return internalError(c, "password reset failed", err)
	}
	return c.JSON(http.StatusOK, map[string]string{"message": "Your password has been reset."})
}

// SendEmailVerification dispatches a signed verification URL to the user.
func (ctrl *WorkflowController) SendEmailVerification(c *gcontext.Context) error {
	user := User(c)
	if user == nil {
		return c.JSON(http.StatusUnauthorized, map[string]string{"error": "Unauthorized"})
	}

	if err := ctrl.accounts.SendVerification(c.Context(), user.GetAuthIdentifier()); err != nil {
		if errors.Is(err, ErrUserNotFound) {
			return c.JSON(http.StatusNotFound, map[string]string{"error": "User not found"})
		}
		if e, ok := ctrl.common(c, err); ok {
			return e
		}
		return internalError(c, "sending the verification mail failed", err)
	}
	return c.JSON(http.StatusOK, map[string]string{
		"message": "A new verification link has been sent to your email address.",
	})
}

// VerifyEmail verifies the signed verification URL and marks the email as verified.
//
// Every link that does not prove itself (missing or extra parameters, unknown
// user, wrong signature, expired, address changed) is the same 403.
func (ctrl *WorkflowController) VerifyEmail(c *gcontext.Context) error {
	if err := ctrl.accounts.Verify(c.Context(), c.Request.URL.RawQuery); err != nil {
		if errors.Is(err, ErrEmailVerificationInvalid) {
			return c.JSON(http.StatusForbidden, map[string]string{"error": "Invalid or expired signature"})
		}
		if e, ok := ctrl.common(c, err); ok {
			return e
		}
		return internalError(c, "email verification failed", err)
	}
	return c.JSON(http.StatusOK, map[string]string{
		"message": "Email has been verified successfully.",
	})
}

// Logout invalidates the session or token.
func (ctrl *WorkflowController) Logout(c *gcontext.Context) error {
	if ctrl.revoker != nil {
		if err := ctrl.revoker.RevokeClaims(c.Request.Context(), Claims(c)); err != nil {
			slog.Error("auth: logout could not revoke the token", "error", err)
			return c.JSON(http.StatusInternalServerError, map[string]string{
				"message": "Could not log out; please try again.",
			})
		}
	}
	return c.JSON(http.StatusOK, map[string]string{
		"message": "Successfully logged out.",
	})
}
