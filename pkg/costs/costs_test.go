package costs_test

import (
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"

	"github.com/hmmdlthf/golaravel/pkg/books"
	"github.com/hmmdlthf/golaravel/pkg/costs"
	"github.com/hmmdlthf/golaravel/pkg/database"
	"github.com/hmmdlthf/golaravel/pkg/ledger"
	"github.com/hmmdlthf/golaravel/pkg/taxes"
)

const org = "org1"

var ctx = context.Background()

type world struct {
	*costs.Costs
	t      *testing.T
	b      *books.Books
	now    time.Time
	broken bool // the books can't be written
}

// flaky is a ledger that can be down.
type flaky struct {
	ledger.Store
	w *world
}

func (f flaky) Post(ctx context.Context, tx *ledger.Transaction, check func(balance func(accountID, currency string) (int64, error)) error) error {
	if f.w.broken {
		return errors.New("the books are down")
	}
	return f.Store.Post(ctx, tx, check)
}

func newWorld(t *testing.T) *world {
	t.Helper()
	w := &world{t: t, now: time.Date(2026, 12, 27, 10, 0, 0, 0, time.UTC)}
	now := func() time.Time { return w.now }
	db, err := sql.Open("sqlite3", "file:"+filepath.Join(t.TempDir(), "c.db")+"?_busy_timeout=5000&_txlock=immediate")
	w.must(err)
	t.Cleanup(func() { _ = db.Close() })
	store, err := costs.NewSQLStore(db, database.SQLite, "own_")
	w.must(err)
	w.must(store.Migrate(ctx))
	w.b = books.New(books.Options{Chart: func(string) []books.Account { return books.WithAccounts(books.DefaultChart(), taxes.Accounts()...) },
		Ledger:   ledger.New(ledger.Options{Store: flaky{ledger.NewMemoryStore(), w}, Tenancy: true, Now: now}),
		Defaults: func(context.Context, string) books.Settings { return books.Settings{Base: "LKR"} }, Now: now})
	w.Costs, err = costs.New(costs.Options{Store: store, Books: w.b, Now: now, Currency: func(context.Context, string) (string, error) { return "LKR", nil }})
	w.must(err)
	return w
}

func (w *world) must(err error) {
	w.t.Helper()
	if err != nil {
		w.t.Fatal(err)
	}
}

func (w *world) field(err error, field string) {
	w.t.Helper()
	var f *costs.FieldError
	if !errors.As(err, &f) || f.Field != field {
		w.t.Fatalf("got %v, want a mistake on %s", err, field)
	}
}

// has checks all balances of the owner's books.
func (w *world) has(want map[string]int64) {
	w.t.Helper()
	list, _, err := w.b.Balances(books.ForTenant(ctx, org))
	w.must(err)
	for _, a := range list {
		if got := a.Balances["LKR"]; got != want[a.Code] {
			w.t.Errorf("%s %s: %d, want %d", a.Code, a.Name, got, want[a.Code])
		}
	}
}

func (w *world) save(c costs.Cost, p *costs.Payment) *costs.Cost {
	w.t.Helper()
	out, err := w.Save(ctx, org, c, p)
	w.must(err)
	return out
}

func TestPaidAtOnce(t *testing.T) {
	w := newWorld(t)
	c := w.save(costs.Cost{Supplier: "Dialog", For: "6400", Amount: 2500_00}, &costs.Payment{Money: books.Cash})
	if w.Status(c) != costs.Paid || c.Date != "2026-12-27" {
		t.Fatalf("%+v", c)
	}
	w.has(map[string]int64{"6400": 2500_00, books.Cash: -2500_00})

	// typed wrong: the payment follows the amount
	c.Amount, c.For = 250_00, "6500"
	c = w.save(*c, nil)
	if w.Status(c) != costs.Paid || c.PaidSum() != 250_00 {
		t.Fatalf("%+v", c)
	}
	w.has(map[string]int64{"6500": 250_00, books.Cash: -250_00})

	// and back to what it was at first
	c.Amount, c.For = 2500_00, "6400"
	c = w.save(*c, nil)
	w.has(map[string]int64{"6400": 2500_00, books.Cash: -2500_00})

	w.must(w.Delete(ctx, org, c.ID))
	w.has(nil)
	if _, err := w.Cost(ctx, org, c.ID); !errors.Is(err, costs.ErrNotFound) {
		t.Fatal(err)
	}
}

