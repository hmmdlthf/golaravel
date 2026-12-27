package payment

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// TestDriver is a gateway that needs no account: its checkout page is a
// local page with "Pay", "Decline" and "Cancel" buttons. It also saves
// pretend cards (charges of an amount ending in .13 are declined) and runs
// pretend subscriptions. Use it for demos, development and tests. It
// refuses live mode.
//
// The page is served by the manager's routes at {prefix}/test-gateway, so
// TestDriver needs Manager.Routes (or Handlers().TestGateway) mounted.
func TestDriver() *Driver {
	return &Driver{
		Name:        "test",
		Label:       "Test gateway",
		Description: "A pretend card gateway for demos and development. No real money moves.",
		Sandbox: &Sandbox{Notes: []string{
			"Needs no account: its checkout page is served by your app, with Pay, Decline and Cancel buttons.",
			"Charges to saved cards of an amount ending in .13 are declined, and of .77 stay pending until a webhook (TestWebhookBody) settles them.",
			"TestWebhookBody builds signed notifications for tests.",
			"Payouts of an amount ending in .13 fail; a sync reports the rest paid, or returned for amounts ending in .66.",
		}},
		Features: Features{Refunds: true, PartialRefunds: true, StatusLookup: true, Capture: true, Cancel: true,
			Preapproval: true, Charging: true, HoldCharges: true, Disputes: true, Discounts: true, Invoices: true, OnPage: true, Subscriptions: true, Trials: true, PauseSubscriptions: true, ChangeSubscriptions: true,
			Payouts: true, PayoutOnboarding: true, Splits: true},
		Fields: []Field{
			{Name: "signing_secret", Label: "Signing secret", Type: FieldSecret, Required: true,
				Help: "Any random string; it signs the pretend checkout result."},
			{Name: "flow", Label: "Flow", Type: FieldSelect, Default: "capture",
				Options: map[string]string{"capture": "Charge straight away", "authorize": "Authorize, capture later"},
				Help:    "\"Authorize\" behaves like buy-now-pay-later gateways."},
		},
		OnPage: &OnPage{Mount: `function(el,f){var a=document.createElement("a");a.href=f.url;a.textContent="Pay (test gateway)";el.append(a)}`},
		New: func(cfg Config) (Gateway, error) {
			if !cfg.Test() {
				return nil, fmt.Errorf("payment: the test gateway cannot run in live mode")
			}
			return &testGateway{secret: cfg.Get("signing_secret"), authorize: cfg.Get("flow") == "authorize"}, nil
		},
	}
}

// Test gateway scenarios, chosen with Metadata[TestScenarioKey] on the
// checkout (or, for DeclineCharges, on the saved method's preapproval).
// Every checkout page also has Pay, Decline, Insufficient funds and Cancel.
// Merchant-initiated charges of an amount ending in .13 are declined and of
// one ending in .51 fail with insufficient funds.
const (
	TestScenarioKey = "test_scenario"
	// TestScenario3DS shows a 3-D Secure challenge after Pay.
	TestScenario3DS = "3ds"
	// TestScenarioDelayedWebhook: the customer's return does not settle
	// the payment; it stays pending until a webhook arrives.
	TestScenarioDelayedWebhook = "delayed_webhook"
	// TestScenarioRefundFails: refunds are refused by the "gateway".
	TestScenarioRefundFails = "refund_fails"
	// TestScenarioDeclineCharges: every charge to the saved method is
	// declined (renewals fail).
	TestScenarioDeclineCharges = "decline_charges"
)

type testGateway struct {
	secret    string
	authorize bool
}

func (g *testGateway) sign(parts ...string) string {
	m := hmac.New(sha256.New, []byte(g.secret))
	m.Write([]byte(strings.Join(parts, "|")))
	return hex.EncodeToString(m.Sum(nil))
}

// testRef is the test gateway's id for a record: "test_" + the record id.
func testRef(id string) string { return "test_" + id }

func (g *testGateway) page(notifyURL, ref, ret, cancel, fail string) string {
	base := strings.TrimSuffix(notifyURL, "/webhooks/"+gatewayIDFromNotify(notifyURL))
	return fmt.Sprintf("%s/test-gateway?ref=%s&ret=%s&cancel=%s&fail=%s&sig=%s", base, urlq(ref),
		urlq(ret), urlq(cancel), urlq(fail), g.sign(ref, ret))
}

