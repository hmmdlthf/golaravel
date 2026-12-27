package support

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"mime"
	"net/url"
	"strings"
	"time"

	"github.com/goccy/go-json"

	glhttp "github.com/hmmdlthf/golaravel/pkg/http"
)

// Errors returned by the voice flow.
var (
	ErrVoiceNotConfigured = errors.New("support: voice is not set up")
	ErrEmptyTranscript    = errors.New("support: nothing was heard in the recording")
)

// HTTPSpeechConfig configures NewHTTPSpeechProcessor.
type HTTPSpeechConfig struct {
	URL    string         // full endpoint, e.g. https://api.openai.com/v1/audio/transcriptions
	APIKey string         // sent as a bearer token
	Model  string         // e.g. "whisper-1"
	Client *glhttp.Client // default glhttp.NewClient()
}

// HTTPSpeechProcessor transcribes audio with an OpenAI-compatible
// transcription endpoint.
type HTTPSpeechProcessor struct{ cfg HTTPSpeechConfig }

var _ SpeechProcessor = (*HTTPSpeechProcessor)(nil)

// NewHTTPSpeechProcessor returns a processor for cfg. URL and Model are required.
func NewHTTPSpeechProcessor(cfg HTTPSpeechConfig) (*HTTPSpeechProcessor, error) {
	if cfg.URL == "" || cfg.Model == "" {
		return nil, errors.New("support: speech URL and Model are required")
	}
	if cfg.Client == nil {
		cfg.Client = glhttp.NewClient()
	}
	return &HTTPSpeechProcessor{cfg: cfg}, nil
}

// ProcessVoice uploads the audio and returns the transcript and the language
// the service reported (else the hint). The English text is always empty.
// Errors never contain the API key.
func (p *HTTPSpeechProcessor) ProcessVoice(ctx context.Context, audio []byte, mimeType, hintLang string) (string, string, string, error) {
	form := url.Values{"model": {p.cfg.Model}}
	hint := ""
	if isValidLanguage(hintLang) {
		hint = normalizeLanguage(hintLang)
		form.Set("language", hint)
	}
	req := p.cfg.Client.Request().WithContext(ctx).AsMultipart().
		Attach("file", audio, "audio"+audioExt(mimeType), mimeType)
	if p.cfg.APIKey != "" {
		req = req.WithToken(p.cfg.APIKey)
	}
	resp, err := req.Post(p.cfg.URL, form)
	if err != nil {
		return "", "", "", fmt.Errorf("support: speech request failed: %w", err)
	}
	if !resp.Successful() {
		return "", "", "", fmt.Errorf("support: speech service returned status %d", resp.StatusCode())
	}
	var out struct {
		Text     string `json:"text"`
		Language string `json:"language"`
	}
	if err := json.Unmarshal(resp.Body(), &out); err != nil {
		return "", "", "", fmt.Errorf("support: decode speech response: %w", err)
	}
	lang := out.Language
	if lang == "" {
		lang = hint
	}
	return out.Text, "", lang, nil
}

// audioExt returns a file extension (with dot) for an audio MIME type.
func audioExt(mimeType string) string {
	mt, _, err := mime.ParseMediaType(mimeType)
	if err != nil {
		mt = strings.ToLower(strings.TrimSpace(mimeType))
	}
	switch mt {
	case "audio/webm":
		return ".webm"
	case "audio/ogg":
		return ".ogg"
	case "audio/wav", "audio/x-wav", "audio/wave":
		return ".wav"
	case "audio/mpeg", "audio/mp3":
		return ".mp3"
	case "audio/mp4", "audio/x-m4a", "audio/m4a":
		return ".m4a"
	case "audio/flac":
		return ".flac"
	}
	return ".bin"
}

// SendVoiceMessage transcribes a recording, stores it and the transcript as a
// user message, and returns that message with the reply the user should see
// (nil in live mode). The ticket is created when it does not exist.
func (s *Service) SendVoiceMessage(ctx context.Context, req VoiceFeatureRequest) (*SupportMessage, *SupportMessage, error) {
	_, userMsg, reply, err := s.sendVoice(ctx, req, CategorySupport)
	return userMsg, reply, err
}

