package models

import "time"

/* ---- Risk appetite -----------------------------------------------------
   The Risk Appetite Statement is Board-owned and changes: reviewed annually,
   updated whenever regulation or strategy moves. Its limits therefore live
   here as versioned data rather than as constants in code, so an Admin, CEO
   or Finance Manager can retune a threshold without a release, and every
   gate reads the published version. */

// Risk appetite version lifecycle.
const (
	RiskAppetiteDraft      = "DRAFT"
	RiskAppetitePublished  = "PUBLISHED"
	RiskAppetiteSuperseded = "SUPERSEDED"
)

// Limit categories, following the statement's own sections. CLIENT_ONBOARDING
// holds the platform parameters — the KYC threshold, the screening validity,
// the capacity ratios — so one screen governs every threshold the system
// enforces.
const (
	RiskCategoryCredit      = "CREDIT"
	RiskCategoryMarket      = "MARKET"
	RiskCategoryLiquidity   = "LIQUIDITY"
	RiskCategoryOperational = "OPERATIONAL"
	RiskCategoryCompliance  = "COMPLIANCE"
	RiskCategoryAML         = "AML"
	RiskCategoryITCyber     = "IT_CYBER"
	RiskCategoryReputation  = "REPUTATIONAL"
	RiskCategoryFraud       = "FRAUD"
	RiskCategoryStrategic   = "STRATEGIC"
	RiskCategoryOnboarding  = "CLIENT_ONBOARDING"
)

// How a limit reads: at most, at least, or exactly.
const (
	LimitOperatorLTE = "LTE"
	LimitOperatorGTE = "GTE"
	LimitOperatorEQ  = "EQ"
)

const (
	LimitKindQuantitative = "QUANTITATIVE"
	LimitKindQualitative  = "QUALITATIVE"
)

// RiskAppetiteVersion is one issue of the statement. Exactly one is
// PUBLISHED; publishing records the Board approval the statement itself
// requires for a material change.
type RiskAppetiteVersion struct {
	ID              string  `gorm:"type:char(36);primaryKey" json:"id"`
	Version         int     `gorm:"not null" json:"version"`
	Status          string  `gorm:"size:20;not null;default:'DRAFT';index" json:"status"`
	OverallAppetite string  `gorm:"size:60" json:"overall_appetite"`
	EffectiveFrom   *string `gorm:"type:date" json:"effective_from"`
	ChangeSummary   string  `gorm:"type:text" json:"change_summary"`
	// The statement says material changes require formal Board approval, so a
	// version cannot be published without the minute reference and date.
	BoardApprovalRef string     `gorm:"size:100" json:"board_approval_ref"`
	BoardApprovedOn  *string    `gorm:"type:date" json:"board_approved_on"`
	DocumentID       *string    `gorm:"type:char(36)" json:"document_id"` // the signed statement
	CreatedBy        int64      `json:"created_by"`
	PublishedBy      *int64     `json:"published_by"`
	PublishedAt      *time.Time `json:"published_at"`
	SupersedesID     *string    `gorm:"type:char(36)" json:"supersedes_id"`
	CreatedAt        time.Time  `json:"created_at"`
	UpdatedAt        time.Time  `json:"updated_at"`

	Limits []RiskAppetiteLimit `gorm:"foreignKey:VersionID" json:"limits,omitempty"`
}

