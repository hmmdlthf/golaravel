// Package whatsapptest is a stand-in for Meta's WhatsApp Cloud API, for
// tests.
package whatsapptest

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
)

// The details Meta accepts.
const (
	PhoneID   = "1001"
	AccountID = "2002"
	Token     = "good-token"
)

// Sent is a template message that arrived.
type Sent struct {
	To, Template, Language string
	Params                 []string
}

// Meta is the stand-in.
type Meta struct {
	*httptest.Server
	mu        sync.Mutex
	token     string
	templates map[string]string // by language
	sent      []Sent
}

// New starts it. Templates wait for approval until Approve.
func New() *Meta {
	m := &Meta{token: Token, templates: map[string]string{}}
	m.Server = httptest.NewServer(http.HandlerFunc(m.serve))
	return m
}

// Approve approves the templates that were handed in.
func (m *Meta) Approve() {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k := range m.templates {
		m.templates[k] = "APPROVED"
	}
}

// Revoke makes the token stop working, or a new one work.
func (m *Meta) Revoke(now string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.token = now
}

// Sent are the messages that arrived.
func (m *Meta) Sent() []Sent {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]Sent(nil), m.sent...)
}

func (m *Meta) serve(w http.ResponseWriter, r *http.Request) {
	m.mu.Lock()
	defer m.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	refuse := func(status, code int, message string) {
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": code, "message": message}})
	}
	answer := func(v any) { _ = json.NewEncoder(w).Encode(v) }
	if r.Header.Get("Authorization") != "Bearer "+m.token {
		refuse(http.StatusUnauthorized, 190, "Invalid OAuth access token")
		return
	}
	switch r.Method + " " + strings.Trim(r.URL.Path, "/") {
	case "GET " + PhoneID:
		answer(map[string]any{"id": PhoneID, "display_phone_number": "+94 77 123 4567", "verified_name": "Kade"})
	case "GET " + AccountID + "/phone_numbers":
		answer(map[string]any{"data": []any{map[string]any{"id": PhoneID}}})
	case "GET " + AccountID + "/message_templates":
		data := []any{map[string]any{"name": r.URL.Query().Get("name") + "_old", "language": "en", "status": "APPROVED"}}
		for lang, status := range m.templates {
			data = append(data, map[string]any{"name": r.URL.Query().Get("name"), "language": lang, "status": status})
		}
		answer(map[string]any{"data": data})
	case "POST " + AccountID + "/message_templates":
		var in struct {
			Language   string `json:"language"`
			Components []struct {
				Text string `json:"text"`
			} `json:"components"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		if len(in.Components) == 0 || strings.HasPrefix(in.Components[0].Text, "{{") || strings.HasSuffix(in.Components[0].Text, "}}") {
			refuse(http.StatusBadRequest, 2388299, "Leading or trailing parameters not allowed")
			return
		}
		m.templates[in.Language] = "PENDING"
		answer(map[string]any{"id": "1", "status": "PENDING"})
	case "POST " + PhoneID + "/messages":
		var in struct {
			To       string `json:"to"`
			Template struct {
				Name     string `json:"name"`
				Language struct {
					Code string `json:"code"`
				} `json:"language"`
				Components []struct {
					Parameters []struct {
						Text string `json:"text"`
					} `json:"parameters"`
				} `json:"components"`
			} `json:"template"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		if m.templates[in.Template.Language.Code] != "APPROVED" {
			refuse(http.StatusNotFound, 132001, "Template does not exist")
			return
		}
		s := Sent{To: in.To, Template: in.Template.Name, Language: in.Template.Language.Code}
		for _, c := range in.Template.Components {
			for _, p := range c.Parameters {
				s.Params = append(s.Params, p.Text)
			}
		}
		m.sent = append(m.sent, s)
		answer(map[string]any{"messages": []any{map[string]any{"id": "wamid.1"}}})
	default:
		refuse(http.StatusBadRequest, 100, "Object does not exist")
	}
}
