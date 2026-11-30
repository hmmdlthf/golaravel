package integration

import (
	"context"
	"testing"

	"github.com/golaravel/golaravel/pkg/ledger"
	"github.com/golaravel/golaravel/pkg/ledger/ledgertest"
)

func TestLedgerStore(t *testing.T) {
	for _, b := range sqlBackends(t) {
		t.Run(b.name, func(t *testing.T) {
			prefix := "itl" + suffix() + "_"
			t.Cleanup(func() {
				for _, tb := range []string{"ledger_entries", "ledger_transactions", "ledger_accounts"} {
					_, _ = b.db.Exec("DROP TABLE IF EXISTS " + prefix + tb)
				}
			})
			s, err := ledger.NewSQLStore(b.db, b.dialect, prefix)
			if err != nil {
				t.Fatal(err)
			}
			for i := 0; i < 2; i++ {
				if err := s.Migrate(context.Background()); err != nil {
					t.Fatalf("migrate %d: %v", i+1, err)
				}
			}
			ledgertest.Run(t, s)
		})
	}
}
