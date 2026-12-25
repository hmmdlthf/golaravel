// Package merchants opens payment gateway accounts for others: a shop asks
// the platform for an account of its own, the platform gets one from the
// provider, and the keys go straight onto the shop's gateway. The customer's
// money then goes from the provider to the shop; the platform never has it.
//
//	m, _ := merchants.New(merchants.Options{Payments: payments, Store: store, Encrypter: enc})
//	a, _ := m.Submit(ctx, merchants.Request{TenantID: "shop-42", Driver: "payhere", Details: form, By: "nimal"})
//	// staff open the account at the provider, or its Provider does it by API
//	a, err := m.Approve(ctx, a.ID, merchants.Approval{Mode: payment.ModeLive, Settings: keys, By: "staff-1"})
//	// a.GatewayID is now the shop's own, live gateway
//
// A provider with an API for this implements Provider. For the others staff
// open the account by hand and enter the keys with Approve.
package merchants

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/payment"
)

var (
	// ErrInvalid is returned for wrong or missing input.
	ErrInvalid = errors.New("merchants: invalid")
	// ErrNotFound: no such application.
	ErrNotFound = errors.New("merchants: not found")
	// ErrOpen: the tenant already has an application at that provider that
	// isn't finished.
	ErrOpen = errors.New("merchants: there is an open application already")
	// ErrStatus: the application's status doesn't allow it.
	ErrStatus = errors.New("merchants: not possible in this status")
	// ErrConflict: it was changed at the same time.
	ErrConflict = errors.New("merchants: changed by someone else, try again")
)

// Status is where an application stands.
type Status string

const (
	// Submitted: sent to the platform, not yet with the provider.
	Submitted Status = "submitted"
	// InReview: the provider is checking it.
	InReview Status = "in_review"
	// NeedsInfo: the shop has to add something (see Message).
	NeedsInfo Status = "needs_info"
	// Approved: the account is open and its keys are on the shop's gateway.
	Approved Status = "approved"
	// Rejected: no account.
	Rejected Status = "rejected"
)

// Final reports whether the application is finished.
func (s Status) Final() bool { return s == Approved || s == Rejected }

