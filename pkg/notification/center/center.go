// Package center is the one gate that everything an app tells people goes
// through. The app says what happened; the center knows which kinds of
// notifications there are, who each kind is for, and on which channels (the
// bell in the app, email, WhatsApp, SMS, push) each person wants it. It keeps
// what was told, writes in each person's language and tries failed messages
// again.
//
//	c.Notify(ctx, center.Notice{Type: "order.placed", Key: orderID,
//	    Values: map[string]string{"number": "1042", "customer": "Kamal"},
//	    Link:   "orders/" + orderID + "/view"},
//	    center.To{Audience: "shop", Owner: shopID})
//
// See docs/notification-center.md.
package center

import (
	"cmp"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/database"
)

// InApp is the channel of the bell. Every center has it.
const InApp = "app"

// Levels of a type: the colour of its notifications.
const (
	Info    = "info"
	Success = "success"
	Warning = "warning"
	Danger  = "danger"
)

// Type is one kind of notification. Its wording is English, with {values};
// Options.Words translates it before the values are put in.
type Type struct {
	// Key never changes: "order.placed".
	Key string
	// Group, Name and Description are how people see it in the settings.
	Group, Name, Description string
	Level                    string // Info when empty
	// Title and Body are what is told: "New order {number}".
	Title, Body string
	// Action is the button that opens the link ("Open it" when empty).
	Action string
	// Routes are who it is for. An audience without a route is never told.
	Routes []Route
}

// Route is who a type goes to, and where.
type Route struct {
	Audience string `json:"-"`
	// On are the channels it is sent on unless someone chooses otherwise.
	On []string `json:"on"`
	// Also are channels people may switch on.
	Also []string `json:"also,omitempty"`
	// Always are channels nobody can switch off.
	Always []string `json:"always,omitempty"`
	// Off stops it for the whole audience. Always wins.
	Off bool `json:"off,omitempty"`
	// Permission is what people need to be told. Audience.People gets it.
	Permission string `json:"-"`
}

// offers reports whether people can have the channel at all.
func (r Route) offers(channel string) bool {
	return slices.Contains(r.Always, channel) || !r.Off && (slices.Contains(r.On, channel) || slices.Contains(r.Also, channel))
}

// Person is someone who can be told something.
type Person struct {
	ID, Name, Email, Phone string
	// Locale is the language they read ("" English).
	Locale string
}

// To is who to tell: everybody of an audience who belongs to Owner.
type To struct {
	Audience string
	// Owner is whose people they are, such as a shop's id ("": the app's own).
	Owner string
	// People limits it to these ids.
	People []string
	// Permission is what they need. Notify takes it from the type's route.
	Permission string
}

// Audience is a group of people with a bell of their own: a shop's staff, the
// people who run the app, partners.
type Audience struct {
	Key, Label string
	// People finds who is told. They must have to.Permission when it isn't
	// empty, and be one of to.People when that isn't empty.
	People func(ctx context.Context, to To) ([]Person, error)
	// URL makes the full address of a notice's link, for messages outside the
	// app. nil: those have no link.
	URL func(ctx context.Context, to To, link string) string
	// Sender is the name messages come from. Optional.
	Sender func(ctx context.Context, to To) Sender
}

// Sender is who a message is from.
type Sender struct {
	Name string
	// Mailbox is the owner whose own email account sends it (pkg/mailboxes;
	// "": the app's).
	Mailbox string
}

// Notice is something that happened.
type Notice struct {
	Type string
	// Key makes sure people are told once about the same thing, however often
	// Notify is called. Empty: always tell.
	Key string
	// Values fill the type's wording as they are. Words are translated first,
	// for values that are wording themselves.
	Values, Words map[string]string
	// Details is what somebody wrote. It is quoted and never translated.
	Details string
	// Link is a path of the audience's panel, "orders/5/view".
	Link string
	// Except is a person's id who isn't told, such as who did it.
	Except string
}

