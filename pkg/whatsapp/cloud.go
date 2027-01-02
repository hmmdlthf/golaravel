package whatsapp

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/notification"
)

// Cloud is Meta's WhatsApp Cloud API, for one phone number. A business may
// only write first with a template Meta approved (WhatsAppMessage.Template
// and Params); Body alone reaches people who wrote within the last 24 hours.
type Cloud struct {
	// PhoneID is Meta's id of the phone number, AccountID that of the WhatsApp
	// Business Account (only for templates). Token is best a system user's:
	// others stop after hours or months.
	PhoneID, AccountID, Token string

	// Endpoint is the Graph API with its version.
	Endpoint string
	// Language is used when the template doesn't exist in the message's own
	// language (default "en").
	Language string
	Client   *http.Client
}

// Endpoint is the Graph API used when Cloud.Endpoint is empty.
const Endpoint = "https://graph.facebook.com/v26.0"

// codes are Meta's codes of languages that differ from the plain ones.
var codes = map[string]string{"si": "si_LK"}

func languageCode(locale string) string { return cmp.Or(codes[locale], locale, "en") }

// Error is Meta's answer to a request it refused.
type Error struct {
	Status, Code     int
	Message, Details string
}

func (e *Error) Error() string {
	return fmt.Sprintf("whatsapp: %s (status %d, code %d)", cmp.Or(e.Details, e.Message, "the message was refused"), e.Status, e.Code)
}

// Permanent reports that the same message will be refused again. Too many
// messages and trouble at Meta pass.
func (e *Error) Permanent() bool {
	switch e.Code {
	case 4, 80007, 130429, 131048, 131056, 133016: // limits
		return false
	}
	return e.Status >= 400 && e.Status < 500 && e.Status != http.StatusTooManyRequests
}

// Meta's codes that need the owner to do something about the account: the
// token, its permissions, the number or the template.
func (e *Error) account() bool {
	switch e.Code {
	case 0, 3, 10, 190, 131005, 131031, 132015, 132016, 133010:
		return e.Code != 0 || e.Status == http.StatusUnauthorized
	}
	return e.Code >= 200 && e.Code <= 299 || e.Status == http.StatusUnauthorized
}

// noTemplate is Meta's code for a template that doesn't exist in a language,
// or isn't approved.
const noTemplate = 132001

// SendWhatsApp implements notification.WhatsAppDriver. The message's From is
// not used: the number is PhoneID's.
func (d *Cloud) SendWhatsApp(ctx context.Context, msg *notification.WhatsAppMessage) error {
	language, other := languageCode(cmp.Or(msg.Language, d.Language)), languageCode(d.Language)
	err := d.send(ctx, msg, language)
	var refused *Error
	if msg.Template != "" && errors.As(err, &refused) && refused.Code == noTemplate && language != other {
		return d.send(ctx, msg, other)
	}
	return err
}

func digits(s string) string {
	return strings.Map(func(r rune) rune {
		if r < '0' || r > '9' {
			return -1
		}
		return r
	}, s)
}

func (d *Cloud) send(ctx context.Context, msg *notification.WhatsAppMessage, language string) error {
	to := digits(msg.To)
	if to == "" {
		return &Error{Status: http.StatusBadRequest, Message: "no phone number"}
	}
	body := map[string]any{"messaging_product": "whatsapp", "recipient_type": "individual", "to": to}
	if msg.Template == "" {
		body["type"], body["text"] = "text", map[string]any{"body": msg.Body}
	} else {
		template := map[string]any{"name": msg.Template, "language": map[string]string{"code": language}}
		if len(msg.Params) > 0 {
			params := make([]map[string]string, len(msg.Params))
			for i, p := range msg.Params {
				params[i] = map[string]string{"type": "text", "text": p}
			}
			template["components"] = []any{map[string]any{"type": "body", "parameters": params}}
		}
		body["type"], body["template"] = "template", template
	}
	return d.call(ctx, http.MethodPost, d.PhoneID+"/messages", nil, body, nil)
}

