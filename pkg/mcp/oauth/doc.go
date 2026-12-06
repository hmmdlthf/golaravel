// Package oauth is the OAuth 2.1 authorization server of a GoLaravel AI
// connector (pkg/mcp): how AI apps (Claude, ChatGPT, Gemini) get a token
// for one user at one connector URL.
//
//	auth := oauth.New(oauth.Options{
//		Store:        store,           // oauth.NewSQLStore(db, dialect) + Migrate, or NewMemoryStore
//		ResourcePath: "/app/mcp",      // the connector; tokens are bound to <origin>/app/mcp
//		Base:         "/app",          // endpoints at /app/oauth/...
//		Panel:        "app",
//		SignIn:       panelSignIn,     // or oauth.PasswordSignIn(...)
//		Brand:        brand,
//		Enabled:      planHasConnector,
//	})
//	srv := mcp.NewServer(mcp.Options{Authenticate: auth.Authenticate, ...})
//	oauth.MountConnector(app, auth, srv)
//
// It implements protected resource metadata (RFC 9728), authorization
// server metadata (RFC 8414), dynamic client registration (RFC 7591, public
// clients only, rate limited per IP), the authorization code flow with
// PKCE S256 only, refresh token rotation with reuse detection (a replaced
// refresh token presented again revokes the connection), and revocation
// (RFC 7009). Tokens are random, stored as SHA-256 hashes, and bound to the
// connector URL they were issued for. Static tokens (CreateStaticToken)
// serve AI apps without OAuth.
//
// The consent page has a CSRF token, cannot be framed and is never cached;
// redirect URIs must be https (or http on localhost) and match exactly.
// Authorization codes are single use and live 5 minutes; access tokens 1
// hour; refresh tokens 60 days from their last use.
package oauth
