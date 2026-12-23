package requests

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

// Quote is a price the developer set on an issue.
type Quote struct {
	Free      bool
	Amount    int64 // minor units
	CommentID int64
}

// Issue is the state of a tracker issue.
type Issue struct {
	Number      int
	URL         string
	Open        bool
	CloseReason string // "completed" | "not_planned" | ""
	Labels      []string
	InProgress  bool   // someone is assigned to it, so it is being worked on
	Quote       *Quote // the latest trusted /quote, or nil
	Reason      string // text after the closer's last trusted /reason, or ""
}

// NewIssue is an issue to create.
type NewIssue struct {
	Title, Body string
	Labels      []string
}

// Tracker is the developer's issue tracker.
type Tracker interface {
	Find(ctx context.Context, marker string, since time.Time) (*Issue, error) // nil, nil when none
	Create(ctx context.Context, in NewIssue) (*Issue, error)
	Get(ctx context.Context, number int) (*Issue, error)
	Update(ctx context.Context, number int, body string) error
	AddLabel(ctx context.Context, number int, label string) error
	Comment(ctx context.Context, number int, text string) error
	Close(ctx context.Context, number int, reason string) error // "not_planned"
}

// WebhookTracker is an optional extension of a Tracker that reads the
// tracker's webhook calls.
type WebhookTracker interface {
	// Webhook returns the issue a call is about and whether it matters. It
	// returns ErrBadSignature when the call is not signed by the tracker.
	Webhook(h http.Header, body []byte) (issue int, relevant bool, err error)
}

// agreedLabel is the label put on an issue whose price every requester agreed to.
const agreedLabel = "agreed"

// ErrBadSignature is returned by a WebhookTracker for a call it cannot trust.
var ErrBadSignature = errors.New("requests: bad webhook signature")

// ---- issue text ----

const (
	maxTitleRunes = 200
	maxBodyRunes  = 60000
	maxMetaRunes  = 200 // app name and version
	zeroWidth     = '\u200b'
)

// Marker is the hidden line that ties an issue to an item.
func Marker(itemID string) string { return "<!-- golaravel-request:" + itemID + " -->" }

// neutralise makes requester text harmless in a tracker: it cannot mention a
// user, link an issue or forge a marker. Apply it once, before truncating.
func neutralise(s string) string {
	for strings.Contains(s, "<!--") || strings.Contains(s, "-->") {
		s = strings.ReplaceAll(strings.ReplaceAll(s, "<!--", ""), "-->", "")
	}
	rs := []rune(s)
	lower := func(i int) rune { return unicode.ToLower(rs[i]) }
	var sb strings.Builder
	for i, r := range rs {
		sb.WriteRune(r)
		next := i + 1
		digitNext := next < len(rs) && rs[next] >= '0' && rs[next] <= '9'
		switch {
		case r == '@', r == '#' && digitNext, r == ']' && next < len(rs) && rs[next] == '(': // [x](/path)
			sb.WriteRune(zeroWidth)
		case r == '-' && digitNext && i >= 2 && lower(i-2) == 'g' && lower(i-1) == 'h': // GH-12
			sb.WriteRune(zeroWidth)
		case r == '/' && i >= 2 && rs[i-1] == '/' && rs[i-2] == ':': // a URL
			sb.WriteRune(zeroWidth)
		case unicode.ToLower(r) == 'w' && i >= 2 && lower(i-1) == 'w' && lower(i-2) == 'w' && next < len(rs) && rs[next] == '.': // www.
			sb.WriteRune(zeroWidth)
		}
	}
	return sb.String()
}

