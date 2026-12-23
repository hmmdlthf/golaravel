// Package requeststest holds the contract every requests.Store must meet.
// The memory store, the SQL store and the integration module all run it.
package requeststest

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/requests"
	"github.com/hmmdlthf/golaravel/pkg/support"
)

// t0 has microsecond precision, the finest a SQL store is expected to keep.
var t0 = time.Date(2026, 3, 4, 5, 6, 7, 123456000, time.UTC)

var errRollback = errors.New("rollback on purpose")

// RunStoreContract runs the contract against stores made by open. Each
// subtest gets a fresh, empty store.
func RunStoreContract(t *testing.T, open func(t *testing.T) requests.Store) {
	t.Helper()
	cases := []struct {
		name string
		run  func(t *testing.T, s requests.Store)
	}{
		{"ItemRoundTrip", itemRoundTrip},
		{"RecordsRoundTrip", recordsRoundTrip},
		{"UpdateConflict", updateConflict},
		{"TxRollsBack", txRollsBack},
		{"SourceUniquePerIntake", sourceUniquePerIntake},
		{"ItemsFilters", itemsFilters},
		{"JobOrderPerItem", jobOrderPerItem},
		{"JobRunAt", jobRunAt},
		{"JobLease", jobLease},
		{"JobParkAndRetry", jobParkAndRetry},
		{"EnqueueSameIDOnce", enqueueSameIDOnce},
		{"FinishedJobIDStaysUsed", finishedJobIDStaysUsed},
		{"ConcurrentClaims", concurrentClaims},
		{"ClaimNeedsPositiveLease", claimNeedsPositiveLease},
		{"ConcurrentPutDecision", concurrentPutDecision},
		{"BoundariesAndMark", boundariesAndMark},
		{"RefusalsNewestFirst", refusalsNewestFirst},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) { c.run(t, open(t)) })
	}
}

// ---- helpers ----

func inTx(t *testing.T, s requests.Store, fn func(tx requests.Tx) error) {
	t.Helper()
	if err := s.Tx(context.Background(), fn); err != nil {
		t.Fatalf("Tx: %v", err)
	}
}

func insertItems(t *testing.T, s requests.Store, items ...*requests.Item) {
	t.Helper()
	inTx(t, s, func(tx requests.Tx) error {
		for _, i := range items {
			if err := tx.InsertItem(context.Background(), i); err != nil {
				return fmt.Errorf("InsertItem %s: %w", i.ID, err)
			}
		}
		return nil
	})
}

func sameTime(t *testing.T, label string, want, got time.Time) {
	t.Helper()
	w, g := want.Truncate(time.Microsecond), got.Truncate(time.Microsecond)
	if !w.Equal(g) {
		t.Errorf("%s: want %v, got %v", label, w, g)
	}
}

func sameStages(t *testing.T, label string, want, got []requests.Stage) {
	t.Helper()
	if len(want) != len(got) {
		t.Errorf("%s: want %v, got %v", label, want, got)
		return
	}
	for k := range want {
		if want[k] != got[k] {
			t.Errorf("%s[%d]: want %v, got %v", label, k, want[k], got[k])
		}
	}
}

func sameInt64Ptr(t *testing.T, label string, want, got *int64) {
	t.Helper()
	switch {
	case want == nil && got == nil:
	case want == nil || got == nil:
		t.Errorf("%s: want %v, got %v", label, want, got)
	case *want != *got:
		t.Errorf("%s: want %d, got %d", label, *want, *got)
	}
}

func sameItem(t *testing.T, want, got *requests.Item) {
	t.Helper()
	if got == nil {
		t.Fatalf("item %s: got nil", want.ID)
	}
	if want.ID != got.ID || want.Kind != got.Kind || want.Summary != got.Summary ||
		want.Details != got.Details || want.Level != got.Level ||
		want.AppName != got.AppName || want.AppVersion != got.AppVersion ||
		want.State != got.State || want.RejectedBy != got.RejectedBy ||
		want.RejectReason != got.RejectReason || want.MergedInto != got.MergedInto ||
		want.IssueNumber != got.IssueNumber || want.IssueURL != got.IssueURL ||
		want.Version != got.Version {
		t.Errorf("item differs:\nwant %+v\n got %+v", *want, *got)
	}
	sameStages(t, "Ladder", want.Ladder, got.Ladder)
	sameInt64Ptr(t, "Quote", want.Quote, got.Quote)
	sameTime(t, "CreatedAt", want.CreatedAt, got.CreatedAt)
	sameTime(t, "UpdatedAt", want.UpdatedAt, got.UpdatedAt)
}

func sameSource(t *testing.T, want, got *requests.Source) {
	t.Helper()
	if got == nil {
		t.Fatalf("source %s: got nil", want.ID)
	}
	if want.ID != got.ID || want.ItemID != got.ItemID || want.IntakeID != got.IntakeID ||
		want.TicketID != got.TicketID || want.TenantID != got.TenantID ||
		want.UserKey != got.UserKey || want.Language != got.Language ||
		want.Original != got.Original || want.RecordingID != got.RecordingID ||
		want.Dropped != got.Dropped || want.Payer != got.Payer {
		t.Errorf("source differs:\nwant %+v\n got %+v", *want, *got)
	}
	sameStages(t, "Source.Ladder", want.Ladder, got.Ladder)
	sameInt64Ptr(t, "Source.Offer", want.Offer, got.Offer)
	sameTime(t, "Source.CreatedAt", want.CreatedAt, got.CreatedAt)
}

func ptr(v int64) *int64 { return &v }

func ids(items []*requests.Item) []string {
	out := make([]string, len(items))
	for k, i := range items {
		out[k] = i.ID
	}
	return out
}

func wantIDs(t *testing.T, label string, got []*requests.Item, want ...string) {
	t.Helper()
	g := ids(got)
	if fmt.Sprint(g) != fmt.Sprint(want) {
		t.Errorf("%s: want %v, got %v", label, want, g)
	}
}

