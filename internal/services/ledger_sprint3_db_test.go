package services

// Positions, the two bases, the cache and the control that proves it.
// Against a real database, because what is being tested is whether a cache
// and a book of record can be shown to agree — which is not a question a
// fake can answer.
//
//	SPRINT3_DSN="host=localhost ... dbname=... sslmode=disable" \
//	    go test ./internal/services/ -run Sprint3DB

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

func TestLedgerSprint3DB(t *testing.T) {
	dsn := os.Getenv("SPRINT3_DSN")
	if dsn == "" {
		t.Skip("SPRINT3_DSN not set")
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
	maker := &models.User{ID: 9101, Name: "S3 Maker", Email: "s3maker@example.test", RoleID: role.ID}
	checker := &models.User{ID: 9102, Name: "S3 Checker", Email: "s3checker@example.test", RoleID: role.ID}
	for _, user := range []*models.User{maker, checker} {
		if err := DB.Where("id = ?", user.ID).FirstOrCreate(user).Error; err != nil {
			t.Fatalf("seed user: %v", err)
		}
	}

	portfolio := uuid.NewString()
	security := seedTradeableSecurity(t, maker, portfolio)

	post := func(t *testing.T, input CaptureLedgerDraftInput) *models.LedgerTransaction {
		t.Helper()
		draft, err := CaptureLedgerDraft(maker, input)
		if err != nil {
			t.Fatalf("capture: %v", err)
		}
		if _, err := SubmitLedgerDraft(maker, draft.ID); err != nil {
			t.Fatalf("submit: %v", err)
		}
		posted, err := ApproveLedgerDraft(checker, draft.ID, "Checked")
		if err != nil {
			t.Fatalf("approve: %v", err)
		}
		return posted
	}

	// Fund it, then buy on the 2nd settling the 3rd.
	post(t, CaptureLedgerDraftInput{
		TransactionType: models.LedgerCashDeposit, PortfolioID: portfolio,
		Payload: LedgerDraftPayload{Currency: "KES", FXRate: "1",
			Amount: "1000000.00", ValueDate: "2026-11-02"},
	})
	post(t, CaptureLedgerDraftInput{
		TransactionType: models.LedgerTradeBuy, PortfolioID: portfolio,
		Payload: LedgerDraftPayload{Currency: "KES", FXRate: "1",
			SecurityID: security.ID, Quantity: "1000", UnitPrice: "100.00",
			TradeDate: "2026-11-02"},
	})

	t.Run("the two bases answer different questions", func(t *testing.T) {
		// On the trade date the holding exists: the deal is done.
		onTrade, err := DerivePositions(portfolio, "2026-11-02", BasisTradeDate)
		if err != nil {
			t.Fatalf("derive on trade basis: %v", err)
		}
		if len(onTrade) != 1 {
			t.Fatalf("trade basis returned %d positions, want 1", len(onTrade))
		}
		if got := onTrade[0].Quantity.StringFixed(2); got != "1000.00" {
			t.Errorf("trade basis quantity = %s, want 1000.00", got)
		}

		// On the settlement basis it does not: nothing has moved yet. This is
		// the distinction a custodian reconciliation turns on.
		onSettlement, err := DerivePositions(portfolio, "2026-11-02", BasisSettlementDate)
		if err != nil {
			t.Fatalf("derive on settlement basis: %v", err)
		}
		if len(onSettlement) != 0 {
			t.Errorf("settlement basis returned %d positions on the trade date, want 0",
				len(onSettlement))
		}

		// By the settlement date, both agree.
		settled, err := DerivePositions(portfolio, "2026-11-03", BasisSettlementDate)
		if err != nil {
			t.Fatalf("derive: %v", err)
		}
		if len(settled) != 1 || settled[0].Quantity.StringFixed(2) != "1000.00" {
			t.Errorf("settlement basis on the settlement date = %+v, want 1,000 held", settled)
		}
	})

	t.Run("the position carries the security it belongs to", func(t *testing.T) {
		positions, err := DerivePositions(portfolio, "2026-11-02", BasisTradeDate)
		if err != nil {
			t.Fatalf("derive: %v", err)
		}
		if positions[0].SecurityCode != security.Code {
			t.Errorf("security code = %q, want %q", positions[0].SecurityCode, security.Code)
		}
		if positions[0].AssetClassCode != "SUKUK" {
			t.Errorf("asset class = %q, want SUKUK", positions[0].AssetClassCode)
		}
		if positions[0].Lines == 0 {
			t.Error("the position should say how many lines it was replayed from")
		}
	})

	t.Run("the trial balance is zero", func(t *testing.T) {
		balance, err := DeriveTrialBalance(portfolio, "2026-11-30")
		if err != nil {
			t.Fatalf("trial balance: %v", err)
		}
		if !balance.Balanced {
			t.Errorf("the book does not balance: difference %s",
				balance.Difference.StringFixed(money.PresentScale))
		}
		if len(balance.Accounts) == 0 {
			t.Error("the trial balance should list the accounts behind it")
		}
		for _, account := range balance.Accounts {
			if account.AccountName == "" {
				t.Errorf("%s has no name — the chart lookup failed", account.AccountCode)
			}
		}
	})

	t.Run("a rebuild makes the cache match the ledger", func(t *testing.T) {
		rebuild, err := RebuildPositions("2026-11-02", BasisTradeDate)
		if err != nil {
			t.Fatalf("rebuild: %v", err)
		}
		if rebuild.Positions == 0 {
			t.Fatal("the rebuild cached nothing")
		}

		verify, err := VerifyMaterialisation("2026-11-02", BasisTradeDate)
		if err != nil {
			t.Fatalf("verify: %v", err)
		}
		if verify.Divergences != 0 {
			t.Errorf("a freshly rebuilt cache diverged: %+v", verify.Detail)
		}
		if verify.Agreed == 0 {
			t.Error("the verification agreed on nothing, so it checked nothing")
		}
	})

	t.Run("the control catches a figure that has been tampered with", func(t *testing.T) {
		// The cache has no immutability guard — it is a cache. So this is
		// exactly the failure the control exists to catch.
		err := DB.Model(&models.PositionSnapshot{}).
			Where("portfolio_id = ? AND as_of = ? AND basis = ?",
				portfolio, "2026-11-02", BasisTradeDate).
			Update("quantity", "999.00000000").Error
		if err != nil {
			t.Fatalf("tamper: %v", err)
		}

		verify, err := VerifyMaterialisation("2026-11-02", BasisTradeDate)
		if err != nil {
			t.Fatalf("verify: %v", err)
		}
		if verify.Divergences != 1 {
			t.Fatalf("divergences = %d, want 1", verify.Divergences)
		}
		if verify.Detail[0].Status != models.MaterialisationDiverged {
			t.Errorf("status = %s, want DIVERGED", verify.Detail[0].Status)
		}
		if got := verify.Detail[0].DerivedQuantity.StringFixed(2); got != "1000.00" {
			t.Errorf("the control should report the ledger figure, got %s", got)
		}

		// And it is readable as an open divergence, which is what the day
		// close will gate on.
		open, err := OpenPositionDivergences("2026-11-02")
		if err != nil {
			t.Fatalf("open divergences: %v", err)
		}
		if len(open) != 1 {
			t.Errorf("open divergences = %d, want 1", len(open))
		}
		if open[0].PortfolioName == "" && open[0].SecurityCode == "" {
			t.Error("a divergence should name something a person can act on")
		}
	})

	t.Run("a rebuild clears the divergence", func(t *testing.T) {
		if _, err := RebuildPositions("2026-11-02", BasisTradeDate); err != nil {
			t.Fatalf("rebuild: %v", err)
		}
		verify, err := VerifyMaterialisation("2026-11-02", BasisTradeDate)
		if err != nil {
			t.Fatalf("verify: %v", err)
		}
		if verify.Divergences != 0 {
			t.Errorf("divergences after rebuild = %d, want 0", verify.Divergences)
		}

		open, err := OpenPositionDivergences("2026-11-02")
		if err != nil {
			t.Fatalf("open divergences: %v", err)
		}
		if len(open) != 0 {
			t.Errorf("%d divergences still open after a clean verification", len(open))
		}
	})

	t.Run("the control catches a position missing from the cache", func(t *testing.T) {
		if err := DB.Where("portfolio_id = ? AND as_of = ? AND basis = ?",
			portfolio, "2026-11-02", BasisTradeDate).
			Delete(&models.PositionSnapshot{}).Error; err != nil {
			t.Fatalf("delete: %v", err)
		}

		verify, err := VerifyMaterialisation("2026-11-02", BasisTradeDate)
		if err != nil {
			t.Fatalf("verify: %v", err)
		}
		if verify.Divergences != 1 || verify.Detail[0].Status != models.MaterialisationMissing {
			t.Errorf("want one MISSING divergence, got %d: %+v",
				verify.Divergences, verify.Detail)
		}
	})

	t.Run("the control catches a cached position the ledger does not have", func(t *testing.T) {
		phantom := models.PositionSnapshot{
			PortfolioID: portfolio, SecurityID: uuid.NewString(),
			AsOf: "2026-11-02", Basis: BasisTradeDate,
			Quantity: dec(t, "50"), CostBase: dec(t, "5000.00"),
			SourceWatermark: 1, DerivedAt: time.Now(),
		}
		if err := DB.Create(&phantom).Error; err != nil {
			t.Fatalf("seed phantom: %v", err)
		}

		verify, err := VerifyMaterialisation("2026-11-02", BasisTradeDate)
		if err != nil {
			t.Fatalf("verify: %v", err)
		}
		found := false
		for _, divergence := range verify.Detail {
			if divergence.Status == models.MaterialisationOrphaned {
				found = true
			}
		}
		if !found {
			t.Errorf("want an ORPHANED divergence, got %+v", verify.Detail)
		}

		// Tidy up, and confirm a rebuild removes it.
		if _, err := RebuildPositions("2026-11-02", BasisTradeDate); err != nil {
			t.Fatalf("rebuild: %v", err)
		}
		verify, err = VerifyMaterialisation("2026-11-02", BasisTradeDate)
		if err != nil {
			t.Fatalf("verify: %v", err)
		}
		if verify.Divergences != 0 {
			t.Errorf("a rebuild should have removed the phantom, got %+v", verify.Detail)
		}
	})

	t.Run("the parity report separates unmigrated from disagreeing", func(t *testing.T) {
		report, err := CompareDerivedToLegacy("2026-11-30")
		if err != nil {
			t.Fatalf("parity: %v", err)
		}

		// This test's portfolio is not on the portfolios table at all — it is
		// a bare id — so the report covers whatever the database holds. What
		// matters is the shape of the answer.
		for _, line := range report.Lines {
			if !line.InLedger && line.Reason == "" {
				t.Error("an unmigrated portfolio should say so")
			}
			if line.InLedger && !line.Matched && line.Reason == "" {
				t.Error("a disagreement should say what disagrees")
			}
		}
		// A report over portfolios with no ledger entries must not read as a
		// pass: that is how a migration gets signed off before it has run.
		if report.Matched == 0 && report.Clean {
			t.Error("a report with nothing migrated should not be clean")
		}
	})
}

// seedTradeableSecurity puts an approved sukuk on the master for a test.
func seedTradeableSecurity(t *testing.T, actor *models.User, suffix string) models.Security {
	t.Helper()
	issuer := models.Issuer{
		ID: uuid.NewString(), Name: "S3 Issuer " + suffix[:8],
		CountryCode: "KE", Active: true,
	}
	if err := DB.Create(&issuer).Error; err != nil {
		t.Fatalf("seed issuer: %v", err)
	}
	var assetClass models.AssetClass
	if err := DB.Where("code = ?", "SUKUK").First(&assetClass).Error; err != nil {
		t.Fatalf("the SUKUK asset class should be seeded: %v", err)
	}
	security := models.Security{
		ID: uuid.NewString(), Code: "S3-" + suffix[:8], Name: "Sprint 3 Sukuk",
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
	return security
}
