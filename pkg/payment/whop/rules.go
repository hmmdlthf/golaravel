package whop

import (
	"context"
	"net/http"
	"net/url"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/payment"
)

type rule struct {
	ID         string             `json:"id"`
	Name       string             `json:"name"`
	Action     payment.RuleAction `json:"action"`
	Status     string             `json:"status"` // active, inactive, deleted
	Conditions struct {
		All []payment.RuleCondition `json:"all"`
	} `json:"conditions"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

func (r *rule) public() *payment.PaymentRule {
	return &payment.PaymentRule{ID: r.ID, Name: r.Name, Action: r.Action, Conditions: r.Conditions.All,
		Disabled: r.Status != "active", CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt}
}

// RuleFields lists what Whop's rules can compare.
func (g *Gateway) RuleFields(ctx context.Context) ([]payment.RuleField, error) {
	var out struct {
		Data []struct {
			Field     string   `json:"field"`
			Type      string   `json:"type"`
			Operators []string `json:"operators"`
			Options   []struct {
				Label string `json:"label"`
				Value string `json:"value"`
			} `json:"options"`
		} `json:"data"`
	}
	if err := g.call(ctx, http.MethodGet, "/payment_rules/fields", nil, &out); err != nil {
		return nil, err
	}
	var list []payment.RuleField
	for _, f := range out.Data {
		rf := payment.RuleField{Name: f.Field, Type: f.Type, Operators: f.Operators}
		for _, o := range f.Options {
			if rf.Options == nil {
				rf.Options = map[string]string{}
			}
			rf.Options[o.Value] = o.Label
		}
		list = append(list, rf)
	}
	return list, nil
}

// PaymentRules lists the account's rules.
func (g *Gateway) PaymentRules(ctx context.Context) ([]*payment.PaymentRule, error) {
	account, err := g.accountID(ctx)
	if err != nil {
		return nil, err
	}
	var list []*payment.PaymentRule
	q := url.Values{"account_id": {account}, "first": {"50"}}
	for {
		var out struct {
			Data     []*rule  `json:"data"`
			PageInfo pageInfo `json:"page_info"`
		}
		if err := g.call(ctx, http.MethodGet, "/payment_rules?"+q.Encode(), nil, &out); err != nil {
			return nil, err
		}
		for _, r := range out.Data {
			if r.Status != "deleted" {
				list = append(list, r.public())
			}
		}
		next := out.PageInfo.next()
		if next == "" || next == q.Get("after") {
			return list, nil
		}
		q.Set("after", next)
	}
}

// SavePaymentRule creates or changes a rule. Whop changes the name, the
// conditions and the status apart.
func (g *Gateway) SavePaymentRule(ctx context.Context, r *payment.PaymentRule) (*payment.PaymentRule, error) {
	what := map[string]any{"action": r.Action, "conditions": map[string]any{"all": r.Conditions}}
	var now rule
	if r.ID == "" {
		account, err := g.accountID(ctx)
		if err != nil {
			return nil, err
		}
		what["account_id"], what["name"] = account, r.Name
		if err := g.call(ctx, http.MethodPost, "/payment_rules", what, &now); err != nil {
			return nil, err
		}
	} else {
		if err := g.call(ctx, http.MethodPost, "/payment_rules/"+url.PathEscape(r.ID)+"/replace", what, &now); err != nil {
			return nil, err
		}
		// Whop makes a new rule for the new conditions, and deletes the old one
		if now.Name != r.Name {
			if err := g.call(ctx, http.MethodPatch, "/payment_rules/"+url.PathEscape(now.ID), map[string]any{"name": r.Name}, &now); err != nil {
				return now.public(), err
			}
		}
	}
	if r.Disabled == (now.Status == "active") {
		verb := "/activate"
		if r.Disabled {
			verb = "/deactivate"
		}
		if err := g.call(ctx, http.MethodPost, "/payment_rules/"+url.PathEscape(now.ID)+verb, nil, &now); err != nil {
			return now.public(), err
		}
	}
	return now.public(), nil
}

// DeletePaymentRule removes a rule.
func (g *Gateway) DeletePaymentRule(ctx context.Context, id string) error {
	return g.call(ctx, http.MethodDelete, "/payment_rules/"+url.PathEscape(id), nil, nil)
}