// truncRunes cuts s to at most n runes.
func truncRunes(s string, n int) string {
	if n <= 0 {
		return ""
	}
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// IssueTitle is the title of the item's issue: its summary, at most 200 runes.
func IssueTitle(i *Item) string {
	t := strings.NewReplacer("\r", " ", "\n", " ").Replace(neutralise(i.Summary))
	if t = truncRunes(t, maxTitleRunes); strings.TrimSpace(t) == "" {
		return "Request"
	}
	return t
}

// IssueBody is the body of the item's issue: the details, the facts about the
// request and the marker, at most 60000 runes. It carries nothing about who
// asked: only the summary, details, kind, level, app and the count.
func IssueBody(i *Item, count int) string {
	var meta strings.Builder
	fmt.Fprintf(&meta, "Kind: %s\nLevel: %s\n", i.Kind, i.Level)
	if name := strings.TrimSpace(i.AppName); name != "" {
		app := truncRunes(neutralise(name), maxMetaRunes)
		if v := truncRunes(neutralise(strings.TrimSpace(i.AppVersion)), maxMetaRunes); v != "" {
			app += " " + v
		}
		meta.WriteString("App: " + app + "\n")
	}
	fmt.Fprintf(&meta, "Requests: %d", count)
	tail := meta.String() + "\n\n" + Marker(i.ID)

	details := strings.TrimSpace(neutralise(i.Details))
	if details == "" {
		return tail
	}
	budget := maxBodyRunes - utf8.RuneCountInString(tail) - 2
	return truncRunes(details, budget) + "\n\n" + tail
}

// ---- Resolve ----

// Notes Resolve can return.
const (
	noteQuoteNotApplicable = "quote_not_applicable"
	noteQuoteAfterAgreed   = "quote_after_agreed"
	noteMerged             = "merged"
)

const developerClosedText = "The developer closed this request."

// Resolve is the one rule that turns an issue's facts into the state of the
// item. It returns the item's current state and quote when nothing changes.
// An item with no issue to look at, or one that is not at the developer stage,
// done, or rejected by the developer, never changes. A merged item never
// changes either; it gets the note "merged".
func Resolve(i *Item, is *Issue, pricing bool, acceptedLabel string) (to State, quote *int64, note string) {
	keep := func() (State, *int64, string) { return i.State, i.Quote, "" }
	if is == nil {
		return keep()
	}
	if i.State == StateMerged {
		if is.Open {
			return i.State, i.Quote, noteMerged
		}
		return keep() // a real merge closed the issue and already commented on it
	}
	if !i.AtDeveloper() && i.State != StateDone && !(i.State == StateRejected && i.RejectedBy == StageDeveloper) {
		return keep()
	}
	if !is.Open {
		if is.CloseReason == "completed" {
			return StateDone, i.Quote, ""
		}
		if declinedQuote(i) {
			return keep() // closed because every requester declined
		}
		return StateRejected, i.Quote, ""
	}
	open := StateAccepted // the state of an issue that is taken on
	if is.InProgress {
		open = StateInProgress
	}
	labelled := is.InProgress
	for _, l := range is.Labels {
		if acceptedLabel != "" && strings.EqualFold(l, acceptedLabel) {
			labelled = true
		}
	}
	free := false
	if q := is.Quote; q != nil && (q.Free || q.Amount > 0) {
		if !pricing || i.Kind != "feature" {
			note = noteQuoteNotApplicable
		} else if q.Free {
			free = true
		} else {
			amount := q.Amount
			if declinedQuote(i) && *i.Quote == amount {
				if labelled {
					return open, i.Quote, note // the label still revives it
				}
				return keep() // every requester declined this very price
			}
			if i.State == StateAgreed {
				if i.Quote != nil && *i.Quote == amount {
					return i.State, i.Quote, ""
				}
				return i.State, i.Quote, noteQuoteAfterAgreed
			}
			return StateQuoted, &amount, ""
		}
	}
	if free || labelled {
		return open, i.Quote, note
	}
	return StateWithDeveloper, i.Quote, note
}

// noteText is the comment a note stands for.
func noteText(note, mergedIntoNumber string) string {
	switch note {
	case noteQuoteNotApplicable:
		return "Quotes are not enabled for this request, so the /quote was ignored."
	case noteQuoteAfterAgreed:
		return "This request is already agreed at another price, so the new /quote was ignored."
	case noteMerged:
		return "This request was merged into " + mergedIntoNumber + "."
	}
	return ""
}

// noteJobID is the same for the same item, note and quote comment, so a note
// is posted once however often the issue is synced.
func noteJobID(itemID, note string, commentID int64) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%d", itemID, note, commentID)))
	return "JOB-" + hex.EncodeToString(sum[:])[:32]
}

// ---- sync ----

// syncWindow is how long an item that nobody touches is still synced;
// endedSyncWindow is the same for a done or rejected item, whose issue is
// closed and rarely changes again.
const (
	syncWindow      = 90 * 24 * time.Hour
	endedSyncWindow = 7 * 24 * time.Hour
)

