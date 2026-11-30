package payment

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// Payout events, fired on the manager's dispatcher. Every payout status
// change fires EventPayoutUpdated and "payout." + the new status
// ("payout.paid", "payout.failed", "payout.returned", ...); account changes
// fire EventPayoutAccountUpdated.
const (
	EventPayoutUpdated        = "payout.updated"
	EventPayoutAccountUpdated = "payout_account.updated"
)

// PayoutStatusEvent is the payload of payout events.
type PayoutStatusEvent struct {
	Payout *Payout
	From   PayoutStatus
	// Source: "send", "webhook", "sync", "retry", "cancel", "manual".
	Source string
	By     string
}

// PayoutAccountEvent is the payload of EventPayoutAccountUpdated.
type PayoutAccountEvent struct {
	Account *PayoutAccount
	From    AccountStatus
	Source  string
}

// PayoutStore returns the store payouts are kept in.
func (m *Manager) PayoutStore() PayoutStore { return m.payouts }

// payoutGateway is gateway() for payouts: the driver must pay out.
func (m *Manager) payoutGateway(ctx context.Context, gatewayID string, mustBeEnabled bool) (Gateway, *GatewayConfig, *Driver, error) {
	gw, cfg, d, err := m.gateway(ctx, gatewayID, mustBeEnabled)
	if err != nil {
		return nil, nil, nil, err
	}
	if _, ok := gw.(Payouter); !ok || !d.Features.Payouts {
		return nil, nil, nil, fmt.Errorf("%w: %s doesn't pay out", ErrNotSupported, d.Label)
	}
	return gw, cfg, d, nil
}

func (m *Manager) payoutEvent(ctx context.Context, e *PayoutEvent) {
	e.ID, e.CreatedAt = logID(), time.Now()
	if err := m.payouts.AddPayoutEvent(ctx, e); err != nil {
		m.log.Warn("payment: could not record payout history", "subject", e.SubjectID, "error", err)
	}
}

// ---- accounts ------------------------------------------------------------------

// PayoutAccountRequest opens a payout account.
type PayoutAccountRequest struct {
	Recipient Recipient
	// Details fill the driver's PayoutFields.
	Details map[string]string
	Data    map[string]string
}

