package integration

import (
	"context"
	"testing"

	"github.com/golaravel/golaravel/pkg/auth/tokens"
	"github.com/golaravel/golaravel/pkg/auth/tokens/tokenstest"
)

func TestTokenRevocationStore(t *testing.T) {
	for _, b := range sqlBackends(t) {
		t.Run(b.name, func(t *testing.T) {
			tokenstest.Run(t, func(t *testing.T) (tokens.RevocationStore, func(context.Context) error) {
				table := "it_revocations_" + suffix()
				dropTables(t, b.db, table)
				s, err := tokens.NewSQLRevocationStore(b.db, b.dialect, table)
				if err != nil {
					t.Fatal(err)
				}
				if err := s.Migrate(context.Background()); err != nil {
					t.Fatalf("migrate: %v", err)
				}
				return s, s.PruneExpired
			})
		})
	}
}
