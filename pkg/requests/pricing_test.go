package requests

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/golaravel/golaravel/pkg/support"
)

func TestParseQuote(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want Quote
		ok   bool
	}{
		{"/quote 500", Quote{Amount: 50000}, true},
		{"/quote 12.50", Quote{Amount: 1250}, true},
		{"/quote 12.5", Quote{Amount: 1250}, true},
		{"/quote 0", Quote{Free: true}, true},
		{"/quote 0.00", Quote{Free: true}, true},
		{"/quote free", Quote{Free: true}, true},
		{"/quote FREE", Quote{Free: true}, true},
		{"/quote 1000000000", Quote{Amount: 100000000000}, true},
		{"Thanks!\n/quote 500\nmore", Quote{Amount: 50000}, true},
		{"  /quote 500 \r\nmore", Quote{Amount: 50000}, true},
		{"/quote -5", Quote{}, false},
		{"/quote abc", Quote{}, false},
		{"/quote 1.999", Quote{}, false},
		{"/quote 5.", Quote{}, false},
		{"/quote .5", Quote{}, false},
		{"/quote 99999999999999", Quote{}, false},
		{"/quote 1000000000.01", Quote{}, false},
		{"/quote", Quote{}, false},
		{"/quote 5 0", Quote{}, false},
		{"/quoted 500", Quote{}, false},
		{"please /quote 500", Quote{}, false},
		{"", Quote{}, false},
	} {
		got, ok := ParseQuote(tc.in)
		if ok != tc.ok || got != tc.want {
			t.Errorf("ParseQuote(%q) = %+v, %v; want %+v, %v", tc.in, got, ok, tc.want, tc.ok)
		}
	}
}

// pricingFixture is a fixture with pricing on (currency EUR) and the ladder
// owner of t1, then super admin.
func pricingFixture(t *testing.T, tr Tracker) *fixture {
	t.Helper()
	f := newFixture(t, ladderOf(ownerT1, superAdmin), tr)
	f.q.cfg.Pricing = Pricing{Enabled: true, Currency: "EUR"}
	f.q.retryDelays = nil
	return f
}

// atDeveloper ingests a feature from t1 and approves it up to the developer.
func (f *fixture) atDeveloper(t *testing.T, id string) *Item {
	t.Helper()
	f.ingestKind(t, id, support.IntakeFeature)
	it := f.itemOf(t, id)
	ctx := context.Background()
	if err := f.q.Approve(ctx, ownerApprover(), it.ID); err != nil {
		t.Fatal(err)
	}
	if err := f.q.Approve(ctx, superApprover(), it.ID); err != nil {
		t.Fatal(err)
	}
	f.work(t)
	return f.itemOf(t, id)
}

// addRequester adds a second requester from tenant t2, behind the same item.
func (f *fixture) addRequester(t *testing.T, it *Item, id string) {
	t.Helper()
	f.addRequesterOn(t, it, id, "t2", []Stage{{Name: "owner", TenantID: "t2"}, superAdmin})
}

// addRequesterOn adds a requester of a tenant with the given ladder.
func (f *fixture) addRequesterOn(t *testing.T, it *Item, id, tenant string, ladder []Stage) {
	t.Helper()
	ctx := context.Background()
	err := f.svc.Store().CreateTicket(ctx, &support.Ticket{
		ID: "T-" + id, TenantID: tenant, UserKey: "user-T-" + id, Language: "en", CreatedAt: f.now, UpdatedAt: f.now,
	})
	if err != nil {
		t.Fatal(err)
	}
	err = f.store.Tx(ctx, func(tx Tx) error {
		return tx.InsertSource(ctx, &Source{
			ID: "SRC-" + id, ItemID: it.ID, IntakeID: id, TicketID: "T-" + id, TenantID: tenant, UserKey: "user-T-" + id,
			Language: "en", Ladder: ladder, CreatedAt: f.now,
		})
	})
	if err != nil {
		t.Fatal(err)
	}
}

func ownerT2Approver() *Approver {
	return &Approver{ID: "own2", Name: "Omar", Stage: "owner", TenantID: "t2"}
}

func (f *fixture) source(t *testing.T, itemID, srcID string) *Source {
	t.Helper()
	srcs, err := f.store.Sources(context.Background(), itemID)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range srcs {
		if s.ID == srcID || (srcID == "" && s.TenantID == "t1") {
			return s
		}
	}
	t.Fatalf("no source %q", srcID)
	return nil
}

func requester(id, tenant string) *support.Identity {
	return &support.Identity{UserKey: "user-T-" + id, TenantID: tenant}
}

func noticeCount(f *fixture, t *testing.T, id, sub string) int {
	t.Helper()
	n := 0
	for _, m := range f.notices(t, id) {
		if strings.Contains(m, sub) {
			n++
		}
	}
	return n
}

