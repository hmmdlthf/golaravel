package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"github.com/goccy/go-json"
)

var (
	ErrTokenExpired = errors.New("auth: token has expired")
	ErrTokenInvalid = errors.New("auth: token signature or format is invalid")
	// ErrEmptySecret is returned when the manager has no signing secret:
	// an empty HMAC key would let anyone mint valid tokens.
	ErrEmptySecret = errors.New("auth: JWT secret is empty")
	// ErrTokenRevoked is returned when the RevokedUsing check rejects a token.
	ErrTokenRevoked = errors.New("auth: token has been revoked")
)

// JWTHeader represents the header of a JWT.
type JWTHeader struct {
	Alg string `json:"alg"`
	Typ string `json:"typ"`
	Kid string `json:"kid,omitempty"`
}

// JWTClaims represents standard registered claims.
type JWTClaims struct {
	Sub    string         `json:"sub"`              // Subject (User ID)
	Exp    int64          `json:"exp"`              // Expiration time
	Iat    int64          `json:"iat"`              // Issued at
	Nbf    int64          `json:"nbf,omitempty"`    // Not before
	Iss    string         `json:"iss,omitempty"`    // Issuer
	Aud    string         `json:"aud,omitempty"`    // Audience
	Jti    string         `json:"jti,omitempty"`    // Unique token id (for revocation lists)
	Custom map[string]any `json:"custom,omitempty"` // Custom claims
}

// JWTManager handles signing and validating JWT bearer tokens.
type JWTManager struct {
	secret   []byte
	previous [][]byte
	ttl      time.Duration
	issuer   string
	audience string
	leeway   time.Duration
	revoked  func(claims *JWTClaims) bool
	revokedE func(claims *JWTClaims) (bool, error)

	// Key-based (RS256 / ES256 / EdDSA) managers; see jwt_keys.go.
	keyed     bool
	alg       string
	kid       string
	signer    func(message []byte) ([]byte, error)
	verifiers []jwtVerifier
}

// Issuer stamps iss on issued tokens and requires it on verified ones.
func (m *JWTManager) Issuer(iss string) *JWTManager {
	m.issuer = iss
	return m
}

// Audience stamps aud on issued tokens and requires it on verified ones, so
// a token minted for one service is not accepted by another sharing the key.
func (m *JWTManager) Audience(aud string) *JWTManager {
	m.audience = aud
	return m
}

// Leeway tolerates clock skew when checking exp and nbf.
func (m *JWTManager) Leeway(d time.Duration) *JWTManager {
	m.leeway = d
	return m
}

// RotateFrom keeps accepting tokens signed with older secrets while new
// tokens are signed with the current one. Drop the old secrets once their
// tokens have expired.
func (m *JWTManager) RotateFrom(oldSecrets ...string) *JWTManager {
	for _, s := range oldSecrets {
		if s != "" {
			m.previous = append(m.previous, []byte(s))
		}
	}
	return m
}

// RevokedUsing registers a check run on every verified token; returning true
// rejects the token with ErrTokenRevoked (for example after logout, a
// password change, or when the user's sessions are revoked).
func (m *JWTManager) RevokedUsing(fn func(claims *JWTClaims) bool) *JWTManager {
	m.revoked = fn
	return m
}

// RevokedUsingErr is RevokedUsing for checks that can fail (a database
// lookup). A check that returns true or an error rejects the token with
// ErrTokenRevoked, so a broken store fails closed; the check is responsible
// for reporting its own error. It runs in addition to RevokedUsing.
func (m *JWTManager) RevokedUsingErr(fn func(claims *JWTClaims) (bool, error)) *JWTManager {
	m.revokedE = fn
	return m
}

// NewJWTManager creates a new JWT manager with the given secret and token time-to-live.
func NewJWTManager(secret string, ttl time.Duration) *JWTManager {
	return &JWTManager{
		secret: []byte(secret),
		ttl:    ttl,
	}
}

// GenerateToken creates a signed JWT string for the given subject (user ID) and optional custom claims.
func (m *JWTManager) GenerateToken(sub string, custom ...map[string]any) (string, error) {
	header := JWTHeader{Alg: "HS256", Typ: "JWT"}
	switch {
	case m.keyed && m.signer == nil:
		return "", ErrNoSigningKey
	case m.keyed:
		header = JWTHeader{Alg: m.alg, Typ: "JWT", Kid: m.kid}
	case len(m.secret) == 0:
		return "", ErrEmptySecret
	}
	headerJSON, err := json.Marshal(header)
	if err != nil {
		return "", err
	}

	now := time.Now()
	jti := make([]byte, 16)
	if _, err := rand.Read(jti); err != nil {
		return "", err
	}
	claims := JWTClaims{
		Sub: sub,
		Iat: now.Unix(),
		Nbf: now.Unix(),
		Exp: now.Add(m.ttl).Unix(),
		Iss: m.issuer,
		Aud: m.audience,
		Jti: hex.EncodeToString(jti),
	}
	if len(custom) > 0 {
		claims.Custom = custom[0]
	}

	claimsJSON, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}

	part1 := base64.RawURLEncoding.EncodeToString(headerJSON)
	part2 := base64.RawURLEncoding.EncodeToString(claimsJSON)
	message := part1 + "." + part2

	var sig []byte
	if m.keyed {
		if sig, err = m.signer([]byte(message)); err != nil {
			return "", err
		}
	} else {
		sig = m.sign(message)
	}
	part3 := base64.RawURLEncoding.EncodeToString(sig)

	return message + "." + part3, nil
}

