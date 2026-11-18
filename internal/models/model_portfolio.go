package models

import "time"

/* ---- Model portfolios ---------------------------------------------------
   The guide's §3: "Model portfolios, drift per client, rebalancing across
   many portfolios", and its glossary: rebalancing is "trading a portfolio
   back to its target allocation or model".

   A model is a target allocation written once and followed by many
   mandates, which is what makes rebalancing across many accounts at once
   possible at all. It is deliberately NOT a second copy of
   PortfolioAllocationVersion: that is one portfolio's own agreed
   allocation, versioned and approved per portfolio, and it stays the
   authority for any mandate that does not follow a model. A model is the
   shared template above it, and a portfolio that follows one is measured
   against the model instead.

   Both are expressed against the same asset-class register, so a drift
   figure means the same thing either way.

   What a model is not: an instruction. Nothing here places an order. A
   model says what the split should be, drift says how far off it is, and a
   rebalancing proposal says what it would take to close the gap — but which
   sukuk, which deposit, which counterparty is a dealer's decision, made on
   the orders screen with the approval every other order gets. */

// Where a model stands. The same shape an allocation version has, for the
// same reason: a target nobody approved should not be able to drive what a
// client's money is traded into.
const (
	ModelPortfolioDraft   = "DRAFT"
	ModelPortfolioActive  = "ACTIVE"
	ModelPortfolioRetired = "RETIRED"
)

// ModelPortfolio is a target allocation many mandates can follow.
type ModelPortfolio struct {
	ID   string `gorm:"type:char(36);primaryKey" json:"id"`
	Code string `gorm:"size:30;uniqueIndex;not null" json:"code"`
	Name string `gorm:"size:160;not null" json:"name"`
	// Who the model is for, in the business's own words — "a client who
	// wants income and can accept little capital risk". Read by whoever
	// decides which mandates should follow it.
	Description string `gorm:"type:text" json:"description"`
	// The risk tolerance this model is built for, matching
	// ClientProfile.RiskTolerance. Not enforced — a mandate's own
	// circumstances can justify an exception — but a portfolio following a
	// model built for a different tolerance is worth seeing.
	RiskTolerance string `gorm:"size:20" json:"risk_tolerance"`

	// How far a holding may sit from its target before the model asks for
	// it to be traded back. Without a band every rounding difference reads
	// as drift, and a rebalancing proposal becomes noise nobody acts on.
	DriftTolerancePct float64 `gorm:"type:decimal(5,2);not null;default:5" json:"drift_tolerance_pct"`

	Status string `gorm:"size:12;not null;default:'DRAFT';index" json:"status"`

	CreatedByUserID  int64      `json:"created_by_user_id"`
	ApprovedByUserID *int64     `json:"approved_by_user_id"`
	ApprovedAt       *time.Time `json:"approved_at"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`

	Lines []ModelAllocation `gorm:"foreignKey:ModelID" json:"lines,omitempty"`
}

// ModelAllocation is one asset class's share of a model.
//
// Expressed against the same asset-class register every other allocation in
// this system uses, so a model's 40% Sukuk and a portfolio's own 40% Sukuk
// are the same 40% of the same thing.
type ModelAllocation struct {
	ID      string `gorm:"type:char(36);primaryKey" json:"id"`
	ModelID string `gorm:"type:char(36);not null;index:idx_model_line,unique" json:"model_id"`

	AssetClassID string      `gorm:"type:char(36);not null;index:idx_model_line,unique" json:"asset_class_id"`
	AssetClass   *AssetClass `gorm:"foreignKey:AssetClassID" json:"asset_class,omitempty"`

	TargetPct float64 `gorm:"type:decimal(5,2);not null" json:"target_pct"`
	// The band this class may move within before the position is off-model.
	// Defaults to the model's own tolerance either side of the target where
	// a line does not set its own.
	MinPct float64 `gorm:"type:decimal(5,2)" json:"min_pct"`
	MaxPct float64 `gorm:"type:decimal(5,2)" json:"max_pct"`

	CreatedAt time.Time `json:"created_at"`
}
