package models

import (
	"time"

	"fundmanagementbackend/internal/money"
)

/* ---- The price master ---------------------------------------------------
   What each security was worth on each date, and where that figure came
   from. Sprint 5 of docs/PHASE_3_4_SPEC.md.

   Modelled on ExchangeRate, which already solved the same problem for FX:
   every figure actually used is stored rather than re-fetched, because a
   valuation produced today has to reproduce identically next year and cannot
   if its inputs are read live. A feed outage then degrades to yesterday's
   published price rather than to no valuation at all.

   Two rules the rest of the design follows from.

   A price is never overwritten. Correcting one supersedes it — the old row
   stays, flagged, pointing at its replacement — so a valuation signed off
   last month can still be shown the figure it was actually struck on. The
   same reason a posted ledger entry is reversed rather than edited.

   Staleness is data, not a constant. How old a price may be before it stops
   being usable differs by asset class — an equity three days stale is a
   problem, an independent property valuation a year old is normal — and the
   firm moves those thresholds. They are rows. */

// Where a figure came from. Recorded per price because it decides how much
// weight the figure carries: a feed close and somebody's override are both
// prices, and a reader has to be able to tell them apart.
const (
	PriceSourceFeedNSE      = "FEED_NSE"
	PriceSourceFeedCBK      = "FEED_CBK"
	PriceSourceCustodian    = "CUSTODIAN"
	PriceSourceCounterparty = "COUNTERPARTY"
	PriceSourceOverride     = "MANUAL_OVERRIDE"
	PriceSourceModel        = "MODEL"
	PriceSourceValuer       = "INDEPENDENT_VALUER"
)

// What the figure is. A clean price and a dirty one for the same sukuk on the
// same day are different numbers, and a valuation that mixed them would be
// wrong by the accrued profit.
const (
	PriceTypeClose     = "CLOSE"
	PriceTypeMid       = "MID"
	PriceTypeClean     = "CLEAN"
	PriceTypeDirty     = "DIRTY"
	PriceTypeNAV       = "NAV"
	PriceTypeValuation = "VALUATION"
)

const (
	PriceActive     = "ACTIVE"
	PriceSuperseded = "SUPERSEDED"
)

// Price is one security's value on one date from one source.
type Price struct {
	ID         string `gorm:"type:char(36);primaryKey" json:"id"`
	SecurityID string `gorm:"type:char(36);not null;index:idx_price_lookup" json:"security_id"`
	PriceDate  string `gorm:"type:date;not null;index:idx_price_lookup" json:"price_date"`
	PriceType  string `gorm:"size:16;not null" json:"price_type"`

	Price    money.Numeric `gorm:"not null" json:"price"`
	Currency string        `gorm:"size:3;not null" json:"currency"`

	Source string `gorm:"size:24;not null" json:"source"`
	// Whatever identifies the figure at the source — a feed row, a statement
	// reference, a valuation report. Kept so a disputed price can be taken
	// back to where it came from.
	SourceReference string `gorm:"size:160" json:"source_reference"`

	Status string `gorm:"size:12;not null;default:'ACTIVE';index" json:"status"`
	// Set on the old row when a price is corrected. The chain is kept rather
	// than the row replaced, so a valuation struck on the superseded figure
	// can still show what it used.
	SupersededByPriceID *string `gorm:"type:char(36)" json:"superseded_by_price_id"`
	// Set when this price came from an approved override.
	OverrideRequestID *string `gorm:"type:char(36)" json:"override_request_id"`

	IngestedByUserID *int64    `json:"ingested_by_user_id"`
	IngestedAt       time.Time `gorm:"not null" json:"ingested_at"`
}

// PriceStalenessRule is how old a price may be, per asset class.
//
// HARD means a valuation cannot be signed off on a price this old and the day
// cannot close; SOFT means it is reported and the reader decides. The
// distinction is the firm's, which is why both the window and the severity
// are columns.
type PriceStalenessRule struct {
	AssetClassCode string `gorm:"size:20;primaryKey" json:"asset_class_code"`
	// Business days, not calendar days: a Friday price is one business day
	// old on Monday, and a rule counted in calendar days would call half the
	// book stale every weekend.
	MaxAgeBusinessDays int    `gorm:"not null" json:"max_age_business_days"`
	Severity           string `gorm:"size:8;not null;default:'HARD'" json:"severity"`
	// Whether the last known price may stand in for a missing one inside the
	// window. False for an instrument that is valued on a schedule rather
	// than a price — a fixed deposit has no market price to carry forward.
	//
	// Deliberately no column default. GORM omits a false bool from an INSERT
	// when the field carries a `default` tag, so a rule seeded as "may not
	// carry forward" silently landed as true — which would have let a fixed
	// deposit be valued on a stale figure it has no business having.
	CarryForwardAllowed bool      `gorm:"not null" json:"carry_forward_allowed"`
	Notes               string    `gorm:"type:text" json:"notes"`
	UpdatedAt           time.Time `json:"updated_at"`
}