// VerifyToken validates a JWT and returns the parsed claims.
func (m *JWTManager) VerifyToken(tokenString string) (*JWTClaims, error) {
	if !m.keyed && len(m.secret) == 0 {
		return nil, ErrEmptySecret
	}
	parts := strings.Split(tokenString, ".")
	if len(parts) != 3 {
		return nil, ErrTokenInvalid
	}
	// The algorithm comes from the manager, never from the token: a secret
	// manager accepts only HS256, a key-based one only its keys' algorithms
	// (so "none", or HS256 with the public key as the secret, is refused).
	headerBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, ErrTokenInvalid
	}
	var header JWTHeader
	if err := json.Unmarshal(headerBytes, &header); err != nil {
		return nil, ErrTokenInvalid
	}

	message := parts[0] + "." + parts[1]
	actualSig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, ErrTokenInvalid
	}
	if !m.signatureValid(header, message, actualSig) {
		return nil, ErrTokenInvalid
	}

	claimsBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, ErrTokenInvalid
	}

	var claims JWTClaims
	if err := json.Unmarshal(claimsBytes, &claims); err != nil {
		return nil, ErrTokenInvalid
	}

	now := time.Now()
	leeway := int64(m.leeway / time.Second)
	if now.Unix() > claims.Exp+leeway {
		return nil, ErrTokenExpired
	}
	if claims.Nbf != 0 && now.Unix()+leeway < claims.Nbf {
		return nil, ErrTokenInvalid
	}
	if m.issuer != "" && claims.Iss != m.issuer {
		return nil, ErrTokenInvalid
	}
	if m.audience != "" && claims.Aud != m.audience {
		return nil, ErrTokenInvalid
	}
	if m.revoked != nil && m.revoked(&claims) {
		return nil, ErrTokenRevoked
	}
	if m.revokedE != nil {
		if rev, err := m.revokedE(&claims); rev || err != nil {
			return nil, ErrTokenRevoked
		}
	}

	return &claims, nil
}

// VerifySigned checks only a token's signature, with the manager's keys,
// and returns the decoded payload. It is for tokens from other issuers (an
// OpenID Connect ID token from Google or Apple) whose claims do not fit
// JWTClaims: the caller must check exp, iss and aud itself.
func (m *JWTManager) VerifySigned(tokenString string) ([]byte, error) {
	if !m.keyed && len(m.secret) == 0 {
		return nil, ErrEmptySecret
	}
	parts := strings.Split(tokenString, ".")
	if len(parts) != 3 {
		return nil, ErrTokenInvalid
	}
	headerBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, ErrTokenInvalid
	}
	var header JWTHeader
	if err := json.Unmarshal(headerBytes, &header); err != nil {
		return nil, ErrTokenInvalid
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, ErrTokenInvalid
	}
	if !m.signatureValid(header, parts[0]+"."+parts[1], sig) {
		return nil, ErrTokenInvalid
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, ErrTokenInvalid
	}
	return payload, nil
}

func (m *JWTManager) signatureValid(header JWTHeader, message string, sig []byte) bool {
	if !m.keyed {
		if header.Alg != "HS256" {
			return false
		}
		if hmac.Equal(signWith(m.secret, message), sig) {
			return true
		}
		for _, old := range m.previous {
			if hmac.Equal(signWith(old, message), sig) {
				return true
			}
		}
		return false
	}
	for _, v := range m.verifiers {
		if v.alg != header.Alg {
			continue
		}
		// A token naming a key id is only checked against that key.
		if header.Kid != "" && v.kid != "" && header.Kid != v.kid {
			continue
		}
		if v.verify([]byte(message), sig) {
			return true
		}
	}
	return false
}

func (m *JWTManager) sign(message string) []byte {
	return signWith(m.secret, message)
}

func signWith(secret []byte, message string) []byte {
	h := hmac.New(sha256.New, secret)
	h.Write([]byte(message))
	return h.Sum(nil)
}
