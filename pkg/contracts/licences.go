package contracts

import (
	"cmp"
	"context"
	"crypto/rand"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/records"
)

// Licence is something a customer has until a day: a key of a program, a
// domain name, hosting, a certificate.
type Licence struct {
	ID string `json:"id"`
	// Kind is what it is, such as "Software licence", and Name which one:
	// "GoPOS Pro", "kademart.lk".
	Kind     string   `json:"kind"`
	Name     string   `json:"name"`
	Customer Customer `json:"customer"`
	// Key opens the program. Seats are how many may use it (0: not counted).
	Key   string `json:"key,omitempty"`
	Seats int    `json:"seats,omitempty"`
	Start string `json:"start"`
	// End is the last day ("": it never ends).
	End string `json:"end,omitempty"`
	// ContractID is the contract it is paid with. While that is paused or has
	// ended, the licence doesn't count.
	ContractID string `json:"contract_id,omitempty"`
	Note       string `json:"note,omitempty"`
	// Blocked licences were taken away, for a Reason.
	Blocked bool   `json:"blocked,omitempty"`
	Reason  string `json:"reason,omitempty"`

	Log       []Event   `json:"log,omitempty"`
	Told      string    `json:"told,omitempty"` // as Contract.Told
	CreatedAt time.Time `json:"created_at"`

	version int64
}

// LicenceState is whether a licence counts on a day.
type LicenceState string

const (
	Valid   LicenceState = "valid"
	NotYet  LicenceState = "not_yet"
	Expired LicenceState = "expired"
	Blocked LicenceState = "blocked"
	// Held licences belong to a contract that is paused or has ended.
	Held LicenceState = "held"
)

// State says whether the licence counts on a day. with is its contract, if it
// has one.
func (l *Licence) State(today string, with *Contract) LicenceState {
	switch {
	case l.Blocked:
		return Blocked
	case l.End != "" && l.End < today:
		return Expired
	case l.Start > today:
		return NotYet
	}
	if with != nil && with.Kind == Repeats {
		if s := with.State(today); s == Paused || s == Ended {
			return Held
		}
	}
	return Valid
}

// LicenceNotice is how many days before its end a licence ends soon.
const LicenceNotice = 30

// EndsSoon reports whether it ends within LicenceNotice days.
func (l *Licence) EndsSoon(today string) bool {
	return !l.Blocked && l.End != "" && l.End >= today && l.End <= addDays(today, LicenceNotice)
}

// NewKey is a key nobody can guess, easy to read out: letters and numbers that
// look alike are left out.
func NewKey() string {
	const letters = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789" // 32: every byte fits evenly
	b := make([]byte, 25)
	_, _ = rand.Read(b) // never fails
	var s strings.Builder
	for i, x := range b {
		if i > 0 && i%5 == 0 {
			s.WriteByte('-')
		}
		s.WriteByte(letters[int(x)%len(letters)])
	}
	return s.String()
}

func licenceVersion(l *Licence) *int64 { return &l.version }

// Licences are the owner's, the first to end first.
func (c *Contracts) Licences(ctx context.Context, owner string) ([]*Licence, error) {
	if owner == "" {
		return nil, ErrNotFound
	}
	list, err := c.o.Store.List(ctx, owner, kindLicence)
	if err != nil {
		return nil, err
	}
	out := make([]*Licence, len(list))
	for i, r := range list {
		if out[i], err = read(r, licenceVersion); err != nil {
			return nil, err
		}
	}
	slices.SortFunc(out, func(a, b *Licence) int {
		return cmp.Or(strings.Compare(cmp.Or(a.End, "9"), cmp.Or(b.End, "9")), strings.Compare(strings.ToLower(a.Customer.Name), strings.ToLower(b.Customer.Name)), strings.Compare(a.ID, b.ID))
	})
	return out, nil
}

// Licence is one of them.
func (c *Contracts) Licence(ctx context.Context, owner, id string) (*Licence, error) {
	if owner == "" || id == "" {
		return nil, ErrNotFound
	}
	r, err := c.o.Store.Get(ctx, owner, kindLicence, id)
	if err != nil {
		return nil, err
	}
	return read(r, licenceVersion)
}

