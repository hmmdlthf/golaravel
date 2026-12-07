package oauth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"
	"time"
)

// Errors returned by stores.
var (
	ErrNotFound = errors.New("oauth: not found")
	ErrCodeUsed = errors.New("oauth: authorization code already used")
	ErrConflict = errors.New("oauth: token changed concurrently")
)

// StaticClientID is the client id of tokens created by hand (for AI apps
// without OAuth); they have no refresh token.
const StaticClientID = "static"

// Client is an AI app registered through dynamic client registration.
// Clients are public (PKCE, no secret).
type Client struct {
	ClientID     string
	ClientName   string
	RedirectURIs []string
	CreatedIP    string
	CreatedAt    time.Time
	LastUsedAt   time.Time
}

// AuthCode is an authorization code, stored by hash, used once.
type AuthCode struct {
	CodeHash      string
	ClientID      string
	Audience      string
	TenantID      string
	UserID        string
	Scopes        []string
	CodeChallenge string
	RedirectURI   string
	// AreasOff are the areas the user unticked on the consent page.
	AreasOff  []string
	ExpiresAt time.Time
	UsedAt    time.Time
}

// Token is one connection: an AI app's access (and refresh) token for one
// user, tenant and connector URL. Secrets are stored as SHA-256 hashes.
// Refreshing rotates the secrets but keeps the row (ID).
type Token struct {
	ID         string
	ClientID   string // StaticClientID for static tokens
	ClientName string // filled by stores from the client (or Label for static tokens)
	Audience   string
	Panel      string
	TenantID   string
	UserID     string
	Scopes     []string
	// AreasOff are the areas this connection may not use (unticked when
	// connecting or on a Connected apps page); nil = every area, so areas
	// added later are included.
	AreasOff         []string
	AccessHash       string
	AccessExpiresAt  time.Time // zero = never (static tokens only)
	RefreshHash      string    // "" for static tokens
	PrevRefreshHash  string    // the refresh token replaced last; presenting it again revokes the connection
	RefreshExpiresAt time.Time
	Label            string
	CreatedAt        time.Time
	LastUsedAt       time.Time
	LastIP           string
	RevokedAt        time.Time
}

// Static reports whether the token was created by hand.
func (t *Token) Static() bool { return t.ClientID == StaticClientID }

// Active reports whether the connection can still be used at now (its
// access token may have expired; a refresh renews it).
func (t *Token) Active(now time.Time) bool {
	if !t.RevokedAt.IsZero() {
		return false
	}
	if t.Static() {
		return t.AccessExpiresAt.IsZero() || now.Before(t.AccessExpiresAt)
	}
	return now.Before(t.RefreshExpiresAt)
}

// HasScope reports whether the token grants scope.
func (t *Token) HasScope(scope string) bool {
	for _, s := range t.Scopes {
		if s == scope {
			return true
		}
	}
	return false
}

// Rotation is the new secrets of a refreshed token.
type Rotation struct {
	AccessHash       string
	AccessExpiresAt  time.Time
	RefreshHash      string
	RefreshExpiresAt time.Time
	At               time.Time
}

// TokenFilter selects connections for a "Connected apps" page. Empty
// fields match anything.
type TokenFilter struct {
	UserID     string
	TenantID   string
	Audience   string
	ActiveOnly bool // not revoked and not expired at the time of the call
}

// Store keeps clients, authorization codes and tokens (tables mcp_clients,
// mcp_auth_codes, mcp_tokens in SQLStore). ConsumeCode and RotateToken must
// be atomic.
type Store interface {
	CreateClient(ctx context.Context, c *Client) error
	Client(ctx context.Context, clientID string) (*Client, error) // ErrNotFound
	TouchClient(ctx context.Context, clientID string, at time.Time) error

	CreateCode(ctx context.Context, c *AuthCode) error
	// ConsumeCode marks the code used and returns it; ErrNotFound when
	// unknown, ErrCodeUsed (with the code) when it was used before.
	ConsumeCode(ctx context.Context, codeHash string, at time.Time) (*AuthCode, error)

	CreateToken(ctx context.Context, t *Token) error
	Token(ctx context.Context, id string) (*Token, error)                 // ErrNotFound
	TokenByAccess(ctx context.Context, accessHash string) (*Token, error) // ErrNotFound
	// TokenByRefresh finds the token whose current refresh hash is h, or
	// whose previous one is h (reused = true).
	TokenByRefresh(ctx context.Context, h string) (t *Token, reused bool, err error)
	// RotateToken replaces the secrets if the refresh hash is still
	// oldRefreshHash and the token is not revoked (ErrConflict otherwise).
	RotateToken(ctx context.Context, id, oldRefreshHash string, r Rotation) error
	TouchToken(ctx context.Context, id string, at time.Time, ip string) error
	// SetAreasOff replaces the areas the connection may not use.
	SetAreasOff(ctx context.Context, id string, areasOff []string) error
	RevokeToken(ctx context.Context, id string, at time.Time) error
	Tokens(ctx context.Context, f TokenFilter) ([]*Token, error) // newest first

	// Prune deletes codes that expired, tokens that ended (revoked or
	// expired) before endedBefore, and clients unused since unusedBefore
	// that have no tokens left.
	Prune(ctx context.Context, now, endedBefore, unusedBefore time.Time) error
}

// Hash is the SHA-256 hex of a secret, as stored.
func Hash(secret string) string {
	sum := sha256.Sum256([]byte(secret))
	return hex.EncodeToString(sum[:])
}

func randomString(prefix string, n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return prefix + base64.RawURLEncoding.EncodeToString(b)
}

// Token prefixes, so a leaked secret is recognisable (and scanners can
// flag it).
const (
	accessPrefix  = "mcpa_"
	refreshPrefix = "mcpr_"
	staticPrefix  = "mcps_"
	clientPrefix  = "mcpc_"
	codePrefix    = "mcpk_"
)

func joinScopes(s []string) string { return strings.Join(s, " ") }
func splitScopes(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	return strings.Fields(s)
}
