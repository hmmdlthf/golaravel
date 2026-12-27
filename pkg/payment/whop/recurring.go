package whop

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/payment"
)

const (
	dataMember   = "whop_member"     // the customer a saved card belongs to
	productTitle = "Subscriptions"   // the product made for subscriptions when none is set
	metaMethod   = "method_id"       // our saved method, on a setup checkout
	metaSub      = "subscription_id" // our subscription, on a membership and its payments
	neverCharged = 10 * time.Minute  // how long to wait for a charge Whop doesn't know
	settleSteps  = 12                // how often to ask how a charge went
	settleStep   = 100 * time.Millisecond
)

func metaString(m map[string]any, key string) string {
	s, _ := m[key].(string)
	return s
}

// checkoutConfiguration creates a checkout page and returns where it is.
func (g *Gateway) checkoutConfiguration(ctx context.Context, returnURL, email string, in map[string]any) (*payment.Session, error) {
	if !strings.HasPrefix(returnURL, "https://") {
		return nil, errors.New("whop: customers can only be sent back to an https:// address; set BaseURL to one (a tunnel while you develop)")
	}
	in["redirect_url"] = returnURL
	if in["account_id"] == nil { // a seller's otherwise
		account, err := g.accountID(ctx)
		if err != nil {
			return nil, err
		}
		in["account_id"] = account
	}
	var out struct {
		ID          string `json:"id"`
		PurchaseURL string `json:"purchase_url"`
		Variant     *struct {
			ID string `json:"id"`
		} `json:"variant"`
	}
	if err := g.call(ctx, http.MethodPost, "/checkout_configurations", in, &out); err != nil {
		return nil, err
	}
	page, err := url.Parse(out.PurchaseURL)
	if err != nil || page.Host == "" {
		return nil, errors.New("whop: the checkout came back without an address to go to")
	}
	if email != "" {
		q := page.Query()
		q.Set("email", email) // fills in the field on the page
		page.RawQuery = q.Encode()
	}
	s := &payment.Session{GatewayRef: out.ID, Data: map[string]string{},
		Action: payment.Action{Type: payment.ActionRedirect, URL: page.String()}}
	if out.Variant != nil {
		s.Data[dataVariant] = out.Variant.ID
	}
	return s, nil
}

// onPage has the checkout shown on the app's own page. Whop's page keeps
// working too.
func (g *Gateway) onPage(s *payment.Session, configuration string) {
	f := map[string]string{"checkout_configuration": configuration, "environment": "production"}
	if g.cfg.Test() {
		f["environment"] = "sandbox"
	}
	if u, err := url.Parse(s.Action.URL); err == nil {
		for field, param := range map[string]string{"email": "email", "promo_code": "promoCode"} {
			if v := u.Query().Get(param); v != "" {
				f[field] = v
			}
		}
	}
	s.Action.Type, s.Action.Fields = payment.ActionOnPage, f
}

// ---- saved cards ------------------------------------------------------------

// Preapprove saves a card on Whop's page, without charging it.
func (g *Gateway) Preapprove(ctx context.Context, req *payment.GatewayPreapproval) (*payment.Session, error) {
	s, err := g.checkoutConfiguration(ctx, req.ReturnURL, req.Customer.Email, map[string]any{
		"mode": "setup", "currency": strings.ToLower(payment.Pick(req.Currency, "USD")),
		"metadata": map[string]string{metaMethod: req.MethodID},
	})
	if err != nil {
		return nil, err
	}
	if req.OnPage {
		g.onPage(s, s.GatewayRef)
	}
	s.GatewayRef = "" // the saved card's id comes later
	return s, nil
}

type setupIntent struct {
	ID              string         `json:"id"`
	Status          string         `json:"status"` // processing, succeeded, canceled, requires_action
	MemberID        string         `json:"member_id"`
	PaymentMethodID string         `json:"payment_method_id"`
	MethodType      string         `json:"payment_method_type"`
	Metadata        map[string]any `json:"metadata"`
	Instrument      struct {
		Card *struct {
			Brand    string `json:"brand"`
			Last4    string `json:"last4"`
			ExpMonth int    `json:"exp_month"`
			ExpYear  int    `json:"exp_year"`
		} `json:"card"`
	} `json:"payment_instrument"`
	LastError *struct {
		Message string `json:"message"`
	} `json:"last_setup_error"`
}

