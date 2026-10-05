package models

import "time"

/* ---- Customer AML / CFT / CPF risk assessment --------------------------
   The assessment the firm runs on a customer at onboarding, following its
   own CUSTOMER AML CFT CPF ASSESSMENT TEMPLATE: the customer is identified,
   rated against a set of risk factors grouped into four dimensions, and the
   score that falls out decides the due diligence they are taken on under.

   The template rates every factor 1 (low), 2 (medium) or 3 (high) and takes
   each dimension's plain average. Here each factor instead carries a weight,
   so that — say — political exposure can count for more than expected
   activity level within the customer dimension. A dimension's score is the
   weighted mean of its factors, which keeps it in 1–3 exactly as the plain
   average did, and the total is still the four dimensions added, in 4–12.
   With every weight equal the arithmetic is the template's, unchanged.

   Weights are the firm's risk calibration, not an assessor's to tune, so
   they are set only by the roles holding aml_risk:configure — administrators
   and the risk/compliance desk. A weight the assessor could move would make
   the score say whatever the assessor wanted. */

// The four dimensions the template groups its factors under.
const (
	AmlDimensionCustomer      = "CUSTOMER"
	AmlDimensionProduct       = "PRODUCT"
	AmlDimensionGeographic    = "GEOGRAPHIC"
	AmlDimensionTransactional = "TRANSACTIONAL"
)

// AmlDimensions is the catalogue, in the order the template prints them.
var AmlDimensions = []string{
	AmlDimensionCustomer, AmlDimensionProduct,
	AmlDimensionGeographic, AmlDimensionTransactional,
}

// AmlDimensionNames are the headings the template gives each dimension.
var AmlDimensionNames = map[string]string{
	AmlDimensionCustomer:      "Customer Risk",
	AmlDimensionProduct:       "Product/Service Risk",
	AmlDimensionGeographic:    "Geographic Risk",
	AmlDimensionTransactional: "Transactional Risk",
}

// What one factor may be rated. The template's own scale.
const (
	AmlRatingLow    = 1
	AmlRatingMedium = 2
	AmlRatingHigh   = 3
)

// Where an assessment has got to. Prepared by the assessor, reviewed by a
// second pair of eyes, which is what puts it behind the onboarding gate.
const (
	AmlAssessmentDraft     = "DRAFT"
	AmlAssessmentSubmitted = "SUBMITTED"
	AmlAssessmentReviewed  = "REVIEWED"
	AmlAssessmentRejected  = "REJECTED"
)

