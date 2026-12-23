package requests

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/hmmdlthf/golaravel/pkg/support"
)

func i64(v int64) *int64 { return &v }

func TestResolve(t *testing.T) {
	open := func(mod func(*Issue)) *Issue {
		is := &Issue{Number: 3, Open: true}
		if mod != nil {
			mod(is)
		}
		return is
	}
	closed := func(reason string) *Issue { return &Issue{Number: 3, CloseReason: reason} }
	priced := func(amount int64) func(*Issue) {
		return func(is *Issue) { is.Quote = &Quote{Amount: amount, CommentID: 7} }
	}
	item := func(kind string, st State, quote *int64) *Item {
		return &Item{ID: "REQ-1", Kind: kind, State: st, Quote: quote, IssueNumber: 3}
	}
	rejectedByDev := &Item{ID: "REQ-1", Kind: support.IntakeBug, State: StateRejected, RejectedBy: StageDeveloper, IssueNumber: 3}
	declinedItem := func() *Item {
		return &Item{ID: "REQ-1", Kind: support.IntakeFeature, State: StateRejected, RejectedBy: StageDeveloper,
			RejectReason: allDeclined, Quote: i64(500), IssueNumber: 3}
	}
	rejectedAtStage := &Item{ID: "REQ-1", Kind: support.IntakeFeature, State: StateRejected, RejectedBy: "owner", IssueNumber: 3}

	cases := []struct {
		name    string
		item    *Item
		issue   *Issue
		pricing bool
		want    State
		quote   *int64
		note    string
	}{
		{"closed completed", item("bug", StateWithDeveloper, nil), closed("completed"), false, StateDone, nil, ""},
		{"closed not planned", item("bug", StateAccepted, nil), closed("not_planned"), false, StateRejected, nil, ""},
		{"closed other reason", item("feature", StateQuoted, i64(500)), closed(""), true, StateRejected, i64(500), ""},
		{"feature priced quote", item("feature", StateWithDeveloper, nil), open(priced(500)), true, StateQuoted, i64(500), ""},
		{"feature priced from accepted", item("feature", StateAccepted, nil), open(priced(500)), true, StateQuoted, i64(500), ""},
		{"feature same quote again", item("feature", StateQuoted, i64(500)), open(priced(500)), true, StateQuoted, i64(500), ""},
		{"feature new quote", item("feature", StateQuoted, i64(500)), open(priced(900)), true, StateQuoted, i64(900), ""},
		{"agreed at same amount", item("feature", StateAgreed, i64(500)), open(priced(500)), true, StateAgreed, i64(500), ""},
		{"agreed at another amount", item("feature", StateAgreed, i64(500)), open(priced(900)), true, StateAgreed, i64(500), noteQuoteAfterAgreed},
		{"quote on a bug", item("bug", StateWithDeveloper, nil), open(priced(500)), true, StateWithDeveloper, nil, noteQuoteNotApplicable},
		{"quote with pricing off", item("feature", StateWithDeveloper, nil), open(priced(500)), false, StateWithDeveloper, nil, noteQuoteNotApplicable},
		{"quote on a bug with the label", item("bug", StateWithDeveloper, nil), open(func(is *Issue) { priced(500)(is); is.Labels = []string{"accepted"} }), true, StateAccepted, nil, noteQuoteNotApplicable},
		{"free quote on a feature", item("feature", StateWithDeveloper, nil), open(func(is *Issue) { is.Quote = &Quote{Free: true} }), true, StateAccepted, nil, ""},
		{"free quote with pricing off", item("feature", StateWithDeveloper, nil), open(func(is *Issue) { is.Quote = &Quote{Free: true} }), false, StateWithDeveloper, nil, noteQuoteNotApplicable},
		{"accepted label", item("bug", StateWithDeveloper, nil), open(func(is *Issue) { is.Labels = []string{"bug", "Accepted"} }), false, StateAccepted, nil, ""},
		{"label removed", item("bug", StateAccepted, nil), open(func(is *Issue) { is.Labels = []string{"bug"} }), false, StateWithDeveloper, nil, ""},
		{"assigned", item("bug", StateWithDeveloper, nil), open(func(is *Issue) { is.InProgress = true }), false, StateInProgress, nil, ""},
		{"assigned and accepted", item("bug", StateAccepted, nil), open(func(is *Issue) { is.InProgress, is.Labels = true, []string{"accepted"} }), false, StateInProgress, nil, ""},
		{"no longer assigned", item("bug", StateInProgress, nil), open(nil), false, StateWithDeveloper, nil, ""},
		{"assigned while a price waits", item("feature", StateQuoted, i64(500)), open(func(is *Issue) { priced(500)(is); is.InProgress = true }), true, StateQuoted, i64(500), ""},
		{"assigned after done", item("bug", StateInProgress, nil), &Issue{Number: 3, CloseReason: "completed", InProgress: true}, false, StateDone, nil, ""},
		{"nothing special", item("bug", StateWithDeveloper, nil), open(nil), false, StateWithDeveloper, nil, ""},
		{"reopened from done", item("bug", StateDone, nil), open(nil), false, StateWithDeveloper, nil, ""},
		{"reopened from developer rejection", rejectedByDev, open(nil), false, StateWithDeveloper, nil, ""},
		{"closed again after developer rejection", rejectedByDev, closed("not_planned"), false, StateRejected, nil, ""},
		{"rejected at a stage never changes", rejectedAtStage, open(nil), false, StateRejected, nil, ""},
		{"rejected at a stage, issue closed done", rejectedAtStage, closed("completed"), false, StateRejected, nil, ""},
		{"pending never changes", item("feature", StatePending, nil), open(nil), false, StatePending, nil, ""},
		{"merged changes nothing", item("bug", StateMerged, nil), open(nil), false, StateMerged, nil, noteMerged},
		{"merged and closed changes nothing, says nothing", item("bug", StateMerged, nil), closed("completed"), false, StateMerged, nil, ""},
		{"no issue", item("bug", StateWithDeveloper, nil), nil, false, StateWithDeveloper, nil, ""},
		{"all declined, same quote", declinedItem(), open(priced(500)), true, StateRejected, i64(500), ""},
		{"all declined, same quote and the label", declinedItem(), open(func(is *Issue) { priced(500)(is); is.Labels = []string{"Accepted"} }), true, StateAccepted, i64(500), ""},
		{"all declined, free quote", declinedItem(), open(func(is *Issue) { is.Quote = &Quote{Free: true} }), true, StateAccepted, i64(500), ""},
		{"all declined, another amount", declinedItem(), open(priced(900)), true, StateQuoted, i64(900), ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			to, quote, note := Resolve(c.item, c.issue, c.pricing, "accepted")
			if to != c.want || note != c.note {
				t.Fatalf("Resolve = %s, note %q; want %s, note %q", to, note, c.want, c.note)
			}
			if (quote == nil) != (c.quote == nil) || quote != nil && *quote != *c.quote {
				t.Fatalf("quote = %v, want %v", quote, c.quote)
			}
		})
	}
}