// SyncIssue reads the issue and moves its item to the state the issue's facts
// give. An issue no item owns is not an error. It does nothing without a
// tracker.
func (q *Queue) SyncIssue(ctx context.Context, number int) error {
	_, err := q.syncIssue(ctx, number)
	return err
}

// syncIssue reports whether the item changed state.
func (q *Queue) syncIssue(ctx context.Context, number int) (bool, error) {
	if q.cfg.Tracker == nil {
		return false, nil
	}
	item, err := q.cfg.Store.ItemByIssue(ctx, number)
	if errors.Is(err, ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	is, err := q.cfg.Tracker.Get(ctx, number)
	if err != nil {
		return false, err
	}
	for _, l := range is.Labels {
		if strings.EqualFold(l, q.cfg.InProgressLabel) {
			is.InProgress = true
		}
	}
	var after *Item
	var from State
	var offers []*PriceOfferedEvent
	err = q.cfg.Store.Tx(ctx, func(tx Tx) error {
		after, offers = nil, nil
		cur, err := tx.Item(ctx, item.ID)
		if err != nil {
			return err
		}
		from = cur.State
		to, quote, note := Resolve(cur, is, q.cfg.Pricing.Enabled, q.cfg.AcceptedLabel)
		now := q.cfg.Now()
		if note != "" {
			if err := q.enqueueNote(ctx, tx, cur, is, note, now); err != nil {
				return err
			}
		}
		// A quoted or agreed item has a price; so has one rejected because
		// every requester declined it.
		priced := to == StateQuoted || to == StateAgreed || (to == StateRejected && declinedQuote(cur))
		if to == cur.State && !quoteChanged(cur, to, quote) && (priced || cur.Quote == nil) {
			return nil
		}
		reason := ""
		if to == StateRejected {
			reason = developerClosedText
			if r := strings.TrimSpace(is.Reason); r != "" {
				reason += " " + r
			}
		}
		switch {
		case to == StateQuoted:
			cur.Quote = quote
		case !priced:
			cur.Quote = nil
		}
		if err := q.applyMove(ctx, tx, cur, to, "github", reason, now); err != nil {
			return err
		}
		if (to == StateAccepted || to == StateInProgress || to == StateWithDeveloper) && (from == StateQuoted || from == StateAgreed || from == StateRejected) {
			if err := q.resetWalk(ctx, tx, cur); err != nil {
				return err
			}
		}
		if to == StateQuoted {
			if offers, err = q.startQuoteWalk(ctx, tx, cur); err != nil {
				return err
			}
		}
		after = cur
		return nil
	})
	if err != nil {
		return false, err
	}
	if after == nil {
		return false, nil
	}
	q.emit(&ItemChangedEvent{Item: after, From: from, To: after.State})
	q.emitOffers(offers)
	return from != after.State, nil
}

// quoteChanged reports whether a quoted item gets another amount.
func quoteChanged(i *Item, to State, quote *int64) bool {
	if to != StateQuoted || quote == nil {
		return false
	}
	return i.State != StateQuoted || i.Quote == nil || *i.Quote != *quote
}

// enqueueNote adds the one comment job a note stands for.
func (q *Queue) enqueueNote(ctx context.Context, tx Tx, i *Item, is *Issue, note string, now time.Time) error {
	var commentID int64
	if is.Quote != nil {
		commentID = is.Quote.CommentID
	}
	target := ""
	if note == noteMerged {
		target = "another request"
		if i.MergedInto != "" {
			if w, err := tx.Item(ctx, i.MergedInto); err == nil && w.IssueNumber > 0 {
				target = fmt.Sprintf("#%d", w.IssueNumber)
			} else if err != nil && !errors.Is(err, ErrNotFound) {
				return err
			}
		}
	}
	payload, err := json.Marshal(map[string]string{"text": noteText(note, target)})
	if err != nil {
		return err
	}
	return tx.Enqueue(ctx, &Job{
		ID: noteJobID(i.ID, note, commentID), ItemID: i.ID, Kind: JobIssueComment, Payload: string(payload), RunAt: now,
	})
}

// Sync reads every issue that could have changed without telling us (an
// event that was missed) and applies it: items at the developer stage untouched
// for at most 90 days, done or rejected ones for at most 7 days. It returns how many items changed
// state. A failing issue is reported as an ErrorEvent and does not stop the
// others; the first error is returned at the end.
func (q *Queue) Sync(ctx context.Context) (changed int, err error) {
	if q.cfg.Tracker == nil {
		return 0, nil
	}
	items, err := q.cfg.Store.Items(ctx, ItemFilter{States: []State{
		StateWithDeveloper, StateAccepted, StateQuoted, StateAgreed, StateInProgress, StateDone, StateRejected,
	}})
	if err != nil {
		return 0, err
	}
	now := q.cfg.Now()
	cutoff, endedCutoff := now.Add(-syncWindow), now.Add(-endedSyncWindow)
	var first error
	for _, i := range items {
		if ctx.Err() != nil {
			if first == nil {
				first = ctx.Err()
			}
			break
		}
		ended := i.State == StateDone || i.State == StateRejected
		if i.IssueNumber <= 0 || i.UpdatedAt.Before(cutoff) || (ended && i.UpdatedAt.Before(endedCutoff)) ||
			(i.State == StateRejected && i.RejectedBy != StageDeveloper) {
			continue
		}
		moved, err := q.syncIssue(ctx, i.IssueNumber)
		if err != nil {
			q.emit(&ErrorEvent{ItemID: i.ID, Op: "tracker", Err: err})
			if first == nil {
				first = err
			}
			continue
		}
		if moved {
			changed++
		}
	}
	return changed, first
}

// ---- job handlers ----

func (q *Queue) registerIssueHandlers() {
	q.handlers[JobIssueCreate] = q.handleIssueCreate
	q.handlers[JobIssueUpdate] = q.handleIssueUpdate
	q.handlers[JobIssueComment] = q.handleIssueComment
	q.handlers[JobIssueClose] = q.handleIssueClose
	q.handlers[JobIssueLabel] = q.handleIssueLabel
}

// issueTarget loads the job's item and makes sure it has an issue. It returns
// a nil item when there is nothing to do: no tracker, no item, a merged item
// without an issue, or an item the developer has not reached.
func (q *Queue) issueTarget(ctx context.Context, j *Job, create bool) (*Item, error) {
	if q.cfg.Tracker == nil {
		return nil, nil
	}
	item, err := q.cfg.Store.Item(ctx, j.ItemID)
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if item.IssueNumber > 0 && !create {
		return item, nil
	}
	if item.IssueNumber > 0 || item.State == StateMerged {
		return nil, nil
	}
	if create && !item.AtDeveloper() || !create && !developerMayOpen(item, nil) {
		return nil, nil
	}
	return q.ensureIssue(ctx, item)
}

// ensureIssue finds the item's issue by its marker or creates it, and stores
// its number. Running it again finds the same issue.
func (q *Queue) ensureIssue(ctx context.Context, item *Item) (*Item, error) {
	tr := q.cfg.Tracker
	is, err := tr.Find(ctx, Marker(item.ID), item.CreatedAt.Add(-time.Minute))
	if err != nil {
		return nil, err
	}
	if is == nil {
		count, err := q.liveSources(ctx, q.cfg.Store, item.ID)
		if err != nil {
			return nil, err
		}
		labels := []string{item.Kind}
		if item.Level != "" {
			labels = append(labels, item.Level)
		}
		is, err = tr.Create(ctx, NewIssue{Title: IssueTitle(item), Body: IssueBody(item, count), Labels: labels})
		if err != nil {
			return nil, err
		}
	}
	var stored *Item
	for try := 0; try < 3; try++ {
		err = q.cfg.Store.Tx(ctx, func(tx Tx) error {
			cur, err := tx.Item(ctx, item.ID)
			if err != nil {
				return err
			}
			if cur.IssueNumber == 0 {
				now := q.cfg.Now()
				cur.IssueNumber, cur.IssueURL, cur.UpdatedAt = is.Number, is.URL, now
				if err := tx.UpdateItem(ctx, cur); err != nil {
					return err
				}
				if cur.State == StateMerged {
					// Merged while the issue was being made: the merge saw no
					// issue to close, so close it now.
					if err := q.enqueueMergedIssueJobs(ctx, tx, cur, now); err != nil {
						return err
					}
				}
			}
			stored = cur
			return nil
		})
		if !errors.Is(err, ErrConflict) {
			break
		}
	}
	if err != nil {
		return nil, err
	}
	return stored, nil
}

// liveSources counts the requesters that were not dropped.
func (q *Queue) liveSources(ctx context.Context, r Reader, itemID string) (int, error) {
	sources, err := r.Sources(ctx, itemID)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, s := range sources {
		if !s.Dropped {
			n++
		}
	}
	return n, nil
}

func (q *Queue) handleIssueCreate(ctx context.Context, j *Job) error {
	_, err := q.issueTarget(ctx, j, true)
	return err
}

func (q *Queue) handleIssueUpdate(ctx context.Context, j *Job) error {
	item, err := q.issueTarget(ctx, j, false)
	if err != nil || item == nil {
		return err
	}
	count, err := q.liveSources(ctx, q.cfg.Store, item.ID)
	if err != nil {
		return err
	}
	return q.cfg.Tracker.Update(ctx, item.IssueNumber, IssueBody(item, count))
}

func (q *Queue) handleIssueComment(ctx context.Context, j *Job) error {
	var p struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal([]byte(j.Payload), &p); err != nil {
		return fmt.Errorf("issue comment payload: %w", err)
	}
	if strings.TrimSpace(p.Text) == "" {
		return nil
	}
	item, err := q.issueTarget(ctx, j, false)
	if err != nil || item == nil {
		return err
	}
	return q.cfg.Tracker.Comment(ctx, item.IssueNumber, p.Text)
}

func (q *Queue) handleIssueClose(ctx context.Context, j *Job) error {
	var p struct {
		Reason string `json:"reason"`
	}
	if err := json.Unmarshal([]byte(j.Payload), &p); err != nil {
		return fmt.Errorf("issue close payload: %w", err)
	}
	if p.Reason == "" {
		p.Reason = "not_planned"
	}
	item, err := q.issueTarget(ctx, j, false)
	if err != nil || item == nil {
		return err
	}
	if item.State != StateMerged && item.State != StateRejected {
		return nil // the item moved on since the close was queued
	}
	is, err := q.cfg.Tracker.Get(ctx, item.IssueNumber)
	if err != nil {
		return err
	}
	if !is.Open {
		return nil
	}
	return q.cfg.Tracker.Close(ctx, item.IssueNumber, p.Reason)
}

func (q *Queue) handleIssueLabel(ctx context.Context, j *Job) error {
	var p struct {
		Label string `json:"label"`
	}
	if err := json.Unmarshal([]byte(j.Payload), &p); err != nil {
		return fmt.Errorf("issue label payload: %w", err)
	}
	if strings.TrimSpace(p.Label) == "" {
		return nil
	}
	item, err := q.issueTarget(ctx, j, false)
	if err != nil || item == nil {
		return err
	}
	if p.Label == agreedLabel && item.State != StateAgreed {
		return nil // the item moved on since the label was queued
	}
	return q.cfg.Tracker.AddLabel(ctx, item.IssueNumber, p.Label)
}

// ---- fake tracker ----

// FakeTracker is a Tracker that keeps its issues in memory, for tests. It
// records every call and can be told to fail. It ignores the `since` of
// Find (LastSince tells what it was).
type FakeTracker struct {
	mu       sync.Mutex
	issues   map[int]*fakeIssue
	next     int
	calls    []string
	fail     map[string]int
	lastSeen time.Time
}

type fakeIssue struct {
	Issue
	title, body string
	comments    []string
}

var _ Tracker = (*FakeTracker)(nil)

// NewFakeTracker returns an empty FakeTracker.
func NewFakeTracker() *FakeTracker {
	return &FakeTracker{issues: map[int]*fakeIssue{}, fail: map[string]int{}}
}

// Calls lists every call so far, in order: "find", "create", "get 3",
// "update 3", "label 3 bug", "comment 3", "close 3". A failed call is listed
// too.
func (f *FakeTracker) Calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{}, f.calls...)
}

