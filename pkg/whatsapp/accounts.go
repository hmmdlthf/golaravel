// Package whatsapp lets the app, and each customer of the app, send WhatsApp
// messages from a number of their own: they type its details once, as they do
// for a payment gateway, and it becomes a channel of the notification center.
// Meta's Cloud API is built in; other providers can be added.
package whatsapp

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/database"
	"github.com/hmmdlthf/golaravel/pkg/notification"
	"github.com/hmmdlthf/golaravel/pkg/notification/center"
	"github.com/hmmdlthf/golaravel/pkg/records"
)

// Field is one thing an owner types to connect a number.
type Field struct {
	Name, Label, Help, Placeholder string
	// Secret is kept encrypted and never shown again.
	Secret bool
	// Digits takes numbers only.
	Digits bool
}

// Provider is a company that sends WhatsApp messages. Every field of it is
// required.
type Provider struct {
	Key, Label string
	// Help says where to get the details, URL is that place.
	Help, URL string
	Fields    []Field
	Open      func(values map[string]string) Connection
}

// Connection sends from one number.
type Connection interface {
	notification.WhatsAppDriver
	// Connect checks the details and returns the number.
	Connect(ctx context.Context) (Number, error)
	// Prepare hands in the template where it is missing, and returns its state
	// in each language.
	Prepare(ctx context.Context, t Template) (map[string]State, error)
}

// State of a template in a language.
type State string

const (
	Waiting  State = "waiting"
	Approved State = "approved"
	Refused  State = "refused"
)

// Template is the message notifications are sent with. WhatsApp checks it
// before a business may write first with it.
type Template struct {
	Name string
	// Texts are by language, each with the variables {{1}} title, {{2}} text
	// and {{3}} link, which can't be the first or the last thing.
	Texts   map[string]string
	Example []string
}

// Notification is the template for the notification center (center.WhatsApp).
var Notification = Template{Name: "account_notification", Example: []string{"New order 1042", "Kamal ordered for LKR 2,500.00.", "https://example.com/orders/1042"},
	Texts: map[string]string{
		"en": "You have a new notification in your account.\n\n*{{1}}*\n{{2}}\n\nOpen it here: {{3}}\n\nYou can choose which notifications you get on WhatsApp in the settings of your account.",
		"ar": "لديك إشعار جديد في حسابك.\n\n*{{1}}*\n{{2}}\n\nافتحه هنا: {{3}}\n\nيمكنك اختيار الإشعارات التي تصلك عبر واتساب من إعدادات حسابك.",
	}}

// Meta is WhatsApp's own API.
func Meta() Provider { return MetaAt("") }

// MetaAt is Meta's API at another address, for tests.
func MetaAt(endpoint string) Provider {
	return Provider{Key: "meta", Label: "WhatsApp Business (Meta)", URL: "https://business.facebook.com/settings/whatsapp-business-accounts",
		Help: "You need a Meta business account with a phone number that isn't used in the WhatsApp app. In your app on developers.facebook.com, open WhatsApp, API setup: it shows both IDs. For the access token, add a system user in the business settings, give it the app and the WhatsApp account, and make a token that never expires with the permissions whatsapp_business_messaging and whatsapp_business_management.",
		Fields: []Field{
			{Name: "phone_number_id", Label: "Phone number ID", Placeholder: "106540352242922", Help: "Not the phone number itself", Digits: true},
			{Name: "account_id", Label: "WhatsApp Business Account ID", Placeholder: "102290129340398", Digits: true},
			{Name: "token", Label: "Access token", Secret: true},
		},
		Open: func(v map[string]string) Connection {
			return metaConnection{&Cloud{PhoneID: v["phone_number_id"], AccountID: v["account_id"], Token: v["token"], Endpoint: endpoint}}
		}}
}

type metaConnection struct{ *Cloud }

func (m metaConnection) Connect(ctx context.Context) (Number, error) {
	n, err := m.Number(ctx)
	if err != nil {
		var e *Error
		if errors.As(err, &e) && e.Code == 190 {
			return n, &Problem{"token", "WhatsApp doesn't accept the access token. Make a new one that never expires.", err}
		}
		if errors.As(err, &e) && e.Status < 500 && e.Status != http.StatusTooManyRequests {
			return n, &Problem{"phone_number_id", "WhatsApp doesn't find this number with this access token. Check the ID, and that the token's user has the WhatsApp account.", err}
		}
		return n, err
	}
	ok, err := m.has(ctx)
	var e *Error
	if err == nil && !ok || errors.As(err, &e) && e.Status < 500 && e.Status != http.StatusTooManyRequests {
		return n, &Problem{"account_id", "The phone number isn't in this WhatsApp Business Account, or the access token may not manage it.", err}
	}
	return n, err
}