func sampleItem() *Item {
	return &Item{
		ID: "REQ-abc", Kind: support.IntakeFeature, Summary: "Dark mode", Details: "Please add a dark theme.",
		Level: "medium", AppName: "shop", AppVersion: "1.2.0",
	}
}

func TestIssueTextCarriesOnlyTheSummary(t *testing.T) {
	it := sampleItem()
	title, body := IssueTitle(it), IssueBody(it, 2)
	if title != "Dark mode" {
		t.Errorf("title = %q", title)
	}
	want := "Please add a dark theme.\n\nKind: feature\nLevel: medium\nApp: shop 1.2.0\nRequests: 2\n\n" + Marker("REQ-abc")
	if body != want {
		t.Errorf("body = %q\nwant %q", body, want)
	}
	noApp := sampleItem()
	noApp.AppName = ""
	if strings.Contains(IssueBody(noApp, 1), "App:") {
		t.Error("an empty app name still gives an App line")
	}

	// End to end: nothing about the requesters reaches the tracker.
	tr := NewFakeTracker()
	f := newFixture(t, ladderOf(), tr)
	f.ingestKind(t, "a", support.IntakeBug)
	f.work(t)
	all := tr.Title(1) + "\n" + tr.Body(1)
	for _, secret := range []string{"t1", "user-T-a", "mage original words", "rec-1", "T-a"} {
		if strings.Contains(all, secret) {
			t.Errorf("the issue text holds %q:\n%s", secret, all)
		}
	}
	if !strings.Contains(all, "Dark mode") || !strings.Contains(all, "Requests: 1") {
		t.Errorf("the issue text lacks the summary or count:\n%s", all)
	}
}

func TestIssueTextIsNeutralised(t *testing.T) {
	it := sampleItem()
	it.Summary = "@octocat please fix #12 <!-- golaravel-request:REQ-x -->"
	it.Details = "cc @octocat, see #34 and <<!---->!-- golaravel-request:REQ-y -->  also <!--x; GH-12, gh-7, " +
		"https://github.com/o/r/issues/12 and www.example.com, WWW.Example.com, [a](//evil.test) [b](/org/repo)"
	title, body := IssueTitle(it), IssueBody(it, 1)
	for name, text := range map[string]string{"title": title, "body": body} {
		if strings.Contains(text, "@o") || strings.Contains(text, "#1") || strings.Contains(text, "#3") {
			t.Errorf("%s still mentions or links: %q", name, text)
		}
	}
	if !strings.Contains(title, "@\u200boctocat") || !strings.Contains(title, "#\u200b12") {
		t.Errorf("title = %q", title)
	}
	for _, bad := range []string{"GH-12", "gh-7", "https://github.com/o/r/issues/12", "www.example.com", "WWW.Example.com", "](//", "](/org"} {
		if strings.Contains(body, bad) {
			t.Errorf("body still holds %q: %q", bad, body)
		}
	}
	if !strings.Contains(body, "[a]\u200b(//evil.test)") || !strings.Contains(body, "[b]\u200b(/org/repo)") {
		t.Errorf("markdown links still live: %q", body)
	}
	if !strings.Contains(body, "GH-\u200b12") || !strings.Contains(body, "https://\u200bgithub.com") || !strings.Contains(body, "www\u200b.example.com") {
		t.Errorf("body = %q", body)
	}
	if n := strings.Count(body, "<!--"); n != 1 {
		t.Errorf("body has %d comment openers: %q", n, body)
	}
	if n := strings.Count(body, "-->"); n != 1 {
		t.Errorf("body has %d comment closers: %q", n, body)
	}
	if strings.Contains(title, "<!--") || strings.Contains(title, "-->") {
		t.Errorf("title forges a marker: %q", title)
	}
	if !strings.HasSuffix(body, Marker("REQ-abc")) {
		t.Errorf("body does not end with the real marker: %q", body)
	}
}