// Options configure New. DB and Audiences are required.
type Options struct {
	DB      *sql.DB
	Dialect database.Dialect // SQLite when empty
	// Prefix goes in front of the tables' names.
	Prefix    string
	Types     []Type
	Audiences []Audience
	// Channels are those besides the bell. Only what can really send belongs
	// here: people see these in their settings.
	Channels []Channel
	// Words translates English wording (translation.Phrases.Translate).
	Words func(locale, english string) string
	// Greeting is an email's first line, such as "Hello {name},". It is
	// left out for someone without a name (empty: no greeting).
	Greeting string
	// Keep is how long notifications are kept (default 180 days).
	Keep time.Duration
	// Tries is how often a message is tried (default 5).
	Tries  int
	Logger *slog.Logger
	Now    func() time.Time
}

// Center is the gate.
type Center struct {
	o         Options
	types     map[string]*Type
	order     []string
	audiences map[string]*Audience
	channels  []Channel
	tables    struct{ types, choices, notes, sends string }
	kick      chan struct{}
}

var (
	placeholder = regexp.MustCompile(`\{([a-z][a-z0-9_]*)\}`)
	// ErrNotFound is returned for a notification, type or message that
	// doesn't exist, or isn't theirs.
	ErrNotFound = errors.New("center: not found")
)

// New checks the options. Call Sync (after Migrate, or your own migration)
// before the first Notify.
func New(o Options) (*Center, error) {
	if o.DB == nil || len(o.Audiences) == 0 {
		return nil, errors.New("center: Options.DB and Options.Audiences are required")
	}
	o.Dialect = cmp.Or(o.Dialect, database.SQLite)
	o.Keep = cmp.Or(o.Keep, 180*24*time.Hour)
	o.Tries = cmp.Or(o.Tries, 5)
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Logger == nil {
		o.Logger = slog.Default()
	}
	if o.Words == nil {
		o.Words = func(_, english string) string { return english }
	}
	c := &Center{o: o, types: map[string]*Type{}, audiences: map[string]*Audience{}, kick: make(chan struct{}, 1)}
	c.tables.types, c.tables.choices = o.Prefix+"notification_types", o.Prefix+"notification_choices"
	c.tables.notes, c.tables.sends = o.Prefix+"notifications", o.Prefix+"notification_sends"
	if !database.ValidIdentifier(c.tables.choices) {
		return nil, fmt.Errorf("center: invalid table prefix %q", o.Prefix)
	}
	for i := range o.Audiences {
		a := &o.Audiences[i]
		if a.Key == "" || a.People == nil || c.audiences[a.Key] != nil {
			return nil, fmt.Errorf("center: audience %q needs a key of its own and People", a.Key)
		}
		c.audiences[a.Key] = a
	}
	for _, ch := range o.Channels {
		key := ch.Info().Key
		if key == "" || key == InApp || c.channel(key) != nil {
			return nil, fmt.Errorf("center: channel %q needs a key of its own", key)
		}
		c.channels = append(c.channels, ch)
	}
	for _, t := range o.Types {
		if err := c.add(t); err != nil {
			return nil, err
		}
	}
	return c, nil
}

func (c *Center) add(t Type) error {
	if t.Key == "" || t.Name == "" || t.Title == "" || c.types[t.Key] != nil {
		return fmt.Errorf("center: type %q needs a key of its own, a name and a title", t.Key)
	}
	t.Level, t.Action = cmp.Or(t.Level, Info), cmp.Or(t.Action, "Open it")
	if !slices.Contains([]string{Info, Success, Warning, Danger}, t.Level) {
		return fmt.Errorf("center: type %q has an unknown level %q", t.Key, t.Level)
	}
	seen := map[string]bool{}
	for _, r := range t.Routes {
		if c.audiences[r.Audience] == nil || seen[r.Audience] {
			return fmt.Errorf("center: type %q: audience %q is unknown or there twice", t.Key, r.Audience)
		}
		seen[r.Audience] = true
	}
	if len(t.Routes) == 0 {
		return fmt.Errorf("center: type %q is for nobody", t.Key)
	}
	t.Routes = slices.Clone(t.Routes)
	c.types[t.Key] = &t
	c.order = append(c.order, t.Key)
	return nil
}

func (c *Center) channel(key string) Channel {
	for _, ch := range c.channels {
		if ch.Info().Key == key {
			return ch
		}
	}
	return nil
}

