package mail

import (
	"bufio"
	"encoding/base64"
	"errors"
	"net"
	"net/textproto"
	"strings"
	"testing"
	"time"
)

// loginSMTP only takes AUTH LOGIN, as Microsoft 365 does, and refuses From
// addresses other than shop@example.com.
func loginSMTP(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				r := textproto.NewReader(bufio.NewReader(c))
				say := func(s string) { _, _ = c.Write([]byte(s + "\r\n")) }
				ask := func(s string) string {
					say("334 " + base64.StdEncoding.EncodeToString([]byte(s)))
					line, _ := r.ReadLine()
					b, _ := base64.StdEncoding.DecodeString(line)
					return string(b)
				}
				say("220 login")
				for {
					line, err := r.ReadLine()
					if err != nil {
						return
					}
					switch {
					case strings.HasPrefix(line, "EHLO"):
						say("250-login")
						say("250 AUTH LOGIN XOAUTH2")
					case line == "AUTH LOGIN":
						if ask("Username:") == "shop" && ask("Password:") == "right" {
							say("235 ok")
						} else {
							say("535 5.7.3 Authentication unsuccessful")
						}
					case strings.HasPrefix(line, "MAIL FROM:<shop@example.com>"), strings.HasPrefix(line, "RCPT TO:<user@"):
						say("250 ok")
					case line == "DATA":
						say("354 go")
						_, _ = r.ReadDotLines()
						say("250 queued")
						return // no goodbye: the message counts all the same
					default:
						say("550 no")
					}
				}
			}()
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

func TestSMTPLoginAuthAndStages(t *testing.T) {
	cfg := SMTPConfig{Host: "127.0.0.1", Port: loginSMTP(t), Username: "shop", Password: "right", Timeout: 2 * time.Second}
	good := func() *Message {
		return NewMessage().From("shop@example.com").To("user@example.com").Subject("Hi").Text("hello")
	}
	if err := NewSMTPDriver(cfg).Send(good()); err != nil {
		t.Fatalf("LOGIN: %v", err)
	}
	wrong := cfg
	wrong.Password = "wrong"
	closed := cfg
	closed.Port = 1
	for name, c := range map[string]struct {
		cfg    SMTPConfig
		msg    *Message
		stage  Stage
		resend bool
	}{
		"password":  {wrong, good(), StageSignIn, true},
		"sender":    {cfg, good().From("other@example.com"), StageSender, true},
		"recipient": {cfg, good().Cc("nobody@example.com"), StageRecipient, false},
		"closed":    {closed, good(), StageConnect, true},
	} {
		err := NewSMTPDriver(c.cfg).Send(c.msg)
		var e *SMTPError
		if !errors.As(err, &e) || e.Stage != c.stage || NotAccepted(err) != c.resend {
			t.Errorf("%s: %v (%+v), not accepted %v", name, err, e, NotAccepted(err))
		}
	}
	if NotAccepted(&SMTPError{StageMessage, errors.New("connection reset")}) {
		t.Error("the server may have a message that was cut off")
	}
	if !NotAccepted(&SMTPError{StageMessage, &textproto.Error{Code: 554, Msg: "SendAsDenied"}}) {
		t.Error("a refused message was not delivered")
	}
}

func TestSMTPPublicOnly(t *testing.T) {
	port, _ := fakeSMTP(t, false)
	for _, host := range []string{"127.0.0.1", "localhost"} {
		err := NewSMTPDriver(SMTPConfig{Host: host, Port: port, PublicOnly: true, Timeout: time.Second}).Check()
		if !errors.Is(err, ErrPrivateServer) {
			t.Errorf("%s: %v", host, err)
		}
	}
	for addr, ok := range map[string]bool{
		"10.0.0.5:25": false, "172.17.0.1:25": false, "192.168.1.1:25": false, "169.254.169.254:25": false, "0.0.0.0:25": false,
		"100.64.0.1:25": false, "[::1]:25": false, "[fd00::1]:25": false, "[::ffff:127.0.0.1]:25": false, "[64:ff9b::7f00:1]:25": false,
		"142.250.4.108:465": true, "[2a00:1450:4003::6d]:465": true,
	} {
		if err := publicOnly("tcp", addr, nil); (err == nil) != ok {
			t.Errorf("%s: %v", addr, err)
		}
	}
}
