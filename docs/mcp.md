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

## Tools

```go
mcp.Tool{
	Name:        "products_list",            // <area>_<verb>[_<object>]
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
