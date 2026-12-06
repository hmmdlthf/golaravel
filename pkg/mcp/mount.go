package mcp

import (
	gcontext "github.com/golaravel/golaravel/pkg/context"
	"github.com/golaravel/golaravel/pkg/router"
)

// Mount serves srv at path on a GoLaravel router or group: POST for
// JSON-RPC messages, DELETE to end a session and GET (405, no stream).
//
//	srv := mcp.NewServer(mcp.Options{Authenticate: auth})
//	srv.Register(products.MCPProvider{})
//	mcp.Mount(app, "/app/mcp", srv)
func Mount(r router.RouteRegistrar, path string, srv *Server) {
	h := Handler(srv)
	r.POST(path, h)
	r.GET(path, h)
	r.DELETE(path, h)
}

// Handler adapts srv to a GoLaravel handler.
func Handler(srv *Server) gcontext.HandlerFunc {
	return func(c *gcontext.Context) error {
		srv.ServeHTTP(&c.Response, c.Request)
		return nil
	}
}
