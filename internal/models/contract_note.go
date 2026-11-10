package models

import "time"

/* ---- Contract notes -----------------------------------------------------
   Conduct of Business Regulations 2011, reg 14, and the guide's §4: a
   contract note is the confirmation of an executed trade sent to the
   client. It is generated from the trade rather than typed, its delivery
   is logged, and the one rule that carries the regulation is that it
   "must not be issued later than the next trading day".

   That deadline is why this hangs off the business calendar rather than
   off arithmetic: the next trading day after a Friday trade is Monday, and
   after a gazetted holiday it is whatever day the calendar actually says.
   See services/business_calendar.go.

   Two dates sit on every note and they answer different questions. The
   trade date is when the deal was agreed, and the due date is counted from
   it. The settlement date is when cash and securities actually move, taken
   from the settlement rule in force for that asset class on that trade
   date — so a note also serves as the settlement record the back office
   works its day from. */

// Where a contract note has got to.
//
// Issued and delivered are deliberately separate. Reg 14's deadline is on
// issuing; delivery is the evidence that it reached the client, which may
// follow later and may fail — and a note that was issued on time but never
// delivered is a different problem from one issued late.
const (
	ContractNoteDraft     = "DRAFT"
	ContractNoteIssued    = "ISSUED"
	ContractNoteDelivered = "DELIVERED"
	// Delivery was attempted and did not reach the client — a bounced
	// address, a returned letter. Kept distinct from never having tried.
	ContractNoteFailed = "FAILED"
)

// How a note reached the client. Recorded rather than assumed: reg 14 asks
// for the delivery to be logged, and "sent by email" and "handed over at a
// meeting" are not the same evidence.
const (
	ContractNoteDeliveryEmail  = "EMAIL"
	ContractNoteDeliveryPortal = "PORTAL"
	ContractNoteDeliveryPost   = "POST"
	ContractNoteDeliveryHand   = "HAND"
)

// ContractNote confirms one executed trade to the client who owns it.
//
// One note per order, enforced by a unique index: regenerating the day's
// notes must never produce a second confirmation of the same trade, which
// a client would reasonably read as a second trade.
type ContractNote struct {
	ID string `gorm:"type:char(36);primaryKey" json:"id"`
	// The human-readable identity, "CN000001", assigned in the order notes
	// are actually raised — the same convention Order.OrderNumber and
	// Property.Reference follow.
	Reference string `gorm:"size:20;uniqueIndex" json:"reference"`

	OrderID     string `gorm:"type:char(36);not null;uniqueIndex" json:"order_id"`
	OrderNumber string `gorm:"size:20" json:"order_number"`
	PortfolioID string `gorm:"type:char(36);not null;index" json:"portfolio_id"`
	ClientID    string `gorm:"type:char(36);index" json:"client_id"`

	// What the note confirms, copied from the order as it stood when the
	// note was raised. Copied rather than joined on purpose: a confirmation
	// states what was sent to the client, and must not silently change
	// afterwards because the order behind it was corrected.
	InstrumentID string  `gorm:"size:100" json:"instrument_id"`
	AssetClass   string  `gorm:"size:50" json:"asset_class"`
	Side         string  `gorm:"size:10" json:"side"`
	Amount       float64 `gorm:"type:decimal(15,2);not null" json:"amount"`
	Currency     string  `gorm:"size:3;not null" json:"currency"`
	PriceRate    float64 `gorm:"type:decimal(10,4)" json:"price_rate"`
	Counterparty string  `gorm:"size:255" json:"counterparty"`

	// When the deal was agreed.
	TradeDate string `gorm:"type:date;not null;index" json:"trade_date"`
	// The end of the next trading day after the trade — reg 14's deadline,
	// worked out on the business calendar rather than by adding a day.
	DueDate string `gorm:"type:date;not null;index" json:"due_date"`
	// When cash and securities actually move, from the settlement rule in
	// force for this asset class on this trade date.
	SettlementDate string `gorm:"type:date" json:"settlement_date"`
	// True where no settlement rule was on file and the trade was therefore
	// treated as settling same-day — a gap in the reference data, carried
	// onto the note rather than hidden behind a date that looks certain.
	SettlementAssumed bool `gorm:"not null;default:false" json:"settlement_assumed"`

	Status string `gorm:"size:12;not null;default:'DRAFT';index" json:"status"`

	IssuedAt       *time.Time `json:"issued_at"`
	IssuedByUserID *int64     `json:"issued_by_user_id"`

	DeliveredAt       *time.Time `json:"delivered_at"`
	DeliveredByUserID *int64     `json:"delivered_by_user_id"`
	DeliveryMethod    string     `gorm:"size:10" json:"delivery_method,omitempty"`
	// Where it went and what evidence there is — the address it was sent
	// to, a postal reference, the portal receipt.
	DeliveryTo        string `gorm:"size:255" json:"delivery_to,omitempty"`
	DeliveryReference string `gorm:"size:160" json:"delivery_reference,omitempty"`
	DeliveryNote      string `gorm:"type:text" json:"delivery_note,omitempty"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}
