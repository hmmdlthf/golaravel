package verify

import (
	"context"
	"errors"
	"fmt"
	"html"
	"math"
	"strings"
	"time"

	"github.com/golaravel/golaravel/pkg/mail"
	"github.com/golaravel/golaravel/pkg/notification"
)

// The senders below connect the broker to golaravel's mail driver and
// notification drivers. The provider (SMTP, an SMS gateway, the WhatsApp
// Business API, FCM) is whatever driver the app passes in; for development
// use notification.LogSMSDriver, LogWhatsAppDriver and LogPushDriver.

// MailSender emails the code and link.
type MailSender struct {
	Driver   mail.Driver
	From     string
	FromName string
	// Render builds the message; nil uses DefaultSubject / DefaultText /
	// DefaultHTML.
	Render func(d *Delivery) (subject, text, htmlBody string)
}

// Send emails d.
func (s MailSender) Send(_ context.Context, d *Delivery) error {
	if s.Driver == nil {
		return errors.New("verify: MailSender has no driver")
	}
	subject, text, body := DefaultSubject(d), DefaultText(d), DefaultHTML(d)
	if s.Render != nil {
		subject, text, body = s.Render(d)
	}
	msg := mail.NewMessage().To(d.Address).Subject(subject).Text(text)
	if body != "" {
		msg.HTML(body)
	}
	if s.From != "" {
		msg.From(s.From, s.FromName)
	}
	return s.Driver.Send(msg)
}

// SMSSender texts the code.
type SMSSender struct {
	Driver notification.SMSDriver
	From   string
	// Render builds the text; nil uses DefaultShortText.
	Render func(d *Delivery) string
}

// Send texts d.
func (s SMSSender) Send(ctx context.Context, d *Delivery) error {
	if s.Driver == nil {
		return errors.New("verify: SMSSender has no driver")
	}
	body := DefaultShortText(d)
	if s.Render != nil {
		body = s.Render(d)
	}
	return s.Driver.SendSMS(ctx, &notification.SMSMessage{To: d.Address, From: s.From, Body: body})
}

// WhatsAppSender sends the code on WhatsApp. Business-initiated WhatsApp
// messages need an approved template: set Template (an "authentication"
// template whose first variable is the code) and Language. Without a
// Template the text from Render / DefaultShortText is sent as the body, for
// gateways that allow free text.
type WhatsAppSender struct {
	Driver   notification.WhatsAppDriver
	From     string
	Template string
	Language string
	// Params builds the template variables; nil sends just the code.
	Params func(d *Delivery) []string
	Render func(d *Delivery) string
}

// Send messages d.
func (s WhatsAppSender) Send(ctx context.Context, d *Delivery) error {
	if s.Driver == nil {
		return errors.New("verify: WhatsAppSender has no driver")
	}
	msg := &notification.WhatsAppMessage{To: d.Address, From: s.From, Template: s.Template, Language: s.Language}
	if s.Template != "" {
		msg.Params = []string{d.Code}
		if s.Params != nil {
			msg.Params = s.Params(d)
		}
	}
	msg.Body = DefaultShortText(d)
	if s.Render != nil {
		msg.Body = s.Render(d)
	}
	return s.Driver.SendWhatsApp(ctx, msg)
}

// AppSender pushes the code to every app the subject has signed in to (the
// devices in Devices). Address is the subject.
type AppSender struct {
	Driver  notification.PushDriver
	Devices notification.DeviceStore
	// Render builds the title and body; nil uses DefaultSubject and
	// DefaultShortText.
	Render func(d *Delivery) (title, body string)
}

// ErrNoDevices is returned by AppSender when the subject has no registered
// device, so the caller can fall back to another channel.
var ErrNoDevices = errors.New("verify: no app installed for this account")

