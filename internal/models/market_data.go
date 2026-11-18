package models

import "time"

/* ---- The security master ------------------------------------------------
   What can be bought, who issued it, and whether the firm has approved it.
   Phase 1 of docs/PHASE_3_4_SPEC.md, and the thing docs/GAP_ANALYSIS.md §3.1
   named as blocking every other item: until an instrument is a row with an
   issuer, a currency and a set of terms, nothing downstream — a price, an
   accrual, a mandate check on issuer exposure — has anything to hang off.

   Two integration decisions worth stating, because both differ from the
   first draft of the spec:

   - AssetClassID points at the existing asset-class register
     (services/asset_classes.go), rather than carrying a code of its own. The
     register is the firm's investment universe and its names are load-bearing
     — every fixed-deposit order is tagged with the literal class name at
     capture. A second taxonomy beside it would drift within a quarter.
   - Nothing here touches Order.InstrumentID or FundHolding.SecurityCode,
     which stay free text. Linking those to this master is a migration with
     its own backfill and its own risk, and belongs with the ledger work in
     Phase 3, not with introducing the table. */

// Where a security trades or is placed. Kenyan market codes, plus OTC for
// instruments placed bilaterally — a Wakala deposit with a bank has no
// exchange.
const (
	MarketNSE = "XNAI" // Nairobi Securities Exchange
	MarketCBK = "CBK"  // Central Bank of Kenya, for government paper
	MarketOTC = "OTC"  // bilateral: deposits, facilities, property
)

// How a price for this security is quoted, which decides how a market value
// is worked out from it. A sukuk quoted at 99.750 is not worth 99.75.
const (
	QuotationUnit   = "UNIT"    // price per unit: value = quantity x price
	QuotationPctPar = "PCT_PAR" // percent of face: value = face x price / 100
	QuotationYield  = "YIELD"   // quoted as a yield; value needs a model
)

// IFRS 9 classification, which decides whether transaction costs are
// capitalised into the holding or expensed as incurred (CoB reg 35).
const (
	IFRSFairValueProfitLoss = "FVTPL"
	IFRSFairValueOCI        = "FVOCI"
	IFRSAmortisedCost       = "AMORTISED_COST"
)

// Whether the instrument may be traded at all. The guide's rule is that a
// security must not be traded unless approved in the investment universe, so
// approval is a state here rather than a flag somebody remembers to check.
const (
	UniversePending   = "PENDING"
	UniverseApproved  = "APPROVED"
	UniverseSuspended = "SUSPENDED"
	UniverseRetired   = "RETIRED"
)

// The Shariah board's own view, held apart from the universe status: an
// instrument can be commercially approved and still fail the screen, and
// collapsing the two would lose which of them refused it.
const (
	ShariahApproved    = "APPROVED"
	ShariahUnderReview = "UNDER_REVIEW"
	ShariahExcluded    = "EXCLUDED"
)

