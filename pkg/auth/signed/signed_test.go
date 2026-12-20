package signed

import (
	"errors"
	"net/url"
	"strconv"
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
		"subject":   func(v url.Values) { v.Set("s", "user-43") },
		"exp":       func(v url.Values) { v.Set("exp", strconv.FormatInt(t0.Add(2*time.Hour).Unix(), 10)) },
		"param a":   func(v url.Values) { v.Set("a", "2") },
		"param b":   func(v url.Values) { v["b"] = []string{"x y"} },
		"added":     func(v url.Values) { v.Set("extra", "1") },
		"removed":   func(v url.Values) { v.Del("a") },
		"sig":       func(v url.Values) { v.Set("sig", "00"+v.Get("sig")[2:]) },
		"sig upper": func(v url.Values) { v.Set("sig", "zz") },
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
	if !errors.Is(err, ErrPurpose) {
		t.Fatalf("err = %v, want ErrPurpose", err)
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
	if _, err := newTest(key1).Verify(nq, "p"); err == nil {
		t.Fatal("new link must be signed by the first key")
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
