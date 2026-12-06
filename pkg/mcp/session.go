package mcp

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"sync"
	"time"
)

// DefaultSessionTTL is how long an idle session lives.
const DefaultSessionTTL = 24 * time.Hour

// ErrNoReply is returned by SessionStore.Await when no reply arrived
// before the context ended.
var ErrNoReply = errors.New("mcp: no reply from the client")

// Session is what the server remembers about one MCP connection
// (Mcp-Session-Id) between HTTP requests: who opened it and what the client
// supports.
type Session struct {
	ID              string         `json:"id"`
	CallerKey       string         `json:"caller_key"`
	ProtocolVersion string         `json:"protocol_version"`
	ClientName      string         `json:"client_name,omitempty"`
	ClientVersion   string         `json:"client_version,omitempty"`
	Elicitation     ElicitSupport  `json:"elicitation"`
	CreatedAt       time.Time      `json:"created_at"`
	Values          map[string]any `json:"values,omitempty"`
}

// ElicitSupport is which elicitation modes the client declared.
type ElicitSupport struct {
	Form bool `json:"form,omitempty"`
	URL  bool `json:"url,omitempty"`
}

// SessionStore keeps sessions and carries the client's replies to requests
// the server sent during a call (elicitation). With several app instances
// the reply can reach another instance than the one waiting, so the store
// must be shared (RedisSessions).
type SessionStore interface {
	// Create saves a new session; it expires after ttl without Touch.
	Create(ctx context.Context, s *Session, ttl time.Duration) error
	// Get returns the session, or nil (and no error) when it does not
	// exist or expired.
	Get(ctx context.Context, id string) (*Session, error)
	// Touch extends the session's life by ttl.
	Touch(ctx context.Context, id string, ttl time.Duration) error
	Delete(ctx context.Context, id string) error
	// Expect is called before the server sends request requestID; only
	// expected replies are kept, for at most ttl.
	Expect(ctx context.Context, sessionID, requestID string, ttl time.Duration) error
	// Deliver hands the client's reply to the server request requestID.
	// A reply nobody expects is dropped.
	Deliver(ctx context.Context, sessionID, requestID string, reply json.RawMessage) error
	// Await waits for that reply until ctx ends (then ErrNoReply).
	Await(ctx context.Context, sessionID, requestID string) (json.RawMessage, error)
}

// MemorySessions keeps sessions in process memory: one app instance, or
// tests.
type MemorySessions struct {
	mu       sync.Mutex
	sessions map[string]memSession
	mail     *mailbox
	lastGC   time.Time
}

type memSession struct {
	s   Session
	exp time.Time
}

// NewMemorySessions returns an empty in-memory store.
func NewMemorySessions() *MemorySessions {
	return &MemorySessions{sessions: map[string]memSession{}, mail: newMailbox()}
}

func (m *MemorySessions) Create(_ context.Context, s *Session, ttl time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	if now.Sub(m.lastGC) > time.Minute {
		for id, ms := range m.sessions {
			if now.After(ms.exp) {
				delete(m.sessions, id)
			}
		}
		m.lastGC = now
	}
	m.sessions[s.ID] = memSession{s: *s, exp: now.Add(ttl)}
	return nil
}

func (m *MemorySessions) Get(_ context.Context, id string) (*Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ms, ok := m.sessions[id]
	if !ok || time.Now().After(ms.exp) {
		delete(m.sessions, id)
		return nil, nil
	}
	s := ms.s
	return &s, nil
}

func (m *MemorySessions) Touch(_ context.Context, id string, ttl time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if ms, ok := m.sessions[id]; ok {
		ms.exp = time.Now().Add(ttl)
		m.sessions[id] = ms
	}
	return nil
}

func (m *MemorySessions) Delete(_ context.Context, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.sessions, id)
	return nil
}

func (m *MemorySessions) Expect(_ context.Context, sessionID, requestID string, _ time.Duration) error {
	m.mail.expect(sessionID + "\x1f" + requestID)
	return nil
}

func (m *MemorySessions) Deliver(_ context.Context, sessionID, requestID string, reply json.RawMessage) error {
	m.mail.deliver(sessionID+"\x1f"+requestID, reply)
	return nil
}

func (m *MemorySessions) Await(ctx context.Context, sessionID, requestID string) (json.RawMessage, error) {
	return m.mail.await(ctx, sessionID+"\x1f"+requestID, nil)
}

// mailbox matches replies to the requests this process is waiting for.
type mailbox struct {
	mu      sync.Mutex
	waiters map[string]chan json.RawMessage
}

func newMailbox() *mailbox {
	return &mailbox{waiters: map[string]chan json.RawMessage{}}
}

// expect opens a slot for key's reply.
func (b *mailbox) expect(key string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if _, ok := b.waiters[key]; !ok {
		b.waiters[key] = make(chan json.RawMessage, 1)
	}
}

// deliver hands raw to key's slot; false when nobody here expects it.
func (b *mailbox) deliver(key string, raw json.RawMessage) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	ch, ok := b.waiters[key]
	if !ok {
		return false
	}
	select {
	case ch <- raw: // the first reply wins; await closes the slot
	default:
	}
	return true
}

// await waits for key's reply; poll, when set, is called every 100ms to
// look elsewhere (another instance's reply in Redis). The slot is closed
// when await returns.
func (b *mailbox) await(ctx context.Context, key string, poll func() (json.RawMessage, bool)) (json.RawMessage, error) {
	b.mu.Lock()
	ch, ok := b.waiters[key]
	if !ok {
		ch = make(chan json.RawMessage, 1)
		b.waiters[key] = ch
	}
	b.mu.Unlock()
	defer func() {
		b.mu.Lock()
		if b.waiters[key] == ch {
			delete(b.waiters, key)
		}
		b.mu.Unlock()
	}()

	var tick <-chan time.Time
	if poll != nil {
		t := time.NewTicker(100 * time.Millisecond)
		defer t.Stop()
		tick = t.C
	}
	for {
		select {
		case raw := <-ch:
			return raw, nil
		case <-tick:
			if raw, ok := poll(); ok {
				return raw, nil
			}
		case <-ctx.Done():
			return nil, ErrNoReply
		}
	}
}

// newID returns a random URL-safe id with n bytes of entropy.
func newID(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}
