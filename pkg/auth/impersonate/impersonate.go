// Package impersonate lets an authorised user sign in as another user on a
// golaravel session and switch back, like Filament's "sign in as". It is
// session-only: nothing here issues JWTs or access tokens for other users.
// See docs/impersonation.md.
package impersonate

import (
	"errors"
	"log"
	"net/http"

	"github.com/golaravel/golaravel/pkg/auth"
	"github.com/golaravel/golaravel/pkg/context"
	"github.com/golaravel/golaravel/pkg/session"
)

// SessionKey holds the id of the user who is impersonating.
const SessionKey = "_impersonator_id"

var (
	// ErrForbidden: no authenticated actor, no Can, or Can said no.
	ErrForbidden = errors.New("impersonate: not allowed")
	// ErrNested: the session is already impersonating someone.
	ErrNested = errors.New("impersonate: already impersonating, leave first")
	// ErrSelf: the target is the actor.
	ErrSelf = errors.New("impersonate: cannot impersonate yourself")
	// ErrNoSession: session.StartSession did not run on this request.
	ErrNoSession = auth.ErrNoSession
	// ErrNotFound: the target (Start) or the original account (Leave) does
	// not load. After Leave returns it the session has been ended, so the
	// caller should redirect to the login page.
	ErrNotFound = errors.New("impersonate: user not found")
)

// Manager configures impersonation.
type Manager struct {
	// Can decides whether actor may sign in as target. Required: nil
	// denies everyone.
	Can func(actor, target auth.Authenticatable) bool
	// OnChange is called once after a successful start (leaving=false) or
	// leave (leaving=true), e.g. to write an audit entry. For leave, actor
	// is the restored admin and target the user who was impersonated.
	OnChange func(actor, target auth.Authenticatable, leaving bool)
	// Users loads users by id. Required.
	Users auth.UserProvider
}

func (m *Manager) load(id string) auth.Authenticatable {
	if m.Users == nil || id == "" {
		return nil
	}
	u, err := m.Users.FindByID(id)
	if err != nil || u == nil {
		return nil
	}
	return u
}

// ImpersonatorID returns the id of the user signed in as the current user,
// or "" when nobody is impersonating.
func ImpersonatorID(c *context.Context) string {
	if s := session.FromContext(c); s != nil {
		return s.GetString(SessionKey)
	}
	return ""
}

// Start signs the current user in as targetID. Call it from a POST handler
// only. The session id is regenerated.
func (m *Manager) Start(c *context.Context, targetID string) error {
	sess := session.FromContext(c)
	if sess == nil {
		return ErrNoSession
	}
	if m.Can == nil {
		return ErrForbidden
	}
	actor := auth.User(c)
	if actor == nil {
		actor = m.load(auth.SessionUserID(c))
	}
	if actor == nil {
		return ErrForbidden
	}
	if sess.GetString(SessionKey) != "" {
		return ErrNested
	}
	actorID := actor.GetAuthIdentifier()
	if targetID == actorID {
		return ErrSelf
	}
	target := m.load(targetID)
	if target == nil {
		return ErrNotFound
	}
	if !m.Can(actor, target) {
		return ErrForbidden
	}
	if err := auth.Login(c, target); err != nil {
		return err
	}
	sess.Put(SessionKey, actorID)
	log.Printf("impersonate: user %s signed in as user %s", actorID, targetID)
	if m.OnChange != nil {
		m.OnChange(actor, target, false)
	}
	return nil
}

// Leave returns to the original account. When not impersonating it does
// nothing. When the original account no longer loads, the session is ended
// and ErrNotFound is returned (redirect to login; a second Leave is a
// no-op, so there is no loop). Call it from a POST handler only.
func (m *Manager) Leave(c *context.Context) error {
	sess := session.FromContext(c)
	if sess == nil {
		return ErrNoSession
	}
	origID := sess.GetString(SessionKey)
	if origID == "" {
		return nil
	}
	target := auth.User(c)
	if target == nil {
		target = m.load(auth.SessionUserID(c))
	}
	orig := m.load(origID)
	if orig == nil {
		if err := auth.Logout(c); err != nil {
			return err
		}
		log.Printf("impersonate: original user %s is gone, session ended", origID)
		return ErrNotFound
	}
	if err := auth.Login(c, orig); err != nil {
		return err
	}
	sess.Forget(SessionKey)
	targetID := ""
	if target != nil {
		targetID = target.GetAuthIdentifier()
	}
	log.Printf("impersonate: user %s returned from user %s", origID, targetID)
	if m.OnChange != nil && target != nil {
		m.OnChange(orig, target, true)
	}
	return nil
}

// BlockWhileImpersonating rejects requests other than GET, HEAD and OPTIONS
// with 403 {"message": ...} while the session is impersonating. Put it on
// routes that change credentials: password, two-factor, email change.
func BlockWhileImpersonating() context.HandlerFunc {
	return func(c *context.Context) error {
		switch c.Request.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			return c.Next()
		}
		if ImpersonatorID(c) == "" {
			return c.Next()
		}
		c.Abort()
		return c.JSON(http.StatusForbidden, map[string]string{"message": "This action is not available while signed in as another user."})
	}
}
