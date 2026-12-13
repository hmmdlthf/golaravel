package integration

import (
	"context"
	"testing"

	"github.com/golaravel/golaravel/pkg/requests"
	"github.com/golaravel/golaravel/pkg/requests/requeststest"
	"github.com/golaravel/golaravel/pkg/support"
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

// TestRequestsQueueOnSQL runs the whole feature path, from the chat to done,
// with the support store and the request store in the same database.
func TestRequestsQueueOnSQL(t *testing.T) {
	for _, b := range sqlBackends(t) {
		t.Run(b.name, func(t *testing.T) {
			ctx := context.Background()
			sp, rp := "itq"+suffix()+"s_", "itq"+suffix()+"r_"
			t.Cleanup(func() {
				for _, tb := range []string{"support_intakes", "support_recordings", "support_messages", "support_tickets"} {
					_, _ = b.db.Exec("DROP TABLE IF EXISTS " + sp + tb)
				}
				for _, tb := range []string{"request_jobs", "request_settings", "request_refusals", "request_decisions",
					"request_history", "request_sources", "request_items"} {
					_, _ = b.db.Exec("DROP TABLE IF EXISTS " + rp + tb)
				}
			})
			chat, err := support.NewSQLStore(b.db, b.dialect, sp)
			if err != nil {
				t.Fatal(err)
			}
			if err := chat.Migrate(ctx); err != nil {
				t.Fatalf("migrate support: %v", err)
			}
			store, err := requests.NewSQLStore(b.db, b.dialect, rp)
			if err != nil {
				t.Fatal(err)
			}
			if err := store.Migrate(ctx); err != nil {
				t.Fatalf("migrate requests: %v", err)
			}
			requeststest.RunFeatureFromChatToDone(t, chat, store)
		})
	}
}
