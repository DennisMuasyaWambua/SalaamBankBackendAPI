package services

// The accrual engine against a real database: the cumulative series over a
// whole period, and the distribution that has to clear it to exactly zero.
//
// The zero is the test that matters. An accrual series that leaves a residue
// on the receivable is the failure the cumulative method exists to prevent,
// and it only shows up over a run of postings — which is why this is a
// database test rather than a unit one.
//
//	ACCRUAL_DSN="host=localhost ... dbname=... sslmode=disable" \
//	    go test ./internal/services/ -run AccrualDB

import (
	"os"
	"strings"
	"testing"
	"time"

	"fundmanagementbackend/internal/models"
	"fundmanagementbackend/internal/money"

	"github.com/google/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestProfitAccrualDB(t *testing.T) {
	dsn := os.Getenv("ACCRUAL_DSN")
	if dsn == "" {
		t.Skip("ACCRUAL_DSN not set")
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
	maker := &models.User{ID: 9401, Name: "Accrual Maker", Email: "am@example.test", RoleID: role.ID}
	checker := &models.User{ID: 9402, Name: "Accrual Checker", Email: "ac@example.test", RoleID: role.ID}
	for _, user := range []*models.User{maker, checker} {
		if err := DB.Where("id = ?", user.ID).FirstOrCreate(user).Error; err != nil {
			t.Fatalf("seed user: %v", err)
		}
	}

	portfolio := models.Portfolio{
		ID: uuid.NewString(), ClientID: uuid.NewString(), ManagerID: maker.ID,
		Name: "Accrual Test Portfolio", Currency: "KES", Status: "ACTIVE",
	}
	if err := DB.Create(&portfolio).Error; err != nil {
		t.Fatalf("seed portfolio: %v", err)
	}

	// The WE-4 sukuk: 50,000,000 face at 12.5%, semi-annual on ACT/365, with
	// the period running 1 October to 31 March.
	issuer := models.Issuer{
		ID: uuid.NewString(), Name: "Accrual Issuer " + portfolio.ID[:8],
		CountryCode: "KE", Active: true,
	}
	if err := DB.Create(&issuer).Error; err != nil {
		t.Fatalf("seed issuer: %v", err)
	}
	var assetClass models.AssetClass
	if err := DB.Where("code = ?", "SUKUK").First(&assetClass).Error; err != nil {
		t.Fatalf("the SUKUK class should be seeded: %v", err)
	}
	face, rate, frequency := 50000000.0, 12.5, 2
	first := "2027-03-31"
	security := models.Security{
		ID: uuid.NewString(), Code: "ACR-" + portfolio.ID[:8], Name: "Accrual Sukuk",
		IssuerID: issuer.ID, AssetClassID: assetClass.ID, AssetClassCode: assetClass.Code,
		InstrumentType: models.InstrumentSukuk, MarketCode: models.MarketCBK,
		Currency: "KES", PriceQuotation: models.QuotationPctPar,
		FaceValue: &face, ProfitRatePct: &rate,
		DistributionFrequency: &frequency, FirstDistributionDate: &first,
		DayCountConvention: DayCountACT365,
		IFRSClassification: models.IFRSFairValueProfitLoss,
		ShariahStatus:      models.ShariahApproved,
		UniverseStatus:     models.UniverseApproved,
		CreatedByUserID:    maker.ID,
	}
	if err := DB.Create(&security).Error; err != nil {
		t.Fatalf("seed security: %v", err)
	}

	// A holding, bought on 1 October — the day the period opens.
	post := func(t *testing.T, input CaptureLedgerDraftInput) {
		t.Helper()
		draft, err := CaptureLedgerDraft(maker, input)
		if err != nil {
			t.Fatalf("capture: %v", err)
		}
		if _, err := SubmitLedgerDraft(maker, draft.ID); err != nil {
			t.Fatalf("submit: %v", err)
		}
		if _, err := ApproveLedgerDraft(checker, draft.ID, "Checked"); err != nil {
			t.Fatalf("approve: %v", err)
		}
	}
	post(t, CaptureLedgerDraftInput{
		TransactionType: models.LedgerCashDeposit, PortfolioID: portfolio.ID,
		Payload: LedgerDraftPayload{Currency: "KES", FXRate: "1",
			Amount: "60000000.00", ValueDate: "2026-10-01"},
	})
	post(t, CaptureLedgerDraftInput{
		TransactionType: models.LedgerTradeBuy, PortfolioID: portfolio.ID,
		Payload: LedgerDraftPayload{Currency: "KES", FXRate: "1",
			SecurityID: security.ID, Quantity: "50000000", UnitPrice: "1.00",
			TradeDate: "2026-10-01"},
	})

	accrueTo := func(t *testing.T, asOf string) *AccrualResult {
		t.Helper()
		report, err := RunProfitAccrual(maker, checker, AccrualRunInput{
			AsOf: asOf, PortfolioIDs: []string{portfolio.ID}, Commit: true,
		})
		if err != nil {
			t.Fatalf("accrue to %s: %v", asOf, err)
		}
		if len(report.Problems) > 0 {
			t.Fatalf("accrue to %s reported: %v", asOf, report.Problems)
		}
		for i := range report.Accruals {
			if report.Accruals[i].SecurityID == security.ID {
				return &report.Accruals[i]
			}
		}
		return nil
	}

	t.Run("a dry run posts nothing", func(t *testing.T) {
		report, err := RunProfitAccrual(maker, checker, AccrualRunInput{
			AsOf: "2026-10-31", PortfolioIDs: []string{portfolio.ID},
		})
		if err != nil {
			t.Fatalf("dry run: %v", err)
		}
		if report.Committed || report.Posted != 0 {
			t.Errorf("a dry run posted %d accruals", report.Posted)
		}
		if len(report.Accruals) == 0 {
			t.Fatal("a dry run should still work out what it would post")
		}

		accrued, err := AccruedProfitFor(portfolio.ID, security.ID, "2026-10-31")
		if err != nil {
			t.Fatalf("accrued: %v", err)
		}
		if !accrued.IsZero() {
			t.Errorf("the receivable is %s after a dry run, want nothing",
				accrued.StringFixed(money.PresentScale))
		}
	})

	t.Run("one month accrues to the cent", func(t *testing.T) {
		// 1 to 31 October is 30 days: 6,250,000 x 30/365 = 513,698.63.
		result := accrueTo(t, "2026-10-31")
		if result == nil {
			t.Fatal("nothing accrued")
		}
		if result.Days != 30 {
			t.Errorf("days = %d, want 30 (the 1st is exclusive)", result.Days)
		}
		if got := result.Cumulative.StringFixed(money.PresentScale); got != "513698.63" {
			t.Errorf("cumulative = %s, want 513698.63", got)
		}

		accrued, err := AccruedProfitFor(portfolio.ID, security.ID, "2026-10-31")
		if err != nil {
			t.Fatalf("accrued: %v", err)
		}
		if got := accrued.StringFixed(money.PresentScale); got != "513698.63" {
			t.Errorf("the receivable holds %s, want 513698.63", got)
		}
	})

	t.Run("running it again on the same date adds nothing", func(t *testing.T) {
		report, err := RunProfitAccrual(maker, checker, AccrualRunInput{
			AsOf: "2026-10-31", PortfolioIDs: []string{portfolio.ID}, Commit: true,
		})
		if err != nil {
			t.Fatalf("rerun: %v", err)
		}
		if report.Posted != 0 {
			t.Errorf("a rerun posted %d accruals, want 0", report.Posted)
		}
		accrued, _ := AccruedProfitFor(portfolio.ID, security.ID, "2026-10-31")
		if got := accrued.StringFixed(money.PresentScale); got != "513698.63" {
			t.Errorf("the receivable moved to %s on a rerun", got)
		}
	})

	t.Run("the series is exact at every date, not just the end", func(t *testing.T) {
		// Daily to the end of November. The cumulative figure has to be
		// right on every one of them, which a rounded daily amount would not
		// manage.
		for day := 1; day <= 30; day++ {
			asOf := time.Date(2026, time.November, day, 0, 0, 0, 0, time.UTC).
				Format(dateLayout)
			accrueTo(t, asOf)

			elapsed := 30 + day // 30 days of October, plus November so far
			expected, err := money.Parse("6250000.00", "KES")
			if err != nil {
				t.Fatalf("parse: %v", err)
			}
			want, err := expected.ProRate(
				money.NumericFromInt(int64(elapsed)), money.NumericFromInt(365))
			if err != nil {
				t.Fatalf("prorate: %v", err)
			}

			accrued, err := AccruedProfitFor(portfolio.ID, security.ID, asOf)
			if err != nil {
				t.Fatalf("accrued: %v", err)
			}
			if got, target := accrued.StringFixed(money.PresentScale),
				want.Money().Number.StringFixed(money.PresentScale); got != target {
				t.Fatalf("on %s the receivable holds %s, want %s (%d days)",
					asOf, got, target, elapsed)
			}
		}
	})

	t.Run("the whole book still balances", func(t *testing.T) {
		balance, err := DeriveTrialBalance(portfolio.ID, "2027-12-31")
		if err != nil {
			t.Fatalf("trial balance: %v", err)
		}
		if !balance.Balanced {
			t.Errorf("the book is out by %s after accruing",
				balance.Difference.StringFixed(money.PresentScale))
		}
	})

	t.Run("the distribution clears the receivable to exactly zero", func(t *testing.T) {
		// Accrue the period out to its end, then pay it.
		accrueTo(t, "2027-03-31")

		var state models.AccrualState
		err := DB.Where("portfolio_id = ? AND security_id = ?", portfolio.ID, security.ID).
			First(&state).Error
		if err != nil {
			t.Fatalf("read the accrual state: %v", err)
		}

		// The full period is 1 October to 31 March — 181 days of 6,250,000,
		// which is 3,099,315.07. Withholding at 15% on the gross.
		accruedAtEnd, err := AccruedProfitFor(portfolio.ID, security.ID, "2027-03-31")
		if err != nil {
			t.Fatalf("accrued: %v", err)
		}
		if got := accruedAtEnd.StringFixed(money.PresentScale); got != "3099315.07" {
			t.Errorf("the period accrued %s, want 3099315.07", got)
		}

		withholding := "464897.26"
		net := "2634417.81"
		posted, err := DistributeProfit(maker, checker, DistributeProfitInput{
			PortfolioID: portfolio.ID, SecurityID: security.ID,
			PeriodStart: normaliseDate(state.PeriodStart), PayDate: "2027-03-31",
			NetReceived: net, Withholding: withholding,
		})
		if err != nil {
			t.Fatalf("distribute: %v", err)
		}
		if posted.TransactionType != models.LedgerProfitDistribution {
			t.Errorf("posted a %s, want a distribution", posted.TransactionType)
		}

		// The figure this whole design exists for.
		after, err := AccruedProfitFor(portfolio.ID, security.ID, "2027-03-31")
		if err != nil {
			t.Fatalf("accrued: %v", err)
		}
		if !after.IsZero() {
			t.Errorf("the receivable holds %s after the distribution, want exactly zero",
				after.StringFixed(money.PresentScale))
		}

		balance, err := DeriveTrialBalance(portfolio.ID, "2027-12-31")
		if err != nil {
			t.Fatalf("trial balance: %v", err)
		}
		if !balance.Balanced {
			t.Errorf("the book is out by %s after the distribution",
				balance.Difference.StringFixed(money.PresentScale))
		}
	})

	t.Run("a settled period is never accrued again", func(t *testing.T) {
		report, err := RunProfitAccrual(maker, checker, AccrualRunInput{
			AsOf: "2027-03-31", PortfolioIDs: []string{portfolio.ID}, Commit: true,
		})
		if err != nil {
			t.Fatalf("accrue: %v", err)
		}
		for _, accrual := range report.Accruals {
			if accrual.SecurityID == security.ID && !accrual.Delta.IsZero() {
				t.Errorf("a settled period accrued another %s",
					accrual.Delta.StringFixed(money.PresentScale))
			}
		}
		after, _ := AccruedProfitFor(portfolio.ID, security.ID, "2027-03-31")
		if !after.IsZero() {
			t.Errorf("the receivable reopened at %s", after.StringFixed(money.PresentScale))
		}
	})

	t.Run("paying the same period twice is refused", func(t *testing.T) {
		var state models.AccrualState
		DB.Where("portfolio_id = ? AND security_id = ?", portfolio.ID, security.ID).
			First(&state)
		_, err := DistributeProfit(maker, checker, DistributeProfitInput{
			PortfolioID: portfolio.ID, SecurityID: security.ID,
			PeriodStart: normaliseDate(state.PeriodStart), PayDate: "2027-03-31",
			NetReceived: "2634417.81", Withholding: "464897.26",
		})
		if err == nil {
			t.Fatal("distributing a settled period twice should be refused")
		}
	})

	t.Run("an instrument that pays nothing is not a problem", func(t *testing.T) {
		// A cash-like security with no schedule: skipped silently, not
		// reported as a gap in the master.
		plain := security
		plain.ID = uuid.NewString()
		plain.Code = "PLAIN-" + portfolio.ID[:8]
		plain.DistributionFrequency = nil
		plain.FirstDistributionDate = nil
		plain.ProfitRatePct = nil
		if err := DB.Create(&plain).Error; err != nil {
			t.Fatalf("seed: %v", err)
		}
		post(t, CaptureLedgerDraftInput{
			TransactionType: models.LedgerTradeBuy, PortfolioID: portfolio.ID,
			Payload: LedgerDraftPayload{Currency: "KES", FXRate: "1",
				SecurityID: plain.ID, Quantity: "1000", UnitPrice: "100.00",
				TradeDate: "2026-10-01"},
		})

		report, err := RunProfitAccrual(maker, checker, AccrualRunInput{
			AsOf: "2026-11-30", PortfolioIDs: []string{portfolio.ID},
		})
		if err != nil {
			t.Fatalf("accrue: %v", err)
		}
		for _, problem := range report.Problems {
			if strings.Contains(problem, plain.Code) {
				t.Errorf("a non-paying instrument was reported as a problem: %s", problem)
			}
		}
	})
}
