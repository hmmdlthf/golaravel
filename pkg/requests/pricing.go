package requests

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/golaravel/golaravel/pkg/support"
)

// maxMajorUnits is the largest quote, in major units.
const maxMajorUnits = 1_000_000_000

// maxMinorUnits is the largest price, in minor units (two decimals).
const maxMinorUnits = maxMajorUnits * 100

const (
	choicePass    = "pass"
	choicePay     = "pay"
	choiceDecline = "decline"

	payerRequester = "requester"
	pricingBy      = "pricing"
	allDeclined    = "Every requester declined the price."
)

// ParseQuote reads the first line of a comment that starts with /quote, as
// the developer types it on an issue. The line is "/quote free", "/quote 0" or
// "/quote" and one amount in major units with at most two decimals ("500" is
// 50000 minor units, "12.50" is 1250). Anything else on that line, a negative
// or non-numeric amount, more than two decimals or more than 1,000,000,000
// major units is not a quote. CommentID is left zero.
func ParseQuote(comment string) (q Quote, ok bool) {
	for _, line := range strings.Split(comment, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "/quote") {
			continue
		}
		rest := line[len("/quote"):]
		if rest != "" && rest[0] != ' ' && rest[0] != '\t' {
			continue // "/quoted", "/quotes"
		}
		args := strings.Fields(rest)
		if len(args) != 1 {
			return Quote{}, false
		}
		if strings.EqualFold(args[0], "free") {
			return Quote{Free: true}, true
		}
		amount, ok := parseAmount(args[0])
		if !ok {
			return Quote{}, false
		}
		if amount == 0 {
			return Quote{Free: true}, true
		}
		return Quote{Amount: amount}, true
	}
	return Quote{}, false
}

// parseAmount turns "500" or "12.50" into minor units.
func parseAmount(s string) (int64, bool) {
	whole, frac, _ := strings.Cut(s, ".")
	if whole == "" || len(whole) > 10 || len(frac) > 2 || (strings.Contains(s, ".") && frac == "") {
		return 0, false
	}
	var w, f int64
	for _, c := range whole {
		if c < '0' || c > '9' {
			return 0, false
		}
		w = w*10 + int64(c-'0')
	}
	if w > maxMajorUnits {
		return 0, false
	}
	for _, c := range frac {
		if c < '0' || c > '9' {
			return 0, false
		}
		f = f*10 + int64(c-'0')
	}
	if len(frac) == 1 {
		f *= 10
	}
	if w == maxMajorUnits && f > 0 {
		return 0, false
	}
	return w*100 + f, true
}

func formatAmount(minor int64) string { return fmt.Sprintf("%d.%02d", minor/100, minor%100) }

// ---- the walk ----

// sourceWalk is where one requester stands in the price walk.
type sourceWalk struct {
	dropped bool
	payer   string // the stage that pays
	offer   *int64 // every stage passed: the price shown to the requester
	waitAt  *Stage // the first stage with no decision
	above   int64  // the price that reaches waitAt
}

// walkLadder walks a ladder from its top down, starting at the quote. A
// decision covers a requester only when the price that reaches the stage is
// no higher than the price the stage saw when it decided.
func walkLadder(ladder []Stage, quote int64, decs map[Stage]*Decision) sourceWalk {
	price := quote
	for i := len(ladder) - 1; i >= 0; i-- {
		st := ladder[i]
		d := decs[st]
		if d == nil || price > d.Above {
			// No decision, or one made without seeing this price: the stage
			// decides again.
			return sourceWalk{waitAt: &st, above: price}
		}
		switch d.Choice {
		case choicePass:
			price = d.Price
		case choicePay:
			return sourceWalk{payer: st.Name}
		default:
			return sourceWalk{dropped: true}
		}
	}
	return sourceWalk{offer: &price}
}

func decisionMap(decs []*Decision) map[Stage]*Decision {
	m := make(map[Stage]*Decision, len(decs))
	for _, d := range decs {
		m[d.Stage] = d
	}
	return m
}

// walking reports whether a requester is still in the walk at the ladder.
func walking(s *Source) bool { return !s.Dropped && s.Payer == "" && s.Offer == nil }

