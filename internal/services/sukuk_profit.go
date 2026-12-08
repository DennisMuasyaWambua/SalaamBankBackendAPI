package services

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"

	"gorm.io/gorm"
)

// Recognising a sukuk's coupon income, and collecting it into cash.
//
// A fixed deposit's profit is struck day by day on whatever rate applied
// across however many windows a term ran — see fixed_deposit_profit.go.
// A sukuk's coupon needs none of that: computeSukukBreakdown already
// states the formula (FullCouponReceivable, in sukuk_order_detail.go) —
// face × rate ÷ the payments a year, a fixed amount every period,
// whatever the day-count basis says about accrual between dates. This
// file walks that same formula across every coupon date a holding has
// already earned, in the same accrue-then-collect shape every other asset
// class's profit runs on (see profit_accrual.go): accrueScheduledProfit
// raises the income, the tax and the fees carved off it and the firm's own
// share, exactly as it does for a deposit or a financing facility —
// nothing here is asset-class-specific except how the coupon amount
// itself is worked out.

// SukukCouponSchedule is one sukuk's coupon calendar as a profit schedule,
// in the shape every other asset class's own schedule takes.
type SukukCouponSchedule struct {
	OrderID         string  `json:"order_id"`
	InstrumentID    string  `json:"instrument_id"`
	Issuer          string  `json:"issuer"`
	Counterparty    string  `json:"counterparty"`
	PortfolioID     string  `json:"portfolio_id"`
	PortfolioName   string  `json:"portfolio_name"`
	ClientID        string  `json:"client_id"`
	ClientName      string  `json:"client_name"`
	Custodian       string  `json:"custodian"`
	Currency        string  `json:"currency"`
	FaceValue       float64 `json:"face_value"`
	CouponRatePct   float64 `json:"coupon_rate_pct"`
	CouponFrequency string  `json:"coupon_frequency"`
	PlacementDate   string  `json:"placement_date"`
	MaturityDate    string  `json:"maturity_date"`
	Status          string  `json:"status"`
	AsOf            string  `json:"as_of"`

	Terms   ProfitScheduleTerms   `json:"terms"`
	Coupons []ProfitScheduleMonth `json:"coupons"`
	// The whole remaining term, and the part of it already paid.
	Total        ProfitScheduleFigures `json:"total"`
	EarnedToDate ProfitScheduleFigures `json:"earned_to_date"`
	// How much of this sukuk's coupon income has actually been collected
	// into cash, cumulatively — the same column and the same meaning a
	// fixed deposit's own ProfitReceivedToDate carries. See
	// CollectSukukCoupon, the one place that advances it for this class.
	ProfitReceivedToDate float64 `json:"profit_received_to_date"`
	// How far the coupons have been accrued; at or ahead of ProfitReceivedToDate.
	ProfitAccruedToDate float64 `json:"profit_accrued_to_date"`
}

