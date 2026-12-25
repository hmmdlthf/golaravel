// Package ledgertest checks a ledger.Store: run it against your own store
// implementation, or against the SQL store on each database you deploy to.
package ledgertest

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/ledger"
	"github.com/hmmdlthf/golaravel/pkg/privacy"
)

// Run checks store (empty, migrated) through a Ledger with tenancy on.
func Run(t *testing.T, store ledger.Store) {
	t.Helper()
	clock := time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)
	var mu sync.Mutex
	now := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		clock = clock.Add(time.Second)
		return clock
	}
	l := ledger.New(ledger.Options{Store: store, Tenancy: true, Now: now})
	ctx := ledger.ForPlatform(context.Background())

	cash, err := l.EnsureAccount(ctx, ledger.Account{Code: "cash", Type: ledger.Asset})
	if err != nil {
		t.Fatal(err)
	}
	again, err := l.EnsureAccount(ctx, ledger.Account{Code: "cash", Type: ledger.Asset})
	if err != nil || again.ID != cash.ID {
		t.Fatalf("EnsureAccount twice: %v %v", again, err)
	}
	sales, _ := l.EnsureAccount(ctx, ledger.Account{Code: "revenue:sales", Type: ledger.Revenue})
	wallet, _ := l.EnsureAccount(ctx, ledger.Account{Code: "partner:42:commission", Type: ledger.Liability, NoNegative: true, Currency: "USD"})
	expense, _ := l.EnsureAccount(ctx, ledger.Account{Code: "expense:commission", Type: ledger.Expense})

	t.Run("balanced postings and balances", func(t *testing.T) {
		if _, err := l.Post(ctx, ledger.Transaction{Key: "sale:1", Ref: "invoice:1", Description: "Sale",
			Entries: []ledger.Entry{ledger.Debit(cash.ID, 10000, "usd"), ledger.Credit(sales.ID, 10000, "USD")}}); err != nil {
			t.Fatal(err)
		}
		b, err := l.Balance(ctx, sales.ID, "USD")
		if err != nil || b.Normal != 10000 || b.Credits != 10000 || b.Net != -10000 {
			t.Fatalf("sales balance %+v %v", b, err)
		}
		if b, _ := l.Balance(ctx, cash.ID, "USD"); b.Normal != 10000 {
			t.Fatalf("cash balance %+v", b)
		}
	})

	t.Run("refuses unbalanced and malformed", func(t *testing.T) {
		_, err := l.Post(ctx, ledger.Transaction{Entries: []ledger.Entry{ledger.Debit(cash.ID, 100, "USD"), ledger.Credit(sales.ID, 90, "USD")}})
		if !errors.Is(err, ledger.ErrUnbalanced) {
			t.Fatalf("unbalanced: %v", err)
		}
		_, err = l.Post(ctx, ledger.Transaction{Entries: []ledger.Entry{ledger.Debit(cash.ID, 100, "USD"), ledger.Credit(sales.ID, 100, "EUR")}})
		if !errors.Is(err, ledger.ErrUnbalanced) {
			t.Fatalf("balanced only across currencies: %v", err)
		}
		_, err = l.Post(ctx, ledger.Transaction{Entries: []ledger.Entry{ledger.Debit(expense.ID, 100, "EUR"), ledger.Credit(wallet.ID, 100, "EUR")}})
		if !errors.Is(err, ledger.ErrInvalid) {
			t.Fatalf("currency of a USD account: %v", err)
		}
		_, err = l.Post(ctx, ledger.Transaction{Entries: []ledger.Entry{ledger.Debit(cash.ID, 100, "USD")}})
		if !errors.Is(err, ledger.ErrInvalid) {
			t.Fatalf("one entry: %v", err)
		}
	})

	t.Run("same key posts once", func(t *testing.T) {
		tx := ledger.Transaction{Key: "commission:inv_1", Entries: []ledger.Entry{ledger.Debit(expense.ID, 1500, "USD"), ledger.Credit(wallet.ID, 1500, "USD")}}
		first, err := l.Post(ctx, tx)
		if err != nil || first.Duplicate {
			t.Fatalf("first: %+v %v", first, err)
		}
		second, err := l.Post(ctx, tx)
		if err != nil || !second.Duplicate || second.ID != first.ID {
			t.Fatalf("replay: %+v %v", second, err)
		}
		tx.Entries = []ledger.Entry{ledger.Debit(expense.ID, 9, "USD"), ledger.Credit(wallet.ID, 9, "USD")}
		if _, err := l.Post(ctx, tx); !errors.Is(err, ledger.ErrKeyConflict) {
			t.Fatalf("same key, other entries: %v", err)
		}
		if b, _ := l.Balance(ctx, wallet.ID, "USD"); b.Normal != 1500 {
			t.Fatalf("wallet %+v", b)
		}
	})

	t.Run("concurrent replays post once", func(t *testing.T) {
		var wg sync.WaitGroup
		ids := make([]string, 8)
		errs := make([]error, 8)
		for i := range ids {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				tx, err := l.Post(ctx, ledger.Transaction{Key: "webhook:evt_9",
					Entries: []ledger.Entry{ledger.Debit(expense.ID, 500, "USD"), ledger.Credit(wallet.ID, 500, "USD")}})
				errs[i] = err
				if tx != nil {
					ids[i] = tx.ID
				}
			}(i)
		}
		wg.Wait()
		for i := range ids {
			if errs[i] != nil || ids[i] != ids[0] {
				t.Fatalf("replay %d: %s %v (first %s)", i, ids[i], errs[i], ids[0])
			}
		}
		if b, _ := l.Balance(ctx, wallet.ID, "USD"); b.Normal != 2000 {
			t.Fatalf("wallet after replays %+v", b)
		}
	})

	t.Run("never below zero", func(t *testing.T) {
		_, err := l.Post(ctx, ledger.Transaction{Key: "payout:too-much",
			Entries: []ledger.Entry{ledger.Debit(wallet.ID, 2001, "USD"), ledger.Credit(cash.ID, 2001, "USD")}})
		if !errors.Is(err, ledger.ErrInsufficientFunds) {
			t.Fatalf("overdraw: %v", err)
		}
		if _, err := l.TransactionByKey(ctx, "payout:too-much"); !errors.Is(err, ledger.ErrNotFound) {
			t.Fatalf("a refused posting was stored: %v", err)
		}
		// concurrent payouts of the whole balance: only one gets through
		var wg sync.WaitGroup
		var ok, refused int
		var mu sync.Mutex
		for i := 0; i < 6; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				_, err := l.Post(ctx, ledger.Transaction{Entries: []ledger.Entry{ledger.Debit(wallet.ID, 2000, "USD"), ledger.Credit(cash.ID, 2000, "USD")}})
				mu.Lock()
				defer mu.Unlock()
				switch {
				case err == nil:
					ok++
				case errors.Is(err, ledger.ErrInsufficientFunds):
					refused++
				default:
					t.Errorf("payout %d: %v", i, err)
				}
			}(i)
		}
		wg.Wait()
		if ok != 1 || refused != 5 {
			t.Fatalf("%d payouts went through, %d refused", ok, refused)
		}
		if b, _ := l.Balance(ctx, wallet.ID, "USD"); b.Normal != 0 {
			t.Fatalf("wallet %+v", b)
		}
	})

	t.Run("reverse", func(t *testing.T) {
		tx, err := l.Post(ctx, ledger.Transaction{Key: "sale:2", Ref: "invoice:2",
			Entries: []ledger.Entry{ledger.Debit(cash.ID, 700, "EUR"), ledger.Credit(sales.ID, 700, "EUR")}})
		if err != nil {
			t.Fatal(err)
		}
		r1, err := l.Reverse(ctx, tx.ID, "refund")
		if err != nil || r1.ReversalOf != tx.ID {
			t.Fatalf("reverse: %+v %v", r1, err)
		}
		r2, err := l.Reverse(ctx, tx.ID, "refund")
		if err != nil || r2.ID != r1.ID {
			t.Fatalf("reverse twice: %+v %v", r2, err)
		}
		if b, _ := l.Balance(ctx, sales.ID, "EUR"); b.Normal != 0 || b.Debits != 700 || b.Credits != 700 {
			t.Fatalf("after reversal %+v", b)
		}
		list, n, err := l.Transactions(ctx, ledger.TxQuery{Ref: "invoice:2"})
		if err != nil || n != 2 || len(list) != 2 || len(list[0].Entries) != 2 {
			t.Fatalf("by ref: %d %v", n, err)
		}
		if _, err := l.Post(ctx, ledger.Transaction{Key: "off:1", Description: "Rent 50% off",
			Entries: []ledger.Entry{ledger.Debit(cash.ID, 5, "EUR"), ledger.Credit(sales.ID, 5, "EUR")}}); err != nil {
			t.Fatal(err)
		}
		for search, want := range map[string]int{"rent 50%": 1, "50_ off": 0, "SALE:2": 1, "nothing like it": 0} {
			if _, n, err := l.Transactions(ctx, ledger.TxQuery{Search: search}); err != nil || n != want {
				t.Fatalf("search %q: %d, want %d (%v)", search, n, want, err)
			}
		}
	})

	t.Run("statement", func(t *testing.T) {
		acct, _ := l.EnsureAccount(ctx, ledger.Account{Code: "partner:7:commission", Type: ledger.Liability})
		day := func(d int) time.Time { return time.Date(2026, 3, d, 0, 0, 0, 0, time.UTC) }
		post := func(key string, at time.Time, amount int64) {
			t.Helper()
			e := []ledger.Entry{ledger.Debit(expense.ID, amount, "USD"), ledger.Credit(acct.ID, amount, "USD")}
			if amount < 0 {
				e = []ledger.Entry{ledger.Credit(expense.ID, -amount, "USD"), ledger.Debit(acct.ID, -amount, "USD")}
			}
			if _, err := l.Post(ctx, ledger.Transaction{Key: key, PostedAt: at, Entries: e}); err != nil {
				t.Fatal(err)
			}
		}
		post("feb", day(1).AddDate(0, -1, 0), 1000)
		post("mar-1", day(5), 300)
		post("clawback", day(20), -100) // a refund after the commission
		post("apr", day(1).AddDate(0, 1, 0), 50)
		if all, err := l.Statement(ctx, acct.ID, "USD", time.Time{}, time.Time{}); err != nil || all.Opening != 0 || all.Closing != 1250 {
			t.Fatalf("statement from the start: %+v %v", all, err)
		}
		st, err := l.Statement(ctx, acct.ID, "USD", day(1), day(1).AddDate(0, 1, 0))
		if err != nil {
			t.Fatal(err)
		}
		if st.Opening != 1000 || st.Closing != 1200 || len(st.Lines) != 2 || st.Lines[1].Amount != -100 || st.Lines[1].Balance != 1200 {
			t.Fatalf("statement %+v", st)
		}
		if b, _ := l.Balance(ctx, acct.ID, "USD", day(1)); b.Normal != 1000 {
			t.Fatalf("balance as of %+v", b)
		}
		accts, n, err := l.Accounts(ctx, ledger.AccountQuery{CodePrefix: "partner:"})
		if err != nil || n != 2 || len(accts) != 2 {
			t.Fatalf("accounts by prefix: %d %v", n, err)
		}
	})

	t.Run("tenants keep separate books", func(t *testing.T) {
		a, b := privacy.WithTenantID(context.Background(), "a"), privacy.WithTenantID(context.Background(), "b")
		aCash, err := l.EnsureAccount(a, ledger.Account{Code: "cash", Type: ledger.Asset})
		if err != nil || aCash.ID == cash.ID {
			t.Fatalf("tenant account: %v", err)
		}
		bSales, _ := l.EnsureAccount(b, ledger.Account{Code: "revenue:sales", Type: ledger.Revenue})
		aSales, _ := l.EnsureAccount(a, ledger.Account{Code: "revenue:sales", Type: ledger.Revenue})
		if _, err := l.Post(a, ledger.Transaction{Entries: []ledger.Entry{ledger.Debit(aCash.ID, 5, "USD"), ledger.Credit(bSales.ID, 5, "USD")}}); !errors.Is(err, ledger.ErrNotFound) {
			t.Fatalf("posted to another tenant's account: %v", err)
		}
		tx, err := l.Post(a, ledger.Transaction{Key: "sale:1", Entries: []ledger.Entry{ledger.Debit(aCash.ID, 5, "USD"), ledger.Credit(aSales.ID, 5, "USD")}})
		if err != nil || tx.Duplicate {
			t.Fatalf("same key in another tenant is new: %+v %v", tx, err)
		}
		if _, err := l.Transaction(b, tx.ID); !errors.Is(err, ledger.ErrNotFound) {
			t.Fatalf("b read a's transaction: %v", err)
		}
		if _, err := l.Balances(b, aCash.ID); !errors.Is(err, ledger.ErrNotFound) {
			t.Fatalf("b read a's balance: %v", err)
		}
		if _, err := l.Post(context.Background(), ledger.Transaction{}); !errors.Is(err, privacy.ErrTenantMissing) {
			t.Fatalf("no scope: %v", err)
		}
		all, _, err := l.Accounts(privacy.WithBypassTenancy(context.Background()), ledger.AccountQuery{CodePrefix: "cash"})
		if err != nil || len(all) != 2 {
			t.Fatalf("support view of every tenant: %d %v", len(all), err)
		}
	})

	t.Run("balances by account prefix", func(t *testing.T) {
		pl := ledger.ForTenant(context.Background(), "prefix-shop")
		other := ledger.ForTenant(context.Background(), "prefix-other")
		exp, _ := l.EnsureAccount(pl, ledger.Account{Code: "aff:expense", Type: ledger.Expense})
		var ids []string
		for _, n := range []string{"1", "2", "3"} {
			a, err := l.EnsureAccount(pl, ledger.Account{Code: "aff:" + n + ":payable", Type: ledger.Liability})
			if err != nil {
				t.Fatal(err)
			}
			ids = append(ids, a.ID)
		}
		if _, err := l.EnsureAccount(other, ledger.Account{Code: "aff:9:payable", Type: ledger.Liability}); err != nil {
			t.Fatal(err)
		}
		post := func(key string, acct string, amount int64, cur string) {
			if _, err := l.Post(pl, ledger.Transaction{Key: key, Entries: []ledger.Entry{ledger.Debit(exp.ID, amount, cur), ledger.Credit(acct, amount, cur)}}); err != nil {
				t.Fatal(err)
			}
		}
		post("p1", ids[0], 500, "USD")
		post("p2", ids[0], 250, "USD")
		post("p3", ids[0], 90, "EUR")
		post("p4", ids[1], 700, "USD")
		got, n, err := l.BalancesByPrefix(pl, ledger.AccountQuery{CodePrefix: "aff:", Type: ledger.Liability})
		if err != nil || n != 3 || len(got) != 3 {
			t.Fatalf("by prefix: %d %d %v", len(got), n, err)
		}
		if got[0].Account.Code != "aff:1:payable" || len(got[0].Balances) != 2 || got[0].Balances[0].Currency != "EUR" ||
			got[0].Balances[0].Normal != 90 || got[0].Balances[1].Normal != 750 {
			t.Fatalf("first account %+v", got[0])
		}
		if got[1].Balances[0].Normal != 700 || len(got[2].Balances) != 0 {
			t.Fatalf("others %+v %+v", got[1], got[2])
		}
		// paged, another tenant's accounts never show, and the count is the total
		page, n, err := l.BalancesByPrefix(pl, ledger.AccountQuery{CodePrefix: "aff:", Type: ledger.Liability, Limit: 1, Offset: 1})
		if err != nil || n != 3 || len(page) != 1 || page[0].Account.Code != "aff:2:payable" {
			t.Fatalf("page %+v %d %v", page, n, err)
		}
		if _, _, err := l.BalancesByPrefix(context.Background(), ledger.AccountQuery{CodePrefix: "aff:"}); !errors.Is(err, privacy.ErrTenantMissing) {
			t.Fatalf("no scope: %v", err)
		}
		// as of a time before everything: no balances
		early, _, _ := l.BalancesByPrefix(pl, ledger.AccountQuery{CodePrefix: "aff:1"}, time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC))
		if len(early) != 1 || len(early[0].Balances) != 0 {
			t.Fatalf("as of %+v", early)
		}
	})

}