// waitingStages lists the stages the approver may decide for: the stages
// where a requester waits that match the approver, each with the highest
// price that reaches it.
func waitingStages(a *Approver, item *Item, sources []*Source, decs []*Decision) map[Stage]int64 {
	out := map[Stage]int64{}
	if a == nil || a.Stage == "" || item.State != StateQuoted || item.Quote == nil {
		return out
	}
	dm := decisionMap(decs)
	for _, s := range sources {
		if !walking(s) {
			continue
		}
		w := walkLadder(s.Ladder, *item.Quote, dm)
		if w.waitAt == nil || !a.stageMatches(*w.waitAt) {
			continue
		}
		if cur, ok := out[*w.waitAt]; !ok || w.above > cur {
			out[*w.waitAt] = w.above
		}
	}
	return out
}

// onLadder reports whether the approver's stage is on the ladder of a
// requester who has not dropped.
func (a *Approver) onLadder(sources []*Source) bool {
	for _, s := range sources {
		if s.Dropped {
			continue
		}
		for _, st := range s.Ladder {
			if a.stageMatches(st) {
				return true
			}
		}
	}
	return false
}

// noticeFor queues one notice for one requester.
func (q *Queue) noticeFor(ctx context.Context, tx Tx, it *Item, s *Source, now time.Time, key string, args map[string]string) error {
	if args == nil {
		args = map[string]string{}
	}
	payload, err := json.Marshal(map[string]any{"source": s.ID, "notice": key, "args": args})
	if err != nil {
		return err
	}
	return tx.Enqueue(ctx, &Job{ID: newID("JOB-"), ItemID: it.ID, Kind: JobNotify, Payload: string(payload), RunAt: now})
}

// resetWalk forgets a walk: the decisions, and every payer, offer and drop of
// the requesters, so a new walk offers the price to all of them again.
func (q *Queue) resetWalk(ctx context.Context, tx Tx, item *Item) error {
	if err := tx.ClearDecisions(ctx, item.ID); err != nil {
		return err
	}
	sources, err := tx.Sources(ctx, item.ID)
	if err != nil {
		return err
	}
	for _, s := range sources {
		if !s.Dropped && s.Payer == "" && s.Offer == nil {
			continue
		}
		s.Dropped, s.Payer, s.Offer = false, "", nil
		if err := tx.UpdateSource(ctx, s); err != nil {
			return err
		}
	}
	return nil
}

// startQuoteWalk starts the price walk of an item that entered the quoted
// state or got another quote: the old walk is forgotten, every requester is
// in again, and the quote goes down the ladders. It returns the offers made,
// to be published once the transaction commits.
func (q *Queue) startQuoteWalk(ctx context.Context, tx Tx, item *Item) ([]*PriceOfferedEvent, error) {
	if err := q.resetWalk(ctx, tx, item); err != nil {
		return nil, err
	}
	return q.advanceWalk(ctx, tx, item, q.cfg.Now())
}

// advanceWalk applies the decisions so far to every requester still in the
// walk, tells the ones whose fate changed, and settles the item when every
// requester is dropped or has a payer. Each notice is queued when the fate
// changes, so it is sent once per requester and walk. It returns one
// PriceOfferedEvent per requester offered a price in this call, for the caller
// to publish after the commit.
func (q *Queue) advanceWalk(ctx context.Context, tx Tx, item *Item, now time.Time) (offers []*PriceOfferedEvent, err error) {
	if item.State != StateQuoted || item.Quote == nil {
		return nil, nil
	}
	sources, err := tx.Sources(ctx, item.ID)
	if err != nil {
		return nil, err
	}
	decs, err := tx.Decisions(ctx, item.ID)
	if err != nil {
		return nil, err
	}
	dm := decisionMap(decs)
	for _, s := range sources {
		if !walking(s) {
			continue
		}
		w := walkLadder(s.Ladder, *item.Quote, dm)
		var key string
		var args map[string]string
		switch {
		case w.dropped:
			s.Dropped, key = true, "dropped"
		case w.payer != "":
			s.Payer, key = w.payer, "paid_for"
		case w.offer != nil:
			s.Offer, key = w.offer, "price"
			args = map[string]string{"amount": formatAmount(*w.offer), "currency": q.cfg.Pricing.Currency}
			offers = append(offers, &PriceOfferedEvent{
				Item: item, SourceID: s.ID, TicketID: s.TicketID, Amount: *w.offer, Currency: q.cfg.Pricing.Currency,
			})
		default:
			continue
		}
		if err := tx.UpdateSource(ctx, s); err != nil {
			return nil, err
		}
		if err := q.noticeFor(ctx, tx, item, s, now, key, args); err != nil {
			return nil, err
		}
	}
	live, paid := 0, 0
	for _, s := range sources {
		if s.Dropped {
			continue
		}
		live++
		if s.Payer != "" {
			paid++
		}
	}
	switch {
	case live == 0:
		// The item keeps the declined amount, so the issue that still shows
		// the same /quote does not bring it back.
		if err := q.applyMove(ctx, tx, item, StateRejected, pricingBy, allDeclined, now); err != nil {
			return nil, err
		}
		amount := *item.Quote
		if err := q.enqueueIssueJob(ctx, tx, item, JobIssueComment, map[string]string{"text": allDeclined}, declinedJobID(item.ID, "comment", amount, item.Version), now); err != nil {
			return nil, err
		}
		return offers, q.enqueueIssueJob(ctx, tx, item, JobIssueClose, map[string]string{"reason": "not_planned"}, declinedJobID(item.ID, "close", amount, item.Version), now)
	case paid == live:
		if err := q.applyMove(ctx, tx, item, StateAgreed, pricingBy, "", now); err != nil {
			return nil, err
		}
		return offers, q.enqueueIssueJob(ctx, tx, item, JobIssueLabel, map[string]string{"label": agreedLabel}, newID("JOB-"), now)
	}
	return offers, nil
}

