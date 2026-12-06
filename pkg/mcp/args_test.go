package mcp

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestArgsGetters(t *testing.T) {
	var a Args
	_ = json.Unmarshal([]byte(`{"i":12,"f":12.0,"half":12.5,"s":" 34 ","sf":"5.0","bad":"x","big":1e30,
		"b1":true,"b2":"yes","b3":1,"b4":"no","name":"  Mug ","list":["a",2,""],"one":"x",
		"d":"2026-12-07","dt":"2026-12-07T10:30:00","z":"2026-12-07T10:30:00+03:00"}`), &a)

	ints := map[string]struct {
		v  int64
		ok bool
	}{"i": {12, true}, "f": {12, true}, "half": {0, false}, "s": {34, true}, "sf": {5, true}, "bad": {0, false}, "big": {0, false}, "missing": {0, false}}
	for k, want := range ints {
		if v, ok := a.Int64(k); v != want.v || ok != want.ok {
			t.Errorf("Int64(%s) = %d %v", k, v, ok)
		}
	}
	if f, ok := a.Float64("half"); f != 12.5 || !ok {
		t.Error("Float64 half")
	}
	if f, ok := a.Float64("s"); f != 34 || !ok {
		t.Error("Float64 string")
	}
	for k, want := range map[string]bool{"b1": true, "b2": true, "b3": true, "b4": false, "missing": false} {
		if a.Bool(k) != want {
			t.Errorf("Bool(%s)", k)
		}
	}
	if a.String("name") != "Mug" || a.String("i") != "12" || a.String("b1") != "true" || a.String("missing") != "" {
		t.Error("String")
	}
	if got := a.Strings("list"); !reflect.DeepEqual(got, []string{"a", "2"}) {
		t.Errorf("Strings %v", got)
	}
	if got := a.Strings("one"); !reflect.DeepEqual(got, []string{"x"}) {
		t.Errorf("Strings one %v", got)
	}

	riyadh := time.FixedZone("AST", 3*3600)
	if d, ok := a.Time("d", riyadh); !ok || !d.Equal(time.Date(2026, 12, 7, 0, 0, 0, 0, riyadh)) {
		t.Errorf("date %v", d)
	}
	if d, ok := a.Time("dt", riyadh); !ok || d.Hour() != 10 || d.Location() != riyadh {
		t.Errorf("datetime %v", d)
	}
	if d, ok := a.Time("z", nil); !ok || !d.Equal(time.Date(2026, 12, 7, 7, 30, 0, 0, time.UTC)) {
		t.Errorf("zoned %v", d)
	}
	if _, ok := a.Time("bad", nil); ok {
		t.Error("bad time")
	}

	var dst struct {
		Name string `json:"name"`
		I    int    `json:"i"`
	}
	if err := a.Decode(&dst); err != nil || dst.I != 12 || dst.Name != "  Mug " {
		t.Errorf("Decode %+v %v", dst, err)
	}
}

func TestArgsHashIsStable(t *testing.T) {
	var a, b, c Args
	_ = json.Unmarshal([]byte(`{"x":1,"y":{"b":2,"a":[1,2]}}`), &a)
	_ = json.Unmarshal([]byte(`{"y":{"a":[1,2],"b":2},"x":1}`), &b)
	_ = json.Unmarshal([]byte(`{"x":1,"y":{"b":2,"a":[2,1]}}`), &c)
	if a.Hash() != b.Hash() || a.Hash() == c.Hash() {
		t.Fatal("hash")
	}
}

func TestSummarizeArgs(t *testing.T) {
	got := SummarizeArgs(Args{"b": strings.Repeat("x", 50), "a": 1.0, "c": map[string]any{"k": true}}, 10)
	if got != `a=1 b="xxxxxxxxx…(52 chars) c={"k":true}` {
		t.Fatalf("%s", got)
	}
}
