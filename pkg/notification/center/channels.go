package center

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"html"
	"net/textproto"
	"strings"

	"github.com/hmmdlthf/golaravel/pkg/mail"
	"github.com/hmmdlthf/golaravel/pkg/notification"
	"github.com/hmmdlthf/golaravel/pkg/translation"
)

// Keys of the channels here.
const (
	EmailKey    = notification.ChannelMail
	WhatsAppKey = notification.ChannelWhatsApp
	SMSKey      = notification.ChannelSMS
	PushKey     = notification.ChannelPush
)

// ChannelInfo is how people see a channel.
type ChannelInfo struct {
	Key, Label string
	// Paid channels cost money for every message: a person can switch them
	// off for themselves, but only the owner or the app switches them on.
	Paid bool
}

// Channel sends messages outside the app.
type Channel interface {
	Info() ChannelInfo
	// Address is where the person is reached ("": they can't be).
	Address(ctx context.Context, to To, p Person) string
	// Send sends m to m.Address. It is tried again after an error, unless
	// that is Permanent.
	Send(ctx context.Context, m Message) error
}

// Message is what one person is told on one channel, in their language.
type Message struct {
	ID, Type, Level string
	To              To
	Person          Person
	Address         string
	Title, Body     string
	// Greeting is an email's first line (Options.Greeting).
	Greeting string
	// Details is what somebody wrote, as they wrote it.
	Details string
	// Action is the button's text, URL the full address it opens ("": none).
	Action, URL string
	Sender      Sender
}

// Text is everything after the title, as plain text.
func (m Message) Text() string {
	var parts []string
	if m.Body != "" {
		parts = append(parts, m.Body)
	}
	if m.Details != "" {
		parts = append(parts, "> "+strings.ReplaceAll(strings.TrimSpace(m.Details), "\n", "\n> "))
	}
	if m.URL != "" {
		parts = append(parts, m.Action+":\n"+m.URL)
	}
	return strings.Join(parts, "\n\n")
}

type permanent struct{ error }

func (p permanent) Unwrap() error { return p.error }

// Permanent is an error of Send that trying again can't put right.
func Permanent(err error) error {
	if err == nil {
		return nil
	}
	return permanent{err}
}

// Func is a channel made of functions, for anything else an app sends with.
type Func struct {
	ChannelInfo
	Reach   func(ctx context.Context, to To, p Person) string
	Deliver func(ctx context.Context, m Message) error
	// Has reports whether an owner has the channel at all (nil: everybody).
	Has func(ctx context.Context, audience, owner string) bool
}

func (f Func) Info() ChannelInfo { return f.ChannelInfo }
func (f Func) Address(ctx context.Context, to To, p Person) string {
	return f.Reach(ctx, to, p)
}
func (f Func) Send(ctx context.Context, m Message) error { return f.Deliver(ctx, m) }

// Ready implements Limited.
func (f Func) Ready(ctx context.Context, audience, owner string) bool {
	return f.Has == nil || f.Has(ctx, audience, owner)
}

// Limited is a Channel that not every owner has, such as WhatsApp from a
// number of their own. Without it nothing is sent there, nor offered.
type Limited interface {
	Ready(ctx context.Context, audience, owner string) bool
}

// Ready reports whether an owner has a channel.
func (c *Center) Ready(ctx context.Context, audience, owner, channel string) bool {
	ch := c.channel(channel)
	if ch == nil {
		return channel == InApp
	}
	l, ok := ch.(Limited)
	return !ok || l.Ready(ctx, audience, owner)
}

func byPhone(_ context.Context, _ To, p Person) string { return strings.TrimSpace(p.Phone) }

// Email sends emails with d, from the address from. With pkg/mailboxes as the
// driver they go out from Sender.Mailbox's own account.
func Email(d mail.Driver, from string) Channel {
	return Func{ChannelInfo: ChannelInfo{Key: EmailKey, Label: "Email"},
		Reach: func(_ context.Context, _ To, p Person) string { return strings.TrimSpace(p.Email) },
		Deliver: func(_ context.Context, m Message) error {
			msg := mail.NewMessage().For(m.Sender.Mailbox).From(from, m.Sender.Name).To(m.Address).
				Subject(oneLine(m.Title)).Text(greeted(m) + m.Text() + "\n").HTML(emailHTML(m))
			err := d.Send(msg)
			var smtp *mail.SMTPError
			if errors.As(err, &smtp) && !mail.NotAccepted(err) {
				// a server that says "not now" (4xx) is asked again; otherwise the
				// address is refused, or the server may have the message
				var answer *textproto.Error
				if !errors.As(err, &answer) || answer.Code >= 500 {
					return Permanent(err)
				}
			}
			return err
		}}
}

func greeted(m Message) string {
	if m.Greeting == "" {
		return ""
	}
	return m.Greeting + "\n\n"
}

