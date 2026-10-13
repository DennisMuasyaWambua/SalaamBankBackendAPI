package services

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"

	"gorm.io/gorm"
)

// One sukuk order's pricing, worked out in full: the clean/dirty split, the
// accrued profit it carries into settlement, and the coupon profile going
// forward. The capture form only takes down the terms the desk was quoted —
// the paper, the price, the coupon and the dates; everything here is derived
// from those, the same way a trader's own pricing sheet would be, so the
// investment universe can show a sukuk's own detail rather than just the
// ticket it was booked on.

// sukukCouponsPerYear is how many coupons a frequency pays, for splitting the
// annual coupon into one period's worth. A frequency the form does not name
// is treated as semi-annual, the market's usual default.
var sukukCouponsPerYear = map[string]int{"Semi-annual": 2, "Annual": 1, "Quarterly": 4}

// round3 is round2's counterpart for a sukuk's own price: bond-market
// convention quotes it to three decimals (a tenth of a basis point), not
// the two cents of a currency amount — round2 here would silently drop the
// third digit of an entered price like 104.276.
func round3(value float64) float64 {
	return math.Round(value*1000) / 1000
}

// sukukCouponSchedule is the coupon calendar either side of the trade:
// the coupon date on or before it, and every coupon date after it through
// maturity, in order. Dates are generated backwards from maturity — each
// one measured from maturity rather than chained off the one before — so a
// date clamped to a short month never drags the rest of the schedule with
// it. A trade falling exactly on a coupon date takes that date as its last,
// which leaves nothing accrued.
func sukukCouponSchedule(maturity, trade string, ppy int) (string, []string) {
	if maturity == "" || trade == "" || ppy <= 0 {
		return "", nil
	}
	if _, err := time.Parse(dateLayout, maturity); err != nil {
		return "", nil
	}
	if _, err := time.Parse(dateLayout, trade); err != nil {
		return "", nil
	}
	step := 12 / ppy
	if step <= 0 {
		return "", nil
	}

	var after []string // newest first while collecting
	last := ""
	// Bounded: no sukuk runs for the centuries this many periods would be.
	for k := 0; k < 2000; k++ {
		current := maturity
		if k > 0 {
			current = sukukAddMonths(maturity, -step*k)
			if current == "" {
				break
			}
		}
		if current <= trade {
			last = current
			break
		}
		after = append(after, current)
	}

	for i, j := 0, len(after)-1; i < j; i, j = i+1, j-1 {
		after[i], after[j] = after[j], after[i]
	}
	return last, after
}

// sukukActualDays is the plain count of calendar days between two dates.
func sukukActualDays(from, to string) int {
	a, errA := time.Parse(dateLayout, from)
	b, errB := time.Parse(dateLayout, to)
	if errA != nil || errB != nil {
		return 0
	}
	return int(b.Sub(a).Hours() / 24)
}

// sukukYieldToMaturity solves for the nominal annual yield, compounded at
// the coupon frequency, that discounts every remaining coupon and the
// principal back to the dirty amount actually paid:
//
//	dirty = Σ CFk / (1 + y/n)^(w + k)
//
// where w is the fraction of the current coupon period still to run. Solved
// by bisection rather than a formula: price falls monotonically as yield
// rises, so bracketing converges without needing a derivative, and a
// bracket that does not hold reports nothing rather than a wrong number.
func sukukYieldToMaturity(face, dirty, coupon float64, ppy int, trade, lastCoupon, nextCoupon string, remaining []string) float64 {
	periods := len(remaining)
	if periods == 0 || face <= 0 || dirty <= 0 || ppy <= 0 {
		return 0
	}
	if trade == "" || lastCoupon == "" || nextCoupon == "" {
		return 0
	}
	periodDays := sukukActualDays(lastCoupon, nextCoupon)
	if periodDays <= 0 {
		return 0
	}
	stub := float64(sukukActualDays(trade, nextCoupon)) / float64(periodDays)

	priceAt := func(yield float64) float64 {
		periodRate := yield / float64(ppy)
		total := 0.0
		for k := 0; k < periods; k++ {
			flow := coupon
			if k == periods-1 {
				flow += face
			}
			total += flow / math.Pow(1+periodRate, stub+float64(k))
		}
		return total
	}

	low, high := -0.9, 1.0
	if priceAt(low) < dirty || priceAt(high) > dirty {
		return 0
	}
	for i := 0; i < 200; i++ {
		mid := (low + high) / 2
		if priceAt(mid) > dirty {
			low = mid // priced too high, so the yield is higher than this
		} else {
			high = mid
		}
	}
	return (low + high) / 2 * 100
}