func TestPricingOffHidesEverything(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, ladderOf(ownerT1, superAdmin), nil)
	f.ingestKind(t, "a", support.IntakeFeature)
	it := f.itemOf(t, "a")
	checks := map[string]error{
		"SetQuote":        f.q.SetQuote(ctx, dev, it.ID, 500, false),
		"DecidePrice":     f.q.DecidePrice(ctx, superApprover(), it.ID, "pay", 0),
		"RequesterAnswer": f.q.RequesterAnswer(ctx, requester("a", "t1"), it.ID, true),
	}
	_, checks["AwaitingPrice"] = f.q.AwaitingPrice(ctx, superApprover())
	_, checks["PriceFor"] = f.q.PriceFor(ctx, superApprover(), it.ID)
	for name, err := range checks {
		if !errors.Is(err, ErrPricingOff) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestBugsAreNeverPriced(t *testing.T) {
	ctx := context.Background()
	f := pricingFixture(t, nil)
	f.ingestKind(t, "b", support.IntakeBug)
	bug := f.itemOf(t, "b")
	if err := f.q.SetQuote(ctx, dev, bug.ID, 500, false); !errors.Is(err, ErrInvalid) {
		t.Errorf("SetQuote on a bug: %v", err)
	}
	if err := f.q.SetQuote(ctx, dev, bug.ID, 0, true); !errors.Is(err, ErrInvalid) {
		t.Errorf("free SetQuote on a bug: %v", err)
	}
	if err := f.q.DecidePrice(ctx, superApprover(), bug.ID, "pay", 0); !errors.Is(err, ErrNotFound) {
		t.Errorf("DecidePrice on a bug: %v", err)
	}
	if _, err := f.q.PriceFor(ctx, superApprover(), bug.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("PriceFor on a bug: %v", err)
	}
	if err := f.q.DecidePrice(ctx, &Approver{ID: "x", Stage: "stranger"}, bug.ID, "pay", 0); !errors.Is(err, ErrNotFound) {
		t.Errorf("a stranger learns nothing about a bug: %v", err)
	}
	if got := f.itemOf(t, "b"); got.State != StateWithDeveloper || got.Quote != nil {
		t.Fatalf("bug = %+v", got)
	}
}

func TestSetQuoteRules(t *testing.T) {
	ctx := context.Background()
	f := pricingFixture(t, nil)
	it := f.atDeveloper(t, "a")
	if err := f.q.SetQuote(ctx, ownerApprover(), it.ID, 500, false); !errors.Is(err, ErrNotFound) {
		t.Errorf("non-developer: %v", err)
	}
	if err := f.q.SetQuote(ctx, nil, it.ID, 500, false); !errors.Is(err, ErrNotFound) {
		t.Errorf("nil approver: %v", err)
	}
	for _, amount := range []int64{0, -1, maxMinorUnits + 1} {
		if err := f.q.SetQuote(ctx, dev, it.ID, amount, false); !errors.Is(err, ErrInvalid) {
			t.Errorf("amount %d: %v", amount, err)
		}
	}
	if err := f.q.SetQuote(ctx, dev, "REQ-nope", 500, false); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown item: %v", err)
	}
	pend := f.ingestAndKeepPending(t, "p")
	if err := f.q.SetQuote(ctx, dev, pend.ID, 500, false); !errors.Is(err, ErrNotFound) {
		t.Errorf("pending item: %v", err)
	}
	if err := f.q.SetQuote(ctx, dev, it.ID, 50000, false); err != nil {
		t.Fatal(err)
	}
	got := f.itemOf(t, "a")
	if got.State != StateQuoted || got.Quote == nil || *got.Quote != 50000 {
		t.Fatalf("item = %+v", got)
	}
	h := f.history(t, it.ID)
	if last := h[len(h)-1]; last.From != StateWithDeveloper || last.To != StateQuoted || last.By != "dev" {
		t.Errorf("history = %+v", last)
	}
}

func (f *fixture) ingestAndKeepPending(t *testing.T, id string) *Item {
	t.Helper()
	f.ingestKind(t, id, support.IntakeFeature)
	return f.itemOf(t, id)
}

func TestSetQuoteWithTrackerIsRefused(t *testing.T) {
	f := pricingFixture(t, NewFakeTracker())
	it := f.atDeveloper(t, "a")
	if err := f.q.SetQuote(context.Background(), dev, it.ID, 500, false); !errors.Is(err, ErrTrackerDecides) {
		t.Fatalf("err = %v", err)
	}
}

func TestFloorPerLevel(t *testing.T) {
	ctx := context.Background()
	f := pricingFixture(t, nil)
	it := f.atDeveloper(t, "a")
	if err := f.q.SetQuote(ctx, dev, it.ID, 50000, false); err != nil {
		t.Fatal(err)
	}
	// The top stage waits; the owner has to wait for it.
	if err := f.q.DecidePrice(ctx, ownerApprover(), it.ID, "pass", 60000); !errors.Is(err, ErrNotFound) {
		t.Fatalf("owner before super admin: %v", err)
	}
	if above, err := f.q.PriceFor(ctx, superApprover(), it.ID); err != nil || above != 50000 {
		t.Fatalf("PriceFor super admin = %d, %v", above, err)
	}
	if err := f.q.DecidePrice(ctx, superApprover(), it.ID, "pass", 49999); !errors.Is(err, ErrBelowFloor) {
		t.Fatalf("below the quote: %v", err)
	}
	if err := f.q.DecidePrice(ctx, superApprover(), it.ID, "pass", 0); !errors.Is(err, ErrInvalid) {
		t.Fatalf("zero price: %v", err)
	}
	if err := f.q.DecidePrice(ctx, superApprover(), it.ID, "maybe", 60000); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad choice: %v", err)
	}
	if err := f.q.DecidePrice(ctx, superApprover(), it.ID, "pass", 60000); err != nil {
		t.Fatal(err)
	}
	if above, err := f.q.PriceFor(ctx, ownerApprover(), it.ID); err != nil || above != 60000 {
		t.Fatalf("PriceFor owner = %d, %v", above, err)
	}
	if err := f.q.DecidePrice(ctx, ownerApprover(), it.ID, "pass", 55000); !errors.Is(err, ErrBelowFloor) {
		t.Fatalf("below the floor: %v", err)
	}
	if err := f.q.DecidePrice(ctx, ownerApprover(), it.ID, "pass", 60000); err != nil {
		t.Fatal(err)
	}
	src := f.source(t, it.ID, "")
	if src.Offer == nil || *src.Offer != 60000 {
		t.Fatalf("offer = %v", src.Offer)
	}
	f.work(t)
	if n := noticeCount(f, t, "a", "600.00 EUR"); n != 1 {
		t.Fatalf("notices: %q", f.notices(t, "a"))
	}
	if got := f.itemOf(t, "a"); got.State != StateQuoted {
		t.Fatalf("state = %s", got.State)
	}
	h := f.history(t, it.ID)
	var reasons []string
	for _, x := range h {
		if x.From == StateQuoted && x.To == StateQuoted {
			reasons = append(reasons, x.By+":"+x.Stage.Name+":"+x.Reason)
		}
	}
	if got := strings.Join(reasons, ","); got != "sup:super_admin:pass 60000,own:owner:pass 60000" {
		t.Errorf("decision history = %s", got)
	}
}

func TestStagePays(t *testing.T) {
	ctx := context.Background()
	tr := NewFakeTracker()
	f := pricingFixture(t, tr)
	it := f.atDeveloper(t, "a")
	if it.IssueNumber != 1 {
		t.Fatalf("issue = %d", it.IssueNumber)
	}
	tr.Set(1, func(is *Issue) { is.Quote = &Quote{Amount: 50000, CommentID: 9} })
	if err := f.q.SyncIssue(ctx, 1); err != nil {
		t.Fatal(err)
	}
	if got := f.itemOf(t, "a"); got.State != StateQuoted {
		t.Fatalf("state = %s", got.State)
	}
	if err := f.q.DecidePrice(ctx, superApprover(), it.ID, "pass", 50000); err != nil {
		t.Fatal(err)
	}
	if err := f.q.DecidePrice(ctx, ownerApprover(), it.ID, "pay", 0); err != nil {
		t.Fatal(err)
	}
	got := f.itemOf(t, "a")
	if got.State != StateAgreed || got.Quote == nil || *got.Quote != 50000 {
		t.Fatalf("item = %+v", got)
	}
	if src := f.source(t, it.ID, ""); src.Payer != "owner" || src.Offer != nil {
		t.Fatalf("source = %+v", src)
	}
	f.work(t)
	if n := noticeCount(f, t, "a", "is paid for"); n != 1 {
		t.Fatalf("notices: %q", f.notices(t, "a"))
	}
	for _, m := range f.notices(t, "a") {
		if strings.Contains(m, "500.00") || strings.Contains(m, "EUR") {
			t.Errorf("paid_for names an amount: %q", m)
		}
	}
	is, _ := tr.Get(ctx, 1)
	if !hasLabel(is, "agreed") {
		t.Fatalf("labels = %v", is.Labels)
	}
	if n := tr.Count("label"); n != 1 {
		t.Errorf("label calls = %d", n)
	}
}

