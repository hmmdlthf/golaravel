package integration

import (
	"context"
	"testing"

	"github.com/golaravel/golaravel/pkg/requests"
	"github.com/golaravel/golaravel/pkg/requests/requeststest"
)

// TestRequestsSQLStore runs the request queue's store contract on every SQL
// backend. Each subtest gets its own set of tables.
func TestRequestsSQLStore(t *testing.T) {
	for _, b := range sqlBackends(t) {
		t.Run(b.name, func(t *testing.T) {
			requeststest.RunStoreContract(t, func(t *testing.T) requests.Store {
				ctx := context.Background()
				prefix := "itr" + suffix() + "_"
				t.Cleanup(func() {
					for _, tb := range []string{"request_jobs", "request_settings", "request_refusals", "request_decisions",
						"request_history", "request_sources", "request_items"} {
						_, _ = b.db.Exec("DROP TABLE IF EXISTS " + prefix + tb)
					}
				})
				st, err := requests.NewSQLStore(b.db, b.dialect, prefix)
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
