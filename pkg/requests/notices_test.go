package requests

import (
	"regexp"
	"strings"
	"testing"
)

var placeholder = regexp.MustCompile(`\{[a-z_]+\}`)

func TestEveryNoticeHasSixLanguages(t *testing.T) {
	keys := []string{"received", "approved", "rejected", "joined", "with_developer", "accepted", "in_progress", "price", "paid_for", "dropped", "done"}
	langs := []string{"en", "si", "ta", "ar", "es", "de"}
	if len(noticeTexts) != len(keys) {
		t.Fatalf("notice keys: %d, want %d", len(noticeTexts), len(keys))
	}
	for _, key := range keys {
		texts := noticeTexts[key]
		want := placeholder.FindAllString(texts["en"], -1)
		if !strings.Contains(texts["en"], "{summary}") {
			t.Errorf("%s: English text does not name the request", key)
		}
		for _, lang := range langs {
			text := strings.TrimSpace(texts[lang])
			if text == "" {
				t.Errorf("%s/%s: empty", key, lang)
				continue
			}
			for _, p := range want {
				if !strings.Contains(text, p) {
					t.Errorf("%s/%s: missing %s", key, lang, p)
				}
			}
			if got := placeholder.FindAllString(text, -1); len(got) != len(want) {
				t.Errorf("%s/%s: placeholders %v, English has %v", key, lang, got, want)
			}
		}
	}
}

func TestNoticeTextFillsPlaceholders(t *testing.T) {
	got := noticeText("rejected", "en", map[string]string{"summary": "Dark mode", "reason": "Out of scope"})
	if got != `Your request "Dark mode" was declined. Reason: Out of scope` {
		t.Fatalf("got %q", got)
	}
	// An argument that looks like a placeholder is not filled a second time.
	got = noticeText("rejected", "en", map[string]string{"summary": "{reason}", "reason": "r"})
	if !strings.Contains(got, `"{reason}"`) || !strings.HasSuffix(got, "Reason: r") {
		t.Fatalf("got %q", got)
	}
	if noticeText("nope", "en", nil) != "" {
		t.Fatal("unknown key must give no text")
	}
	if noticeText("done", " SI ", map[string]string{"summary": "x"}) != `ඔබගේ "x" ඉල්ලීම නිම කළා.` {
		t.Fatal("language is normalised")
	}
	if noticeText("done", "fr", map[string]string{"summary": "x"}) != `Your request "x" is done.` {
		t.Fatal("unknown language falls back to English")
	}
}