// Issuer is who stands behind a security. Kept apart from the security so
// issuer exposure can be measured across every instrument they have issued —
// which is what the mandate rules in Phase 6 test, and what Licensing Regs
// 2025 reg 39 needs for the related-party cap.
type Issuer struct {
	ID   string `gorm:"type:char(36);primaryKey" json:"id"`
	Name string `gorm:"size:200;not null;uniqueIndex" json:"name"`
	// Legal Entity Identifier, where the issuer has one.
	LEI         string `gorm:"size:20" json:"lei"`
	CountryCode string `gorm:"size:2;not null;default:'KE'" json:"country_code"`
	Sector      string `gorm:"size:80" json:"sector"`

	// Licensing Regs 2025 reg 39 caps investment in a related company at 10%
	// of assets under management. The cap is measured by the rule engine; this
	// flag is its input, which is why changing it is audited and why the note
	// is required with it — "related" is a judgement somebody has to own.
	IsRelatedParty   bool   `gorm:"not null;default:false;index" json:"is_related_party"`
	RelatedPartyNote string `gorm:"type:text" json:"related_party_note"`

	// Deactivated, never deleted: securities and past holdings still name it.
	Active bool `gorm:"not null;default:true" json:"active"`

	CreatedByUserID int64     `json:"created_by_user_id"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

// Security is one instrument the firm can hold: a sukuk, a Wakala deposit
// line, a unit trust, a property holding, a financing facility.
type Security struct {
	ID string `gorm:"type:char(36);primaryKey" json:"id"`
	// The firm's own code, which is what a holdings report prints and what a
	// custodian file is matched on.
	Code string `gorm:"size:40;not null;uniqueIndex" json:"code"`
	// Nullable rather than blank-indexed: two instruments without an ISIN must
	// not collide on "".
	ISIN *string `gorm:"size:12;uniqueIndex" json:"isin"`
	Name string  `gorm:"size:240;not null" json:"name"`

	IssuerID string  `gorm:"type:char(36);not null;index" json:"issuer_id"`
	Issuer   *Issuer `gorm:"foreignKey:IssuerID" json:"issuer,omitempty"`

	// The firm's own investment universe — see the file comment. The code is
	// denormalised beside the id so a report can group without a join, and is
	// kept in step by the service.
	AssetClassID   string      `gorm:"type:char(36);not null;index" json:"asset_class_id"`
	AssetClassCode string      `gorm:"size:20;not null;index" json:"asset_class_code"`
	AssetClass     *AssetClass `gorm:"foreignKey:AssetClassID" json:"asset_class,omitempty"`
	// CA, FD, UT, SK, EQ, PR — the same abbreviations the holdings report
	// already uses, from the Instrument* constants in risk_and_funds.go.
	InstrumentType string `gorm:"size:10;not null;index" json:"instrument_type"`
	MarketCode     string `gorm:"size:20;not null;default:'OTC'" json:"market_code"`
	Currency       string `gorm:"size:3;not null" json:"currency"`

	/* Terms. Only a dated, income-bearing instrument carries these, which is
	   why every one of them is nullable: a property holding has no face value
	   and a cash line has no maturity. */

	FaceValue *float64 `gorm:"type:decimal(26,8)" json:"face_value"`
	// The rate it earns. Never "interest" — see the vocabulary note in
	// risk_and_funds.go.
	ProfitRatePct *float64 `gorm:"type:decimal(20,8)" json:"profit_rate_pct"`
	// Distributions a year: 0 none, 1 annual, 2 semi-annual, 4 quarterly,
	// 12 monthly. Drives the income forecast in Phase 3.
	DistributionFrequency *int    `json:"distribution_frequency"`
	FirstDistributionDate *string `gorm:"type:date" json:"first_distribution_date"`
	LastDistributionDate  *string `gorm:"type:date" json:"last_distribution_date"`
	MaturityDate          *string `gorm:"type:date;index" json:"maturity_date"`
	// ACT_365, ACT_360, D30_360, ACT_ACT. Required once the instrument pays,
	// because an accrual without a stated convention is a guess.
	DayCountConvention string `gorm:"size:12" json:"day_count_convention"`
	// What the bank or registrar deducts at source, which is why a Wakala
	// payout arrives net.
	WithholdingRatePct float64 `gorm:"type:decimal(20,8);not null;default:0" json:"withholding_rate_pct"`

	PriceQuotation     string `gorm:"size:12;not null;default:'UNIT'" json:"price_quotation"`
	IFRSClassification string `gorm:"size:16;not null;default:'FVTPL'" json:"ifrs_classification"`

	ShariahStatus string `gorm:"size:16;not null;default:'UNDER_REVIEW'" json:"shariah_status"`
	ShariahNote   string `gorm:"type:text" json:"shariah_note"`

	// Approval to trade. A security opens PENDING and is approved by someone
	// other than whoever added it — see services/securities.go.
	UniverseStatus   string     `gorm:"size:16;not null;default:'PENDING';index" json:"universe_status"`
	ApprovedByUserID *int64     `json:"approved_by_user_id"`
	ApprovedByName   string     `gorm:"size:160" json:"approved_by_name"`
	ApprovedAt       *time.Time `json:"approved_at"`
	StatusNote       string     `gorm:"type:text" json:"status_note"`
	CreatedByUserID  int64      `json:"created_by_user_id"`
	CreatedByName    string     `gorm:"size:160" json:"created_by_name"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Tradeable reports whether an order could be raised against this security
// today. Both gates have to pass: the firm's own approval, and the Shariah
// screen. Kept on the model so every caller asks the same question the same
// way rather than each comparing statuses for itself.
func (s Security) Tradeable() bool {
	return s.UniverseStatus == UniverseApproved && s.ShariahStatus == ShariahApproved
}

// Dated reports whether the instrument pays on a schedule, which is what
// decides whether it needs a day-count convention and whether the income
// forecast has anything to forecast.
func (s Security) Dated() bool {
	return s.DistributionFrequency != nil && *s.DistributionFrequency > 0
}
