// Package devices is the equipment a small business sells or lends to its
// customers: which printers, scanners and tills are in stock, which customer
// has which, and until when the warranty runs.
//
//	d, err := devices.New(devices.Options{Store: store})
//	list, err := d.Add(ctx, owner, devices.Device{Kind: "Receipt printer", Model: "Epson TM-T82"}, []string{"X7K1", "X7K2"}, 0)
//	x, err := d.Give(ctx, owner, list[0].ID, devices.Gift{To: devices.Holder{ID: "42", Name: "Kade Mart"}, Months: 12, By: "Kamal"})
//	x, err = d.Repair(ctx, owner, x.ID, "Kamal", "", "Paper jams")
//	x, err = d.Repaired(ctx, owner, x.ID, "Kamal", "", "New roller") // back at the customer
//
// An owner is whose devices they are, usually a tenant id; every call is
// limited to one.
package devices

import (
	"cmp"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/database"
	"github.com/hmmdlthf/golaravel/pkg/records"
)

var (
	// ErrNotFound is returned for a device this owner doesn't have.
	ErrNotFound = records.ErrNotFound
	// ErrConflict is returned when someone else changed the device first.
	ErrConflict = records.ErrConflict
)

// FieldError is a mistake in what was typed, written for the person who
// typed it. Field is the name of the input in lower case.
type FieldError struct{ Field, Message string }

func (e *FieldError) Error() string { return "devices: " + e.Field + ": " + e.Message }

func invalid(field, msg string) error { return &FieldError{field, msg} }

// Store keeps the devices.
type Store = records.Store

// MemoryStore is a Store for tests.
type MemoryStore = records.MemoryStore

// NewSQLStore uses db; prefix (optional) is prepended to the table's name,
// device_records.
func NewSQLStore(db *sql.DB, d database.Dialect, prefix ...string) (*records.SQLStore, error) {
	return records.NewSQLStore(db, d, strings.Join(prefix, "")+"device_records")
}

const (
	dayLayout = "2006-01-02"
	kind      = "device"
	// MaxAtOnce is how many can be added in one go.
	MaxAtOnce = 200
	maxMonths = 120
	maxLog    = 200
)

// Status is where a device is.
type Status string

const (
	Stock  Status = "stock"  // with the owner, free to sell
	Out    Status = "out"    // at a customer
	Repair Status = "repair" // being repaired, for its customer if it has one
	Gone   Status = "gone"   // broken, lost or thrown away
)

// Holder is the customer who has a device. ID is the app's ("" for a name
// that was typed).
type Holder struct {
	ID   string `json:"id,omitempty"`
	Name string `json:"name"`
}

// Event is something that happened to a device.
type Event struct {
	Day  string `json:"day"`
	By   string `json:"by,omitempty"`
	Text string `json:"text"`
}

// Device is one printer, scanner, till or anything else.
type Device struct {
	ID string `json:"id"`
	// Kind is what it is, such as "Receipt printer", Model the make and type.
	Kind   string `json:"kind"`
	Model  string `json:"model"`
	Serial string `json:"serial,omitempty"`
	Note   string `json:"note,omitempty"`

	// Supplier is where it was bought, on Bought. Covered is the last day of
	// the supplier's warranty.
	Supplier string `json:"supplier,omitempty"`
	Bought   string `json:"bought,omitempty"`
	Covered  string `json:"covered,omitempty"`

	Status Status  `json:"status"`
	Holder *Holder `json:"holder,omitempty"`
	// Since is the day the customer got it, and GivenBy the user who wrote it.
	Since   string `json:"since,omitempty"`
	GivenBy string `json:"given_by,omitempty"`
	// Lent devices still belong to the owner.
	Lent bool `json:"lent,omitempty"`
	// Warranty is the last day of the customer's warranty ("" for none).
	Warranty string `json:"warranty,omitempty"`

	Log       []Event   `json:"log,omitempty"`
	CreatedAt time.Time `json:"created_at"`

	version int64
}

// Options configures the devices. Store is required.
type Options struct {
	Store Store
	// Location is where the owners are: it says which day it is (nil: UTC).
	Location *time.Location
	Now      func() time.Time
}

// Devices are the devices of all owners.
type Devices struct{ o Options }

