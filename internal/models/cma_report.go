package models

import "time"

// CMA Risk-Based Capital Adequacy (RBCA) return. SIBK files this with the
// Capital Markets Authority every period: its own Statement of Comprehensive
// Income, Statement of Financial Position, and the capital-adequacy
// disclosures the regulator reads off them. This is the firm's own corporate
// books, not the client/fund investment ledger services/accounting.go tracks
// — most of its lines (payroll, PPE, share capital, lease liabilities...)
// have no account in that chart at all. Those lines read 0: the return is
// stated entirely by the system, and a figure this system cannot source is
// reported as zero rather than typed in by whoever prepares the period.

const (
	CMAReportDraft    = "DRAFT"
	CMAReportApproved = "APPROVED"
)

// How one line's Amount was arrived at. Every line of a return opened today
// is System: stated by the system, recomputed on every open — see
// services/cma_reports.go's systemSourcedCMALines — with no endpoint through
// which any of them could be typed over. A line the ledger has no account
// for reads 0, which is the system saying it does not carry that figure,
// rather than an invitation to supply one.
//
// Manual survives only on reports filed before that was true, where some
// lines really were the preparer's own. Those are history and are left as
// they were signed off.
const (
	CMALineSourceSystem = "SYSTEM"
	CMALineSourceManual = "MANUAL"
)

// The sections a report's lines are grouped into — each the free list of
// label/amount rows the attached template itself varies period to period
// (a line sitting at zero is simply dropped rather than kept).
const (
	CMALineIncome              = "INCOME"
	CMALineExpense             = "EXPENSE"
	CMALineBelowOperating      = "BELOW_OPERATING" // Finance Costs, Exchange Gain/(Loss), Revaluation Gain, Tax
	CMALineNonCurrentAsset     = "NON_CURRENT_ASSET"
	CMALineCurrentAsset        = "CURRENT_ASSET"
	CMALineNonCurrentLiability = "NON_CURRENT_LIABILITY"
	CMALineCurrentLiability    = "CURRENT_LIABILITY"
)

// CMAReportLine is one row of one section. Amount is signed exactly as the
// template prints it — an expense negative, for instance — so a renderer
// never has to re-sign a stored figure.
type CMAReportLine struct {
	ID       string  `gorm:"type:char(36);primaryKey" json:"id"`
	ReportID string  `gorm:"type:char(36);not null;index" json:"report_id"`
	Section  string  `gorm:"size:30;not null" json:"section"`
	Label    string  `gorm:"size:160;not null" json:"label"`
	Amount   float64 `gorm:"type:decimal(18,2);not null;default:0" json:"amount"`
	// CMALineSourceSystem or CMALineSourceManual. Blank reads as Manual — a
	// report filed before this existed carried nothing but manual entry.
	Source    string `gorm:"size:10;not null;default:'MANUAL'" json:"source"`
	SortOrder int    `json:"sort_order"`
}

// CMAReport is one period end's return, compared against the one before it.
type CMAReport struct {
	ID        string `gorm:"type:char(36);primaryKey" json:"id"`
	PeriodEnd string `gorm:"type:date;not null;uniqueIndex" json:"period_end"`
	// The report this one is compared against — the most recent earlier
	// report on file when this one was created, named rather than assumed to
	// be last calendar month so a skipped period still compares against
	// whichever one actually ran before it.
	PriorPeriodID *string `gorm:"type:char(36)" json:"prior_period_id"`

	ShareCapital float64 `gorm:"type:decimal(18,2);not null;default:0" json:"share_capital"`
	// What this period's retained earnings rolls forward from — the prior
	// period's own closing figure, copied in at creation so a period can
	// never be filed on an opening balance of its own invention. See
	// services/cma_reports.go's RetainedEarnings.
	OpeningRetainedEarnings float64 `gorm:"type:decimal(18,2);not null;default:0" json:"opening_retained_earnings"`

	PreparedByUserID int64  `gorm:"not null" json:"prepared_by_user_id"`
	PreparedByName   string `gorm:"size:160" json:"prepared_by_name"`
	PreparedByTitle  string `gorm:"size:80" json:"prepared_by_title"`

	ApprovedByUserID *int64     `json:"approved_by_user_id"`
	ApprovedByName   string     `gorm:"size:160" json:"approved_by_name"`
	ApprovedByTitle  string     `gorm:"size:80" json:"approved_by_title"`
	ApprovedAt       *time.Time `json:"approved_at"`

	Status string `gorm:"size:12;not null;default:'DRAFT'" json:"status"`

	Lines []CMAReportLine `gorm:"foreignKey:ReportID" json:"lines"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}
