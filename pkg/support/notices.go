package support

import "strings"

// notice returns the text for lang, falling back to English.
func notice(texts map[string]string, lang string) string {
	if t, ok := texts[NormalizeLanguage(lang)]; ok {
		return t
	}
	return texts["en"]
}

// noticeEscalated tells the user, at the moment of the hand-off, that a
// person answers from here on.
func noticeEscalated(lang string) string {
	return notice(map[string]string{
		"en": "A person from the support team will answer here.",
		"si": "සහාය කණ්ඩායමේ පුද්ගලයෙකු මෙහි පිළිතුරු දෙනු ඇත.",       // unreviewed
		"ta": "ஆதரவு குழுவைச் சேர்ந்த ஒருவர் இங்கே பதிலளிப்பார்.",     // unreviewed
		"ar": "سيرد عليك هنا شخص من فريق الدعم.",                      // unreviewed
		"es": "Una persona del equipo de soporte responderá aquí.",    // unreviewed
		"de": "Eine Person aus dem Support-Team wird hier antworten.", // unreviewed
	}, lang)
}

// noticeAnsweredBy is noticeEscalated with the name of who answers.
func noticeAnsweredBy(name, lang string) string {
	return strings.ReplaceAll(notice(map[string]string{
		"en": "{name} will answer here.",
		"si": "{name} මෙහි පිළිතුරු දෙනු ඇත.", // unreviewed
		"ta": "{name} இங்கே பதிலளிப்பார்.",    // unreviewed
		"ar": "سيرد عليك هنا {name}.",         // unreviewed
		"es": "{name} responderá aquí.",       // unreviewed
		"de": "{name} wird hier antworten.",   // unreviewed
	}, lang), "{name}", name)
}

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

// noticeRecorded is shown when a turn fails after a bug report or feature
// request was already recorded in it.
func noticeRecorded(lang string) string {
	return notice(map[string]string{
		"en": "Your report was recorded, but the assistant cannot reply right now. Please try again, or ask to talk to a person.",
		"si": "ඔබගේ වාර්තාව සටහන් කරන ලදී, නමුත් සහායකයාට දැන් පිළිතුරු දිය නොහැක. කරුණාකර නැවත උත්සාහ කරන්න, නැතහොත් පුද්ගලයෙකු සමඟ කතා කිරීමට ඉල්ලන්න.",
		"ta": "உங்கள் அறிக்கை பதிவு செய்யப்பட்டது, ஆனால் உதவியாளர் இப்போது பதிலளிக்க முடியவில்லை. மீண்டும் முயற்சிக்கவும் அல்லது ஒரு நபருடன் பேசக் கேளுங்கள்.",
		"ar": "تم تسجيل بلاغك، لكن المساعد لا يستطيع الرد حالياً. يرجى المحاولة مرة أخرى، أو اطلب التحدث إلى شخص.",
		"es": "Su informe quedó registrado, pero el asistente no puede responder en este momento. Inténtelo de nuevo o pida hablar con una persona.",
		"de": "Ihre Meldung wurde erfasst, aber der Assistent kann gerade nicht antworten. Bitte versuchen Sie es erneut oder bitten Sie darum, mit einer Person zu sprechen.",
	}, lang)
}

// noticeCutShort marks an AI reply that stopped at the token limit.
func noticeCutShort(lang string) string {
	return notice(map[string]string{
		"en": "(reply cut short)",
		"si": "(පිළිතුර අතරමග නතර විය)",
		"ta": "(பதில் இடையில் நிறுத்தப்பட்டது)",
		"ar": "(تم اقتطاع الرد)",
		"es": "(respuesta interrumpida)",
		"de": "(Antwort abgeschnitten)",
	}, lang)
}
