package services

import (
	"os"
	"testing"
	"time"

	"fundmanagementbackend/internal/models"

	"github.com/google/uuid"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// The system-sourced CMA lines read real posted accounts, so they are
// exercised here against a real database, with fixtures built the same way
// the ledger itself is: posted journal entries, through CreateTransaction
// and PostTransaction, rather than rows inserted straight into the table.
//
//	CMA_DSN="host=... dbname=... sslmode=disable" go test ./internal/services/ -run CMAReport
func connectForCMATest(t *testing.T) {
	t.Helper()
	dsn := os.Getenv("CMA_DSN")
	if dsn == "" {
		t.Skip("CMA_DSN not set")
	}
	database, err := gorm.Open(postgres.Open(dsn), &gorm.Config{
		Logger: logger.Default.LogMode(logger.Silent),
	})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	DB = database
}

func postJournal(t *testing.T, maker, checker *models.User, date, debit, credit string, amount float64) *models.Transaction {
	t.Helper()
	txn, err := CreateTransaction(maker, CreateTransactionInput{
		TxnType: models.TxnTypeJournal, TxnDate: date, Currency: "USD", Amount: amount,
		DebitAccount: debit, CreditAccount: credit, Narration: "cma_reports_test fixture",
	})
	if err != nil {
		t.Fatalf("capture %s/%s: %v", debit, credit, err)
	}
	if _, err := PostTransaction(checker, txn.ID); err != nil {
		t.Fatalf("post %s/%s: %v", debit, credit, err)
	}
	return txn
}

// monthStartOf is the period start these tests strike their figures from —
// the first of the month the period ends in, an explicit period of the kind
// cmaPeriodStart derives from the report before this one, so a fixture dated
// outside it genuinely falls outside and the assertion means what it says.
func monthStartOf(periodEnd time.Time) time.Time {
	return time.Date(periodEnd.Year(), periodEnd.Month(), 1, 0, 0, 0, 0, time.UTC)
}

func cleanupJournal(txns ...*models.Transaction) {
	for _, txn := range txns {
		DB.Where("transaction_id = ?", txn.ID).Delete(&models.JournalEntry{})
		DB.Delete(&models.Transaction{}, "id = ?", txn.ID)
	}
}

// Every class with its own CMA line reads its own figure, a class without
// one (sukuk, here) falls to the template's general "Fund Management Fees"
// line, and nothing bleeds between lines that happen to share an account on
// one side of their posting but not the other.
func TestCMAReportAttributesFeeIncomeByAssetClass(t *testing.T) {
	connectForCMATest(t)
	maker := &models.User{ID: 6}
	checker := &models.User{ID: 5}
	periodEnd := time.Date(2026, 10, 15, 0, 0, 0, 0, time.UTC)
	inPeriod := periodEnd.Format(dateLayout)

	fixedDeposit := postJournal(t, maker, checker, inPeriod, AccFixedDepositManagementFee, AccFeePayableSIBK, 4000)
	privateFinancing := postJournal(t, maker, checker, inPeriod, AccPrivateFinancingManagementFee, AccFeePayableSIBK, 1500)
	rental := postJournal(t, maker, checker, inPeriod, AccRentalManagementFee, AccFeePayableSIBK, 800)
	// Sukuk carries no CMA line of its own — must fall to the general one.
	sukuk := postJournal(t, maker, checker, inPeriod, AccSukukManagementFee, AccFeePayableSIBK, 300)
	defer cleanupJournal(fixedDeposit, privateFinancing, rental, sukuk)

	lines := systemSourcedCMALines(monthStartOf(periodEnd), periodEnd)
	for _, check := range []struct {
		label string
		want  float64
	}{
		{"Fixed Deposit income", 4000},
		{"Private Financing", 1500},
		{"Rental Income", 800},
		{"Fund Management Fees", 300},
	} {
		if lines[check.label] != check.want {
			t.Errorf("%s = %.2f, want %.2f", check.label, lines[check.label], check.want)
		}
	}

	// Posted the day after the period end must not count.
	after := postJournal(t, maker, checker, periodEnd.AddDate(0, 0, 1).Format(dateLayout),
		AccFixedDepositManagementFee, AccFeePayableSIBK, 999)
	defer cleanupJournal(after)
	lines = systemSourcedCMALines(monthStartOf(periodEnd), periodEnd)
	if lines["Fixed Deposit income"] != 4000 {
		t.Errorf("a posting after period end leaked in: Fixed Deposit income = %.2f, want 4000.00",
			lines["Fixed Deposit income"])
	}
}

// Other Income and Company Bank Account each read their own account and do
// not pick up one another's postings.
func TestCMAReportOtherIncomeAndHouseCashAreIndependent(t *testing.T) {
	connectForCMATest(t)
	maker := &models.User{ID: 6}
	checker := &models.User{ID: 5}
	periodEnd := time.Date(2026, 10, 18, 0, 0, 0, 0, time.UTC)
	inPeriod := periodEnd.Format(dateLayout)

	// Other Income: an ad-hoc fee, landing in client cash, not SIBK's house
	// account — must not move Company Bank Account.
	fee := postJournal(t, maker, checker, inPeriod, AccCashBOAUSD, AccFeeIncome, 650)
	// Company Bank Account: cash moving into SIBK's own house account
	// against a payable, not against Other Income — must not move it.
	houseCash := postJournal(t, maker, checker, inPeriod, AccCashHouse, AccPayables, 900)
	defer cleanupJournal(fee, houseCash)

	lines := systemSourcedCMALines(monthStartOf(periodEnd), periodEnd)
	if lines["Other Income"] != 650 {
		t.Errorf("Other Income = %.2f, want 650.00", lines["Other Income"])
	}
	if lines["Company Bank Account"] != 900 {
		t.Errorf("Company Bank Account = %.2f, want 900.00", lines["Company Bank Account"])
	}

	// The house cash balance is cumulative since inception, not just the
	// period's own flow, so an earlier credit still counts; Other Income,
	// an income-statement line, is the period's own flow only.
	earlierCash := postJournal(t, maker, checker, "2026-01-05", AccCashHouse, AccPayables, 100)
	earlierFee := postJournal(t, maker, checker, "2026-01-05", AccCashBOAUSD, AccFeeIncome, 100)
	defer cleanupJournal(earlierCash, earlierFee)
	lines = systemSourcedCMALines(monthStartOf(periodEnd), periodEnd)
	if lines["Company Bank Account"] != 1000 {
		t.Errorf("Company Bank Account = %.2f, want 1000.00 (900 + an earlier 100 carried into the balance)",
			lines["Company Bank Account"])
	}
	if lines["Other Income"] != 650 {
		t.Errorf("Other Income = %.2f, want 650.00 unchanged — an earlier period's fee must not count",
			lines["Other Income"])
	}
}

// Every line of the template is the system's own statement, seeded at
// creation: the ones the ledger can source carry its figure, and the ones it
// has no account for carry 0 rather than being left for a preparer to fill
// in. Nothing on the return is MANUAL.
func TestCMAReportSeedsEveryLineFromTheSystem(t *testing.T) {
	connectForCMATest(t)
	maker := &models.User{ID: 6}
	checker := &models.User{ID: 5}
	periodEnd := time.Date(2026, 10, 16, 0, 0, 0, 0, time.UTC)

	feeTxn := postJournal(t, maker, checker, periodEnd.Format(dateLayout),
		AccFixedDepositManagementFee, AccFeePayableSIBK, 7000)
	defer cleanupJournal(feeTxn)

	report, err := CreateCMAReport(maker, CreateCMAReportInput{PeriodEnd: periodEnd.Format(dateLayout)})
	if err != nil {
		t.Fatalf("CreateCMAReport: %v", err)
	}
	defer DB.Select("Lines").Delete(report)

	if len(report.Lines) != len(cmaDefaultLines) {
		t.Fatalf("seeded %d lines, want %d — the whole template", len(report.Lines), len(cmaDefaultLines))
	}
	byLabel := map[string]models.CMAReportLine{}
	for _, line := range report.Lines {
		if line.Source != models.CMALineSourceSystem {
			t.Errorf("%q seeded with source %q, want %q — no line on this return is the preparer's",
				line.Label, line.Source, models.CMALineSourceSystem)
		}
		byLabel[line.Label] = line
	}

	// Sourced from the ledger.
	if got := byLabel["Fixed Deposit income"].Amount; got != 7000 {
		t.Errorf("Fixed Deposit income = %.2f, want 7000.00", got)
	}
	// No account anywhere in this ledger: stated as 0, not left open.
	for _, label := range []string{"Employee Cost", "Property, Plant & Equipment",
		"Lease liabilities", "Advisory Services", "Short term Deposits"} {
		line, ok := byLabel[label]
		if !ok {
			t.Errorf("%q is missing from the seeded report", label)
			continue
		}
		if line.Amount != 0 {
			t.Errorf("%q = %.2f, want 0.00 — the ledger has no account for it", label, line.Amount)
		}
	}
}

// Client money is not SIBK's own money. The chart carries client fixed
// deposits, client property and client receivables, and none of them may
// reach the firm's own statement of financial position — a return that put
// them there would overstate the firm's balance sheet by the whole book.
func TestCMAReportNeverReportsClientAssetsAsTheFirms(t *testing.T) {
	connectForCMATest(t)
	maker := &models.User{ID: 6}
	checker := &models.User{ID: 5}
	periodEnd := time.Date(2026, 10, 21, 0, 0, 0, 0, time.UTC)
	inPeriod := periodEnd.Format(dateLayout)

	// A client deposit, a client property and a client receivable, all
	// posted the way the book really posts them.
	deposit := postJournal(t, maker, checker, inPeriod, AccFixedDepositsBOA, AccCashBOAUSD, 5000000)
	property := postJournal(t, maker, checker, inPeriod, AccProperty, AccCashBOAUSD, 3000000)
	receivable := postJournal(t, maker, checker, inPeriod, AccReceivables, AccAccruedIncome, 250000)
	defer cleanupJournal(deposit, property, receivable)

	lines := systemSourcedCMALines(monthStartOf(periodEnd), periodEnd)
	for _, label := range []string{"Short term Deposits", "Investment Properties", "Trade Receivables"} {
		if lines[label] != 0 {
			t.Errorf("%q = %.2f, want 0.00 — that is client money, not the firm's", label, lines[label])
		}
	}
}

// Paid-up capital is a standing fact about the firm held in the limits
// register, not a figure anyone states on the return.
func TestCMAReportTakesShareCapitalFromTheLimitsRegister(t *testing.T) {
	connectForCMATest(t)
	maker := &models.User{ID: 6}
	periodEnd := time.Date(2026, 10, 22, 0, 0, 0, 0, time.UTC)

	report, err := CreateCMAReport(maker, CreateCMAReportInput{PeriodEnd: periodEnd.Format(dateLayout)})
	if err != nil {
		t.Fatalf("CreateCMAReport: %v", err)
	}
	defer DB.Select("Lines").Delete(report)

	if want := systemShareCapital(); report.ShareCapital != want {
		t.Errorf("share capital = %.2f, want %.2f (the published CMA_SHARE_CAPITAL limit)",
			report.ShareCapital, want)
	}
}

// A return states its whole period, not the calendar month it happens to
// close in: a fee earned in an earlier month of the same period belongs in
// the figure. Asserted as a delta against whatever the books already hold,
// so the test says the same thing on a seeded database as on an empty one.
func TestCMAReportTotalsIncomeAcrossTheWholePeriod(t *testing.T) {
	connectForCMATest(t)
	maker := &models.User{ID: 6}
	checker := &models.User{ID: 5}
	periodEnd := time.Date(2026, 10, 19, 0, 0, 0, 0, time.UTC)
	periodStart := cmaPeriodStart(nil, periodEnd)

	if want := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC); !periodStart.Equal(want) {
		t.Fatalf("a first report's period opens %s, want %s", periodStart, want)
	}

	before := systemSourcedCMALines(periodStart, periodEnd)["Fixed Deposit income"]

	// Two accruals in the period, in different months, one of them well
	// before the month the period closes in.
	early := postJournal(t, maker, checker, "2026-02-11", AccFixedDepositManagementFee, AccFeePayableSIBK, 1200)
	late := postJournal(t, maker, checker, periodEnd.Format(dateLayout),
		AccFixedDepositManagementFee, AccFeePayableSIBK, 300)
	// A prior year's accrual is outside this period and must stay out.
	priorYear := postJournal(t, maker, checker, "2025-12-11", AccFixedDepositManagementFee, AccFeePayableSIBK, 7000)
	defer cleanupJournal(early, late, priorYear)

	after := systemSourcedCMALines(periodStart, periodEnd)["Fixed Deposit income"]
	if got := round2(after - before); got != 1500 {
		t.Errorf("Fixed Deposit income rose by %.2f over the period, want 1500.00 (1200 in February + 300 in October)", got)
	}
}

