package payment

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Dispute events. EventDisputeCreated fires once for a new dispute, and
// EventDisputeUpdated on every change of status, a new dispute included.
// "dispute.<status>" (dispute.won, dispute.lost, ...) fires as well.
const (
	EventDisputeCreated = "dispute.created"
	EventDisputeUpdated = "dispute.updated"
)

// EventDisputeAlert fires for an early warning that a payment may be
// disputed (payload: DisputeAlert). Refunding it in time avoids the dispute.
const EventDisputeAlert = "dispute.alert"

// DisputeAlert is the payload of EventDisputeAlert.
type DisputeAlert struct {
	Payment  *Payment
	Kind     DisputeAlertKind
	Refunded bool // the customer already has the money back
}

// DisputeEvent is the payload of the dispute events.
type DisputeEvent struct {
	Dispute *Dispute
	Payment *Payment
	From    DisputeStatus // empty for a new dispute
	Source  string        // "webhook", "sync", "respond", "ask" or "accept"
}

// DisputeStore returns the store disputes are kept in.
func (m *Manager) DisputeStore() DisputeStore { return m.disputes }

// Dispute returns a dispute.
func (m *Manager) Dispute(ctx context.Context, id string) (*Dispute, error) {
	sc, err := m.scope(ctx)
	if err != nil {
		return nil, err
	}
	d, err := m.disputes.Dispute(ctx, id)
	if err != nil {
		return nil, err
	}
	if !sc.owns(d.TenantID) {
		return nil, ErrNotFound
	}
	return d, nil
}

// Disputes lists the scope's disputes, newest first. Open ones that need a
// response have a deadline: show them where staff will see them.
func (m *Manager) Disputes(ctx context.Context, q DisputeQuery) ([]*Dispute, int, error) {
	sc, err := m.scope(ctx)
	if err != nil {
		return nil, 0, err
	}
	q.TenantID, q.AllTenants = sc.tenant, sc.all
	list, n, err := m.disputes.Disputes(ctx, q)
	return keepOwned(sc, list, func(d *Dispute) string { return d.TenantID }), n, err
}

func (m *Manager) disputer(ctx context.Context, gatewayID string) (Disputer, *GatewayConfig, error) {
	gw, cfg, d, err := m.gateway(ctx, gatewayID, false)
	if err != nil {
		return nil, nil, err
	}
	dp, ok := gw.(Disputer)
	if !ok || !d.Features.Disputes {
		return nil, nil, fmt.Errorf("%w: answer %s disputes in its own dashboard", ErrNotSupported, d.Label)
	}
	return dp, cfg, nil
}

// SyncDispute reads a dispute again at the gateway.
func (m *Manager) SyncDispute(ctx context.Context, id string) (*Dispute, error) {
	d, err := m.Dispute(ctx, id)
	if err != nil {
		return nil, err
	}
	dp, cfg, err := m.disputer(ctx, d.GatewayID)
	if err != nil {
		return nil, err
	}
	u, err := dp.FetchDispute(ctx, d.GatewayRef)
	if err != nil {
		return nil, err
	}
	u.GatewayRef = d.GatewayRef
	return m.applyDispute(ctx, cfg, u, "sync", nil)
}

// SyncDisputes asks the gateway for the disputes opened since a time (zero
// for all of them), and records those whose notification was missed. It
// returns how many of them belong to this app's payments.
func (m *Manager) SyncDisputes(ctx context.Context, gatewayID string, since time.Time) (int, error) {
	dp, cfg, err := m.disputer(ctx, gatewayID)
	if err != nil {
		return 0, err
	}
	n, err := m.syncDisputes(ctx, cfg, since, dp.Disputes)
	if gd, ok := dp.(GatewayDisputer); ok && err == nil {
		var more int
		more, err = m.syncDisputes(ctx, cfg, since, gd.GatewayDisputes)
		n += more
	}
	return n, err
}

func (m *Manager) syncDisputes(ctx context.Context, cfg *GatewayConfig, since time.Time,
	page func(ctx context.Context, cursor string) ([]*DisputeUpdate, string, error)) (int, error) {
	n, cursor := 0, ""
	for {
		list, next, err := page(ctx, cursor)
		if err != nil {
			return n, err
		}
		for _, u := range list {
			if !u.OpenedAt.IsZero() && u.OpenedAt.Before(since) {
				return n, nil
			}
			d, err := m.applyDispute(ctx, cfg, u, "sync", nil)
			if err != nil {
				return n, err
			}
			if d != nil {
				n++
			}
		}
		if next == "" || next == cursor {
			return n, nil
		}
		cursor = next
	}
}

