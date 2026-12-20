package signed

import (
	"errors"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

var (
	key1 = []byte("0123456789abcdef0123456789abcdef")
	key2 = []byte("fedcba9876543210fedcba9876543210")
	t0   = time.Unix(1_800_000_000, 0)
)

func newTest(keys ...[]byte) *Signer {
	s := New(keys...)
	s.now = func() time.Time { return t0 }
	return s
}

func params() url.Values {
	return url.Values{"a": {"1"}, "b": {"x y", "z"}}
}

func TestRoundTrip(t *testing.T) {
	s := newTest(key1)
	q := s.Sign("verify", "user-42", time.Hour, params())
	c, err := s.Verify(q, "verify")
	if err != nil {
		t.Fatal(err)
	}
	if c.Subject != "user-42" || c.Params.Get("a") != "1" || len(c.Params["b"]) != 2 {
		t.Fatalf("claims = %+v", c)
	}
	if !c.Expires.Equal(t0.Add(time.Hour)) {
		t.Fatalf("expires = %v", c.Expires)
	}
	full := s.URL("https://example.com/verify", "verify", "user-42", time.Hour, params())
	if _, err := s.Verify(full, "verify"); err != nil {
		t.Fatalf("full URL: %v", err)
	}
	if _, err := s.Verify(full+"#frag", "verify"); err != nil {
		t.Fatalf("fragment: %v", err)
	}
}

func TestTamperEachField(t *testing.T) {
	s := newTest(key1)
	base, _ := url.ParseQuery(s.Sign("verify", "user-42", time.Hour, params()))
	mutate := map[string]func(v url.Values){
		"subject": func(v url.Values) { v.Set("s", "user-43") },
		"exp":     func(v url.Values) { v.Set("exp", strconv.FormatInt(t0.Add(2*time.Hour).Unix(), 10)) },
		"param a": func(v url.Values) { v.Set("a", "2") },
		"param b": func(v url.Values) { v["b"] = []string{"x y"} },
		"added":   func(v url.Values) { v.Set("extra", "1") },
		"removed": func(v url.Values) { v.Del("a") },
		"sig flipped digit": func(v url.Values) {
			sig := []byte(v.Get("sig"))
			if sig[0] == '0' {
				sig[0] = '1'
			} else {
				sig[0] = '0'
			}
			v.Set("sig", string(sig))
		},
		"sig non-hex": func(v url.Values) { v.Set("sig", "zz") },
	}
	for name, f := range mutate {
		v := url.Values{}
		for k, vs := range base {
			v[k] = append([]string(nil), vs...)
		}
		f(v)
		if _, err := s.Verify(v.Encode(), "verify"); !errors.Is(err, ErrBadSignature) {
			t.Errorf("%s: err = %v, want ErrBadSignature", name, err)
		}
	}
}

func TestWrongPurpose(t *testing.T) {
	s := newTest(key1)
	q := s.Sign("verify", "u", time.Hour, nil)
	_, err := s.Verify(q, "unsubscribe")
	if !errors.Is(err, ErrPurpose) || !errors.Is(err, ErrBadSignature) {
		t.Fatalf("err = %v, want ErrPurpose and ErrBadSignature", err)
	}
}

func TestExpiredAtBoundary(t *testing.T) {
	s := newTest(key1)
	q := s.Sign("p", "u", 0, nil) // exp == now
	if _, err := s.Verify(q, "p"); err != nil {
		t.Fatalf("exp == now: %v", err)
	}
	q = s.Sign("p", "u", -time.Second, nil)
	if _, err := s.Verify(q, "p"); !errors.Is(err, ErrExpired) {
		t.Fatalf("exp == now-1s: %v", err)
	}
}

func TestKeyRotation(t *testing.T) {
	old := newTest(key1)
	q := old.Sign("p", "u", time.Hour, nil)
	rotated := newTest(key2, key1)
	if _, err := rotated.Verify(q, "p"); err != nil {
		t.Fatalf("old key after rotation: %v", err)
	}
	if _, err := newTest(key2).Verify(q, "p"); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("unknown key: %v", err)
	}
	// new links are signed with the first key only.
	nq := rotated.Sign("p", "u", time.Hour, nil)
	if _, err := newTest(key1).Verify(nq, "p"); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("new link must be signed by the first key, err = %v", err)
	}
}

func TestMalformed(t *testing.T) {
	s := newTest(key1)
	for name, in := range map[string]string{
		"empty":       "",
		"missing sig": "s=u&exp=1800000000",
		"bad exp":     "s=u&exp=soon&sig=abcd",
		"missing exp": "s=u&sig=abcd",
		"bad query":   "s=%zz&exp=1&sig=ab",
	} {
		if _, err := s.Verify(in, "p"); !errors.Is(err, ErrMalformed) {
			t.Errorf("%s: err = %v, want ErrMalformed", name, err)
		}
	}
}

func TestNoKeysNeverVerifies(t *testing.T) {
	s := New()
	q := s.Sign("p", "u", time.Hour, nil)
	if _, err := s.Verify(q, "p"); err == nil {
		t.Fatal("signer with no keys must not verify")
	}
}

