package verify

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/golaravel/golaravel/pkg/cache"
	"github.com/golaravel/golaravel/pkg/mail"
	"github.com/golaravel/golaravel/pkg/notification"
)

type capture struct {
	mu   sync.Mutex
	sent []*Delivery
	err  error
}

func (c *capture) Send(_ context.Context, d *Delivery) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.err != nil {
		return c.err
	}
	cp := *d
	c.sent = append(c.sent, &cp)
	return nil
}

func (c *capture) last() *Delivery {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sent[len(c.sent)-1]
}

type clock struct{ t time.Time }

func (c *clock) now() time.Time      { return c.t }
func (c *clock) add(d time.Duration) { c.t = c.t.Add(d) }
func newClock() *clock               { return &clock{t: time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)} }
func storeAt(c *clock) *MemoryStore  { s := NewMemoryStore(); s.now = c.now; return s }
func tokenOf(t *testing.T, link string) string {
	t.Helper()
	u, err := url.Parse(link)
	if err != nil {
		t.Fatal(err)
	}
	return u.Query().Get("token")
}

func newBroker(c *clock, s Sender) *Broker {
	return New(Options{Secret: "test-secret", Store: storeAt(c), Now: c.now}).Sender(Email, s).Sender(SMS, s)
}

func TestCodeRoundTrip(t *testing.T) {
	ctx := context.Background()
	c, cap := newClock(), &capture{}
	b := newBroker(c, cap)

	ch, err := b.Start(ctx, Request{Purpose: VerifyContact, Channel: Email, Address: " Jane@Example.com ", Subject: "42"})
	if err != nil {
		t.Fatal(err)
	}
	if ch.Masked != "j•••@example.com" {
		t.Fatalf("masked = %q", ch.Masked)
	}
	d := cap.last()
	if len(d.Code) != 6 || d.Address != "jane@example.com" || d.Link != "" {
		t.Fatalf("delivery = %+v", d)
	}

	// another purpose never accepts it
	if _, err := b.CheckCode(ctx, SignIn, Email, "jane@example.com", d.Code); !errors.Is(err, ErrInvalidCode) {
		t.Fatalf("other purpose: %v", err)
	}
	res, err := b.CheckCode(ctx, VerifyContact, Email, "JANE@example.com", d.Code[:3]+" "+d.Code[3:])
	if err != nil {
		t.Fatal(err)
	}
	if res.Subject != "42" || res.Address != "jane@example.com" || !res.Matches("Jane@example.com") || res.Matches("other@example.com") {
		t.Fatalf("result = %+v", res)
	}
	// used up
	if _, err := b.CheckCode(ctx, VerifyContact, Email, "jane@example.com", d.Code); !errors.Is(err, ErrInvalidCode) {
		t.Fatalf("replay: %v", err)
	}
}

func TestCodeExpires(t *testing.T) {
	ctx := context.Background()
	c, cap := newClock(), &capture{}
	b := newBroker(c, cap)
	if _, err := b.Start(ctx, Request{Purpose: SignIn, Channel: SMS, Address: "+94 77 123-4567"}); err != nil {
		t.Fatal(err)
	}
	code := cap.last().Code
	c.add(11 * time.Minute)
	if _, err := b.CheckCode(ctx, SignIn, SMS, "+94771234567", code); !errors.Is(err, ErrInvalidCode) {
		t.Fatalf("expired: %v", err)
	}
}

func TestAttemptLimit(t *testing.T) {
	ctx := context.Background()
	c, cap := newClock(), &capture{}
	b := newBroker(c, cap)
	if _, err := b.Start(ctx, Request{Purpose: SignIn, Channel: Email, Address: "a@b.co"}); err != nil {
		t.Fatal(err)
	}
	code := cap.last().Code
	wrong := "000000"
	if wrong == code {
		wrong = "111111"
	}
	for i := 1; i <= 4; i++ {
		if _, err := b.CheckCode(ctx, SignIn, Email, "a@b.co", wrong); !errors.Is(err, ErrInvalidCode) {
			t.Fatalf("attempt %d: %v", i, err)
		}
	}
	if _, err := b.CheckCode(ctx, SignIn, Email, "a@b.co", wrong); !errors.Is(err, ErrTooManyAttempts) {
		t.Fatalf("5th wrong: %v", err)
	}
	// the right code no longer works either
	if _, err := b.CheckCode(ctx, SignIn, Email, "a@b.co", code); err == nil {
		t.Fatal("code accepted after too many attempts")
	}
}