// RespondDispute hands in the evidence for a dispute. It can be done once,
// so collect everything first. When it returns an error, nothing was
// decided: fix it and call it again.
func (m *Manager) RespondDispute(ctx context.Context, id string, e DisputeEvidence) (*Dispute, error) {
	if e.empty() {
		return nil, errors.New("payment: the evidence is empty")
	}
	for _, f := range e.Files {
		if len(f.Data) == 0 {
			return nil, fmt.Errorf("payment: the file %q is empty", f.Name)
		}
	}
	return m.answerDispute(ctx, id, "respond", func(dp Disputer, d *Dispute, p *Payment) (*DisputeUpdate, error) {
		e.CustomerName = Pick(e.CustomerName, p.CustomerName)
		e.CustomerEmail = Pick(e.CustomerEmail, p.CustomerEmail)
		u, err := dp.RespondDispute(ctx, d, &e)
		if err != nil {
			return nil, err
		}
		if u.SubmittedAt == nil {
			now := time.Now()
			u.SubmittedAt = &now
		}
		return u, nil
	}, &e)
}

// AskCustomer asks the customer behind a dispute AtGateway for more details.
// The dispute is under review until they answer.
func (m *Manager) AskCustomer(ctx context.Context, id, message string) (*Dispute, error) {
	if strings.TrimSpace(message) == "" {
		return nil, errors.New("payment: the question is empty")
	}
	return m.answerDispute(ctx, id, "ask", func(dp Disputer, d *Dispute, _ *Payment) (*DisputeUpdate, error) {
		a, ok := dp.(GatewayDisputer)
		if !ok || !d.AtGateway {
			return nil, fmt.Errorf("%w: contact the customer yourself", ErrNotSupported)
		}
		return a.AskCustomer(ctx, d, message)
	}, nil)
}

// AcceptDispute gives in to a dispute: the customer keeps the money. It
// can't be undone.
func (m *Manager) AcceptDispute(ctx context.Context, id string) (*Dispute, error) {
	return m.answerDispute(ctx, id, "accept", func(dp Disputer, d *Dispute, _ *Payment) (*DisputeUpdate, error) {
		return dp.AcceptDispute(ctx, d)
	}, nil)
}

func (m *Manager) answerDispute(ctx context.Context, id, source string,
	answer func(dp Disputer, d *Dispute, p *Payment) (*DisputeUpdate, error), e *DisputeEvidence) (*Dispute, error) {
	defer m.lock("answer:" + id)() // two staff members at once
	d, err := m.Dispute(ctx, id)
	if err != nil {
		return nil, err
	}
	if d.Status != DisputeNeedsResponse {
		return nil, fmt.Errorf("payment: the dispute is %s and takes no response", strings.ToLower(d.Status.Label()))
	}
	dp, cfg, err := m.disputer(ctx, d.GatewayID)
	if err != nil {
		return nil, err
	}
	p, err := m.store.Payment(ctx, d.PaymentID)
	if err != nil {
		return nil, err
	}
	u, err := answer(dp, d, p)
	if err != nil {
		m.logf(ctx, d.PaymentID, "dispute", p.Status, p.Status, "Dispute answer failed: "+err.Error())
		return nil, err
	}
	u.GatewayRef = d.GatewayRef
	return m.applyDispute(ctx, cfg, u, source, e)
}

// applyDispute records what the gateway says about a dispute. It returns nil
// for a dispute of a payment made outside this app.
func (m *Manager) applyDispute(ctx context.Context, cfg *GatewayConfig, u *DisputeUpdate, source string, e *DisputeEvidence) (*Dispute, error) {
	if u.GatewayRef == "" {
		return nil, errors.New("payment: a dispute without an id")
	}
	defer m.lock("dispute:" + cfg.ID + ":" + u.GatewayRef)()
	for attempt := 0; ; attempt++ {
		d, err := m.disputes.DisputeByGatewayRef(ctx, cfg.ID, u.GatewayRef)
		isNew := errors.Is(err, ErrNotFound)
		if err != nil && !isNew {
			return nil, err
		}
		var p *Payment
		if isNew {
			p, err = m.find(ctx, cfg.ID, &Update{PaymentID: u.PaymentID, GatewayRef: u.PaymentRef})
			if errors.Is(err, ErrNotFound) {
				return nil, nil
			}
		} else {
			p, err = m.store.Payment(ctx, d.PaymentID)
		}
		if err != nil {
			return nil, err
		}
		now := time.Now()
		if isNew {
			d = &Dispute{ID: NewID("dp"), TenantID: p.TenantID, PaymentID: p.ID, Reference: p.Reference, CustomerEmail: p.CustomerEmail,
				GatewayID: cfg.ID, Driver: cfg.Driver, GatewayRef: u.GatewayRef, Status: DisputeNeedsResponse,
				Amount: p.Amount, Currency: p.Currency, Mode: p.Mode, OpenedAt: now, CreatedAt: now}
		}
		from := d.Status
		if isNew {
			from = ""
		}
		mergeDispute(d, u, now)
		if e != nil {
			d.Evidence = e
		}
		d.UpdatedAt = now
		if isNew {
			err = m.disputes.CreateDispute(ctx, d)
			if err != nil && attempt < 3 {
				if _, e2 := m.disputes.DisputeByGatewayRef(ctx, cfg.ID, u.GatewayRef); e2 == nil {
					continue // another server recorded it just now
				}
			}
		} else {
			err = m.disputes.UpdateDispute(ctx, d)
			if errors.Is(err, ErrVersionConflict) && attempt < 3 {
				continue
			}
		}
		if err != nil {
			return nil, err
		}
		if d.Status != from {
			m.disputeChanged(ctx, DisputeEvent{Dispute: jsonClone(d), Payment: p, From: from, Source: source})
		}
		return d, nil
	}
}

