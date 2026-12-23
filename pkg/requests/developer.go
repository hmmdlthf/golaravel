package requests

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// applyMove moves an item at the developer side to a new state inside tx: the
// item, its history row and the requester notice that state has. The caller
// checks that the move is allowed and sets Item.Quote first. A move to the
// same state is written too (a new quote), without a notice.
func (q *Queue) applyMove(ctx context.Context, tx Tx, item *Item, to State, by, reason string, now time.Time) error {
	from, stage := item.State, item.Stage()
	item.State, item.UpdatedAt = to, now
	switch {
	case to == StateRejected:
		item.RejectedBy, item.RejectReason = StageDeveloper, reason
	case from == StateRejected:
		item.RejectedBy, item.RejectReason = "", ""
	}
	if err := tx.UpdateItem(ctx, item); err != nil {
		return err
	}
	if err := tx.AddHistory(ctx, &History{
		ID: newID("HIS-"), ItemID: item.ID, From: from, To: to, Stage: stage, By: by, Reason: reason, At: now,
	}); err != nil {
		return err
	}
	if to == from {
		return nil
	}
	switch to {
	case StateAccepted:
		return q.enqueueNotices(ctx, tx, item, now, notice{key: "accepted"})
	case StateInProgress:
		return q.enqueueNotices(ctx, tx, item, now, notice{key: "in_progress"})
	case StateDone:
		return q.enqueueNotices(ctx, tx, item, now, notice{key: "done"})
	case StateRejected:
		return q.enqueueNotices(ctx, tx, item, now, notice{key: "rejected", args: map[string]string{"reason": reason}})
	}
	return nil
}

// Accept marks an item the developer plans to do. Without a tracker only.
func (q *Queue) Accept(ctx context.Context, a *Approver, id string) error {
	return q.developerMove(ctx, a, id, StateAccepted, "")
}

// Start marks an item the developer is working on now. Without a tracker
// only.
func (q *Queue) Start(ctx context.Context, a *Approver, id string) error {
	return q.developerMove(ctx, a, id, StateInProgress, "")
}

// Done marks an item finished. Without a tracker only.
func (q *Queue) Done(ctx context.Context, a *Approver, id string) error {
	return q.developerMove(ctx, a, id, StateDone, "")
}

// DeveloperReject ends an item at the developer. The reason is required and
// is shown to the requester. Without a tracker only.
func (q *Queue) DeveloperReject(ctx context.Context, a *Approver, id, reason string) error {
	return q.developerMove(ctx, a, id, StateRejected, reason)
}

// Reopen puts a finished or developer-rejected item back with the developer.
// Without a tracker only.
func (q *Queue) Reopen(ctx context.Context, a *Approver, id string) error {
	return q.developerMove(ctx, a, id, StateWithDeveloper, "")
}

// developerMove is the one path of the four developer actions. Only the
// developer may; with a tracker the tracker decides.
func (q *Queue) developerMove(ctx context.Context, a *Approver, id string, to State, reason string) error {
	if a == nil || !a.Developer {
		return ErrNotFound
	}
	if q.cfg.Tracker != nil {
		return ErrTrackerDecides
	}
	reason = strings.TrimSpace(reason)
	if to == StateRejected && reason == "" {
		return fmt.Errorf("%w: a reason is required", ErrInvalid)
	}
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
		if !developerMayOpen(item, hist) {
			return ErrNotFound
		}
		from = item.State
		if !CanMove(item.Kind, from, to, q.cfg.Pricing.Enabled) {
			return ErrInvalidMove
		}
		if to == StateWithDeveloper && from != StateDone && !(from == StateRejected && item.RejectedBy == StageDeveloper) {
			return ErrInvalidMove // reopen is for finished or developer-rejected items
		}
		if item.Quote != nil && (to == StateAccepted || to == StateWithDeveloper) {
			// The price goes and the walk with it, before the notices are
			// queued, so every requester (a dropped one too) is told.
			item.Quote = nil
			if err := q.resetWalk(ctx, tx, item); err != nil {
				return err
			}
		}
		if err := q.applyMove(ctx, tx, item, to, a.ID, reason, q.cfg.Now()); err != nil {
			return err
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
