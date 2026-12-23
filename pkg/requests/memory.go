package requests

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/support"
)

// MemoryStore is a Store that keeps everything in memory, for tests and
// small single-process apps.
type MemoryStore struct {
	mu sync.Mutex
	d  *memData
}

var _ Store = (*MemoryStore)(nil)

// NewMemoryStore returns an empty MemoryStore.
func NewMemoryStore() *MemoryStore { return &MemoryStore{d: newMemData()} }

// memData is the whole state. It implements Tx without locking; a
// transaction works on a deep copy that replaces the live data on success.
type memData struct {
	items      map[string]*Item
	sources    []*Source // insertion order
	history    []*History
	decisions  []*Decision // order of first put
	refusals   []*Refusal
	boundaries *Boundaries
	mark       time.Time
	jobs       []*Job // ascending Seq
	nextSeq    int64
}

var _ Tx = (*memData)(nil)

func newMemData() *memData { return &memData{items: map[string]*Item{}} }

func (d *memData) clone() *memData {
	c := &memData{
		items:   make(map[string]*Item, len(d.items)),
		mark:    d.mark,
		nextSeq: d.nextSeq,
	}
	for k, v := range d.items {
		c.items[k] = cloneItem(v)
	}
	for _, s := range d.sources {
		c.sources = append(c.sources, cloneSource(s))
	}
	for _, h := range d.history {
		x := *h
		c.history = append(c.history, &x)
	}
	for _, v := range d.decisions {
		x := *v
		c.decisions = append(c.decisions, &x)
	}
	for _, r := range d.refusals {
		x := *r
		c.refusals = append(c.refusals, &x)
	}
	if d.boundaries != nil {
		c.boundaries = cloneBoundaries(d.boundaries)
	}
	for _, j := range d.jobs {
		x := *j
		c.jobs = append(c.jobs, &x)
	}
	return c
}

func cloneStages(s []Stage) []Stage {
	if s == nil {
		return nil
	}
	return append([]Stage{}, s...)
}