// SukukBreakdown is the pricing sheet behind one sukuk order: what was
// entered, and what follows from it.
type SukukBreakdown struct {
	PricingBasis   string `json:"pricing_basis"`
	DayCountBasis  string `json:"day_count_basis"`
	LastCouponDate string `json:"last_coupon_date,omitempty"`
	TradeDate      string `json:"trade_date,omitempty"`
	NextCouponDate string `json:"next_coupon_date,omitempty"`

	// Accrued profit and the dirty (settlement) amount it carries into.
	DaysAccrued       int     `json:"days_accrued"`
	AccruedProfit     float64 `json:"accrued_profit"`
	AccruedIsOverride bool    `json:"accrued_is_override"`
	CleanPricePct     float64 `json:"clean_price_pct"`
	CleanValue        float64 `json:"clean_value"`
	DirtyPricePct     float64 `json:"dirty_price_pct"`
	DirtyAmount       float64 `json:"dirty_amount"`

	// What the paper cost against its own nominal, and what it yields:
	// the current yield on the clean value, and the yield to maturity that
	// discounts every remaining coupon and the principal back to the dirty
	// amount actually paid.
	PremiumDiscount    float64 `json:"premium_discount"`
	CurrentYieldPct    float64 `json:"current_yield_pct"`
	YieldToMaturityPct float64 `json:"yield_to_maturity_pct"`

	// Profit going forward, from the next coupon the holding earns.
	FullCouponReceivable float64 `json:"full_coupon_receivable"`
	AccruedRecovery      float64 `json:"accrued_recovery"`
	OwnProfitFirstPeriod float64 `json:"own_profit_first_period"`
	SteadyStateMonthly   float64 `json:"steady_state_monthly"`
	AnnualCouponIncome   float64 `json:"annual_coupon_income"`

	// Things worth the desk's attention — dates that do not line up, or an
	// accrual that has run past what the coupon actually pays. Never
	// refuses the order; a trade already booked cannot be un-booked for
	// having been priced oddly.
	Warnings []string `json:"warnings,omitempty"`
}

// SukukOrderDetail is one sukuk order, its identity and who holds it,
// alongside the pricing breakdown.
type SukukOrderDetail struct {
	OrderID         string  `json:"order_id"`
	OrderNumber     string  `json:"order_number"`
	ISIN            string  `json:"isin"`
	Issuer          string  `json:"issuer"`
	Side            string  `json:"side"`
	Status          string  `json:"status"`
	Currency        string  `json:"currency"`
	FaceValue       float64 `json:"face_value"`
	CouponRatePct   float64 `json:"coupon_rate_pct"`
	CouponFrequency string  `json:"coupon_frequency"`
	PortfolioID     string  `json:"portfolio_id"`
	PortfolioName   string  `json:"portfolio_name"`
	ClientID        string  `json:"client_id"`
	ClientName      string  `json:"client_name"`
	CustodianID     string  `json:"custodian_id"`
	Custodian       string  `json:"custodian"`
	MaturityDate    *string `json:"maturity_date"`

	Breakdown SukukBreakdown `json:"breakdown"`
}

