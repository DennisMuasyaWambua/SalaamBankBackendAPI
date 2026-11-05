package models

import (
	"time"

	"fundmanagementbackend/internal/money"
)

/* ---- Pre-trade checks ----------------------------------------------------
   The suitability and limit record Conduct of Business reg 4 asks for on
   every discretionary transaction. Sprint 8 of docs/PHASE_3_4_SPEC.md, §5.4.

   A pre-trade check answers two different questions in one pass, and keeps
   them apart on the row: whether the instrument suits this client at all
   (suitability_outcome — a client's own risk tolerance against the
   instrument, which does not change trade by trade) and whether this
   specific trade would put the mandate outside its limits (overall_outcome —
   every mandate rule that applies before a trade, measured on the book as it
   would stand afterwards). A trade can suit the client perfectly and still
   be refused because it would breach a concentration cap, or the other way
   round.

   order_id is nullable on purpose. A check can be run speculatively — "what
   would happen if" — before an order exists at all, which is what lets a
   trader see the outcome before committing to anything. Linking it to an
   order afterwards is a separate, later act.

   snapshot_sha256 is the same discipline as a valuation's inputs hash:
   identical inputs must always yield an identical result set, and the hash
   is what makes that a testable claim rather than an assertion. */

const (
	PreTradeSideBuy  = "BUY"
	PreTradeSideSell = "SELL"
)

const (
	OutcomePass  = "PASS"
	OutcomeWarn  = "WARN"
	OutcomeBlock = "BLOCK"
)

// PreTradeCheck is one simulation, with what it found.
type PreTradeCheck struct {
	ID string `gorm:"type:char(36);primaryKey" json:"id"`
	// A short, human-readable reference — PTC-0000001 — for the same reason
	// orders and ledger entries carry one: a UUID is not something a trader
	// reads back over the phone.
	Reference   string  `gorm:"size:20;uniqueIndex" json:"reference"`
	OrderID     *string `gorm:"type:char(36);index" json:"order_id"`
	PortfolioID string  `gorm:"type:char(36);not null;index" json:"portfolio_id"`
	SecurityID  string  `gorm:"type:char(36);not null;index" json:"security_id"`
	Side        string  `gorm:"size:6;not null" json:"side"`

	Quantity       money.Numeric `gorm:"not null" json:"quantity"`
	EstimatedPrice money.Numeric `gorm:"not null" json:"estimated_price"`
	EstimatedCosts money.Numeric `gorm:"not null;default:0" json:"estimated_costs"`
	TradeDate      string        `gorm:"type:date;not null" json:"trade_date"`

	// The client's own file at the moment of the check, frozen here for the
	// same reason a portfolio freezes its risk rating at activation: a
	// client's tolerance changing next year must not rewrite what a trade
	// was checked against on the day it was placed.
	RiskToleranceAtCheck string `gorm:"size:20" json:"risk_tolerance_at_check"`

	SuitabilityOutcome string `gorm:"size:8;not null" json:"suitability_outcome"`
	OverallOutcome     string `gorm:"size:8;not null;index" json:"overall_outcome"`

	// Every input the simulation read, hashed — see the file comment.
	SnapshotSHA256 string `gorm:"size:64;not null" json:"snapshot_sha256"`
	// The full rule-by-rule result set, including the before/after figures a
	// reader needs to see why a cap passed or failed. JSON because the shape
	// is a slice of PreTradeRuleResult, not a single value a column could
	// hold.
	Results string `gorm:"type:jsonb;not null" json:"-"`

	CheckedByUserID int64     `gorm:"not null" json:"checked_by_user_id"`
	CheckedByName   string    `gorm:"size:160" json:"checked_by_name"`
	CheckedAt       time.Time `gorm:"not null" json:"checked_at"`
}

/* ---- Suitability ---------------------------------------------------------
   What a client whose risk tolerance is X may be sold of instrument type Y —
   Conduct of Business reg 4. A matrix rather than a formula, because
   suitability is the firm's own judgement call about its universe, not
   something derivable from a number; and data rather than code, for the same
   reason every other threshold in this system is a row and not a constant —
   the firm revisits what it considers suitable for a conservative client
   without that being a code change. */

// SuitabilityRule is one cell: what a client of this risk tolerance may be
// sold of this instrument type.
type SuitabilityRule struct {
	// The client's own tolerance, as ClientProfile.RiskTolerance spells it —
	// "Conservative", "Moderate", "Aggressive" — matched case-insensitively
	// by the service, so a cell here does not have to mirror every case
	// variant a client's file happens to carry.
	RiskTolerance string `gorm:"size:20;primaryKey" json:"risk_tolerance"`
	// CA/FD/UT/SK/EQ/PR — the same abbreviations the holdings report and the
	// Security model already use.
	InstrumentType string    `gorm:"size:10;primaryKey" json:"instrument_type"`
	Outcome        string    `gorm:"size:8;not null" json:"outcome"`
	Notes          string    `gorm:"type:text" json:"notes"`
	UpdatedByName  string    `gorm:"size:160" json:"updated_by_name"`
	UpdatedAt      time.Time `json:"updated_at"`
}