func TestBill(t *testing.T) {
	w := newWorld(t)
	s, err := w.SaveSupplier(ctx, org, costs.Supplier{Name: " Printer House ", For: "6800"})
	w.must(err)
	_, err = w.SaveSupplier(ctx, org, costs.Supplier{Name: "printer house"})
	w.field(err, "name")

	// typing the name finds the supplier
	c := w.save(costs.Cost{Supplier: "printer house", For: "6800", Amount: 118_000_00, Tax: 18_000_00, Date: "2026-12-20", Due: "2026-12-30", Number: "A-7"}, nil)
	if c.SupplierID != s.ID || c.Supplier != "Printer House" || w.Status(c) != costs.Owed {
		t.Fatalf("%+v", c)
	}
	w.has(map[string]int64{"6800": 100_000_00, books.TaxPaid: 18_000_00, books.Payable: 118_000_00})
	_, err = w.Save(ctx, org, costs.Cost{SupplierID: s.ID, For: "6800", Amount: 5, Number: "a-7"}, nil)
	w.field(err, "number")

	c, err = w.Pay(ctx, org, c.ID, costs.Payment{Amount: 40_000_00, Money: books.Bank})
	w.must(err)
	_, err = w.Pay(ctx, org, c.ID, costs.Payment{Amount: 80_000_00, Money: books.Bank})
	w.field(err, "amount")
	_, err = w.Pay(ctx, org, c.ID, costs.Payment{Money: books.Receivable})
	w.field(err, "money")
	low := *c
	low.Amount = 30_000_00
	_, err = w.Save(ctx, org, low, nil)
	w.field(err, "amount")

	w.now = w.now.AddDate(0, 0, 5)
	if w.Status(c) != costs.Late {
		t.Fatal(w.Status(c))
	}
	sum, err := w.Summary(ctx, org)
	w.must(err)
	if sum.Late != 78_000_00 || sum.LateBills != 1 || sum.Owed != 78_000_00 || sum.Soon != 0 || len(sum.Next) != 1 {
		t.Fatalf("%+v", sum)
	}
	c, err = w.Pay(ctx, org, c.ID, costs.Payment{Money: costs.OwnMoney})
	w.must(err)
	w.has(map[string]int64{"6800": 100_000_00, books.TaxPaid: 18_000_00, books.Bank: -40_000_00, books.OwnerIn: 78_000_00})
	if w.Status(c) != costs.Paid {
		t.Fatal(w.Status(c))
	}
	_, err = w.Pay(ctx, org, c.ID, costs.Payment{Money: books.Bank})
	w.field(err, "amount")
	c, err = w.UndoPayment(ctx, org, c.ID)
	w.must(err)
	if c.Left() != 78_000_00 {
		t.Fatal(c.Left())
	}
	w.has(map[string]int64{"6800": 100_000_00, books.TaxPaid: 18_000_00, books.Bank: -40_000_00, books.Payable: 78_000_00})

	// the supplier can go, the bill stays
	w.must(w.DeleteSupplier(ctx, org, s.ID))
	c.Note = "Call first"
	if c = w.save(*c, nil); c.Supplier != "Printer House" || c.SupplierID != "" {
		t.Fatalf("%+v", c)
	}
}

