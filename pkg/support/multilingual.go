package support

import (
	"context"
	"net/http"
	"strings"
	"time"
)

// Language Cookie identifier
const LanguageCookieName = "golaravel_support_lang"

// Supported standard languages for support & voice feature requests
var SupportedLanguages = map[string]string{
	"en": "English",
	"si": "සිංහල (Sinhala)",
	"ta": "தமிழ் (Tamil)",
	"ar": "العربية (Arabic)",
	"es": "Español (Spanish)",
	"de": "Deutsch (German)",
}

// LanguageFlags mapping
var LanguageFlags = map[string]string{
	"en": "🇺🇸",
	"si": "🇱🇰",
	"ta": "🇮🇳",
	"ar": "🇸🇦",
	"es": "🇪🇸",
	"de": "🇩🇪",
}

// ResolveSupportLanguage extracts preferred language from cookie, query param, or header.
func ResolveSupportLanguage(r *http.Request) string {
	if r == nil {
		return "en"
	}

	// 1. Check query parameter ?lang=
	if qLang := r.URL.Query().Get("lang"); qLang != "" {
		if isValidLanguage(qLang) {
			return normalizeLanguage(qLang)
		}
	}

	// 2. Check Cookie
	if cookie, err := r.Cookie(LanguageCookieName); err == nil && cookie != nil && cookie.Value != "" {
		if isValidLanguage(cookie.Value) {
			return normalizeLanguage(cookie.Value)
		}
	}

	// 3. Check Accept-Language header
	if accept := r.Header.Get("Accept-Language"); accept != "" {
		parts := strings.Split(accept, ",")
		for _, part := range parts {
			tag := strings.TrimSpace(strings.Split(part, ";")[0])
			tag = strings.ToLower(tag)
			if len(tag) >= 2 {
				sub := tag[:2]
				if isValidLanguage(sub) {
					return sub
				}
			}
		}
	}

	return "en"
}

// SetSupportLanguageCookie sets the persistent cookie on the HTTP response.
func SetSupportLanguageCookie(w http.ResponseWriter, lang string) {
	if !isValidLanguage(lang) {
		lang = "en"
	}
	http.SetCookie(w, &http.Cookie{
		Name:     LanguageCookieName,
		Value:    lang,
		Path:     "/",
		Expires:  time.Now().Add(365 * 24 * time.Hour),
		HttpOnly: false, // Accessible to client JavaScript for language switchers
		SameSite: http.SameSiteLaxMode,
	})
}

// IsValidLanguage checks whether a language code is supported.
func IsValidLanguage(lang string) bool {
	l := strings.ToLower(strings.TrimSpace(lang))
	_, exists := SupportedLanguages[l]
	return exists
}

// NormalizeLanguage trims and lowercases a language code.
func NormalizeLanguage(lang string) string {
	return strings.ToLower(strings.TrimSpace(lang))
}

func isValidLanguage(lang string) bool {
	return IsValidLanguage(lang)
}

func normalizeLanguage(lang string) string {
	return NormalizeLanguage(lang)
}

// SpeechProcessor defines audio ingestion, transcription, and translation into English.
type SpeechProcessor interface {
	ProcessVoice(ctx context.Context, audioBytes []byte, mimeType string, hintLang string) (originalText string, englishText string, detectedLang string, err error)
}

// DefaultSpeechProcessor provides a multilingual audio transcription and English translation engine.
type DefaultSpeechProcessor struct {
	customHandler func(ctx context.Context, audioBytes []byte, mimeType string, hintLang string) (string, string, string, error)
}

// NewDefaultSpeechProcessor creates a speech processor.
func NewDefaultSpeechProcessor() *DefaultSpeechProcessor {
	return &DefaultSpeechProcessor{}
}

// SetCustomHandler allows plugging in external AI drivers (Whisper, Gemini Multimodal, Google Cloud Speech).
func (p *DefaultSpeechProcessor) SetCustomHandler(fn func(ctx context.Context, audioBytes []byte, mimeType string, hintLang string) (string, string, string, error)) {
	p.customHandler = fn
}

// ProcessVoice runs the custom handler when one is set, else returns ErrVoiceNotConfigured.
func (p *DefaultSpeechProcessor) ProcessVoice(ctx context.Context, audioBytes []byte, mimeType string, hintLang string) (string, string, string, error) {
	if p.customHandler != nil {
		return p.customHandler(ctx, audioBytes, mimeType, hintLang)
	}
	return "", "", "", ErrVoiceNotConfigured
}

// VoiceAvailable reports whether the service can transcribe voice notes: a
// speech processor is set and, for the default one, a custom handler.
func (s *Service) VoiceAvailable() bool {
	s.mu.RLock()
	sp := s.speechProcessor
	s.mu.RUnlock()
	switch p := sp.(type) {
	case nil:
		return false
	case *DefaultSpeechProcessor:
		return p != nil && p.customHandler != nil
	default:
		return true
	}
}
