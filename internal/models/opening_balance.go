package models

import "time"

// A client's (and optionally a portfolio's) historical position as of a
// date — what a historical client brought in before onboarding onto this
// system, Rayan-style: several figures across several accounts that must
// net to zero before any of them reaches the ledger. Deliberately separate
// from the single-lump PlacementAmount/OpeningBalanceDate a portfolio
// already carries (see NewPortfolioInput, PortfolioUpdateInput) — that stays
// for the simple one-account case; this is for the general one.

const (
	OpeningBalanceDraft  = "DRAFT"
	OpeningBalancePosted = "POSTED"
)

// The four ways a line names the account it posts to. Never a raw ledger
// code taken on faith from the caller — ASSET, CUSTODY_CASH and
// CLIENT_FUNDS are resolved the same way the rest of the ledger resolves
// them (investmentAccount, cashAccountFor, clientFundsAccount); GENERIC is
// the escape hatch for anything else, but still only ever a real, active,
// postable account — see resolveOpeningBalanceLineAccount.
const (
	OpeningBalanceLineAsset       = "ASSET"
	OpeningBalanceLineCustodyCash = "CUSTODY_CASH"
	OpeningBalanceLineClientFunds = "CLIENT_FUNDS"
	OpeningBalanceLineGeneric     = "GENERIC"
)

// OpeningBalanceBatch is the header. A batch — Draft or Posted — is
// corrected by editing it in place (see services.UpdateOpeningBalanceBatch):
// a Draft's lines are simply replaced; a Posted one has every one of its
// standing Transactions reversed with its own contra entry first, so the
// underlying ledger still never has a posting rewritten, even though the
// batch the preparer sees is just edited.
//
// ReversesBatchID/ReversedByBatchID are kept on the model for batches
// reversed before this edit-in-place path existed; nothing posts a new pair
// of them going forward.
type OpeningBalanceBatch struct {
	ID          string  `gorm:"type:char(36);primaryKey" json:"id"`
	ClientID    string  `gorm:"type:char(36);not null;index" json:"client_id"`
	PortfolioID *string `gorm:"type:char(36);index" json:"portfolio_id"`
	AsOfDate    string  `gorm:"type:date;not null" json:"as_of_date"`
	Narration   string  `gorm:"type:text" json:"narration"`
	Status      string  `gorm:"size:12;not null;default:'DRAFT';index" json:"status"`

	MakerID int64 `gorm:"not null" json:"maker_id"`
	// The poster. Self-approval is allowed for this feature alone — unlike
	// every other maker-checker flow in this system — so CheckerID may equal
	// MakerID; see PostOpeningBalanceBatch.
	CheckerID *int64     `json:"checker_id"`
	PostedAt  *time.Time `json:"posted_at"`

	// Set on a reversing batch, pointing at what it backs out; set on the
	// original once reversed, pointing at the batch that did it — either end
	// of the pair is found without a search.
	ReversesBatchID   *string `gorm:"type:char(36);index" json:"reverses_batch_id"`
	ReversedByBatchID *string `gorm:"type:char(36)" json:"reversed_by_batch_id"`

	CreatedAt time.Time            `json:"created_at"`
	Lines     []OpeningBalanceLine `gorm:"foreignKey:BatchID" json:"lines,omitempty"`
}

// OpeningBalanceLine is one figure the client held as of the batch's date.
type OpeningBalanceLine struct {
	ID      string `gorm:"type:char(36);primaryKey" json:"id"`
	BatchID string `gorm:"type:char(36);not null;index" json:"batch_id"`

	Kind           string `gorm:"size:16;not null" json:"kind"`
	AssetClassCode string `gorm:"size:40" json:"asset_class_code,omitempty"`
	CustodianID    string `gorm:"type:char(36)" json:"custodian_id,omitempty"`
	Custodian      string `gorm:"size:120" json:"custodian,omitempty"`
	Currency       string `gorm:"size:10" json:"currency,omitempty"`
	// Only read for Kind GENERIC.
	AccountCode string `gorm:"size:20" json:"account_code,omitempty"`

	// What Kind's own parameters resolved to at capture — kept verbatim even
	// though it is derivable, so a later chart change never changes what an
	// already-posted line is read as having meant.
	ResolvedAccountCode string `gorm:"size:20;not null" json:"resolved_account_code"`
	ResolvedAccountName string `gorm:"size:160" json:"resolved_account_name"`

	Side   string  `gorm:"size:10;not null" json:"side"`
	Amount float64 `gorm:"type:decimal(18,2);not null" json:"amount"`
	Memo   string  `gorm:"size:200" json:"memo,omitempty"`

	// Set once the batch posts — the one Transaction this line became.
	TransactionID *string   `gorm:"type:char(36)" json:"transaction_id,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
}
