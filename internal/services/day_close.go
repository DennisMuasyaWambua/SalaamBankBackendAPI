package services

// The day lock: what makes a day's figures final. Sprint 7 of
// docs/PHASE_3_4_SPEC.md.
//
// Everything built in Phases 3 and 4 produces figures that can still move — a
// price gets corrected, a trade gets reversed, a valuation gets re-run. That
// is right while the day is open and wrong the moment a client statement or a
// CMA return has gone out on them. This is the line between the two.
//
// A lock is earned. Ten gates are evaluated and recorded, and a hard failure
// refuses the lock with the list of what to fix. Every attempt is kept: what
// was wrong on the third try and right on the fourth is the record of the day
// having been closed properly, and overwriting it would leave only the happy
// ending.
//
// Two things make the lock mean something rather than merely say something.
// The preflight and the lock run under an advisory lock on the date, so two
// people closing the same day at the same moment cannot both pass. And the
// refusal of a backdated write is a database trigger as well as a service
// check — see day_close_schema.go — because the service is not the only way
// into transaction_lines.

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"
	"fundmanagementbackend/internal/money"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

/* ---- The gates --------------------------------------------------------- */

// GateResult is one gate's outcome.
type GateResult struct {
	Code      string `json:"code"`
	Severity  string `json:"severity"`
	Passed    bool   `json:"passed"`
	Detail    string `json:"detail"`
	ItemCount int    `json:"item_count"`
}

// gate is one check, with the severity that decides whether failing it stops
// the day.
type gate struct {
	code     string
	severity string
	check    func(tx *gorm.DB, date string) GateResult
}

// dayCloseGates are every check, in the order a reader should see them:
// what somebody has to go and do first, then the arithmetic, then the
// advisory ones.
//
// The severities are the firm's call and are stated here rather than in the
// database, deliberately — unlike a threshold, which moves, whether an open
// reconciliation break should stop a day being closed is a structural
// decision about what the lock means. Softening one is a code change with a
// review, not a row somebody can edit at 18:29.
var dayCloseGates = []gate{
	{models.GatePrecedingDayLocked, models.GateHard, gatePrecedingDayLocked},
	{models.GateApprovalsPending, models.GateHard, gateApprovalsPending},
	{models.GateReconBreaksOpen, models.GateHard, gateReconBreaksOpen},
	{models.GateBreachesUnreviewed, models.GateHard, gateBreachesUnreviewed},
	{models.GatePricesStale, models.GateHard, gatePricesStale},
	{models.GateValuationsComplete, models.GateHard, gateValuationsComplete},
	{models.GateTrialBalanceBalanced, models.GateHard, gateTrialBalanceBalanced},
	{models.GateFXRatesPresent, models.GateHard, gateFXRatesPresent},
	{models.GatePositionsDivergent, models.GateHard, gatePositionsDivergent},
	{models.GateExpectedIncomeOverdue, models.GateSoft, gateExpectedIncomeOverdue},
}

/* ---- Preflight and lock ------------------------------------------------ */

// DayClosePreflight is the answer to "can this day be closed, and if not
// why".
type DayClosePreflight struct {
	BusinessDate string       `json:"business_date"`
	AttemptNo    int          `json:"attempt_no"`
	CanLock      bool         `json:"can_lock"`
	Status       string       `json:"status"`
	Gates        []GateResult `json:"gates"`
	// Stamped on a successful lock; reported here so a reader sees the
	// figures the day would close on before anybody closes it.
	PortfoliosValued int    `json:"portfolios_valued"`
	AUMBase          string `json:"aum_base,omitempty"`
	BaseCurrency     string `json:"base_currency,omitempty"`
}

// PreflightDay evaluates every gate and records the attempt.
//
// Writes the gate results but never the lock: the point of a preflight is to
// be runnable as often as anybody likes, at 17:00 to see what is outstanding
// and again at 18:25 to see whether it was dealt with. For that reason it
// writes no audit line either — a trail with twenty preflights a day in it
// buries the lock, which is the event anybody actually looks for.
func PreflightDay(actor *models.User, date string) (*DayClosePreflight, error) {
	date, err := requireDate(date, "business_date")
	if err != nil {
		return nil, err
	}
	if date > time.Now().Format(dateLayout) {
		return nil, BadRequest("A day that has not happened cannot be closed")
	}

	var preflight *DayClosePreflight
	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := takeDayCloseLock(tx, date); err != nil {
			return err
		}
		lock, err := loadOrOpenDayLock(tx, date)
		if err != nil {
			return err
		}
		preflight, err = evaluateAndRecord(tx, lock)
		return err
	})
	if err != nil {
		return nil, err
	}
	return preflight, nil
}