// SukukCouponScheduleFor is one sukuk's coupon calendar, read as of a date.
func SukukCouponScheduleFor(orderID, asOf string) (*SukukCouponSchedule, error) {
	at, err := resolveAsOf(asOf)
	if err != nil {
		return nil, err
	}

	var rows []scheduleOrderRow
	if err := DB.Table("orders").Select(scheduleOrderSelect).
		Joins("JOIN portfolios ON portfolios.id = orders.portfolio_id").
		Where("orders.id = ?", orderID).Scan(&rows).Error; err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, NotFound("Sukuk not found")
	}
	row := rows[0]
	if !strings.EqualFold(row.AssetClass, "sukuk") {
		return nil, BadRequest("Only a sukuk earns a coupon schedule")
	}
	if row.Status == OrderRejected {
		return nil, BadRequest("This sukuk was rejected, so it never ran and earned nothing")
	}
	if row.PlacementDate == nil || row.MaturityDate == nil {
		return nil, BadRequest("This sukuk carries no placement or maturity date to schedule coupons from")
	}

	names, err := clientNameLookup()
	if err != nil {
		return nil, err
	}

	details := row.orderDetails()
	ppy := sukukCouponsPerYear[details["coupon_frequency"]]
	if ppy == 0 {
		ppy = 2
	}
	placement := normaliseDate(*row.PlacementDate)
	maturity := normaliseDate(*row.MaturityDate)
	terms := defaultProfitScheduleTerms(row.Currency, row.Custodian)
	// The asset class's own approved default as of the month this holding
	// was placed — frozen there, so a default approved afterwards never
	// reaches back into paper already held. A holding's own override, flat
	// or dated, stands over that; see detailClientSharePct and
	// detailShareChanges, the same two-layer pattern a fixed deposit reads
	// its split by.
	if configured := configuredClientSharePctFor("Sukuk", &placement); configured != nil {
		terms.ClientSharePct = *configured
	}
	if raw := strings.TrimSpace(details[detailClientSharePct]); raw != "" {
		if value, err := strconv.ParseFloat(strings.TrimSuffix(raw, "%"), 64); err == nil && value >= 0 && value <= 100 {
			terms.ClientSharePct = value
			terms.Overridden = true
		}
	}
	terms.ShareChanges = parseShareChanges(details[detailShareChanges])
	if len(terms.ShareChanges) > 0 {
		terms.Overridden = true
	}

	coupons := sukukCouponMonths(row, placement, maturity, ppy, terms, at)
	total, earned := summariseMonths(coupons, 1)
	coupons = markPushedMonths(coupons, row.ProfitReceivedToDate)
	coupons = markAccruedMonths(coupons, effectiveAccrued(row.ProfitAccruedToDate, row.ProfitReceivedToDate))

	return &SukukCouponSchedule{
		OrderID: row.OrderID, InstrumentID: row.InstrumentID, Issuer: details["issuer"],
		Counterparty: row.Counterparty, PortfolioID: row.PortfolioID, PortfolioName: row.PortfolioName,
		ClientID: row.ClientID, ClientName: names[row.ClientID], Custodian: row.Custodian,
		Currency: row.Currency, FaceValue: row.Amount, CouponRatePct: row.PriceRate,
		CouponFrequency: details["coupon_frequency"], PlacementDate: placement, MaturityDate: maturity,
		Status: row.Status, AsOf: at.Format(dateLayout),
		Terms: terms, Coupons: coupons, Total: total, EarnedToDate: earned,
		ProfitReceivedToDate: row.ProfitReceivedToDate,
		ProfitAccruedToDate:  effectiveAccrued(row.ProfitAccruedToDate, row.ProfitReceivedToDate),
	}, nil
}

// sukukCouponMonths is one coupon per row, from the holding's own placement
// date to maturity — sukukCouponSchedule, called with the placement date as
// the "trade", already states this exact list: every coupon date still to
// come once the holding started owning the paper. The split read into each
// row is the one configured for the asset class as of the sukuk's own
// placement month (see configuredClientSharePctFor), read once for the
// whole term — the same convention a fixed deposit's own schedule holds to,
// so a class-wide default that changes later never reaches back into paper
// already held.
func sukukCouponMonths(row scheduleOrderRow, placement, maturity string, ppy int,
	terms ProfitScheduleTerms, asOf time.Time) []ProfitScheduleMonth {

	_, dates := sukukCouponSchedule(maturity, placement, ppy)
	if len(dates) == 0 {
		return nil
	}

	principal := row.Amount
	rate := row.PriceRate
	coupon := round2(principal * rate / 100 / float64(ppy))
	periodMonths := 12 / ppy
	onProfit := terms.CustodyFeeBasis == CustodyFeeBasisProfit

	months := make([]ProfitScheduleMonth, 0, len(dates))
	start := placement
	runningGross, runningDays := 0.0, 0
	for _, end := range dates {
		endDate, err := time.Parse(dateLayout, end)
		if err != nil {
			continue
		}

		gross := coupon
		wht := round2(gross * terms.WithholdingTaxPct / 100)
		finalWHT := round2(gross * terms.FinalWithholdingTaxPct / 100)
		var fee float64
		if onProfit {
			fee = round2(gross * terms.CustodyFeePct / 100)
		} else {
			fee = round2(principal * (terms.CustodyFeePct / 100) * float64(periodMonths) / 12)
		}
		expenses := round2(wht + finalWHT + fee)
		net := round2(gross - expenses)
		// The split in force for the coupon falling due this period: the
		// holding's own base (class default or its own flat override),
		// moved on by any dated change effective this coupon's month or
		// earlier. Coupons already fallen due keep the split they fell due
		// on — nothing paid is restated by a change recorded afterwards.
		sharePct := fixedDepositShareAt(terms.ClientSharePct, terms.ShareChanges, endDate.Format("2006-01"))
		clientShare := round2(net * sharePct / 100)
		receivable := round2(gross - wht)

		days := sukukActualDays(start, end)
		runningGross = round2(runningGross + gross)
		runningDays += days

		months = append(months, ProfitScheduleMonth{
			Period: endDate.Format("2006-01"),
			Label:  fmt.Sprintf("%s %d", monthNames[int(endDate.Month())-1], endDate.Year()),
			Start:  start,
			End:    end,
			ProfitScheduleFigures: ProfitScheduleFigures{
				Days: days, GrossProfit: gross, WithholdingTax: wht, FinalWithholdingTax: finalWHT,
				CustodyFee: fee, AmountReceivable: receivable, TotalExpenses: expenses,
				NetDistributable: net, ClientShare: clientShare, FirmShare: round2(net - clientShare),
			},
			CumulativeGross: runningGross,
			CumulativeDays:  runningDays,
			Elapsed:         !endDate.After(asOf),
		})
		start = end
	}
	return months
}

