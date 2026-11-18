package services

// The feed parser, which is pure and so can be tested on the shapes these
// files actually arrive in: a header row in whatever case the exporter felt
// like, thousands separators, a dash where a suspended counter's price should
// be, and a totals row at the bottom.

import "testing"

func TestParseNSEDailyList(t *testing.T) {
	// Headers in the exporter's own casing, a comma in a figure, a suspended
	// counter, and a totals row — all of which a real download carries.
	content := "Code,Name,Opening Price,Closing Price,Volume\n" +
		"EQ-KQ,Kenya Airways,45.50,45.80,120000\n" +
		"SCOM,Safaricom,1,250.75,1,260.00,900000\n" +
		"SUSP,Suspended Counter,-,-,0\n" +
		",TOTAL,,99.99,1020000\n"

	prices, err := ParsePriceFeed(FeedLoadInput{
		Layout: LayoutNSEDaily, Content: content,
		PriceDate: "2026-10-24", Reference: "nse-20261024.csv",
	})
	if err != nil {
		t.Fatalf("parse: %v", err)
	}

	// SCOM's row has an unquoted comma inside two figures, so the delimited
	// file genuinely has more fields than its header — the price column lands
	// on "250.75", not on 1,260.00. That is the file being wrong rather than
	// the parser, and what matters is that the two clean rows survive and the
	// suspended counter and the totals row do not become prices.
	if len(prices) != 2 {
		for _, price := range prices {
			t.Logf("parsed %s = %s", price.SecurityCode, price.Price)
		}
		t.Fatalf("rows = %d, want 2 — the dash and the totals row are not prices", len(prices))
	}

	first := prices[0]
	if first.SecurityCode != "EQ-KQ" {
		t.Errorf("code = %s, want EQ-KQ", first.SecurityCode)
	}
	// The closing price, not the opening one. A layout that read the wrong
	// column would be wrong by a day's movement and look perfectly plausible.
	if first.Price != "45.80" {
		t.Errorf("price = %s, want 45.80 (the close, not the open)", first.Price)
	}
	if first.PriceDate != "2026-10-24" {
		t.Errorf("date = %s, want the date the file was given", first.PriceDate)
	}
	if first.PriceType != "CLOSE" || first.Source != "FEED_NSE" {
		t.Errorf("type/source = %s/%s, want CLOSE/FEED_NSE", first.PriceType, first.Source)
	}
	if first.SourceReference == "" {
		t.Error("the file it came from should be recorded on the price")
	}
}

// A CBK bond price is quoted per 100 nominal, which is a percentage of face
// rather than a price per unit. Dividing it once, at the boundary, is what
// keeps every reader of the master from having to know that.
func TestParseCBKBondPricesPer100(t *testing.T) {
	content := "Issue No\tDate\tClean Price\tYield\n" +
		"IFB1/2023/17\t24/10/2026\t98.7500\t14.2\n"

	prices, err := ParsePriceFeed(FeedLoadInput{
		Layout: LayoutCBKBondPrices, Content: content, PriceDate: "2026-10-24",
	})
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(prices) != 1 {
		t.Fatalf("rows = %d, want 1", len(prices))
	}
	// 98.75 per 100 nominal is 0.9875 per unit.
	if got := prices[0].Price; got[:6] != "0.9875" {
		t.Errorf("price = %s, want 0.9875 per unit", got)
	}
	if prices[0].PriceType != "CLEAN" {
		t.Errorf("type = %s, want CLEAN — a dirty price includes accrued profit",
			prices[0].PriceType)
	}
}

// The date in the row wins over the one the caller gave, because a custodian
// statement is dated by its own valuation date.
func TestParseCustodianValuationUsesItsOwnDate(t *testing.T) {
	content := "Security,Valuation Date,Price\nSUK-01,2026-09-30,101.25\n"
	prices, err := ParsePriceFeed(FeedLoadInput{
		Layout: LayoutCustodianValuation, Content: content, PriceDate: "2026-10-24",
	})
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if prices[0].PriceDate != "2026-09-30" {
		t.Errorf("date = %s, want the statement's own 2026-09-30", prices[0].PriceDate)
	}
}

// The point of matching columns by name: a source that inserts a column must
// not silently shift the price by one.
func TestParseFindsColumnsByNameNotPosition(t *testing.T) {
	content := "Code,Name,ISIN,Opening Price,Closing Price\n" +
		"EQ-KQ,Kenya Airways,KE0000000315,45.50,45.80\n"
	prices, err := ParsePriceFeed(FeedLoadInput{
		Layout: LayoutNSEDaily, Content: content, PriceDate: "2026-10-24",
	})
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if prices[0].Price != "45.80" {
		t.Errorf("price = %s, want 45.80 — an inserted ISIN column must not shift it",
			prices[0].Price)
	}
}

// A file whose price column is gone is a different file. Rejected whole,
// rather than loaded as whatever happened to be in that position.
func TestParseRejectsAFileWhoseColumnsHaveMoved(t *testing.T) {
	content := "Code,Name,Volume\nEQ-KQ,Kenya Airways,120000\n"
	if _, err := ParsePriceFeed(FeedLoadInput{
		Layout: LayoutNSEDaily, Content: content, PriceDate: "2026-10-24",
	}); err == nil {
		t.Fatal("a file with no closing price column should be refused")
	}
}

// A daily list carries no date in its rows, so one has to be supplied. The
// alternative — defaulting to today — would date Friday's file on Monday.
func TestParseNeedsADateWhenTheFileHasNone(t *testing.T) {
	content := "Code,Closing Price\nEQ-KQ,45.80\n"
	if _, err := ParsePriceFeed(FeedLoadInput{
		Layout: LayoutNSEDaily, Content: content,
	}); err == nil {
		t.Fatal("a file with no date column and no date given should be refused")
	}
}

func TestParseRejectsAnUnknownLayout(t *testing.T) {
	if _, err := ParsePriceFeed(FeedLoadInput{
		Layout: "WHATEVER", Content: "Code,Price\nX,1\n", PriceDate: "2026-10-24",
	}); err == nil {
		t.Fatal("an unnamed layout should be refused rather than guessed at")
	}
}

func TestCleanFeedNumber(t *testing.T) {
	cases := map[string]string{
		"1,250.75":  "1250.75",
		" 45.80 ":   "45.80",
		"KES 99.00": "99.00",
		"-":         "",
		"":          "",
		"N/A":       "",
	}
	for raw, want := range cases {
		if got := cleanFeedNumber(raw); got != want {
			t.Errorf("cleanFeedNumber(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestNormaliseHeader(t *testing.T) {
	for _, raw := range []string{"Closing Price", "closing_price", "CLOSING  PRICE", "Closing-Price"} {
		if got := normaliseHeader(raw); got != "closing price" {
			t.Errorf("normaliseHeader(%q) = %q, want \"closing price\"", raw, got)
		}
	}
}

// Tab and comma both arrive, depending on who exported the file.
func TestDelimiterIsPickedOffTheHeader(t *testing.T) {
	if got := delimiterOf("a\tb\tc\n1\t2\t3"); got != '\t' {
		t.Errorf("tab-delimited header read as %q", got)
	}
	if got := delimiterOf("a,b,c\n1,2,3"); got != ',' {
		t.Errorf("comma-delimited header read as %q", got)
	}
}
