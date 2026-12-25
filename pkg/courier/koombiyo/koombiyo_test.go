package koombiyo_test

import (
	"bytes"
	"context"
	"errors"
	"testing"

	"github.com/hmmdlthf/golaravel/pkg/courier"
	"github.com/hmmdlthf/golaravel/pkg/courier/couriertest"
	"github.com/hmmdlthf/golaravel/pkg/courier/koombiyo"
)

var account = courier.Settings{"api_key": couriertest.KoombiyoKey, "password": couriertest.KoombiyoPassword}

func parcel(t *testing.T, k courier.Courier) courier.Parcel {
	t.Helper()
	place, ok := courier.Guess(k.Places(), "45 Temple Road, Kohuwala")
	if !ok {
		t.Fatal("no place")
	}
	return courier.Parcel{Number: "1001", Reference: "SO-1", Name: "Nimal Silva", Phone: "+94 71 234 5678",
		Address: "45 Temple Road, Kohuwala", Place: place, Contents: "Clothes", Collect: 250050, Value: 250050}
}

func TestParcel(t *testing.T) {
	srv := couriertest.NewKoombiyo(2)
	defer srv.Close()
	k := koombiyo.New(koombiyo.Options{BaseURL: srv.URL})
	ctx := context.Background()

	var said courier.Error
	if err := k.Check(ctx, courier.Settings{"api_key": "x", "password": "y"}); !errors.As(err, &said) || said != "Koombiyo: Invalid api key or password" {
		t.Fatalf("wrong key: %v", err)
	}
	if err := k.Check(ctx, account); err != nil {
		t.Fatal(err)
	}
	free, err := k.Numbers(ctx, account)
	if err != nil || len(free) != 2 {
		t.Fatalf("numbers: %v %v", free, err)
	}
	number, err := k.Book(ctx, account, parcel(t, k))
	if err != nil || number != "1001" {
		t.Fatalf("book: %q %v", number, err)
	}
	for name, want := range map[string]string{"cod_amount": "2500.50", "customer_phone": "0712345678", "customer_district_id": "5",
		"customer_city_id": "45", "order_number": "SO-1"} {
		if got := srv.Order("1001")[name]; got != want {
			t.Errorf("%s = %v, want %s", name, got, want)
		}
	}
	if _, err := k.Book(ctx, account, parcel(t, k)); !errors.As(err, &said) {
		t.Fatalf("a waybill used twice: %v", err)
	}

	srv.Expire() // signs in again by itself
	got, err := k.Track(ctx, account, "1001")
	if err != nil || got.State != courier.Booked || got.Collect != 250050 {
		t.Fatalf("track: %+v %v", got, err)
	}
	if _, err := k.Track(ctx, account, "999"); !errors.Is(err, courier.ErrNotFound) {
		t.Fatalf("unknown number: %v", err)
	}
	srv.Set("1001", "6", "Delivered", "350.00", "")
	if got, _ = k.Track(ctx, account, "1001"); got.State != courier.Delivered || got.Charge != 35000 {
		t.Fatalf("delivered: %+v", got)
	}
	if err := k.Cancel(ctx, account, "1001"); !errors.As(err, &said) {
		t.Fatalf("cancelled a delivered parcel: %v", err)
	}
	pdf, err := k.Labels(ctx, account, []string{"1001"})
	if err != nil || !bytes.HasPrefix(pdf, []byte("%PDF")) {
		t.Fatalf("labels: %v", err)
	}
	if msg, err := k.RequestPickup(ctx, account, courier.Pickup{Vehicle: "Bike", Parcels: 3}); err != nil || msg == "" {
		t.Fatalf("pickup: %q %v", msg, err)
	}
}

func TestNoAnswer(t *testing.T) {
	srv := couriertest.NewKoombiyo(2)
	defer srv.Close()
	k := koombiyo.New(koombiyo.Options{BaseURL: srv.URL})
	srv.DropAnswer("add_order")
	if _, err := k.Book(context.Background(), account, parcel(t, k)); !errors.Is(err, courier.ErrUnsure) {
		t.Fatalf("a lost answer: %v", err)
	}
	if srv.Order("1001") == nil {
		t.Fatal("the stand-in should have booked it")
	}
}

func TestStates(t *testing.T) {
	srv := couriertest.NewKoombiyo(1)
	defer srv.Close()
	k := koombiyo.New(koombiyo.Options{BaseURL: srv.URL})
	if _, err := k.Book(context.Background(), account, parcel(t, k)); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		id, label string
		want      courier.State
	}{
		{"1", "Processing", courier.Booked},
		{"2", "Collected by Koombiyo", courier.Moving},
		{"5", "Out for Delivery", courier.Moving},
		{"5", "Delivered", courier.Delivered}, // Koombiyo's own webhook example has this id
		{"6", "", courier.Delivered},
		{"6", "Rescheduled", courier.Moving},
		{"9", "Pending Return", courier.Returning},
		{"15", "Client Received ", courier.Returned},
		{"77", "Something new", courier.Moving},
	} {
		srv.Set("1001", c.id, c.label, "", "")
		if got, err := k.Track(context.Background(), account, "1001"); err != nil || got.State != c.want {
			t.Errorf("%s %q: %+v %v, want %s", c.id, c.label, got, err, c.want)
		}
	}
}

func TestPhone(t *testing.T) {
	for in, want := range map[string]string{"0712345678": "0712345678", "+94 71 234 5678": "0712345678", "0094712345678": "0712345678",
		"712345678": "0712345678", "12345": "", "+966 50 123 4567": ""} {
		got, ok := koombiyo.Phone(in)
		if ok != (want != "") || ok && got != want {
			t.Errorf("%s: %s %v", in, got, ok)
		}
	}
}
