package support

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/hmmdlthf/golaravel/pkg/ai"
	"github.com/hmmdlthf/golaravel/pkg/storage"
)

var (
	defaultServiceLock     sync.RWMutex
	defaultServiceInstance *Service
)

// GetDefaultService returns the global support concierge service instance.
func GetDefaultService() *Service {
	defaultServiceLock.Lock()
	defer defaultServiceLock.Unlock()
	if defaultServiceInstance == nil {
		defaultServiceInstance = NewService(GetDefaultStore(), GetDefaultKnowledgeBase())
	}
	return defaultServiceInstance
}

// SetDefaultService configures the global support concierge service instance.
func SetDefaultService(svc *Service) {
	defaultServiceLock.Lock()
	defer defaultServiceLock.Unlock()
	defaultServiceInstance = svc
}

// VoiceFeatureRequest encapsulates an inbound audio request in any language.
type VoiceFeatureRequest struct {
	TicketID        string
	AudioBytes      []byte
	MimeType        string
	DurationSeconds float64
	Language        string // e.g. "si", "ta", "ar", "en", "es", "de"
	UserKey         string
	UserName        string
	UserEmail       string
	TenantID        string
	PanelID         string
}

// Service provides high-level support assistance, live agent escalation, and voice feature requests.
type Service struct {
	store           Store
	knowledgeBase   *KnowledgeBase
	speechProcessor SpeechProcessor
	eventDispatcher func(event any)

	mu           sync.RWMutex
	listeners    []func(event any)
	aiProvider   ai.Provider
	budget       ai.Budget
	disk         storage.Driver
	about        string
	appName      string
	appVersion   string
	instructions func(ctx context.Context, t *Ticket) string
	boundaries   func(ctx context.Context, t *Ticket) string
	userRequests func(ctx context.Context, id Identity) ([]UserRequest, error)
	parent       func(ctx context.Context, t *Ticket) string
	defaultPanel string
	guide        Guide

	ticketLocks sync.Map // ticket ID -> *sync.Mutex
}

// NewService creates a support service instance.
func NewService(store Store, kb ...*KnowledgeBase) *Service {
	if store == nil {
		store = GetDefaultStore()
	}
	var k *KnowledgeBase
	if len(kb) > 0 && kb[0] != nil {
		k = kb[0]
	} else {
		k = GetDefaultKnowledgeBase()
	}

	return &Service{
		store:           store,
		knowledgeBase:   k,
		speechProcessor: NewDefaultSpeechProcessor(),
	}
}

// SetSpeechProcessor overrides the speech transcription and translation processor.
func (s *Service) SetSpeechProcessor(sp SpeechProcessor) {
	s.mu.Lock()
	s.speechProcessor = sp
	s.mu.Unlock()
}

// SetEventDispatcher sets the callback to emit framework events or notifications.
func (s *Service) SetEventDispatcher(dispatcher func(event any)) {
	s.mu.Lock()
	s.eventDispatcher = dispatcher
	s.mu.Unlock()
}

// SetProvider sets the AI provider; when unset, ai.Default() is used.
func (s *Service) SetProvider(p ai.Provider) { s.mu.Lock(); s.aiProvider = p; s.mu.Unlock() }

// SetBudget sets the token budget checked before and charged after each AI call.
func (s *Service) SetBudget(b ai.Budget) { s.mu.Lock(); s.budget = b; s.mu.Unlock() }

// SetDisk sets the storage driver used for voice recordings.
func (s *Service) SetDisk(d storage.Driver) { s.mu.Lock(); s.disk = d; s.mu.Unlock() }

// SetAbout sets free text describing the product, given to the assistant.
func (s *Service) SetAbout(text string) { s.mu.Lock(); s.about = text; s.mu.Unlock() }

// SetApp sets the application name and version recorded on intakes.
func (s *Service) SetApp(name, version string) {
	s.mu.Lock()
	s.appName, s.appVersion = name, version
	s.mu.Unlock()
}

