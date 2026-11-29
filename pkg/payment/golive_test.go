package payment_test

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/golaravel/golaravel/pkg/payment"
)

func item(cl *payment.Checklist, key string) payment.CheckItem {
	for _, it := range cl.Items {
		if it.Key == key {
			return it
		}
	}
	return payment.CheckItem{}
}

func TestGoLiveChecklist(t *testing.T) {
	ctx := context.Background()
	m, _ := keyManager(t, payment.NewMemoryStore(), payment.Options{BaseURL: "https://shop.example.com"})
	if err := m.SaveGateway(ctx, &payment.GatewayConfig{ID: "fake", Driver: "fake", Enabled: true,
		Settings: map[string]string{"api_key": "tk_1", "account": "sb"}}); err != nil {
		t.Fatal(err)
	}
	cl, err := m.ReadyForLive(ctx, "fake")
	if err != nil || cl.Ready {
		t.Fatalf("a fresh gateway is ready: %v %+v", err, cl)
	}
	for _, k := range []string{payment.CheckLiveKeys, payment.CheckWebhook, payment.CheckSandboxPayment, payment.CheckSandboxRefund} {
		if item(cl, k).Done {
			t.Fatalf("%s done on a fresh gateway", k)
		}
	}
	if it := item(cl, payment.CheckLiveConnection); it.Done || !strings.Contains(it.Detail, "live keys first") {
		t.Fatalf("connection before keys: %+v", it)
	}
	if !item(cl, payment.CheckHTTPS).Done {
		t.Fatal("https base URL")
	}
	// switching now is refused, with what is missing
	err = m.SaveGateway(ctx, &payment.GatewayConfig{ID: "fake", Driver: "fake", Enabled: true, Mode: payment.ModeLive,
		ModeSettings: map[payment.Mode]map[string]string{payment.ModeLive: {"api_key": "lk_1", "account": "live"}}})
	if !errors.Is(err, payment.ErrNotReadyForLive) || !strings.Contains(err.Error(), "sandbox payment") {
		t.Fatalf("switch before the checklist: %v", err)
	}
	if g, _ := m.GatewayConfig(ctx, "fake"); g.Mode != payment.ModeTest || len(g.ModeSettings[payment.ModeLive]) != 0 {
		t.Fatalf("a refused switch changed the gateway: %+v", g)
	}

	// do the steps: live keys, a webhook, a payment and a refund in the sandbox
	if err := m.SaveGateway(ctx, &payment.GatewayConfig{ID: "fake", Driver: "fake", Enabled: true,
		ModeSettings: map[payment.Mode]map[string]string{payment.ModeLive: {"api_key": "lk_1", "account": "live"}}}); err != nil {
		t.Fatal(err)
	}
	cl, _ = m.ReadyForLive(ctx, "fake")
	if it := item(cl, payment.CheckLiveConnection); !it.Done || it.Required {
		t.Fatalf("a driver without a connection test is not blocking: %+v", it)
	}
	if !item(cl, payment.CheckLiveKeys).Done {
		t.Fatalf("live keys: %+v", item(cl, payment.CheckLiveKeys))
	}
	if _, err := m.HandleWebhook(ctx, "fake", httptest.NewRequest("POST", "/", nil), []byte("ok")); err != nil {
		t.Fatal(err)
	}
	p, _ := m.Checkout(ctx, "fake", payment.CheckoutRequest{Reference: "S1", Amount: 1000, Currency: "USD"})
	if _, err := m.HandleWebhook(ctx, "fake", httptest.NewRequest("POST", "/", nil), []byte("paid:"+p.GatewayRef)); err != nil {
		t.Fatal(err)
	}
	cl, _ = m.ReadyForLive(ctx, "fake")
	if !item(cl, payment.CheckWebhook).Done || !item(cl, payment.CheckSandboxPayment).Done || item(cl, payment.CheckSandboxRefund).Done || cl.Ready {
		t.Fatalf("after paying: %+v", cl)
	}
	if _, err := m.Refund(ctx, p.ID, 300, "checklist"); err != nil {
		t.Fatal(err)
	}
	cl, _ = m.ReadyForLive(ctx, "fake")
	if !cl.Ready {
		t.Fatalf("still missing %v", cl.Missing())
	}
	// an edit made meanwhile keeps what the manager recorded
	if err := m.SaveGateway(ctx, &payment.GatewayConfig{ID: "fake", Driver: "fake", Enabled: true, Name: "Renamed"}); err != nil {
		t.Fatal(err)
	}
	if err := m.SaveGateway(ctx, &payment.GatewayConfig{ID: "fake", Driver: "fake", Enabled: true, Mode: payment.ModeLive}); err != nil {
		t.Fatalf("switch after the checklist: %v", err)
	}
	if g, _ := m.GatewayConfig(ctx, "fake"); g.Mode != payment.ModeLive || g.Settings["account"] != "live" {
		t.Fatalf("live gateway %+v", g)
	}
}

func TestGoLiveOverrides(t *testing.T) {
	ctx := context.Background()
	m, _ := keyManager(t, payment.NewMemoryStore(), payment.Options{BaseURL: "http://localhost:8080"})
	var got []payment.CheckOverride
	m.Events().Listen(payment.EventCheckOverridden, func(p any) error {
		got = append(got, p.(payment.CheckOverride))
		return nil
	})
	_ = m.SaveGateway(ctx, &payment.GatewayConfig{ID: "fake", Driver: "fake",
		Settings: map[string]string{"api_key": "tk_1", "account": "sb"}})
	cl, _ := m.ReadyForLive(ctx, "fake")
	if https := item(cl, payment.CheckHTTPS); https.Done || !strings.Contains(https.Detail, "http://localhost:8080") {
		t.Fatalf("http base URL: %+v", https)
	}
	if err := m.OverrideCheck(ctx, "fake", payment.CheckHTTPS, "", "behind a proxy"); err == nil {
		t.Fatal("override without who")
	}
	if err := m.OverrideCheck(ctx, "fake", payment.CheckLiveKeys, "ops@example.com", "trust me"); err == nil {
		t.Fatal("live keys cannot be skipped")
	}
	if err := m.OverrideCheck(ctx, "fake", payment.CheckHTTPS, "ops@example.com", "TLS ends at the load balancer"); err != nil {
		t.Fatal(err)
	}
	cl, _ = m.ReadyForLive(ctx, "fake")
	if it := item(cl, payment.CheckHTTPS); !it.Done || it.Override == nil || it.Override.By != "ops@example.com" {
		t.Fatalf("overridden item %+v", it)
	}
	if len(got) != 1 || got[0].Reason != "TLS ends at the load balancer" {
		t.Fatalf("override events %+v", got)
	}
	if err := m.ClearOverride(ctx, "fake", payment.CheckHTTPS); err != nil {
		t.Fatal(err)
	}
	if cl, _ = m.ReadyForLive(ctx, "fake"); item(cl, payment.CheckHTTPS).Done {
		t.Fatal("override not cleared")
	}
}