func hasLabel(is *Issue, l string) bool {
	for _, x := range is.Labels {
		if x == l {
			return true
		}
	}
	return false
}

// quotedAt gets an item quoted at amount with the owner of t1 and super admin
// having passed it on unchanged.
func (f *fixture) passedToRequester(t *testing.T, it *Item, amount int64) {
	t.Helper()
	ctx := context.Background()
	if err := f.q.SetQuote(ctx, dev, it.ID, amount, false); err != nil {
		t.Fatal(err)
	}
	if err := f.q.DecidePrice(ctx, superApprover(), it.ID, "pass", amount); err != nil {
		t.Fatal(err)
	}
	if err := f.q.DecidePrice(ctx, ownerApprover(), it.ID, "pass", amount); err != nil {
		t.Fatal(err)
	}
}

func TestRequesterAccepts(t *testing.T) {
	ctx := context.Background()
	f := pricingFixture(t, nil)
	it := f.atDeveloper(t, "a")
	f.passedToRequester(t, it, 50000)
	if err := f.q.RequesterAnswer(ctx, requester("a", "t1"), it.ID, true); err != nil {
		t.Fatal(err)
	}
	if got := f.itemOf(t, "a"); got.State != StateAgreed {
		t.Fatalf("state = %s", got.State)
	}
	if src := f.source(t, it.ID, ""); src.Payer != "requester" {
		t.Fatalf("payer = %q", src.Payer)
	}
	if err := f.q.RequesterAnswer(ctx, requester("a", "t1"), it.ID, false); !errors.Is(err, ErrConflict) {
		t.Fatalf("second answer: %v", err)
	}
	h := f.history(t, it.ID)
	if last := h[len(h)-1]; last.To != StateAgreed {
		t.Errorf("last history = %+v", last)
	}
	if prev := h[len(h)-2]; prev.By != "requester" || prev.Reason != "accept" || prev.From != StateQuoted || prev.To != StateQuoted {
		t.Errorf("answer history = %+v", prev)
	}
	f.work(t)
	if n := noticeCount(f, t, "a", "is paid for"); n != 0 {
		t.Errorf("a requester who pays is told it is paid for: %q", f.notices(t, "a"))
	}
}

func TestRequesterDeclinesOneBranch(t *testing.T) {
	ctx := context.Background()
	f := pricingFixture(t, nil)
	it := f.atDeveloper(t, "a")
	f.addRequester(t, it, "b")
	if err := f.q.SetQuote(ctx, dev, it.ID, 50000, false); err != nil {
		t.Fatal(err)
	}
	// Super admin is shared and passes; t1's owner passes, t2's owner declines.
	if err := f.q.DecidePrice(ctx, superApprover(), it.ID, "pass", 50000); err != nil {
		t.Fatal(err)
	}
	if err := f.q.DecidePrice(ctx, ownerT2Approver(), it.ID, "decline", 0); err != nil {
		t.Fatal(err)
	}
	if got := f.itemOf(t, "a"); got.State != StateQuoted {
		t.Fatalf("state = %s", got.State)
	}
	if err := f.q.DecidePrice(ctx, ownerApprover(), it.ID, "pass", 50000); err != nil {
		t.Fatal(err)
	}
	if err := f.q.RequesterAnswer(ctx, requester("a", "t1"), it.ID, true); err != nil {
		t.Fatal(err)
	}
	if got := f.itemOf(t, "a"); got.State != StateAgreed {
		t.Fatalf("state = %s", got.State)
	}
	if s := f.source(t, it.ID, "SRC-b"); !s.Dropped {
		t.Fatalf("b not dropped: %+v", s)
	}
	f.work(t)
	if n := noticeCount(f, t, "b", "no longer includes you"); n != 1 {
		t.Errorf("b notices: %q", f.notices(t, "b"))
	}
	if n := noticeCount(f, t, "a", "no longer includes you"); n != 0 {
		t.Errorf("a was told it was dropped: %q", f.notices(t, "a"))
	}
}

func TestAllDecline(t *testing.T) {
	ctx := context.Background()
	tr := NewFakeTracker()
	f := pricingFixture(t, tr)
	it := f.atDeveloper(t, "a")
	f.addRequester(t, it, "b")
	tr.Set(1, func(is *Issue) { is.Quote = &Quote{Amount: 50000, CommentID: 3} })
	if err := f.q.SyncIssue(ctx, 1); err != nil {
		t.Fatal(err)
	}
	if err := f.q.DecidePrice(ctx, superApprover(), it.ID, "pass", 50000); err != nil {
		t.Fatal(err)
	}
	if err := f.q.DecidePrice(ctx, ownerApprover(), it.ID, "pass", 50000); err != nil {
		t.Fatal(err)
	}
	if err := f.q.DecidePrice(ctx, ownerT2Approver(), it.ID, "pass", 50000); err != nil {
		t.Fatal(err)
	}
	if err := f.q.RequesterAnswer(ctx, requester("a", "t1"), it.ID, false); err != nil {
		t.Fatal(err)
	}
	if got := f.itemOf(t, "a"); got.State != StateQuoted {
		t.Fatalf("state = %s", got.State)
	}
	if err := f.q.RequesterAnswer(ctx, requester("b", "t2"), it.ID, false); err != nil {
		t.Fatal(err)
	}
	got := f.itemOf(t, "a")
	if got.State != StateRejected || got.RejectedBy != StageDeveloper || got.RejectReason != "Every requester declined the price." {
		t.Fatalf("item = %+v", got)
	}
	f.work(t)
	for _, id := range []string{"a", "b"} {
		if n := noticeCount(f, t, id, "no longer includes you"); n != 1 {
			t.Errorf("%s notices: %q", id, f.notices(t, id))
		}
		if n := noticeCount(f, t, id, "was declined"); n != 0 {
			t.Errorf("%s got a rejected notice too: %q", id, f.notices(t, id))
		}
	}
	comments := tr.Comments(1)
	if len(comments) != 1 || !strings.Contains(comments[0], "declined") {
		t.Fatalf("comments = %q", comments)
	}
}