func mergeDispute(d *Dispute, u *DisputeUpdate, now time.Time) {
	if u.Status != "" {
		d.Status, d.Inquiry = u.Status, u.Inquiry
		if u.Status == DisputeNeedsResponse {
			d.SubmittedAt = nil // the gateway refused the evidence, or it's an appeal
		}
	}
	d.AtGateway = d.AtGateway || u.AtGateway
	if u.Amount > 0 {
		d.Amount = u.Amount
		d.Currency = Pick(strings.ToUpper(u.Currency), d.Currency)
	}
	if u.Fee > 0 || u.FeeCurrency != "" {
		d.Fee, d.FeeCurrency = u.Fee, strings.ToUpper(u.FeeCurrency)
	}
	d.Reason, d.ReasonCode = Pick(u.Reason, d.Reason), Pick(u.ReasonCode, d.ReasonCode)
	if u.DueAt != nil {
		d.DueAt = u.DueAt
	}
	if u.SubmittedAt != nil {
		d.SubmittedAt = u.SubmittedAt
	}
	if u.Status != "" {
		d.FailureReason = u.FailureReason
	}
	if !u.OpenedAt.IsZero() {
		d.OpenedAt = u.OpenedAt
	}
	for k, v := range u.Data {
		if d.Data == nil {
			d.Data = map[string]string{}
		}
		d.Data[k] = v
	}
	switch {
	case d.Status.Open():
		d.ClosedAt = nil // an appeal opens it again
	case d.ClosedAt == nil:
		d.ClosedAt = &now
	}
}

func (m *Manager) disputeChanged(ctx context.Context, ev DisputeEvent) {
	d := ev.Dispute
	msg := fmt.Sprintf("Dispute of %s: %s", d.Money(), strings.ToLower(d.Status.Label()))
	if d.Reason != "" {
		msg += " (" + strings.ReplaceAll(d.Reason, "_", " ") + ")"
	}
	m.logf(ctx, d.PaymentID, "dispute", ev.Payment.Status, ev.Payment.Status, msg)
	if ev.From == "" {
		_ = m.events.Dispatch(EventDisputeCreated, ev)
	}
	_ = m.events.Dispatch(EventDisputeUpdated, ev)
	_ = m.events.Dispatch("dispute."+string(d.Status), ev)
}

func (m *Manager) applyDisputeAlert(ctx context.Context, cfg *GatewayConfig, upd *Update) (*Payment, error) {
	a := upd.DisputeAlert
	p, err := m.find(ctx, cfg.ID, &Update{PaymentID: a.PaymentID, GatewayRef: a.PaymentRef})
	if errors.Is(err, ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer m.lock(p.ID)()
	if upd.EventID != "" {
		if seen, _ := m.store.SeenEvent(ctx, p.ID, upd.EventID); seen {
			return p, nil
		}
	}
	msg := map[DisputeAlertKind]string{DisputeAlertFraud: "The bank reported this payment as fraud; a refund can avoid a dispute",
		DisputeAlertComplaint: "The customer complained to their bank; a refund can avoid a dispute",
		DisputeAlertResolved:  "The card network refunded the customer"}[a.Kind]
	if err := m.store.AddLog(ctx, &Log{ID: logID(), PaymentID: p.ID, Event: "dispute_alert", From: p.Status, To: p.Status,
		Message: msg, EventID: upd.EventID, CreatedAt: time.Now()}); err != nil {
		return nil, err
	}
	_ = m.events.Dispatch(EventDisputeAlert, DisputeAlert{Payment: p, Kind: a.Kind, Refunded: a.Refunded || a.Kind == DisputeAlertResolved})
	return p, nil
}

// checkDisputes refuses a refund of money that a dispute holds or took.
func (m *Manager) checkDisputes(ctx context.Context, p *Payment, amount int64) error {
	list, _, err := m.disputes.Disputes(ctx, DisputeQuery{TenantID: p.TenantID, PaymentID: p.ID})
	if err != nil {
		return err
	}
	left := p.Refundable()
	for _, d := range list {
		switch {
		case d.Inquiry && d.Status.Open():
			// a refund is a good answer to an inquiry
		case d.Status.Open():
			return fmt.Errorf("%w: wait for the outcome, or accept the dispute", ErrDisputed)
		case (d.Status == DisputeLost || d.Status == DisputePrevented) && !d.Inquiry && d.Currency == p.Currency:
			left -= d.Amount
		}
	}
	if amount > left {
		return fmt.Errorf("%w: the customer got %s back through the dispute", ErrDisputed, FormatMoney(p.Refundable()-left, p.Currency))
	}
	return nil
}
