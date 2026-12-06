package integration

import (
	"context"
	"testing"

	"github.com/golaravel/golaravel/pkg/mcp/oauth"
	"github.com/golaravel/golaravel/pkg/mcp/oauth/oauthtest"
)

func TestMCPOAuthStore(t *testing.T) {
	for _, b := range sqlBackends(t) {
		t.Run(b.name, func(t *testing.T) {
			prefix := "ito" + suffix() + "_"
			t.Cleanup(func() {
				for _, tb := range []string{"mcp_tokens", "mcp_auth_codes", "mcp_clients"} {
					_, _ = b.db.Exec("DROP TABLE IF EXISTS " + prefix + tb)
				}
			})
			s, err := oauth.NewSQLStore(b.db, b.dialect, prefix)
			if err != nil {
				t.Fatal(err)
			}
			for i := 0; i < 2; i++ {
				if err := s.Migrate(context.Background()); err != nil {
					t.Fatalf("migrate %d: %v", i+1, err)
				}
			}
			oauthtest.Run(t, s)
		})
	}
}
