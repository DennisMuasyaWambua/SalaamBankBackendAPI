package models

import (
	"time"

	"fundmanagementbackend/internal/money"
)

/* ---- Reconciliation -----------------------------------------------------
   Proving the book against somebody else's record of the same money.
   Sprint 7 of docs/PHASE_3_4_SPEC.md.

   This is the control the Conduct of Business regulations 28 to 30 are
   actually about. Client money is held in trust, and the only evidence that
   it is all still there is that the bank's statement and the firm's ledger
   say the same thing. A reconciliation nobody signed is not evidence, and one
   signed by whoever prepared it is not evidence either — so the two are held
   apart here, in the service and in a check constraint.

   A break is not an error to be cleared away. It is a question with an owner,
   a status and an age, and closing one needs a written resolution. A
   reconciliation that showed only its matched lines would be a report of the
   good news. */

const (
	StatementSourceUpload    = "UPLOAD"
	StatementSourceAPI       = "API"
	StatementSourceCustodian = "CUSTODIAN"
)

// BankStatement is one statement for one account on one date.
type BankStatement struct {
	ID string `gorm:"type:char(36);primaryKey" json:"id"`
	// The trust account the statement is for — see PortfolioCashAccount.
	CashAccountID  string        `gorm:"type:char(36);not null;index:idx_statement_account_date,unique" json:"cash_account_id"`
	StatementDate  string        `gorm:"type:date;not null;index:idx_statement_account_date,unique" json:"statement_date"`
	OpeningBalance money.Numeric `gorm:"not null;default:0" json:"opening_balance"`
	ClosingBalance money.Numeric `gorm:"not null;default:0" json:"closing_balance"`
	Currency       string        `gorm:"size:3;not null" json:"currency"`

	// The file it came from, and its digest. Kept so a disputed figure can be
	// traced to the document that carried it, and so the same statement
	// loaded twice is recognisable as the same statement.
	FileDocumentID *string `gorm:"type:char(36)" json:"file_document_id"`
	FileSHA256     string  `gorm:"size:64" json:"file_sha256"`
	Source         string  `gorm:"size:16;not null;default:'UPLOAD'" json:"source"`

	UploadedByUserID int64     `gorm:"not null" json:"uploaded_by_user_id"`
	UploadedByName   string    `gorm:"size:160" json:"uploaded_by_name"`
	UploadedAt       time.Time `gorm:"not null" json:"uploaded_at"`

	Lines []BankStatementLine `gorm:"foreignKey:StatementID" json:"lines,omitempty"`
}

const (
	MatchUnmatched = "UNMATCHED"
	MatchAuto      = "AUTO_MATCHED"
	MatchManual    = "MANUAL_MATCHED"
	MatchDisputed  = "DISPUTED"
)

// BankStatementLine is one movement the bank says happened.
type BankStatementLine struct {
	ID          string `gorm:"type:char(36);primaryKey" json:"id"`
	StatementID string `gorm:"type:char(36);not null;index:idx_line_statement_no,unique" json:"statement_id"`
	LineNo      int    `gorm:"not null;index:idx_line_statement_no,unique" json:"line_no"`

	ValueDate   string `gorm:"type:date;not null;index" json:"value_date"`
	Description string `gorm:"type:text;not null" json:"description"`
	Reference   string `gorm:"size:120;index" json:"reference"`
	// Signed: positive is money in, negative is money out. A bank statement
	// is the one place in this system where a signed amount is the honest
	// representation, because that is how the bank states it.
	Amount   money.Numeric `gorm:"not null" json:"amount"`
	Currency string        `gorm:"size:3;not null" json:"currency"`

	MatchedTransactionID    *string `gorm:"type:char(36)" json:"matched_transaction_id"`
	MatchedExpectedIncomeID *string `gorm:"type:char(36)" json:"matched_expected_income_id"`
	MatchState              string  `gorm:"size:16;not null;default:'UNMATCHED';index" json:"match_state"`
	// Who matched it by hand, where it was not matched automatically.
	MatchedByUserID *int64     `json:"matched_by_user_id"`
	MatchedAt       *time.Time `json:"matched_at"`
	MatchNote       string     `gorm:"type:text" json:"match_note"`
}

const (
	ReconCashDaily         = "CASH_DAILY"
	ReconSecuritiesMonthly = "SECURITIES_MONTHLY"
)

const (
	ReconOpen      = "OPEN"
	ReconComplete  = "COMPLETE"
	ReconSignedOff = "SIGNED_OFF"
)