// SetInstructions sets a hook returning extra assistant instructions for a ticket.
func (s *Service) SetInstructions(fn func(ctx context.Context, t *Ticket) string) {
	s.mu.Lock()
	s.instructions = fn
	s.mu.Unlock()
}

// SetBoundaries sets a hook returning the request rules for a ticket: what
// the assistant must refuse to record. When it returns text, the rules join
// the system prompt and the assistant gets the refuse_request tool. Without
// the hook, or when it returns nothing, the chat is unchanged.
func (s *Service) SetBoundaries(fn func(ctx context.Context, t *Ticket) string) {
	s.mu.Lock()
	s.boundaries = fn
	s.mu.Unlock()
}

// PostNotice stores a system message on a ticket from outside a turn, for
// status updates. It waits for any turn running on the ticket. A non-empty
// key makes the call idempotent: the message ID derives from the key, and a
// message already stored with that ID is returned as is. The ticket's mode
// and status do not change.
//
// Never call it from an OnEvent listener for the ticket the event is about:
// chat events fire inside the turn, which holds the ticket's lock, and the
// lock is not re-entrant, so the call would wait for the turn forever. The
// request queue calls it from its worker.
func (s *Service) PostNotice(ctx context.Context, ticketID, text, key string) (*SupportMessage, error) {
	unlock := s.lockTicket(ticketID)
	defer unlock()

	t, err := s.store.GetTicket(ctx, ticketID)
	if err != nil {
		return nil, err
	}
	m := &SupportMessage{
		TicketID:         t.ID,
		SenderType:       "system",
		SenderName:       "Support System",
		SenderRole:       "system",
		Content:          text,
		OriginalLanguage: ticketLang(t),
	}
	if key != "" {
		sum := sha256.Sum256([]byte(key))
		m.ID = "MSG-" + hex.EncodeToString(sum[:])[:32]
		for i := range t.Messages {
			if t.Messages[i].ID == m.ID {
				existing := t.Messages[i]
				return &existing, nil
			}
		}
	}
	if err := s.addMessage(ctx, t, m); err != nil {
		return nil, fmt.Errorf("failed storing notice: %w", err)
	}
	return m, nil
}

// SetParent sets a hook returning the panel a ticket is handed off to.
func (s *Service) SetParent(fn func(ctx context.Context, t *Ticket) string) {
	s.mu.Lock()
	s.parent = fn
	s.mu.Unlock()
}

// SetDefaultPanel sets the hand-off panel used when no parent hook answers.
func (s *Service) SetDefaultPanel(panel string) { s.mu.Lock(); s.defaultPanel = panel; s.mu.Unlock() }

// DefaultPanel returns the hand-off panel used when no parent hook answers.
func (s *Service) DefaultPanel() string {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.defaultPanel == "" {
		return DefaultTargetPanel
	}
	return s.defaultPanel
}

// OnEvent adds a listener that receives every event. SetEventDispatcher keeps working.
func (s *Service) OnEvent(fn func(event any)) {
	if fn == nil {
		return
	}
	s.mu.Lock()
	s.listeners = append(s.listeners, fn)
	s.mu.Unlock()
}

// provider returns the provider set on the service, else ai.Default(), else nil.
func (s *Service) provider() ai.Provider {
	s.mu.RLock()
	p := s.aiProvider
	s.mu.RUnlock()
	if p != nil {
		return p
	}
	return ai.Default()
}

// addMessage stores a message on a ticket and dispatches a MessageAddedEvent.
func (s *Service) addMessage(ctx context.Context, t *Ticket, m *SupportMessage) error {
	if m.ID == "" {
		m.ID = GenerateMessageID()
	}
	if m.CreatedAt.IsZero() {
		m.CreatedAt = time.Now()
	}
	if m.TicketID == "" {
		m.TicketID = t.ID
	}
	if err := s.store.AddMessage(ctx, t.ID, m); err != nil {
		return err
	}
	s.dispatch(&MessageAddedEvent{Ticket: t, Message: m, Timestamp: time.Now()})
	return nil
}