func fullItem(id string) *requests.Item {
	return &requests.Item{
		ID:           id,
		Kind:         support.IntakeFeature,
		Summary:      "Ünïcode 日本語 🚀 \"quoted\" 'single' %s \\ \n second line",
		Details:      "Details with tab\t and emoji 🎉 and <b>markup</b>; DROP TABLE x;--",
		Level:        "medium",
		AppName:      "Shop ✨",
		AppVersion:   "v1.2.3-rc.1",
		State:        requests.StateQuoted,
		Ladder:       []requests.Stage{{Name: "lead", TenantID: "t-1"}, {Name: "owner", TenantID: ""}},
		RejectedBy:   "owner",
		RejectReason: "because ß",
		MergedInto:   "REQ-other",
		IssueNumber:  42,
		IssueURL:     "https://example.test/issues/42",
		Quote:        ptr(12500),
		Version:      0,
		CreatedAt:    t0,
		UpdatedAt:    t0.Add(90 * time.Minute),
	}
}

func bareItem(id, kind, level string, state requests.State, created time.Time, ladder ...requests.Stage) *requests.Item {
	return &requests.Item{
		ID: id, Kind: kind, Summary: "s " + id, Level: level, State: state,
		Ladder: ladder, CreatedAt: created, UpdatedAt: created,
	}
}

func job(id, itemID string) *requests.Job {
	return &requests.Job{ID: id, ItemID: itemID, Kind: requests.JobNotify, Payload: `{"n":"` + id + `"}`, RunAt: t0}
}

// claimAt is a time after every job's RunAt.
var claimAt = t0.Add(time.Hour)

func enqueue(t *testing.T, s requests.Store, jobs ...*requests.Job) {
	t.Helper()
	inTx(t, s, func(tx requests.Tx) error {
		for _, j := range jobs {
			if err := tx.Enqueue(context.Background(), j); err != nil {
				return err
			}
		}
		return nil
	})
}

func claim(t *testing.T, s requests.Store, holder string, now time.Time) *requests.Job {
	t.Helper()
	j, err := s.ClaimJob(context.Background(), holder, 30*time.Second, now)
	if err != nil {
		t.Fatalf("ClaimJob: %v", err)
	}
	return j
}

func wantClaim(t *testing.T, s requests.Store, holder string, now time.Time, wantID string) *requests.Job {
	t.Helper()
	j := claim(t, s, holder, now)
	switch {
	case wantID == "" && j != nil:
		t.Fatalf("claim at %v: want no job, got %s", now, j.ID)
	case wantID != "" && j == nil:
		t.Fatalf("claim at %v: want %s, got none", now, wantID)
	case wantID != "" && j.ID != wantID:
		t.Fatalf("claim at %v: want %s, got %s", now, wantID, j.ID)
	}
	return j
}

func finish(t *testing.T, s requests.Store, id, holder string) {
	t.Helper()
	if err := s.FinishJob(context.Background(), id, holder); err != nil {
		t.Fatalf("FinishJob: %v", err)
	}
}

// ---- subtests ----

func itemRoundTrip(t *testing.T, s requests.Store) {
	ctx := context.Background()
	full := fullItem("REQ-full")
	bare := bareItem("REQ-bare", support.IntakeBug, "high", requests.StatePending, t0)
	insertItems(t, s, full, bare)

	got, err := s.Item(ctx, "REQ-full")
	if err != nil {
		t.Fatal(err)
	}
	sameItem(t, fullItem("REQ-full"), got)

	got, err = s.Item(ctx, "REQ-bare")
	if err != nil {
		t.Fatal(err)
	}
	if got.Quote != nil {
		t.Errorf("nil Quote came back as %d", *got.Quote)
	}
	if len(got.Ladder) != 0 {
		t.Errorf("empty Ladder came back as %v", got.Ladder)
	}
	if got.Stage() != (requests.Stage{Name: requests.StageDeveloper}) {
		t.Errorf("Stage() of an empty ladder = %v", got.Stage())
	}

	// A zero quote is a quote, not "none".
	q := bareItem("REQ-zero", support.IntakeFeature, "small", requests.StatePending, t0)
	q.Quote = ptr(0)
	insertItems(t, s, q)
	got, err = s.Item(ctx, "REQ-zero")
	if err != nil {
		t.Fatal(err)
	}
	if got.Quote == nil || *got.Quote != 0 {
		t.Errorf("Quote 0 came back as %v", got.Quote)
	}

	if _, err := s.Item(ctx, "REQ-missing"); !errors.Is(err, requests.ErrNotFound) {
		t.Errorf("unknown item: want ErrNotFound, got %v", err)
	}

	byIssue, err := s.ItemByIssue(ctx, 42)
	if err != nil {
		t.Fatalf("ItemByIssue(42): %v", err)
	}
	sameItem(t, fullItem("REQ-full"), byIssue)
	for _, n := range []int{0, 7} {
		if _, err := s.ItemByIssue(ctx, n); !errors.Is(err, requests.ErrNotFound) {
			t.Errorf("ItemByIssue(%d): want ErrNotFound, got %v", n, err)
		}
	}

	// Returned values are copies.
	got, _ = s.Item(ctx, "REQ-full")
	got.Summary = "changed"
	got.Ladder[0].Name = "changed"
	*got.Quote = 1
	again, _ := s.Item(ctx, "REQ-full")
	sameItem(t, fullItem("REQ-full"), again)

	list, err := s.Items(ctx, requests.ItemFilter{Kind: support.IntakeFeature, States: []requests.State{requests.StateQuoted}})
	if err != nil || len(list) != 1 {
		t.Fatalf("Items: %v, %v", list, err)
	}
	list[0].Ladder[0].Name = "changed"
	*list[0].Quote = 2
	again, _ = s.Item(ctx, "REQ-full")
	sameItem(t, fullItem("REQ-full"), again)

	// And what was handed in is copied, not kept.
	in := fullItem("REQ-in")
	insertItems(t, s, in)
	in.Ladder[0].Name = "changed"
	*in.Quote = 3
	again, _ = s.Item(ctx, "REQ-in")
	sameItem(t, fullItem("REQ-in"), again)
}

