package requests

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	gcontext "github.com/golaravel/golaravel/pkg/context"
	"github.com/golaravel/golaravel/pkg/ratelimit"
	"github.com/golaravel/golaravel/pkg/router"
	"github.com/golaravel/golaravel/pkg/support"
)

// webhookTracker is a FakeTracker that also reads webhook calls: the header
// X-Sig must be "ok" and the body is the issue number, "0" meaning not relevant.
type webhookTracker struct{ *FakeTracker }

func (w *webhookTracker) Webhook(h http.Header, body []byte) (int, bool, error) {
	if h.Get("X-Sig") != "ok" {
		return 0, false, ErrBadSignature
	}
	n, err := strconv.Atoi(strings.TrimSpace(string(body)))
	if err != nil {
		return 0, false, errors.New("bad body")
	}
	return n, n > 0, nil
}

type httpApp struct {
	t *testing.T
	f *fixture
	r *router.Router
}

// newHTTPApp mounts the routes on a fixture. setup runs before Mount, so it
// may switch pricing on.
func newHTTPApp(t *testing.T, f *fixture, opts Options) *httpApp {
	t.Helper()
	_ = ratelimit.Clear()
	t.Cleanup(func() { _ = ratelimit.Clear() })
	if opts.Approver == nil {
		opts.Approver = func(c *gcontext.Context) (*Approver, error) {
			if c.Header("X-Approver") == "" {
				return nil, errors.New("no approver")
			}
			return &Approver{ID: c.Header("X-Approver"), Name: "N", Stage: c.Header("X-Stage"),
				TenantID: c.Header("X-Tenant"), Developer: c.Header("X-Dev") == "1"}, nil
		}
	}
	if opts.User == nil {
		opts.User = func(c *gcontext.Context) (*support.Identity, error) {
			if c.Header("X-User") == "" {
				return nil, errors.New("no user")
			}
			return &support.Identity{UserKey: c.Header("X-User"), TenantID: c.Header("X-UTenant")}, nil
		}
	}
	r := router.New()
	Mount(r, "/requests", f.q, opts)
	return &httpApp{t: t, f: f, r: r}
}

func (a *httpApp) do(method, path string, headers map[string]string, body any) *httptest.ResponseRecorder {
	a.t.Helper()
	var rd io.Reader
	switch b := body.(type) {
	case nil:
	case string:
		rd = strings.NewReader(b)
	case []byte:
		rd = bytes.NewReader(b)
	default:
		data, err := json.Marshal(b)
		if err != nil {
			a.t.Fatal(err)
		}
		rd = bytes.NewReader(data)
	}
	req := httptest.NewRequest(method, path, rd)
	if rd != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	c := gcontext.NewContext()
	c.Reset(w, req)
	handlers := a.r.Match(req.Method, req.URL.Path, c)
	if handlers == nil {
		http.NotFound(w, req)
		return w
	}
	c.SetHandlers(handlers)
	if err := c.Next(); err != nil {
		a.t.Errorf("handler error: %v", err)
	}
	return w
}

func hOwner() map[string]string {
	return map[string]string{"X-Approver": "own", "X-Stage": "owner", "X-Tenant": "t1"}
}
func hSuper() map[string]string {
	return map[string]string{"X-Approver": "sup", "X-Stage": "super_admin"}
}
func hDev() map[string]string { return map[string]string{"X-Approver": "dev", "X-Dev": "1"} }

func asUser(key, tenant string) map[string]string {
	return map[string]string{"X-User": key, "X-UTenant": tenant}
}

func jsonOf(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil {
		t.Fatalf("body %q: %v", w.Body.String(), err)
	}
	return m
}

func wantResp(t *testing.T, w *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	if w.Code != status {
		t.Fatalf("status = %d, want %d; body %s", w.Code, status, w.Body.String())
	}
	if code != "" {
		if got, _ := jsonOf(t, w)["error"].(string); got != code {
			t.Fatalf("error = %q, want %q; body %s", got, code, w.Body.String())
		}
	}
}

func listOf(t *testing.T, w *httptest.ResponseRecorder) []any {
	t.Helper()
	wantResp(t, w, http.StatusOK, "")
	items, _ := jsonOf(t, w)["items"].([]any)
	return items
}

func itemPath(id, rest string) string { return "/requests/items/" + id + rest }

func TestAssets(t *testing.T) {
	a := newHTTPApp(t, newFixture(t, ladderOf(ownerT1), nil), Options{})
	for p, ctype := range map[string]string{"/requests/page.js": "text/javascript", "/requests/page.css": "text/css"} {
		w := a.do("GET", p, nil, nil) // public: no identity
		if w.Code != 200 || !strings.HasPrefix(w.Header().Get("Content-Type"), ctype) || w.Body.Len() < 500 {
			t.Errorf("%s: %d %q, %d bytes", p, w.Code, w.Header().Get("Content-Type"), w.Body.Len())
		}
		if w.Header().Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("%s: no nosniff", p)
		}
	}
}

func TestMountNeedsApprover(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("Mount without Options.Approver did not panic")
		}
	}()
	f := newFixture(t, ladderOf(), nil)
	Mount(router.New(), "/requests", f.q, Options{})
}

func TestLadderHappyPath(t *testing.T) {
	f := newFixture(t, ladderOf(ownerT1, superAdmin), nil)
	a := newHTTPApp(t, f, Options{})
	it := f.ingest(t, "a", "t1", support.IntakeFeature)

	items := listOf(t, a.do("GET", "/requests/items", hOwner(), nil))
	if len(items) != 1 || items[0].(map[string]any)["id"] != it.ID {
		t.Fatalf("waiting = %v", items)
	}
	if got := listOf(t, a.do("GET", "/requests/items", hSuper(), nil)); len(got) != 0 {
		t.Fatalf("super admin sees %v before the owner", got)
	}

	show := jsonOf(t, a.do("GET", itemPath(it.ID, ""), hOwner(), nil))
	item := show["item"].(map[string]any)
	if item["summary"] != "Dark mode" || item["kind"] != "feature" || item["state"] != "pending" || show["count"].(float64) != 1 || show["can_act"] != true {
		t.Fatalf("show = %v", show)
	}
	src := show["sources"].([]any)[0].(map[string]any)
	if src["original"] != "mage original words" || src["has_recording"] != true || src["id"] == "" {
		t.Fatalf("source = %v", src)
	}
	if len(show["history"].([]any)) != 1 {
		t.Fatalf("history = %v", show["history"])
	}

	wantResp(t, a.do("POST", itemPath(it.ID, "/approve"), hOwner(), nil), 200, "")
	// Decided items stay readable, read only.
	dec := listOf(t, a.do("GET", "/requests/items?view=decided", hOwner(), nil))
	if len(dec) != 1 {
		t.Fatalf("decided = %v", dec)
	}
	if got := jsonOf(t, a.do("GET", itemPath(it.ID, ""), hOwner(), nil))["can_act"]; got != false {
		t.Fatalf("can_act after deciding = %v", got)
	}
	wantResp(t, a.do("POST", itemPath(it.ID, "/approve"), hSuper(), nil), 200, "")

	got, _ := f.store.Item(context.Background(), it.ID)
	if got.State != StateWithDeveloper {
		t.Fatalf("state = %s", got.State)
	}
	devItems := listOf(t, a.do("GET", "/requests/items?view=developer", hDev(), nil))
	if len(devItems) != 1 {
		t.Fatalf("developer items = %v", devItems)
	}
	if got := listOf(t, a.do("GET", "/requests/items?view=developer&state=done", hDev(), nil)); len(got) != 0 {
		t.Fatalf("state filter ignored: %v", got)
	}
}