// Store returns the underlying ticket store.
func (s *Service) Store() Store {
	return s.store
}

// KnowledgeBase returns the system feature knowledge base.
func (s *Service) KnowledgeBase() *KnowledgeBase {
	return s.knowledgeBase
}

// SendUserMessage stores a user message and returns it with the reply the
// user should see: the AI's answer, or a system notice when no AI can answer.
// In live mode the reply is nil. A blank message returns ErrEmptyMessage.
func (s *Service) SendUserMessage(ctx context.Context, ticketID, userKey, userName, content string, lang ...string) (*SupportMessage, *SupportMessage, error) {
	if strings.TrimSpace(content) == "" {
		return nil, nil, ErrEmptyMessage
	}
	// Only a supported language may reach the ticket or the AI instruction.
	userLang := ""
	if len(lang) > 0 && isValidLanguage(lang[0]) {
		userLang = normalizeLanguage(lang[0])
	}

	unlock := s.lockTicket(ticketID)
	defer unlock()

	ticket, err := s.store.GetTicket(ctx, ticketID)
	if err != nil {
		// Auto-create ticket if not exists
		ticket = &Ticket{
			ID:         ticketID,
			UserKey:    userKey,
			UserName:   userName,
			Subject:    deriveSubject(content),
			Category:   CategorySupport,
			Mode:       ModeAI,
			Status:     StatusOpen,
			Priority:   PriorityNormal,
			Department: "Customer Support",
			Language:   userLang,
		}
		if ticket.Language == "" {
			ticket.Language = "en"
		}
		if err := s.store.CreateTicket(ctx, ticket); err != nil {
			return nil, nil, fmt.Errorf("failed creating ticket: %w", err)
		}
		s.dispatch(&TicketCreatedEvent{Ticket: ticket, Timestamp: time.Now()})
	} else if err := s.reopen(ctx, ticket, userLang); err != nil {
		return nil, nil, err
	}

	userMsg := &SupportMessage{
		TicketID:         ticket.ID,
		SenderType:       "user",
		SenderName:       userName,
		SenderRole:       "customer",
		Content:          content,
		OriginalLanguage: ticket.Language,
	}
	if err := s.addMessage(ctx, ticket, userMsg); err != nil {
		return nil, nil, fmt.Errorf("failed adding user message: %w", err)
	}

	reply, err := s.respond(ctx, ticket, content)
	return userMsg, reply, err
}

// reopen puts a resolved or closed ticket back in AI mode and records a
// change of language. A reopened ticket is announced to listeners, so the
// widget can offer "Talk to a person" again. The caller holds the ticket lock.
func (s *Service) reopen(ctx context.Context, t *Ticket, lang string) error {
	reopened := t.Status == StatusResolved || t.Status == StatusClosed
	changed := reopened
	if reopened {
		t.Status, t.Mode, t.ResolvedAt = StatusOpen, ModeAI, nil
	}
	if lang != "" && lang != t.Language {
		t.Language = lang
		changed = true
	}
	if !changed {
		return nil
	}
	if err := s.store.UpdateTicket(ctx, t); err != nil {
		return fmt.Errorf("failed updating ticket: %w", err)
	}
	if reopened {
		s.dispatch(&ticketReopenedEvent{Ticket: t})
	}
	return nil
}