/* ---- Renegotiating a holding's own client/bank split ---- */

// requireSukuk loads an order and checks it is a sukuk — the one class a
// coupon split renegotiation applies to.
func requireSukuk(orderID string) (*models.Order, error) {
	order, err := getOrder(orderID)
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(order.AssetClass, "sukuk") {
		return nil, BadRequest("Only a sukuk holding carries a coupon split to renegotiate this way")
	}
	return order, nil
}

// CorrectSukukRate fixes the coupon rate a sukuk holding was raised at in
// the first place — not a renegotiation from some coupon onward, but the
// figure being wrong from day one. Shares CorrectFixedDepositRate's own
// correct-then-accrue mechanics; see correctPlacementRateAndAccrue.
func CorrectSukukRate(actor *models.User, orderID string, newRatePct float64, reason string) (*models.Order, error) {
	order, err := requireSukuk(orderID)
	if err != nil {
		return nil, err
	}
	return correctPlacementRateAndAccrue(actor, order, newRatePct, reason, "Corrected sukuk coupon rate (data-entry fix)")
}

// AddSukukShareChange renegotiates a sukuk holding's own client/bank split
// from the month named onward — the same dated-change pattern a fixed
// deposit's own split and a facility's profit split use. Coupons already
// fallen due keep the split they fell due on; nothing already paid is
// restated.
func AddSukukShareChange(actor *models.User, orderID, effectiveFrom string, clientSharePct float64) (*models.Order, error) {
	order, err := requireSukuk(orderID)
	if err != nil {
		return nil, err
	}
	if clientSharePct < 0 || clientSharePct > 100 {
		return nil, BadRequest("The client's share must be between 0 and 100 per cent")
	}
	if order.Status != OrderApproved {
		return nil, Conflict("This holding is not open, so its split no longer decides anything")
	}

	month, err := resolveShareChangeMonth(effectiveFrom)
	if err != nil {
		return nil, err
	}

	existing := parseShareChanges(order.Details[detailShareChanges])
	changes := make([]PrivateFinancingShareChange, 0, len(existing)+1)
	for _, change := range existing {
		if change.EffectiveFrom != month {
			changes = append(changes, change)
		}
	}
	changes = append(changes, PrivateFinancingShareChange{
		EffectiveFrom:  month,
		ClientSharePct: round2(clientSharePct),
		FirmSharePct:   round2(100 - clientSharePct),
	})
	sort.SliceStable(changes, func(i, j int) bool {
		return changes[i].EffectiveFrom < changes[j].EffectiveFrom
	})

	details := order.Details
	if details == nil {
		details = models.OrderDetails{}
	}
	details[detailShareChanges] = encodeShareChanges(changes)

	if err := DB.Model(&models.Order{}).Where("id = ?", order.ID).
		Update("details", details).Error; err != nil {
		return nil, err
	}
	order.Details = details

	base := DefaultClientSharePct
	if configured := configuredClientSharePctFor(order.AssetClass, order.PlacementDate); configured != nil {
		base = *configured
	}
	if raw := strings.TrimSpace(order.Details[detailClientSharePct]); raw != "" {
		if value, err := strconv.ParseFloat(strings.TrimSuffix(raw, "%"), 64); err == nil && value >= 0 && value <= 100 {
			base = value
		}
	}
	previous := fixedDepositShareAt(base, existing, month)

	RecordOrderAudit(actor, "Renegotiated sukuk coupon split", order.ID, placementLabel(*order),
		fmt.Sprintf("client share %.2f%% → %.2f%%, effective %s; coupons falling due before then keep their original split",
			previous, round2(clientSharePct), month))
	return order, nil
}