func recordsRoundTrip(t *testing.T, s requests.Store) {
	ctx := context.Background()
	insertItems(t, s, bareItem("REQ-a", support.IntakeBug, "normal", requests.StatePending, t0))

	src := &requests.Source{
		ID: "src-1", ItemID: "REQ-a", IntakeID: "in-1", TicketID: "tk-1", TenantID: "t-1",
		UserKey: "u-1", Language: "si", Original: "මගේ වචන ✨ \"quoted\"", RecordingID: "rec-1",
		Ladder:  []requests.Stage{{Name: "lead", TenantID: "t-1"}},
		Dropped: true, Payer: "requester", Offer: ptr(990), CreatedAt: t0,
	}
	plain := &requests.Source{ID: "src-2", ItemID: "REQ-a", IntakeID: "in-2", CreatedAt: t0.Add(time.Second)}
	hLate := &requests.History{ID: "h-2", ItemID: "REQ-a", From: requests.StatePending, To: requests.StateWithDeveloper,
		Stage: requests.Stage{Name: "lead", TenantID: "t-1"}, By: "bob", Reason: "ok ✓", At: t0.Add(2 * time.Minute)}
	hEarly := &requests.History{ID: "h-1", ItemID: "REQ-a", From: requests.StatePending, To: requests.StatePending,
		Stage: requests.Stage{Name: "owner"}, By: "amy", At: t0.Add(time.Minute)}
	ref := &requests.Refusal{IntakeID: "in-9", TicketID: "tk-9", TenantID: "t-9", Summary: "sum ✨", Reason: "off topic", CreatedAt: t0}
	inTx(t, s, func(tx requests.Tx) error {
		for _, err := range []error{
			tx.InsertSource(ctx, src), tx.InsertSource(ctx, plain),
			tx.AddHistory(ctx, hLate), tx.AddHistory(ctx, hEarly),
			tx.InsertRefusal(ctx, ref),
		} {
			if err != nil {
				return err
			}
		}
		return nil
	})

	srcs, err := s.Sources(ctx, "REQ-a")
	if err != nil || len(srcs) != 2 {
		t.Fatalf("Sources: %v, %v", srcs, err)
	}
	sameSource(t, src, srcs[0])
	sameSource(t, plain, srcs[1])
	mine := func(tenant, user string, limit int) []*requests.Source {
		t.Helper()
		out, err := s.UserSources(ctx, tenant, user, limit)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	if got := mine(src.TenantID, src.UserKey, 0); len(got) != 1 {
		t.Fatalf("UserSources: %v", got)
	} else {
		sameSource(t, src, got[0])
	}
	if got := mine("other-tenant", src.UserKey, 0); len(got) != 0 {
		t.Errorf("UserSources of another tenant: %v", got)
	}
	if got := mine("", src.UserKey, 0); len(got) != 0 {
		t.Errorf("UserSources with no tenant: %v", got)
	}
	inTx(t, s, func(tx requests.Tx) error {
		return tx.InsertSource(ctx, &requests.Source{ID: "src-3", ItemID: "REQ-b", IntakeID: "in-3",
			TenantID: src.TenantID, UserKey: src.UserKey, CreatedAt: src.CreatedAt.Add(time.Hour)})
	})
	if got := mine(src.TenantID, src.UserKey, 0); len(got) != 2 || got[0].ID != "src-3" || got[1].ID != src.ID {
		t.Errorf("UserSources newest first: %v", got)
	}
	if got := mine(src.TenantID, src.UserKey, 1); len(got) != 1 || got[0].ID != "src-3" {
		t.Errorf("UserSources limit 1: %v", got)
	}
	byIntake, err := s.SourceByIntake(ctx, "in-1")
	if err != nil {
		t.Fatal(err)
	}
	sameSource(t, src, byIntake)

	// Returned sources are copies.
	srcs[0].Original = "changed"
	srcs[0].Ladder[0].Name = "changed"
	*srcs[0].Offer = 1
	again, _ := s.SourceByIntake(ctx, "in-1")
	sameSource(t, src, again)

	// UpdateSource persists.
	upd := *again
	upd.Dropped = false
	upd.Payer = "lead"
	upd.Offer = nil
	inTx(t, s, func(tx requests.Tx) error { return tx.UpdateSource(ctx, &upd) })
	again, _ = s.SourceByIntake(ctx, "in-1")
	sameSource(t, &upd, again)

	hist, err := s.History(ctx, "REQ-a")
	if err != nil || len(hist) != 2 {
		t.Fatalf("History: %v, %v", hist, err)
	}
	for k, want := range []*requests.History{hEarly, hLate} {
		got := hist[k]
		if got.ID != want.ID || got.ItemID != want.ItemID || got.From != want.From || got.To != want.To ||
			got.Stage != want.Stage || got.By != want.By || got.Reason != want.Reason {
			t.Errorf("history[%d]: want %+v, got %+v", k, *want, *got)
		}
		sameTime(t, "History.At", want.At, got.At)
	}

	refs, err := s.Refusals(ctx, 0, 0)
	if err != nil || len(refs) != 1 {
		t.Fatalf("Refusals: %v, %v", refs, err)
	}
	if *refs[0] != (requests.Refusal{IntakeID: ref.IntakeID, TicketID: ref.TicketID, TenantID: ref.TenantID,
		Summary: ref.Summary, Reason: ref.Reason, CreatedAt: refs[0].CreatedAt}) {
		t.Errorf("refusal: want %+v, got %+v", *ref, *refs[0])
	}
	sameTime(t, "Refusal.CreatedAt", ref.CreatedAt, refs[0].CreatedAt)

	// Decisions: one per (item, stage); a second put replaces.
	lead := requests.Stage{Name: "lead", TenantID: "t-1"}
	owner := requests.Stage{Name: "owner"}
	inTx(t, s, func(tx requests.Tx) error {
		for _, d := range []*requests.Decision{
			{ItemID: "REQ-a", Stage: lead, Choice: "pass", By: "bob", At: t0},
			{ItemID: "REQ-a", Stage: owner, Choice: "decline", By: "amy", At: t0},
			{ItemID: "REQ-a", Stage: lead, Choice: "pay", Price: 700, Above: 650, By: "bob2", At: t0.Add(time.Minute)},
		} {
			if err := tx.PutDecision(ctx, d); err != nil {
				return err
			}
		}
		return nil
	})
	decs, err := s.Decisions(ctx, "REQ-a")
	if err != nil || len(decs) != 2 {
		t.Fatalf("Decisions: %v, %v", decs, err)
	}
	sort.Slice(decs, func(a, b int) bool { return decs[a].Stage.Name < decs[b].Stage.Name })
	if d := decs[0]; d.Stage != lead || d.Choice != "pay" || d.Price != 700 || d.Above != 650 || d.By != "bob2" {
		t.Errorf("replaced decision: %+v", *d)
	} else {
		sameTime(t, "Decision.At", t0.Add(time.Minute), d.At)
	}
	if d := decs[1]; d.Stage != owner || d.Choice != "decline" || d.Price != 0 || d.By != "amy" {
		t.Errorf("owner decision: %+v", *d)
	}
	inTx(t, s, func(tx requests.Tx) error { return tx.ClearDecisions(ctx, "REQ-a") })
	if decs, _ = s.Decisions(ctx, "REQ-a"); len(decs) != 0 {
		t.Errorf("after ClearDecisions: %v", decs)
	}
}

func updateConflict(t *testing.T, s requests.Store) {
	ctx := context.Background()
	insertItems(t, s, bareItem("REQ-a", support.IntakeBug, "normal", requests.StatePending, t0))

	a, _ := s.Item(ctx, "REQ-a")
	b, _ := s.Item(ctx, "REQ-a")
	a.Summary = "from a"
	a.Quote = ptr(5)
	inTx(t, s, func(tx requests.Tx) error { return tx.UpdateItem(ctx, a) })
	if a.Version != 1 {
		t.Errorf("UpdateItem should bump the caller's Version to 1, got %d", a.Version)
	}

	b.Summary = "from b"
	err := s.Tx(ctx, func(tx requests.Tx) error { return tx.UpdateItem(ctx, b) })
	if !errors.Is(err, requests.ErrConflict) {
		t.Fatalf("stale update: want ErrConflict, got %v", err)
	}
	got, _ := s.Item(ctx, "REQ-a")
	if got.Summary != "from a" || got.Version != 1 {
		t.Errorf("stored item after conflict: %+v", *got)
	}
	sameInt64Ptr(t, "Quote", ptr(5), got.Quote)

	// The winner can go on from its own copy, and the loser after a re-read.
	a.Summary = "a again"
	inTx(t, s, func(tx requests.Tx) error { return tx.UpdateItem(ctx, a) })
	b, _ = s.Item(ctx, "REQ-a")
	b.Summary = "b again"
	inTx(t, s, func(tx requests.Tx) error { return tx.UpdateItem(ctx, b) })
	if got, _ = s.Item(ctx, "REQ-a"); got.Summary != "b again" || got.Version != 3 {
		t.Errorf("after two more updates: %+v", *got)
	}
}

func txRollsBack(t *testing.T, s requests.Store) {
	ctx := context.Background()
	err := s.Tx(ctx, func(tx requests.Tx) error {
		if err := tx.InsertItem(ctx, bareItem("REQ-gone", support.IntakeBug, "low", requests.StatePending, t0)); err != nil {
			return err
		}
		if err := tx.InsertSource(ctx, &requests.Source{ID: "src-gone", ItemID: "REQ-gone", IntakeID: "in-gone", CreatedAt: t0}); err != nil {
			return err
		}
		if err := tx.AddHistory(ctx, &requests.History{ID: "h-gone", ItemID: "REQ-gone", At: t0}); err != nil {
			return err
		}
		if err := tx.Enqueue(ctx, job("job-gone", "REQ-gone")); err != nil {
			return err
		}
		if err := tx.PutBoundaries(ctx, &requests.Boundaries{Notes: "gone"}); err != nil {
			return err
		}
		if err := tx.SetMark(ctx, t0); err != nil {
			return err
		}
		// A transaction reads its own writes.
		if got, err := tx.Item(ctx, "REQ-gone"); err != nil || got.ID != "REQ-gone" {
			return fmt.Errorf("tx cannot see its own item: %v, %v", got, err)
		}
		if _, err := tx.SourceByIntake(ctx, "in-gone"); err != nil {
			return fmt.Errorf("tx cannot see its own source: %w", err)
		}
		if b, err := tx.Boundaries(ctx); err != nil || b.Notes != "gone" {
			return fmt.Errorf("tx cannot see its own boundaries: %v, %v", b, err)
		}
		return errRollback
	})
	if !errors.Is(err, errRollback) {
		t.Fatalf("Tx should return fn's error, got %v", err)
	}
	if _, err := s.Item(ctx, "REQ-gone"); !errors.Is(err, requests.ErrNotFound) {
		t.Errorf("rolled-back item: want ErrNotFound, got %v", err)
	}
	if _, err := s.SourceByIntake(ctx, "in-gone"); !errors.Is(err, requests.ErrNotFound) {
		t.Errorf("rolled-back source: want ErrNotFound, got %v", err)
	}
	if h, _ := s.History(ctx, "REQ-gone"); len(h) != 0 {
		t.Errorf("rolled-back history: %v", h)
	}
	if j := claim(t, s, "w", claimAt); j != nil {
		t.Errorf("rolled-back job was claimable: %+v", *j)
	}
	if b, _ := s.Boundaries(ctx); b == nil || b.Notes != "" {
		t.Errorf("rolled-back boundaries: %v", b)
	}
	if m, _ := s.Mark(ctx); !m.IsZero() {
		t.Errorf("rolled-back mark: %v", m)
	}

	// The same work commits when fn succeeds, and the earlier failure left
	// nothing behind that would clash with it.
	inTx(t, s, func(tx requests.Tx) error {
		if err := tx.InsertItem(ctx, bareItem("REQ-gone", support.IntakeBug, "low", requests.StatePending, t0)); err != nil {
			return err
		}
		return tx.Enqueue(ctx, job("job-gone", "REQ-gone"))
	})
	if _, err := s.Item(ctx, "REQ-gone"); err != nil {
		t.Errorf("committed item: %v", err)
	}
	wantClaim(t, s, "w", claimAt, "job-gone")
}

func sourceUniquePerIntake(t *testing.T, s requests.Store) {
	ctx := context.Background()
	insertItems(t, s,
		bareItem("REQ-a", support.IntakeBug, "normal", requests.StatePending, t0),
		bareItem("REQ-b", support.IntakeBug, "normal", requests.StatePending, t0))
	inTx(t, s, func(tx requests.Tx) error {
		return tx.InsertSource(ctx, &requests.Source{ID: "src-1", ItemID: "REQ-a", IntakeID: "in-1", CreatedAt: t0})
	})
	err := s.Tx(ctx, func(tx requests.Tx) error {
		return tx.InsertSource(ctx, &requests.Source{ID: "src-2", ItemID: "REQ-b", IntakeID: "in-1", CreatedAt: t0})
	})
	if !errors.Is(err, requests.ErrConflict) {
		t.Fatalf("second source for one intake: want ErrConflict, got %v", err)
	}
	got, err := s.SourceByIntake(ctx, "in-1")
	if err != nil || got.ID != "src-1" || got.ItemID != "REQ-a" {
		t.Errorf("SourceByIntake after conflict: %+v, %v", got, err)
	}
	if b, _ := s.Sources(ctx, "REQ-b"); len(b) != 0 {
		t.Errorf("conflicting source was stored: %v", b)
	}
	if _, err := s.SourceByIntake(ctx, "in-unknown"); !errors.Is(err, requests.ErrNotFound) {
		t.Errorf("unknown intake: want ErrNotFound, got %v", err)
	}

	// Sources of an item come back oldest first, whatever the insert order.
	inTx(t, s, func(tx requests.Tx) error {
		for _, x := range []*requests.Source{
			{ID: "src-c", ItemID: "REQ-a", IntakeID: "in-c", CreatedAt: t0.Add(3 * time.Minute)},
			{ID: "src-b", ItemID: "REQ-a", IntakeID: "in-b", CreatedAt: t0.Add(2 * time.Minute)},
		} {
			if err := tx.InsertSource(ctx, x); err != nil {
				return err
			}
		}
		return nil
	})
	srcs, _ := s.Sources(ctx, "REQ-a")
	var order []string
	for _, x := range srcs {
		order = append(order, x.ID)
	}
	if fmt.Sprint(order) != "[src-1 src-b src-c]" {
		t.Errorf("Sources order: %v", order)
	}
}

func itemsFilters(t *testing.T, s requests.Store) {
	ctx := context.Background()
	ops := requests.Stage{Name: "ops", TenantID: "t-1"}
	dev := requests.Stage{Name: requests.StageDeveloper}
	min := func(n int) time.Time { return t0.Add(time.Duration(n) * time.Minute) }

	insertItems(t, s,
		bareItem("bug-urgent", support.IntakeBug, "urgent", requests.StatePending, min(4)),
		bareItem("bug-high", support.IntakeBug, "high", requests.StatePending, min(3), ops),
		bareItem("bug-normal-old", support.IntakeBug, "normal", requests.StateWithDeveloper, min(0)),
		bareItem("bug-normal-new", support.IntakeBug, "normal", requests.StateAccepted, min(2)),
		bareItem("bug-low", support.IntakeBug, "low", requests.StateDone, min(1)),
		bareItem("feat-1", support.IntakeFeature, "small", requests.StatePending, min(10), ops),
		bareItem("feat-2", support.IntakeFeature, "large", requests.StateWithDeveloper, min(5)),
		bareItem("feat-3", support.IntakeFeature, "medium", requests.StateRejected, min(7)),
	)
	inTx(t, s, func(tx requests.Tx) error {
		for _, h := range []*requests.History{
			{ID: "h1", ItemID: "bug-high", Stage: ops, At: min(1)},
			{ID: "h2", ItemID: "bug-high", Stage: ops, At: min(2)}, // twice at one stage: still one item
			{ID: "h3", ItemID: "feat-3", Stage: dev, At: min(3)},
			{ID: "h4", ItemID: "feat-1", Stage: requests.Stage{Name: "ops", TenantID: "t-2"}, At: min(4)},
		} {
			if err := tx.AddHistory(ctx, h); err != nil {
				return err
			}
		}
		return nil
	})

	list := func(label string, f requests.ItemFilter, want ...string) {
		t.Helper()
		got, err := s.Items(ctx, f)
		if err != nil {
			t.Fatalf("%s: %v", label, err)
		}
		wantIDs(t, label, got, want...)
	}

	all, err := s.Items(ctx, requests.ItemFilter{})
	if err != nil || len(all) != 8 {
		t.Fatalf("no filter should return all 8 (Limit 0 = everything): %v, %v", ids(all), err)
	}
	list("bugs by severity then age", requests.ItemFilter{Kind: support.IntakeBug},
		"bug-urgent", "bug-high", "bug-normal-old", "bug-normal-new", "bug-low")
	list("features oldest first", requests.ItemFilter{Kind: support.IntakeFeature}, "feat-2", "feat-3", "feat-1")
	list("one state", requests.ItemFilter{States: []requests.State{requests.StatePending}},
		"bug-urgent", "bug-high", "feat-1")
	list("two states, one kind",
		requests.ItemFilter{States: []requests.State{requests.StateWithDeveloper, requests.StateAccepted}, Kind: support.IntakeBug},
		"bug-normal-old", "bug-normal-new")
	list("no match", requests.ItemFilter{States: []requests.State{requests.StateMerged}})

	list("stage ops", requests.ItemFilter{Stage: &ops}, "bug-high", "feat-1")
	list("stage ops of another tenant", requests.ItemFilter{Stage: &requests.Stage{Name: "ops", TenantID: "t-9"}})
	list("stage developer is pending and empty ladder only", requests.ItemFilter{Stage: &dev}, "bug-urgent")
	list("stage and kind", requests.ItemFilter{Stage: &ops, Kind: support.IntakeFeature}, "feat-1")

	list("decided by ops", requests.ItemFilter{DecidedBy: &ops}, "bug-high")
	list("decided by ops of another tenant", requests.ItemFilter{DecidedBy: &requests.Stage{Name: "ops", TenantID: "t-2"}}, "feat-1")
	list("decided by developer", requests.ItemFilter{DecidedBy: &dev}, "feat-3")
	list("decided by nobody", requests.ItemFilter{DecidedBy: &requests.Stage{Name: "nobody"}})
	list("decided by and state", requests.ItemFilter{DecidedBy: &ops, States: []requests.State{requests.StateDone}})

	bugs := []string{"bug-urgent", "bug-high", "bug-normal-old", "bug-normal-new", "bug-low"}
	// Bugs (by severity) come before features (oldest first) in one result,
	// even when a feature is older than every bug.
	list("bugs before features", requests.ItemFilter{States: []requests.State{requests.StatePending, requests.StateWithDeveloper, requests.StateDone}},
		"bug-urgent", "bug-high", "bug-normal-old", "bug-low", "feat-2", "feat-1")

	list("limit", requests.ItemFilter{Kind: support.IntakeBug, Limit: 2}, bugs[:2]...)
	list("limit and offset", requests.ItemFilter{Kind: support.IntakeBug, Limit: 2, Offset: 2}, bugs[2:4]...)
	list("offset only", requests.ItemFilter{Kind: support.IntakeBug, Offset: 3}, bugs[3:]...)
	list("offset past the end", requests.ItemFilter{Kind: support.IntakeBug, Offset: 9})
}

func jobOrderPerItem(t *testing.T, s requests.Store) {
	// Two jobs of one item in one transaction keep the order of the calls.
	enqueue(t, s, job("a1", "REQ-a"), job("a2", "REQ-a"), job("b1", "REQ-b"))
	enqueue(t, s, job("a3", "REQ-a"))

	j1 := wantClaim(t, s, "w", claimAt, "a1")
	j2 := wantClaim(t, s, "w", claimAt, "b1") // a2 waits for a1; another item does not
	if j2.Seq <= j1.Seq {
		t.Errorf("Seq should follow enqueue order: a1=%d b1=%d", j1.Seq, j2.Seq)
	}
	wantClaim(t, s, "w", claimAt, "")

	finish(t, s, "a1", "w")
	wantClaim(t, s, "w", claimAt, "a2")
	wantClaim(t, s, "w", claimAt, "") // a3 waits for a2
	finish(t, s, "a2", "w")
	wantClaim(t, s, "w", claimAt, "a3")
	finish(t, s, "a3", "w")
	finish(t, s, "b1", "w")
	wantClaim(t, s, "w", claimAt, "")

	// A job that failed without parking still holds its item's later jobs.
	enqueue(t, s, job("c1", "REQ-c"), job("c2", "REQ-c"))
	wantClaim(t, s, "w", claimAt, "c1")
	retryAt := claimAt.Add(10 * time.Minute)
	if err := s.FailJob(context.Background(), "c1", "w", "boom", retryAt, false); err != nil {
		t.Fatal(err)
	}
	wantClaim(t, s, "w", claimAt.Add(time.Minute), "")
	wantClaim(t, s, "w", retryAt, "c1")
}

func jobRunAt(t *testing.T, s requests.Store) {
	later := job("later", "REQ-a")
	later.RunAt = claimAt.Add(time.Hour)
	enqueue(t, s, later)
	wantClaim(t, s, "w", claimAt, "")
	wantClaim(t, s, "w", claimAt.Add(2*time.Hour), "later")
}

func jobLease(t *testing.T, s requests.Store) {
	ctx := context.Background()
	enqueue(t, s, job("j", "REQ-a"))

	got := wantClaim(t, s, "w1", claimAt, "j")
	if got.Holder != "w1" {
		t.Errorf("Holder = %q", got.Holder)
	}
	sameTime(t, "LeaseUntil", claimAt.Add(30*time.Second), got.LeaseUntil)
	if got.Payload != `{"n":"j"}` || got.Kind != requests.JobNotify || got.ItemID != "REQ-a" {
		t.Errorf("claimed job: %+v", *got)
	}

	wantClaim(t, s, "w2", claimAt, "")
	wantClaim(t, s, "w2", claimAt.Add(29*time.Second), "")
	wantClaim(t, s, "w2", claimAt.Add(31*time.Second), "j") // lease passed

	// The first holder no longer owns the job: finishing or failing is ignored.
	finish(t, s, "j", "w1")
	if err := s.FailJob(ctx, "j", "w1", "late", claimAt, true); err != nil {
		t.Fatal(err)
	}
	if p, _ := s.ParkedJobs(ctx); len(p) != 0 {
		t.Errorf("a stale holder parked the job: %v", p)
	}
	wantClaim(t, s, "w3", claimAt.Add(40*time.Second), "") // w2's lease is still live

	finish(t, s, "j", "w2")
	wantClaim(t, s, "w3", claimAt.Add(time.Hour), "")
}

func jobParkAndRetry(t *testing.T, s requests.Store) {
	ctx := context.Background()
	enqueue(t, s, job("p1", "REQ-a"), job("p2", "REQ-a"), job("q1", "REQ-b"))

	wantClaim(t, s, "w", claimAt, "p1")
	if err := s.FailJob(ctx, "p1", "w", "gave up", claimAt, true); err != nil {
		t.Fatal(err)
	}
	parked, err := s.ParkedJobs(ctx)
	if err != nil || len(parked) != 1 {
		t.Fatalf("ParkedJobs: %v, %v", parked, err)
	}
	if p := parked[0]; p.ID != "p1" || !p.Parked || p.LastError != "gave up" || p.Tries != 1 || p.Holder != "" {
		t.Errorf("parked job: %+v", *p)
	}

	// A parked job does not block the item's next job, and is not claimed itself.
	wantClaim(t, s, "w", claimAt, "p2")
	wantClaim(t, s, "w", claimAt, "q1")
	wantClaim(t, s, "w", claimAt, "")
	finish(t, s, "p2", "w")
	finish(t, s, "q1", "w")
	wantClaim(t, s, "w", claimAt, "")

	retryAt := claimAt.Add(time.Minute)
	if err := s.RetryJob(ctx, "p1", retryAt); err != nil {
		t.Fatal(err)
	}
	if parked, _ = s.ParkedJobs(ctx); len(parked) != 0 {
		t.Errorf("still parked after RetryJob: %v", parked)
	}
	got := wantClaim(t, s, "w", retryAt, "p1")
	if got.Tries != 0 || got.Parked {
		t.Errorf("retried job: %+v", *got)
	}
	if err := s.RetryJob(ctx, "no-such-job", retryAt); !errors.Is(err, requests.ErrNotFound) {
		t.Errorf("RetryJob of an unknown job: want ErrNotFound, got %v", err)
	}

	// A failure that is not parked counts a try, keeps the error, and waits for runAt.
	if err := s.FailJob(ctx, "p1", "w", "oops", retryAt.Add(5*time.Minute), false); err != nil {
		t.Fatal(err)
	}
	wantClaim(t, s, "w", retryAt.Add(time.Minute), "")
	got = wantClaim(t, s, "w", retryAt.Add(5*time.Minute), "p1")
	if got.Tries != 1 || got.LastError != "oops" {
		t.Errorf("job after one failure: %+v", *got)
	}
}

func enqueueSameIDOnce(t *testing.T, s requests.Store) {
	ctx := context.Background()
	first := job("dup", "REQ-a")
	first.Payload = `{"which":"first"}`
	second := job("dup", "REQ-a")
	second.Payload = `{"which":"second"}`
	third := job("dup", "REQ-a")
	third.Payload = `{"which":"third"}`

	enqueue(t, s, first)
	enqueue(t, s, second)
	inTx(t, s, func(tx requests.Tx) error {
		if err := tx.Enqueue(ctx, third); err != nil {
			return err
		}
		return tx.Enqueue(ctx, job("dup", "REQ-a"))
	})

	got := wantClaim(t, s, "w", claimAt, "dup")
	if got.Payload != `{"which":"first"}` {
		t.Errorf("the first enqueue should win, got %s", got.Payload)
	}
	finish(t, s, "dup", "w")
	wantClaim(t, s, "w", claimAt, "")
}

func finishedJobIDStaysUsed(t *testing.T, s requests.Store) {
	ctx := context.Background()
	enqueue(t, s, job("once", "REQ-a"))
	wantClaim(t, s, "w", claimAt, "once")
	finish(t, s, "once", "w")
	wantClaim(t, s, "w", claimAt, "")

	// The finished ID is still taken: enqueueing it again changes nothing.
	enqueue(t, s, job("once", "REQ-a"))
	wantClaim(t, s, "w", claimAt.Add(time.Hour), "")
	if p, _ := s.ParkedJobs(ctx); len(p) != 0 {
		t.Errorf("finished job shows as parked: %v", p)
	}

	// A finished job does not hold back its item's later jobs.
	enqueue(t, s, job("next", "REQ-a"))
	wantClaim(t, s, "w", claimAt, "next")
}

func concurrentClaims(t *testing.T, s requests.Store) {
	const jobs, workers = 50, 20
	var batch []*requests.Job
	for k := 0; k < jobs; k++ {
		batch = append(batch, job(fmt.Sprintf("job-%02d", k), fmt.Sprintf("REQ-%02d", k)))
	}
	enqueue(t, s, batch...)

	var (
		mu      sync.Mutex
		claimed = map[string]int{}
		total   int
		wg      sync.WaitGroup
	)
	for w := 0; w < workers; w++ {
		holder := fmt.Sprintf("worker-%d", w)
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				j, err := s.ClaimJob(context.Background(), holder, time.Minute, claimAt)
				if err != nil {
					t.Errorf("ClaimJob: %v", err)
					return
				}
				if j == nil {
					return
				}
				mu.Lock()
				claimed[j.ID]++
				total++
				stop := total > jobs // a store that hands a job out twice must not loop forever
				mu.Unlock()
				if stop {
					return
				}
			}
		}()
	}
	wg.Wait()

	if len(claimed) != jobs {
		t.Errorf("claimed %d distinct jobs, want %d", len(claimed), jobs)
	}
	for id, n := range claimed {
		if n != 1 {
			t.Errorf("job %s claimed %d times", id, n)
		}
	}
}

