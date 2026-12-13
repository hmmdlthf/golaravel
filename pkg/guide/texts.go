package guide

import "strings"

// noticeTexts holds the chat notices posted when a walk ends, by language and
// then key. {title} is the screen's title.
var noticeTexts = map[string]map[string]string{
	"en": {
		"done":     "Finished: {title}",
		"stopped":  "Walk stopped: {title}",
		"left":     "Walk ended because you left the page: {title}",
		"stuck":    "I could not finish this walk: {title}. Tell me here what went wrong and we will try again.",
		"mismatch": "Walk ended because the page did not look as expected: {title}",
		"expired":  "Walk ended because nothing happened for a while: {title}",
		"failed":   "Walk failed: {title}",
	},
	"si": {
		"done":     "අවසන්: {title}",
		"stopped":  "මඟපෙන්වීම නවත්වන ලදී: {title}",
		"left":     "ඔබ පිටුවෙන් ඉවත් වූ නිසා මඟපෙන්වීම අවසන් විය: {title}",
		"stuck":    "මට මෙම මඟපෙන්වීම අවසන් කළ නොහැකි විය: {title}. කුමක් වැරදුණාදැයි මෙහි කියන්න, අපි නැවත උත්සාහ කරමු.",
		"mismatch": "පිටුව බලාපොරොත්තු වූ ආකාරයට නොතිබූ නිසා මඟපෙන්වීම අවසන් විය: {title}",
		"expired":  "ටික වේලාවක් කිසිවක් සිදු නොවූ නිසා මඟපෙන්වීම අවසන් විය: {title}",
		"failed":   "මඟපෙන්වීම අසාර්ථක විය: {title}",
	},
	"ta": {
		"done":     "முடிந்தது: {title}",
		"stopped":  "வழிகாட்டல் நிறுத்தப்பட்டது: {title}",
		"left":     "நீங்கள் பக்கத்தை விட்டு வெளியேறியதால் வழிகாட்டல் முடிந்தது: {title}",
		"stuck":    "இந்த வழிகாட்டலை என்னால் முடிக்க முடியவில்லை: {title}. என்ன தவறு நடந்தது என்பதை இங்கே சொல்லுங்கள், மீண்டும் முயற்சிப்போம்.",
		"mismatch": "பக்கம் எதிர்பார்த்தபடி இல்லாததால் வழிகாட்டல் முடிந்தது: {title}",
		"expired":  "சிறிது நேரம் எதுவும் நடக்காததால் வழிகாட்டல் முடிந்தது: {title}",
		"failed":   "வழிகாட்டல் தோல்வியடைந்தது: {title}",
	},
	"ar": {
		"done":     "تم: {title}",
		"stopped":  "تم إيقاف الإرشاد: {title}",
		"left":     "انتهى الإرشاد لأنك غادرت الصفحة: {title}",
		"stuck":    "لم أتمكن من إكمال هذا الإرشاد: {title}. أخبرني هنا بما حدث وسنحاول مرة أخرى.",
		"mismatch": "انتهى الإرشاد لأن الصفحة لم تكن كما هو متوقع: {title}",
		"expired":  "انتهى الإرشاد لأنه لم يحدث شيء لبعض الوقت: {title}",
		"failed":   "فشل الإرشاد: {title}",
	},
	"es": {
		"done":     "Terminado: {title}",
		"stopped":  "Guía detenida: {title}",
		"left":     "La guía terminó porque salió de la página: {title}",
		"stuck":    "No pude terminar esta guía: {title}. Cuénteme aquí qué salió mal y lo intentaremos de nuevo.",
		"mismatch": "La guía terminó porque la página no era la esperada: {title}",
		"expired":  "La guía terminó porque no ocurrió nada durante un tiempo: {title}",
		"failed":   "La guía falló: {title}",
	},
	"de": {
		"done":     "Fertig: {title}",
		"stopped":  "Anleitung gestoppt: {title}",
		"left":     "Die Anleitung endete, weil Sie die Seite verlassen haben: {title}",
		"stuck":    "Ich konnte diese Anleitung nicht abschließen: {title}. Schreiben Sie mir hier, was schiefgelaufen ist, dann versuchen wir es erneut.",
		"mismatch": "Die Anleitung endete, weil die Seite nicht wie erwartet aussah: {title}",
		"expired":  "Die Anleitung endete, weil eine Weile nichts passiert ist: {title}",
		"failed":   "Die Anleitung ist fehlgeschlagen: {title}",
	},
}