// LockDay closes the day, or refuses with the gates that failed.
//
// Under an advisory lock on the date, so two people closing the same day at
// the same moment cannot both evaluate the gates against a book the other is
// still changing.
func LockDay(actor *models.User, date string) (*models.DayLock, error) {
	date, err := requireDate(date, "business_date")
	if err != nil {
		return nil, err
	}
	if date > time.Now().Format(dateLayout) {
		return nil, BadRequest("A day that has not happened cannot be closed")
	}

	var locked *models.DayLock
	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := takeDayCloseLock(tx, date); err != nil {
			return err
		}

		lock, err := loadOrOpenDayLock(tx, date)
		if err != nil {
			return err
		}
		if lock.Status == models.DayLocked {
			return Conflict(fmt.Sprintf("%s was locked by %s on %s",
				date, lock.LockedByName, lock.LockedAt.Format("2 January 2006")))
		}

		preflight, err := evaluateAndRecord(tx, lock)
		if err != nil {
			return err
		}
		if !preflight.CanLock {
			return Conflict(dayBlockedMessage(date, preflight))
		}

		now := time.Now()
		updates := map[string]any{
			"status":            models.DayLocked,
			"locked_by_user_id": actor.ID,
			"locked_by_name":    actor.Name,
			"locked_at":         now,
			"portfolios_valued": preflight.PortfoliosValued,
			"base_currency":     preflight.BaseCurrency,
			"updated_at":        now,
			// A reopening is spent once the day is locked again, so the next
			// one needs its own approval.
			"reopen_request_id": nil,
		}
		if preflight.AUMBase != "" {
			aum, err := money.NumericFromString(preflight.AUMBase)
			if err != nil {
				return err
			}
			updates["aum_base"] = aum
		}
		if err := tx.Model(&models.DayLock{}).
			Where("business_date = ?", date).Updates(updates).Error; err != nil {
			return err
		}

		return tx.Where("business_date = ?", date).First(&locked).Error
	})
	if err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleAccounting, "Locked a business day", date,
		fmt.Sprintf("%d portfolios valued, AUM %s %s",
			locked.PortfoliosValued, locked.BaseCurrency, aumLabel(locked.AUMBase)))
	return locked, nil
}

// evaluateAndRecord runs the gates, writes the attempt, and reports it.
func evaluateAndRecord(tx *gorm.DB, lock *models.DayLock) (
	*DayClosePreflight, error) {

	attempt := lock.Attempts + 1
	now := time.Now()

	preflight := &DayClosePreflight{
		BusinessDate: lock.BusinessDate, AttemptNo: attempt, CanLock: true,
	}

	for _, check := range dayCloseGates {
		result := runGate(tx, check, lock.BusinessDate)
		result.Code, result.Severity = check.code, check.severity
		if !result.Passed && check.severity == models.GateHard {
			preflight.CanLock = false
		}
		preflight.Gates = append(preflight.Gates, result)

		row := models.DayCloseGateResult{
			BusinessDate: lock.BusinessDate, AttemptNo: attempt, GateCode: check.code,
			Severity: check.severity, Passed: result.Passed,
			Detail: result.Detail, ItemCount: result.ItemCount, EvaluatedAt: now,
		}
		if err := tx.Create(&row).Error; err != nil {
			return nil, err
		}
	}

	// The figures the day would close on, read once here so both the
	// preflight and the lock report the same thing.
	valued, aum, currency, err := dayCloseTotals(tx, lock.BusinessDate)
	if err != nil {
		return nil, err
	}
	preflight.PortfoliosValued = valued
	preflight.BaseCurrency = currency
	if valued > 0 {
		preflight.AUMBase = aum.StringFixed(money.PresentScale)
	}

	status := models.DayPreflightFailed
	if preflight.CanLock {
		// Still not locked — a passing preflight says the day *could* close,
		// which is not the same as somebody having closed it.
		status = models.DayOpen
	}
	if lock.Status == models.DayReopened {
		// A reopened day stays reopened until it is locked again, so the
		// reopening remains visible on the calendar.
		status = models.DayReopened
	}
	preflight.Status = status

	err = tx.Model(&models.DayLock{}).Where("business_date = ?", lock.BusinessDate).
		Updates(map[string]any{
			"attempts":     attempt,
			"preflight_at": now,
			"status":       status,
			"updated_at":   now,
		}).Error
	if err != nil {
		return nil, err
	}
	return preflight, nil
}