func boundariesAndMark(t *testing.T, s requests.Store) {
	ctx := context.Background()
	b, err := s.Boundaries(ctx)
	if err != nil || b == nil {
		t.Fatalf("unset Boundaries: %v, %v", b, err)
	}
	if len(b.Allowed) != 0 || len(b.Refused) != 0 || b.Notes != "" {
		t.Errorf("unset Boundaries should be empty: %+v", *b)
	}
	if m, err := s.Mark(ctx); err != nil || !m.IsZero() {
		t.Errorf("unset Mark: %v, %v", m, err)
	}

	want := requests.Boundaries{
		Allowed: []string{"bugs in the checkout", "ஆம்"},
		Refused: []string{"legal advice", "a, comma", `"quote"`},
		Notes:   "Notes ✨\nsecond line",
	}
	inTx(t, s, func(tx requests.Tx) error { return tx.PutBoundaries(ctx, &want) })
	got, _ := s.Boundaries(ctx)
	if fmt.Sprint(got.Allowed) != fmt.Sprint(want.Allowed) || fmt.Sprint(got.Refused) != fmt.Sprint(want.Refused) || got.Notes != want.Notes {
		t.Errorf("Boundaries: want %+v, got %+v", want, *got)
	}
	got.Allowed[0] = "changed"
	if again, _ := s.Boundaries(ctx); again.Allowed[0] != want.Allowed[0] {
		t.Errorf("Boundaries returned a shared slice")
	}

	inTx(t, s, func(tx requests.Tx) error { return tx.PutBoundaries(ctx, &requests.Boundaries{Notes: "only notes"}) })
	got, _ = s.Boundaries(ctx)
	if len(got.Allowed) != 0 || len(got.Refused) != 0 || got.Notes != "only notes" {
		t.Errorf("a second PutBoundaries should replace the first: %+v", *got)
	}

	inTx(t, s, func(tx requests.Tx) error { return tx.SetMark(ctx, t0) })
	m, _ := s.Mark(ctx)
	sameTime(t, "Mark", t0, m)
	inTx(t, s, func(tx requests.Tx) error { return tx.SetMark(ctx, t0.Add(time.Hour)) })
	m, _ = s.Mark(ctx)
	sameTime(t, "Mark after a second SetMark", t0.Add(time.Hour), m)
}