func TestSharedStageDecidesOnce(t *testing.T) {
	ctx := context.Background()
	f := pricingFixture(t, nil)
	it := f.atDeveloper(t, "a")
	f.addRequester(t, it, "b")
	if err := f.q.SetQuote(ctx, dev, it.ID, 50000, false); err != nil {
		t.Fatal(err)
	}
	if err := f.q.DecidePrice(ctx, superApprover(), it.ID, "pass", 70000); err != nil {
		t.Fatal(err)
	}
	if err := f.q.DecidePrice(ctx, superApprover(), it.ID, "pass", 80000); !errors.Is(err, ErrConflict) {
		t.Fatalf("second decision: %v", err)
	}
	if err := f.q.DecidePrice(ctx, superApprover(), it.ID, "decline", 0); !errors.Is(err, ErrConflict) {
		t.Fatalf("second decision: %v", err)
	}
	// Both branches got the one price.
	for _, a := range []*Approver{ownerApprover(), ownerT2Approver()} {
		if above, err := f.q.PriceFor(ctx, a, it.ID); err != nil || above != 70000 {
			t.Fatalf("PriceFor %s = %d, %v", a.ID, above, err)
		}
	}
	// An owner with no tenant stands at two stages and must act per tenant.
	both := &Approver{ID: "ownall", Stage: "owner"}
	if err := f.q.DecidePrice(ctx, both, it.ID, "pay", 0); !errors.Is(err, ErrInvalid) {
		t.Fatalf("owner of every tenant: %v", err)
	}
	if _, err := f.q.PriceFor(ctx, both, it.ID); !errors.Is(err, ErrInvalid) {
		t.Fatalf("PriceFor owner of every tenant: %v", err)
	}
	if err := f.q.DecidePrice(ctx, ownerApprover(), it.ID, "pay", 0); err != nil {
		t.Fatal(err)
	}
	if err := f.q.DecidePrice(ctx, ownerApprover(), it.ID, "pay", 0); !errors.Is(err, ErrConflict) {
		t.Fatalf("owner twice: %v", err)
	}
}

func TestDifferentPricesReachASharedStage(t *testing.T) {
	ctx := context.Background()
	f := pricingFixture(t, nil)
	it := f.atDeveloper(t, "a")
	// b has a manager between its owner and the super admin; a does not.
	f.addRequesterOn(t, it, "b", "t2", []Stage{{Name: "owner", TenantID: "t2"}, {Name: "manager", TenantID: "t2"}, superAdmin})
	if err := f.q.SetQuote(ctx, dev, it.ID, 50000, false); err != nil {
		t.Fatal(err)
	}
	if err := f.q.DecidePrice(ctx, superApprover(), it.ID, "pass", 70000); err != nil {
		t.Fatal(err)
	}
	manager := &Approver{ID: "mgr", Stage: "manager", TenantID: "t2"}
	if above, err := f.q.PriceFor(ctx, manager, it.ID); err != nil || above != 70000 {
		t.Fatalf("manager above = %d, %v", above, err)
	}
	if above, err := f.q.PriceFor(ctx, ownerApprover(), it.ID); err != nil || above != 70000 {
		t.Fatalf("owner t1 above = %d, %v", above, err)
	}
	if err := f.q.DecidePrice(ctx, manager, it.ID, "pass", 90000); err != nil {
		t.Fatal(err)
	}
	// The later decision keeps its floor; the other branch is not disturbed.
	if above, err := f.q.PriceFor(ctx, ownerT2Approver(), it.ID); err != nil || above != 90000 {
		t.Fatalf("owner t2 above = %d, %v", above, err)
	}
	if above, err := f.q.PriceFor(ctx, ownerApprover(), it.ID); err != nil || above != 70000 {
		t.Fatalf("owner t1 above after the manager = %d, %v", above, err)
	}
	if err := f.q.DecidePrice(ctx, ownerT2Approver(), it.ID, "pass", 80000); !errors.Is(err, ErrBelowFloor) {
		t.Fatalf("below the manager's price: %v", err)
	}
}

// sharedOwner has a with ladder [owner t1, super admin] and b with ladder
// [owner t1, manager t1, super admin]: they share the owner stage but reach
// it at different prices.
func (f *fixture) sharedOwner(t *testing.T) *Item {
	t.Helper()
	ctx := context.Background()
	it := f.atDeveloper(t, "a")
	f.addRequesterOn(t, it, "b", "t1", []Stage{ownerT1, {Name: "manager", TenantID: "t1"}, superAdmin})
	if err := f.q.SetQuote(ctx, dev, it.ID, 50000, false); err != nil {
		t.Fatal(err)
	}
	if err := f.q.DecidePrice(ctx, superApprover(), it.ID, "pass", 60000); err != nil {
		t.Fatal(err)
	}
	if above, err := f.q.PriceFor(ctx, ownerApprover(), it.ID); err != nil || above != 60000 {
		t.Fatalf("owner floor = %d, %v", above, err)
	}
	return it
}

func TestSharedStageDecisionOnlyCoversTheSeenPrice(t *testing.T) {
	ctx := context.Background()
	manager := &Approver{ID: "mgr", Stage: "manager", TenantID: "t1"}
	for _, choice := range []string{"pass", "pay", "decline"} {
		t.Run(choice, func(t *testing.T) {
			f := pricingFixture(t, nil)
			it := f.sharedOwner(t)
			if err := f.q.DecidePrice(ctx, ownerApprover(), it.ID, choice, 60000); err != nil {
				t.Fatal(err)
			}
			a := f.source(t, it.ID, "")
			switch choice {
			case "pass":
				if a.Offer == nil || *a.Offer != 60000 {
					t.Fatalf("a = %+v", a)
				}
			case "pay":
				if a.Payer != "owner" {
					t.Fatalf("a = %+v", a)
				}
			case "decline":
				if !a.Dropped {
					t.Fatalf("a = %+v", a)
				}
			}
			if err := f.q.DecidePrice(ctx, manager, it.ID, "pass", 90000); err != nil {
				t.Fatal(err)
			}
			b := f.source(t, it.ID, "SRC-b")
			if b.Offer != nil || b.Payer != "" || b.Dropped {
				t.Fatalf("b was settled by a decision made at another price: %+v", b)
			}
			// The owner decides again, with the higher floor; a is not touched.
			if above, err := f.q.PriceFor(ctx, ownerApprover(), it.ID); err != nil || above != 90000 {
				t.Fatalf("owner floor = %d, %v", above, err)
			}
			if err := f.q.DecidePrice(ctx, ownerApprover(), it.ID, "pass", 60000); !errors.Is(err, ErrBelowFloor) {
				t.Fatalf("pass below the new floor: %v", err)
			}
			if err := f.q.DecidePrice(ctx, ownerApprover(), it.ID, "pass", 95000); err != nil {
				t.Fatal(err)
			}
			if b = f.source(t, it.ID, "SRC-b"); b.Offer == nil || *b.Offer != 95000 {
				t.Fatalf("b = %+v", b)
			}
			a2 := f.source(t, it.ID, "")
			if a2.Payer != a.Payer || a2.Dropped != a.Dropped || (a2.Offer == nil) != (a.Offer == nil) ||
				(a.Offer != nil && *a.Offer != *a2.Offer) {
				t.Fatalf("a changed: %+v -> %+v", a, a2)
			}
		})
	}
}