// Count returns how many calls of a kind ("find", "create", "get", "update",
// "label", "comment", "close") were made.
func (f *FakeTracker) Count(kind string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if c == kind || strings.HasPrefix(c, kind+" ") {
			n++
		}
	}
	return n
}

// FailNext makes the next n calls of a kind fail with an error.
func (f *FakeTracker) FailNext(kind string, n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fail[kind] = n
}

// Set changes the facts of an issue, as a person on the tracker would. It
// panics when the issue does not exist.
func (f *FakeTracker) Set(number int, fn func(*Issue)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	is, ok := f.issues[number]
	if !ok {
		panic(fmt.Sprintf("requests: fake tracker has no issue %d", number))
	}
	fn(&is.Issue)
	is.Number = number
}

// Body returns the body of an issue, "" when it does not exist.
func (f *FakeTracker) Body(number int) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if is, ok := f.issues[number]; ok {
		return is.body
	}
	return ""
}

// Title returns the title of an issue, "" when it does not exist.
func (f *FakeTracker) Title(number int) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if is, ok := f.issues[number]; ok {
		return is.title
	}
	return ""
}

// Comments returns the comments posted on an issue, oldest first.
func (f *FakeTracker) Comments(number int) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if is, ok := f.issues[number]; ok {
		return append([]string{}, is.comments...)
	}
	return nil
}