func title(s string) string {
	if s == "" {
		return ""
	}
	return strings.ToUpper(s[:1]) + strings.ReplaceAll(s[1:], "_", " ")
}

func (s *setupIntent) update() *payment.Update {
	id := metaString(s.Metadata, metaMethod)
	mu := &payment.MethodUpdate{MethodID: id}
	switch {
	case id == "":
		return &payment.Update{Ignore: true} // not saved by this app
	case s.Status == "succeeded" && s.PaymentMethodID != "":
		mu.Status, mu.GatewayRef, mu.Token = payment.MethodActive, s.PaymentMethodID, s.PaymentMethodID
		mu.Data = map[string]string{dataMember: s.MemberID}
		mu.Brand = title(s.MethodType)
		if c := s.Instrument.Card; c != nil {
			mu.Brand, mu.Last4 = title(c.Brand), c.Last4
			if c.ExpMonth > 0 {
				mu.Expiry = fmt.Sprintf("%02d/%02d", c.ExpMonth, c.ExpYear%100)
			}
		}
	case s.Status == "canceled":
		mu.Status, mu.FailureReason = payment.MethodFailed, "The card was not saved"
		if s.LastError != nil {
			mu.FailureReason = payment.Pick(s.LastError.Message, mu.FailureReason)
		}
	default:
		return &payment.Update{Ignore: true}
	}
	return &payment.Update{Method: mu}
}

// Charge charges a saved card without the customer. Whop answers before the
// bank does, so this waits a few seconds for the outcome; a slower one comes
// by webhook or sync.
func (g *Gateway) Charge(ctx context.Context, m *payment.PaymentMethod, p *payment.Payment) (*payment.Update, error) {
	member := m.Data[dataMember]
	if member == "" || m.Token == "" {
		return nil, errors.New("whop: the saved method has no member or payment method")
	}
	account, err := g.accountID(ctx)
	if err != nil {
		return nil, err
	}
	meta := map[string]string{}
	for k, v := range p.Metadata {
		meta[k] = v
	}
	meta["payment_id"], meta["reference"] = p.ID, p.Reference
	in := map[string]any{"account_id": account, "member_id": member, "payment_method_id": m.Token, "metadata": meta,
		"variant": map[string]any{"billing_type": "one_time", "override_tax_type": taxIncluded, "initial_price": json.Number(payment.Decimal(p.Amount, p.Currency)),
			"currency": strings.ToLower(p.Currency), "title": cut(payment.Pick(p.Description, "Order "+p.Reference), 80)}}
	if p.CaptureLater() {
		in["capture"] = false
	}
	var w whopPayment
	h := http.Header{"Idempotency-Key": {p.ID}}
	if err := g.callWith(ctx, http.MethodPost, "/payments", h, in, &w); err != nil {
		var apiErr *payment.APIError
		if errors.As(err, &apiErr) && refused(apiErr.Status) {
			return &payment.Update{Status: payment.StatusFailed, Event: "charge refused",
				FailureReason: payment.Pick(apiErr.Message, "Whop refused the charge")}, nil
		}
		return nil, err
	}
	// from here the charge exists: whatever happens, remember it
	w.Metadata = map[string]any{"payment_id": p.ID}
	u := g.settle(ctx, &w).update()
	u.GatewayRef, u.Event = w.ID, "charge"
	u.Ignore = false // still running: keep Whop's id, and stay pending
	return u, nil
}

// refused reports whether an answer means that nothing was charged. After
// any other error the charge may have gone through.
func refused(status int) bool {
	switch status {
	case http.StatusBadRequest, http.StatusPaymentRequired, http.StatusForbidden, http.StatusNotFound, http.StatusUnprocessableEntity:
		return true
	}
	return false
}

