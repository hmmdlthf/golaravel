// Package signed creates and verifies tamper-proof, expiring links.
//
// A signed query carries the subject (s), an expiry (exp, unix seconds), any
// extra parameters, and an HMAC-SHA256 signature (sig). The purpose is part of
// the key derivation but not of the URL, so a link made for one purpose never
// verifies for another.
package signed

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	// ErrBadSignature means the signature does not match: the link was
	// altered, signed with an unknown key, or made for another purpose.
	ErrBadSignature = errors.New("signed: invalid signature")
	// ErrExpired means the signature is valid but the link has expired.
	ErrExpired = errors.New("signed: link expired")
	// ErrPurpose is reported together with ErrBadSignature when verification
	// fails. The purpose is not in the URL, so a wrong purpose cannot be told
	// apart from tampering; use errors.Is with either.
	ErrPurpose = errors.New("signed: wrong purpose")
	// ErrMalformed means the input is not a well-formed signed link.
	ErrMalformed = errors.New("signed: malformed link")
	// ErrUsed means the link is valid but was already used. It is reported
	// only when a UsedStore is set with WithUsed.
	ErrUsed = errors.New("signed: link already used")
)

// Reserved query names; they are ignored in caller-supplied params.
const (
	paramSubject = "s"
	paramExpires = "exp"
	paramSig     = "sig"
)

// Claims is what a verified link asserts.
type Claims struct {
	Subject string
	Params  url.Values
	Expires time.Time
}

// Signer signs with its first key and verifies with all of them.
type Signer struct {
	keys [][]byte
	now  func() time.Time
	used UsedStore
}

// UsedStore records links that were consumed. Use reports whether sig is seen
// for the first time and keeps it until the given time, after which the entry
// may be dropped (the link is expired by then). Use must be atomic: of two
// concurrent calls with the same sig exactly one gets first == true.
type UsedStore interface {
	Use(sig string, until time.Time) (first bool, err error)
}

// MemoryUsed is an in-process UsedStore. It does not share state between
// processes; use a database-backed store when several instances serve links.
type MemoryUsed struct {
	mu  sync.Mutex
	m   map[string]time.Time
	now func() time.Time
}

// NewMemoryUsed returns an empty in-memory UsedStore.
func NewMemoryUsed() *MemoryUsed {
	return &MemoryUsed{m: map[string]time.Time{}, now: time.Now}
}

// Use implements UsedStore. Entries past their until time are swept on write.
func (u *MemoryUsed) Use(sig string, until time.Time) (bool, error) {
	u.mu.Lock()
	defer u.mu.Unlock()
	now := u.now()
	for k, t := range u.m {
		if now.After(t) {
			delete(u.m, k)
		}
	}
	if _, ok := u.m[sig]; ok {
		return false, nil
	}
	u.m[sig] = until
	return true, nil
}

func (u *MemoryUsed) len() int {
	u.mu.Lock()
	defer u.mu.Unlock()
	return len(u.m)
}

// WithUsed returns a copy of s that makes every link single-use: the second
// successful Verify of the same link returns ErrUsed. The store is consulted
// only after the signature and expiry pass, so a bad link never consumes
// anything. If the store fails, Verify fails closed with that error.
func (s *Signer) WithUsed(u UsedStore) *Signer {
	c := *s
	c.used = u
	return &c
}

// New returns a Signer. The first key signs; every key verifies, which allows
// key rotation. Empty keys are dropped; with no usable key Sign returns ""
// and nothing verifies.
func New(keys ...[]byte) *Signer {
	usable := make([][]byte, 0, len(keys))
	for _, k := range keys {
		if len(k) > 0 {
			usable = append(usable, k)
		}
	}
	return &Signer{keys: usable, now: time.Now}
}

func purposeKey(key []byte, purpose string) []byte {
	m := hmac.New(sha256.New, key)
	m.Write([]byte("golaravel:signed:" + purpose))
	return m.Sum(nil)
}

func writeLP(b *[]byte, s string) {
	*b = binary.BigEndian.AppendUint64(*b, uint64(len(s)))
	*b = append(*b, s...)
}

