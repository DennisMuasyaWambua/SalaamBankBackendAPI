package services

// The valuation engine end to end: NAV composition, the revaluation journal,
// the idempotency of a re-run, the supersede chain, and the fee accrual with
// its mandate-version boundary.
//
// Against a real database, because what is being tested is mostly whether the
// book still balances after the engine has posted into it — and that is a
// question only the balance trigger can answer.
//
//	VALUATION_DSN="host=localhost ... dbname=... sslmode=disable" \
//	    go test ./internal/services/ -run ValuationDB

import (
	"os"
	"testing"
	"time"

	"fundmanagementbackend/internal/models"
	"fundmanagementbackend/internal/money"

	"github.com/google/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestValuationDB(t *testing.T) {
	dsn := os.Getenv("VALUATION_DSN")
	if dsn == "" {
		t.Skip("VALUATION_DSN not set")
	}

	database, err := gorm.Open(postgres.Open(dsn), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	DB = database
	invalidateChartCache()
	InvalidateCalendarCache()

	var role models.Role
	if err := DB.Where("name = ?", RoleFinanceManager).First(&role).Error; err != nil {
		t.Fatalf("roles should be seeded: %v", err)
	}
	maker := &models.User{ID: 9401, Name: "V6 Maker", Email: "v6maker@example.test", RoleID: role.ID}
	checker := &models.User{ID: 9402, Name: "V6 Checker", Email: "v6checker@example.test", RoleID: role.ID}
	for _, user := range []*models.User{maker, checker} {
		if err := DB.Where("id = ?", user.ID).FirstOrCreate(user).Error; err != nil {
			t.Fatalf("seed user: %v", err)
		}
	}

	// A portfolio of its own, so the figures below are the only thing in it.
	portfolio := models.Portfolio{
		ID: uuid.NewString(), Name: "V6 Valuation Test", Currency: "KES",
		Status: "ACTIVE", PlacementAmount: 10_000_000,
	}
	if err := DB.Create(&portfolio).Error; err != nil {
		t.Fatalf("seed portfolio: %v", err)
	}
	security := seedParQuotedSukuk(t, maker)

	// 10,000,000 nominal bought at 99.00 — a cost of 9,900,000 on the
	// percent-of-par basis the sukuk is quoted on.
	seedHolding(t, maker, checker, portfolio.ID, security.ID,
		"10000000", "9900000.00", "2026-10-01")

	// Priced at 101.250 on the valuation date: 10,000,000 × 101.250 ÷ 100.
	if _, err := IngestPrices(maker, []PriceInput{{
		SecurityID: security.ID, PriceDate: "2026-10-31",
		PriceType: models.PriceTypeClean, Price: "101.250",
		Source: models.PriceSourceFeedCBK,
	}}); err != nil {
		t.Fatalf("price: %v", err)
	}

	var valuationID string

	t.Run("a dry run reports a NAV and writes nothing", func(t *testing.T) {
		report, err := RunPortfolioValuation(maker, nil, ValuationRunInput{
			AsOf: "2026-10-31", PortfolioIDs: []string{portfolio.ID}, DryRun: true,
		})
		if err != nil {
			t.Fatalf("dry run: %v", err)
		}
		if report.Valued != 1 {
			t.Fatalf("valued %d of %d: %+v", report.Valued, report.Portfolios, report.Results)
		}
		result := report.Results[0]
		// 10,125,000 of investments, less nothing else: the holding's cash
		// side nets to zero because the purchase was funded by a deposit.
		if result.NetAssetValue != "10125000.00" {
			t.Errorf("NAV = %s, want 10125000.00", result.NetAssetValue)
		}
		if result.ValuationID != "" {
			t.Error("a dry run should not have stored a valuation")
		}

		var stored int64
		DB.Model(&models.PortfolioValuation{}).Where("portfolio_id = ?", portfolio.ID).Count(&stored)
		if stored != 0 {
			t.Errorf("%d valuations stored by a dry run, want none", stored)
		}
	})

	t.Run("a committed run stores the valuation and posts the revaluation", func(t *testing.T) {
		report, err := RunPortfolioValuation(maker, checker, ValuationRunInput{
			AsOf: "2026-10-31", PortfolioIDs: []string{portfolio.ID},
		})
		if err != nil {
			t.Fatalf("run: %v", err)
		}
		result := report.Results[0]
		if result.ValuationID == "" {
			t.Fatalf("nothing stored: %+v", result)
		}
		valuationID = result.ValuationID

		// The unrealised gain is 10,125,000 − 9,900,000.
		if !result.RevaluationPosted {
			t.Error("a holding worth more than it cost should post a revaluation")
		}
		if result.RevaluationDelta != "225000.00" {
			t.Errorf("revaluation delta = %s, want 225000.00", result.RevaluationDelta)
		}

		valuation, err := PortfolioValuationFor(valuationID)
		if err != nil {
			t.Fatalf("read back: %v", err)
		}
		if valuation.Status != models.PortfolioValuationDraft {
			t.Errorf("status = %s, want DRAFT — running a valuation does not sign it off",
				valuation.Status)
		}
		if len(valuation.Lines) != 1 {
			t.Fatalf("lines = %d, want 1", len(valuation.Lines))
		}
		line := valuation.Lines[0]
		// Every input is on the line, which is what makes the figure
		// defensible a year later.
		if line.PriceID == nil {
			t.Error("the line should name the price row it used")
		}
		if line.Quotation != models.QuotationPctPar {
			t.Errorf("quotation = %s, want PCT_PAR", line.Quotation)
		}
		if got := line.MarketValue.StringFixed(money.PresentScale); got != "10125000.00" {
			t.Errorf("market value = %s, want 10125000.00", got)
		}
		if got := line.UnrealisedPnL.StringFixed(money.PresentScale); got != "225000.00" {
			t.Errorf("unrealised = %s, want 225000.00", got)
		}
		if len(valuation.InputsSHA256) != 64 {
			t.Errorf("inputs hash is %d characters, want 64", len(valuation.InputsSHA256))
		}
		if valuation.RevaluationTransactionID == nil {
			t.Error("the valuation should name the journal it posted")
		}

		// The carrying adjustment now holds the gain, and the book still
		// balances — which is the only thing that matters about a journal.
		carried, err := UnrealisedGainFor(portfolio.ID, "2026-10-31")
		if err != nil {
			t.Fatalf("carried: %v", err)
		}
		if got := carried.StringFixed(money.PresentScale); got != "225000.00" {
			t.Errorf("C1035 carries %s, want 225000.00", got)
		}
		assertBookBalances(t, portfolio.ID, "2026-10-31")
	})

	// F7: re-running a valuation for a date changes nothing. The inputs hash
	// matches, so the engine stops before writing a second row or a second
	// journal — which is what makes the nightly run safe to repeat.
	t.Run("re-running changes nothing", func(t *testing.T) {
		before := countRevaluations(t, portfolio.ID)

		report, err := RunPortfolioValuation(maker, checker, ValuationRunInput{
			AsOf: "2026-10-31", PortfolioIDs: []string{portfolio.ID},
		})
		if err != nil {
			t.Fatalf("re-run: %v", err)
		}
		if report.Unchanged != 1 {
			t.Errorf("unchanged = %d, want 1: %+v", report.Unchanged, report.Results)
		}
		if report.Results[0].ValuationID != valuationID {
			t.Error("a re-run should return the valuation already on file")
		}
		if after := countRevaluations(t, portfolio.ID); after != before {
			t.Errorf("revaluation journals went from %d to %d — a re-run posted again",
				before, after)
		}
	})

	t.Run("whoever ran a valuation cannot sign it off", func(t *testing.T) {
		if _, err := FinalisePortfolioValuation(maker, valuationID); err == nil {
			t.Fatal("self sign-off should be refused")
		}
	})

	t.Run("a second person signs it off", func(t *testing.T) {
		valuation, err := FinalisePortfolioValuation(checker, valuationID)
		if err != nil {
			t.Fatalf("finalise: %v", err)
		}
		if valuation.Status != models.PortfolioValuationFinal {
			t.Errorf("status = %s, want FINAL", valuation.Status)
		}
		if valuation.FinalisedByUserID == nil || *valuation.FinalisedByUserID != checker.ID {
			t.Error("the sign-off should record who made it")
		}
		if _, err := FinalisePortfolioValuation(checker, valuationID); err == nil {
			t.Error("signing off twice should be refused")
		}
	})

	// A corrected price supersedes the valuation and posts only the
	// correction — not the whole gain again.
	t.Run("a corrected price posts only the difference", func(t *testing.T) {
		if _, err := IngestPrices(maker, []PriceInput{{
			SecurityID: security.ID, PriceDate: "2026-10-31",
			PriceType: models.PriceTypeClean, Price: "102.000",
			Source: models.PriceSourceFeedCBK,
		}}); err != nil {
			t.Fatalf("correct the price: %v", err)
		}

		report, err := RunPortfolioValuation(maker, checker, ValuationRunInput{
			AsOf: "2026-10-31", PortfolioIDs: []string{portfolio.ID},
		})
		if err != nil {
			t.Fatalf("re-run: %v", err)
		}
		result := report.Results[0]
		if result.Unchanged {
			t.Fatal("a corrected price should change the valuation")
		}
		// 102.000 gives 10,200,000, so the gain is now 300,000 — and only the
		// 75,000 difference is posted.
		if result.RevaluationDelta != "75000.00" {
			t.Errorf("delta = %s, want 75000.00 — the movement, not the whole gain",
				result.RevaluationDelta)
		}
		if result.NetAssetValue != "10200000.00" {
			t.Errorf("NAV = %s, want 10200000.00", result.NetAssetValue)
		}

		carried, err := UnrealisedGainFor(portfolio.ID, "2026-10-31")
		if err != nil {
			t.Fatalf("carried: %v", err)
		}
		if got := carried.StringFixed(money.PresentScale); got != "300000.00" {
			t.Errorf("C1035 carries %s, want 300000.00", got)
		}
		assertBookBalances(t, portfolio.ID, "2026-10-31")

		// The signed-off valuation is superseded rather than amended, so the
		// figure a statement was printed from is still readable.
		old, err := PortfolioValuationFor(valuationID)
		if err != nil {
			t.Fatalf("read the old one: %v", err)
		}
		if old.Status != models.PortfolioValuationSuperseded {
			t.Errorf("the old valuation is %s, want SUPERSEDED", old.Status)
		}
		if old.SupersededByValuationID == nil {
			t.Error("a superseded valuation should name its replacement")
		}
		if got := old.NetAssetValue.StringFixed(money.PresentScale); got != "10125000.00" {
			t.Errorf("the superseded NAV reads %s, want the 10125000.00 it was struck on", got)
		}
		valuationID = result.ValuationID
	})

	/* ---- Fees ----------------------------------------------------------- */

	t.Run("fee terms resolve per day", func(t *testing.T) {
		rate := 125
		firmTerms, err := SetFeeTerms(maker, FeeTermsInput{
			Scope: models.FeeScopeFirm, FeeType: models.FeeTypeManagement,
			FeeBase: models.FeeBaseAverageDailyNAV, AnnualRateBps: &rate,
			DayCountConvention: DayCountACT365, EffectiveFrom: "2026-01-01",
			Notes: "The firm's standard discretionary schedule",
		})
		if err != nil {
			t.Fatalf("firm terms: %v", err)
		}

		// WE-7's negative test: a schedule effective 1 November must not touch
		// an accrual for 31 October.
		higher := 150
		if _, err := SetFeeTerms(maker, FeeTermsInput{
			Scope: models.FeeScopeFirm, FeeType: models.FeeTypeManagement,
			FeeBase: models.FeeBaseAverageDailyNAV, AnnualRateBps: &higher,
			DayCountConvention: DayCountACT365, EffectiveFrom: "2026-11-01",
		}); err != nil {
			t.Fatalf("later terms: %v", err)
		}

		onOctober, err := FeeTermsInForce(portfolio.ID, models.FeeTypeManagement, "2026-10-31")
		if err != nil {
			t.Fatalf("terms in force: %v", err)
		}
		if onOctober.ID != firmTerms.ID {
			t.Error("31 October should resolve to the schedule in force then")
		}
		if onOctober.AnnualRateBps == nil || *onOctober.AnnualRateBps != 125 {
			t.Errorf("October's rate = %v, want 125 bps", onOctober.AnnualRateBps)
		}

		onNovember, err := FeeTermsInForce(portfolio.ID, models.FeeTypeManagement, "2026-11-01")
		if err != nil {
			t.Fatalf("terms in force: %v", err)
		}
		if onNovember.AnnualRateBps == nil || *onNovember.AnnualRateBps != 150 {
			t.Errorf("November's rate = %v, want 150 bps", onNovember.AnnualRateBps)
		}

		// The old schedule was closed the day before the new one opened, not
		// edited — so both are on file and neither restates the other.
		reread, err := ListFeeTerms(models.FeeScopeFirm, "", "")
		if err != nil {
			t.Fatalf("list: %v", err)
		}
		var closed bool
		for _, terms := range reread {
			if terms.ID == firmTerms.ID {
				if terms.EffectiveTo == nil {
					t.Error("the old schedule should have been closed, not left open")
				} else if got := normaliseDate(*terms.EffectiveTo); got != "2026-10-31" {
					t.Errorf("the old schedule closes %s, want 2026-10-31", got)
				}
				closed = true
			}
		}
		if !closed {
			t.Error("the superseded schedule should still be on file")
		}
	})

	t.Run("a portfolio schedule beats the firm's", func(t *testing.T) {
		own := 90
		if _, err := SetFeeTerms(maker, FeeTermsInput{
			Scope: models.FeeScopePortfolio, PortfolioID: &portfolio.ID,
			FeeType: models.FeeTypeManagement, FeeBase: models.FeeBaseAverageDailyNAV,
			AnnualRateBps: &own, DayCountConvention: DayCountACT365,
			EffectiveFrom: "2026-10-01", Notes: "Negotiated at onboarding",
		}); err != nil {
			t.Fatalf("portfolio terms: %v", err)
		}
		terms, err := FeeTermsInForce(portfolio.ID, models.FeeTypeManagement, "2026-10-31")
		if err != nil {
			t.Fatalf("terms in force: %v", err)
		}
		if terms.Scope != models.FeeScopePortfolio {
			t.Errorf("scope = %s, want the portfolio's own schedule", terms.Scope)
		}
		if terms.AnnualRateBps == nil || *terms.AnnualRateBps != 90 {
			t.Errorf("rate = %v, want 90 bps", terms.AnnualRateBps)
		}
	})

	t.Run("the fee accrues on the NAV before the fee", func(t *testing.T) {
		report, err := RunFeeAccrual(maker, checker, FeeAccrualRunInput{
			AsOf: "2026-10-31", PortfolioIDs: []string{portfolio.ID}, Commit: true,
		})
		if err != nil {
			t.Fatalf("accrue: %v", err)
		}
		if len(report.Accruals) != 1 {
			t.Fatalf("accruals = %d: %+v", len(report.Accruals), report.Accruals)
		}
		accrual := report.Accruals[0]
		if accrual.Problem != "" {
			t.Fatalf("problem: %s", accrual.Problem)
		}
		if accrual.RateBps != 90 {
			t.Errorf("accrued at %d bps, want the portfolio's own 90", accrual.RateBps)
		}
		// The period is October, and only 31 October has a valuation, so that
		// is the only day with a base. 10,200,000 × 0.0090 ÷ 365 = 251.51.
		if accrual.Delta != "251.51" {
			t.Errorf("delta = %s, want 251.51", accrual.Delta)
		}
		if accrual.Reference == "" {
			t.Error("a committed accrual should carry its ledger reference")
		}

		payable, err := AccruedFeePayable(portfolio.ID, "2026-10-31")
		if err != nil {
			t.Fatalf("payable: %v", err)
		}
		if got := payable.StringFixed(money.PresentScale); got != "251.51" {
			t.Errorf("C2020 carries %s, want 251.51", got)
		}
		assertBookBalances(t, portfolio.ID, "2026-10-31")
	})

	// A run repeated on the same day must do nothing, not accrue the day
	// twice. The whole point of accruing to a date rather than by a period.
	t.Run("re-accruing the same day posts nothing", func(t *testing.T) {
		report, err := RunFeeAccrual(maker, checker, FeeAccrualRunInput{
			AsOf: "2026-10-31", PortfolioIDs: []string{portfolio.ID}, Commit: true,
		})
		if err != nil {
			t.Fatalf("re-accrue: %v", err)
		}
		if report.Posted != 0 {
			t.Errorf("posted %d on a repeat run, want 0", report.Posted)
		}
		payable, err := AccruedFeePayable(portfolio.ID, "2026-10-31")
		if err != nil {
			t.Fatalf("payable: %v", err)
		}
		if got := payable.StringFixed(money.PresentScale); got != "251.51" {
			t.Errorf("C2020 carries %s after a repeat run, want 251.51", got)
		}
	})

	// The fee is a liability of the portfolio, so the next valuation is after
	// it — and it must not also be counted as an unsettled payable, which is
	// why C2020 carries its own account role.
	t.Run("the next NAV is after the accrued fee", func(t *testing.T) {
		if _, err := IngestPrices(maker, []PriceInput{{
			SecurityID: security.ID, PriceDate: "2026-11-02",
			PriceType: models.PriceTypeClean, Price: "102.000",
			Source: models.PriceSourceFeedCBK,
		}}); err != nil {
			t.Fatalf("price: %v", err)
		}
		report, err := RunPortfolioValuation(maker, checker, ValuationRunInput{
			AsOf: "2026-11-02", PortfolioIDs: []string{portfolio.ID},
		})
		if err != nil {
			t.Fatalf("run: %v", err)
		}
		result := report.Results[0]
		// 10,200,000 of investments less the 251.51 fee accrued.
		if result.NetAssetValue != "10199748.49" {
			t.Errorf("NAV = %s, want 10199748.49 — investments less the accrued fee",
				result.NetAssetValue)
		}

		valuation, err := PortfolioValuationFor(result.ValuationID)
		if err != nil {
			t.Fatalf("read back: %v", err)
		}
		if got := valuation.AccruedFees.StringFixed(money.PresentScale); got != "251.51" {
			t.Errorf("accrued fees on the header = %s, want 251.51", got)
		}
		// Counted once. If C2020 were still on PAYABLE_SETTLEMENT it would
		// land here too and the NAV would be 251.51 short again.
		if got := valuation.UnsettledPayable.StringFixed(money.PresentScale); got != "0.00" {
			t.Errorf("unsettled payable = %s, want 0.00 — a fee is not a trade payable", got)
		}
		// No price movement, so no revaluation to post.
		if result.RevaluationPosted {
			t.Error("an unchanged price should post no revaluation")
		}
		assertBookBalances(t, portfolio.ID, "2026-11-02")
	})

	t.Run("a valuation cannot be run for a date that has not happened", func(t *testing.T) {
		future := time.Now().AddDate(0, 0, 7).Format(dateLayout)
		if _, err := RunPortfolioValuation(maker, checker, ValuationRunInput{
			AsOf: future, PortfolioIDs: []string{portfolio.ID},
		}); err == nil {
			t.Fatal("a future valuation date should be refused")
		}
	})

	t.Run("a run that posts needs two people", func(t *testing.T) {
		if _, err := RunPortfolioValuation(maker, maker, ValuationRunInput{
			AsOf: "2026-10-31", PortfolioIDs: []string{portfolio.ID},
		}); err == nil {
			t.Fatal("one person should not be able to post a revaluation alone")
		}
	})
}

/* ---- helpers ----------------------------------------------------------- */

// seedHolding puts a purchase in the ledger: cash in, then the trade, so the
// portfolio's cash nets to zero and the NAV under test is the holding alone.
func seedHolding(t *testing.T, maker, checker *models.User,
	portfolioID, securityID, quantity, cost, on string) {
	t.Helper()

	amount, err := money.NumericFromString(cost)
	if err != nil {
		t.Fatalf("parse cost: %v", err)
	}
	qty, err := money.NumericFromString(quantity)
	if err != nil {
		t.Fatalf("parse quantity: %v", err)
	}

	err = withLedgerTransaction(func(tx *gorm.DB) error {
		// The client's money arriving.
		deposit := []ledgerLine{
			{
				AccountCode: AccClientCash, AccountRole: models.RoleCash,
				Side: models.SideDebit, ValueDate: on, Currency: "KES",
				Amount: amount, FXRate: money.NumericFromInt(1),
			},
			{
				AccountCode: AccClientContributions, AccountRole: models.RoleClientCapital,
				Side: models.SideCredit, ValueDate: on, Currency: "KES",
				Amount: amount, FXRate: money.NumericFromInt(1),
			},
		}
		if _, err := postLedgerTransaction(tx, maker, checker, PostLedgerInput{
			TransactionType: models.LedgerCashDeposit, PortfolioID: portfolioID,
			BaseCurrency: "KES", TradeDate: on, SettlementDate: on,
			Narration: "V6 test funding", Lines: deposit,
		}); err != nil {
			return err
		}

		// And the purchase, settled the same day so the cash side is closed.
		trade := []ledgerLine{
			{
				AccountCode: AccClientInvestments, AccountRole: models.RoleHolding,
				Side: models.SideDebit, ValueDate: on, Currency: "KES",
				Amount: amount, FXRate: money.NumericFromInt(1),
				Quantity: qty, SecurityID: &securityID,
			},
			{
				AccountCode: AccClientCash, AccountRole: models.RoleCash,
				Side: models.SideCredit, ValueDate: on, Currency: "KES",
				Amount: amount, FXRate: money.NumericFromInt(1),
			},
		}
		_, err := postLedgerTransaction(tx, maker, checker, PostLedgerInput{
			TransactionType: models.LedgerTradeBuy, PortfolioID: portfolioID,
			SecurityID: &securityID, BaseCurrency: "KES",
			TradeDate: on, SettlementDate: on,
			Narration: "V6 test purchase", Lines: trade,
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed holding: %v", err)
	}
}

// assertBookBalances is the one invariant every posting has to leave intact.
func assertBookBalances(t *testing.T, portfolioID, asOf string) {
	t.Helper()
	var difference string
	err := DB.Raw(`
		SELECT COALESCE(SUM(CASE WHEN side = 'DEBIT' THEN base_amount
		                         ELSE -base_amount END), 0)::text
		  FROM transaction_lines
		 WHERE portfolio_id = ? AND value_date <= ?`, portfolioID, asOf).Scan(&difference).Error
	if err != nil {
		t.Fatalf("trial balance: %v", err)
	}
	parsed, err := money.NumericFromString(difference)
	if err != nil {
		t.Fatalf("parse difference: %v", err)
	}
	if !parsed.IsZero() {
		t.Errorf("the book is out by %s as at %s", parsed.StringFixed(money.PresentScale), asOf)
	}
}

func countRevaluations(t *testing.T, portfolioID string) int64 {
	t.Helper()
	var count int64
	if err := DB.Model(&models.LedgerTransaction{}).
		Where("portfolio_id = ? AND transaction_type = ?",
			portfolioID, models.LedgerRevaluation).Count(&count).Error; err != nil {
		t.Fatalf("count revaluations: %v", err)
	}
	return count
}

// seedParQuotedSukuk is a dated sukuk quoted as a percentage of par, which is
// what the firm actually holds and what makes the engine read a clean price:
// the accrual is added separately from the ledger, so a dirty price would
// count it twice.
func seedParQuotedSukuk(t *testing.T, actor *models.User) models.Security {
	t.Helper()
	suffix := uuid.NewString()[:8]

	issuer := models.Issuer{
		ID: uuid.NewString(), Name: "V6 Issuer " + suffix,
		CountryCode: "KE", Active: true,
	}
	if err := DB.Create(&issuer).Error; err != nil {
		t.Fatalf("seed issuer: %v", err)
	}
	var assetClass models.AssetClass
	if err := DB.Where("code = ?", "SUKUK").First(&assetClass).Error; err != nil {
		t.Fatalf("the SUKUK asset class should be seeded: %v", err)
	}

	frequency := 2
	first := "2026-04-15"
	face := 1.0
	security := models.Security{
		ID: uuid.NewString(), Code: "V6-" + suffix, Name: "V6 Par-Quoted Sukuk",
		IssuerID: issuer.ID, AssetClassID: assetClass.ID, AssetClassCode: assetClass.Code,
		InstrumentType: models.InstrumentSukuk, MarketCode: models.MarketCBK,
		Currency: "KES", PriceQuotation: models.QuotationPctPar,
		FaceValue: &face, DistributionFrequency: &frequency,
		FirstDistributionDate: &first, DayCountConvention: DayCountACT365,
		IFRSClassification: models.IFRSFairValueProfitLoss,
		ShariahStatus:      models.ShariahApproved,
		UniverseStatus:     models.UniverseApproved,
		CreatedByUserID:    actor.ID,
	}
	if err := DB.Create(&security).Error; err != nil {
		t.Fatalf("seed security: %v", err)
	}
	return security
}
