package leads

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Mailing is one message to many leads: by email, which Deliver sends, or by
// hand to those with only a phone number (Handed).
type Mailing struct {
	ID      string `json:"id"`
	Subject string `json:"subject"`
	Text    string `json:"text"`
	// Kind is the kind of leads it is for (Lead.Kind).
	Kind string `json:"kind,omitempty"`
	// UserID is who wrote it, by sign-in, and By their name.
	UserID string `json:"user_id,omitempty"`
	By     string `json:"by,omitempty"`
	// From is when the emails start to go out.
	From      time.Time    `json:"from"`
	CreatedAt time.Time    `json:"created_at"`
	To        []*Addressee `json:"to"`

	version int64
}

// Addressee is a lead a Mailing goes to.
type Addressee struct {
	LeadID string `json:"lead_id"`
	State  string `json:"state"`
	// At is when the state last changed.
	At time.Time `json:"at,omitzero"`
	// Hand says that it isn't an email, so that it doesn't count for the
	// emails of a day.
	Hand bool `json:"hand,omitempty"`
}

// States of an Addressee.
const (
	ToMail    = "to_mail" // waits for Deliver
	ToHand    = "to_hand" // someone has to send it, with WhatsApp for example
	Sent      = "sent"
	Failed    = "failed"
	NotWanted = "not_wanted" // the lead said no, was deleted or closed before it went out
)

const (
	kindMailing = "mailing"
	// MaxAddressees is how many leads one Mailing can go to.
	MaxAddressees = 500
	// maxMailings is how many an owner keeps; the oldest finished one goes.
	maxMailings = 100
)

// Reachable reports whether a lead can get a Mailing: an open one that didn't
// say no, and has an email address or phone number.
func (l *Lead) Reachable() bool {
	return l.Open() && l.PassedTo == "" && !l.NoMail && (l.Email != "" || tail(l.Phone) != "")
}

// Mail writes a message to the leads given. Those that aren't Reachable are
// left out, and an address gets it once. wait is how long until the emails
// start to go out: until then nothing was sent, and it can be taken back.
func (s *Leads) Mail(ctx context.Context, owner string, m Mailing, to []*Lead, wait time.Duration) (*Mailing, error) {
	m.Subject, m.Text = strings.TrimSpace(m.Subject), strings.TrimSpace(m.Text)
	switch {
	case owner == "":
		return nil, ErrNotFound
	case m.Subject == "" || len([]rune(m.Subject)) > 150 || strings.ContainsAny(m.Subject, "\r\n"):
		return nil, invalid("subject", "write a subject on one line, under 150 letters")
	case m.Text == "" || len([]rune(m.Text)) > 4000:
		return nil, invalid("text", "write the message, under 4,000 letters")
	}
	m.ID, m.version, m.CreatedAt, m.To = strings.ToLower(rand.Text()), 0, s.o.Now(), nil
	m.From = m.CreatedAt.Add(wait)
	seen := map[string]bool{}
	for _, l := range to {
		at, state := strings.ToLower(l.Email), ToMail
		if at == "" {
			at, state = tail(l.Phone), ToHand
		}
		if !l.Reachable() || seen[at] {
			continue
		}
		seen[at] = true
		m.To = append(m.To, &Addressee{LeadID: l.ID, State: state, Hand: state == ToHand})
	}
	if len(m.To) == 0 {
		return nil, invalid("to", "none of these leads can get a message")
	}
	if len(m.To) > MaxAddressees {
		return nil, invalid("to", fmt.Sprintf("that is more than %d leads; choose fewer", MaxAddressees))
	}
	old, err := s.Mailings(ctx, owner)
	if err != nil {
		return nil, err
	}
	for i := len(old) - 1; i >= 0 && len(old) >= maxMailings; i-- {
		if waits := slices.ContainsFunc(old[i].To, func(a *Addressee) bool { return a.State == ToMail }); waits {
			continue
		}
		if err := s.o.Store.Delete(ctx, Record{Owner: owner, Kind: kindMailing, ID: old[i].ID, Version: old[i].version}); err != nil {
			return nil, err
		}
		break
	}
	return &m, s.putMailing(ctx, owner, &m)
}

func (s *Leads) putMailing(ctx context.Context, owner string, m *Mailing) error {
	body, err := json.Marshal(m)
	if err != nil {
		return err
	}
	if err := s.o.Store.Put(ctx, Record{Owner: owner, Kind: kindMailing, ID: m.ID, Version: m.version, Body: body}); err != nil {
		return err
	}
	m.version++
	return nil
}

func decodeMailing(r Record) (*Mailing, error) {
	m := &Mailing{}
	if err := json.Unmarshal(r.Body, m); err != nil {
		return nil, fmt.Errorf("leads: mailing %s: %w", r.ID, err)
	}
	m.ID, m.version = r.ID, r.Version
	return m, nil
}

// Mailings are the owner's, newest first.
func (s *Leads) Mailings(ctx context.Context, owner string) ([]*Mailing, error) {
	rows, err := s.o.Store.List(ctx, owner, kindMailing)
	if err != nil {
		return nil, err
	}
	out := make([]*Mailing, len(rows))
	for i, r := range rows {
		if out[i], err = decodeMailing(r); err != nil {
			return nil, err
		}
	}
	slices.SortFunc(out, func(a, b *Mailing) int { return b.CreatedAt.Compare(a.CreatedAt) })
	return out, nil
}

