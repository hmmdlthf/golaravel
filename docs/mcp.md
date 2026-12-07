# AI Connector: MCP Server

`pkg/mcp` lets AI apps (Claude, ChatGPT, Gemini, Cursor, Claude Code) use
your app through the [Model Context Protocol](https://modelcontextprotocol.io).
One `Server` serves one connector URL. Your app says who is calling, what
they may do and whether the connector is on for them; modules add tools.

```go
import "github.com/golaravel/golaravel/pkg/mcp"

srv := mcp.NewServer(mcp.Options{
	Authenticate: bearerAuth, // *http.Request -> *mcp.Caller (required)
	Authorize: func(ctx context.Context, c *mcp.Caller, t *mcp.Tool) bool {
		return gate.Allows(c.User, t.Ability)
	},
	Enabled: func(ctx context.Context, c *mcp.Caller) error {
		if !plans.On(ctx, c.TenantID, "AI_CONNECTOR") {
			return errors.New("the AI connector is not in your plan")
		}
		return nil
	},
	Info: func(r *http.Request, c *mcp.Caller) mcp.ServerInfo {
		return mcp.ServerInfo{Name: "acme", Title: "Acme POS", Icons: []mcp.Icon{{Src: logoURL}}}
	},
	Audit: func(ctx context.Context, c *mcp.Caller, rec mcp.CallRecord) {
		activity.Log(ctx, c.User, "ai."+rec.Tool, mcp.SummarizeArgs(rec.Arguments, 80), rec.Outcome)
	},
})
srv.Register(products.MCP{}, reports.MCP{})
mcp.Mount(app, "/app/mcp", srv)
```

`Authenticate` usually comes from the connector's OAuth server
([below](#sign-in-oauth)).

## Tools

```go
mcp.Tool{
	Name:        "products_list",            // <area>_<verb>[_<object>]
	Group:       "Inventory",                 // for permission screens and areas; not sent to clients
	Title:       "List products",
	Description: "List products, newest first. Changes nothing.",
	Input: mcp.Object(map[string]mcp.Schema{
		"search": mcp.String("Name or SKU contains"),
		"limit":  mcp.Integer("At most 50"),
	}),
	Annotations: mcp.Annotations{ReadOnly: true},
	Ability:     "products.view",             // passed to Options.Authorize
	Handle: func(ctx context.Context, c *mcp.Caller, args mcp.Args) (mcp.Result, error) {
		limit, ok := args.Int64("limit")       // 10, 10.0 and "10" all work
		if !ok || limit > 50 {
			limit = 50
		}
		return mcp.JSON(list(ctx, c.TenantID, args.String("search"), limit)), nil
	},
}
```

- **Who sees a tool.** Read-only tools need the `read` scope, every other
  tool `write`. Then the tool's own `Allow`, then `Options.Authorize`.
  `tools/list` shows only tools the caller may call, and `tools/call`
  checks again, so a role or plan change applies on the next call.
  A refused call says why; `Options.Refusal(ctx, caller, tool)` can replace
  the default "you do not have permission" with what the user can change.
- **Results.** `mcp.Text(s)`, `mcp.JSON(v)` (compact JSON; also
  `structuredContent` when the tool has an `Output` schema) and
  `mcp.Error(msg, hints...)`. A returned Go error, a timeout
  (`ToolTimeout`, default 30s) and a panic all become `isError` results
  the model can read. Unknown tools and bad JSON are JSON-RPC errors.
- **Arguments.** `Args` getters accept what models send: `Int64`,
  `Float64`, `String`, `Bool`, `Strings`, `Time(name, loc)` (RFC 3339 or
  `YYYY-MM-DD` in the workspace's timezone) and `Decode(&struct)`. Missing
  `required` arguments are refused before the handler runs.
- **Resources** (`mcp.Resource`) are read-only documents (a contract, a
  brand) with the same scope and ability checks.
- **Providers.** A module implements `mcp.Provider` (`MCPTools`,
  `MCPResources`) or returns an `mcp.Set`.
- `mcp.CallerFrom(ctx)` returns the caller anywhere below a handler.

## Confirming tools that change data

| Level | What happens |
|---|---|
| `ConfirmNone` | Runs directly. Read-only tools get this. |
| `ConfirmByClient` | Runs directly; the AI app asks the user based on the annotations. The default for other tools. |
| `ConfirmInChat` | The AI app shows "Delete product 'Mug'? Yes / No" (form elicitation). The model cannot answer it. |
| `ConfirmInPanel` | The user approves in your app, signed in: through URL elicitation, or a link in the tool result after which the model calls again with the same arguments. |

```go
mcp.Options{
	Confirm: mcp.ConfirmPolicy{
		Default:     mcp.ConfirmByClient, // tools that change data
		Destructive: mcp.ConfirmInChat,   // tools annotated Destructive
		Fallback:    mcp.ConfirmInPanel,  // ConfirmInChat when the client has no elicitation
	},
	ApprovalURL: func(r *http.Request, c *mcp.Caller, a *mcp.Approval) string {
		return mcp.RequestOrigin(r) + "/app/ai-requests/" + a.ID
	},
}
mcp.Tool{Name: "payout_request", Confirm: mcp.ConfirmInPanel, Summary: func(a mcp.Args) string {
	return "Pay out " + a.String("amount") + " to your bank account"
}, ...}
```

- `Summary` is what the user is asked and what the approval page shows.
- An approval matches **the same caller** (connector, tenant, user, AI
  app), **the same tool and the exact same arguments**, runs **once** and
  expires after `ApprovalTTL` (10 minutes). Different arguments need a new
  approval; a rejection sticks until it expires.
- The panel's page lists `srv.Approvals().Pending(ctx, mcp.ApprovalFilter{UserID: id})`
  and calls `srv.Approve(ctx, id, userID)` or `srv.Reject`. Only the user
  the request came from can decide it.
- Waiting for the user is bounded by `ConfirmTimeout` (5 minutes), not by
  `ToolTimeout`.
- `MemoryApprovals` is the default store; several instances need a shared
  `ApprovalStore`.
- Handlers can ask their own questions with `mcp.Elicit(ctx, message, schema)`;
  it returns `ErrElicitationUnsupported` when the client cannot be asked.

## Transport

- Streamable HTTP, JSON-RPC 2.0, protocol revisions 2024-11-05 to
  2025-11-25. `POST` carries messages, `DELETE` ends a session, `GET`
  answers 405 (no server-initiated stream).
- Bodies may be gzip or deflate; `MaxRequestBytes` (8 MiB) caps them after
  decompression. Batches are answered as arrays. Every error carries the
  request's id when it can be read.
- Responses are plain JSON, unless the server must ask the client during a
  call: that response becomes an SSE stream (`text/event-stream`) with the
  question, keep-alives and the answer.
- `initialize` opens a session (`Mcp-Session-Id`, 24 hours idle). A
  session belongs to the caller who opened it; another caller's or an
  unknown id gets 404. Requests without a session still work, but such
  clients cannot be asked anything.
- With several app instances use `mcp.NewRedisSessions(redisClient, "mcp:")`:
  the client's answer may reach another instance than the one waiting.
- `notifications/cancelled` cancels the running call.
- One log line per request (method, tool, outcome, user, tenant, client,
  session, duration).
- An unauthenticated request gets `401` with
  `WWW-Authenticate: Bearer resource_metadata="<origin>/.well-known/oauth-protected-resource<path>"`
  (RFC 9728); change it with `Options.ResourceMetadataURL`.

## Sign-in (OAuth)

`pkg/mcp/oauth` is the OAuth 2.1 server AI apps use to connect: the user
adds the connector URL in the AI app, signs in on your page, allows access,
and the app gets a token bound to that URL.

```go
import "github.com/golaravel/golaravel/pkg/mcp/oauth"

store, _ := oauth.NewSQLStore(db, database.Postgres) // or oauth.NewMemoryStore()
_ = store.Migrate(ctx)                                 // mcp_clients, mcp_auth_codes, mcp_tokens

as := oauth.New(oauth.Options{
	Store:        store,
	ResourcePath: "/app/mcp", // tokens are bound to <origin>/app/mcp
	Base:         "/app",     // endpoints at /app/oauth/..., issuer <origin>/app
	Panel:        "app",
	SignIn: oauth.PasswordSignIn(oauth.PasswordSignInOptions{
		Secret:     appKey, // 32+ bytes, same on every instance
		Check:      checkPassword,
		TOTPSecret: userTOTPSecret, // "" when the user has no 2FA
	}),
	Brand:   func(r *http.Request) oauth.Brand { return oauth.Brand{Name: "Acme", LogoURL: logo, PrimaryColor: "#0f766e"} },
	Enabled: func(ctx context.Context, id *oauth.Identity) error { return planAllowsConnector(ctx, id.TenantID) },
	User:    loadActiveUser, // an error refuses calls (disabled user)
})
srv := mcp.NewServer(mcp.Options{Authenticate: as.Authenticate, ...})
oauth.MountConnector(app, as, srv) // on the root router
```

| Path | What |
|---|---|
| `GET /.well-known/oauth-protected-resource/app/mcp` | RFC 9728 metadata (the connector's 401 points here) |
| `GET /.well-known/oauth-authorization-server/app` | RFC 8414 metadata (also at `/app/.well-known/oauth-authorization-server`) |
| `POST /app/oauth/register` | dynamic client registration (RFC 7591) |
| `GET, POST /app/oauth/authorize` | sign-in, consent, code |
| `POST /app/oauth/token` | code (PKCE) and refresh exchanges |
| `POST /app/oauth/revoke` | revocation (RFC 7009) |

- **Sign-in.** `SignIn(w, r)` returns who is signed in, or renders a
  sign-in page (or redirects to one that comes back to `r`'s URL) and
  returns false. `PasswordSignIn` is ready: email and password, then a TOTP
  code with 2FA, throttled per IP and email, kept in a signed cookie for 15
  minutes only for connecting. A panel passes its own session instead.
- **Consent.** A branded page (replace it with `Options.Consent`) shows the
  app, the account and "see" or "see and change". It has a CSRF token
  (double-submit, `SameSite=Lax`), `X-Frame-Options: DENY`,
  `frame-ancestors 'none'` and `no-store`. `Enabled` errors are shown and
  nothing is granted.
- **Clients** are public (PKCE, no secret). Redirect URIs must be https or
  http on localhost and match exactly; registration is limited to
  `RegisterLimit` (20) per IP per hour.
- **Codes** are single use and live 5 minutes; a failed exchange still
  uses the code.
- **Tokens** are random (`mcpa_`, `mcpr_`, `mcps_` prefixes), stored as
  SHA-256 hashes and bound to `<origin><ResourcePath>`: a token for
  `/app/mcp` does not work on `/platform/mcp` or on another host. Access
  tokens live 1 hour; refresh tokens 60 days from their last use. Each
  refresh rotates both; presenting a replaced refresh token again revokes
  the whole connection.
- **Alias paths.** `AliasPaths: []string{"/mcp"}` serves the same connector at a short URL too (a host's
  main panel). Each alias gets its own protected resource metadata, `MountConnector` mounts the MCP server
  there, and the authorization server metadata is also served at the host root. A token is issued for the
  URL the AI app connected to (its `resource`) and works at every path of the connector.
- **Areas per connection.** `Options.Areas(r, identity)` returns the areas the user's AI could use (e.g.
  menu groups and modules, each with whether the AI may also change things there) and an optional notice. The
  consent page shows them as checkboxes, all ticked; the unticked ones are stored on the connection
  (`Token.AreasOff`, so areas added later are included) and reach tools as `oauth.AreasOff(caller)`. A
  Connected apps page changes them with `Server.SetAreasOff(ctx, tokenID, userID, areasOff)`; personal tokens
  take `StaticToken.AreasOff`. The app decides what an area covers.
- **Static tokens** for AI apps without OAuth (Cursor, Gemini CLI, Claude
  Code): `as.CreateStaticToken(ctx, oauth.StaticToken{Identity, Audience, Scopes, Label, ExpiresAt})`
  returns the secret once. No refresh.
- **Connected apps pages** list `as.Store().Tokens(ctx, oauth.TokenFilter{UserID: id, ActiveOnly: true})`
  and call `as.Revoke(ctx, tokenID, userID)` (admins: `Store().RevokeToken`).
- Run `as.Prune(ctx)` daily: expired codes, connections ended 30 days ago,
  clients unused for 30 days.
- `oauthtest.Run(t, store)` checks a custom `Store`.
