// Package verify proves that someone controls an email address, a phone
// number or an installed app, whatever sign-in flow asked for it.
//
// A Broker sends a short numeric code (and, when the request has a LinkURL,
// a signed single-use link) through a Sender for the channel: email, SMS,
// WhatsApp or a push to the person's app. The same broker serves email or
// phone verification, passwordless sign-in, password reset and confirming a
// new address, told apart by the Purpose.
//
//	b := verify.New(verify.Options{Secret: appKey, Store: verify.CacheStore(cache.Default())}).
//		Sender(verify.Email, verify.MailSender{Driver: mailer, From: "shop@example.com"}).
//		Sender(verify.SMS, verify.SMSSender{Driver: smsDriver})
//
//	ch, err := b.Start(ctx, verify.Request{Purpose: verify.VerifyContact, Channel: verify.Email,
//		Address: user.Email, Subject: user.ID, LinkURL: "https://shop.example.com/account/verify"})
//	...
//	res, err := b.CheckCode(ctx, verify.VerifyContact, verify.Email, user.Email, form.Code)
//	// or, from the link: res, err := b.CheckLink(ctx, r.URL.Query().Get("token"))
//	if err == nil && res.Matches(user.Email) { markVerified(user) }
//
// Codes are stored only as HMACs, live for Options.TTL, allow
// Options.MaxAttempts guesses and can be re-sent after Options.ResendAfter.
// Starting again replaces the earlier code and link. A successful check uses
// the challenge up.
package verify

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"math/big"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/goccy/go-json"
)

// Channel is how a code reaches the person.
type Channel string

const (
	Email    Channel = "email"
	SMS      Channel = "sms"
	WhatsApp Channel = "whatsapp"
	// App sends a push to the person's installed app; Address is the
	// account (subject) whose registered devices receive it.
	App Channel = "app"
)

// Purpose says what a code proves. A code issued for one purpose is never
// accepted for another.
type Purpose string

const (
	// VerifyContact proves the person owns the address on their account.
	VerifyContact Purpose = "verify"
	// SignIn is passwordless sign-in (an email or phone code, a magic link).
	SignIn Purpose = "sign_in"
	// ResetPassword proves ownership before a password is replaced.
	ResetPassword Purpose = "reset_password"
	// ChangeContact confirms a new email address or phone number before it
	// replaces the old one.
	ChangeContact Purpose = "change_contact"
)

// Errors returned by the broker. Wrong, unknown and used-up codes all return
// ErrInvalidCode, so a caller cannot tell whether an address has a challenge.
var (
	ErrInvalidAddress  = errors.New("verify: invalid address for this channel")
	ErrNoSender        = errors.New("verify: no sender configured for this channel")
	ErrInvalidCode     = errors.New("verify: invalid or expired code")
	ErrInvalidLink     = errors.New("verify: invalid or expired link")
	ErrTooManyAttempts = errors.New("verify: too many wrong codes, request a new one")
	ErrTooSoon         = errors.New("verify: a code was sent recently, wait before asking again")
	ErrTooManySends    = errors.New("verify: too many codes requested, try again later")
	ErrNoSecret        = errors.New("verify: Options.Secret is required")
)

// ThrottleError is returned (wrapping ErrTooSoon or ErrTooManySends) when a
// new code may not be sent yet. RetryAt is when it may.
type ThrottleError struct {
	Err     error
	RetryAt time.Time
}

func (e *ThrottleError) Error() string { return e.Err.Error() }
func (e *ThrottleError) Unwrap() error { return e.Err }

// Request starts a challenge.
type Request struct {
	Purpose Purpose
	Channel Channel
	// Address is the email, the phone number (E.164, "+94771234567") or,
	// for App, the subject whose devices get the push.
	Address string
	// Subject is the account the challenge belongs to, when known. It comes
	// back in the Result.
	Subject string
	// LinkURL, when set, adds a signed single-use link: LinkURL with a
	// "token" query parameter for CheckLink.
	LinkURL string
	// Locale and Data are passed through to the Sender (brand name, support
	// email, anything its templates need). Data["app"] names the app in the
	// default messages.
	Locale string
	Data   map[string]string
}

