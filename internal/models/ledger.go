package models

import (
	"time"

	"fundmanagementbackend/internal/money"
)

/* ---- The client-portfolio ledger ---------------------------------------
   Phase 3 of docs/PHASE_3_4_SPEC.md: the immutable double-entry ledger that
   holdings, cash and valuations are derived from, rather than stored
   alongside.

   This is a second ledger, deliberately. The existing Transaction and
   JournalEntry tables are the firm's own books and the client funds ledger as
   they stand today, with float64 money and a single date; they keep working
   untouched. This one is the book of record the guide specifies — decimal
   money, two dates, insert-only — and the two meet at one adapter, so the
   cutover is a per-portfolio decision rather than a release-night rewrite.

   Three invariants, each enforced by the database and not only by the
   service (see services/ledger_schema.go):

     I1  every posted transaction balances in base currency
     I2  no posted transaction is ever updated or deleted
     I3  a correction exists only as a reversal plus a new posting */

// Where an account sits. The firm's own chart (LedgerAccount, seeded by
// services/accounting.go) is the FIRM scope and is untouched by any of this;
// client money is never reported as the firm's own asset, which is what CoB
// regs 28 to 31 require.
const (
	LedgerScopeClientPortfolio = "CLIENT_PORTFOLIO"
	LedgerScopeFirm            = "FIRM"
)

// What an account is for. Derivation keys off the role, never the code, so
// the chart can be renumbered without rewriting a single query — and so a new
// account of an existing kind needs no code change at all.
const (
	RoleCash                 = "CASH"
	RoleHolding              = "HOLDING"
	RoleReceivableSettlement = "RECEIVABLE_SETTLEMENT"
	RolePayableSettlement    = "PAYABLE_SETTLEMENT"
	RoleAccruedIncome        = "ACCRUED_INCOME"
	// A liability earned and not yet invoiced — a fee accrual, chiefly.
	//
	// Held apart from PAYABLE_SETTLEMENT, which is money owed on a trade that
	// has not settled. The cash derivation counts a settlement payable
	// against projected cash, and a fee payable counted there would both
	// understate what the portfolio can spend and be subtracted twice from
	// NAV — once as an unsettled payable and again as accrued fees.
	RoleAccruedExpense     = "ACCRUED_EXPENSE"
	RoleWithholdingTax     = "WITHHOLDING_TAX"
	RoleIncome             = "INCOME"
	RoleExpense            = "EXPENSE"
	RoleClientCapital      = "CLIENT_CAPITAL"
	RoleAccumulatedIncome  = "ACCUMULATED_INCOME"
	RoleRevaluation        = "REVALUATION"
	RoleFXProfitLoss       = "FX_PNL"
	RoleRealisedProfitLoss = "REALISED_PNL"
)

// LedgerAccountDef is one account on the client-portfolio chart.
type LedgerAccountDef struct {
	Code          string `gorm:"size:10;primaryKey" json:"code"`
	Name          string `gorm:"size:160;not null" json:"name"`
	LedgerScope   string `gorm:"size:20;not null;index" json:"ledger_scope"`
	AccountType   string `gorm:"size:12;not null" json:"account_type"`
	NormalBalance string `gorm:"size:2;not null" json:"normal_balance"`
	AccountRole   string `gorm:"size:28;not null;index" json:"account_role"`
	// Whether a line on this account must name the security it belongs to. A
	// holding with no security is a number nobody can trace to an instrument.
	RequiresSecurity bool `gorm:"not null;default:false" json:"requires_security"`
	Active           bool `gorm:"not null;default:true" json:"active"`
	SortOrder        int  `json:"sort_order"`
}

// Ledger transaction types. The vocabulary is the repository's, not the
// brief's: this book is Shariah-compliant and the words "interest" and
// "accrued interest" appear nowhere — see the mapping table in
// docs/PHASE_3_4_SPEC.md §1.3.
const (
	LedgerCashDeposit        = "CASH_DEPOSIT"
	LedgerCashWithdrawal     = "CASH_WITHDRAWAL"
	LedgerTradeBuy           = "TRADE_BUY"
	LedgerTradeSell          = "TRADE_SELL"
	LedgerTradeSettlement    = "TRADE_SETTLEMENT"
	LedgerProfitAccrual      = "PROFIT_ACCRUAL"
	LedgerProfitDistribution = "PROFIT_DISTRIBUTION"
	LedgerDividend           = "DIVIDEND"
	LedgerCorporateAction    = "CORPORATE_ACTION"
	LedgerMaturity           = "MATURITY"
	LedgerFeeAccrual         = "FEE_ACCRUAL"
	LedgerFeeSettlement      = "FEE_SETTLEMENT"
	LedgerFXConversion       = "FX_CONVERSION"
	LedgerRevaluation        = "REVALUATION"
	LedgerTransferIn         = "TRANSFER_IN"
	LedgerTransferOut        = "TRANSFER_OUT"
	LedgerReversal           = "REVERSAL"
	LedgerOpeningBalance     = "OPENING_BALANCE"
)

const (
	LedgerPosted   = "POSTED"
	LedgerReversed = "REVERSED"
)

