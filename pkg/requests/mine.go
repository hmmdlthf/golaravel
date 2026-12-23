package requests

import (
	"context"
	"errors"
	"sort"

	"github.com/hmmdlthf/golaravel/pkg/support"
)

const (
	maxUserSources = 200 // most recent requests read for one user
	maxMergeHops   = 5   // merged items followed to the one that is kept
)

// stepOf is how far a state is on the way from sent to done, 1 to
// support.RequestSteps; 0 for a state that is no step of its own.
func stepOf(s State) int {
	switch s {
	case StatePending:
		return 1
	case StateWithDeveloper:
		return 2
	case StateAccepted, StateQuoted, StateAgreed:
		return 3
	case StateInProgress:
		return 4
	case StateDone:
		return 5
	}
	return 0
}

// UserRequests lists what a chat user asked for, newest first, with how far
// each request is. A request merged into another shows that one's progress,
// and two of the user's own that were merged are listed once.
func (q *Queue) UserRequests(ctx context.Context, id support.Identity) ([]support.UserRequest, error) {
	if id.UserKey == "" {
		return nil, nil
	}
	sources, err := q.cfg.Store.UserSources(ctx, id.TenantID, id.UserKey, maxUserSources)
	if err != nil {
		return nil, err
	}
	out := []support.UserRequest{}
	at := map[string]int{} // item ID to its index in out
	for _, s := range sources {
		item, err := q.mergedItem(ctx, s.ItemID)
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if i, seen := at[item.ID]; seen {
			// Sources come newest first: the request began with the oldest.
			out[i].CreatedAt, out[i].TicketID = s.CreatedAt, s.TicketID
			continue
		}
		r := support.UserRequest{
			ID: item.ID, TicketID: s.TicketID, Kind: item.Kind, Summary: item.Summary,
			State: string(item.State), Step: stepOf(item.State), Steps: support.RequestSteps,
			CreatedAt: s.CreatedAt, UpdatedAt: item.UpdatedAt,
		}
		switch {
		case item.State == StateRejected:
			r.Reason = item.RejectReason
			if r.Step, err = q.stepReached(ctx, item.ID); err != nil {
				return nil, err
			}
		case s.Dropped: // this requester declined the price
			r.State = string(StateRejected)
		}
		at[item.ID] = len(out)
		out = append(out, r)
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}

// mergedItem returns the item, or the one it was merged into.
func (q *Queue) mergedItem(ctx context.Context, id string) (*Item, error) {
	item, err := q.cfg.Store.Item(ctx, id)
	for hop := 0; err == nil && item.State == StateMerged && item.MergedInto != "" && hop < maxMergeHops; hop++ {
		item, err = q.cfg.Store.Item(ctx, item.MergedInto)
	}
	return item, err
}

// stepReached is the last step a rejected item was at before it ended.
func (q *Queue) stepReached(ctx context.Context, id string) (int, error) {
	hist, err := q.cfg.Store.History(ctx, id)
	if err != nil {
		return 0, err
	}
	step := 1
	for _, h := range hist {
		if h.To == StateRejected {
			if n := stepOf(h.From); n > 0 {
				step = n
			}
		}
	}
	return step, nil
}
