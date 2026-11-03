package services

// Reg 26 end to end: what the record refuses, and that the compliance file
// and the ledger entry arrive together and stay linked.
//
//	CASHFLOW_DSN="host=localhost ... dbname=... sslmode=disable" \
//	    go test ./internal/services/ -run CashFlowDB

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

func TestClientCashFlowDB(t *testing.T) {
	dsn := os.Getenv("CASHFLOW_DSN")
	if dsn == "" {
		t.Skip("CASHFLOW_DSN not set")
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
	maker := &models.User{ID: 9301, Name: "CF Maker", Email: "cfm@example.test", RoleID: role.ID}
	checker := &models.User{ID: 9302, Name: "CF Checker", Email: "cfc@example.test", RoleID: role.ID}
	for _, user := range []*models.User{maker, checker} {
		if err := DB.Where("id = ?", user.ID).FirstOrCreate(user).Error; err != nil {
			t.Fatalf("seed user: %v", err)
		}
	}

	// A real portfolio row: the service reads the raw record, not a summary.
	portfolio := models.Portfolio{
		ID: uuid.NewString(), ClientID: uuid.NewString(), ManagerID: maker.ID,
		Name: "Cash Flow Test Portfolio", Currency: "KES", Status: "ACTIVE",
	}
	if err := DB.Create(&portfolio).Error; err != nil {
		t.Fatalf("seed portfolio: %v", err)
	}

	deposit := func(amount, category, description string) RecordCashFlowInput {
		return RecordCashFlowInput{
			PortfolioID: portfolio.ID, Direction: models.CashFlowDeposit,
			Currency: "KES", Amount: amount, ValueDate: "2026-11-02",
			SourceOfFundsCategory: category, SourceOfFundsDescription: description,
		}
	}

	t.Run("reg 26 is enforced, not advised", func(t *testing.T) {
		// No category at all.
		if _, err := RecordClientCashFlow(maker, deposit("1000000.00", "",
			"Proceeds of the quarterly trading surplus")); err == nil {
			t.Error("a deposit with no source of funds should be refused")
		}

		// A category with nothing described: a dropdown somebody clicked.
		_, err := RecordClientCashFlow(maker, deposit("1000000.00",
			models.CashFlowSourceBusiness, "cash"))
		if err == nil {
			t.Fatal("a source of funds described in four characters should be refused")
		}
		if !strings.Contains(err.Error(), "records nothing") {
			t.Errorf("error = %v, want the description message", err)
		}

		// OTHER with no evidence on file.
		_, err = RecordClientCashFlow(maker, deposit("1000000.00",
			models.CashFlowSourceOther, "Money from a source we have not categorised"))
		if err == nil {
			t.Fatal("a source of OTHER with no evidence should be refused")
		}
		if !strings.Contains(err.Error(), "evidence") {
			t.Errorf("error = %v, want the evidence message", err)
		}
	})

	var recorded *CashFlowView
	t.Run("a deposit writes the record and raises the entry together", func(t *testing.T) {
		var err error
		recorded, err = RecordClientCashFlow(maker, deposit("10000000.00",
			models.CashFlowSourceBusiness,
			"Proceeds of the quarterly trading surplus, Q3 management accounts attached"))
		if err != nil {
			t.Fatalf("record: %v", err)
		}

		if !strings.HasPrefix(recorded.Reference, "CF") {
			t.Errorf("reference = %s, want a CF prefix", recorded.Reference)
		}
		if recorded.DraftID == nil {
			t.Fatal("the cash flow should have raised a ledger draft")
		}
		// Submitted, not posted: the money still needs a checker.
		if recorded.DraftState != models.DraftPendingApproval {
			t.Errorf("draft state = %s, want PENDING_APPROVAL", recorded.DraftState)
		}
		if recorded.Posted {
			t.Error("recording a cash flow must not post the entry by itself")
		}

		// The client has no reviewed AML assessment, so it escalates rather
		// than clearing — and the record says why.
		if recorded.AMLOutcome != models.CashFlowAMLEscalated {
			t.Errorf("AML outcome = %s, want ESCALATED for a client with no assessment",
				recorded.AMLOutcome)
		}
		if recorded.AMLNote == "" {
			t.Error("an escalation should say what it was read off")
		}
	})

	t.Run("approving the draft posts the money and links back", func(t *testing.T) {
		posted, err := ApproveLedgerDraft(checker, *recorded.DraftID, "Checked against the bank advice")
		if err != nil {
			t.Fatalf("approve: %v", err)
		}

		// The link is resolved through the draft, so the two cannot drift.
		again, err := GetClientCashFlow(recorded.ID)
		if err != nil {
			t.Fatalf("read back: %v", err)
		}
		if !again.Posted {
			t.Error("the cash flow should read as posted once its draft is approved")
		}
		if again.LedgerReference != posted.Reference {
			t.Errorf("ledger reference = %q, want %q", again.LedgerReference, posted.Reference)
		}

		// And the money is actually there.
		cash, err := DeriveCash(portfolio.ID, "2026-11-02", BasisSettlementDate)
		if err != nil {
			t.Fatalf("cash: %v", err)
		}
		if len(cash) != 1 || cash[0].Settled.StringFixed(money.PresentScale) != "10000000.00" {
			t.Errorf("settled cash = %+v, want 10,000,000.00", cash)
		}
	})

	t.Run("a withdrawal beyond settled cash is refused before anything is written", func(t *testing.T) {
		var before int64
		DB.Model(&models.ClientCashFlow{}).
			Where("portfolio_id = ?", portfolio.ID).Count(&before)

		_, err := RecordClientCashFlow(maker, RecordCashFlowInput{
			PortfolioID: portfolio.ID, Direction: models.CashFlowWithdrawal,
			Currency: "KES", Amount: "99000000.00", ValueDate: "2026-11-02",
			SourceOfFundsCategory:    models.CashFlowSourceBusiness,
			SourceOfFundsDescription: "Client instruction to withdraw to their bank",
		})
		if err == nil {
			t.Fatal("withdrawing more than is settled should be refused")
		}

		// Nothing written: the ledger half is checked first precisely so the
		// compliance record and the ledger cannot disagree about what happened.
		var after int64
		DB.Model(&models.ClientCashFlow{}).
			Where("portfolio_id = ?", portfolio.ID).Count(&after)
		if after != before {
			t.Errorf("%d cash flow records written for a refused withdrawal", after-before)
		}
	})

	t.Run("a withdrawal within settled cash is not AML screened", func(t *testing.T) {
		flow, err := RecordClientCashFlow(maker, RecordCashFlowInput{
			PortfolioID: portfolio.ID, Direction: models.CashFlowWithdrawal,
			Currency: "KES", Amount: "250000.00", ValueDate: "2026-11-02",
			SourceOfFundsCategory:    models.CashFlowSourceBusiness,
			SourceOfFundsDescription: "Client instruction to withdraw to their own bank account",
		})
		if err != nil {
			t.Fatalf("record: %v", err)
		}
		// Money leaving carries no source of funds to assess.
		if flow.AMLOutcome != models.CashFlowAMLCleared {
			t.Errorf("AML outcome = %s, want CLEARED for a withdrawal", flow.AMLOutcome)
		}
	})

	t.Run("the register reads back and filters", func(t *testing.T) {
		flows, err := ListClientCashFlows(CashFlowFilters{PortfolioID: portfolio.ID})
		if err != nil {
			t.Fatalf("list: %v", err)
		}
		if len(flows) != 2 {
			t.Fatalf("listed %d cash flows, want 2", len(flows))
		}

		deposits, err := ListClientCashFlows(CashFlowFilters{
			PortfolioID: portfolio.ID, Direction: models.CashFlowDeposit,
		})
		if err != nil {
			t.Fatalf("list deposits: %v", err)
		}
		if len(deposits) != 1 {
			t.Errorf("listed %d deposits, want 1", len(deposits))
		}

		escalated, err := ListClientCashFlows(CashFlowFilters{
			PortfolioID: portfolio.ID, AMLOutcome: models.CashFlowAMLEscalated,
		})
		if err != nil {
			t.Fatalf("list escalated: %v", err)
		}
		if len(escalated) != 1 {
			t.Errorf("listed %d escalated flows, want 1", len(escalated))
		}
	})
}
