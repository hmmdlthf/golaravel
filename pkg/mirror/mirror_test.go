package mirror

import (
	"compress/gzip"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/hmmdlthf/golaravel/pkg/context"
)

type item struct {
	ID    int     `json:"id"`
	Price float64 `json:"price"`
}

func key(i item) string { return strconv.Itoa(i.ID) }

// device is a client's copy.
type device map[string]Part

func (d device) have() Request {
	r := Request{Have: map[string]string{}}
	for n, p := range d {
		r.Have[n] = p.Digest
	}
	return r
}

func (d device) take(res *Response) {
	for n, p := range res.Changed {
		d[n] = p
	}
	for n := range d {
		if !slices.Contains(res.Parts, n) {
			delete(d, n)
		}
	}
}

func (d device) items(t *testing.T) map[int]float64 {
	out := map[int]float64{}
	for _, p := range d {
		for _, r := range p.Rows {
			var i item
			if err := json.Unmarshal(r, &i); err != nil {
				t.Fatal(err)
			}
			out[i.ID] = i.Price
		}
	}
	return out
}

func sync(t *testing.T, d device, rows []item) *Response {
	t.Helper()
	res, err := Diff(d.have(), rows, key)
	if err != nil {
		t.Fatal(err)
	}
	d.take(res)
	got := d.items(t)
	if len(got) != len(rows) {
		t.Fatalf("the device has %d rows, want %d", len(got), len(rows))
	}
	for _, r := range rows {
		if p, ok := got[r.ID]; !ok || p != r.Price {
			t.Fatalf("row %d costs %v on the device, want %v", r.ID, p, r.Price)
		}
	}
	return res
}

func TestDiff_SendsOnlyWhatChanged(t *testing.T) {
	var rows []item
	for i := 1; i <= 1000; i++ {
		rows = append(rows, item{i, float64(i)})
	}
	d := device{}
	if res := sync(t, d, rows); len(res.Changed) != len(res.Parts) {
		t.Fatal("a new device should get everything")
	}
	slices.Reverse(rows)
	if res := sync(t, d, rows); len(res.Changed) != 0 {
		t.Fatalf("%d parts sent though nothing changed", len(res.Changed))
	}
	rows[10].Price = 5
	if res := sync(t, d, rows); len(res.Changed) != 1 {
		t.Fatalf("%d parts sent for one changed row", len(res.Changed))
	}
	sync(t, d, append(rows[1:], item{5000, 1})) // one gone, one new
	sync(t, d, rows[:1])
	if sync(t, d, nil); len(d) != 0 {
		t.Fatal("an empty list left parts behind")
	}
}

func TestServe(t *testing.T) {
	rows := []item{{1, 2}, {2, 3}}
	for _, tc := range []struct{ name, body, accept string }{
		{"plain", `{"have":{}}`, ""},
		{"compressed", `{"have":{}}`, "gzip, br"},
		{"no body", ``, ""},
		{"nonsense", `[1`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			r := httptest.NewRequest(http.MethodPost, "/", strings.NewReader(tc.body))
			r.Header.Set("Accept-Encoding", tc.accept)
			c := context.NewContext()
			c.Reset(w, r)
			if err := Serve(c, rows, key); err != nil {
				t.Fatal(err)
			}
			var res Response
			dec := json.NewDecoder(w.Body)
			if tc.accept != "" {
				if w.Header().Get("Content-Encoding") != "gzip" {
					t.Fatal("not compressed")
				}
				zr, err := gzip.NewReader(w.Body)
				if err != nil {
					t.Fatal(err)
				}
				dec = json.NewDecoder(zr)
			}
			if err := dec.Decode(&res); err != nil {
				t.Fatal(err)
			}
			d := device{}
			d.take(&res)
			if got := d.items(t); len(got) != 2 || got[2] != 3 {
				t.Fatalf("got %v", got)
			}
		})
	}
}