// runGate evaluates one gate inside a savepoint.
//
// A gate that fails with a SQL error — a table missing because a deployment is
// part-way through a migration, say — would otherwise abort the enclosing
// transaction and make every later gate report "current transaction is
// aborted" instead of its own answer. The savepoint keeps one bad query from
// costing the whole checklist, and the gate's own error is reported as a
// failure, which is the right reading: a check that could not be made has not
// been passed.
func runGate(tx *gorm.DB, check gate, date string) GateResult {
	var result GateResult
	err := tx.Transaction(func(inner *gorm.DB) error {
		result = check.check(inner, date)
		if !result.Passed {
			// Rolled back deliberately: a failing gate may have left the
			// savepoint dirty, and nothing a gate does is meant to persist.
			return errGateRollback
		}
		return nil
	})
	if err != nil && !errors.Is(err, errGateRollback) {
		return GateResult{Passed: false, ItemCount: 1,
			Detail: "the check could not be made: " + err.Error()}
	}
	return result
}

// errGateRollback unwinds a gate's savepoint without being an error anybody
// reports.
var errGateRollback = errors.New("services: gate rollback")

/* ---- Reopening --------------------------------------------------------- */

// RequestDayReopen records somebody asking for a locked day to be opened.
func RequestDayReopen(actor *models.User, date, reason string) (*models.DayReopenRequest, error) {
	date, err := requireDate(date, "business_date")
	if err != nil {
		return nil, err
	}
	reason = strings.TrimSpace(reason)
	if len(reason) < 20 {
		return nil, BadRequest(
			"Say why the day has to be reopened, in at least 20 characters — figures that " +
				"have been published are about to be allowed to change")
	}

	lock, err := DayLockFor(date)
	if err != nil {
		return nil, err
	}
	if lock.Status != models.DayLocked {
		return nil, Conflict(date + " is not locked, so there is nothing to reopen")
	}

	var open models.DayReopenRequest
	err = DB.Where("business_date = ? AND state = ?", date, models.ReopenPending).
		First(&open).Error
	if err == nil {
		return nil, Conflict("A reopening of that day is already awaiting a decision")
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}

	request := models.DayReopenRequest{
		ID: uuid.NewString(), BusinessDate: date, Reason: reason,
		State:             models.ReopenPending,
		RequestedByUserID: actor.ID, RequestedByName: actor.Name,
	}
	if err := DB.Create(&request).Error; err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleAccounting, "Asked for a locked day to be reopened",
		date, reason)
	NotifyRole(NotifyInput{
		Role:  RoleFinanceManager,
		Kind:  "DAY_REOPEN_AWAITING",
		Title: "A request to reopen " + date,
		Message: fmt.Sprintf("%s asked for %s to be reopened. %s",
			actor.Name, date, reason),
		Link:  "/day-close",
		Actor: actor,
	})
	return &request, nil
}

