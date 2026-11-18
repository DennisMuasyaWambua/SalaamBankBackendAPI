package models

import (
	"time"

	"fundmanagementbackend/internal/money"
)

/* ---- Valuation ----------------------------------------------------------
   What a portfolio was worth on a date, and every input it was worked out
   from. Sprint 6 of docs/PHASE_3_4_SPEC.md.

   The whole table exists for one requirement the guide puts first: a
   valuation has to be reproducible. Re-running it next year must give the
   same figure to the cent, which means the inputs cannot be re-read live —
   the quantity, the price row, the FX rate and the accrued profit are all
   stored on the line that used them, and a hash over those inputs is stored
   on the header. If the hash matches, the figure matches; if it does not,
   something underneath moved, and the stored lines say what.

   A valuation is never edited. A re-run supersedes, the same as a price and
   the same as a posted entry, so the figure a client statement was printed
   from can always be shown. */

// Prefixed, like the client chart's account codes, because the fund
// valuation in risk_and_funds.go already owns ValuationDraft and
// ValuationFinal. Two different things are being valued — a pooled fund and a
// client's own mandate — and a call site should not be able to reach for the
// wrong status by autocompleting a shorter name.
const (
	PortfolioValuationDraft      = "DRAFT"
	PortfolioValuationFinal      = "FINAL"
	PortfolioValuationSuperseded = "SUPERSEDED"
)

// PortfolioValuation is one portfolio's NAV on one date.
//
// Distinct from FundValuation, which values the pooled vehicle: this is the
// client's own mandate, and the two are struck on different books.
type PortfolioValuation struct {
	ID           string `gorm:"type:char(36);primaryKey" json:"id"`
	PortfolioID  string `gorm:"type:char(36);not null;index:idx_valuation_lookup" json:"portfolio_id"`
	AsOf         string `gorm:"type:date;not null;index:idx_valuation_lookup" json:"as_of"`
	BaseCurrency string `gorm:"size:3;not null" json:"base_currency"`
	Status       string `gorm:"size:12;not null;default:'DRAFT';index" json:"status"`

	/* The composition. Each component is kept rather than only the total,
	   because "the NAV moved" is never the question anybody actually has —
	   they want to know which part of it moved. */

	SettledCash            money.Numeric `gorm:"not null;default:0" json:"settled_cash"`
	UnsettledReceivable    money.Numeric `gorm:"not null;default:0" json:"unsettled_receivable"`
	UnsettledPayable       money.Numeric `gorm:"not null;default:0" json:"unsettled_payable"`
	InvestmentsMarketValue money.Numeric `gorm:"not null;default:0" json:"investments_market_value"`
	// Held apart from market value because a clean price excludes it and a
	// dirty price includes it: added once, from the ledger's own accrual,
	// rather than hoped for in the price.
	AccruedProfit money.Numeric `gorm:"not null;default:0" json:"accrued_profit"`
	// What the client owes in fees and has not yet been invoiced for. A
	// liability of the portfolio, so NAV is after it.
	AccruedFees      money.Numeric `gorm:"not null;default:0" json:"accrued_fees"`
	OtherAssets      money.Numeric `gorm:"not null;default:0" json:"other_assets"`
	OtherLiabilities money.Numeric `gorm:"not null;default:0" json:"other_liabilities"`
	NetAssetValue    money.Numeric `gorm:"not null;default:0" json:"net_asset_value"`

	// Only where the portfolio is invested through a fund that issues units.
	// A segregated mandate has no unit price and should not be given one.
	UnitsInIssue *money.Numeric `json:"units_in_issue"`
	NavPerUnit   *money.Numeric `json:"nav_per_unit"`

	// How many holdings were priced on something outside their staleness
	// window. Kept on the header so a reader never has to trust a NAV
	// without knowing what it was struck on, and so the day close can gate
	// on it without re-deriving anything.
	PriceExceptionCount int `gorm:"not null;default:0" json:"price_exception_count"`
	HardPriceExceptions int `gorm:"not null;default:0" json:"hard_price_exceptions"`

	// Bumped whenever the arithmetic changes. Two valuations with the same
	// inputs hash but different engine versions are allowed to differ, and
	// this is what explains it.
	EngineVersion string `gorm:"size:16;not null" json:"engine_version"`
	// SHA-256 over every input: the quantity, price row, FX rate and accrued
	// figure of each line. Equal hashes must give equal NAVs.
	InputsSHA256 string `gorm:"size:64;not null" json:"inputs_sha256"`

	// The revaluation entry this valuation posted, where it posted one.
	RevaluationTransactionID *string `gorm:"type:char(36)" json:"revaluation_transaction_id"`
	// Set on the old row when a re-run supersedes it.
	SupersededByValuationID *string `gorm:"type:char(36)" json:"superseded_by_valuation_id"`

	ComputedAt        time.Time  `gorm:"not null" json:"computed_at"`
	ComputedByUserID  *int64     `json:"computed_by_user_id"`
	FinalisedByUserID *int64     `json:"finalised_by_user_id"`
	FinalisedByName   string     `gorm:"size:160" json:"finalised_by_name"`
	FinalisedAt       *time.Time `json:"finalised_at"`

	Lines []PortfolioValuationLine `gorm:"foreignKey:ValuationID" json:"lines,omitempty"`
}