// GetSukukOrderDetail is the detail page behind one row of the sukuk class
// in the investment universe.
func GetSukukOrderDetail(orderID string) (*SukukOrderDetail, error) {
	order, err := getOrder(orderID)
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(strings.TrimSpace(order.AssetClass), "sukuk") {
		return nil, BadRequest("This order is not a sukuk")
	}

	var portfolio models.Portfolio
	if err := DB.Where("id = ?", order.PortfolioID).First(&portfolio).Error; err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
	}
	names, err := clientNameLookup()
	if err != nil {
		return nil, err
	}

	custodianID := ""
	if portfolio.CustodianID != nil {
		custodianID = *portfolio.CustodianID
	}
	custodian := portfolio.Custodian
	if strings.TrimSpace(custodian) == "" {
		custodian = "Unassigned"
	}

	return &SukukOrderDetail{
		OrderID:         order.ID,
		OrderNumber:     order.OrderNumber,
		ISIN:            order.InstrumentID,
		Issuer:          order.Details["issuer"],
		Side:            order.Side,
		Status:          order.Status,
		Currency:        order.Currency,
		FaceValue:       order.Amount,
		CouponRatePct:   order.PriceRate,
		CouponFrequency: order.Details["coupon_frequency"],
		PortfolioID:     portfolio.ID,
		PortfolioName:   portfolio.Name,
		ClientID:        portfolio.ClientID,
		ClientName:      names[portfolio.ClientID],
		CustodianID:     custodianID,
		Custodian:       custodian,
		MaturityDate:    order.MaturityDate,
		Breakdown:       computeSukukBreakdown(*order),
	}, nil
}

// computeSukukBreakdown is the pricing sheet: clean value and dirty
// (settlement) amount on whichever basis the paper was quoted, the accrued
// profit that bridges them, and the coupon the holding earns from here.
//
// Clean-quoted paper: clean value = face × price ÷ 100; dirty = clean +
// accrued. Dirty-quoted paper: dirty = face × price ÷ 100; clean = dirty −
// accrued. Either way the other figure is derived, never asked for twice.
func computeSukukBreakdown(order models.Order) SukukBreakdown {
	details := order.Details
	face := order.Amount
	rate := order.PriceRate
	price := detailFloat(details, "price_pct_nominal")
	override := detailFloat(details, "accrued_profit_override")

	pricingBasis := details["pricing_basis"]
	if pricingBasis != "Dirty Price" {
		pricingBasis = "Clean Price"
	}
	dayCountBasis := details["day_count_basis"]
	if dayCountBasis == "" {
		dayCountBasis = "Actual/360"
	}
	ppy := sukukCouponsPerYear[details["coupon_frequency"]]
	if ppy == 0 {
		ppy = 2
	}
	yearBasis := 360.0
	if dayCountBasis == "Actual/365" {
		yearBasis = 365
	}

	trade := ""
	if order.PlacementDate != nil {
		trade = normaliseDate(*order.PlacementDate)
	}
	maturity := ""
	if order.MaturityDate != nil {
		maturity = normaliseDate(*order.MaturityDate)
	}

	// Coupon dates are generated backwards from maturity, never rolled
	// forward from the last one: measured from maturity the day of the
	// month cannot drift, where a date clamped to a short month once (a
	// 31st landing on the 30th) would carry that shift through every
	// period after it. An entered last coupon date overrides the schedule,
	// for paper whose own history does not line up with its maturity.
	lastCoupon, remaining := sukukCouponSchedule(maturity, trade, ppy)
	nextCoupon := ""
	if len(remaining) > 0 {
		nextCoupon = remaining[0]
	}
	if stated := strings.TrimSpace(details["last_coupon_date"]); stated != "" {
		lastCoupon = stated
		nextCoupon = sukukAddMonths(stated, 12/ppy)
	}

	days := 0
	if lastCoupon != "" && trade != "" {
		days = sukukDaysBetween(lastCoupon, trade, dayCountBasis)
	}

	isOverride := override > 0
	var accrued float64
	if isOverride {
		accrued = round2(override)
	} else {
		accrued = round2(face * rate / 100 * float64(days) / yearBasis)
	}

	var cleanValue, dirty float64
	if pricingBasis == "Dirty Price" {
		dirty = round2(face * price / 100)
		cleanValue = round2(dirty - accrued)
	} else {
		cleanValue = round2(face * price / 100)
		dirty = round2(cleanValue + accrued)
	}
	var cleanPricePct, dirtyPricePct float64
	if face != 0 {
		cleanPricePct = cleanValue / face * 100
		dirtyPricePct = dirty / face * 100
	}

	// The coupon is the fixed rate over the frequency, whatever the
	// day-count basis says: that basis governs accrual between dates, not
	// what the paper actually pays each period.
	coupon := round2(face * rate / 100 / float64(ppy))
	ownProfit := round2(coupon - accrued)
	monthly := round2(face * rate / 100 / 12)
	annual := round2(face * rate / 100)
	premiumDiscount := round2(cleanValue - face)

	currentYield := 0.0
	if cleanValue != 0 {
		currentYield = round4(annual / cleanValue * 100)
	}
	yieldToMaturity := round4(sukukYieldToMaturity(
		face, dirty, coupon, ppy, trade, lastCoupon, nextCoupon, remaining))

	var warnings []string
	if lastCoupon != "" && trade != "" && trade < lastCoupon {
		warnings = append(warnings, "Trade date is before the last coupon date.")
	}
	if nextCoupon != "" && trade != "" && trade > nextCoupon {
		warnings = append(warnings, fmt.Sprintf(
			"Trade date is after the next coupon date (%s) — update the last coupon date.", nextCoupon))
	}
	if ownProfit < 0 {
		warnings = append(warnings, "Accrued profit is larger than the full coupon — check the dates / override.")
	}
	if pricingBasis == "Dirty Price" && cleanValue < 0 {
		warnings = append(warnings, "Dirty price is lower than accrued profit — check the price.")
	}

	return SukukBreakdown{
		PricingBasis:         pricingBasis,
		DayCountBasis:        dayCountBasis,
		LastCouponDate:       lastCoupon,
		TradeDate:            trade,
		NextCouponDate:       nextCoupon,
		DaysAccrued:          days,
		AccruedProfit:        accrued,
		AccruedIsOverride:    isOverride,
		CleanPricePct:        round3(cleanPricePct),
		CleanValue:           cleanValue,
		DirtyPricePct:        round3(dirtyPricePct),
		DirtyAmount:          dirty,
		PremiumDiscount:      premiumDiscount,
		CurrentYieldPct:      currentYield,
		YieldToMaturityPct:   yieldToMaturity,
		FullCouponReceivable: coupon,
		AccruedRecovery:      accrued,
		OwnProfitFirstPeriod: ownProfit,
		SteadyStateMonthly:   monthly,
		AnnualCouponIncome:   annual,
		Warnings:             warnings,
	}
}