func TestResendThrottleAndReplace(t *testing.T) {
	ctx := context.Background()
	c, cap := newClock(), &capture{}
	b := newBroker(c, cap)
	req := Request{Purpose: SignIn, Channel: Email, Address: "a@b.co", LinkURL: "https://shop.test/account/verify?x=1"}
	if _, err := b.Start(ctx, req); err != nil {
		t.Fatal(err)
	}
	first := cap.last()
	_, err := b.Start(ctx, req)
	var te *ThrottleError
	if !errors.Is(err, ErrTooSoon) || !errors.As(err, &te) || !te.RetryAt.Equal(c.t.Add(time.Minute)) {
		t.Fatalf("resend too soon: %v", err)
	}
	c.add(61 * time.Second)
	if _, err := b.Start(ctx, req); err != nil {
		t.Fatal(err)
	}
	second := cap.last()
	// the first code and link are replaced
	if _, err := b.CheckLink(ctx, tokenOf(t, first.Link)); !errors.Is(err, ErrInvalidLink) {
		t.Fatalf("old link: %v", err)
	}
	if first.Code != second.Code {
		if _, err := b.CheckCode(ctx, SignIn, Email, "a@b.co", first.Code); !errors.Is(err, ErrInvalidCode) {
			t.Fatalf("old code: %v", err)
		}
	}
	if !strings.Contains(second.Link, "x=1") {
		t.Fatalf("link lost its query: %s", second.Link)
	}
}

func TestHourlySendCap(t *testing.T) {
	ctx := context.Background()
	c, cap := newClock(), &capture{}
	b := newBroker(c, cap)
	req := Request{Purpose: VerifyContact, Channel: Email, Address: "a@b.co"}
	for i := 0; i < 5; i++ {
		if _, err := b.Start(ctx, req); err != nil {
			t.Fatalf("send %d: %v", i+1, err)
		}
		c.add(61 * time.Second)
	}
	if _, err := b.Start(ctx, req); !errors.Is(err, ErrTooManySends) {
		t.Fatalf("6th send: %v", err)
	}
	c.add(time.Hour)
	if _, err := b.Start(ctx, req); err != nil {
		t.Fatalf("after an hour: %v", err)
	}
}

func TestLinkPeekCheckAndTamper(t *testing.T) {
	ctx := context.Background()
	c, cap := newClock(), &capture{}
	b := newBroker(c, cap)
	if _, err := b.Start(ctx, Request{Purpose: SignIn, Channel: Email, Address: "a@b.co", Subject: "7", LinkURL: "https://shop.test/login/link"}); err != nil {
		t.Fatal(err)
	}
	tok := tokenOf(t, cap.last().Link)

	payload, sig, _ := strings.Cut(tok, ".")
	if _, err := b.CheckLink(ctx, payload+"."+strings.ToUpper(sig)); !errors.Is(err, ErrInvalidLink) {
		t.Fatalf("tampered: %v", err)
	}
	other := New(Options{Secret: "other", Store: b.opts.Store, Now: c.now})
	if _, err := other.CheckLink(ctx, tok); !errors.Is(err, ErrInvalidLink) {
		t.Fatalf("other secret: %v", err)
	}
	if r, err := b.PeekLink(ctx, tok); err != nil || r.Subject != "7" {
		t.Fatalf("peek: %+v %v", r, err)
	}
	if r, err := b.CheckLink(ctx, tok); err != nil || r.Address != "a@b.co" {
		t.Fatalf("check: %+v %v", r, err)
	}
	if _, err := b.CheckLink(ctx, tok); !errors.Is(err, ErrInvalidLink) {
		t.Fatalf("link reused: %v", err)
	}
}

func TestLinkTTL(t *testing.T) {
	ctx := context.Background()
	c, cap := newClock(), &capture{}
	b := New(Options{Secret: "s", Store: storeAt(c), Now: c.now, LinkTTL: 24 * time.Hour}).Sender(Email, cap)
	if _, err := b.Start(ctx, Request{Purpose: VerifyContact, Channel: Email, Address: "a@b.co", LinkURL: "https://x.test/v"}); err != nil {
		t.Fatal(err)
	}
	d := cap.last()
	c.add(2 * time.Hour)
	if _, err := b.CheckCode(ctx, VerifyContact, Email, "a@b.co", d.Code); !errors.Is(err, ErrInvalidCode) {
		t.Fatalf("code after its TTL: %v", err)
	}
	if _, err := b.CheckLink(ctx, tokenOf(t, d.Link)); err != nil {
		t.Fatalf("link within LinkTTL: %v", err)
	}
}

func TestSendFailureLeavesNoChallenge(t *testing.T) {
	ctx := context.Background()
	c := newClock()
	cap := &capture{err: errors.New("gateway down")}
	b := newBroker(c, cap)
	req := Request{Purpose: SignIn, Channel: Email, Address: "a@b.co"}
	if _, err := b.Start(ctx, req); err == nil {
		t.Fatal("want send error")
	}
	cap.err = nil
	// no resend wait after a failed send
	if _, err := b.Start(ctx, req); err != nil {
		t.Fatalf("retry after failure: %v", err)
	}
}