// labelTexts holds the overlay's labels, by language and then key.
// {n}, {m} and {label} are filled in by the overlay.
var labelTexts = map[string]map[string]string{
	"en": {
		"step": "Step {n} of {m}", "do_it": "Do it for me", "stop": "Stop", "press_it": "Press it",
		"myself": "I will do it myself", "take_me": "Take me there", "about_to_press": "About to press: {label}",
		"filled": "Filled in: {label}", "need": "I need a little more from you.",
		"tell_me": "Tell me in the chat, then I will go on.", "your_turn": "Your turn", "next": "Next",
		"planning": "Working out the next steps...", "ended": "The walk has ended.", "close": "Close",
	},
	"si": {
		"step": "පියවර {n} / {m}", "do_it": "මා වෙනුවට කරන්න", "stop": "නවත්වන්න", "press_it": "එබීමට",
		"myself": "මම ම කරන්නම්", "take_me": "මා එතැනට ගෙන යන්න", "about_to_press": "එබීමට යන්නේ: {label}",
		"filled": "පුරවන ලදී: {label}", "need": "මට ඔබෙන් තවත් තොරතුරක් අවශ්‍යයි.",
		"tell_me": "චැට් එකේ මට කියන්න, මම ඉදිරියට යන්නම්.", "your_turn": "ඔබේ වාරය", "next": "ඊළඟ",
		"planning": "ඊළඟ පියවර සකස් කරමින්...", "ended": "මඟපෙන්වීම අවසන් විය.", "close": "වසන්න",
	},
	"ta": {
		"step": "படி {n} / {m}", "do_it": "எனக்காகச் செய்", "stop": "நிறுத்து", "press_it": "அழுத்து",
		"myself": "நானே செய்கிறேன்", "take_me": "அங்கே அழைத்துச் செல்", "about_to_press": "அழுத்தப் போவது: {label}",
		"filled": "நிரப்பப்பட்டது: {label}", "need": "உங்களிடமிருந்து இன்னும் சிறிது தகவல் தேவை.",
		"tell_me": "அரட்டையில் சொல்லுங்கள், நான் தொடர்கிறேன்.", "your_turn": "உங்கள் முறை", "next": "அடுத்து",
		"planning": "அடுத்த படிகளைத் தயார் செய்கிறது...", "ended": "வழிகாட்டல் முடிந்தது.", "close": "மூடு",
	},
	"ar": {
		"step": "الخطوة {n} من {m}", "do_it": "افعلها لي", "stop": "إيقاف", "press_it": "اضغط",
		"myself": "سأفعلها بنفسي", "take_me": "خذني إلى هناك", "about_to_press": "على وشك الضغط على: {label}",
		"filled": "تمت تعبئة: {label}", "need": "أحتاج إلى مزيد من المعلومات منك.",
		"tell_me": "أخبرني في المحادثة وسأتابع.", "your_turn": "دورك", "next": "التالي",
		"planning": "جارٍ تحديد الخطوات التالية...", "ended": "انتهى الإرشاد.", "close": "إغلاق",
	},
	"es": {
		"step": "Paso {n} de {m}", "do_it": "Hacerlo por mí", "stop": "Detener", "press_it": "Pulsar",
		"myself": "Lo haré yo", "take_me": "Llévame allí", "about_to_press": "A punto de pulsar: {label}",
		"filled": "Rellenado: {label}", "need": "Necesito algo más de usted.",
		"tell_me": "Dígamelo en el chat y continuaré.", "your_turn": "Su turno", "next": "Siguiente",
		"planning": "Preparando los siguientes pasos...", "ended": "La guía ha terminado.", "close": "Cerrar",
	},
	"de": {
		"step": "Schritt {n} von {m}", "do_it": "Für mich erledigen", "stop": "Stoppen", "press_it": "Drücken",
		"myself": "Ich mache es selbst", "take_me": "Bring mich dorthin", "about_to_press": "Gleich gedrückt: {label}",
		"filled": "Ausgefüllt: {label}", "need": "Ich brauche noch etwas von Ihnen.",
		"tell_me": "Schreiben Sie es mir im Chat, dann mache ich weiter.", "your_turn": "Sie sind dran", "next": "Weiter",
		"planning": "Die nächsten Schritte werden geplant...", "ended": "Die Anleitung ist beendet.", "close": "Schließen",
	},
}