// Problem is something wrong with what an owner typed, in plain words. Field
// is the one to look at ("": none of them).
type Problem struct {
	Field, Text string
	Err         error
}

func (p *Problem) Error() string { return p.Text }
func (p *Problem) Unwrap() error { return p.Err }

// Account is an owner's number.
type Account struct {
	Provider string `json:"provider"`
	// Values are by Field. Get leaves the secret ones out.
	Values map[string]string `json:"values"`
	Number Number            `json:"number"`
	// Off keeps the details but sends nothing.
	Off bool `json:"off,omitempty"`
	// Templates is the state of the message in each language.
	Templates map[string]State `json:"templates,omitempty"`
	SavedAt   time.Time        `json:"saved_at"`
	// Problem says in plain words why it doesn't work ("": it does).
	Problem  string    `json:"problem,omitempty"`
	FailedAt time.Time `json:"failed_at,omitzero"`
}

// Ready reports whether messages go out.
func (a *Account) Ready() bool { return !a.Off && a.Template() == Approved }

// Template is the state of the message: approved once it is in a language.
func (a *Account) Template() State {
	out := Refused
	for _, s := range a.Templates {
		if s == Approved {
			return s
		}
		if s == Waiting {
			out = Waiting
		}
	}
	if len(a.Templates) == 0 {
		return Waiting
	}
	return out
}

type saved struct {
	Account
	Secrets string `json:"secrets"` // encrypted JSON
}

// Encrypter keeps secrets unreadable in the store, such as
// session.NewEncrypter.
type Encrypter interface {
	Encrypt(plaintext []byte) (string, error)
	Decrypt(ciphertext string) ([]byte, error)
}

// Options configure Accounts. Store and Encrypter are required.
type Options struct {
	Store     records.Store
	Encrypter Encrypter
	Providers []Provider // Meta when empty
	Template  Template   // Notification when empty
	Now       func() time.Time
}

// Accounts are the numbers of all owners.
type Accounts struct{ o Options }

const (
	kind     = "whatsapp"
	recordID = "main"
)

// ErrNone is returned when the owner has no number.
var ErrNone = errors.New("whatsapp: no number is connected")

// NewSQLStore keeps the accounts in the table <prefix>whatsapp_accounts.
func NewSQLStore(db records.DB, d database.Dialect, prefix ...string) (*records.SQLStore, error) {
	return records.NewSQLStore(db, d, strings.Join(prefix, "")+"whatsapp_accounts")
}