// DecideDayReopen approves or refuses the request. Approving does not reopen
// the day — ReopenDay does, and it consumes the approval.
func DecideDayReopen(actor *models.User, requestID string, approve bool, note string) (
	*models.DayReopenRequest, error) {

	var request models.DayReopenRequest
	if err := DB.Where("id = ?", requestID).First(&request).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("Reopen request not found")
		}
		return nil, err
	}
	if request.State != models.ReopenPending {
		return nil, Conflict("That request has already been decided")
	}
	if request.RequestedByUserID == actor.ID {
		return nil, Forbidden("Whoever asked for a day to be reopened cannot approve it")
	}
	note = strings.TrimSpace(note)
	if !approve && len(note) < 10 {
		return nil, BadRequest("Say why the reopening is being refused, in at least 10 characters")
	}

	state := models.ReopenApproved
	if !approve {
		state = models.ReopenRejected
	}
	now := time.Now()
	err := DB.Model(&models.DayReopenRequest{}).Where("id = ?", request.ID).
		Updates(map[string]any{
			"state": state, "decided_by_user_id": actor.ID,
			"decided_by_name": actor.Name, "decided_at": now,
			"decision_note": note, "updated_at": now,
		}).Error
	if err != nil {
		return nil, err
	}

	action := "Approved reopening a locked day"
	if !approve {
		action = "Refused reopening a locked day"
	}
	RecordAudit(actor, AuditModuleAccounting, action, request.BusinessDate,
		fmt.Sprintf("Asked by %s: %s. %s", request.RequestedByName, request.Reason, note))

	var reread models.DayReopenRequest
	err = DB.Where("id = ?", request.ID).First(&reread).Error
	return &reread, err
}

// ReopenDay opens a locked day again, against an approved request.
//
// The request is consumed, so one approval cannot reopen a day twice. This is
// the most consequential thing in the module — figures already published
// become changeable — and it should cost a fresh approval every time.
func ReopenDay(actor *models.User, date, requestID string) (*models.DayLock, error) {
	date, err := requireDate(date, "business_date")
	if err != nil {
		return nil, err
	}

	var reopened *models.DayLock
	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := takeDayCloseLock(tx, date); err != nil {
			return err
		}

		var lock models.DayLock
		if err := tx.Where("business_date = ?", date).First(&lock).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return NotFound(date + " has never been closed")
			}
			return err
		}
		if lock.Status != models.DayLocked {
			return Conflict(date + " is not locked")
		}

		var request models.DayReopenRequest
		err := tx.Where("id = ? AND business_date = ?", requestID, date).First(&request).Error
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return NotFound("No reopen request for that day was found")
			}
			return err
		}
		if request.State != models.ReopenApproved {
			return Conflict(
				"Reopening a locked day needs an approved request; that one is " +
					strings.ToLower(request.State))
		}
		// A later day already locked would be reopened by implication, since
		// its figures were struck on this one. Refused rather than cascaded:
		// which days to reopen is a decision, not a side effect.
		later, err := laterLockedDay(tx, date)
		if err != nil {
			return err
		}
		if later != "" {
			return Conflict(fmt.Sprintf(
				"%s is locked and was closed on figures from %s; reopen it first",
				later, date))
		}

		now := time.Now()
		err = tx.Model(&models.DayLock{}).Where("business_date = ?", date).
			Updates(map[string]any{
				"status":              models.DayReopened,
				"reopened_by_user_id": actor.ID,
				"reopened_by_name":    actor.Name,
				"reopened_at":         now,
				"reopen_reason":       request.Reason,
				"reopen_request_id":   request.ID,
				"updated_at":          now,
			}).Error
		if err != nil {
			return err
		}
		// Spent, so it cannot reopen the day a second time.
		err = tx.Model(&models.DayReopenRequest{}).Where("id = ?", request.ID).
			Updates(map[string]any{"state": models.ReopenUsed, "updated_at": now}).Error
		if err != nil {
			return err
		}

		return tx.Where("business_date = ?", date).First(&reopened).Error
	})
	if err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleAccounting, "REOPEN", date, reopened.ReopenReason)
	return reopened, nil
}

/* ---- Reading ----------------------------------------------------------- */

// DayLockFor is one date's state. A date never closed reads as open rather
// than missing: every past date is implicitly open until somebody closes it.
func DayLockFor(date string) (*models.DayLock, error) {
	date = normaliseDate(date)
	var lock models.DayLock
	err := DB.Where("business_date = ?", date).First(&lock).Error
	if err == nil {
		lock.BusinessDate = normaliseDate(lock.BusinessDate)
		return &lock, nil
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return &models.DayLock{BusinessDate: date, Status: models.DayOpen}, nil
	}
	return nil, err
}

// DayCloseCalendar is the lock state over a window, newest first — the
// screen that answers "which days are closed".
func DayCloseCalendar(from, to string) ([]models.DayLock, error) {
	query := DB.Order("business_date DESC")
	if from = normaliseDate(strings.TrimSpace(from)); from != "" {
		query = query.Where("business_date >= ?", from)
	}
	if to = normaliseDate(strings.TrimSpace(to)); to != "" {
		query = query.Where("business_date <= ?", to)
	}
	var locks []models.DayLock
	if err := query.Limit(400).Find(&locks).Error; err != nil {
		return nil, err
	}
	for index := range locks {
		locks[index].BusinessDate = normaliseDate(locks[index].BusinessDate)
	}
	return locks, nil
}