func TestRejectByStage(t *testing.T) {
	f := newFixture(t, ladderOf(ownerT1), nil)
	a := newHTTPApp(t, f, Options{})
	it := f.ingest(t, "a", "t1", support.IntakeFeature)
	wantResp(t, a.do("POST", itemPath(it.ID, "/reject"), hOwner(), map[string]string{"reason": " not now "}), 200, "")
	got, _ := f.store.Item(context.Background(), it.ID)
	if got.State != StateRejected || got.RejectedBy != "owner" || got.RejectReason != "not now" {
		t.Fatalf("item = %+v", got)
	}
}

func TestRejectWithoutReason422(t *testing.T) {
	f := newFixture(t, ladderOf(ownerT1), nil)
	a := newHTTPApp(t, f, Options{})
	it := f.ingest(t, "a", "t1", support.IntakeFeature)
	for _, body := range []any{nil, map[string]string{}, map[string]string{"reason": "   "}} {
		wantResp(t, a.do("POST", itemPath(it.ID, "/reject"), hOwner(), body), 422, "reason_required")
	}
	if got, _ := f.store.Item(context.Background(), it.ID); got.State != StatePending {
		t.Fatalf("state = %s", got.State)
	}
}

func TestSecondDecision409(t *testing.T) {
	f := newFixture(t, ladderOf(ownerT1, superAdmin), nil)
	a := newHTTPApp(t, f, Options{})
	it := f.ingest(t, "a", "t1", support.IntakeFeature)
	wantResp(t, a.do("POST", itemPath(it.ID, "/approve"), hOwner(), nil), 200, "")
	wantResp(t, a.do("POST", itemPath(it.ID, "/approve"), hOwner(), nil), 409, "conflict")
	wantResp(t, a.do("POST", itemPath(it.ID, "/reject"), hOwner(), map[string]string{"reason": "x"}), 409, "conflict")
}

func TestSame404ForUnknownAndForbidden(t *testing.T) {
	f := newFixture(t, ladderOf(ownerT1, superAdmin), nil)
	a := newHTTPApp(t, f, Options{})
	it := f.ingest(t, "a", "t1", support.IntakeFeature)
	other := map[string]string{"X-Approver": "own2", "X-Stage": "owner", "X-Tenant": "t2"}
	unknown := "REQ-00000000000000000000000000000000"

	type call struct {
		method, path string
		body         any
	}
	calls := func(id string) []call {
		return []call{
			{"GET", itemPath(id, ""), nil},
			{"GET", itemPath(id, "/sources/x/recording"), nil},
			{"POST", itemPath(id, "/approve"), nil},
			{"POST", itemPath(id, "/reject"), map[string]string{"reason": "no"}},
			{"POST", itemPath(id, "/merge"), map[string]string{"into": "REQ-11111111111111111111111111111111"}},
			{"POST", itemPath(id, "/accept"), nil},
		}
	}
	for _, who := range []map[string]string{other, hSuper(), hDev()} {
		real, none := calls(it.ID), calls(unknown)
		for i := range real {
			wr := a.do(real[i].method, real[i].path, who, real[i].body)
			wn := a.do(none[i].method, none[i].path, who, none[i].body)
			if wr.Code != 404 || wn.Code != 404 {
				t.Errorf("%v %s: %d vs %d", who["X-Approver"], real[i].path, wr.Code, wn.Code)
				continue
			}
			if wr.Body.String() != wn.Body.String() {
				t.Errorf("%v %s: bodies differ: %q vs %q", who["X-Approver"], real[i].path, wr.Body.String(), wn.Body.String())
			}
		}
	}
	// The one body, exactly.
	if got := a.do("GET", itemPath(unknown, ""), hOwner(), nil).Body.String(); strings.TrimSpace(got) != `{"error":"not_found"}` {
		t.Fatalf("404 body = %q", got)
	}
}

func TestSame404ForUnknownAndForbiddenPrice(t *testing.T) {
	f := pricingFixture(t, nil) // ladder: owner of t1, then super admin
	a := newHTTPApp(t, f, Options{})
	f.ingestKind(t, "bug", support.IntakeBug)
	bug := f.itemOf(t, "bug")
	feat := f.ingest(t, "feat", "t1", support.IntakeFeature) // pending at the owner
	quoted := f.atDeveloper(t, "q")
	wantResp(t, a.do("POST", itemPath(quoted.ID, "/quote"), hDev(), map[string]any{"amount": 500}), 200, "")
	unknown := "REQ-00000000000000000000000000000000"
	t9Super := map[string]string{"X-Approver": "s9", "X-Stage": "super_admin", "X-Tenant": "t9"}
	t3Owner := map[string]string{"X-Approver": "o3", "X-Stage": "owner", "X-Tenant": "t3"}
	for _, it := range []*Item{bug, feat, quoted} {
		for _, who := range []map[string]string{hSuper(), hOwner(), hDev(), t9Super, t3Owner} {
			if it == quoted && (who["X-Approver"] == "sup" || who["X-Approver"] == "own") {
				continue // they are on the ladder: they may open and price it
			}
			for _, m := range []string{"GET", "POST"} {
				wr := a.do(m, itemPath(it.ID, "/price"), who, map[string]any{"choice": "pay"})
				wn := a.do(m, itemPath(unknown, "/price"), who, map[string]any{"choice": "pay"})
				if who["X-Approver"] == "own" && it == feat {
					continue // the owner may open the feature; it is not quoted
				}
				if wr.Code != 404 || wn.Code != 404 || wr.Body.String() != wn.Body.String() {
					t.Errorf("%s %s %s: %d %q vs %d %q", m, it.Kind, who["X-Approver"], wr.Code, wr.Body.String(), wn.Code, wn.Body.String())
				}
			}
		}
	}
}