// detailFloat reads one of an order's free-form detail fields as a number,
// blank or unparseable reading as zero rather than refusing the whole
// breakdown over one bad field.
func detailFloat(details models.OrderDetails, key string) float64 {
	value, err := strconv.ParseFloat(strings.TrimSpace(details[key]), 64)
	if err != nil {
		return 0
	}
	return value
}

// sukukDaysBetween is the days accrued between a last coupon and the trade
// date, on the day-count basis the paper was quoted under: 30/360 treats
// every month as 30 days (a bond-market convention), Actual/360 and
// Actual/365 both count real calendar days — the "360" or "365" in either
// name is only the year-length the rate is annualised over, applied where
// accrued profit is worked out, not here.
func sukukDaysBetween(lastCoupon, trade, basis string) int {
	a, errA := time.Parse(dateLayout, lastCoupon)
	b, errB := time.Parse(dateLayout, trade)
	if errA != nil || errB != nil {
		return 0
	}
	if basis == "30/360" {
		d1 := min(a.Day(), 30)
		d2 := b.Day()
		if d2 == 31 && d1 >= 30 {
			d2 = 30
		}
		years := b.Year() - a.Year()
		months := int(b.Month()) - int(a.Month())
		return years*360 + months*30 + (d2 - d1)
	}
	return sukukActualDays(lastCoupon, trade)
}

