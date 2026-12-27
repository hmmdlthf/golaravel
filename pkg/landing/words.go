package landing

import "strings"

// Languages are those the page's own words, such as "Send", are in.
func Languages() []string { return []string{"en", "si", "ta", "ar"} }

// Say is one of the page's own words in a language: English when it isn't
// there.
func Say(lang, english string) string {
	if w := words[base(lang)][english]; w != "" {
		return w
	}
	return english
}

func base(lang string) string {
	b, _, _ := strings.Cut(strings.ToLower(lang), "-")
	return b
}

func dir(lang string) string {
	switch base(lang) {
	case "ar", "fa", "he", "ur", "dv":
		return "rtl"
	}
	return "ltr"
}

var words = map[string]map[string]string{
	"si": {
		"What it costs": "මිල ගණන්", "Questions and answers": "ප්‍රශ්න සහ පිළිතුරු", "optional": "අවශ්‍ය නම්", "Choose…": "තෝරන්න…", "Send": "යවන්න",
		"Thank you!": "ස්තූතියි!", "We got your message and will get back to you soon.": "ඔබේ පණිවිඩය අපට ලැබුණා. අපි ඉක්මනින් ඔබව සම්බන්ධ කර ගන්නෙමු.",
		"Privacy policy":       "පෞද්ගලිකත්ව ප්‍රතිපත්තිය",
		"Please fill this in.": "කරුණාකර මෙය පුරවන්න.", "That is too long.": "එය දිග වැඩියි.", "That is not an email address.": "එය විද්‍යුත් තැපැල් ලිපිනයක් නොවේ.",
		"Please choose one.": "කරුණාකර එකක් තෝරන්න.", "Please check the form and send it again.": "කරුණාකර පෝරමය පරීක්ෂා කර නැවත යවන්න.",
		"The form could not be read. Please try again.":                          "පෝරමය කියවීමට නොහැකි විය. කරුණාකර නැවත උත්සාහ කරන්න.",
		"The page was open for a long time. Please send it again.":               "පිටුව බොහෝ වේලාවක් විවෘතව තිබුණි. කරුණාකර නැවත යවන්න.",
		"That was quick. Please look at it once more and send it again.":         "එය ඉතා ඉක්මන් විය. කරුණාකර නැවත වරක් බලා යවන්න.",
		"That was sent a few times already. Please call or write to us instead.": "එය දැනටමත් කිහිප වතාවක් යවා ඇත. කරුණාකර අපට කතා කරන්න හෝ ලියන්න.",
		"It couldn't be sent. Please try again, or call us.":                     "එය යැවීමට නොහැකි විය. කරුණාකර නැවත උත්සාහ කරන්න, නැතහොත් අපට කතා කරන්න.",
	},
	"ta": {
		"What it costs": "விலை விவரம்", "Questions and answers": "கேள்விகளும் பதில்களும்", "optional": "விருப்பம்", "Choose…": "தேர்ந்தெடுக்கவும்…", "Send": "அனுப்பு",
		"Thank you!": "நன்றி!", "We got your message and will get back to you soon.": "உங்கள் செய்தி கிடைத்தது. விரைவில் உங்களைத் தொடர்புகொள்வோம்.",
		"Privacy policy":       "தனியுரிமைக் கொள்கை",
		"Please fill this in.": "இதை நிரப்பவும்.", "That is too long.": "இது மிக நீளமாக உள்ளது.", "That is not an email address.": "இது மின்னஞ்சல் முகவரி அல்ல.",
		"Please choose one.": "ஒன்றைத் தேர்ந்தெடுக்கவும்.", "Please check the form and send it again.": "படிவத்தைச் சரிபார்த்து மீண்டும் அனுப்பவும்.",
		"The form could not be read. Please try again.":                          "படிவத்தைப் படிக்க முடியவில்லை. மீண்டும் முயற்சிக்கவும்.",
		"The page was open for a long time. Please send it again.":               "பக்கம் நீண்ட நேரம் திறந்திருந்தது. மீண்டும் அனுப்பவும்.",
		"That was quick. Please look at it once more and send it again.":         "மிக விரைவாக அனுப்பப்பட்டது. மீண்டும் ஒருமுறை பார்த்து அனுப்பவும்.",
		"That was sent a few times already. Please call or write to us instead.": "இது ஏற்கனவே சில முறை அனுப்பப்பட்டது. எங்களை அழைக்கவும் அல்லது எழுதவும்.",
		"It couldn't be sent. Please try again, or call us.":                     "அனுப்ப முடியவில்லை. மீண்டும் முயற்சிக்கவும் அல்லது எங்களை அழைக்கவும்.",
	},
	"ar": {
		"What it costs": "الأسعار", "Questions and answers": "أسئلة وأجوبة", "optional": "اختياري", "Choose…": "اختر…", "Send": "إرسال",
		"Thank you!": "شكرًا لك!", "We got your message and will get back to you soon.": "وصلتنا رسالتك وسنتواصل معك قريبًا.",
		"Privacy policy":       "سياسة الخصوصية",
		"Please fill this in.": "يرجى ملء هذا الحقل.", "That is too long.": "النص طويل جدًا.", "That is not an email address.": "هذا ليس عنوان بريد إلكتروني.",
		"Please choose one.": "يرجى اختيار واحد.", "Please check the form and send it again.": "يرجى مراجعة النموذج وإرساله مرة أخرى.",
		"The form could not be read. Please try again.":                          "تعذرت قراءة النموذج. يرجى المحاولة مرة أخرى.",
		"The page was open for a long time. Please send it again.":               "بقيت الصفحة مفتوحة مدة طويلة. يرجى الإرسال مرة أخرى.",
		"That was quick. Please look at it once more and send it again.":         "كان ذلك سريعًا. يرجى إلقاء نظرة أخرى ثم الإرسال مرة أخرى.",
		"That was sent a few times already. Please call or write to us instead.": "أُرسل هذا عدة مرات بالفعل. يرجى الاتصال بنا أو مراسلتنا.",
		"It couldn't be sent. Please try again, or call us.":                     "تعذر الإرسال. يرجى المحاولة مرة أخرى أو الاتصال بنا.",
	},
}
