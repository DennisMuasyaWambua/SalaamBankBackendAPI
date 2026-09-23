package services

import (
	"testing"

	"fundmanagementbackend/internal/models"
)

// The holdings report is the fund's public face — the TAUF extract's shape,
// down to the region and class subtotals and the "% Mkt Val" column. The
// grouping and the arithmetic are separated from the query, so they are
// checked here against a handful of holdings rather than a database.

var (
	cashClass  = &models.AssetClass{ID: "cls-cash", Code: "CA", Name: "Cash and near cash", SortOrder: 1}
	depoClass  = &models.AssetClass{ID: "cls-fd", Code: "FD", Name: "Fixed deposits", SortOrder: 2}
	sukukClass = &models.AssetClass{ID: "cls-sk", Code: "SK", Name: "Sukuk", SortOrder: 3}
)

func holding(code, region string, class *models.AssetClass, market, book, accrued, rate float64) models.FundHolding {
	return models.FundHolding{
		SecurityCode: code, SecurityName: code, Region: region,
		AssetClassID: class.ID, AssetClass: class,
		MarketValue: market, BookValue: book, AccruedProfit: accrued,
		Currency: "KES", ExchangeRate: rate,
	}
}

func testFund() *models.Fund {
	return &models.Fund{ID: "fund-1", Code: "TAUF", Name: "Taifa Umbrella Fund", BaseCurrency: "KES"}
}

func TestBuildHoldingsReportSubtotalsByRegionAndClass(t *testing.T) {
	valuation := models.FundValuation{
		ID: "val-1", ValuationDate: "2026-06-30", Status: "FINAL",
		UnsettledCreationsLiquidations: 1_000_000,
	}
	holdings := []models.FundHolding{
		holding("CBK-CALL", models.RegionDomestic, cashClass, 100_000, 100_000, 0, 1),
		holding("FDGA215B", models.RegionDomestic, depoClass, 300_000, 300_000, 5_000, 1),
		holding("FDKCB118", models.RegionDomestic, depoClass, 100_000, 95_000, 1_000, 1),
		holding("SUKUK-A", models.RegionGlobal, sukukClass, 1_000, 900, 10, 130),
	}

	report := buildHoldingsReport(testFund(), valuation, holdings)

	if len(report.Regions) != 2 {
		t.Fatalf("regions: got %d, want 2", len(report.Regions))
	}
	domestic, global := report.Regions[0], report.Regions[1]
	if domestic.Region != models.RegionDomestic || global.Region != models.RegionGlobal {
		t.Fatalf("domestic should print before global: %s then %s", domestic.Region, global.Region)
	}
	if domestic.MarketValue != 500_000 {
		t.Fatalf("domestic subtotal: got %v, want 500000", domestic.MarketValue)
	}
	// A global holding is carried at the fund's base currency.
	if global.MarketValue != 130_000 {
		t.Fatalf("global subtotal should be converted: got %v, want 130000", global.MarketValue)
	}

	if len(domestic.Classes) != 2 {
		t.Fatalf("domestic classes: got %d, want 2", len(domestic.Classes))
	}
	if domestic.Classes[0].AssetClassCode != "CA" || domestic.Classes[1].AssetClassCode != "FD" {
		t.Fatalf("classes should follow their sort order: %s then %s",
			domestic.Classes[0].AssetClassCode, domestic.Classes[1].AssetClassCode)
	}
	deposits := domestic.Classes[1]
	if deposits.MarketValue != 400_000 || deposits.BookValue != 395_000 || deposits.AccruedProfit != 6_000 {
		t.Fatalf("fixed deposit subtotals wrong: %+v", deposits)
	}

	if report.TotalMarketValue != 630_000 {
		t.Fatalf("total market value: got %v, want 630000", report.TotalMarketValue)
	}
	if report.TotalAccruedProfit != 7_300 {
		t.Fatalf("accrued profit should convert too: got %v, want 7300", report.TotalAccruedProfit)
	}
	// Total assets carry the unsettled creations and liquidations.
	if report.TotalAssets != 1_630_000 {
		t.Fatalf("total assets: got %v, want 1630000", report.TotalAssets)
	}
}

func TestBuildHoldingsReportPercentages(t *testing.T) {
	valuation := models.FundValuation{ID: "val-2", ValuationDate: "2026-06-30", Status: "FINAL"}
	holdings := []models.FundHolding{
		holding("CBK-CALL", models.RegionDomestic, cashClass, 250_000, 250_000, 0, 1),
		holding("FDGA215B", models.RegionDomestic, depoClass, 500_000, 500_000, 0, 1),
		holding("FDKCB118", models.RegionDomestic, depoClass, 250_000, 250_000, 0, 1),
	}

	report := buildHoldingsReport(testFund(), valuation, holdings)
	deposits := report.Regions[0].Classes[1]

	// "% Mkt Val" is a share of the whole fund.
	if deposits.Holdings[0].PctOfMarketValue != 50 {
		t.Fatalf("share of the fund: got %v%%, want 50%%", deposits.Holdings[0].PctOfMarketValue)
	}
	// "% by class" is a share of that class, and the class adds to 100.
	withinClass := deposits.Holdings[0].PctByClass + deposits.Holdings[1].PctByClass
	if withinClass != 100 {
		t.Fatalf("shares within the class should add to 100: got %v", withinClass)
	}
	if deposits.PctOfTotal != 75 {
		t.Fatalf("class share of the fund: got %v%%, want 75%%", deposits.PctOfTotal)
	}
	if report.Regions[0].PctOfTotal != 100 {
		t.Fatalf("a single region holds the whole fund: got %v%%", report.Regions[0].PctOfTotal)
	}
}

