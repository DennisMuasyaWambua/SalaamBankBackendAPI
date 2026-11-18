package models

import (
	"time"

	"fundmanagementbackend/internal/money"
)

/* ---- Materialised positions --------------------------------------------
   A cache, and never anything more than that. Sprint 3 of
   docs/PHASE_3_4_SPEC.md.

   The ledger is the book of record: holdings are a sum over its lines, so
   they cannot disagree with the entries behind them. That derivation is
   exact but it replays every line, and a valuation run asks for it once per
   portfolio per day. So the answer is kept here as well.

   Two things make it safe to keep a copy. Every row carries the watermark it
   was built from — the highest line sequence consumed — so a row built before
   a later posting can be told apart from one that is current. And
   VerifyMaterialisation re-derives and compares, which is what turns "the
   cache is probably right" into a fact the day close can gate on. */

// PositionSnapshot is one holding as at one date on one basis, cached.
//
// Written only by RebuildPositions, and rebuildable from the ledger at any
// time: if this table were dropped entirely, nothing would be lost but the
// speed.
type PositionSnapshot struct {
	PortfolioID string `gorm:"type:char(36);primaryKey" json:"portfolio_id"`
	SecurityID  string `gorm:"type:char(36);primaryKey" json:"security_id"`
	AsOf        string `gorm:"type:date;primaryKey" json:"as_of"`
	// TRADE_DATE or SETTLEMENT_DATE. Part of the key, because the same
	// portfolio has two legitimate answers on the same day and a cache that
	// held only one of them would be read as though it were both.
	Basis string `gorm:"size:16;primaryKey" json:"basis"`

	Quantity    money.Numeric `gorm:"not null" json:"quantity"`
	CostBase    money.Numeric `gorm:"not null" json:"cost_base"`
	AverageCost money.Numeric `gorm:"not null" json:"average_cost"`
	RealisedPnL money.Numeric `gorm:"not null" json:"realised_pnl"`

	SecurityCode   string `gorm:"size:40" json:"security_code"`
	AssetClassCode string `gorm:"size:20;index" json:"asset_class_code"`
	Currency       string `gorm:"size:3" json:"currency"`

	// The highest transaction_lines.sequence_no this row was built from.
	// A row whose watermark is behind the ledger is stale by definition, and
	// that is a question anybody can answer without re-deriving anything.
	SourceWatermark int64     `gorm:"not null" json:"source_watermark"`
	Lines           int       `json:"lines"`
	DerivedAt       time.Time `gorm:"not null" json:"derived_at"`
}

// Divergence statuses for one verification pass.
const (
	MaterialisationAgrees   = "AGREES"
	MaterialisationStale    = "STALE"
	MaterialisationDiverged = "DIVERGED"
	MaterialisationMissing  = "MISSING"
	MaterialisationOrphaned = "ORPHANED"
)

// PositionDivergence is one disagreement between the cache and the ledger.
//
// Kept as a row rather than only logged, because the day close gates on it:
// "no divergence" has to be a query somebody can run, and an inspector can
// read, rather than a line in yesterday's log file.
type PositionDivergence struct {
	ID          string `gorm:"type:char(36);primaryKey" json:"id"`
	PortfolioID string `gorm:"type:char(36);not null;index" json:"portfolio_id"`
	SecurityID  string `gorm:"type:char(36);not null" json:"security_id"`
	AsOf        string `gorm:"type:date;not null;index" json:"as_of"`
	Basis       string `gorm:"size:16;not null" json:"basis"`
	Status      string `gorm:"size:12;not null;index" json:"status"`

	CachedQuantity  money.Numeric `json:"cached_quantity"`
	DerivedQuantity money.Numeric `json:"derived_quantity"`
	CachedCost      money.Numeric `json:"cached_cost"`
	DerivedCost     money.Numeric `json:"derived_cost"`
	Detail          string        `gorm:"type:text" json:"detail"`

	DetectedAt time.Time `gorm:"not null;index" json:"detected_at"`
	// Set when a rebuild has since brought the two back into line. Rows are
	// never deleted: that a cache diverged at all is worth keeping.
	ResolvedAt *time.Time `json:"resolved_at"`
}