func TestSubjectParamAmbiguity(t *testing.T) {
	s := newTest(key1)
	q1 := s.Sign("p", "a", time.Hour, url.Values{"k": {"v"}})
	q2 := s.Sign("p", "a", time.Hour, url.Values{"kv": {""}})
	v1, _ := url.ParseQuery(q1)
	v2, _ := url.ParseQuery(q2)
	if v1.Get("sig") == v2.Get("sig") {
		t.Fatal("canonical encoding must be unambiguous")
	}
}

func TestDetached(t *testing.T) {
	s := newTest(key1)
	exp := t0.Add(time.Hour)
	p := url.Values{"id": {"7"}}
	sig := s.SignDetached("verify", "u", exp, p)
	if !s.VerifyDetached("verify", "u", exp, p, sig) {
		t.Fatal("round trip")
	}
	if s.VerifyDetached("verify", "u2", exp, p, sig) {
		t.Error("subject tamper")
	}
	if s.VerifyDetached("verify", "u", exp.Add(time.Second), p, sig) {
		t.Error("exp tamper")
	}
	if s.VerifyDetached("verify", "u", exp, url.Values{"id": {"8"}}, sig) {
		t.Error("param tamper")
	}
	if s.VerifyDetached("other", "u", exp, p, sig) {
		t.Error("wrong purpose")
	}
	if s.VerifyDetached("verify", "u", exp, p, "") || s.VerifyDetached("verify", "u", exp, p, "nothex") {
		t.Error("bad sig strings")
	}
	// does not check expiry
	past := t0.Add(-time.Hour)
	ps := s.SignDetached("verify", "u", past, p)
	if !s.VerifyDetached("verify", "u", past, p, ps) {
		t.Error("detached must not check expiry")
	}
	// rotation
	rotated := newTest(key2, key1)
	if !rotated.VerifyDetached("verify", "u", exp, p, sig) {
		t.Error("rotation")
	}
	if newTest(key2).VerifyDetached("verify", "u", exp, p, sig) {
		t.Error("unknown key")
	}
	// Sign is built on the same data.
	q, _ := url.ParseQuery(s.Sign("verify", "u", time.Hour, p))
	if q.Get("sig") != sig {
		t.Error("Sign and SignDetached must agree")
	}
}

func TestDuplicateReservedParams(t *testing.T) {
	s := newTest(key1)
	q := s.Sign("p", "u", time.Hour, nil)
	other := s.Sign("p", "u2", time.Hour, nil)
	ov, _ := url.ParseQuery(other)
	for name, extra := range map[string]string{
		"s":   "&s=u2",
		"exp": "&exp=" + ov.Get("exp"),
		"sig": "&sig=" + ov.Get("sig"),
	} {
		if _, err := s.Verify(q+extra, "p"); !errors.Is(err, ErrMalformed) {
			t.Errorf("duplicate %s: err = %v, want ErrMalformed", name, err)
		}
		if _, err := s.Verify(extra[1:]+"&"+q, "p"); !errors.Is(err, ErrMalformed) {
			t.Errorf("duplicate %s first: err = %v, want ErrMalformed", name, err)
		}
	}
}

func TestVerifyBareQueryContainingQuestionMark(t *testing.T) {
	s := newTest(key1)
	p := url.Values{"next": {"/a?b=c"}}
	q := s.Sign("p", "u", time.Hour, p)
	c, err := s.Verify(q, "p")
	if err != nil {
		t.Fatalf("bare query with ? in a value: %v", err)
	}
	if c.Params.Get("next") != "/a?b=c" {
		t.Fatalf("params = %v", c.Params)
	}
	// the same value inside a full URL, and a raw (unescaped) ? in a bare query.
	full := s.URL("https://example.com/x", "p", "u", time.Hour, p)
	if _, err := s.Verify(full, "p"); err != nil {
		t.Fatalf("full URL: %v", err)
	}
	if _, err := s.Verify("/x?"+q, "p"); err != nil {
		t.Fatalf("path URL: %v", err)
	}
	raw := strings.Replace(q, "%3F", "?", 1)
	if raw == q {
		t.Fatal("test setup: expected an encoded ? in the query")
	}
	if _, err := s.Verify(raw, "p"); err != nil {
		t.Fatalf("bare query with raw ?: %v", err)
	}
}

func TestNilValueParamRoundTrips(t *testing.T) {
	s := newTest(key1)
	p := url.Values{"k": nil, "a": {"1"}}
	q := s.Sign("p", "u", time.Hour, p)
	if _, err := s.Verify(q, "p"); err != nil {
		t.Fatalf("nil-valued key: %v", err)
	}
	exp := t0.Add(time.Hour)
	if s.SignDetached("p", "u", exp, p) != s.SignDetached("p", "u", exp, url.Values{"a": {"1"}}) {
		t.Fatal("a key without values must not change the signature")
	}
}

