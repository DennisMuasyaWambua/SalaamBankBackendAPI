package services

// The special fund monthly schedule.
//
// What a fund is here
//
// One subscription line held in one portfolio: the fund's own name as
// captured on the order — "Fund name" is what the special fund's capture
// spec calls InstrumentID, see order_capture.go — within the portfolio that
// holds it. Subscriptions into the same fund on different dates are top-ups
// of that one holding, so they add into a single total placed rather than
// standing as separate investments.
//
// The portfolio is half the key on purpose. The fund manager declares one
// gross profit and one month-end value for a holding, and that holding
// belongs to exactly one client; keyed on the fund name alone, two clients
// in the same fund would share one declared figure with no stated basis for
// dividing it. Keyed on the pair, every schedule belongs to one client and
// the 70/30 division is never ambiguous.
//
// Why both inputs are recorded rather than computed
//
// Every other class in this package earns against terms the firm itself
// strikes, so a month's profit follows from the placement. A special fund
// pays what its manager declares and is worth what its manager values it at;
// neither is ours to compute. The custodian then charges on that declared
// value, which is why a month with no profit at all still has a cost.
//
// Rounding
//
// The custody fee, the excise duty and the VAT are each rounded to the cent
// as the custodian's own invoice totals them, so the three shown always add
// to the total shown. The client's share is rounded and SIBK takes whatever
// is left, so the two shares always add back to exactly the net — including
// on a month that made a loss, where both are negative.

import "time"

// specialFundAssetClass is what a closed month's postings are booked under,
// and so decides which income and management-fee accounts they land in —
// see investmentIncomeAccount and managementFeeAccount, which match it
// loosely ("special", "mansa") rather than exactly. specialFundOrders picks
// the orders up with the same two matches in SQL, so a register that has
// renamed the class slightly is still found and still posts to the same
// accounts.
const specialFundAssetClass = "Special Fund"

// Firm defaults a fund is worked out under until someone sets its own. The
// custody rate, excise duty and VAT are the same statutory charges every
// other class's custody fee is grossed up by (see CustodyFeeExciseDutyPct);
// the client's share is the special fund's own, which is not the 80% the
// firm's other classes default to.
const (
	DefaultSpecialFundCustodyRatePct = DefaultCustodyFeePct
	DefaultSpecialFundExcisePct      = CustodyFeeExciseDutyPct
	DefaultSpecialFundVATPct         = CustodyFeeVATPct
	DefaultSpecialFundClientSharePct = 70.0
)

/* ---- The arithmetic, kept free of the database ---- */

// SpecialFundRates are the four rates a month is worked out under.
type SpecialFundRates struct {
	CustodyRatePct float64 `json:"custody_rate_pct"`
	ExciseDutyPct  float64 `json:"excise_duty_pct"`
	VATPct         float64 `json:"vat_pct"`
	ClientSharePct float64 `json:"client_share_pct"`
}

func defaultSpecialFundRates() SpecialFundRates {
	return SpecialFundRates{
		CustodyRatePct: DefaultSpecialFundCustodyRatePct,
		ExciseDutyPct:  DefaultSpecialFundExcisePct,
		VATPct:         DefaultSpecialFundVATPct,
		ClientSharePct: DefaultSpecialFundClientSharePct,
	}
}

// SpecialFundCustodyCharges is what the custodian takes for one month, in
// the three parts its own invoice shows.
type SpecialFundCustodyCharges struct {
	CustodyFee float64 `json:"custody_fee"`
	ExciseDuty float64 `json:"excise_duty"`
	VAT        float64 `json:"vat"`
	Total      float64 `json:"total"`
}

// specialFundCustodyCharges is the custodian's monthly charge on a stated
// market value: a twelfth of the annual rate, then excise duty on that
// charge, then VAT on the charge and the duty together. Each part is
// rounded as it is struck, the way the invoice itself totals, so the three
// add to the total exactly.
func specialFundCustodyCharges(marketValue float64, rates SpecialFundRates) SpecialFundCustodyCharges {
	fee := round2(marketValue * rates.CustodyRatePct / 100 / 12)
	excise := round2(fee * rates.ExciseDutyPct / 100)
	vat := round2((fee + excise) * rates.VATPct / 100)
	return SpecialFundCustodyCharges{
		CustodyFee: fee,
		ExciseDuty: excise,
		VAT:        vat,
		Total:      round2(fee + excise + vat),
	}
}

// The two bases a month's figures are shared on, which is what the schedule
// states against each row so a negative share is never read as an error.
const (
	specialFundBasisProfitLessFees = "Profit less custody fees"
	specialFundBasisFeesOnly       = "Custody fees only"
)

// SpecialFundMonthRow is one month of the schedule.
type SpecialFundMonthRow struct {
	Month string `json:"month"` // 2026-06
	Label string `json:"label"` // Jun 2026

	PlacedInMonth float64 `json:"placed_in_month"`
	PlacedToDate  float64 `json:"placed_to_date"`
	GrossProfit   float64 `json:"gross_profit"`

	MarketValue float64 `json:"market_value"`
	// True where no month-end value has been recorded and the figure above
	// is the schedule's own estimate — placed to date plus the month's
	// profit. A month cannot be closed while this is true.
	MarketValueEstimated bool `json:"market_value_estimated"`

	CustodyFee   float64 `json:"custody_fee"`
	ExciseDuty   float64 `json:"excise_duty"`
	VAT          float64 `json:"vat"`
	TotalCustody float64 `json:"total_custody"`

	NetProfit   float64 `json:"net_profit"`
	ClientShare float64 `json:"client_share"`
	FirmShare   float64 `json:"firm_share"`
	Basis       string  `json:"basis"`

	Closed   bool       `json:"closed"`
	ClosedAt *time.Time `json:"closed_at,omitempty"`
	// The ledger entries this month's close actually posted. A closed
	// month's figures are a reported number; these are the raw transactions
	// behind them, so the row can be followed to the postings rather than
	// merely asserted. Empty on an open month — nothing has been posted yet
	// — and on a month closed before the link was recorded.
	PostedTransactionIDs []string `json:"posted_transaction_ids,omitempty"`
	// The rates this row was actually worked out under — the fund's current
	// ones on an open month, the ones it was closed on once it is closed.
	Rates SpecialFundRates `json:"rates"`
}