// A draft created before its period's accruals were posted must not keep
// showing the zeros that were true when it was opened: simply reading it
// back brings the ledger's own figure with it, no save required.
func TestCMAReportDraftRefreshesSystemLinesOnOpen(t *testing.T) {
	connectForCMATest(t)
	maker := &models.User{ID: 6}
	checker := &models.User{ID: 5}
	periodEnd := time.Date(2026, 10, 20, 0, 0, 0, 0, time.UTC)

	report, err := CreateCMAReport(maker, CreateCMAReportInput{PeriodEnd: periodEnd.Format(dateLayout)})
	if err != nil {
		t.Fatalf("CreateCMAReport: %v", err)
	}
	defer DB.Select("Lines").Delete(report)

	seeded := 0.0
	for _, line := range report.Lines {
		if line.Label == "Rental Income" {
			seeded = line.Amount
		}
	}

	// Accrued after the draft was created, which is the ordinary case: the
	// report is opened for a period that is still being posted into.
	rental := postJournal(t, maker, checker, periodEnd.Format(dateLayout),
		AccRentalManagementFee, AccFeePayableSIBK, 2750)
	defer cleanupJournal(rental)

	reopened, err := GetCMAReport(report.ID)
	if err != nil {
		t.Fatalf("GetCMAReport: %v", err)
	}
	for _, line := range reopened.Lines {
		if line.Label != "Rental Income" {
			continue
		}
		if got := round2(line.Amount - seeded); got != 2750 {
			t.Errorf("Rental Income rose by %.2f on reopening, want 2750.00 — the draft is still showing a stale figure", got)
		}
		return
	}
	t.Error("Rental Income is missing from the reopened draft")
}

// A report that follows another one opens the day that one closed, so two
// consecutive returns can never state the same income twice.
func TestCMAPeriodStartFollowsThePriorReport(t *testing.T) {
	connectForCMATest(t)

	prior := models.CMAReport{
		ID: uuid.NewString(), PeriodEnd: "2026-06-30",
		PreparedByUserID: 6, Status: models.CMAReportDraft,
	}
	if err := DB.Create(&prior).Error; err != nil {
		t.Fatalf("create prior: %v", err)
	}
	defer DB.Delete(&models.CMAReport{}, "id = ?", prior.ID)

	got := cmaPeriodStart(&prior.ID, time.Date(2026, 9, 30, 0, 0, 0, 0, time.UTC))
	if want := time.Date(2026, time.July, 1, 0, 0, 0, 0, time.UTC); !got.Equal(want) {
		t.Errorf("period start = %s, want %s (the day after the prior period closed)", got, want)
	}
}