func TestOnlyTheWaitingStageMayDecide(t *testing.T) {
	ctx := context.Background()
	f := pricingFixture(t, nil)
	it := f.atDeveloper(t, "a")
	if err := f.q.SetQuote(ctx, dev, it.ID, 50000, false); err != nil {
		t.Fatal(err)
	}
	for name, a := range map[string]*Approver{
		"owner (not yet)":     ownerApprover(),
		"other tenant":        ownerT2Approver(),
		"stranger":            {ID: "x", Stage: "intern"},
		"empty stage":         {ID: "y"},
		"developer by flag":   dev,
		"developer stage":     {ID: "z", Stage: StageDeveloper},
		"nobody":              nil,
		"super admin, tenant": {ID: "s", Stage: "super_admin", TenantID: "t1"},
	} {
		if err := f.q.DecidePrice(ctx, a, it.ID, "pay", 0); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s: %v", name, err)
		}
		if _, err := f.q.PriceFor(ctx, a, it.ID); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s PriceFor: %v", name, err)
		}
	}
	if items, err := f.q.AwaitingPrice(ctx, ownerApprover()); err != nil || len(items) != 0 {
		t.Fatalf("owner awaiting = %v, %v", items, err)
	}
	items, err := f.q.AwaitingPrice(ctx, superApprover())
	if err != nil || len(items) != 1 || items[0].ID != it.ID {
		t.Fatalf("super admin awaiting = %v, %v", items, err)
	}
	if err := f.q.DecidePrice(ctx, superApprover(), it.ID, "pass", 50000); err != nil {
		t.Fatal(err)
	}
	if items, _ = f.q.AwaitingPrice(ctx, superApprover()); len(items) != 0 {
		t.Fatalf("super admin still awaiting: %v", items)
	}
	if items, _ = f.q.AwaitingPrice(ctx, ownerApprover()); len(items) != 1 {
		t.Fatalf("owner awaiting: %v", items)
	}
	if err := f.q.DecidePrice(ctx, superApprover(), "REQ-nope", "pay", 0); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown item: %v", err)
	}
}

func TestWrongRequesterNotFound(t *testing.T) {
	ctx := context.Background()
	f := pricingFixture(t, nil)
	it := f.atDeveloper(t, "a")
	if err := f.q.SetQuote(ctx, dev, it.ID, 50000, false); err != nil {
		t.Fatal(err)
	}
	// No offer yet: even the right requester is not found.
	if err := f.q.RequesterAnswer(ctx, requester("a", "t1"), it.ID, true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("before the offer: %v", err)
	}
	f.passedToRequesterRest(t, it)
	for name, u := range map[string]*support.Identity{
		"other user":   requester("zzz", "t1"),
		"other tenant": requester("a", "t2"),
		"empty key":    {TenantID: "t1"},
		"nobody":       nil,
	} {
		if err := f.q.RequesterAnswer(ctx, u, it.ID, true); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := f.q.RequesterAnswer(ctx, requester("a", "t1"), "REQ-nope", true); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown item: %v", err)
	}
	if got := f.itemOf(t, "a"); got.State != StateQuoted {
		t.Fatalf("state = %s", got.State)
	}
}

func (f *fixture) passedToRequesterRest(t *testing.T, it *Item) {
	t.Helper()
	ctx := context.Background()
	if err := f.q.DecidePrice(ctx, superApprover(), it.ID, "pass", 50000); err != nil {
		t.Fatal(err)
	}
	if err := f.q.DecidePrice(ctx, ownerApprover(), it.ID, "pass", 50000); err != nil {
		t.Fatal(err)
	}
}

func TestNewQuoteRestartsTheWalk(t *testing.T) {
	ctx := context.Background()
	f := pricingFixture(t, nil)
	it := f.atDeveloper(t, "a")
	f.addRequester(t, it, "b")
	if err := f.q.SetQuote(ctx, dev, it.ID, 50000, false); err != nil {
		t.Fatal(err)
	}
	f.passedToRequesterRest(t, it)
	if err := f.q.DecidePrice(ctx, ownerT2Approver(), it.ID, "decline", 0); err != nil {
		t.Fatal(err)
	}
	f.work(t)
	if n := noticeCount(f, t, "a", "500.00 EUR"); n != 1 {
		t.Fatalf("first price notices: %q", f.notices(t, "a"))
	}
	if err := f.q.SetQuote(ctx, dev, it.ID, 80000, false); err != nil {
		t.Fatal(err)
	}
	decs, _ := f.store.Decisions(ctx, it.ID)
	if len(decs) != 0 {
		t.Fatalf("decisions survived: %+v", decs)
	}
	if s := f.source(t, it.ID, ""); s.Offer != nil || s.Payer != "" || s.Dropped {
		t.Fatalf("a = %+v", s)
	}
	if s := f.source(t, it.ID, "SRC-b"); s.Dropped || s.Offer != nil {
		t.Fatalf("a new walk must offer the price to a requester who declined the old one: %+v", s)
	}
	if got := f.itemOf(t, "a"); got.State != StateQuoted || *got.Quote != 80000 {
		t.Fatalf("item = %+v", got)
	}
	// The walk starts over: super admin decides again, and the old floor is gone.
	if err := f.q.DecidePrice(ctx, ownerApprover(), it.ID, "pass", 80000); !errors.Is(err, ErrNotFound) {
		t.Fatalf("owner before super admin: %v", err)
	}
	if err := f.q.DecidePrice(ctx, superApprover(), it.ID, "pass", 80000); err != nil {
		t.Fatal(err)
	}
	if err := f.q.DecidePrice(ctx, ownerApprover(), it.ID, "pass", 90000); err != nil {
		t.Fatal(err)
	}
	f.work(t)
	if n := noticeCount(f, t, "a", "900.00 EUR"); n != 1 {
		t.Fatalf("second price notices: %q", f.notices(t, "a"))
	}
	if n := noticeCount(f, t, "a", "500.00 EUR"); n != 1 {
		t.Fatalf("first price notice repeated: %q", f.notices(t, "a"))
	}
}