// specialFundMonthInput is one month's recorded figures, as the arithmetic
// below needs them — free of the database so the whole schedule can be
// checked against a worked example on its own.
type specialFundMonthInput struct {
	PlacedInMonth float64
	GrossProfit   float64
	// Nil where no month-end value has been recorded.
	MarketValue *float64
	Closed      bool
	ClosedAt    *time.Time
	// Set on a closed month: the row exactly as it was signed off, which is
	// returned unchanged rather than worked out again.
	Snapshot *SpecialFundMonthRow
}

// buildSpecialFundSchedule expands a fund's months into the schedule, each
// running on from the last: placements accumulate, the custodian charges on
// the month-end value, and what is left over is divided.
//
// months are the inputs in calendar order, starting at startMonth — one per
// month with no gaps, since a month nothing was recorded against still bears
// a custody charge and so still has a row.
//
// A closed month is returned exactly as it was closed. Working it out again
// is precisely what must not happen: the rates may have moved since, and a
// month already signed off is not reopened by a later change of mind about
// what the custodian charges.
func buildSpecialFundSchedule(startMonth int, months []specialFundMonthInput,
	rates SpecialFundRates) []SpecialFundMonthRow {

	rows := make([]SpecialFundMonthRow, 0, len(months))
	placedToDate := 0.0
	for offset, input := range months {
		index := startMonth + offset
		placedToDate = round2(placedToDate + input.PlacedInMonth)

		if input.Closed && input.Snapshot != nil {
			// Closed: stands exactly as signed off. Its own placed-to-date
			// carries the running total forward, so a later row is not
			// thrown out by a placement captured after the close.
			row := *input.Snapshot
			row.Month, row.Label = monthKey(index), monthLabel(index)
			row.Closed, row.ClosedAt = true, input.ClosedAt
			placedToDate = row.PlacedToDate
			rows = append(rows, row)
			continue
		}

		marketValue, estimated := input.MarketValue, false
		if marketValue == nil {
			// Nothing recorded yet, so the schedule states its own estimate
			// rather than charging on nothing: what has gone in, plus what
			// the month is said to have made.
			estimate := round2(placedToDate + input.GrossProfit)
			marketValue, estimated = &estimate, true
		}

		charges := specialFundCustodyCharges(*marketValue, rates)
		net := round2(input.GrossProfit - charges.Total)
		clientShare := round2(net * rates.ClientSharePct / 100)

		basis := specialFundBasisProfitLessFees
		if input.GrossProfit == 0 {
			basis = specialFundBasisFeesOnly
		}

		rows = append(rows, SpecialFundMonthRow{
			Month:                monthKey(index),
			Label:                monthLabel(index),
			PlacedInMonth:        round2(input.PlacedInMonth),
			PlacedToDate:         placedToDate,
			GrossProfit:          round2(input.GrossProfit),
			MarketValue:          round2(*marketValue),
			MarketValueEstimated: estimated,
			CustodyFee:           charges.CustodyFee,
			ExciseDuty:           charges.ExciseDuty,
			VAT:                  charges.VAT,
			TotalCustody:         charges.Total,
			NetProfit:            net,
			// SIBK takes the remainder rather than its own percentage, so
			// the two shares always add back to exactly the net however the
			// rounding falls — and so a brief naming two percentages that
			// do not total 100 cannot quietly lose or invent money.
			ClientShare: clientShare,
			FirmShare:   round2(net - clientShare),
			Basis:       basis,
			Rates:       rates,
		})
	}
	return rows
}

// SpecialFundScheduleTotals is the schedule's closing row.
type SpecialFundScheduleTotals struct {
	Placed       float64 `json:"placed"`
	GrossProfit  float64 `json:"gross_profit"`
	CustodyFee   float64 `json:"custody_fee"`
	ExciseDuty   float64 `json:"excise_duty"`
	VAT          float64 `json:"vat"`
	TotalCustody float64 `json:"total_custody"`
	NetProfit    float64 `json:"net_profit"`
	ClientShare  float64 `json:"client_share"`
	FirmShare    float64 `json:"firm_share"`
}

func totalSpecialFundSchedule(rows []SpecialFundMonthRow) SpecialFundScheduleTotals {
	totals := SpecialFundScheduleTotals{}
	for _, row := range rows {
		totals.Placed = round2(totals.Placed + row.PlacedInMonth)
		totals.GrossProfit = round2(totals.GrossProfit + row.GrossProfit)
		totals.CustodyFee = round2(totals.CustodyFee + row.CustodyFee)
		totals.ExciseDuty = round2(totals.ExciseDuty + row.ExciseDuty)
		totals.VAT = round2(totals.VAT + row.VAT)
		totals.TotalCustody = round2(totals.TotalCustody + row.TotalCustody)
		totals.NetProfit = round2(totals.NetProfit + row.NetProfit)
		totals.ClientShare = round2(totals.ClientShare + row.ClientShare)
		totals.FirmShare = round2(totals.FirmShare + row.FirmShare)
	}
	return totals
}