// New checks the options.
func New(o Options) (*Accounts, error) {
	if o.Store == nil || o.Encrypter == nil {
		return nil, errors.New("whatsapp: Options.Store and Options.Encrypter are required")
	}
	if len(o.Providers) == 0 {
		o.Providers = []Provider{Meta()}
	}
	if o.Template.Name == "" {
		o.Template = Notification
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	return &Accounts{o}, nil
}

// Providers are those an owner can choose from.
func (a *Accounts) Providers() []Provider { return slices.Clone(a.o.Providers) }

func (a *Accounts) provider(key string) *Provider {
	for i := range a.o.Providers {
		if a.o.Providers[i].Key == key {
			return &a.o.Providers[i]
		}
	}
	return nil
}

func (a *Accounts) load(ctx context.Context, owner string) (saved, records.Record, error) {
	var s saved
	if owner == "" {
		return s, records.Record{}, ErrNone
	}
	r, err := a.o.Store.Get(ctx, owner, kind, recordID)
	if errors.Is(err, records.ErrNotFound) {
		return s, r, ErrNone
	}
	if err != nil {
		return s, r, err
	}
	return s, r, json.Unmarshal(r.Body, &s)
}

func (a *Accounts) put(ctx context.Context, owner string, version int64, s saved) error {
	body, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return a.o.Store.Put(ctx, records.Record{Owner: owner, Kind: kind, ID: recordID, Version: version, Body: body})
}

func (a *Accounts) open(s saved) (Connection, error) {
	p := a.provider(s.Provider)
	if p == nil {
		return nil, &Problem{"provider", "This WhatsApp provider isn't available any more. Choose another one.", nil}
	}
	plain, err := a.o.Encrypter.Decrypt(s.Secrets)
	if err != nil {
		return nil, &Problem{"", "Enter the access details again.", err}
	}
	values := map[string]string{}
	if err := json.Unmarshal(plain, &values); err != nil {
		return nil, err
	}
	for k, v := range s.Values {
		values[k] = v
	}
	return p.Open(values), nil
}

// Get returns an owner's number without its secrets, or ErrNone.
func (a *Accounts) Get(ctx context.Context, owner string) (*Account, error) {
	s, _, err := a.load(ctx, owner)
	if err != nil {
		return nil, err
	}
	return &s.Account, nil
}

// Save checks the details with the provider, keeps them when they are right,
// and hands in the message template. Otherwise it returns a *Problem and
// changes nothing. An empty secret keeps the saved one.
func (a *Accounts) Save(ctx context.Context, owner, provider string, values map[string]string) (*Account, error) {
	if owner == "" {
		return nil, ErrNone
	}
	p := a.provider(provider)
	if p == nil {
		return nil, &Problem{"provider", "Choose who sends your WhatsApp messages.", nil}
	}
	old, r, err := a.load(ctx, owner)
	if err != nil && !errors.Is(err, ErrNone) {
		return nil, err
	}
	kept := map[string]string{}
	if old.Provider == provider {
		if plain, err := a.o.Encrypter.Decrypt(old.Secrets); err == nil {
			_ = json.Unmarshal(plain, &kept)
		}
	}
	all, public, secret := map[string]string{}, map[string]string{}, map[string]string{}
	for _, f := range p.Fields {
		v := strings.TrimSpace(values[f.Name])
		if f.Secret && v == "" {
			v = kept[f.Name]
		}
		if v == "" {
			return nil, &Problem{f.Name, "This is needed.", nil}
		}
		if f.Digits && digits(v) != v {
			return nil, &Problem{f.Name, "This has numbers only.", nil}
		}
		if strings.ContainsAny(v, "\r\n") {
			return nil, &Problem{f.Name, "This is one line of text.", nil}
		}
		if all[f.Name] = v; f.Secret {
			secret[f.Name] = v
		} else {
			public[f.Name] = v
		}
	}
	conn := p.Open(all)
	number, err := conn.Connect(ctx)
	if err != nil {
		return nil, explain(err)
	}
	plain, err := json.Marshal(secret)
	if err != nil {
		return nil, err
	}
	s := saved{Account: Account{Provider: provider, Values: public, Number: number, SavedAt: a.o.Now().UTC()}}
	if s.Secrets, err = a.o.Encrypter.Encrypt(plain); err != nil {
		return nil, err
	}
	s.Templates, err = conn.Prepare(ctx, a.o.Template)
	a.note(&s, err)
	if err := a.put(ctx, owner, r.Version, s); err != nil {
		return nil, err
	}
	return &s.Account, nil
}

// note writes down a problem, or that there is none.
func (a *Accounts) note(s *saved, err error) {
	if err == nil {
		s.Problem, s.FailedAt = "", time.Time{}
		return
	}
	if text := explain(err).Error(); s.Problem != text {
		s.Problem, s.FailedAt = text, a.o.Now().UTC()
	}
}

// explain says what an error means for the person who can solve it.
func explain(err error) error {
	var p *Problem
	if errors.As(err, &p) {
		return p
	}
	var e *Error
	switch {
	case !errors.As(err, &e) || e.Status >= 500:
		return &Problem{"", "WhatsApp can't be reached right now. Try again in a few minutes.", err}
	case e.Code == 190 || e.Status == http.StatusUnauthorized:
		return &Problem{"token", "WhatsApp doesn't accept the access token any more. Make a new one that never expires.", err}
	case e.Code == 132015 || e.Code == 132016:
		return &Problem{"", "WhatsApp has stopped the message because too many people blocked or reported it. See the message templates in WhatsApp Manager.", err}
	case e.Code == 133010:
		return &Problem{"phone_number_id", "This number isn't registered for sending yet. Register it in WhatsApp Manager.", err}
	case e.account():
		return &Problem{"token", "The access token doesn't have the permissions it needs.", err}
	}
	return &Problem{"", "WhatsApp says: " + cmp.Or(e.Details, e.Message, "no"), err}
}

// Turn switches a number on or off and keeps its details.
func (a *Accounts) Turn(ctx context.Context, owner string, on bool) error {
	s, r, err := a.load(ctx, owner)
	if err != nil || s.Off == !on {
		return err
	}
	s.Off = !on
	return a.put(ctx, owner, r.Version, s)
}

// Delete forgets a number and its secrets.
func (a *Accounts) Delete(ctx context.Context, owner string) error {
	_, r, err := a.load(ctx, owner)
	if err != nil && r.Version == 0 {
		return err
	}
	return a.o.Store.Delete(ctx, r)
}

// Refresh asks the provider again whether the message is approved.
func (a *Accounts) Refresh(ctx context.Context, owner string) (*Account, error) {
	s, r, err := a.load(ctx, owner)
	if err != nil {
		return nil, err
	}
	conn, err := a.open(s)
	if err == nil {
		var states map[string]State
		if states, err = conn.Prepare(ctx, a.o.Template); err == nil {
			s.Templates = states
		}
	}
	a.note(&s, err)
	return &s.Account, a.put(ctx, owner, r.Version, s)
}

// Start looks every so often whether messages that wait for approval are
// approved, until ctx ends. The store must be a records.Lister.
func (a *Accounts) Start(ctx context.Context, every time.Duration) {
	all, ok := a.o.Store.(records.Lister)
	if !ok {
		return
	}
	go func() {
		t := time.NewTicker(cmp.Or(every, 15*time.Minute))
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
			list, err := all.All(ctx, kind)
			if err != nil {
				slog.Error("whatsapp: reading the accounts", "error", err)
			}
			for _, r := range list {
				var s saved
				if json.Unmarshal(r.Body, &s) != nil || s.Off || s.Template() != Waiting {
					continue
				}
				if _, err := a.Refresh(ctx, r.Owner); err != nil && !errors.Is(err, records.ErrConflict) && ctx.Err() == nil {
					slog.Warn("whatsapp: looking for the approval", "owner", r.Owner, "error", err)
				}
			}
		}
	}()
}