// LastSince is the `since` of the latest Find.
func (f *FakeTracker) LastSince() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lastSeen
}

// begin records a call and says whether it must fail. Callers hold f.mu.
func (f *FakeTracker) begin(kind, call string) error {
	f.calls = append(f.calls, call)
	if f.fail[kind] > 0 {
		f.fail[kind]--
		return fmt.Errorf("fake tracker: %s failed on purpose", kind)
	}
	return nil
}

func (f *FakeTracker) copyOf(is *fakeIssue) *Issue {
	c := is.Issue
	c.Labels = append([]string(nil), is.Labels...)
	if is.Quote != nil {
		q := *is.Quote
		c.Quote = &q
	}
	return &c
}

func (f *FakeTracker) get(number int) (*fakeIssue, error) {
	is, ok := f.issues[number]
	if !ok {
		return nil, fmt.Errorf("fake tracker: no issue %d", number)
	}
	return is, nil
}

// Find returns the issue whose body holds the marker.
func (f *FakeTracker) Find(_ context.Context, marker string, since time.Time) (*Issue, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastSeen = since
	if err := f.begin("find", "find"); err != nil {
		return nil, err
	}
	for n := 1; n <= f.next; n++ {
		if is := f.issues[n]; is != nil && strings.Contains(is.body, marker) {
			return f.copyOf(is), nil
		}
	}
	return nil, nil
}