func TestMergedInRequesterMayOpenAndPrice(t *testing.T) {
	ctx := context.Background()
	f := pricingFixture(t, nil)
	a := newHTTPApp(t, f, Options{})
	it := f.atDeveloper(t, "a")
	f.addRequester(t, it, "b") // tenant t2: owner(t2), then super admin
	src := f.source(t, it.ID, "SRC-b")
	src.Original = "words of t2"
	if err := f.store.Tx(ctx, func(tx Tx) error {
		return tx.UpdateSource(ctx, src)
	}); err != nil {
		t.Fatal(err)
	}
	owner2 := map[string]string{"X-Approver": "own2", "X-Stage": "owner", "X-Tenant": "t2"}
	t9Super := map[string]string{"X-Approver": "s9", "X-Stage": "super_admin", "X-Tenant": "t9"}
	t3Owner := map[string]string{"X-Approver": "o3", "X-Stage": "owner", "X-Tenant": "t3"}
	manager := map[string]string{"X-Approver": "m", "X-Stage": "manager"} // no tenant, on no ladder
	unknown := "REQ-00000000000000000000000000000000"

	// Before the quote the t2 owner has no part in the item.
	wantResp(t, a.do("GET", itemPath(it.ID, ""), owner2, nil), 404, "not_found")
	wantResp(t, a.do("POST", itemPath(it.ID, "/quote"), hDev(), map[string]any{"amount": 500}), 200, "")
	wantResp(t, a.do("POST", itemPath(it.ID, "/price"), hSuper(), map[string]any{"choice": "pass", "amount": 60000}), 200, "")

	w := a.do("GET", itemPath(it.ID, ""), owner2, nil)
	wantResp(t, w, 200, "")
	show := jsonOf(t, w)
	if show["can_act"] != false {
		t.Fatalf("can_act = %v", show["can_act"])
	}
	var words []string
	for _, s := range show["sources"].([]any) {
		if o, _ := s.(map[string]any)["original"].(string); o != "" {
			words = append(words, o)
		}
	}
	if len(words) != 1 || words[0] != "words of t2" || strings.Contains(w.Body.String(), "mage original words") {
		t.Fatalf("the t2 owner sees %q in %s", words, w.Body.String())
	}
	if got := listOf(t, a.do("GET", "/requests/items?view=price", owner2, nil)); len(got) != 1 {
		t.Fatalf("awaiting price = %v", got)
	}
	pf := jsonOf(t, a.do("GET", itemPath(it.ID, "/price"), owner2, nil))
	if pf["price"].(float64) != 60000 {
		t.Fatalf("price = %v", pf)
	}
	wantResp(t, a.do("POST", itemPath(it.ID, "/approve"), owner2, nil), 409, "conflict") // may open, may not approve
	wantResp(t, a.do("POST", itemPath(it.ID, "/reject"), owner2, map[string]string{"reason": "x"}), 409, "conflict")

	// Anyone else gets the answer of an unknown ID on every route.
	for _, who := range []map[string]string{t9Super, t3Owner, manager} {
		for _, r := range []struct{ method, rest string }{{"GET", ""}, {"GET", "/price"}, {"POST", "/price"}} {
			wr := a.do(r.method, itemPath(it.ID, r.rest), who, map[string]any{"choice": "pay"})
			wn := a.do(r.method, itemPath(unknown, r.rest), who, map[string]any{"choice": "pay"})
			if wr.Code != 404 || wr.Body.String() != wn.Body.String() {
				t.Errorf("%s %s %s: %d %q vs %q", who["X-Approver"], r.method, r.rest, wr.Code, wr.Body.String(), wn.Body.String())
			}
		}
	}
	wantResp(t, a.do("POST", itemPath(it.ID, "/price"), owner2, map[string]any{"choice": "pay"}), 200, "")
}

func TestMerge(t *testing.T) {
	f := newFixture(t, ladderOf(ownerT1), nil)
	a := newHTTPApp(t, f, Options{})
	x := f.ingest(t, "a", "t1", support.IntakeFeature)
	y := f.ingest(t, "b", "t1", support.IntakeFeature)
	wantResp(t, a.do("POST", itemPath(x.ID, "/merge"), hOwner(), map[string]string{"into": ""}), 422, "invalid")
	wantResp(t, a.do("POST", itemPath(x.ID, "/merge"), hOwner(), map[string]string{"into": x.ID}), 422, "invalid")
	wantResp(t, a.do("POST", itemPath(x.ID, "/merge"), hOwner(), map[string]string{"into": y.ID}), 200, "")
	got, _ := f.store.Item(context.Background(), x.ID)
	if got.State != StateMerged || got.MergedInto != y.ID {
		t.Fatalf("merged = %+v", got)
	}
}

func TestDeveloperRoutesWithoutTracker(t *testing.T) {
	f := newFixture(t, ladderOf(), nil) // straight to the developer
	a := newHTTPApp(t, f, Options{})
	it := f.ingest(t, "a", "t1", support.IntakeFeature)
	state := func() State {
		got, _ := f.store.Item(context.Background(), it.ID)
		return got.State
	}
	wantResp(t, a.do("POST", itemPath(it.ID, "/accept"), hDev(), nil), 200, "")
	if state() != StateAccepted {
		t.Fatalf("state = %s", state())
	}
	wantResp(t, a.do("POST", itemPath(it.ID, "/done"), hDev(), nil), 200, "")
	wantResp(t, a.do("POST", itemPath(it.ID, "/done"), hDev(), nil), 422, "invalid_move")
	wantResp(t, a.do("POST", itemPath(it.ID, "/reopen"), hDev(), nil), 200, "")
	wantResp(t, a.do("POST", itemPath(it.ID, "/reject"), hDev(), nil), 422, "reason_required")
	wantResp(t, a.do("POST", itemPath(it.ID, "/reject"), hDev(), map[string]string{"reason": "out of scope"}), 200, "")
	if state() != StateRejected {
		t.Fatalf("state = %s", state())
	}
	// A stage approver cannot use the developer's routes.
	wantResp(t, a.do("POST", itemPath(it.ID, "/accept"), hOwner(), nil), 404, "not_found")
}

func TestDeveloperRoutesWithTracker409(t *testing.T) {
	f := newFixture(t, ladderOf(), stubTracker{})
	f.q.cfg.Pricing = Pricing{Enabled: true}
	a := newHTTPApp(t, f, Options{})
	it := f.ingest(t, "a", "t1", support.IntakeFeature)
	for _, p := range []string{"/accept", "/done", "/reopen"} {
		wantResp(t, a.do("POST", itemPath(it.ID, p), hDev(), nil), 409, "tracker_decides")
	}
	wantResp(t, a.do("POST", itemPath(it.ID, "/reject"), hDev(), map[string]string{"reason": "no"}), 409, "tracker_decides")
	wantResp(t, a.do("POST", itemPath(it.ID, "/quote"), hDev(), map[string]any{"amount": 500}), 409, "tracker_decides")
	if got, _ := f.store.Item(context.Background(), it.ID); got.State != StateWithDeveloper {
		t.Fatalf("state = %s", got.State)
	}
}

func TestBoundariesRoutesDeveloperOnly(t *testing.T) {
	f := newFixture(t, ladderOf(ownerT1), nil)
	a := newHTTPApp(t, f, Options{})
	body := map[string]any{"allowed": []string{" dark mode ", ""}, "refused": []string{"payments"}, "notes": " be kind "}
	wantResp(t, a.do("PUT", "/requests/boundaries", hOwner(), body), 404, "not_found")
	wantResp(t, a.do("GET", "/requests/boundaries", hOwner(), nil), 404, "not_found")
	wantResp(t, a.do("GET", "/requests/refusals", hOwner(), nil), 404, "not_found")
	wantResp(t, a.do("PUT", "/requests/boundaries", hDev(), "{nope"), 422, "invalid_body")
	wantResp(t, a.do("PUT", "/requests/boundaries", hDev(), body), 200, "")
	got := jsonOf(t, a.do("GET", "/requests/boundaries", hDev(), nil))
	b := got["boundaries"].(map[string]any)
	if fmt.Sprint(b["allowed"]) != "[dark mode]" || fmt.Sprint(b["refused"]) != "[payments]" || b["notes"] != "be kind" {
		t.Fatalf("boundaries = %v", got)
	}
}

