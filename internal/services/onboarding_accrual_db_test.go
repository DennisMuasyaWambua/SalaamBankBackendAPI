package services

import (
	"os"
	"strings"
	"testing"
	"time"

	"fundmanagementbackend/internal/models"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestSumElapsedReceivableStopsAtFirstOpenMonth(t *testing.T) {
	months := []ProfitScheduleMonth{
		{Elapsed: true, ProfitScheduleFigures: ProfitScheduleFigures{AmountReceivable: 100.10}},
		{Elapsed: true, ProfitScheduleFigures: ProfitScheduleFigures{AmountReceivable: 200.20}},
		{Elapsed: false, ProfitScheduleFigures: ProfitScheduleFigures{AmountReceivable: 999}},
	}
	if got := sumElapsedReceivable(months); got != 300.30 {
		t.Fatalf("sum = %v, want 300.30", got)
	}
}

func TestIsMonthEnd(t *testing.T) {
	for date, want := range map[string]bool{
		"2026-03-31": true, "2026-02-28": true, "2028-02-29": true, "2026-03-30": false, "2026-04-01": false,
	} {
		if got := isMonthEnd(date); got != want {
			t.Errorf("isMonthEnd(%s) = %v, want %v", date, got, want)
		}
	}
}

// A deposit that started before the cutover must not re-accrue the months the
// opening journal already carries: approval moves its cursor past the cutover.
//
//	JOURNAL_DSN="host=localhost port=55432 user=postgres password=test dbname=sibk_test sslmode=disable" \
//	  go test ./internal/services/ -run CutoverCursorDB
func TestCutoverCursorDB(t *testing.T) {
	dsn := os.Getenv("JOURNAL_DSN")
	if dsn == "" {
		t.Skip("JOURNAL_DSN not set")
	}
	database, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	DB = database
	SynchronizeDatabase()
	EnsureChartOfAccountsSeeded()
	EnsureNeedsHoldingBackfilled()

	maker, _ := journalTestUsers(t)
	clientID, portfolioID := journalTestClient(t, maker)
	if err := DB.Save(&models.SystemSetting{Key: SettingMakerChecker, Value: "true", UpdatedAt: time.Now()}).Error; err != nil {
		t.Fatalf("setting: %v", err)
	}
	trustAccount, err := clientFundsAccount(clientID)
	if err != nil {
		t.Fatalf("trust account: %v", err)
	}

	const cutover = "2026-03-31"
	holdings := []OnboardingHoldingInput{{
		AssetClass: "WAKALA", CustodyAccount: "1220", Currency: "USD", FaceAmount: 1000000,
		ProfitRate: 8, StartDate: "2026-01-01", MaturityDate: "2027-01-01",
		ShariahCertRef: "SSB/CUT-1", Counterparty: "Absa Bank Kenya PLC",
	}}
	preview, err := ValidateOnboardingBatch(clientID, cutover, holdings, nil, nil, nil)
	if err != nil || len(preview.Errors) != 0 {
		t.Fatalf("validate holdings: %v %+v", err, preview.Errors)
	}
	id := preview.AssignedHoldingIDs[0].HoldingID
	preview.Holdings[0].HoldingID = id // the engine reports assigned ids; the caller writes them back
	lines := []LineInput{
		{AccountCode: "1220", HoldingID: id, Currency: "USD", Debit: 1000000},
		{AccountCode: trustAccount, Currency: "USD", Credit: 1000000},
	}
	result, err := ValidateOnboardingBatch(clientID, cutover, preview.Holdings, lines, nil, nil)
	if err != nil || len(result.Errors) != 0 {
		t.Fatalf("validate: %v %+v", err, result.Errors)
	}
	batch, err := SubmitOnboardingBatch(maker, clientID, cutover, portfolioID, "cursor", result.Holdings, result.Lines, nil, nil, nil)
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	approved, err := ApproveOnboardingBatch(maker, batch.ID)
	if err != nil {
		t.Fatalf("approve: %v", err)
	}
	if len(approved.Holdings) != 1 || approved.Holdings[0].OrderID == nil {
		t.Fatal("holding was not promoted to an order")
	}

	var order models.Order
	if err := DB.First(&order, "id = ?", *approved.Holdings[0].OrderID).Error; err != nil {
		t.Fatalf("load order: %v", err)
	}
	if order.CutoverDate == nil || (*order.CutoverDate)[:10] != cutover {
		t.Fatalf("cutover_date = %v, want %s", order.CutoverDate, cutover)
	}
	if order.ProfitReceivedToDate <= 0 {
		t.Fatalf("profit cursor = %v, want the Jan–Mar profit seeded", order.ProfitReceivedToDate)
	}

	// The next month to accrue is April, not January.
	schedule, err := FixedDepositProfitScheduleFor(order.ID, "2026-05-31")
	if err != nil {
		t.Fatalf("schedule: %v", err)
	}
	next := nextUnpushedMonth(schedule.Months, order.ProfitReceivedToDate)
	if next.Period != "2026-04" {
		t.Fatalf("next month to accrue = %q, want 2026-04", next.Period)
	}
	for _, month := range schedule.Months {
		if month.End <= cutover && !month.Pushed {
			t.Fatalf("month %s ended on or before the cutover but is not marked already recognised", month.Period)
		}
	}
}

// Accrual and receipt are separate events: accruing raises the income without
// touching cash, and a later receipt clears it without accruing twice.
func TestAccrueThenReceiveDB(t *testing.T) {
	dsn := os.Getenv("JOURNAL_DSN")
	if dsn == "" {
		t.Skip("JOURNAL_DSN not set")
	}
	database, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	DB = database
	SynchronizeDatabase()
	EnsureChartOfAccountsSeeded()
	EnsureNeedsHoldingBackfilled()

	maker, _ := journalTestUsers(t)
	clientID, portfolioID := journalTestClient(t, maker)
	if err := DB.Save(&models.SystemSetting{Key: SettingMakerChecker, Value: "true", UpdatedAt: time.Now()}).Error; err != nil {
		t.Fatalf("setting: %v", err)
	}
	trustAccount, err := clientFundsAccount(clientID)
	if err != nil {
		t.Fatalf("trust account: %v", err)
	}

	const cutover = "2026-03-31"
	holdings := []OnboardingHoldingInput{{
		AssetClass: "Wakala Fixed Deposit", CustodyAccount: "1220", Currency: "USD", FaceAmount: 1000000,
		ProfitRate: 8, StartDate: "2026-01-01", MaturityDate: "2027-01-01",
		ShariahCertRef: "SSB/CUT-2", Counterparty: "Absa Bank Kenya PLC",
	}}
	preview, err := ValidateOnboardingBatch(clientID, cutover, holdings, nil, nil, nil)
	if err != nil || len(preview.Errors) != 0 {
		t.Fatalf("validate holdings: %v %+v", err, preview.Errors)
	}
	id := preview.AssignedHoldingIDs[0].HoldingID
	preview.Holdings[0].HoldingID = id
	lines := []LineInput{
		{AccountCode: "1220", HoldingID: id, Currency: "USD", Debit: 1000000},
		{AccountCode: trustAccount, Currency: "USD", Credit: 1000000},
	}
	result, err := ValidateOnboardingBatch(clientID, cutover, preview.Holdings, lines, nil, nil)
	if err != nil || len(result.Errors) != 0 {
		t.Fatalf("validate: %v %+v", err, result.Errors)
	}
	clientControl := func() AccountingControl {
		t.Helper()
		rec, err := BuildAccountingReconciliation()
		if err != nil {
			t.Fatalf("reconciliation: %v", err)
		}
		for _, control := range rec.Controls {
			if control.Control == "Client funds control" {
				return control
			}
		}
		t.Fatal("no client funds control")
		return AccountingControl{}
	}
	controlBefore := clientControl()

	batch, err := SubmitOnboardingBatch(maker, clientID, cutover, portfolioID, "split", result.Holdings, result.Lines, nil, nil, nil)
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	approved, err := ApproveOnboardingBatch(maker, batch.ID)
	if err != nil {
		t.Fatalf("approve: %v", err)
	}
	orderID := *approved.Holdings[0].OrderID

	count := func(txnType string) int64 {
		var n int64
		DB.Model(&models.Transaction{}).Where("order_id = ? AND txn_type = ?", orderID, txnType).Count(&n)
		return n
	}
	load := func() models.Order {
		var o models.Order
		if err := DB.First(&o, "id = ?", orderID).Error; err != nil {
			t.Fatalf("load order: %v", err)
		}
		return o
	}

	before := load()
	if before.ProfitAccruedToDate != before.ProfitReceivedToDate || before.ProfitAccruedToDate <= 0 {
		t.Fatalf("cutover should seed both cursors equally, got accrued %v received %v",
			before.ProfitAccruedToDate, before.ProfitReceivedToDate)
	}

	// Cash cannot clear a receivable that was never raised.
	if _, err := PushFixedDepositProfit(maker, orderID, ""); err == nil {
		t.Fatal("receiving an unaccrued month should be refused")
	} else if !strings.Contains(err.Error(), "Accrue") {
		t.Fatalf("receive error = %q, want it to say to accrue first", err.Error())
	}
	if n := count(models.TxnTypeProfitReceived); n != 0 {
		t.Fatalf("refused receipt still posted %d cash receipts", n)
	}

	// Accrual moves no cash, so it must work before the portfolio has a
	// custodian to take the custody fee from.
	var pf models.Portfolio
	DB.First(&pf, "id = ?", portfolioID)
	if err := DB.Model(&models.Portfolio{}).Where("id = ?", portfolioID).Update("custodian", "").Error; err != nil {
		t.Fatalf("blank custodian: %v", err)
	}
	feeTaken := func() int64 {
		var n int64
		DB.Model(&models.Transaction{}).
			Where("order_id = ? AND narration LIKE ?", orderID, "Custody fee taken from%").Count(&n)
		return n
	}

	// Accrue April only: income raised, no cash.
	accrued, err := AccrueProfit(maker, orderID, "2026-04")
	if err != nil {
		t.Fatalf("accrue: %v", err)
	}
	if len(accrued.Periods) != 1 || accrued.Periods[0] != "2026-04" || accrued.Accrued <= 0 {
		t.Fatalf("accrued %v periods %v, want April only", accrued.Accrued, accrued.Periods)
	}
	afterAccrue := load()
	if afterAccrue.ProfitReceivedToDate != before.ProfitReceivedToDate {
		t.Fatalf("accrue moved the received cursor: %v -> %v", before.ProfitReceivedToDate, afterAccrue.ProfitReceivedToDate)
	}
	if afterAccrue.ProfitAccruedToDate <= before.ProfitAccruedToDate {
		t.Fatalf("accrue did not advance the accrued cursor")
	}
	if n := count(models.TxnTypeProfitReceived); n != 0 {
		t.Fatalf("accrue posted %d cash receipts, want 0", n)
	}
	legs := count(models.TxnTypeJournal)
	if legs == 0 {
		t.Fatal("accrue posted no journal legs")
	}

	// Accruing the same period again finds nothing.
	again, err := AccrueProfit(maker, orderID, "")
	if err != nil {
		t.Fatalf("second accrue: %v", err)
	}
	if again.Accrued <= 0 || len(again.Periods) == 0 || again.Periods[0] == "2026-04" {
		t.Fatalf("second accrue should pick up May onward, got %v %v", again.Accrued, again.Periods)
	}

	if n := feeTaken(); n != 0 {
		t.Fatalf("accrual took the custody fee from cash %d time(s); that belongs to receipt", n)
	}
	if err := DB.Model(&models.Portfolio{}).Where("id = ?", portfolioID).Update("custodian", pf.Custodian).Error; err != nil {
		t.Fatalf("restore custodian: %v", err)
	}

	// Receiving April now must not raise it a second time.
	legsBefore := count(models.TxnTypeJournal)
	if _, err := PushFixedDepositProfit(maker, orderID, ""); err != nil {
		t.Fatalf("receive: %v", err)
	}
	if n := count(models.TxnTypeProfitReceived); n != 1 {
		t.Fatalf("receipts = %d, want 1", n)
	}
	var pfAfter models.Portfolio
	DB.First(&pfAfter, "id = ?", portfolioID)
	// Receipt credits the net profit and takes the fee, so the portfolio's
	// cash moves by exactly the cash the ledger moved.
	var receipts, fees float64
	DB.Model(&models.Transaction{}).Where("order_id = ? AND txn_type = ?", orderID, models.TxnTypeProfitReceived).
		Select("COALESCE(SUM(amount),0)").Scan(&receipts)
	DB.Model(&models.Transaction{}).Where("order_id = ? AND narration LIKE ?", orderID, "Custody fee taken from%").
		Select("COALESCE(SUM(amount),0)").Scan(&fees)
	if got, want := round2(pfAfter.PlacementAmount-pf.PlacementAmount), round2(receipts-fees); got != want {
		t.Fatalf("portfolio cash moved by %v, want receipts %v less fees %v = %v", got, receipts, fees, want)
	}
	// The receipt takes April's custody fee out of custody cash — once.
	if n := feeTaken(); n != 1 {
		t.Fatalf("custody fee taken from cash %d time(s) at receipt, want 1", n)
	}
	if after := count(models.TxnTypeJournal); after != legsBefore+1 {
		t.Fatalf("receipt should add only the custody-fee settlement: %d journal legs -> %d", legsBefore, after)
	}
	final := load()
	if final.ProfitReceivedToDate <= before.ProfitReceivedToDate || final.ProfitAccruedToDate < final.ProfitReceivedToDate {
		t.Fatalf("cursors after receipt: accrued %v received %v", final.ProfitAccruedToDate, final.ProfitReceivedToDate)
	}

	// The client funds control moves the same on both sides: the cutover's
	// opening position and the profit the accruals credited the client are on
	// the sub-ledger side as well as in the ledger.
	controlAfter := clientControl()
	if dA, dB := round2(controlAfter.AmountA-controlBefore.AmountA), round2(controlAfter.AmountB-controlBefore.AmountB); dA != dB {
		t.Fatalf("client funds control moved %v on the ledger side but %v on the sub-ledger side", dA, dB)
	}
}

// An order raised by a cutover approved before the cursor existed — stored as
// "WAKALA", no cutover date, cursors at zero — is repaired on boot.
func TestBackfillCutoverOrdersDB(t *testing.T) {
	dsn := os.Getenv("JOURNAL_DSN")
	if dsn == "" {
		t.Skip("JOURNAL_DSN not set")
	}
	database, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatalf("connect: %v", err)
	}
	DB = database
	SynchronizeDatabase()
	EnsureChartOfAccountsSeeded()
	EnsureNeedsHoldingBackfilled()

	maker, _ := journalTestUsers(t)
	clientID, portfolioID := journalTestClient(t, maker)
	trustAccount, err := clientFundsAccount(clientID)
	if err != nil {
		t.Fatalf("trust account: %v", err)
	}
	const cutover = "2026-03-31"
	holdings := []OnboardingHoldingInput{{
		AssetClass: "WAKALA", CustodyAccount: "1220", Currency: "USD", FaceAmount: 1000000,
		ProfitRate: 8, StartDate: "2026-01-01", MaturityDate: "2027-01-01",
		ShariahCertRef: "SSB/CUT-3", Counterparty: "Absa Bank Kenya PLC",
	}}
	preview, err := ValidateOnboardingBatch(clientID, cutover, holdings, nil, nil, nil)
	if err != nil || len(preview.Errors) != 0 {
		t.Fatalf("validate holdings: %v %+v", err, preview.Errors)
	}
	id := preview.AssignedHoldingIDs[0].HoldingID
	lines := []LineInput{
		{AccountCode: "1220", HoldingID: id, Currency: "USD", Debit: 1000000},
		{AccountCode: trustAccount, Currency: "USD", Credit: 1000000},
	}
	result, err := ValidateOnboardingBatch(clientID, cutover, preview.Holdings, lines, nil, nil)
	if err != nil || len(result.Errors) != 0 {
		t.Fatalf("validate: %v %+v", err, result.Errors)
	}
	batch, err := SubmitOnboardingBatch(maker, clientID, cutover, portfolioID, "backfill", result.Holdings, result.Lines, nil, nil, nil)
	if err != nil {
		t.Fatalf("submit: %v", err)
	}
	approved, err := ApproveOnboardingBatch(maker, batch.ID)
	if err != nil {
		t.Fatalf("approve: %v", err)
	}
	orderID := *approved.Holdings[0].OrderID

	// Put the order back the way the old build left it.
	if err := DB.Model(&models.Order{}).Where("id = ?", orderID).Updates(map[string]any{
		"asset_class": "WAKALA", "cutover_date": nil,
		"profit_received_to_date": 0, "profit_accrued_to_date": 0,
	}).Error; err != nil {
		t.Fatalf("reset: %v", err)
	}

	BackfillCutoverOrders()

	var order models.Order
	if err := DB.First(&order, "id = ?", orderID).Error; err != nil {
		t.Fatalf("load: %v", err)
	}
	if order.AssetClass != fixedDepositAssetClass {
		t.Fatalf("asset class = %q, want %q", order.AssetClass, fixedDepositAssetClass)
	}
	if order.CutoverDate == nil || order.ProfitReceivedToDate <= 0 || order.ProfitAccruedToDate != order.ProfitReceivedToDate {
		t.Fatalf("cursor not seeded: cutover %v accrued %v received %v",
			order.CutoverDate, order.ProfitAccruedToDate, order.ProfitReceivedToDate)
	}
	seeded := order.ProfitReceivedToDate

	// Running it again changes nothing.
	BackfillCutoverOrders()
	DB.First(&order, "id = ?", orderID)
	if order.ProfitReceivedToDate != seeded {
		t.Fatalf("second run moved the cursor: %v -> %v", seeded, order.ProfitReceivedToDate)
	}
}