// New checks the options.
func New(o Options) (*Devices, error) {
	if o.Store == nil {
		return nil, errors.New("devices: Store is required")
	}
	if o.Location == nil {
		o.Location = time.UTC
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	return &Devices{o}, nil
}

// Today is the day it is where the owners are.
func (d *Devices) Today() string { return d.o.Now().In(d.o.Location).Format(dayLayout) }

// WarrantyOver reports whether the customer's warranty was, and has ended.
func (d *Devices) WarrantyOver(x *Device) bool {
	return x.Holder != nil && x.Warranty != "" && x.Warranty < d.Today()
}

// Ending reports whether the warranty of a customer's device ends within so
// many days from today.
func (d *Devices) Ending(x *Device, days int) bool {
	last := d.o.Now().In(d.o.Location).AddDate(0, 0, days).Format(dayLayout)
	return x.Holder != nil && x.Status != Gone && x.Warranty != "" && x.Warranty >= d.Today() && x.Warranty <= last
}

// List are the owner's devices, by model, the newest of each first.
func (d *Devices) List(ctx context.Context, owner string) ([]*Device, error) {
	if owner == "" {
		return nil, ErrNotFound
	}
	list, err := d.o.Store.List(ctx, owner, kind)
	if err != nil {
		return nil, err
	}
	out := make([]*Device, len(list))
	for i, r := range list {
		if out[i], err = read(r); err != nil {
			return nil, err
		}
	}
	slices.SortFunc(out, func(a, b *Device) int {
		return cmp.Or(strings.Compare(strings.ToLower(a.Model), strings.ToLower(b.Model)), b.CreatedAt.Compare(a.CreatedAt), strings.Compare(a.Serial, b.Serial), strings.Compare(a.ID, b.ID))
	})
	return out, nil
}

// Device is one of them.
func (d *Devices) Device(ctx context.Context, owner, id string) (*Device, error) {
	if owner == "" || id == "" {
		return nil, ErrNotFound
	}
	r, err := d.o.Store.Get(ctx, owner, kind, id)
	if err != nil {
		return nil, err
	}
	return read(r)
}

// Add puts devices of one model in stock: one for each serial number, or
// count of them without (0 is one).
func (d *Devices) Add(ctx context.Context, owner string, x Device, serials []string, count int) ([]*Device, error) {
	serials = slices.DeleteFunc(slices.Clone(serials), func(s string) bool { return strings.TrimSpace(s) == "" })
	if len(serials) == 0 {
		if count < 0 || count > MaxAtOnce {
			return nil, invalid("count", fmt.Sprintf("add from 1 to %d at once", MaxAtOnce))
		}
		serials = make([]string, max(count, 1))
	} else if count > 0 && count != len(serials) {
		return nil, invalid("serials", fmt.Sprintf("you typed %d serial numbers for %d devices", len(serials), count))
	}
	if len(serials) > MaxAtOnce {
		return nil, invalid("serials", fmt.Sprintf("add no more than %d at once", MaxAtOnce))
	}
	all, err := d.List(ctx, owner)
	if err != nil {
		return nil, err
	}
	now := d.o.Now()
	out := make([]*Device, len(serials))
	for i, s := range serials {
		n := x
		n.ID, n.Serial, n.Status, n.CreatedAt, n.version = strings.ToLower(rand.Text()), s, Stock, now, 0
		n.Holder, n.Since, n.GivenBy, n.Lent, n.Warranty, n.Log = nil, "", "", false, "", nil
		if err := d.check(&n, all, "serials"); err != nil {
			return nil, err
		}
		out[i], all = &n, append(all, &n)
	}
	for i, n := range out { // all of them are right
		if err := d.put(ctx, owner, n); err != nil {
			return out[:i], err
		}
	}
	return out, nil
}

// Change saves what a device is. Where it is changes with Give, TakeBack,
// Repair, Repaired, Remove and Restore; Warranty can be corrected here.
func (d *Devices) Change(ctx context.Context, owner string, x Device) (*Device, error) {
	old, err := d.Device(ctx, owner, x.ID)
	if err != nil {
		return nil, err
	}
	if x.version != 0 && x.version != old.version {
		return nil, ErrConflict
	}
	n := *old
	n.Kind, n.Model, n.Serial, n.Note, n.Supplier, n.Bought, n.Covered = x.Kind, x.Model, x.Serial, x.Note, x.Supplier, x.Bought, x.Covered
	if n.Holder != nil && !n.Lent {
		if n.Warranty = x.Warranty; n.Warranty != "" && !isDay(n.Warranty) {
			return nil, invalid("warranty", "choose a day")
		}
	}
	all, err := d.List(ctx, owner)
	if err != nil {
		return nil, err
	}
	if err := d.check(&n, all, "serial"); err != nil {
		return nil, err
	}
	return &n, d.put(ctx, owner, &n)
}

// Delete forgets a device that was written by mistake. One that a customer
// has must be taken back first.
func (d *Devices) Delete(ctx context.Context, owner, id string) error {
	x, err := d.Device(ctx, owner, id)
	if err != nil {
		return err
	}
	if x.Holder != nil {
		return invalid("holder", x.Holder.Name+" has it. Take it back first")
	}
	return d.o.Store.Delete(ctx, records.Record{Owner: owner, Kind: kind, ID: id, Version: x.version})
}

// Gift is a device going to a customer.
type Gift struct {
	To Holder
	// Day it got there (empty: today).
	Day string
	// Lent devices come back one day, and have no warranty.
	Lent bool
	// Months of warranty from that day (0: none).
	Months int
	Note   string
	// By is who writes it, by name, and UserID their user.
	By, UserID string
}

// Give hands a device in stock to a customer.
func (d *Devices) Give(ctx context.Context, owner, id string, g Gift) (*Device, error) {
	return d.move(ctx, owner, id, g.Day, func(x *Device, day string) (string, error) {
		if x.Status != Stock {
			return "", invalid("status", "it isn't in stock")
		}
		g.To.Name = strings.TrimSpace(g.To.Name)
		switch {
		case g.To.Name == "":
			return "", invalid("holder", "choose who gets it")
		case len([]rune(g.To.Name)) > 200:
			return "", invalid("holder", "use no more than 200 letters")
		case g.Months < 0 || g.Months > maxMonths:
			return "", invalid("months", fmt.Sprintf("use no more than %d months", maxMonths))
		}
		x.Status, x.Holder, x.Since, x.Lent, x.GivenBy, x.Warranty = Out, &g.To, day, g.Lent, g.UserID, ""
		text := "Sold to "
		if g.Lent {
			text = "Lent to "
		} else if g.Months > 0 {
			x.Warranty = after(day, g.Months)
		}
		if text += g.To.Name; x.Warranty != "" {
			text += ", warranty until " + x.Warranty
		}
		return text, nil
	}, g.By, g.Note)
}

// TakeBack puts a customer's device back in stock.
func (d *Devices) TakeBack(ctx context.Context, owner, id, by, day, note string) (*Device, error) {
	return d.move(ctx, owner, id, day, func(x *Device, _ string) (string, error) {
		if x.Status != Out {
			return "", invalid("status", "no customer has it")
		}
		text := "Back from " + x.Holder.Name
		x.Status = Stock
		x.leave()
		return text, nil
	}, by, note)
}

func (x *Device) leave() { x.Holder, x.Since, x.GivenBy, x.Lent, x.Warranty = nil, "", "", false, "" }

// Repair sends a device to be repaired. A customer's stays theirs. note says
// what is wrong with it.
func (d *Devices) Repair(ctx context.Context, owner, id, by, day, note string) (*Device, error) {
	return d.move(ctx, owner, id, day, func(x *Device, _ string) (string, error) {
		if x.Status != Stock && x.Status != Out {
			return "", invalid("status", "it can't be sent to repair now")
		}
		x.Status = Repair
		if x.Holder != nil {
			return "To repair, from " + x.Holder.Name, nil
		}
		return "To repair", nil
	}, by, note)
}

// Repaired brings a device back from repair: to its customer, or in stock.
func (d *Devices) Repaired(ctx context.Context, owner, id, by, day, note string) (*Device, error) {
	return d.move(ctx, owner, id, day, func(x *Device, _ string) (string, error) {
		if x.Status != Repair {
			return "", invalid("status", "it isn't in repair")
		}
		if x.Holder != nil {
			x.Status = Out
			return "Repaired, back at " + x.Holder.Name, nil
		}
		x.Status = Stock
		return "Repaired, back in stock", nil
	}, by, note)
}

// Remove says a device is broken for good, lost or thrown away; reason is
// needed. Its log keeps which customer had it.
func (d *Devices) Remove(ctx context.Context, owner, id, by, day, reason string) (*Device, error) {
	if strings.TrimSpace(reason) == "" {
		return nil, invalid("note", "say what happened to it")
	}
	return d.move(ctx, owner, id, day, func(x *Device, _ string) (string, error) {
		if x.Status == Gone {
			return "", invalid("status", "it is off your list already")
		}
		text := "Gone"
		if x.Holder != nil {
			text += ", was at " + x.Holder.Name
		}
		x.Status = Gone
		x.leave()
		return text, nil
	}, by, reason)
}

// Restore puts a removed device back in stock, such as one that was found.
func (d *Devices) Restore(ctx context.Context, owner, id, by string) (*Device, error) {
	return d.move(ctx, owner, id, "", func(x *Device, _ string) (string, error) {
		if x.Status != Gone {
			return "", invalid("status", "it is on your list")
		}
		x.Status = Stock
		return "Back in stock", nil
	}, by, "")
}

// move changes where a device is and writes it down.
func (d *Devices) move(ctx context.Context, owner, id, day string, do func(x *Device, day string) (string, error), by, note string) (*Device, error) {
	if day = cmp.Or(day, d.Today()); !isDay(day) {
		return nil, invalid("day", "choose a day")
	}
	if day > d.Today() {
		return nil, invalid("day", "choose today or a day before")
	}
	if note = strings.TrimSpace(note); len([]rune(note)) > 500 {
		return nil, invalid("note", "use no more than 500 letters")
	}
	x, err := d.Device(ctx, owner, id)
	if err != nil {
		return nil, err
	}
	text, err := do(x, day)
	if err != nil {
		return nil, err
	}
	if note != "" {
		text += ": " + note
	}
	x.Log = append(x.Log, Event{Day: day, By: by, Text: text})
	x.Log = x.Log[max(0, len(x.Log)-maxLog):]
	return x, d.put(ctx, owner, x)
}

// Count is how many of a model the owner has.
type Count struct {
	Kind, Model               string
	Stock, Out, Repair, Total int
	// Lent is how many of Out still belong to the owner.
	Lent int
}

// Counts adds devices up by model. What is gone doesn't count.
func Counts(list []*Device) []*Count {
	by := map[string]*Count{}
	var out []*Count
	for _, x := range list {
		key := strings.ToLower(x.Kind + "\x00" + x.Model)
		c := by[key]
		if x.Status == Gone {
			continue
		}
		if c == nil {
			c = &Count{Kind: x.Kind, Model: x.Model}
			by[key], out = c, append(out, c)
		}
		c.Total++
		switch x.Status {
		case Stock:
			c.Stock++
		case Out:
			c.Out++
		case Repair:
			c.Repair++
		}
		if x.Lent {
			c.Lent++
		}
	}
	slices.SortFunc(out, func(a, b *Count) int {
		return cmp.Or(strings.Compare(strings.ToLower(a.Model), strings.ToLower(b.Model)), strings.Compare(a.Kind, b.Kind))
	})
	return out
}

// check trims and checks what a device is. Two of a kind can't have the same
// serial number; serial is the field to say so on.
func (d *Devices) check(x *Device, all []*Device, serial string) error {
	for _, f := range []struct {
		name string
		v    *string
		most int
	}{{"kind", &x.Kind, 60}, {"model", &x.Model, 120}, {serial, &x.Serial, 100}, {"supplier", &x.Supplier, 200}, {"note", &x.Note, 1000}} {
		if *f.v = strings.TrimSpace(*f.v); len([]rune(*f.v)) > f.most {
			return invalid(f.name, fmt.Sprintf("use no more than %d letters", f.most))
		}
	}
	switch {
	case x.Kind == "":
		return invalid("kind", "say what it is")
	case x.Model == "":
		return invalid("model", "type the make and model")
	case x.Bought != "" && !isDay(x.Bought):
		return invalid("bought", "choose a day")
	case x.Covered != "" && !isDay(x.Covered):
		return invalid("covered", "choose a day")
	}
	if x.Serial != "" && slices.ContainsFunc(all, func(o *Device) bool {
		return o.ID != x.ID && strings.EqualFold(o.Serial, x.Serial) && strings.EqualFold(o.Model, x.Model)
	}) {
		return invalid(serial, "serial number "+x.Serial+" is on your list already")
	}
	return nil
}

func read(r records.Record) (*Device, error) {
	x := new(Device)
	if err := json.Unmarshal(r.Body, x); err != nil {
		return nil, fmt.Errorf("devices: %s: %w", r.ID, err)
	}
	x.version = r.Version
	return x, nil
}

func (d *Devices) put(ctx context.Context, owner string, x *Device) error {
	if owner == "" {
		return ErrNotFound
	}
	body, err := json.Marshal(x)
	if err != nil {
		return err
	}
	if err = d.o.Store.Put(ctx, records.Record{Owner: owner, Kind: kind, ID: x.ID, Version: x.version, Body: body}); err == nil {
		x.version++
	}
	return err
}

func isDay(s string) bool {
	_, err := time.Parse(dayLayout, s)
	return err == nil
}

// after is the last day of so many months from day: a year from 5 March ends
// on 4 March.
func after(day string, months int) string {
	t, _ := time.Parse(dayLayout, day)
	end := time.Date(t.Year(), t.Month()+time.Month(months), 1, 0, 0, 0, 0, time.UTC)
	last := end.AddDate(0, 1, -1).Day()
	if t.Day() > last { // 31 January and a month: the end of February
		return end.AddDate(0, 0, last-1).Format(dayLayout)
	}
	return end.AddDate(0, 0, t.Day()-2).Format(dayLayout)
}
