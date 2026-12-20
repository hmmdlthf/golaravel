package auth

import "context"

// Revoker decides whether a verified JWT has been revoked and records
// revocations. pkg/auth/tokens provides the store-backed implementation;
// the interface lives here so auth does not import tokens.
type Revoker interface {
	// Check reports whether the token is revoked. It is shaped for
	// JWTManager.RevokedUsingErr; an error means the token is rejected.
	Check(*JWTClaims) (bool, error)
	// RevokeClaims revokes one token (logout). Revoking an already revoked
	// or already expired token is not an error.
	RevokeClaims(ctx context.Context, c *JWTClaims) error
	// RevokeUser revokes every token issued to the user before now.
	RevokeUser(ctx context.Context, userID string) error
}