func TestRefusalsLog(t *testing.T) {
	f := newFixture(t, ladderOf(ownerT1), nil)
	a := newHTTPApp(t, f, Options{})
	in := intake("r1", "T-r1", "t1", support.IntakeFeature)
	in.Status, in.Reason = support.IntakeStatusRefused, "payments are refused"
	if err := f.q.Ingest(context.Background(), tk("T-r1", "t1"), in); err != nil {
		t.Fatal(err)
	}
	w := a.do("GET", "/requests/refusals", hDev(), nil)
	wantResp(t, w, 200, "")
	rs := jsonOf(t, w)["refusals"].([]any)
	r := rs[0].(map[string]any)
	if len(rs) != 1 || r["summary"] != "Dark mode" || r["reason"] != "payments are refused" || r["tenant_id"] != "t1" || r["created_at"] == nil {
		t.Fatalf("refusals = %v", rs)
	}
	if _, leaked := r["ticket_id"]; leaked {
		t.Fatalf("refusal leaks the ticket: %v", r)
	}
}

func TestOutbox(t *testing.T) {
	f := newFixture(t, ladderOf(ownerT1), nil)
	a := newHTTPApp(t, f, Options{})
	f.ingest(t, "a", "t1", support.IntakeFeature)
	ctx := context.Background()
	j, err := f.store.ClaimJob(ctx, "h", 1, f.now)
	if err != nil || j == nil {
		t.Fatalf("claim: %v %v", j, err)
	}
	if err := f.store.FailJob(ctx, j.ID, "h", "boom", f.now, true); err != nil {
		t.Fatal(err)
	}
	wantResp(t, a.do("GET", "/requests/outbox", hOwner(), nil), 404, "not_found")
	w := a.do("GET", "/requests/outbox", hDev(), nil)
	wantResp(t, w, 200, "")
	rows := jsonOf(t, w)["jobs"].([]any)
	if len(rows) != 1 || rows[0].(map[string]any)["id"] != j.ID || rows[0].(map[string]any)["last_error"] != "boom" {
		t.Fatalf("outbox = %v", rows)
	}
	if _, leaked := rows[0].(map[string]any)["payload"]; leaked {
		t.Fatal("outbox leaks job payloads")
	}
	wantResp(t, a.do("POST", "/requests/outbox/"+j.ID+"/retry", hOwner(), nil), 404, "not_found")
	wantResp(t, a.do("POST", "/requests/outbox/nope/retry", hDev(), nil), 404, "not_found")
	wantResp(t, a.do("POST", "/requests/outbox/"+j.ID+"/retry", hDev(), nil), 200, "")
	if rows := jsonOf(t, a.do("GET", "/requests/outbox", hDev(), nil))["jobs"].([]any); len(rows) != 0 {
		t.Fatalf("after retry: %v", rows)
	}
}

func TestRecordingScopedToStage(t *testing.T) {
	f := newFixture(t, ladderOf(ownerT1, superAdmin), nil)
	a := newHTTPApp(t, f, Options{})
	ctx := context.Background()
	it := f.ingest(t, "a", "t1", support.IntakeFeature)
	f.addTicket(t, "a", "en")
	rs := f.svc.Store().(support.RecordingStore)
	audio := []byte("0123456789abcdef")
	if err := rs.AddRecording(ctx, "T-a", &support.VoiceRecording{ID: "rec-1", MimeType: "audio/webm", AudioData: audio}); err != nil {
		t.Fatal(err)
	}
	srcs, _ := f.store.Sources(ctx, it.ID)
	rec := itemPath(it.ID, "/sources/"+srcs[0].ID+"/recording")

	w := a.do("GET", rec, hOwner(), nil)
	if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), audio) || w.Header().Get("Content-Type") != "audio/webm" {
		t.Fatalf("owner: %d %q %q", w.Code, w.Body.String(), w.Header().Get("Content-Type"))
	}
	if w.Header().Get("Cache-Control") != "private, no-store" || w.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("headers: %v", w.Header())
	}
	// Ranges work, as with http.ServeContent.
	h := hOwner()
	h["Range"] = "bytes=2-5"
	if w := a.do("GET", rec, h, nil); w.Code != http.StatusPartialContent || w.Body.String() != "2345" {
		t.Errorf("range: %d %q", w.Code, w.Body.String())
	}
	// The owner of another tenant, the shared stage before its turn and the
	// developer all get the 404 of an unknown source.
	other := map[string]string{"X-Approver": "own2", "X-Stage": "owner", "X-Tenant": "t2"}
	missing := a.do("GET", itemPath(it.ID, "/sources/none/recording"), hOwner(), nil).Body.String()
	for _, who := range []map[string]string{other, hDev(), hSuper()} {
		w := a.do("GET", rec, who, nil)
		if w.Code != 404 || w.Body.String() != missing {
			t.Errorf("%v: %d %q", who["X-Approver"], w.Code, w.Body.String())
		}
	}
	// A source of another item is not reachable through this item.
	it2 := f.ingest(t, "b", "t1", support.IntakeFeature)
	if w := a.do("GET", itemPath(it2.ID, "/sources/"+srcs[0].ID+"/recording"), hOwner(), nil); w.Code != 404 {
		t.Errorf("other item's source: %d", w.Code)
	}
	// A recording that belongs to another ticket is refused.
	if err := rs.AddRecording(ctx, "T-other", &support.VoiceRecording{ID: "rec-1", MimeType: "audio/webm", AudioData: audio}); err != nil {
		t.Fatal(err)
	}
	if w := a.do("GET", rec, hOwner(), nil); w.Code != 404 {
		t.Errorf("recording of another ticket: %d", w.Code)
	}
}

func TestItemJSONHasNoRequesterIdentity(t *testing.T) {
	f := newFixture(t, ladderOf(ownerT1), nil)
	f.q.cfg.Pricing = Pricing{Enabled: true}
	a := newHTTPApp(t, f, Options{})
	it := f.ingest(t, "a", "t1", support.IntakeFeature)
	bodies := []string{
		a.do("GET", itemPath(it.ID, ""), hOwner(), nil).Body.String(),
		a.do("GET", "/requests/items", hOwner(), nil).Body.String(),
		a.do("GET", "/requests/items?view=decided", hOwner(), nil).Body.String(),
	}
	for _, b := range bodies {
		for _, bad := range []string{"user-T-a", "T-a", "user_key", "UserKey", "user_name", "ticket_id", "tenant", "TenantID", "TicketID", "t1"} {
			if strings.Contains(b, bad) {
				t.Errorf("response contains %q: %s", bad, b)
			}
		}
	}
}

