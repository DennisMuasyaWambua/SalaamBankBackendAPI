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

// How a factor's rating is worked out from the client's own data, rather
// than picked by hand.
const (
	// LOOKUP matches the captured value against a table of exact values, each
	// carrying its own rating — "CORPORATE" → 2, "KENYA" → 1, and so on.
	AmlRuleLookup = "LOOKUP"
	// THRESHOLD places a number into the first band whose upper bound it does
	// not exceed — used for Expected Activity Level, the one factor whose
	// input is an amount rather than a category.
	AmlRuleThreshold = "THRESHOLD"
)

// Where a factor came from, which decides what reads it.
const (
	// One of the template's own factors, wired in code to a field of the
	// client's file. Its question is already on the onboarding form, so the
	// senior risk officer tunes what it counts for but not what is asked.
	AmlFactorBuiltIn = "BUILT_IN"
	// A factor the senior risk officer added, along with the question that
	// feeds it. The onboarding form renders the question from this row, and
	// the clerk's answer is what the factor scores — so a new factor can be
	// introduced without a release.
	AmlFactorCustom = "CUSTOM"
)

// How a custom factor's question is answered on the onboarding form. A
// built-in factor leaves this blank: its input already has a place on the
// form, designed for what it is.
const (
	// One of the values in the factor's own rules — the rules table doubles
	// as the list of answers, so every option a clerk can pick is an option
	// the senior risk officer has already decided the risk of.
	AmlInputSelect = "SELECT"
	// An amount, placed into a band by a THRESHOLD rule.
	AmlInputNumber = "NUMBER"
	// Yes or no, matched against rules keyed TRUE and FALSE.
	AmlInputBoolean = "BOOLEAN"
)

// AmlInputTypes is the catalogue, in the order the model screen offers them.
var AmlInputTypes = []string{AmlInputSelect, AmlInputNumber, AmlInputBoolean}