func TestAddressRules(t *testing.T) {
	ctx := context.Background()
	b := newBroker(newClock(), &capture{})
	if _, err := b.Start(ctx, Request{Purpose: SignIn, Channel: WhatsApp, Address: "+94771234567"}); !errors.Is(err, ErrNoSender) {
		t.Fatalf("no sender: %v", err)
	}
	for _, bad := range []string{"0771234567", "+0771234567", "+94 77 12x 4567", "+1234"} {
		if _, err := NormalizePhone(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	if p, err := NormalizePhone("0094 (77) 123.4567"); err != nil || p != "+94771234567" {
		t.Fatalf("normalize: %q %v", p, err)
	}
	for _, bad := range []string{"", "a@", "@b.co", "a b@c.co", "a@bco"} {
		if _, err := Normalize(Email, bad); err == nil {
			t.Errorf("email %q accepted", bad)
		}
	}
	if got := Mask(SMS, "+94771234567"); got != "+94•••••4567" {
		t.Fatalf("mask phone = %q", got)
	}
	if got := b.Channels(); len(got) != 2 || got[0] != Email || got[1] != SMS {
		t.Fatalf("channels = %v", got)
	}
}

func TestCacheStoreAndSenders(t *testing.T) {
	ctx := context.Background()
	mailer := mail.NewMemoryDriver()
	devices := notification.NewMemoryDeviceStore()
	_ = devices.Register(ctx, notification.Device{Token: "tok-1", Platform: "android", Subject: "42"})
	var pushed *notification.PushMessage
	push := pushFunc(func(_ context.Context, m *notification.PushMessage) error { pushed = m; return nil })
	var wa *notification.WhatsAppMessage
	whats := waFunc(func(_ context.Context, m *notification.WhatsAppMessage) error { wa = m; return nil })

	b := New(Options{Secret: "s", Store: CacheStore(cache.NewMemoryStore())}).
		Sender(Email, MailSender{Driver: mailer, From: "shop@x.test"}).
		Sender(WhatsApp, WhatsAppSender{Driver: whats, Template: "auth_code", Language: "en"}).
		Sender(App, AppSender{Driver: push, Devices: devices})

	if _, err := b.Start(ctx, Request{Purpose: SignIn, Channel: Email, Address: "a@b.co", LinkURL: "https://x.test/l", Data: map[string]string{"app": "Demo Store"}}); err != nil {
		t.Fatal(err)
	}
	m := mailer.Last()
	if m == nil || !strings.Contains(m.SubjectLine, "Demo Store") || !strings.Contains(m.TextBody, "https://x.test/l?token=") || !strings.Contains(m.HTMLBody, "Continue") {
		t.Fatalf("mail = %+v", m)
	}
	code := m.SubjectLine[len(m.SubjectLine)-6:]
	if _, err := b.CheckCode(ctx, SignIn, Email, "a@b.co", code); err != nil {
		t.Fatalf("cache store check: %v", err)
	}

	if _, err := b.Start(ctx, Request{Purpose: VerifyContact, Channel: WhatsApp, Address: "+94771234567"}); err != nil {
		t.Fatal(err)
	}
	if wa == nil || wa.Template != "auth_code" || len(wa.Params) != 1 || len(wa.Params[0]) != 6 || wa.To != "+94771234567" {
		t.Fatalf("whatsapp = %+v", wa)
	}

	if _, err := b.Start(ctx, Request{Purpose: SignIn, Channel: App, Address: "42"}); err != nil {
		t.Fatal(err)
	}
	if pushed == nil || len(pushed.Tokens) != 1 || pushed.Data["code"] == "" {
		t.Fatalf("push = %+v", pushed)
	}
	if _, err := b.Start(ctx, Request{Purpose: SignIn, Channel: App, Address: "99"}); !errors.Is(err, ErrNoDevices) {
		t.Fatalf("no devices: %v", err)
	}
}

func TestCacheCounterExpires(t *testing.T) {
	// cache.MemoryStore must keep a counter's window when it is incremented,
	// or the hourly send cap would never reset.
	ctx := context.Background()
	s := CacheStore(cache.NewMemoryStore())
	for i := 1; i <= 3; i++ {
		if n, _ := s.Hit(ctx, "k", 50*time.Millisecond); n != i {
			t.Fatalf("hit %d = %d", i, n)
		}
	}
	time.Sleep(80 * time.Millisecond)
	if n, _ := s.Hit(ctx, "k", time.Minute); n != 1 {
		t.Fatalf("after window = %d", n)
	}
}

func TestNewPanicsWithoutSecret(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("no panic")
		}
	}()
	New(Options{})
}

type pushFunc func(context.Context, *notification.PushMessage) error

func (f pushFunc) SendPush(ctx context.Context, m *notification.PushMessage) error { return f(ctx, m) }

type waFunc func(context.Context, *notification.WhatsAppMessage) error

func (f waFunc) SendWhatsApp(ctx context.Context, m *notification.WhatsAppMessage) error {
	return f(ctx, m)
}
