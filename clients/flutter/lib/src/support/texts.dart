// The support chat's texts in its six languages. What the web widget says too
// is copied from widgetTexts in pkg/support/widget.templ; non-English texts
// are marked `// unreviewed` until a native speaker checks them.

/// The languages the support chat is written in.
const supportLanguages = ['en', 'si', 'ta', 'ar', 'es', 'de'];

/// Whether [lang] is written right to left.
bool isRtlLanguage(String lang) => lang == 'ar';

/// The text [key] in [lang]; English when [lang] or the key is unknown.
/// `too_long` holds `{max}`, `rate_limited` `{seconds}`, `step_of` `{step}`
/// and `{steps}`, `question_of` `{n}` and `{total}`, `reason` `{reason}`,
/// `worked` `{time}` and `{steps}`, and the `_one` and `_other` counts `{n}`.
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
    'ai': 'Assistant',
    'staff': 'Support team',
    'system': 'Notice',
    'you': 'You',
    'error': 'Something went wrong. Please try again.',
    'conversations': 'Earlier chats',
    'new_conversation': 'New chat',
    'no_conversations': 'No earlier chats.',
    'back': 'Back',
    'retry': 'Try again',
    'failed': 'Not sent',
    'too_long': 'This message is too long. The limit is {max} characters.',
    'rate_limited': 'Too many messages. Try again in {seconds} seconds.',
    'walk_web': 'The step-by-step guide for this works in the web app.',
    'resolved': 'This conversation is resolved.',
    'offline': 'No connection. Tap Try again when you are back online.',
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
    'requests': 'Requests',
    'no_requests': 'Nothing requested yet. Report a problem or ask for a feature in a conversation, and follow it here.',
    'refresh': 'Refresh',
    'bug': 'Problem',
    'feature': 'Feature',
    'open_conversation': 'Open the conversation',
    'step_of': 'Step {step} of {steps}',
    'step_1': 'Sent',
    'step_2': 'With the developers',
    'step_3': 'Planned',
    'step_4': 'In progress',
    'step_5': 'Done',
    'request_pending': 'Waiting for approval',
    'request_quoted': 'Price offered',
    'request_agreed': 'Price agreed',
    'request_rejected': 'Declined',
    'reason': 'Reason: {reason}',
    'question_of': 'Question {n} of {total}',
    'skip': 'Skip',
    'next': 'Next',
    'dismiss': 'Close the questions',
    'own_answer': 'Type your own answer',
    'no_answer': '(no answer)',
    'choose_several': 'Choose one or more',
    'tick_sent': 'Sent',
    'tick_delivered': 'Delivered',
    'tick_read': 'Seen',
    'thinking': 'Thinking',
    'stop_reply': 'Stop',
    'jump': 'Jump to the newest',
    'hello': 'What are you looking for?',
    'intro': 'Ask anything about this app. A person can take over when you need one.',
    'worked': 'Worked for {time}, {steps}',
    'second_one': '{n} second',
    'second_other': '{n} seconds',
    'step_one': '{n} step',
    'step_other': '{n} steps',
    'copy': 'Copy',
    'copied': 'Copied',
    'again': 'Ask again',
    'no_reply': 'The answer didn’t arrive',
    'stopped': 'You stopped this answer.',
    'bigger': 'Make bigger',
    'smaller': 'Make smaller',
    'close': 'Close',
    'dropped': 'The connection dropped. Your question is kept.',
  },
  'si': {
    'title': 'සහාය',
    'placeholder': 'ඔබගේ පණිවිඩය ටයිප් කරන්න',
    'send': 'යවන්න',
    'record': 'හඬ පණිවිඩයක් පටිගත කරන්න',
    'stop': 'පටිගත කිරීම නවත්වන්න',
    'human': 'පුද්ගලයෙකු සමඟ කතා කරන්න',
    'ai': 'සහායක',
    'staff': 'සහාය කණ්ඩායම',
    'system': 'දැනුම්දීම',
    'you': 'ඔබ',
    'error': 'යම් දෝෂයක් සිදු විය. කරුණාකර නැවත උත්සාහ කරන්න.',
    'conversations': 'පෙර සංවාද', // unreviewed
    'new_conversation': 'නව සංවාදයක්', // unreviewed
    'no_conversations': 'පෙර සංවාද නැත.', // unreviewed
    'back': 'ආපසු', // unreviewed
    'retry': 'නැවත උත්සාහ කරන්න', // unreviewed
    'failed': 'යැවුණේ නැත', // unreviewed
    'too_long': 'මෙම පණිවිඩය දිග වැඩිය. උපරිමය අක්ෂර {max} කි.', // unreviewed
    'rate_limited': 'පණිවිඩ වැඩියි. තත්පර {seconds} කින් නැවත උත්සාහ කරන්න.', // unreviewed
    'walk_web': 'මේ සඳහා පියවරෙන් පියවර මාර්ගෝපදේශය වෙබ් යෙදුමේ ක්‍රියා කරයි.', // unreviewed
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
    'requests': 'ඉල්ලීම්', // unreviewed
    'no_requests': 'තවම ඉල්ලීම් නැත. සංවාදයකදී ගැටලුවක් වාර්තා කරන්න හෝ විශේෂාංගයක් ඉල්ලන්න, එහි ප්‍රගතිය මෙහි බලන්න.', // unreviewed
    'refresh': 'නැවුම් කරන්න', // unreviewed
    'bug': 'ගැටලුව', // unreviewed
    'feature': 'විශේෂාංගය', // unreviewed
    'open_conversation': 'සංවාදය විවෘත කරන්න', // unreviewed
    'step_of': 'පියවර {step} / {steps}', // unreviewed
    'step_1': 'යවන ලදි', // unreviewed
    'step_2': 'සංවර්ධකයන් සමඟ', // unreviewed
    'step_3': 'සැලසුම් කර ඇත', // unreviewed
    'step_4': 'වැඩ කරමින්', // unreviewed
    'step_5': 'අවසන්', // unreviewed
    'request_pending': 'අනුමැතිය අපේක්ෂාවෙන්', // unreviewed
    'request_quoted': 'මිලක් ඉදිරිපත් කර ඇත', // unreviewed
    'request_agreed': 'මිල එකඟයි', // unreviewed
    'request_rejected': 'ප්‍රතික්ෂේප කළා', // unreviewed
    'reason': 'හේතුව: {reason}', // unreviewed
    'question_of': 'ප්‍රශ්නය {n} / {total}', // unreviewed
    'skip': 'මඟ හරින්න', // unreviewed
    'next': 'ඊළඟ', // unreviewed
    'dismiss': 'ප්‍රශ්න වසන්න', // unreviewed
    'own_answer': 'ඔබේම පිළිතුරක් ටයිප් කරන්න', // unreviewed
    'no_answer': '(පිළිතුරක් නැත)', // unreviewed
    'choose_several': 'එකක් හෝ කිහිපයක් තෝරන්න', // unreviewed
    'tick_sent': 'යැව්වා', // unreviewed
    'tick_delivered': 'ලැබුණා', // unreviewed
    'tick_read': 'දැක්කා', // unreviewed
    'thinking': 'සිතමින්', // unreviewed
    'stop_reply': 'නවත්වන්න', // unreviewed
    'jump': 'නවතම පණිවිඩයට යන්න', // unreviewed
    'hello': 'ඔබ සොයන්නේ කුමක්ද?', // unreviewed
    'intro': 'මෙම යෙදුම ගැන ඕනෑම දෙයක් අසන්න. අවශ්‍ය විට පුද්ගලයෙකුට භාර ගත හැක.', // unreviewed
    'worked': '{time} වැඩ කළා, {steps}', // unreviewed
    'second_one': 'තත්පර {n}ක්', // unreviewed
    'second_other': 'තත්පර {n}ක්', // unreviewed
    'step_one': 'පියවර {n}', // unreviewed
    'step_other': 'පියවර {n}', // unreviewed
    'copy': 'පිටපත් කරන්න', // unreviewed
    'copied': 'පිටපත් කළා', // unreviewed
    'again': 'නැවත අසන්න', // unreviewed
    'no_reply': 'පිළිතුර ලැබුණේ නැත', // unreviewed
    'stopped': 'ඔබ මෙම පිළිතුර නැවැත්වීය.', // unreviewed
    'bigger': 'විශාල කරන්න', // unreviewed
    'smaller': 'කුඩා කරන්න', // unreviewed
    'close': 'වසන්න', // unreviewed
    'dropped': 'සම්බන්ධතාව බිඳ වැටුණි. ඔබගේ ප්‍රශ්නය තබා ඇත.', // unreviewed
  },
  'ta': {
    'title': 'ஆதரவு',
    'placeholder': 'உங்கள் செய்தியை தட்டச்சு செய்யவும்',
    'send': 'அனுப்பு',
    'record': 'குரல் செய்தியை பதிவு செய்யவும்',
    'stop': 'பதிவை நிறுத்து',
    'human': 'ஒரு நபருடன் பேசவும்',
    'ai': 'உதவியாளர்',
    'staff': 'ஆதரவு குழு',
    'system': 'அறிவிப்பு',
    'you': 'நீங்கள்',
    'error': 'ஏதோ தவறு நடந்தது. மீண்டும் முயற்சிக்கவும்.',
    'conversations': 'முந்தைய உரையாடல்கள்', // unreviewed
    'new_conversation': 'புதிய உரையாடல்', // unreviewed
    'no_conversations': 'முந்தைய உரையாடல்கள் இல்லை.', // unreviewed
    'back': 'பின்செல்', // unreviewed
    'retry': 'மீண்டும் முயற்சி', // unreviewed
    'failed': 'அனுப்பப்படவில்லை', // unreviewed
    'too_long': 'இந்தச் செய்தி மிக நீளமானது. வரம்பு {max} எழுத்துகள்.', // unreviewed
    'rate_limited': 'அதிகமான செய்திகள். {seconds} வினாடிகளில் மீண்டும் முயற்சிக்கவும்.', // unreviewed
    'walk_web': 'இதற்கான படிப்படியான வழிகாட்டி வலை பயன்பாட்டில் செயல்படும்.', // unreviewed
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
    'requests': 'கோரிக்கைகள்', // unreviewed
    'no_requests': 'இன்னும் கோரிக்கைகள் இல்லை. உரையாடலில் ஒரு சிக்கலைத் தெரிவிக்கவும் அல்லது ஒரு அம்சத்தைக் கேட்கவும், அதன் முன்னேற்றத்தை இங்கே பார்க்கவும்.', // unreviewed
    'refresh': 'புதுப்பி', // unreviewed
    'bug': 'சிக்கல்', // unreviewed
    'feature': 'அம்சம்', // unreviewed
    'open_conversation': 'உரையாடலைத் திற', // unreviewed
    'step_of': 'படி {step} / {steps}', // unreviewed
    'step_1': 'அனுப்பப்பட்டது', // unreviewed
    'step_2': 'டெவலப்பர்களிடம்', // unreviewed
    'step_3': 'திட்டமிடப்பட்டது', // unreviewed
    'step_4': 'வேலை நடக்கிறது', // unreviewed
    'step_5': 'முடிந்தது', // unreviewed
    'request_pending': 'ஒப்புதலுக்காகக் காத்திருக்கிறது', // unreviewed
    'request_quoted': 'விலை வழங்கப்பட்டது', // unreviewed
    'request_agreed': 'விலை ஒப்புக்கொள்ளப்பட்டது', // unreviewed
    'request_rejected': 'நிராகரிக்கப்பட்டது', // unreviewed
    'reason': 'காரணம்: {reason}', // unreviewed
    'question_of': 'கேள்வி {n} / {total}', // unreviewed
    'skip': 'தவிர்', // unreviewed
    'next': 'அடுத்து', // unreviewed
    'dismiss': 'கேள்விகளை மூடு', // unreviewed
    'own_answer': 'உங்கள் சொந்த பதிலை எழுதவும்', // unreviewed
    'no_answer': '(பதில் இல்லை)', // unreviewed
    'choose_several': 'ஒன்று அல்லது அதற்கு மேற்பட்டவற்றைத் தேர்ந்தெடுக்கவும்', // unreviewed
    'tick_sent': 'அனுப்பப்பட்டது', // unreviewed
    'tick_delivered': 'கிடைத்தது', // unreviewed
    'tick_read': 'பார்க்கப்பட்டது', // unreviewed
    'thinking': 'யோசிக்கிறது', // unreviewed
    'stop_reply': 'நிறுத்து', // unreviewed
    'jump': 'புதியதற்குச் செல்', // unreviewed
    'hello': 'நீங்கள் எதைத் தேடுகிறீர்கள்?', // unreviewed
    'intro': 'இந்தச் செயலியைப் பற்றி எதையும் கேளுங்கள். தேவைப்படும்போது ஒரு நபர் பொறுப்பேற்பார்.', // unreviewed
    'worked': '{time} வேலை செய்தது, {steps}', // unreviewed
    'second_one': '{n} வினாடி', // unreviewed
    'second_other': '{n} வினாடிகள்', // unreviewed
    'step_one': '{n} படி', // unreviewed
    'step_other': '{n} படிகள்', // unreviewed
    'copy': 'நகலெடு', // unreviewed
    'copied': 'நகலெடுக்கப்பட்டது', // unreviewed
    'again': 'மீண்டும் கேள்', // unreviewed
    'no_reply': 'பதில் வரவில்லை', // unreviewed
    'stopped': 'இந்தப் பதிலை நிறுத்தினீர்கள்.', // unreviewed
    'bigger': 'பெரிதாக்கு', // unreviewed
    'smaller': 'சிறிதாக்கு', // unreviewed
    'close': 'மூடு', // unreviewed
    'dropped': 'இணைப்பு துண்டிக்கப்பட்டது. உங்கள் கேள்வி பாதுகாக்கப்பட்டுள்ளது.', // unreviewed
  },
  'ar': {
    'title': 'الدعم',
    'placeholder': 'اكتب رسالتك',
    'send': 'إرسال',
    'record': 'تسجيل رسالة صوتية',
    'stop': 'إيقاف التسجيل',
    'human': 'التحدث إلى شخص',
    'ai': 'المساعد',
    'staff': 'فريق الدعم',
    'system': 'إشعار',
    'you': 'أنت',
    'error': 'حدث خطأ ما. يرجى المحاولة مرة أخرى.',
    'conversations': 'المحادثات السابقة', // unreviewed
    'new_conversation': 'محادثة جديدة', // unreviewed
    'no_conversations': 'لا توجد محادثات سابقة.', // unreviewed
    'back': 'رجوع', // unreviewed
    'retry': 'إعادة المحاولة', // unreviewed
    'failed': 'لم يتم الإرسال', // unreviewed
    'too_long': 'هذه الرسالة طويلة جدًا. الحد الأقصى {max} حرفًا.', // unreviewed
    'rate_limited': 'رسائل كثيرة جدًا. حاول مرة أخرى بعد {seconds} ثانية.', // unreviewed
    'walk_web': 'الدليل خطوة بخطوة لهذا يعمل في تطبيق الويب.', // unreviewed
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
    'requests': 'الطلبات', // unreviewed
    'no_requests': 'لا توجد طلبات بعد. أبلغ عن مشكلة أو اطلب ميزة في محادثة وتابعها هنا.', // unreviewed
    'refresh': 'تحديث', // unreviewed
    'bug': 'مشكلة', // unreviewed
    'feature': 'ميزة', // unreviewed
    'open_conversation': 'فتح المحادثة', // unreviewed
    'step_of': 'الخطوة {step} من {steps}', // unreviewed
    'step_1': 'أُرسل', // unreviewed
    'step_2': 'لدى المطوّرين', // unreviewed
    'step_3': 'مخطط له', // unreviewed
    'step_4': 'قيد التنفيذ', // unreviewed
    'step_5': 'تم', // unreviewed
    'request_pending': 'بانتظار الموافقة', // unreviewed
    'request_quoted': 'عُرض سعر', // unreviewed
    'request_agreed': 'تم الاتفاق على السعر', // unreviewed
    'request_rejected': 'مرفوض', // unreviewed
    'reason': 'السبب: {reason}', // unreviewed
    'question_of': 'السؤال {n} من {total}', // unreviewed
    'skip': 'تخطٍّ', // unreviewed
    'next': 'التالي', // unreviewed
    'dismiss': 'إغلاق الأسئلة', // unreviewed
    'own_answer': 'اكتب إجابتك', // unreviewed
    'no_answer': '(بلا إجابة)', // unreviewed
    'choose_several': 'اختر واحدًا أو أكثر', // unreviewed
    'tick_sent': 'أُرسلت', // unreviewed
    'tick_delivered': 'وصلت', // unreviewed
    'tick_read': 'شوهدت', // unreviewed
    'thinking': 'أفكّر', // unreviewed
    'stop_reply': 'إيقاف', // unreviewed
    'jump': 'الانتقال إلى الأحدث', // unreviewed
    'hello': 'عمّ تبحث؟', // unreviewed
    'intro': 'اسأل عن أي شيء في هذا التطبيق. ويمكن لشخص أن يتولى المحادثة عند الحاجة.', // unreviewed
    'worked': 'المدة: {time}، {steps}', // unreviewed
    'second_one': '{n} ث', // unreviewed
    'second_other': '{n} ث', // unreviewed
    'step_one': 'الخطوات: {n}', // unreviewed
    'step_other': 'الخطوات: {n}', // unreviewed
    'copy': 'نسخ', // unreviewed
    'copied': 'تم النسخ', // unreviewed
    'again': 'اسأل مرة أخرى', // unreviewed
    'no_reply': 'لم يصل الرد', // unreviewed
    'stopped': 'أوقفت هذا الرد.', // unreviewed
    'bigger': 'تكبير', // unreviewed
    'smaller': 'تصغير', // unreviewed
    'close': 'إغلاق', // unreviewed
    'dropped': 'انقطع الاتصال. سؤالك محفوظ.', // unreviewed
  },
  'es': {
    'title': 'Soporte',
    'placeholder': 'Escriba su mensaje',
    'send': 'Enviar',
    'record': 'Grabar un mensaje de voz',
    'stop': 'Detener la grabación',
    'human': 'Hablar con una persona',
    'ai': 'Asistente',
    'staff': 'Equipo de soporte',
    'system': 'Aviso',
    'you': 'Usted',
    'error': 'Algo salió mal. Inténtelo de nuevo.',
    'conversations': 'Conversaciones anteriores', // unreviewed
    'new_conversation': 'Nueva conversación', // unreviewed
    'no_conversations': 'No hay conversaciones anteriores.', // unreviewed
    'back': 'Atrás', // unreviewed
    'retry': 'Reintentar', // unreviewed
    'failed': 'No enviado', // unreviewed
    'too_long': 'Este mensaje es demasiado largo. El límite es de {max} caracteres.', // unreviewed
    'rate_limited': 'Demasiados mensajes. Inténtelo de nuevo en {seconds} segundos.', // unreviewed
    'walk_web': 'La guía paso a paso para esto funciona en la aplicación web.', // unreviewed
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
    'requests': 'Solicitudes', // unreviewed
    'no_requests': 'Todavía no hay solicitudes. Informe de un problema o pida una función en una conversación y sígala aquí.', // unreviewed
    'refresh': 'Actualizar', // unreviewed
    'bug': 'Problema', // unreviewed
    'feature': 'Función', // unreviewed
    'open_conversation': 'Abrir la conversación', // unreviewed
    'step_of': 'Paso {step} de {steps}', // unreviewed
    'step_1': 'Enviada', // unreviewed
    'step_2': 'Con los desarrolladores', // unreviewed
    'step_3': 'Planificada', // unreviewed
    'step_4': 'En curso', // unreviewed
    'step_5': 'Hecha', // unreviewed
    'request_pending': 'Esperando aprobación', // unreviewed
    'request_quoted': 'Precio ofrecido', // unreviewed
    'request_agreed': 'Precio acordado', // unreviewed
    'request_rejected': 'Rechazada', // unreviewed
    'reason': 'Motivo: {reason}', // unreviewed
    'question_of': 'Pregunta {n} de {total}', // unreviewed
    'skip': 'Omitir', // unreviewed
    'next': 'Siguiente', // unreviewed
    'dismiss': 'Cerrar las preguntas', // unreviewed
    'own_answer': 'Escriba su propia respuesta', // unreviewed
    'no_answer': '(sin respuesta)', // unreviewed
    'choose_several': 'Elija una o varias', // unreviewed
    'tick_sent': 'Enviado', // unreviewed
    'tick_delivered': 'Entregado', // unreviewed
    'tick_read': 'Visto', // unreviewed
    'thinking': 'Pensando', // unreviewed
    'stop_reply': 'Detener', // unreviewed
    'jump': 'Ir a lo más reciente', // unreviewed
    'hello': '¿Qué está buscando?', // unreviewed
    'intro': 'Pregunte lo que quiera sobre esta aplicación. Una persona puede atenderle cuando lo necesite.', // unreviewed
    'worked': 'Trabajó {time}, {steps}', // unreviewed
    'second_one': '{n} segundo', // unreviewed
    'second_other': '{n} segundos', // unreviewed
    'step_one': '{n} paso', // unreviewed
    'step_other': '{n} pasos', // unreviewed
    'copy': 'Copiar', // unreviewed
    'copied': 'Copiado', // unreviewed
    'again': 'Preguntar de nuevo', // unreviewed
    'no_reply': 'La respuesta no llegó', // unreviewed
    'stopped': 'Detuvo esta respuesta.', // unreviewed
    'bigger': 'Ampliar', // unreviewed
    'smaller': 'Reducir', // unreviewed
    'close': 'Cerrar', // unreviewed
    'dropped': 'Se perdió la conexión. Su pregunta se conserva.', // unreviewed
  },
  'de': {
    'title': 'Support',
    'placeholder': 'Nachricht eingeben',
    'send': 'Senden',
    'record': 'Sprachnachricht aufnehmen',
    'stop': 'Aufnahme beenden',
    'human': 'Mit einer Person sprechen',
    'ai': 'Assistent',
    'staff': 'Support-Team',
    'system': 'Hinweis',
    'you': 'Sie',
    'error': 'Etwas ist schiefgelaufen. Bitte versuchen Sie es erneut.',
    'conversations': 'Frühere Unterhaltungen', // unreviewed
    'new_conversation': 'Neue Unterhaltung', // unreviewed
    'no_conversations': 'Keine früheren Unterhaltungen.', // unreviewed
    'back': 'Zurück', // unreviewed
    'retry': 'Erneut versuchen', // unreviewed
    'failed': 'Nicht gesendet', // unreviewed
    'too_long': 'Diese Nachricht ist zu lang. Das Limit liegt bei {max} Zeichen.', // unreviewed
    'rate_limited': 'Zu viele Nachrichten. Bitte versuchen Sie es in {seconds} Sekunden erneut.', // unreviewed
    'walk_web': 'Die Schritt-für-Schritt-Anleitung dafür funktioniert in der Web-App.', // unreviewed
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
    'requests': 'Anfragen', // unreviewed
    'no_requests': 'Noch keine Anfragen. Melden Sie in einer Unterhaltung ein Problem oder wünschen Sie eine Funktion und verfolgen Sie sie hier.', // unreviewed
    'refresh': 'Aktualisieren', // unreviewed
    'bug': 'Problem', // unreviewed
    'feature': 'Funktion', // unreviewed
    'open_conversation': 'Unterhaltung öffnen', // unreviewed
    'step_of': 'Schritt {step} von {steps}', // unreviewed
    'step_1': 'Gesendet', // unreviewed
    'step_2': 'Bei den Entwicklern', // unreviewed
    'step_3': 'Geplant', // unreviewed
    'step_4': 'In Arbeit', // unreviewed
    'step_5': 'Fertig', // unreviewed
    'request_pending': 'Wartet auf Freigabe', // unreviewed
    'request_quoted': 'Preis angeboten', // unreviewed
    'request_agreed': 'Preis vereinbart', // unreviewed
    'request_rejected': 'Abgelehnt', // unreviewed
    'reason': 'Grund: {reason}', // unreviewed
    'question_of': 'Frage {n} von {total}', // unreviewed
    'skip': 'Überspringen', // unreviewed
    'next': 'Weiter', // unreviewed
    'dismiss': 'Fragen schließen', // unreviewed
    'own_answer': 'Eigene Antwort eingeben', // unreviewed
    'no_answer': '(keine Antwort)', // unreviewed
    'choose_several': 'Wählen Sie eine oder mehrere', // unreviewed
    'tick_sent': 'Gesendet', // unreviewed
    'tick_delivered': 'Zugestellt', // unreviewed
    'tick_read': 'Gesehen', // unreviewed
    'thinking': 'Denkt nach', // unreviewed
    'stop_reply': 'Stoppen', // unreviewed
    'jump': 'Zum Neuesten springen', // unreviewed
    'hello': 'Was suchen Sie?', // unreviewed
    'intro': 'Fragen Sie alles zu dieser App. Bei Bedarf übernimmt eine Person.', // unreviewed
    'worked': 'Arbeitete {time}, {steps}', // unreviewed
    'second_one': '{n} Sekunde', // unreviewed
    'second_other': '{n} Sekunden', // unreviewed
    'step_one': '{n} Schritt', // unreviewed
    'step_other': '{n} Schritte', // unreviewed
    'copy': 'Kopieren', // unreviewed
    'copied': 'Kopiert', // unreviewed
    'again': 'Erneut fragen', // unreviewed
    'no_reply': 'Die Antwort ist nicht angekommen', // unreviewed
    'stopped': 'Sie haben diese Antwort beendet.', // unreviewed
    'bigger': 'Vergrößern', // unreviewed
    'smaller': 'Verkleinern', // unreviewed
    'close': 'Schließen', // unreviewed
    'dropped': 'Die Verbindung brach ab. Ihre Frage ist gespeichert.', // unreviewed
  },
};