// Sides are SideDebit and SideCredit from models.go — the same two words the
// existing journal uses. One vocabulary for one concept.

// LedgerTransaction is one financial event: a header over two or more lines
// that balance. Insert-only — the single exception is the reversal flag,
// which the immutability trigger allows to move from false to true and
// nothing else.
type LedgerTransaction struct {
	ID string `gorm:"type:char(36);primaryKey" json:"id"`
	// What the ledger calls it out loud: "TXN0000001234".
	Reference       string `gorm:"size:40;not null;uniqueIndex" json:"reference"`
	TransactionType string `gorm:"size:28;not null;index" json:"transaction_type"`

	PortfolioID string `gorm:"type:char(36);not null;index:idx_ledger_portfolio_trade" json:"portfolio_id"`
	// The receiving portfolio on a transfer: one event with two sides, so a
	// one-sided transfer would leave client money unaccounted for.
	CounterPortfolioID *string `gorm:"type:char(36);index" json:"counter_portfolio_id"`
	// A hint for the screens; the lines are authoritative about what moved.
	SecurityID *string `gorm:"type:char(36);index" json:"security_id"`
	OrderID    *string `gorm:"type:char(36);index" json:"order_id"`

	BaseCurrency string `gorm:"size:3;not null" json:"base_currency"`
	// The two dates the guide's §4 turns on: holdings and valuations run on
	// the trade date, cash availability on the settlement date.
	TradeDate      string `gorm:"type:date;not null;index:idx_ledger_portfolio_trade" json:"trade_date"`
	SettlementDate string `gorm:"type:date;not null;index" json:"settlement_date"`

	Narration string `gorm:"type:text;not null" json:"narration"`
	// Exactly what was approved, kept as submitted. A posted entry cannot be
	// edited, so this is the record of the instruction behind it.
	//
	// Nullable, not an empty string: the column is jsonb and "" is not valid
	// JSON, so an entry posted by a job with no request behind it carries SQL
	// NULL rather than an empty object.
	Payload       *string `gorm:"type:jsonb" json:"payload,omitempty"`
	PayloadSHA256 string  `gorm:"size:64" json:"payload_sha256,omitempty"`

	Status string `gorm:"size:12;not null;default:'POSTED';index" json:"status"`
	// Set on a reversal, pointing at what it backs out.
	ReversalOfTransactionID *string `gorm:"type:char(36);index" json:"reversal_of_transaction_id"`
	// Set on the original when a reversal is posted against it. The only
	// columns the immutability trigger lets through.
	Reversed                bool    `gorm:"not null;default:false;index" json:"reversed"`
	ReversedByTransactionID *string `gorm:"type:char(36)" json:"reversed_by_transaction_id"`

	SourceSystem string `gorm:"size:24;not null;default:'MANUAL'" json:"source_system"`
	// Wide enough for a natural composite key rather than a hash: an accrual
	// is keyed on the portfolio, the security and the date, which is two
	// UUIDs and a date before the prefix — 92 characters, and the 80 the
	// first draft allowed truncated it into a database error. Keeping the key
	// readable is worth the column width: when a posting is refused as a
	// duplicate, the key says which one it collided with.
	IdempotencyKey *string `gorm:"size:160" json:"idempotency_key,omitempty"`

	// Maker and checker. Both are on the header rather than only on the
	// approval record, so the entry alone evidences the separation years
	// later without a join to a table that may have been pruned.
	EnteredByUserID  int64     `gorm:"not null" json:"entered_by_user_id"`
	EnteredByName    string    `gorm:"size:160" json:"entered_by_name"`
	ApprovedByUserID int64     `gorm:"not null" json:"approved_by_user_id"`
	ApprovedByName   string    `gorm:"size:160" json:"approved_by_name"`
	PostedAt         time.Time `gorm:"not null" json:"posted_at"`

	Lines []TransactionLine `gorm:"foreignKey:TransactionID" json:"lines,omitempty"`
}

// TransactionLine is one leg. Amounts are unsigned and the direction is
// carried by Side: a negative debit is ambiguous, and every trial balance
// that has ever gone wrong has gone wrong on a sign.
type TransactionLine struct {
	ID            string `gorm:"type:char(36);primaryKey" json:"id"`
	TransactionID string `gorm:"type:char(36);not null;index" json:"transaction_id"`
	LineNo        int    `gorm:"not null" json:"line_no"`

	AccountCode string `gorm:"size:10;not null;index" json:"account_code"`
	// Denormalised from the account definition so derivation can filter on it
	// without a join on every query.
	AccountRole string `gorm:"size:28;not null;index:idx_line_role_date" json:"account_role"`

	PortfolioID string  `gorm:"type:char(36);not null;index:idx_line_position" json:"portfolio_id"`
	SecurityID  *string `gorm:"type:char(36);index:idx_line_position" json:"security_id"`

	Side string `gorm:"size:6;not null" json:"side"`
	// The date this line affects its account's balance. Holding, income and
	// expense lines take the trade date; cash lines take the settlement date.
	// This single column is what lets one query answer "settled cash" and
	// another answer "position", from the same entry.
	ValueDate string `gorm:"type:date;not null;index:idx_line_position;index:idx_line_role_date" json:"value_date"`

	Currency   string        `gorm:"size:3;not null" json:"currency"`
	Amount     money.Numeric `gorm:"not null" json:"amount"`
	FXRate     money.Numeric `gorm:"not null" json:"fx_rate"`
	BaseAmount money.Numeric `gorm:"not null" json:"base_amount"`
	// Signed: positive acquires, negative disposes. Zero on everything that
	// is not a holding.
	Quantity  money.Numeric  `gorm:"not null" json:"quantity"`
	UnitPrice *money.Numeric `json:"unit_price,omitempty"`

	// Monotonic, database-assigned. Cost-basis replay orders by
	// (value_date, sequence_no), so two lines on the same date always replay
	// in the order they were actually written.
	SequenceNo int64     `gorm:"autoIncrement;not null;index" json:"sequence_no"`
	CreatedAt  time.Time `json:"created_at"`
}