// Reconciliation is one comparison: the book against an external record.
type Reconciliation struct {
	ID        string `gorm:"type:char(36);primaryKey" json:"id"`
	ReconType string `gorm:"size:20;not null;index:idx_recon_scope,unique" json:"recon_type"`
	// The cash account or the custodian being reconciled.
	ScopeRef string `gorm:"type:char(36);index:idx_recon_scope,unique" json:"scope_ref"`
	AsOf     string `gorm:"type:date;not null;index:idx_recon_scope,unique" json:"as_of"`
	Status   string `gorm:"size:16;not null;default:'OPEN';index" json:"status"`

	MatchedCount int `gorm:"not null;default:0" json:"matched_count"`
	BreakCount   int `gorm:"not null;default:0" json:"break_count"`
	// What each side says, kept so the difference is readable without
	// re-deriving either.
	InternalTotal money.Numeric `gorm:"not null;default:0" json:"internal_total"`
	ExternalTotal money.Numeric `gorm:"not null;default:0" json:"external_total"`
	Currency      string        `gorm:"size:3" json:"currency"`

	PreparedByUserID int64  `gorm:"not null" json:"prepared_by_user_id"`
	PreparedByName   string `gorm:"size:160" json:"prepared_by_name"`
	// Never the preparer: Conduct of Business regs 28 to 30 put the trust
	// reconciliation and the authority to move client money on different
	// desks, and a reconciliation signed by whoever prepared it proves
	// nothing. Enforced in the service and by a check constraint.
	SignedOffByUserID *int64     `json:"signed_off_by_user_id"`
	SignedOffByName   string     `gorm:"size:160" json:"signed_off_by_name"`
	SignedOffAt       *time.Time `json:"signed_off_at"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`

	Breaks []ReconciliationBreak `gorm:"foreignKey:ReconciliationID" json:"breaks,omitempty"`
}

// Why the two sides disagree. A closed list, because "unexplained" is not a
// break type — it is a break nobody has looked at yet, which is what OPEN
// means.
const (
	BreakAmountMismatch   = "AMOUNT_MISMATCH"
	BreakMissingInternal  = "MISSING_INTERNAL"
	BreakMissingExternal  = "MISSING_EXTERNAL"
	BreakTiming           = "TIMING"
	BreakQuantityMismatch = "QUANTITY_MISMATCH"
	BreakUnknownReference = "UNKNOWN_REFERENCE"
)

const (
	BreakOpen          = "OPEN"
	BreakInvestigating = "INVESTIGATING"
	BreakResolved      = "RESOLVED"
	BreakWrittenOff    = "WRITTEN_OFF"
)

// ReconciliationBreak is one disagreement, with somebody's name against it.
type ReconciliationBreak struct {
	ID               string  `gorm:"type:char(36);primaryKey" json:"id"`
	ReconciliationID string  `gorm:"type:char(36);not null;index" json:"reconciliation_id"`
	PortfolioID      *string `gorm:"type:char(36);index" json:"portfolio_id"`
	SecurityID       *string `gorm:"type:char(36)" json:"security_id"`
	// The statement line this break came from, where it came from one.
	StatementLineID *string `gorm:"type:char(36)" json:"statement_line_id"`

	BreakType     string         `gorm:"size:28;not null" json:"break_type"`
	InternalValue *money.Numeric `json:"internal_value"`
	ExternalValue *money.Numeric `json:"external_value"`
	Difference    money.Numeric  `gorm:"not null" json:"difference"`
	Currency      string         `gorm:"size:3;not null" json:"currency"`
	Description   string         `gorm:"type:text" json:"description"`

	// A break with no owner is a break nobody is working. Required.
	OwnerUserID int64  `gorm:"not null;index" json:"owner_user_id"`
	OwnerName   string `gorm:"size:160" json:"owner_name"`
	Status      string `gorm:"size:16;not null;default:'OPEN';index" json:"status"`

	// At least ten characters to close one, enforced in the service and by a
	// check constraint. "Fixed" explains nothing to whoever reads the file
	// next year.
	ResolutionNote   string     `gorm:"type:text" json:"resolution_note"`
	ResolvedByUserID *int64     `json:"resolved_by_user_id"`
	ResolvedByName   string     `gorm:"size:160" json:"resolved_by_name"`
	ResolvedAt       *time.Time `json:"resolved_at"`
	// How long it has been open, in business days. Computed on read rather
	// than stored, because a stored age is wrong by the next morning.
	AgeBusinessDays int `gorm:"-" json:"age_business_days"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Open reports whether the break still needs work, which is what the day
// close gates on.
func (b ReconciliationBreak) Open() bool {
	return b.Status == BreakOpen || b.Status == BreakInvestigating
}
