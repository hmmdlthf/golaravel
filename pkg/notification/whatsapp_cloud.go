package notification

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// WhatsAppCloudDriver sends through Meta's WhatsApp Cloud API. A business may
// only write first with a template Meta approved (WhatsAppMessage.Template
// and Params); Body alone reaches people who wrote within the last 24 hours.
type WhatsAppCloudDriver struct {
	phoneID, token string

	// Endpoint is the Graph API with its version.
	Endpoint string
	// Language is used when the template doesn't exist in the message's own
	// language (default "en").
	Language string
	Client   *http.Client
}

// NewWhatsAppCloudDriver sends from the number with Meta's phoneNumberID. Use
// a system user's token: the one of the setup page stops after a day.
func NewWhatsAppCloudDriver(phoneNumberID, token string) *WhatsAppCloudDriver {
	return &WhatsAppCloudDriver{phoneID: phoneNumberID, token: token, Endpoint: "https://graph.facebook.com/v26.0",
		Language: "en", Client: &http.Client{Timeout: 20 * time.Second}}
}

// WhatsAppError is Meta's answer to a message it didn't take.
type WhatsAppError struct {
	Status, Code     int
	Message, Details string
}

func (e *WhatsAppError) Error() string {
	return fmt.Sprintf("whatsapp: %s (status %d, code %d)", cmp.Or(e.Details, e.Message, "the message was refused"), e.Status, e.Code)
}

// Permanent reports that the same message will be refused again. Too many
// messages and trouble at Meta pass.
func (e *WhatsAppError) Permanent() bool {
	switch e.Code {
	case 4, 80007, 130429, 131048, 131056, 133016: // limits
		return false
	}
	return e.Status >= 400 && e.Status < 500 && e.Status != http.StatusTooManyRequests
}

// noTemplate is Meta's code for a template that doesn't exist in a language.
const noTemplate = 132001

// SendWhatsApp sends msg. Its From is not used: the number is the driver's.
func (d *WhatsAppCloudDriver) SendWhatsApp(ctx context.Context, msg *WhatsAppMessage) error {
	language := cmp.Or(msg.Language, d.Language, "en")
	err := d.send(ctx, msg, language)
	var refused *WhatsAppError
	if msg.Template != "" && errors.As(err, &refused) && refused.Code == noTemplate && language != cmp.Or(d.Language, "en") {
		return d.send(ctx, msg, cmp.Or(d.Language, "en"))
	}
	return err
}

func (d *WhatsAppCloudDriver) send(ctx context.Context, msg *WhatsAppMessage, language string) error {
	to := strings.Map(func(r rune) rune {
		if r < '0' || r > '9' {
			return -1
		}
		return r
	}, msg.To)
	if to == "" {
		return &WhatsAppError{Status: http.StatusBadRequest, Message: "no phone number"}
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
	raw, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.Endpoint+"/"+d.phoneID+"/messages", bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+d.token)
	req.Header.Set("Content-Type", "application/json")
	res, err := d.Client.Do(req)
	if err != nil {
		return fmt.Errorf("whatsapp: %w", err)
	}
	defer func() { _ = res.Body.Close() }()
	answer, _ := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	if res.StatusCode < 300 {
		return nil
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
	return &WhatsAppError{Status: res.StatusCode, Code: e.Error.Code, Message: e.Error.Message, Details: e.Error.Data.Details}
}
