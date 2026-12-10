package notification

import (
	"context"
	"sort"
	"strings"
	"sync"
	"time"
)

// Device is an installed app that can receive pushes: a native Android or
// iOS app (an FCM or APNs token) or an installed web app (a Web Push
// subscription, stored as its JSON in Token).
type Device struct {
	Token string `json:"token"`
	// Platform is "android", "ios" or "web".
	Platform string `json:"platform"`
	// Subject is the account the device is signed in to.
	Subject string `json:"subject"`
	// App names the app build, for platforms with several (optional).
	App       string    `json:"app,omitempty"`
	Name      string    `json:"name,omitempty"`
	UpdatedAt time.Time `json:"updated_at"`
}

// DeviceStore keeps the devices each account has signed in on, so pushes
// (and verify.AppSender codes) reach them. Apps back it with a table;
// MemoryDeviceStore is for tests and development.
type DeviceStore interface {
	// Register adds or refreshes a device for subject. A token moves to the
	// new subject when another account signs in on the same device.
	Register(ctx context.Context, d Device) error
	// Remove forgets a token (sign-out, or the provider reported it dead).
	Remove(ctx context.Context, token string) error
	// Devices lists subject's devices, newest first.
	Devices(ctx context.Context, subject string) ([]Device, error)
}

// MemoryDeviceStore is an in-memory DeviceStore.
type MemoryDeviceStore struct {
	mu      sync.Mutex
	byToken map[string]Device
}

// NewMemoryDeviceStore creates an empty store.
func NewMemoryDeviceStore() *MemoryDeviceStore {
	return &MemoryDeviceStore{byToken: map[string]Device{}}
}

// Register adds or refreshes d.
func (s *MemoryDeviceStore) Register(_ context.Context, d Device) error {
	d.Token = strings.TrimSpace(d.Token)
	if d.Token == "" || d.Subject == "" {
		return nil
	}
	if d.UpdatedAt.IsZero() {
		d.UpdatedAt = time.Now()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.byToken[d.Token] = d
	return nil
}

// Remove forgets token.
func (s *MemoryDeviceStore) Remove(_ context.Context, token string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.byToken, strings.TrimSpace(token))
	return nil
}

// Devices lists subject's devices, newest first.
func (s *MemoryDeviceStore) Devices(_ context.Context, subject string) ([]Device, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Device
	for _, d := range s.byToken {
		if d.Subject == subject {
			out = append(out, d)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt.After(out[j].UpdatedAt) })
	return out, nil
}
