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

// ticketResolvedEvent is emitted after ResolveTicket stores a resolved ticket.
type ticketResolvedEvent struct {
	Ticket *Ticket
}