// Send pushes d.
func (s AppSender) Send(ctx context.Context, d *Delivery) error {
	if s.Driver == nil || s.Devices == nil {
		return errors.New("verify: AppSender needs a driver and a device store")
	}
	devices, err := s.Devices.Devices(ctx, d.Address)
	if err != nil {
		return err
	}
	if len(devices) == 0 {
		return ErrNoDevices
	}
	tokens := make([]string, 0, len(devices))
	for _, dev := range devices {
		tokens = append(tokens, dev.Token)
	}
	title, body := DefaultSubject(d), DefaultShortText(d)
	if s.Render != nil {
		title, body = s.Render(d)
	}
	return s.Driver.SendPush(ctx, &notification.PushMessage{
		Tokens: tokens, Title: title, Body: body,
		Data: map[string]any{"type": "verification_code", "purpose": string(d.Purpose), "code": d.Code},
	})
}

func appName(d *Delivery) string {
	if n := strings.TrimSpace(d.Data["app"]); n != "" {
		return n
	}
	return "your account"
}

func minutesLeft(d *Delivery) int {
	m := int(math.Ceil(time.Until(d.ExpiresAt).Minutes()))
	if m < 1 {
		m = 1
	}
	return m
}

// DefaultSubject is the email subject / push title for d.
func DefaultSubject(d *Delivery) string {
	app := appName(d)
	switch d.Purpose {
	case SignIn:
		return fmt.Sprintf("Your sign-in code for %s: %s", app, d.Code)
	case ResetPassword:
		return fmt.Sprintf("Reset your %s password", app)
	case ChangeContact:
		return fmt.Sprintf("Confirm your new address for %s", app)
	default:
		return fmt.Sprintf("Your verification code for %s: %s", app, d.Code)
	}
}

func purposeLine(d *Delivery) string {
	switch d.Purpose {
	case SignIn:
		return "to sign in"
	case ResetPassword:
		return "to reset your password"
	case ChangeContact:
		return "to confirm this new address"
	default:
		return "to verify this address"
	}
}

// DefaultShortText is the SMS / WhatsApp / push text for d.
func DefaultShortText(d *Delivery) string {
	return fmt.Sprintf("%s is your %s code %s. It expires in %d minutes. Don't share it with anyone.",
		d.Code, appName(d), purposeLine(d), minutesLeft(d))
}

// DefaultText is the plain-text email body for d.
func DefaultText(d *Delivery) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "Your code %s is: %s\n\n", purposeLine(d), d.Code)
	fmt.Fprintf(&sb, "It expires in %d minutes.\n", minutesLeft(d))
	if d.Link != "" {
		fmt.Fprintf(&sb, "\nOr open this link:\n%s\n", d.Link)
	}
	sb.WriteString("\nIf you didn't ask for this, you can ignore this email.\n")
	return sb.String()
}

// DefaultHTML is the HTML email body for d.
func DefaultHTML(d *Delivery) string {
	var sb strings.Builder
	sb.WriteString(`<div style="font-family:system-ui,-apple-system,Segoe UI,Roboto,sans-serif;max-width:480px;margin:0 auto;padding:24px;color:#111">`)
	fmt.Fprintf(&sb, `<p style="margin:0 0 12px">Your code %s:</p>`, html.EscapeString(purposeLine(d)))
	fmt.Fprintf(&sb, `<p style="font-size:32px;letter-spacing:8px;font-weight:700;margin:0 0 12px">%s</p>`, html.EscapeString(d.Code))
	fmt.Fprintf(&sb, `<p style="margin:0 0 20px;color:#555">It expires in %d minutes.</p>`, minutesLeft(d))
	if d.Link != "" {
		fmt.Fprintf(&sb, `<p style="margin:0 0 20px"><a href="%s" style="display:inline-block;background:#111;color:#fff;padding:12px 20px;border-radius:8px;text-decoration:none">Continue</a></p>`, html.EscapeString(d.Link))
	}
	sb.WriteString(`<p style="margin:0;color:#777;font-size:13px">If you didn't ask for this, you can ignore this email.</p></div>`)
	return sb.String()
}
