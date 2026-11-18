package models

import "time"

// AssetClassProfitShare is one asset class's default client/firm split from
// a given month onward.
//
// Never edited in place: a change is a new row dated from the month it
// takes effect, so a placement that accrued under an earlier split keeps
// reading that split, and the figures a period already closed on are never
// disturbed by a default that only started applying later. Proposed by one
// user and approved by another — the same maker-checker every other
// financial control in this system holds to, even for an Admin.
type AssetClassProfitShare struct {
	ID             string  `gorm:"type:char(36);primaryKey" json:"id"`
	AssetClass     string  `gorm:"size:120;not null;index" json:"asset_class"`
	ClientSharePct float64 `gorm:"type:decimal(5,2);not null" json:"client_share_pct"`
	// The first month this split applies to, "YYYY-MM" — the same
	// granularity a fixed deposit's and a private financing facility's own
	// profit schedules already run on.
	EffectiveFrom string `gorm:"size:7;not null;index" json:"effective_from"`
	Status        string `gorm:"size:20;not null;default:'PENDING'" json:"status"`
	Notes         string `gorm:"type:text" json:"notes"`

	ProposedByUserID int64     `gorm:"not null" json:"proposed_by_user_id"`
	ProposedByName   string    `gorm:"size:255" json:"proposed_by_name"`
	ProposedAt       time.Time `json:"proposed_at"`

	ApprovedByUserID *int64     `json:"approved_by_user_id"`
	ApprovedByName   string     `gorm:"size:255" json:"approved_by_name"`
	ApprovedAt       *time.Time `json:"approved_at"`

	RejectedByUserID *int64     `json:"rejected_by_user_id"`
	RejectedByName   string     `gorm:"size:255" json:"rejected_by_name"`
	RejectedAt       *time.Time `json:"rejected_at"`
	RejectionReason  string     `gorm:"type:text" json:"rejection_reason"`

	CreatedAt time.Time `json:"created_at"`
}

const (
	AssetClassProfitSharePending  = "PENDING"
	AssetClassProfitShareApproved = "APPROVED"
	AssetClassProfitShareRejected = "REJECTED"
)