// Delivery is what a Sender sends: the request plus the code, the link (if
// any) and when they stop working.
type Delivery struct {
	Request
	Code      string
	Link      string
	ExpiresAt time.Time
}

// Sender delivers a code through one channel.
type Sender interface {
	Send(ctx context.Context, d *Delivery) error
}

// SenderFunc adapts a function to a Sender.
type SenderFunc func(ctx context.Context, d *Delivery) error

// Send calls f.
func (f SenderFunc) Send(ctx context.Context, d *Delivery) error { return f(ctx, d) }

// Challenge describes a sent code, safe to show to the person.
type Challenge struct {
	Channel Channel `json:"channel"`
	// Masked is the address with most of it hidden ("j•••@example.com",
	// "+94•••••4567").
	Masked    string    `json:"masked"`
	ExpiresAt time.Time `json:"expires_at"`
	// RetryAt is when another code may be requested.
	RetryAt time.Time `json:"retry_at"`
}

// Result is a passed check.
type Result struct {
	Purpose Purpose
	Channel Channel
	// Address is the normalized address the code was sent to.
	Address string
	Subject string
}

// Matches reports whether the verified address is still address (normalized
// for the channel). Check it before marking an account verified: if the
// account's address changed since the code was sent, the proof is for the
// old one.
func (r *Result) Matches(address string) bool {
	if r == nil {
		return false
	}
	n, err := Normalize(r.Channel, address)
	return err == nil && subtle.ConstantTimeCompare([]byte(n), []byte(r.Address)) == 1
}

// Options configures a Broker.
type Options struct {
	// Secret keys the code hashes and link signatures (use the app key).
	Secret string
	// Store keeps live challenges and counters. Default: an in-memory store
	// (single process only; use CacheStore with a shared cache otherwise).
	Store Store
	// CodeLength is the number of digits (default 6, at least 4).
	CodeLength int
	// TTL is how long a code works (default 10 minutes).
	TTL time.Duration
	// LinkTTL is how long a link works (default TTL). Links for
	// VerifyContact are often given longer, such as 24 hours.
	LinkTTL time.Duration
	// MaxAttempts is how many wrong codes end a challenge (default 5).
	MaxAttempts int
	// ResendAfter is the wait between codes to one address (default 60s).
	ResendAfter time.Duration
	// MaxSendsPerHour caps codes to one address and purpose (default 5).
	MaxSendsPerHour int
	// Now replaces time.Now (tests).
	Now func() time.Time
}

// Broker issues and checks challenges.
type Broker struct {
	opts    Options
	secret  []byte
	mu      sync.RWMutex
	senders map[Channel]Sender
}

// New creates a broker. It panics without Options.Secret: a broker with an
// empty key would accept forged links.
func New(opts Options) *Broker {
	if opts.Secret == "" {
		panic(ErrNoSecret)
	}
	if opts.Store == nil {
		opts.Store = NewMemoryStore()
	}
	if opts.CodeLength < 4 {
		opts.CodeLength = 6
	}
	if opts.TTL <= 0 {
		opts.TTL = 10 * time.Minute
	}
	if opts.LinkTTL <= 0 {
		opts.LinkTTL = opts.TTL
	}
	if opts.MaxAttempts <= 0 {
		opts.MaxAttempts = 5
	}
	if opts.ResendAfter <= 0 {
		opts.ResendAfter = time.Minute
	}
	if opts.MaxSendsPerHour <= 0 {
		opts.MaxSendsPerHour = 5
	}
	if opts.Now == nil {
		opts.Now = time.Now
	}
	mac := hmac.New(sha256.New, []byte(opts.Secret))
	mac.Write([]byte("golaravel:verify"))
	return &Broker{opts: opts, secret: mac.Sum(nil), senders: map[Channel]Sender{}}
}

// Sender registers the sender for a channel (replacing any earlier one).
func (b *Broker) Sender(ch Channel, s Sender) *Broker {
	b.mu.Lock()
	defer b.mu.Unlock()
	if s == nil {
		delete(b.senders, ch)
	} else {
		b.senders[ch] = s
	}
	return b
}