// Create adds an open issue with the next number.
func (f *FakeTracker) Create(_ context.Context, in NewIssue) (*Issue, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("create", "create"); err != nil {
		return nil, err
	}
	f.next++
	is := &fakeIssue{title: in.Title, body: in.Body}
	is.Number, is.Open = f.next, true
	is.URL = fmt.Sprintf("https://tracker.test/issues/%d", f.next)
	is.Labels = append([]string(nil), in.Labels...)
	f.issues[f.next] = is
	return f.copyOf(is), nil
}

// Get returns a copy of the issue.
func (f *FakeTracker) Get(_ context.Context, number int) (*Issue, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("get", fmt.Sprintf("get %d", number)); err != nil {
		return nil, err
	}
	is, err := f.get(number)
	if err != nil {
		return nil, err
	}
	return f.copyOf(is), nil
}

// Update replaces the body.
func (f *FakeTracker) Update(_ context.Context, number int, body string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("update", fmt.Sprintf("update %d", number)); err != nil {
		return err
	}
	is, err := f.get(number)
	if err != nil {
		return err
	}
	is.body = body
	return nil
}

// AddLabel adds a label the issue does not have yet.
func (f *FakeTracker) AddLabel(_ context.Context, number int, label string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("label", fmt.Sprintf("label %d %s", number, label)); err != nil {
		return err
	}
	is, err := f.get(number)
	if err != nil {
		return err
	}
	for _, l := range is.Labels {
		if l == label {
			return nil
		}
	}
	is.Labels = append(is.Labels, label)
	return nil
}

// Comment adds a comment.
func (f *FakeTracker) Comment(_ context.Context, number int, text string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("comment", fmt.Sprintf("comment %d", number)); err != nil {
		return err
	}
	is, err := f.get(number)
	if err != nil {
		return err
	}
	is.comments = append(is.comments, text)
	return nil
}

// Close closes the issue with a reason.
func (f *FakeTracker) Close(_ context.Context, number int, reason string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("close", fmt.Sprintf("close %d", number)); err != nil {
		return err
	}
	is, err := f.get(number)
	if err != nil {
		return err
	}
	is.Open, is.CloseReason = false, reason
	return nil
}