// AmlRiskFactor is one line of the risk assessment grid: what is rated, which
// dimension it belongs to, what it counts for within that dimension, and the
// rule that turns the client's own data into a rating for it.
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
	Weight float64 `gorm:"type:decimal(9,4);not null;default:1" json:"weight"`
	// How the rating is computed — see the AmlRule* constants.
	RuleType string `gorm:"size:20;not null;default:'LOOKUP'" json:"rule_type"`
	// The rating applied when the captured value matches nothing in Rules:
	// a value the firm has not yet classified, or no value captured at all.
	// Never silently treated as low risk — the firm sets this deliberately,
	// the same way it sets every other rating here.
	// No omitempty: GORM leaves this nil rather than []AmlRiskFactorRule{}
	// when a factor carries no rules — a freshly created factor always does,
	// by design — and omitempty on a nil slice drops the key entirely rather
	// than writing "rules": [], which left the frontend reading undefined.
	DefaultRating int                 `gorm:"not null;default:2" json:"default_rating"`
	Rules         []AmlRiskFactorRule `gorm:"foreignKey:FactorID" json:"rules"`
	Active        bool                `gorm:"not null;default:true;index" json:"active"`
	SortOrder     int                 `json:"sort_order"`

	// BUILT_IN or CUSTOM — see the AmlFactor* constants. Defaults to BUILT_IN
	// so the template's factors, seeded before this column existed, keep
	// reading as what they are.
	Source string `gorm:"size:12;not null;default:'BUILT_IN';index" json:"source"`
	// For a CUSTOM factor: the question as the clerk is asked it on the
	// onboarding form, and how they answer it. A built-in factor leaves both
	// blank — its input already has a designed place on the form.
	Prompt    string `gorm:"size:255" json:"prompt"`
	InputType string `gorm:"size:12" json:"input_type"`

	UpdatedBy *int64    `json:"updated_by"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// AmlRiskFactorRule is one row of a factor's scoring table — the firm's own
// classification of a value as low, medium or high risk. Replaced as a whole
// set when the risk desk retunes a factor, the same way the weight is: an
// assessment already scored keeps the rating it computed, never the rule
// that would compute it today.
type AmlRiskFactorRule struct {
	ID       string `gorm:"type:char(36);primaryKey" json:"id"`
	FactorID string `gorm:"type:char(36);not null;index" json:"factor_id"`
	// LOOKUP: compared case-insensitively, trimmed, against the captured
	// value. Unused for THRESHOLD.
	MatchValue string `gorm:"size:120" json:"match_value"`
	// THRESHOLD: the inclusive upper bound of this band. A row with no upper
	// bound is the catch-all for anything above every other band. Unused for
	// LOOKUP.
	UpperBound *float64  `gorm:"type:decimal(18,2)" json:"upper_bound"`
	Rating     int       `gorm:"not null" json:"rating"`
	SortOrder  int       `json:"sort_order"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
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
	Weight float64 `gorm:"type:decimal(9,4);not null" json:"weight"`
	Rating int     `gorm:"not null" json:"rating"`
	// What the rating was computed from — the client's own captured value
	// ("CORPORATE", "KENYA"), or a note that none was on file and the
	// factor's default rating was applied instead.
	Basis     string    `gorm:"type:text" json:"basis"`
	SortOrder int       `json:"sort_order"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

/* ---- What the client's own file feeds into the assessment -------------- */

// Fixed classification buckets a clerk picks from at onboarding. These are
// not a risk judgement — naming a bucket is just filing — the risk each one
// carries is the firm's own policy, set on the AML Risk Model screen as this
// factor's rules.
const (
	SourceOfFundsSalary       = "SALARY"
	SourceOfFundsBusiness     = "BUSINESS_INCOME"
	SourceOfFundsInvestment   = "INVESTMENT_INCOME"
	SourceOfFundsInheritance  = "INHERITANCE_GIFT"
	SourceOfFundsShareholders = "SHAREHOLDERS_FUNDS"
	SourceOfFundsLoan         = "LOAN_BORROWING"
	SourceOfFundsSaleOfAssets = "SALE_OF_ASSETS"
	SourceOfFundsPension      = "PENSION_RETIREMENT"
	SourceOfFundsOther        = "OTHER"
)

// SourceOfFundsCategories is the catalogue, in the order the form offers them.
var SourceOfFundsCategories = []string{
	SourceOfFundsSalary, SourceOfFundsBusiness, SourceOfFundsInvestment,
	SourceOfFundsInheritance, SourceOfFundsShareholders, SourceOfFundsLoan,
	SourceOfFundsSaleOfAssets, SourceOfFundsPension, SourceOfFundsOther,
}

// The products expected at onboarding, in the instrument codes the rest of
// the book already uses (InstrumentFixedDeposit and its siblings), so this
// classification means the same thing everywhere it appears.
var ExpectedProducts = []string{
	InstrumentFixedDeposit, InstrumentSukuk, InstrumentUnitTrust,
	InstrumentEquity, InstrumentProperty, "OTHER",
}

const (
	TransactionPatternRegular   = "REGULAR"
	TransactionPatternLumpSum   = "LUMP_SUM"
	TransactionPatternIrregular = "IRREGULAR"
	TransactionPatternOther     = "OTHER"
)

// TransactionPatterns is the catalogue, in the order the form offers them.
var TransactionPatterns = []string{
	TransactionPatternRegular, TransactionPatternLumpSum,
	TransactionPatternIrregular, TransactionPatternOther,
}

// ClientAmlProfile is the AML-specific detail the onboarding form captures
// alongside Section 2/3 and Section 4 — the inputs the customer's AML/CFT/CPF
// risk assessment is computed from every time the file is saved. One row per
// client, for either client type: a classification, not a declaration, so it
// does not belong to Section 2 or Section 3 specifically.
type ClientAmlProfile struct {
	ClientID string `gorm:"type:char(36);primaryKey" json:"client_id"`

	// Whether the client themselves — or, for a corporate, its primary
	// contact — is a politically exposed person. A corporate's beneficial
	// owners carry their own flag; the two are combined when the Political
	// Exposure factor is scored, since either one exposes the firm.
	IsPEP bool `json:"is_pep"`

	// One of SourceOfFundsCategories. SourceOfFunds on the Section 2/3 detail
	// stays the free-text description; this is the classification the risk
	// grid can actually be scored against.
	SourceOfFundsCategory string `gorm:"size:40" json:"source_of_funds_category"`

	// One of ExpectedProducts — what the client is expected to hold, which
	// both Product/Service factors are scored against.
	ExpectedProduct string `gorm:"size:10" json:"expected_product"`

	// Jurisdictions, besides the country of residence/incorporation, the
	// client's funds are expected to move through. Comma-separated; the
	// worst-rated of them is what the Countries Involved in Transactions
	// factor scores.
	TransactionCountries string `gorm:"type:text" json:"transaction_countries"`

	// What the client expects to place or move through the firm in a year,
	// in shillings — the amount the Expected Activity Level factor's bands
	// are set against.
	ExpectedActivityAmount float64 `gorm:"type:decimal(18,2)" json:"expected_activity_amount"`

	// One of TransactionPatterns — how the client expects to transact, which
	// the Transaction Behavior factor is scored against. Necessarily the
	// clerk's best expectation at onboarding: nothing has been transacted yet.
	TransactionPattern string `gorm:"size:20" json:"transaction_pattern"`

	UpdatedAt time.Time `json:"updated_at"`
}

// ClientAmlAnswer is one client's answer to one custom question — a question
// the senior risk officer added to the onboarding form, rather than one the
// template came with.
//
// Kept apart from ClientAmlProfile on purpose. The profile's fields are the
// template's: each has a column of its own and a meaning the code knows.
// These are open-ended, defined after the schema was, and keyed by factor
// code so a question added today needs no migration. The answer is stored as
// text whatever its input type — the factor's own rule is what interprets it,
// exactly as a built-in factor's rule interprets its field.
type ClientAmlAnswer struct {
	ClientID string `gorm:"type:char(36);primaryKey" json:"client_id"`
	// The custom factor this answers, by code rather than ID: the code is the
	// stable identity, and the answer outlives the factor being renamed.
	FactorCode string    `gorm:"size:60;primaryKey" json:"factor_code"`
	Value      string    `gorm:"type:text" json:"value"`
	UpdatedAt  time.Time `json:"updated_at"`
}