func testAction(onPage bool, page string) Action {
	if onPage {
		return Action{Type: ActionOnPage, URL: page, Fields: map[string]string{"url": page}}
	}
	return Action{Type: ActionRedirect, URL: page}
}

func (g *testGateway) Checkout(_ context.Context, req *GatewayCheckout) (*Session, error) {
	ref := testRef(req.PaymentID)
	return &Session{GatewayRef: ref, Action: testAction(req.OnPage,
		g.page(req.NotifyURL, ref, req.ReturnURL, req.CancelReturnURL, req.FailureReturnURL))}, nil
}

func (g *testGateway) SendInvoice(ctx context.Context, req *GatewayInvoice) (*Session, error) {
	return g.Checkout(ctx, &req.GatewayCheckout)
}

func (g *testGateway) VoidInvoice(context.Context, *Payment) (*Update, error) {
	return &Update{Status: StatusCanceled, Event: "test.void"}, nil
}

func (g *testGateway) Preapprove(_ context.Context, req *GatewayPreapproval) (*Session, error) {
	ref := testRef(req.MethodID)
	return &Session{GatewayRef: ref, Action: testAction(req.OnPage,
		g.page(req.NotifyURL, ref, req.ReturnURL, req.CancelReturnURL, req.FailureReturnURL))}, nil
}

func (g *testGateway) Subscribe(_ context.Context, req *GatewaySubscription) (*Session, error) {
	ref := testRef(req.SubscriptionID)
	return &Session{GatewayRef: ref, Action: testAction(req.OnPage,
		g.page(req.NotifyURL, ref, req.ReturnURL, req.CancelReturnURL, req.FailureReturnURL))}, nil
}

// ParseReturn trusts the result only with a valid signature from the page.
func (g *testGateway) ParseReturn(_ context.Context, p *Payment, r *http.Request) (*Update, error) {
	if p.Metadata[TestScenarioKey] == TestScenarioDelayedWebhook {
		return &Update{Ignore: true}, nil // only the webhook settles it
	}
	return g.signedOutcome(r, p.GatewayRef)
}

// ParseRecordReturn does the same for saved methods and subscriptions.
func (g *testGateway) ParseRecordReturn(_ context.Context, id string, r *http.Request) (*Update, error) {
	return g.signedOutcome(r, testRef(id))
}

func (g *testGateway) signedOutcome(r *http.Request, ref string) (*Update, error) {
	q := r.URL.Query()
	outcome := q.Get("outcome")
	if outcome == "" {
		return &Update{Ignore: true}, nil
	}
	if !hmac.Equal([]byte(q.Get("osig")), []byte(g.sign(ref, outcome))) {
		return nil, ErrInvalidSignature
	}
	return g.update(ref, outcome), nil
}

