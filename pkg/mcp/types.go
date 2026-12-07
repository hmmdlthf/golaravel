package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/golaravel/golaravel/pkg/auth"
)

// Scopes a caller can hold. Read-only tools and resources need ScopeRead;
// every other tool needs ScopeWrite. Write does not imply read: a
// connection is granted both when it may change data.
const (
	ScopeRead  = "read"
	ScopeWrite = "write"
)

// Caller is who is calling: the signed-in user behind an AI connector
// token, for one connector URL (Audience) and, when the app is
// multi-tenant, one tenant.
type Caller struct {
	User       auth.Authenticatable // nil for a caller without a user (tests, service tokens)
	TenantID   string
	Audience   string   // the connector URL the token was issued for
	Scopes     []string // granted scopes, e.g. ["read", "write"]
	ClientID   string   // the AI app's OAuth client id
	ClientName string   // the AI app's name, e.g. "Claude"
	TokenID    string
	// Values carries anything the Authenticate hook wants handlers to see
	// (a panel context, a plan). pkg/mcp never reads it.
	Values map[string]any
}

// UserID is the user's identifier, or "" without a user.
func (c *Caller) UserID() string {
	if c == nil || c.User == nil {
		return ""
	}
	return c.User.GetAuthIdentifier()
}

// HasScope reports whether the caller was granted scope.
func (c *Caller) HasScope(scope string) bool {
	if c == nil {
		return false
	}
	for _, s := range c.Scopes {
		if s == scope {
			return true
		}
	}
	return false
}

// Key identifies the caller for sessions and approvals: the connector,
// tenant, user and AI app. Tokens of the same connection (refreshed) share
// it; another user, tenant, connector or app does not.
func (c *Caller) Key() string {
	if c == nil {
		return ""
	}
	return strings.Join([]string{c.Audience, c.TenantID, c.UserID(), c.ClientID}, "\x1f")
}

// Annotations are the MCP tool hints AI apps use to decide whether to ask
// the user before a call. All four are always sent, so a zero value means
// "no" (the MCP defaults for destructive and open world are "yes").
type Annotations struct {
	ReadOnly    bool // does not change anything
	Destructive bool // may delete or overwrite, or is hard to undo
	Idempotent  bool // calling again with the same arguments changes nothing more
	OpenWorld   bool // reaches outside the app (web, third parties)
}

func (a Annotations) wire(title string) map[string]any {
	m := map[string]any{
		"readOnlyHint":    a.ReadOnly,
		"destructiveHint": a.Destructive && !a.ReadOnly,
		"idempotentHint":  a.Idempotent || a.ReadOnly,
		"openWorldHint":   a.OpenWorld,
	}
	if title != "" {
		m["title"] = title
	}
	return m
}

// Schema is a JSON Schema object, as MCP sends it.
type Schema map[string]any

// Object returns an object schema with the given properties; required
// names the properties that must be present.
func Object(props map[string]Schema, required ...string) Schema {
	p := map[string]any{}
	for k, v := range props {
		p[k] = v
	}
	s := Schema{"type": "object", "properties": p}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

// String, Integer, Number and Boolean return primitive schemas with a
// description.
func String(description string) Schema  { return prim("string", description) }
func Integer(description string) Schema { return prim("integer", description) }
func Number(description string) Schema  { return prim("number", description) }
func Boolean(description string) Schema { return prim("boolean", description) }

// Enum returns a string schema limited to values.
func Enum(description string, values ...string) Schema {
	s := prim("string", description)
	s["enum"] = values
	return s
}

func prim(typ, description string) Schema {
	s := Schema{"type": typ}
	if description != "" {
		s["description"] = description
	}
	return s
}

// Tool is something the AI can do. Handle runs it; everything else
// describes it to the AI app and decides who may call it.
type Tool struct {
	Name  string // <area>_<verb>[_<object>], lower snake case, unique per server
	Title string
	// Group names the area the tool belongs to ("Themes", "Reports"), for
	// permission screens and per-connection areas. Not sent to clients.
	Group       string
	Description string // say what changes and where
	Input       Schema // nil = no arguments
	Output      Schema // optional; results then also carry structuredContent
	Annotations Annotations
	// Ability is passed to Options.Authorize; "" = any caller with the scope.
	Ability string
	// Allow is the tool's own check (a plan feature, a setting). nil = allowed.
	Allow func(ctx context.Context, c *Caller) bool
	// Confirm overrides the server's ConfirmPolicy for this tool.
	Confirm Confirm
	// Summary says exactly what this call will do, for confirmation
	// prompts and the audit log ("Delete product 'Mug' (#12)").
	Summary func(args Args) string
	Handle  func(ctx context.Context, c *Caller, args Args) (Result, error)
}

// Resource is read-only content the AI app can load (a contract, a brand).
type Resource struct {
	URI         string
	Name        string
	Title       string
	Description string
	MimeType    string
	// Ability is checked like a read-only tool's (Options.Authorize gets a
	// read-only Tool named after the URI).
	Ability string
	Allow   func(ctx context.Context, c *Caller) bool
	Read    func(ctx context.Context, c *Caller) (string, error)
}

// Provider contributes tools and resources. Modules implement it; the
// server (or a panel) registers it.
type Provider interface {
	MCPTools() []Tool
	MCPResources() []Resource
}

// Set is a ready Provider from a list of tools and resources.
type Set struct {
	Tools     []Tool
	Resources []Resource
}

func (s Set) MCPTools() []Tool         { return s.Tools }
func (s Set) MCPResources() []Resource { return s.Resources }

// Icon is a server icon shown by AI apps.
type Icon struct {
	Src      string   `json:"src"`
	MimeType string   `json:"mimeType,omitempty"`
	Sizes    []string `json:"sizes,omitempty"`
}

// ServerInfo is how the server presents itself in initialize.
type ServerInfo struct {
	Name         string
	Title        string
	Version      string
	WebsiteURL   string
	Icons        []Icon
	Instructions string // how to use the tools, shown to the model
}

// Outcome is how a tool call ended.
type Outcome string

const (
	OutcomeOK        Outcome = "ok"
	OutcomeError     Outcome = "error"     // the tool returned an error result
	OutcomeDenied    Outcome = "denied"    // scope, ability, Allow or Enabled refused it
	OutcomeDeclined  Outcome = "declined"  // the user declined or rejected the confirmation
	OutcomePending   Outcome = "pending"   // waiting for approval in the panel; not run
	OutcomeTimeout   Outcome = "timeout"   // did not finish within ToolTimeout
	OutcomePanic     Outcome = "panic"     // the handler panicked
	OutcomeCancelled Outcome = "cancelled" // the client went away or cancelled
	OutcomeInvalid   Outcome = "invalid"   // missing required arguments
)

// CallRecord describes one tools/call for the Audit hook.
type CallRecord struct {
	Tool        string
	Arguments   Args   // as sent; use SummarizeArgs for a log line
	Summary     string // Tool.Summary, when the tool has one
	Outcome     Outcome
	Error       string // the error text for every outcome but ok
	Confirm     Confirm
	ApprovalID  string
	SessionID   string
	RequestID   string
	StartedAt   time.Time
	Duration    time.Duration
	ResultBytes int
}

type ctxKey int

const (
	callerKey ctxKey = iota
	exchangeKey
)

// CallerFrom returns the caller of the MCP request ctx belongs to.
func CallerFrom(ctx context.Context) *Caller {
	c, _ := ctx.Value(callerKey).(*Caller)
	return c
}

// rawJSON marshals v compactly, never failing (errors become a JSON string).
func rawJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		b, _ = json.Marshal(err.Error())
	}
	return b
}
