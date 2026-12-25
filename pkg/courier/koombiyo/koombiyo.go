// Package koombiyo sends parcels with Koombiyo Delivery (Sri Lanka) through
// its Clients' API v2.
//
// Koombiyo gives the API's documentation only to its merchants. This follows
// two published clients of the API, the npm packages koombiyo-delivery-sdk
// (v2) and koombiyo-sdk (the older API, for what the status ids mean), and
// was not yet run against Koombiyo itself.
package koombiyo

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/courier"
)

// BaseURL is Koombiyo's API.
const BaseURL = "https://client.koombiyodelivery.lk/clientapi/v2"

// Cash on delivery has to be between these, in hundredths of a rupee.
const (
	MinCollect = 100_00
	MaxCollect = 500_000_00
)

// maxAnswer caps what is read of an answer; a day's labels are a few MB.
const maxAnswer = 32 << 20

//go:embed places.tsv
var placesTSV string

var places = sync.OnceValue(func() []courier.Place {
	var out []courier.Place
	for line := range strings.Lines(placesTSV) {
		if f := strings.Split(strings.TrimSpace(line), "\t"); len(f) == 4 {
			out = append(out, courier.Place{ID: f[0], Name: f[1], DistrictID: f[2], District: f[3]})
		}
	}
	return out
})

// Options change where and how requests are sent.
type Options struct {
	// BaseURL is another server, for tests.
	BaseURL string
	Client  *http.Client
}

// Koombiyo is the courier. It keeps the accounts' tokens in memory.
type Koombiyo struct {
	base   string
	client *http.Client

	mu     sync.Mutex
	tokens map[[32]byte]string
}

var (
	_ courier.Courier   = (*Koombiyo)(nil)
	_ courier.Numberer  = (*Koombiyo)(nil)
	_ courier.Labeler   = (*Koombiyo)(nil)
	_ courier.Collector = (*Koombiyo)(nil)
	_ courier.Receiver  = (*Koombiyo)(nil)
	_ courier.Notifier  = (*Koombiyo)(nil)
)

// New returns the courier.
func New(o Options) *Koombiyo {
	k := &Koombiyo{base: strings.TrimRight(o.BaseURL, "/"), client: o.Client, tokens: map[[32]byte]string{}}
	if k.base == "" {
		k.base = BaseURL
	}
	if k.client == nil {
		k.client = &http.Client{Timeout: 20 * time.Second}
	}
	return k
}

func (*Koombiyo) Key() string             { return "koombiyo" }
func (*Koombiyo) Name() string            { return "Koombiyo" }
func (*Koombiyo) Currency() string        { return "LKR" }
func (*Koombiyo) Places() []courier.Place { return places() }
func (*Koombiyo) Vehicles() []string      { return []string{"Bike", "Three wheel", "Lorry"} }

func (*Koombiyo) Fields() []courier.Field {
	return []courier.Field{
		{Name: "api_key", Label: "API key", Secret: true, Required: true, Help: "From Koombiyo's client portal"},
		{Name: "password", Label: "API password", Secret: true, Required: true},
		{Name: "label", Label: "Label size", Default: "A6", Options: []courier.Option{
			{Value: "A6", Label: "A6"}, {Value: "THERMAL", Label: "Thermal printer"},
			{Value: "POD", Label: "Koombiyo's delivery sheet"}, {Value: "DOT", Label: "Dot matrix printer"}}},
	}
}

func (k *Koombiyo) Check(ctx context.Context, s courier.Settings) error {
	_, err := k.login(ctx, s)
	return err
}

func (k *Koombiyo) Numbers(ctx context.Context, s courier.Settings) ([]string, error) {
	var out struct {
		Waybills []struct {
			ID text `json:"waybill_id"`
		} `json:"waybills"`
	}
	err := k.call(ctx, s, "active_waybills", nil, &out)
	if err != nil && !errors.Is(err, courier.ErrNotFound) { // 404: none left
		return nil, err
	}
	list := make([]string, 0, len(out.Waybills))
	for _, w := range out.Waybills {
		if w.ID != "" {
			list = append(list, string(w.ID))
		}
	}
	return list, nil
}