// Channels are the bell and everything connected besides it.
func (c *Center) Channels() []ChannelInfo {
	out := []ChannelInfo{{Key: InApp, Label: "In the app"}}
	for _, ch := range c.channels {
		out = append(out, ch.Info())
	}
	return out
}

// Audiences are all groups of people, in the order of the options.
func (c *Center) Audiences() []Audience { return slices.Clone(c.o.Audiences) }

// Notify tells people what happened: in the bell right away, on the other
// channels in the background (Start). Call it once the thing is saved.
func (c *Center) Notify(ctx context.Context, n Notice, to ...To) error {
	t := c.types[n.Type]
	if t == nil {
		return fmt.Errorf("center: unknown type %q", n.Type)
	}
	routes, err := c.routes(ctx, t)
	if err != nil {
		return err
	}
	var errs []error
	queued := false
	for _, at := range to {
		if c.audiences[at.Audience] == nil {
			errs = append(errs, fmt.Errorf("center: unknown audience %q", at.Audience))
			continue
		}
		i := slices.IndexFunc(routes, func(r Route) bool { return r.Audience == at.Audience })
		if i < 0 {
			errs = append(errs, fmt.Errorf("center: %s has no route to %q", t.Key, at.Audience))
			continue
		}
		q, err := c.notify(ctx, t, routes[i], n, at)
		if err != nil {
			errs = append(errs, err)
		}
		queued = queued || q
	}
	if queued {
		select {
		case c.kick <- struct{}{}:
		default:
		}
	}
	return errors.Join(errs...)
}

func (c *Center) notify(ctx context.Context, t *Type, r Route, n Notice, at To) (queued bool, err error) {
	if r.Off && len(r.Always) == 0 {
		return false, nil
	}
	at.Permission = r.Permission
	people, err := c.audiences[at.Audience].People(ctx, at)
	if err != nil {
		return false, fmt.Errorf("center: who to tell about %s: %w", t.Key, err)
	}
	choices, err := c.choicesOf(ctx, at.Audience, at.Owner, t.Key)
	if err != nil {
		return false, err
	}
	var errs []error
	seen := map[string]bool{}
	for _, p := range people {
		if p.ID == "" || p.ID == n.Except || seen[p.ID] {
			continue
		}
		seen[p.ID] = true
		on := c.on(r, choices[""], choices[p.ID])
		if len(on) == 0 {
			continue
		}
		q, err := c.save(ctx, t, n, at, p, on)
		if err != nil {
			errs = append(errs, fmt.Errorf("center: telling %s about %s: %w", p.ID, t.Key, err))
		}
		queued = queued || q
	}
	return queued, errors.Join(errs...)
}

// on are the channels of one person, in the order of Channels. What they
// chose themselves comes first, then what their owner chose, then the route.
// A channel that costs money is only used when the owner has it on.
func (c *Center) on(r Route, owner, person map[string]bool) []string {
	var out []string
	for _, ch := range c.Channels() {
		if slices.Contains(r.Always, ch.Key) {
			out = append(out, ch.Key)
			continue
		}
		if !r.offers(ch.Key) {
			continue
		}
		on := slices.Contains(r.On, ch.Key)
		if v, ok := owner[ch.Key]; ok {
			on = v
		}
		if v, ok := person[ch.Key]; ok && (!v || on || !ch.Paid) {
			on = v
		}
		if on {
			out = append(out, ch.Key)
		}
	}
	return out
}

// words is English wording in locale with its values.
func (c *Center) words(locale, text string, values, words map[string]string) string {
	if text == "" {
		return ""
	}
	if locale != "" {
		text = c.o.Words(locale, text)
	}
	out := placeholder.ReplaceAllStringFunc(text, func(m string) string {
		name := m[1 : len(m)-1]
		if w, ok := words[name]; ok {
			if locale != "" {
				w = c.o.Words(locale, w)
			}
			return w
		}
		return values[name]
	})
	lines := strings.Split(out, "\n")
	for i, l := range lines {
		lines[i] = strings.Join(strings.Fields(l), " ")
	}
	return strings.TrimSpace(strings.Join(lines, "\n"))
}

func newID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
