package auth

import (
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/golaravel/golaravel/pkg/ratelimit"
)

// recStore wraps a store, records keys and can fail every call.
type recStore struct {
	ratelimit.Store
	mu   sync.Mutex
	keys []string
	fail bool
}

func (s *recStore) note(k string) {
	s.mu.Lock()
	s.keys = append(s.keys, k)
	s.mu.Unlock()
}

func (s *recStore) Hit(k string, m int, w time.Duration) (ratelimit.Result, error) {
	s.note(k)
	if s.fail {
		return ratelimit.Result{}, errors.New("store down")
	}
	return s.Store.Hit(k, m, w)
}

func (s *recStore) Status(k string, m int, w time.Duration) (ratelimit.Result, error) {
	s.note(k)
	if s.fail {
		return ratelimit.Result{}, errors.New("store down")
	}
	return s.Store.Status(k, m, w)
}

func useStore(t *testing.T) *recStore {
	t.Helper()
	prev := ratelimit.GetStore()
	rs := &recStore{Store: ratelimit.NewMemoryStore()}
	ratelimit.SetStore(rs)
	t.Cleanup(func() { ratelimit.SetStore(prev) })
	return rs
}

func setGlobals(t *testing.T) {
	t.Helper()
	la, lw, ta, tw, ra, rw := LoginAttempts, LoginWindow, TwoFactorAttempts, TwoFactorWindow, ResetEmails, ResetWindow
	t.Cleanup(func() {
		LoginAttempts, LoginWindow, TwoFactorAttempts, TwoFactorWindow, ResetEmails, ResetWindow = la, lw, ta, tw, ra, rw
	})
}

func TestDefaultsMatchControllerLimits(t *testing.T) {
	useStore(t)
	th := NewThrottle()
	for i := 1; i <= LoginAttempts; i++ {
		ok, _ := th.Allow("login", "a@x.io", "1.1.1.1")
		if !ok {
			t.Fatalf("attempt %d should be allowed", i)
		}
	}
	ok, retry := th.Allow("login", "a@x.io", "1.1.1.1")
	if ok {
		t.Fatal("attempt after the limit must be denied")
	}
	if retry < time.Second || retry > LoginWindow {
		t.Fatalf("retry-after %v outside [1s, %v]", retry, LoginWindow)
	}
	if retry%time.Second != 0 {
		t.Fatalf("retry-after must be whole seconds, got %v", retry)
	}
	// Same key as the controller derives, so both share one counter.
	if res, _ := ratelimit.Status(throttleKey("login", "a@x.io", "1.1.1.1"), LoginAttempts, LoginWindow); res.Allowed {
		t.Fatal("throttle must use the controller's key")
	}
	if LoginAttempts != 5 || LoginWindow != time.Minute || TwoFactorAttempts != 5 || TwoFactorWindow != 5*time.Minute || ResetEmails != 3 || ResetWindow != 15*time.Minute {
		t.Fatal("global defaults changed")
	}
}

func TestKindsUseTheirOwnLimits(t *testing.T) {
	useStore(t)
	th := NewThrottle()
	count := func(kind string) int {
		n := 0
		for i := 0; i < 20; i++ {
			if ok, _ := th.Allow(kind, "u1", "9.9.9.9"); !ok {
				break
			}
			n++
		}
		return n
	}
	if got := count("2fa"); got != TwoFactorAttempts {
		t.Fatalf("2fa allowed %d, want %d", got, TwoFactorAttempts)
	}
	if got := count("reset"); got != ResetEmails {
		t.Fatalf("reset allowed %d, want %d", got, ResetEmails)
	}
	// 2fa and reset key on the identifier alone, as the controller does.
	if res, _ := ratelimit.Status(throttleKey("2fa", "u1"), TwoFactorAttempts, TwoFactorWindow); res.Allowed {
		t.Fatal("2fa key must match throttleKey(\"2fa\", id)")
	}
	if res, _ := ratelimit.Status(throttleKey("reset", "u1"), ResetEmails, ResetWindow); res.Allowed {
		t.Fatal("reset key must match throttleKey(\"reset\", id)")
	}
}

func TestChangingGlobalsChangesLimits(t *testing.T) {
	useStore(t)
	setGlobals(t)
	LoginAttempts = 2
	th := NewThrottle()
	for i := 0; i < 2; i++ {
		if ok, _ := th.Allow("login", "g@x.io", "2.2.2.2"); !ok {
			t.Fatalf("attempt %d should pass", i+1)
		}
	}
	if ok, _ := th.Allow("login", "g@x.io", "2.2.2.2"); ok {
		t.Fatal("third attempt must be denied after lowering LoginAttempts")
	}
}

func TestSeparateKeysAreIndependent(t *testing.T) {
	useStore(t)
	th := NewThrottle()
	for i := 0; i < LoginAttempts; i++ {
		th.Allow("login", "a@x.io", "1.1.1.1")
	}
	if ok, _ := th.Allow("login", "a@x.io", "1.1.1.1"); ok {
		t.Fatal("a@x.io should be blocked")
	}
	if ok, _ := th.Allow("login", "b@x.io", "1.1.1.1"); !ok {
		t.Fatal("other identifier must be unaffected")
	}
	if ok, _ := th.Allow("login", "a@x.io", "3.3.3.3"); !ok {
		t.Fatal("other IP must be unaffected for the per-identifier limit")
	}
	if ok, _ := th.Allow("2fa", "a@x.io", ""); !ok {
		t.Fatal("other kind must be unaffected")
	}
}