// emitOffers publishes the offers a committed transaction made.
func (q *Queue) emitOffers(offers []*PriceOfferedEvent) {
	for _, o := range offers {
		q.emit(o)
	}
}

// enqueueIssueJob adds a tracker job; without a tracker there is nothing to do.
func (q *Queue) enqueueIssueJob(ctx context.Context, tx Tx, item *Item, kind string, payload map[string]string, jobID string, now time.Time) error {
	if q.cfg.Tracker == nil {
		return nil
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	return tx.Enqueue(ctx, &Job{ID: jobID, ItemID: item.ID, Kind: kind, Payload: string(b), RunAt: now})
}

// declinedJobID is the same for one rejection and different for the next, so
// a rejection that is retried posts once, and a later all-decline at an amount
// declined before still posts. version is the item's Version as the rejection
// wrote it: every write of the item bumps it.
func declinedJobID(itemID, purpose string, amount int64, version int) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s|declined-%s|%d|%d", itemID, purpose, amount, version)))
	return "JOB-" + hex.EncodeToString(sum[:])[:32]
}

// declinedQuote reports whether the item was rejected because every
// requester declined its price; it then still holds that price.
func declinedQuote(i *Item) bool {
	return i.State == StateRejected && i.RejectedBy == StageDeveloper && i.RejectReason == allDeclined && i.Quote != nil
}

// ---- developer: the quote ----

// SetQuote is the developer's quote when no tracker is set. A free quote
// accepts the item, as Accept does. Otherwise the item is quoted at amount
// (minor units) and the price walk starts; a new amount on a quoted item
// starts it again. A bug cannot be quoted, and an agreed item cannot be
// quoted again.
func (q *Queue) SetQuote(ctx context.Context, a *Approver, id string, amount int64, free bool) error {
	if a == nil || !a.Developer {
		return ErrNotFound
	}
	if q.cfg.Tracker != nil {
		return ErrTrackerDecides
	}
	if !q.cfg.Pricing.Enabled {
		return ErrPricingOff
	}
	if !free {
		if amount <= 0 {
			return fmt.Errorf("%w: the amount must be above zero", ErrInvalid)
		}
		if amount > maxMinorUnits {
			return fmt.Errorf("%w: the amount is above the largest quote", ErrInvalid)
		}
	}
	var changed *Item
	var from State
	var offers []*PriceOfferedEvent
	err := q.cfg.Store.Tx(ctx, func(tx Tx) error {
		changed, offers = nil, nil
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
		if item.Kind != support.IntakeFeature {
			return fmt.Errorf("%w: only features are priced", ErrInvalid)
		}
		from = item.State
		to := StateQuoted
		if free {
			to = StateAccepted
		}
		if !CanMove(item.Kind, from, to, true) {
			return ErrInvalidMove
		}
		if !free && from == StateQuoted && item.Quote != nil && *item.Quote == amount {
			return nil // the same quote again changes nothing
		}
		now := q.cfg.Now()
		if free {
			item.Quote = nil
			if err := q.resetWalk(ctx, tx, item); err != nil {
				return err
			}
			if err := q.applyMove(ctx, tx, item, to, a.ID, "", now); err != nil {
				return err
			}
		} else {
			item.Quote = &amount
			if err := q.applyMove(ctx, tx, item, to, a.ID, "", now); err != nil {
				return err
			}
			if offers, err = q.startQuoteWalk(ctx, tx, item); err != nil {
				return err
			}
		}
		changed = item
		return nil
	})
	if err != nil {
		return err
	}
	if changed != nil {
		q.emit(&ItemChangedEvent{Item: changed, From: from, To: changed.State})
		q.emitOffers(offers)
	}
	return nil
}

