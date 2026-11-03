package models

import "time"

/* ---- Portfolio cash accounts -------------------------------------------
   Which bank account a portfolio's money actually sits in.

   Conduct of Business regs 28 to 30: client money is held in segregated
   trust accounts and reconciled daily. None of that can be evidenced while
   "the trust account" is an assumption — a cash flow has to be able to name
   the account it moved through, and the account has to be able to say it is
   a segregated trust account and when it was open.

   On the account number. It is stored as the existing client_bank_accounts
   stores one: plaintext, same convention, one rule for one class of data.
   Encrypting only this table while the same numbers sit in plaintext a table
   away would be the appearance of security rather than security, and would
   buy a key-management obligation nothing else here carries.

   What is done instead, and what actually reduces the exposure: the number is
   never serialised. `json:"-"` keeps it out of every list and every detail
   response, Last4 is what screens show, and reading the full number is its
   own permission and its own audit entry. Most of the risk in a column like
   this is over-broad read access, not disk access. Encryption at rest is
   worth doing — across both tables, with a rotation and restore story — and
   is tracked as its own work. */

const (
	CashAccountTrust      = "TRUST"
	CashAccountCustody    = "CUSTODY"
	CashAccountSettlement = "SETTLEMENT"
)

// PortfolioCashAccount is one bank account a portfolio's cash moves through.
type PortfolioCashAccount struct {
	ID          string `gorm:"type:char(36);primaryKey" json:"id"`
	PortfolioID string `gorm:"type:char(36);not null;index:idx_cash_account_lookup" json:"portfolio_id"`
	Currency    string `gorm:"size:3;not null;index:idx_cash_account_lookup" json:"currency"`
	AccountKind string `gorm:"size:16;not null" json:"account_kind"`

	BankName    string `gorm:"size:160;not null" json:"bank_name"`
	AccountName string `gorm:"size:200;not null" json:"account_name"`
	// Never serialised: see the file comment. Read through
	// services.RevealCashAccountNumber, which is permissioned and audited.
	AccountNumber string `gorm:"size:100;not null" json:"-"`
	// What the screens show, and what a bank advice is matched on by eye.
	Last4        string  `gorm:"size:4;not null" json:"last4"`
	SwiftBICCode string  `gorm:"size:50" json:"swift_bic_code"`
	CustodianID  *string `gorm:"type:char(36);index" json:"custodian_id"`

	// Regs 28 to 30. A trust account that is not segregated is a
	// contradiction, so the service refuses one.
	IsSegregatedTrust bool `gorm:"not null;default:true" json:"is_segregated_trust"`
	// The account a movement defaults to, per portfolio and currency.
	IsPrimary bool `gorm:"not null;default:false" json:"is_primary"`

	// Dated rather than a flag: a cash flow is checked against whether the
	// account was open on its value date, not on whether it is open now.
	OpenedOn string  `gorm:"type:date;not null" json:"opened_on"`
	ClosedOn *string `gorm:"type:date" json:"closed_on"`
	Notes    string  `gorm:"type:text" json:"notes"`

	CreatedByUserID int64     `json:"created_by_user_id"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`
}

// OpenOn reports whether the account was open on a date, which is the
// question a cash flow asks rather than "is it open now".
//
// Dates are compared as strings because that is how they are stored, and a
// date column read back through pgx arrives as a full timestamp — so both
// sides are truncated to the date before comparing.
func (a PortfolioCashAccount) OpenOn(date string) bool {
	date = dateOnly(date)
	if date < dateOnly(a.OpenedOn) {
		return false
	}
	if a.ClosedOn == nil {
		return true
	}
	return date <= dateOnly(*a.ClosedOn)
}

func dateOnly(value string) string {
	if len(value) >= 10 {
		return value[:10]
	}
	return value
}
