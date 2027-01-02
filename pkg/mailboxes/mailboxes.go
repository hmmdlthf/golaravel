// Package mailboxes lets each customer of your app send its emails from its
// own email account: shops, partners or any other owner types the settings of
// its mailbox once, and every message with mail.Message.Owner set goes out
// through it. Owners without a mailbox, and mailboxes that stop working, use
// the app's own.
package mailboxes

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	netmail "net/mail"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/database"
	"github.com/hmmdlthf/golaravel/pkg/mail"
	"github.com/hmmdlthf/golaravel/pkg/records"
)

// Box is the email account an owner sends from.
type Box struct {
	// Provider is a key of Providers; its host, port and encryption are used.
	// OtherProvider takes them from Host, Port and Encryption.
	Provider   string `json:"provider"`
	Host       string `json:"host,omitempty"`
	Port       int    `json:"port,omitempty"`
	Encryption string `json:"encryption,omitempty"` // "tls" or "starttls"
	Username   string `json:"username"`
	// Password is only read when it is saved. Get never returns it.
	Password string `json:"-"`
	// FromAddress is who emails are from (default: Username), FromName the
	// name beside it (default: that of each message).
	FromAddress string `json:"from_address"`
	FromName    string `json:"from_name,omitempty"`
	// ReplyTo gets the answers (default: FromAddress).
	ReplyTo string `json:"reply_to,omitempty"`
	// Off keeps the settings but sends from the app's account.
	Off     bool      `json:"off,omitempty"`
	SavedAt time.Time `json:"saved_at"`

	// Problem says in plain words why the last email could not be sent from
	// this account ("": it works), FailedAt since when.
	Problem  string    `json:"-"`
	FailedAt time.Time `json:"-"`
}

type saved struct {
	Box
	Secret string `json:"secret"`
}

type failure struct {
	Problem string    `json:"problem"`
	At      time.Time `json:"at"`
}

var (
	// ErrNone is returned when the owner has no mailbox.
	ErrNone = errors.New("mailboxes: no email account is set up")
	// ErrOff is returned by Send when there is no account at all to send from.
	ErrOff = errors.New("mailboxes: email is off")
)

// Problem is something wrong with a mailbox's settings, in words for the
// person who typed them. Field is the one to look at ("provider", "host",
// "port", "encryption", "username", "password", "from_address", "reply_to").
type Problem struct {
	Field, Text string
	Err         error
}

func (p *Problem) Error() string { return p.Text }
func (p *Problem) Unwrap() error { return p.Err }

// Encrypter keeps passwords unreadable in the store, such as
// session.NewEncrypter.
type Encrypter interface {
	Encrypt(plaintext []byte) (string, error)
	Decrypt(ciphertext string) ([]byte, error)
}

// Identity is how an owner without a working mailbox appears in the emails
// the app's account sends for it.
type Identity struct {
	Name    string // for messages without a sender's name
	ReplyTo string // who gets the answers, for messages that don't say
}

// Options configure Boxes. Store and Encrypter are required.
type Options struct {
	Store     records.Store
	Encrypter Encrypter
	// App sends for the app itself, for owners without a mailbox and when a
	// mailbox fails. Nil: such messages return ErrOff.
	App mail.Driver
	// Identity is asked for messages the App account sends for an owner.
	Identity func(ctx context.Context, owner string) Identity
	// Timeout bounds one try with an owner's server (default 15s).
	Timeout time.Duration
	// Rest is how long a mailbox that failed is left alone, so that a dead
	// server doesn't hold up every checkout (default 5 minutes).
	Rest time.Duration
	// AllowPrivate also takes servers on this machine or in its network, on
	// any port. Only for tests, or when your own staff type the settings.
	AllowPrivate bool
	Now          func() time.Time
}

// Boxes are all owners' mailboxes. It is a mail.Driver.
type Boxes struct {
	o    Options
	mu   sync.Mutex
	rest map[string]time.Time
}

var _ mail.Driver = (*Boxes)(nil)

const (
	kindBox     = "mailbox"
	kindFailure = "failure"
	recordID    = "main"
)

// NewSQLStore keeps the mailboxes in the table <prefix>mailboxes.
func NewSQLStore(db records.DB, d database.Dialect, prefix ...string) (*records.SQLStore, error) {
	return records.NewSQLStore(db, d, strings.Join(prefix, "")+"mailboxes")
}

