package mcp

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// Confirm is how a tool call is confirmed by the user before it runs.
type Confirm int

const (
	// ConfirmDefault (the zero value) follows the server's ConfirmPolicy.
	ConfirmDefault Confirm = iota
	// ConfirmNone runs the tool directly.
	ConfirmNone
	// ConfirmByClient relies on the tool's annotations: the AI app decides
	// whether to ask the user ("Allow?"). The server runs the tool directly.
	ConfirmByClient
	// ConfirmInChat asks the user through the AI app (form elicitation)
	// before running; the model cannot answer it. Clients without
	// elicitation get ConfirmPolicy.Fallback.
	ConfirmInChat
	// ConfirmInPanel needs the user's approval in the app's own panel,
	// signed in: through URL elicitation when the client supports it, else
	// a tool result with the approval link, after which the model calls
	// again with the same arguments.
	ConfirmInPanel
)

func (c Confirm) String() string {
	switch c {
	case ConfirmNone:
		return "none"
	case ConfirmByClient:
		return "by_client"
	case ConfirmInChat:
		return "in_chat"
	case ConfirmInPanel:
		return "in_panel"
	}
	return "default"
}

// ConfirmPolicy is the app's default confirmation for tools that change
// data. Read-only tools are never confirmed unless the tool sets Confirm.
type ConfirmPolicy struct {
	// Default applies to tools that change data (default ConfirmByClient).
	Default Confirm
	// Destructive applies to tools annotated Destructive (default: Default).
	Destructive Confirm
	// Fallback replaces ConfirmInChat for clients without elicitation
	// (default: ConfirmInPanel when Options.ApprovalURL is set, else
	// ConfirmByClient).
	Fallback Confirm
}

// confirmLevel resolves the level for t before client support is known.
func (s *Server) confirmLevel(t *Tool) Confirm {
	if t.Confirm != ConfirmDefault {
		return t.Confirm
	}
	if t.Annotations.ReadOnly {
		return ConfirmNone
	}
	p := s.opts.Confirm
	if t.Annotations.Destructive && p.Destructive != ConfirmDefault {
		return p.Destructive
	}
	if p.Default != ConfirmDefault {
		return p.Default
	}
	return ConfirmByClient
}

func (s *Server) fallbackLevel() Confirm {
	switch f := s.opts.Confirm.Fallback; f {
	case ConfirmDefault, ConfirmInChat:
		if s.opts.ApprovalURL != nil {
			return ConfirmInPanel
		}
		if f == ConfirmInChat {
			return ConfirmInPanel // asked for something stronger than the client's prompt
		}
		return ConfirmByClient
	default:
		return f
	}
}

// confirm asks for the confirmation t needs. run is false when the call
// must not run now; res then says why.
func (s *Server) confirm(ctx context.Context, x *exchange, t *Tool, args Args, rec *CallRecord) (res Result, run bool) {
	level := s.confirmLevel(t)
	if level == ConfirmInChat && !x.canElicit("form") {
		level = s.fallbackLevel()
	}
	rec.Confirm = level
	switch level {
	case ConfirmInChat:
		return s.confirmInChat(ctx, x, t, rec)
	case ConfirmInPanel:
		return s.confirmInPanel(ctx, x, t, args, rec)
	default:
		return Result{}, true
	}
}

func describe(t *Tool, rec *CallRecord) string {
	if rec.Summary != "" {
		return rec.Summary
	}
	name := t.Title
	if name == "" {
		name = t.Name
	}
	return "Run " + name
}

func (s *Server) confirmInChat(ctx context.Context, x *exchange, t *Tool, rec *CallRecord) (Result, bool) {
	ctx, cancel := context.WithTimeout(ctx, s.opts.ConfirmTimeout)
	defer cancel()
	what := describe(t, rec)
	ans, err := x.elicitForm(ctx, what+"?", Schema{
		"type": "object",
		"properties": map[string]any{
			"confirm": map[string]any{"type": "boolean", "title": "Yes, do it", "description": what, "default": false},
		},
		"required": []string{"confirm"},
	})
	if err != nil {
		rec.Outcome = OutcomeCancelled
		if errors.Is(err, ErrNoReply) {
			return Error(t.Name+" was not run: the user did not answer the confirmation in time.",
				"ask the user whether to try again"), false
		}
		return Error(t.Name + " was not run: the confirmation could not be shown (" + err.Error() + ")."), false
	}
	if ans.Accepted() && (Args(ans.Content)).Bool("confirm") {
		return Result{}, true
	}
	rec.Outcome = OutcomeDeclined
	return Error(t.Name+" was not run: the user declined. Nothing was changed.",
		"do not retry unless the user asks; ask what they want instead"), false
}