// CreatePayoutAccount opens a recipient's account at a gateway: a Stripe
// Connect account (which then needs onboarding), a PayPal receiver, or bank
// details for manual payouts. The account takes the gateway's current mode.
func (m *Manager) CreatePayoutAccount(ctx context.Context, gatewayID string, req PayoutAccountRequest) (*PayoutAccount, error) {
	gw, cfg, d, err := m.payoutGateway(ctx, gatewayID, true)
	if err != nil {
		return nil, err
	}
	details := map[string]string{}
	for k, v := range req.Details {
		if _, ok := fieldOf(d.PayoutFields, k); ok {
			details[k] = strings.TrimSpace(v)
		}
	}
	var missing []string
	for _, f := range d.PayoutFields {
		if f.Required && details[f.Name] == "" {
			missing = append(missing, f.Label)
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("payment: a %s payout account needs %s", d.Label, strings.Join(missing, ", "))
	}
	now := time.Now()
	a := &PayoutAccount{ID: NewID("pa"), TenantID: cfg.TenantID, GatewayID: cfg.ID, Driver: d.Name, Mode: cfg.Mode,
		Recipient: req.Recipient, Status: AccountOnboarding, Details: details, Data: cloneMap(req.Data),
		CreatedAt: now, UpdatedAt: now}
	a.Recipient.Currency = normCurrency(a.Recipient.Currency)
	a.Recipient.Country = strings.ToUpper(strings.TrimSpace(a.Recipient.Country))
	upd, err := gw.(Payouter).CreatePayoutAccount(ctx, a)
	if err != nil {
		return nil, err
	}
	if upd != nil {
		applyAccountUpdate(a, upd)
	}
	if upd == nil || upd.Status == "" {
		a.Status = AccountActive
	}
	stored := jsonClone(a)
	if stored.Details, err = m.sealDetails(d, a.Details); err != nil {
		return nil, err
	}
	if err := m.payouts.CreatePayoutAccount(ctx, stored); err != nil {
		return nil, err
	}
	m.payoutEvent(ctx, &PayoutEvent{SubjectID: a.ID, Event: "created", To: string(a.Status),
		Message: "Opened at " + cfg.Name})
	return m.maskedAccount(d, stored), nil
}

func fieldOf(fields []Field, name string) (Field, bool) {
	for _, f := range fields {
		if f.Name == name {
			return f, true
		}
	}
	return Field{}, false
}

func applyAccountUpdate(a *PayoutAccount, u *PayoutAccountUpdate) {
	if u.GatewayRef != "" {
		a.GatewayRef = u.GatewayRef
	}
	if u.Status != "" {
		a.Status = u.Status
		a.RequirementsDue = append([]string(nil), u.RequirementsDue...)
		a.StatusReason = u.Reason
	}
	for k, v := range u.Data {
		if a.Data == nil {
			a.Data = map[string]string{}
		}
		a.Data[k] = v
	}
}

// sealDetails encrypts the secret payout fields.
func (m *Manager) sealDetails(d *Driver, details map[string]string) (map[string]string, error) {
	out := map[string]string{}
	for k, v := range details {
		if f, ok := fieldOf(d.PayoutFields, k); ok && f.Secret() && v != "" && !strings.HasPrefix(v, encPrefix) {
			enc, err := m.encrypt(v)
			if err != nil {
				return nil, err
			}
			v = enc
		}
		out[k] = v
	}
	return out, nil
}

// openDetails decrypts an account's details for the driver.
func (m *Manager) openDetails(a *PayoutAccount) (*PayoutAccount, error) {
	c := jsonClone(a)
	for k, v := range c.Details {
		plain, err := m.decrypt(v)
		if err != nil {
			return nil, err
		}
		c.Details[k] = plain
	}
	return c, nil
}

func (m *Manager) maskedAccount(d *Driver, a *PayoutAccount) *PayoutAccount {
	c := jsonClone(a)
	for k, v := range c.Details {
		if f, ok := fieldOf(d.PayoutFields, k); ok && f.Secret() && v != "" {
			plain, err := m.decrypt(v)
			if err != nil || len(plain) <= 4 {
				c.Details[k] = MaskedValue
			} else {
				c.Details[k] = MaskedValue + plain[len(plain)-4:]
			}
		}
	}
	return c
}

func (m *Manager) driverOf(name string) *Driver {
	if d, ok := m.registry.Driver(name); ok {
		return d
	}
	return &Driver{Name: name, Label: name}
}

// rawAccount loads an account in the call's scope, secrets still sealed.
func (m *Manager) rawAccount(ctx context.Context, id string) (*PayoutAccount, error) {
	sc, err := m.scope(ctx)
	if err != nil {
		return nil, err
	}
	a, err := m.payouts.PayoutAccount(ctx, id)
	if err != nil {
		return nil, err
	}
	if !sc.owns(a.TenantID) {
		return nil, ErrNotFound
	}
	return a, nil
}

// PayoutAccount returns an account, with secret details masked.
func (m *Manager) PayoutAccount(ctx context.Context, id string) (*PayoutAccount, error) {
	a, err := m.rawAccount(ctx, id)
	if err != nil {
		return nil, err
	}
	return m.maskedAccount(m.driverOf(a.Driver), a), nil
}

// PayoutAccounts lists the scope's accounts, newest first.
func (m *Manager) PayoutAccounts(ctx context.Context, q PayoutAccountQuery) ([]*PayoutAccount, int, error) {
	sc, err := m.scope(ctx)
	if err != nil {
		return nil, 0, err
	}
	q.TenantID, q.AllTenants = sc.tenant, sc.all
	list, n, err := m.payouts.PayoutAccounts(ctx, q)
	if err != nil {
		return nil, 0, err
	}
	list = keepOwned(sc, list, func(a *PayoutAccount) string { return a.TenantID })
	for i, a := range list {
		list[i] = m.maskedAccount(m.driverOf(a.Driver), a)
	}
	return list, n, nil
}

// changeAccount applies fn to an account under its lock and stores it.
func (m *Manager) changeAccount(ctx context.Context, id, source string, fn func(a *PayoutAccount) error) (*PayoutAccount, error) {
	defer m.lock(id)()
	a, err := m.rawAccount(ctx, id)
	if err != nil {
		return nil, err
	}
	from := a.Status
	if err := fn(a); err != nil {
		return nil, err
	}
	a.UpdatedAt = time.Now()
	if err := m.payouts.UpdatePayoutAccount(ctx, a); err != nil {
		return nil, err
	}
	if a.Status != from {
		m.payoutEvent(ctx, &PayoutEvent{SubjectID: a.ID, Event: source, From: string(from), To: string(a.Status),
			Message: strings.Join(a.RequirementsDue, ", ")})
		_ = m.events.Dispatch(EventPayoutAccountUpdated, PayoutAccountEvent{Account: m.maskedAccount(m.driverOf(a.Driver), a), From: from, Source: source})
	}
	return m.maskedAccount(m.driverOf(a.Driver), a), nil
}

// SyncPayoutAccount reads the account's status from the gateway.
func (m *Manager) SyncPayoutAccount(ctx context.Context, id string) (*PayoutAccount, error) {
	a, err := m.rawAccount(ctx, id)
	if err != nil {
		return nil, err
	}
	gw, _, _, err := m.payoutGateway(ctx, a.GatewayID, false)
	if err != nil {
		return nil, err
	}
	f, ok := gw.(PayoutAccountFetcher)
	if !ok {
		return m.maskedAccount(m.driverOf(a.Driver), a), nil
	}
	open, err := m.openDetails(a)
	if err != nil {
		return nil, err
	}
	upd, err := f.PayoutAccountStatus(ctx, open)
	if err != nil {
		return nil, err
	}
	return m.changeAccount(ctx, id, "sync", func(a *PayoutAccount) error {
		if a.Status != AccountDisabled || upd.Status == AccountDisabled {
			applyAccountUpdate(a, upd)
		}
		return nil
	})
}

// PayoutOnboardingLink returns a link to the gateway's hosted onboarding
// for the recipient. When they finish, the gateway sends them to the
// manager's return route, which syncs the account and redirects to
// returnURL (kept on the account, so the link can't be bent to another
// site).
func (m *Manager) PayoutOnboardingLink(ctx context.Context, id, returnURL string) (string, error) {
	a, err := m.rawAccount(ctx, id)
	if err != nil {
		return "", err
	}
	gw, _, _, err := m.payoutGateway(ctx, a.GatewayID, true)
	if err != nil {
		return "", err
	}
	ob, ok := gw.(PayoutOnboarder)
	if !ok {
		return "", ErrNotSupported
	}
	if a, err = m.changeAccount(ctx, id, "onboarding", func(a *PayoutAccount) error {
		if a.Data == nil {
			a.Data = map[string]string{}
		}
		if returnURL != "" {
			a.Data["return_url"] = returnURL
		}
		a.Data["onboarding_link_at"] = time.Now().UTC().Format(time.RFC3339)
		return nil
	}); err != nil {
		return "", err
	}
	if a, err = m.rawAccount(ctx, id); err != nil {
		return "", err
	}
	back := m.URLFor(ctx, a.TenantID, "payout-accounts/"+url.PathEscape(a.ID)+"/return")
	refresh := m.URLFor(ctx, a.TenantID, "payout-accounts/"+url.PathEscape(a.ID)+"/refresh")
	open, err := m.openDetails(a)
	if err != nil {
		return "", err
	}
	return ob.PayoutOnboardingLink(ctx, open, back, refresh)
}

// DisablePayoutAccount stops payouts to an account.
func (m *Manager) DisablePayoutAccount(ctx context.Context, id, reason string) (*PayoutAccount, error) {
	return m.changeAccount(ctx, id, "disabled", func(a *PayoutAccount) error {
		a.Status, a.StatusReason = AccountDisabled, reason
		return nil
	})
}

// EnablePayoutAccount undoes DisablePayoutAccount; the gateway's status is
// read again where the driver can.
func (m *Manager) EnablePayoutAccount(ctx context.Context, id string) (*PayoutAccount, error) {
	a, err := m.changeAccount(ctx, id, "enabled", func(a *PayoutAccount) error {
		if a.Status != AccountDisabled {
			return nil
		}
		a.Status, a.StatusReason = AccountActive, ""
		return nil
	})
	if err != nil {
		return nil, err
	}
	if synced, err := m.SyncPayoutAccount(ctx, id); err == nil {
		return synced, nil
	}
	return a, nil
}

// handleOnboardingReturn runs when the recipient comes back from
// onboarding; it returns where to send them ("" when no return URL was
// given: the handler shows a short page instead) and the account's status.
func (m *Manager) handleOnboardingReturn(ctx context.Context, id string) (string, AccountStatus, error) {
	a, err := m.payouts.PayoutAccount(ctx, id)
	if err != nil {
		return "", "", err
	}
	ctx, err = m.recordScope(ctx, a.TenantID)
	if err != nil {
		return "", "", err
	}
	status := a.Status
	if synced, err := m.SyncPayoutAccount(ctx, id); err != nil {
		m.log.Warn("payment: payout account sync after onboarding failed", "account", id, "error", err)
	} else {
		status = synced.Status
	}
	return a.Data["return_url"], status, nil
}

// ---- payouts -------------------------------------------------------------------

// PayoutRequest asks for a payout.
type PayoutRequest struct {
	AccountID string
	Amount    int64
	Currency  string
	// Key makes the request idempotent: a second SendPayout with the same
	// key returns the first payout. Use the reason for the payout
	// ("commission-statement:2026-03:partner-42"). Defaults to a new id.
	Key         string
	Reference   string
	Description string
	ApprovedBy  string
	Metadata    map[string]string
}

// SendPayout pays an account. It is idempotent on Key, refuses accounts
// that can't receive payouts, checks the driver's minimum and the daily
// limit, and records who approved it. When the gateway can't be reached the
// payout stays pending with LastError, and RetryPayout or SyncPayouts sends
// it again with the same idempotency key.
func (m *Manager) SendPayout(ctx context.Context, req PayoutRequest) (*Payout, error) {
	p, created, err := m.newPayout(ctx, req, "")
	if err != nil || !created {
		return p, err
	}
	return m.submit(ctx, p.ID, "send", req.ApprovedBy)
}

// newPayout checks a request and stores the pending payout; created is
// false when the key was already used.
func (m *Manager) newPayout(ctx context.Context, req PayoutRequest, batchID string) (*Payout, bool, error) {
	if req.Amount <= 0 {
		return nil, false, fmt.Errorf("payment: a payout needs a positive amount")
	}
	req.Currency = normCurrency(req.Currency)
	if len(req.Currency) != 3 {
		return nil, false, fmt.Errorf("payment: payout currency %q", req.Currency)
	}
	a, err := m.rawAccount(ctx, req.AccountID)
	if err != nil {
		return nil, false, fmt.Errorf("payout account %q: %w", req.AccountID, err)
	}
	key := strings.TrimSpace(req.Key)
	if key != "" {
		if prev, err := m.payouts.PayoutByKey(ctx, a.TenantID, key); err == nil {
			if prev.AccountID != a.ID || prev.Amount != req.Amount || prev.Currency != req.Currency {
				return nil, false, fmt.Errorf("%w: %s", ErrPayoutKeyConflict, key)
			}
			return prev, false, nil
		}
	}
	if a.Status != AccountActive {
		return nil, false, fmt.Errorf("%w (%s)", ErrPayoutAccountNotReady, a.Status)
	}
	_, cfg, d, err := m.payoutGateway(ctx, a.GatewayID, true)
	if err != nil {
		return nil, false, err
	}
	if cfg.Mode != a.Mode {
		return nil, false, fmt.Errorf("%w: the account was opened in %s mode, the gateway runs in %s mode", ErrModeMismatch, a.Mode, cfg.Mode)
	}
	if !d.SupportsCurrency(req.Currency) {
		return nil, false, fmt.Errorf("payment: %s doesn't pay out in %s", d.Label, req.Currency)
	}
	if min := d.PayoutMinimums[req.Currency]; req.Amount < min {
		return nil, false, fmt.Errorf("%w: %s pays out at least %s", ErrPayoutLimit, d.Label, FormatMoney(min, req.Currency))
	}
	if m.dailyCap != nil {
		if limit := m.dailyCap(ctx, a, req.Currency); limit > 0 {
			sent, err := m.sentToday(ctx, a, req.Currency)
			if err != nil {
				return nil, false, err
			}
			if sent+req.Amount > limit {
				return nil, false, fmt.Errorf("%w: %s a day to this account (%s already)", ErrPayoutLimit,
					FormatMoney(limit, req.Currency), FormatMoney(sent, req.Currency))
			}
		}
	}
	now := time.Now()
	p := &Payout{ID: NewID("po"), TenantID: a.TenantID, AccountID: a.ID, GatewayID: a.GatewayID, Driver: a.Driver,
		Mode: a.Mode, BatchID: batchID, Key: key, Amount: req.Amount, Currency: req.Currency, Reference: req.Reference,
		Description: req.Description, Status: PayoutPending, Attempts: 1, ApprovedBy: req.ApprovedBy,
		Metadata: cloneMap(req.Metadata), CreatedAt: now, UpdatedAt: now}
	if p.Key == "" {
		p.Key = p.ID
	}
	if err := m.payouts.CreatePayout(ctx, p); err != nil {
		if prev, err2 := m.payouts.PayoutByKey(ctx, a.TenantID, p.Key); err2 == nil {
			// created concurrently with the same key
			if prev.AccountID != a.ID || prev.Amount != req.Amount || prev.Currency != req.Currency {
				return nil, false, fmt.Errorf("%w: %s", ErrPayoutKeyConflict, key)
			}
			return prev, false, nil
		}
		return nil, false, err
	}
	m.payoutEvent(ctx, &PayoutEvent{SubjectID: p.ID, Event: "created", To: string(PayoutPending), By: req.ApprovedBy,
		Message: fmt.Sprintf("%s to %s", FormatMoney(p.Amount, p.Currency), Pick(a.Recipient.Name, a.Recipient.Email, a.ID))})
	return p, true, nil
}

// sentToday sums the account's payouts today that weren't refused.
func (m *Manager) sentToday(ctx context.Context, a *PayoutAccount, currency string) (int64, error) {
	list, _, err := m.payouts.Payouts(ctx, PayoutQuery{AccountID: a.ID, TenantID: a.TenantID, PerPage: 500})
	if err != nil {
		return 0, err
	}
	day := time.Now().Add(-24 * time.Hour)
	var sum int64
	for _, p := range list {
		if p.Currency == currency && p.CreatedAt.After(day) && p.Status != PayoutFailed && p.Status != PayoutCanceled {
			sum += p.Amount
		}
	}
	return sum, nil
}

// rawPayout loads a payout in the call's scope.
func (m *Manager) rawPayout(ctx context.Context, id string) (*Payout, error) {
	sc, err := m.scope(ctx)
	if err != nil {
		return nil, err
	}
	p, err := m.payouts.Payout(ctx, id)
	if err != nil {
		return nil, err
	}
	if !sc.owns(p.TenantID) {
		return nil, ErrNotFound
	}
	return p, nil
}

// Payout returns a payout.
func (m *Manager) Payout(ctx context.Context, id string) (*Payout, error) {
	return m.rawPayout(ctx, id)
}

// Payouts lists the scope's payouts, newest first.
func (m *Manager) Payouts(ctx context.Context, q PayoutQuery) ([]*Payout, int, error) {
	sc, err := m.scope(ctx)
	if err != nil {
		return nil, 0, err
	}
	q.TenantID, q.AllTenants = sc.tenant, sc.all
	list, n, err := m.payouts.Payouts(ctx, q)
	return keepOwned(sc, list, func(p *Payout) string { return p.TenantID }), n, err
}

// PayoutEvents returns the history of a payout, account or batch.
func (m *Manager) PayoutEvents(ctx context.Context, id string) ([]*PayoutEvent, error) {
	var err error
	switch {
	case strings.HasPrefix(id, "pa_"):
		_, err = m.rawAccount(ctx, id)
	case strings.HasPrefix(id, "pob_"):
		_, err = m.PayoutBatch(ctx, id)
	default:
		_, err = m.rawPayout(ctx, id)
	}
	if err != nil {
		return nil, err
	}
	return m.payouts.PayoutEvents(ctx, id)
}

// submit sends a pending payout to its gateway.
func (m *Manager) submit(ctx context.Context, id, source, by string) (*Payout, error) {
	p, err := m.rawPayout(ctx, id)
	if err != nil {
		return nil, err
	}
	if p.Status != PayoutPending {
		return p, nil
	}
	a, err := m.rawAccount(ctx, p.AccountID)
	if err != nil {
		return nil, err
	}
	if a.Status != AccountActive {
		return nil, fmt.Errorf("%w (%s)", ErrPayoutAccountNotReady, a.Status)
	}
	gw, _, _, err := m.payoutGateway(ctx, p.GatewayID, true)
	if err != nil {
		return nil, err
	}
	open, err := m.openDetails(a)
	if err != nil {
		return nil, err
	}
	upd, sendErr := gw.(Payouter).SendPayout(ctx, p, open)
	return m.afterSend(ctx, p.ID, upd, sendErr, source, by)
}

// afterSend records a send's outcome.
func (m *Manager) afterSend(ctx context.Context, id string, upd *PayoutUpdate, sendErr error, source, by string) (*Payout, error) {
	p, err := m.changePayout(ctx, id, source, by, "", func(p *Payout) (string, error) {
		p.SubmittedAt = time.Now()
		if sendErr != nil {
			p.LastError = sendErr.Error()
			return "Send failed: " + sendErr.Error(), nil
		}
		p.LastError = ""
		if upd == nil {
			upd = &PayoutUpdate{Status: PayoutProcessing}
		}
		if upd.Status == "" {
			upd.Status = PayoutProcessing
		}
		applyPayoutUpdate(p, upd)
		return "Sent to the gateway", nil
	})
	if err != nil {
		return nil, err
	}
	if sendErr != nil {
		return p, sendErr
	}
	return p, nil
}

func applyPayoutUpdate(p *Payout, u *PayoutUpdate) bool {
	if u.GatewayRef != "" {
		p.GatewayRef = u.GatewayRef
	}
	if u.Fee != 0 {
		p.Fee = u.Fee
	}
	for k, v := range u.Data {
		if p.Data == nil {
			p.Data = map[string]string{}
		}
		p.Data[k] = v
	}
	if u.Status == "" || u.Status == p.Status || !CanTransitionPayout(p.Status, u.Status) {
		return false
	}
	p.Status = u.Status
	switch u.Status {
	case PayoutPaid:
		p.PaidAt = time.Now()
	case PayoutFailed, PayoutReturned:
		p.FailureCode, p.FailureReason = u.FailureCode, u.FailureReason
	}
	return true
}

// changePayout applies fn under the payout's lock and stores it, then
// records and announces a status change. fn returns a history message.
func (m *Manager) changePayout(ctx context.Context, id, source, by, eventID string, fn func(p *Payout) (string, error)) (*Payout, error) {
	defer m.lock(id)()
	for attempt := 0; ; attempt++ {
		p, err := m.rawPayout(ctx, id)
		if err != nil {
			return nil, err
		}
		from := p.Status
		msg, err := fn(p)
		if err != nil {
			return nil, err
		}
		p.UpdatedAt = time.Now()
		err = m.payouts.UpdatePayout(ctx, p)
		if errors.Is(err, ErrVersionConflict) && attempt < 3 {
			continue
		}
		if err != nil {
			return nil, err
		}
		if p.Status != from || msg != "" {
			m.payoutEvent(ctx, &PayoutEvent{SubjectID: p.ID, Event: source, From: string(from), To: string(p.Status),
				Message: Pick(msg, p.FailureReason), By: by, EventID: eventID})
		}
		if p.Status != from {
			ev := PayoutStatusEvent{Payout: jsonClone(p), From: from, Source: source, By: by}
			_ = m.events.Dispatch(EventPayoutUpdated, ev)
			_ = m.events.Dispatch("payout."+string(p.Status), ev)
		}
		return p, nil
	}
}

// RetryPayout sends a failed payout again (a new attempt), or a pending one
// whose send didn't get through (the same attempt).
func (m *Manager) RetryPayout(ctx context.Context, id, by string) (*Payout, error) {
	p, err := m.changePayout(ctx, id, "retry", by, "", func(p *Payout) (string, error) {
		switch p.Status {
		case PayoutFailed:
			p.Status, p.Attempts = PayoutPending, p.Attempts+1
			p.FailureCode, p.FailureReason, p.GatewayRef = "", "", ""
			return fmt.Sprintf("Attempt %d", p.Attempts), nil
		case PayoutPending:
			return "", nil
		}
		return "", fmt.Errorf("%w: a %s payout can't be retried", ErrPayoutStatus, p.Status)
	})
	if err != nil {
		return nil, err
	}
	if b := p.BatchID; b != "" {
		if batch, err := m.PayoutBatch(ctx, b); err == nil && batch.Status == BatchDraft {
			return p, nil // sent with its batch
		}
	}
	return m.submit(ctx, p.ID, "retry", by)
}

// CancelPayout stops a payout before it is paid: a pending one at once,
// one the gateway is processing through the gateway (or by hand for manual
// payouts).
func (m *Manager) CancelPayout(ctx context.Context, id, by string) (*Payout, error) {
	p, err := m.rawPayout(ctx, id)
	if err != nil {
		return nil, err
	}
	switch p.Status {
	case PayoutPending:
		if p.SubmittedAt.IsZero() || p.GatewayRef == "" {
			return m.changePayout(ctx, id, "cancel", by, "", func(p *Payout) (string, error) {
				if !CanTransitionPayout(p.Status, PayoutCanceled) {
					return "", fmt.Errorf("%w: it is %s", ErrPayoutStatus, p.Status)
				}
				p.Status = PayoutCanceled
				return "", nil
			})
		}
	case PayoutProcessing:
	default:
		return nil, fmt.Errorf("%w: a %s payout can't be canceled", ErrPayoutStatus, p.Status)
	}
	gw, _, d, err := m.payoutGateway(ctx, p.GatewayID, false)
	if err != nil {
		return nil, err
	}
	upd := &PayoutUpdate{Status: PayoutCanceled}
	if c, ok := gw.(PayoutCanceler); ok {
		if upd, err = c.CancelPayout(ctx, p); err != nil {
			return nil, err
		}
	} else if !d.Features.ManualPayouts {
		return nil, fmt.Errorf("%w: %s can't cancel a payout it is processing", ErrNotSupported, d.Label)
	}
	return m.changePayout(ctx, id, "cancel", by, "", func(p *Payout) (string, error) {
		applyPayoutUpdate(p, upd)
		return "", nil
	})
}

// MarkPayoutPaid records a manual transfer as made. Only drivers with
// ManualPayouts allow it; ref is the bank or cheque reference.
func (m *Manager) MarkPayoutPaid(ctx context.Context, id, ref, by string) (*Payout, error) {
	return m.manual(ctx, id, by, "marked_paid", func(p *Payout) error {
		if p.Status != PayoutPending && p.Status != PayoutProcessing {
			return fmt.Errorf("%w: a %s payout can't be marked paid", ErrPayoutStatus, p.Status)
		}
		applyPayoutUpdate(p, &PayoutUpdate{Status: PayoutPaid, GatewayRef: ref})
		return nil
	})
}

// MarkPayoutFailed records that a manual transfer couldn't be made.
func (m *Manager) MarkPayoutFailed(ctx context.Context, id, reason, by string) (*Payout, error) {
	return m.manual(ctx, id, by, "marked_failed", func(p *Payout) error {
		if !applyPayoutUpdate(p, &PayoutUpdate{Status: PayoutFailed, FailureReason: reason}) {
			return fmt.Errorf("%w: a %s payout can't fail", ErrPayoutStatus, p.Status)
		}
		return nil
	})
}

// MarkPayoutReturned records that a paid manual transfer came back.
func (m *Manager) MarkPayoutReturned(ctx context.Context, id, reason, by string) (*Payout, error) {
	return m.manual(ctx, id, by, "marked_returned", func(p *Payout) error {
		if !applyPayoutUpdate(p, &PayoutUpdate{Status: PayoutReturned, FailureReason: reason}) {
			return fmt.Errorf("%w: a %s payout can't be returned", ErrPayoutStatus, p.Status)
		}
		return nil
	})
}

func (m *Manager) manual(ctx context.Context, id, by, source string, fn func(p *Payout) error) (*Payout, error) {
	p, err := m.rawPayout(ctx, id)
	if err != nil {
		return nil, err
	}
	if d := m.driverOf(p.Driver); !d.Features.ManualPayouts {
		return nil, fmt.Errorf("%w: %s payouts are settled by the gateway", ErrNotSupported, d.Label)
	}
	if strings.TrimSpace(by) == "" {
		return nil, errors.New("payment: say who did it")
	}
	return m.changePayout(ctx, id, source, by, "", func(p *Payout) (string, error) {
		if p.SubmittedAt.IsZero() {
			// in a draft batch: approving the batch sends it first
			return "", fmt.Errorf("%w: the payout wasn't sent yet; approve its batch first", ErrPayoutStatus)
		}
		return "", fn(p)
	})
}

// SyncPayout reads a payout's status from the gateway, or resends it when
// its send didn't get through.
func (m *Manager) SyncPayout(ctx context.Context, id string) (*Payout, error) {
	p, err := m.rawPayout(ctx, id)
	if err != nil {
		return nil, err
	}
	if p.Status == PayoutPending && !p.SubmittedAt.IsZero() && p.GatewayRef == "" {
		return m.submit(ctx, id, "sync", "")
	}
	gw, _, _, err := m.payoutGateway(ctx, p.GatewayID, false)
	if err != nil {
		return nil, err
	}
	f, ok := gw.(PayoutStatusFetcher)
	if !ok || p.GatewayRef == "" {
		return p, nil
	}
	upd, err := f.PayoutStatus(ctx, p)
	if err != nil {
		return nil, err
	}
	return m.changePayout(ctx, id, "sync", "", "", func(p *Payout) (string, error) {
		applyPayoutUpdate(p, upd)
		return "", nil
	})
}

// SyncPayouts brings unsettled payouts up to date: resends those whose
// send didn't get through and asks the gateway about the rest. Run it on a
// schedule (every 15 minutes, say); with no scope in the context it covers
// every tenant.
func (m *Manager) SyncPayouts(ctx context.Context, limit int) (int, error) {
	if limit <= 0 {
		limit = 200
	}
	q := PayoutQuery{Unsettled: true, PerPage: limit}
	if sc, err := m.scope(ctx); err == nil {
		q.TenantID, q.AllTenants = sc.tenant, sc.all
	} else {
		q.AllTenants = true
	}
	list, _, err := m.payouts.Payouts(ctx, q)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, p := range list {
		pctx := ForTenant(ctx, p.TenantID)
		if _, err := m.SyncPayout(pctx, p.ID); err != nil {
			m.log.Warn("payment: payout sync failed", "payout", p.ID, "error", err)
			continue
		}
		n++
	}
	return n, nil
}

// ---- batches -------------------------------------------------------------------

// CreatePayoutBatch prepares payouts through one gateway as a draft batch,
// for someone to review and SendPayoutBatch. Requests whose key was already
// used are skipped.
func (m *Manager) CreatePayoutBatch(ctx context.Context, gatewayID string, reqs []PayoutRequest, note, by string) (*PayoutBatch, error) {
	_, cfg, _, err := m.payoutGateway(ctx, gatewayID, true)
	if err != nil {
		return nil, err
	}
	now := time.Now()
	b := &PayoutBatch{ID: NewID("pob"), TenantID: cfg.TenantID, GatewayID: cfg.ID, Mode: cfg.Mode, Status: BatchDraft,
		Note: note, CreatedBy: by, CreatedAt: now, UpdatedAt: now}
	for _, r := range reqs {
		a, err := m.rawAccount(ctx, r.AccountID)
		if err != nil {
			return nil, fmt.Errorf("payout account %q: %w", r.AccountID, err)
		}
		if a.GatewayID != cfg.ID {
			return nil, fmt.Errorf("payment: payout account %s is at %s, not %s", a.ID, a.GatewayID, cfg.ID)
		}
	}
	if err := m.payouts.CreatePayoutBatch(ctx, b); err != nil {
		return nil, err
	}
	for _, r := range reqs {
		r.ApprovedBy = ""
		if _, _, err := m.newPayout(ctx, r, b.ID); err != nil {
			m.payoutEvent(ctx, &PayoutEvent{SubjectID: b.ID, Event: "skipped", Message: r.AccountID + ": " + err.Error(), By: by})
		}
	}
	m.payoutEvent(ctx, &PayoutEvent{SubjectID: b.ID, Event: "created", To: string(BatchDraft), By: by, Message: note})
	return b, nil
}

// PayoutBatch returns a batch.
func (m *Manager) PayoutBatch(ctx context.Context, id string) (*PayoutBatch, error) {
	sc, err := m.scope(ctx)
	if err != nil {
		return nil, err
	}
	b, err := m.payouts.PayoutBatch(ctx, id)
	if err != nil {
		return nil, err
	}
	if !sc.owns(b.TenantID) {
		return nil, ErrNotFound
	}
	return b, nil
}

// PayoutBatches lists the scope's batches, newest first.
func (m *Manager) PayoutBatches(ctx context.Context, q PayoutBatchQuery) ([]*PayoutBatch, int, error) {
	sc, err := m.scope(ctx)
	if err != nil {
		return nil, 0, err
	}
	q.TenantID, q.AllTenants = sc.tenant, sc.all
	list, n, err := m.payouts.PayoutBatches(ctx, q)
	return keepOwned(sc, list, func(b *PayoutBatch) string { return b.TenantID }), n, err
}

// PayoutBatchSummary counts a batch's payouts per status, with totals per
// currency.
func (m *Manager) PayoutBatchSummary(ctx context.Context, id string) (*BatchSummary, []*Payout, error) {
	b, err := m.PayoutBatch(ctx, id)
	if err != nil {
		return nil, nil, err
	}
	list, _, err := m.payouts.Payouts(ctx, PayoutQuery{BatchID: b.ID, TenantID: b.TenantID})
	if err != nil {
		return nil, nil, err
	}
	s := &BatchSummary{ByStatus: map[PayoutStatus]int{}, Totals: map[string]int64{}, Paid: map[string]int64{}}
	for _, p := range list {
		s.Count++
		s.ByStatus[p.Status]++
		s.Totals[p.Currency] += p.Amount
		if p.Status == PayoutPaid {
			s.Paid[p.Currency] += p.Amount
		}
	}
	return s, list, nil
}

// SendPayoutBatch approves and sends a draft batch: in one call when the
// driver sends batches, else payout by payout.
func (m *Manager) SendPayoutBatch(ctx context.Context, id, approvedBy string) (*PayoutBatch, error) {
	if strings.TrimSpace(approvedBy) == "" {
		return nil, errors.New("payment: say who approved the batch")
	}
	unlock := m.lock(id)
	b, err := m.PayoutBatch(ctx, id)
	if err != nil {
		unlock()
		return nil, err
	}
	if b.Status != BatchDraft {
		unlock()
		return b, nil
	}
	b.Status, b.ApprovedBy, b.SubmittedAt, b.UpdatedAt = BatchSubmitted, approvedBy, time.Now(), time.Now()
	if err := m.payouts.UpdatePayoutBatch(ctx, b); err != nil {
		unlock()
		return nil, err
	}
	unlock()
	m.payoutEvent(ctx, &PayoutEvent{SubjectID: b.ID, Event: "submitted", From: string(BatchDraft), To: string(BatchSubmitted), By: approvedBy})
	list, _, err := m.payouts.Payouts(ctx, PayoutQuery{BatchID: b.ID, TenantID: b.TenantID, Status: PayoutPending})
	if err != nil {
		return nil, err
	}
	for _, p := range list {
		_, _ = m.changePayout(ctx, p.ID, "approve", approvedBy, "", func(p *Payout) (string, error) {
			p.ApprovedBy = approvedBy
			return "", nil
		})
	}
	gw, _, _, err := m.payoutGateway(ctx, b.GatewayID, true)
	if err != nil {
		return nil, err
	}
	if bp, ok := gw.(BatchPayouter); ok && len(list) > 0 {
		accounts := map[string]*PayoutAccount{}
		var ready []*Payout
		for _, p := range list {
			a, err := m.rawAccount(ctx, p.AccountID)
			if err == nil && a.Status == AccountActive {
				if accounts[a.ID], err = m.openDetails(a); err == nil {
					ready = append(ready, p)
					continue
				}
			}
			_, _ = m.changePayout(ctx, p.ID, "send", approvedBy, "", func(p *Payout) (string, error) {
				applyPayoutUpdate(p, &PayoutUpdate{Status: PayoutFailed, FailureReason: "The payout account can't receive payouts"})
				return "", nil
			})
		}
		upds, sendErr := bp.SendPayoutBatch(ctx, b, ready, accounts)
		byID := map[string]*PayoutUpdate{}
		for _, u := range upds {
			byID[u.PayoutID] = u
		}
		for _, p := range ready {
			_, _ = m.afterSend(ctx, p.ID, byID[p.ID], sendErr, "send", approvedBy)
		}
		if ref := batchRef(upds); ref != "" {
			_, _ = m.setBatchRef(ctx, b.ID, ref)
		}
		if sendErr != nil {
			return m.PayoutBatch(ctx, id)
		}
	} else {
		for _, p := range list {
			if _, err := m.submit(ctx, p.ID, "send", approvedBy); err != nil {
				m.log.Warn("payment: payout in batch not sent", "batch", b.ID, "payout", p.ID, "error", err)
			}
		}
	}
	return m.PayoutBatch(ctx, id)
}

func batchRef(upds []*PayoutUpdate) string {
	for _, u := range upds {
		if r := u.Data["batch_ref"]; r != "" {
			return r
		}
	}
	return ""
}

func (m *Manager) setBatchRef(ctx context.Context, id, ref string) (*PayoutBatch, error) {
	defer m.lock(id)()
	b, err := m.PayoutBatch(ctx, id)
	if err != nil {
		return nil, err
	}
	b.GatewayRef, b.UpdatedAt = ref, time.Now()
	return b, m.payouts.UpdatePayoutBatch(ctx, b)
}

// CancelPayoutBatch cancels a draft batch and its payouts.
func (m *Manager) CancelPayoutBatch(ctx context.Context, id, by string) (*PayoutBatch, error) {
	unlock := m.lock(id)
	b, err := m.PayoutBatch(ctx, id)
	if err != nil {
		unlock()
		return nil, err
	}
	if b.Status != BatchDraft {
		unlock()
		return nil, fmt.Errorf("%w: the batch was already %s", ErrPayoutStatus, b.Status)
	}
	b.Status, b.UpdatedAt = BatchCanceled, time.Now()
	err = m.payouts.UpdatePayoutBatch(ctx, b)
	unlock()
	if err != nil {
		return nil, err
	}
	list, _, _ := m.payouts.Payouts(ctx, PayoutQuery{BatchID: b.ID, TenantID: b.TenantID, Status: PayoutPending})
	for _, p := range list {
		_, _ = m.CancelPayout(ctx, p.ID, by)
	}
	m.payoutEvent(ctx, &PayoutEvent{SubjectID: b.ID, Event: "canceled", From: string(BatchDraft), To: string(BatchCanceled), By: by})
	return b, nil
}

// ---- webhooks --------------------------------------------------------------------

// applyPayoutWebhook applies the payout and account changes of a verified
// notification. Each payout records the event id, so a replay is ignored.
func (m *Manager) applyPayoutWebhook(ctx context.Context, cfg *GatewayConfig, upd *Update) error {
	if u := upd.PayoutAccount; u != nil && u.GatewayRef != "" {
		a, err := m.payouts.PayoutAccountByGatewayRef(ctx, cfg.ID, u.GatewayRef)
		if err == nil {
			if _, err := m.changeAccount(ctx, a.ID, "webhook", func(a *PayoutAccount) error {
				if a.Status != AccountDisabled || u.Status == AccountDisabled {
					applyAccountUpdate(a, u)
				}
				return nil
			}); err != nil {
				return err
			}
		} else if !errors.Is(err, ErrNotFound) {
			return err
		}
	}
	for _, u := range upd.Payouts {
		var p *Payout
		var err error
		if u.PayoutID != "" {
			p, err = m.payouts.Payout(ctx, u.PayoutID)
			if err == nil && p.GatewayID != cfg.ID {
				err = ErrNotFound // another gateway's payout id: not trusted
			}
		}
		if (p == nil || err != nil) && u.GatewayRef != "" {
			p, err = m.payouts.PayoutByGatewayRef(ctx, cfg.ID, u.GatewayRef)
		}
		if errors.Is(err, ErrNotFound) {
			continue // a payout made outside this app
		}
		if err != nil {
			return err
		}
		if p.TenantID != cfg.TenantID {
			continue
		}
		if upd.EventID != "" {
			if seen, _ := m.payouts.SeenPayoutEvent(ctx, p.ID, upd.EventID); seen {
				continue
			}
		}
		if _, err := m.changePayout(ctx, p.ID, "webhook", "", upd.EventID, func(p *Payout) (string, error) {
			if !applyPayoutUpdate(p, u) {
				return "Ignored " + Pick(upd.Event, string(u.Status)), nil
			}
			return upd.Event, nil
		}); err != nil {
			return err
		}
	}
	return nil
}
