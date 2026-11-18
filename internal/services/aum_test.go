package services

// convertCurrency is the one place a figure ever moves between currencies —
// toUSD, every AUM total, and crediting a portfolio's own cash balance all
// go through it — so its arithmetic is pinned here rather than trusted by
// inspection. CBK quotes every currency against the shilling; these rates
// are a plausible day's worth of them, with KES synthesised at 1 the same
// way fx.go adds it to a real rate set.

import "testing"

func exampleRates() map[string]float64 {
	return map[string]float64{
		"KES": 1,
		"USD": 129.50,
		"GBP": 163.20,
		"EUR": 139.80,
	}
}

func TestConvertCurrencySameCurrencyIsANoOp(t *testing.T) {
	rates := exampleRates()
	if got := convertCurrency(1000, "USD", "USD", rates); got != 1000 {
		t.Errorf("USD to USD = %v, want 1000 unchanged", got)
	}
	// Case and surrounding space are the caller's, not the amount's.
	if got := convertCurrency(1000, " usd ", "USD", rates); got != 1000 {
		t.Errorf("case/space-insensitive no-op = %v, want 1000", got)
	}
}

func TestConvertCurrencyCrossesThroughShillings(t *testing.T) {
	rates := exampleRates()
	// 100 USD -> KES: 100 * 129.50 / 1 = 12,950.
	if got := convertCurrency(100, "USD", "KES", rates); got != 12950 {
		t.Errorf("USD to KES = %v, want 12950", got)
	}
	// 12,950 KES -> USD: 12950 * 1 / 129.50 = 100. The round trip must land
	// back where it started, not drift.
	if got := convertCurrency(12950, "KES", "USD", rates); got != 100 {
		t.Errorf("KES to USD = %v, want 100", got)
	}
	// Neither side of a GBP->EUR conversion is the shilling, so this is the
	// case that actually exercises the cross through it: 100 GBP is
	// 100*163.20 shillings, which is 100*163.20/139.80 euros.
	want := 100 * rates["GBP"] / rates["EUR"]
	if got := convertCurrency(100, "GBP", "EUR", rates); got != want {
		t.Errorf("GBP to EUR = %v, want %v", got, want)
	}
}

func TestToUSDIsConvertCurrencyFixedToTheBase(t *testing.T) {
	rates := exampleRates()
	for _, currency := range []string{"KES", "USD", "GBP", "EUR"} {
		if got, want := toUSD(500, currency, rates), convertCurrency(500, currency, baseCurrency, rates); got != want {
			t.Errorf("toUSD(%s) = %v, want %v (convertCurrency to the base)", currency, got, want)
		}
	}
}

func TestConvertCurrencyCarriesThroughUnconvertedWhenARateIsMissing(t *testing.T) {
	rates := map[string]float64{"USD": 129.50} // no GBP on file
	if got := convertCurrency(100, "GBP", "USD", rates); got != 100 {
		t.Errorf("missing source rate: got %v, want the amount unconverted (100)", got)
	}
	if got := convertCurrency(100, "USD", "GBP", rates); got != 100 {
		t.Errorf("missing target rate: got %v, want the amount unconverted (100)", got)
	}
}

func TestConvertCurrencyBlankCurrencyIsANoOp(t *testing.T) {
	rates := exampleRates()
	if got := convertCurrency(100, "", "USD", rates); got != 100 {
		t.Errorf("blank currency = %v, want 100 unchanged", got)
	}
}
