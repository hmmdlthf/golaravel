package support

// notice returns the text for lang, falling back to English.
func notice(texts map[string]string, lang string) string {
	if t, ok := texts[NormalizeLanguage(lang)]; ok {
		return t
	}
	return texts["en"]
}

func noticeEscalated(lang string) string { return formatLocalizedEscalationNotice(lang) }

func noticeUnavailable(lang string) string {
	return notice(map[string]string{
		"en": "The assistant is unavailable right now. Please try again, or ask to talk to a person.",
		"si": "සහායකයා දැන් ලබාගත නොහැක. කරුණාකර නැවත උත්සාහ කරන්න, නැතහොත් පුද්ගලයෙකු සමඟ කතා කිරීමට ඉල්ලන්න.",
		"ta": "உதவியாளர் இப்போது கிடைக்கவில்லை. மீண்டும் முயற்சிக்கவும் அல்லது ஒரு நபருடன் பேசக் கேளுங்கள்.",
		"ar": "المساعد غير متاح حالياً. يرجى المحاولة مرة أخرى، أو اطلب التحدث إلى شخص.",
		"es": "El asistente no está disponible en este momento. Inténtelo de nuevo o pida hablar con una persona.",
		"de": "Der Assistent ist gerade nicht verfügbar. Bitte versuchen Sie es erneut oder bitten Sie darum, mit einer Person zu sprechen.",
	}, lang)
}

func noticeVoiceUnavailable(lang string) string {
	return notice(map[string]string{
		"en": "Voice messages are not set up. Please type your message.",
		"si": "හඬ පණිවිඩ සකසා නැත. කරුණාකර ඔබගේ පණිවිඩය ටයිප් කරන්න.",
		"ta": "குரல் செய்திகள் அமைக்கப்படவில்லை. உங்கள் செய்தியை தட்டச்சு செய்யவும்.",
		"ar": "الرسائل الصوتية غير مفعّلة. يرجى كتابة رسالتك.",
		"es": "Los mensajes de voz no están configurados. Por favor, escriba su mensaje.",
		"de": "Sprachnachrichten sind nicht eingerichtet. Bitte tippen Sie Ihre Nachricht.",
	}, lang)
}
