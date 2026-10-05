package models

import "time"

// CustodianCashStatement is one custodian's reported cash position for one
// day, checked against what the portfolios it holds carry on the ledger.
// Re-uploading for a custodian and date already on file replaces it — the
// book should only ever hold the day's last word on where it stands.
type CustodianCashStatement struct {
	ID             string    `gorm:"type:char(36);primaryKey" json:"id"`
	CustodianID    string    `gorm:"type:char(36);not null;uniqueIndex:custodian_statement_day" json:"custodian_id"`
	StatementDate  string    `gorm:"type:date;not null;uniqueIndex:custodian_statement_day" json:"statement_date"`
	FileName       string    `gorm:"size:255" json:"file_name"`
	UploadedByID   int64     `json:"uploaded_by_id"`
	UploadedByName string    `gorm:"size:150" json:"uploaded_by_name"`
	Matched        int       `json:"matched"`
	Exceptions     int       `json:"exceptions"`
	CreatedAt      time.Time `json:"created_at"`

	Lines []CustodianCashStatementLine `gorm:"foreignKey:StatementID" json:"lines,omitempty"`
}

// CustodianCashStatementLine is one portfolio's line on the day's statement:
// what the custodian reported against what the ledger holds. A portfolio the
// custodian holds but left off the file, and a reference the file names that
// matches no portfolio, are both recorded as exceptions in their own right —
// a missing line is as much a discrepancy as a wrong figure.
type CustodianCashStatementLine struct {
	ID            string   `gorm:"type:char(36);primaryKey" json:"id"`
	StatementID   string   `gorm:"type:char(36);not null;index" json:"statement_id"`
	PortfolioID   string   `gorm:"type:char(36);index" json:"portfolio_id"`
	PortfolioName string   `gorm:"size:255" json:"portfolio_name"`
	Reference     string   `gorm:"size:150" json:"reference"`
	ReportedCash  *float64 `gorm:"type:decimal(15,2)" json:"reported_cash"`
	InternalCash  float64  `gorm:"type:decimal(15,2)" json:"internal_cash"`
	Difference    float64  `gorm:"type:decimal(15,2)" json:"difference"`
	Matched       bool     `json:"matched"`
	Reason        string   `gorm:"size:255" json:"reason"`
}
