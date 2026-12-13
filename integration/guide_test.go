package integration

import (
	"context"
	"testing"

	"github.com/golaravel/golaravel/pkg/guide"
	"github.com/golaravel/golaravel/pkg/guide/guidetest"
)

// TestGuideSQLStore runs the guide walk store's contract on every SQL
// backend. Each subtest gets its own set of tables.
func TestGuideSQLStore(t *testing.T) {
	for _, b := range sqlBackends(t) {
		t.Run(b.name, func(t *testing.T) {
			guidetest.RunStoreContract(t, func(t *testing.T) guide.Store {
				ctx := context.Background()
				prefix := "itg" + suffix() + "_"
				t.Cleanup(func() {
					for _, tb := range []string{"guide_actions", "guide_walks", "guide_lock"} {
						_, _ = b.db.Exec("DROP TABLE IF EXISTS " + prefix + tb)
					}
				})
				st, err := guide.NewSQLStore(b.db, b.dialect, prefix)
				if err != nil {
					t.Fatal(err)
				}
				for i := 0; i < 2; i++ {
					if err := st.Migrate(ctx); err != nil {
						t.Fatalf("migrate %d: %v", i+1, err)
					}
				}
				return st
			})
		})
	}
}