// PortfolioValuationLine is one holding as that valuation saw it.
//
// Every input is stored, not just the result: the quantity replayed, the id
// of the exact price row used, its age, and the FX rate. This is what makes
// the figure defensible a year later, when the price has been corrected
// twice and the rate has moved.
type PortfolioValuationLine struct {
	ValuationID string `gorm:"type:char(36);primaryKey" json:"valuation_id"`
	SecurityID  string `gorm:"type:char(36);primaryKey" json:"security_id"`
	// Denormalised so a stored valuation reads without joining a master that
	// may since have been renumbered.
	SecurityCode   string `gorm:"size:40" json:"security_code"`
	AssetClassCode string `gorm:"size:20" json:"asset_class_code"`

	Quantity money.Numeric `gorm:"not null" json:"quantity"`
	// Null only where nothing could be priced, which is an exception the
	// header counts rather than an error that stops the run.
	PriceID     *string       `gorm:"type:char(36)" json:"price_id"`
	MarketPrice money.Numeric `gorm:"not null;default:0" json:"market_price"`
	// Null where nothing could be priced. A date column cannot hold an empty
	// string, and defaulting it to the valuation date would claim a price was
	// struck on a day no price exists for.
	PriceDate    *string `gorm:"type:date" json:"price_date"`
	PriceAgeDays int     `gorm:"not null;default:0" json:"price_age_days"`
	PriceStale   bool    `gorm:"not null" json:"price_stale"`
	// UNIT or PCT_PAR, recorded because the two read the same price
	// differently and a reader checking the arithmetic needs to know which
	// was applied.
	Quotation string `gorm:"size:12;not null;default:'UNIT'" json:"quotation"`

	MarketValue   money.Numeric `gorm:"not null;default:0" json:"market_value"`
	AccruedProfit money.Numeric `gorm:"not null;default:0" json:"accrued_profit"`
	Currency      string        `gorm:"size:3;not null" json:"currency"`
	FXRate        money.Numeric `gorm:"not null;default:1" json:"fx_rate"`
	FXRateDate    *string       `gorm:"type:date" json:"fx_rate_date"`
	// Market value plus accrued, restated into the portfolio's base currency.
	MarketValueBase money.Numeric `gorm:"not null;default:0" json:"market_value_base"`
	// What the holding cost, carried here so unrealised gain is on the line
	// rather than recomputed by every reader.
	CostBase      money.Numeric `gorm:"not null;default:0" json:"cost_base"`
	UnrealisedPnL money.Numeric `gorm:"not null;default:0" json:"unrealised_pnl"`
}

/* ---- Fees ---------------------------------------------------------------
   What the firm charges for running the mandate, and the accrual that makes
   it a liability of the portfolio day by day rather than a surprise at
   invoice time.

   The specification hung fee terms off a `mandate_version_id`. This
   repository has no such table — its versioned mandate is IPSDocument — so
   the terms are scoped and effective-dated here instead, the same shape the
   IPS, the asset-class universe and the risk-appetite limits already use: a
   firm default, overridden per fund or per portfolio. Effective dating is
   what the mandate version was for, and this gets it without inventing a
   table nothing else would read. */

const (
	FeeScopeFirm      = "FIRM"
	FeeScopeFund      = "FUND"
	FeeScopePortfolio = "PORTFOLIO"
)

const (
	FeeTypeManagement  = "MANAGEMENT"
	FeeTypePerformance = "PERFORMANCE"
	FeeTypeAdmin       = "ADMIN"
)

const (
	// What the rate is charged on.
	FeeBaseClosingNAV      = "CLOSING_NAV"
	FeeBaseAverageDailyNAV = "AVERAGE_DAILY_NAV"
	FeeBaseCommitted       = "COMMITTED_CAPITAL"
)

const (
	FeeAccrualDaily   = "DAILY"
	FeeAccrualMonthly = "MONTHLY"
)