// RemoveSukukShareChange drops one dated split change, reverting that month
// onward to whatever split was in force immediately before it.
func RemoveSukukShareChange(actor *models.User, orderID, month string) (*models.Order, error) {
	order, err := requireSukuk(orderID)
	if err != nil {
		return nil, err
	}

	existing := parseShareChanges(order.Details[detailShareChanges])
	changes := make([]PrivateFinancingShareChange, 0, len(existing))
	removed := false
	for _, change := range existing {
		if change.EffectiveFrom == month {
			removed = true
			continue
		}
		changes = append(changes, change)
	}
	if !removed {
		return nil, NotFound("No split change is on file for that month")
	}

	details := order.Details
	if details == nil {
		details = models.OrderDetails{}
	}
	details[detailShareChanges] = encodeShareChanges(changes)

	if err := DB.Model(&models.Order{}).Where("id = ?", order.ID).
		Update("details", details).Error; err != nil {
		return nil, err
	}
	order.Details = details

	RecordOrderAudit(actor, "Removed a sukuk split change", order.ID, placementLabel(*order),
		fmt.Sprintf("the %s change; that month onward now reverts to the split in force before it", month))
	return order, nil
}

/* ---- Collecting a coupon into cash ---- */

// SukukCouponPushResult is what one collection actually moved.
type SukukCouponPushResult struct {
	OrderID   string  `json:"order_id"`
	Collected float64 `json:"collected"`
}

// pushSukukCoupon is pushFixedDepositProfit's exact shape, applied to a
// coupon calendar instead of a day-prorated monthly one. The receivable the
// cash meets on can never be cleared without having been raised: strict
// refuses a coupon that has not been accrued, otherwise it is accrued here.
func pushSukukCoupon(tx *gorm.DB, actor *models.User, order models.Order, clientID string, asOf time.Time, strict bool,
	narrate func(period string) string,
	selectMonths func(months []ProfitScheduleMonth, pushedToDate float64) profitSelection) (float64, error) {

	schedule, err := SukukCouponScheduleFor(order.ID, asOf.Format(dateLayout))
	if err != nil {
		return 0, err
	}
	selection := selectMonths(schedule.Coupons, order.ProfitReceivedToDate)
	delta := round2(selection.Amount)
	if delta <= 0 {
		return 0, nil
	}

	narration := narrate(selection.Period)
	if err := receiptAccrual(tx, actor.ID, order, clientID, selection.Months, asOf, strict); err != nil {
		return 0, err
	}
	if _, err := settleCustodyFeesForMonths(tx, actor, order, clientID, selection.Months); err != nil {
		return 0, err
	}
	if err := recordProfitReceivedJournal(tx, actor.ID, order.PortfolioID, clientID, order.ID,
		asOf.Format(dateLayout), delta, order.Currency, narration); err != nil {
		return 0, err
	}
	if err := creditPortfolioCash(tx, actor, order.PortfolioID, delta, order.Currency, narration); err != nil {
		return 0, err
	}
	if err := tx.Model(&models.Order{}).Where("id = ?", order.ID).
		Update("profit_received_to_date", gorm.Expr("profit_received_to_date + ?", delta)).Error; err != nil {
		return 0, err
	}
	return delta, nil
}

