package models

import (
	"time"

	"fundmanagementbackend/internal/money"
)

/* ---- Client cash flows -------------------------------------------------
   Money in and out of a client portfolio, with the record Conduct of
   Business reg 26 requires: the source of funds captured with each
   investment.

   The money movement itself is a ledger entry and goes through the same
   maker-checker path as everything else. This table is the regulatory record
   beside it — where the money came from, who said so, what evidence is on
   file, and what the AML position was at the time. Kept separately because
   the two answer different questions and are kept for different reasons: the
   ledger entry is the accounting, this is the compliance file. */

const (
	CashFlowDeposit    = "DEPOSIT"
	CashFlowWithdrawal = "WITHDRAWAL"
)

// Where the money came from. The same vocabulary the AML profile already
// uses (aml_risk.go), so a client's declared source of funds at onboarding
// and the source stated on each deposit can actually be compared — which is
// the point of asking twice.
const (
	CashFlowSourceSalary       = "SALARY"
	CashFlowSourceBusiness     = "BUSINESS_INCOME"
	CashFlowSourceInvestment   = "INVESTMENT_INCOME"
	CashFlowSourceInheritance  = "INHERITANCE_GIFT"
	CashFlowSourceShareholders = "SHAREHOLDERS_FUNDS"
	CashFlowSourceLoan         = "LOAN_BORROWING"
	CashFlowSourceDisposal     = "ASSET_DISPOSAL"
	CashFlowSourcePension      = "PENSION_CONTRIBUTION"
	CashFlowSourceOther        = "OTHER"
)

// What the AML position was when the money was taken.
//
// Recorded rather than enforced. A deposit is not refused because a client's
// periodic assessment has gone stale — the money has usually already arrived
// in the trust account by the time anybody is typing, and refusing to record
// it would leave client money in the account and nothing on the books saying
// so. What it does instead is escalate, which puts it in front of compliance
// with the deposit visible rather than hidden.
const (
	CashFlowAMLCleared   = "CLEARED"
	CashFlowAMLEscalated = "ESCALATED"
	CashFlowAMLBlocked   = "BLOCKED"
)

// ClientCashFlow is one movement of client money, with its compliance record.
type ClientCashFlow struct {
	ID        string `gorm:"type:char(36);primaryKey" json:"id"`
	Reference string `gorm:"size:40;not null;uniqueIndex" json:"reference"`

	PortfolioID string  `gorm:"type:char(36);not null;index" json:"portfolio_id"`
	ClientID    *string `gorm:"type:char(36);index" json:"client_id"`
	Direction   string  `gorm:"size:12;not null;index" json:"direction"`

	Currency  string        `gorm:"size:3;not null" json:"currency"`
	Amount    money.Numeric `gorm:"not null" json:"amount"`
	ValueDate string        `gorm:"type:date;not null;index" json:"value_date"`

	// The segregated trust account the money moved through — Conduct of
	// Business regs 28 to 30. Required: resolveTrustAccount refuses a
	// movement that cannot name one, so a cash flow without it could only
	// come from before the register existed.
	//
	// Still a pointer rather than a bare string, because a row written
	// before the register did carries NULL and must stay readable. Nothing
	// new can be written without it.
	CashAccountID *string `gorm:"type:char(36);index" json:"cash_account_id"`
	BankReference string  `gorm:"size:80" json:"bank_reference"`

	// Reg 26. A category on its own is a dropdown somebody clicked; the
	// description is what makes it a record, which is why both are required
	// and the description has a minimum length.
	SourceOfFundsCategory    string  `gorm:"size:28;not null;index" json:"source_of_funds_category"`
	SourceOfFundsDescription string  `gorm:"type:text;not null" json:"source_of_funds_description"`
	SourceDocumentID         *string `gorm:"type:char(36)" json:"source_document_id"`

	// The AML position at the time, and what it was read off.
	AMLOutcome      string  `gorm:"size:12;not null;index" json:"aml_outcome"`
	AMLRiskLevel    string  `gorm:"size:20" json:"aml_risk_level"`
	AMLAssessmentID *string `gorm:"type:char(36)" json:"aml_assessment_id"`
	AMLNote         string  `gorm:"type:text" json:"aml_note"`

	// The ledger side. The draft is created with the cash flow, so the
	// compliance record and the pending entry arrive together; the posted
	// entry is resolved through the draft rather than copied here, so the two
	// cannot drift.
	DraftID *string `gorm:"type:char(36);index" json:"draft_id"`

	CreatedByUserID int64     `gorm:"not null" json:"created_by_user_id"`
	CreatedByName   string    `gorm:"size:160" json:"created_by_name"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}