func (k *Koombiyo) Book(ctx context.Context, s courier.Settings, p courier.Parcel) (string, error) {
	phone, ok := Phone(p.Phone)
	switch {
	case p.Number == "":
		return "", courier.Error("There are no Koombiyo waybills left. Ask Koombiyo for more.")
	case strings.TrimSpace(p.Name) == "" || strings.TrimSpace(p.Address) == "":
		return "", courier.Error("Koombiyo needs the customer's name and address.")
	case !ok:
		return "", courier.Error("Koombiyo needs a Sri Lankan phone number, such as 0771234567.")
	case p.Place.DistrictID == "":
		return "", courier.Error("Choose the city Koombiyo delivers to.")
	case p.Collect != 0 && (p.Collect < MinCollect || p.Collect > MaxCollect):
		return "", courier.Error("Koombiyo collects between Rs. 100 and Rs. 500,000.")
	}
	if strings.TrimSpace(p.Contents) == "" {
		p.Contents = "Goods"
	}
	body := map[string]any{
		"waybill_id": p.Number, "order_number": p.Reference, "customer_name": p.Name, "customer_phone": phone,
		"customer_address": p.Address, "customer_district_id": p.Place.DistrictID, "description": p.Contents,
		"cod_amount": amount(p.Collect), "product_value": amount(p.Value),
	}
	if p.Place.ID != "" {
		body["customer_city_id"], body["customer_city_name"] = p.Place.ID, p.Place.Name
	}
	if p.Note != "" {
		body["special_note"] = p.Note
	}
	return p.Number, k.call(ctx, s, "add_order", body, nil)
}

func (k *Koombiyo) Cancel(ctx context.Context, s courier.Settings, number string) error {
	return k.call(ctx, s, "delete_order", map[string]any{"waybill_id": number}, nil)
}

func (k *Koombiyo) Track(ctx context.Context, s courier.Settings, number string) (*courier.Tracking, error) {
	var out struct {
		Orders []struct {
			Waybill  text `json:"waybill_id"`
			Label    text `json:"order_status"`
			ID       text `json:"delivery_status"`
			Collect  text `json:"cod_amount"`
			Charge   text `json:"delivery_charge"`
			Remarks  text `json:"koombiyo_remarks"`
			Remarks2 text `json:"client_remarks"`
		} `json:"orders"`
	}
	if err := k.call(ctx, s, "all_orders", map[string]any{"waybill_id": number, "limit": "1", "offset": "0"}, &out); err != nil {
		return nil, err
	}
	for _, o := range out.Orders {
		// a filter it ignored must not give another parcel's status
		if string(o.Waybill) != number {
			continue
		}
		t := &courier.Tracking{Number: number, Label: strings.TrimSpace(string(o.Label)), State: state(string(o.ID), string(o.Label)),
			Collect: cents(o.Collect), Charge: cents(o.Charge), Reason: strings.TrimSpace(string(o.Remarks))}
		if t.Reason == "" {
			t.Reason = strings.TrimSpace(string(o.Remarks2))
		}
		return t, nil
	}
	return nil, courier.ErrNotFound
}

// state maps a status. The name decides, because the published ids don't
// agree on everything; the id counts when there is no name. Anything that
// isn't known for sure is Moving, so that it never settles money.
func state(id, label string) courier.State {
	switch l := strings.ToLower(strings.Join(strings.Fields(label), " ")); {
	case l == "delivered":
		return courier.Delivered
	case l == "client received", l == "return completed", l == "return received", l == "received by client":
		return courier.Returned
	case strings.Contains(l, "return"):
		return courier.Returning
	case l == "processing", l == "pending":
		return courier.Booked
	case l != "":
		return courier.Moving
	}
	switch strings.TrimSpace(id) {
	case "1":
		return courier.Booked
	case "6":
		return courier.Delivered
	case "9":
		return courier.Returning
	case "15":
		return courier.Returned
	}
	return courier.Moving
}

