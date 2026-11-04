package models

import (
	"time"

	"fundmanagementbackend/internal/money"
)

/* ---- Mandate rules -----------------------------------------------------
   What a portfolio is and is not allowed to hold, as data. Sprint 7 of
   docs/PHASE_3_4_SPEC.md.

   The firm already has two registers that look like this and are not: the
   risk-appetite limits are the Board's own tolerances, measured monthly
   against the firm as a whole, and the IPS allocation bands are the
   strategic mix a portfolio is built to. Neither is checked against a
   specific trade before it is placed, and neither produces a dated breach
   record with an owner.

   This is that third thing: a rule that can be evaluated against one
   portfolio's positions on one date, before a trade and after it, and that
   leaves a breach on file when it fails. Where a rule restates a
   risk-appetite limit the threshold is read from that register rather than
   copied — see mandate_rules.go's resolveThreshold — so the Board's figure
   stays the one figure.

   Rules are versioned by effective date rather than edited, like the fee
   terms and for the same reason: a trade allowed last month was allowed
   under the rules in force then. */

const (
	MandateScopePortfolio = "PORTFOLIO"
	MandateScopeFund      = "FUND"
	MandateScopeFirm      = "FIRM"
)

// What the rule restricts.
const (
	RuleAssetClassBand    = "ASSET_CLASS_BAND"
	RuleSingleSecurityCap = "SINGLE_SECURITY_CAP"
	RuleIssuerCap         = "ISSUER_CAP"
	RuleRelatedPartyCap   = "RELATED_PARTY_CAP"
	RuleCounterpartyCap   = "COUNTERPARTY_CAP"
	RuleCurrencyCap       = "CURRENCY_CAP"
	RuleMinCash           = "MIN_CASH"
	RuleMaxTenorMonths    = "MAX_TENOR_MONTHS"
	RuleRestrictedList    = "RESTRICTED_LIST"
)

// What the threshold is expressed in.
const (
	MeasurePctOfPortfolioNAV = "PCT_OF_PORTFOLIO_NAV"
	MeasurePctOfFirmAUM      = "PCT_OF_FIRM_AUM"
	MeasureAbsoluteBase      = "ABSOLUTE_BASE_CCY"
	MeasureMonths            = "MONTHS"
	MeasureBoolean           = "BOOLEAN"
)

const (
	RuleOpLTE     = "LTE"
	RuleOpGTE     = "GTE"
	RuleOpBetween = "BETWEEN"
	RuleOpNotIn   = "NOT_IN"
)

const (
	RuleWindowPointInTime = "POINT_IN_TIME"
	RuleWindowMonthEnd    = "MONTH_END"
)

