// Package mirror keeps a read-only copy of a list on every device, such as
// the products a till sells, so the app can search it without the server.
//
// The device says what it has, the server answers with what is different:
//
//	app.POST("/api/offline/items", func(c *context.Context) error {
//		rows, err := items(c)
//		if err != nil {
//			return err
//		}
//		return mirror.Serve(c, rows, func(i Item) string { return strconv.FormatInt(i.ID, 10) })
//	})
//
// Nothing is recorded on the server. The rows are divided over a fixed number
// of parts by their key, and each part is known by a digest of its content.
// So the rows may come from any query, joins and calculated columns included,
// and a device that was away for a month catches up with one request. The
// price is that every refresh runs the query: it suits lists of up to some
// tens of thousands of rows, refreshed every few minutes.
//
// For records the device also writes, use pkg/offline.
package mirror

import (
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/context"
)

// parts is how many parts a list is divided into. Changing it makes every
// device fetch its lists again.
const parts = 128

// Request is what a device has: the digest of each part.
type Request struct {
	Have map[string]string `json:"have"`
}

// Part is some of the rows.
type Part struct {
	Digest string            `json:"digest"`
	Rows   []json.RawMessage `json:"rows"`
}

// Response is what a device should have.
type Response struct {
	// Parts are the names of all parts; the device drops any other it has.
	Parts []string `json:"parts"`
	// Changed holds the parts the device has not, or has differently.
	Changed map[string]Part `json:"changed"`
	// At is when the rows were read, by the server's clock.
	At time.Time `json:"at"`
}

// Diff compares rows with what the device has. key tells rows apart and must
// not change while a row is the same thing: its id.
func Diff[T any](req Request, rows []T, key func(T) string) (*Response, error) {
	type row struct {
		key  string
		json json.RawMessage
	}
	split := map[string][]row{}
	for _, r := range rows {
		js, err := json.Marshal(r)
		if err != nil {
			return nil, fmt.Errorf("mirror: %w", err)
		}
		k := key(r)
		h := fnv.New32a()
		h.Write([]byte(k))
		name := strconv.Itoa(int(h.Sum32() % parts))
		split[name] = append(split[name], row{k, js})
	}
	res := &Response{Parts: make([]string, 0, len(split)), Changed: map[string]Part{}, At: time.Now().UTC()}
	for name, list := range split {
		res.Parts = append(res.Parts, name)
		// the order of the query must not look like a change
		sort.SliceStable(list, func(a, b int) bool { return list[a].key < list[b].key })
		sum := sha256.New()
		for _, r := range list {
			sum.Write(r.json)
			sum.Write([]byte{'\n'})
		}
		digest := hex.EncodeToString(sum.Sum(nil)[:12])
		if req.Have[name] == digest {
			continue
		}
		p := Part{Digest: digest, Rows: make([]json.RawMessage, len(list))}
		for i, r := range list {
			p.Rows[i] = r.json
		}
		res.Changed[name] = p
	}
	sort.Strings(res.Parts)
	return res, nil
}

// maxRequest is more than the digests of all parts take.
const maxRequest = 64 << 10

// Serve answers a device's request for rows (see Diff), compressed when it
// accepts that. A body that can't be read counts as a device with nothing.
func Serve[T any](c *context.Context, rows []T, key func(T) string) error {
	var req Request
	if c.Request.Body != nil {
		if err := json.NewDecoder(http.MaxBytesReader(&c.Response, c.Request.Body, maxRequest)).Decode(&req); err != nil {
			req = Request{}
		}
	}
	res, err := Diff(req, rows, key)
	if err != nil {
		return err
	}
	c.SetHeader("Cache-Control", "no-store")
	c.Response.Header().Add("Vary", "Accept-Encoding")
	if !strings.Contains(c.Request.Header.Get("Accept-Encoding"), "gzip") {
		return c.JSON(http.StatusOK, res)
	}
	c.SetHeader("Content-Type", "application/json; charset=utf-8")
	c.SetHeader("Content-Encoding", "gzip")
	c.Response.WriteHeader(http.StatusOK)
	zw := gzip.NewWriter(&c.Response)
	if err := json.NewEncoder(zw).Encode(res); err != nil {
		return err
	}
	return zw.Close()
}