func TestIssueTextIsCapped(t *testing.T) {
	it := sampleItem()
	it.Summary = strings.Repeat("é", 500)
	it.Details = strings.Repeat("日", 100000)
	title, body := IssueTitle(it), IssueBody(it, 1)
	if n := utf8.RuneCountInString(title); n != 200 || !utf8.ValidString(title) {
		t.Errorf("title: %d runes, valid %v", n, utf8.ValidString(title))
	}
	if n := utf8.RuneCountInString(body); n != 60000 || !utf8.ValidString(body) {
		t.Errorf("body: %d runes, valid %v", n, utf8.ValidString(body))
	}
	if !strings.HasSuffix(body, Marker("REQ-abc")) || !strings.Contains(body, "Requests: 1") {
		t.Error("the marker or the facts were cut")
	}
	// Neutralising comes before cutting: a cut cannot leave half a marker.
	it.Details = strings.Repeat("@", 100000)
	body = IssueBody(it, 1)
	if utf8.RuneCountInString(body) > 60000 || !strings.HasSuffix(body, Marker("REQ-abc")) {
		t.Error("the neutralised details broke the cap")
	}
}

// flakyStore fails the next n transactions after arm is called.
type flakyStore struct {
	*MemoryStore
	mu   sync.Mutex
	fail int
}

func (s *flakyStore) arm(n int) { s.mu.Lock(); s.fail = n; s.mu.Unlock() }

func (s *flakyStore) Tx(ctx context.Context, fn func(Tx) error) error {
	s.mu.Lock()
	failing := s.fail > 0
	if failing {
		s.fail--
	}
	s.mu.Unlock()
	if failing {
		return errors.New("store down")
	}
	return s.MemoryStore.Tx(ctx, fn)
}

func trackerFixture(t *testing.T) (*fixture, *FakeTracker) {
	t.Helper()
	tr := NewFakeTracker()
	f := newFixture(t, ladderOf(), tr)
	f.q.retryDelays = nil // retry at once
	return f, tr
}

func (f *fixture) itemOf(t *testing.T, intakeID string) *Item {
	t.Helper()
	src, err := f.store.SourceByIntake(context.Background(), intakeID)
	if err != nil {
		t.Fatal(err)
	}
	it, err := f.store.Item(context.Background(), src.ItemID)
	if err != nil {
		t.Fatal(err)
	}
	return it
}

// synced ingests a bug, runs the worker so it has issue 1, and returns it.
func syncedBug(t *testing.T) (*fixture, *FakeTracker, *Item) {
	t.Helper()
	f, tr := trackerFixture(t)
	f.ingestKind(t, "a", support.IntakeBug)
	f.work(t)
	it := f.itemOf(t, "a")
	if it.IssueNumber != 1 || it.IssueURL != "https://tracker.test/issues/1" {
		t.Fatalf("issue not stored: %d %q", it.IssueNumber, it.IssueURL)
	}
	return f, tr, it
}

func TestIssueCreatedWithLabels(t *testing.T) {
	f, tr, it := syncedBug(t)
	is, _ := tr.Get(context.Background(), 1)
	if len(is.Labels) != 2 || is.Labels[0] != "bug" || is.Labels[1] != "medium" {
		t.Errorf("labels = %v", is.Labels)
	}
	if want := it.CreatedAt.Add(-time.Minute); !tr.LastSince().Equal(want) {
		t.Errorf("Find since = %v, want %v", tr.LastSince(), want)
	}
	if tr.Title(1) != "Dark mode" {
		t.Errorf("title = %q", tr.Title(1))
	}
	_ = f
}

func TestIssueCreatedOnce(t *testing.T) {
	tr := NewFakeTracker()
	f := newFixture(t, ladderOf(), tr)
	fs := &flakyStore{MemoryStore: f.store}
	f.q.cfg.Store = fs
	f.q.retryDelays = nil
	f.ingestKind(t, "a", support.IntakeBug)

	// Let the issue be made, but fail the write that stores its number.
	orig := f.q.handlers[JobIssueCreate]
	f.q.handlers[JobIssueCreate] = func(ctx context.Context, j *Job) error {
		fs.arm(1)
		return orig(ctx, j)
	}
	ctx := context.Background()
	job, err := f.store.ClaimJob(ctx, "w", time.Minute, f.now)
	for err == nil && job != nil && job.Kind != JobIssueCreate {
		_ = f.store.FinishJob(ctx, job.ID, "w")
		job, err = f.store.ClaimJob(ctx, "w", time.Minute, f.now)
	}
	if err != nil || job == nil {
		t.Fatalf("no create job: %v", err)
	}
	if err := f.q.callHandler(ctx, job); err == nil {
		t.Fatal("the failing store did not fail the job")
	}
	if got := f.itemOf(t, "a"); got.IssueNumber != 0 {
		t.Fatalf("issue stored despite the failure: %d", got.IssueNumber)
	}
	f.q.handlers[JobIssueCreate] = orig
	if err := f.q.callHandler(ctx, job); err != nil {
		t.Fatal(err)
	}
	if n := tr.Count("create"); n != 1 {
		t.Errorf("Create called %d times, calls %v", n, tr.Calls())
	}
	if got := f.itemOf(t, "a"); got.IssueNumber != 1 {
		t.Errorf("issue number = %d", got.IssueNumber)
	}
	// Running the same job a third time changes nothing.
	if err := f.q.callHandler(ctx, job); err != nil {
		t.Fatal(err)
	}
	if n := tr.Count("create"); n != 1 {
		t.Errorf("Create called %d times after a rerun", n)
	}
}

