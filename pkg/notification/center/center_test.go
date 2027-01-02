package center

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"log/slog"
	"net/textproto"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	_ "github.com/mattn/go-sqlite3"

	"github.com/hmmdlthf/golaravel/pkg/mail"
	"github.com/hmmdlthf/golaravel/pkg/notification"
)

type world struct {
	*Center
	db     *sql.DB
	now    time.Time
	people map[string][]Person // by owner
	can    map[string]string   // person: permission
	mu     sync.Mutex
	sent   []Message
	fail   error
}

func (w *world) messages() []Message {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.sent)
}

var orderType = Type{Key: "order.placed", Group: "Orders", Name: "New order", Title: "New order {number}", Body: "{customer} ordered for {total}. Status: {status}",
	Action: "Open the order", Level: Success, Routes: []Route{
		{Audience: "shop", On: []string{InApp, "email"}, Also: []string{"whatsapp"}, Permission: "orders"},
		{Audience: "platform", On: []string{InApp}},
	}}

func setup(t *testing.T, types ...Type) *world {
	t.Helper()
	db, err := sql.Open("sqlite3", "file:"+t.TempDir()+"/x.db?_busy_timeout=5000&_txlock=immediate")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	w := &world{db: db, now: time.Date(2027, 1, 2, 9, 0, 0, 0, time.UTC), can: map[string]string{},
		people: map[string][]Person{
			"s1": {{ID: "1", Name: "Nimal", Email: "nimal@example.com", Phone: "94771", Locale: "en"}, {ID: "2", Name: "Sara", Email: "sara@example.com", Locale: "ar"}},
			"s2": {{ID: "1", Name: "Other", Email: "other@example.com"}},
			"":   {{ID: "9", Name: "Staff", Email: "staff@example.com"}},
		}}
	find := func(_ context.Context, to To) ([]Person, error) {
		var out []Person
		for _, p := range w.people[to.Owner] {
			if len(to.People) > 0 && !slices.Contains(to.People, p.ID) || to.Permission != "" && w.can[p.ID] == "no "+to.Permission {
				continue
			}
			out = append(out, p)
		}
		return out, nil
	}
	record := func(_ context.Context, m Message) error {
		w.mu.Lock()
		defer w.mu.Unlock()
		if w.fail != nil {
			return w.fail
		}
		w.sent = append(w.sent, m)
		return nil
	}
	if len(types) == 0 {
		types = []Type{orderType}
	}
	w.Center, err = New(Options{DB: db, Types: types, Prefix: "x_", Now: func() time.Time { return w.now }, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Audiences: []Audience{{Key: "shop", Label: "Shop", People: find,
			URL:    func(_ context.Context, to To, link string) string { return "https://" + to.Owner + ".test/" + link },
			Sender: func(_ context.Context, to To) Sender { return Sender{Name: "Shop " + to.Owner, Mailbox: to.Owner} }},
			{Key: "platform", Label: "Platform", People: find}},
		Channels: []Channel{
			Func{ChannelInfo: ChannelInfo{Key: "email", Label: "Email"}, Reach: func(_ context.Context, _ To, p Person) string { return p.Email }, Deliver: record},
			Func{ChannelInfo: ChannelInfo{Key: "whatsapp", Label: "WhatsApp", Paid: true}, Reach: byPhone, Deliver: record, Has: func(_ context.Context, _, owner string) bool { return owner != "s2" }}},
		Words: func(locale, s string) string {
			if locale == "ar" {
				return map[string]string{"New order {number}": "طلب جديد {number}", "Paid": "مدفوع", "{customer} ordered for {total}. Status: {status}": "{status}: {customer} {total}"}[s]
			}
			return s
		}})
	if err != nil {
		t.Fatal(err)
	}
	for range 2 { // both may run again
		if err := errors.Join(w.Migrate(t.Context()), w.Sync(t.Context())); err != nil {
			t.Fatal(err)
		}
	}
	return w
}

