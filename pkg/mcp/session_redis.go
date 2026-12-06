package mcp

import (
	"context"
	"encoding/json"
	"strconv"
	"time"

	"github.com/golaravel/golaravel/pkg/redis"
)

// RedisSessions keeps sessions in Redis, so every app instance sees them
// and a client's reply reaches the call waiting for it on any instance.
type RedisSessions struct {
	client *redis.Client
	prefix string
	mail   *mailbox
}

// NewRedisSessions stores sessions under prefix (default "mcp:").
func NewRedisSessions(client *redis.Client, prefix string) *RedisSessions {
	if prefix == "" {
		prefix = "mcp:"
	}
	return &RedisSessions{client: client, prefix: prefix, mail: newMailbox()}
}

func (r *RedisSessions) key(id string) string { return r.prefix + "session:" + id }
func (r *RedisSessions) replyKey(sessionID, requestID string) string {
	return r.prefix + "reply:" + sessionID + ":" + requestID
}

func ms(d time.Duration) string { return strconv.FormatInt(d.Milliseconds(), 10) }

func (r *RedisSessions) Create(_ context.Context, s *Session, ttl time.Duration) error {
	raw, err := json.Marshal(s)
	if err != nil {
		return err
	}
	_, err = r.client.Do("SET", r.key(s.ID), string(raw), "PX", ms(ttl))
	return err
}

func (r *RedisSessions) Get(_ context.Context, id string) (*Session, error) {
	v, ok, err := redis.String(r.client.Do("GET", r.key(id)))
	if err != nil || !ok {
		return nil, err
	}
	var s Session
	if err := json.Unmarshal([]byte(v), &s); err != nil {
		return nil, nil // unreadable: treat as gone, the client re-initializes
	}
	return &s, nil
}

func (r *RedisSessions) Touch(_ context.Context, id string, ttl time.Duration) error {
	_, err := r.client.Do("PEXPIRE", r.key(id), ms(ttl))
	return err
}

func (r *RedisSessions) Delete(_ context.Context, id string) error {
	_, err := r.client.Do("DEL", r.key(id))
	return err
}

func (r *RedisSessions) expectKey(sessionID, requestID string) string {
	return r.prefix + "expect:" + sessionID + ":" + requestID
}

// Expect marks the request as sent, in this instance and in Redis, so any
// instance can accept its reply.
func (r *RedisSessions) Expect(_ context.Context, sessionID, requestID string, ttl time.Duration) error {
	r.mail.expect(sessionID + "\x1f" + requestID)
	_, err := r.client.Do("SET", r.expectKey(sessionID, requestID), "1", "PX", ms(ttl))
	return err
}

// Deliver hands the reply to a waiter in this instance, or, when the
// request is expected, leaves it in Redis for the instance that waits.
func (r *RedisSessions) Deliver(_ context.Context, sessionID, requestID string, reply json.RawMessage) error {
	if r.mail.deliver(sessionID+"\x1f"+requestID, reply) {
		_, err := r.client.Do("DEL", r.expectKey(sessionID, requestID))
		return err
	}
	_, ok, err := redis.String(r.client.Do("GETDEL", r.expectKey(sessionID, requestID)))
	if err != nil || !ok {
		return err // not expected: dropped
	}
	_, err = r.client.Do("SET", r.replyKey(sessionID, requestID), string(reply), "PX", ms(10*time.Minute))
	return err
}

func (r *RedisSessions) Await(ctx context.Context, sessionID, requestID string) (json.RawMessage, error) {
	key := r.replyKey(sessionID, requestID)
	return r.mail.await(ctx, sessionID+"\x1f"+requestID, func() (json.RawMessage, bool) {
		v, ok, err := redis.String(r.client.Do("GETDEL", key))
		if err != nil || !ok {
			return nil, false
		}
		return json.RawMessage(v), true
	})
}