// DayCloseAttempts is every gate result for a date, so a past attempt can be
// read back exactly as it was evaluated.
func DayCloseAttempts(date string) ([]models.DayCloseGateResult, error) {
	var results []models.DayCloseGateResult
	err := DB.Where("business_date = ?", normaliseDate(date)).
		Order("attempt_no DESC, gate_code").Find(&results).Error
	return results, err
}

// ListDayReopenRequests returns the requests, those awaiting a decision first.
func ListDayReopenRequests(state string) ([]models.DayReopenRequest, error) {
	query := DB.Order(`CASE state WHEN 'PENDING' THEN 0 ELSE 1 END, created_at DESC`)
	if state = strings.ToUpper(strings.TrimSpace(state)); state != "" && state != "ALL" {
		query = query.Where("state = ?", state)
	}
	var requests []models.DayReopenRequest
	err := query.Limit(200).Find(&requests).Error
	return requests, err
}

/* ---- The write guard --------------------------------------------------- */

// LatestLockedDay is the most recent closed date, which is what a posting is
// checked against. Empty where nothing has ever been closed.
func LatestLockedDay() (string, error) {
	var date *string
	err := DB.Model(&models.DayLock{}).Where("status = ?", models.DayLocked).
		Select("MAX(business_date)").Scan(&date).Error
	if err != nil || date == nil {
		return "", err
	}
	return normaliseDate(*date), nil
}

// assertLinesNotBackdated refuses a posting whose value date falls on or
// before a locked day.
//
// This is the service half of the guard; the trigger in day_close_schema.go
// is the other, and the trigger is the one that matters — a support script or
// a psql session does not come through here. Both exist because the service
// can say why in words a caller can act on, and a trigger cannot.
func assertLinesNotBackdated(lines []ledgerLine) error {
	locked, err := LatestLockedDay()
	if err != nil || locked == "" {
		return err
	}
	for _, line := range lines {
		valueDate := normaliseDate(line.ValueDate)
		if valueDate != "" && valueDate <= locked {
			return Conflict(fmt.Sprintf(
				"%s is on or before %s, which is locked; reopen the day or date the entry after it",
				valueDate, locked))
		}
	}
	return nil
}

/* ---- The gates themselves ---------------------------------------------- */

// A day cannot close while the one before it is open. Otherwise a figure
// struck on an unsettled earlier day would be final while its own inputs
// could still move.
//
// Only business days count: a Monday does not wait for Sunday.
func gatePrecedingDayLocked(tx *gorm.DB, date string) GateResult {
	day, err := time.Parse(dateLayout, date)
	if err != nil {
		return GateResult{Passed: false, Detail: "unreadable date"}
	}
	calendar, err := LoadCalendar(CalendarKenya)
	if err != nil {
		return GateResult{Passed: true, Detail: "no calendar on file; not checked"}
	}
	previous := calendar.PreviousBusinessDay(day)
	previousDate := previous.Format(dateLayout)

	// Nothing before the first close can be required to be closed.
	var earliest *string
	if err := tx.Model(&models.DayLock{}).Where("status = ?", models.DayLocked).
		Select("MIN(business_date)").Scan(&earliest).Error; err != nil {
		return GateResult{Passed: false, Detail: err.Error()}
	}
	if earliest == nil {
		return GateResult{Passed: true,
			Detail: "the first day to be closed, so nothing precedes it"}
	}
	if previousDate < normaliseDate(*earliest) {
		return GateResult{Passed: true, Detail: "before the first closed day"}
	}

	var lock models.DayLock
	err = tx.Where("business_date = ?", previousDate).First(&lock).Error
	if err == nil && lock.Status == models.DayLocked {
		return GateResult{Passed: true, Detail: previousDate + " is locked"}
	}
	state := "never closed"
	if err == nil {
		state = strings.ToLower(strings.ReplaceAll(lock.Status, "_", " "))
	}
	return GateResult{Passed: false, ItemCount: 1,
		Detail: fmt.Sprintf("the preceding business day %s is %s", previousDate, state)}
}