// Channels lists the channels that have a sender, so a sign-in screen can
// offer only those.
func (b *Broker) Channels() []Channel {
	b.mu.RLock()
	defer b.mu.RUnlock()
	out := make([]Channel, 0, len(b.senders))
	for _, ch := range []Channel{Email, SMS, WhatsApp, App} {
		if _, ok := b.senders[ch]; ok {
			out = append(out, ch)
		}
	}
	for ch := range b.senders {
		switch ch {
		case Email, SMS, WhatsApp, App:
		default:
			out = append(out, ch)
		}
	}
	return out
}

// Has reports whether ch has a sender.
func (b *Broker) Has(ch Channel) bool {
	b.mu.RLock()
	defer b.mu.RUnlock()
	_, ok := b.senders[ch]
	return ok
}

func (b *Broker) sender(ch Channel) Sender {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.senders[ch]
}

// Entry is a live challenge as kept by a Store.
type Entry struct {
	Purpose   Purpose   `json:"p"`
	Channel   Channel   `json:"c"`
	Address   string    `json:"a"`
	Subject   string    `json:"s,omitempty"`
	CodeHash  string    `json:"h"`
	Nonce     string    `json:"n"`
	ExpiresAt time.Time `json:"e"`
	LinkUntil time.Time `json:"l,omitempty"`
	SentAt    time.Time `json:"t"`
}

// Start creates a challenge, replacing any earlier one for the same purpose,
// channel and address, and sends it.
func (b *Broker) Start(ctx context.Context, req Request) (*Challenge, error) {
	addr, err := Normalize(req.Channel, req.Address)
	if err != nil {
		return nil, err
	}
	s := b.sender(req.Channel)
	if s == nil {
		return nil, ErrNoSender
	}
	now := b.opts.Now()
	key := b.key(req.Purpose, req.Channel, addr)
	if prev, ok, err := b.opts.Store.Get(ctx, key); err != nil {
		return nil, err
	} else if ok {
		if retry := prev.SentAt.Add(b.opts.ResendAfter); now.Before(retry) {
			return nil, &ThrottleError{Err: ErrTooSoon, RetryAt: retry}
		}
	}
	n, err := b.opts.Store.Hit(ctx, "snd:"+key, time.Hour)
	if err != nil {
		return nil, err
	}
	if n > b.opts.MaxSendsPerHour {
		return nil, &ThrottleError{Err: ErrTooManySends, RetryAt: now.Add(time.Hour)}
	}

	code, err := randomDigits(b.opts.CodeLength)
	if err != nil {
		return nil, err
	}
	nonce, err := randomHex(16)
	if err != nil {
		return nil, err
	}
	e := &Entry{
		Purpose: req.Purpose, Channel: req.Channel, Address: addr, Subject: req.Subject,
		CodeHash: b.codeHash(key, nonce, code), Nonce: nonce,
		ExpiresAt: now.Add(b.opts.TTL), SentAt: now,
	}
	link := ""
	if req.LinkURL != "" {
		e.LinkUntil = now.Add(b.opts.LinkTTL)
		link, err = b.link(req.LinkURL, key, nonce, e.LinkUntil)
		if err != nil {
			return nil, err
		}
	}
	keep := b.opts.TTL
	if b.opts.LinkTTL > keep && link != "" {
		keep = b.opts.LinkTTL
	}
	if err := b.opts.Store.Put(ctx, key, e, keep); err != nil {
		return nil, err
	}
	d := &Delivery{Request: req, Code: code, Link: link, ExpiresAt: e.ExpiresAt}
	d.Address = addr
	if err := s.Send(ctx, d); err != nil {
		_ = b.opts.Store.Delete(ctx, key)
		return nil, fmt.Errorf("verify: sending the code failed: %w", err)
	}
	return &Challenge{Channel: req.Channel, Masked: Mask(req.Channel, addr), ExpiresAt: e.ExpiresAt,
		RetryAt: now.Add(b.opts.ResendAfter)}, nil
}

