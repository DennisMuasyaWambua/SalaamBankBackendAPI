package models

import "time"

/* ---- The CMA returns calendar ------------------------------------------
   Licensing Regulations 2025, reg 40: monthly capital adequacy, management
   accounts and portfolio reports are due within 15 days of the period end;
   quarterly within 15 days; half-yearly within 30 days; annual within 3
   months. The guide names this plainly as its own screen — "CMA Returns
   calendar with due dates and sign-off" — distinct from any one return's
   own content.

   Two tables. CMAReturnType is the six obligations reg 40 actually lists,
   held as data rather than code so a future amendment to the filing window
   is a row edited, not a deploy — the same reasoning HolidayCalendar and
   SettlementRule are seeded rather than hardcoded. CMAReturnObligation is
   one period's instance of one of those six, generated ahead of time so a
   due date exists to miss before anyone is late.

   What is filed is deliberately out of scope here except for the one return
   type this system already produces in full: Capital Adequacy links to the
   existing CMAReport (see cma_report.go) by period, so opening, approving
   and viewing that return stays exactly where it already is. The other five
   — management accounts, the portfolio report, and the quarterly,
   half-yearly and annual returns — are not yet modelled as returns in their
   own right (docs/GAP_ANALYSIS.md §3.17), so an obligation for one of them
   tracks only that it is owed, by when, by whom, and whether it has gone —
   not what was in it. */

// CMAReturnType is one of the six return obligations reg 40 lists.
type CMAReturnType struct {
	// A short, stable code — never renamed once obligations exist under it,
	// since CMAReturnObligation.ReturnTypeCode points at this by value
	// rather than by a foreign key GORM would cascade.
	Code string `gorm:"size:30;primaryKey" json:"code"`
	Name string `gorm:"size:120;not null" json:"name"`
	// MONTHLY, QUARTERLY, HALF_YEARLY or ANNUAL — how often a period ends
	// and a fresh obligation is owed.
	Frequency string `gorm:"size:12;not null" json:"frequency"`
	// The filing window, as calendar days from the period end, or as
	// months where the window is itself stated in months (the annual
	// return's "within 3 months"). Exactly one of the two is set; reg 40
	// states every window one way or the other, never as a day count that
	// happens to equal whole months.
	DueDays   *int `gorm:"column:due_days" json:"due_days,omitempty"`
	DueMonths *int `gorm:"column:due_months" json:"due_months,omitempty"`
	// Capital Adequacy is the one return type this system files in full —
	// see CMAReport. Blank for the other five, which this calendar tracks
	// as an obligation only.
	LinkedReport string `gorm:"size:20;not null;default:''" json:"linked_report,omitempty"`
	Active       bool   `gorm:"not null;default:true" json:"active"`
	SortOrder    int    `json:"sort_order"`
}

const (
	CMAFrequencyMonthly    = "MONTHLY"
	CMAFrequencyQuarterly  = "QUARTERLY"
	CMAFrequencyHalfYearly = "HALF_YEARLY"
	CMAFrequencyAnnual     = "ANNUAL"
)

// LinkedReportCapitalAdequacy marks the one return type CMAReturnObligation
// ties back to an existing models.CMAReport.
const LinkedReportCapitalAdequacy = "CAPITAL_ADEQUACY"

// Where one obligation stands. Filing itself is an act outside this system —
// nobody here submits to the regulator's own portal — so Submitted is
// recorded on the strength of whoever says they did it, the same way a
// special fund's distribution is recorded on the strength of the advice
// rather than recomputed.
const (
	CMAReturnNotStarted = "NOT_STARTED"
	CMAReturnInProgress = "IN_PROGRESS"
	CMAReturnPrepared   = "PREPARED"
	CMAReturnSubmitted  = "SUBMITTED"
)

// CMAReturnObligation is one period's instance of one return type: a due
// date generated ahead of time, and who owns getting it filed.
//
// Unique on (return type, period end) so regenerating the calendar can never
// double a period, the same guarantee ExpectedIncomeItem's own ForecastKey
// gives the income forecast.
type CMAReturnObligation struct {
	ID             string `gorm:"type:char(36);primaryKey" json:"id"`
	ReturnTypeCode string `gorm:"size:30;not null;uniqueIndex:idx_cma_obligation_period" json:"return_type_code"`
	// A human label for the period this obligation covers — "November 2026"
	// for a monthly return, "Q4 2026" for a quarterly one, "H2 2026",
	// "FY2026" — worked out from Frequency and PeriodEnd rather than typed
	// in, so it can never name a different period than the dates say.
	PeriodLabel string `gorm:"size:20;not null" json:"period_label"`
	PeriodStart string `gorm:"type:date;not null" json:"period_start"`
	PeriodEnd   string `gorm:"type:date;not null;uniqueIndex:idx_cma_obligation_period" json:"period_end"`
	DueDate     string `gorm:"type:date;not null;index" json:"due_date"`

	// Named rather than assumed: the guide's §8 asks for an owner per
	// return, the same way it asks for one each on KYC, valuation and fees.
	OwnerUserID *int64 `json:"owner_user_id"`

	Status string `gorm:"size:12;not null;default:'NOT_STARTED';index" json:"status"`

	// Capital Adequacy's own return, once one has been opened for this
	// period — see services/cma_reports.go. Nil for every other return type,
	// and for Capital Adequacy before a report exists yet.
	CMAReportID *string `gorm:"type:char(36)" json:"cma_report_id,omitempty"`

	SubmittedAt     *time.Time `json:"submitted_at"`
	SubmittedByUser *int64     `json:"submitted_by_user_id"`
	SubmittedNote   string     `gorm:"type:text" json:"submitted_note,omitempty"`
	// The CMA's own acknowledgement reference, where the portal issues one
	// — evidence a filing happened, for whoever audits this later.
	SubmissionReference string `gorm:"size:120" json:"submission_reference,omitempty"`

	// Sign-off is distinct from submission: Capital Adequacy already carries
	// its own preparer/approver pair on CMAReport, so this is the one
	// signature the other five return types get, naming that somebody with
	// authority has looked at what went out.
	SignedOffAt     *time.Time `json:"signed_off_at"`
	SignedOffByUser *int64     `json:"signed_off_by_user_id"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}
