package models

import "time"

/* ---- The special fund monthly schedule ---------------------------------

   Every other asset class earns against a schedule the firm itself strikes —
   a deposit's rate, a sukuk's coupon, a facility's repayment terms — so what
   a month earned can be computed from the placement alone. A special fund
   cannot be: the fund manager declares what the fund made and what it is
   worth, on terms this firm does not set, and the custodian charges on that
   declared value. Both are therefore recorded rather than derived, which is
   what the two tables below hold.

   A fund is one subscription line held in one portfolio — the fund's own
   name as captured on the order, within the portfolio that holds it (see
   services/special_fund_schedule.go for why that pair, and not the fund name
   alone, is the key). Subscriptions into the same fund on different dates
   are top-ups of that one holding and roll into its single total placed. */

// SpecialFundSettings are the four rates one fund's months are worked out
// under. Held per fund rather than firm-wide so a fund negotiated on its own
// terms is not forced onto everyone else's, and read live only by months
// that are still open: a closed month keeps the rates it was actually closed
// on (see SpecialFundMonth's own snapshot), so changing a rate here never
// rewrites a month already signed off.
//
// A fund with no row here is worked out on the firm's own defaults; a row is
// written the first time someone actually changes one of them.
type SpecialFundSettings struct {
	ID          string `gorm:"type:char(36);primaryKey" json:"id"`
	PortfolioID string `gorm:"type:char(36);not null;index:idx_special_fund_settings,unique" json:"portfolio_id"`
	FundName    string `gorm:"size:160;not null;index:idx_special_fund_settings,unique" json:"fund_name"`

	// The custodian's annual charge on the month-end market value; a month
	// takes a twelfth of it.
	CustodyRatePct float64 `gorm:"type:decimal(9,6);not null;default:0.1" json:"custody_rate_pct"`
	// Excise duty on the custodian's own charge, then VAT on the charge and
	// that duty together — the order the custodian's own invoice totals in.
	ExciseDutyPct float64 `gorm:"type:decimal(9,6);not null;default:20" json:"excise_duty_pct"`
	VATPct        float64 `gorm:"type:decimal(9,6);not null;default:16" json:"vat_pct"`
	// The client's share of the net. SIBK takes the remainder, so the two
	// always add back to exactly the net however the rounding falls.
	ClientSharePct float64 `gorm:"type:decimal(9,6);not null;default:70" json:"client_share_pct"`

	UpdatedBy int64     `json:"updated_by"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// SpecialFundMonth is one calendar month of one fund: what was recorded
// against it, and — once closed — exactly what that came to.
//
// GrossProfit and MarketValue are the month's two recorded inputs. Both are
// recorded against the fund as a whole, never against a single subscription:
// the fund manager declares one figure for the holding, and splitting it
// across the placements that built it would be inventing an apportionment
// nobody stated.
type SpecialFundMonth struct {
	ID          string `gorm:"type:char(36);primaryKey" json:"id"`
	PortfolioID string `gorm:"type:char(36);not null;index:idx_special_fund_month,unique" json:"portfolio_id"`
	FundName    string `gorm:"size:160;not null;index:idx_special_fund_month,unique" json:"fund_name"`
	// The calendar month, written "2026-06".
	Month string `gorm:"size:7;not null;index:idx_special_fund_month,unique" json:"month"`

	// What the fund manager declared the holding earned over the month, in
	// the book's own currency. Nought is a real figure, not a missing one:
	// a month that earned nothing still bears the custodian's charge.
	GrossProfit float64 `gorm:"type:decimal(18,2);not null;default:0" json:"gross_profit"`
	// The month-end value the custodian charges on. Nil until it is
	// recorded, which is what the schedule shows an estimate in place of
	// and what a month cannot be closed without.
	MarketValue *float64 `gorm:"type:decimal(18,2)" json:"market_value"`

	// Closed months are stored exactly as they stood and are never worked
	// out again: a later change to the fund's rates, or to the placements
	// behind it, leaves a month already signed off alone. Everything below
	// is nought until Closed.
	Closed   bool       `gorm:"not null;default:false;index" json:"closed"`
	ClosedAt *time.Time `json:"closed_at"`
	ClosedBy *int64     `json:"closed_by"`

	// The month exactly as it was closed — both the figures and the rates
	// they were struck under, so a closed row can be read back and checked
	// without reference to anything that may have moved since.
	ClosedPlacedInMonth float64 `gorm:"type:decimal(18,2)" json:"closed_placed_in_month"`
	ClosedPlacedToDate  float64 `gorm:"type:decimal(18,2)" json:"closed_placed_to_date"`
	ClosedMarketValue   float64 `gorm:"type:decimal(18,2)" json:"closed_market_value"`
	ClosedCustodyFee    float64 `gorm:"type:decimal(18,2)" json:"closed_custody_fee"`
	ClosedExciseDuty    float64 `gorm:"type:decimal(18,2)" json:"closed_excise_duty"`
	ClosedVAT           float64 `gorm:"type:decimal(18,2)" json:"closed_vat"`
	ClosedTotalCustody  float64 `gorm:"type:decimal(18,2)" json:"closed_total_custody"`
	ClosedNetProfit     float64 `gorm:"type:decimal(18,2)" json:"closed_net_profit"`
	ClosedClientShare   float64 `gorm:"type:decimal(18,2)" json:"closed_client_share"`
	ClosedFirmShare     float64 `gorm:"type:decimal(18,2)" json:"closed_firm_share"`

	// The transactions the close actually posted, comma-separated, in the
	// order they were written. This is the month's own link into the raw
	// ledger: without it a signed-off figure could only be matched to the
	// postings behind it by date and narration, which is a guess, not a
	// reference. Empty on a month closed before this was recorded.
	ClosedTransactionIDs string `gorm:"type:text" json:"closed_transaction_ids,omitempty"`

	ClosedCustodyRatePct float64 `gorm:"type:decimal(9,6)" json:"closed_custody_rate_pct"`
	ClosedExciseDutyPct  float64 `gorm:"type:decimal(9,6)" json:"closed_excise_duty_pct"`
	ClosedVATPct         float64 `gorm:"type:decimal(9,6)" json:"closed_vat_pct"`
	ClosedClientSharePct float64 `gorm:"type:decimal(9,6)" json:"closed_client_share_pct"`

	RecordedBy int64     `json:"recorded_by"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}
