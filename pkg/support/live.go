package support

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/goccy/go-json"

	gcontext "github.com/hmmdlthf/golaravel/pkg/context"
)

const (
	liveKey          = "support.live"
	eventStream      = "text/event-stream"
	liveWriteTimeout = time.Minute
	// liveBeat is how often a stream with nothing to say sends a comment, so
	// that no proxy takes it for dead.
	liveBeat = 15 * time.Second
)

// liveAnswer sends what a turn reports, then its result, as server-sent
// events in the answer to the request that started the turn:
//
//	message  {"message", "ticket"}: the user's message is stored
//	step     {"kind", "label"}: the assistant started on this
//	text     {"text"}: the next piece of the reply
//	clear    {}: forget the text so far, it was not the reply yet
//	done     what the route answers without a stream
//	error    {"error"}: the code the route answers without a stream
//
// The last event is done or error. Until the first event nothing is sent, so
// a request that is refused gets its usual status and JSON.
type liveAnswer struct {
	h     *handlers
	c     *gcontext.Context
	begun bool // read and written only by the request's goroutine

	mu   sync.Mutex // guards the response between the turn and the beat
	gone bool       // the client went away
	quit chan struct{}
	beat sync.WaitGroup
}

// live makes the answer of the next handler a stream when the client asks for
// one. The turn then no longer ends with the connection: a user who opens
// another page finds the whole reply when they come back. StopReply ends it.
func (h *handlers) live(c *gcontext.Context) error {
	if !strings.Contains(c.Header("Accept"), eventStream) || !canFlush(c.Response.ResponseWriter) {
		return c.Next()
	}
	l := &liveAnswer{h: h, c: c, quit: make(chan struct{})}
	c.Set(liveKey, l)
	ctx := context.WithoutCancel(c.Request.Context())
	c.Request = c.Request.WithContext(WithProgress(ctx, l.progress))
	defer l.close()
	return c.Next()
}

// canFlush reports whether w, or a writer it wraps, sends data at once.
func canFlush(w http.ResponseWriter) bool {
	for {
		switch v := w.(type) {
		case http.Flusher, interface{ FlushError() error }:
			return true
		case interface{ Unwrap() http.ResponseWriter }:
			w = v.Unwrap()
		default:
			return false
		}
	}
}

func liveOf(c *gcontext.Context) *liveAnswer {
	v, _ := c.Get(liveKey)
	l, _ := v.(*liveAnswer)
	return l
}

// answer sends a route's result: as the last event of a stream that began,
// else as JSON.
func answer(c *gcontext.Context, status int, out any) error {
	if l := liveOf(c); l != nil && l.begun {
		return l.send("done", out)
	}
	return c.JSON(status, out)
}

func (l *liveAnswer) progress(p Progress) {
	switch {
	case p.Message != nil:
		state := ticketState(p.Ticket)
		state["id"] = p.Ticket.ID
		_ = l.send("message", map[string]any{"message": l.h.messageJSON(p.Message), "ticket": state})
	case p.Step != nil:
		_ = l.send("step", p.Step)
	case p.Clear:
		_ = l.send("clear", struct{}{})
	case p.Text != "":
		_ = l.send("text", map[string]string{"text": p.Text})
	}
}

// send writes one event. That the client went away is no error: the turn
// goes on without it.
func (l *liveAnswer) send(event string, data any) error {
	body, err := json.Marshal(data)
	if err != nil {
		return err
	}
	if !l.begun {
		l.begun = true
		l.c.SetHeader("Content-Type", eventStream)
		l.c.SetHeader("Cache-Control", "no-cache, no-transform")
		l.c.SetHeader("X-Accel-Buffering", "no")
		l.c.Response.WriteHeader(http.StatusOK)
		l.beat.Add(1)
		go l.keepAlive()
	}
	l.write(fmt.Sprintf("event: %s\ndata: %s\n\n", event, body))
	return nil
}

func (l *liveAnswer) write(s string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.gone {
		return
	}
	rc := http.NewResponseController(l.c.Response.ResponseWriter)
	// The server's write timeout covers a whole answer; this one takes as long
	// as the model does. Not every writer has deadlines.
	_ = rc.SetWriteDeadline(time.Now().Add(liveWriteTimeout))
	_, err := l.c.Response.Write([]byte(s))
	if err == nil {
		if err = rc.Flush(); errors.Is(err, http.ErrNotSupported) {
			err = nil
		}
	}
	l.gone = err != nil
}

func (l *liveAnswer) keepAlive() {
	defer l.beat.Done()
	tick := time.NewTicker(liveBeat)
	defer tick.Stop()
	for {
		select {
		case <-l.quit:
			return
		case <-tick.C:
			l.write(": still here\n\n")
		}
	}
}

func (l *liveAnswer) close() {
	close(l.quit)
	l.beat.Wait()
	if l.begun {
		// The connection may serve other requests: their time is their own.
		_ = http.NewResponseController(l.c.Response.ResponseWriter).SetWriteDeadline(time.Time{})
	}
}

// stopReply stops the reply being written on the user's ticket. "stopped" is
// false when there is none: it was finished, or another process writes it.
func (h *handlers) stopReply(c *gcontext.Context) error {
	id := currentUser(c)
	return c.JSON(http.StatusOK, map[string]bool{"stopped": h.svc.StopReply(c.Param("id"), id.UserKey, id.TenantID)})
}
