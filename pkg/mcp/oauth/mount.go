package oauth

import (
	"context"
	"net/http"

	gcontext "github.com/golaravel/golaravel/pkg/context"
	"github.com/golaravel/golaravel/pkg/mcp"
	"github.com/golaravel/golaravel/pkg/router"
)

// Mount serves the authorization server and the connector's discovery on
// a GoLaravel router. Pass the root router (not a group with a prefix):
// the /.well-known paths live at the host root.
//
//	GET  /.well-known/oauth-protected-resource<ResourcePath> (and <alias> for each AliasPaths)
//	GET  /.well-known/oauth-authorization-server<Base>  (and <Base>/.well-known/oauth-authorization-server)
//	POST <Base>/oauth/register
//	GET  <Base>/oauth/authorize, POST <Base>/oauth/authorize
//	POST <Base>/oauth/token
//	POST <Base>/oauth/revoke
func Mount(r router.RouteRegistrar, s *Server) {
	h := func(fn http.HandlerFunc) gcontext.HandlerFunc {
		return func(c *gcontext.Context) error {
			req := c.Request.WithContext(context.WithValue(c.Request.Context(), ipKey{}, c.ClientIP()))
			fn(&c.Response, req)
			return nil
		}
	}
	r.GET(s.ProtectedResourcePath(), h(s.ServeProtectedResource))
	for _, a := range s.o.AliasPaths {
		r.GET(prmPathFor(a), h(s.ServeProtectedResource))
	}
	r.GET(s.AuthServerMetadataPath(), h(s.ServeAuthServerMetadata))
	if s.o.Base != "" {
		r.GET(s.o.Base+"/.well-known/oauth-authorization-server", h(s.ServeAuthServerMetadata))
		if len(s.o.AliasPaths) > 0 {
			// clients that look for the server at the host root
			r.GET("/.well-known/oauth-authorization-server", h(s.ServeAuthServerMetadata))
		}
	}
	r.POST(s.EndpointPath("register"), h(s.ServeRegister))
	r.GET(s.EndpointPath("authorize"), h(s.ServeAuthorize))
	r.POST(s.EndpointPath("authorize"), h(s.ServeAuthorize))
	r.POST(s.EndpointPath("token"), h(s.ServeToken))
	r.POST(s.EndpointPath("revoke"), h(s.ServeRevoke))
}

// MountConnector mounts both the connector (mcp.Mount at ResourcePath) and
// its authorization server, with srv authenticating through s. Build srv
// with Authenticate: s.Authenticate.
func MountConnector(r router.RouteRegistrar, s *Server, srv *mcp.Server) {
	Mount(r, s)
	mcp.Mount(r, s.o.ResourcePath, srv)
	for _, a := range s.o.AliasPaths {
		mcp.Mount(r, a, srv)
	}
}

// Handler serves everything Mount mounts as a plain http.Handler (tests,
// apps without the GoLaravel router).
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET "+s.ProtectedResourcePath(), s.ServeProtectedResource)
	for _, a := range s.o.AliasPaths {
		mux.HandleFunc("GET "+prmPathFor(a), s.ServeProtectedResource)
	}
	mux.HandleFunc("GET "+s.AuthServerMetadataPath(), s.ServeAuthServerMetadata)
	if s.o.Base != "" {
		mux.HandleFunc("GET "+s.o.Base+"/.well-known/oauth-authorization-server", s.ServeAuthServerMetadata)
	}
	mux.HandleFunc(s.EndpointPath("register"), s.ServeRegister)
	mux.HandleFunc(s.EndpointPath("authorize"), s.ServeAuthorize)
	mux.HandleFunc(s.EndpointPath("token"), s.ServeToken)
	mux.HandleFunc(s.EndpointPath("revoke"), s.ServeRevoke)
	return mux
}
