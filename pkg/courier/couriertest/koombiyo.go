// Package couriertest has stand-ins for couriers' servers.
package couriertest

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
)

// The account the stand-in knows.
const (
	KoombiyoKey      = "test-key"
	KoombiyoPassword = "test-password"
)

// Koombiyo is a stand-in for Koombiyo's API. It answers the way the
// published clients of that API say the real one does.
type Koombiyo struct {
	*httptest.Server

	mu     sync.Mutex
	orders map[string]map[string]any
	free   []string
	token  int
	drop   map[string]bool
	// Pickups are the pickups asked for, Received the returns reported.
	Pickups  []map[string]any
	Received []string
}

// NewKoombiyo starts one with n unused waybills, from 1001. Close it.
func NewKoombiyo(n int) *Koombiyo {
	k := &Koombiyo{orders: map[string]map[string]any{}}
	for i := range n {
		k.free = append(k.free, strconv.Itoa(1001+i))
	}
	k.Server = httptest.NewServer(k)
	return k
}

// Order is what was booked under a waybill, nil when nothing was.
func (k *Koombiyo) Order(waybill string) map[string]any {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.orders[waybill]
}

// Orders is how many parcels are booked.
func (k *Koombiyo) Orders() int {
	k.mu.Lock()
	defer k.mu.Unlock()
	return len(k.orders)
}

// Set changes a parcel's status and what it costs.
func (k *Koombiyo) Set(waybill, id, label, charge, remark string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if o := k.orders[waybill]; o != nil {
		o["delivery_status"], o["order_status"], o["delivery_charge"], o["koombiyo_remarks"] = id, label, charge, remark
	}
}

// Expire ends every token.
func (k *Koombiyo) Expire() {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.token++
}

// DropAnswer does the next request of each endpoint, but breaks the
// connection before the answer.
func (k *Koombiyo) DropAnswer(endpoints ...string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.drop = map[string]bool{}
	for _, e := range endpoints {
		k.drop[e] = true
	}
}

func (k *Koombiyo) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	k.mu.Lock()
	defer k.mu.Unlock()
	in := map[string]any{}
	_ = json.NewDecoder(r.Body).Decode(&in)
	str := func(name string) string { s, _ := in[name].(string); return s }
	path := r.URL.Path[1:]
	answer := func(status int, message string, data any) {
		if k.drop[path] {
			delete(k.drop, path)
			panic(http.ErrAbortHandler)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(map[string]any{"status": status, "message": message, "data": data})
	}
	token := "token-" + strconv.Itoa(k.token)
	if path == "auth_login" {
		if str("api_key") != KoombiyoKey || str("password") != KoombiyoPassword {
			answer(401, "Invalid api key or password", nil)
			return
		}
		answer(200, "Login successful", map[string]any{"access_token": token, "refresh_token": "r", "token_type": "Bearer"})
		return
	}
	if r.Header.Get("Authorization") != "Bearer "+token {
		answer(401, "Token expired", nil)
		return
	}
	waybill := str("waybill_id")
	o := k.orders[waybill]
	switch path {
	case "active_waybills":
		if len(k.free) == 0 {
			answer(404, "No active waybills", nil)
			return
		}
		list := []map[string]any{}
		for _, n := range k.free {
			list = append(list, map[string]any{"waybill_id": n})
		}
		answer(200, "Success", map[string]any{"waybills": list, "count": len(list)})
	case "add_order":
		i := -1
		for j, n := range k.free {
			if n == waybill {
				i = j
			}
		}
		if i < 0 {
			answer(400, "Waybill ID already exists", nil)
			return
		}
		k.free = append(k.free[:i:i], k.free[i+1:]...)
		in["order_status"], in["delivery_status"] = "Processing", "1"
		k.orders[waybill] = in
		answer(201, "Success", nil)
	case "all_orders":
		list := []any{}
		if o != nil {
			list = append(list, o)
		}
		answer(200, "Success", map[string]any{"orders": list, "total_count": len(list)})
	case "delete_order":
		if o == nil {
			answer(404, "Order not found", nil)
		} else if o["delivery_status"] != "1" {
			answer(400, "Only pending orders can be deleted", nil)
		} else {
			delete(k.orders, waybill)
			answer(200, "Success", nil)
		}
	case "bulk_pods":
		w.Header().Set("Content-Type", "application/pdf")
		_, _ = w.Write([]byte(blankPDF))
	case "add_pickup_request":
		k.Pickups = append(k.Pickups, in)
		answer(200, "Pickup arranged", nil)
	case "return_received":
		k.Received = append(k.Received, waybill)
		answer(200, "Success", nil)
	default:
		answer(404, "Not found", nil)
	}
}

const blankPDF = "%PDF-1.1\n1 0 obj<</Type/Catalog/Pages 2 0 R>>endobj 2 0 obj<</Type/Pages/Kids[3 0 R]/Count 1>>endobj " +
	"3 0 obj<</Type/Page/Parent 2 0 R/MediaBox[0 0 298 420]>>endobj\ntrailer<</Root 1 0 R>>\n%%EOF"