func TestPriceNoticeIsSentOncePerWalk(t *testing.T) {
	ctx := context.Background()
	f := pricingFixture(t, nil)
	it := f.atDeveloper(t, "a")
	f.addRequester(t, it, "b")
	if err := f.q.SetQuote(ctx, dev, it.ID, 50000, false); err != nil {
		t.Fatal(err)
	}
	f.passedToRequesterRest(t, it)                                                        // a has an offer
	if err := f.q.DecidePrice(ctx, ownerT2Approver(), it.ID, "pass", 50000); err != nil { // advances again
		t.Fatal(err)
	}
	f.work(t)
	if n := noticeCount(f, t, "a", "500.00 EUR"); n != 1 {
		t.Fatalf("a: %q", f.notices(t, "a"))
	}
	if n := noticeCount(f, t, "b", "500.00 EUR"); n != 1 {
		t.Fatalf("b: %q", f.notices(t, "b"))
	}
}

func TestPriceOfferedEventOncePerRequesterAndWalk(t *testing.T) {
	ctx := context.Background()
	f := pricingFixture(t, nil)
	it := f.atDeveloper(t, "a")
	f.addRequester(t, it, "b")
	var got []*PriceOfferedEvent
	f.q.OnEvent(func(e any) {
		if ev, ok := e.(*PriceOfferedEvent); ok {
			// Published after the commit: the store already holds the offer.
			if s := f.source(t, ev.Item.ID, ev.SourceID); s.Offer == nil || *s.Offer != ev.Amount {
				t.Errorf("event before the offer was stored: %+v", s)
			}
			got = append(got, ev)
		}
	})
	if err := f.q.SetQuote(ctx, dev, it.ID, 50000, false); err != nil {
		t.Fatal(err)
	}
	f.passedToRequesterRest(t, it)
	if err := f.q.DecidePrice(ctx, ownerT2Approver(), it.ID, "pass", 60000); err != nil {
		t.Fatal(err)
	}
	if err := f.q.RequesterAnswer(ctx, requester("a", "t1"), it.ID, true); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("%d events: %+v", len(got), got)
	}
	a, b := got[0], got[1]
	if a.TicketID != "T-a" || a.Amount != 50000 || a.Currency != "EUR" || a.Item.ID != it.ID || a.SourceID == "" {
		t.Errorf("a = %+v", a)
	}
	if b.TicketID != "T-b" || b.SourceID != "SRC-b" || b.Amount != 60000 {
		t.Errorf("b = %+v", b)
	}
}

func TestQuoteAfterAgreedIsRefusedWithANote(t *testing.T) {
	ctx := context.Background()
	tr := NewFakeTracker()
	f := pricingFixture(t, tr)
	it := f.atDeveloper(t, "a")
	tr.Set(1, func(is *Issue) { is.Quote = &Quote{Amount: 50000, CommentID: 3} })
	if err := f.q.SyncIssue(ctx, 1); err != nil {
		t.Fatal(err)
	}
	f.passedToRequesterRest(t, it)
	if err := f.q.RequesterAnswer(ctx, requester("a", "t1"), it.ID, true); err != nil {
		t.Fatal(err)
	}
	if got := f.itemOf(t, "a"); got.State != StateAgreed {
		t.Fatalf("state = %s", got.State)
	}
	tr.Set(1, func(is *Issue) { is.Quote = &Quote{Amount: 90000, CommentID: 4} })
	if err := f.q.SyncIssue(ctx, 1); err != nil {
		t.Fatal(err)
	}
	f.work(t)
	got := f.itemOf(t, "a")
	if got.State != StateAgreed || *got.Quote != 50000 {
		t.Fatalf("item = %+v", got)
	}
	var noted bool
	for _, c := range tr.Comments(1) {
		noted = noted || strings.Contains(c, "already agreed")
	}
	if !noted {
		t.Fatalf("comments = %q", tr.Comments(1))
	}
	if src := f.source(t, it.ID, ""); src.Payer != "requester" {
		t.Fatalf("the walk was disturbed: %+v", src)
	}
}

func TestSetQuoteOnAnAgreedItemIsRefused(t *testing.T) {
	ctx := context.Background()
	f := pricingFixture(t, nil)
	it := f.atDeveloper(t, "a")
	f.passedToRequesterRest2(t, it)
	if got := f.itemOf(t, "a"); got.State != StateAgreed {
		t.Fatalf("state = %s", got.State)
	}
	if err := f.q.SetQuote(ctx, dev, it.ID, 90000, false); !errors.Is(err, ErrInvalidMove) {
		t.Fatalf("new quote on agreed: %v", err)
	}
	if err := f.q.SetQuote(ctx, dev, it.ID, 0, true); !errors.Is(err, ErrInvalidMove) {
		t.Fatalf("free quote on agreed: %v", err)
	}
}

// passedToRequesterRest2 agrees the item: the stages pay at once.
func (f *fixture) passedToRequesterRest2(t *testing.T, it *Item) {
	t.Helper()
	ctx := context.Background()
	if err := f.q.SetQuote(ctx, dev, it.ID, 50000, false); err != nil {
		t.Fatal(err)
	}
	if err := f.q.DecidePrice(ctx, superApprover(), it.ID, "pay", 0); err != nil {
		t.Fatal(err)
	}
}

func TestFreeQuoteAccepts(t *testing.T) {
	ctx := context.Background()
	f := pricingFixture(t, nil)
	it := f.atDeveloper(t, "a")
	if err := f.q.SetQuote(ctx, dev, it.ID, 0, true); err != nil {
		t.Fatal(err)
	}
	got := f.itemOf(t, "a")
	if got.State != StateAccepted || got.Quote != nil {
		t.Fatalf("item = %+v", got)
	}
	f.work(t)
	if n := noticeCount(f, t, "a", "was accepted"); n != 1 {
		t.Fatalf("notices: %q", f.notices(t, "a"))
	}
	if n := noticeCount(f, t, "a", "EUR"); n != 0 {
		t.Fatalf("a free quote showed a price: %q", f.notices(t, "a"))
	}
	if err := f.q.SetQuote(ctx, dev, it.ID, 0, true); !errors.Is(err, ErrInvalidMove) {
		t.Fatalf("free twice: %v", err)
	}
	// An accepted item can still be priced, and a quoted one made free.
	if err := f.q.SetQuote(ctx, dev, it.ID, 1000, false); err != nil {
		t.Fatal(err)
	}
	if err := f.q.SetQuote(ctx, dev, it.ID, 0, true); err != nil {
		t.Fatal(err)
	}
	got = f.itemOf(t, "a")
	if got.State != StateAccepted || got.Quote != nil {
		t.Fatalf("item = %+v", got)
	}
	if decs, _ := f.store.Decisions(ctx, it.ID); len(decs) != 0 {
		t.Fatalf("decisions = %+v", decs)
	}
}

