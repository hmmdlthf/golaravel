package support

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"time"
)

// Intake kinds and the initial status of a recorded intake.
const (
	IntakeBug       = "bug"
	IntakeFeature   = "feature"
	IntakeStatusNew = "new"
	// IntakeStatusRefused marks an intake the request queue turned away.
	IntakeStatusRefused = "refused"
)

// Intake is a bug report or feature request recorded from a conversation.
type Intake struct {
	ID, TicketID, TenantID string
	Kind                   string // IntakeBug | IntakeFeature
	Summary                string // English, written by the AI
	Details                string // English: steps for a bug, details for a feature
	Level                  string // bug: low|normal|high|urgent; feature: small|medium|large
	Original               string // the user's latest message, in their language
	AppName, AppVersion    string
	Status                 string
	Reason                 string // why the intake has its status, when a queue sets one
	RecordingID            string // the voice recording the report came from, if any
	CreatedAt              time.Time
}

// IntakeFilter selects intakes; empty fields match everything. A non-zero
// Since keeps only intakes created at or after it.
type IntakeFilter struct {
	TicketID, TenantID, Kind, Status string
	Since                            time.Time
}

// IntakeStore stores intakes. Stores that also implement it are found by type assertion.
type IntakeStore interface {
	AddIntake(ctx context.Context, in *Intake) error
	ListIntakes(ctx context.Context, f IntakeFilter) ([]*Intake, error) // oldest first
}

// RecordingStore stores voice recordings by ID, owned by a ticket.
type RecordingStore interface {
	AddRecording(ctx context.Context, ticketID string, rec *VoiceRecording) error
	GetRecording(ctx context.Context, id string) (ticketID string, rec *VoiceRecording, err error)
}

// GenerateIntakeID returns a random intake ID with 128 bits of entropy.
func GenerateIntakeID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return "INT-" + hex.EncodeToString(b)
}

type recordingEntry struct {
	ticketID string
	rec      *VoiceRecording
}

var (
	_ IntakeStore    = (*MemorySupportStore)(nil)
	_ RecordingStore = (*MemorySupportStore)(nil)
)

// AddIntake stores an intake, filling ID, Status and CreatedAt when empty.
func (s *MemorySupportStore) AddIntake(ctx context.Context, in *Intake) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if in.ID == "" {
		in.ID = GenerateIntakeID()
	}
	if in.Status == "" {
		in.Status = IntakeStatusNew
	}
	if in.CreatedAt.IsZero() {
		in.CreatedAt = time.Now()
	}
	s.intakes = append(s.intakes, in)
	return nil
}

// ListIntakes returns the matching intakes, oldest first.
func (s *MemorySupportStore) ListIntakes(ctx context.Context, f IntakeFilter) ([]*Intake, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := []*Intake{}
	for _, in := range s.intakes {
		if f.TicketID != "" && in.TicketID != f.TicketID ||
			f.TenantID != "" && in.TenantID != f.TenantID ||
			f.Kind != "" && in.Kind != f.Kind ||
			f.Status != "" && in.Status != f.Status ||
			!f.Since.IsZero() && in.CreatedAt.Before(f.Since) {
			continue
		}
		out = append(out, in)
	}
	return out, nil
}

// AddRecording stores a recording against a ticket.
func (s *MemorySupportStore) AddRecording(ctx context.Context, ticketID string, rec *VoiceRecording) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.recordings == nil {
		s.recordings = make(map[string]recordingEntry)
	}
	s.recordings[rec.ID] = recordingEntry{ticketID: ticketID, rec: rec}
	return nil
}

// GetRecording returns a recording and the ticket that owns it.
func (s *MemorySupportStore) GetRecording(ctx context.Context, id string) (string, *VoiceRecording, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	e, ok := s.recordings[id]
	if !ok {
		return "", nil, fmt.Errorf("recording %s not found", id)
	}
	return e.ticketID, e.rec, nil
}
