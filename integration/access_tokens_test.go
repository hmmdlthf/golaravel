package integration

import (
	"testing"

	"context"
	"github.com/golaravel/golaravel/pkg/auth/tokens"
	"github.com/golaravel/golaravel/pkg/auth/tokens/tokenstest"
)

func TestAccessTokensStore(t *testing.T) {
	for _, b := range sqlBackends(t) {
		t.Run(b.name, func(t *testing.T) {
			tokenstest.RunAccessTokens(t, func(t *testing.T) (tokens.Store, func() []string) {
				table := "it_access_tokens_" + suffix()
				dropTables(t, b.db, table)
				s, err := tokens.NewSQLStore(b.db, b.dialect, table)
				if err != nil {
					t.Fatal(err)
				}
				if err := s.Migrate(context.Background()); err != nil {
					t.Fatalf("migrate: %v", err)
				}
				return s, func() []string { return tokenstest.DumpTable(t, b.db, table) }
			})
		})
	}
}
