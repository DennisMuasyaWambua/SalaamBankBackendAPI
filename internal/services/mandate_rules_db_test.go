package services

// The related-party cap, measured firm-wide — Sprint 8 of
// docs/PHASE_3_4_SPEC.md, §5.2, and the fix it made necessary: the rule as
// seeded in Sprint 7 carries no scope_key (it means "every related party,
// against the whole firm"), and the per-portfolio evaluator's issuer-cap path
// read that as "the issuer whose id is the empty string" — which matches
// nothing, so the cap silently measured 0% on every portfolio, always. A
// related party could have sat at 40% of the firm's AUM and the gate would
// never have fired.
//
// Against a real database, because what is being tested is an aggregate
// across portfolios' stored valuations, which a fake cannot hold.
//
//	MANDATE_DSN="host=localhost ... dbname=... sslmode=disable" \
//	    go test ./internal/services/ -run MandateRulesDB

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

func TestMandateRulesDB(t *testing.T) {
	dsn := os.Getenv("MANDATE_DSN")
	if dsn == "" {
		t.Skip("MANDATE_DSN not set")
	}

	database, err := gorm.Open(postgres.Open(dsn), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	DB = database
	invalidateChartCache()

	var role models.Role
	if err := DB.Where("name = ?", RoleFinanceManager).First(&role).Error; err != nil {
		t.Fatalf("roles should be seeded: %v", err)
	}
	actor := &models.User{ID: 9601, Name: "P8 Actor", Email: "p8actor@example.test", RoleID: role.ID}
	if err := DB.Where("id = ?", actor.ID).FirstOrCreate(actor).Error; err != nil {
		t.Fatalf("seed user: %v", err)
	}

	// One related-party issuer and one security of theirs, shared by every
	// sub-test below — only the valuation lines that hold it change.
	issuer := models.Issuer{
		ID: uuid.NewString(), Name: "P8 Related Party " + uuid.NewString()[:8], CountryCode: "KE",
		Active: true, IsRelatedParty: true, RelatedPartyNote: "A director's own holding company",
	}
	if err := DB.Create(&issuer).Error; err != nil {
		t.Fatalf("seed issuer: %v", err)
	}
	var assetClass models.AssetClass
	if err := DB.Where("code = ?", "SUKUK").First(&assetClass).Error; err != nil {
		t.Fatalf("the SUKUK asset class should be seeded: %v", err)
	}
	security := models.Security{
		ID: uuid.NewString(), Code: "P8-RP-" + uuid.NewString()[:8], Name: "P8 Related Party Sukuk",
		IssuerID: issuer.ID, AssetClassID: assetClass.ID, AssetClassCode: assetClass.Code,
		InstrumentType: models.InstrumentSukuk, MarketCode: models.MarketCBK,
		Currency: "KES", PriceQuotation: models.QuotationUnit,
		IFRSClassification: models.IFRSFairValueProfitLoss,
		ShariahStatus:      models.ShariahApproved,
		UniverseStatus:     models.UniverseApproved,
		CreatedByUserID:    actor.ID,
	}
	if err := DB.Create(&security).Error; err != nil {
		t.Fatalf("seed security: %v", err)
	}

	// Two portfolios, 60m and 40m NAV, so the firm total is a clean
	// 100,000,000.00 and the related-party exposure splits across both —
	// proving the measure sums the whole firm rather than reading one
	// portfolio's slice of it.
	portfolioA := seedBareValuationPortfolio(t, "P8 Firm-Wide A")
	portfolioB := seedBareValuationPortfolio(t, "P8 Firm-Wide B")

	// The real rule, not a second one of the test's own: EnsureMandateRulesSeeded
	// already lays this down on boot (Sprint 7), and its idempotency guard
	// matches on rule_type+scope alone — a test that created its own copy
	// here would leave two firm-wide related-party rules in force at once,
	// each raising its own breach, and "the sweep raises it once" would look
	// broken for a reason that has nothing to do with the sweep.
	EnsureMandateRulesSeeded()
	var rule models.MandateRule
	if err := DB.Where("rule_type = ? AND scope = ?",
		models.RuleRelatedPartyCap, models.MandateScopeFirm).First(&rule).Error; err != nil {
		t.Fatalf("the related-party cap should already be seeded: %v", err)
	}

	// §5.2: pct_of_aum > 10.0000 blocks; exactly 10.0000 does not. The three
	// values the spec's own compliance test matrix names.
	cases := []struct {
		name          string
		asOf          string
		exposureA     string
		exposureB     string
		wantMeasured  string
		wantPassed    bool
	}{
		// Dates chosen clear of every other *_db_test.go file's own dates: a
		// firm-wide measure sums every portfolio valued on the date across
		// the whole database, so a suite run in the same process as this one
		// that happened to value its own portfolio on the same day would be
		// silently pulled into this test's denominator (and this test into
		// theirs) — a hazard that did not exist before the firm-wide fix,
		// because nothing here used to sum across tests at all.
		{"9.9999 percent passes", "2026-02-10", "6000000.00", "3999900.00", "9.9999", true},
		{"exactly 10.0000 percent passes", "2026-02-11", "6000000.00", "4000000.00", "10.0000", true},
		{"10.0001 percent fails", "2026-02-12", "6000000.00", "4000100.00", "10.0001", false},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			seedRelatedPartyValuation(t, portfolioA, security.ID, c.asOf, "60000000.00", c.exposureA)
			seedRelatedPartyValuation(t, portfolioB, security.ID, c.asOf, "40000000.00", c.exposureB)

			value, label, found, err := measureFirmWideRule(rule, c.asOf)
			if err != nil {
				t.Fatalf("measure: %v", err)
			}
			if !found {
				t.Fatalf("measure reported unmeasurable: %s", label)
			}
			if got := value.StringFixed(4); got != c.wantMeasured {
				t.Errorf("measured = %s%%, want %s%%", got, c.wantMeasured)
			}

			result := evaluateRule(rule, nil, nil, nil, c.asOf)
			if result.Passed != c.wantPassed {
				t.Errorf("passed = %v, want %v (detail: %s)", result.Passed, c.wantPassed, result.Detail)
			}
		})
	}

	// The dedup fix: sweeping both portfolios on the failing date must raise
	// exactly one firm-level breach, not one per portfolio.
	t.Run("the sweep raises the firm-wide breach once, not per portfolio", func(t *testing.T) {
		const failingDate = "2026-02-12"
		report, err := RunMandateSweep(actor, failingDate, []string{portfolioA, portfolioB})
		if err != nil {
			t.Fatalf("sweep: %v", err)
		}
		if report.Breaches != 1 {
			t.Fatalf("breaches raised = %d, want exactly 1 for one firm-wide failure", report.Breaches)
		}

		var breaches []models.MandateBreach
		if err := DB.Where("mandate_rule_id = ? AND as_of = ?", rule.ID, failingDate).
			Find(&breaches).Error; err != nil {
			t.Fatalf("list: %v", err)
		}
		if len(breaches) != 1 {
			t.Fatalf("stored breaches = %d, want 1", len(breaches))
		}
		if breaches[0].PortfolioID != nil {
			t.Errorf("portfolio_id = %v, want NULL — this is the firm's own breach, not one portfolio's",
				*breaches[0].PortfolioID)
		}

		// Run twice more and confirm it still is not duplicated, from either
		// the same sweep call or a second one.
		again, err := RunMandateSweep(actor, failingDate, []string{portfolioA, portfolioB})
		if err != nil {
			t.Fatalf("second sweep: %v", err)
		}
		if again.Breaches != 0 || again.Existing != 1 {
			t.Errorf("a repeat sweep raised %d and found %d existing, want 0 and 1",
				again.Breaches, again.Existing)
		}
	})
}

