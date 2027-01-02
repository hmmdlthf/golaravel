package mailboxes

import (
	"bufio"
	"context"
	"encoding/base64"
	"errors"
	"net"
	"net/textproto"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/hmmdlthf/golaravel/pkg/mail"
	"github.com/hmmdlthf/golaravel/pkg/records"
	"github.com/hmmdlthf/golaravel/pkg/session"
)

// server is a mail server with one account.
type server struct {
	port int
	mu   sync.Mutex
	pass string
	got  []string
	hits int
}

func (s *server) set(pass string) { s.mu.Lock(); s.pass = pass; s.mu.Unlock() }
func (s *server) mails() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.got...)
}
func (s *server) tries() int { s.mu.Lock(); defer s.mu.Unlock(); return s.hits }

func serve(t *testing.T) *server {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	s := &server{port: ln.Addr().(*net.TCPAddr).Port, pass: "right"}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go s.talk(c)
		}
	}()
	return s
}

func (s *server) talk(c net.Conn) {
	defer c.Close()
	s.mu.Lock()
	s.hits++
	pass := s.pass
	s.mu.Unlock()
	r := textproto.NewReader(bufio.NewReader(c))
	say := func(x string) { _, _ = c.Write([]byte(x + "\r\n")) }
	say("220 test")
	for {
		line, err := r.ReadLine()
		if err != nil {
			return
		}
		switch {
		case strings.HasPrefix(line, "EHLO"):
			say("250-test")
			say("250 AUTH PLAIN")
		case strings.HasPrefix(line, "AUTH PLAIN "):
			if line[11:] == base64.StdEncoding.EncodeToString([]byte("\x00hello@kade.lk\x00"+pass)) {
				say("235 ok")
			} else {
				say("535 no")
			}
		case strings.HasPrefix(line, "RCPT TO:<nobody"):
			say("550 no such user")
		case line == "DATA":
			say("354 go")
			lines, _ := r.ReadDotLines()
			s.mu.Lock()
			s.got = append(s.got, strings.Join(lines, "\n"))
			s.mu.Unlock()
			say("250 ok")
		case line == "QUIT":
			say("221 bye")
			return
		default:
			say("250 ok")
		}
	}
}

type world struct {
	*Boxes
	app   *mail.MemoryDriver
	store *records.MemoryStore
	now   time.Time
}