// MandateFeeTerms is one fee schedule, in force over a period.
//
// Never edited in place. Changing a fee closes the current row and opens a
// new one, because a fee charged last month was charged under the terms in
// force then and an edited row would silently restate it.
type MandateFeeTerms struct {
	ID    string `gorm:"type:char(36);primaryKey" json:"id"`
	Scope string `gorm:"size:12;not null;default:'FIRM';index" json:"scope"`
	// Set on the scope it belongs to and null on the others.
	PortfolioID *string `gorm:"type:char(36);index" json:"portfolio_id"`
	FundID      *string `gorm:"type:char(36);index" json:"fund_id"`

	FeeType string `gorm:"size:16;not null" json:"fee_type"`
	FeeBase string `gorm:"size:20;not null" json:"fee_base"`
	// Basis points a year. Integer on purpose: a fee is agreed as "125 bps",
	// and storing 0.0125 invites somebody to write 1.25.
	AnnualRateBps *int `json:"annual_rate_bps"`
	// Required: an accrual with no stated convention is a guess, and the
	// difference between ACT/365 and ACT/360 on a year's fee is real money.
	DayCountConvention string `gorm:"size:12;not null" json:"day_count_convention"`
	AccrualFrequency   string `gorm:"size:12;not null;default:'DAILY'" json:"accrual_frequency"`
	InvoiceFrequency   string `gorm:"size:12;not null;default:'MONTHLY'" json:"invoice_frequency"`

	// Performance fees only.
	HurdleRateBps *int `json:"hurdle_rate_bps"`
	HighWaterMark bool `gorm:"not null" json:"high_water_mark"`

	EffectiveFrom string  `gorm:"type:date;not null;index" json:"effective_from"`
	EffectiveTo   *string `gorm:"type:date" json:"effective_to"`

	Notes           string    `gorm:"type:text" json:"notes"`
	CreatedByUserID int64     `json:"created_by_user_id"`
	CreatedByName   string    `gorm:"size:160" json:"created_by_name"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`

	Tiers []MandateFeeTier `gorm:"foreignKey:FeeTermsID" json:"tiers,omitempty"`
}

// MandateFeeTier is a band of the fee base charged at its own rate.
//
// Where tiers exist they replace the flat rate: the fee is the sum over the
// bands the base actually reaches, not the rate of the band it lands in. The
// difference on a 600 million base between those two readings is large, and
// the first is what a tiered fee schedule means.
type MandateFeeTier struct {
	FeeTermsID string        `gorm:"type:char(36);primaryKey" json:"fee_terms_id"`
	TierNo     int           `gorm:"primaryKey" json:"tier_no"`
	LowerBound money.Numeric `gorm:"not null;default:0" json:"lower_bound"`
	// Null on the top band, which has no ceiling.
	UpperBound *money.Numeric `json:"upper_bound"`
	RateBps    int            `gorm:"not null" json:"rate_bps"`
}

// FeeAccrualState is how far a portfolio's fee has been accrued, and on what.
//
// The same cumulative method the profit accrual uses: what is posted is the
// delta of the rounded running total, never a rounded daily figure, so a
// year of accruals cannot drift from the year's fee by the sum of 365
// roundings.
type FeeAccrualState struct {
	PortfolioID string `gorm:"type:char(36);primaryKey" json:"portfolio_id"`
	FeeType     string `gorm:"size:16;primaryKey" json:"fee_type"`
	// The invoice period being accrued into.
	PeriodStart string `gorm:"type:date;primaryKey" json:"period_start"`
	PeriodEnd   string `gorm:"type:date;not null" json:"period_end"`
	Currency    string `gorm:"size:3;not null" json:"currency"`
	// The last date accrued to, inclusive.
	AccruedTo string `gorm:"type:date;not null" json:"accrued_to"`
	// The rounded cumulative actually posted to date, which is what the next
	// delta is measured against.
	CumulativePosted money.Numeric `gorm:"not null;default:0" json:"cumulative_posted"`
	// The same figure before rounding, carried forward rather than recomputed.
	//
	// Both are kept because each answers a different question. The posted
	// figure is what the ledger holds; the exact one is what the period has
	// actually earned, and the next delta is the difference between the
	// rounded exact figure and what has gone out. Recomputing the exact
	// figure from the NAV series instead would mean re-reading valuations
	// that may since have been superseded — so the period's history would
	// change under it.
	CumulativeExact money.Numeric `gorm:"not null;default:0" json:"cumulative_exact"`
	// The terms the period was opened under, frozen so a mid-period change
	// cannot restate days already accrued.
	FeeTermsID    string    `gorm:"type:char(36);not null" json:"fee_terms_id"`
	AnnualRateBps int       `gorm:"not null" json:"annual_rate_bps"`
	Convention    string    `gorm:"size:12;not null" json:"convention"`
	FeeBase       string    `gorm:"size:20;not null" json:"fee_base"`
	UpdatedAt     time.Time `json:"updated_at"`
}
