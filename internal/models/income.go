package models

import (
	"time"

	"fundmanagementbackend/internal/money"
)

/* ---- Accrued profit, and the income that is expected ------------------
   Sprint 4 of docs/PHASE_3_4_SPEC.md.

   Two tables, answering two different questions.

   AccrualState is how much profit a holding has already had posted. It
   exists because of how the accrual has to be calculated: each day posts the
   difference between the rounded cumulative figure and what has gone out
   already, not a rounded daily amount. A daily figure posted repeatedly
   drifts — 31 days of a rounded 17,123.29 overstates by seven cents — and
   over a term that becomes a balance nobody can explain. Keeping the
   cumulative total is what makes the series exact at every date, with the
   last period absorbing whatever the rounding left.

   ExpectedIncomeItem is what the firm is owed and has not yet been paid.
   The guide (§6) asks for income to be forecast and then matched as the cash
   arrives, rather than waiting for somebody to notice a receipt: a coupon
   that never turns up is only visible if it was expected. */

// AccrualState is one holding's running accrual within one period.
//
// Keyed by period start as well as portfolio and security, so a new coupon
// period starts its own series rather than continuing the last one — which
// is what lets a distribution clear its period to exactly zero.
type AccrualState struct {
	PortfolioID string `gorm:"type:char(36);primaryKey" json:"portfolio_id"`
	SecurityID  string `gorm:"type:char(36);primaryKey" json:"security_id"`
	PeriodStart string `gorm:"type:date;primaryKey" json:"period_start"`
	PeriodEnd   string `gorm:"type:date;not null" json:"period_end"`

	// How far the accrual has been taken. A date rather than a count, so a
	// gap in the runs is visible rather than silently skipped.
	AccruedTo string `gorm:"type:date;not null" json:"accrued_to"`
	// What has actually been posted, cumulatively. The figure the next
	// posting is the difference from.
	CumulativePosted money.Numeric `gorm:"not null" json:"cumulative_posted"`
	Currency         string        `gorm:"size:3;not null" json:"currency"`
	DayCount         string        `gorm:"size:12;not null" json:"day_count_convention"`
	// The principal the accrual is struck on, frozen when the period opened:
	// a holding that changes size mid-period opens a new period rather than
	// retrospectively re-accruing the old one.
	Principal money.Numeric `gorm:"not null" json:"principal"`
	RatePct   money.Numeric `gorm:"not null" json:"rate_pct"`

	// Set when the period's distribution has been paid and the accrual
	// cleared, so a settled period is never accrued again.
	SettledAt *time.Time `json:"settled_at"`
	UpdatedAt time.Time  `json:"updated_at"`
}

/* ---- Expected income --------------------------------------------------- */

const (
	IncomeEventDistribution = "PROFIT_DISTRIBUTION"
	IncomeEventDividend     = "DIVIDEND"
	IncomeEventMaturity     = "MATURITY"
)

const (
	// Forecast from the security master's own terms: nobody has confirmed it.
	ExpectedForecast = "FORECAST"
	// The amount has been confirmed, by an announcement or an advice.
	ExpectedConfirmed = "CONFIRMED"
	ExpectedMatched   = "MATCHED"
	// Received, but not for what was expected. The difference is the finding.
	ExpectedPartMatched = "PART_MATCHED"
	// Past its pay date with nothing received: the state the forecast exists
	// to surface.
	ExpectedOverdue   = "OVERDUE"
	ExpectedWritten   = "WRITTEN_OFF"
	ExpectedCancelled = "CANCELLED"
)

// ExpectedIncomeItem is one payment a portfolio is owed on a date.
//
// Keyed to whichever thing the payment hangs off, and exactly one of the
// two is set. A security, once a holding is on the security master — the
// shape the guide assumes. Or the order that was placed, which is what
// every forecast runs off today: the placement book and the security
// master were never linked, so a deposit's own profit schedule has no
// security to point at. See services/expected_income.go, which is the only
// thing that writes these.
type ExpectedIncomeItem struct {
	ID          string  `gorm:"type:char(36);primaryKey" json:"id"`
	PortfolioID string  `gorm:"type:char(36);not null;index" json:"portfolio_id"`
	SecurityID  *string `gorm:"type:char(36);index" json:"security_id,omitempty"`
	OrderID     *string `gorm:"type:char(36);index" json:"order_id,omitempty"`
	EventType   string  `gorm:"size:24;not null" json:"event_type"`

	// The period the payment covers, so a distribution can be tied back to
	// the accrual it settles. Both are empty on a payment that covers no
	// period at all: a maturity returns the capital on a date, it does not
	// earn over one.
	PeriodStart *string `gorm:"type:date" json:"period_start,omitempty"`
	PeriodEnd   *string `gorm:"type:date" json:"period_end,omitempty"`
	PayDate     string  `gorm:"type:date;not null;index" json:"pay_date"`

	EntitledQuantity money.Numeric `gorm:"not null" json:"entitled_quantity"`
	GrossExpected    money.Numeric `gorm:"not null" json:"gross_expected"`
	// What the registrar deducts at source, which is why a payout arrives
	// net and why matching on the gross figure never works.
	WithholdingExpected money.Numeric `gorm:"not null" json:"withholding_expected"`
	NetExpected         money.Numeric `gorm:"not null" json:"net_expected"`
	Currency            string        `gorm:"size:3;not null" json:"currency"`

	Status string `gorm:"size:16;not null;default:'FORECAST';index" json:"status"`
	// What was actually received, and against which entry.
	MatchedAmount        money.Numeric `gorm:"not null" json:"matched_amount"`
	MatchVariance        money.Numeric `gorm:"not null" json:"match_variance"`
	MatchedTransactionID *string       `gorm:"type:char(36)" json:"matched_transaction_id"`
	Note                 string        `gorm:"type:text" json:"note"`

	// Idempotency for the generator: one row per security, portfolio, event
	// and pay date however many times the forecast runs.
	ForecastKey string    `gorm:"size:160;not null;uniqueIndex" json:"forecast_key"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}