// update maps a pretend outcome for any record kind.
func (g *testGateway) update(ref, outcome string) *Update {
	id := strings.TrimPrefix(ref, "test_")
	u := &Update{Event: "test." + outcome}
	switch {
	case strings.HasPrefix(id, "po_"):
		pu := &PayoutUpdate{PayoutID: id, GatewayRef: ref}
		switch outcome {
		case "paid":
			pu.Status = PayoutPaid
		case "failed":
			pu.Status, pu.FailureCode, pu.FailureReason = PayoutFailed, "account_closed", "The bank account is closed (test)"
		case "returned":
			pu.Status, pu.FailureCode, pu.FailureReason = PayoutReturned, "returned", "The bank returned the payout (test)"
		default:
			u.Ignore = true
		}
		u.Payouts = []*PayoutUpdate{pu}
		return u
	case strings.HasPrefix(id, "pa_"):
		au := &PayoutAccountUpdate{GatewayRef: ref}
		switch outcome {
		case "active":
			au.Status = AccountActive
		case "restricted":
			au.Status, au.RequirementsDue = AccountRestricted, []string{"individual.verification.document"}
		case "disabled":
			au.Status, au.Reason = AccountDisabled, "Rejected (test)"
		default:
			u.Ignore = true
		}
		u.PayoutAccount = au
		return u
	}
	switch Kind(id) {
	case "method":
		mu := &MethodUpdate{MethodID: id, GatewayRef: ref}
		switch outcome {
		case "pay":
			mu.Status, mu.Token, mu.Brand, mu.Last4, mu.Expiry = MethodActive, "tok_"+id, "Visa", "4242", "12/30"
		case "decline":
			mu.Status, mu.FailureReason = MethodFailed, "Card declined (test)"
		case "cancel":
			mu.Status, mu.FailureReason = MethodFailed, "Canceled by the customer"
		default:
			u.Ignore = true
		}
		u.Method = mu
	case "subscription":
		su := &SubscriptionUpdate{SubscriptionID: id, GatewayRef: ref}
		switch outcome {
		case "pay", "renew":
			su.Status = SubActive
			su.Installment = &Installment{GatewayRef: NewID("test_inv"), Status: StatusPaid}
		case "trial": // signed up, and the first charge comes later
			su.Status = SubActive
		case "renew_fail", "decline":
			if outcome == "decline" {
				su.Status, su.FailureReason = SubFailed, "Card declined (test)"
			} else {
				su.Status, su.FailureReason = SubPastDue, "Renewal declined (test)"
				su.Installment = &Installment{GatewayRef: NewID("test_inv"), Status: StatusFailed, FailureReason: su.FailureReason}
			}
		case "cancel":
			su.Status = SubCanceled
		default:
			u.Ignore = true
		}
		u.Subscription = su
	default:
		u.GatewayRef = ref
		switch outcome {
		case "pay":
			u.Status = StatusPaid
			if g.authorize {
				u.Status = StatusAuthorized
			}
		case "decline":
			u.Status, u.FailureReason = StatusFailed, "Card declined (test)"
		case "insufficient":
			u.Status, u.FailureReason = StatusFailed, "Insufficient funds (test)"
		case "3ds_failed":
			u.Status, u.FailureReason = StatusFailed, "3-D Secure authentication failed (test)"
		case "cancel":
			u.Status = StatusCanceled
		default:
			if st, ok := testDisputes[outcome]; ok {
				u.GatewayRef = ""
				u.Dispute = &DisputeUpdate{GatewayRef: "test_dp_" + id, PaymentRef: ref, Status: st, Reason: "fraudulent",
					Inquiry: outcome == "inquiry"}
				if st == DisputeNeedsResponse {
					due := time.Now().Add(7 * 24 * time.Hour)
					u.Dispute.DueAt = &due
				}
			} else if outcome == "fraud_warning" {
				u.GatewayRef = ""
				u.DisputeAlert = &DisputeAlertUpdate{PaymentRef: ref, Kind: DisputeAlertFraud}
			} else {
				u.Ignore = true
			}
		}
	}
	return u
}

// testDisputes are the webhook outcomes that open or move a payment's
// pretend dispute.
var testDisputes = map[string]DisputeStatus{"dispute": DisputeNeedsResponse, "inquiry": DisputeNeedsResponse,
	"dispute_won": DisputeWon, "dispute_lost": DisputeLost}

// RespondDispute wins or loses at once when the evidence's Notes say
// winning_evidence or losing_evidence, like Stripe's test mode; anything
// else stays under review until a webhook settles it.
func (g *testGateway) RespondDispute(_ context.Context, _ *Dispute, e *DisputeEvidence) (*DisputeUpdate, error) {
	u := &DisputeUpdate{Status: DisputeUnderReview}
	switch e.Notes {
	case "winning_evidence":
		u.Status = DisputeWon
	case "losing_evidence":
		u.Status = DisputeLost
	}
	return u, nil
}

func (g *testGateway) AcceptDispute(context.Context, *Dispute) (*DisputeUpdate, error) {
	return &DisputeUpdate{Status: DisputeLost}, nil
}

// FetchDispute and Disputes have nothing to add: the test gateway keeps no
// records.
func (g *testGateway) FetchDispute(context.Context, string) (*DisputeUpdate, error) {
	return &DisputeUpdate{}, nil
}

func (g *testGateway) Disputes(context.Context, string) ([]*DisputeUpdate, string, error) {
	return nil, "", nil
}

// ParseWebhook accepts {"ref":..,"outcome":..,"sig":..} signed with the
// secret, so tests can simulate notifications. Outcomes: pay, decline,
// cancel; for subscriptions also trial, renew and renew_fail.
func (g *testGateway) ParseWebhook(_ context.Context, _ *http.Request, body []byte) (*Update, error) {
	var v struct {
		Ref, Outcome, Sig string
		EventID           string `json:"event_id"`
	}
	if json.Unmarshal(body, &v) != nil || !hmac.Equal([]byte(v.Sig), []byte(g.sign(v.Ref, v.Outcome, v.EventID))) {
		return nil, ErrInvalidSignature
	}
	u := g.update(v.Ref, v.Outcome)
	u.EventID = v.EventID
	if u.EventID == "" {
		u.EventID = v.Sig[:16] + fmt.Sprint(time.Now().UnixNano()) // every simulated delivery is new
	}
	return u, nil
}

