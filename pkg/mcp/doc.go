// Package mcp is GoLaravel's Model Context Protocol server: the transport,
// tool registry and confirmation rules behind an app's AI connector.
//
// One Server serves one connector URL. The app supplies hooks (who is
// calling, what they may do, whether the connector is on for them, how the
// server presents itself, where calls are audited) and modules contribute
// tools through Providers:
//
//	srv := mcp.NewServer(mcp.Options{
//		Authenticate: bearerAuth,          // *http.Request -> *mcp.Caller
//		Authorize:    func(ctx context.Context, c *mcp.Caller, t *mcp.Tool) bool { return can(c, t.Ability) },
//		Enabled:      planHasConnector,    // error = connector off, with the reason
//		Info:         brand,               // name, title, icons, instructions
//		Audit:        activityLog,
//		Confirm: mcp.ConfirmPolicy{Destructive: mcp.ConfirmInChat},
//		ApprovalURL:  approvalPage,        // for ConfirmInPanel
//	})
//	srv.Register(mcp.Set{Tools: []mcp.Tool{{
//		Name: "products_list", Description: "List products.",
//		Annotations: mcp.Annotations{ReadOnly: true}, Ability: "products.view",
//		Handle: func(ctx context.Context, c *mcp.Caller, args mcp.Args) (mcp.Result, error) {
//			return mcp.JSON(list(ctx, c, args.String("search"))), nil
//		},
//	}}})
//	mcp.Mount(app, "/app/mcp", srv)
//
// Transport: Streamable HTTP with JSON-RPC 2.0, protocol revisions
// 2024-11-05 to 2025-11-25. Bodies may be gzip or deflate and are capped;
// batches are answered as arrays; every error carries the request id.
// Answers are plain JSON unless the server must ask the client something
// during a call (elicitation): that response becomes an SSE stream. A
// session (Mcp-Session-Id) is created at initialize and belongs to the
// caller who opened it; keep sessions in Redis (NewRedisSessions) when the
// app runs on several instances.
//
// Tools: read-only tools need the "read" scope, all others "write";
// tools/list shows only what the caller may call and tools/call checks
// again. A handler's Go error, a timeout and a panic all become isError
// results the model can read; only protocol faults are JSON-RPC errors.
//
// Confirmation: ConfirmNone, ConfirmByClient (annotations only),
// ConfirmInChat (form elicitation) and ConfirmInPanel (approval in the
// app's panel through URL elicitation, or a link and a retry). An approval
// matches only the same caller, tool and arguments, and runs once.
package mcp
