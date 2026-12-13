package integration

import (
	"context"
	"testing"

	"github.com/golaravel/golaravel/pkg/guide"
	"github.com/golaravel/golaravel/pkg/guide/guidetest"
	"github.com/golaravel/golaravel/pkg/support"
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

// TestGuideOnSQL runs the chat-to-walk flow (a chat message, a walk, plans, a
// finished walk) with the walk store and the support store in SQL, on every
// SQL backend.
func TestGuideOnSQL(t *testing.T) {
	for _, b := range sqlBackends(t) {
		t.Run(b.name, func(t *testing.T) {
			ctx := context.Background()
			prefix := "ite" + suffix() + "_"
			t.Cleanup(func() {
				for _, tb := range []string{"guide_actions", "guide_walks", "guide_lock", "support_intakes", "support_recordings", "support_messages", "support_tickets"} {
					_, _ = b.db.Exec("DROP TABLE IF EXISTS " + prefix + tb)
				}
			})
			walks, err := guide.NewSQLStore(b.db, b.dialect, prefix)
			if err != nil {
				t.Fatal(err)
			}
			tickets, err := support.NewSQLStore(b.db, b.dialect, prefix)
			if err != nil {
				t.Fatal(err)
			}
			if err := walks.Migrate(ctx); err != nil {
				t.Fatal(err)
			}
			if err := tickets.Migrate(ctx); err != nil {
				t.Fatal(err)
			}
			guidetest.RunChatToWalk(t, walks, tickets)
		})
	}
}
