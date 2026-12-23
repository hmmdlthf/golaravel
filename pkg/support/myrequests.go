package support

import (
	"context"
	"net/http"
	"time"

	gcontext "github.com/hmmdlthf/golaravel/pkg/context"
)

// RequestSteps is the number of steps every request goes through, in this
// order: sent, with the developers, planned, in progress, done.
const RequestSteps = 5

// UserRequest is one bug report or feature request as the person who made it
// sees it: what it is about and how far it is. It never names the tracker.
type UserRequest struct {
	ID       string `json:"id"`
	TicketID string `json:"ticket_id"` // the conversation it came from
	Kind     string `json:"kind"`      // IntakeBug | IntakeFeature
	Summary  string `json:"summary"`
	// State is the queue's state: pending, with_developer, accepted, quoted,
	// agreed, in_progress, done or rejected.
	State string `json:"state"`
	// Step is the last step reached, 1 to RequestSteps. A rejected request
	// keeps the step it had reached.
	Step      int       `json:"step"`
	Steps     int       `json:"steps"`
	Reason    string    `json:"reason,omitempty"` // why it was rejected
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// SetUserRequests sets the hook that lists what a user asked for, newest
// first; requests.Queue.Attach sets it. Without one GET /requests answers 404
// and GET /config says "requests": false.
func (s *Service) SetUserRequests(fn func(ctx context.Context, id Identity) ([]UserRequest, error)) {
	s.mu.Lock()
	s.userRequests = fn
	s.mu.Unlock()
}

func (s *Service) userRequestsHook() func(ctx context.Context, id Identity) ([]UserRequest, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.userRequests
}

// listRequests answers the requests of the signed-in user.
func (h *handlers) listRequests(c *gcontext.Context) error {
	fn := h.svc.userRequestsHook()
	if fn == nil {
		return respondNotFound(c)
	}
	c.SetHeader("Cache-Control", "private, no-store")
	list, err := fn(c.Context(), *currentUser(c))
	if err != nil {
		return h.serverError(c, "", err)
	}
	if list == nil {
		list = []UserRequest{}
	}
	return c.JSON(http.StatusOK, map[string]any{"requests": list})
}