func TestEmptyLadderGetsTheOfferAtOnce(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, ladderOf(), nil)
	f.q.cfg.Pricing = Pricing{Enabled: true, Currency: "USD"}
	f.ingestKind(t, "a", support.IntakeFeature)
	it := f.itemOf(t, "a")
	if err := f.q.SetQuote(ctx, dev, it.ID, 1250, false); err != nil {
		t.Fatal(err)
	}
	if src := f.source(t, it.ID, ""); src.Offer == nil || *src.Offer != 1250 {
		t.Fatalf("source = %+v", src)
	}
	f.work(t)
	if n := noticeCount(f, t, "a", "12.50 USD"); n != 1 {
		t.Fatalf("notices: %q", f.notices(t, "a"))
	}
}

func TestTrackerQuoteStartsTheWalk(t *testing.T) {
	ctx := context.Background()
	tr := NewFakeTracker()
	f := pricingFixture(t, tr)
	it := f.atDeveloper(t, "a")
	tr.Set(1, func(is *Issue) { is.Quote = &Quote{Amount: 50000, CommentID: 3} })
	if err := f.q.SyncIssue(ctx, 1); err != nil {
		t.Fatal(err)
	}
	if items, _ := f.q.AwaitingPrice(ctx, superApprover()); len(items) != 1 {
		t.Fatalf("awaiting = %v", items)
	}
	// Another quote on the issue restarts the walk.
	if err := f.q.DecidePrice(ctx, superApprover(), it.ID, "pass", 50000); err != nil {
		t.Fatal(err)
	}
	tr.Set(1, func(is *Issue) { is.Quote = &Quote{Amount: 70000, CommentID: 4} })
	if err := f.q.SyncIssue(ctx, 1); err != nil {
		t.Fatal(err)
	}
	if items, _ := f.q.AwaitingPrice(ctx, superApprover()); len(items) != 1 {
		t.Fatalf("awaiting after a new quote = %v", items)
	}
	if got := f.itemOf(t, "a"); *got.Quote != 70000 {
		t.Fatalf("quote = %v", got.Quote)
	}
}

func TestSameQuoteAgainChangesNothing(t *testing.T) {
	ctx := context.Background()
	f := pricingFixture(t, nil)
	it := f.atDeveloper(t, "a")
	if err := f.q.SetQuote(ctx, dev, it.ID, 50000, false); err != nil {
		t.Fatal(err)
	}
	if err := f.q.DecidePrice(ctx, superApprover(), it.ID, "pass", 60000); err != nil {
		t.Fatal(err)
	}
	f.work(t)
	before := len(f.history(t, it.ID))
	var events int
	f.q.OnEvent(func(ev any) { events++ })
	if err := f.q.SetQuote(ctx, dev, it.ID, 50000, false); err != nil {
		t.Fatal(err)
	}
	f.work(t)
	if events != 0 || len(f.history(t, it.ID)) != before {
		t.Fatalf("events = %d, history %d -> %d", events, before, len(f.history(t, it.ID)))
	}
	if decs, _ := f.store.Decisions(ctx, it.ID); len(decs) != 1 {
		t.Fatalf("the walk was reset: %+v", decs)
	}
}

func TestHugeAmountHasItsOwnMessage(t *testing.T) {
	ctx := context.Background()
	f := pricingFixture(t, nil)
	it := f.atDeveloper(t, "a")
	err := f.q.SetQuote(ctx, dev, it.ID, maxMinorUnits+1, false)
	if !errors.Is(err, ErrInvalid) || strings.Contains(err.Error(), "above zero") {
		t.Fatalf("SetQuote: %v", err)
	}
	if err := f.q.SetQuote(ctx, dev, it.ID, 50000, false); err != nil {
		t.Fatal(err)
	}
	err = f.q.DecidePrice(ctx, superApprover(), it.ID, "pass", maxMinorUnits+1)
	if !errors.Is(err, ErrInvalid) || strings.Contains(err.Error(), "above zero") {
		t.Fatalf("DecidePrice: %v", err)
	}
}

func TestLeavingAgreedForAcceptedClearsTheWalk(t *testing.T) {
	ctx := context.Background()
	tr := NewFakeTracker()
	f := pricingFixture(t, tr)
	it := f.atDeveloper(t, "a")
	tr.Set(1, func(is *Issue) { is.Quote = &Quote{Amount: 50000, CommentID: 3} })
	if err := f.q.SyncIssue(ctx, 1); err != nil {
		t.Fatal(err)
	}
	if err := f.q.DecidePrice(ctx, superApprover(), it.ID, "pay", 0); err != nil {
		t.Fatal(err)
	}
	if got := f.itemOf(t, "a"); got.State != StateAgreed {
		t.Fatalf("state = %s", got.State)
	}
	tr.Set(1, func(is *Issue) { is.Quote = &Quote{Free: true, CommentID: 4} })
	if err := f.q.SyncIssue(ctx, 1); err != nil {
		t.Fatal(err)
	}
	got := f.itemOf(t, "a")
	if got.State != StateAccepted || got.Quote != nil {
		t.Fatalf("item = %+v", got)
	}
	if s := f.source(t, it.ID, ""); s.Payer != "" || s.Offer != nil || s.Dropped {
		t.Fatalf("a stale payer survived: %+v", s)
	}
	if decs, _ := f.store.Decisions(ctx, it.ID); len(decs) != 0 {
		t.Fatalf("decisions = %+v", decs)
	}
}

