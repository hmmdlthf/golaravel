package ledger_test

import (
	"context"
	"database/sql"
	"path/filepath"
	"testing"

	_ "github.com/mattn/go-sqlite3"

	"github.com/golaravel/golaravel/pkg/database"
	"github.com/golaravel/golaravel/pkg/ledger"
	"github.com/golaravel/golaravel/pkg/ledger/ledgertest"
)

func TestMemoryStore(t *testing.T) { ledgertest.Run(t, ledger.NewMemoryStore()) }

func TestSQLiteStore(t *testing.T) {
	db, err := sql.Open("sqlite3", "file:"+filepath.Join(t.TempDir(), "l.db")+"?_busy_timeout=5000&_txlock=immediate")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	s, err := ledger.NewSQLStore(db, database.SQLite)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := s.Migrate(context.Background()); err != nil {
			t.Fatalf("migrate %d: %v", i, err)
		}
	}
	ledgertest.Run(t, s)
}

// plainStore hides a store's bulk totals: BalancesByPrefix falls back to one
// query per account.
type plainStore struct{ ledger.Store }

func TestBalancesByPrefixFallback(t *testing.T) {
	ledgertest.Run(t, plainStore{ledger.NewMemoryStore()})
}

func TestTenancyReported(t *testing.T) {
	if !ledger.New(ledger.Options{Tenancy: true}).Tenancy() || ledger.New(ledger.Options{}).Tenancy() {
		t.Fatal("Tenancy() does not report Options.Tenancy")
	}
}