func (s *Server) confirmInPanel(ctx context.Context, x *exchange, t *Tool, args Args, rec *CallRecord) (Result, bool) {
	if s.opts.ApprovalURL == nil {
		s.logger().Error("mcp: ConfirmInPanel needs Options.ApprovalURL", "tool", t.Name)
		rec.Outcome = OutcomeDenied
		return Error(t.Name + " needs approval in the app, which is not set up here. Nothing was changed."), false
	}
	store := s.opts.Approvals
	c := x.caller
	hash := args.Hash()
	a, err := store.Find(ctx, c.Key(), t.Name, hash)
	if err != nil {
		rec.Outcome = OutcomeError
		return Error("could not check approvals: " + err.Error()), false
	}
	if a != nil {
		rec.ApprovalID = a.ID
		switch a.Status {
		case ApprovalApproved:
			if err := store.Consume(ctx, a.ID, time.Now()); err == nil {
				return Result{}, true
			}
			a = nil // used by a concurrent call or just expired: ask again
		case ApprovalRejected:
			rec.Outcome = OutcomeDeclined
			return rejected(t), false
		}
	}
	if a == nil {
		now := time.Now()
		a = &Approval{
			ID: newID(18), CallerKey: c.Key(), Audience: c.Audience, TenantID: c.TenantID, UserID: c.UserID(),
			ClientName: c.ClientName, Tool: t.Name, ToolTitle: t.Title, ArgsHash: hash, Arguments: args,
			Summary: describe(t, rec), Status: ApprovalPending, CreatedAt: now, ExpiresAt: now.Add(s.opts.ApprovalTTL),
		}
		if err := store.Create(ctx, a); err != nil {
			rec.Outcome = OutcomeError
			return Error("could not create the approval request: " + err.Error()), false
		}
		rec.ApprovalID = a.ID
	}
	link := s.opts.ApprovalURL(x.r, c, a)

	if x.canElicit("url") {
		wctx, cancel := context.WithTimeout(ctx, s.opts.ConfirmTimeout)
		defer cancel()
		ans, err := x.elicitURL(wctx, a.Summary+" — approve this in the app.", link, a.ID)
		switch {
		case err == nil && ans.Accepted():
			if res, run, decided := s.awaitDecision(wctx, x, t, a.ID, rec); decided {
				return res, run
			}
		case err == nil:
			_ = store.Decide(context.WithoutCancel(ctx), a.ID, ApprovalRejected, "client:"+ans.Action, time.Now(), time.Now().Add(s.opts.ApprovalTTL))
			rec.Outcome = OutcomeDeclined
			return Error(t.Name+" was not run: the user declined. Nothing was changed.",
				"do not retry unless the user asks"), false
		}
		// No answer in time, or the client failed: the link still works.
	}
	rec.Outcome = OutcomePending
	return Error(fmt.Sprintf("%s needs the user's approval in the app before it runs. Nothing was changed yet.", t.Name),
		"ask the user to open this link and approve: "+link,
		"after they approve, call "+t.Name+" again with exactly the same arguments (the approval is valid for "+s.opts.ApprovalTTL.String()+" and runs once)"), false
}

func rejected(t *Tool) Result {
	return Error(t.Name+" was not run: the user rejected it in the app. Nothing was changed.",
		"do not retry unless the user asks; ask them what to change")
}

// awaitDecision polls the approval while the user is in the panel.
// decided is false when the wait ended first.
func (s *Server) awaitDecision(ctx context.Context, x *exchange, t *Tool, id string, rec *CallRecord) (res Result, run, decided bool) {
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	for {
		a, err := s.opts.Approvals.Get(ctx, id)
		if err == nil {
			switch a.Status {
			case ApprovalApproved:
				_ = x.notify("notifications/elicitation/complete", map[string]any{"elicitationId": id})
				if s.opts.Approvals.Consume(ctx, id, time.Now()) == nil {
					return Result{}, true, true
				}
				return Result{}, false, false
			case ApprovalRejected:
				_ = x.notify("notifications/elicitation/complete", map[string]any{"elicitationId": id})
				rec.Outcome = OutcomeDeclined
				return rejected(t), false, true
			case ApprovalUsed:
				return Result{}, false, false
			}
		}
		select {
		case <-ctx.Done():
			return Result{}, false, false
		case <-tick.C:
		}
	}
}

// Approve records that userID approved the pending request id in the
// panel. Only the user the request came from can approve it.
func (s *Server) Approve(ctx context.Context, id, userID string) error {
	return s.decide(ctx, id, userID, ApprovalApproved)
}

// Reject records that userID rejected the pending request id.
func (s *Server) Reject(ctx context.Context, id, userID string) error {
	return s.decide(ctx, id, userID, ApprovalRejected)
}

func (s *Server) decide(ctx context.Context, id, userID string, status ApprovalStatus) error {
	a, err := s.opts.Approvals.Get(ctx, id)
	if err != nil {
		return err
	}
	if userID == "" || a.UserID != userID {
		return ErrApprovalForbidden
	}
	now := time.Now()
	return s.opts.Approvals.Decide(ctx, id, status, userID, now, now.Add(s.opts.ApprovalTTL))
}