// AmlRiskFactor is one line of the risk assessment grid: what is rated, which
// dimension it belongs to, and what it counts for within that dimension.
//
// The code is the stable identity — an assessment records it, so a factor
// renamed later still reads correctly on an assessment already made. A factor
// no longer assessed is deactivated rather than deleted, because past
// assessments name it.
type AmlRiskFactor struct {
	ID          string `gorm:"type:char(36);primaryKey" json:"id"`
	Dimension   string `gorm:"size:20;not null;index" json:"dimension"`
	Code        string `gorm:"size:60;uniqueIndex;not null" json:"code"`
	Name        string `gorm:"size:160;not null" json:"name"`
	Description string `gorm:"type:text" json:"description"`
	// What this factor counts for against the others in its dimension. A
	// relative figure, not a percentage: the dimension divides by the total
	// of its own weights, so doubling every weight changes nothing.
	Weight    float64   `gorm:"type:decimal(9,4);not null;default:1" json:"weight"`
	Active    bool      `gorm:"not null;default:true;index" json:"active"`
	SortOrder int       `json:"sort_order"`
	UpdatedBy *int64    `json:"updated_by"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// AmlRiskAssessment is one customer assessed, at onboarding or on review.
//
// The identification block is the template's own. Most of it is already on
// the client's file and is copied here when the assessment is opened, so the
// assessment is a standalone document — the thing the regulator asks to see —
// rather than a view that changes when the client record is later edited.
type AmlRiskAssessment struct {
	ID       string `gorm:"type:char(36);primaryKey" json:"id"`
	ClientID string `gorm:"type:char(36);not null;index" json:"client_id"`

	InstitutionName string `gorm:"size:200" json:"institution_name"`
	AssessmentDate  string `gorm:"type:date;not null" json:"assessment_date"`
	AssessedByID    int64  `json:"assessed_by_id"`
	AssessedByName  string `gorm:"size:160" json:"assessed_by"`

	// Customer identification, as the template sets it out.
	EntityName           string `gorm:"size:255" json:"entity_name"`
	CustomerType         string `gorm:"size:40" json:"customer_type"`
	Nationality          string `gorm:"size:120" json:"nationality"`
	IdentityNumber       string `gorm:"size:80" json:"identity_number"`
	TaxNumber            string `gorm:"size:80" json:"tax_number"`
	NatureOfBusiness     string `gorm:"size:200" json:"nature_of_business"`
	KycDocumentsReceived bool   `json:"kyc_documents_received"`
	SourceOfWealth       string `gorm:"size:200" json:"source_of_wealth"`
	IntroducedBy         string `gorm:"size:200" json:"introduced_by"`

	// The scoring summary, worked out when the assessment is scored and kept
	// as it stood: a later change to the weights must never rewrite a rating
	// the firm has already taken a customer on under.
	CustomerScore      float64 `gorm:"type:decimal(9,4)" json:"customer_score"`
	ProductScore       float64 `gorm:"type:decimal(9,4)" json:"product_score"`
	GeographicScore    float64 `gorm:"type:decimal(9,4)" json:"geographic_score"`
	TransactionalScore float64 `gorm:"type:decimal(9,4)" json:"transactional_score"`
	TotalScore         float64 `gorm:"type:decimal(9,4)" json:"total_score"`
	RiskLevel          string  `gorm:"size:20;index" json:"risk_level"`
	// What the band calls for: standard CDD, enhanced measures, or EDD with
	// senior approval. Stored so the document says what was required of it.
	DueDiligence string `gorm:"size:255" json:"due_diligence"`

	// Monitoring and review.
	NextReviewDate      *string `gorm:"type:date;index" json:"next_review_date"`
	MonitoringFrequency string  `gorm:"size:40" json:"monitoring_frequency"`
	FlagsRaised         string  `gorm:"type:text" json:"flags_raised"`
	SuspiciousFiled     string  `gorm:"type:text" json:"suspicious_transactions_filed"`

	Status      string     `gorm:"size:20;not null;default:'DRAFT';index" json:"status"`
	SubmittedAt *time.Time `json:"submitted_at"`
	ReviewedBy  *int64     `json:"reviewed_by"`
	// Who reviewed it and in what capacity — the template's approvals block
	// names the officer and their designation.
	ReviewedByName string     `gorm:"size:160" json:"reviewed_by_name"`
	ReviewerRole   string     `gorm:"size:80" json:"reviewer_designation"`
	ReviewedAt     *time.Time `json:"reviewed_at"`
	ReviewNote     string     `gorm:"type:text" json:"review_note"`
	SupersededByID *string    `gorm:"type:char(36)" json:"superseded_by_id"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`

	Ratings []AmlRiskAssessmentRating `gorm:"foreignKey:AssessmentID" json:"ratings,omitempty"`
}

// AmlRiskAssessmentRating is one factor as this assessment rated it.
//
// The factor's dimension, name and weight are copied onto the row rather than
// read back through the catalogue. The assessment is evidence of a decision
// made on a given day under a given calibration; re-reading the catalogue
// would silently restate that decision every time a weight was retuned.
type AmlRiskAssessmentRating struct {
	ID           string `gorm:"type:char(36);primaryKey" json:"id"`
	AssessmentID string `gorm:"type:char(36);not null;index" json:"assessment_id"`
	FactorID     string `gorm:"type:char(36);index" json:"factor_id"`
	FactorCode   string `gorm:"size:60;not null" json:"factor_code"`
	Dimension    string `gorm:"size:20;not null" json:"dimension"`
	FactorName   string `gorm:"size:160;not null" json:"factor_name"`
	// The weight the factor carried when this assessment was scored.
	Weight    float64   `gorm:"type:decimal(9,4);not null" json:"weight"`
	Rating    int       `gorm:"not null" json:"rating"`
	Note      string    `gorm:"type:text" json:"note"`
	SortOrder int       `json:"sort_order"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}
