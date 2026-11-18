package services

import (
	"strings"
	"testing"
)

// Property is not raised on the order blotter. A building is acquired into
// its own register, let, revalued and billed there — tenants, leases, rent
// invoices and a valuation history an order ticket has nowhere to put — so
// offering it on the capture form would give the desk a second, poorer way
// to record the same asset.

func TestPropertyIsNotCapturedAsAnOrder(t *testing.T) {
	for name := range orderCaptureSpecs {
		if isPropertyAssetClass(name) {
			t.Errorf("the capture form still carries a spec for %q", name)
		}
	}
}

func TestPropertyAssetClassIsRecognisedByItsNames(t *testing.T) {
	for _, name := range []string{
		"Property", "property", " Investment Property ", "Real Estate", "real estate",
	} {
		if !isPropertyAssetClass(name) {
			t.Errorf("%q should read as the property class", name)
		}
	}
	// Every other class the firm deals in must stay raisable.
	for _, name := range []string{
		"Sukuk", fixedDepositAssetClass, "Special Fund", privateCreditAssetClass, "Cash", "Equity",
	} {
		if isPropertyAssetClass(name) {
			t.Errorf("%q should not read as the property class", name)
		}
		if _, known := orderCaptureSpecs[strings.ToLower(name)]; !known && name != "Cash" && name != "Equity" {
			t.Errorf("%q lost its capture spec", name)
		}
	}
}