// settle waits for a payment that was just started, and returns it as it is
// after about eight seconds at most.
func (g *Gateway) settle(ctx context.Context, w *whopPayment) *whopPayment {
	for i := 1; i <= settleSteps && w.running(); i++ {
		select {
		case <-ctx.Done():
			return w
		case <-time.After(time.Duration(i) * settleStep):
		}
		if now, err := g.payment(ctx, w.ID); err == nil {
			w = now
		}
	}
	return w
}

func (w *whopPayment) running() bool { return w.update().Ignore }

// charged looks for a charge whose answer got lost.
func (g *Gateway) charged(ctx context.Context, p *payment.Payment) (*whopPayment, error) {
	account, err := g.accountID(ctx)
	if err != nil {
		return nil, err
	}
	var out struct {
		Data []*whopPayment `json:"data"`
	}
	q := url.Values{"account_id": {account}, "first": {"100"},
		"created_after":  {p.CreatedAt.Add(-time.Minute).UTC().Format(time.RFC3339)},
		"created_before": {p.CreatedAt.Add(neverCharged).UTC().Format(time.RFC3339)}}
	if err := g.call(ctx, http.MethodGet, "/payments?"+q.Encode(), nil, &out); err != nil {
		return nil, err
	}
	for _, w := range out.Data {
		if paymentID(w.Metadata) == p.ID {
			return w, nil
		}
	}
	if len(out.Data) < 100 && time.Since(p.CreatedAt) > neverCharged {
		return &whopPayment{Status: "uncollectible", FailureMessage: "The charge never reached Whop", Metadata: map[string]any{"payment_id": p.ID}}, nil
	}
	return nil, nil
}

// RevokeMethod removes the saved card at Whop.
func (g *Gateway) RevokeMethod(ctx context.Context, m *payment.PaymentMethod) error {
	if m.Token == "" {
		return nil
	}
	err := g.call(ctx, http.MethodDelete, "/payment_methods/"+url.PathEscape(m.Token)+"?member_id="+url.QueryEscape(m.Data[dataMember]), nil, nil)
	var apiErr *payment.APIError
	if errors.As(err, &apiErr) && apiErr.Status == http.StatusNotFound {
		return nil // already gone
	}
	return err
}

// Capture takes the money of a charge made with CaptureLater. Whop holds it
// for a few days and captures it in full only.
func (g *Gateway) Capture(ctx context.Context, p *payment.Payment, amount int64) (*payment.Update, error) {
	if amount != p.Amount {
		return nil, fmt.Errorf("whop: a payment is captured in full; capture it and refund the rest: %w", payment.ErrNotSupported)
	}
	w, err := g.find(ctx, p)
	if err != nil {
		return nil, err
	}
	if w == nil {
		return nil, fmt.Errorf("whop: payment %s wasn't found at Whop", p.ID)
	}
	var out struct {
		Status string `json:"status"`
	}
	if err := g.call(ctx, http.MethodPost, "/payments/"+url.PathEscape(w.ID)+"/capture", map[string]any{}, &out); err != nil {
		return nil, err
	}
	if out.Status != "succeeded" {
		return nil, fmt.Errorf("whop: the capture is %s; sync the payment in a moment", out.Status)
	}
	return &payment.Update{Status: payment.StatusPaid, Event: "capture"}, nil
}

// Cancel releases the money of a charge made with CaptureLater.
func (g *Gateway) Cancel(ctx context.Context, p *payment.Payment) (*payment.Update, error) {
	w, err := g.find(ctx, p)
	if err != nil {
		return nil, err
	}
	if w == nil {
		return nil, fmt.Errorf("whop: payment %s wasn't found at Whop", p.ID)
	}
	if err := g.call(ctx, http.MethodPost, "/payments/"+url.PathEscape(w.ID)+"/void", map[string]any{}, nil); err != nil {
		return nil, err
	}
	return &payment.Update{Status: payment.StatusCanceled, Event: "void"}, nil
}

// ---- subscriptions ----------------------------------------------------------