// Ready reports whether an owner's messages go out.
func (a *Accounts) Ready(ctx context.Context, owner string) bool {
	s, _, err := a.load(ctx, owner)
	return err == nil && s.Ready()
}

// Send sends from the owner's number.
func (a *Accounts) Send(ctx context.Context, owner string, msg *notification.WhatsAppMessage) error {
	s, _, err := a.load(ctx, owner)
	if err != nil {
		return err
	}
	if !s.Ready() {
		return &Problem{"", "WhatsApp is switched off, or the message isn't approved yet.", nil}
	}
	return a.send(ctx, owner, s, msg)
}

func (a *Accounts) send(ctx context.Context, owner string, s saved, msg *notification.WhatsAppMessage) error {
	conn, err := a.open(s)
	if err == nil {
		err = conn.SendWhatsApp(ctx, msg)
	}
	var e *Error
	var p *Problem
	bad := errors.As(err, &p) || errors.As(err, &e) && e.account()
	if bad || err == nil && s.Problem != "" {
		// what this needs is the newest copy
		if s, r, lerr := a.load(ctx, owner); lerr == nil {
			before := s.Problem
			a.note(&s, err)
			if s.Problem != before {
				if perr := a.put(ctx, owner, r.Version, s); perr != nil && !errors.Is(perr, records.ErrConflict) {
					slog.Error("whatsapp: noting a problem", "owner", owner, "error", perr)
				}
			}
		}
	}
	return err
}

// Test sends a first message to a phone number with its country code. What
// goes wrong is a *Problem.
func (a *Accounts) Test(ctx context.Context, owner, to, language string) error {
	s, _, err := a.load(ctx, owner)
	if err != nil {
		return err
	}
	if s.Template() != Approved {
		return &Problem{"", "WhatsApp hasn't approved the message yet. That can take up to a day.", nil}
	}
	title, text := "WhatsApp works", "This is a test message."
	if language == "ar" {
		title, text = "واتساب يعمل", "هذه رسالة تجريبية."
	}
	err = a.send(ctx, owner, s, &notification.WhatsAppMessage{To: to, Template: a.o.Template.Name, Language: language, Params: []string{title, text, "-"}})
	if err != nil {
		return explain(err)
	}
	return nil
}

// Channel is WhatsApp in a notification center. owner says whose number an
// audience's people are written from ("": nobody's); phone is a person's
// number with its country code ("": they have none that can be used).
func (a *Accounts) Channel(owner func(audience, owner string) string, phone func(ctx context.Context, to center.To, p center.Person) string) center.Channel {
	return center.Func{
		ChannelInfo: center.ChannelInfo{Key: center.WhatsAppKey, Label: "WhatsApp", Paid: true},
		Reach:       phone,
		Has:         func(ctx context.Context, audience, o string) bool { return a.Ready(ctx, owner(audience, o)) },
		Deliver: func(ctx context.Context, m center.Message) error {
			return center.WhatsApp(ownerDriver{a, owner(m.To.Audience, m.To.Owner)}, a.o.Template.Name).Send(ctx, m)
		},
	}
}

type ownerDriver struct {
	a     *Accounts
	owner string
}

func (d ownerDriver) SendWhatsApp(ctx context.Context, msg *notification.WhatsAppMessage) error {
	return d.a.Send(ctx, d.owner, msg)
}