// canonical is the length-prefixed signed data: subject, exp, then params
// sorted by key (each with its value count and values in order).
func canonical(subject string, exp time.Time, params url.Values) []byte {
	var b []byte
	writeLP(&b, subject)
	writeLP(&b, strconv.FormatInt(exp.Unix(), 10))
	keys := make([]string, 0, len(params))
	for k := range params {
		if k == paramSubject || k == paramExpires || k == paramSig || len(params[k]) == 0 {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	b = binary.BigEndian.AppendUint64(b, uint64(len(keys)))
	for _, k := range keys {
		writeLP(&b, k)
		b = binary.BigEndian.AppendUint64(b, uint64(len(params[k])))
		for _, v := range params[k] {
			writeLP(&b, v)
		}
	}
	return b
}

func mac(key []byte, purpose string, data []byte) []byte {
	m := hmac.New(sha256.New, purposeKey(key, purpose))
	m.Write(data)
	return m.Sum(nil)
}

// SignDetached returns only the hex signature, over the same data Sign uses,
// so a caller can keep its own URL parameter names.
func (s *Signer) SignDetached(purpose, subject string, exp time.Time, params url.Values) string {
	if len(s.keys) == 0 {
		return ""
	}
	return hex.EncodeToString(mac(s.keys[0], purpose, canonical(subject, exp, params)))
}

// VerifyDetached reports whether sig is valid under any key, in constant time.
// It does not check expiry.
func (s *Signer) VerifyDetached(purpose, subject string, exp time.Time, params url.Values, sig string) bool {
	got, err := hex.DecodeString(sig)
	if err != nil || len(got) == 0 {
		return false
	}
	data := canonical(subject, exp, params)
	ok := 0
	for _, k := range s.keys {
		ok |= subtle.ConstantTimeCompare(got, mac(k, purpose, data))
	}
	return ok == 1
}

// Sign returns a query string holding s, exp, sig and the params. It returns
// "" when the Signer has no usable key.
//
// exp is whole unix seconds: the expiry is truncated to the second. For a key
// with several values the order of the values is part of the signature, so a
// reordered link does not verify. Keys without values are not signed.
func (s *Signer) Sign(purpose, subject string, ttl time.Duration, params url.Values) string {
	if len(s.keys) == 0 {
		return ""
	}
	exp := s.now().Add(ttl)
	q := url.Values{}
	for k, v := range params {
		if k == paramSubject || k == paramExpires || k == paramSig {
			continue
		}
		q[k] = append([]string(nil), v...)
	}
	q.Set(paramSubject, subject)
	q.Set(paramExpires, strconv.FormatInt(exp.Unix(), 10))
	q.Set(paramSig, s.SignDetached(purpose, subject, exp, params))
	return q.Encode()
}

// URL appends a signed query to base.
func (s *Signer) URL(base, purpose, subject string, ttl time.Duration, params url.Values) string {
	sep := "?"
	if strings.Contains(base, "?") {
		sep = "&"
	}
	q := s.Sign(purpose, subject, ttl, params)
	if q == "" {
		return ""
	}
	return base + sep + q
}

// looksLikeURL reports whether the text before a '?' is a URL prefix (scheme,
// host or path) rather than the start of a bare query string. Handlers should
// pass either the full URL or r.URL.RawQuery consistently.
func looksLikeURL(prefix string) bool {
	if prefix == "" || prefix[0] == '/' || strings.Contains(prefix, "://") {
		return true
	}
	first := prefix
	if i := strings.IndexByte(first, '/'); i >= 0 {
		first = first[:i]
	}
	return !strings.ContainsAny(first, "=&")
}

// Verify checks a full URL or a bare query string. Anything up to the first
// '?' is dropped only when it looks like a URL (a scheme, host or path); a
// bare query is parsed as is, even if a value contains '?'. A link where s,
// exp or sig appears more than once is malformed.
func (s *Signer) Verify(rawURLOrQuery, purpose string) (*Claims, error) {
	raw := rawURLOrQuery
	if i := strings.IndexByte(raw, '#'); i >= 0 {
		raw = raw[:i]
	}
	if i := strings.IndexByte(raw, '?'); i >= 0 && looksLikeURL(raw[:i]) {
		raw = raw[i+1:]
	}
	q, err := url.ParseQuery(raw)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrMalformed, err)
	}
	if len(q[paramSubject]) > 1 || len(q[paramExpires]) > 1 || len(q[paramSig]) > 1 {
		return nil, ErrMalformed
	}
	sig, expStr := q.Get(paramSig), q.Get(paramExpires)
	if sig == "" || expStr == "" || len(q[paramSubject]) == 0 {
		return nil, ErrMalformed
	}
	expUnix, err := strconv.ParseInt(expStr, 10, 64)
	if err != nil {
		return nil, ErrMalformed
	}
	subject := q.Get(paramSubject)
	exp := time.Unix(expUnix, 0)
	params := url.Values{}
	for k, v := range q {
		if k != paramSubject && k != paramExpires && k != paramSig {
			params[k] = v
		}
	}
	if !s.VerifyDetached(purpose, subject, exp, params, sig) {
		return nil, fmt.Errorf("%w (%w)", ErrBadSignature, ErrPurpose)
	}
	if s.now().After(exp) {
		return nil, ErrExpired
	}
	if s.used != nil {
		// hex decoding accepts either case; key the store on one form.
		first, err := s.used.Use(strings.ToLower(sig), exp)
		if err != nil {
			return nil, fmt.Errorf("signed: used store: %w", err)
		}
		if !first {
			return nil, ErrUsed
		}
	}
	return &Claims{Subject: subject, Params: params, Expires: exp}, nil
}