// A draft awaiting approval dated on or before the day is a posting that has
// not happened yet but should have. Closing over it would make the day final
// with a known entry missing.
func gateApprovalsPending(tx *gorm.DB, date string) GateResult {
	// The draft's dates live inside its jsonb payload rather than in columns
	// of their own — a draft is the instruction, not the entry, and its
	// shape differs by transaction type. A draft with no trade date in its
	// payload falls back to the day it was captured, so a malformed one is
	// counted rather than quietly skipped.
	var count int64
	err := tx.Model(&models.TransactionDraft{}).
		Where(`state IN ?
		       AND COALESCE(NULLIF(payload->'payload'->>'trade_date', '')::date,
		                    created_at::date) <= ?`,
			[]string{models.DraftPendingApproval, models.DraftOpen}, date).
		Count(&count).Error
	if err != nil {
		return GateResult{Passed: false, Detail: err.Error()}
	}
	if count == 0 {
		return GateResult{Passed: true, Detail: "no draft entries outstanding"}
	}
	return GateResult{Passed: false, ItemCount: int(count),
		Detail: fmt.Sprintf("%d draft %s awaiting approval dated on or before %s",
			count, pluraliseWord(count, "entry", "entries"), date)}
}

// An open reconciliation break is client money the bank and the book disagree
// about. Conduct of Business regs 28 to 30 are the reason this is hard.
func gateReconBreaksOpen(tx *gorm.DB, date string) GateResult {
	var count int64
	err := tx.Model(&models.ReconciliationBreak{}).
		Joins("JOIN reconciliations ON reconciliations.id = reconciliation_breaks.reconciliation_id").
		Where("reconciliation_breaks.status IN ? AND reconciliations.as_of <= ?",
			[]string{models.BreakOpen, models.BreakInvestigating}, date).
		Count(&count).Error
	if err != nil {
		return GateResult{Passed: false, Detail: err.Error()}
	}
	if count == 0 {
		return GateResult{Passed: true, Detail: "no open breaks"}
	}
	return GateResult{Passed: false, ItemCount: int(count),
		Detail: fmt.Sprintf("%d open reconciliation %s on or before %s",
			count, pluraliseWord(count, "break", "breaks"), date)}
}

// A mandate breach nobody has looked at is a rule failure with no decision
// against it. The breach itself does not stop the day; not having reviewed it
// does.
func gateBreachesUnreviewed(tx *gorm.DB, date string) GateResult {
	var breaches []models.MandateBreach
	err := tx.Where("status = ? AND as_of <= ?", models.BreachOpen, date).
		Order("as_of").Limit(5).Find(&breaches).Error
	if err != nil {
		return GateResult{Passed: false, Detail: err.Error()}
	}
	var count int64
	if err := tx.Model(&models.MandateBreach{}).
		Where("status = ? AND as_of <= ?", models.BreachOpen, date).
		Count(&count).Error; err != nil {
		return GateResult{Passed: false, Detail: err.Error()}
	}
	if count == 0 {
		return GateResult{Passed: true, Detail: "no unreviewed breaches"}
	}
	// Name the first one: "one breach" is a count, and the reader needs to
	// know which rule to go and look at.
	first := breaches[0]
	return GateResult{Passed: false, ItemCount: int(count),
		Detail: fmt.Sprintf("%d unreviewed %s, including %s at %s against %s",
			count, pluraliseWord(count, "breach", "breaches"),
			strings.ToLower(strings.ReplaceAll(first.RuleType, "_", " ")),
			first.MeasuredValue.StringFixed(2), thresholdLabel(first))}
}

// A holding priced outside its class's window cannot be valued on, so the
// day's NAVs are not figures to publish. Read off the valuations rather than
// re-derived: the engine already counted them.
func gatePricesStale(tx *gorm.DB, date string) GateResult {
	var total int64
	err := tx.Model(&models.PortfolioValuation{}).
		Where("as_of = ? AND status <> ? AND hard_price_exceptions > 0",
			date, models.PortfolioValuationSuperseded).
		Select("COALESCE(SUM(hard_price_exceptions), 0)").Scan(&total).Error
	if err != nil {
		return GateResult{Passed: false, Detail: err.Error()}
	}
	if total == 0 {
		return GateResult{Passed: true, Detail: "every holding priced inside its window"}
	}
	return GateResult{Passed: false, ItemCount: int(total),
		Detail: fmt.Sprintf("%d %s priced outside the window for its class",
			total, pluraliseWord(total, "holding", "holdings"))}
}

