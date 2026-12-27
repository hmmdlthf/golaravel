package goals

import (
	"context"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/leads"
)

// How a won lead is known.
const (
	ProofJoined = "Signed up"
	ProofHand   = "Marked as won by hand"
)

// WonLeads takes the sales from pkg/leads: a lead is sold on the day it was
// won, by whoever looked after it. at is where days start (nil: UTC).
func WonLeads(l *leads.Leads, at *time.Location) func(ctx context.Context, owner, since string) ([]Sale, error) {
	if at == nil {
		at = time.UTC
	}
	return func(ctx context.Context, owner, since string) ([]Sale, error) {
		list, err := l.List(ctx, owner)
		if err != nil {
			return nil, err
		}
		var out []Sale
		for _, x := range list {
			day := x.ClosedAt.In(at).Format(time.DateOnly)
			if x.Stage != leads.StageWon || x.UserID == "" || day < since {
				continue
			}
			s := Sale{ID: x.ID, UserID: x.UserID, Name: x.Name, Day: day, Worth: x.Value, Currency: x.Currency, Proof: ProofHand}
			if x.CustomerID != "" {
				s.Proof = ProofJoined
			}
			out = append(out, s)
		}
		return out, nil
	}
}
