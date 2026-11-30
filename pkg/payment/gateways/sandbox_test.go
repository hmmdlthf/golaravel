package gateways_test

import (
	"testing"

	"github.com/golaravel/golaravel/pkg/payment"
	"github.com/golaravel/golaravel/pkg/payment/gateways"
)

// Every built-in driver tells developers how to test it.
func TestDriversDescribeTheirSandbox(t *testing.T) {
	for _, d := range append(gateways.Defaults(), payment.TestDriver()) {
		if d.Sandbox == nil || len(d.Sandbox.Notes) == 0 {
			t.Errorf("%s has no sandbox notes", d.Name)
			continue
		}
		if d.Name != "test" && !d.Features.NoWebhooks && d.Sandbox.Webhooks == "" {
			t.Errorf("%s does not say how to receive webhooks while testing", d.Name)
		}
	}
}