func setUp(t *testing.T) *world {
	t.Helper()
	w := &world{app: mail.NewMemoryDriver(), store: &records.MemoryStore{}, now: time.Date(2027, 1, 2, 9, 0, 0, 0, time.UTC)}
	var err error
	w.Boxes, err = New(Options{Store: w.store, Encrypter: session.NewEncrypter("k"), App: w.app, AllowPrivate: true,
		Timeout: 2 * time.Second, Now: func() time.Time { return w.now },
		Identity: func(_ context.Context, owner string) Identity { return Identity{"Shop " + owner, owner + "@gmail.com"} }})
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func (s *server) box() Box {
	return Box{Provider: OtherProvider, Host: "127.0.0.1", Port: s.port, Encryption: "none", Username: "hello@kade.lk", Password: "right", FromName: "Kade"}
}

func letter(owner string) *mail.Message {
	return mail.NewMessage().From("app@gopos.test").To("nimal@example.com").Subject("Order 1").Text("Thanks").For(owner)
}

func problem(t *testing.T, err error, field string) {
	t.Helper()
	var p *Problem
	if !errors.As(err, &p) || p.Field != field {
		t.Fatalf("want a problem with %s, got %v", field, err)
	}
}

func TestOwnersSendFromTheirOwnMailbox(t *testing.T) {
	ctx, w, s := context.Background(), setUp(t), serve(t)
	if err := w.Save(ctx, "kade", s.box()); err != nil {
		t.Fatal(err)
	}
	for _, owner := range []string{"kade", "other", ""} {
		if err := w.Send(letter(owner)); err != nil {
			t.Fatal(err)
		}
	}
	got := s.mails()
	if len(got) != 1 || !strings.Contains(got[0], "From: Kade <hello@kade.lk>") || strings.Contains(got[0], "gopos") {
		t.Fatalf("from the shop's mailbox: %q", got)
	}
	sent := w.app.Sent()
	if len(sent) != 2 || sent[0].FromName != "Shop other" || sent[0].ReplyToAddress != "other@gmail.com" || sent[0].FromAddress != "app@gopos.test" {
		t.Fatalf("a shop without a mailbox: %+v", sent)
	}
	if sent[1].FromName != "" || sent[1].ReplyToAddress != "" {
		t.Fatalf("the app's own email: %+v", sent[1])
	}
}

func TestPasswordIsKeptSafe(t *testing.T) {
	ctx, w, s := context.Background(), setUp(t), serve(t)
	x := s.box()
	if err := w.Save(ctx, "kade", x); err != nil {
		t.Fatal(err)
	}
	r, _ := w.store.Get(ctx, "kade", kindBox, recordID)
	if strings.Contains(string(r.Body), "right") {
		t.Fatalf("readable password: %s", r.Body)
	}
	if got, err := w.Get(ctx, "kade"); err != nil || got.Password != "" {
		t.Fatalf("%+v %v", got, err)
	}
	x.Password, x.FromName = "", "Kade & Sons"
	if err := w.Save(ctx, "kade", x); err != nil {
		t.Fatalf("the saved password: %v", err)
	}
	// it must not be sent to a server somebody else typed
	other := serve(t)
	x.Port = other.port
	problem(t, w.Save(ctx, "kade", x), "password")
	if other.tries() != 0 {
		t.Fatal("the other server was called")
	}
}

func TestSettingsThatCannotWork(t *testing.T) {
	ctx, w, s := context.Background(), setUp(t), serve(t)
	for field, change := range map[string]func(*Box){
		"password":     func(x *Box) { x.Password = "wrong" },
		"provider":     func(x *Box) { x.Provider = "pigeon" },
		"host":         func(x *Box) { x.Port = 1 },
		"from_address": func(x *Box) { x.FromAddress = "Kade" },
		"reply_to":     func(x *Box) { x.ReplyTo = "a@b.c\r\nBcc: x@y.z" },
		"username":     func(x *Box) { x.Username = " " },
	} {
		x := s.box()
		change(&x)
		problem(t, w.Save(ctx, "kade", x), field)
	}
	if _, err := w.Get(ctx, "kade"); !errors.Is(err, ErrNone) {
		t.Fatalf("something was saved: %v", err)
	}
	// customers can't look around in the server's own network
	w.o.AllowPrivate = false
	x := s.box()
	x.Encryption = ""
	problem(t, w.Save(ctx, "kade", x), "port")
	x.Port = 587
	problem(t, w.Save(ctx, "kade", x), "host")
	if s.tries() != 1 {
		t.Fatalf("%d calls: only the wrong password's", s.tries())
	}
}

func TestBrokenMailbox(t *testing.T) {
	ctx, w, s := context.Background(), setUp(t), serve(t)
	if err := w.Save(ctx, "kade", s.box()); err != nil {
		t.Fatal(err)
	}
	s.set("changed")
	calls := s.tries()
	for range 3 {
		if err := w.Send(letter("kade")); err != nil {
			t.Fatal(err)
		}
	}
	if w.app.Count() != 3 || w.app.Last().ReplyToAddress != "kade@gmail.com" {
		t.Fatalf("emails must still arrive: %d", w.app.Count())
	}
	if s.tries() != calls+1 {
		t.Fatalf("%d tries with a mailbox that just failed", s.tries()-calls)
	}
	if x, _ := w.Get(ctx, "kade"); x.Problem == "" || !x.FailedAt.Equal(w.now) {
		t.Fatalf("the owner isn't told: %+v", x)
	}
	// it works again by itself
	s.set("right")
	w.now = w.now.Add(time.Hour)
	if err := w.Send(letter("kade")); err != nil || len(s.mails()) != 1 {
		t.Fatalf("%v %d", err, len(s.mails()))
	}
	if x, _ := w.Get(ctx, "kade"); x.Problem != "" {
		t.Fatalf("still: %q", x.Problem)
	}
	// a wrong recipient is nobody's fault: no second try, and no alarm
	msg := letter("kade")
	msg.ToAddresses = []string{"nobody@example.com"}
	if err := w.Send(msg); err == nil || w.app.Count() != 3 {
		t.Fatalf("%v %d", err, w.app.Count())
	}
	if x, _ := w.Get(ctx, "kade"); x.Problem != "" {
		t.Fatalf("%q", x.Problem)
	}
}

func TestTurnTestDelete(t *testing.T) {
	ctx, w, s := context.Background(), setUp(t), serve(t)
	if err := w.Test(ctx, "kade", letter("")); !errors.Is(err, ErrNone) {
		t.Fatal(err)
	}
	if err := w.Save(ctx, "kade", s.box()); err != nil {
		t.Fatal(err)
	}
	if err := w.Turn(ctx, "kade", false); err != nil || w.Ready(ctx, "kade") {
		t.Fatal("off", err)
	}
	_ = w.Send(letter("kade"))
	if w.app.Count() != 1 || len(s.mails()) != 0 {
		t.Fatal("sent from a mailbox that is off")
	}
	if err := w.Test(ctx, "kade", letter("")); err != nil || len(s.mails()) != 1 {
		t.Fatalf("test: %v", err)
	}
	s.set("changed")
	problem(t, w.Test(ctx, "kade", letter("")), "password")
	if w.app.Count() != 1 {
		t.Fatal("a test went out from the app's account")
	}
	if err := w.Delete(ctx, "kade"); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Get(ctx, "kade"); !errors.Is(err, ErrNone) {
		t.Fatal(err)
	}
	if err := w.Delete(ctx, "kade"); !errors.Is(err, ErrNone) {
		t.Fatal(err)
	}
}