// An empty valuation is a legitimate state — a draft with nothing keyed yet —
// and must not divide by zero.
func TestBuildHoldingsReportHandlesAnEmptyValuation(t *testing.T) {
	valuation := models.FundValuation{ID: "val-3", ValuationDate: "2026-06-30", Status: "DRAFT",
		Warnings: "Cash is 2.00%, below the 5.00% minimum"}

	report := buildHoldingsReport(testFund(), valuation, nil)

	if len(report.Regions) != 0 {
		t.Fatalf("no holdings means no region blocks: %+v", report.Regions)
	}
	if report.TotalMarketValue != 0 || report.TotalAssets != 0 {
		t.Fatalf("totals should be nil: %v / %v", report.TotalMarketValue, report.TotalAssets)
	}
	if len(report.Warnings) != 1 {
		t.Fatalf("the valuation's warnings should carry onto the report: %v", report.Warnings)
	}
}

// The profit rate and the accrued profit are what a Shariah-compliant holding
// earns; they ride through the report untouched, under those names.
func TestBuildHoldingsReportCarriesTheProfitRate(t *testing.T) {
	valuation := models.FundValuation{ID: "val-4", ValuationDate: "2026-06-30", Status: "FINAL"}
	deposit := holding("FDGA215B", models.RegionDomestic, depoClass, 300_000, 300_000, 8_377, 1)
	deposit.ProfitRatePct = 7.25
	maturity := "2026-12-31"
	deposit.MaturityDate = &maturity

	report := buildHoldingsReport(testFund(), valuation, []models.FundHolding{deposit})
	row := report.Regions[0].Classes[0].Holdings[0]

	if row.ProfitRatePct != 7.25 || row.AccruedProfit != 8_377 {
		t.Fatalf("profit rate and accrued profit should survive: %v%% / %v", row.ProfitRatePct, row.AccruedProfit)
	}
	if row.MaturityDate == nil || *row.MaturityDate != "2026-12-31" {
		t.Fatalf("maturity date should be trimmed to a plain date: %v", row.MaturityDate)
	}
	if row.AssetClassName != "Fixed deposits" {
		t.Fatalf("the class name should be on the row: %q", row.AssetClassName)
	}
}

func TestClassSortKeyOrdersByTheClassOrder(t *testing.T) {
	if classSortKey(holding("A", models.RegionDomestic, cashClass, 0, 0, 0, 1)) >=
		classSortKey(holding("B", models.RegionDomestic, depoClass, 0, 0, 0, 1)) {
		t.Fatal("cash sorts before fixed deposits")
	}
	// A holding whose class was not loaded still sorts deterministically.
	orphan := models.FundHolding{AssetClassID: "cls-zz"}
	if classSortKey(orphan) != "cls-zz" {
		t.Fatalf("got %q, want the class id as the fallback key", classSortKey(orphan))
	}
}

// A custodian extract can spell a date several ways; anything unrecognised is
// left alone for the row's own validation to refuse.
func TestNormaliseImportedDate(t *testing.T) {
	cases := map[string]string{
		"2026-12-31":       "2026-12-31",
		"31/12/2026":       "2026-12-31",
		"31-12-2026":       "2026-12-31",
		"31 December 2026": "2026-12-31",
		"31 Dec 2026":      "2026-12-31",
		"  2026-12-31  ":   "2026-12-31",
		"":                 "",
		"next Tuesday":     "next Tuesday",
	}
	for value, want := range cases {
		if got := normaliseImportedDate(value); got != want {
			t.Fatalf("normaliseImportedDate(%q): got %q, want %q", value, got, want)
		}
	}
}

// The money columns a custodian statement leaves to arithmetic. An operator
// keys the nominal and the price; these follow. How the price applies depends
// on how the instrument is quoted, which is the part worth pinning.

func TestDerivedFiguresForAnInstrumentQuotedPerHundred(t *testing.T) {
	// A wakala deposit: 30m nominal, marked at 100.86 because it has earned
	// profit that has not been paid yet.
	market, book, accrued := derivedFigures("FD", HoldingInput{
		Holding: 30_000_000, MarketPrice: 100.8629,
	})

	if market != 30_258_870 {
		t.Fatalf("market value: got %v, want 30258870 (nominal at the quoted price per 100)", market)
	}
	if book != 30_000_000 {
		t.Fatalf("book value: got %v, want the nominal 30000000", book)
	}
	if accrued != 258_870 {
		t.Fatalf("accrued profit: got %v, want 258870 (market less book)", accrued)
	}
}