// seedBareValuationPortfolio is a portfolio with no holdings of its own —
// this suite writes PortfolioValuation rows directly rather than through
// RunPortfolioValuation, since what is under test is measureFirmWideRule's
// arithmetic over stored valuations, not the pricing pipeline that produces
// them.
func seedBareValuationPortfolio(t *testing.T, name string) string {
	t.Helper()
	portfolio := models.Portfolio{
		ID: uuid.NewString(), Name: name, Currency: "KES",
		Status: "ACTIVE", PlacementAmount: 1,
	}
	if err := DB.Create(&portfolio).Error; err != nil {
		t.Fatalf("seed portfolio: %v", err)
	}
	return portfolio.ID
}

// seedRelatedPartyValuation writes one portfolio's valuation directly: a NAV
// and a single line for the related-party security, at the market value the
// test case calls for.
func seedRelatedPartyValuation(t *testing.T, portfolioID, securityID, asOf, nav, exposure string) {
	t.Helper()
	navAmount, err := money.NumericFromString(nav)
	if err != nil {
		t.Fatalf("parse nav: %v", err)
	}
	exposureAmount, err := money.NumericFromString(exposure)
	if err != nil {
		t.Fatalf("parse exposure: %v", err)
	}

	valuation := models.PortfolioValuation{
		ID: uuid.NewString(), PortfolioID: portfolioID, AsOf: asOf,
		BaseCurrency: "KES", Status: models.PortfolioValuationDraft,
		InvestmentsMarketValue: exposureAmount, NetAssetValue: navAmount,
		EngineVersion: ValuationEngineVersion,
		InputsSHA256:  "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		ComputedAt:    time.Now(),
	}
	line := models.PortfolioValuationLine{
		ValuationID: valuation.ID, SecurityID: securityID,
		Quantity: money.NumericFromInt(1), MarketValue: exposureAmount,
		Currency: "KES", FXRate: money.NumericFromInt(1),
		MarketValueBase: exposureAmount,
	}

	err = DB.Transaction(func(tx *gorm.DB) error {
		// Supersede whatever this date already carries for this portfolio —
		// three sub-tests reuse the same two portfolios across three dates,
		// so this only ever matters within a single rerun of the suite.
		if err := tx.Model(&models.PortfolioValuation{}).
			Where("portfolio_id = ? AND as_of = ? AND status <> ?",
				portfolioID, asOf, models.PortfolioValuationSuperseded).
			Update("status", models.PortfolioValuationSuperseded).Error; err != nil {
			return err
		}
		if err := tx.Create(&valuation).Error; err != nil {
			return err
		}
		return tx.Create(&line).Error
	})
	if err != nil {
		t.Fatalf("seed valuation: %v", err)
	}
}
