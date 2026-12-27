package payment

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Payment rules
//
// A payment rule tells the gateway what to do with a payment before it is
// taken: block it, ask for 3-D Secure, hold it for review or let it through.
// The gateway keeps the rules and applies them, also to payments that this
// app doesn't make.

// RuleAction is what a rule does with the payments it matches.
type RuleAction string

const (
	RuleBlock RuleAction = "block"
	// RuleAllow skips your other rules, but not the gateway's own checks.
	RuleAllow RuleAction = "allow"
	// RuleReview holds the payment (StatusAuthorized) for you to capture or
	// cancel. A gateway with AutoCapture on captures it straight away.
	RuleReview RuleAction = "review"
	// Rule3DS asks the customer for 3-D Secure.
	Rule3DS RuleAction = "enforce_3ds"
)

// RuleCondition compares one fact about a payment. RuleFields says which
// fields and operators the gateway knows. Value is a string, a number, or a
// []string for operators such as "in".
type RuleCondition struct {
	Field    string `json:"field"`
	Operator string `json:"operator"`
	Value    any    `json:"value"`
}

// PaymentRule is a rule at the gateway. All conditions must match.
type PaymentRule struct {
	ID         string          `json:"id"` // the gateway's
	Name       string          `json:"name"`
	Action     RuleAction      `json:"action"`
	Conditions []RuleCondition `json:"conditions"`
	Disabled   bool            `json:"disabled,omitempty"`
	CreatedAt  time.Time       `json:"created_at"`
	UpdatedAt  time.Time       `json:"updated_at"`
}

// RuleField is something a condition can compare.
type RuleField struct {
	Name      string            `json:"name"`
	Type      string            `json:"type"` // string, number or integer
	Operators []string          `json:"operators"`
	Options   map[string]string `json:"options,omitempty"` // value => label, when only these are allowed
}

// Ruler is a gateway with payment rules.
type Ruler interface {
	RuleFields(ctx context.Context) ([]RuleField, error)
	PaymentRules(ctx context.Context) ([]*PaymentRule, error)
	// SavePaymentRule creates a rule without an ID, and changes one with it.
	// The result can have a new ID, and can come with an error when only a
	// part was changed.
	SavePaymentRule(ctx context.Context, r *PaymentRule) (*PaymentRule, error)
	DeletePaymentRule(ctx context.Context, id string) error
}

func (m *Manager) ruler(ctx context.Context, gatewayID string) (Ruler, error) {
	gw, _, d, err := m.gateway(ctx, gatewayID, false)
	if err != nil {
		return nil, err
	}
	r, ok := gw.(Ruler)
	if !ok || !d.Features.Rules {
		return nil, fmt.Errorf("%w: set payment rules in the dashboard of %s", ErrNotSupported, d.Label)
	}
	return r, nil
}

// RuleFields lists what the gateway's rules can compare.
func (m *Manager) RuleFields(ctx context.Context, gatewayID string) ([]RuleField, error) {
	r, err := m.ruler(ctx, gatewayID)
	if err != nil {
		return nil, err
	}
	return r.RuleFields(ctx)
}

// PaymentRules lists the gateway's rules.
func (m *Manager) PaymentRules(ctx context.Context, gatewayID string) ([]*PaymentRule, error) {
	r, err := m.ruler(ctx, gatewayID)
	if err != nil {
		return nil, err
	}
	return r.PaymentRules(ctx)
}

// SavePaymentRule creates a rule, or changes the one with the rule's ID. The
// gateway can take some minutes to start using it, or to stop using a rule
// that was changed or deleted. Keep the rule it returns: Whop gives a
// changed rule a new ID.
func (m *Manager) SavePaymentRule(ctx context.Context, gatewayID string, rule PaymentRule) (*PaymentRule, error) {
	rule.Name = strings.TrimSpace(rule.Name)
	if rule.Name == "" || rule.Action == "" {
		return nil, errors.New("payment: a rule needs a name and an action")
	}
	if len(rule.Conditions) == 0 {
		return nil, errors.New("payment: a rule needs a condition, or it would match every payment")
	}
	r, err := m.ruler(ctx, gatewayID)
	if err != nil {
		return nil, err
	}
	return r.SavePaymentRule(ctx, &rule)
}

// DeletePaymentRule removes a rule for good.
func (m *Manager) DeletePaymentRule(ctx context.Context, gatewayID, ruleID string) error {
	r, err := m.ruler(ctx, gatewayID)
	if err != nil {
		return err
	}
	if ruleID == "" {
		return ErrNotFound
	}
	return r.DeletePaymentRule(ctx, ruleID)
}
