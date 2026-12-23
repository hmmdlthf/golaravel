package support

import (
	"context"
	"time"
)

// Side is one end of a conversation handed to a person.
type Side string

const (
	SideUser  Side = "user"  // the user who wrote to support
	SideStaff Side = "staff" // the people who answer
)

// MessageState is how far a message got: stored (one tick), on the other
// side's device (two ticks) or seen there (two blue ticks).
type MessageState string

const (
	MessageSent      MessageState = "sent"
	MessageDelivered MessageState = "delivered"
	MessageRead      MessageState = "read"
)

// Receipts holds how far each side of a ticket got: the creation time of the
// newest message that reached it, and of the newest it saw. Every message up
// to that time has too. A zero time means none yet.
type Receipts struct {
	UserDeliveredAt  time.Time `json:"user_delivered_at,omitzero"`
	UserReadAt       time.Time `json:"user_read_at,omitzero"`
	StaffDeliveredAt time.Time `json:"staff_delivered_at,omitzero"`
	StaffReadAt      time.Time `json:"staff_read_at,omitzero"`
}

// Advance records that side received, or with read saw, the messages up to
// at, and reports whether that is news. Receipts never move back, and what
// was seen was received.
func (r *Receipts) Advance(side Side, read bool, at time.Time) bool {
	delivered, seen := &r.UserDeliveredAt, &r.UserReadAt
	if side == SideStaff {
		delivered, seen = &r.StaffDeliveredAt, &r.StaffReadAt
	}
	changed := false
	if at.After(*delivered) {
		*delivered, changed = at, true
	}
	if read && at.After(*seen) {
		*seen, changed = at, true
	}
	return changed
}

// ReceiptStore is implemented by stores that keep Receipts. With any other
// store the chat works the same but shows no ticks.
type ReceiptStore interface {
	// MarkReceipt applies Receipts.Advance to the stored ticket in one step
	// and reports whether anything changed. It leaves UpdatedAt alone, and
	// UpdateTicket never changes receipts.
	MarkReceipt(ctx context.Context, ticketID string, side Side, read bool, at time.Time) (bool, error)
}

var (
	_ ReceiptStore = (*MemorySupportStore)(nil)
	_ ReceiptStore = (*SQLStore)(nil)
)

// receiptsEvent is emitted after a ticket's receipts moved on.
type receiptsEvent struct {
	TicketID string
	Receipts Receipts
}

// ReceiptsKept reports whether the service's store keeps receipts.
func (s *Service) ReceiptsKept() bool {
	_, ok := s.store.(ReceiptStore)
	return ok
}

// MarkSeen records that side received, or with read saw, the other side's
// messages of t created up to upTo; a zero upTo means all of them. t is the
// ticket as it was shown. When it was listed without its messages, pass the
// time just before it was loaded. It writes only when there is news and does
// not wait for a turn running on the ticket, so it may be called on every
// refresh.
func (s *Service) MarkSeen(ctx context.Context, t *Ticket, side Side, read bool, upTo time.Time) error {
	store, ok := s.store.(ReceiptStore)
	if !ok {
		return nil
	}
	r := t.Receipts
	at := upTo
	if len(t.Messages) > 0 {
		at = time.Time{}
		for i := range t.Messages {
			m := &t.Messages[i]
			if fromSide(m) == side || fromSide(m) == "" || (!upTo.IsZero() && m.CreatedAt.After(upTo)) {
				continue
			}
			if m.CreatedAt.After(at) {
				at = m.CreatedAt
			}
		}
	} else {
		// Stores may keep UpdatedAt in whole seconds.
		delivered := r.UserDeliveredAt
		if side == SideStaff {
			delivered = r.StaffDeliveredAt
		}
		if !read && delivered.After(t.UpdatedAt.Add(time.Second)) {
			return nil
		}
	}
	if at.IsZero() || !r.Advance(side, read, at) {
		return nil
	}
	changed, err := store.MarkReceipt(ctx, t.ID, side, read, at)
	if err != nil || !changed {
		return err
	}
	s.dispatch(&receiptsEvent{TicketID: t.ID, Receipts: r})
	return nil
}

// fromSide is the side that wrote m; "" for the assistant and notices.
func fromSide(m *SupportMessage) Side {
	switch m.SenderType {
	case "user":
		return SideUser
	case "agent":
		return SideStaff
	}
	return ""
}

// MessageState tells how far m, one of the ticket's messages, got. It is ""
// for a message of the assistant or a notice, which have no ticks. A user's
// message that was answered, by the assistant or by a person, was read.
func (t *Ticket) MessageState(m *SupportMessage) MessageState {
	delivered, read := t.Receipts.UserDeliveredAt, t.Receipts.UserReadAt
	switch fromSide(m) {
	case "":
		return ""
	case SideUser:
		delivered, read = t.Receipts.StaffDeliveredAt, t.Receipts.StaffReadAt
		for i := range t.Messages {
			a := &t.Messages[i]
			if (a.SenderType == "ai" || a.SenderType == "agent") && a.CreatedAt.After(m.CreatedAt) {
				return MessageRead
			}
		}
	}
	switch {
	case !read.Before(m.CreatedAt):
		return MessageRead
	case !delivered.Before(m.CreatedAt):
		return MessageDelivered
	}
	return MessageSent
}