func TestIPLimitOptIn(t *testing.T) {
	useStore(t)
	// Off by default: many different identifiers from one IP are fine.
	th := NewThrottle()
	for i := 0; i < 20; i++ {
		id := string(rune('a'+i)) + "@x.io"
		if ok, _ := th.Allow("login", id, "5.5.5.5"); !ok {
			t.Fatalf("no IP limit by default, got denied at %d", i)
		}
	}
	// Opt in: 3 per hour per IP across identifiers.
	th = NewThrottle(WithIPLimit(3, time.Hour))
	for i := 0; i < 3; i++ {
		id := string(rune('a'+i)) + "@y.io"
		if ok, _ := th.Allow("login", id, "6.6.6.6"); !ok {
			t.Fatalf("attempt %d under the IP limit should pass", i+1)
		}
	}
	ok, retry := th.Allow("login", "z@y.io", "6.6.6.6")
	if ok || retry < time.Second {
		t.Fatalf("IP limit should deny with retry-after, got ok=%v retry=%v", ok, retry)
	}
	if ok, _ := th.Allow("login", "z@y.io", "7.7.7.7"); !ok {
		t.Fatal("a different IP is unaffected")
	}
}

func TestResetClearsFailures(t *testing.T) {
	useStore(t)
	th := NewThrottle()
	for i := 0; i < LoginAttempts; i++ {
		th.Allow("login", "r@x.io", "1.1.1.1")
	}
	if ok, _ := th.Allow("login", "r@x.io", "1.1.1.1"); ok {
		t.Fatal("should be blocked before reset")
	}
	th.Reset("login", "r@x.io", "1.1.1.1")
	if ok, _ := th.Allow("login", "r@x.io", "1.1.1.1"); !ok {
		t.Fatal("success must clear the failures")
	}
}

func TestStoreErrorFailsClosed(t *testing.T) {
	rs := useStore(t)
	rs.fail = true
	th := NewThrottle()
	ok, retry, err := th.Check("login", "a@x.io", "1.1.1.1")
	if ok {
		t.Fatal("store error must deny")
	}
	if !errors.Is(err, ErrThrottleStore) {
		t.Fatalf("want ErrThrottleStore, got %v", err)
	}
	if retry < time.Second {
		t.Fatalf("retry-after must be at least 1s, got %v", retry)
	}
	if ok, _ := th.Allow("login", "a@x.io", "1.1.1.1"); ok {
		t.Fatal("Allow must deny on store error too")
	}
	if ok, _, err := th.Check("bogus", "a", "b"); ok || err == nil {
		t.Fatal("unknown kind must be denied with an error")
	}
}

func TestConcurrentAllowIsBounded(t *testing.T) {
	useStore(t)
	th := NewThrottle()
	const n = 200
	var allowed atomic.Int64
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if ok, _ := th.Allow("login", "c@x.io", "8.8.8.8"); ok {
				allowed.Add(1)
			}
		}()
	}
	close(start)
	wg.Wait()
	if got := allowed.Load(); got != int64(LoginAttempts) {
		t.Fatalf("allowed %d concurrent attempts, want exactly %d", got, LoginAttempts)
	}
}

func TestKeysDoNotContainRawIdentifier(t *testing.T) {
	rs := useStore(t)
	th := NewThrottle(WithIPLimit(10, time.Minute))
	th.Allow("login", "Secret.Person@Example.com", "203.0.113.77")
	th.Reset("login", "Secret.Person@Example.com", "203.0.113.77")
	if len(rs.keys) == 0 {
		t.Fatal("no keys seen")
	}
	for _, k := range rs.keys {
		l := strings.ToLower(k)
		if strings.Contains(l, "secret") || strings.Contains(l, "example.com") || strings.Contains(k, "203.0.113.77") {
			t.Fatalf("raw identifier or IP leaked into limiter key %q", k)
		}
	}
}

func TestRetrySecondsRoundsUpWithMinimumOne(t *testing.T) {
	cases := map[time.Duration]int{0: 1, time.Millisecond: 1, time.Second: 1, 1500 * time.Millisecond: 2, 59*time.Second + time.Nanosecond: 60}
	for in, want := range cases {
		if got := retrySeconds(in); got != want {
			t.Errorf("retrySeconds(%v)=%d want %d", in, got, want)
		}
	}
}

func TestSuccessesWithResetNeverThrottle(t *testing.T) {
	useStore(t)
	th := NewThrottle()
	for _, c := range []struct{ kind, id, ip string }{{"login", "s@x.io", "1.1.1.1"}, {"2fa", "u9", ""}} {
		for i := 0; i < 6; i++ {
			if ok, _ := th.Allow(c.kind, c.id, c.ip); !ok {
				t.Fatalf("%s cycle %d denied despite Reset on success", c.kind, i+1)
			}
			th.Reset(c.kind, c.id, c.ip)
		}
	}
}

func TestFailuresWithoutResetAreDeniedOnSixth(t *testing.T) {
	useStore(t)
	th := NewThrottle()
	for i := 0; i < 5; i++ {
		if ok, _ := th.Allow("login", "f@x.io", "1.1.1.1"); !ok {
			t.Fatalf("failure %d should be allowed", i+1)
		}
	}
	if ok, _ := th.Allow("login", "f@x.io", "1.1.1.1"); ok {
		t.Fatal("sixth must be denied")
	}
}

func TestResetKindCapSurvivesReset(t *testing.T) {
	useStore(t)
	th := NewThrottle()
	for i := 0; i < ResetEmails; i++ {
		if ok, _ := th.Allow("reset", "e@x.io", ""); !ok {
			t.Fatalf("email %d should be allowed", i+1)
		}
		th.Reset("reset", "e@x.io", "")
	}
	if ok, _ := th.Allow("reset", "e@x.io", ""); ok {
		t.Fatal("Reset must not lift the reset-email cap")
	}
}