// sukukAddMonths is the next coupon date: the last one, rolled forward by
// however many months a period of this frequency spans, with the day of
// month clamped where the target month is shorter — the same roll a bank's
// own coupon calendar uses.
func sukukAddMonths(date string, months int) string {
	d, err := time.Parse(dateLayout, date)
	if err != nil {
		return ""
	}
	target := time.Date(d.Year(), d.Month()+time.Month(months), 1, 0, 0, 0, 0, time.UTC)
	daysInMonth := time.Date(target.Year(), target.Month()+1, 0, 0, 0, 0, 0, time.UTC).Day()
	day := min(d.Day(), daysInMonth)
	return time.Date(target.Year(), target.Month(), day, 0, 0, 0, 0, time.UTC).Format(dateLayout)
}

// attachSukukCounterpartPrice is the one deliberate exception to
// normaliseOrderDetails keeping a record to exactly what its class's
// capture spec asks for: a sukuk order also carries the price under
// whichever basis was NOT entered, computed the same way the pricing sheet
// is, so a report reads both the clean and the dirty price straight off
// the record instead of re-deriving one from the other every time. It is
// never asked for on the form — this is the only place that sets it — and
// it is set only when the order actually has what the derivation needs.
func attachSukukCounterpartPrice(order *models.Order) {
	if !strings.EqualFold(strings.TrimSpace(order.AssetClass), "sukuk") {
		return
	}
	pct, ok := sukukCounterpartPricePct(*order)
	if !ok {
		return
	}
	if order.Details == nil {
		order.Details = models.OrderDetails{}
	}
	order.Details["counterpart_price_pct"] = fmt.Sprintf("%.3f", pct)
}

// sukukCounterpartPricePct is the price under whichever basis was not
// entered — the same figure computeSukukBreakdown derives for display,
// pulled out here so it can be stored. False wherever the order does not
// yet carry what the derivation needs: a face value, a coupon rate, a
// price, and both the last coupon and trade dates.
func sukukCounterpartPricePct(order models.Order) (float64, bool) {
	if !sukukPricingComplete(order) {
		return 0, false
	}
	breakdown := computeSukukBreakdown(order)
	if breakdown.PricingBasis == "Dirty Price" {
		return breakdown.CleanPricePct, true
	}
	return breakdown.DirtyPricePct, true
}

// sukukPricingComplete reports whether an order carries everything the
// clean/dirty bridge needs: a face value, a coupon rate, a price, and both
// the last coupon and trade dates. Shared by sukukCounterpartPricePct and
// orderSettlementAmount so both agree on when a ticket is priceable.
func sukukPricingComplete(order models.Order) bool {
	price := detailFloat(order.Details, "price_pct_nominal")
	trade := ""
	if order.PlacementDate != nil {
		trade = strings.TrimSpace(*order.PlacementDate)
	}
	// Either end of the coupon calendar will do: a maturity date the
	// schedule runs backwards from, or a last coupon date stated outright.
	dated := strings.TrimSpace(order.Details["last_coupon_date"]) != ""
	if !dated && order.MaturityDate != nil {
		dated = strings.TrimSpace(*order.MaturityDate) != ""
	}
	return order.Amount > 0 && order.PriceRate > 0 && price > 0 && trade != "" && dated
}

// orderSettlementAmount is the cash amount an order actually moves, in its
// own currency — Amount for every class except sukuk. A sukuk's face value
// is not what was paid for it: the dirty (settlement) amount — the clean
// value plus whatever accrued profit changed hands — is, and the two can
// differ meaningfully for paper bought other than at par or mid-coupon.
// Falls back to the face value wherever a sukuk's own settlement amount
// cannot yet be derived (an incomplete ticket missing a date or a price),
// rather than dropping it from every AUM and allocation figure that reads
// this.
func orderSettlementAmount(order models.Order) float64 {
	if !strings.EqualFold(strings.TrimSpace(order.AssetClass), "sukuk") || !sukukPricingComplete(order) {
		return order.Amount
	}
	return computeSukukBreakdown(order).DirtyAmount
}
