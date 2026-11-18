package services

// §5.4 and the compliance test matrix of docs/PHASE_3_4_SPEC.md: the
// pre-trade simulation, its two short-circuits, the synthetic checks, the
// suitability matrix, and determinism over identical inputs.
//
// Against a real database, because what is tested is a simulation built
// entirely on top of stored securities, prices, valuations and mandate
// rules, none of which a fake can hold.
//
//	PRETRADE_DSN="host=localhost ... dbname=... sslmode=disable" \
//	    go test ./internal/services/ -run PreTradeDB

import (
	"os"
	"strings"
	"testing"

	"fundmanagementbackend/internal/models"
	"fundmanagementbackend/internal/money"

	"github.com/google/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestPreTradeDB(t *testing.T) {
	dsn := os.Getenv("PRETRADE_DSN")
	if dsn == "" {
		t.Skip("PRETRADE_DSN not set")
	}

	database, err := gorm.Open(postgres.Open(dsn), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	DB = database
	invalidateChartCache()
	EnsureSuitabilityMatrixSeeded()

	var role models.Role
	if err := DB.Where("name = ?", RoleFinanceManager).First(&role).Error; err != nil {
		t.Fatalf("roles should be seeded: %v", err)
	}
	maker := &models.User{ID: 9701, Name: "P8 Trader", Email: "p8trader@example.test", RoleID: role.ID}
	checker := &models.User{ID: 9702, Name: "P8 Checker", Email: "p8checker@example.test", RoleID: role.ID}
	for _, user := range []*models.User{maker, checker} {
		if err := DB.Where("id = ?", user.ID).FirstOrCreate(user).Error; err != nil {
			t.Fatalf("seed user: %v", err)
		}
	}

	portfolio, _ := seedPreTradePortfolio(t, "Conservative", maker.ID)
	seedCashDeposit(t, maker, checker, portfolio, "20000000.00", "2026-03-01")
	security := seedParQuotedSukuk(t, maker)

	t.Run("an unapproved security blocks outright", func(t *testing.T) {
		pending := models.Security{
			ID: uuid.NewString(), Code: "P8-PENDING-" + uuid.NewString()[:8], Name: "Not Yet Approved",
			IssuerID: security.IssuerID, AssetClassID: security.AssetClassID,
			AssetClassCode: security.AssetClassCode, InstrumentType: models.InstrumentSukuk,
			MarketCode: models.MarketCBK, Currency: "KES", PriceQuotation: models.QuotationUnit,
			UniverseStatus: models.UniversePending, ShariahStatus: models.ShariahUnderReview,
			CreatedByUserID: maker.ID,
		}
		if err := DB.Create(&pending).Error; err != nil {
			t.Fatalf("seed: %v", err)
		}

		check, err := RunPreTradeCheck(maker, PreTradeCheckInput{
			PortfolioID: portfolio, SecurityID: pending.ID, Side: models.PreTradeSideBuy,
			Quantity: "1000000", EstimatedPrice: "100.00", TradeDate: "2026-03-10",
		})
		if err != nil {
			t.Fatalf("check: %v", err)
		}
		if check.OverallOutcome != models.OutcomeBlock {
			t.Errorf("overall = %s, want BLOCK", check.OverallOutcome)
		}
		if len(check.Results) != 1 || check.Results[0].RuleType != "SECURITY_APPROVAL" {
			t.Errorf("want exactly the security-approval short-circuit, got %+v", check.Results)
		}
		if check.Reference == "" {
			t.Error("even a blocked check should carry a reference — CoB reg 4 wants the record")
		}
	})

	t.Run("with no mandate in force, the check blocks", func(t *testing.T) {
		check, err := RunPreTradeCheck(maker, PreTradeCheckInput{
			PortfolioID: portfolio, SecurityID: security.ID, Side: models.PreTradeSideBuy,
			Quantity: "1000000", EstimatedPrice: "100.00", TradeDate: "2026-03-10",
		})
		if err != nil {
			t.Fatalf("check: %v", err)
		}
		if check.OverallOutcome != models.OutcomeBlock {
			t.Errorf("overall = %s, want BLOCK", check.OverallOutcome)
		}
		if len(check.Results) != 1 || check.Results[0].RuleType != "MANDATE_IN_FORCE" {
			t.Errorf("want exactly the mandate short-circuit, got %+v", check.Results)
		}
	})

	// From here on, every sub-test has a mandate in force.
	seedPublishedFirmIPS(t, maker.ID)

	t.Run("suitability blocks a conservative client from equity", func(t *testing.T) {
		equitySecurity := models.Security{
			ID: uuid.NewString(), Code: "P8-EQ-" + uuid.NewString()[:8], Name: "Test Equity",
			IssuerID: security.IssuerID, AssetClassID: security.AssetClassID,
			AssetClassCode: security.AssetClassCode, InstrumentType: models.InstrumentEquity,
			MarketCode: models.MarketCBK, Currency: "KES", PriceQuotation: models.QuotationUnit,
			UniverseStatus: models.UniverseApproved, ShariahStatus: models.ShariahApproved,
			CreatedByUserID: maker.ID,
		}
		if err := DB.Create(&equitySecurity).Error; err != nil {
			t.Fatalf("seed: %v", err)
		}
		if _, err := IngestPrices(maker, []PriceInput{{
			SecurityID: equitySecurity.ID, PriceDate: "2026-03-10",
			PriceType: models.PriceTypeClose, Price: "50.00", Source: models.PriceSourceFeedNSE,
		}}); err != nil {
			t.Fatalf("price: %v", err)
		}

		check, err := RunPreTradeCheck(maker, PreTradeCheckInput{
			PortfolioID: portfolio, SecurityID: equitySecurity.ID, Side: models.PreTradeSideBuy,
			Quantity: "1000", EstimatedPrice: "50.00", TradeDate: "2026-03-10",
		})
		if err != nil {
			t.Fatalf("check: %v", err)
		}
		if check.SuitabilityOutcome != models.OutcomeBlock {
			t.Errorf("suitability = %s, want BLOCK for a conservative client buying equity",
				check.SuitabilityOutcome)
		}
		if check.OverallOutcome != models.OutcomeBlock {
			t.Errorf("overall = %s, want BLOCK — suitability rolls up into the overall outcome",
				check.OverallOutcome)
		}
		if check.RiskToleranceAtCheck != "Conservative" {
			t.Errorf("risk_tolerance_at_check = %q, want it frozen from the client's file",
				check.RiskToleranceAtCheck)
		}
	})

	t.Run("a sell cannot exceed what is held", func(t *testing.T) {
		check, err := RunPreTradeCheck(maker, PreTradeCheckInput{
			PortfolioID: portfolio, SecurityID: security.ID, Side: models.PreTradeSideSell,
			Quantity: "999999999", EstimatedPrice: "100.00", TradeDate: "2026-03-10",
		})
		if err != nil {
			t.Fatalf("check: %v", err)
		}
		var holding *PreTradeRuleResult
		for index := range check.Results {
			if check.Results[index].RuleType == "SUFFICIENT_HOLDING" {
				holding = &check.Results[index]
			}
		}
		if holding == nil {
			t.Fatal("want a SUFFICIENT_HOLDING result on a sell")
		}
		if holding.Outcome != models.OutcomeBlock {
			t.Errorf("outcome = %s, want BLOCK — this book carries no short positions", holding.Outcome)
		}
		if check.OverallOutcome != models.OutcomeBlock {
			t.Errorf("overall = %s, want BLOCK", check.OverallOutcome)
		}
	})

	t.Run("a stale price blocks on a HARD class", func(t *testing.T) {
		// No price at all for this date — the sukuk staleness rule from
		// Sprint 5 is HARD, so an unpriced instrument on a HARD class blocks.
		stale := models.Security{
			ID: uuid.NewString(), Code: "P8-STALE-" + uuid.NewString()[:8], Name: "Never Priced",
			IssuerID: security.IssuerID, AssetClassID: security.AssetClassID,
			AssetClassCode: security.AssetClassCode, InstrumentType: models.InstrumentSukuk,
			MarketCode: models.MarketCBK, Currency: "KES", PriceQuotation: models.QuotationUnit,
			UniverseStatus: models.UniverseApproved, ShariahStatus: models.ShariahApproved,
			CreatedByUserID: maker.ID,
		}
		if err := DB.Create(&stale).Error; err != nil {
			t.Fatalf("seed: %v", err)
		}

		check, err := RunPreTradeCheck(maker, PreTradeCheckInput{
			PortfolioID: portfolio, SecurityID: stale.ID, Side: models.PreTradeSideBuy,
			Quantity: "1000", EstimatedPrice: "100.00", TradeDate: "2026-03-10",
		})
		if err != nil {
			t.Fatalf("check: %v", err)
		}
		var priceResult *PreTradeRuleResult
		for index := range check.Results {
			if check.Results[index].RuleType == "PRICES_STALE" {
				priceResult = &check.Results[index]
			}
		}
		if priceResult == nil {
			t.Fatal("want a PRICES_STALE result")
		}
		if priceResult.Outcome != models.OutcomeBlock {
			t.Errorf("outcome = %s, want BLOCK for an unpriced instrument on a HARD class",
				priceResult.Outcome)
		}
	})

	t.Run("a clean buy against no rules passes overall", func(t *testing.T) {
		if _, err := IngestPrices(maker, []PriceInput{{
			SecurityID: security.ID, PriceDate: "2026-03-10",
			PriceType: models.PriceTypeClean, Price: "100.000", Source: models.PriceSourceFeedCBK,
		}}); err != nil {
			t.Fatalf("price: %v", err)
		}

		check, err := RunPreTradeCheck(maker, PreTradeCheckInput{
			PortfolioID: portfolio, SecurityID: security.ID, Side: models.PreTradeSideBuy,
			Quantity: "100000", EstimatedPrice: "100.00", TradeDate: "2026-03-10",
		})
		if err != nil {
			t.Fatalf("check: %v", err)
		}
		if check.OverallOutcome != models.OutcomePass {
			for _, result := range check.Results {
				t.Logf("%s: %s — %s", result.RuleType, result.Outcome, result.Detail)
			}
			t.Errorf("overall = %s, want PASS", check.OverallOutcome)
		}
		if len(check.SnapshotSHA256) != 64 {
			t.Errorf("inputs hash is %d characters, want 64", len(check.SnapshotSHA256))
		}
	})

	t.Run("identical inputs hash identically", func(t *testing.T) {
		input := PreTradeCheckInput{
			PortfolioID: portfolio, SecurityID: security.ID, Side: models.PreTradeSideBuy,
			Quantity: "50000", EstimatedPrice: "101.00", TradeDate: "2026-03-10",
		}
		first, err := RunPreTradeCheck(maker, input)
		if err != nil {
			t.Fatalf("first: %v", err)
		}
		second, err := RunPreTradeCheck(maker, input)
		if err != nil {
			t.Fatalf("second: %v", err)
		}
		if first.SnapshotSHA256 != second.SnapshotSHA256 {
			t.Errorf("hashes differ for identical inputs: %s vs %s",
				first.SnapshotSHA256, second.SnapshotSHA256)
		}
		if first.OverallOutcome != second.OverallOutcome {
			t.Errorf("outcomes differ for identical inputs: %s vs %s",
				first.OverallOutcome, second.OverallOutcome)
		}
		// Two different, genuine attempts — each gets its own row and its
		// own reference, which is what CoB reg 4's record of every check
		// means.
		if first.Reference == second.Reference {
			t.Error("two separate checks should carry two separate references")
		}
	})

	t.Run("a portfolio concentration cap shows the before and after", func(t *testing.T) {
		rule, err := SetMandateRule(maker, MandateRuleInput{
			Scope: models.MandateScopePortfolio, PortfolioID: &portfolio,
			RuleType: models.RuleAssetClassBand, Measure: models.MeasurePctOfPortfolioNAV,
			ScopeKey: "SUKUK", Operator: models.RuleOpLTE, ThresholdMax: "50",
			Severity: models.GateSoft, EffectiveFrom: "2026-01-01",
			SourceClause: "IPS 4.1", Notes: "No more than half in sukuk.",
		})
		if err != nil {
			t.Fatalf("set rule: %v", err)
		}

		check, err := RunPreTradeCheck(maker, PreTradeCheckInput{
			PortfolioID: portfolio, SecurityID: security.ID, Side: models.PreTradeSideBuy,
			Quantity: "5000000", EstimatedPrice: "100.00", TradeDate: "2026-03-10",
		})
		if err != nil {
			t.Fatalf("check: %v", err)
		}

		var band *PreTradeRuleResult
		for index := range check.Results {
			if check.Results[index].RuleID == rule.ID {
				band = &check.Results[index]
			}
		}
		if band == nil {
			t.Fatalf("want the asset-class band in the results: %+v", check.Results)
		}
		if band.Before == "" || band.After == "" {
			t.Error("a rule result should show both before and after, not just the verdict")
		}
		if band.Before == band.After {
			t.Errorf("before (%s) and after (%s) should differ — the trade is what moved it",
				band.Before, band.After)
		}
		// A SOFT severity that fails becomes WARN, never BLOCK.
		if band.Outcome == models.OutcomeBlock {
			t.Error("a SOFT rule should never BLOCK, only WARN")
		}
	})
}

// TestPreTradeRelatedPartyDB exercises the firm-wide related-party cap from
// the pre-trade side: a trade that would push the firm over the cap blocks
// before it happens, not only after the fact in the next day's sweep.
func TestPreTradeRelatedPartyDB(t *testing.T) {
	dsn := os.Getenv("PRETRADE_DSN")
	if dsn == "" {
		t.Skip("PRETRADE_DSN not set")
	}

	database, err := gorm.Open(postgres.Open(dsn), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	DB = database
	invalidateChartCache()
	EnsureMandateRulesSeeded()

	var role models.Role
	if err := DB.Where("name = ?", RoleFinanceManager).First(&role).Error; err != nil {
		t.Fatalf("roles should be seeded: %v", err)
	}
	maker := &models.User{ID: 9703, Name: "P8 RP Trader", Email: "p8rptrader@example.test", RoleID: role.ID}
	if err := DB.Where("id = ?", maker.ID).FirstOrCreate(maker).Error; err != nil {
		t.Fatalf("seed user: %v", err)
	}

	portfolio, _ := seedPreTradePortfolio(t, "Aggressive", maker.ID)
	seedPublishedFirmIPS(t, maker.ID)

	issuer := models.Issuer{
		ID: uuid.NewString(), Name: "P8 PreTrade Related Party " + uuid.NewString()[:8],
		CountryCode: "KE", Active: true, IsRelatedParty: true,
		RelatedPartyNote: "A director's own company",
	}
	if err := DB.Create(&issuer).Error; err != nil {
		t.Fatalf("seed issuer: %v", err)
	}
	var assetClass models.AssetClass
	if err := DB.Where("code = ?", "SUKUK").First(&assetClass).Error; err != nil {
		t.Fatalf("the SUKUK asset class should be seeded: %v", err)
	}
	security := models.Security{
		ID: uuid.NewString(), Code: "P8-RP-PT-" + uuid.NewString()[:8], Name: "Related Party Sukuk",
		IssuerID: issuer.ID, AssetClassID: assetClass.ID, AssetClassCode: assetClass.Code,
		InstrumentType: models.InstrumentSukuk, MarketCode: models.MarketCBK,
		Currency: "KES", PriceQuotation: models.QuotationUnit,
		UniverseStatus: models.UniverseApproved, ShariahStatus: models.ShariahApproved,
		CreatedByUserID: maker.ID,
	}
	if err := DB.Create(&security).Error; err != nil {
		t.Fatalf("seed security: %v", err)
	}
	if _, err := IngestPrices(maker, []PriceInput{{
		SecurityID: security.ID, PriceDate: "2026-03-15",
		PriceType: models.PriceTypeClose, Price: "100.00", Source: models.PriceSourceFeedNSE,
	}}); err != nil {
		t.Fatalf("price: %v", err)
	}

	// A single valuation standing in for the whole firm's AUM: 100,000,000,
	// with no related-party exposure yet, so the cap starts at exactly 0%.
	seedRelatedPartyValuation(t, portfolio, security.ID, "2026-03-15", "100000000.00", "0.00")

	t.Run("a trade that would cross the cap blocks pre-trade", func(t *testing.T) {
		// Buying 10,500,000 worth of the related party's own sukuk pushes
		// exposure to 10.5% of a 100,000,000 firm — over the 10% cap.
		check, err := RunPreTradeCheck(maker, PreTradeCheckInput{
			PortfolioID: portfolio, SecurityID: security.ID, Side: models.PreTradeSideBuy,
			Quantity: "105000", EstimatedPrice: "100.00", TradeDate: "2026-03-15",
		})
		if err != nil {
			t.Fatalf("check: %v", err)
		}

		var cap *PreTradeRuleResult
		for index := range check.Results {
			if check.Results[index].RuleType == models.RuleRelatedPartyCap {
				cap = &check.Results[index]
			}
		}
		if cap == nil {
			t.Fatalf("want the related-party cap in the results: %+v", check.Results)
		}
		if cap.Before != "0.00" {
			t.Errorf("before = %s%%, want 0.00%% — nothing related-party held yet", cap.Before)
		}
		if cap.After != "10.50" {
			t.Errorf("after = %s%%, want 10.50%%", cap.After)
		}
		if cap.Outcome != models.OutcomeBlock {
			t.Errorf("outcome = %s, want BLOCK — the trade crosses the 10%% cap", cap.Outcome)
		}
		if check.OverallOutcome != models.OutcomeBlock {
			t.Errorf("overall = %s, want BLOCK", check.OverallOutcome)
		}
	})

	t.Run("a trade that stays under the cap does not", func(t *testing.T) {
		check, err := RunPreTradeCheck(maker, PreTradeCheckInput{
			PortfolioID: portfolio, SecurityID: security.ID, Side: models.PreTradeSideBuy,
			Quantity: "95000", EstimatedPrice: "100.00", TradeDate: "2026-03-15",
		})
		if err != nil {
			t.Fatalf("check: %v", err)
		}
		var cap *PreTradeRuleResult
		for index := range check.Results {
			if check.Results[index].RuleType == models.RuleRelatedPartyCap {
				cap = &check.Results[index]
			}
		}
		if cap == nil {
			t.Fatalf("want the related-party cap in the results: %+v", check.Results)
		}
		if cap.After != "9.50" {
			t.Errorf("after = %s%%, want 9.50%%", cap.After)
		}
		if cap.Outcome != models.OutcomePass {
			t.Errorf("outcome = %s, want PASS at 9.50%%", cap.Outcome)
		}
	})
}

/* ---- helpers ------------------------------------------------------------- */

// seedPreTradePortfolio is a client and portfolio of the given risk
// tolerance, with nothing held yet.
// seedCashDeposit funds a portfolio so its NAV is measurable -- without
// this, DerivePositions and DeriveCash both read zero and every percentage
// rule correctly reports "nothing to measure against" rather than a figure,
// which is right for an empty portfolio but not what this suite is testing.
func seedCashDeposit(t *testing.T, maker, checker *models.User, portfolioID, amount, on string) {
	t.Helper()
	deposit, err := money.NumericFromString(amount)
	if err != nil {
		t.Fatalf("parse deposit: %v", err)
	}
	lines := []ledgerLine{
		{
			AccountCode: AccClientCash, AccountRole: models.RoleCash,
			Side: models.SideDebit, ValueDate: on, Currency: "KES",
			Amount: deposit, FXRate: money.NumericFromInt(1),
		},
		{
			AccountCode: AccClientContributions, AccountRole: models.RoleClientCapital,
			Side: models.SideCredit, ValueDate: on, Currency: "KES",
			Amount: deposit, FXRate: money.NumericFromInt(1),
		},
	}
	err = withLedgerTransaction(func(tx *gorm.DB) error {
		_, err := postLedgerTransaction(tx, maker, checker, PostLedgerInput{
			TransactionType: models.LedgerCashDeposit, PortfolioID: portfolioID,
			BaseCurrency: "KES", TradeDate: on, SettlementDate: on,
			Narration: "P8 pre-trade test funding", Lines: lines,
		})
		return err
	})
	if err != nil {
		t.Fatalf("seed deposit: %v", err)
	}
}

func seedPreTradePortfolio(t *testing.T, riskTolerance string, officerID int64) (portfolioID string, clientID string) {
	t.Helper()
	clientID = uuid.NewString()
	client := models.ClientProfile{
		ClientID: clientID, ClientNumber: "P8-" + clientID[:12],
		ClientType: "INDIVIDUAL", RiskTolerance: riskTolerance,
		AccountOfficerID: officerID,
	}
	if err := DB.Create(&client).Error; err != nil {
		t.Fatalf("seed client: %v", err)
	}
	portfolio := models.Portfolio{
		ID: uuid.NewString(), ClientID: clientID, Name: "P8 Pre-Trade " + riskTolerance,
		Currency: "KES", Status: "ACTIVE", PlacementAmount: 100_000_000,
	}
	if err := DB.Create(&portfolio).Error; err != nil {
		t.Fatalf("seed portfolio: %v", err)
	}
	return portfolio.ID, clientID
}

// seedPublishedFirmIPS puts a firm-wide published investment policy on file
// — step 2's "mandate in force" needs one, and nothing seeds it by default:
// a real deployment genuinely has to upload its own.
func seedPublishedFirmIPS(t *testing.T, uploaderID int64) {
	t.Helper()
	var existing models.IPSDocument
	err := DB.Where("scope = ? AND status = ?", models.IPSScopeFirm, models.IPSPublished).
		First(&existing).Error
	if err == nil {
		return
	}

	document := models.Document{
		ID: uuid.NewString(), OwnerType: models.DocumentOwnerIPS, OwnerID: uuid.NewString(),
		Category: "Investment Policy Statement", FileName: "ips.pdf", ContentType: "application/pdf",
		SizeBytes: 1, SHA256: strings.Repeat("a", 64),
		StorageKey: "test/" + uuid.NewString(), UploadedByID: uploaderID,
	}
	if err := DB.Create(&document).Error; err != nil {
		t.Fatalf("seed document: %v", err)
	}
	ips := models.IPSDocument{
		ID: uuid.NewString(), Scope: models.IPSScopeFirm, Title: "P8 Test Firm IPS",
		Version: 1, Status: models.IPSPublished, DocumentID: document.ID,
		UploadedBy: uploaderID,
	}
	if err := DB.Create(&ips).Error; err != nil {
		t.Fatalf("seed IPS: %v", err)
	}
}