// Mailing is one of them.
func (s *Leads) Mailing(ctx context.Context, owner, id string) (*Mailing, error) {
	r, err := s.o.Store.Get(ctx, owner, kindMailing, id)
	if err != nil {
		return nil, err
	}
	return decodeMailing(r)
}

// mark moves an addressee from one state to another. ok is false when it
// wasn't in that state (any more).
func (s *Leads) mark(ctx context.Context, owner, id, leadID string, from []string, to string) (m *Mailing, ok bool, err error) {
	for try := 0; ; try++ {
		if m, err = s.Mailing(ctx, owner, id); err != nil {
			return nil, false, err
		}
		i := slices.IndexFunc(m.To, func(a *Addressee) bool { return a.LeadID == leadID })
		if i < 0 {
			return nil, false, ErrNotFound
		}
		if !slices.Contains(from, m.To[i].State) {
			return m, false, nil
		}
		m.To[i].State, m.To[i].At = to, s.o.Now()
		if err = s.putMailing(ctx, owner, m); !errors.Is(err, ErrConflict) || try == 5 {
			return m, err == nil, err
		}
	}
}

// Handed says that someone sent the message to a lead by hand, and writes it
// in the lead's log. Saying it twice changes nothing.
func (s *Leads) Handed(ctx context.Context, owner, id, leadID, by string) error {
	m, ok, err := s.mark(ctx, owner, id, leadID, []string{ToHand}, Sent)
	if err != nil || !ok {
		return err
	}
	return s.wrote(ctx, owner, m, leadID, by)
}

// Withhold keeps the message from a lead it didn't go to yet.
func (s *Leads) Withhold(ctx context.Context, owner, id, leadID string) error {
	_, _, err := s.mark(ctx, owner, id, leadID, []string{ToMail, ToHand}, NotWanted)
	return err
}

// Stop keeps the message from everyone it didn't go to yet.
func (s *Leads) Stop(ctx context.Context, owner, id string) error {
	for try := 0; ; try++ {
		m, err := s.Mailing(ctx, owner, id)
		if err != nil {
			return err
		}
		for _, a := range m.To {
			if a.State == ToMail || a.State == ToHand {
				a.State, a.At = NotWanted, s.o.Now()
			}
		}
		if err = s.putMailing(ctx, owner, m); !errors.Is(err, ErrConflict) || try == 5 {
			return err
		}
	}
}

// TextFor is the message as one lead gets it: {customer} is who to ask for, or
// the name of the business.
func (m *Mailing) TextFor(l *Lead) string {
	return strings.ReplaceAll(m.Text, "{customer}", cmp.Or(l.Contact, l.Name))
}

func (s *Leads) wrote(ctx context.Context, owner string, m *Mailing, leadID, by string) error {
	_, err := s.Update(ctx, owner, leadID, by, func(l *Lead) error {
		l.add(Entry{At: s.o.Now(), By: by, What: "Message", Text: m.Subject})
		return nil
	})
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}

// Deliver sends the owner's emails that are due, at most perDay in 24 hours,
// and returns how many went out. The rest waits for the next call: call it
// every few minutes. An email is marked before send gets it, so a crash loses
// one rather than sending it twice. A lead that is closed by now, or doesn't
// want messages, gets none.
func (s *Leads) Deliver(ctx context.Context, owner string, perDay int, send func(ctx context.Context, m *Mailing, l *Lead) error) (int, error) {
	list, err := s.Mailings(ctx, owner)
	if err != nil {
		return 0, err
	}
	now, n := s.o.Now(), 0
	for _, m := range list {
		for _, a := range m.To {
			if a.State == Sent && !a.Hand && now.Sub(a.At) < 24*time.Hour {
				perDay--
			}
		}
	}
	slices.Reverse(list) // the oldest first
	var failed error
	for _, m := range list {
		if m.From.After(now) {
			continue
		}
		for _, a := range m.To {
			if a.State != ToMail {
				continue
			}
			if n >= perDay || ctx.Err() != nil {
				return n, errors.Join(failed, ctx.Err())
			}
			l, err := s.Lead(ctx, owner, a.LeadID)
			if err != nil && !errors.Is(err, ErrNotFound) {
				return n, errors.Join(failed, err)
			}
			if err != nil || !l.Reachable() || l.Email == "" {
				if err := s.Withhold(ctx, owner, m.ID, a.LeadID); err != nil {
					return n, errors.Join(failed, err)
				}
				continue
			}
			sent, ok, err := s.mark(ctx, owner, m.ID, a.LeadID, []string{ToMail}, Sent)
			if err != nil {
				return n, errors.Join(failed, err)
			}
			if !ok { // taken back, or another process has it
				continue
			}
			if err := send(ctx, sent, l); err != nil {
				failed = errors.Join(failed, err)
				if _, _, err := s.mark(ctx, owner, m.ID, a.LeadID, []string{Sent}, Failed); err != nil {
					return n, errors.Join(failed, err)
				}
				continue
			}
			n++
			if err := s.wrote(ctx, owner, m, a.LeadID, m.By); err != nil {
				return n, errors.Join(failed, err)
			}
		}
	}
	return n, failed
}

// StopMail is a lead saying they want no more messages.
func (s *Leads) StopMail(ctx context.Context, owner, id string) error {
	_, err := s.Update(ctx, owner, id, "", func(l *Lead) error {
		if !l.NoMail {
			l.NoMail = true
			l.add(Entry{At: s.o.Now(), What: "Note", Text: "Asked for no more messages"})
		}
		return nil
	})
	return err
}
