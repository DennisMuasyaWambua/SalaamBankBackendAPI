package models

import "time"

// Client onboarding: bringing a client's pre-existing investments onto the
// books at a cutover date, from four files — holdings.csv (what they held),
// lines.csv (the opening journal itself), custodian_balances.csv and
// custodian_positions.csv (the custodian's own, independent figures, used
// only to check the first two against outside evidence). Nothing here is a
// posting on its own: lines.csv becomes a real journal through the existing
// engine (see services/journal.go), and a holding becomes a live Order or
// Property record only once a batch is approved — see
// services/onboarding.go.

const (
	OnboardingDraft           = "DRAFT"
	OnboardingPendingApproval = "PENDING_APPROVAL"
	OnboardingApproved        = "APPROVED"
	OnboardingRejected        = "REJECTED"
)

// ClientOnboardingBatch is the wizard's own header — one cutover capture for
// one client, carrying whichever journal(s) its lines became once Submitted
// (lines.csv may span more than one currency; the journal engine is
// one-currency-per-journal, so a multi-currency batch becomes one journal
// per currency, all referencing this batch).
type ClientOnboardingBatch struct {
	ID          string  `gorm:"type:char(36);primaryKey" json:"id"`
	ClientID    string  `gorm:"type:char(36);not null;index" json:"client_id"`
	PortfolioID *string `gorm:"type:char(36);index" json:"portfolio_id"`
	CutoverDate string  `gorm:"type:date;not null" json:"cutover_date"`
	Status      string  `gorm:"size:20;not null;default:'DRAFT';index" json:"status"`

	MakerID    int64      `gorm:"not null" json:"maker_id"`
	CheckerID  *int64     `json:"checker_id"`
	Note       string     `gorm:"type:text" json:"note"`
	CreatedAt  time.Time  `json:"created_at"`
	ApprovedAt *time.Time `json:"approved_at"`

	// Every journal lines.csv was split into by currency, captured at
	// Submit — comma-joined transaction IDs rather than a join table, since
	// nothing ever queries "every batch a journal belongs to" the other way.
	JournalIDs string `gorm:"type:text" json:"journal_ids,omitempty"`

	Holdings         []ClientHolding                   `gorm:"foreignKey:BatchID" json:"holdings,omitempty"`
	Lines            []ClientOnboardingLine            `gorm:"foreignKey:BatchID" json:"lines,omitempty"`
	Acknowledgements []ClientOnboardingAcknowledgement `gorm:"foreignKey:BatchID" json:"acknowledgements,omitempty"`
}

// ClientHolding is one investment the client already held at cutover —
// holdings.csv's own row, kept verbatim. HoldingID is the permanent
// reference lines.csv addresses it by; blank in the upload, it is
// auto-assigned at validation time (see services/onboarding.go) rather than
// left for the caller to invent one that might collide.
type ClientHolding struct {
	ID        string `gorm:"type:char(36);primaryKey" json:"id"`
	BatchID   string `gorm:"type:char(36);not null;index" json:"batch_id"`
	HoldingID string `gorm:"size:40;not null;uniqueIndex" json:"holding_id"`
	ClientID  string `gorm:"type:char(36);not null;index" json:"client_id"`

	AssetClass     string  `gorm:"size:50;not null" json:"asset_class"`
	CustodyAccount string  `gorm:"size:20;not null" json:"custody_account"`
	Currency       string  `gorm:"size:3;not null" json:"currency"`
	Counterparty   string  `gorm:"size:255" json:"counterparty"`
	FaceAmount     float64 `gorm:"type:decimal(18,2);not null" json:"face_amount"`
	// Sukuk is compared against nominal, not cost, both internally (the
	// investment line must equal FaceAmount, same as every other class) and
	// against custodian_positions.csv (which checks Nominal). Zero where the
	// class has no separate nominal.
	Nominal float64 `gorm:"type:decimal(18,2)" json:"nominal,omitempty"`

	ProfitRate   float64 `gorm:"type:decimal(10,4)" json:"profit_rate,omitempty"`
	DayBasis     int     `json:"day_basis,omitempty"`
	StartDate    *string `gorm:"type:date" json:"start_date,omitempty"`
	MaturityDate *string `gorm:"type:date" json:"maturity_date,omitempty"`
	MonthlyRent  float64 `gorm:"type:decimal(18,2)" json:"monthly_rent,omitempty"`

	ShariahCertRef string `gorm:"size:120" json:"shariah_cert_ref,omitempty"`
	ExternalRef    string `gorm:"size:120" json:"external_ref,omitempty"`
	Description    string `gorm:"size:255" json:"description,omitempty"`

	// Accepted without its real terms confirmed yet — carries no profit
	// accrual until a later edit supplies them. See IsPlaceholder's own use
	// in ApproveOnboardingBatch: a placeholder is never promoted to a live
	// Order or Property record at approval time, only completed later.
	IsPlaceholder bool `gorm:"not null;default:false" json:"is_placeholder"`

	// Set once this holding is promoted to a live position at approval —
	// exactly one of the two, never both (Property holdings get PropertyID,
	// everything else gets OrderID). Nil on a placeholder until completed.
	OrderID    *string `gorm:"type:char(36)" json:"order_id,omitempty"`
	PropertyID *string `gorm:"type:char(36)" json:"property_id,omitempty"`
}

// ClientOnboardingLine is one row of lines.csv — one debit or credit, never
// both. Together, every line on a batch is what the opening journal(s)
// become once Submitted.
type ClientOnboardingLine struct {
	ID          string `gorm:"type:char(36);primaryKey" json:"id"`
	BatchID     string `gorm:"type:char(36);not null;index" json:"batch_id"`
	AccountCode string `gorm:"size:20;not null" json:"account_code"`
	// Required on a line against a NeedsHolding account (see LedgerAccount),
	// blank everywhere else.
	HoldingID   string  `gorm:"size:40" json:"holding_id,omitempty"`
	Currency    string  `gorm:"size:3;not null" json:"currency"`
	Debit       float64 `gorm:"type:decimal(18,2);not null;default:0" json:"debit"`
	Credit      float64 `gorm:"type:decimal(18,2);not null;default:0" json:"credit"`
	Description string  `gorm:"size:255" json:"description,omitempty"`
}

// ClientOnboardingAcknowledgement is one warning the preparer explicitly
// accepted before Submit — required for every warning ValidateOnboardingBatch
// returns, or Submit refuses.
type ClientOnboardingAcknowledgement struct {
	ID          string    `gorm:"type:char(36);primaryKey" json:"id"`
	BatchID     string    `gorm:"type:char(36);not null;index" json:"batch_id"`
	WarningCode string    `gorm:"size:60;not null" json:"warning_code"`
	Note        string    `gorm:"type:text;not null" json:"note"`
	UserID      int64     `gorm:"not null" json:"user_id"`
	CreatedAt   time.Time `json:"created_at"`
}