// Tax kept back from a photographer goes to the tax office, not to them.
func TestTaxKeptBack(t *testing.T) {
	w := newWorld(t)
	c := w.save(costs.Cost{Supplier: "Photographer", For: "6800", Amount: 150_000_00}, nil)
	for _, n := range []int64{-1, 150_000_00} {
		_, err := w.Pay(ctx, org, c.ID, costs.Payment{Money: books.Bank, Held: n})
		w.field(err, "held")
	}
	c, err := w.Pay(ctx, org, c.ID, costs.Payment{Money: books.Bank, Held: 7_500_00})
	w.must(err)
	if w.Status(c) != costs.Paid {
		t.Fatalf("%+v", c)
	}
	w.has(map[string]int64{"6800": 150_000_00, books.Bank: -142_500_00, taxes.KeptAccount: 7_500_00})
	_, err = w.UndoPayment(ctx, org, c.ID)
	w.must(err)
	w.has(map[string]int64{"6800": 150_000_00, books.Payable: 150_000_00})

	// the amount of one paid at once can't go below the tax
	c = w.save(costs.Cost{Supplier: "Photographer", For: "6800", Amount: 200_00}, &costs.Payment{Money: books.Cash, Held: 100_00})
	low := *c
	low.Amount = 100_00
	_, err = w.Save(ctx, org, low, nil)
	w.field(err, "amount")
}

func TestMistakes(t *testing.T) {
	w := newWorld(t)
	ok := costs.Cost{For: "6400", Amount: 100}
	for field, change := range map[string]func(*costs.Cost){
		"amount": func(c *costs.Cost) { c.Amount = 0 },
		"tax":    func(c *costs.Cost) { c.Tax = 100 },
		"for":    func(c *costs.Cost) { c.For = books.Sales },
		"date":   func(c *costs.Cost) { c.Date = "2026-12-28" },
		"due":    func(c *costs.Cost) { c.Due = "2026-12-01" },
	} {
		c := ok
		change(&c)
		_, err := w.Save(ctx, org, c, nil)
		w.field(err, field)
	}
	// an account the app writes by itself is not for hand
	c := ok
	c.For = books.BadDebts
	_, err := w.Save(ctx, org, c, nil)
	w.field(err, "for")
	if _, err := w.Costs.Costs(ctx, ""); !errors.Is(err, costs.ErrNotFound) {
		t.Fatal(err)
	}
	x := w.save(ok, nil)
	if _, err := w.Pay(ctx, "org2", x.ID, costs.Payment{Money: books.Bank}); !errors.Is(err, costs.ErrNotFound) {
		t.Fatal(err)
	}
}

func TestClaims(t *testing.T) {
	w := newWorld(t)
	nimal, saman := costs.Person{ID: "7", Name: "Nimal"}, costs.Person{ID: "8", Name: "Saman"}
	c, err := w.Claim(ctx, org, nimal, costs.Cost{For: "6500", Amount: 900_00, Supplier: "IOC"})
	w.must(err)
	w.has(nil)
	c.Amount = 950_00
	if _, err = w.Claim(ctx, org, saman, *c); !errors.Is(err, costs.ErrNotFound) {
		t.Fatal("changed someone else's claim", err)
	}
	if err = w.DeleteClaim(ctx, org, saman.ID, c.ID); !errors.Is(err, costs.ErrNotFound) {
		t.Fatal("deleted someone else's claim", err)
	}
	c, err = w.Claim(ctx, org, nimal, *c)
	w.must(err)
	_, err = w.Pay(ctx, org, c.ID, costs.Payment{Money: books.Cash})
	w.field(err, "amount")
	c, err = w.Approve(ctx, org, c.ID, "Kamal")
	w.must(err)
	w.has(map[string]int64{"6500": 950_00, books.Payable: 950_00})
	_, err = w.Claim(ctx, org, nimal, *c)
	w.field(err, "amount")
	_, err = w.Decline(ctx, org, c.ID, "Kamal", "No")
	w.field(err, "reason")
	c, err = w.Pay(ctx, org, c.ID, costs.Payment{Money: books.Cash})
	w.must(err)
	if c.To() != "Nimal" || w.Status(c) != costs.Paid {
		t.Fatalf("%+v", c)
	}
	w.has(map[string]int64{"6500": 950_00, books.Cash: -950_00})

	no, err := w.Claim(ctx, org, saman, costs.Cost{For: "6500", Amount: 5_00})
	w.must(err)
	_, err = w.Decline(ctx, org, no.ID, "Kamal", " ")
	w.field(err, "reason")
	no, err = w.Decline(ctx, org, no.ID, "Kamal", "Not for work")
	w.must(err)
	if w.Status(no) != costs.Declined {
		t.Fatal(w.Status(no))
	}
	mine, err := w.Claims(ctx, org, nimal.ID)
	w.must(err)
	if len(mine) != 1 || mine[0].ID != c.ID {
		t.Fatalf("%+v", mine)
	}
	w.has(map[string]int64{"6500": 950_00, books.Cash: -950_00})
}