// Number is the phone number messages come from.
type Number struct {
	Phone string `json:"display_phone_number"`
	Name  string `json:"verified_name"`
}

// Number reads the phone number, which also shows that the token works.
func (d *Cloud) Number(ctx context.Context) (Number, error) {
	var n Number
	return n, d.call(ctx, http.MethodGet, d.PhoneID, url.Values{"fields": {"display_phone_number,verified_name"}}, nil, &n)
}

// has reports whether the number belongs to the account.
func (d *Cloud) has(ctx context.Context) (bool, error) {
	var out struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := d.call(ctx, http.MethodGet, d.AccountID+"/phone_numbers", url.Values{"limit": {"100"}}, nil, &out); err != nil {
		return false, err
	}
	for _, x := range out.Data {
		if x.ID == d.PhoneID {
			return true, nil
		}
	}
	return false, nil
}

// templates are the states of a template by language code, such as
// "APPROVED".
func (d *Cloud) templates(ctx context.Context, name string) (map[string]string, error) {
	var out struct {
		Data []struct {
			Name     string `json:"name"`
			Language string `json:"language"`
			Status   string `json:"status"`
		} `json:"data"`
	}
	if err := d.call(ctx, http.MethodGet, d.AccountID+"/message_templates", url.Values{"name": {name}, "limit": {"100"}}, nil, &out); err != nil {
		return nil, err
	}
	m := map[string]string{}
	for _, t := range out.Data {
		if t.Name == name { // Meta also finds longer names
			m[t.Language] = strings.ToUpper(t.Status)
		}
	}
	return m, nil
}

// Prepare hands in the template in the languages Meta doesn't have yet, and
// returns the state of each of the template's languages.
func (d *Cloud) Prepare(ctx context.Context, t Template) (map[string]State, error) {
	have, err := d.templates(ctx, t.Name)
	if err != nil {
		return nil, err
	}
	out := map[string]State{}
	for locale, text := range t.Texts {
		code := languageCode(locale)
		status, ok := have[code]
		if !ok {
			var made struct {
				Status string `json:"status"`
			}
			if err := d.call(ctx, http.MethodPost, d.AccountID+"/message_templates", nil, map[string]any{
				"name": t.Name, "language": code, "category": "UTILITY", "parameter_format": "positional",
				"components": []any{map[string]any{"type": "BODY", "text": text, "example": map[string]any{"body_text": [][]string{t.Example}}}},
			}, &made); err != nil {
				return out, err
			}
			status = strings.ToUpper(made.Status)
		}
		switch status {
		case "APPROVED":
			out[locale] = Approved
		case "REJECTED", "DISABLED", "PAUSED":
			out[locale] = Refused
		default:
			out[locale] = Waiting
		}
	}
	return out, nil
}

func (d *Cloud) call(ctx context.Context, method, path string, query url.Values, body, into any) error {
	var in io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return err
		}
		in = bytes.NewReader(raw)
	}
	to := cmp.Or(d.Endpoint, Endpoint) + "/" + path
	if len(query) > 0 {
		to += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, to, in)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+d.Token)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	client := d.Client
	if client == nil {
		client = &http.Client{Timeout: 20 * time.Second}
	}
	res, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("whatsapp: %w", err)
	}
	defer func() { _ = res.Body.Close() }()
	answer, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if res.StatusCode < 300 {
		if into == nil {
			return nil
		}
		if err != nil {
			return fmt.Errorf("whatsapp: %w", err)
		}
		return json.Unmarshal(answer, into)
	}
	var e struct {
		Error struct {
			Message string `json:"message"`
			Code    int    `json:"code"`
			Data    struct {
				Details string `json:"details"`
			} `json:"error_data"`
		} `json:"error"`
	}
	_ = json.Unmarshal(answer, &e)
	return &Error{Status: res.StatusCode, Code: e.Error.Code, Message: e.Error.Message, Details: e.Error.Data.Details}
}
