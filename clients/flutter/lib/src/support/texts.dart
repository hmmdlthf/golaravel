// The support chat's texts in its six languages. The keys from title to
// error are copied from widgetTexts in pkg/support/widget.templ (the web
// widget); the rest are new, and their non-English texts are marked
// `// unreviewed` until a native speaker checks them.

/// The languages the support chat is written in.
const supportLanguages = ['en', 'si', 'ta', 'ar', 'es', 'de'];

/// Whether [lang] is written right to left.
bool isRtlLanguage(String lang) => lang == 'ar';

/// The text [key] in [lang]; English when [lang] or the key is unknown.
/// `too_long` holds `{max}` and `rate_limited` holds `{seconds}`.
String supportText(String lang, String key) => supportTexts[lang]?[key] ?? supportTexts['en']![key] ?? key;

/// A ticket status (`open`, `pending`, `escalated`, `resolved`, `closed`)
/// in [lang]; an unknown status as the server sent it.
String supportStatus(String lang, String status) =>
    supportTexts['en']!.containsKey('status_$status') ? supportText(lang, 'status_$status') : status;

/// Every text, by language then key.
const supportTexts = <String, Map<String, String>>{
  'en': {
    'title': 'Support',
    'placeholder': 'Type your message',
    'send': 'Send',
    'record': 'Record a voice message',
    'stop': 'Stop recording',
    'human': 'Talk to a person',
    'typing': 'Typing...',
    'ai': 'Assistant',
    'staff': 'Support team',
    'system': 'Notice',
    'you': 'You',
    'error': 'Something went wrong. Please try again.',
    'conversations': 'Conversations',
    'new_conversation': 'New conversation',
    'no_conversations': 'No conversations yet.',
    'back': 'Back',
    'retry': 'Retry',
    'failed': 'Not sent',
    'too_long': 'This message is too long. The limit is {max} characters.',
    'rate_limited': 'Too many messages. Try again in {seconds} seconds.',
    'walk_web': 'The step-by-step guide for this works in the web app.',
    'handed_off': 'A person from the support team will answer here.',
    'resolved': 'This conversation is resolved.',
    'offline': 'No connection. Tap Retry when you are back online.',
    'reconnecting': 'Reconnecting...',
    'recording_too_large': 'This recording is too large to send.',
    'recording_too_long': 'This recording is too long to send.',
    'play': 'Play',
    'pause': 'Pause',
    'voice_unavailable': 'Voice messages are not available.',
    'mic_denied': 'Microphone access is off. Allow it in your device settings to send voice messages.',
    'status_open': 'Open',
    'status_pending': 'Pending',
    'status_escalated': 'Escalated',
    'status_resolved': 'Resolved',
    'status_closed': 'Closed',
  },
  'si': {
    'title': 'සහාය',
    'placeholder': 'ඔබගේ පණිවිඩය ටයිප් කරන්න',
    'send': 'යවන්න',
    'record': 'හඬ පණිවිඩයක් පටිගත කරන්න',
    'stop': 'පටිගත කිරීම නවත්වන්න',
    'human': 'පුද්ගලයෙකු සමඟ කතා කරන්න',
    'typing': 'ටයිප් කරමින්...',
    'ai': 'සහායක',
    'staff': 'සහාය කණ්ඩායම',
    'system': 'දැනුම්දීම',
    'you': 'ඔබ',
    'error': 'යම් දෝෂයක් සිදු විය. කරුණාකර නැවත උත්සාහ කරන්න.',
    'conversations': 'සංවාද', // unreviewed
    'new_conversation': 'නව සංවාදයක්', // unreviewed
    'no_conversations': 'තවම සංවාද නැත.', // unreviewed
    'back': 'ආපසු', // unreviewed
    'retry': 'නැවත උත්සාහ කරන්න', // unreviewed
    'failed': 'යැවුණේ නැත', // unreviewed
    'too_long': 'මෙම පණිවිඩය දිග වැඩිය. උපරිමය අක්ෂර {max} කි.', // unreviewed
    'rate_limited': 'පණිවිඩ වැඩියි. තත්පර {seconds} කින් නැවත උත්සාහ කරන්න.', // unreviewed
    'walk_web': 'මේ සඳහා පියවරෙන් පියවර මාර්ගෝපදේශය වෙබ් යෙදුමේ ක්‍රියා කරයි.', // unreviewed
    'handed_off': 'සහාය කණ්ඩායමේ පුද්ගලයෙකු මෙහි පිළිතුරු දෙනු ඇත.', // unreviewed
    'resolved': 'මෙම සංවාදය විසඳා ඇත.', // unreviewed
    'offline': 'සම්බන්ධතාවක් නැත. ඔබ නැවත සබැඳි වූ විට "නැවත උත්සාහ කරන්න" තට්ටු කරන්න.', // unreviewed
    'reconnecting': 'නැවත සම්බන්ධ වෙමින්...', // unreviewed
    'recording_too_large': 'මෙම පටිගත කිරීම යැවීමට විශාල වැඩිය.', // unreviewed
    'recording_too_long': 'මෙම පටිගත කිරීම යැවීමට දිග වැඩිය.', // unreviewed
    'play': 'වාදනය කරන්න', // unreviewed
    'pause': 'විරාම කරන්න', // unreviewed
    'voice_unavailable': 'හඬ පණිවිඩ ලබා ගත නොහැක.', // unreviewed
    'mic_denied': 'මයික්‍රොෆෝනයට ප්‍රවේශය අක්‍රියයි. හඬ පණිවිඩ යැවීමට එය ඔබගේ උපාංග සැකසුම්වල ඉඩ දෙන්න.', // unreviewed
    'status_open': 'විවෘතයි', // unreviewed
    'status_pending': 'පොරොත්තුවෙන්', // unreviewed
    'status_escalated': 'ඉහළට යොමු කර ඇත', // unreviewed
    'status_resolved': 'විසඳා ඇත', // unreviewed
    'status_closed': 'වසා ඇත', // unreviewed
  },
  'ta': {
    'title': 'ஆதரவு',
    'placeholder': 'உங்கள் செய்தியை தட்டச்சு செய்யவும்',
    'send': 'அனுப்பு',
    'record': 'குரல் செய்தியை பதிவு செய்யவும்',
    'stop': 'பதிவை நிறுத்து',
    'human': 'ஒரு நபருடன் பேசவும்',
    'typing': 'தட்டச்சு செய்கிறது...',
    'ai': 'உதவியாளர்',
    'staff': 'ஆதரவு குழு',
    'system': 'அறிவிப்பு',
    'you': 'நீங்கள்',
    'error': 'ஏதோ தவறு நடந்தது. மீண்டும் முயற்சிக்கவும்.',
    'conversations': 'உரையாடல்கள்', // unreviewed
    'new_conversation': 'புதிய உரையாடல்', // unreviewed
    'no_conversations': 'இன்னும் உரையாடல்கள் இல்லை.', // unreviewed
    'back': 'பின்செல்', // unreviewed
    'retry': 'மீண்டும் முயற்சி', // unreviewed
    'failed': 'அனுப்பப்படவில்லை', // unreviewed
    'too_long': 'இந்தச் செய்தி மிக நீளமானது. வரம்பு {max} எழுத்துகள்.', // unreviewed
    'rate_limited': 'அதிகமான செய்திகள். {seconds} வினாடிகளில் மீண்டும் முயற்சிக்கவும்.', // unreviewed
    'walk_web': 'இதற்கான படிப்படியான வழிகாட்டி வலை பயன்பாட்டில் செயல்படும்.', // unreviewed
    'handed_off': 'ஆதரவு குழுவைச் சேர்ந்த ஒருவர் இங்கே பதிலளிப்பார்.', // unreviewed
    'resolved': 'இந்த உரையாடல் தீர்க்கப்பட்டது.', // unreviewed
    'offline': 'இணைப்பு இல்லை. மீண்டும் இணையத்தில் இணைந்ததும் "மீண்டும் முயற்சி" என்பதைத் தட்டவும்.', // unreviewed
    'reconnecting': 'மீண்டும் இணைக்கிறது...', // unreviewed
    'recording_too_large': 'இந்தப் பதிவு அனுப்ப மிகப் பெரியது.', // unreviewed
    'recording_too_long': 'இந்தப் பதிவு அனுப்ப மிக நீளமானது.', // unreviewed
    'play': 'இயக்கு', // unreviewed
    'pause': 'இடைநிறுத்து', // unreviewed
    'voice_unavailable': 'குரல் செய்திகள் கிடைக்கவில்லை.', // unreviewed
    'mic_denied': 'மைக்ரோஃபோன் அணுகல் முடக்கப்பட்டுள்ளது. குரல் செய்திகளை அனுப்ப உங்கள் சாதன அமைப்புகளில் அதை அனுமதிக்கவும்.', // unreviewed
    'status_open': 'திறந்துள்ளது', // unreviewed
    'status_pending': 'நிலுவையில்', // unreviewed
    'status_escalated': 'மேல்நிலைக்கு அனுப்பப்பட்டது', // unreviewed
    'status_resolved': 'தீர்க்கப்பட்டது', // unreviewed
    'status_closed': 'மூடப்பட்டது', // unreviewed
  },
  'ar': {
    'title': 'الدعم',
    'placeholder': 'اكتب رسالتك',
    'send': 'إرسال',
    'record': 'تسجيل رسالة صوتية',
    'stop': 'إيقاف التسجيل',
    'human': 'التحدث إلى شخص',
    'typing': 'يكتب...',
    'ai': 'المساعد',
    'staff': 'فريق الدعم',
    'system': 'إشعار',
    'you': 'أنت',
    'error': 'حدث خطأ ما. يرجى المحاولة مرة أخرى.',
    'conversations': 'المحادثات', // unreviewed
    'new_conversation': 'محادثة جديدة', // unreviewed
    'no_conversations': 'لا توجد محادثات بعد.', // unreviewed
    'back': 'رجوع', // unreviewed
    'retry': 'إعادة المحاولة', // unreviewed
    'failed': 'لم يتم الإرسال', // unreviewed
    'too_long': 'هذه الرسالة طويلة جدًا. الحد الأقصى {max} حرفًا.', // unreviewed
    'rate_limited': 'رسائل كثيرة جدًا. حاول مرة أخرى بعد {seconds} ثانية.', // unreviewed
    'walk_web': 'الدليل خطوة بخطوة لهذا يعمل في تطبيق الويب.', // unreviewed
    'handed_off': 'سيرد عليك هنا شخص من فريق الدعم.', // unreviewed
    'resolved': 'تم حل هذه المحادثة.', // unreviewed
    'offline': 'لا يوجد اتصال. اضغط «إعادة المحاولة» عندما تعود متصلًا بالإنترنت.', // unreviewed
    'reconnecting': 'جارٍ إعادة الاتصال...', // unreviewed
    'recording_too_large': 'هذا التسجيل كبير جدًا ولا يمكن إرساله.', // unreviewed
    'recording_too_long': 'هذا التسجيل طويل جدًا ولا يمكن إرساله.', // unreviewed
    'play': 'تشغيل', // unreviewed
    'pause': 'إيقاف مؤقت', // unreviewed
    'voice_unavailable': 'الرسائل الصوتية غير متاحة.', // unreviewed
    'mic_denied': 'الوصول إلى الميكروفون متوقف. اسمح به في إعدادات جهازك لإرسال رسائل صوتية.', // unreviewed
    'status_open': 'مفتوحة', // unreviewed
    'status_pending': 'قيد الانتظار', // unreviewed
    'status_escalated': 'تم التصعيد', // unreviewed
    'status_resolved': 'تم الحل', // unreviewed
    'status_closed': 'مغلقة', // unreviewed
  },
  'es': {
    'title': 'Soporte',
    'placeholder': 'Escriba su mensaje',
    'send': 'Enviar',
    'record': 'Grabar un mensaje de voz',
    'stop': 'Detener la grabación',
    'human': 'Hablar con una persona',
    'typing': 'Escribiendo...',
    'ai': 'Asistente',
    'staff': 'Equipo de soporte',
    'system': 'Aviso',
    'you': 'Usted',
    'error': 'Algo salió mal. Inténtelo de nuevo.',
    'conversations': 'Conversaciones', // unreviewed
    'new_conversation': 'Nueva conversación', // unreviewed
    'no_conversations': 'Todavía no hay conversaciones.', // unreviewed
    'back': 'Atrás', // unreviewed
    'retry': 'Reintentar', // unreviewed
    'failed': 'No enviado', // unreviewed
    'too_long': 'Este mensaje es demasiado largo. El límite es de {max} caracteres.', // unreviewed
    'rate_limited': 'Demasiados mensajes. Inténtelo de nuevo en {seconds} segundos.', // unreviewed
    'walk_web': 'La guía paso a paso para esto funciona en la aplicación web.', // unreviewed
    'handed_off': 'Una persona del equipo de soporte responderá aquí.', // unreviewed
    'resolved': 'Esta conversación está resuelta.', // unreviewed
    'offline': 'Sin conexión. Toque «Reintentar» cuando vuelva a estar en línea.', // unreviewed
    'reconnecting': 'Reconectando...', // unreviewed
    'recording_too_large': 'Esta grabación es demasiado grande para enviarla.', // unreviewed
    'recording_too_long': 'Esta grabación es demasiado larga para enviarla.', // unreviewed
    'play': 'Reproducir', // unreviewed
    'pause': 'Pausar', // unreviewed
    'voice_unavailable': 'Los mensajes de voz no están disponibles.', // unreviewed
    'mic_denied': 'El acceso al micrófono está desactivado. Permítalo en los ajustes del dispositivo para enviar mensajes de voz.', // unreviewed
    'status_open': 'Abierta', // unreviewed
    'status_pending': 'Pendiente', // unreviewed
    'status_escalated': 'Escalada', // unreviewed
    'status_resolved': 'Resuelta', // unreviewed
    'status_closed': 'Cerrada', // unreviewed
  },
  'de': {
    'title': 'Support',
    'placeholder': 'Nachricht eingeben',
    'send': 'Senden',
    'record': 'Sprachnachricht aufnehmen',
    'stop': 'Aufnahme beenden',
    'human': 'Mit einer Person sprechen',
    'typing': 'Schreibt...',
    'ai': 'Assistent',
    'staff': 'Support-Team',
    'system': 'Hinweis',
    'you': 'Sie',
    'error': 'Etwas ist schiefgelaufen. Bitte versuchen Sie es erneut.',
    'conversations': 'Unterhaltungen', // unreviewed
    'new_conversation': 'Neue Unterhaltung', // unreviewed
    'no_conversations': 'Noch keine Unterhaltungen.', // unreviewed
    'back': 'Zurück', // unreviewed
    'retry': 'Erneut versuchen', // unreviewed
    'failed': 'Nicht gesendet', // unreviewed
    'too_long': 'Diese Nachricht ist zu lang. Das Limit liegt bei {max} Zeichen.', // unreviewed
    'rate_limited': 'Zu viele Nachrichten. Bitte versuchen Sie es in {seconds} Sekunden erneut.', // unreviewed
    'walk_web': 'Die Schritt-für-Schritt-Anleitung dafür funktioniert in der Web-App.', // unreviewed
    'handed_off': 'Eine Person aus dem Support-Team wird hier antworten.', // unreviewed
    'resolved': 'Diese Unterhaltung ist gelöst.', // unreviewed
    'offline': 'Keine Verbindung. Tippen Sie auf „Erneut versuchen“, wenn Sie wieder online sind.', // unreviewed
    'reconnecting': 'Verbindung wird wiederhergestellt...', // unreviewed
    'recording_too_large': 'Diese Aufnahme ist zu groß zum Senden.', // unreviewed
    'recording_too_long': 'Diese Aufnahme ist zu lang zum Senden.', // unreviewed
    'play': 'Abspielen', // unreviewed
    'pause': 'Pause', // unreviewed
    'voice_unavailable': 'Sprachnachrichten sind nicht verfügbar.', // unreviewed
    'mic_denied': 'Der Mikrofonzugriff ist aus. Erlauben Sie ihn in den Geräteeinstellungen, um Sprachnachrichten zu senden.', // unreviewed
    'status_open': 'Offen', // unreviewed
    'status_pending': 'Ausstehend', // unreviewed
    'status_escalated': 'Eskaliert', // unreviewed
    'status_resolved': 'Gelöst', // unreviewed
    'status_closed': 'Geschlossen', // unreviewed
  },
};