func TestAllDeclineIsNotUndoneBySync(t *testing.T) {
	ctx := context.Background()
	tr := NewFakeTracker()
	f := pricingFixture(t, tr)
	it := f.atDeveloper(t, "a")
	f.addRequester(t, it, "b")
	tr.Set(1, func(is *Issue) { is.Quote = &Quote{Amount: 50000, CommentID: 3} })
	if err := f.q.SyncIssue(ctx, 1); err != nil {
		t.Fatal(err)
	}
	if err := f.q.DecidePrice(ctx, superApprover(), it.ID, "pass", 50000); err != nil {
		t.Fatal(err)
	}
	if err := f.q.DecidePrice(ctx, ownerApprover(), it.ID, "decline", 0); err != nil {
		t.Fatal(err)
	}
	if err := f.q.DecidePrice(ctx, ownerT2Approver(), it.ID, "decline", 0); err != nil {
		t.Fatal(err)
	}
	f.work(t)
	state := func() *Item { return f.itemOf(t, "a") }
	if got := state(); got.State != StateRejected || got.Quote == nil || *got.Quote != 50000 {
		t.Fatalf("item = %+v", got)
	}
	is, _ := tr.Get(ctx, 1)
	if is.Open || is.CloseReason != "not_planned" {
		t.Fatalf("issue = %+v", is)
	}
	histBefore := len(f.history(t, it.ID))
	for range 3 {
		if err := f.q.SyncIssue(ctx, 1); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.q.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	f.work(t)
	if got := state(); got.State != StateRejected || got.RejectReason != "Every requester declined the price." || got.Quote == nil {
		t.Fatalf("item = %+v", got)
	}
	if n := len(f.history(t, it.ID)); n != histBefore {
		t.Fatalf("history grew %d -> %d", histBefore, n)
	}
	if c := tr.Comments(1); len(c) != 1 {
		t.Fatalf("comments = %q", c)
	}
	if n := tr.Count("close"); n != 1 {
		t.Fatalf("close calls = %d", n)
	}

	// The issue open again with the same /quote: no revival.
	tr.Set(1, func(is *Issue) { is.Open, is.CloseReason = true, "" })
	for range 2 {
		if err := f.q.SyncIssue(ctx, 1); err != nil {
			t.Fatal(err)
		}
	}
	if got := state(); got.State != StateRejected {
		t.Fatalf("revived by the same quote: %+v", got)
	}
	if n := len(f.history(t, it.ID)); n != histBefore {
		t.Fatalf("history grew %d -> %d", histBefore, n)
	}

	// A different amount brings it back with a new walk, offered to everyone.
	tr.Set(1, func(is *Issue) { is.Quote = &Quote{Amount: 40000, CommentID: 5} })
	if err := f.q.SyncIssue(ctx, 1); err != nil {
		t.Fatal(err)
	}
	got := state()
	if got.State != StateQuoted || got.Quote == nil || *got.Quote != 40000 || got.RejectedBy != "" || got.RejectReason != "" {
		t.Fatalf("item = %+v", got)
	}
	for _, id := range []string{"", "SRC-b"} {
		if s := f.source(t, it.ID, id); s.Dropped || s.Payer != "" || s.Offer != nil {
			t.Fatalf("source %q = %+v", id, s)
		}
	}
	if items, _ := f.q.AwaitingPrice(ctx, superApprover()); len(items) != 1 {
		t.Fatalf("awaiting = %v", items)
	}
}

func TestDeclinedItemFollowsALabelOrAFreeQuote(t *testing.T) {
	for _, free := range []bool{false, true} {
		ctx := context.Background()
		tr := NewFakeTracker()
		f := pricingFixture(t, tr)
		it := f.atDeveloper(t, "a")
		tr.Set(1, func(is *Issue) { is.Quote = &Quote{Amount: 50000, CommentID: 3} })
		if err := f.q.SyncIssue(ctx, 1); err != nil {
			t.Fatal(err)
		}
		if err := f.q.DecidePrice(ctx, superApprover(), it.ID, "decline", 0); err != nil {
			t.Fatal(err)
		}
		if got := f.itemOf(t, "a"); got.State != StateRejected {
			t.Fatalf("state = %s", got.State)
		}
		tr.Set(1, func(is *Issue) {
			is.Open, is.CloseReason = true, ""
			if free {
				is.Quote = &Quote{Free: true, CommentID: 6}
			} else {
				is.Labels = append(is.Labels, "accepted") // the old /quote is still the latest
			}
		})
		if err := f.q.SyncIssue(ctx, 1); err != nil {
			t.Fatal(err)
		}
		got := f.itemOf(t, "a")
		if got.State != StateAccepted || got.Quote != nil || got.RejectReason != "" {
			t.Fatalf("free=%v item = %+v", free, got)
		}
		if s := f.source(t, it.ID, ""); s.Dropped {
			t.Fatalf("source still dropped: %+v", s)
		}
	}
}

func TestReopenedDeclinedItemLosesItsQuote(t *testing.T) {
	ctx := context.Background()
	f := pricingFixture(t, nil)
	it := f.atDeveloper(t, "a")
	if err := f.q.SetQuote(ctx, dev, it.ID, 50000, false); err != nil {
		t.Fatal(err)
	}
	if err := f.q.DecidePrice(ctx, superApprover(), it.ID, "decline", 0); err != nil {
		t.Fatal(err)
	}
	if got := f.itemOf(t, "a"); got.State != StateRejected || got.Quote == nil {
		t.Fatalf("item = %+v", got)
	}
	if err := f.q.Reopen(ctx, dev, it.ID); err != nil {
		t.Fatal(err)
	}
	if got := f.itemOf(t, "a"); got.State != StateWithDeveloper || got.Quote != nil {
		t.Fatalf("item = %+v", got)
	}
	if s := f.source(t, it.ID, ""); s.Dropped {
		t.Fatalf("source = %+v", s)
	}
	if err := f.q.SetQuote(ctx, dev, it.ID, 50000, false); err != nil {
		t.Fatal(err)
	}
}

func TestSecondAllDeclineAtTheSameAmountStillTellsTheTracker(t *testing.T) {
	ctx := context.Background()
	tr := NewFakeTracker()
	f := pricingFixture(t, tr)
	it := f.atDeveloper(t, "a")
	declineAt := func(commentID, amount int64) {
		t.Helper()
		tr.Set(1, func(is *Issue) {
			is.Open, is.CloseReason = true, ""
			is.Quote = &Quote{Amount: amount, CommentID: commentID}
		})
		if err := f.q.SyncIssue(ctx, 1); err != nil {
			t.Fatal(err)
		}
	}
	declineAt(3, 50000)
	if err := f.q.DecidePrice(ctx, superApprover(), it.ID, "decline", 0); err != nil {
		t.Fatal(err)
	}
	f.work(t)
	declineAt(4, 40000)
	if got := f.itemOf(t, "a"); got.State != StateQuoted {
		t.Fatalf("state = %s", got.State)
	}
	declineAt(5, 50000)
	if err := f.q.DecidePrice(ctx, superApprover(), it.ID, "decline", 0); err != nil {
		t.Fatal(err)
	}
	f.work(t)
	if got := f.itemOf(t, "a"); got.State != StateRejected {
		t.Fatalf("state = %s", got.State)
	}
	if c := tr.Comments(1); len(c) != 2 {
		t.Fatalf("comments = %q", c)
	}
	if n := tr.Count("close"); n != 2 {
		t.Fatalf("close calls = %d", n)
	}
	if is, _ := tr.Get(ctx, 1); is.Open {
		t.Fatal("issue still open")
	}
}