func order(key string) Notice {
	return Notice{Type: "order.placed", Key: key, Values: map[string]string{"number": "{total}7", "customer": "Kamal", "total": "Rs 500"},
		Words: map[string]string{"status": "Paid"}, Link: "orders/7"}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func TestNotify(t *testing.T) {
	w, ctx := setup(t), context.Background()
	shop := To{Audience: "shop", Owner: "s1"}
	for range 2 { // told once
		must(t, w.Notify(ctx, order("7"), shop, To{Audience: "platform"}))
	}
	n, err := w.Deliver(ctx)
	if err != nil || n != 2 {
		t.Fatalf("delivered %d, %v", n, err)
	}
	sent := w.messages()
	slices.SortFunc(sent, func(a, b Message) int { return strings.Compare(a.Address, b.Address) })
	en, ar := sent[0], sent[1]
	// values are never filled in twice
	if en.Title != "New order {total}7" || en.Body != "Kamal ordered for Rs 500. Status: Paid" || en.URL != "https://s1.test/orders/7" || en.Action != "Open the order" ||
		en.Sender.Mailbox != "s1" || en.Person.Name != "Nimal" {
		t.Errorf("English: %+v", en)
	}
	if ar.Title != "طلب جديد {total}7" || ar.Body != "مدفوع: Kamal Rs 500" {
		t.Errorf("Arabic: %+v", ar)
	}

	box := Box{"shop", "s1", "1"}
	list, err := w.List(ctx, box, "ar", Filter{})
	if err != nil || len(list) != 1 || list[0].Title != "طلب جديد {total}7" || list[0].Read() {
		t.Fatalf("bell: %+v, %v", list, err)
	}
	// another shop's person with the same id sees and changes nothing
	other := Box{"shop", "s2", "1"}
	if n, _ := w.Unread(ctx, other); n != 0 {
		t.Errorf("the other shop has %d", n)
	}
	if err := w.Mark(ctx, other, list[0].ID, true); !errors.Is(err, ErrNotFound) {
		t.Errorf("the other shop marked it: %v", err)
	}
	must(t, w.Mark(ctx, box, list[0].ID, true))
	if n, _ := w.Unread(ctx, box); n != 0 {
		t.Errorf("%d unread after reading", n)
	}
	must(t, w.Mark(ctx, box, list[0].ID, false))
	if n, _ := w.Unread(ctx, box); n != 1 {
		t.Errorf("%d unread after marking unread", n)
	}
	must(t, w.Add(ctx, box, Item{Title: "Your {x} export is ready", Level: Success}))
	if list, _ := w.List(ctx, box, "en", Filter{Limit: 2, Unread: true}); !slices.ContainsFunc(list, func(i *Item) bool { return i.Title == "Your {x} export is ready" }) {
		t.Errorf("added: %+v", list)
	}
	must(t, w.MarkAll(ctx, box))
	if list, _ := w.List(ctx, box, "", Filter{Unread: true}); len(list) != 0 {
		t.Errorf("unread: %+v", list)
	}
	must(t, w.Clear(ctx, box))
	// cleared isn't forgotten: the same thing isn't told again
	must(t, w.Notify(ctx, order("7"), shop))
	if list, _ := w.List(ctx, box, "", Filter{}); len(list) != 0 {
		t.Errorf("after clearing: %+v", list)
	}
	w.now = w.now.Add(200 * 24 * time.Hour)
	must(t, w.Prune(ctx))
	if _, n, err := w.Deliveries(ctx, DeliveryFilter{}); err != nil || n != 0 {
		t.Errorf("%d messages after pruning, %v", n, err)
	}
}

func TestWhoIsTold(t *testing.T) {
	w, ctx := setup(t), context.Background()
	w.can["2"] = "no orders"
	n := order("")
	n.Except = "1"
	must(t, w.Notify(ctx, n, To{Audience: "shop", Owner: "s1"}))
	if k, _ := w.Deliver(ctx); k != 0 {
		t.Errorf("%d messages to people who shouldn't be told", k)
	}
	if err := w.Notify(ctx, Notice{Type: "nope"}, To{Audience: "shop"}); err == nil {
		t.Error("an unknown type is fine")
	}
	if err := w.Notify(ctx, order(""), To{Audience: "nope"}); err == nil {
		t.Error("an unknown audience is fine")
	}
}

func channelsOf(t *testing.T, w *world, b Box) (on, offered []string) {
	t.Helper()
	list, err := w.Choices(context.Background(), b)
	must(t, err)
	if len(list) != 1 {
		return nil, nil
	}
	return list[0].On, list[0].Offered
}

func TestChoices(t *testing.T) {
	w, ctx := setup(t), context.Background()
	shop, nimal := Box{"shop", "s1", ""}, Box{"shop", "s1", "1"}
	eq := func(what string, got, want []string) {
		t.Helper()
		if !slices.Equal(got, want) {
			t.Errorf("%s: %v, want %v", what, got, want)
		}
	}
	on, offered := channelsOf(t, w, nimal)
	eq("on", on, []string{"app", "email"})
	eq("a person isn't offered what costs money", offered, []string{"app", "email"})
	must(t, w.Choose(ctx, nimal, "order.placed", []string{"app", "whatsapp"}))
	on, _ = channelsOf(t, w, nimal)
	eq("without email", on, []string{"app"})
	// the shop switches WhatsApp on: everybody who didn't say no gets it
	must(t, w.Choose(ctx, shop, "order.placed", []string{"app", "email", "whatsapp"}))
	on, offered = channelsOf(t, w, nimal)
	eq("with the shop's WhatsApp", on, []string{"app", "whatsapp"})
	eq("offered", offered, []string{"app", "email", "whatsapp"})
	must(t, w.Notify(ctx, order("1"), To{Audience: "shop", Owner: "s1"}))
	_, err := w.Deliver(ctx)
	must(t, err)
	var to []string
	for _, m := range w.messages() {
		to = append(to, m.Address)
	}
	slices.Sort(to)
	eq("sent to", to, []string{"94771", "sara@example.com"}) // Sara has no phone
	// a shop without WhatsApp of its own isn't offered it
	_, offered = channelsOf(t, w, Box{"shop", "s2", ""})
	eq("without a number", offered, []string{"app", "email"})
	// choosing what holds anyway keeps nothing
	must(t, w.Choose(ctx, nimal, "order.placed", []string{"app", "email", "whatsapp"}))
	if list, _ := w.Choices(ctx, nimal); list[0].Own {
		t.Error("a choice like everybody else's was kept")
	}
	// the app's people change where the type goes
	st, err := w.Type(ctx, "order.placed")
	must(t, err)
	r := *st.Route("shop")
	r.On, r.Also = []string{"app"}, []string{"email"}
	must(t, w.SetRoutes(ctx, "order.placed", r))
	must(t, w.Sync(ctx)) // a restart keeps it
	on, _ = channelsOf(t, w, Box{"shop", "s2", ""})
	eq("changed route", on, []string{"app"})
	r.Off = true
	must(t, w.SetRoutes(ctx, "order.placed", r))
	if on, _ = channelsOf(t, w, shop); on != nil {
		t.Errorf("a type that is off is still offered: %v", on)
	}
	must(t, w.Notify(ctx, order("2"), To{Audience: "shop", Owner: "s1"}))
	if n, _ := w.Unread(ctx, Box{"shop", "s1", "2"}); n != 1 {
		t.Errorf("%d in the bell, want the first only", n)
	}
	must(t, w.Reset(ctx, "order.placed"))
	on, _ = channelsOf(t, w, Box{"shop", "s2", ""})
	eq("reset", on, []string{"app", "email"})
	if err := w.SetRoutes(ctx, "order.placed", Route{Audience: "shop", On: []string{"pigeon"}}); err == nil {
		t.Error("an unknown channel is fine")
	}
	w.can["1"] = "no orders"
	if on, _ = channelsOf(t, w, nimal); on != nil {
		t.Errorf("a type without permission is offered: %v", on)
	}
}

func TestAlways(t *testing.T) {
	w := setup(t, Type{Key: "unpaid", Name: "Unpaid", Title: "Unpaid", Routes: []Route{{Audience: "shop", Always: []string{"email"}, On: []string{InApp}}}})
	b := Box{"shop", "s1", ""}
	must(t, w.Choose(t.Context(), b, "unpaid", nil))
	if on, _ := channelsOf(t, w, b); !slices.Equal(on, []string{"email"}) {
		t.Errorf("on: %v", on)
	}
}

func TestRetries(t *testing.T) {
	w, ctx := setup(t), context.Background()
	w.fail = errors.New("no connection")
	must(t, w.Notify(ctx, order("7"), To{Audience: "shop", Owner: "s1", People: []string{"1"}}))
	for range 5 {
		_, err := w.Deliver(ctx)
		must(t, err)
		_, err = w.Deliver(ctx) // not its turn yet
		must(t, err)
		w.now = w.now.Add(7 * time.Hour)
	}
	list, total, err := w.Deliveries(ctx, DeliveryFilter{Status: Failed, Search: "NIMAL@"})
	if err != nil || total != 1 || list[0].Tries != 5 || list[0].Problem != "no connection" || list[0].Title != "New order {total}7" {
		t.Fatalf("%+v, %d, %v", list, total, err)
	}
	w.fail = nil
	must(t, w.Retry(ctx, list[0].ID))
	if n, err := w.Deliver(ctx); n != 1 || err != nil {
		t.Errorf("after Retry: %d, %v", n, err)
	}
	if err := w.Retry(ctx, list[0].ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("a sent message was sent again: %v", err)
	}
	w.fail = Permanent(errors.New("no such address"))
	must(t, w.Notify(ctx, order("8"), To{Audience: "shop", Owner: "s1", People: []string{"1"}}))
	_, err = w.Deliver(ctx)
	must(t, err)
	if list, _, _ := w.Deliveries(ctx, DeliveryFilter{Status: Failed}); len(list) != 1 || list[0].Tries != 1 {
		t.Errorf("permanent: %+v", list)
	}
}

// Two processes never send the same message twice.
func TestDeliverTogether(t *testing.T) {
	w, ctx := setup(t), context.Background()
	for _, k := range strings.Fields("a b c d e f g h") {
		must(t, w.Notify(ctx, order(k), To{Audience: "shop", Owner: "s1"}))
	}
	var wg sync.WaitGroup
	for range 3 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := w.Deliver(ctx)
			if err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if n := len(w.messages()); n != 16 {
		t.Errorf("%d messages, want 16", n)
	}
}

func TestStart(t *testing.T) {
	w := setup(t)
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	w.Start(ctx)
	must(t, w.Notify(ctx, order("7"), To{Audience: "shop", Owner: "s1"}))
	for range 200 {
		if len(w.messages()) == 2 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Error("nothing was sent in the background")
}

type mailer struct {
	got *mail.Message
	err error
}

func (m *mailer) Send(msg *mail.Message) error { m.got = msg; return m.err }

type gateway struct {
	wa   *notification.WhatsAppMessage
	sms  *notification.SMSMessage
	push *notification.PushMessage
}

func (g *gateway) SendWhatsApp(_ context.Context, m *notification.WhatsAppMessage) error {
	g.wa = m
	return nil
}
func (g *gateway) SendSMS(_ context.Context, m *notification.SMSMessage) error { g.sms = m; return nil }
func (g *gateway) SendPush(_ context.Context, m *notification.PushMessage) error {
	g.push = m
	return nil
}

func TestChannels(t *testing.T) {
	ctx := context.Background()
	m := Message{Title: "New\norder", Body: "Body <b>", Details: "Hi\nthere", URL: "https://x.test/?a=1&b=2", Action: "Open", Address: "a@b.test",
		Person: Person{ID: "1", Locale: "ar"}, Sender: Sender{Name: "Shop", Mailbox: "s1"}, Greeting: "Hello <Ann>,"}
	d := &mailer{}
	e := Email(d, "app@x.test")
	must(t, e.Send(ctx, m))
	if d.got.Owner != "s1" || !strings.Contains(d.got.HTMLBody, `dir="rtl"`) || !strings.Contains(d.got.HTMLBody, "Body &lt;b&gt;") || strings.Contains(d.got.HTMLBody, "a=1&b") {
		t.Errorf("email: %+v", d.got)
	}
	if !strings.HasPrefix(d.got.TextBody, "Hello <Ann>,\n\nBody") || !strings.Contains(d.got.HTMLBody, "Hello &lt;Ann&gt;,") {
		t.Errorf("the greeting: %q %s", d.got.TextBody, d.got.HTMLBody)
	}
	var p permanent
	d.err = &mail.SMTPError{Stage: mail.StageRecipient, Err: &textproto.Error{Code: 550, Msg: "no such user"}}
	if err := e.Send(ctx, m); !errors.As(err, &p) {
		t.Errorf("a refused address is tried again: %v", err)
	}
	d.err = &mail.SMTPError{Stage: mail.StageRecipient, Err: &textproto.Error{Code: 451, Msg: "greylisted"}}
	if err := e.Send(ctx, m); err == nil || errors.As(err, &p) {
		t.Errorf("greylisting isn't tried again: %v", err)
	}
	g := &gateway{}
	must(t, WhatsApp(g, "update").Send(ctx, m))
	if !slices.Equal(g.wa.Params, []string{"New order", "Body <b> Hi there", "https://x.test/?a=1&b=2"}) || g.wa.Language != "ar" {
		t.Errorf("WhatsApp: %+v", g.wa)
	}
	must(t, SMS(g).Send(ctx, m))
	if g.sms.Body != "New order\nhttps://x.test/?a=1&b=2" {
		t.Errorf("SMS: %q", g.sms.Body)
	}
	devices := notification.NewMemoryDeviceStore()
	push := Push(g, devices)
	to := To{Audience: "shop", Owner: "s1"}
	if a := push.Address(ctx, to, m.Person); a != "" {
		t.Errorf("no devices, but address %q", a)
	}
	must(t, devices.Register(ctx, notification.Device{Token: "tok", Subject: Subject(to, "1")}))
	m.Address = push.Address(ctx, to, m.Person)
	must(t, push.Send(ctx, m))
	if !slices.Equal(g.push.Tokens, []string{"tok"}) {
		t.Errorf("push: %+v", g.push)
	}
}