// CollectSukukCoupon collects exactly the next coupon that has elapsed
// unpushed — the desk's own button, the same shape PushFixedDepositProfit
// offers a deposit. Reserved to the same authority as raising the sukuk in
// the first place, since it moves real money the same way.
//
// collectedOn is the day the cash actually landed, which the caller states —
// see PushFixedDepositProfit's own receivedOn. Blank is today; a future date
// is refused.
func CollectSukukCoupon(actor *models.User, orderID, collectedOn string) (*SukukCouponPushResult, error) {
	order, err := getOrder(orderID)
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(order.AssetClass, "sukuk") {
		return nil, BadRequest("Only a sukuk earns a coupon to collect")
	}
	if order.Status != OrderApproved {
		return nil, Conflict("This sukuk is not open, so there is nothing to collect")
	}

	at, err := resolveAsOf(collectedOn)
	if err != nil {
		return nil, BadRequest("The collection date must be a date formatted YYYY-MM-DD")
	}
	if err := refuseFutureDate(at); err != nil {
		return nil, err
	}

	var portfolio models.Portfolio
	if err := DB.Select("client_id").Where("id = ?", order.PortfolioID).First(&portfolio).Error; err != nil {
		return nil, err
	}

	var collected float64
	if err := DB.Transaction(func(tx *gorm.DB) error {
		var err error
		collected, err = pushSukukCoupon(tx, actor, *order, portfolio.ClientID, at, true,
			func(period string) string {
				return fmt.Sprintf("Coupon received on %s for %s", placementLabel(*order), period)
			},
			nextUnpushedMonth)
		return err
	}); err != nil {
		return nil, err
	}
	if collected <= 0 {
		return nil, Conflict("No coupon has elapsed unpushed yet")
	}

	RecordAudit(actor, AuditModuleOrders, "Collected sukuk coupon", placementLabel(*order),
		fmt.Sprintf("%.2f %s, dated %s", collected, order.Currency, at.Format(dateLayout)))
	return &SukukCouponPushResult{OrderID: order.ID, Collected: round2(collected)}, nil
}

// CollectAllSukukCoupons pushes everything a sukuk has left unpushed in one
// go — the same use a fixed deposit's postFixedDepositProfitReceived
// serves, for a holding closing out or catching up a backlog.
//
// collectedOn is the day the cash actually landed; see CollectSukukCoupon.
func CollectAllSukukCoupons(actor *models.User, orderID, collectedOn string) (*SukukCouponPushResult, error) {
	order, err := getOrder(orderID)
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(order.AssetClass, "sukuk") {
		return nil, BadRequest("Only a sukuk earns a coupon to collect")
	}
	if order.Status != OrderApproved {
		return nil, Conflict("This sukuk is not open, so there is nothing to collect")
	}

	at, err := resolveAsOf(collectedOn)
	if err != nil {
		return nil, BadRequest("The collection date must be a date formatted YYYY-MM-DD")
	}
	if err := refuseFutureDate(at); err != nil {
		return nil, err
	}

	var portfolio models.Portfolio
	if err := DB.Select("client_id").Where("id = ?", order.PortfolioID).First(&portfolio).Error; err != nil {
		return nil, err
	}

	var collected float64
	if err := DB.Transaction(func(tx *gorm.DB) error {
		var err error
		collected, err = pushSukukCoupon(tx, actor, *order, portfolio.ClientID, at, true,
			func(string) string {
				return fmt.Sprintf("Coupon received on %s", placementLabel(*order))
			},
			allUnpushedProfit)
		return err
	}); err != nil {
		return nil, err
	}

	if collected > 0 {
		RecordAudit(actor, AuditModuleOrders, "Collected sukuk coupons", placementLabel(*order),
			fmt.Sprintf("%.2f %s, dated %s", collected, order.Currency, at.Format(dateLayout)))
	}
	return &SukukCouponPushResult{OrderID: order.ID, Collected: round2(collected)}, nil
}
