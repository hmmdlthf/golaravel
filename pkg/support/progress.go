package support

import (
	"context"
	"errors"
	"strings"

	"github.com/hmmdlthf/golaravel/pkg/ai"
)

// The kinds of Step.
const (
	StepThinking = "thinking" // reading the message; always the first step
	StepSearch   = "search"   // looking for a screen that fits
	StepScreen   = "screen"   // reading what is on a screen
	StepNotes    = "notes"    // looking in the knowledge base
	StepWalk     = "walk"     // getting a walkthrough ready
	StepRecord   = "record"   // writing down a bug or a request
	StepHandOff  = "hand_off" // passing the conversation to a person
	StepLookUp   = "look_up"  // a visitor's assistant looks something up on the website
)

// Step is one thing the assistant does before it answers. Label says it in
// the user's language. A step lasts until the next one, or the reply's text:
// after a tool the model still works with what it found.
type Step struct {
	Kind  string `json:"kind"`
	Label string `json:"label"`
}

// Progress is what a turn reports while it runs; see WithProgress. Exactly
// one field is set.
type Progress struct {
	Message *SupportMessage // the user's message was stored on Ticket
	Ticket  *Ticket         // set with Message

	Step  *Step  // the assistant started on this
	Text  string // the next piece of the reply
	Clear bool   // the text so far was not the reply yet: forget it
}

type progressKey struct{}

// WithProgress makes SendUserMessage and SendVoiceMessage call fn with what
// the assistant is doing and with its reply as it is written. fn is called in
// order and never at the same time, and holds the turn up until it returns.
// The stored reply the call returns is what counts: it can differ from the
// text reported, for one when the turn failed.
func WithProgress(ctx context.Context, fn func(Progress)) context.Context {
	return context.WithValue(ctx, progressKey{}, progressFunc(fn))
}

type progressFunc func(Progress)

func progressOf(ctx context.Context) progressFunc {
	fn, _ := ctx.Value(progressKey{}).(progressFunc)
	return fn
}

func (fn progressFunc) started(t *Ticket, m *SupportMessage) {
	if fn != nil {
		fn(Progress{Ticket: t, Message: m})
	}
}

func (fn progressFunc) step(s Step, lang string) {
	if fn != nil {
		if s.Label == "" {
			s.Label = stepLabel(s.Kind, lang)
		}
		fn(Progress{Step: &s})
	}
}

func (fn progressFunc) text(delta string) {
	if fn != nil && delta != "" {
		fn(Progress{Text: delta})
	}
}

func (fn progressFunc) clear() {
	if fn != nil {
		fn(Progress{Clear: true})
	}
}

// stepOf is what a tool call looks like to the user. ask_user is no step:
// the questions are the reply.
func (r *toolRun) stepOf(ctx context.Context, tc ai.ToolCall) (Step, bool) {
	if r.site != nil {
		switch tc.Name {
		case askTool.Name:
			return Step{}, false
		case contactTool.Name:
			return Step{Kind: StepRecord}, true
		}
		return Step{Kind: StepLookUp}, true
	}
	switch tc.Name {
	case "find_screen":
		return Step{Kind: StepSearch}, true
	case "screen_details":
		s := Step{Kind: StepScreen}
		if key, _ := tc.Args["screen"].(string); key != "" {
			if title := r.screenTitle(ctx, strings.TrimSpace(key)); title != "" {
				s.Label = stepScreenLabel(title, r.lang)
			}
		}
		return s, true
	case "search_knowledge":
		return Step{Kind: StepNotes}, true
	case "start_walk", "continue_walk":
		return Step{Kind: StepWalk}, true
	case "report_bug", "request_feature", "refuse_request":
		return Step{Kind: StepRecord}, true
	case "hand_to_human":
		return Step{Kind: StepHandOff}, true
	}
	return Step{}, false
}

// screenTitle is the title of a screen the user may open, or "". Only a
// title from the catalog is shown, never the words of the model.
func (r *toolRun) screenTitle(ctx context.Context, key string) string {
	c, ok := r.guide.(GuideCatalog)
	if !ok || progressOf(ctx) == nil {
		return ""
	}
	t, err := r.s.store.GetTicket(ctx, r.ticketID)
	if err != nil {
		return ""
	}
	for _, sc := range c.Catalog(ctx, t) {
		if sc.Key == key {
			return oneLine(sc.Title, maxOptionRunes)
		}
	}
	return ""
}

var errStopped = errors.New("support: stopped by the user")

// runningTurn is a turn StopReply can stop. It knows whose it is, so stopping
// needs no ticket: a new one may not be committed yet.
type runningTurn struct {
	userKey, tenantID string
	stop              context.CancelCauseFunc
}

// stoppable returns the context for a turn's calls to the model, which
// StopReply cancels. The caller holds the ticket lock, so a ticket has one
// turn at a time, and calls the function it gets when the turn is over.
func (s *Service) stoppable(ctx context.Context, t *Ticket) (context.Context, context.CancelCauseFunc) {
	ctx, cancel := context.WithCancelCause(ctx)
	turn := &runningTurn{userKey: t.UserKey, tenantID: t.TenantID, stop: cancel}
	s.turns.Store(t.ID, turn)
	return ctx, func(cause error) {
		s.turns.CompareAndDelete(t.ID, turn)
		cancel(cause)
	}
}

// StopReply stops the reply the assistant is writing on a ticket of this
// user. What it wrote so far is kept, followed by a notice that the user
// stopped it. It returns false when no reply of theirs is being written in
// this process.
func (s *Service) StopReply(ticketID, userKey, tenantID string) bool {
	v, ok := s.turns.Load(ticketID)
	if !ok {
		return false
	}
	turn := v.(*runningTurn)
	if turn.userKey != userKey || turn.tenantID != tenantID {
		return false
	}
	turn.stop(errStopped)
	return true
}