func TestNewDropsEmptyKeys(t *testing.T) {
	if q := New().Sign("p", "u", time.Hour, nil); q != "" {
		t.Fatalf("no keys: Sign = %q, want empty", q)
	}
	if q := New(nil, []byte{}).Sign("p", "u", time.Hour, nil); q != "" {
		t.Fatalf("only empty keys: Sign = %q, want empty", q)
	}
	// a link signed with the empty key must not verify.
	forged := &Signer{keys: [][]byte{{}}, now: func() time.Time { return t0 }}
	q := forged.Sign("p", "u", time.Hour, nil)
	if _, err := New([]byte{}).Verify(q, "p"); err == nil {
		t.Fatal("empty key must fail closed")
	}
	// empty keys are dropped, usable ones stay.
	s := newTest([]byte{}, key1)
	q = s.Sign("p", "u", time.Hour, nil)
	if _, err := newTest(key1).Verify(q, "p"); err != nil {
		t.Fatalf("first usable key signs: %v", err)
	}
}

func TestMultiValueBoundary(t *testing.T) {
	s := newTest(key1)
	exp := t0.Add(time.Hour)
	a := s.SignDetached("p", "u", exp, url.Values{"k": {"a", "b"}})
	b := s.SignDetached("p", "u", exp, url.Values{"k": {"a"}, "k2": {"b"}})
	if a == b {
		t.Fatal("multi-value boundary must change the signature")
	}
}

type failingUsed struct{}

func (failingUsed) Use(string, time.Time) (bool, error) { return false, errors.New("store down") }

func TestSingleUse(t *testing.T) {
	used := NewMemoryUsed()
	s := newTest(key1).WithUsed(used)
	q := s.Sign("p", "u", time.Hour, nil)
	if _, err := s.Verify(q, "p"); err != nil {
		t.Fatalf("first use: %v", err)
	}
	if _, err := s.Verify(q, "p"); !errors.Is(err, ErrUsed) {
		t.Fatalf("second use: err = %v, want ErrUsed", err)
	}

	// a failed signature does not consume the link.
	q2 := s.Sign("p", "u2", time.Hour, nil)
	if _, err := s.Verify(q2, "other"); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("wrong purpose: %v", err)
	}
	if _, err := s.Verify(q2, "p"); err != nil {
		t.Fatalf("link consumed by a failed verify: %v", err)
	}

	// an expired link does not consume either.
	qe := s.Sign("p", "u3", -time.Second, nil)
	if _, err := s.Verify(qe, "p"); !errors.Is(err, ErrExpired) {
		t.Fatalf("expired: %v", err)
	}
	if n := used.len(); n != 2 {
		t.Fatalf("entries = %d, want 2", n)
	}

	// entries drop after until (swept on the next write).
	now := t0
	used.now = func() time.Time { return now }
	now = t0.Add(2 * time.Hour)
	if first, err := used.Use("fresh", now.Add(time.Hour)); err != nil || !first {
		t.Fatalf("Use fresh = %v, %v", first, err)
	}
	if n := used.len(); n != 1 {
		t.Fatalf("entries after sweep = %d, want 1", n)
	}
	// without a store, links verify repeatedly.
	plain := newTest(key1)
	pq := plain.Sign("p", "u", time.Hour, nil)
	for i := 0; i < 2; i++ {
		if _, err := plain.Verify(pq, "p"); err != nil {
			t.Fatalf("no store, try %d: %v", i, err)
		}
	}
}

func TestSingleUseStoreErrorFailsClosed(t *testing.T) {
	s := newTest(key1).WithUsed(failingUsed{})
	q := s.Sign("p", "u", time.Hour, nil)
	c, err := s.Verify(q, "p")
	if err == nil || c != nil {
		t.Fatalf("store error must fail closed, got %v, %v", c, err)
	}
	if errors.Is(err, ErrUsed) {
		t.Fatal("a store failure is not ErrUsed")
	}
}

func TestSingleUseIgnoresSignatureCase(t *testing.T) {
	s := newTest(key1).WithUsed(NewMemoryUsed())
	q := s.Sign("p", "u", time.Hour, nil)
	if _, err := s.Verify(q, "p"); err != nil {
		t.Fatalf("first use: %v", err)
	}
	v, _ := url.ParseQuery(q)
	v.Set("sig", strings.ToUpper(v.Get("sig")))
	if _, err := s.Verify(v.Encode(), "p"); !errors.Is(err, ErrUsed) {
		t.Fatalf("upper-cased sig replay: err = %v, want ErrUsed", err)
	}
}

// A prefix before '?' that has no '=' or '&' in its first segment is treated as
// a URL and dropped, so junk like "x/y?" in front of a signed query still
// verifies. Callers should pass the full URL or r.URL.RawQuery consistently.
func TestVerifyJunkPrefixIsTreatedAsURL(t *testing.T) {
	s := newTest(key1)
	q := s.Sign("p", "u", time.Hour, nil)
	if _, err := s.Verify("x/y?"+q, "p"); err != nil {
		t.Fatalf("junk prefix: %v", err)
	}
}