// CheckCode checks a code the person typed. On success the challenge is used
// up and the Result says what was proved.
func (b *Broker) CheckCode(ctx context.Context, purpose Purpose, ch Channel, address, code string) (*Result, error) {
	addr, err := Normalize(ch, address)
	if err != nil {
		return nil, ErrInvalidCode
	}
	code = cleanCode(code)
	key := b.key(purpose, ch, addr)
	e, ok, err := b.opts.Store.Get(ctx, key)
	if err != nil {
		return nil, err
	}
	if !ok || e.Purpose != purpose || e.Channel != ch {
		b.codeHash(key, "", code) // similar work either way
		return nil, ErrInvalidCode
	}
	if b.opts.Now().After(e.ExpiresAt) {
		return nil, ErrInvalidCode
	}
	n, err := b.opts.Store.Hit(ctx, "att:"+key+":"+e.Nonce, b.opts.TTL)
	if err != nil {
		return nil, err
	}
	if n > b.opts.MaxAttempts {
		_ = b.opts.Store.Delete(ctx, key)
		return nil, ErrTooManyAttempts
	}
	want := b.codeHash(key, e.Nonce, code)
	if len(code) != b.opts.CodeLength || subtle.ConstantTimeCompare([]byte(want), []byte(e.CodeHash)) != 1 {
		if n == b.opts.MaxAttempts {
			_ = b.opts.Store.Delete(ctx, key)
			return nil, ErrTooManyAttempts
		}
		return nil, ErrInvalidCode
	}
	return b.consume(ctx, key, e)
}

// CheckLink checks the token from a link. Links are single-use and stop
// working when a newer code is sent to the same address.
func (b *Broker) CheckLink(ctx context.Context, token string) (*Result, error) {
	key, nonce, until, ok := b.parseLink(token)
	if !ok || b.opts.Now().After(until) {
		return nil, ErrInvalidLink
	}
	e, found, err := b.opts.Store.Get(ctx, key)
	if err != nil {
		return nil, err
	}
	if !found || e.LinkUntil.IsZero() || subtle.ConstantTimeCompare([]byte(e.Nonce), []byte(nonce)) != 1 {
		return nil, ErrInvalidLink
	}
	return b.consume(ctx, key, e)
}

// PeekLink reports what a link would prove without using it up, so a page
// can ask "Sign in as j•••@example.com?" before the person confirms (mail
// scanners open links; a GET should not sign anyone in).
func (b *Broker) PeekLink(ctx context.Context, token string) (*Result, error) {
	key, nonce, until, ok := b.parseLink(token)
	if !ok || b.opts.Now().After(until) {
		return nil, ErrInvalidLink
	}
	e, found, err := b.opts.Store.Get(ctx, key)
	if err != nil {
		return nil, err
	}
	if !found || e.LinkUntil.IsZero() || subtle.ConstantTimeCompare([]byte(e.Nonce), []byte(nonce)) != 1 {
		return nil, ErrInvalidLink
	}
	return &Result{Purpose: e.Purpose, Channel: e.Channel, Address: e.Address, Subject: e.Subject}, nil
}

// Cancel removes a live challenge (for example after the address changed).
func (b *Broker) Cancel(ctx context.Context, purpose Purpose, ch Channel, address string) error {
	addr, err := Normalize(ch, address)
	if err != nil {
		return err
	}
	return b.opts.Store.Delete(ctx, b.key(purpose, ch, addr))
}

func (b *Broker) consume(ctx context.Context, key string, e *Entry) (*Result, error) {
	if err := b.opts.Store.Delete(ctx, key); err != nil {
		return nil, err
	}
	return &Result{Purpose: e.Purpose, Channel: e.Channel, Address: e.Address, Subject: e.Subject}, nil
}

func (b *Broker) key(p Purpose, ch Channel, addr string) string {
	mac := hmac.New(sha256.New, b.secret)
	mac.Write([]byte("key|" + string(p) + "|" + string(ch) + "|" + addr))
	return hex.EncodeToString(mac.Sum(nil))[:40]
}

func (b *Broker) codeHash(key, nonce, code string) string {
	mac := hmac.New(sha256.New, b.secret)
	mac.Write([]byte("code|" + key + "|" + nonce + "|" + code))
	return hex.EncodeToString(mac.Sum(nil))
}

type linkClaims struct {
	K string `json:"k"`
	N string `json:"n"`
	E int64  `json:"e"`
}