func (g *testGateway) FetchStatus(_ context.Context, p *Payment) (*Update, error) {
	return &Update{Ignore: true}, nil
}

func (g *testGateway) Refund(_ context.Context, p *Payment, amount int64, _ string) (*RefundResult, error) {
	if p.Metadata[TestScenarioKey] == TestScenarioRefundFails {
		return nil, fmt.Errorf("test: the refund was refused (scenario %s)", TestScenarioRefundFails)
	}
	return &RefundResult{RefundRef: NewID("re")}, nil
}

func (g *testGateway) Capture(_ context.Context, p *Payment, amount int64) (*Update, error) {
	return &Update{Status: StatusPaid, Event: "test.capture"}, nil
}

func (g *testGateway) Cancel(_ context.Context, p *Payment) (*Update, error) {
	return &Update{Status: StatusCanceled, Event: "test.void"}, nil
}

// Charge declines amounts ending in .13 (minor units 13), like test cards.
func (g *testGateway) Charge(_ context.Context, m *PaymentMethod, p *Payment) (*Update, error) {
	if m.Token == "" {
		return nil, fmt.Errorf("test: the method has no token")
	}
	if m.Metadata[TestScenarioKey] == TestScenarioDeclineCharges {
		return &Update{Status: StatusFailed, FailureReason: "Card declined (test method declines every charge)",
			GatewayRef: NewID("test_ch"), Event: "test.charge"}, nil
	}
	if p.Amount%100 == 13 {
		return &Update{Status: StatusFailed, FailureReason: "Card declined (test amount ending in .13)",
			GatewayRef: NewID("test_ch"), Event: "test.charge"}, nil
	}
	if p.Amount%100 == 51 {
		return &Update{Status: StatusFailed, FailureReason: "Insufficient funds (test amount ending in .51)",
			GatewayRef: NewID("test_ch"), Event: "test.charge"}, nil
	}
	if p.Amount%100 == 77 {
		return &Update{GatewayRef: "test_" + p.ID, Event: "test.charge processing"}, nil // a webhook settles it
	}
	if p.CaptureLater() {
		return &Update{Status: StatusAuthorized, GatewayRef: NewID("test_ch"), Event: "test.charge"}, nil
	}
	return &Update{Status: StatusPaid, GatewayRef: NewID("test_ch"), Event: "test.charge"}, nil
}

func (g *testGateway) RevokeMethod(context.Context, *PaymentMethod) error { return nil }

func (g *testGateway) CancelSubscription(_ context.Context, s *Subscription) (*SubscriptionUpdate, error) {
	return &SubscriptionUpdate{Status: SubCanceled}, nil
}

func (g *testGateway) PauseSubscription(context.Context, *Subscription) (*SubscriptionUpdate, error) {
	return nil, nil
}

func (g *testGateway) ResumeSubscription(context.Context, *Subscription) (*SubscriptionUpdate, error) {
	return nil, nil
}

func (g *testGateway) ChangeSubscription(context.Context, *Subscription, SubscriptionChange) (*SubscriptionUpdate, error) {
	return nil, nil
}

func (g *testGateway) RetrySubscription(_ context.Context, s *Subscription) (*SubscriptionUpdate, error) {
	return &SubscriptionUpdate{Status: SubActive,
		Installment: &Installment{GatewayRef: NewID("test_inv"), Status: StatusPaid}}, nil
}

func (g *testGateway) FetchSubscription(_ context.Context, s *Subscription) (*SubscriptionUpdate, error) {
	return &SubscriptionUpdate{}, nil
}

func (g *testGateway) TestConnection(context.Context) error { return nil }

// Payouts. Accounts open active, or waiting for onboarding with
// Data[TestScenarioKey] = TestScenarioOnboarding (the onboarding "link"
// leads straight back to the return route, and the account is active from
// then on). Payouts of an
// amount ending in .13 fail at once; the rest are processing until a
// webhook (TestWebhookBody with "paid", "failed" or "returned") or a sync,
// which reports them paid, or returned for amounts ending in .66.