// SubmitVoiceFeatureRequest transcribes a voice recording, keeps the audio on
// the ticket, and passes the transcript through the same AI turn as a typed
// message. A new ticket starts as a feature request. It returns the ticket as
// stored and the reply the user should see.
func (s *Service) SubmitVoiceFeatureRequest(ctx context.Context, req VoiceFeatureRequest) (*Ticket, *SupportMessage, error) {
	ticket, _, reply, err := s.sendVoice(ctx, req, CategoryFeatureRequest)
	if err != nil {
		return nil, nil, err
	}
	if stored, gerr := s.store.GetTicket(ctx, ticket.ID); gerr == nil {
		ticket = stored
	}
	return ticket, reply, nil
}

func (s *Service) sendVoice(ctx context.Context, req VoiceFeatureRequest, category string) (*Ticket, *SupportMessage, *SupportMessage, error) {
	s.mu.RLock()
	sp := s.speechProcessor
	s.mu.RUnlock()
	if sp == nil {
		return nil, nil, nil, ErrVoiceNotConfigured
	}
	hint := ""
	if isValidLanguage(req.Language) {
		hint = normalizeLanguage(req.Language)
	}
	transcript, english, detected, err := sp.ProcessVoice(ctx, req.AudioBytes, req.MimeType, hint)
	if err != nil {
		if !errors.Is(err, ErrVoiceNotConfigured) {
			s.reportError(req.TicketID, "speech", err)
		}
		return nil, nil, nil, fmt.Errorf("speech processing failed: %w", err)
	}
	transcript = strings.TrimSpace(transcript)
	if transcript == "" {
		return nil, nil, nil, ErrEmptyTranscript
	}
	// Only a supported language may reach the ticket or the AI instruction.
	lang := hint
	if isValidLanguage(detected) {
		lang = normalizeLanguage(detected)
	}

	ticketID := req.TicketID
	if ticketID == "" {
		ticketID = GenerateTicketID()
	}
	unlock := s.lockTicket(ticketID)
	defer unlock()

	ticket, err := s.store.GetTicket(ctx, ticketID)
	isNew := err != nil
	// The recording carries the language the ticket will have.
	recLang := lang
	switch {
	case recLang != "":
	case isNew:
		recLang = "en"
	default:
		recLang = ticketLang(ticket)
	}
	rec, err := s.saveRecording(ticketID, req, recLang, transcript, english)
	if err != nil {
		return nil, nil, nil, err
	}
	// Until the recording is stored, a failure must not leave its audio behind.
	stored := false
	defer func() {
		if !stored {
			s.removeAudio(rec)
		}
	}()

	if isNew {
		ticket = &Ticket{
			ID:         ticketID,
			TenantID:   req.TenantID,
			PanelID:    req.PanelID,
			UserKey:    req.UserKey,
			UserName:   req.UserName,
			UserEmail:  req.UserEmail,
			Subject:    deriveSubject(transcript),
			Category:   category,
			Mode:       ModeAI,
			Status:     StatusOpen,
			Priority:   PriorityNormal,
			Department: "Customer Support",
			Language:   lang,
			Voice:      rec,
		}
		if category == CategoryFeatureRequest {
			ticket.Subject = "Feature Request: " + summarizeText(transcript, 45)
			ticket.Department = "Product & Engineering"
		}
		if ticket.Language == "" {
			ticket.Language = "en"
		}
		if err := s.store.CreateTicket(ctx, ticket); err != nil {
			return nil, nil, nil, fmt.Errorf("failed creating ticket: %w", err)
		}
		s.dispatch(&TicketCreatedEvent{Ticket: ticket, Timestamp: time.Now()})
	} else {
		ticket.Voice = rec
		if err := s.reopen(ctx, ticket, lang); err != nil {
			return nil, nil, nil, err
		}
		if err := s.store.UpdateTicket(ctx, ticket); err != nil {
			return nil, nil, nil, fmt.Errorf("failed updating ticket: %w", err)
		}
	}
	if rs, ok := s.store.(RecordingStore); ok {
		if err := rs.AddRecording(ctx, ticket.ID, rec); err != nil {
			return nil, nil, nil, fmt.Errorf("failed saving recording: %w", err)
		}
	}

	stored = true

	userMsg := &SupportMessage{
		TicketID:          ticket.ID,
		SenderType:        "user",
		SenderName:        req.UserName,
		SenderRole:        "customer",
		Content:           transcript,
		OriginalLanguage:  ticketLang(ticket),
		TranslatedEnglish: english,
		RecordingID:       rec.ID,
	}
	if err := s.addMessage(ctx, ticket, userMsg); err != nil {
		return nil, nil, nil, fmt.Errorf("failed adding user message: %w", err)
	}
	progressOf(ctx).started(ticket, userMsg)
	reply, err := s.respond(ctx, ticket, transcript)
	return ticket, userMsg, reply, err
}