func (k *Koombiyo) Labels(ctx context.Context, s courier.Settings, numbers []string) ([]byte, error) {
	b, err := k.send(ctx, s, "bulk_pods", map[string]any{"waybill_ids": numbers, "format": s.Or("label", "A6")})
	if err != nil {
		return nil, err
	}
	if !bytes.HasPrefix(b, []byte("%PDF")) {
		if msg := message(b); msg != "" {
			return nil, courier.Error("Koombiyo: " + msg)
		}
		return nil, errors.New("koombiyo: the labels aren't a PDF")
	}
	return b, nil
}

func (k *Koombiyo) RequestPickup(ctx context.Context, s courier.Settings, p courier.Pickup) (string, error) {
	if p.Parcels < 1 {
		return "", courier.Error("Say how many parcels there are.")
	}
	body := map[string]any{"vehicle_type": p.Vehicle, "pickup_qty": strconv.Itoa(p.Parcels)}
	for name, v := range map[string]string{"pickup_address": p.Address, "pickup_phone": p.Phone, "pickup_remark": p.Note,
		"pickup_latitude": p.Latitude, "pickup_longitude": p.Longitude} {
		if v = strings.TrimSpace(v); v != "" {
			body[name] = v
		}
	}
	b, err := k.send(ctx, s, "add_pickup_request", body)
	return message(b), err
}

func (k *Koombiyo) ReceiveReturn(ctx context.Context, s courier.Settings, number string) error {
	return k.call(ctx, s, "return_received", map[string]any{"waybill_id": number}, nil)
}

// ReadNotification reads a status update. Koombiyo doesn't sign them.
func (*Koombiyo) ReadNotification(body []byte) (string, error) {
	var in struct {
		Waybill  text `json:"waybill_id"`
		Waybill2 text `json:"waybillId"`
	}
	if err := json.Unmarshal(body, &in); err != nil {
		return "", err
	}
	if in.Waybill == "" {
		in.Waybill = in.Waybill2
	}
	if in.Waybill == "" {
		return "", errors.New("koombiyo: no waybill in the notification")
	}
	return string(in.Waybill), nil
}

// ------------------------------------------------------------ requests

// login gets a token. Koombiyo refuses it from a country other than the
// account's.
func (k *Koombiyo) login(ctx context.Context, s courier.Settings) (string, error) {
	if s.Get("api_key") == "" || s.Get("password") == "" {
		return "", courier.Error("Enter Koombiyo's API key and password.")
	}
	b, status, err := k.post(ctx, "auth_login", "", map[string]any{"api_key": s.Get("api_key"), "password": s.Get("password")})
	if err != nil {
		return "", err
	}
	if err := refusal("auth_login", status, b); err != nil {
		return "", err
	}
	var out struct {
		Token text `json:"access_token"`
	}
	if err := unwrap(b, &out); err != nil || out.Token == "" {
		return "", errors.Join(errors.New("koombiyo: no token in the answer"), err)
	}
	k.mu.Lock()
	k.tokens[account(s)] = string(out.Token)
	k.mu.Unlock()
	return string(out.Token), nil
}

func account(s courier.Settings) [32]byte {
	return sha256.Sum256([]byte(s.Get("api_key") + "\x00" + s.Get("password")))
}

func (k *Koombiyo) call(ctx context.Context, s courier.Settings, path string, body map[string]any, out any) error {
	b, err := k.send(ctx, s, path, body)
	if err != nil || out == nil {
		return err
	}
	return unwrap(b, out)
}

// send makes a request, signing in first when there is no token or it
// ended.
func (k *Koombiyo) send(ctx context.Context, s courier.Settings, path string, body map[string]any) ([]byte, error) {
	k.mu.Lock()
	token, had := k.tokens[account(s)]
	k.mu.Unlock()
	for {
		if !had {
			var err error
			if token, err = k.login(ctx, s); err != nil {
				// nothing was asked of Koombiyo yet
				if errors.Is(err, courier.ErrUnsure) {
					return nil, courier.Error("Koombiyo isn't answering. Try again in a few minutes.")
				}
				return nil, err
			}
		}
		b, status, err := k.post(ctx, path, token, body)
		if err != nil {
			return nil, err
		}
		if status == http.StatusUnauthorized && had {
			had = false
			continue
		}
		return b, refusal(path, status, b)
	}
}