func TestItemJSONHasNoRequesterIdentityAfterAnswerAndMerge(t *testing.T) {
	f := pricingFixture(t, nil)
	a := newHTTPApp(t, f, Options{})
	it := f.atDeveloper(t, "a")
	wantResp(t, a.do("POST", itemPath(it.ID, "/quote"), hDev(), map[string]any{"amount": 500}), 200, "")
	wantResp(t, a.do("POST", itemPath(it.ID, "/price"), hSuper(), map[string]any{"choice": "pass", "amount": 500}), 200, "")
	wantResp(t, a.do("POST", itemPath(it.ID, "/price"), hOwner(), map[string]any{"choice": "pass", "amount": 500}), 200, "")
	wantResp(t, a.do("POST", "/requests/mine/"+it.ID+"/accept", asUser("user-T-a", "t1"), nil), 200, "")
	x, y := f.atDeveloper(t, "x"), f.atDeveloper(t, "y")
	wantResp(t, a.do("POST", itemPath(x.ID, "/merge"), hDev(), map[string]any{"into": y.ID}), 200, "")
	var bodies []string
	for _, who := range []map[string]string{hOwner(), hSuper(), hDev()} {
		for _, id := range []string{it.ID, x.ID, y.ID} {
			bodies = append(bodies, a.do("GET", itemPath(id, ""), who, nil).Body.String())
		}
		bodies = append(bodies, a.do("GET", "/requests/items", who, nil).Body.String(),
			a.do("GET", "/requests/items?view=decided", who, nil).Body.String())
	}
	if !strings.Contains(strings.Join(bodies, ""), "merged") {
		t.Fatal("the merged item was never shown")
	}
	for _, b := range bodies {
		for _, bad := range []string{"user-T-a", "T-a", "T-b", "user_key", "UserKey", "user_name", "ticket_id", "TicketID", "tenant", "TenantID", "t1", "t2"} {
			if strings.Contains(b, bad) {
				t.Errorf("response contains %q: %s", bad, b)
			}
		}
	}
}

func TestRejectDispatchForDeveloperWhoIsAlsoAStage(t *testing.T) {
	f := newFixture(t, ladderOf(ownerT1, superAdmin), nil)
	a := newHTTPApp(t, f, Options{})
	both := map[string]string{"X-Approver": "both", "X-Stage": "owner", "X-Tenant": "t1", "X-Dev": "1"}
	it := f.ingest(t, "a", "t1", support.IntakeFeature)
	// On the ladder at their stage: the stage's reject, by stage "owner".
	wantResp(t, a.do("POST", itemPath(it.ID, "/reject"), both, map[string]string{"reason": "no"}), 200, "")
	if got, _ := f.store.Item(context.Background(), it.ID); got.State != StateRejected || got.RejectedBy != "owner" {
		t.Fatalf("item = %+v", got)
	}
	// Decided at their stage and still on the ladder: conflict, never the developer's path.
	it2 := f.ingest(t, "b", "t1", support.IntakeFeature)
	wantResp(t, a.do("POST", itemPath(it2.ID, "/approve"), both, nil), 200, "")
	wantResp(t, a.do("POST", itemPath(it2.ID, "/reject"), both, map[string]string{"reason": "no"}), 409, "conflict")
	if got, _ := f.store.Item(context.Background(), it2.ID); got.State != StatePending {
		t.Fatalf("state = %s", got.State)
	}
}

func TestDeveloperSeesNoOriginalWords(t *testing.T) {
	f := newFixture(t, ladderOf(), nil)
	a := newHTTPApp(t, f, Options{})
	it := f.ingest(t, "a", "t1", support.IntakeFeature)
	w := a.do("GET", itemPath(it.ID, ""), hDev(), nil)
	wantResp(t, w, 200, "")
	if strings.Contains(w.Body.String(), "mage original words") {
		t.Fatalf("developer sees original words: %s", w.Body.String())
	}
	src := jsonOf(t, w)["sources"].([]any)[0].(map[string]any)
	if src["has_recording"] != false {
		t.Fatalf("developer sees a recording: %v", src)
	}
}

func TestListViewsAndCap(t *testing.T) {
	f := newFixture(t, ladderOf(ownerT1), nil)
	a := newHTTPApp(t, f, Options{})
	wantResp(t, a.do("GET", "/requests/items?view=bogus", hOwner(), nil), 422, "invalid_view")
	wantResp(t, a.do("GET", "/requests/items?view=developer&state=bogus", hDev(), nil), 422, "invalid_state")
	wantResp(t, a.do("GET", "/requests/items?view=developer", hOwner(), nil), 404, "not_found")
	wantResp(t, a.do("GET", "/requests/items?view=price", hOwner(), nil), 422, "invalid_view") // pricing is off
	for i := 0; i < 205; i++ {
		f.ingest(t, fmt.Sprintf("n%d", i), "t1", support.IntakeFeature)
	}
	if got := listOf(t, a.do("GET", "/requests/items", hOwner(), nil)); len(got) != 200 {
		t.Fatalf("list length = %d, want the cap of 200", len(got))
	}
}

// Each list row carries the requester count Open gives for the item.
func TestListItemsCarryCount(t *testing.T) {
	f := newFixture(t, ladderOf(ownerT1), nil)
	a := newHTTPApp(t, f, Options{})
	one := f.ingest(t, "c1", "t1", support.IntakeFeature)
	two := f.ingest(t, "c2", "t1", support.IntakeFeature)
	if err := f.q.Merge(context.Background(), ownerApprover(), two.ID, one.ID); err != nil {
		t.Fatal(err)
	}
	items := listOf(t, a.do("GET", "/requests/items", hOwner(), nil))
	if len(items) != 1 {
		t.Fatalf("items: %v", items)
	}
	row := items[0].(map[string]any)
	shown := jsonOf(t, a.do("GET", itemPath(row["id"].(string), ""), hOwner(), nil))
	if row["count"] != float64(2) || row["count"] != shown["count"] {
		t.Fatalf("list count = %v, item count = %v, want 2 and equal", row["count"], shown["count"])
	}
}

func TestPricingRoutesAbsentWhenOff(t *testing.T) {
	f := newFixture(t, ladderOf(), nil)
	a := newHTTPApp(t, f, Options{})
	it := f.ingest(t, "a", "t1", support.IntakeFeature)
	for _, c := range [][2]string{
		{"POST", itemPath(it.ID, "/quote")}, {"POST", itemPath(it.ID, "/price")}, {"GET", itemPath(it.ID, "/price")},
		{"POST", "/requests/mine/" + it.ID + "/accept"}, {"POST", "/requests/mine/" + it.ID + "/decline"},
	} {
		h := hDev()
		h["X-User"] = "user-T-a"
		if w := a.do(c[0], c[1], h, map[string]any{"amount": 500}); w.Code != 404 || strings.Contains(w.Body.String(), "not_found") {
			t.Errorf("%s %s: %d %q (want the router's 404)", c[0], c[1], w.Code, w.Body.String())
		}
	}
}

func TestRequesterRoutesAbsentWithoutUserHook(t *testing.T) {
	f := newFixture(t, ladderOf(), nil)
	f.q.cfg.Pricing = Pricing{Enabled: true}
	_ = ratelimit.Clear()
	r := router.New()
	Mount(r, "/requests", f.q, Options{Approver: func(*gcontext.Context) (*Approver, error) { return nil, nil }})
	req := httptest.NewRequest("POST", "/requests/mine/x/accept", nil)
	c := gcontext.NewContext()
	c.Reset(httptest.NewRecorder(), req)
	if r.Match("POST", "/requests/mine/x/accept", c) != nil {
		t.Error("mine routes are registered without Options.User")
	}
	if r.Match("POST", "/requests/items/x/quote", c) == nil {
		t.Error("quote route is missing with pricing on")
	}
}

