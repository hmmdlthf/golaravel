package requests

import (
	"context"
	"fmt"
	"strings"
)

// Approver is the person acting on the queue. An empty Stage matches no
// stage; only Developer reaches developer-side items.
type Approver struct {
	ID, Name, Stage, TenantID string
	Developer                 bool
}

// ItemView is one item as an approver sees it: Item and History are already
// cut to what that approver may see (see Open).
type ItemView struct {
	Item    *Item
	Count   int // sources that were not dropped
	History []*History
	Sources []*SourceView
	CanAct  bool
}

// SourceView is one requester. The words and recording flag are blank unless
// the approver's stage is on that requester's ladder.
type SourceView struct {
	ID, Original string
	HasRecording bool
}

// stageMatches reports whether the approver stands at st. An empty stage name
// and the developer stage never match: developers are told apart by the
// Developer flag, not by a stage name.
func (a *Approver) stageMatches(st Stage) bool {
	if a == nil || a.Stage == "" || a.Stage == StageDeveloper || a.Stage != st.Name {
		return false
	}
	return a.TenantID == "" || a.TenantID == st.TenantID
}

func (a *Approver) mayAct(i *Item) bool {
	return i.State == StatePending && a.stageMatches(i.Stage())
}

func (a *Approver) decided(hist []*History) bool {
	for _, h := range hist {
		if a.stageMatches(h.Stage) {
			return true
		}
	}
	return false
}

// developerMayOpen reports whether the item has reached the developer.
func developerMayOpen(i *Item, hist []*History) bool {
	switch {
	case i.AtDeveloper(), i.State == StateDone:
		return true
	case i.State == StateRejected && i.RejectedBy == StageDeveloper:
		return true
	}
	for _, h := range hist {
		if h.To == StateWithDeveloper {
			return true
		}
	}
	return false
}

func (a *Approver) mayOpen(i *Item, hist []*History) bool {
	if a == nil {
		return false
	}
	return a.mayAct(i) || a.decided(hist) || (a.Developer && developerMayOpen(i, hist))
}

// mayOpenPriced is mayOpen widened for pricing: a stage whose requester is on
// a quoted or agreed item may open it, to see the price it is asked about, even
// without a decision of its own on the item. Opening is all it grants.
func (a *Approver) mayOpenPriced(i *Item, hist []*History, sources []*Source) bool {
	if a.mayOpen(i, hist) {
		return true
	}
	return a != nil && (i.State == StateQuoted || i.State == StateAgreed) && a.onLadder(sources)
}

// itemFor is the item as the viewer may see it. The developer gets it whole;
// anyone else gets a copy without the quote and the issue (a stage learns a
// price from PriceFor and its requesters' offers).
func itemFor(a *Approver, i *Item) *Item {
	if a != nil && a.Developer {
		return i
	}
	c := *i
	c.Quote, c.IssueNumber, c.IssueURL = nil, 0, ""
	return &c
}

// itemsFor applies itemFor to a list.
func itemsFor(a *Approver, items []*Item) []*Item {
	for n, i := range items {
		items[n] = itemFor(a, i)
	}
	return items
}

// isPriceDecision reports whether a history row is a stage's or a requester's
// answer to a price (what DecidePrice and RequesterAnswer write), as opposed
// to the developer setting a quote again.
func isPriceDecision(x *History) bool {
	if x.From != StateQuoted || x.To != StateQuoted {
		return false
	}
	return x.By == payerRequester || (x.Stage.Name != "" && x.Stage.Name != StageDeveloper)
}

// historyFor is the one place that cuts an item's history for a viewer. A
// level sees only its own price decisions, and who acted at other stages and
// why is not told: those rows keep their states and time only. The developer
// sees every row but the levels' price decisions. The rows are copies.
func historyFor(a *Approver, rows []*History) []*History {
	out := make([]*History, 0, len(rows))
	for _, x := range rows {
		own := a.stageMatches(x.Stage)
		switch {
		case a.Developer && isPriceDecision(x):
			continue
		case a.Developer || own:
		case isPriceDecision(x):
			continue
		default:
			out = append(out, &History{ID: x.ID, ItemID: x.ItemID, From: x.From, To: x.To, At: x.At})
			continue
		}
		c := *x
		out = append(out, &c)
	}
	return out
}

// Waiting lists the pending items the approver may decide now. As in Open,
// only the developer gets the quote and the issue on them.
func (q *Queue) Waiting(ctx context.Context, a *Approver) ([]*Item, error) {
	if a == nil || a.Stage == "" {
		return nil, nil
	}
	items, err := q.cfg.Store.Items(ctx, ItemFilter{States: []State{StatePending}})
	if err != nil {
		return nil, err
	}
	var out []*Item
	for _, i := range items {
		if a.mayAct(i) {
			out = append(out, i)
		}
	}
	return itemsFor(a, out), nil
}

// Decided lists the items the approver's stage has decided on, read only. As
// in Open, only the developer gets the quote and the issue on them.
func (q *Queue) Decided(ctx context.Context, a *Approver) ([]*Item, error) {
	if a == nil || a.Stage == "" || a.Stage == StageDeveloper {
		return nil, nil
	}
	f := ItemFilter{}
	if a.TenantID != "" {
		f.DecidedBy = &Stage{Name: a.Stage, TenantID: a.TenantID}
	}
	items, err := q.cfg.Store.Items(ctx, f)
	if err != nil {
		return nil, err
	}
	var out []*Item
	for _, i := range items {
		hist, err := q.cfg.Store.History(ctx, i.ID)
		if err != nil {
			return nil, err
		}
		if a.decided(hist) {
			out = append(out, i)
		}
	}
	return itemsFor(a, out), nil
}