func cloneInt64(p *int64) *int64 {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func cloneItem(i *Item) *Item {
	c := *i
	c.Ladder = cloneStages(i.Ladder)
	c.Quote = cloneInt64(i.Quote)
	return &c
}

func cloneSource(s *Source) *Source {
	c := *s
	c.Ladder = cloneStages(s.Ladder)
	c.Offer = cloneInt64(s.Offer)
	return &c
}

func cloneBoundaries(b *Boundaries) *Boundaries {
	c := *b
	if b.Allowed != nil {
		c.Allowed = append([]string{}, b.Allowed...)
	}
	if b.Refused != nil {
		c.Refused = append([]string{}, b.Refused...)
	}
	return &c
}

// severityRank orders bugs by level; features and unknown kinds come after.
func severityRank(i *Item) int {
	if i.Kind != support.IntakeBug {
		return 4
	}
	switch i.Level {
	case "urgent":
		return 0
	case "high":
		return 1
	case "low":
		return 3
	}
	return 2
}

func (d *memData) Item(_ context.Context, id string) (*Item, error) {
	i, ok := d.items[id]
	if !ok {
		return nil, ErrNotFound
	}
	return cloneItem(i), nil
}

func (d *memData) ItemByIssue(_ context.Context, number int) (*Item, error) {
	var found *Item
	for _, i := range d.items {
		if number > 0 && i.IssueNumber == number && (found == nil || i.CreatedAt.Before(found.CreatedAt)) {
			found = i
		}
	}
	if found == nil {
		return nil, ErrNotFound
	}
	return cloneItem(found), nil
}

func (d *memData) decidedAt(itemID string, st Stage) bool {
	for _, h := range d.history {
		if h.ItemID == itemID && h.Stage == st {
			return true
		}
	}
	return false
}

func (d *memData) Items(_ context.Context, f ItemFilter) ([]*Item, error) {
	var out []*Item
	for _, i := range d.items {
		if len(f.States) > 0 {
			found := false
			for _, s := range f.States {
				if s == i.State {
					found = true
					break
				}
			}
			if !found {
				continue
			}
		}
		if f.Kind != "" && i.Kind != f.Kind {
			continue
		}
		if f.Stage != nil && (i.State != StatePending || i.Stage() != *f.Stage) {
			continue
		}
		if f.DecidedBy != nil && !d.decidedAt(i.ID, *f.DecidedBy) {
			continue
		}
		out = append(out, i)
	}
	sort.Slice(out, func(a, b int) bool {
		ra, rb := severityRank(out[a]), severityRank(out[b])
		if ra != rb {
			return ra < rb
		}
		if !out[a].CreatedAt.Equal(out[b].CreatedAt) {
			return out[a].CreatedAt.Before(out[b].CreatedAt)
		}
		return out[a].ID < out[b].ID
	})
	if f.Offset > 0 {
		if f.Offset >= len(out) {
			out = nil
		} else {
			out = out[f.Offset:]
		}
	}
	if f.Limit > 0 && len(out) > f.Limit {
		out = out[:f.Limit]
	}
	for k, i := range out {
		out[k] = cloneItem(i)
	}
	return out, nil
}

func (d *memData) Sources(_ context.Context, itemID string) ([]*Source, error) {
	var out []*Source
	for _, s := range d.sources {
		if s.ItemID == itemID {
			out = append(out, cloneSource(s))
		}
	}
	sort.SliceStable(out, func(a, b int) bool { return out[a].CreatedAt.Before(out[b].CreatedAt) })
	return out, nil
}

func (d *memData) UserSources(_ context.Context, tenantID, userKey string, limit int) ([]*Source, error) {
	var out []*Source
	for i := len(d.sources) - 1; i >= 0; i-- {
		if s := d.sources[i]; s.TenantID == tenantID && s.UserKey == userKey {
			out = append(out, cloneSource(s))
		}
	}
	sort.SliceStable(out, func(a, b int) bool { return out[a].CreatedAt.After(out[b].CreatedAt) })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out, nil
}

func (d *memData) SourceByIntake(_ context.Context, intakeID string) (*Source, error) {
	for _, s := range d.sources {
		if s.IntakeID == intakeID {
			return cloneSource(s), nil
		}
	}
	return nil, ErrNotFound
}

func (d *memData) History(_ context.Context, itemID string) ([]*History, error) {
	var out []*History
	for _, h := range d.history {
		if h.ItemID == itemID {
			x := *h
			out = append(out, &x)
		}
	}
	sort.SliceStable(out, func(a, b int) bool { return out[a].At.Before(out[b].At) })
	return out, nil
}

func (d *memData) Decisions(_ context.Context, itemID string) ([]*Decision, error) {
	var out []*Decision
	for _, v := range d.decisions {
		if v.ItemID == itemID {
			x := *v
			out = append(out, &x)
		}
	}
	return out, nil
}

func (d *memData) Refusals(_ context.Context, limit, offset int) ([]*Refusal, error) {
	idx := make([]int, len(d.refusals))
	for k := range idx {
		idx[k] = k
	}
	// Newest first; among equal times the later insert is newer.
	sort.Slice(idx, func(a, b int) bool {
		ra, rb := d.refusals[idx[a]], d.refusals[idx[b]]
		if !ra.CreatedAt.Equal(rb.CreatedAt) {
			return ra.CreatedAt.After(rb.CreatedAt)
		}
		return idx[a] > idx[b]
	})
	if offset > 0 {
		if offset >= len(idx) {
			idx = nil
		} else {
			idx = idx[offset:]
		}
	}
	if limit > 0 && len(idx) > limit {
		idx = idx[:limit]
	}
	out := make([]*Refusal, len(idx))
	for k, n := range idx {
		x := *d.refusals[n]
		out[k] = &x
	}
	return out, nil
}

func (d *memData) Boundaries(context.Context) (*Boundaries, error) {
	if d.boundaries == nil {
		return &Boundaries{}, nil
	}
	return cloneBoundaries(d.boundaries), nil
}

func (d *memData) Mark(context.Context) (time.Time, error) { return d.mark, nil }

func (d *memData) InsertItem(_ context.Context, i *Item) error {
	if _, ok := d.items[i.ID]; ok {
		return ErrConflict
	}
	d.items[i.ID] = cloneItem(i)
	return nil
}

func (d *memData) UpdateItem(_ context.Context, i *Item) error {
	cur, ok := d.items[i.ID]
	if !ok {
		return ErrNotFound
	}
	if cur.Version != i.Version {
		return ErrConflict
	}
	i.Version++
	d.items[i.ID] = cloneItem(i)
	return nil
}

func (d *memData) InsertSource(_ context.Context, s *Source) error {
	for _, o := range d.sources {
		if o.IntakeID == s.IntakeID || o.ID == s.ID {
			return ErrConflict
		}
	}
	d.sources = append(d.sources, cloneSource(s))
	return nil
}

func (d *memData) UpdateSource(_ context.Context, s *Source) error {
	for k, o := range d.sources {
		if o.ID == s.ID {
			d.sources[k] = cloneSource(s)
			return nil
		}
	}
	return ErrNotFound
}

func (d *memData) AddHistory(_ context.Context, h *History) error {
	x := *h
	d.history = append(d.history, &x)
	return nil
}

func (d *memData) PutDecision(_ context.Context, v *Decision) error {
	x := *v
	for k, o := range d.decisions {
		if o.ItemID == v.ItemID && o.Stage == v.Stage {
			d.decisions[k] = &x
			return nil
		}
	}
	d.decisions = append(d.decisions, &x)
	return nil
}

func (d *memData) ClearDecisions(_ context.Context, itemID string) error {
	kept := d.decisions[:0]
	for _, v := range d.decisions {
		if v.ItemID != itemID {
			kept = append(kept, v)
		}
	}
	d.decisions = kept
	return nil
}

func (d *memData) InsertRefusal(_ context.Context, r *Refusal) error {
	for _, o := range d.refusals {
		if o.IntakeID == r.IntakeID {
			return nil
		}
	}
	x := *r
	d.refusals = append(d.refusals, &x)
	return nil
}

func (d *memData) PutBoundaries(_ context.Context, b *Boundaries) error {
	d.boundaries = cloneBoundaries(b)
	return nil
}

func (d *memData) SetMark(_ context.Context, t time.Time) error {
	d.mark = t
	return nil
}

func (d *memData) Enqueue(_ context.Context, j *Job) error {
	for _, o := range d.jobs {
		if o.ID == j.ID {
			return nil
		}
	}
	d.nextSeq++
	j.Seq = d.nextSeq
	x := *j
	d.jobs = append(d.jobs, &x)
	return nil
}

// job finds a job by ID.
func (d *memData) job(id string) *Job {
	for _, j := range d.jobs {
		if j.ID == id {
			return j
		}
	}
	return nil
}

// claimable reports whether j may be claimed at now.
func (d *memData) claimable(j *Job, now time.Time) bool {
	if j.Done || j.Parked || j.RunAt.After(now) || j.LeaseUntil.After(now) {
		return false
	}
	if j.ItemID == "" {
		return true
	}
	for _, o := range d.jobs {
		if o.Seq >= j.Seq {
			break
		}
		if o.ItemID == j.ItemID && !o.Parked && !o.Done {
			return false
		}
	}
	return true
}

// Reader methods of the store lock around the live data.

func (s *MemoryStore) Item(ctx context.Context, id string) (*Item, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.d.Item(ctx, id)
}

func (s *MemoryStore) ItemByIssue(ctx context.Context, number int) (*Item, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.d.ItemByIssue(ctx, number)
}

func (s *MemoryStore) Items(ctx context.Context, f ItemFilter) ([]*Item, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.d.Items(ctx, f)
}

func (s *MemoryStore) Sources(ctx context.Context, itemID string) ([]*Source, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.d.Sources(ctx, itemID)
}

func (s *MemoryStore) UserSources(ctx context.Context, tenantID, userKey string, limit int) ([]*Source, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.d.UserSources(ctx, tenantID, userKey, limit)
}

func (s *MemoryStore) SourceByIntake(ctx context.Context, intakeID string) (*Source, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.d.SourceByIntake(ctx, intakeID)
}

func (s *MemoryStore) History(ctx context.Context, itemID string) ([]*History, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.d.History(ctx, itemID)
}

func (s *MemoryStore) Decisions(ctx context.Context, itemID string) ([]*Decision, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.d.Decisions(ctx, itemID)
}

func (s *MemoryStore) Refusals(ctx context.Context, limit, offset int) ([]*Refusal, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.d.Refusals(ctx, limit, offset)
}

func (s *MemoryStore) Boundaries(ctx context.Context) (*Boundaries, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.d.Boundaries(ctx)
}

func (s *MemoryStore) Mark(ctx context.Context) (time.Time, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.d.Mark(ctx)
}

// Tx runs fn on a copy of the data and swaps the copy in when fn succeeds.
func (s *MemoryStore) Tx(_ context.Context, fn func(tx Tx) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.d.clone()
	if err := fn(c); err != nil {
		return err
	}
	s.d = c
	return nil
}

func (s *MemoryStore) ClaimJob(_ context.Context, holder string, lease time.Duration, now time.Time) (*Job, error) {
	if lease <= 0 {
		return nil, fmt.Errorf("%w: lease must be positive", ErrInvalid)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, j := range s.d.jobs {
		if s.d.claimable(j, now) {
			j.Holder = holder
			j.LeaseUntil = now.Add(lease)
			x := *j
			return &x, nil
		}
	}
	return nil, nil
}

func (s *MemoryStore) FinishJob(_ context.Context, id, holder string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	j := s.d.job(id)
	if j == nil || holder == "" || j.Holder != holder {
		return nil
	}
	j.Done = true
	j.Holder = ""
	j.LeaseUntil = time.Time{}
	return nil
}

func (s *MemoryStore) FailJob(_ context.Context, id, holder, errText string, runAt time.Time, park bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	j := s.d.job(id)
	if j == nil || holder == "" || j.Holder != holder {
		return nil
	}
	j.Tries++
	j.LastError = errText
	j.RunAt = runAt
	j.Parked = park
	j.Holder = ""
	j.LeaseUntil = time.Time{}
	return nil
}

func (s *MemoryStore) ParkedJobs(context.Context) ([]*Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*Job
	for _, j := range s.d.jobs {
		if j.Parked && !j.Done {
			x := *j
			out = append(out, &x)
		}
	}
	return out, nil
}

func (s *MemoryStore) RetryJob(_ context.Context, id string, now time.Time) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	j := s.d.job(id)
	if j == nil {
		return ErrNotFound
	}
	j.Parked = false
	j.Tries = 0
	j.RunAt = now
	j.Holder = ""
	j.LeaseUntil = time.Time{}
	return nil
}