// TestScenarioOnboarding makes a test payout account wait for onboarding.
const TestScenarioOnboarding = "onboarding"

func (g *testGateway) CreatePayoutAccount(_ context.Context, a *PayoutAccount) (*PayoutAccountUpdate, error) {
	u := &PayoutAccountUpdate{GatewayRef: testRef(a.ID), Status: AccountActive}
	if a.Data[TestScenarioKey] == TestScenarioOnboarding {
		u.Status, u.RequirementsDue = AccountOnboarding, []string{"external_account", "individual.dob"}
	}
	return u, nil
}

func (g *testGateway) PayoutAccountStatus(_ context.Context, a *PayoutAccount) (*PayoutAccountUpdate, error) {
	if a.Status == AccountOnboarding && a.Data["onboarding_link_at"] == "" {
		return &PayoutAccountUpdate{Status: a.Status, RequirementsDue: a.RequirementsDue}, nil
	}
	return &PayoutAccountUpdate{Status: AccountActive}, nil
}

func (g *testGateway) PayoutOnboardingLink(_ context.Context, a *PayoutAccount, returnURL, _ string) (string, error) {
	return returnURL, nil // the pretend recipient finishes at once
}

func (g *testGateway) SendPayout(_ context.Context, p *Payout, _ *PayoutAccount) (*PayoutUpdate, error) {
	u := &PayoutUpdate{PayoutID: p.ID, GatewayRef: testRef(p.ID), Status: PayoutProcessing}
	if p.Amount%100 == 13 {
		u.Status, u.FailureCode, u.FailureReason = PayoutFailed, "account_closed", "The bank account is closed (test)"
	}
	return u, nil
}

func (g *testGateway) PayoutStatus(_ context.Context, p *Payout) (*PayoutUpdate, error) {
	u := &PayoutUpdate{PayoutID: p.ID, Status: PayoutPaid}
	if p.Amount%100 == 66 {
		u.Status, u.FailureCode, u.FailureReason = PayoutReturned, "returned", "The bank returned the payout (test)"
	}
	return u, nil
}

func (g *testGateway) CancelPayout(_ context.Context, p *Payout) (*PayoutUpdate, error) {
	return &PayoutUpdate{PayoutID: p.ID, Status: PayoutCanceled}, nil
}

// TestWebhookBody builds a signed notification body for the test gateway.
// ref is the record's GatewayRef ("test_" + its id). Outcomes: pay,
// decline, insufficient, cancel; for a paid payment also dispute, inquiry,
// dispute_won, dispute_lost and fraud_warning; for subscriptions also trial,
// renew and renew_fail. Every body is a new event.
func TestWebhookBody(secret, ref, outcome string) []byte {
	g := &testGateway{secret: secret}
	b, _ := json.Marshal(map[string]string{"ref": ref, "outcome": outcome, "sig": g.sign(ref, outcome, "")})
	return b
}

// TestWebhookEvent is TestWebhookBody with a fixed event id, to simulate a
// gateway delivering the same event twice.
func TestWebhookEvent(secret, ref, outcome, eventID string) []byte {
	g := &testGateway{secret: secret}
	b, _ := json.Marshal(map[string]string{"ref": ref, "outcome": outcome, "event_id": eventID,
		"sig": g.sign(ref, outcome, eventID)})
	return b
}

func gatewayIDFromNotify(u string) string {
	if i := strings.LastIndex(u, "/webhooks/"); i >= 0 {
		return u[i+len("/webhooks/"):]
	}
	return ""
}

func urlq(s string) string { return url.QueryEscape(s) }