func TestDerivedFiguresForAnInstrumentQuotedPerUnit(t *testing.T) {
	// A unit trust: 5,000 units at 120 a unit, bought at 110. Dividing by 100
	// here would understate the holding a hundredfold.
	market, book, accrued := derivedFigures("UT", HoldingInput{
		Holding: 5_000, MarketPrice: 120, AverageCost: 110,
	})

	if market != 600_000 {
		t.Fatalf("market value: got %v, want 600000 (units at the price)", market)
	}
	if book != 550_000 {
		t.Fatalf("book value: got %v, want 550000 (units at average cost)", book)
	}
	// The 50,000 difference is an unrealised gain, not profit earned, and an
	// instrument that earns no rate accrues nothing.
	if accrued != 0 {
		t.Fatalf("accrued profit: got %v, want 0 on an instrument that earns no rate", accrued)
	}
}

func TestDerivedFiguresNeverOverwriteWhatWasGiven(t *testing.T) {
	market, book, accrued := derivedFigures("FD", HoldingInput{
		Holding: 30_000_000, MarketPrice: 100.86,
		MarketValue: stated(31_000_000), BookValue: 29_000_000, AccruedProfit: 12_345,
	})

	if market != 31_000_000 || book != 29_000_000 || accrued != 12_345 {
		t.Fatalf("an explicit figure must win: got %v / %v / %v", market, book, accrued)
	}
}

// stated marks a figure the caller actually gave, as against one left out.
func stated(value float64) *float64 { return &value }

// A holding written down to nothing is worth nothing, and stays that way. A
// claim on a failed bank is the case: no market value, a book value it still
// cost, and no profit — the gap is a loss, not something earned.
func TestDerivedFiguresKeepAWrittenDownHoldingAtNothing(t *testing.T) {
	market, book, accrued := derivedFigures("FD", HoldingInput{
		Holding: 4_229_222.66, MarketValue: stated(0), BookValue: 4_136_020,
	})

	if market != 0 {
		t.Fatalf("market value: got %v, want the 0 that was stated", market)
	}
	if book != 4_136_020 {
		t.Fatalf("book value: got %v, want what it cost", book)
	}
	if accrued != 0 {
		t.Fatalf("accrued profit: got %v, want 0 — the gap is a loss, not profit", accrued)
	}
}

func TestDerivedFiguresLeaveWhatItCannotWorkOut(t *testing.T) {
	// An equity with no average cost: what it cost is not knowable from the
	// price, and a guess would be worse than a blank.
	_, book, _ := derivedFigures("EQ", HoldingInput{Holding: 1_000, MarketPrice: 45})
	if book != 0 {
		t.Fatalf("book value: got %v, want 0 rather than a guess", book)
	}
}

// A settlement account or certificate of deposit carries no price on the
// statement at all: the custodian leaves that column empty and states the
// profit earned instead. These are four of the nineteen securities on the
// holdings report, so a rule that needs a price would record them at nothing.

func TestDerivedFiguresForAnUnpricedCertificateOfDeposit(t *testing.T) {
	// 71m placed, 17,759,011 earned and not yet paid.
	market, book, accrued := derivedFigures("CA", HoldingInput{
		Holding: 71_000_000, AccruedProfit: 17_759_011,
	})

	if book != 71_000_000 {
		t.Fatalf("book value: got %v, want the 71000000 placed", book)
	}
	if market != 88_759_011 {
		t.Fatalf("market value: got %v, want 88759011 — what was put in plus what it earned", market)
	}
	if accrued != 17_759_011 {
		t.Fatalf("accrued profit: got %v, want the 17759011 stated", accrued)
	}
}

func TestDerivedFiguresForAnUnpricedSettlementAccount(t *testing.T) {
	// No price and nothing earned: worth exactly what is in it.
	market, book, accrued := derivedFigures("CA", HoldingInput{Holding: 2_447_152.45})

	if market != 2_447_152.45 || book != 2_447_152.45 {
		t.Fatalf("a settlement account is worth its balance: got %v / %v", market, book)
	}
	if accrued != 0 {
		t.Fatalf("accrued profit: got %v, want 0", accrued)
	}
}

// The same silence on a unit-quoted holding stays silent: without a price
// there is no way to value units, and inventing one would be worse.
func TestDerivedFiguresWillNotValueUnpricedUnits(t *testing.T) {
	market, book, _ := derivedFigures("UT", HoldingInput{Holding: 5_000, AverageCost: 110})
	if market != 0 {
		t.Fatalf("market value: got %v, want 0 with no price for the units", market)
	}
	if book != 550_000 {
		t.Fatalf("book value: got %v, want units at average cost", book)
	}
}