// saveRecording builds the recording for a request and writes the audio to
// the disk when one is set; else the audio stays inline on the recording.
func (s *Service) saveRecording(ticketID string, req VoiceFeatureRequest, lang, transcript, english string) (*VoiceRecording, error) {
	rec := &VoiceRecording{
		ID:                "REC-" + GenerateTicketID(),
		MimeType:          req.MimeType,
		DurationSeconds:   req.DurationSeconds,
		Language:          lang,
		OriginalText:      transcript,
		TranslatedEnglish: english,
		CreatedAt:         time.Now(),
	}
	s.mu.RLock()
	disk := s.disk
	s.mu.RUnlock()
	if disk == nil {
		rec.AudioData = req.AudioBytes
		rec.AudioBase64 = base64.StdEncoding.EncodeToString(req.AudioBytes)
		return rec, nil
	}
	path := recordingPath(ticketID, rec.ID, audioExt(req.MimeType))
	if err := disk.Put(path, req.AudioBytes); err != nil {
		return nil, fmt.Errorf("failed saving recording: %w", err)
	}
	rec.Path, rec.URL = path, path
	return rec, nil
}

// OpenRecording returns a recording, the ID of the ticket that owns it, and
// its audio. The store must keep recordings.
func (s *Service) OpenRecording(ctx context.Context, id string) (string, *VoiceRecording, []byte, error) {
	rs, ok := s.store.(RecordingStore)
	if !ok {
		return "", nil, nil, errors.New("support: store does not keep recordings")
	}
	ticketID, rec, err := rs.GetRecording(ctx, id)
	if err != nil {
		return "", nil, nil, err
	}
	switch {
	case rec.Path != "":
		s.mu.RLock()
		disk := s.disk
		s.mu.RUnlock()
		if disk == nil {
			return "", nil, nil, errors.New("support: no disk set for recordings")
		}
		audio, err := disk.Get(rec.Path)
		if err != nil {
			return "", nil, nil, fmt.Errorf("support: read recording: %w", err)
		}
		return ticketID, rec, audio, nil
	case len(rec.AudioData) > 0:
		return ticketID, rec, rec.AudioData, nil
	case rec.AudioBase64 != "":
		audio, err := base64.StdEncoding.DecodeString(rec.AudioBase64)
		if err != nil {
			return "", nil, nil, fmt.Errorf("support: decode recording: %w", err)
		}
		return ticketID, rec, audio, nil
	}
	return "", nil, nil, errors.New("support: recording has no audio")
}

// recordingPath returns the disk path of a recording. A ticket ID that holds
// anything but letters, digits, "-" and "_" is not used in the path.
func recordingPath(ticketID, recID, ext string) string {
	dir := ticketID
	ok := dir != ""
	for _, r := range dir {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			ok = false
			break
		}
	}
	if !ok {
		dir = "_"
	}
	return "support/recordings/" + dir + "/" + recID + ext
}

// removeAudio deletes a recording's file from the disk, if it has one.
func (s *Service) removeAudio(rec *VoiceRecording) {
	if rec.Path == "" {
		return
	}
	s.mu.RLock()
	disk := s.disk
	s.mu.RUnlock()
	if disk != nil {
		_ = disk.Delete(rec.Path)
	}
}
