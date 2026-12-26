package leads

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestArrive(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)
	s, err := New(Options{Store: &MemoryStore{}, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	l, isNew, err := s.Arrive(ctx, "a", Lead{Name: "Lanka Hardware", Phone: "077 123 4567", Campaign: "c1"}, "Please call")
	if err != nil || !isNew || l.NextAt != "2026-12-26" || l.Log[0].What != "Got in touch" || l.Log[0].Text != "Please call" {
		t.Fatalf("first: %+v %v %v", l, isNew, err)
	}
	if _, err = s.Update(ctx, "a", l.ID, "Nimal", func(l *Lead) error { l.Stage, l.Reason = StageLost, "too early"; return nil }); err != nil {
		t.Fatal(err)
	}
	again, isNew, err := s.Arrive(ctx, "a", Lead{Name: "Someone else", Phone: "+94771234567", Email: "x@example.com", Campaign: "c2"}, "Now I have time")
	if err != nil || isNew || again.ID != l.ID || again.Name != "Lanka Hardware" || again.Stage != StageNew || again.Email != "x@example.com" || again.Campaign != "c1" || again.NextAt != "2026-12-26" {
		t.Fatalf("again: %+v %v %v", again, isNew, err)
	}
	other, isNew, err := s.Arrive(ctx, "a", Lead{Name: "Lanka Hardware", Kind: "reseller", Phone: "0771234567"}, "")
	if err != nil || !isNew || other.ID == l.ID {
		t.Fatalf("another list: %+v %v %v", other, isNew, err)
	}
}

func TestMailing(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 12, 26, 9, 0, 0, 0, time.UTC)
	s, err := New(Options{Store: &MemoryStore{}, Now: func() time.Time { return now }})
	if err != nil {
		t.Fatal(err)
	}
	add := func(l Lead) *Lead {
		t.Helper()
		x, err := s.Add(ctx, "a", l, "Nimal")
		if err != nil {
			t.Fatal(err)
		}
		return x
	}
	one := add(Lead{Name: "One", Email: "one@example.com"})
	twin := add(Lead{Name: "One again", Email: "ONE@example.com"})
	two := add(Lead{Name: "Two", Email: "two@example.com"})
	three := add(Lead{Name: "Three", Email: "three@example.com"})
	bad := add(Lead{Name: "Bad", Email: "bad@example.com"})
	phone := add(Lead{Name: "Phone", Phone: "0771234567"})
	lost := add(Lead{Name: "Lost", Email: "lost@example.com", Stage: StageLost})
	nothing := add(Lead{Name: "Nothing"})

	m, err := s.Mail(ctx, "a", Mailing{Subject: "Hello", Text: "Hi", By: "Nimal"}, []*Lead{one, twin, two, three, bad, phone, lost, nothing}, 10*time.Minute)
	if err != nil || len(m.To) != 5 {
		t.Fatalf("mail: %+v %v", m, err)
	}
	var got []string
	send := func(_ context.Context, m *Mailing, l *Lead) error {
		if l.ID == bad.ID {
			return errors.New("refused")
		}
		got = append(got, l.Email)
		return nil
	}
	if n, err := s.Deliver(ctx, "a", 10, send); n != 0 || err != nil {
		t.Fatalf("too early: %d %v", n, err)
	}
	// taken back, and a lead who said no, before it goes out
	if err := s.Withhold(ctx, "a", m.ID, two.ID); err != nil {
		t.Fatal(err)
	}
	now = now.Add(11 * time.Minute)
	if n, err := s.Deliver(ctx, "a", 1, send); n != 1 || err != nil || got[0] != "one@example.com" {
		t.Fatalf("a day's limit: %d %v %v", n, got, err)
	}
	if n, _ := s.Deliver(ctx, "a", 1, send); n != 0 {
		t.Fatalf("over the limit: %d", n)
	}
	if err := s.StopMail(ctx, "a", three.ID); err != nil {
		t.Fatal(err)
	}
	now = now.Add(24 * time.Hour)
	if n, err := s.Deliver(ctx, "a", 10, send); n != 0 || err == nil {
		t.Fatalf("the rest: %d %v", n, err)
	}
	if err := s.Handed(ctx, "a", m.ID, phone.ID, "Nimal"); err != nil {
		t.Fatal(err)
	}
	if err := s.Handed(ctx, "a", m.ID, phone.ID, "Nimal"); err != nil {
		t.Fatal(err)
	}
	m, err = s.Mailing(ctx, "a", m.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{one.ID: Sent, two.ID: NotWanted, three.ID: NotWanted, bad.ID: Failed, phone.ID: Sent}
	for _, a := range m.To {
		if a.State != want[a.LeadID] {
			t.Errorf("%s is %s, want %s", a.LeadID, a.State, want[a.LeadID])
		}
	}
	l, _ := s.Lead(ctx, "a", phone.ID)
	if len(l.Log) != 2 || l.Log[0].What != "Message" || l.Log[0].Text != "Hello" || l.Log[0].By != "Nimal" {
		t.Errorf("log: %+v", l.Log)
	}
	last, err := s.Mail(ctx, "a", Mailing{Subject: "Again", Text: "Dear {customer}"}, []*Lead{one, phone}, 0)
	if err != nil || last.TextFor(one) != "Dear One" {
		t.Fatalf("again: %+v %v", last, err)
	}
	if err := s.Stop(ctx, "a", last.ID); err != nil {
		t.Fatal(err)
	}
	if n, err := s.Deliver(ctx, "a", 10, send); n != 0 || err != nil {
		t.Errorf("stopped, but sent: %d %v", n, err)
	}
	// what is sent by hand is no email, and leaves the day's number alone
	if last, err = s.Mail(ctx, "a", Mailing{Subject: "More", Text: "Hi"}, []*Lead{one, phone}, 0); err != nil {
		t.Fatal(err)
	}
	if err := s.Handed(ctx, "a", last.ID, phone.ID, "Nimal"); err != nil {
		t.Fatal(err)
	}
	if n, err := s.Deliver(ctx, "a", 1, send); n != 1 || err != nil {
		t.Errorf("one by hand and one email: %d %v", n, err)
	}
	// nobody else sees it
	if _, err := s.Mailing(ctx, "b", m.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("another owner: %v", err)
	}
	// who said no gets nothing any more
	three, _ = s.Lead(ctx, "a", three.ID)
	if _, err := s.Mail(ctx, "a", Mailing{Subject: "Hello", Text: "Hi"}, []*Lead{three}, 0); err == nil {
		t.Error("a message to someone who said no")
	}
}
