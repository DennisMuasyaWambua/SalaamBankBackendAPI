package models

import "time"

import "fundmanagementbackend/internal/money"

/* ---- The day lock -------------------------------------------------------
   What makes a day's figures final. Sprint 7 of docs/PHASE_3_4_SPEC.md.

   Everything in Phases 3 and 4 produces numbers that can still move: a price
   gets corrected, a trade gets reversed, a valuation gets re-run. That is
   correct while the day is open and wrong the moment a client statement or a
   CMA return has gone out on those figures. The lock is the line between the
   two — after it, a backdated write is refused by the database, not merely
   discouraged.

   A lock is earned rather than taken. Nine gates are evaluated, each pass or
   fail recorded with its own count and reason, and a hard failure refuses the
   lock outright. Every attempt is kept: the record of what was wrong on the
   third try and fixed by the fourth is exactly what an inspector asks for.

   Reopening is possible, because a day sometimes has to be reopened — but it
   needs an approved request and a reason, and the reopening is on the record
   for as long as the day is. */

const (
	DayOpen            = "OPEN"
	DayPreflightFailed = "PREFLIGHT_FAILED"
	DayLocked          = "LOCKED"
	DayReopened        = "REOPENED"
)

// DayLock is one business date's state.
type DayLock struct {
	BusinessDate string `gorm:"type:date;primaryKey" json:"business_date"`
	Status       string `gorm:"size:16;not null;default:'OPEN';index" json:"status"`

	// How many attempts have been made. Kept on the row so a reader need not
	// count the gate results to know which attempt they are looking at.
	Attempts    int        `gorm:"not null;default:0" json:"attempts"`
	PreflightAt *time.Time `json:"preflight_at"`

	LockedByUserID *int64     `json:"locked_by_user_id"`
	LockedByName   string     `gorm:"size:160" json:"locked_by_name"`
	LockedAt       *time.Time `json:"locked_at"`

	ReopenedByUserID *int64     `json:"reopened_by_user_id"`
	ReopenedByName   string     `gorm:"size:160" json:"reopened_by_name"`
	ReopenedAt       *time.Time `json:"reopened_at"`
	ReopenReason     string     `gorm:"type:text" json:"reopen_reason"`
	// The approved request that authorised the reopening. Its own table
	// rather than ApprovalRequest, whose reference_id carries a foreign key
	// to orders — a day is not an order.
	ReopenRequestID *string `gorm:"type:char(36)" json:"reopen_request_id"`

	// Stamped at the lock, so the figures the day closed on can be read back
	// without re-deriving them from a book that has since moved on.
	PortfoliosValued int            `gorm:"not null;default:0" json:"portfolios_valued"`
	AUMBase          *money.Numeric `json:"aum_base"`
	BaseCurrency     string         `gorm:"size:3" json:"base_currency"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Closed reports whether the date refuses a backdated write. A reopened day
// is open again — that is the point of reopening it.
func (d DayLock) Closed() bool { return d.Status == DayLocked }

const (
	GateHard = "HARD"
	GateSoft = "SOFT"
)

// The gates, by code. A closed list, because each one is a question somebody
// has to be able to ask of a past attempt: "was the trial balance out on the
// third try?" is only answerable if the code is stable.
const (
	GateApprovalsPending      = "APPROVALS_PENDING"
	GateReconBreaksOpen       = "RECON_BREAKS_OPEN"
	GateBreachesUnreviewed    = "BREACHES_UNREVIEWED"
	GatePricesStale           = "PRICES_STALE"
	GateValuationsComplete    = "VALUATIONS_COMPLETE"
	GateTrialBalanceBalanced  = "TRIAL_BALANCE_BALANCED"
	GatePositionsDivergent    = "POSITIONS_DIVERGENT"
	GateExpectedIncomeOverdue = "EXPECTED_INCOME_OVERDUE"
	GateFXRatesPresent        = "FX_RATES_PRESENT"
	GatePrecedingDayLocked    = "PRECEDING_DAY_LOCKED"
)

// DayCloseGateResult is one gate's outcome on one attempt.
//
// Every attempt is kept rather than the latest overwriting the last. What was
// failing on attempt three and passing on attempt four is the record of the
// day actually being closed properly, and overwriting it would leave only the
// happy ending.
type DayCloseGateResult struct {
	BusinessDate string `gorm:"type:date;primaryKey" json:"business_date"`
	AttemptNo    int    `gorm:"primaryKey" json:"attempt_no"`
	GateCode     string `gorm:"size:32;primaryKey" json:"gate_code"`

	Severity string `gorm:"size:8;not null" json:"severity"`
	Passed   bool   `gorm:"not null" json:"passed"`
	// What was wrong, in words a reader can act on. Never just "failed".
	Detail string `gorm:"type:text;not null" json:"detail"`
	// How many items are behind the failure, so a reader can tell one stale
	// price from two hundred.
	ItemCount   int       `gorm:"not null;default:0" json:"item_count"`
	EvaluatedAt time.Time `gorm:"not null" json:"evaluated_at"`
}

const (
	ReopenPending  = "PENDING"
	ReopenApproved = "APPROVED"
	ReopenRejected = "REJECTED"
	ReopenUsed     = "USED"
)

// DayReopenRequest is somebody asking for a locked day to be opened again.
//
// Its own table, for the same reason a ledger draft has one: ApprovalRequest
// carries a foreign key from reference_id to orders, and a business date is
// not an order. The shape is the same — a requester, an approver who cannot
// be the requester, and a reason on the record.
//
// A request is consumed when it is used, so one approval cannot reopen a day
// twice. Reopening a closed day is the single most consequential thing in
// this module and it should cost a fresh approval every time.
type DayReopenRequest struct {
	ID           string `gorm:"type:char(36);primaryKey" json:"id"`
	BusinessDate string `gorm:"type:date;not null;index" json:"business_date"`
	// At least twenty characters, enforced in the service and by a check
	// constraint: this is the record of why figures that had been published
	// were allowed to change.
	Reason string `gorm:"type:text;not null" json:"reason"`
	State  string `gorm:"size:12;not null;default:'PENDING';index" json:"state"`

	RequestedByUserID int64  `gorm:"not null" json:"requested_by_user_id"`
	RequestedByName   string `gorm:"size:160" json:"requested_by_name"`

	DecidedByUserID *int64     `json:"decided_by_user_id"`
	DecidedByName   string     `gorm:"size:160" json:"decided_by_name"`
	DecidedAt       *time.Time `json:"decided_at"`
	DecisionNote    string     `gorm:"type:text" json:"decision_note"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}