func (k *Koombiyo) post(ctx context.Context, path, token string, body map[string]any) ([]byte, int, error) {
	if body == nil {
		body = map[string]any{}
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, 0, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, k.base+"/"+path, bytes.NewReader(raw))
	if err != nil {
		return nil, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, application/pdf")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	res, err := k.client.Do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("koombiyo %s: %w: %v", path, courier.ErrUnsure, err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, maxAnswer))
	if err != nil {
		return nil, 0, fmt.Errorf("koombiyo %s: %w: %v", path, courier.ErrUnsure, err)
	}
	return b, res.StatusCode, nil
}

// refusal is the error of an answer: its HTTP status, or the status inside
// one that says 200.
func refusal(path string, status int, b []byte) error {
	if status < 400 {
		var in struct {
			Status json.RawMessage `json:"status"`
		}
		if !bytes.HasPrefix(b, []byte("%PDF")) && json.Unmarshal(b, &in) == nil {
			v := strings.Trim(string(in.Status), `"`)
			if n, err := strconv.Atoi(v); err == nil && n >= 400 {
				status = n
			} else if v == "error" || v == "false" {
				status = http.StatusBadRequest
			}
		}
	}
	msg := message(b)
	switch {
	case status < 400:
		return nil
	case status == http.StatusNotFound:
		return fmt.Errorf("koombiyo %s: %w: %s", path, courier.ErrNotFound, msg)
	case status >= 500:
		return fmt.Errorf("koombiyo %s: %w: status %d %s", path, courier.ErrUnsure, status, msg)
	case msg == "":
		return fmt.Errorf("koombiyo %s: status %d", path, status)
	}
	return courier.Error("Koombiyo: " + msg)
}

func message(b []byte) string {
	var in struct {
		Message any `json:"message"`
	}
	if json.Unmarshal(b, &in) != nil {
		return ""
	}
	s, _ := in.Message.(string)
	r := []rune(strings.TrimSpace(s))
	return string(r[:min(len(r), 300)])
}

// unwrap reads the fields of an answer, which may be inside "data".
func unwrap(b []byte, out any) error {
	var in struct {
		Data json.RawMessage `json:"data"`
	}
	if json.Unmarshal(b, &in) == nil && bytes.HasPrefix(bytes.TrimSpace(in.Data), []byte("{")) {
		if err := json.Unmarshal(in.Data, out); err != nil {
			return fmt.Errorf("koombiyo: %w", err)
		}
		return nil
	}
	if err := json.Unmarshal(b, out); err != nil {
		return fmt.Errorf("koombiyo: %w", err)
	}
	return nil
}

// text is a string or a number, which Koombiyo mixes.
type text string

func (t *text) UnmarshalJSON(b []byte) error {
	if string(b) == "null" {
		return nil
	}
	if len(b) > 0 && b[0] == '"' {
		return json.Unmarshal(b, (*string)(t))
	}
	*t = text(b)
	return nil
}

func amount(hundredths int64) string {
	return strconv.FormatFloat(float64(hundredths)/100, 'f', 2, 64)
}

func cents(t text) int64 {
	f, err := strconv.ParseFloat(strings.ReplaceAll(strings.TrimSpace(string(t)), ",", ""), 64)
	if err != nil || f < 0 || f > 1e12 {
		return 0
	}
	return int64(math.Round(f * 100))
}

// Phone is a Sri Lankan number the way Koombiyo takes it: 0 and nine
// digits.
func Phone(s string) (string, bool) {
	d := strings.Map(func(r rune) rune {
		if r < '0' || r > '9' {
			return -1
		}
		return r
	}, s)
	d = strings.TrimPrefix(d, "00")
	if len(d) >= 11 {
		d = strings.TrimPrefix(d, "94")
	}
	if len(d) == 9 {
		d = "0" + d
	}
	return d, len(d) == 10 && d[0] == '0' && d[1] != '0'
}