func TestRepeats(t *testing.T) {
	w := newWorld(t)
	r, err := w.SaveRepeat(ctx, org, costs.Repeat{Supplier: "Landlord", For: "6400", Amount: 50_000_00, Months: 1, Days: 5, Next: "2026-12-31"})
	w.must(err)
	made, err := w.Run(ctx, org)
	w.must(err)
	if len(made) != 0 {
		t.Fatal("too early")
	}
	w.now = time.Date(2027, 3, 1, 1, 0, 0, 0, time.UTC)
	made, err = w.Run(ctx, org)
	w.must(err)
	var days []string
	for _, c := range made {
		days = append(days, c.Date+" "+c.Due)
	}
	if !slices.Equal(days, []string{"2026-12-31 2027-01-05", "2027-01-31 2027-02-05", "2027-02-28 2027-03-05"}) {
		t.Fatal(days)
	}
	if made, err = w.Run(ctx, org); err != nil || len(made) != 0 {
		t.Fatal(made, err)
	}
	w.has(map[string]int64{"6400": 150_000_00, books.Payable: 150_000_00})

	// what was missed while it was stopped isn't written
	_, err = w.StopRepeat(ctx, org, r.ID, true)
	w.must(err)
	w.now = time.Date(2027, 6, 10, 1, 0, 0, 0, time.UTC)
	r, err = w.StopRepeat(ctx, org, r.ID, false)
	w.must(err)
	if r.Next != "2027-06-30" || r.Made != 3 {
		t.Fatalf("%+v", r)
	}
	w.must(w.DeleteRepeat(ctx, org, r.ID))
	all, err := w.Costs.Costs(ctx, org)
	w.must(err)
	if len(all) != 3 {
		t.Fatal(len(all))
	}
}

func TestBooksCatchUp(t *testing.T) {
	w := newWorld(t)
	w.broken = true
	c := w.save(costs.Cost{For: "6400", Amount: 100_00}, nil)
	c.Amount = 70_00
	c = w.save(*c, nil)
	c, err := w.Pay(ctx, org, c.ID, costs.Payment{Money: books.Bank})
	w.must(err)
	w.has(nil)
	if _, err := w.Run(ctx, org); err == nil {
		t.Fatal("the books are down")
	}
	w.broken = false
	for range 2 {
		_, err = w.Run(ctx, org)
		w.must(err)
		w.has(map[string]int64{"6400": 70_00, books.Bank: -70_00})
	}

	// a closed month: the change is dated the first open day
	w.must(w.b.UpdateSettings(books.ForTenant(ctx, org), func(s *books.Settings) error { s.LockedThrough = "2026-12-26"; return nil }))
	c = w.save(costs.Cost{For: "6100", Amount: 30_00, Date: "2026-11-02"}, nil)
	list, _, err := w.b.Entries(books.ForTenant(ctx, org), books.JournalQuery{Ref: costs.Ref(c.ID)})
	w.must(err)
	if len(list) != 1 || list[0].Moved != "2026-11-02" || list[0].Date.Format("2006-01-02") != "2026-12-27" {
		t.Fatalf("%+v", list[0])
	}
}
