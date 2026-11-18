package services

// WE-8 of docs/PHASE_3_4_SPEC.md: a day close blocked, then locked, then the
// locked day refusing a backdated write — from the database as well as from
// the service — and reopened only against an approved request.
//
// Against a real database, because the two things that matter most here are a
// trigger and an advisory lock, and neither exists in a fake.
//
//	DAYCLOSE_DSN="host=localhost ... dbname=... sslmode=disable" \
//	    go test ./internal/services/ -run DayCloseDB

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

func TestDayCloseDB(t *testing.T) {
	dsn := os.Getenv("DAYCLOSE_DSN")
	if dsn == "" {
		t.Skip("DAYCLOSE_DSN not set")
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
	closer := &models.User{ID: 9501, Name: "D7 Closer", Email: "d7closer@example.test", RoleID: role.ID}
	approver := &models.User{ID: 9502, Name: "D7 Approver", Email: "d7approver@example.test", RoleID: role.ID}
	for _, user := range []*models.User{closer, approver} {
		if err := DB.Where("id = ?", user.ID).FirstOrCreate(user).Error; err != nil {
			t.Fatalf("seed user: %v", err)
		}
	}

	// A date in the past with nothing else going on, so the gates are
	// reporting on this test's own book rather than on the sample data.
	const closeDate = "2026-09-30"

	portfolio := models.Portfolio{
		ID: uuid.NewString(), Name: "D7 Day Close Test", Currency: "KES",
		Status: "ACTIVE", PlacementAmount: 5_000_000,
	}
	if err := DB.Create(&portfolio).Error; err != nil {
		t.Fatalf("seed portfolio: %v", err)
	}
	security := seedParQuotedSukuk(t, closer)
	seedHolding(t, closer, approver, portfolio.ID, security.ID,
		"5000000", "4950000.00", "2026-09-01")

	if _, err := IngestPrices(closer, []PriceInput{{
		SecurityID: security.ID, PriceDate: closeDate,
		PriceType: models.PriceTypeClean, Price: "100.000",
		Source: models.PriceSourceFeedCBK,
	}}); err != nil {
		t.Fatalf("price: %v", err)
	}

	t.Run("a day with no valuation cannot be closed", func(t *testing.T) {
		preflight, err := PreflightDay(closer, closeDate)
		if err != nil {
			t.Fatalf("preflight: %v", err)
		}
		if preflight.CanLock {
			t.Fatal("a day with an unvalued portfolio should not be closable")
		}
		if preflight.AttemptNo != 1 {
			t.Errorf("attempt = %d, want 1", preflight.AttemptNo)
		}
		// Every gate is reported, not just the failing ones: the preflight is
		// a checklist, and a reader needs to see what passed too.
		if len(preflight.Gates) != len(dayCloseGates) {
			t.Errorf("gates = %d, want all %d", len(preflight.Gates), len(dayCloseGates))
		}
		if !gateFailed(preflight, models.GateValuationsComplete) {
			t.Error("VALUATIONS_COMPLETE should be failing")
		}
		// Each failure says what to go and do, with a count.
		for _, result := range preflight.Gates {
			if result.Detail == "" {
				t.Errorf("%s reported no detail", result.Code)
			}
		}

		// And the attempt is on file, which is the point of recording it.
		results, err := DayCloseAttempts(closeDate)
		if err != nil {
			t.Fatalf("attempts: %v", err)
		}
		if len(results) != len(dayCloseGates) {
			t.Errorf("stored %d gate results, want %d", len(results), len(dayCloseGates))
		}
	})

	t.Run("locking a blocked day is refused with the reasons", func(t *testing.T) {
		_, err := LockDay(closer, closeDate)
		if err == nil {
			t.Fatal("a blocked day should not lock")
		}
		serviceError, ok := err.(*Error)
		if !ok || serviceError.Status != 409 {
			t.Fatalf("want 409 E_DAY_CLOSE_BLOCKED, got %v", err)
		}
		// The refusal carries the work, not just the fact of refusal.
		if !strings.Contains(serviceError.Message, "valued") {
			t.Errorf("the refusal should name what is outstanding: %s", serviceError.Message)
		}

		lock, err := DayLockFor(closeDate)
		if err != nil {
			t.Fatalf("read the lock: %v", err)
		}
		if lock.Status != models.DayPreflightFailed {
			t.Errorf("status = %s, want PREFLIGHT_FAILED", lock.Status)
		}
	})

	t.Run("an unreviewed breach blocks the day", func(t *testing.T) {
		// A rule the portfolio plainly fails: a cash floor on a portfolio
		// holding nothing but a sukuk.
		rule, err := SetMandateRule(closer, MandateRuleInput{
			Scope: models.MandateScopePortfolio, PortfolioID: &portfolio.ID,
			RuleType: models.RuleMinCash, Measure: models.MeasurePctOfPortfolioNAV,
			Operator: models.RuleOpGTE, ThresholdMin: "5",
			Severity: models.GateHard, EffectiveFrom: "2026-01-01",
			SourceClause: "IPS 4.3", Notes: "At least a twentieth in cash.",
		})
		if err != nil {
			t.Fatalf("set rule: %v", err)
		}

		// Valued first, because a percentage of NAV needs a NAV.
		if _, err := RunPortfolioValuation(closer, approver, ValuationRunInput{
			AsOf: closeDate, PortfolioIDs: []string{portfolio.ID},
		}); err != nil {
			t.Fatalf("value: %v", err)
		}

		evaluation, err := EvaluateMandate(portfolio.ID, closeDate)
		if err != nil {
			t.Fatalf("evaluate: %v", err)
		}
		if evaluation.HardFailed == 0 {
			t.Fatalf("the cash floor should fail: %+v", evaluation.Rules)
		}

		report, err := RunMandateSweep(closer, closeDate, []string{portfolio.ID})
		if err != nil {
			t.Fatalf("sweep: %v", err)
		}
		if report.Breaches != 1 {
			t.Fatalf("breaches raised = %d, want 1", report.Breaches)
		}

		// A sweep run twice must not raise the same breach twice.
		again, err := RunMandateSweep(closer, closeDate, []string{portfolio.ID})
		if err != nil {
			t.Fatalf("second sweep: %v", err)
		}
		if again.Breaches != 0 || again.Existing != 1 {
			t.Errorf("a repeat sweep raised %d and found %d existing, want 0 and 1",
				again.Breaches, again.Existing)
		}

		preflight, err := PreflightDay(closer, closeDate)
		if err != nil {
			t.Fatalf("preflight: %v", err)
		}
		if !gateFailed(preflight, models.GateBreachesUnreviewed) {
			t.Error("an unreviewed breach should block the day")
		}
		if gateFailed(preflight, models.GateValuationsComplete) {
			t.Error("the portfolio is valued now, so that gate should pass")
		}

		// The breach was raised by the market's shape rather than by a trade,
		// so it is passive — and reviewed rather than reversed.
		breaches, err := ListMandateBreaches(models.BreachOpen, portfolio.ID)
		if err != nil {
			t.Fatalf("list breaches: %v", err)
		}
		if len(breaches) != 1 {
			t.Fatalf("open breaches = %d, want 1", len(breaches))
		}
		if breaches[0].Origin != models.BreachPassive {
			t.Errorf("origin = %s, want PASSIVE for a sweep's finding", breaches[0].Origin)
		}
		if breaches[0].MandateRuleID != rule.ID {
			t.Error("the breach should name the rule it failed")
		}

		// A review needs a reason.
		if _, err := ReviewMandateBreach(approver, breaches[0].ID, models.BreachAccepted, "ok"); err == nil {
			t.Error("a two-character review note should be refused")
		}
		reviewed, err := ReviewMandateBreach(approver, breaches[0].ID, models.BreachAccepted,
			"Accepted: the mandate is being rebalanced on the first of next month")
		if err != nil {
			t.Fatalf("review: %v", err)
		}
		if reviewed.Status != models.BreachAccepted || reviewed.ReviewedByUserID == nil {
			t.Error("a reviewed breach should record the decision and who made it")
		}
	})

	t.Run("an open reconciliation break blocks the day", func(t *testing.T) {
		account := seedTrustAccount(t, closer, portfolio.ID)

		// A statement showing money the book has no record of.
		if _, err := LoadBankStatement(closer, StatementInput{
			CashAccountID: account.ID, StatementDate: closeDate,
			OpeningBalance: "0.00", ClosingBalance: "250000.00",
			Lines: []StatementLineInput{{
				LineNo: 1, ValueDate: closeDate,
				Description: "INWARD RTGS UNKNOWN SOURCE", Amount: "250000.00",
			}},
		}); err != nil {
			t.Fatalf("load statement: %v", err)
		}

		recon, err := RunCashReconciliation(closer, account.ID, closeDate)
		if err != nil {
			t.Fatalf("reconcile: %v", err)
		}
		if recon.BreakCount == 0 {
			t.Fatal("a receipt with nothing behind it is a break")
		}
		if recon.Status != models.ReconOpen {
			t.Errorf("status = %s, want OPEN while a break stands", recon.Status)
		}

		breaks, err := ListBreaks("OPEN_ANY", recon.ID)
		if err != nil {
			t.Fatalf("list breaks: %v", err)
		}
		var missingInternal *models.ReconciliationBreak
		for index := range breaks {
			if breaks[index].BreakType == models.BreakMissingInternal {
				missingInternal = &breaks[index]
			}
		}
		if missingInternal == nil {
			t.Fatalf("want a MISSING_INTERNAL break, got %d breaks", len(breaks))
		}

		preflight, err := PreflightDay(closer, closeDate)
		if err != nil {
			t.Fatalf("preflight: %v", err)
		}
		if !gateFailed(preflight, models.GateReconBreaksOpen) {
			t.Error("an open break should block the day — Conduct of Business regs 28 to 30")
		}

		// Closing a break needs a written resolution.
		if _, err := ResolveBreak(approver, missingInternal.ID, models.BreakResolved, "done"); err == nil {
			t.Error("a four-character resolution should be refused")
		}
		for index := range breaks {
			if _, err := ResolveBreak(approver, breaks[index].ID, models.BreakWrittenOff,
				"Traced to a client deposit posted to the wrong portfolio; corrected separately"); err != nil {
				t.Fatalf("resolve: %v", err)
			}
		}

		// And the preparer cannot sign the reconciliation off.
		if _, err := SignOffReconciliation(closer, recon.ID); err == nil {
			t.Fatal("the preparer should not be able to sign off their own reconciliation")
		}
		signed, err := SignOffReconciliation(approver, recon.ID)
		if err != nil {
			t.Fatalf("sign off: %v", err)
		}
		if signed.Status != models.ReconSignedOff {
			t.Errorf("status = %s, want SIGNED_OFF", signed.Status)
		}
	})

	var lockedAt *models.DayLock

	t.Run("with everything dealt with, the day locks", func(t *testing.T) {
		preflight, err := PreflightDay(closer, closeDate)
		if err != nil {
			t.Fatalf("preflight: %v", err)
		}
		if !preflight.CanLock {
			for _, result := range preflight.Gates {
				if !result.Passed {
					t.Logf("%s (%s): %s", result.Code, result.Severity, result.Detail)
				}
			}
			t.Fatal("every hard gate should pass by now")
		}

		lockedAt, err = LockDay(closer, closeDate)
		if err != nil {
			t.Fatalf("lock: %v", err)
		}
		if lockedAt.Status != models.DayLocked {
			t.Errorf("status = %s, want LOCKED", lockedAt.Status)
		}
		if lockedAt.LockedByUserID == nil || *lockedAt.LockedByUserID != closer.ID {
			t.Error("a lock should record who made it")
		}
		// The figures the day closed on are stamped, so they can be read back
		// without re-deriving them from a book that has since moved on.
		if lockedAt.PortfoliosValued == 0 {
			t.Error("the lock should stamp how many portfolios were valued")
		}
		if lockedAt.AUMBase == nil || lockedAt.AUMBase.IsZero() {
			t.Error("the lock should stamp the AUM it closed on")
		}

		if _, err := LockDay(closer, closeDate); err == nil {
			t.Error("locking a locked day should be refused")
		}
	})

	// WE-8's centrepiece: the refusal is the database's, not only the
	// service's.
	t.Run("a locked day refuses a backdated posting", func(t *testing.T) {
		err := withLedgerTransaction(func(tx *gorm.DB) error {
			amount, _ := money.NumericFromString("1000.00")
			lines := []ledgerLine{
				{
					AccountCode: AccClientCash, AccountRole: models.RoleCash,
					Side: models.SideDebit, ValueDate: closeDate, Currency: "KES",
					Amount: amount, FXRate: money.NumericFromInt(1),
				},
				{
					AccountCode: AccClientContributions, AccountRole: models.RoleClientCapital,
					Side: models.SideCredit, ValueDate: closeDate, Currency: "KES",
					Amount: amount, FXRate: money.NumericFromInt(1),
				},
			}
			_, err := postLedgerTransaction(tx, closer, approver, PostLedgerInput{
				TransactionType: models.LedgerCashDeposit, PortfolioID: portfolio.ID,
				BaseCurrency: "KES", TradeDate: closeDate, SettlementDate: closeDate,
				Narration: "should be refused", Lines: lines,
			})
			return err
		})
		if err == nil {
			t.Fatal("a posting dated on a locked day should be refused")
		}
		// The service refuses it first, with a sentence a caller can act on.
		if !strings.Contains(strings.ToLower(err.Error()), "locked") {
			t.Errorf("the refusal should say the day is locked: %v", err)
		}
	})

	// And again with the service bypassed entirely, which is the whole reason
	// the trigger exists.
	t.Run("the database refuses it even with the service bypassed", func(t *testing.T) {
		transactionID := uuid.NewString()
		// Every NOT NULL column is supplied, so what refuses the row is the
		// trigger rather than a constraint — which is the thing under test.
		err := DB.Exec(`
			INSERT INTO transaction_lines
			    (id, transaction_id, line_no, portfolio_id, account_code, account_role,
			     side, value_date, currency, amount, fx_rate, base_amount, quantity)
			VALUES (?, ?, 1, ?, 'C1010', 'CASH', 'DEBIT', ?, 'KES', 1, 1, 1, 0)`,
			uuid.NewString(), transactionID, portfolio.ID, closeDate).Error
		if err == nil {
			t.Fatal("a direct INSERT onto a locked day should be refused by the trigger")
		}
		if !strings.Contains(err.Error(), "E_DAY_LOCKED") {
			t.Errorf("want E_DAY_LOCKED from trg_lines_day_lock, got %v", err)
		}
	})

	t.Run("a day after the lock still accepts a posting", func(t *testing.T) {
		// The guard is "on or before the locked day", not "anything near it":
		// the firm has to be able to keep trading.
		seedHolding(t, closer, approver, portfolio.ID, security.ID,
			"1000000", "1000000.00", "2026-10-05")
	})

	/* ---- Reopening ------------------------------------------------------ */

	t.Run("reopening without an approved request is refused", func(t *testing.T) {
		if _, err := ReopenDay(closer, closeDate, uuid.NewString()); err == nil {
			t.Fatal("a reopening with no request should be refused")
		}

		if _, err := RequestDayReopen(closer, closeDate, "wrong price"); err == nil {
			t.Error("a reason under twenty characters should be refused")
		}

		request, err := RequestDayReopen(closer, closeDate,
			"The custodian sent a corrected statement for 30 September after the day was locked")
		if err != nil {
			t.Fatalf("request: %v", err)
		}

		// Still locked: asking is not reopening.
		lock, err := DayLockFor(closeDate)
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		if lock.Status != models.DayLocked {
			t.Errorf("status = %s, want LOCKED while the request is pending", lock.Status)
		}

		// And the unapproved request does not work either.
		if _, err := ReopenDay(closer, closeDate, request.ID); err == nil {
			t.Fatal("a pending request should not reopen the day")
		}

		// The requester cannot approve their own request.
		if _, err := DecideDayReopen(closer, request.ID, true, ""); err == nil {
			t.Fatal("self-approval of a reopening should be refused")
		}

		if _, err := DecideDayReopen(approver, request.ID, true, "Corrected statement seen"); err != nil {
			t.Fatalf("approve: %v", err)
		}

		reopened, err := ReopenDay(closer, closeDate, request.ID)
		if err != nil {
			t.Fatalf("reopen: %v", err)
		}
		if reopened.Status != models.DayReopened {
			t.Errorf("status = %s, want REOPENED", reopened.Status)
		}
		if len(reopened.ReopenReason) < 20 {
			t.Error("the reopening should carry the reason that justified it")
		}
		if reopened.ReopenRequestID == nil {
			t.Error("the reopening should name the approval behind it")
		}

		// The approval is spent: a second reopening needs a fresh one.
		if _, err := ReopenDay(closer, closeDate, request.ID); err == nil {
			t.Fatal("an approval should not reopen a day twice")
		}

		// And a backdated posting is accepted again, which is what reopening
		// a day is for.
		seedHolding(t, closer, approver, portfolio.ID, security.ID,
			"100000", "100000.00", closeDate)
	})

	t.Run("the calendar shows what happened", func(t *testing.T) {
		calendar, err := DayCloseCalendar("2026-09-01", "2026-10-31")
		if err != nil {
			t.Fatalf("calendar: %v", err)
		}
		var found bool
		for _, lock := range calendar {
			if lock.BusinessDate == closeDate {
				found = true
				if lock.Status != models.DayReopened {
					t.Errorf("%s reads as %s, want REOPENED", closeDate, lock.Status)
				}
			}
		}
		if !found {
			t.Errorf("%s should be on the calendar", closeDate)
		}

		// Every attempt is still on file, including the ones that failed.
		results, err := DayCloseAttempts(closeDate)
		if err != nil {
			t.Fatalf("attempts: %v", err)
		}
		attempts := map[int]bool{}
		for _, result := range results {
			attempts[result.AttemptNo] = true
		}
		if len(attempts) < 3 {
			t.Errorf("attempts on file = %d, want at least 3 — the failures are the record",
				len(attempts))
		}
	})

	t.Run("a day that has not happened cannot be closed", func(t *testing.T) {
		future := time.Now().AddDate(0, 0, 3).Format(dateLayout)
		if _, err := PreflightDay(closer, future); err == nil {
			t.Fatal("a future date should be refused")
		}
	})
}

/* ---- helpers ----------------------------------------------------------- */

func gateFailed(preflight *DayClosePreflight, code string) bool {
	for _, result := range preflight.Gates {
		if result.Code == code {
			return !result.Passed
		}
	}
	return false
}

// seedTrustAccount is a segregated client-money account for the portfolio —
// the thing Conduct of Business regs 28 to 30 require to be reconciled.
func seedTrustAccount(t *testing.T, actor *models.User, portfolioID string) *models.PortfolioCashAccount {
	t.Helper()
	account := models.PortfolioCashAccount{
		ID: uuid.NewString(), PortfolioID: portfolioID, Currency: "KES",
		AccountKind: models.CashAccountTrust, BankName: "D7 Test Bank",
		AccountName: "SIBK Client Trust", Last4: "4471",
		IsSegregatedTrust: true, IsPrimary: true,
		OpenedOn: "2026-01-01", CreatedByUserID: actor.ID,
	}
	if err := DB.Create(&account).Error; err != nil {
		t.Fatalf("seed trust account: %v", err)
	}
	return &account
}