// testGatewayPage renders the pretend checkout page.
func (m *Manager) testGatewayPage(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	ref := q.Get("ref")
	id := strings.TrimPrefix(ref, "test_")
	var gatewayID, title, subtitle, payLabel, scenario string
	pay := "pay" // the outcome of the first button
	ctx, err := m.scopeOfID(r.Context(), id)
	if err != nil {
		http.Error(w, "Unknown test record", http.StatusNotFound)
		return
	}
	switch Kind(id) {
	case "payment":
		p, err := m.store.Payment(ctx, id)
		if err != nil || p.GatewayRef != ref {
			http.Error(w, "Unknown test payment", http.StatusNotFound)
			return
		}
		gatewayID, title = p.GatewayID, p.Money()
		subtitle = p.Reference + " · " + Pick(p.Description, "Test payment")
		payLabel = "Pay " + p.Money()
		scenario = p.Metadata[TestScenarioKey]
	case "method":
		pm, err := m.store.Method(ctx, id)
		if err != nil {
			http.Error(w, "Unknown test card", http.StatusNotFound)
			return
		}
		gatewayID, title, subtitle, payLabel = pm.GatewayID, "Save a card", Pick(pm.Description, "For future payments"), "Save Visa •••• 4242"
	case "subscription":
		sub, err := m.store.Subscription(ctx, id)
		if err != nil {
			http.Error(w, "Unknown test subscription", http.StatusNotFound)
			return
		}
		gatewayID, title = sub.GatewayID, sub.Money()
		subtitle = sub.Reference + " · " + sub.Schedule()
		payLabel = "Subscribe: " + sub.Money() + " " + sub.Schedule()
		if sub.TrialDays > 0 {
			pay, payLabel = "trial", fmt.Sprintf("Start %d free days, then %s %s", sub.TrialDays, sub.Money(), sub.Schedule())
		}
	default:
		http.Error(w, "Unknown test record", http.StatusNotFound)
		return
	}
	gw, _, _, err := m.gateway(ctx, gatewayID, false)
	tg, ok := gw.(*testGateway)
	if err != nil || !ok || !hmac.Equal([]byte(q.Get("sig")), []byte(tg.sign(ref, q.Get("ret")))) {
		http.Error(w, "Invalid test payment link", http.StatusForbidden)
		return
	}
	button := func(target, outcome, label, style string) string {
		u, err := url.Parse(target)
		if err != nil {
			return ""
		}
		v := u.Query()
		v.Set("outcome", outcome)
		v.Set("osig", tg.sign(ref, outcome))
		u.RawQuery = v.Encode()
		return `<a class="btn ` + style + `" href="` + html.EscapeString(u.String()) + `">` + html.EscapeString(label) + `</a>`
	}
	buttons := button(q.Get("ret"), pay, payLabel, "pay") +
		button(q.Get("fail"), "decline", "Decline card", "decline")
	if Kind(id) == "payment" {
		buttons += button(q.Get("fail"), "insufficient", "Insufficient funds", "decline")
	}
	if scenario == TestScenario3DS {
		if q.Get("step") != "challenge" {
			// Pay leads to the bank's challenge first
			challenge := *r.URL
			cq := challenge.Query()
			cq.Set("step", "challenge")
			challenge.RawQuery = cq.Encode()
			buttons = `<a class="btn pay" href="` + html.EscapeString(challenge.String()) + `">` + html.EscapeString(payLabel) + `</a>` +
				button(q.Get("fail"), "decline", "Decline card", "decline")
		} else {
			subtitle = "3-D Secure: your bank asks you to confirm this payment."
			buttons = button(q.Get("ret"), "pay", "Complete authentication", "pay") +
				button(q.Get("fail"), "3ds_failed", "Fail authentication", "decline")
		}
	}
	buttons += button(q.Get("cancel"), "cancel", "Cancel and go back", "cancel")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	fmt.Fprintf(w, `<!doctype html><html><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>Test checkout</title>
<style>:root{color-scheme:light dark}body{font-family:system-ui,sans-serif;margin:0;min-height:100vh;display:grid;place-items:center;background:Canvas;color:CanvasText}
.card{width:min(380px,calc(100vw - 32px));border:1px solid #8884;border-radius:16px;padding:28px;box-sizing:border-box}
.tag{display:inline-block;font-size:12px;padding:2px 8px;border-radius:99px;background:#f59e0b33;color:#b45309;font-weight:600}
h1{font-size:28px;margin:14px 0 4px}p{margin:0 0 22px;opacity:.7}.btn{display:block;text-align:center;padding:12px;border-radius:10px;text-decoration:none;font-weight:600;margin-top:10px}
.pay{background:#4f46e5;color:#fff}.decline{border:1px solid #dc262666;color:#dc2626}.cancel{color:inherit;opacity:.7}</style></head>
<body><div class="card"><span class="tag">TEST MODE</span><h1>%s</h1><p>%s</p>%s</div></body></html>`,
		html.EscapeString(title), html.EscapeString(subtitle), buttons)
}