// turnStopped stores what the assistant had said when the user stopped it,
// and the notice that says so. It returns the first of the two.
func (s *Service) turnStopped(ctx context.Context, t *Ticket, run *toolRun, said string) (*SupportMessage, error) {
	if run.handedOff || (run.recorded && strings.TrimSpace(said) == "") {
		return s.turnFailed(ctx, t, run) // tells what was done already
	}
	said = strings.TrimSpace(said)
	if said == "" {
		return s.systemNotice(ctx, t, noticeStopped(run.lang), run.lang)
	}
	reply, err := s.aiReply(ctx, t, said, run.lang)
	if err == nil {
		_, err = s.systemNotice(ctx, t, noticeStopped(run.lang), run.lang)
	}
	return reply, err
}

func noticeStopped(lang string) string {
	return notice(map[string]string{
		"en": "You stopped this answer.",
		"si": "ඔබ මෙම පිළිතුර නැවැත්වීය.",        // unreviewed
		"ta": "இந்தப் பதிலை நிறுத்தினீர்கள்.",    // unreviewed
		"ar": "أوقفت هذا الرد.",                  // unreviewed
		"es": "Detuvo esta respuesta.",           // unreviewed
		"de": "Sie haben diese Antwort beendet.", // unreviewed
	}, lang)
}

// stepLabels say what a step does, in every language of the chat.
var stepLabels = map[string]map[string]string{
	StepThinking: {
		"en": "Thinking",
		"si": "සිතමින්",     // unreviewed
		"ta": "யோசிக்கிறது", // unreviewed
		"ar": "أفكّر",       // unreviewed
		"es": "Pensando",    // unreviewed
		"de": "Denkt nach",  // unreviewed
	},
	StepSearch: {
		"en": "Looking for the right screen",
		"si": "නිවැරදි තිරය සොයමින්",          // unreviewed
		"ta": "சரியான திரையைத் தேடுகிறது",     // unreviewed
		"ar": "أبحث عن الشاشة المناسبة",       // unreviewed
		"es": "Buscando la pantalla adecuada", // unreviewed
		"de": "Sucht die passende Seite",      // unreviewed
	},
	StepScreen: {
		"en": "Reading a screen",
		"si": "තිරයක් කියවමින්",         // unreviewed
		"ta": "ஒரு திரையைப் படிக்கிறது", // unreviewed
		"ar": "أقرأ شاشة",               // unreviewed
		"es": "Leyendo una pantalla",    // unreviewed
		"de": "Liest eine Seite",        // unreviewed
	},
	StepNotes: {
		"en": "Checking the help notes",
		"si": "උපකාරක සටහන් පරීක්ෂා කරමින්",      // unreviewed
		"ta": "உதவிக் குறிப்புகளைப் பார்க்கிறது", // unreviewed
		"ar": "أراجع ملاحظات المساعدة",           // unreviewed
		"es": "Consultando las notas de ayuda",   // unreviewed
		"de": "Sieht in den Hilfetexten nach",    // unreviewed
	},
	StepWalk: {
		"en": "Getting ready to show you the way",
		"si": "ඔබට මග පෙන්වීමට සූදානම් වෙමින්",        // unreviewed
		"ta": "உங்களுக்கு வழிகாட்டத் தயாராகிறது",      // unreviewed
		"ar": "أستعد لأدلّك على الطريق",               // unreviewed
		"es": "Preparándose para mostrarle el camino", // unreviewed
		"de": "Bereitet die Führung vor",              // unreviewed
	},
	StepRecord: {
		"en": "Writing it down for the team",
		"si": "කණ්ඩායම සඳහා සටහන් කරමින්",         // unreviewed
		"ta": "குழுவிற்காகக் குறித்துக்கொள்கிறது", // unreviewed
		"ar": "أدوّن ذلك للفريق",                  // unreviewed
		"es": "Anotándolo para el equipo",         // unreviewed
		"de": "Schreibt es für das Team auf",      // unreviewed
	},
	StepLookUp: {
		"en": "Looking it up",
		"si": "සොයා බලමින්",        // unreviewed
		"ta": "தேடிப் பார்க்கிறது", // unreviewed
		"ar": "أبحث عن ذلك",        // unreviewed
		"es": "Buscándolo",         // unreviewed
		"de": "Sieht nach",         // unreviewed
	},
	StepHandOff: {
		"en": "Passing you to a person",
		"si": "ඔබව පුද්ගලයෙකු වෙත යොමු කරමින්",   // unreviewed
		"ta": "உங்களை ஒரு நபரிடம் ஒப்படைக்கிறது", // unreviewed
		"ar": "أحوّلك إلى شخص",                   // unreviewed
		"es": "Pasándole con una persona",        // unreviewed
		"de": "Leitet Sie an eine Person weiter", // unreviewed
	},
}

func stepLabel(kind, lang string) string { return notice(stepLabels[kind], lang) }

// stepScreenLabel is the label of StepScreen with the screen's title.
func stepScreenLabel(title, lang string) string {
	return strings.ReplaceAll(notice(map[string]string{
		"en": "Reading the {title} screen",
		"si": "{title} තිරය කියවමින්",       // unreviewed
		"ta": "{title} திரையைப் படிக்கிறது", // unreviewed
		"ar": "أقرأ شاشة {title}",           // unreviewed
		"es": "Leyendo la pantalla {title}", // unreviewed
		"de": "Liest die Seite {title}",     // unreviewed
	}, lang), "{title}", title)
}