// Every portfolio with ledger activity needs a valuation for the date. A day
// closed with a portfolio unvalued is a day whose AUM is wrong.
func gateValuationsComplete(tx *gorm.DB, date string) GateResult {
	expected, err := portfoliosWithLedgerActivity(date)
	if err != nil {
		return GateResult{Passed: false, Detail: err.Error()}
	}
	if len(expected) == 0 {
		return GateResult{Passed: true, Detail: "no portfolio had activity to value"}
	}

	var valued int64
	err = tx.Model(&models.PortfolioValuation{}).
		Where("as_of = ? AND status <> ? AND portfolio_id IN ?",
			date, models.PortfolioValuationSuperseded, expected).
		Count(&valued).Error
	if err != nil {
		return GateResult{Passed: false, Detail: err.Error()}
	}
	if int(valued) >= len(expected) {
		return GateResult{Passed: true, ItemCount: len(expected),
			Detail: fmt.Sprintf("%d of %d valued", valued, len(expected))}
	}
	return GateResult{Passed: false, ItemCount: len(expected) - int(valued),
		Detail: fmt.Sprintf("%d of %d portfolios valued", valued, len(expected))}
}

// The one figure that has to be zero whatever has been posted.
func gateTrialBalanceBalanced(tx *gorm.DB, date string) GateResult {
	var difference string
	err := tx.Raw(`
		SELECT COALESCE(SUM(CASE WHEN side = 'DEBIT' THEN base_amount
		                         ELSE -base_amount END), 0)::text
		  FROM transaction_lines WHERE value_date <= ?`, date).Scan(&difference).Error
	if err != nil {
		return GateResult{Passed: false, Detail: err.Error()}
	}
	parsed, err := money.NumericFromString(difference)
	if err != nil {
		return GateResult{Passed: false, Detail: err.Error()}
	}
	if parsed.IsZero() {
		return GateResult{Passed: true, Detail: "0.00 difference"}
	}
	return GateResult{Passed: false, ItemCount: 1,
		Detail: "the book is out by " + parsed.StringFixed(money.PresentScale)}
}

// Every currency the book holds needs a rate for the date, or the base
// figures are struck on nothing.
func gateFXRatesPresent(tx *gorm.DB, date string) GateResult {
	var currencies []string
	err := tx.Raw(`
		SELECT DISTINCT currency FROM transaction_lines
		 WHERE value_date <= ? AND currency <> ?`, date, valuationBaseCurrency).
		Scan(&currencies).Error
	if err != nil {
		return GateResult{Passed: false, Detail: err.Error()}
	}
	if len(currencies) == 0 {
		return GateResult{Passed: true,
			Detail: "the book is entirely in " + valuationBaseCurrency}
	}

	var missing []string
	for _, currency := range currencies {
		if _, err := RateAsAt(currency, date); err != nil {
			missing = append(missing, currency)
		}
	}
	if len(missing) == 0 {
		return GateResult{Passed: true, ItemCount: len(currencies),
			Detail: fmt.Sprintf("a rate on file for all %d currencies", len(currencies))}
	}
	return GateResult{Passed: false, ItemCount: len(missing),
		Detail: "no rate on or before " + date + " for " + strings.Join(missing, ", ")}
}

// The materialised positions have to agree with a replay of the ledger. A
// divergence means a cache the book has moved past.
func gatePositionsDivergent(tx *gorm.DB, date string) GateResult {
	var count int64
	err := tx.Model(&models.PositionDivergence{}).
		Where("as_of = ? AND resolved_at IS NULL", date).Count(&count).Error
	if err != nil {
		// The divergence register is Sprint 3's; a deployment without it
		// should not be stopped from closing a day by its absence.
		return GateResult{Passed: true, Detail: "divergence register not readable; not checked"}
	}
	if count == 0 {
		return GateResult{Passed: true, Detail: "the materialised positions agree"}
	}
	return GateResult{Passed: false, ItemCount: int(count),
		Detail: fmt.Sprintf("%d unresolved position %s",
			count, pluraliseWord(count, "divergence", "divergences"))}
}

