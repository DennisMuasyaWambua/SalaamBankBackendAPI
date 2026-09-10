package services

import (
	"testing"
	"time"
)

// The CBK table is a third party's plugin output and can be reshaped without
// notice. These tests pin the behaviour that matters: a row is accepted only
// when it is unambiguously the rate we asked for, and anything else is dropped
// rather than guessed at. extractRates is pure, so none of this needs a
// database.

func rows(values ...[]any) [][]any { return values }

func rateFor(extracted []rateResult, code string) *rateResult {
	for i := range extracted {
		if extracted[i].Currency == code {
			return &extracted[i]
		}
	}
	return nil
}

// rateResult mirrors the fields these tests assert on.
type rateResult struct {
	Currency   string
	RateDate   string
	KESPerUnit float64
}

func extract(t *testing.T, data [][]any) []rateResult {
	t.Helper()
	out := []rateResult{}
	for _, rate := range extractRates(data) {
		out = append(out, rateResult{rate.Currency, rate.RateDate, rate.KESPerUnit})
	}
	return out
}

func TestExtractRatesAcceptsAPublishedRow(t *testing.T) {
	got := extract(t, rows(
		[]any{"10/09/2026", "US DOLLAR", "129.4500"},
		[]any{"10/09/2026", "STG POUND", "175.4700"},
		[]any{"10/09/2026", "EURO", "150.7800"},
	))

	if len(got) != 3 {
		t.Fatalf("expected 3 rates, got %d: %+v", len(got), got)
	}
	usd := rateFor(got, "USD")
	if usd == nil {
		t.Fatal("USD was not extracted")
	}
	if usd.KESPerUnit != 129.45 {
		t.Errorf("USD rate = %v, want 129.45", usd.KESPerUnit)
	}
	// Stored ISO-first regardless of how CBK renders it.
	if usd.RateDate != "2026-09-10" {
		t.Errorf("USD rate date = %q, want 2026-09-10", usd.RateDate)
	}
}

func TestExtractRatesTakesTheNewestRowPerCurrency(t *testing.T) {
	// Rows arrive newest first, so the first match wins and the older row for
	// the same currency is ignored.
	got := extract(t, rows(
		[]any{"10/09/2026", "US DOLLAR", "129.4500"},
		[]any{"09/09/2026", "US DOLLAR", "129.4300"},
		[]any{"08/09/2026", "US DOLLAR", "128.0000"},
	))

	usd := rateFor(got, "USD")
	if usd == nil {
		t.Fatal("USD was not extracted")
	}
	if usd.KESPerUnit != 129.45 || usd.RateDate != "2026-09-10" {
		t.Errorf("got %+v, want the 10/09 row at 129.45", *usd)
	}
}

func TestExtractRatesRejectsAReshapedTable(t *testing.T) {
	// If CBK reorders the columns, the currency label stops appearing where we
	// expect it. Nothing may be accepted: a rate read out of the wrong column
	// is the failure this guard exists to prevent.
	got := extract(t, rows(
		[]any{"US DOLLAR", "10/09/2026", "129.4500"},
		[]any{"129.4500", "10/09/2026", "US DOLLAR"},
	))

	if len(got) != 0 {
		t.Fatalf("expected nothing to be accepted from a reshaped table, got %+v", got)
	}
}

func TestExtractRatesRejectsAnImplausibleValue(t *testing.T) {
	// The classic shape change: the rate column now holds a year, or another
	// currency's much smaller figure.
	for _, value := range []string{"2026", "1.3600", "0", "-129.45", "999999"} {
		got := extract(t, rows([]any{"10/09/2026", "US DOLLAR", value}))
		if len(got) != 0 {
			t.Errorf("value %q was accepted as a USD rate: %+v", value, got)
		}
	}
}

func TestExtractRatesKeepsAPlausibleValue(t *testing.T) {
	// The band must not be so tight that a real move is rejected.
	for _, value := range []string{"60.0000", "129.4500", "162.5000", "480.0000"} {
		got := extract(t, rows([]any{"10/09/2026", "US DOLLAR", value}))
		if len(got) != 1 {
			t.Errorf("plausible value %q was rejected", value)
		}
	}
}

func TestExtractRatesRejectsUnusableDates(t *testing.T) {
	cases := map[string]string{
		"unparseable":       "not-a-date",
		"american order":    "09/31/2026",
		"empty":             "",
		"far in the future": time.Now().AddDate(1, 0, 0).Format(cbkDateLayout),
	}
	for name, date := range cases {
		got := extract(t, rows([]any{date, "US DOLLAR", "129.4500"}))
		if len(got) != 0 {
			t.Errorf("%s date %q was accepted: %+v", name, date, got)
		}
	}
}

func TestExtractRatesRejectsUnparseableRates(t *testing.T) {
	for _, value := range []string{"", "n/a", "--", "129.45.67"} {
		got := extract(t, rows([]any{"10/09/2026", "US DOLLAR", value}))
		if len(got) != 0 {
			t.Errorf("value %q was accepted: %+v", value, got)
		}
	}
}

func TestExtractRatesToleratesFormattingVariation(t *testing.T) {
	// Thousands separators, padding and a JSON number rather than a string are
	// all shapes the source has used or could use.
	cases := []struct {
		name string
		row  []any
		want float64
	}{
		{"plain string", []any{"10/09/2026", "US DOLLAR", "129.4500"}, 129.45},
		{"padded", []any{" 10/09/2026 ", " US DOLLAR ", " 129.4500 "}, 129.45},
		// Separators are stripped before parsing, so this reaches the band check
		// as 1129.45 and is refused there rather than as a parse failure.
		{"thousands separator outside the band", []any{"10/09/2026", "US DOLLAR", "1,129.4500"}, 0},
		{"json number", []any{"10/09/2026", "US DOLLAR", 129.45}, 129.45},
	}
	for _, tc := range cases {
		got := extract(t, rows(tc.row))
		if tc.want == 0 {
			if len(got) != 0 {
				t.Errorf("%s: expected rejection, got %+v", tc.name, got)
			}
			continue
		}
		if len(got) != 1 || got[0].KESPerUnit != tc.want {
			t.Errorf("%s: got %+v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestExtractRatesIgnoresShortRowsAndUntrackedCurrencies(t *testing.T) {
	got := extract(t, rows(
		[]any{"10/09/2026"},                           // truncated
		[]any{"10/09/2026", "SAUDI RIYAL", "34.4600"}, // published but not tracked
		[]any{"10/09/2026", "US DOLLAR", "129.4500"},
	))

	if len(got) != 1 || got[0].Currency != "USD" {
		t.Fatalf("got %+v, want only USD", got)
	}
}

func TestExtractRatesReturnsNothingForAnEmptyTable(t *testing.T) {
	if got := extract(t, rows()); len(got) != 0 {
		t.Fatalf("expected no rates, got %+v", got)
	}
}

func TestCellRendersEveryShapeTheTableCanReturn(t *testing.T) {
	cases := map[any]string{
		"US DOLLAR": "US DOLLAR",
		129.45:      "129.45",
		nil:         "",
	}
	for input, want := range cases {
		if got := cell(input); got != want {
			t.Errorf("cell(%v) = %q, want %q", input, got, want)
		}
	}
}