// MandateRule is one restriction, in force over a period.
type MandateRule struct {
	ID    string `gorm:"type:char(36);primaryKey" json:"id"`
	Scope string `gorm:"size:12;not null;index" json:"scope"`
	// Set on the scope it belongs to and null on the others.
	PortfolioID *string `gorm:"type:char(36);index" json:"portfolio_id"`
	FundID      *string `gorm:"type:char(36);index" json:"fund_id"`
	// The IPS version the rule came from, where it came from one. The
	// specification called this mandate_version_id and made it mandatory;
	// here it is optional, because a rule can also come straight from a
	// regulation — the related-party cap is Licensing Regs 2025 reg 39 and
	// belongs to no IPS document.
	IPSDocumentID *string `gorm:"type:char(36)" json:"ips_document_id"`

	RuleType string `gorm:"size:32;not null" json:"rule_type"`
	Measure  string `gorm:"size:32;not null" json:"measure"`
	// What the rule is about: an asset class code, an issuer id, a currency,
	// a security id. Null where the rule needs no key — MIN_CASH does not.
	ScopeKey string `gorm:"size:80;index" json:"scope_key"`

	Operator     string         `gorm:"size:8;not null" json:"operator"`
	ThresholdMin *money.Numeric `json:"threshold_min"`
	ThresholdMax *money.Numeric `json:"threshold_max"`
	// Where set, the threshold is read from the risk-appetite register under
	// this code instead of from the columns above — so the Board's figure
	// stays the one figure, and moving it there moves it here.
	LimitCode string `gorm:"size:60" json:"limit_code"`

	Severity string `gorm:"size:8;not null;default:'HARD'" json:"severity"`
	Window   string `gorm:"size:16;not null;default:'POINT_IN_TIME'" json:"window"`
	// A rule can bite before a trade, after it, or both. A tenor cap is only
	// meaningful before — once the instrument is held, its maturity is a
	// fact rather than a choice.
	AppliesPreTrade  bool `gorm:"not null;default:true" json:"applies_pre_trade"`
	AppliesPostTrade bool `gorm:"not null;default:true" json:"applies_post_trade"`

	SourceClause  string  `gorm:"size:80" json:"source_clause"`
	Notes         string  `gorm:"type:text" json:"notes"`
	EffectiveFrom string  `gorm:"type:date;not null;index" json:"effective_from"`
	EffectiveTo   *string `gorm:"type:date" json:"effective_to"`

	CreatedByUserID int64     `json:"created_by_user_id"`
	CreatedByName   string    `gorm:"size:160" json:"created_by_name"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

const (
	BreachOpen      = "OPEN"
	BreachReviewed  = "REVIEWED"
	BreachCorrected = "CORRECTED"
	BreachAccepted  = "ACCEPTED"
)

// How the breach came about. Worth recording, because the two call for
// different responses: an active breach is somebody having placed a trade
// that broke a rule, and a passive one is the market having moved the
// percentage — the holding did not change, its share of the portfolio did.
const (
	BreachActive  = "ACTIVE"
	BreachPassive = "PASSIVE"
)

// MandateBreach is one rule failing on one date, with the figures.
//
// Dated and kept, never deleted. A breach that was corrected the next day
// still happened, and the record of it is what shows the monitoring works.
type MandateBreach struct {
	ID            string  `gorm:"type:char(36);primaryKey" json:"id"`
	MandateRuleID string  `gorm:"type:char(36);not null;index" json:"mandate_rule_id"`
	PortfolioID   *string `gorm:"type:char(36);index" json:"portfolio_id"`
	AsOf          string  `gorm:"type:date;not null;index" json:"as_of"`

	// Denormalised so a breach reads without joining a rule that may since
	// have been superseded.
	RuleType string `gorm:"size:32;not null" json:"rule_type"`
	ScopeKey string `gorm:"size:80" json:"scope_key"`
	Measure  string `gorm:"size:32;not null" json:"measure"`
	Severity string `gorm:"size:8;not null" json:"severity"`

	MeasuredValue money.Numeric  `gorm:"not null" json:"measured_value"`
	ThresholdMin  *money.Numeric `json:"threshold_min"`
	ThresholdMax  *money.Numeric `json:"threshold_max"`
	// By how much, so a reader can tell a rounding from a problem.
	Excess money.Numeric `gorm:"not null;default:0" json:"excess"`

	Origin      string `gorm:"size:8;not null;default:'PASSIVE'" json:"origin"`
	Status      string `gorm:"size:12;not null;default:'OPEN';index" json:"status"`
	Description string `gorm:"type:text" json:"description"`

	// Reviewing a breach is a judgement: corrected, or accepted with a
	// reason. Either way it needs a name and a note, and the day close gates
	// on breaches nobody has reviewed.
	ReviewNote       string     `gorm:"type:text" json:"review_note"`
	ReviewedByUserID *int64     `json:"reviewed_by_user_id"`
	ReviewedByName   string     `gorm:"size:160" json:"reviewed_by_name"`
	ReviewedAt       *time.Time `json:"reviewed_at"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Unreviewed reports whether the breach still needs somebody's judgement,
// which is what the day close gates on.
func (b MandateBreach) Unreviewed() bool { return b.Status == BreachOpen }