const (
	StalenessHard = "HARD"
	StalenessSoft = "SOFT"
)

/* ---- Overrides --------------------------------------------------------- */

const (
	OverridePending  = "PENDING"
	OverrideApproved = "APPROVED"
	OverrideRejected = "REJECTED"
)

// Why a price is being overridden. A closed list, because "the price looked
// wrong" is not a reason anybody can audit a year later.
const (
	OverrideReasonNoFeed     = "NO_FEED"
	OverrideReasonStaleFeed  = "STALE_FEED"
	OverrideReasonFeedError  = "FEED_ERROR"
	OverrideReasonCorpAction = "CORPORATE_ACTION_ADJUSTMENT"
	OverrideReasonIlliquid   = "ILLIQUID"
	OverrideReasonValuer     = "VALUER_REPORT"
)

// PriceOverrideRequest is somebody asking for a price to be set by hand.
//
// Deliberately not a ledger transaction, though the spec first called it one.
// An override has no financial effect of its own — it changes an input, and
// the valuation that reads it is what moves money. Admitting it to the ledger
// would mean an entry with no second side, which would defeat the balance
// constraint protecting every real entry. The authority record is this row;
// the approval is written to the audit trail as PRICE_OVERRIDE_APPROVAL.
type PriceOverrideRequest struct {
	ID         string `gorm:"type:char(36);primaryKey" json:"id"`
	SecurityID string `gorm:"type:char(36);not null;index" json:"security_id"`
	PriceDate  string `gorm:"type:date;not null" json:"price_date"`
	PriceType  string `gorm:"size:16;not null" json:"price_type"`

	// What the price was, where there was one. Kept on the request so the
	// before-and-after is on one row rather than reconstructed from the chain.
	PreviousPrice   *money.Numeric `json:"previous_price"`
	PreviousPriceID *string        `gorm:"type:char(36)" json:"previous_price_id"`
	ProposedPrice   money.Numeric  `gorm:"not null" json:"proposed_price"`
	Currency        string         `gorm:"size:3;not null" json:"currency"`

	ReasonCode string `gorm:"size:28;not null" json:"reason_code"`
	// At least twenty characters, enforced in the service. A reason nobody
	// can read is the same as no reason, and this is the record an inspector
	// asks for when a valuation turns on a hand-typed figure.
	Reason             string  `gorm:"type:text;not null" json:"reason"`
	EvidenceDocumentID *string `gorm:"type:char(36)" json:"evidence_document_id"`

	State string `gorm:"size:12;not null;default:'PENDING';index" json:"state"`
	// The price the approval created, so the request and its result are
	// linked both ways.
	ResultingPriceID *string `gorm:"type:char(36)" json:"resulting_price_id"`

	RequestedByUserID int64  `gorm:"not null" json:"requested_by_user_id"`
	RequestedByName   string `gorm:"size:160" json:"requested_by_name"`
	// Never the requester: enforced in the service and by a check constraint,
	// the same separation as every other judgement in this system.
	DecidedByUserID *int64     `json:"decided_by_user_id"`
	DecidedByName   string     `gorm:"size:160" json:"decided_by_name"`
	DecidedAt       *time.Time `json:"decided_at"`
	DecisionNote    string     `gorm:"type:text" json:"decision_note"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

/* ---- Benchmarks -------------------------------------------------------- */

// Benchmark is an index a portfolio's performance is measured against.
//
// Built here rather than with the performance work in Phase 7, because a
// benchmark is only useful as a series: the level has to have been captured
// on every date it will later be compared on, and a series started when the
// reporting is built begins empty.
type Benchmark struct {
	ID       string `gorm:"type:char(36);primaryKey" json:"id"`
	Code     string `gorm:"size:30;not null;uniqueIndex" json:"code"`
	Name     string `gorm:"size:160;not null" json:"name"`
	Currency string `gorm:"size:3;not null" json:"currency"`
	Notes    string `gorm:"type:text" json:"notes"`
	Active   bool   `gorm:"not null;default:true" json:"active"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// BenchmarkLevel is one index level on one date.
type BenchmarkLevel struct {
	BenchmarkID string        `gorm:"type:char(36);primaryKey" json:"benchmark_id"`
	LevelDate   string        `gorm:"type:date;primaryKey" json:"level_date"`
	Level       money.Numeric `gorm:"not null" json:"level"`
	Source      string        `gorm:"size:24;not null" json:"source"`
	IngestedAt  time.Time     `json:"ingested_at"`
}