func TestPricingWalkOverHTTP(t *testing.T) {
	f := pricingFixture(t, nil)
	a := newHTTPApp(t, f, Options{})
	ctx := context.Background()
	it := f.atDeveloper(t, "a")

	wantResp(t, a.do("POST", itemPath(it.ID, "/quote"), hOwner(), map[string]any{"amount": 500}), 404, "not_found")
	wantResp(t, a.do("POST", itemPath(it.ID, "/quote"), hDev(), map[string]any{"amount": 0}), 422, "invalid")
	wantResp(t, a.do("POST", itemPath(it.ID, "/quote"), hDev(), map[string]any{"amount": 12.5}), 422, "invalid_body")
	wantResp(t, a.do("POST", itemPath(it.ID, "/quote"), hDev(), map[string]any{"amount": 50000}), 200, "")
	if got, _ := f.store.Item(ctx, it.ID); got.State != StateQuoted || *got.Quote != 50000 {
		t.Fatalf("item = %+v", got)
	}

	// The price reaches the shared stage first.
	if got := listOf(t, a.do("GET", "/requests/items?view=price", hSuper(), nil)); len(got) != 1 {
		t.Fatalf("awaiting price = %v", got)
	}
	if got := listOf(t, a.do("GET", "/requests/items?view=price", hOwner(), nil)); len(got) != 0 {
		t.Fatalf("owner awaits too early: %v", got)
	}
	pf := jsonOf(t, a.do("GET", itemPath(it.ID, "/price"), hSuper(), nil))
	if pf["price"].(float64) != 50000 || pf["currency"] != "EUR" {
		t.Fatalf("price = %v", pf)
	}
	wantResp(t, a.do("POST", itemPath(it.ID, "/price"), hSuper(), map[string]any{"choice": "pass", "amount": 100}), 422, "below_floor")
	wantResp(t, a.do("POST", itemPath(it.ID, "/price"), hSuper(), map[string]any{"choice": "maybe"}), 422, "invalid")
	wantResp(t, a.do("POST", itemPath(it.ID, "/price"), hSuper(), map[string]any{"choice": "pass", "amount": 50000}), 200, "")
	wantResp(t, a.do("POST", itemPath(it.ID, "/price"), hSuper(), map[string]any{"choice": "pay"}), 409, "conflict")
	wantResp(t, a.do("POST", itemPath(it.ID, "/price"), hOwner(), map[string]any{"choice": "pass", "amount": 50000}), 200, "")

	// The requester was offered the price and answers it.
	srcs, _ := f.store.Sources(ctx, it.ID)
	if srcs[0].Offer == nil || *srcs[0].Offer != 50000 {
		t.Fatalf("offer = %+v", srcs[0])
	}
	wantResp(t, a.do("POST", "/requests/mine/"+it.ID+"/accept", nil, nil), 401, "unauthenticated")
	wantResp(t, a.do("POST", "/requests/mine/"+it.ID+"/accept", asUser("someone-else", "t1"), nil), 404, "not_found")
	wantResp(t, a.do("POST", "/requests/mine/"+it.ID+"/accept", asUser("user-T-a", "t1"), nil), 200, "")
	wantResp(t, a.do("POST", "/requests/mine/"+it.ID+"/decline", asUser("user-T-a", "t1"), nil), 409, "conflict")
	if got, _ := f.store.Item(ctx, it.ID); got.State != StateAgreed {
		t.Fatalf("state = %s", got.State)
	}
}

func TestRequesterDecline(t *testing.T) {
	f := pricingFixture(t, nil)
	a := newHTTPApp(t, f, Options{})
	ctx := context.Background()
	it := f.atDeveloper(t, "a")
	wantResp(t, a.do("POST", itemPath(it.ID, "/quote"), hDev(), map[string]any{"amount": 500}), 200, "")
	wantResp(t, a.do("POST", itemPath(it.ID, "/price"), hSuper(), map[string]any{"choice": "pass", "amount": 500}), 200, "")
	wantResp(t, a.do("POST", itemPath(it.ID, "/price"), hOwner(), map[string]any{"choice": "pass", "amount": 500}), 200, "")
	wantResp(t, a.do("POST", "/requests/mine/"+it.ID+"/decline", asUser("user-T-a", "t1"), nil), 200, "")
	if got, _ := f.store.Item(ctx, it.ID); got.State != StateRejected {
		t.Fatalf("state = %s", got.State)
	}
}

func TestSourceJSONCarriesOfferAndPayerWhenPricingIsOn(t *testing.T) {
	f := pricingFixture(t, nil)
	a := newHTTPApp(t, f, Options{})
	it := f.atDeveloper(t, "a")
	wantResp(t, a.do("POST", itemPath(it.ID, "/quote"), hDev(), map[string]any{"amount": 500}), 200, "")
	wantResp(t, a.do("POST", itemPath(it.ID, "/price"), hSuper(), map[string]any{"choice": "pass", "amount": 500}), 200, "")
	wantResp(t, a.do("POST", itemPath(it.ID, "/price"), hOwner(), map[string]any{"choice": "pass", "amount": 500}), 200, "")
	src := jsonOf(t, a.do("GET", itemPath(it.ID, ""), hOwner(), nil))["sources"].([]any)[0].(map[string]any)
	if src["offer"] != float64(500) {
		t.Fatalf("source = %v", src)
	}
	// The developer reads no source detail at all.
	dsrc := jsonOf(t, a.do("GET", itemPath(it.ID, ""), hDev(), nil))["sources"].([]any)[0].(map[string]any)
	if _, ok := dsrc["offer"]; ok || dsrc["original"] != nil && dsrc["original"] != "" {
		t.Fatalf("developer source = %v", dsrc)
	}
}

func TestWebhook(t *testing.T) {
	ctx := context.Background()
	wt := &webhookTracker{FakeTracker: NewFakeTracker()}
	f := newFixture(t, ladderOf(), wt)
	a := newHTTPApp(t, f, Options{MaxWebhookBytes: 32})
	f.ingestKind(t, "a", support.IntakeFeature)
	f.work(t)
	it := f.itemOf(t, "a")
	if it.IssueNumber != 1 {
		t.Fatalf("issue = %d", it.IssueNumber)
	}
	signed := map[string]string{"X-Sig": "ok"}
	hook := "/requests/github/webhook"

	// No approver, no signature: refused, and the item is untouched.
	wantResp(t, a.do("POST", hook, nil, "1"), 401, "bad_signature")
	wantResp(t, a.do("POST", hook, map[string]string{"X-Sig": "bad", "X-Approver": "dev", "X-Dev": "1"}, "1"), 401, "bad_signature")
	// Too big: refused before it is verified.
	wantResp(t, a.do("POST", hook, signed, strings.Repeat("1", 64)), 413, "body_too_large")
	// An issue no item owns, and a call that does not matter.
	wantResp(t, a.do("POST", hook, signed, "99"), 202, "")
	wantResp(t, a.do("POST", hook, signed, "0"), 202, "")
	wantResp(t, a.do("POST", hook, signed, "not a number"), 202, "")
	if got := f.itemOf(t, "a"); got.State != StateWithDeveloper {
		t.Fatalf("state = %s", got.State)
	}
	// A real event moves the item.
	wt.Set(1, func(is *Issue) { is.Open, is.CloseReason = false, "completed" })
	w := a.do("POST", hook, signed, "1")
	if w.Code != 202 || strings.TrimSpace(w.Body.String()) != `{"ok":true}` {
		t.Fatalf("webhook: %d %q", w.Code, w.Body.String())
	}
	if got, _ := f.store.Item(ctx, it.ID); got.State != StateDone {
		t.Fatalf("state = %s", got.State)
	}
}