func TestTrackerDownLosesNothing(t *testing.T) {
	f, tr := trackerFixture(t)
	tr.FailNext("create", 3)
	errs := f.errors()
	f.ingestKind(t, "a", support.IntakeBug)
	f.work(t)
	if got := f.itemOf(t, "a"); got.IssueNumber != 1 {
		t.Fatalf("no issue after the tracker came back: %d, calls %v", got.IssueNumber, tr.Calls())
	}
	if n := tr.Count("create"); n != 4 {
		t.Errorf("Create called %d times", n)
	}
	if len(*errs) != 3 {
		t.Errorf("%d error events, want 3", len(*errs))
	}
}

func TestIssueCreateSkips(t *testing.T) {
	t.Run("rejected by the developer before the job ran", func(t *testing.T) {
		f, tr := trackerFixture(t)
		f.ingestKind(t, "a", support.IntakeBug)
		it := f.itemOf(t, "a")
		f.q.cfg.Tracker = nil
		if err := f.q.DeveloperReject(context.Background(), dev, it.ID, "no"); err != nil {
			t.Fatal(err)
		}
		f.q.cfg.Tracker = tr
		f.work(t)
		if len(tr.Calls()) != 0 || f.itemOf(t, "a").IssueNumber != 0 {
			t.Errorf("tracker was called: %v", tr.Calls())
		}
	})
	t.Run("merged", func(t *testing.T) {
		f, tr := trackerFixture(t)
		f.ingestKind(t, "a", support.IntakeBug)
		it := f.itemOf(t, "a")
		it.State, it.MergedInto = StateMerged, "REQ-other"
		if err := f.store.Tx(context.Background(), func(tx Tx) error { return tx.UpdateItem(context.Background(), it) }); err != nil {
			t.Fatal(err)
		}
		f.work(t)
		if len(tr.Calls()) != 0 {
			t.Errorf("tracker was called: %v", tr.Calls())
		}
	})
	t.Run("already has an issue", func(t *testing.T) {
		f, tr, it := syncedBug(t)
		enqueueJob(t, f, it.ID, JobIssueCreate, "{}")
		f.work(t)
		if n := tr.Count("create"); n != 1 {
			t.Errorf("Create called %d times", n)
		}
	})
}

var jobSeq int

