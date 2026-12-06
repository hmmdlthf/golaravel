package mcp

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Args are a tool call's arguments. The getters accept the shapes AI apps
// send: numbers as strings, whole floats as integers, "true"/"1" as
// booleans.
type Args map[string]any

// Has reports whether name was sent (even as null).
func (a Args) Has(name string) bool {
	_, ok := a[name]
	return ok
}

// String returns the argument as a trimmed string ("" when missing).
// Numbers and booleans are formatted.
func (a Args) String(name string) string {
	switch v := a[name].(type) {
	case string:
		return strings.TrimSpace(v)
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case json.Number:
		return v.String()
	case bool:
		return strconv.FormatBool(v)
	case int:
		return strconv.Itoa(v)
	case int64:
		return strconv.FormatInt(v, 10)
	}
	return ""
}

// Int64 returns the argument as an integer: 12, 12.0 and "12" all work;
// 12.5, "x" and a missing argument do not.
func (a Args) Int64(name string) (int64, bool) {
	switch v := a[name].(type) {
	case float64:
		if v != math.Trunc(v) || math.IsInf(v, 0) || v > math.MaxInt64 || v < math.MinInt64 {
			return 0, false
		}
		return int64(v), true
	case int:
		return int64(v), true
	case int64:
		return v, true
	case json.Number:
		if n, err := v.Int64(); err == nil {
			return n, true
		}
		f, err := v.Float64()
		if err == nil && f == math.Trunc(f) {
			return int64(f), true
		}
	case string:
		s := strings.TrimSpace(v)
		if n, err := strconv.ParseInt(s, 10, 64); err == nil {
			return n, true
		}
		if f, err := strconv.ParseFloat(s, 64); err == nil && f == math.Trunc(f) && !math.IsInf(f, 0) {
			return int64(f), true
		}
	}
	return 0, false
}

// Float64 returns the argument as a number (also from a numeric string).
func (a Args) Float64(name string) (float64, bool) {
	switch v := a[name].(type) {
	case float64:
		return v, true
	case int:
		return float64(v), true
	case int64:
		return float64(v), true
	case json.Number:
		f, err := v.Float64()
		return f, err == nil
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		return f, err == nil
	}
	return 0, false
}

// Bool returns the argument as a boolean: true, "true", "yes", "1" and 1
// are true; anything else (or missing) is false.
func (a Args) Bool(name string) bool {
	switch v := a[name].(type) {
	case bool:
		return v
	case float64:
		return v == 1
	case int:
		return v == 1
	case string:
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "true", "yes", "1", "on":
			return true
		}
	}
	return false
}

// Time parses the argument as RFC 3339, "2006-01-02T15:04:05" or a date
// "2006-01-02". Times without a zone, and dates, are read in loc (UTC when
// nil): the workspace's timezone.
func (a Args) Time(name string, loc *time.Location) (time.Time, bool) {
	s := a.String(name)
	if s == "" {
		return time.Time{}, false
	}
	if loc == nil {
		loc = time.UTC
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t, true
	}
	for _, layout := range []string{"2006-01-02T15:04:05", "2006-01-02 15:04:05", "2006-01-02T15:04", "2006-01-02"} {
		if t, err := time.ParseInLocation(layout, s, loc); err == nil {
			return t, true
		}
	}
	return time.Time{}, false
}

// Strings returns a list argument as strings (a single string is a list of
// one).
func (a Args) Strings(name string) []string {
	switch v := a[name].(type) {
	case []any:
		out := make([]string, 0, len(v))
		for i := range v {
			if s := (Args{"v": v[i]}).String("v"); s != "" {
				out = append(out, s)
			}
		}
		return out
	case []string:
		return v
	case string:
		if s := strings.TrimSpace(v); s != "" {
			return []string{s}
		}
	}
	return nil
}

// Decode copies the arguments into dst (a pointer to a struct with json
// tags), through JSON.
func (a Args) Decode(dst any) error {
	raw, err := json.Marshal(a)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, dst)
}

// Hash is a stable hash of the arguments (keys sorted at every level), so
// an approval matches only the exact call it was given for.
func (a Args) Hash() string {
	raw, _ := json.Marshal(map[string]any(a)) // encoding/json sorts map keys
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// SummarizeArgs renders arguments for a log line: keys sorted, long values
// cut to max characters (max <= 0 uses 120).
func SummarizeArgs(a Args, max int) string {
	if max <= 0 {
		max = 120
	}
	keys := make([]string, 0, len(a))
	for k := range a {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		var v string
		switch x := a[k].(type) {
		case string:
			v = strconv.Quote(x)
		default:
			v = string(rawJSON(x))
		}
		if r := []rune(v); len(r) > max {
			v = string(r[:max]) + fmt.Sprintf("…(%d chars)", len(r))
		}
		parts = append(parts, k+"="+v)
	}
	return strings.Join(parts, " ")
}