// Application is one request for a gateway account.
type Application struct {
	ID string `json:"id"`
	// TenantID is who the account is for.
	TenantID string `json:"tenant_id"`
	Driver   string `json:"driver"`
	Status   Status `json:"status"`
	// Details are the answers to Options.Fields. Secret ones are encrypted
	// at rest and masked when read (see Reveal).
	Details map[string]string `json:"details"`
	// ProviderRef is the application or account at the provider.
	ProviderRef string `json:"provider_ref,omitempty"`
	// Message is the latest word to the shop.
	Message string `json:"message,omitempty"`
	// GatewayID is the shop's gateway, once approved.
	GatewayID string    `json:"gateway_id,omitempty"`
	History   []Event   `json:"history,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	Version   int64     `json:"version"`
}

// Event is one step of an application.
type Event struct {
	At      time.Time `json:"at"`
	Status  Status    `json:"status"`
	By      string    `json:"by,omitempty"`
	Message string    `json:"message,omitempty"`
}

// Update is a provider's word about an application. Empty fields change
// nothing.
type Update struct {
	Status  Status
	Ref     string
	Message string
	// Mode and Settings are the new account's keys, with Approved.
	Mode     payment.Mode
	Settings map[string]string
}

// Provider opens accounts at a gateway company through its API.
type Provider interface {
	// Open sends an application, its details in the clear. It may be called
	// again for the same application, after a failure or with more details:
	// use a.ID (or a.ProviderRef) so that one account is opened.
	Open(ctx context.Context, a *Application) (*Update, error)
	// Status asks how an application stands.
	Status(ctx context.Context, a *Application) (*Update, error)
}

// DefaultFields is what gateway companies commonly ask of a business.
func DefaultFields() []payment.Field {
	return []payment.Field{
		{Name: "business_name", Label: "Registered business name", Type: payment.FieldText, Required: true},
		{Name: "business_type", Label: "Kind of business", Type: payment.FieldSelect, Required: true, Default: "sole",
			Options: map[string]string{"sole": "Sole proprietor", "partnership": "Partnership", "company": "Company (Pvt) Ltd", "other": "Other"}},
		{Name: "registration_number", Label: "Business registration number", Type: payment.FieldText, Required: true},
		{Name: "what_you_sell", Label: "What you sell", Type: payment.FieldTextarea, Required: true},
		{Name: "website", Label: "Shop address on the web", Type: payment.FieldText, Required: true},
		{Name: "address", Label: "Business address", Type: payment.FieldTextarea, Required: true},
		{Name: "owner_name", Label: "Owner's or director's full name", Type: payment.FieldText, Required: true},
		{Name: "owner_id_number", Label: "Their NIC or passport number", Type: payment.FieldSecret, Required: true},
		{Name: "email", Label: "Email", Type: payment.FieldText, Required: true},
		{Name: "phone", Label: "Phone", Type: payment.FieldText, Required: true},
		{Name: "bank_name", Label: "Bank", Type: payment.FieldText, Required: true},
		{Name: "bank_branch", Label: "Branch", Type: payment.FieldText},
		{Name: "bank_account_name", Label: "Name on the bank account", Type: payment.FieldText, Required: true},
		{Name: "bank_account_number", Label: "Bank account number", Type: payment.FieldSecret, Required: true},
	}
}

// Options configure Merchants.
type Options struct {
	Payments *payment.Manager
	// Store keeps the applications (in memory when nil).
	Store Store
	// Encrypter protects secret details at rest; session.Encrypter fits.
	Encrypter payment.Encrypter
	// Providers open accounts by API, by driver name.
	Providers map[string]Provider
	// Drivers are the gateways shops can apply for (every installed one that
	// takes payments when empty).
	Drivers []string
	// Fields are the questions for a driver (DefaultFields when nil).
	Fields func(driver string) []payment.Field
	// OnChange is told of every new status, e.g. to notify the shop.
	OnChange func(ctx context.Context, a *Application)
	Now      func() time.Time
	Logger   *slog.Logger
}

// Merchants keeps the applications.
type Merchants struct{ o Options }

// New checks the options.
func New(o Options) (*Merchants, error) {
	if o.Payments == nil {
		return nil, errors.New("merchants: Payments is required")
	}
	if o.Encrypter == nil {
		return nil, errors.New("merchants: Encrypter is required: applications hold identity and bank details")
	}
	if o.Store == nil {
		o.Store = NewMemoryStore()
	}
	if o.Fields == nil {
		o.Fields = func(string) []payment.Field { return DefaultFields() }
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	return &Merchants{o}, nil
}

// Payments returns the payment manager the keys go to.
func (m *Merchants) Payments() *payment.Manager { return m.o.Payments }

// Fields are the questions for a driver.
func (m *Merchants) Fields(driver string) []payment.Field { return m.o.Fields(driver) }

// Drivers lists the gateways a shop can apply for.
func (m *Merchants) Drivers() []*payment.Driver {
	var out []*payment.Driver
	for _, d := range m.o.Payments.Drivers() {
		if m.offers(d) {
			out = append(out, d)
		}
	}
	return out
}

func (m *Merchants) offers(d *payment.Driver) bool {
	if len(m.o.Drivers) == 0 {
		return !d.Features.PayoutsOnly
	}
	for _, n := range m.o.Drivers {
		if n == d.Name {
			return true
		}
	}
	return false
}

// Automatic reports whether accounts at a driver are opened by API.
func (m *Merchants) Automatic(driver string) bool { return m.o.Providers[driver] != nil }

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrInvalid}, a...)...)
}

// Request asks for an account.
type Request struct {
	TenantID string
	Driver   string
	Details  map[string]string
	By       string
}

// Submit files an application and, where the provider has an API, sends it.
// When the provider can't be reached it stays Submitted, and Sync sends it
// again.
func (m *Merchants) Submit(ctx context.Context, r Request) (*Application, error) {
	if strings.TrimSpace(r.TenantID) == "" {
		return nil, invalid("who is it for?")
	}
	d, ok := m.o.Payments.Registry().Driver(r.Driver)
	if !ok || !m.offers(d) {
		return nil, invalid("%q isn't offered", r.Driver)
	}
	details, err := m.seal(r.Driver, r.Details, nil)
	if err != nil {
		return nil, err
	}
	now := m.o.Now()
	a := &Application{ID: newID(), TenantID: r.TenantID, Driver: r.Driver, Status: Submitted, Details: details,
		History: []Event{{At: now, Status: Submitted, By: r.By}}, CreatedAt: now, UpdatedAt: now}
	if err := m.o.Store.Create(ctx, a); err != nil {
		return nil, err
	}
	m.changed(ctx, a)
	return m.send(ctx, a)
}

func newID() string {
	b := make([]byte, 12)
	_, _ = rand.Read(b)
	return "ma_" + hex.EncodeToString(b)
}

const sealed = "enc:"

// seal checks the answers and encrypts the secret ones. A secret left blank
// or masked keeps its old value.
func (m *Merchants) seal(driver string, in, old map[string]string) (map[string]string, error) {
	out := map[string]string{}
	var missing []string
	for _, f := range m.o.Fields(driver) {
		v := strings.TrimSpace(in[f.Name])
		if f.Secret() && (v == "" || strings.HasPrefix(v, payment.MaskedValue)) {
			v = old[f.Name]
			if v == "" && f.Required {
				missing = append(missing, f.Label)
			}
			out[f.Name] = v
			continue
		}
		if v == "" {
			if f.Required {
				missing = append(missing, f.Label)
			}
			continue
		}
		if len(v) > 4000 {
			return nil, invalid("%s is too long", f.Label)
		}
		if len(f.Options) > 0 {
			if _, ok := f.Options[v]; !ok {
				return nil, invalid("%s: %q is not a choice", f.Label, v)
			}
		}
		if f.Secret() {
			enc, err := m.o.Encrypter.Encrypt([]byte(v))
			if err != nil {
				return nil, err
			}
			v = sealed + enc
		}
		out[f.Name] = v
	}
	if len(missing) > 0 {
		return nil, invalid("fill in %s", strings.Join(missing, ", "))
	}
	return out, nil
}

func (m *Merchants) open(a *Application) (*Application, error) {
	c := a.clone()
	for _, f := range m.o.Fields(a.Driver) {
		v, ok := strings.CutPrefix(c.Details[f.Name], sealed)
		if !f.Secret() || !ok {
			continue
		}
		b, err := m.o.Encrypter.Decrypt(v)
		if err != nil {
			return nil, fmt.Errorf("merchants: %s can't be read (was the app key changed?): %w", f.Label, err)
		}
		c.Details[f.Name] = string(b)
	}
	return c, nil
}

func (m *Merchants) mask(a *Application) *Application {
	c := a.clone()
	plain, err := m.open(a)
	for _, f := range m.o.Fields(a.Driver) {
		if !f.Secret() || c.Details[f.Name] == "" {
			continue
		}
		c.Details[f.Name] = payment.MaskedValue
		if err == nil {
			if v := plain.Details[f.Name]; len(v) > 8 {
				c.Details[f.Name] += v[len(v)-4:]
			}
		}
	}
	return c
}

// Reveal returns an application with its details in the clear, for staff who
// type them into the provider's own form. Allow it to few, and log it.
func (m *Merchants) Reveal(ctx context.Context, id string) (*Application, error) {
	a, err := m.o.Store.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	return m.open(a)
}

// Get returns an application, secrets masked. tenantID, when given, must be
// its owner.
func (m *Merchants) Get(ctx context.Context, tenantID, id string) (*Application, error) {
	a, err := m.o.Store.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if tenantID != "" && a.TenantID != tenantID {
		return nil, ErrNotFound
	}
	return m.mask(a), nil
}

// Query filters List.
type Query struct {
	// TenantID narrows to one shop.
	TenantID string
	Status   Status
	// Unfinished leaves out approved and rejected ones.
	Unfinished    bool
	Limit, Offset int
}

// List returns applications, newest first, secrets masked, and how many
// there are.
func (m *Merchants) List(ctx context.Context, q Query) ([]*Application, int, error) {
	list, n, err := m.o.Store.List(ctx, q)
	if err != nil {
		return nil, 0, err
	}
	for i, a := range list {
		list[i] = m.mask(a)
	}
	return list, n, nil
}

func (m *Merchants) changed(ctx context.Context, a *Application) {
	if m.o.OnChange != nil {
		m.o.OnChange(ctx, m.mask(a))
	}
}

func (a *Application) step(now time.Time, s Status, by, message string) {
	a.Status, a.Message, a.UpdatedAt = s, message, now
	a.History = append(a.History, Event{At: now, Status: s, By: by, Message: message})
}

func (m *Merchants) save(ctx context.Context, a *Application) (*Application, error) {
	if err := m.o.Store.Update(ctx, a); err != nil {
		return nil, err
	}
	m.changed(ctx, a)
	return m.mask(a), nil
}

// Resubmit answers NeedsInfo with corrected details. A secret left blank
// keeps its value.
func (m *Merchants) Resubmit(ctx context.Context, tenantID, id string, details map[string]string, by string) (*Application, error) {
	a, err := m.o.Store.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if a.TenantID != tenantID {
		return nil, ErrNotFound
	}
	if a.Status != NeedsInfo && a.Status != Submitted {
		return nil, fmt.Errorf("%w: it is %s", ErrStatus, a.Status)
	}
	if a.Details, err = m.seal(a.Driver, details, a.Details); err != nil {
		return nil, err
	}
	a.step(m.o.Now(), Submitted, by, "")
	if _, err := m.save(ctx, a); err != nil {
		return nil, err
	}
	return m.send(ctx, a)
}

// send passes a submitted application to its provider, if that has an API.
func (m *Merchants) send(ctx context.Context, a *Application) (*Application, error) {
	pr := m.o.Providers[a.Driver]
	if pr == nil {
		return m.mask(a), nil
	}
	plain, err := m.open(a)
	if err != nil {
		return nil, err
	}
	u, err := pr.Open(ctx, plain)
	if err != nil {
		m.o.Logger.Error("merchants: provider not reached; the next sync tries again", "application", a.ID, "driver", a.Driver, "error", err)
		return m.mask(a), nil
	}
	return m.apply(ctx, a, u)
}

func (m *Merchants) apply(ctx context.Context, a *Application, u *Update) (*Application, error) {
	if u == nil {
		u = &Update{Status: InReview}
	}
	if u.Ref != "" && u.Ref != a.ProviderRef {
		// kept at once: it is what finds the account again
		a.ProviderRef = u.Ref
		if err := m.o.Store.Update(ctx, a); err != nil {
			return nil, err
		}
	}
	switch {
	case u.Status == Approved:
		return m.approve(ctx, a, Approval{Mode: u.Mode, Settings: u.Settings, Message: u.Message, By: a.Driver})
	case u.Status == "" || (u.Status == a.Status && u.Message == a.Message):
		return m.mask(a), nil
	}
	a.step(m.o.Now(), u.Status, a.Driver, u.Message)
	return m.save(ctx, a)
}

// SetStatus records how an application stands at a provider without an API:
// InReview, NeedsInfo or Rejected. message is shown to the shop.
func (m *Merchants) SetStatus(ctx context.Context, id string, s Status, ref, message, by string) (*Application, error) {
	if s != InReview && s != NeedsInfo && s != Rejected {
		return nil, invalid("status %q", s)
	}
	message = strings.TrimSpace(message)
	if message == "" && s != InReview {
		return nil, invalid("tell the shop why")
	}
	a, err := m.o.Store.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	if a.Status.Final() {
		return nil, fmt.Errorf("%w: it is %s", ErrStatus, a.Status)
	}
	if ref = strings.TrimSpace(ref); ref != "" {
		a.ProviderRef = ref
	}
	a.step(m.o.Now(), s, by, message)
	return m.save(ctx, a)
}

// Approval is an opened account.
type Approval struct {
	Mode payment.Mode
	// Settings are the account's keys, by the driver's field names.
	Settings map[string]string
	Ref      string
	Message  string
	By       string
}

// Approve puts the keys of the account that was opened on the shop's own
// gateway and switches it on. The keys are encrypted with the gateway and
// kept nowhere else.
func (m *Merchants) Approve(ctx context.Context, id string, ap Approval) (*Application, error) {
	if strings.TrimSpace(ap.By) == "" {
		return nil, invalid("who approves it?")
	}
	a, err := m.o.Store.Get(ctx, id)
	if err != nil {
		return nil, err
	}
	return m.approve(ctx, a, ap)
}

func (m *Merchants) approve(ctx context.Context, a *Application, ap Approval) (*Application, error) {
	if a.Status.Final() {
		return nil, fmt.Errorf("%w: it is %s", ErrStatus, a.Status)
	}
	if ap.Mode == "" {
		ap.Mode = payment.ModeLive
	}
	// the id follows from the application, so approving again after a
	// failure writes the same gateway
	g := &payment.GatewayConfig{ID: "gw_" + strings.TrimPrefix(a.ID, "ma_"), Driver: a.Driver, Enabled: true, Mode: ap.Mode, Settings: ap.Settings}
	if err := m.o.Payments.IssueGateway(payment.ForTenant(ctx, a.TenantID), g, ap.By, "Account opened through application "+a.ID); err != nil {
		return nil, err
	}
	a.GatewayID = g.ID
	if ap.Ref = strings.TrimSpace(ap.Ref); ap.Ref != "" {
		a.ProviderRef = ap.Ref
	}
	a.step(m.o.Now(), Approved, ap.By, ap.Message)
	return m.save(ctx, a)
}

// Sync asks the providers with an API about every unfinished application.
func (m *Merchants) Sync(ctx context.Context) error {
	if len(m.o.Providers) == 0 {
		return nil
	}
	list, _, err := m.o.Store.List(ctx, Query{Unfinished: true})
	if err != nil {
		return err
	}
	var errs []error
	for _, a := range list {
		pr := m.o.Providers[a.Driver]
		if pr == nil || a.Status == NeedsInfo {
			continue
		}
		if a.Status == Submitted {
			_, err = m.send(ctx, a)
		} else {
			var plain *Application
			var u *Update
			if plain, err = m.open(a); err == nil {
				if u, err = pr.Status(ctx, plain); err == nil && u != nil {
					_, err = m.apply(ctx, a, u)
				}
			}
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("application %s: %w", a.ID, err))
		}
	}
	return errors.Join(errs...)
}

// TestProvider opens pretend accounts at payment's test gateway: Open puts
// an application in review, the next Status approves it. A business whose
// name contains "reject" is turned down and one with "more" needs more
// information.
func TestProvider() Provider { return testProvider{} }

type testProvider struct{}

func (testProvider) Open(_ context.Context, a *Application) (*Update, error) {
	if strings.Contains(strings.ToLower(a.Details["business_name"]), "more") {
		return &Update{Status: NeedsInfo, Message: "Send the business registration certificate."}, nil
	}
	return &Update{Status: InReview, Ref: "test_" + a.ID}, nil
}

func (testProvider) Status(_ context.Context, a *Application) (*Update, error) {
	if strings.Contains(strings.ToLower(a.Details["business_name"]), "reject") {
		return &Update{Status: Rejected, Message: "Not a kind of business we accept."}, nil
	}
	return &Update{Status: Approved, Mode: payment.ModeTest, Settings: map[string]string{"signing_secret": "secret-" + a.ID}}, nil
}