func TestWebhookAbsentWithoutWebhookTracker(t *testing.T) {
	for name, tr := range map[string]Tracker{"none": nil, "plain": NewFakeTracker()} {
		f := newFixture(t, ladderOf(), tr)
		a := newHTTPApp(t, f, Options{})
		if w := a.do("POST", "/requests/github/webhook", map[string]string{"X-Sig": "ok"}, "1"); w.Code != 404 || strings.Contains(w.Body.String(), "not_found") {
			t.Errorf("%s: %d %q", name, w.Code, w.Body.String())
		}
	}
}

func TestWebhookSyncFailureIs202AndReported(t *testing.T) {
	wt := &webhookTracker{FakeTracker: NewFakeTracker()}
	f := newFixture(t, ladderOf(), wt)
	a := newHTTPApp(t, f, Options{})
	f.ingestKind(t, "a", support.IntakeFeature)
	f.work(t)
	errs := f.errors()
	wt.FailNext("get", 1)
	w := a.do("POST", "/requests/github/webhook", map[string]string{"X-Sig": "ok"}, "1")
	wantResp(t, w, 202, "")
	if len(*errs) != 1 || (*errs)[0].Op != "http" {
		t.Fatalf("events = %+v", *errs)
	}
}

func TestRateLimit(t *testing.T) {
	f := newFixture(t, ladderOf(ownerT1), nil)
	a := newHTTPApp(t, f, Options{DecisionsPerMinute: 2})
	id := "REQ-00000000000000000000000000000000"
	for i := 0; i < 2; i++ {
		wantResp(t, a.do("POST", itemPath(id, "/approve"), hOwner(), nil), 404, "not_found")
	}
	w := a.do("POST", itemPath(id, "/approve"), hOwner(), nil)
	if w.Code != 429 || w.Header().Get("Retry-After") == "" || jsonOf(t, w)["error"] != "Too Many Requests" {
		t.Fatalf("third: %d %q", w.Code, w.Body.String())
	}
	// Reads are not limited; another approver has their own count.
	for i := 0; i < 5; i++ {
		wantResp(t, a.do("GET", "/requests/items", hOwner(), nil), 200, "")
	}
	wantResp(t, a.do("POST", itemPath(id, "/approve"), hSuper(), nil), 404, "not_found")
	// Every state-changing route counts.
	for _, p := range []string{itemPath(id, "/reject"), itemPath(id, "/merge"), "/requests/outbox/x/retry"} {
		h := map[string]string{"X-Approver": "x-" + p, "X-Dev": "1"}
		a.do("POST", p, h, map[string]string{"reason": "r", "into": "i"})
		a.do("POST", p, h, map[string]string{"reason": "r", "into": "i"})
		if w := a.do("POST", p, h, map[string]string{"reason": "r", "into": "i"}); w.Code != 429 {
			t.Errorf("%s: third call = %d", p, w.Code)
		}
	}
	w = a.do("PUT", "/requests/boundaries", map[string]string{"X-Approver": "d2", "X-Dev": "1"}, map[string]any{})
	wantResp(t, w, 200, "")
}

func TestUnauthenticated401(t *testing.T) {
	f := pricingFixture(t, NewFakeTracker())
	a := newHTTPApp(t, f, Options{})
	id := "REQ-00000000000000000000000000000000"
	for _, c := range [][2]string{
		{"GET", "/requests/items"}, {"GET", itemPath(id, "")}, {"GET", itemPath(id, "/sources/s/recording")},
		{"POST", itemPath(id, "/approve")}, {"POST", itemPath(id, "/reject")}, {"POST", itemPath(id, "/merge")},
		{"GET", "/requests/boundaries"}, {"PUT", "/requests/boundaries"}, {"GET", "/requests/refusals"},
		{"GET", "/requests/outbox"}, {"POST", "/requests/outbox/x/retry"}, {"POST", itemPath(id, "/accept")},
		{"POST", itemPath(id, "/quote")}, {"POST", itemPath(id, "/price")}, {"GET", itemPath(id, "/price")},
	} {
		wantResp(t, a.do(c[0], c[1], nil, nil), 401, "unauthenticated")
	}
	for _, p := range []string{"/requests/mine/x/accept", "/requests/mine/x/decline"} {
		wantResp(t, a.do("POST", p, nil, nil), 401, "unauthenticated")
		wantResp(t, a.do("POST", p, hOwner(), nil), 401, "unauthenticated") // an approver is not a requester
	}

	// A hook that fails, or answers nothing, is the same 401.
	for name, hook := range map[string]func(*gcontext.Context) (*Approver, error){
		"nil":      func(*gcontext.Context) (*Approver, error) { return nil, nil },
		"empty id": func(*gcontext.Context) (*Approver, error) { return &Approver{Developer: true}, nil },
		"error": func(*gcontext.Context) (*Approver, error) {
			return &Approver{ID: "x", Developer: true}, errors.New("boom")
		},
	} {
		b := newHTTPApp(t, f, Options{Approver: hook})
		if w := b.do("GET", "/requests/items", nil, nil); w.Code != 401 {
			t.Errorf("%s hook: %d", name, w.Code)
		}
	}
}

func TestBodyLimitsAndMalformedJSON(t *testing.T) {
	f := newFixture(t, ladderOf(ownerT1), nil)
	a := newHTTPApp(t, f, Options{})
	it := f.ingest(t, "a", "t1", support.IntakeFeature)
	wantResp(t, a.do("POST", itemPath(it.ID, "/reject"), hOwner(), "{not json"), 422, "invalid_body")
	wantResp(t, a.do("POST", itemPath(it.ID, "/merge"), hOwner(), "[]"), 422, "invalid_body")
	big := `{"reason":"` + strings.Repeat("x", 70<<10) + `"}`
	wantResp(t, a.do("POST", itemPath(it.ID, "/reject"), hOwner(), big), 413, "body_too_large")
	if got, _ := f.store.Item(context.Background(), it.ID); got.State != StatePending {
		t.Fatalf("state = %s", got.State)
	}
}