// New checks the options.
func New(o Options) (*Boxes, error) {
	if o.Store == nil || o.Encrypter == nil {
		return nil, errors.New("mailboxes: Options.Store and Options.Encrypter are required")
	}
	o.Timeout = cmp.Or(o.Timeout, 15*time.Second)
	o.Rest = cmp.Or(o.Rest, 5*time.Minute)
	if o.Now == nil {
		o.Now = time.Now
	}
	return &Boxes{o: o, rest: map[string]time.Time{}}, nil
}

func (b *Boxes) load(ctx context.Context, owner string) (saved, records.Record, error) {
	var s saved
	if owner == "" {
		return s, records.Record{}, ErrNone
	}
	r, err := b.o.Store.Get(ctx, owner, kindBox, recordID)
	if errors.Is(err, records.ErrNotFound) {
		return s, r, ErrNone
	}
	if err != nil {
		return s, r, err
	}
	return s, r, json.Unmarshal(r.Body, &s)
}

// Get returns an owner's mailbox without its password, or ErrNone.
func (b *Boxes) Get(ctx context.Context, owner string) (*Box, error) {
	s, _, err := b.load(ctx, owner)
	if err != nil {
		return nil, err
	}
	r, err := b.o.Store.Get(ctx, owner, kindFailure, recordID)
	if err == nil {
		var f failure
		if err := json.Unmarshal(r.Body, &f); err != nil {
			return nil, err
		}
		s.Problem, s.FailedAt = f.Problem, f.At
	} else if !errors.Is(err, records.ErrNotFound) {
		return nil, err
	}
	return &s.Box, nil
}

// Save signs in to the account and keeps it when that works. Otherwise it
// returns a *Problem and changes nothing. An empty password keeps the one
// that is saved, as long as the server and the username stay the same: a
// saved password never goes to another server.
func (b *Boxes) Save(ctx context.Context, owner string, in Box) error {
	if owner == "" {
		return ErrNone
	}
	if err := b.clean(&in); err != nil {
		return err
	}
	old, r, err := b.load(ctx, owner)
	if err != nil && !errors.Is(err, ErrNone) {
		return err
	}
	password := in.Password
	if password == "" {
		if old.Secret == "" {
			return &Problem{Field: "password", Text: "Enter the password."}
		}
		if old.Host != in.Host || old.Port != in.Port || old.Encryption != in.Encryption || old.Username != in.Username {
			return &Problem{Field: "password", Text: "Enter the password again, because the account or its server changed."}
		}
		plain, err := b.o.Encrypter.Decrypt(old.Secret)
		if err != nil {
			return &Problem{Field: "password", Text: "Enter the password again.", Err: err}
		}
		password = string(plain)
	}
	if err := b.driver(in, password).Check(); err != nil {
		return b.explain(in, err)
	}
	in.Password, in.SavedAt = "", b.o.Now().UTC()
	s := saved{Box: in}
	if s.Secret, err = b.o.Encrypter.Encrypt([]byte(password)); err != nil {
		return err
	}
	if err := b.put(ctx, owner, kindBox, r.Version, s); err != nil {
		return err
	}
	b.working(ctx, owner)
	return nil
}

// Turn switches a mailbox on or off and keeps its settings.
func (b *Boxes) Turn(ctx context.Context, owner string, on bool) error {
	s, r, err := b.load(ctx, owner)
	if err != nil || s.Off == !on {
		return err
	}
	s.Off = !on
	return b.put(ctx, owner, kindBox, r.Version, s)
}

// Delete forgets a mailbox and its password.
func (b *Boxes) Delete(ctx context.Context, owner string) error {
	_, r, err := b.load(ctx, owner)
	if err != nil && r.Version == 0 {
		return err
	}
	if err := b.o.Store.Delete(ctx, r); err != nil {
		return err
	}
	b.working(ctx, owner)
	return nil
}

func (b *Boxes) put(ctx context.Context, owner, kind string, version int64, v any) error {
	body, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return b.o.Store.Put(ctx, records.Record{Owner: owner, Kind: kind, ID: recordID, Version: version, Body: body})
}

// Ready reports that the owner's emails go out from its own mailbox.
func (b *Boxes) Ready(ctx context.Context, owner string) bool {
	s, _, err := b.load(ctx, owner)
	return err == nil && !s.Off
}