// RiskAppetiteLimit is one line of the statement. Operator, unit and basis are
// fixed per Code — the code that reads a limit relies on them — so an editor
// may change only the value, the early-warning level and the wording.
type RiskAppetiteLimit struct {
	ID            string    `gorm:"type:char(36);primaryKey" json:"id"`
	VersionID     string    `gorm:"type:char(36);not null;index:idx_limit_version_code,unique" json:"version_id"`
	Category      string    `gorm:"size:30;not null" json:"category"`
	Code          string    `gorm:"size:60;not null;index:idx_limit_version_code,unique" json:"code"`
	Name          string    `gorm:"size:160;not null" json:"name"`
	AppetiteLevel string    `gorm:"size:40" json:"appetite_level"`
	Kind          string    `gorm:"size:20;not null;default:'QUANTITATIVE'" json:"kind"`
	Operator      string    `gorm:"size:5" json:"operator"`
	Value         *float64  `gorm:"type:decimal(18,4)" json:"value"`
	Unit          string    `gorm:"size:20" json:"unit"` // PERCENT, RATIO, CURRENCY, COUNT, HOURS, DAYS
	Basis         string    `gorm:"size:80" json:"basis"`
	EarlyWarning  *float64  `gorm:"type:decimal(18,4)" json:"early_warning_value"`
	OwnerRole     string    `gorm:"size:40" json:"owner_role"`
	Frequency     string    `gorm:"size:20" json:"monitoring_frequency"`
	Enforced      bool      `json:"enforced"` // the platform blocks on it, rather than only watching
	GuardMin      *float64  `gorm:"type:decimal(18,4)" json:"guard_min"`
	GuardMax      *float64  `gorm:"type:decimal(18,4)" json:"guard_max"`
	// Widened from 40: "CMA Capital Markets (Licensing Requirements)
	// Regulations" alone runs to 57, and the backfill in risk_appetite.go
	// that seeds the CMA capital-adequacy limits was failing boot with
	// "value too long for type character varying(40)" before this.
	SourceClause  string    `gorm:"size:80" json:"source_clause"`
	Notes         string    `gorm:"type:text" json:"notes"`
	UsedBy        string    `gorm:"size:200" json:"used_by"` // what reads it, shown beside the field
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// Measurement status against a limit.
const (
	MeasurementWithin       = "WITHIN"
	MeasurementEarlyWarning = "EARLY_WARNING"
	MeasurementBreach       = "BREACH"
)

// RiskAppetiteMeasurement is one observation of a limit — computed by the
// platform where it can be, entered by the limit's owner where it cannot.
type RiskAppetiteMeasurement struct {
	ID            string    `gorm:"type:char(36);primaryKey" json:"id"`
	LimitCode     string    `gorm:"size:60;not null;index:idx_measure_code_date" json:"limit_code"`
	AsOf          string    `gorm:"type:date;not null;index:idx_measure_code_date" json:"as_of"`
	MeasuredValue float64   `gorm:"type:decimal(18,4)" json:"measured_value"`
	Status        string    `gorm:"size:20" json:"status"`
	Source        string    `gorm:"size:20" json:"source"` // SYSTEM | MANUAL
	CapturedBy    *int64    `json:"captured_by"`
	Note          string    `gorm:"type:text" json:"note"`
	CreatedAt     time.Time `json:"created_at"`
}

/* ---- Compliance risk: entity screening ---------------------------------
   The officer runs the case in the PreScreening.io portal and records its
   outcome here. The fields are the portal's own, so the API integration
   (Phase 3) fills the same record without a migration. */

const (
	ScreeningProviderPortal = "PORTAL"
	ScreeningProviderAPI    = "ZIGRAM_API"

	ScreeningInProgress = "IN_PROGRESS"
	ScreeningCompleted  = "COMPLETED"
	ScreeningFailed     = "FAILED"

	OutcomeGreen = "GREEN"
	OutcomeAmber = "AMBER"
	OutcomeRed   = "RED"
	OutcomeGrey  = "GREY"

	ReviewNeedsReview = "NEEDS_REVIEW"
	ReviewOpen        = "OPEN"
	ReviewClosed      = "CLOSED"

	DecisionCleared   = "CLEARED"
	DecisionEscalated = "ESCALATED"
	DecisionDeclined  = "DECLINED"

	SubjectClient   = "CLIENT"
	SubjectDirector = "DIRECTOR"
)

// ScreeningRecord is one screening of a client and its directors.
type ScreeningRecord struct {
	ID              string `gorm:"type:char(36);primaryKey" json:"id"`
	ClientID        string `gorm:"type:char(36);not null;index" json:"client_id"`
	Provider        string `gorm:"size:20;not null;default:'PORTAL'" json:"provider"`
	Status          string `gorm:"size:20;not null;default:'IN_PROGRESS'" json:"status"`
	PortalProjectID *int   `json:"portal_project_id"`
	// The portal's case reference. Unique: the same case must not be recorded
	// against two clients, which is usually a mistyped id.
	PortalCaseID   string  `gorm:"size:40;uniqueIndex" json:"portal_case_id"`
	PortalEntityID string  `gorm:"size:40" json:"portal_entity_id"`
	ScreenedOn     *string `gorm:"type:date" json:"screened_on"`
	Outcome        string  `gorm:"size:10;index" json:"outcome"`
	Score          int     `json:"score"`
	// The portal's own review state; an AMBER case cannot be cleared here
	// while the portal still has it under review.
	ProviderReviewState string     `gorm:"size:20" json:"provider_review_state"`
	Summary             string     `gorm:"type:text" json:"summary"`
	Flags               string     `gorm:"size:255" json:"flags"` // comma-separated, derived
	HitsSanctions       int        `json:"hits_sanctions"`
	HitsPEP             int        `json:"hits_pep"`
	HitsAdverseMedia    int        `json:"hits_adverse_media"`
	HitsWatchlist       int        `json:"hits_watchlist"`
	ReportDocumentID    *string    `gorm:"type:char(36)" json:"report_document_id"`
	Stale               bool       `json:"stale"` // directors changed since the case was run
	RecordedBy          int64      `json:"recorded_by"`
	StartedAt           time.Time  `json:"started_at"`
	CompletedAt         *time.Time `json:"completed_at"`
	ValidUntil          *string    `gorm:"type:date;index" json:"valid_until"`
	Decision            string     `gorm:"size:20" json:"decision"`
	DecidedBy           *int64     `json:"decided_by"`
	DecidedAt           *time.Time `json:"decided_at"`
	DecisionNote        string     `gorm:"type:text" json:"decision_note"`
	SupersededByID      *string    `gorm:"type:char(36)" json:"superseded_by_id"`
	RiskAppetiteVersion string     `gorm:"type:char(36)" json:"risk_appetite_version_id"`
	CreatedAt           time.Time  `json:"created_at"`
	UpdatedAt           time.Time  `json:"updated_at"`

	Subjects []ScreeningSubject  `gorm:"foreignKey:ScreeningRecordID" json:"subjects,omitempty"`
	Evidence []ScreeningEvidence `gorm:"foreignKey:ScreeningRecordID" json:"evidence,omitempty"`
}

// ScreeningSubject is the entity or one director within a screening.
type ScreeningSubject struct {
	ID                string  `gorm:"type:char(36);primaryKey" json:"id"`
	ScreeningRecordID string  `gorm:"type:char(36);not null;index" json:"screening_record_id"`
	SubjectType       string  `gorm:"size:20;not null" json:"subject_type"`
	OwnerID           *string `gorm:"type:char(36)" json:"owner_id"` // the director row, when it is one
	DisplayName       string  `gorm:"size:255;not null" json:"display_name"`
	PortalEntityID    string  `gorm:"size:40" json:"portal_entity_id"`
	Outcome           string  `gorm:"size:10" json:"outcome"`
	Score             int     `json:"score"`
	HitsSanctions     int     `json:"hits_sanctions"`
	HitsPEP           int     `json:"hits_pep"`
	HitsAdverseMedia  int     `json:"hits_adverse_media"`
	HitsWatchlist     int     `json:"hits_watchlist"`
	// What the portal review concluded. It can name a third party, so it is
	// encrypted at rest.
	Note      string    `gorm:"type:text" json:"note"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

const (
	EvidenceReport     = "REPORT"
	EvidenceScreenshot = "SCREENSHOT"
)

// ScreeningEvidence is a file filed against a screening — the portal's PDF
// report (required) and any supporting screenshots.
type ScreeningEvidence struct {
	ID                string    `gorm:"type:char(36);primaryKey" json:"id"`
	ScreeningRecordID string    `gorm:"type:char(36);not null;index" json:"screening_record_id"`
	DocumentID        string    `gorm:"type:char(36);not null" json:"document_id"`
	Document          *Document `gorm:"foreignKey:DocumentID" json:"document,omitempty"`
	Kind              string    `gorm:"size:20;not null;default:'SCREENSHOT'" json:"kind"`
	Label             string    `gorm:"size:160" json:"label"`
	UploadedBy        int64     `json:"uploaded_by"`
	CreatedAt         time.Time `json:"created_at"`
}

/* ---- Financial risk: the books of accounts -----------------------------
   The Accountant assesses whether the client can fund the placement and
   whether the money is what it is said to be; the Finance Manager reviews
   it. Separate from the compliance screening in owner, method and rating. */

const (
	FinancialDraft     = "DRAFT"
	FinancialSubmitted = "SUBMITTED"
	FinancialReviewed  = "REVIEWED"
	FinancialRejected  = "REJECTED"

	FinancialSatisfactory   = "SATISFACTORY"
	FinancialQualified      = "QUALIFIED"
	FinancialUnsatisfactory = "UNSATISFACTORY"
)

// FinancialRiskAssessment is one books-of-accounts assessment for a client.
type FinancialRiskAssessment struct {
	ID                 string  `gorm:"type:char(36);primaryKey" json:"id"`
	ClientID           string  `gorm:"type:char(36);not null;index" json:"client_id"`
	PeriodFrom         *string `gorm:"type:date" json:"period_from"`
	PeriodTo           *string `gorm:"type:date" json:"period_to"`
	PlacementAmountRef float64 `gorm:"type:decimal(18,2)" json:"placement_amount_ref"`
	Currency           string  `gorm:"size:3;default:'USD'" json:"currency"`

	// Figures as given by the client's accounts.
	Turnover          float64 `gorm:"type:decimal(18,2)" json:"turnover"`
	PriorYearTurnover float64 `gorm:"type:decimal(18,2)" json:"prior_year_turnover"`
	NetAssets         float64 `gorm:"type:decimal(18,2)" json:"net_assets"`
	LiquidAssets      float64 `gorm:"type:decimal(18,2)" json:"liquid_assets"`
	TotalDebt         float64 `gorm:"type:decimal(18,2)" json:"total_debt"`
	Equity            float64 `gorm:"type:decimal(18,2)" json:"equity"`
	CurrentAssets     float64 `gorm:"type:decimal(18,2)" json:"current_assets"`
	CurrentLiabs      float64 `gorm:"type:decimal(18,2)" json:"current_liabilities"`

	// Checks as a JSON array of {key,status,note,evidence_document_id,auto}.
	Checks string `gorm:"type:text" json:"-"`

	Result              string     `gorm:"size:20" json:"result"`
	Rating              string     `gorm:"size:20" json:"rating"`
	Status              string     `gorm:"size:20;not null;default:'DRAFT'" json:"status"`
	PreparedBy          int64      `json:"prepared_by"`
	SubmittedAt         *time.Time `json:"submitted_at"`
	ReviewedBy          *int64     `json:"reviewed_by"`
	ReviewedAt          *time.Time `json:"reviewed_at"`
	ReviewNote          string     `gorm:"type:text" json:"review_note"`
	ValidUntil          *string    `gorm:"type:date;index" json:"valid_until"`
	Exceeded            bool       `json:"exceeded"` // a placement outgrew the assessed capacity
	SupersededByID      *string    `gorm:"type:char(36)" json:"superseded_by_id"`
	RiskAppetiteVersion string     `gorm:"type:char(36)" json:"risk_appetite_version_id"`
	CreatedAt           time.Time  `json:"created_at"`
	UpdatedAt           time.Time  `json:"updated_at"`
}

/* ---- KYC exception (new clients only) ---------------------------------- */

const (
	ExceptionPending  = "PENDING"
	ExceptionApproved = "APPROVED"
	ExceptionRejected = "REJECTED"
	ExceptionExpired  = "EXPIRED"

	ExceptionKindOverride = "KYC_OVERRIDE"
)

// KycException is a time-boxed override letting a new client below the KYC
// threshold be activated. A historical client needs none: they are outside
// the gate entirely.
type KycException struct {
	ID                string     `gorm:"type:char(36);primaryKey" json:"id"`
	ClientID          string     `gorm:"type:char(36);not null;index" json:"client_id"`
	Kind              string     `gorm:"size:30;not null;default:'KYC_OVERRIDE'" json:"kind"`
	KycScoreAtRequest float64    `gorm:"type:decimal(5,1)" json:"kyc_score_at_request"`
	Justification     string     `gorm:"type:text" json:"justification"`
	RiskAccepted      bool       `json:"risk_accepted"`
	RequestedBy       int64      `json:"requested_by"`
	RequestedAt       time.Time  `json:"requested_at"`
	Status            string     `gorm:"size:20;not null;default:'PENDING';index" json:"status"`
	ApprovedBy        *int64     `json:"approved_by"`
	ApprovedAt        *time.Time `json:"approved_at"`
	AcknowledgedBy    *int64     `json:"acknowledged_by"`
	AcknowledgedAt    *time.Time `json:"acknowledged_at"`
	ExpiresAt         *string    `gorm:"type:date" json:"expires_at"`
	RejectionReason   string     `gorm:"type:text" json:"rejection_reason"`
	CreatedAt         time.Time  `json:"created_at"`
	UpdatedAt         time.Time  `json:"updated_at"`
}

// ClientConsent records the client's agreement to processing and screening.
type ClientConsent struct {
	ID                 string    `gorm:"type:char(36);primaryKey" json:"id"`
	ClientID           string    `gorm:"type:char(36);not null;index" json:"client_id"`
	Kind               string    `gorm:"size:30;not null" json:"kind"` // DATA_PROCESSING, SCREENING, TERMS
	GrantedAt          time.Time `json:"granted_at"`
	CapturedBy         int64     `json:"captured_by"`
	EvidenceDocumentID *string   `gorm:"type:char(36)" json:"evidence_document_id"`
	TermsVersion       string    `gorm:"size:40" json:"terms_version"`
	CreatedAt          time.Time `json:"created_at"`
}

/* ---- Asset classes and the IPS ----------------------------------------- */

// AssetClass is one line of the firm's investment universe, with the band an
// allocation to it must stay inside and the strategic target it aims at.
type AssetClass struct {
	ID          string    `gorm:"type:char(36);primaryKey" json:"id"`
	Code        string    `gorm:"size:20;uniqueIndex;not null" json:"code"`
	Name        string    `gorm:"size:120;not null" json:"name"`
	Description string    `gorm:"type:text" json:"description"`
	ShariahNote string    `gorm:"type:text" json:"shariah_note"`
	MinPct      float64   `gorm:"column:min_allocation_pct;type:decimal(5,2)" json:"min_allocation_pct"`
	MaxPct      float64   `gorm:"column:max_allocation_pct;type:decimal(5,2)" json:"max_allocation_pct"`
	TargetPct   float64   `gorm:"column:strategic_target_pct;type:decimal(5,2)" json:"strategic_target_pct"`
	IsCashLike  bool      `json:"is_cash_like"` // takes the remainder of a partial allocation
	Active      bool      `gorm:"default:true" json:"active"`
	SortOrder   int       `json:"sort_order"`
	CreatedBy   int64     `json:"created_by"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

const (
	// A policy either bands the firm's whole investment universe, or bands
	// one fund. The portfolio scope predates both and is kept for the
	// portfolios already built on it.
	IPSScopeFirm      = "FIRM"
	IPSScopeFund      = "FUND"
	IPSScopePortfolio = "PORTFOLIO"

	IPSDraft      = "DRAFT"
	IPSPublished  = "PUBLISHED"
	IPSSuperseded = "SUPERSEDED"
	IPSArchived   = "ARCHIVED"
)

// IPSDocument is one version of an Investment Policy Statement: the file
// itself plus the allocation rules it sets. Superseding a version never
// edits a portfolio — portfolios keep the version they were built on.
type IPSDocument struct {
	ID                string     `gorm:"type:char(36);primaryKey" json:"id"`
	Scope             string     `gorm:"size:20;not null;default:'FIRM'" json:"scope"`
	PortfolioID       *string    `gorm:"type:char(36);index" json:"portfolio_id"`
	FundID            *string    `gorm:"type:char(36);index" json:"fund_id"`
	Title             string     `gorm:"size:255;not null" json:"title"`
	Version           int        `gorm:"not null" json:"version"`
	Status            string     `gorm:"size:20;not null;default:'DRAFT';index" json:"status"`
	DocumentID        string     `gorm:"type:char(36);not null" json:"document_id"`
	Document          *Document  `gorm:"foreignKey:DocumentID" json:"document,omitempty"`
	PreviewDocumentID *string    `gorm:"type:char(36)" json:"preview_document_id"`
	SHA256            string     `gorm:"size:64" json:"sha256"`
	EffectiveFrom     *string    `gorm:"type:date" json:"effective_from"`
	ChangeSummary     string     `gorm:"type:text" json:"change_summary"`
	UploadedBy        int64      `json:"uploaded_by"`
	PublishedBy       *int64     `json:"published_by"`
	PublishedAt       *time.Time `json:"published_at"`
	SupersedesID      *string    `gorm:"type:char(36)" json:"supersedes_id"`
	CreatedAt         time.Time  `json:"created_at"`
	UpdatedAt         time.Time  `json:"updated_at"`

	Rules []IPSAllocationRule `gorm:"foreignKey:IPSDocumentID" json:"rules,omitempty"`
}

// IPSAllocationRule is one asset class's band under a given IPS version. It
// overrides the firm default for portfolios built on that version.
type IPSAllocationRule struct {
	ID            string      `gorm:"type:char(36);primaryKey" json:"id"`
	IPSDocumentID string      `gorm:"type:char(36);not null;index:idx_ips_rule,unique" json:"ips_document_id"`
	AssetClassID  string      `gorm:"type:char(36);not null;index:idx_ips_rule,unique" json:"asset_class_id"`
	AssetClass    *AssetClass `gorm:"foreignKey:AssetClassID" json:"asset_class,omitempty"`
	MinPct        float64     `gorm:"column:min_allocation_pct;type:decimal(5,2)" json:"min_allocation_pct"`
	MaxPct        float64     `gorm:"column:max_allocation_pct;type:decimal(5,2)" json:"max_allocation_pct"`
	TargetPct     float64     `gorm:"column:strategic_target_pct;type:decimal(5,2)" json:"strategic_target_pct"`
	CreatedAt     time.Time   `json:"created_at"`
	UpdatedAt     time.Time   `json:"updated_at"`
}

/* ---- Funds --------------------------------------------------------------
   A fund is the vehicle that holds securities — the Takaful Umbrella Fund in
   the holdings report. A portfolio remains a client's mandate; it may be
   invested through a fund (holding units) or hold securities directly.
   Everything a fixed deposit or sukuk earns is a PROFIT RATE and ACCRUED
   PROFIT: the words "interest rate" and "accrued interest" appear nowhere. */

const (
	FundUmbrella      = "UMBRELLA"
	FundSegregated    = "SEGREGATED"
	FundDiscretionary = "DISCRETIONARY"
	// A retirement benefits scheme, which is what most of the book is.
	FundPension = "PENSION"

	FundDraft  = "DRAFT"
	FundActive = "ACTIVE"
	FundClosed = "CLOSED"

	RegionDomestic = "DOMESTIC"
	RegionGlobal   = "GLOBAL"

	ValuationDraft = "DRAFT"
	ValuationFinal = "FINAL"
)

// Instrument types, as the holdings report abbreviates them.
const (
	InstrumentCash         = "CA"
	InstrumentFixedDeposit = "FD"
	InstrumentUnitTrust    = "UT"
	InstrumentSukuk        = "SK"
	InstrumentEquity       = "EQ"
	InstrumentProperty     = "PR"
)

// Fund is the investment vehicle.
type Fund struct {
	ID               string  `gorm:"type:char(36);primaryKey" json:"id"`
	Code             string  `gorm:"size:20;uniqueIndex;not null" json:"code"`
	Name             string  `gorm:"size:160;not null" json:"name"`
	FundType         string  `gorm:"size:20;not null;default:'UMBRELLA'" json:"fund_type"`
	BaseCurrency     string  `gorm:"size:3;not null;default:'USD'" json:"base_currency"`
	Status           string  `gorm:"size:20;not null;default:'DRAFT';index" json:"status"`
	InceptionDate    *string `gorm:"type:date" json:"inception_date"`
	CustodianID      *string `gorm:"type:char(36)" json:"custodian_id"`
	Custodian        string  `gorm:"size:150" json:"custodian"`
	ManagerID        *int64  `json:"manager_id"`
	IPSDocumentID    *string `gorm:"type:char(36)" json:"ips_document_id"`
	ShariahCompliant bool    `gorm:"default:true" json:"shariah_compliant"`
	Benchmark        string  `gorm:"size:120" json:"benchmark"`
	// Carried from the last final valuation so a register need not recompute.
	AUM             float64    `gorm:"type:decimal(18,2)" json:"aum"`
	LastValuationOn *string    `gorm:"type:date" json:"last_valuation_on"`
	CreatedBy       int64      `json:"created_by"`
	ClosedAt        *time.Time `json:"closed_at"`
	CreatedAt       time.Time  `json:"created_at"`
	UpdatedAt       time.Time  `json:"updated_at"`

	Participants []FundClient     `gorm:"foreignKey:FundID" json:"participants"`
	AssetClasses []FundAssetClass `gorm:"foreignKey:FundID" json:"asset_classes,omitempty"`
}

// FundClient is one client's participation in a fund. An umbrella fund takes
// many; a segregated fund exactly one.
type FundClient struct {
	ID               string    `gorm:"type:char(36);primaryKey" json:"id"`
	FundID           string    `gorm:"type:char(36);not null;index" json:"fund_id"`
	ClientID         string    `gorm:"type:char(36);not null;index" json:"client_id"`
	PortfolioID      *string   `gorm:"type:char(36)" json:"portfolio_id"`
	Units            float64   `gorm:"type:decimal(20,6)" json:"units"`
	ParticipationPct float64   `gorm:"type:decimal(9,6)" json:"participation_pct"`
	JoinedOn         string    `gorm:"type:date;not null" json:"joined_on"`
	ExitedOn         *string   `gorm:"type:date" json:"exited_on"`
	AssignedBy       int64     `json:"assigned_by"`
	Notes            string    `gorm:"type:text" json:"notes"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`

	// The client's name is filled by the service rather than by a relation:
	// both structs carry a ClientID, which the migrator reads as a has-one
	// and points the constraint the wrong way round.
	ClientName string `gorm:"-" json:"client_name,omitempty"`
}

// FundAssetClass is a class the fund may hold, with its band.
type FundAssetClass struct {
	ID           string      `gorm:"type:char(36);primaryKey" json:"id"`
	FundID       string      `gorm:"type:char(36);not null;index:idx_fund_class,unique" json:"fund_id"`
	AssetClassID string      `gorm:"type:char(36);not null;index:idx_fund_class,unique" json:"asset_class_id"`
	AssetClass   *AssetClass `gorm:"foreignKey:AssetClassID" json:"asset_class,omitempty"`
	MinPct       float64     `gorm:"column:min_allocation_pct;type:decimal(5,2)" json:"min_allocation_pct"`
	MaxPct       float64     `gorm:"column:max_allocation_pct;type:decimal(5,2)" json:"max_allocation_pct"`
	TargetPct    float64     `gorm:"column:strategic_target_pct;type:decimal(5,2)" json:"strategic_target_pct"`
	Source       string      `gorm:"size:10;default:'FUND'" json:"source"` // FUND | IPS
	CreatedAt    time.Time   `json:"created_at"`
	UpdatedAt    time.Time   `json:"updated_at"`
}

// FundValuation is the fund's holdings as at one date. DRAFT until finalised;
// a finalised valuation is never edited, only superseded by a later one.
type FundValuation struct {
	ID                             string     `gorm:"type:char(36);primaryKey" json:"id"`
	FundID                         string     `gorm:"type:char(36);not null;index:idx_fund_valdate,unique" json:"fund_id"`
	ValuationDate                  string     `gorm:"type:date;not null;index:idx_fund_valdate,unique" json:"valuation_date"`
	Status                         string     `gorm:"size:20;not null;default:'DRAFT'" json:"status"`
	TotalMarketValue               float64    `gorm:"type:decimal(18,2)" json:"total_market_value"`
	TotalBookValue                 float64    `gorm:"type:decimal(18,2)" json:"total_book_value"`
	TotalAccruedProfit             float64    `gorm:"type:decimal(18,2)" json:"total_accrued_profit"`
	UnsettledCreationsLiquidations float64    `gorm:"type:decimal(18,2)" json:"unsettled_creations_liquidations"`
	TotalAssets                    float64    `gorm:"type:decimal(18,2)" json:"total_assets"`
	Source                         string     `gorm:"size:20;default:'MANUAL'" json:"source"` // MANUAL | IMPORT | CUSTODIAN
	Warnings                       string     `gorm:"type:text" json:"warnings"`              // class bands breached, newline separated
	PreparedBy                     int64      `json:"prepared_by"`
	FinalisedBy                    *int64     `json:"finalised_by"`
	FinalisedAt                    *time.Time `json:"finalised_at"`
	CreatedAt                      time.Time  `json:"created_at"`
	UpdatedAt                      time.Time  `json:"updated_at"`

	Holdings []FundHolding `gorm:"foreignKey:FundValuationID" json:"holdings,omitempty"`
}

// FundHolding is one line of the holdings report.
type FundHolding struct {
	ID              string      `gorm:"type:char(36);primaryKey" json:"id"`
	FundValuationID string      `gorm:"type:char(36);not null;index" json:"fund_valuation_id"`
	FundID          string      `gorm:"type:char(36);not null;index" json:"fund_id"`
	SecurityCode    string      `gorm:"size:40;not null" json:"security_code"`
	SecurityName    string      `gorm:"size:240;not null" json:"security_name"`
	InstrumentType  string      `gorm:"size:10;not null" json:"instrument_type"`
	AssetClassID    string      `gorm:"type:char(36);not null;index" json:"asset_class_id"`
	AssetClass      *AssetClass `gorm:"foreignKey:AssetClassID" json:"asset_class,omitempty"`
	// The participating client this line is held for, where the fund
	// attributes holdings by client rather than pooling them. Blank on a
	// pooled fund, where every participant owns a share of everything.
	ClientID     *string `gorm:"type:char(36);index" json:"client_id"`
	ClientName   string  `gorm:"-" json:"client_name,omitempty"`
	Region       string  `gorm:"size:20;not null;default:'DOMESTIC'" json:"region"`
	MaturityDate *string `gorm:"type:date" json:"maturity_date"`
	// What the holding earns. Never "interest".
	ProfitRatePct float64 `gorm:"type:decimal(9,4)" json:"profit_rate_pct"`
	Holding       float64 `gorm:"type:decimal(20,6)" json:"holding"`
	MarketPrice   float64 `gorm:"type:decimal(18,6)" json:"market_price"`
	MarketValue   float64 `gorm:"type:decimal(18,2)" json:"market_value"`
	BookValue     float64 `gorm:"type:decimal(18,2)" json:"book_value"`
	AccruedProfit float64 `gorm:"type:decimal(18,2)" json:"accrued_profit"`
	AverageCost   float64 `gorm:"type:decimal(18,6)" json:"average_cost"`
	Currency      string  `gorm:"size:3;not null;default:'USD'" json:"currency"`
	ExchangeRate  float64 `gorm:"type:decimal(12,6);default:1" json:"exchange_rate"`
	// The share of the fund the custodian statement prints against this line.
	// Recorded as given: the report still works out its own share from the
	// market values, and the two sitting side by side is what shows up a
	// mistyped holding or a price that moved.
	StatedPctOfMarketValue *float64  `gorm:"type:decimal(7,4)" json:"stated_pct_of_market_value"`
	Counterparty           string    `gorm:"size:160;index" json:"counterparty"`
	Notes                  string    `gorm:"type:text" json:"notes"`
	CreatedAt              time.Time `json:"created_at"`
	UpdatedAt              time.Time `json:"updated_at"`
}

/* ---- Portfolio allocation ---------------------------------------------- */

const (
	AllocationDraft      = "DRAFT"
	AllocationActive     = "ACTIVE"
	AllocationSuperseded = "SUPERSEDED"

	AssignmentManager   = "MANAGER"
	AssignmentAllocated = "ALLOCATED_USER"
	AssignmentViewer    = "VIEWER"
)

// PortfolioAssignment is who may see and run a portfolio.
type PortfolioAssignment struct {
	PortfolioID string    `gorm:"type:char(36);primaryKey" json:"portfolio_id"`
	UserID      int64     `gorm:"primaryKey" json:"user_id"`
	Role        string    `gorm:"size:20;not null;default:'ALLOCATED_USER'" json:"role"`
	User        *User     `gorm:"foreignKey:UserID" json:"user,omitempty"`
	AssignedBy  int64     `json:"assigned_by"`
	AssignedAt  time.Time `json:"assigned_at"`
}

// PortfolioAllocationVersion is one issue of a portfolio's asset allocation.
type PortfolioAllocationVersion struct {
	ID            string  `gorm:"type:char(36);primaryKey" json:"id"`
	PortfolioID   string  `gorm:"type:char(36);not null;index:idx_alloc_version,unique" json:"portfolio_id"`
	Version       int     `gorm:"not null;index:idx_alloc_version,unique" json:"version"`
	Status        string  `gorm:"size:20;not null;default:'DRAFT'" json:"status"`
	TotalPct      float64 `gorm:"type:decimal(5,2)" json:"total_pct"`
	IsPartial     bool    `json:"is_partial"`
	Justification string  `gorm:"type:text" json:"justification"`
	// Range and total breaches recorded rather than refused — a legacy
	// portfolio is captured as it stands.
	Warnings      string     `gorm:"type:text" json:"warnings"`
	ApprovedBy    *int64     `json:"approved_by"`
	ApprovedAt    *time.Time `json:"approved_at"`
	CreatedBy     int64      `json:"created_by"`
	EffectiveFrom *string    `gorm:"type:date" json:"effective_from"`
	CreatedAt     time.Time  `json:"created_at"`
	UpdatedAt     time.Time  `json:"updated_at"`

	Lines []PortfolioAllocation `gorm:"foreignKey:AllocationVersionID" json:"lines,omitempty"`
}

// PortfolioAllocation is one class's share of a portfolio, with the rule it
// was judged against copied in so history stands after the IPS moves on.
type PortfolioAllocation struct {
	ID                  string      `gorm:"type:char(36);primaryKey" json:"id"`
	AllocationVersionID string      `gorm:"type:char(36);not null;index:idx_alloc_line,unique" json:"allocation_version_id"`
	AssetClassID        string      `gorm:"type:char(36);not null;index:idx_alloc_line,unique" json:"asset_class_id"`
	AssetClass          *AssetClass `gorm:"foreignKey:AssetClassID" json:"asset_class,omitempty"`
	TargetPct           float64     `gorm:"type:decimal(5,2)" json:"target_pct"`
	Amount              float64     `gorm:"type:decimal(18,2)" json:"amount"`
	RuleMin             float64     `gorm:"type:decimal(5,2)" json:"rule_min"`
	RuleMax             float64     `gorm:"type:decimal(5,2)" json:"rule_max"`
	RuleTarget          float64     `gorm:"type:decimal(5,2)" json:"rule_target"`
	CreatedAt           time.Time   `json:"created_at"`
}