func (b *Broker) link(base, key, nonce string, until time.Time) (string, error) {
	raw, err := json.Marshal(linkClaims{K: key, N: nonce, E: until.Unix()})
	if err != nil {
		return "", err
	}
	payload := base64.RawURLEncoding.EncodeToString(raw)
	token := payload + "." + b.sign(payload)
	u, err := url.Parse(base)
	if err != nil {
		return "", fmt.Errorf("verify: invalid LinkURL: %w", err)
	}
	q := u.Query()
	q.Set("token", token)
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func (b *Broker) parseLink(token string) (key, nonce string, until time.Time, ok bool) {
	payload, sig, found := strings.Cut(strings.TrimSpace(token), ".")
	if !found || subtle.ConstantTimeCompare([]byte(b.sign(payload)), []byte(sig)) != 1 {
		return "", "", time.Time{}, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return "", "", time.Time{}, false
	}
	var c linkClaims
	if json.Unmarshal(raw, &c) != nil || c.K == "" || c.N == "" {
		return "", "", time.Time{}, false
	}
	return c.K, c.N, time.Unix(c.E, 0), true
}

func (b *Broker) sign(payload string) string {
	mac := hmac.New(sha256.New, b.secret)
	mac.Write([]byte("link|" + payload))
	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

func randomDigits(n int) (string, error) {
	var sb strings.Builder
	ten := big.NewInt(10)
	for i := 0; i < n; i++ {
		d, err := rand.Int(rand.Reader, ten)
		if err != nil {
			return "", err
		}
		sb.WriteByte(byte('0' + d.Int64()))
	}
	return sb.String(), nil
}

func randomHex(n int) (string, error) {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

// cleanCode drops the spaces and dashes people type or paste into codes.
func cleanCode(code string) string {
	return strings.Map(func(r rune) rune {
		if r >= '0' && r <= '9' {
			return r
		}
		if r >= '０' && r <= '９' { // full-width digits from some keyboards
			return '0' + (r - '０')
		}
		return -1
	}, code)
}

// Normalize returns the canonical form of an address for a channel: a
// lower-cased email, an E.164 phone number ("+" and 8 to 15 digits, spaces,
// dashes, dots and brackets removed) or a trimmed subject for App.
func Normalize(ch Channel, address string) (string, error) {
	a := strings.TrimSpace(address)
	switch ch {
	case Email:
		a = strings.ToLower(a)
		at := strings.LastIndexByte(a, '@')
		if at < 1 || at == len(a)-1 || strings.ContainsAny(a, " \t\r\n") || !strings.Contains(a[at:], ".") {
			return "", ErrInvalidAddress
		}
		return a, nil
	case SMS, WhatsApp:
		return NormalizePhone(a)
	default:
		if a == "" {
			return "", ErrInvalidAddress
		}
		return a, nil
	}
}

// NormalizePhone returns a phone number in E.164 form. The number must
// already carry its country code ("+94 77 123 4567" or "0094771234567");
// local numbers are refused rather than guessed.
func NormalizePhone(p string) (string, error) {
	p = strings.TrimSpace(p)
	if strings.HasPrefix(p, "00") {
		p = "+" + p[2:]
	}
	if !strings.HasPrefix(p, "+") {
		return "", ErrInvalidAddress
	}
	var sb strings.Builder
	sb.WriteByte('+')
	for _, r := range p[1:] {
		switch {
		case r >= '0' && r <= '9':
			sb.WriteRune(r)
		case r == ' ' || r == '-' || r == '.' || r == '(' || r == ')':
		default:
			return "", ErrInvalidAddress
		}
	}
	out := sb.String()
	if n := len(out) - 1; n < 8 || n > 15 || out[1] == '0' {
		return "", ErrInvalidAddress
	}
	return out, nil
}

// Mask hides most of an address for display.
func Mask(ch Channel, addr string) string {
	switch ch {
	case Email:
		at := strings.LastIndexByte(addr, '@')
		if at < 1 {
			return "•••"
		}
		return addr[:1] + "•••" + addr[at:]
	case SMS, WhatsApp:
		if len(addr) <= 7 {
			return "•••"
		}
		return addr[:3] + strings.Repeat("•", len(addr)-7) + addr[len(addr)-4:]
	default:
		return "your app"
	}
}