// Test sends msg from the owner's mailbox, also when it is off, and never
// from the app's account. What goes wrong is a *Problem.
func (b *Boxes) Test(ctx context.Context, owner string, msg *mail.Message) error {
	s, _, err := b.load(ctx, owner)
	if err != nil {
		return err
	}
	if err := b.sendFrom(ctx, s, msg); err != nil {
		if mail.NotAccepted(err) {
			b.failed(ctx, owner, s.Box, err)
		}
		return b.explain(s.Box, err)
	}
	b.working(ctx, owner)
	return nil
}

// Send implements mail.Driver: from msg.Owner's mailbox when it has one that
// works, else from the app's account in the owner's name.
func (b *Boxes) Send(msg *mail.Message) error {
	if msg.Owner == "" {
		return b.sendApp(msg)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*b.o.Timeout)
	defer cancel()
	s, _, err := b.load(ctx, msg.Owner)
	switch {
	case err != nil && !errors.Is(err, ErrNone):
		// the email matters more than who it is from
		slog.Error("mailboxes: reading a mailbox", "owner", msg.Owner, "error", err)
	case err == nil && !s.Off && !b.resting(msg.Owner):
		err := b.sendFrom(ctx, s, msg)
		if err == nil {
			b.working(ctx, msg.Owner)
			return nil
		}
		if !mail.NotAccepted(err) {
			return err
		}
		slog.Warn("mailboxes: an email goes out from the app's account instead", "owner", msg.Owner, "error", err)
		b.failed(ctx, msg.Owner, s.Box, err)
	}
	return b.sendApp(b.named(ctx, msg))
}

func (b *Boxes) sendApp(msg *mail.Message) error {
	if b.o.App == nil {
		return ErrOff
	}
	return b.o.App.Send(msg)
}

// named is msg as the app's account sends it for its owner.
func (b *Boxes) named(ctx context.Context, msg *mail.Message) *mail.Message {
	if b.o.Identity == nil || msg.FromName != "" && msg.ReplyToAddress != "" {
		return msg
	}
	id, out := b.o.Identity(ctx, msg.Owner), *msg
	out.FromName = cmp.Or(msg.FromName, oneLine(id.Name))
	if out.ReplyToAddress == "" && address(id.ReplyTo) {
		out.ReplyToAddress = id.ReplyTo
	}
	return &out
}

func (b *Boxes) sendFrom(ctx context.Context, s saved, msg *mail.Message) error {
	plain, err := b.o.Encrypter.Decrypt(s.Secret)
	if err != nil {
		return &mail.SMTPError{Stage: mail.StageSignIn, Err: err}
	}
	out := *msg
	out.FromAddress = s.FromAddress
	out.FromName = cmp.Or(s.FromName, msg.FromName)
	if out.FromName == "" && b.o.Identity != nil {
		out.FromName = oneLine(b.o.Identity(ctx, msg.Owner).Name)
	}
	if out.ReplyToAddress == "" {
		out.ReplyToAddress = s.ReplyTo
	}
	return b.driver(s.Box, string(plain)).Send(&out)
}

func (b *Boxes) driver(x Box, password string) *mail.SMTPDriver {
	return mail.NewSMTPDriver(mail.SMTPConfig{Host: x.Host, Port: x.Port, Username: x.Username, Password: password,
		Encryption: x.Encryption, Timeout: b.o.Timeout, PublicOnly: !b.o.AllowPrivate})
}

// ---- mailboxes that stopped working ------------------------------------------

func (b *Boxes) resting(owner string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.o.Now().Before(b.rest[owner])
}

func (b *Boxes) failed(ctx context.Context, owner string, x Box, cause error) {
	b.mu.Lock()
	b.rest[owner] = b.o.Now().Add(b.o.Rest)
	b.mu.Unlock()
	f := failure{Problem: b.explain(x, cause).Error(), At: b.o.Now().UTC()}
	r, err := b.o.Store.Get(ctx, owner, kindFailure, recordID)
	if err == nil {
		var old failure
		if json.Unmarshal(r.Body, &old) == nil && old.Problem == f.Problem {
			return // known, and since when
		}
	}
	if err == nil || errors.Is(err, records.ErrNotFound) {
		err = b.put(ctx, owner, kindFailure, r.Version, f)
	}
	if err != nil && !errors.Is(err, records.ErrConflict) {
		slog.Error("mailboxes: noting a failure", "owner", owner, "error", err)
	}
}

