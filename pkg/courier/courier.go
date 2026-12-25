// Package courier sends parcels with outside courier services through their
// own APIs: book a parcel, print its label, ask for a pickup, and read where
// it is and what the courier collected.
//
// A Courier keeps nothing. Whoever uses it keeps the account's Settings
// (encrypt the ones whose Field is Secret) and the numbers it booked.
package courier

import (
	"context"
	"errors"
	"slices"
	"strings"
)

// Error is a message for the person sending the parcel.
type Error string

func (e Error) Error() string { return string(e) }

var (
	// ErrUnsure is a request that got no answer: the courier may have done
	// it. Track the parcel's number before trying again.
	ErrUnsure = errors.New("courier: no answer")
	// ErrNotFound is a number the courier doesn't know.
	ErrNotFound = errors.New("courier: not found")
)

// Field is a setting of an account, so that a panel can show the form
// without knowing the courier.
type Field struct {
	Name, Label, Help string
	// Secret is kept encrypted and never shown again.
	Secret, Required bool
	Default          string
	// Options are the values to choose from (none: any text).
	Options []Option
}

// Option is one choice of a Field.
type Option struct{ Value, Label string }

// Settings are an account's values, by Field name.
type Settings map[string]string

// Get returns a setting without spaces around it.
func (s Settings) Get(name string) string { return strings.TrimSpace(s[name]) }

// Or is a setting, or def when it is empty.
func (s Settings) Or(name, def string) string {
	if v := s.Get(name); v != "" {
		return v
	}
	return def
}

// Place is somewhere the courier delivers.
type Place struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	// District is the wider area it is in, DistrictID the courier's id of it.
	District   string `json:"district,omitempty"`
	DistrictID string `json:"district_id,omitempty"`
}

// Parcel is what to send. Amounts are in hundredths of the courier's
// currency.
type Parcel struct {
	// Number is one from Numbers, for a courier that is a Numberer.
	Number string
	// Reference is the sender's own number of it.
	Reference            string
	Name, Phone, Address string
	Place                Place
	// Contents says what is in it.
	Contents string
	// Collect is the cash to take from the customer, 0 when it is paid;
	// Value is what the parcel is worth.
	Collect, Value int64
	Note           string
}

// State is where a parcel is.
type State string

const (
	// Booked waits for the courier to collect it.
	Booked State = "booked"
	// Moving is with the courier. A status the courier added since is also
	// Moving: Tracking.Label says what it is.
	Moving State = "moving"
	// Returning couldn't be delivered and is on its way back.
	Returning State = "returning"
	Delivered State = "delivered"
	// Returned is back with the sender.
	Returned State = "returned"
)

// Tracking is what the courier says about a parcel.
type Tracking struct {
	Number string
	State  State
	// Label is the courier's own name of its status.
	Label string
	// Collect is the cash it was told to take and Charge what it charges
	// (0: not known yet).
	Collect, Charge int64
	// Reason is the courier's last remark, such as why it wasn't delivered.
	Reason string
}

// Pickup asks the courier to come and collect parcels.
type Pickup struct {
	Vehicle, Address, Phone, Note string
	Latitude, Longitude           string
	Parcels                       int
}

// Courier is one courier service. Its methods return an Error when the
// courier refused, with the reason.
type Courier interface {
	// Key is its id in stored data, Name what people call it.
	Key() string
	Name() string
	// Currency it collects.
	Currency() string
	Fields() []Field
	// Places are where it delivers; Parcel.Place is one of them.
	Places() []Place

	// Check signs in, to see that the settings are right.
	Check(ctx context.Context, s Settings) error
	// Book books a parcel and returns its number.
	Book(ctx context.Context, s Settings, p Parcel) (string, error)
	// Cancel takes back a parcel that wasn't collected yet.
	Cancel(ctx context.Context, s Settings, number string) error
	Track(ctx context.Context, s Settings, number string) (*Tracking, error)
}

// Numberer is a courier that gives accounts their parcel numbers in
// advance: Book needs one that wasn't used.
type Numberer interface {
	Numbers(ctx context.Context, s Settings) ([]string, error)
}

// Labeler makes the labels to stick on parcels, as one PDF.
type Labeler interface {
	Labels(ctx context.Context, s Settings, numbers []string) ([]byte, error)
}

// Collector can be asked for a pickup. The answer is the courier's, such as
// that it comes tomorrow.
type Collector interface {
	Vehicles() []string
	RequestPickup(ctx context.Context, s Settings, p Pickup) (string, error)
}

// Receiver wants to be told that a returned parcel arrived.
type Receiver interface {
	ReceiveReturn(ctx context.Context, s Settings, number string) error
}

// Notifier calls a URL when a parcel's status changes. ReadNotification
// returns the parcel's number. The caller has to Track it: a courier may not
// sign what it sends, so nothing else in it can be trusted.
type Notifier interface {
	ReadNotification(body []byte) (string, error)
}

// Find lists places whose name starts with q, then those with it anywhere,
// at most limit.
func Find(places []Place, q string, limit int) []Place {
	q = plain(q)
	first, rest := []Place{}, []Place{}
	for _, p := range places {
		n := plain(p.Name)
		switch {
		case strings.HasPrefix(n, q):
			if first = append(first, p); len(first) >= limit {
				return first
			}
		case len(rest) < limit && strings.Contains(n+" "+plain(p.District), q):
			rest = append(rest, p)
		}
	}
	out := append(first, rest...)
	return out[:min(len(out), limit)]
}

// ByID finds a place.
func ByID(places []Place, id string) (Place, bool) {
	i := slices.IndexFunc(places, func(p Place) bool { return p.ID == id })
	if i < 0 {
		return Place{}, false
	}
	return places[i], true
}

// a place's name before one of these is a street's
var streets = map[string]bool{"road": true, "rd": true, "street": true, "st": true, "mawatha": true, "mw": true,
	"lane": true, "avenue": true, "ave": true, "place": true, "highway": true}

// Guess finds the place an address is in: the last one it names. It returns
// false when it finds none, or several that the district in the address
// doesn't tell apart. People should see the guess before it is used.
func Guess(places []Place, address string) (Place, bool) {
	words := strings.Fields(plain(address))
	named := map[string]bool{}
	for i := range words {
		for n := 1; n <= 5 && i+n <= len(words); n++ {
			if i+n == len(words) || !streets[words[i+n]] {
				named[strings.Join(words[i:i+n], " ")] = true
			}
		}
	}
	text := " " + strings.Join(words, " ") + " "
	var best []Place
	end, length := -1, 0
	for _, p := range places {
		n := plain(p.Name)
		if len(n) < 3 || !named[n] {
			continue
		}
		e := strings.LastIndex(text, " "+n+" ") + len(n)
		if e > end || e == end && len(n) > length {
			best, end, length = nil, e, len(n)
		}
		if e == end && len(n) == length {
			best = append(best, p)
		}
	}
	if len(best) > 1 {
		best = slices.DeleteFunc(best, func(p Place) bool { return !named[plain(p.District)] })
	}
	if len(best) != 1 {
		return Place{}, false
	}
	return best[0], true
}

// plain is lower case words with single spaces and no punctuation.
func plain(s string) string {
	return strings.Join(strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return r < '0' || r > '9' && r < 'a' || r > 'z' && r < 0x80
	}), " ")
}