func refusalsNewestFirst(t *testing.T, s requests.Store) {
	ctx := context.Background()
	// Inserted out of order on purpose; ages 0 (oldest) to 4 (newest).
	inTx(t, s, func(tx requests.Tx) error {
		for _, n := range []int{2, 0, 4, 1, 3} {
			r := &requests.Refusal{
				IntakeID: fmt.Sprintf("in-%d", n), TicketID: "tk", Summary: fmt.Sprintf("refusal %d", n),
				Reason: "no", CreatedAt: t0.Add(time.Duration(n) * time.Minute),
			}
			if err := tx.InsertRefusal(ctx, r); err != nil {
				return err
			}
		}
		return nil
	})
	summaries := func(limit, offset int) string {
		t.Helper()
		rs, err := s.Refusals(ctx, limit, offset)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, r := range rs {
			out = append(out, r.Summary)
		}
		return fmt.Sprint(out)
	}
	if got := summaries(0, 0); got != "[refusal 4 refusal 3 refusal 2 refusal 1 refusal 0]" {
		t.Errorf("all: %s", got)
	}
	if got := summaries(2, 1); got != "[refusal 3 refusal 2]" {
		t.Errorf("limit 2 offset 1: %s", got)
	}
	if got := summaries(10, 4); got != "[refusal 0]" {
		t.Errorf("offset 4: %s", got)
	}
	if got := summaries(10, 9); got != "[]" {
		t.Errorf("offset past the end: %s", got)
	}

	// A refusal for a known intake is ignored without an error.
	inTx(t, s, func(tx requests.Tx) error {
		return tx.InsertRefusal(ctx, &requests.Refusal{IntakeID: "in-2", Summary: "again", CreatedAt: t0.Add(time.Hour)})
	})
	if got := summaries(0, 0); got != "[refusal 4 refusal 3 refusal 2 refusal 1 refusal 0]" {
		t.Errorf("after a repeated intake: %s", got)
	}
}