// Labels returns the overlay's texts in lang. A language or a key that is
// missing falls back to English. The map is a copy.
func Labels(lang string) map[string]string {
	out := make(map[string]string, len(labelTexts["en"]))
	for k, v := range labelTexts["en"] {
		out[k] = v
	}
	for k, v := range labelTexts[strings.ToLower(strings.TrimSpace(lang))] {
		out[k] = v
	}
	return out
}

// endNotice returns the notice for a walk that ended in state, in lang, with
// the screen title filled in. English is the fallback. It returns "" for a
// state that has no notice.
func endNotice(lang, state, title string) string {
	text, ok := noticeTexts[strings.ToLower(strings.TrimSpace(lang))][state]
	if !ok {
		text, ok = noticeTexts["en"][state]
	}
	if !ok {
		return ""
	}
	return strings.ReplaceAll(text, "{title}", title)
}

// planTexts holds the lines the planner itself shows the user, by language
// and then key.
var planTexts = map[string]map[string]string{
	"en": {
		"limit":  "I have planned this walk as far as I can. Tell me in the chat what you still need and we will start again.",
		"failed": "I could not work out the steps for this page. Tell me in the chat what you are trying to do.",
	},
	"si": {
		"limit":  "මට මෙම මඟපෙන්වීම සැලසුම් කළ හැකි උපරිමයට සැලසුම් කළා. ඔබට තවත් අවශ්‍ය දේ චැට් එකේ කියන්න, අපි නැවත ආරම්භ කරමු.",
		"failed": "මට මෙම පිටුවේ පියවර සකස් කළ නොහැකි විය. ඔබ කරන්නට යන දේ චැට් එකේ කියන්න.",
	},
	"ta": {
		"limit":  "இந்த வழிகாட்டலை என்னால் முடிந்தவரை திட்டமிட்டுவிட்டேன். இன்னும் என்ன தேவை என்பதை அரட்டையில் சொல்லுங்கள், மீண்டும் தொடங்குவோம்.",
		"failed": "இந்தப் பக்கத்திற்கான படிகளை என்னால் தீர்மானிக்க முடியவில்லை. நீங்கள் என்ன செய்ய முயல்கிறீர்கள் என்பதை அரட்டையில் சொல்லுங்கள்.",
	},
	"ar": {
		"limit":  "خططت لهذا الإرشاد قدر ما أستطيع. أخبرني في المحادثة بما تحتاجه بعد ذلك وسنبدأ من جديد.",
		"failed": "لم أتمكن من تحديد خطوات هذه الصفحة. أخبرني في المحادثة بما تحاول فعله.",
	},
	"es": {
		"limit":  "He planificado esta guía hasta donde puedo. Dígame en el chat qué necesita todavía y empezaremos de nuevo.",
		"failed": "No pude determinar los pasos de esta página. Dígame en el chat qué intenta hacer.",
	},
	"de": {
		"limit":  "Ich habe diese Anleitung so weit geplant, wie ich kann. Schreiben Sie mir im Chat, was Sie noch brauchen, dann beginnen wir von vorn.",
		"failed": "Ich konnte die Schritte für diese Seite nicht bestimmen. Schreiben Sie mir im Chat, was Sie vorhaben.",
	},
}

// planText returns a planner line in lang; English is the fallback.
func planText(lang, key string) string {
	if text, ok := planTexts[strings.ToLower(strings.TrimSpace(lang))][key]; ok {
		return text
	}
	return planTexts["en"][key]
}
