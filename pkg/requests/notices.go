package requests

import (
	"strings"

	"github.com/hmmdlthf/golaravel/pkg/support"
)

// noticeTexts holds the requester notices, by key and then language. Every
// text names the request with its summary in quotes. Placeholders are written
// {name}: summary, stage, reason, amount and currency.
var noticeTexts = map[string]map[string]string{
	"received": {
		"en": `Your request "{summary}" was received. We will let you know what happens next.`,
		"si": `ඔබගේ "{summary}" ඉල්ලීම ලැබුණා. ඊළඟට සිදුවන දේ අපි ඔබට දන්වන්නෙමු.`,
		"ta": `உங்கள் "{summary}" கோரிக்கை கிடைத்தது. அடுத்து என்ன நடக்கிறது என்பதை நாங்கள் தெரிவிப்போம்.`,
		"ar": `تم استلام طلبك "{summary}". سنخبرك بما سيحدث بعد ذلك.`,
		"es": `Recibimos su solicitud "{summary}". Le avisaremos de lo que ocurra a continuación.`,
		"de": `Ihre Anfrage "{summary}" ist eingegangen. Wir informieren Sie, wie es weitergeht.`,
	},
	"approved": {
		"en": `Your request "{summary}" was approved by {stage} and moves on to the next step.`,
		"si": `ඔබගේ "{summary}" ඉල්ලීම {stage} විසින් අනුමත කළා. එය ඊළඟ පියවරට යයි.`,
		"ta": `உங்கள் "{summary}" கோரிக்கையை {stage} அங்கீகரித்தது. இது அடுத்த படிக்குச் செல்கிறது.`,
		"ar": `وافقت {stage} على طلبك "{summary}"، وهو ينتقل الآن إلى الخطوة التالية.`,
		"es": `{stage} aprobó su solicitud "{summary}" y pasa al siguiente paso.`,
		"de": `Ihre Anfrage "{summary}" wurde von {stage} genehmigt und geht zum nächsten Schritt.`,
	},
	"rejected": {
		"en": `Your request "{summary}" was declined. Reason: {reason}`,
		"si": `ඔබගේ "{summary}" ඉල්ලීම ප්‍රතික්ෂේප කළා. හේතුව: {reason}`,
		"ta": `உங்கள் "{summary}" கோரிக்கை நிராகரிக்கப்பட்டது. காரணம்: {reason}`,
		"ar": `تم رفض طلبك "{summary}". السبب: {reason}`,
		"es": `Su solicitud "{summary}" fue rechazada. Motivo: {reason}`,
		"de": `Ihre Anfrage "{summary}" wurde abgelehnt. Grund: {reason}`,
	},
	"joined": {
		"en": `Your request "{summary}" matches one that is already open. We added you to it and will keep you updated.`,
		"si": `ඔබගේ "{summary}" ඉල්ලීමට සමාන ඉල්ලීමක් දැනටමත් විවෘතව ඇත. අපි ඔබව එයට එක් කළා, අලුත් තොරතුරු දන්වන්නෙමු.`,
		"ta": `உங்கள் "{summary}" கோரிக்கையைப் போன்ற ஒன்று ஏற்கனவே திறந்திருக்கிறது. உங்களை அதில் சேர்த்துள்ளோம், புதிய தகவல்களைத் தெரிவிப்போம்.`,
		"ar": `طلبك "{summary}" يشبه طلباً مفتوحاً بالفعل. أضفناك إليه وسنوافيك بالمستجدات.`,
		"es": `Su solicitud "{summary}" coincide con una que ya está abierta. Le hemos añadido a ella y le mantendremos al tanto.`,
		"de": `Ihre Anfrage "{summary}" entspricht einer bereits offenen Anfrage. Wir haben Sie dort hinzugefügt und halten Sie auf dem Laufenden.`,
	},
	"with_developer": {
		"en": `Your request "{summary}" is now with the developer.`,
		"si": `ඔබගේ "{summary}" ඉල්ලීම දැන් සංවර්ධකයා වෙත ගොස් ඇත.`,
		"ta": `உங்கள் "{summary}" கோரிக்கை இப்போது டெவலப்பரிடம் உள்ளது.`,
		"ar": `طلبك "{summary}" عند المطوّر الآن.`,
		"es": `Su solicitud "{summary}" está ahora con el desarrollador.`,
		"de": `Ihre Anfrage "{summary}" liegt jetzt beim Entwickler.`,
	},
	"accepted": {
		"en": `Your request "{summary}" was accepted and is planned.`,
		"si": `ඔබගේ "{summary}" ඉල්ලීම පිළිගත්තා, එය සැලසුම් කර ඇත.`,
		"ta": `உங்கள் "{summary}" கோரிக்கை ஏற்றுக்கொள்ளப்பட்டது, அது திட்டமிடப்பட்டுள்ளது.`,
		"ar": `تم قبول طلبك "{summary}" وهو مدرج في الخطة.`,
		"es": `Su solicitud "{summary}" fue aceptada y está planificada.`,
		"de": `Ihre Anfrage "{summary}" wurde angenommen und ist eingeplant.`,
	},
	"in_progress": {
		"en": `Work on your request "{summary}" has started.`,
		"si": `ඔබගේ "{summary}" ඉල්ලීමේ වැඩ ආරම්භ කර ඇත.`,
		"ta": `உங்கள் "{summary}" கோரிக்கைக்கான வேலை தொடங்கிவிட்டது.`,
		"ar": `بدأ العمل على طلبك "{summary}".`,
		"es": `Ya se ha empezado a trabajar en su solicitud "{summary}".`,
		"de": `Die Arbeit an Ihrer Anfrage "{summary}" hat begonnen.`,
	},
	"price": {
		"en": `The developer set a price for your request "{summary}": {amount} {currency}.`,
		"si": `ඔබගේ "{summary}" ඉල්ලීමට සංවර්ධකයා මිලක් නියම කළා: {amount} {currency}.`,
		"ta": `உங்கள் "{summary}" கோரிக்கைக்கு டெவலப்பர் ஒரு விலையை நிர்ணயித்தார்: {amount} {currency}.`,
		"ar": `حدّد المطوّر سعراً لطلبك "{summary}": {amount} {currency}.`,
		"es": `El desarrollador fijó un precio para su solicitud "{summary}": {amount} {currency}.`,
		"de": `Der Entwickler hat für Ihre Anfrage "{summary}" einen Preis festgelegt: {amount} {currency}.`,
	},
	"paid_for": {
		"en": `Your request "{summary}" is paid for, so work can go ahead.`,
		"si": `ඔබගේ "{summary}" ඉල්ලීමට ගෙවා ඇත, එබැවින් වැඩ ආරම්භ කළ හැක.`,
		"ta": `உங்கள் "{summary}" கோரிக்கைக்கான கட்டணம் செலுத்தப்பட்டது, எனவே வேலையைத் தொடங்கலாம்.`,
		"ar": `تم دفع تكلفة طلبك "{summary}"، لذا يمكن بدء العمل.`,
		"es": `Su solicitud "{summary}" está pagada, así que el trabajo puede continuar.`,
		"de": `Ihre Anfrage "{summary}" ist bezahlt, die Arbeit kann also beginnen.`,
	},
	"dropped": {
		"en": `Your request "{summary}" no longer includes you. Nothing more is needed from you.`,
		"si": `ඔබගේ "{summary}" ඉල්ලීමෙන් ඔබව ඉවත් කළා. ඔබෙන් තවත් කිසිවක් අවශ්‍ය නැත.`,
		"ta": `உங்கள் "{summary}" கோரிக்கையிலிருந்து நீங்கள் நீக்கப்பட்டீர்கள். உங்களிடமிருந்து வேறு எதுவும் தேவையில்லை.`,
		"ar": `لم يعد طلبك "{summary}" يشملك. لا يلزم منك أي إجراء آخر.`,
		"es": `Su solicitud "{summary}" ya no le incluye. No se necesita nada más de usted.`,
		"de": `Ihre Anfrage "{summary}" schließt Sie nicht mehr ein. Von Ihnen ist nichts weiter nötig.`,
	},
	"done": {
		"en": `Your request "{summary}" is done.`,
		"si": `ඔබගේ "{summary}" ඉල්ලීම නිම කළා.`,
		"ta": `உங்கள் "{summary}" கோரிக்கை முடிந்தது.`,
		"ar": `تم إنجاز طلبك "{summary}".`,
		"es": `Su solicitud "{summary}" está terminada.`,
		"de": `Ihre Anfrage "{summary}" ist erledigt.`,
	},
}

// noticeText returns the notice key in the language lang, English when the
// language is unknown, with {name} placeholders filled from args. Values are
// inserted as they are and never scanned again, so a summary that looks like
// a placeholder stays as typed. It returns "" for an unknown key.
func noticeText(key, lang string, args map[string]string) string {
	texts, ok := noticeTexts[key]
	if !ok {
		return ""
	}
	tpl, ok := texts[support.NormalizeLanguage(lang)]
	if !ok {
		tpl = texts["en"]
	}
	var sb strings.Builder
	for {
		open := strings.IndexByte(tpl, '{')
		if open < 0 {
			break
		}
		end := strings.IndexByte(tpl[open:], '}')
		if end < 0 {
			break
		}
		end += open
		sb.WriteString(tpl[:open])
		if v, ok := args[tpl[open+1:end]]; ok {
			sb.WriteString(v)
		}
		tpl = tpl[end+1:]
	}
	sb.WriteString(tpl)
	return sb.String()
}