func claimNeedsPositiveLease(t *testing.T, s requests.Store) {
	enqueue(t, s, job("j", "REQ-a"))
	for _, lease := range []time.Duration{0, -time.Second} {
		j, err := s.ClaimJob(context.Background(), "w", lease, claimAt)
		if !errors.Is(err, requests.ErrInvalid) || j != nil {
			t.Errorf("lease %v: want ErrInvalid and no job, got %v, %v", lease, j, err)
		}
	}
	wantClaim(t, s, "w", claimAt, "j") // the job is untouched
}

func concurrentPutDecision(t *testing.T, s requests.Store) {
	ctx := context.Background()
	insertItems(t, s, bareItem("REQ-a", support.IntakeBug, "normal", requests.StatePending, t0))
	stage := requests.Stage{Name: "lead", TenantID: "t-1"}
	var wg sync.WaitGroup
	for n := 0; n < 10; n++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := s.Tx(ctx, func(tx requests.Tx) error {
				return tx.PutDecision(ctx, &requests.Decision{ItemID: "REQ-a", Stage: stage, Choice: "pay", Price: int64(n), By: "u", At: t0})
			})
			if err != nil {
				t.Errorf("PutDecision %d: %v", n, err)
			}
		}()
	}
	wg.Wait()
	decs, err := s.Decisions(ctx, "REQ-a")
	if err != nil || len(decs) != 1 {
		t.Fatalf("want exactly one decision, got %v, %v", decs, err)
	}
}
