package services

// The whole way in, end to end: capture a draft, hand it to a checker, post
// it, settle it, sell out of it, reverse something. Against a real database,
// because the invariants that matter most here are the database's.
//
//	LIFECYCLE_DSN="host=localhost ... dbname=... sslmode=disable" \
//	    go test ./internal/services/ -run LifecycleDB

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

func TestLedgerLifecycleDB(t *testing.T) {
	dsn := os.Getenv("LIFECYCLE_DSN")
	if dsn == "" {
		t.Skip("LIFECYCLE_DSN not set")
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

	// Two people, because nothing in this flow can be done by one. A user
	// needs a role: the table has a foreign key to it.
	var role models.Role
	if err := DB.Where("name = ?", RoleFinanceManager).First(&role).Error; err != nil {
		t.Fatalf("the roles should be seeded: %v", err)
	}
	maker := &models.User{ID: 9001, Name: "Capture Clerk",
		Email: "maker@example.test", RoleID: role.ID}
	checker := &models.User{ID: 9002, Name: "Finance Manager",
		Email: "checker@example.test", RoleID: role.ID}
	for _, user := range []*models.User{maker, checker} {
		if err := DB.Where("id = ?", user.ID).FirstOrCreate(user).Error; err != nil {
			t.Fatalf("seed user: %v", err)
		}
	}

	portfolio := uuid.NewString()

	// An issuer and an approved sukuk to trade.
	issuer := models.Issuer{
		ID: uuid.NewString(), Name: "Lifecycle Test Issuer " + portfolio[:8],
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
		ID: uuid.NewString(), Code: "LC-" + portfolio[:8], Name: "Lifecycle Sukuk",
		IssuerID: issuer.ID, AssetClassID: assetClass.ID, AssetClassCode: assetClass.Code,
		InstrumentType: models.InstrumentSukuk, MarketCode: models.MarketCBK,
		Currency: "KES", PriceQuotation: models.QuotationUnit,
		IFRSClassification: models.IFRSFairValueProfitLoss,
		ShariahStatus:      models.ShariahApproved,
		UniverseStatus:     models.UniverseApproved,
		CreatedByUserID:    maker.ID,
	}
	if err := DB.Create(&security).Error; err != nil {
		t.Fatalf("seed security: %v", err)
	}

	// Walks a draft from capture to posted, which is the only way in.
	postThrough := func(t *testing.T, input CaptureLedgerDraftInput) *models.LedgerTransaction {
		t.Helper()
		draft, err := CaptureLedgerDraft(maker, input)
		if err != nil {
			t.Fatalf("capture: %v", err)
		}
		if !draft.Balanced {
			t.Fatalf("the preview does not balance: %s", draft.Problem)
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

	t.Run("a deposit funds the portfolio", func(t *testing.T) {
		posted := postThrough(t, CaptureLedgerDraftInput{
			TransactionType: models.LedgerCashDeposit,
			PortfolioID:     portfolio,
			Payload: LedgerDraftPayload{
				Currency: "KES", FXRate: "1", Amount: "10000000.00",
				ValueDate: "2026-11-02", Narration: "Opening contribution",
			},
		})
		if posted.EnteredByUserID != maker.ID || posted.ApprovedByUserID != checker.ID {
			t.Error("the entry should name both the maker and the checker")
		}

		cash, err := PortfolioCash(portfolio, "2026-11-02")
		if err != nil {
			t.Fatalf("cash: %v", err)
		}
		if len(cash) != 1 || cash[0].Settled.StringFixed(money.PresentScale) != "10000000.00" {
			t.Fatalf("settled cash = %+v, want 10,000,000.00", cash)
		}
	})

	t.Run("a draft cannot be posted by whoever captured it", func(t *testing.T) {
		draft, err := CaptureLedgerDraft(maker, CaptureLedgerDraftInput{
			TransactionType: models.LedgerCashDeposit, PortfolioID: portfolio,
			Payload: LedgerDraftPayload{Currency: "KES", FXRate: "1",
				Amount: "1000.00", ValueDate: "2026-11-02"},
		})
		if err != nil {
			t.Fatalf("capture: %v", err)
		}
		if _, err := SubmitLedgerDraft(maker, draft.ID); err != nil {
			t.Fatalf("submit: %v", err)
		}
		if _, err := ApproveLedgerDraft(maker, draft.ID, "Approving my own"); err == nil {
			t.Fatal("the maker should not be able to approve their own draft")
		}
		if _, err := WithdrawLedgerDraft(maker, draft.ID); err != nil {
			t.Fatalf("withdraw: %v", err)
		}
	})

	t.Run("a withdrawal cannot exceed settled cash", func(t *testing.T) {
		_, err := CaptureLedgerDraft(maker, CaptureLedgerDraftInput{
			TransactionType: models.LedgerCashWithdrawal, PortfolioID: portfolio,
			Payload: LedgerDraftPayload{Currency: "KES", FXRate: "1",
				Amount: "99000000.00", ValueDate: "2026-11-02"},
		})
		if err == nil {
			t.Fatal("withdrawing more than is settled should be refused")
		}
		if !strings.Contains(err.Error(), "settled") {
			t.Errorf("error = %v, want the settled-cash message", err)
		}
	})

	var buy *models.LedgerTransaction
	t.Run("a purchase derives its settlement date from the calendar", func(t *testing.T) {
		buy = postThrough(t, CaptureLedgerDraftInput{
			TransactionType: models.LedgerTradeBuy, PortfolioID: portfolio,
			Payload: LedgerDraftPayload{
				Currency: "KES", FXRate: "1", SecurityID: security.ID,
				Quantity: "1000", UnitPrice: "100.00", Costs: "1500.00",
				TradeDate: "2026-11-02", Narration: "Buy 1,000 at 100.00",
			},
		})

		// Sukuk on the CBK settle T+1: Monday 2 November to Tuesday the 3rd.
		if normaliseDate(buy.SettlementDate) != "2026-11-03" {
			t.Errorf("settlement date = %s, want 2026-11-03 (T+1 from the calendar)",
				normaliseDate(buy.SettlementDate))
		}

		// The holding is there on the trade date; the cash has not moved.
		holding, err := holdingAsAt(portfolio, security.ID, "2026-11-02")
		if err != nil {
			t.Fatalf("holding: %v", err)
		}
		if got := holding.Quantity.StringFixed(2); got != "1000.00" {
			t.Errorf("quantity on the trade date = %s, want 1000.00", got)
		}
		if got := holding.CostBase.StringFixed(money.PresentScale); got != "100000.00" {
			t.Errorf("cost base = %s, want 100000.00 (FVTPL expenses the cost)", got)
		}

		cash, err := PortfolioCash(portfolio, "2026-11-02")
		if err != nil {
			t.Fatalf("cash: %v", err)
		}
		if got := cash[0].Settled.StringFixed(money.PresentScale); got != "10000000.00" {
			t.Errorf("settled cash on the trade date = %s; a trade must not move cash", got)
		}
		if got := cash[0].Payable.StringFixed(money.PresentScale); got != "101500.00" {
			t.Errorf("unsettled payable = %s, want 101500.00", got)
		}
	})

	t.Run("settlement moves the cash and clears the payable", func(t *testing.T) {
		postThrough(t, CaptureLedgerDraftInput{
			TransactionType: models.LedgerTradeSettlement, PortfolioID: portfolio,
			Payload: LedgerDraftPayload{
				Currency: "KES", FXRate: "1", SettlesTransactionID: buy.ID,
			},
		})

		cash, err := PortfolioCash(portfolio, "2026-11-03")
		if err != nil {
			t.Fatalf("cash: %v", err)
		}
		if got := cash[0].Settled.StringFixed(money.PresentScale); got != "9898500.00" {
			t.Errorf("settled cash after settlement = %s, want 9898500.00", got)
		}
		if !cash[0].Payable.IsZero() {
			t.Errorf("the payable should be cleared, got %s",
				cash[0].Payable.StringFixed(money.PresentScale))
		}

		// Settling the same trade twice would leave the bridge account
		// carrying a negative balance for ever.
		if _, err := CaptureLedgerDraft(maker, CaptureLedgerDraftInput{
			TransactionType: models.LedgerTradeSettlement, PortfolioID: portfolio,
			Payload: LedgerDraftPayload{Currency: "KES", FXRate: "1",
				SettlesTransactionID: buy.ID},
		}); err == nil {
			t.Error("settling the same trade twice should be refused")
		}
	})

	t.Run("a sale relieves cost proportionally and books the gain", func(t *testing.T) {
		// 400 of 1,000 at 120.00. Cost relieved is 100,000 x 400/1000 =
		// 40,000; consideration is 48,000; so the gain is 8,000.
		posted := postThrough(t, CaptureLedgerDraftInput{
			TransactionType: models.LedgerTradeSell, PortfolioID: portfolio,
			Payload: LedgerDraftPayload{
				Currency: "KES", FXRate: "1", SecurityID: security.ID,
				Quantity: "400", UnitPrice: "120.00", Costs: "0",
				TradeDate: "2026-11-04",
			},
		})

		var gain money.Numeric
		for _, line := range posted.Lines {
			if line.AccountCode == AccClientRealisedGain {
				gain = line.Amount
			}
		}
		if got := gain.StringFixed(money.PresentScale); got != "8000.00" {
			t.Errorf("realised gain = %s, want 8000.00", got)
		}

		holding, err := holdingAsAt(portfolio, security.ID, "2026-11-04")
		if err != nil {
			t.Fatalf("holding: %v", err)
		}
		if got := holding.Quantity.StringFixed(2); got != "600.00" {
			t.Errorf("quantity after the sale = %s, want 600.00", got)
		}
		if got := holding.CostBase.StringFixed(money.PresentScale); got != "60000.00" {
			t.Errorf("cost base after the sale = %s, want 60000.00", got)
		}
	})

	t.Run("overselling is refused at capture", func(t *testing.T) {
		_, err := CaptureLedgerDraft(maker, CaptureLedgerDraftInput{
			TransactionType: models.LedgerTradeSell, PortfolioID: portfolio,
			Payload: LedgerDraftPayload{
				Currency: "KES", FXRate: "1", SecurityID: security.ID,
				Quantity: "5000", UnitPrice: "120.00", TradeDate: "2026-11-05",
			},
		})
		if err == nil {
			t.Fatal("selling more than is held should be refused")
		}
	})

	t.Run("an unapproved security cannot be traded", func(t *testing.T) {
		pending := security
		pending.ID = uuid.NewString()
		pending.Code = "PEND-" + portfolio[:8]
		pending.UniverseStatus = models.UniversePending
		if err := DB.Create(&pending).Error; err != nil {
			t.Fatalf("seed: %v", err)
		}
		_, err := CaptureLedgerDraft(maker, CaptureLedgerDraftInput{
			TransactionType: models.LedgerTradeBuy, PortfolioID: portfolio,
			Payload: LedgerDraftPayload{
				Currency: "KES", FXRate: "1", SecurityID: pending.ID,
				Quantity: "10", UnitPrice: "100.00", TradeDate: "2026-11-05",
			},
		})
		if err == nil {
			t.Fatal("trading an unapproved instrument should be refused")
		}
		if !strings.Contains(err.Error(), "not approved for trading") {
			t.Errorf("error = %v, want the universe message", err)
		}
	})

	t.Run("the whole book balances", func(t *testing.T) {
		if balance := trialBalance(t, portfolio); !balance.IsZero() {
			t.Errorf("trial balance = %s, want zero",
				balance.StringFixed(money.PresentScale))
		}
	})

	t.Run("a reversal undoes the sale on the original dates", func(t *testing.T) {
		sale, err := ListLedgerTransactions(LedgerFilters{
			PortfolioID: portfolio, Type: models.LedgerTradeSell, Limit: 1,
		})
		if err != nil || len(sale) == 0 {
			t.Fatalf("find the sale: %v", err)
		}

		reversal, err := ReverseLedgerTransaction(checker, maker, sale[0].ID,
			"Booked against the wrong portfolio and must be backed out")
		if err != nil {
			t.Fatalf("reverse: %v", err)
		}
		if normaliseDate(reversal.TradeDate) != "2026-11-04" {
			t.Errorf("the reversal should carry the original trade date, got %s",
				normaliseDate(reversal.TradeDate))
		}

		// The holding is back where it was before the sale, on the sale's own
		// date — not merely corrected as at today.
		holding, err := holdingAsAt(portfolio, security.ID, "2026-11-04")
		if err != nil {
			t.Fatalf("holding: %v", err)
		}
		if got := holding.Quantity.StringFixed(2); got != "1000.00" {
			t.Errorf("quantity after reversal = %s, want 1000.00", got)
		}
		if got := holding.CostBase.StringFixed(money.PresentScale); got != "100000.00" {
			t.Errorf("cost base after reversal = %s, want 100000.00", got)
		}
	})

	t.Run("the book still balances after the reversal", func(t *testing.T) {
		if balance := trialBalance(t, portfolio); !balance.IsZero() {
			t.Errorf("trial balance after reversal = %s, want zero",
				balance.StringFixed(money.PresentScale))
		}
	})
}

// trialBalance is every line of a portfolio, netted. The one number that has
// to be zero no matter what has been posted to it.
func trialBalance(t *testing.T, portfolioID string) money.Numeric {
	t.Helper()
	var net string
	DB.Raw(`SELECT COALESCE(SUM(CASE WHEN side = 'DEBIT'
	                                THEN base_amount ELSE -base_amount END), 0)::text
	          FROM transaction_lines WHERE portfolio_id = ?`, portfolioID).Scan(&net)
	balance, err := money.NumericFromString(net)
	if err != nil {
		t.Fatalf("parse trial balance %q: %v", net, err)
	}
	return balance
}