/* ---- Pre-posting staging ----------------------------------------------- */

// A draft's life. Only POSTED entries ever reach the ledger, which is what
// lets the immutability trigger there be absolute.
const (
	DraftOpen            = "DRAFT"
	DraftPendingApproval = "PENDING_APPROVAL"
	DraftRejected        = "REJECTED"
	DraftPosted          = "POSTED"
	DraftWithdrawn       = "WITHDRAWN"
)

// TransactionDraft is an instruction before it is approved. Editable, unlike
// anything in the ledger — and every edit is kept, so what the checker
// actually approved is never in doubt.
type TransactionDraft struct {
	ID              string `gorm:"type:char(36);primaryKey" json:"id"`
	Reference       string `gorm:"size:40;not null;uniqueIndex" json:"reference"`
	TransactionType string `gorm:"size:28;not null;index" json:"transaction_type"`
	PortfolioID     string `gorm:"type:char(36);not null;index" json:"portfolio_id"`

	Payload       string `gorm:"type:jsonb;not null" json:"payload"`
	PayloadSHA256 string `gorm:"size:64;not null" json:"payload_sha256"`
	Version       int    `gorm:"not null;default:1" json:"version"`

	State string `gorm:"size:16;not null;default:'DRAFT';index" json:"state"`
	// The ledger entry this draft became, once posted.
	PostedTransactionID *string `gorm:"type:char(36)" json:"posted_transaction_id"`

	MakerComment   string  `gorm:"type:text" json:"maker_comment"`
	CheckerComment string  `gorm:"type:text" json:"checker_comment"`
	IdempotencyKey *string `gorm:"size:160" json:"idempotency_key,omitempty"`

	CreatedByUserID int64     `gorm:"not null;index" json:"created_by_user_id"`
	CreatedByName   string    `gorm:"size:160" json:"created_by_name"`
	CreatedAt       time.Time `json:"created_at"`
	UpdatedAt       time.Time `json:"updated_at"`

	Versions []TransactionDraftVersion `gorm:"foreignKey:DraftID" json:"versions,omitempty"`
}

// TransactionDraftVersion is one pre-posting edit, retained. The brief asks
// for immutable payloads for edits before posting, and this is them: nothing
// about what was submitted, or amended, or approved is lost.
type TransactionDraftVersion struct {
	DraftID        string    `gorm:"type:char(36);primaryKey" json:"draft_id"`
	Version        int       `gorm:"primaryKey" json:"version"`
	Payload        string    `gorm:"type:jsonb;not null" json:"payload"`
	PayloadSHA256  string    `gorm:"size:64;not null" json:"payload_sha256"`
	EditedByUserID int64     `gorm:"not null" json:"edited_by_user_id"`
	EditedByName   string    `gorm:"size:160" json:"edited_by_name"`
	EditedAt       time.Time `json:"edited_at"`
}

/* ---- Idempotency ------------------------------------------------------- */

const (
	IdempotencyInFlight  = "IN_FLIGHT"
	IdempotencyCompleted = "COMPLETED"
	IdempotencyFailed    = "FAILED"
)

// APIIdempotencyKey makes a financial write safe to retry. A client that
// loses the response to a posting must be able to send it again without
// posting twice, and a timeout is the one failure where "did it happen" is
// unanswerable without this.
type APIIdempotencyKey struct {
	Key            string `gorm:"size:160;primaryKey" json:"key"`
	Endpoint       string `gorm:"size:120;not null" json:"endpoint"`
	ActorUserID    int64  `gorm:"not null" json:"actor_user_id"`
	RequestSHA256  string `gorm:"size:64;not null" json:"request_sha256"`
	ResponseStatus int    `json:"response_status"`
	// Nullable for the same reason as LedgerTransaction.Payload: a jsonb
	// column cannot hold "".
	ResponseBody *string    `gorm:"type:jsonb" json:"response_body,omitempty"`
	State        string     `gorm:"size:12;not null;default:'IN_FLIGHT'" json:"state"`
	CreatedAt    time.Time  `json:"created_at"`
	CompletedAt  *time.Time `json:"completed_at"`
	ExpiresAt    time.Time  `gorm:"index" json:"expires_at"`
}
