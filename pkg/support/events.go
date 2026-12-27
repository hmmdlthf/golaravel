package support

import (
	"time"
)

// TicketCreatedEvent is emitted when a new support or feature request ticket is opened.
type TicketCreatedEvent struct {
	Ticket    *Ticket   `json:"ticket"`
	Timestamp time.Time `json:"timestamp"`
}

// TicketEscalatedEvent is emitted when a ticket transitions from AI mode to live human support.
type TicketEscalatedEvent struct {
	Ticket      *Ticket   `json:"ticket"`
	Reason      string    `json:"reason"`
	TargetPanel string    `json:"target_panel,omitempty"`
	Timestamp   time.Time `json:"timestamp"`
}

// FeatureRequestLoggedEvent is emitted when an AI or voice feature request is processed.
type FeatureRequestLoggedEvent struct {
	Ticket            *Ticket   `json:"ticket"`
	OriginalLanguage  string    `json:"original_language"`
	OriginalText      string    `json:"original_text"`
	TranslatedEnglish string    `json:"translated_english"`
	Feasibility       string    `json:"feasibility"`
	Timestamp         time.Time `json:"timestamp"`
}

// MessageAddedEvent is emitted after a message is stored on a ticket.
type MessageAddedEvent struct {
	Ticket    *Ticket         `json:"ticket"`
	Message   *SupportMessage `json:"message"`
	Timestamp time.Time       `json:"timestamp"`
}

// IntakeRecordedEvent is emitted after a bug report or feature request intake is stored.
type IntakeRecordedEvent struct {
	Ticket    *Ticket   `json:"ticket"`
	Intake    *Intake   `json:"intake"`
	Timestamp time.Time `json:"timestamp"`
}

// IntakeRefusedEvent is emitted after the assistant refuses a request that
// breaks the request rules and the refusal is stored as an intake.
type IntakeRefusedEvent struct {
	Ticket    *Ticket   `json:"ticket"`
	Intake    *Intake   `json:"intake"`
	Timestamp time.Time `json:"timestamp"`
}

// ticketResolvedEvent is emitted after ResolveTicket stores a resolved ticket.
type ticketResolvedEvent struct {
	Ticket *Ticket
}

// ErrorEvent is emitted when something fails that the user only sees as a
// notice or a server_error: a provider call, the token budget, the speech
// service, the store during a tool call, or an HTTP handler. Op is
// "provider", "budget", "speech", "store", "tool" or "http". TicketID is empty when
// the failure concerns no single ticket. Err never contains a provider or
// speech key. Log it; it is never sent to browsers.
type ErrorEvent struct {
	TicketID string
	Op       string
	Err      error
}

// ticketModeEvent is emitted when a person takes a visitor's conversation
// over from the assistant.
type ticketModeEvent struct {
	Ticket *Ticket
}

// ticketReopenedEvent is emitted when a resolved or closed ticket goes back
// to AI mode because the user wrote again.
type ticketReopenedEvent struct {
	Ticket *Ticket
}