// respond produces the reply to a stored user message: nothing in live mode,
// a hand-off when no AI provider is configured, else an AI turn. The caller
// holds the ticket lock.
func (s *Service) respond(ctx context.Context, t *Ticket, userText string) (*SupportMessage, error) {
	lang := ticketLang(t)
	if t.Mode == ModeLive {
		// A reply to staff reopens the conversation; an escalated ticket stays escalated.
		if t.Status == StatusPending {
			if err := s.store.UpdateTicketStatus(ctx, t.ID, StatusOpen); err != nil {
				return nil, err
			}
		}
		return nil, nil
	}
	if s.provider() == nil {
		if err := s.escalateToLive(ctx, t.ID, "no assistant configured"); err != nil {
			return nil, err
		}
		return s.systemNotice(ctx, t, noticeEscalated(lang), lang)
	}
	return s.runTurn(ctx, t, userText)
}

// EscalateToLive transitions a ticket from AI bot mode to human live chat
// agent. It does nothing for a ticket that is already handed off and not
// resolved or closed.
func (s *Service) EscalateToLive(ctx context.Context, ticketID, reason string) error {
	unlock := s.lockTicket(ticketID)
	defer unlock()
	return s.escalateToLive(ctx, ticketID, reason)
}

// escalateToLive is EscalateToLive for callers that hold the ticket lock.
// A ticket already in live mode and not resolved or closed is left as it is,
// with no event.
func (s *Service) escalateToLive(ctx context.Context, ticketID, reason string) error {
	ticket, err := s.store.GetTicket(ctx, ticketID)
	if err != nil {
		return err
	}
	if ticket.Mode == ModeLive && ticket.Status != StatusResolved && ticket.Status != StatusClosed {
		return nil
	}

	now := time.Now()
	ticket.Mode = ModeLive
	ticket.Status = StatusEscalated
	ticket.EscalatedAt = &now
	ticket.EscalatedReason = reason
	ticket.UpdatedAt = now
	if ticket.TargetPanel == "" {
		s.mu.RLock()
		parent := s.parent
		s.mu.RUnlock()
		if parent != nil {
			ticket.TargetPanel = parent(ctx, ticket)
		}
		if ticket.TargetPanel == "" {
			ticket.TargetPanel = s.DefaultPanel()
		}
	}

	if err := s.store.UpdateTicket(ctx, ticket); err != nil {
		return err
	}

	s.dispatch(&TicketEscalatedEvent{
		Ticket:      ticket,
		Reason:      reason,
		TargetPanel: ticket.TargetPanel,
	})

	return nil
}

// EscalateToSuperAdmin escalates a ticket from a tenant/child panel to the Super Admin panel.
func (s *Service) EscalateToSuperAdmin(ctx context.Context, ticketID, superAdminPanelID, reason string) error {
	unlock := s.lockTicket(ticketID)
	defer unlock()
	ticket, err := s.store.GetTicket(ctx, ticketID)
	if err != nil {
		return err
	}

	now := time.Now()
	ticket.Mode = ModeLive
	ticket.Status = StatusEscalated
	ticket.TargetPanel = superAdminPanelID
	ticket.EscalatedAt = &now
	ticket.EscalatedReason = reason
	ticket.UpdatedAt = now

	sysMsg := &SupportMessage{
		TicketID:   ticket.ID,
		SenderType: "system",
		SenderName: "Panel Orchestrator",
		SenderRole: "system",
		Content:    fmt.Sprintf("Ticket escalated to Super Admin panel (%s): %s", superAdminPanelID, reason),
		CreatedAt:  now,
	}
	_ = s.addMessage(ctx, ticket, sysMsg)

	if err := s.store.UpdateTicket(ctx, ticket); err != nil {
		return err
	}

	s.dispatch(&TicketEscalatedEvent{
		Ticket:      ticket,
		Reason:      reason,
		TargetPanel: superAdminPanelID,
	})

	return nil
}

