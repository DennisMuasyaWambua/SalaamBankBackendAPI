package services

import (
	"os"
	"testing"
	"time"

	"fundmanagementbackend/internal/models"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// systemSourcedCMALines reads two real accounts — 2320 and 1190 — so it is
// exercised against a real database, with a fixture built the same way the
// ledger itself is: posted journal entries, through CreateTransaction and
// PostTransaction, rather than rows inserted straight into the table.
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

func cleanupJournal(txns ...*models.Transaction) {
	for _, txn := range txns {
		DB.Where("transaction_id = ?", txn.ID).Delete(&models.JournalEntry{})
		DB.Delete(&models.Transaction{}, "id = ?", txn.ID)
	}
}

func TestCMAReportSystemLinesReadRealPostings(t *testing.T) {
	connectForCMATest(t)
	maker := &models.User{ID: 6}
	checker := &models.User{ID: 5}
	periodEnd := time.Date(2026, 10, 15, 0, 0, 0, 0, time.UTC)
	inPeriod := periodEnd.Format(dateLayout)

	feeTxn := postJournal(t, maker, checker, inPeriod, AccFixedDepositManagementFee, AccFeePayableSIBK, 4000)
	cashTxn := postJournal(t, maker, checker, inPeriod, AccCashHouse, AccFeeIncome, 2500)
	defer cleanupJournal(feeTxn, cashTxn)

	lines := systemSourcedCMALines(periodEnd)
	if lines["Fund Management Fees"] != 4000 {
		t.Errorf("Fund Management Fees = %.2f, want 4000.00", lines["Fund Management Fees"])
	}
	if lines["Company Bank Account"] != 2500 {
		t.Errorf("Company Bank Account = %.2f, want 2500.00", lines["Company Bank Account"])
	}

	// Posted the day after the period end must not count.
	after := postJournal(t, maker, checker, periodEnd.AddDate(0, 0, 1).Format(dateLayout),
		AccFixedDepositManagementFee, AccFeePayableSIBK, 999)
	defer cleanupJournal(after)
	lines = systemSourcedCMALines(periodEnd)
	if lines["Fund Management Fees"] != 4000 {
		t.Errorf("a posting after period end leaked in: Fund Management Fees = %.2f, want 4000.00",
			lines["Fund Management Fees"])
	}

	// The house cash balance is cumulative since inception, not just the
	// period's own flow, so a second, earlier credit still counts.
	earlier := postJournal(t, maker, checker, "2026-01-05", AccCashHouse, AccFeeIncome, 1000)
	defer cleanupJournal(earlier)
	lines = systemSourcedCMALines(periodEnd)
	if lines["Company Bank Account"] != 3500 {
		t.Errorf("Company Bank Account = %.2f, want 3500.00 (2500 + an earlier 1000 carried into the balance)",
			lines["Company Bank Account"])
	}
}

// A preparer's own figure for a system-sourced line never survives a save —
// the server's own read of the ledger does, whatever amount the form
// carried for it.
func TestCMAReportUpdateDiscardsAnOverrideOfASystemLine(t *testing.T) {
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

	var feeLine models.CMAReportLine
	for _, line := range report.Lines {
		if line.Label == "Fund Management Fees" {
			feeLine = line
		}
	}
	if feeLine.Amount != 7000 {
		t.Fatalf("seeded Fund Management Fees = %.2f, want 7000.00", feeLine.Amount)
	}
	if feeLine.Source != models.CMALineSourceSystem {
		t.Errorf("seeded Fund Management Fees source = %q, want %q", feeLine.Source, models.CMALineSourceSystem)
	}

	// Submit every line back with the system one's amount tampered with, and
	// a non-system one changed legitimately.
	submitted := make([]CMAReportLineInput, 0, len(report.Lines))
	for _, line := range report.Lines {
		amount := line.Amount
		if line.Label == "Fund Management Fees" {
			amount = 999999 // what a preparer typing over it would try
		}
		if line.Label == "Employee Cost" {
			amount = 123.45 // an ordinary manual line, which must go through
		}
		submitted = append(submitted, CMAReportLineInput{Section: line.Section, Label: line.Label, Amount: amount})
	}

	updated, err := UpdateCMAReport(maker, report.ID, UpdateCMAReportInput{Lines: submitted})
	if err != nil {
		t.Fatalf("UpdateCMAReport: %v", err)
	}

	var gotFee, gotManual *models.CMAReportLine
	for i := range updated.Lines {
		switch updated.Lines[i].Label {
		case "Fund Management Fees":
			gotFee = &updated.Lines[i]
		case "Employee Cost":
			gotManual = &updated.Lines[i]
		}
	}
	if gotFee == nil {
		t.Fatal("Fund Management Fees is missing after the update")
	}
	if gotFee.Amount != 7000 {
		t.Errorf("Fund Management Fees after update = %.2f, want 7000.00 (the override must be discarded)",
			gotFee.Amount)
	}
	if gotFee.Source != models.CMALineSourceSystem {
		t.Errorf("Fund Management Fees source after update = %q, want %q", gotFee.Source, models.CMALineSourceSystem)
	}
	if gotManual == nil || gotManual.Amount != 123.45 {
		t.Errorf("Employee Cost did not take the submitted amount: %+v", gotManual)
	}
}

// A system line left out of the submitted form entirely — a preparer who
// deleted the row — is put back rather than let the report file without it.
func TestCMAReportUpdateRestoresADroppedSystemLine(t *testing.T) {
	connectForCMATest(t)
	maker := &models.User{ID: 6}
	checker := &models.User{ID: 5}
	periodEnd := time.Date(2026, 10, 17, 0, 0, 0, 0, time.UTC)

	feeTxn := postJournal(t, maker, checker, periodEnd.Format(dateLayout),
		AccFixedDepositManagementFee, AccFeePayableSIBK, 5500)
	defer cleanupJournal(feeTxn)

	report, err := CreateCMAReport(maker, CreateCMAReportInput{PeriodEnd: periodEnd.Format(dateLayout)})
	if err != nil {
		t.Fatalf("CreateCMAReport: %v", err)
	}
	defer DB.Select("Lines").Delete(report)

	submitted := make([]CMAReportLineInput, 0, len(report.Lines))
	for _, line := range report.Lines {
		if line.Label == "Fund Management Fees" {
			continue // dropped
		}
		submitted = append(submitted, CMAReportLineInput{Section: line.Section, Label: line.Label, Amount: line.Amount})
	}

	updated, err := UpdateCMAReport(maker, report.ID, UpdateCMAReportInput{Lines: submitted})
	if err != nil {
		t.Fatalf("UpdateCMAReport: %v", err)
	}

	found := false
	for _, line := range updated.Lines {
		if line.Label == "Fund Management Fees" {
			found = true
			if line.Amount != 5500 {
				t.Errorf("restored Fund Management Fees = %.2f, want 5500.00", line.Amount)
			}
		}
	}
	if !found {
		t.Error("Fund Management Fees did not come back after being dropped from the submitted form")
	}
}