func TestServerErrorIsReportedWithoutDetails(t *testing.T) {
	f := newFixture(t, ladderOf(ownerT1), nil)
	a := newHTTPApp(t, f, Options{})
	errs := f.errors()
	f.q.cfg.Store = failingStore{f.store}
	w := a.do("GET", "/requests/items", hOwner(), nil)
	wantResp(t, w, 500, "server_error")
	if strings.Contains(w.Body.String(), "secret-token") {
		t.Fatalf("500 leaks the error: %s", w.Body.String())
	}
	if len(*errs) != 1 || (*errs)[0].Op != "http" {
		t.Fatalf("events = %+v", *errs)
	}
}

type failingStore struct{ *MemoryStore }

func (failingStore) Items(context.Context, ItemFilter) ([]*Item, error) {
	return nil, errors.New("secret-token exploded")
}

func TestHistoryFor(t *testing.T) {
	at := time.Date(2026, 12, 13, 10, 0, 0, 0, time.UTC)
	rows := []*History{
		{From: "", To: StatePending, By: "chat", At: at},
		{From: StatePending, To: StatePending, Stage: ownerT1, By: "own", At: at},
		{From: StateQuoted, To: StateQuoted, Stage: superAdmin, By: "sup", Reason: "pass 60000", At: at},
		{From: StateQuoted, To: StateQuoted, Stage: ownerT1, By: "own", Reason: "pay", At: at},
		{From: StateQuoted, To: StateQuoted, By: "requester", Reason: "accept", At: at},
		{From: StateWithDeveloper, To: StateQuoted, Stage: Stage{Name: StageDeveloper}, By: "dev", Reason: "quote", At: at},
		{From: StateQuoted, To: StateQuoted, Stage: Stage{Name: StageDeveloper}, By: "dev", Reason: "new quote", At: at},
	}
	reasons := func(a *Approver) string {
		var parts []string
		for _, x := range historyFor(a, rows) {
			parts = append(parts, x.Stage.Name+"/"+x.By+"/"+x.Reason)
		}
		return strings.Join(parts, " ")
	}
	// A level sees its own rows whole, its own price decisions, and bare rows
	// for the rest; other levels' price decisions and requesters' answers are gone.
	if got, want := reasons(ownerT2Approver()), "// // // //"; got != want {
		t.Errorf("owner t2: %q, want %q", got, want)
	}
	if got, want := reasons(ownerApprover()), "// owner/own/ owner/own/pay // //"; got != want {
		t.Errorf("owner t1: %q, want %q", got, want)
	}
	if got, want := reasons(superApprover()), "// // super_admin/sup/pass 60000 // //"; got != want {
		t.Errorf("super admin: %q, want %q", got, want)
	}
	// The developer sees everything but the levels' price decisions.
	if got, want := reasons(devApprover()), "/chat/ owner/own/ developer/dev/quote developer/dev/new quote"; got != want {
		t.Errorf("developer: %q, want %q", got, want)
	}
	// A bare row carries no stage, no approver and no reason.
	b, _ := json.Marshal(historyJSONs(historyFor(ownerT2Approver(), rows[1:2]))[0])
	if strings.Contains(string(b), "own") || strings.Contains(string(b), "stage") || strings.Contains(string(b), "reason") {
		t.Errorf("bare row = %s", b)
	}
}

func TestIssueFieldsGoToTheDeveloperOnly(t *testing.T) {
	f := newFixture(t, ladderOf(ownerT1), NewFakeTracker())
	a := newHTTPApp(t, f, Options{})
	f.ingestKind(t, "a", support.IntakeFeature)
	it := f.itemOf(t, "a")
	wantResp(t, a.do("POST", itemPath(it.ID, "/approve"), hOwner(), nil), 200, "")
	f.work(t)
	if got := f.itemOf(t, "a"); got.IssueNumber != 1 {
		t.Fatalf("issue = %d", got.IssueNumber)
	}
	for name, w := range map[string]*httptest.ResponseRecorder{
		"owner item":    a.do("GET", itemPath(it.ID, ""), hOwner(), nil),
		"owner decided": a.do("GET", "/requests/items?view=decided", hOwner(), nil),
	} {
		wantResp(t, w, 200, "")
		if b := w.Body.String(); strings.Contains(b, "issue_") || strings.Contains(b, "tracker.test") {
			t.Errorf("%s leaks the issue: %s", name, b)
		}
	}
	for name, w := range map[string]*httptest.ResponseRecorder{
		"developer item": a.do("GET", itemPath(it.ID, ""), hDev(), nil),
		"developer list": a.do("GET", "/requests/items?view=developer", hDev(), nil),
	} {
		wantResp(t, w, 200, "")
		if b := w.Body.String(); !strings.Contains(b, `"issue_number":1`) || !strings.Contains(b, `"issue_url":"https://tracker.test/issues/1"`) {
			t.Errorf("%s lacks the issue: %s", name, b)
		}
	}
}

func TestItemHistoryAndQuoteAreFilteredPerViewer(t *testing.T) {
	ctx := context.Background()
	f := pricingFixture(t, nil)
	a := newHTTPApp(t, f, Options{})
	it := f.atDeveloper(t, "a")
	f.addRequester(t, it, "b")
	wantResp(t, a.do("POST", itemPath(it.ID, "/quote"), hDev(), map[string]any{"amount": 500}), 200, "")
	wantResp(t, a.do("POST", itemPath(it.ID, "/price"), hSuper(), map[string]any{"choice": "pass", "amount": 60000}), 200, "")
	owner2 := map[string]string{"X-Approver": "own2", "X-Stage": "owner", "X-Tenant": "t2"}

	body := func(who map[string]string) string {
		w := a.do("GET", itemPath(it.ID, ""), who, nil)
		wantResp(t, w, 200, "")
		return w.Body.String()
	}
	b2 := body(owner2)
	for _, bad := range []string{`"quote"`, `"by":"own"`, `"by":"sup"`, `"by":"dev"`, "pass", `"pay"`, "60000"} {
		if strings.Contains(b2, bad) {
			t.Errorf("owner t2 sees %q: %s", bad, b2)
		}
	}
	if list := a.do("GET", "/requests/items?view=price", owner2, nil).Body.String(); strings.Contains(list, `"quote"`) {
		t.Errorf("list leaks the quote: %s", list)
	}
	if bs := body(hSuper()); !strings.Contains(bs, `"reason":"pass 60000"`) || strings.Contains(bs, `"quote"`) || strings.Contains(bs, `"by":"own"`) {
		t.Errorf("super admin: %s", bs)
	}
	bd := body(hDev())
	if !strings.Contains(bd, `"quote":500`) || strings.Contains(bd, "pass") {
		t.Errorf("developer: %s", bd)
	}

	// A stage whose only requester dropped can no longer open the item.
	src := f.source(t, it.ID, "SRC-b")
	src.Dropped = true
	if err := f.store.Tx(ctx, func(tx Tx) error { return tx.UpdateSource(ctx, src) }); err != nil {
		t.Fatal(err)
	}
	unknown := a.do("GET", itemPath("REQ-00000000000000000000000000000000", ""), owner2, nil).Body.String()
	for _, rest := range []string{"", "/price"} {
		if w := a.do("GET", itemPath(it.ID, rest), owner2, nil); w.Code != 404 || w.Body.String() != unknown {
			t.Errorf("dropped%s: %d %q", rest, w.Code, w.Body.String())
		}
	}
}