// SendAgentMessage records a live human operator response.
func (s *Service) SendAgentMessage(ctx context.Context, ticketID, agentID, agentName, agentRole, content string) (*SupportMessage, error) {
	unlock := s.lockTicket(ticketID)
	defer unlock()
	ticket, err := s.store.GetTicket(ctx, ticketID)
	if err != nil {
		return nil, err
	}

	if agentRole == "" {
		agentRole = "support_agent"
	}

	msg := &SupportMessage{
		TicketID:   ticket.ID,
		SenderType: "agent",
		SenderName: agentName,
		SenderRole: agentRole,
		Content:    content,
		CreatedAt:  time.Now(),
	}

	if err := s.addMessage(ctx, ticket, msg); err != nil {
		return nil, err
	}

	// Update status to pending customer reply
	_ = s.store.UpdateTicketStatus(ctx, ticket.ID, StatusPending)

	return msg, nil
}

// ResolveTicket marks a ticket as resolved with optional resolution notes.
func (s *Service) ResolveTicket(ctx context.Context, ticketID, notes string) error {
	unlock := s.lockTicket(ticketID)
	defer unlock()
	now := time.Now()
	ticket, err := s.store.GetTicket(ctx, ticketID)
	if err != nil {
		return err
	}

	ticket.Status = StatusResolved
	ticket.ResolvedAt = &now
	ticket.UpdatedAt = now

	if notes != "" {
		msg := &SupportMessage{
			TicketID:   ticket.ID,
			SenderType: "system",
			SenderName: "Resolution",
			SenderRole: "system",
			Content:    "Ticket marked as resolved: " + notes,
			CreatedAt:  now,
		}
		_ = s.addMessage(ctx, ticket, msg)
	}

	if err := s.store.UpdateTicket(ctx, ticket); err != nil {
		return err
	}
	s.dispatch(&ticketResolvedEvent{Ticket: ticket})
	return nil
}

// reportError tells listeners about a failure the user sees only as a
// notice or a server_error.
func (s *Service) reportError(ticketID, op string, err error) {
	s.dispatch(&ErrorEvent{TicketID: ticketID, Op: op, Err: err})
}

func (s *Service) dispatch(event any) {
	s.mu.RLock()
	dispatcher := s.eventDispatcher
	listeners := append([]func(any){}, s.listeners...)
	s.mu.RUnlock()
	if dispatcher != nil {
		dispatcher(event)
	}
	for _, fn := range listeners {
		fn(event)
	}
}

func formatLocalizedEscalationNotice(lang string) string {
	switch lang {
	case "si":
		return "⚠️ සංවාදය සජීවී සහායක නියෝජිතයෙකු වෙත යොමු කරන ලදී. නියෝජිතයෙකු ඉක්මනින් සම්බන්ධ වනු ඇත."
	case "ta":
		return "⚠️ உங்கள் உரையாடல் நேரடி ஆதரவு முகவருக்கு மாற்றப்பட்டுள்ளது. விரைவில் ஒரு முகவர் இணைவார்."
	case "ar":
		return "⚠️ تم تحويل المحادثة إلى الدعم المباشر. سينضم أحد ممثلي الدعم الفني قريباً."
	case "es":
		return "⚠️ La conversación ha sido transferida a un agente de soporte en vivo. Un representante se unirá en breve."
	case "de":
		return "⚠️ Das Gespräch wurde an einen Live-Support-Mitarbeiter weitergeleitet. Ein Agent wird sich in Kürze melden."
	default:
		return "⚠️ Conversation escalated to Live Human Support. An agent will join shortly."
	}
}

func deriveSubject(content string) string {
	c := strings.TrimSpace(content)
	if c == "" {
		return "Support Inquiry"
	}
	return truncateRunes(c, 50)
}

func summarizeText(txt string, maxLen int) string {
	return truncateRunes(strings.TrimSpace(txt), maxLen)
}

// truncateRunes shortens s to at most max characters (runes), ending it with
// "..." when it was cut. It never splits a character, so the result stays
// valid UTF-8.
func truncateRunes(s string, max int) string {
	if utf8.RuneCountInString(s) <= max {
		return s
	}
	keep := max - 3
	if keep < 0 {
		keep = 0
	}
	r := []rune(s)
	return string(r[:keep]) + "..."
}