// DeveloperItems lists the items that reached the developer, filtered by
// state when states is not empty. Only the developer may.
func (q *Queue) DeveloperItems(ctx context.Context, a *Approver, states []State) ([]*Item, error) {
	if a == nil || !a.Developer {
		return nil, ErrNotFound
	}
	items, err := q.cfg.Store.Items(ctx, ItemFilter{States: states})
	if err != nil {
		return nil, err
	}
	var out []*Item
	for _, i := range items {
		if i.State == StatePending {
			continue
		}
		hist, err := q.cfg.Store.History(ctx, i.ID)
		if err != nil {
			return nil, err
		}
		if developerMayOpen(i, hist) {
			out = append(out, i)
		}
	}
	return itemsFor(a, out), nil
}

// Open returns an item with its history and sources, as the approver may see
// them: the history is cut by historyFor (a level sees its own rows whole and
// bare rows for the others; the developer all but the levels' price
// decisions), and anyone but the developer gets an item copy without the
// quote, the issue number and the issue URL. The HTTP routes show exactly
// this. It answers ErrNotFound for an unknown item and for one the approver
// may not open, alike.
func (q *Queue) Open(ctx context.Context, a *Approver, id string) (*ItemView, error) {
	item, err := q.cfg.Store.Item(ctx, id)
	if err != nil {
		return nil, err
	}
	hist, err := q.cfg.Store.History(ctx, id)
	if err != nil {
		return nil, err
	}
	sources, err := q.cfg.Store.Sources(ctx, id)
	if err != nil {
		return nil, err
	}
	if !a.mayOpenPriced(item, hist, sources) {
		return nil, ErrNotFound
	}
	v := &ItemView{Item: itemFor(a, item), History: historyFor(a, hist), CanAct: a.mayAct(item)}
	for _, s := range sources {
		if s.Dropped {
			continue
		}
		v.Count++
		sv := &SourceView{ID: s.ID}
		for _, st := range s.Ladder {
			if a.stageMatches(st) {
				sv.Original, sv.HasRecording = s.Original, s.RecordingID != ""
				break
			}
		}
		v.Sources = append(v.Sources, sv)
	}
	return v, nil
}

// Approve passes the item to the next stage of its ladder, or to the
// developer after the last one. It returns ErrConflict when the stage has
// already decided.
func (q *Queue) Approve(ctx context.Context, a *Approver, id string) error {
	return q.decide(ctx, a, id, false, "")
}

// Reject ends the item at the approver's stage. The reason is required and
// is shown to the requester.
func (q *Queue) Reject(ctx context.Context, a *Approver, id, reason string) error {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return fmt.Errorf("%w: a reason is required", ErrInvalid)
	}
	return q.decide(ctx, a, id, true, reason)
}

func (q *Queue) decide(ctx context.Context, a *Approver, id string, reject bool, reason string) error {
	var changed *Item
	var from State
	err := q.cfg.Store.Tx(ctx, func(tx Tx) error {
		changed = nil
		item, err := tx.Item(ctx, id)
		if err != nil {
			return err
		}
		hist, err := tx.History(ctx, id)
		if err != nil {
			return err
		}
		sources, err := tx.Sources(ctx, id)
		if err != nil {
			return err
		}
		if !a.mayOpenPriced(item, hist, sources) {
			return ErrNotFound
		}
		if !a.mayAct(item) {
			return ErrConflict // seen, but already decided
		}
		now := q.cfg.Now()
		from = item.State
		stage := item.Stage()
		toDeveloper := false
		if reject {
			item.State, item.RejectedBy, item.RejectReason = StateRejected, stage.Name, reason
		} else if item.Ladder = item.Ladder[1:]; len(item.Ladder) == 0 {
			item.State, toDeveloper = StateWithDeveloper, true
		}
		if !CanMove(item.Kind, from, item.State, q.cfg.Pricing.Enabled) {
			return ErrInvalidMove
		}
		item.UpdatedAt = now
		if err := tx.UpdateItem(ctx, item); err != nil {
			return err
		}
		if err := tx.AddHistory(ctx, &History{
			ID: newID("HIS-"), ItemID: id, From: from, To: item.State, Stage: stage, By: a.ID, Reason: reason, At: now,
		}); err != nil {
			return err
		}
		if reject {
			err = q.enqueueNotices(ctx, tx, item, now, notice{key: "rejected", args: map[string]string{"reason": reason}})
			if err != nil {
				return err
			}
		} else {
			if err := q.enqueueNotices(ctx, tx, item, now, notice{key: "approved", args: map[string]string{"stage": stage.Name}}); err != nil {
				return err
			}
			if toDeveloper {
				if err := q.enqueueNotices(ctx, tx, item, now, notice{key: "with_developer"}); err != nil {
					return err
				}
			}
			if err := q.enterStage(ctx, tx, item, now); err != nil {
				return err
			}
		}
		changed = item
		return nil
	})
	if err != nil {
		return err
	}
	q.emit(&ItemChangedEvent{Item: changed, From: from, To: changed.State})
	return nil
}