// ---- approvers: the price ----

// AwaitingPrice lists the quoted items where at least one requester waits at
// a stage the approver stands at. As in Open, only the developer gets the
// quote and the issue on them.
func (q *Queue) AwaitingPrice(ctx context.Context, a *Approver) ([]*Item, error) {
	if !q.cfg.Pricing.Enabled {
		return nil, ErrPricingOff
	}
	if a == nil || a.Stage == "" {
		return nil, nil
	}
	items, err := q.cfg.Store.Items(ctx, ItemFilter{States: []State{StateQuoted}, Kind: support.IntakeFeature})
	if err != nil {
		return nil, err
	}
	var out []*Item
	for _, i := range items {
		sources, decs, err := q.walkData(ctx, q.cfg.Store, i.ID)
		if err != nil {
			return nil, err
		}
		if len(waitingStages(a, i, sources, decs)) > 0 {
			out = append(out, i)
		}
	}
	return itemsFor(a, out), nil
}

func (q *Queue) walkData(ctx context.Context, r Reader, id string) ([]*Source, []*Decision, error) {
	sources, err := r.Sources(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	decs, err := r.Decisions(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	return sources, decs, nil
}

// waitingFor finds the one stage the approver decides at. It answers
// ErrNotFound for an item the approver may not open (the rule of Open, so an
// unknown ID and a forbidden one look alike), for one whose requesters are not
// at the approver's stage, and for one where no requester waits at it;
// ErrConflict when that stage has already decided; and ErrInvalid for a bug or
// an approver with no tenant who stands at several tenants' stages. The
// ErrInvalid answers go only to someone who may open the item.
func (q *Queue) waitingFor(ctx context.Context, r Reader, a *Approver, id string) (*Item, []*Source, Stage, int64, error) {
	var none Stage
	if a == nil || a.Stage == "" || a.Stage == StageDeveloper {
		return nil, nil, none, 0, ErrNotFound
	}
	item, err := r.Item(ctx, id)
	if err != nil {
		return nil, nil, none, 0, err
	}
	hist, err := r.History(ctx, id)
	if err != nil {
		return nil, nil, none, 0, err
	}
	sources, decs, err := q.walkData(ctx, r, id)
	if err != nil {
		return nil, nil, none, 0, err
	}
	// Who may not open the item gets the answer an unknown ID gets, whatever
	// its kind or state; only then are the other checks told apart.
	if !a.mayOpenPriced(item, hist, sources) || !a.onLadder(sources) {
		return nil, nil, none, 0, ErrNotFound
	}
	if item.Kind != support.IntakeFeature {
		return nil, nil, none, 0, fmt.Errorf("%w: only features are priced", ErrInvalid)
	}
	waiting := waitingStages(a, item, sources, decs)
	switch len(waiting) {
	case 0:
		for _, d := range decs {
			if a.stageMatches(d.Stage) {
				return nil, nil, none, 0, ErrConflict
			}
		}
		return nil, nil, none, 0, ErrNotFound
	case 1:
		for st, above := range waiting {
			return item, sources, st, above, nil
		}
	}
	return nil, nil, none, 0, fmt.Errorf("%w: several tenants wait at this stage; act for one tenant", ErrInvalid)
}

// PriceFor returns the price that reaches the approver's stage: the highest
// one when requesters reach it at different prices. The item must be quoted
// and a requester must wait at the approver's stage, else ErrNotFound. An
// approver with no tenant who stands at the same stage of several tenants
// gets ErrInvalid and must act for one tenant.
func (q *Queue) PriceFor(ctx context.Context, a *Approver, id string) (above int64, err error) {
	if !q.cfg.Pricing.Enabled {
		return 0, ErrPricingOff
	}
	_, _, _, above, err = q.waitingFor(ctx, q.cfg.Store, a, id)
	return above, err
}

// DecidePrice is the approver's choice at their stage: "pass" the price on
// (price is the new price, not below the one from above), "pay" it at this
// stage, or "decline" it, which drops the requesters below. A stage decides
// once per item and walk (ErrConflict). An approver with no tenant who stands
// at the same stage of several tenants gets ErrInvalid and must act for one
// tenant.
func (q *Queue) DecidePrice(ctx context.Context, a *Approver, id, choice string, price int64) error {
	if !q.cfg.Pricing.Enabled {
		return ErrPricingOff
	}
	switch choice {
	case choicePass:
		if price <= 0 {
			return fmt.Errorf("%w: the price must be above zero", ErrInvalid)
		}
		if price > maxMinorUnits {
			return fmt.Errorf("%w: the price is above the largest quote", ErrInvalid)
		}
	case choicePay, choiceDecline:
		price = 0
	default:
		return fmt.Errorf("%w: choice must be pass, pay or decline", ErrInvalid)
	}
	var changed *Item
	var from State
	var offers []*PriceOfferedEvent
	err := q.cfg.Store.Tx(ctx, func(tx Tx) error {
		changed, offers = nil, nil
		item, _, stage, above, err := q.waitingFor(ctx, tx, a, id)
		if err != nil {
			return err
		}
		if choice == choicePass && price < above {
			return ErrBelowFloor
		}
		now := q.cfg.Now()
		from = item.State
		if err := tx.PutDecision(ctx, &Decision{ItemID: id, Stage: stage, Choice: choice, Price: price, Above: above, By: a.ID, At: now}); err != nil {
			return err
		}
		reason := choice
		if choice == choicePass {
			reason = fmt.Sprintf("pass %d", price)
		}
		if err := tx.AddHistory(ctx, &History{
			ID: newID("HIS-"), ItemID: id, From: StateQuoted, To: StateQuoted, Stage: stage, By: a.ID, Reason: reason, At: now,
		}); err != nil {
			return err
		}
		if offers, err = q.advanceWalk(ctx, tx, item, now); err != nil {
			return err
		}
		changed = item
		return nil
	})
	if err != nil {
		return err
	}
	if changed.State != from {
		q.emit(&ItemChangedEvent{Item: changed, From: from, To: changed.State})
	}
	q.emitOffers(offers)
	return nil
}

// RequesterAnswer is a requester's answer to the price they were shown:
// accept pays it themselves, decline leaves the request. The requester is
// found by user key and tenant on an item that offered them a price (else
// ErrNotFound); a second answer is ErrConflict.
func (q *Queue) RequesterAnswer(ctx context.Context, user *support.Identity, id string, accept bool) error {
	if !q.cfg.Pricing.Enabled {
		return ErrPricingOff
	}
	if user == nil || user.UserKey == "" {
		return ErrNotFound
	}
	var changed *Item
	var from State
	var offers []*PriceOfferedEvent
	err := q.cfg.Store.Tx(ctx, func(tx Tx) error {
		changed, offers = nil, nil
		item, err := tx.Item(ctx, id)
		if err != nil {
			return err
		}
		sources, err := tx.Sources(ctx, id)
		if err != nil {
			return err
		}
		var src *Source
		answered := false
		for _, s := range sources {
			if s.UserKey != user.UserKey || s.TenantID != user.TenantID || s.Offer == nil {
				continue
			}
			if s.Payer != "" || s.Dropped {
				answered = true
			} else if src == nil {
				src = s
			}
		}
		switch {
		case src != nil:
		case answered:
			return ErrConflict
		default:
			return ErrNotFound
		}
		if item.Kind != support.IntakeFeature {
			return fmt.Errorf("%w: only features are priced", ErrInvalid)
		}
		if item.State != StateQuoted {
			return ErrNotFound
		}
		now := q.cfg.Now()
		from = item.State
		reason := "accept"
		if accept {
			src.Payer = payerRequester
		} else {
			src.Dropped, reason = true, "decline"
		}
		if err := tx.UpdateSource(ctx, src); err != nil {
			return err
		}
		if !accept {
			if err := q.noticeFor(ctx, tx, item, src, now, "dropped", nil); err != nil {
				return err
			}
		}
		if err := tx.AddHistory(ctx, &History{
			ID: newID("HIS-"), ItemID: id, From: StateQuoted, To: StateQuoted, By: payerRequester, Reason: reason, At: now,
		}); err != nil {
			return err
		}
		if offers, err = q.advanceWalk(ctx, tx, item, now); err != nil {
			return err
		}
		changed = item
		return nil
	})
	if err != nil {
		return err
	}
	if changed.State != from {
		q.emit(&ItemChangedEvent{Item: changed, From: from, To: changed.State})
	}
	q.emitOffers(offers)
	return nil
}