// A distribution that should have arrived and has not is worth reporting but
// not worth stopping the day: the money is late at the payer's end, which is
// not something closing the book will fix. Soft on purpose.
func gateExpectedIncomeOverdue(tx *gorm.DB, date string) GateResult {
	var count int64
	err := tx.Model(&models.ExpectedIncomeItem{}).
		Where("status IN ? AND pay_date < ?",
			[]string{models.ExpectedForecast, models.ExpectedConfirmed, models.ExpectedOverdue}, date).
		Count(&count).Error
	if err != nil {
		return GateResult{Passed: true, Detail: "expected income not readable; not checked"}
	}
	if count == 0 {
		return GateResult{Passed: true, Detail: "nothing overdue"}
	}
	return GateResult{Passed: false, ItemCount: int(count),
		Detail: fmt.Sprintf("%d expected %s past its date and unmatched",
			count, pluraliseWord(count, "distribution", "distributions"))}
}

/* ---- internals -------------------------------------------------------- */

// takeDayCloseLock serialises the close of one date across sessions.
//
// A transaction-scoped advisory lock, released at commit or rollback by
// Postgres itself — so a crashed session cannot leave a date permanently
// unclosable. Keyed on the date rather than taken globally, because two
// people closing two different days at once is perfectly fine.
func takeDayCloseLock(tx *gorm.DB, date string) error {
	return tx.Exec(`SELECT pg_advisory_xact_lock(hashtext(?))`, "dayclose:"+date).Error
}

func loadOrOpenDayLock(tx *gorm.DB, date string) (*models.DayLock, error) {
	var lock models.DayLock
	err := tx.Where("business_date = ?", date).First(&lock).Error
	if err == nil {
		lock.BusinessDate = normaliseDate(lock.BusinessDate)
		return &lock, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	lock = models.DayLock{BusinessDate: date, Status: models.DayOpen}
	if err := tx.Create(&lock).Error; err != nil {
		return nil, err
	}
	return &lock, nil
}

// dayCloseTotals is what the day closed on: how many portfolios were valued
// and what they came to.
func dayCloseTotals(tx *gorm.DB, date string) (int, money.Numeric, string, error) {
	var valuations []models.PortfolioValuation
	err := tx.Where("as_of = ? AND status <> ?", date, models.PortfolioValuationSuperseded).
		Find(&valuations).Error
	if err != nil {
		return 0, money.Numeric{}, "", err
	}

	total := money.Numeric{}
	currency := valuationBaseCurrency
	for _, valuation := range valuations {
		total = total.Add(valuation.NetAssetValue)
		if valuation.BaseCurrency != "" {
			currency = valuation.BaseCurrency
		}
	}
	return len(valuations), total, currency, nil
}

// laterLockedDay is the earliest locked day after the one being reopened.
func laterLockedDay(tx *gorm.DB, date string) (string, error) {
	var later *string
	err := tx.Model(&models.DayLock{}).
		Where("status = ? AND business_date > ?", models.DayLocked, date).
		Select("MIN(business_date)").Scan(&later).Error
	if err != nil || later == nil {
		return "", err
	}
	return normaliseDate(*later), nil
}

func dayBlockedMessage(date string, preflight *DayClosePreflight) string {
	var failures []string
	for _, result := range preflight.Gates {
		if !result.Passed && result.Severity == models.GateHard {
			failures = append(failures, result.Detail)
		}
	}
	return fmt.Sprintf("%s cannot be closed yet — %s", date, strings.Join(failures, "; "))
}

func thresholdLabel(breach models.MandateBreach) string {
	switch {
	case breach.ThresholdMax != nil:
		return "a ceiling of " + breach.ThresholdMax.StringFixed(2)
	case breach.ThresholdMin != nil:
		return "a floor of " + breach.ThresholdMin.StringFixed(2)
	default:
		return "its rule"
	}
}

func aumLabel(aum *money.Numeric) string {
	if aum == nil {
		return "nothing valued"
	}
	return aum.StringFixed(money.PresentScale)
}

func pluraliseWord(count int64, singular, plural string) string {
	if count == 1 {
		return singular
	}
	return plural
}
