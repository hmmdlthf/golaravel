package planner

import (
	"context"

	"github.com/hmmdlthf/golaravel/pkg/leads"
)

// LeadKey starts the Key of a lead's follow-up; the lead's ID follows.
const LeadKey = "lead:"

// LeadFollowUps are the leads somebody has to get back to on a day.
func LeadFollowUps(l *leads.Leads) Source {
	return func(ctx context.Context, owner string) ([]Item, error) {
		list, err := l.List(ctx, owner)
		if err != nil {
			return nil, err
		}
		var out []Item
		for _, x := range list {
			if !x.Open() || x.NextAt == "" || x.PassedTo != "" {
				continue
			}
			title := "Get back to " + x.Name
			if x.Next != "" {
				title = x.Next
			}
			note := ""
			if len(x.Log) > 0 { // the last thing that was written down
				note = x.Log[0].Text
			}
			out = append(out, Item{Key: LeadKey + x.ID, Kind: FollowUp, Title: title, Day: x.NextAt, UserID: x.UserID, About: x.Name,
				Phone: x.Phone, Place: x.Place, Note: note})
		}
		return out, nil
	}
}