func emailHTML(m Message) string {
	lines := func(s string) string { return strings.ReplaceAll(html.EscapeString(s), "\n", "<br>") }
	dir := "ltr"
	if translation.IsRTL(cmp.Or(m.Person.Locale, "en")) {
		dir = "rtl"
	}
	var b strings.Builder
	fmt.Fprintf(&b, `<div dir="%s" lang="%s" style="font-family:Arial,sans-serif;font-size:15px;line-height:1.5;color:#111827;max-width:560px">`,
		dir, html.EscapeString(cmp.Or(m.Person.Locale, "en")))
	fmt.Fprintf(&b, `<h2 style="font-size:18px;margin:0 0 12px">%s</h2>`, html.EscapeString(m.Title))
	if m.Greeting != "" {
		fmt.Fprintf(&b, `<p style="margin:0 0 12px">%s</p>`, html.EscapeString(m.Greeting))
	}
	if m.Body != "" {
		fmt.Fprintf(&b, `<p style="margin:0 0 12px">%s</p>`, lines(m.Body))
	}
	if m.Details != "" {
		fmt.Fprintf(&b, `<blockquote dir="auto" style="margin:0 0 12px;padding:8px 12px;background:#f3f4f6">%s</blockquote>`, lines(strings.TrimSpace(m.Details)))
	}
	if m.URL != "" {
		fmt.Fprintf(&b, `<p style="margin:16px 0"><a href="%s" style="background:#111827;color:#ffffff;padding:10px 16px;text-decoration:none;border-radius:6px">%s</a></p>`,
			html.EscapeString(m.URL), html.EscapeString(m.Action))
	}
	b.WriteString(`</div>`)
	return b.String()
}

// WhatsApp sends WhatsApp messages with d. WhatsApp only lets a business
// write first with a template it approved: template is the name of one with
// three variables, the title, the text and the link. Empty: free text, for
// gateways that allow it.
func WhatsApp(d notification.WhatsAppDriver, template string) Channel {
	return Func{ChannelInfo: ChannelInfo{Key: WhatsAppKey, Label: "WhatsApp", Paid: true}, Reach: byPhone,
		Deliver: func(ctx context.Context, m Message) error {
			out := &notification.WhatsAppMessage{To: m.Address, Language: cmp.Or(m.Person.Locale, "en"), Body: "*" + oneLine(m.Title) + "*\n\n" + m.Text()}
			if template != "" {
				out.Template = template
				// a variable can't be empty or have line breaks
				out.Params = []string{oneLine(m.Title), cut(cmp.Or(oneLine(m.Body+" "+m.Details), "-"), 700), cmp.Or(m.URL, "-")}
			}
			return lasting(d.SendWhatsApp(ctx, out))
		}}
}

// SMS sends text messages with d: the title and the link.
func SMS(d notification.SMSDriver) Channel {
	return Func{ChannelInfo: ChannelInfo{Key: SMSKey, Label: "SMS", Paid: true}, Reach: byPhone,
		Deliver: func(ctx context.Context, m Message) error {
			return lasting(d.SendSMS(ctx, &notification.SMSMessage{To: m.Address, Body: strings.TrimSpace(oneLine(m.Title) + "\n" + m.URL)}))
		}}
}

// Subject is the account a person's devices are kept under in a
// notification.DeviceStore.
func Subject(to To, person string) string { return to.Audience + "|" + to.Owner + "|" + person }

// Push sends to the apps a person is signed in on (Subject).
func Push(d notification.PushDriver, devices notification.DeviceStore) Channel {
	return Func{ChannelInfo: ChannelInfo{Key: PushKey, Label: "Push"},
		Reach: func(ctx context.Context, to To, p Person) string {
			s := Subject(to, p.ID)
			if list, err := devices.Devices(ctx, s); err == nil && len(list) == 0 {
				return ""
			}
			return s
		},
		Deliver: func(ctx context.Context, m Message) error {
			list, err := devices.Devices(ctx, m.Address)
			if err != nil || len(list) == 0 {
				return err
			}
			tokens := make([]string, len(list))
			for i, x := range list {
				tokens[i] = x.Token
			}
			return lasting(d.SendPush(ctx, &notification.PushMessage{Tokens: tokens, Title: m.Title, Body: cmp.Or(m.Body, m.Details),
				Data: map[string]any{"id": m.ID, "type": m.Type, "url": m.URL}, ClickAction: m.URL}))
		}}
}

// lasting makes errors that a driver calls permanent Permanent.
func lasting(err error) error {
	var p interface{ Permanent() bool }
	if errors.As(err, &p) && p.Permanent() {
		return Permanent(err)
	}
	return err
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func cut(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return strings.TrimSpace(string(r[:n-1])) + "…"
}