// periodDays is a billing period the way Whop counts it: in days, from a
// week to a year.
func periodDays(i payment.Interval, count int) (int, error) {
	days := max(count, 1) * map[payment.Interval]int{payment.Day: 1, payment.Week: 7, payment.Month: 30, payment.Year: 365}[i]
	if i == payment.Month && days == 360 {
		days = 365
	}
	if days < 7 || days > 365 {
		return 0, errors.New("whop: a billing period must be between a week and a year")
	}
	return days, nil
}

// product is what subscriptions are sold under: the one in the settings, or
// one called "Subscriptions" that is made the first time.
func (g *Gateway) product(ctx context.Context) (string, error) {
	account, err := g.accountID(ctx)
	if err != nil {
		return "", err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.productID != "" {
		return g.productID, nil
	}
	var list struct {
		Data []struct {
			ID    string `json:"id"`
			Title string `json:"title"`
		} `json:"data"`
	}
	if err := g.call(ctx, http.MethodGet, "/products?first=100&account_id="+url.QueryEscape(account), nil, &list); err != nil {
		return "", err
	}
	for _, p := range list.Data {
		if p.Title == productTitle {
			g.productID = p.ID
			return p.ID, nil
		}
	}
	var made struct {
		ID string `json:"id"`
	}
	if err := g.call(ctx, http.MethodPost, "/products", map[string]any{"account_id": account, "title": productTitle, "visibility": "hidden"}, &made); err != nil {
		return "", err
	}
	g.productID = made.ID
	return made.ID, nil
}

// Subscribe starts a Whop membership that renews. The customer pays the
// first period on Whop's page, or only leaves a card when there is a trial.
func (g *Gateway) Subscribe(ctx context.Context, req *payment.GatewaySubscription) (*payment.Session, error) {
	days, err := periodDays(req.Interval, req.IntervalCount)
	if err != nil {
		return nil, err
	}
	product, err := g.product(ctx)
	if err != nil {
		return nil, err
	}
	variant := map[string]any{
		"billing_type": "renewal", "product_id": product, "billing_period": days, "currency": strings.ToLower(req.Currency), "override_tax_type": taxIncluded,
		"renewal_price": json.Number(payment.Decimal(req.Amount, req.Currency)),
		"initial_price": 0, // Whop adds this to the first period
		"title":         cut(payment.Pick(req.Description, "Subscription "+req.Reference), 80),
		// one sign-up, as for payments
		"force_create_new_plan": true, "stock": 1, "unlimited_stock": false,
	}
	if req.TrialDays > 0 {
		variant["trial_period_days"] = req.TrialDays
	}
	meta := map[string]string{}
	for k, v := range req.Metadata {
		meta[k] = v
	}
	delete(meta, "payment_id")
	meta[metaSub], meta["reference"] = req.SubscriptionID, req.Reference
	s, err := g.checkoutConfiguration(ctx, req.ReturnURL, req.Customer.Email, map[string]any{"metadata": meta, "variant": variant})
	if err != nil {
		return nil, err
	}
	configuration := s.GatewayRef
	s.GatewayRef = "" // the membership's id comes with the sign-up
	if req.Discount != nil {
		if err := g.applyDiscount(ctx, req, s); err != nil {
			return nil, err
		}
	}
	if req.OnPage {
		g.onPage(s, configuration)
	}
	return s, nil
}

// applyDiscount makes a promo code for this one sign-up, and has Whop's page
// fill it in.
func (g *Gateway) applyDiscount(ctx context.Context, req *payment.GatewaySubscription, s *payment.Session) error {
	account, err := g.accountID(ctx)
	if err != nil {
		return err
	}
	d := req.Discount
	id := req.SubscriptionID
	code := strings.ToLower(d.Code + "-" + id[max(0, len(id)-8):]) // Whop's codes are unique in the account
	in := map[string]any{"account_id": account, "code": code, "base_currency": strings.ToLower(req.Currency),
		"variant_ids": []string{s.Data[dataVariant]}, "stock": 1, "unlimited_stock": false,
		"new_users_only": false, "one_per_customer": false,
		"promo_duration_months": d.Periods} // despite its name it counts periods; 0 is all of them
	if d.Percent > 0 {
		in["promo_type"], in["amount_off"] = "percentage", d.Percent
	} else {
		in["promo_type"], in["amount_off"] = "flat_amount", json.Number(payment.Decimal(d.AmountOff, req.Currency))
	}
	if err := g.call(ctx, http.MethodPost, "/promo_codes", in, nil); err != nil {
		return err
	}
	page, err := url.Parse(s.Action.URL)
	if err != nil {
		return err
	}
	q := page.Query()
	q.Set("promoCode", code)
	page.RawQuery = q.Encode()
	s.Action.URL = page.String()
	return nil
}

type membership struct {
	ID           string         `json:"id"`
	Status       string         `json:"status"`
	VariantID    string         `json:"variant_id"`
	ProductID    string         `json:"product_id"`
	PeriodEnd    *time.Time     `json:"current_period_end"`
	RecentAction string         `json:"most_recent_action"`
	RenewalPrice *money         `json:"renewal_price"`
	Metadata     map[string]any `json:"metadata"`
}

func (m *membership) update() *payment.SubscriptionUpdate {
	u := &payment.SubscriptionUpdate{SubscriptionID: metaString(m.Metadata, metaSub), GatewayRef: m.ID, NextBillingAt: m.PeriodEnd}
	switch m.Status {
	case "active", "trialing", "canceling":
		u.Status = payment.SubActive
		if m.Status == "trialing" {
			u.TrialEndsAt = m.PeriodEnd
		}
		if m.RecentAction == "paused_at" { // a paused membership stays active until its period ends
			u.Status = payment.SubPaused
		}
	case "paused":
		u.Status = payment.SubPaused
	case "past_due", "unresolved":
		u.Status, u.FailureReason = payment.SubPastDue, "The renewal payment failed"
	case "canceled", "expired":
		u.Status, u.NextBillingAt = payment.SubCanceled, nil
	case "completed":
		u.Status, u.NextBillingAt = payment.SubCompleted, nil
	}
	return u
}

func (g *Gateway) membership(ctx context.Context, id string) (*membership, error) {
	var m membership
	if err := g.call(ctx, http.MethodGet, "/memberships/"+url.PathEscape(id), nil, &m); err != nil {
		return nil, err
	}
	return &m, nil
}

// installment is a membership payment as one paid (or declined) period, or
// nil when it isn't one: a free trial, or a try that isn't finished.
func (w *whopPayment) installment() *payment.Installment {
	u, total := w.update(), w.Total.minor()
	if u.Ignore || total == 0 {
		return nil
	}
	in := &payment.Installment{GatewayRef: w.ID, Amount: total}
	switch {
	case u.Status.Successful():
		in.Status = payment.StatusPaid
	case u.Status == payment.StatusFailed && w.BillingReason != "subscription_create":
		in.Status, in.FailureReason = payment.StatusFailed, u.FailureReason
	default:
		return nil // declined while signing up: the customer can try again on the page
	}
	return in
}

// membershipPayment turns a payment of a membership into an update. The
// status is read from Whop, because notifications can come late or in
// another order.
func (g *Gateway) membershipPayment(ctx context.Context, w *whopPayment) (*payment.Update, error) {
	in := w.installment()
	if in == nil || w.MembershipID == "" {
		return &payment.Update{Ignore: true}, nil
	}
	m, err := g.membership(ctx, w.MembershipID)
	if err != nil {
		return nil, err
	}
	su := m.update()
	su.SubscriptionID = metaString(w.Metadata, metaSub)
	if in.Status == payment.StatusFailed {
		su.FailureReason = payment.Pick(in.FailureReason, su.FailureReason)
	}
	su.Installment = in
	return &payment.Update{Subscription: su}, nil
}

// ParseRecordReturn reads what the customer did on Whop's page. The address
// only says where to look; the answer comes from Whop.
func (g *Gateway) ParseRecordReturn(ctx context.Context, id string, r *http.Request) (*payment.Update, error) {
	q := r.URL.Query()
	if si := q.Get("setup_intent_id"); si != "" {
		var s setupIntent
		if err := g.call(ctx, http.MethodGet, "/setup_intents/"+url.PathEscape(si), nil, &s); err != nil {
			return nil, err
		}
		if metaString(s.Metadata, metaMethod) != id {
			return nil, payment.ErrNotFound
		}
		return s.update(), nil
	}
	pay := q.Get("payment_id")
	if pay == "" {
		return nil, nil
	}
	w, err := g.payment(ctx, pay)
	if err != nil {
		return nil, err
	}
	if metaString(w.Metadata, metaSub) != id || w.MembershipID == "" {
		return nil, payment.ErrNotFound
	}
	m, err := g.membership(ctx, w.MembershipID)
	if err != nil {
		return nil, err
	}
	su := m.update()
	su.SubscriptionID, su.Installment = id, w.installment()
	return &payment.Update{Subscription: su}, nil
}

// signedUp is the membership of a subscription, or nil before the sign-up.
func (g *Gateway) signedUp(ctx context.Context, s *payment.Subscription) (*membership, error) {
	if s.GatewayRef != "" {
		return g.membership(ctx, s.GatewayRef)
	}
	if s.Data[dataVariant] == "" {
		return nil, nil
	}
	account, err := g.accountID(ctx)
	if err != nil {
		return nil, err
	}
	var out struct {
		Data []*membership `json:"data"`
	}
	q := url.Values{"account_id": {account}, "variant_id": {s.Data[dataVariant]}, "first": {"10"}}
	if err := g.call(ctx, http.MethodGet, "/memberships?"+q.Encode(), nil, &out); err != nil {
		return nil, err
	}
	for _, m := range out.Data {
		if metaString(m.Metadata, metaSub) == s.ID && m.Status != "drafted" {
			return m, nil
		}
	}
	return nil, nil
}

// lastPayment is the newest payment of a membership at its current price.
func (g *Gateway) lastPayment(ctx context.Context, m *membership) (*whopPayment, error) {
	account, err := g.accountID(ctx)
	if err != nil {
		return nil, err
	}
	var out struct {
		Data []*whopPayment `json:"data"` // newest first
	}
	q := url.Values{"account_id": {account}, "variant_id": {m.VariantID}, "first": {"20"}}
	if err := g.call(ctx, http.MethodGet, "/payments?"+q.Encode(), nil, &out); err != nil {
		return nil, err
	}
	for _, w := range out.Data {
		if w.MembershipID == m.ID {
			return w, nil
		}
	}
	return nil, nil
}

// FetchSubscription reads the membership and its latest payment, which makes
// up for a lost notification.
func (g *Gateway) FetchSubscription(ctx context.Context, s *payment.Subscription) (*payment.SubscriptionUpdate, error) {
	m, err := g.signedUp(ctx, s)
	if err != nil || m == nil {
		return nil, err
	}
	w, err := g.lastPayment(ctx, m)
	if err != nil {
		return nil, err
	}
	su := m.update()
	su.SubscriptionID = s.ID
	if w != nil {
		su.Installment = w.installment()
	}
	return su, nil
}

func (g *Gateway) membershipAction(ctx context.Context, s *payment.Subscription, action string, in map[string]any) error {
	if s.GatewayRef == "" {
		return errors.New("whop: the customer hasn't signed up yet")
	}
	return g.call(ctx, http.MethodPost, "/memberships/"+url.PathEscape(s.GatewayRef)+"/"+action, in, nil)
}

// CancelSubscription cancels the membership straight away.
func (g *Gateway) CancelSubscription(ctx context.Context, s *payment.Subscription) (*payment.SubscriptionUpdate, error) {
	out := &payment.SubscriptionUpdate{Status: payment.SubCanceled}
	if s.GatewayRef == "" { // the customer may have signed up without us knowing
		m, err := g.signedUp(ctx, s)
		if err != nil {
			return nil, err
		}
		if m == nil {
			return out, nil
		}
		s.GatewayRef, out.GatewayRef = m.ID, m.ID
	}
	return out, g.membershipAction(ctx, s, "cancel", map[string]any{"cancel_at_period_end": false})
}

// PauseSubscription stops the renewals. The customer keeps what they paid for.
func (g *Gateway) PauseSubscription(ctx context.Context, s *payment.Subscription) (*payment.SubscriptionUpdate, error) {
	return nil, g.membershipAction(ctx, s, "pause", map[string]any{})
}

// ResumeSubscription starts the renewals again.
func (g *Gateway) ResumeSubscription(ctx context.Context, s *payment.Subscription) (*payment.SubscriptionUpdate, error) {
	if err := g.membershipAction(ctx, s, "resume", map[string]any{}); err != nil {
		return nil, err
	}
	m, err := g.membership(ctx, s.GatewayRef)
	if err != nil {
		return nil, nil // it is resumed; the next notification or sync has the date
	}
	return &payment.SubscriptionUpdate{NextBillingAt: m.PeriodEnd}, nil
}

// ChangeSubscription moves the membership to a new price from the next
// renewal on. Whop can't change the billing period.
func (g *Gateway) ChangeSubscription(ctx context.Context, s *payment.Subscription, c payment.SubscriptionChange) (*payment.SubscriptionUpdate, error) {
	was, err := periodDays(s.Interval, s.IntervalCount)
	if err != nil {
		return nil, err
	}
	if days, err := periodDays(c.Interval, c.IntervalCount); err != nil {
		return nil, err
	} else if days != was {
		return nil, fmt.Errorf("whop: the billing period of a subscription can't change; cancel it and start a new one: %w", payment.ErrNotSupported)
	}
	if c.Amount == s.Amount {
		return nil, nil // only our own reference or description
	}
	if s.GatewayRef == "" {
		return nil, errors.New("whop: the customer hasn't signed up yet")
	}
	m, err := g.membership(ctx, s.GatewayRef)
	if err != nil {
		return nil, err
	}
	account, err := g.accountID(ctx)
	if err != nil {
		return nil, err
	}
	var v struct {
		ID string `json:"id"`
	}
	if err := g.call(ctx, http.MethodPost, "/variants", map[string]any{
		"account_id": account, "product_id": m.ProductID, "billing_type": "renewal", "billing_period": was,
		"currency": strings.ToLower(s.Currency), "renewal_price": json.Number(payment.Decimal(c.Amount, s.Currency)), "initial_price": 0,
		"title": cut(payment.Pick(c.Description, "Subscription "+c.Reference), 80), "visibility": "hidden", "force_create_new_plan": true, "override_tax_type": taxIncluded,
	}, &v); err != nil {
		return nil, err
	}
	return nil, g.membershipAction(ctx, s, "change_variant", map[string]any{"variant_id": v.ID, "proration_behavior": "none"})
}

// RetrySubscription charges the declined renewal again.
func (g *Gateway) RetrySubscription(ctx context.Context, s *payment.Subscription) (*payment.SubscriptionUpdate, error) {
	m, err := g.signedUp(ctx, s)
	if err != nil {
		return nil, err
	}
	if m == nil {
		return nil, errors.New("whop: the customer hasn't signed up yet")
	}
	w, err := g.lastPayment(ctx, m)
	if err != nil {
		return nil, err
	}
	if w == nil {
		return nil, errors.New("whop: the subscription has no payment to retry")
	}
	if !w.update().Status.Successful() {
		if err := g.call(ctx, http.MethodPost, "/payments/"+url.PathEscape(w.ID)+"/retry", map[string]any{}, nil); err != nil {
			return nil, err
		}
		// the old decline stays visible for a moment
		for i := 1; i <= settleSteps && !w.update().Status.Successful(); i++ {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(time.Duration(i) * settleStep):
			}
			if now, err := g.payment(ctx, w.ID); err == nil {
				w = now
			}
		}
	}
	if u := w.update(); !u.Status.Successful() {
		return nil, fmt.Errorf("whop: the retry has not gone through: %s", payment.Pick(u.FailureReason, "it is still running; sync the subscription in a moment"))
	}
	return &payment.SubscriptionUpdate{Status: payment.SubActive, Installment: w.installment()}, nil
}