func (b *Boxes) working(ctx context.Context, owner string) {
	b.mu.Lock()
	delete(b.rest, owner)
	b.mu.Unlock()
	r, err := b.o.Store.Get(ctx, owner, kindFailure, recordID)
	if err == nil {
		err = b.o.Store.Delete(ctx, r)
	}
	if err != nil && !errors.Is(err, records.ErrNotFound) && !errors.Is(err, records.ErrConflict) {
		slog.Error("mailboxes: clearing a failure", "owner", owner, "error", err)
	}
}

// ---- settings ------------------------------------------------------------------

// Ports are those an owner may use. Mail servers listen on no others, and a
// list keeps the settings from being used to look for other services.
var Ports = []int{465, 587, 2525, 25, 2465, 2587}

func address(s string) bool {
	a, err := netmail.ParseAddress(s)
	return err == nil && a.Address == s
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func (b *Boxes) clean(x *Box) error {
	x.Host, x.Username = strings.ToLower(strings.TrimSpace(x.Host)), strings.TrimSpace(x.Username)
	x.FromAddress, x.ReplyTo = strings.TrimSpace(x.FromAddress), strings.TrimSpace(x.ReplyTo)
	x.FromName = oneLine(x.FromName)
	p, ok := ProviderOf(x.Provider)
	if !ok {
		return &Problem{Field: "provider", Text: "Choose where the email account is."}
	}
	if p.Host != "" {
		x.Host, x.Port, x.Encryption = p.Host, p.Port, p.Encryption
	}
	// An app password is shown in groups of four letters; the spaces are not
	// part of it.
	if p.AppPassword {
		if joined := strings.Join(strings.Fields(x.Password), ""); len(joined) == 16 {
			x.Password = joined
		}
	}
	if x.Host == "" || strings.ContainsAny(x.Host, " /:@") {
		return &Problem{Field: "host", Text: "Enter the outgoing mail server, such as mail.example.com."}
	}
	if !b.o.AllowPrivate && !slices.Contains(Ports, x.Port) {
		return &Problem{Field: "port", Text: "Use port 465 or 587, whichever your email company gives."}
	}
	switch x.Encryption {
	case "tls", "starttls":
	case "":
		x.Encryption = "starttls"
		if x.Port == 465 || x.Port == 2465 {
			x.Encryption = "tls"
		}
	default:
		if !b.o.AllowPrivate || x.Encryption != "none" { // tests talk to a server without certificates
			return &Problem{Field: "encryption", Text: "Choose how the connection is encrypted."}
		}
	}
	if x.Username == "" {
		return &Problem{Field: "username", Text: "Enter the username."}
	}
	if x.FromAddress == "" {
		x.FromAddress = x.Username
	}
	if !address(x.FromAddress) {
		return &Problem{Field: "from_address", Text: "Enter the email address your customers will see."}
	}
	if x.ReplyTo != "" && !address(x.ReplyTo) {
		return &Problem{Field: "reply_to", Text: "Enter a valid email address."}
	}
	return nil
}

// explain says what an error means for the person who can solve it. It never
// shows what an unknown server answered before the sign-in.
func (b *Boxes) explain(x Box, err error) error {
	p := &Problem{Field: "username", Text: "The email could not be sent. Try again in a few minutes.", Err: err}
	var e *mail.SMTPError
	if !errors.As(err, &e) {
		return p
	}
	where := "host"
	if x.Provider != OtherProvider {
		where = "provider" // its server isn't on the form
	}
	switch e.Stage {
	case mail.StageConnect:
		p.Field, p.Text = where, "The mail server can't be reached. Check its name and port."
	case mail.StageEncrypt:
		p.Field, p.Text = where, "No secure connection to the mail server. Check its name, its port and the encryption."
	case mail.StageSignIn:
		p.Field, p.Text = "password", "The mail server refused the username or the password."
		if pr, ok := ProviderOf(x.Provider); ok && pr.Refused != "" {
			p.Text = pr.Refused
		}
	case mail.StageSender:
		p.Field, p.Text = "from_address", "The mail server doesn't let this account send from that address."
	case mail.StageRecipient:
		p.Field, p.Text = "to", "The mail server refused the address the email goes to."
	case mail.StageMessage:
		p.Field, p.Text = "from_address", "The mail server refused the email. Use the account's own address as the sender, or ask your email company."
	}
	return p
}