func enqueueJob(t *testing.T, f *fixture, itemID, kind, payload string) {
	t.Helper()
	jobSeq++
	err := f.store.Tx(context.Background(), func(tx Tx) error {
		return tx.Enqueue(context.Background(), &Job{ID: fmt.Sprintf("JOB-test-%d", jobSeq), ItemID: itemID, Kind: kind, Payload: payload, RunAt: f.now})
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestIssueJobsAreSafeToRunTwice(t *testing.T) {
	f, tr, it := syncedBug(t)
	f.setState(t, it.ID, StateAgreed)
	for i := 0; i < 2; i++ {
		enqueueJob(t, f, it.ID, JobIssueUpdate, "{}")
		enqueueJob(t, f, it.ID, JobIssueLabel, `{"label":"agreed"}`)
		f.work(t)
	}
	f.setState(t, it.ID, StateRejected)
	for i := 0; i < 2; i++ {
		enqueueJob(t, f, it.ID, JobIssueUpdate, "{}")
		enqueueJob(t, f, it.ID, JobIssueLabel, `{"label":"agreed"}`)
		enqueueJob(t, f, it.ID, JobIssueClose, `{"reason":"not_planned"}`)
		f.work(t)
	}
	is, _ := tr.Get(context.Background(), 1)
	if is.Open || is.CloseReason != "not_planned" {
		t.Errorf("issue not closed: %+v", is)
	}
	n := 0
	for _, l := range is.Labels {
		if l == "agreed" {
			n++
		}
	}
	if n != 1 {
		t.Errorf("label agreed %d times in %v", n, is.Labels)
	}
	if n := tr.Count("close"); n != 1 {
		t.Errorf("Close called %d times", n)
	}
	if !strings.Contains(tr.Body(1), "Requests: 1") {
		t.Errorf("body = %q", tr.Body(1))
	}
}

func TestStaleCloseAndAgreedLabelDoNothing(t *testing.T) {
	f, tr, it := syncedBug(t)
	// Queued while the item was rejected or agreed; it has moved on since.
	f.setState(t, it.ID, StateQuoted)
	enqueueJob(t, f, it.ID, JobIssueClose, `{"reason":"not_planned"}`)
	enqueueJob(t, f, it.ID, JobIssueLabel, `{"label":"agreed"}`)
	f.work(t)
	is, _ := tr.Get(context.Background(), 1)
	if !is.Open || hasLabel(is, "agreed") || tr.Count("close") != 0 || tr.Count("label") != 0 {
		t.Fatalf("stale jobs reached the tracker: %+v, calls %v", is, tr.Calls())
	}
	// Another label is still added whatever the state.
	enqueueJob(t, f, it.ID, JobIssueLabel, `{"label":"planned"}`)
	f.work(t)
	if is, _ := tr.Get(context.Background(), 1); !hasLabel(is, "planned") {
		t.Fatalf("labels = %v", is.Labels)
	}
}

// mergingTracker merges the item while its issue is being created.
type mergingTracker struct {
	*FakeTracker
	merge func()
}

func (m *mergingTracker) Create(ctx context.Context, in NewIssue) (*Issue, error) {
	if m.merge != nil {
		m.merge()
		m.merge = nil
	}
	return m.FakeTracker.Create(ctx, in)
}

func TestItemMergedWhileItsIssueIsCreatedGetsItClosed(t *testing.T) {
	ctx := context.Background()
	fake := NewFakeTracker()
	mt := &mergingTracker{FakeTracker: fake}
	f := newFixture(t, ladderOf(), mt)
	f.q.retryDelays = nil
	f.ingestKind(t, "w", support.IntakeBug)
	f.work(t) // the survivor gets issue 1
	w := f.itemOf(t, "w")
	f.ingestKind(t, "a", support.IntakeBug)
	a := f.itemOf(t, "a")
	mt.merge = func() {
		a.State, a.MergedInto = StateMerged, w.ID
		if err := f.store.Tx(ctx, func(tx Tx) error { return tx.UpdateItem(ctx, a) }); err != nil {
			t.Error(err)
		}
	}
	f.work(t)
	got := f.itemOf(t, "a")
	if got.State != StateMerged || got.IssueNumber != 2 {
		t.Fatalf("item = %s, issue %d", got.State, got.IssueNumber)
	}
	is, _ := fake.Get(ctx, 2)
	if is.Open || is.CloseReason != "not_planned" {
		t.Fatalf("issue 2 not closed: %+v", is)
	}
	if c := fake.Comments(2); len(c) != 1 || c[0] != "Duplicate of #1. This request was merged into it." {
		t.Fatalf("comments = %q", c)
	}
}

func TestIssueJobsCreateTheIssueFirst(t *testing.T) {
	for _, kind := range []string{JobIssueUpdate, JobIssueComment, JobIssueLabel} {
		t.Run(kind, func(t *testing.T) {
			f, tr := trackerFixture(t)
			f.ingestKind(t, "a", support.IntakeBug)
			it := f.itemOf(t, "a")
			// The create job is behind the other one for this item only if it
			// was lost: drop it by finishing it without running.
			ctx := context.Background()
			j, _ := f.store.ClaimJob(ctx, "w", time.Minute, f.now)
			for j != nil {
				_ = f.store.FinishJob(ctx, j.ID, "w")
				j, _ = f.store.ClaimJob(ctx, "w", time.Minute, f.now)
			}
			enqueueJob(t, f, it.ID, kind, `{"text":"hello","label":"x"}`)
			f.work(t)
			if got := f.itemOf(t, "a"); got.IssueNumber != 1 {
				t.Fatalf("no issue, calls %v", tr.Calls())
			}
			if tr.Count("create") != 1 {
				t.Errorf("calls %v", tr.Calls())
			}
		})
	}
}

func TestSyncIssueMoves(t *testing.T) {
	ctx := context.Background()
	f, tr, it := syncedBug(t)
	step := func(name string, mod func(*Issue), want State, reason, notice string) {
		t.Helper()
		tr.Set(1, mod)
		if err := f.q.SyncIssue(ctx, 1); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		f.work(t)
		got := f.itemOf(t, "a")
		if got.State != want {
			t.Fatalf("%s: state = %s, want %s", name, got.State, want)
		}
		h := f.history(t, it.ID)
		last := h[len(h)-1]
		if last.To != want || last.By != "github" {
			t.Errorf("%s: history = %+v", name, last)
		}
		if reason != "" && got.RejectReason != reason {
			t.Errorf("%s: reject reason = %q, want %q", name, got.RejectReason, reason)
		}
		if want == StateRejected && (got.RejectedBy != StageDeveloper) {
			t.Errorf("%s: rejected by %q", name, got.RejectedBy)
		}
		if want != StateRejected && (got.RejectedBy != "" || got.RejectReason != "") {
			t.Errorf("%s: stale rejection %q %q", name, got.RejectedBy, got.RejectReason)
		}
		notices := strings.Join(f.notices(t, "a"), "\n")
		if notice != "" && !strings.Contains(notices, notice) {
			t.Errorf("%s: no notice %q in\n%s", name, notice, notices)
		}
	}
	step("label added", func(is *Issue) { is.Labels = append(is.Labels, "accepted") }, StateAccepted, "", "was accepted and is planned")
	step("label removed", func(is *Issue) { is.Labels = []string{"bug"} }, StateWithDeveloper, "", "")
	step("someone assigned", func(is *Issue) { is.InProgress = true }, StateInProgress, "", "has started")
	step("nobody assigned", func(is *Issue) { is.InProgress = false }, StateWithDeveloper, "", "")
	step("labelled in progress", func(is *Issue) { is.Labels = append(is.Labels, "In Progress") }, StateInProgress, "", "")
	step("closed completed", func(is *Issue) { is.Open, is.CloseReason = false, "completed" }, StateDone, "", "is done")
	step("reopened", func(is *Issue) { is.Labels, is.Open, is.CloseReason = []string{"bug"}, true, "" }, StateWithDeveloper, "", "")
	step("closed with a reason", func(is *Issue) { is.Open, is.CloseReason, is.Reason = false, "not_planned", "too niche" }, StateRejected,
		"The developer closed this request. too niche", "Reason: The developer closed this request. too niche")
	step("reopened again", func(is *Issue) { is.Open, is.CloseReason, is.Reason = true, "", "" }, StateWithDeveloper, "", "")
	step("closed without a reason", func(is *Issue) { is.Open, is.CloseReason = false, "not_planned" }, StateRejected,
		"The developer closed this request.", "Reason: The developer closed this request.")
	step("done after rejection", func(is *Issue) { is.CloseReason = "completed" }, StateDone, "", "")
}

func TestSyncIssueUnknownOrUntrackedIsNoError(t *testing.T) {
	f, _, _ := syncedBug(t)
	if err := f.q.SyncIssue(context.Background(), 99); err != nil {
		t.Errorf("unknown issue: %v", err)
	}
	g := newFixture(t, ladderOf(), nil)
	if err := g.q.SyncIssue(context.Background(), 1); err != nil {
		t.Errorf("no tracker: %v", err)
	}
}

func TestSameFactsTwiceChangeNothing(t *testing.T) {
	ctx := context.Background()
	f, tr, it := syncedBug(t)
	tr.Set(1, func(is *Issue) { is.Open, is.CloseReason = false, "completed" })
	var events []*ItemChangedEvent
	f.q.OnEvent(func(ev any) {
		if e, ok := ev.(*ItemChangedEvent); ok {
			events = append(events, e)
		}
	})
	for i := 0; i < 2; i++ {
		if err := f.q.SyncIssue(ctx, 1); err != nil {
			t.Fatal(err)
		}
	}
	f.work(t)
	if h := f.history(t, it.ID); len(h) != 2 { // the chat row and one github row
		t.Errorf("history has %d rows: %+v", len(h), h)
	}
	if len(events) != 1 {
		t.Errorf("%d events", len(events))
	}
	if n := strings.Count(strings.Join(f.notices(t, "a"), "\n"), "is done"); n != 1 {
		t.Errorf("done notice posted %d times", n)
	}
}

func TestSyncRepairsAMissedEvent(t *testing.T) {
	ctx := context.Background()
	f, tr, _ := syncedBug(t)
	f.ingestKind(t, "b", support.IntakeBug)
	f.work(t) // issue 2
	tr.Set(1, func(is *Issue) { is.Open, is.CloseReason = false, "completed" })
	n, err := f.q.Sync(ctx)
	if err != nil || n != 1 {
		t.Fatalf("Sync = %d, %v", n, err)
	}
	if got := f.itemOf(t, "a").State; got != StateDone {
		t.Errorf("state = %s", got)
	}
	if got := f.itemOf(t, "b").State; got != StateWithDeveloper {
		t.Errorf("untouched item moved to %s", got)
	}
	if n, err = f.q.Sync(ctx); err != nil || n != 0 {
		t.Errorf("second Sync = %d, %v", n, err)
	}
	// An item nobody touched for 90 days is left alone.
	tr.Set(2, func(is *Issue) { is.Open, is.CloseReason = false, "completed" })
	f.now = f.now.Add(91 * 24 * time.Hour)
	if n, err = f.q.Sync(ctx); err != nil || n != 0 {
		t.Errorf("Sync after 91 days = %d, %v", n, err)
	}
}

func TestSyncLeavesEndedItemsAfterAWeek(t *testing.T) {
	ctx := context.Background()
	f, tr, _ := syncedBug(t)
	f.ingestKind(t, "b", support.IntakeBug)
	f.work(t) // issue 2
	tr.Set(1, func(is *Issue) { is.Open, is.CloseReason = false, "completed" })
	if n, err := f.q.Sync(ctx); err != nil || n != 1 {
		t.Fatalf("Sync = %d, %v", n, err)
	}
	f.now = f.now.Add(8 * 24 * time.Hour)
	tr.Set(1, func(is *Issue) { is.Open, is.CloseReason = true, "" })
	tr.Set(2, func(is *Issue) { is.Labels = append(is.Labels, "accepted") })
	before := tr.Count("get")
	n, err := f.q.Sync(ctx)
	if err != nil || n != 1 {
		t.Fatalf("Sync after 8 days = %d, %v", n, err)
	}
	if got := f.itemOf(t, "a").State; got != StateDone {
		t.Errorf("done item older than a week was synced: %s", got)
	}
	if got := f.itemOf(t, "b").State; got != StateAccepted {
		t.Errorf("open item was not synced: %s", got)
	}
	if n := tr.Count("get") - before; n != 1 {
		t.Errorf("%d issues read, want 1: %v", n, tr.Calls())
	}
	// SyncIssue (a webhook) still applies it.
	if err := f.q.SyncIssue(ctx, 1); err != nil {
		t.Fatal(err)
	}
	if got := f.itemOf(t, "a").State; got != StateWithDeveloper {
		t.Errorf("webhook sync: %s", got)
	}
}

func TestSyncOneFailureDoesNotStopTheRest(t *testing.T) {
	ctx := context.Background()
	f, tr, _ := syncedBug(t)
	f.ingestKind(t, "b", support.IntakeBug)
	f.work(t)
	for _, n := range []int{1, 2} { // whichever Sync reads first fails; the other still moves
		tr.Set(n, func(is *Issue) { is.Open, is.CloseReason = false, "completed" })
	}
	errs := f.errors()
	tr.FailNext("get", 1)
	n, err := f.q.Sync(ctx)
	if err == nil {
		t.Fatal("the first error was not returned")
	}
	if n != 1 {
		t.Errorf("changed = %d", n)
	}
	if len(*errs) != 1 || (*errs)[0].Op != "tracker" {
		t.Errorf("errors = %+v", *errs)
	}
}

func TestSyncQuotedFeature(t *testing.T) {
	ctx := context.Background()
	f, tr := trackerFixture(t)
	f.q.cfg.Pricing.Enabled = true
	f.ingestKind(t, "f", support.IntakeFeature)
	f.work(t)
	tr.Set(1, func(is *Issue) { is.Quote = &Quote{Amount: 500, CommentID: 5} })
	if err := f.q.SyncIssue(ctx, 1); err != nil {
		t.Fatal(err)
	}
	it := f.itemOf(t, "f")
	if it.State != StateQuoted || it.Quote == nil || *it.Quote != 500 {
		t.Fatalf("item = %s %v", it.State, it.Quote)
	}
	tr.Set(1, func(is *Issue) { is.Quote = &Quote{Amount: 700, CommentID: 6} })
	if err := f.q.SyncIssue(ctx, 1); err != nil {
		t.Fatal(err)
	}
	it = f.itemOf(t, "f")
	if it.State != StateQuoted || *it.Quote != 700 {
		t.Fatalf("item = %s %v", it.State, *it.Quote)
	}
	if h := f.history(t, it.ID); len(h) != 3 { // chat, quoted, new quote
		t.Errorf("history rows = %d", len(h))
	}
	tr.Set(1, func(is *Issue) { is.Quote = &Quote{Free: true, CommentID: 7} })
	if err := f.q.SyncIssue(ctx, 1); err != nil {
		t.Fatal(err)
	}
	if got := f.itemOf(t, "f").State; got != StateAccepted {
		t.Errorf("free quote: state = %s", got)
	}
}

func TestNoteCommentPostedOnce(t *testing.T) {
	ctx := context.Background()
	f, tr, _ := syncedBug(t)
	tr.Set(1, func(is *Issue) { is.Quote = &Quote{Amount: 500, CommentID: 9} })
	for i := 0; i < 3; i++ {
		if _, err := f.q.Sync(ctx); err != nil {
			t.Fatal(err)
		}
		f.work(t)
	}
	c := tr.Comments(1)
	if len(c) != 1 || c[0] != "Quotes are not enabled for this request, so the /quote was ignored." {
		t.Errorf("comments = %q", c)
	}
	if got := f.itemOf(t, "a").State; got != StateWithDeveloper {
		t.Errorf("state = %s", got)
	}
	// Another quote comment is another note.
	tr.Set(1, func(is *Issue) { is.Quote = &Quote{Amount: 600, CommentID: 10} })
	if _, err := f.q.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	f.work(t)
	if c := tr.Comments(1); len(c) != 2 {
		t.Errorf("comments = %q", c)
	}
}

func TestQuoteAfterAgreedNote(t *testing.T) {
	ctx := context.Background()
	f, tr := trackerFixture(t)
	f.q.cfg.Pricing.Enabled = true
	f.ingestKind(t, "f", support.IntakeFeature)
	f.work(t)
	it := f.itemOf(t, "f")
	it.State, it.Quote = StateAgreed, i64(500)
	if err := f.store.Tx(ctx, func(tx Tx) error { return tx.UpdateItem(ctx, it) }); err != nil {
		t.Fatal(err)
	}
	tr.Set(1, func(is *Issue) { is.Quote = &Quote{Amount: 900, CommentID: 3} })
	for i := 0; i < 2; i++ {
		if _, err := f.q.Sync(ctx); err != nil {
			t.Fatal(err)
		}
		f.work(t)
	}
	c := tr.Comments(1)
	if len(c) != 1 || !strings.Contains(c[0], "already agreed at another price") {
		t.Errorf("comments = %q", c)
	}
	if got := f.itemOf(t, "f"); got.State != StateAgreed || *got.Quote != 500 {
		t.Errorf("item = %s %d", got.State, *got.Quote)
	}
}

func TestMergedItemIssueGetsALink(t *testing.T) {
	ctx := context.Background()
	f, tr, a := syncedBug(t)
	f.ingestKind(t, "b", support.IntakeBug)
	f.work(t) // issue 2
	b := f.itemOf(t, "b")
	b.State, b.MergedInto = StateMerged, a.ID
	if err := f.store.Tx(ctx, func(tx Tx) error { return tx.UpdateItem(ctx, b) }); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		if err := f.q.SyncIssue(ctx, 2); err != nil {
			t.Fatal(err)
		}
		f.work(t)
	}
	c := tr.Comments(2)
	if len(c) != 1 || c[0] != "This request was merged into #1." {
		t.Errorf("comments = %q", c)
	}
	if got := f.itemOf(t, "b").State; got != StateMerged {
		t.Errorf("state = %s", got)
	}
	// Sync leaves merged items out; closing their issue changes nothing.
	tr.Set(2, func(is *Issue) { is.Open, is.CloseReason = false, "completed" })
	if err := f.q.SyncIssue(ctx, 2); err != nil {
		t.Fatal(err)
	}
	if got := f.itemOf(t, "b").State; got != StateMerged {
		t.Errorf("state = %s", got)
	}
}

func TestMergedNoteWithoutSurvivorIssue(t *testing.T) {
	ctx := context.Background()
	f, tr, a := syncedBug(t)
	a.State, a.MergedInto = StateMerged, "REQ-missing"
	if err := f.store.Tx(ctx, func(tx Tx) error { return tx.UpdateItem(ctx, a) }); err != nil {
		t.Fatal(err)
	}
	if err := f.q.SyncIssue(ctx, 1); err != nil {
		t.Fatal(err)
	}
	f.work(t)
	if c := tr.Comments(1); len(c) != 1 || c[0] != "This request was merged into another request." {
		t.Errorf("comments = %q", c)
	}
}

func TestIssueTitleIsNeverEmpty(t *testing.T) {
	for _, sum := range []string{"", "  \n\t "} {
		it := sampleItem()
		it.Summary = sum
		if got := IssueTitle(it); got != "Request" {
			t.Errorf("title of %q = %q", sum, got)
		}
	}
}

// pricedFeature has a feature quoted at 500 with pricing on, then pricing off.
func pricedFeature(t *testing.T, as State) (*fixture, *FakeTracker) {
	t.Helper()
	ctx := context.Background()
	f, tr := trackerFixture(t)
	f.q.cfg.Pricing.Enabled = true
	f.ingestKind(t, "f", support.IntakeFeature)
	f.work(t)
	tr.Set(1, func(is *Issue) { is.Quote = &Quote{Amount: 500, CommentID: 5} })
	if err := f.q.SyncIssue(ctx, 1); err != nil {
		t.Fatal(err)
	}
	if as == StateAgreed {
		it := f.itemOf(t, "f")
		it.State = StateAgreed
		if err := f.store.Tx(ctx, func(tx Tx) error { return tx.UpdateItem(ctx, it) }); err != nil {
			t.Fatal(err)
		}
	}
	if got := f.itemOf(t, "f"); got.State != as || got.Quote == nil || *got.Quote != 500 {
		t.Fatalf("setup: %s %v", got.State, got.Quote)
	}
	return f, tr
}

func TestClosedIssueEndsAPricedItemWhenPricingIsOff(t *testing.T) {
	ctx := context.Background()
	for _, from := range []State{StateQuoted, StateAgreed} {
		for _, c := range []struct {
			reason string
			want   State
			notice string
		}{{"completed", StateDone, "is done"}, {"not_planned", StateRejected, "was declined"}} {
			t.Run(string(from)+" "+c.reason, func(t *testing.T) {
				f, tr := pricedFeature(t, from)
				f.q.cfg.Pricing.Enabled = false
				tr.Set(1, func(is *Issue) { is.Open, is.CloseReason = false, c.reason })
				if n, err := f.q.Sync(ctx); err != nil || n != 1 {
					t.Fatalf("Sync = %d, %v", n, err)
				}
				f.work(t)
				got := f.itemOf(t, "f")
				if got.State != c.want || got.Quote != nil {
					t.Errorf("item = %s %v", got.State, got.Quote)
				}
				if n := strings.Count(strings.Join(f.notices(t, "f"), "\n"), c.notice); n != 1 {
					t.Errorf("notice %q posted %d times", c.notice, n)
				}
				if n, err := f.q.Sync(ctx); err != nil || n != 0 {
					t.Errorf("second Sync = %d, %v", n, err)
				}
			})
		}
	}
}

func TestAgreedItemWithAFreeQuoteIsAccepted(t *testing.T) {
	f, tr := pricedFeature(t, StateAgreed)
	tr.Set(1, func(is *Issue) { is.Quote = &Quote{Free: true, CommentID: 6} })
	if err := f.q.SyncIssue(context.Background(), 1); err != nil {
		t.Fatal(err)
	}
	f.work(t)
	got := f.itemOf(t, "f")
	if got.State != StateAccepted || got.Quote != nil {
		t.Errorf("item = %s %v", got.State, got.Quote)
	}
	if !strings.Contains(strings.Join(f.notices(t, "f"), "\n"), "was accepted and is planned") {
		t.Error("no accepted notice")
	}
}

func TestQuotedItemBackToTheLabelPathLosesItsQuote(t *testing.T) {
	for name, mod := range map[string]func(*Issue){
		"label":   func(is *Issue) { is.Quote, is.Labels = nil, []string{"accepted"} },
		"nothing": func(is *Issue) { is.Quote = nil },
	} {
		t.Run(name, func(t *testing.T) {
			f, tr := pricedFeature(t, StateQuoted)
			tr.Set(1, mod)
			if err := f.q.SyncIssue(context.Background(), 1); err != nil {
				t.Fatal(err)
			}
			want := StateWithDeveloper
			if name == "label" {
				want = StateAccepted
			}
			if got := f.itemOf(t, "f"); got.State != want || got.Quote != nil {
				t.Errorf("item = %s %v", got.State, got.Quote)
			}
		})
	}
}

func TestRealMergeIsNotCommentedTwice(t *testing.T) {
	ctx := context.Background()
	f, tr, a := syncedBug(t)
	f.ingestKind(t, "b", support.IntakeBug)
	f.work(t) // issue 2
	b := f.itemOf(t, "b")
	if err := f.q.Merge(ctx, dev, b.ID, a.ID); err != nil {
		t.Fatal(err)
	}
	f.work(t)
	if is, _ := tr.Get(ctx, 2); is.Open {
		t.Fatal("the merge did not close the issue")
	}
	if c := tr.Comments(2); len(c) != 1 || !strings.Contains(c[0], "Duplicate of #1") {
		t.Fatalf("comments = %q", c)
	}
	// The close webhook arrives: no second note.
	if err := f.q.SyncIssue(ctx, 2); err != nil {
		t.Fatal(err)
	}
	f.work(t)
	if c := tr.Comments(2); len(c) != 1 {
		t.Errorf("comments after the webhook = %q", c)
	}
}