// SaveLicence writes a licence (without ID) or changes one.
func (c *Contracts) SaveLicence(ctx context.Context, owner string, l Licence, by string) (*Licence, error) {
	list, err := c.Licences(ctx, owner)
	if err != nil {
		return nil, err
	}
	today := c.Today(ctx, owner)
	if l.ID != "" {
		old, err := c.Licence(ctx, owner, l.ID)
		if err != nil {
			return nil, err
		}
		if l.version != 0 && l.version != old.version {
			return nil, ErrConflict
		}
		l.Blocked, l.Reason, l.Log, l.Told, l.CreatedAt, l.version = old.Blocked, old.Reason, old.Log, old.Told, old.CreatedAt, old.version
		if l.End != old.End {
			l.Log = log(l.Log, today, by, "Last day changed from "+cmp.Or(old.End, "none")+" to "+cmp.Or(l.End, "none"))
		}
	} else {
		l.Blocked, l.Reason, l.Log, l.Told, l.version = false, "", nil, "", 0
	}
	l.Kind, l.Name, l.Key, l.Note, l.Customer.Name = strings.TrimSpace(l.Kind), strings.TrimSpace(l.Name), strings.TrimSpace(l.Key), strings.TrimSpace(l.Note), strings.TrimSpace(l.Customer.Name)
	l.Start = cmp.Or(l.Start, today)
	switch {
	case l.Kind == "":
		return nil, invalid("kind", "choose what it is")
	case l.Name == "" || len([]rune(l.Name)) > 200:
		return nil, invalid("name", "give it a name, in no more than 200 letters")
	case l.Customer.Name == "":
		return nil, invalid("customer", "choose the customer")
	case len(l.Key) > 500:
		return nil, invalid("key", "use no more than 500 letters")
	case len([]rune(l.Note)) > 5000:
		return nil, invalid("note", "use no more than 5,000 letters")
	case l.Seats < 0 || l.Seats > 1_000_000:
		return nil, invalid("seats", "check how many may use it")
	case !isDay(l.Start):
		return nil, invalid("start", "choose a day")
	case l.End != "" && (!isDay(l.End) || l.End < l.Start):
		return nil, invalid("end", "choose a day after the first one, or leave it empty")
	}
	for _, o := range list {
		if o.ID != l.ID && l.Key != "" && strings.EqualFold(o.Key, l.Key) {
			return nil, invalid("key", o.Customer.Name+" has this key already")
		}
	}
	if l.ContractID != "" {
		x, err := c.Contract(ctx, owner, l.ContractID)
		if err != nil {
			return nil, invalid("contract", "choose a contract")
		}
		if x.Customer.ID != l.Customer.ID || x.Customer.ID == "" && x.Customer.Name != l.Customer.Name {
			return nil, invalid("contract", "that contract is with "+x.Customer.Name)
		}
	}
	if l.ID == "" {
		l.ID, l.CreatedAt = strings.ToLower(rand.Text()), c.o.Now()
		l.Log = log(nil, today, by, "Given to "+l.Customer.Name)
	}
	return &l, c.putLicence(ctx, owner, &l)
}

func (c *Contracts) putLicence(ctx context.Context, owner string, l *Licence) error {
	return put(ctx, c.o.Store, owner, kindLicence, l.ID, &l.version, l)
}

// DeleteLicence forgets one that was written by mistake.
func (c *Contracts) DeleteLicence(ctx context.Context, owner, id string) error {
	l, err := c.Licence(ctx, owner, id)
	if err != nil {
		return err
	}
	return c.o.Store.Delete(ctx, records.Record{Owner: owner, Kind: kindLicence, ID: id, Version: l.version})
}

// Renew adds months to a licence: after its last day, or from today when that
// is over.
func (c *Contracts) Renew(ctx context.Context, owner, id, by string, months int) (*Licence, error) {
	l, err := c.Licence(ctx, owner, id)
	if err != nil {
		return nil, err
	}
	if months < 1 || months > 120 {
		return nil, invalid("months", "use from 1 to 120 months")
	}
	if l.End == "" {
		return nil, invalid("months", "it never ends")
	}
	today := c.Today(ctx, owner)
	first := max(addDays(l.End, 1), today)
	next, err := after(first, first, months)
	if err != nil {
		return nil, err
	}
	l.End = addDays(next, -1)
	l.Log = log(l.Log, today, by, "Renewed until "+l.End)
	return l, c.putLicence(ctx, owner, l)
}

// Block takes a licence away for a reason, or gives it back.
func (c *Contracts) Block(ctx context.Context, owner, id, by string, blocked bool, why string) (*Licence, error) {
	l, err := c.Licence(ctx, owner, id)
	if err != nil {
		return nil, err
	}
	if l.Blocked == blocked {
		return l, nil
	}
	today := c.Today(ctx, owner)
	if l.Blocked, l.Reason = blocked, ""; blocked {
		l.Reason = strings.TrimSpace(why)
		l.Log = log(l.Log, today, by, with("Blocked", why))
	} else {
		l.Log = log(l.Log, today, by, "Allowed again")
	}
	return l, c.putLicence(ctx, owner, l)
}

// Reminder is something that ends soon.
type Reminder struct {
	Customer Customer
	// What it is: the name of a contract or licence.
	What string
	Day  string
	// Renews says that it goes on by itself.
	Renews bool
}

// Remind returns the contracts and licences that end or renew soon, each once
// for the same day.
func (c *Contracts) Remind(ctx context.Context, owner string) ([]Reminder, error) {
	list, err := c.List(ctx, owner)
	if err != nil {
		return nil, err
	}
	keys, err := c.Licences(ctx, owner)
	if err != nil {
		return nil, err
	}
	today := c.Today(ctx, owner)
	var out []Reminder
	for _, x := range list {
		if x.EndsSoon(today) && x.Told != x.End {
			x.Told = x.End
			if err := c.put(ctx, owner, x); err != nil {
				return out, fmt.Errorf("contracts: %s: %w", x.Number, err)
			}
			out = append(out, Reminder{x.Customer, x.Number + " " + x.Name, x.End, x.Term > 0})
		}
	}
	for _, l := range keys {
		if l.EndsSoon(today) && l.Told != l.End {
			l.Told = l.End
			if err := c.putLicence(ctx, owner, l); err != nil {
				return out, fmt.Errorf("contracts: licence %s: %w", l.ID, err)
			}
			out = append(out, Reminder{l.Customer, l.Kind + " " + l.Name, l.End, false})
		}
	}
	slices.SortStableFunc(out, func(a, b Reminder) int { return strings.Compare(a.Day, b.Day) })
	return out, nil
}
