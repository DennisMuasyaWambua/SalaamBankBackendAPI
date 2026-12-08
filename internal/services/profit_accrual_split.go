package services

import (
	"fmt"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"

	"gorm.io/gorm"
)

// Accruing profit and receiving it are two events, as they are in the books.
//
//	Accrue   (period end)   Dr Accrued Income … Cr income, taxes and fees
//	                        carved off, the client's share to their trust
//	                        funds. No cash moves.
//	Receive  (money lands)  Dr custody cash  Cr Accrued Income.
//
// Until now one push did both, so there was never a month that was earned but
// not yet in custody. An order now carries two running totals — what has been
// accrued and what has been received — and accrual always runs at or ahead of
// receipt. Receiving a month that has not been accrued accrues it first, so
// cash can never clear a receivable that was never raised.

// effectiveAccrued reads an order's accrual cursor. A position that predates
// the split has only a received total, and everything received was accrued.
func effectiveAccrued(accrued, received float64) float64 {
	if received > accrued {
		return received
	}
	return accrued
}

// markAccruedMonths sets Accrued on every month covered by the cursor, on the
// same cumulative walk markPushedMonths takes. Unlike Pushed it is not tied to
// Elapsed, so a month accrued early (a rolled-over leg, an early payoff)
// shows as accrued.
func markAccruedMonths(months []ProfitScheduleMonth, accruedToDate float64) []ProfitScheduleMonth {
	cumulative := 0.0
	for i := range months {
		cumulative = round2(cumulative + months[i].AmountReceivable)
		months[i].Accrued = accruedToDate > 0 && cumulative <= accruedToDate+pushTolerance
	}
	return months
}

// scheduleMonthsFor is a position's schedule as the shared accrual walks it,
// whatever its class: monthly periods for a deposit, coupons for a sukuk,
// repayments for a financing facility.
func scheduleMonthsFor(order models.Order, asOf string) ([]ProfitScheduleMonth, error) {
	switch {
	case isFixedDepositClass(order.AssetClass):
		schedule, err := FixedDepositProfitScheduleFor(order.ID, asOf)
		if err != nil {
			return nil, err
		}
		return schedule.Months, nil
	case strings.Contains(strings.ToLower(order.AssetClass), "sukuk"):
		schedule, err := SukukCouponScheduleFor(order.ID, asOf)
		if err != nil {
			return nil, err
		}
		return schedule.Coupons, nil
	case isPrivateFinancingClass(order.AssetClass):
		schedule, err := PrivateFinancingScheduleFor(order.ID, asOf)
		if err != nil {
			return nil, err
		}
		months := make([]ProfitScheduleMonth, 0, len(schedule.Repayments))
		for _, repayment := range schedule.Repayments {
			months = append(months, repayment.asScheduleMonth())
		}
		return months, nil
	}
	return nil, BadRequest("This asset class does not earn on a profit schedule")
}

func scheduleMonthKey(month ProfitScheduleMonth) string { return month.Period + "|" + month.End }

// pendingAccrual works out which of the selected months have not been accrued
// yet, and where the order's accrual cursor lands once they are.
func pendingAccrual(tx *gorm.DB, order models.Order, selected []ProfitScheduleMonth,
	asOf time.Time) (todo []ProfitScheduleMonth, newCursor float64, err error) {

	if len(selected) == 0 {
		return nil, 0, nil
	}
	all, err := scheduleMonthsFor(order, asOf.Format(dateLayout))
	if err != nil {
		return nil, 0, err
	}
	var cursor struct{ Accrued, Received float64 }
	if err := tx.Model(&models.Order{}).
		Select("profit_accrued_to_date AS accrued, profit_received_to_date AS received").
		Where("id = ?", order.ID).Scan(&cursor).Error; err != nil {
		return nil, 0, err
	}
	done := effectiveAccrued(cursor.Accrued, cursor.Received)

	want := make(map[string]bool, len(selected))
	for _, month := range selected {
		want[scheduleMonthKey(month)] = true
	}
	newCursor, cumulative := done, 0.0
	for _, month := range all {
		cumulative = round2(cumulative + month.AmountReceivable)
		key := scheduleMonthKey(month)
		if !want[key] {
			continue
		}
		delete(want, key)
		if cumulative <= done+pushTolerance {
			continue
		}
		todo = append(todo, month)
		if cumulative > newCursor {
			newCursor = cumulative
		}
	}
	// A selected month the schedule no longer lists is accrued as given rather
	// than dropped: better raised once than received against nothing.
	for _, month := range selected {
		if want[scheduleMonthKey(month)] {
			todo = append(todo, month)
		}
	}
	return todo, newCursor, nil
}

// accruePendingProfit accrues whichever of the selected months have not been
// accrued yet, and moves the order's accrual cursor to cover them. Months
// already accrued are skipped, so it is safe to call from a closing receipt
// (which must leave nothing stranded) after an accrue-only run has raised it.
func accruePendingProfit(tx *gorm.DB, actorID int64, order models.Order, clientID string,
	selected []ProfitScheduleMonth, asOf time.Time) error {

	todo, newCursor, err := pendingAccrual(tx, order, selected, asOf)
	if err != nil {
		return err
	}
	if len(todo) == 0 {
		return nil
	}
	if err := accrueScheduledProfit(tx, actorID, order, clientID, todo); err != nil {
		return err
	}
	return tx.Model(&models.Order{}).Where("id = ?", order.ID).
		Update("profit_accrued_to_date", gorm.Expr("GREATEST(profit_accrued_to_date, ?)", newCursor)).Error
}

// receiptAccrual is what a receipt does about the accrual behind it. A desk
// receipt (strict) must find the accrual already raised, as in the books:
// cash clears Accrued Income only once something raised it, and raising it is
// its own step with its own date. A closing receipt, or the monitor when it is
// set to receive automatically, accrues whatever is still missing so nothing
// is stranded or received against nothing.
func receiptAccrual(tx *gorm.DB, actorID int64, order models.Order, clientID string,
	selected []ProfitScheduleMonth, asOf time.Time, strict bool) error {

	if !strict {
		return accruePendingProfit(tx, actorID, order, clientID, selected, asOf)
	}
	todo, _, err := pendingAccrual(tx, order, selected, asOf)
	if err != nil {
		return err
	}
	if len(todo) == 0 {
		return nil
	}
	periods := make([]string, 0, len(todo))
	for _, month := range todo {
		periods = append(periods, month.Label)
	}
	return Conflict(fmt.Sprintf(
		"Accrue %s first — profit can only be received once it has been accrued", strings.Join(periods, ", ")))
}

// AccrueResult is an accrue-only run's outcome.
type AccrueResult struct {
	models.Order
	// What was newly accrued, as amount receivable in the order's currency —
	// zero when every elapsed month was already accrued.
	Accrued float64  `json:"accrued"`
	Periods []string `json:"periods"`
}

// AccrueProfit raises the income for every month that has ended and has not
// been accrued, without touching cash. through, if given, is the last period
// (e.g. "2026-04") to include; blank accrues everything that has ended.
func AccrueProfit(actor *models.User, orderID, through string) (*AccrueResult, error) {
	order, err := getOrder(orderID)
	if err != nil {
		return nil, err
	}
	if order.Status != OrderApproved {
		return nil, Conflict("This position is not open, so there is nothing to accrue")
	}
	var portfolio models.Portfolio
	if err := DB.Select("client_id").Where("id = ?", order.PortfolioID).First(&portfolio).Error; err != nil {
		return nil, err
	}

	now := time.Now()
	months, err := scheduleMonthsFor(*order, now.Format(dateLayout))
	if err != nil {
		return nil, err
	}
	owed := allUnpushedProfit(months, effectiveAccrued(order.ProfitAccruedToDate, order.ProfitReceivedToDate)).Months
	through = strings.TrimSpace(through)
	if through != "" {
		cut := -1
		for i, month := range owed {
			if month.Period == through {
				cut = i
			}
		}
		if cut < 0 {
			return nil, BadRequest(fmt.Sprintf("%s has not ended or is already accrued", through))
		}
		owed = owed[:cut+1]
	}

	result := &AccrueResult{Order: *order, Periods: []string{}}
	if len(owed) == 0 {
		return result, nil
	}
	if err := DB.Transaction(func(tx *gorm.DB) error {
		return accruePendingProfit(tx, actor.ID, *order, portfolio.ClientID, owed, now)
	}); err != nil {
		return nil, err
	}
	for _, month := range owed {
		result.Accrued = round2(result.Accrued + month.AmountReceivable)
		result.Periods = append(result.Periods, month.Period)
	}
	if err := DB.Where("id = ?", order.ID).First(&result.Order).Error; err != nil {
		return nil, err
	}
	RecordOrderAudit(actor, "Accrued profit", order.ID, placementLabel(*order),
		fmt.Sprintf("%.2f %s accrued for %s — no cash moved", result.Accrued, order.Currency,
			strings.Join(result.Periods, ", ")))
	return result, nil
}

// correctPlacementRateAndAccrue is the shared machinery behind every
// rate-bearing asset class's day-one correction — CorrectFixedDepositRate,
// CorrectSukukRate and CorrectPrivateFinancingRate. The rate moves for the
// whole term, not just going forward, and this never touches a ledger row
// already posted: it only updates the rate and immediately runs AccrueProfit,
// which recomputes the schedule at the corrected rate and accrues whatever
// that now owes beyond what was already accrued. No cash moves here — the
// portfolio's cash still only changes when the desk explicitly pushes or
// receives profit, exactly as it does for an ordinary month's accrual. This
// is what makes the balance sheet and P&L read right the moment the fix is
// saved, rather than waiting for the next scheduled push to catch up.
func correctPlacementRateAndAccrue(actor *models.User, order *models.Order, newRatePct float64,
	reason, auditLabel string) (*models.Order, error) {

	if order.Status != OrderApproved {
		return nil, Conflict("This placement is not open, so its rate no longer decides anything")
	}
	if newRatePct < 0 {
		return nil, BadRequest("The rate cannot be negative")
	}
	if strings.TrimSpace(reason) == "" {
		return nil, BadRequest("State why the original rate was wrong — recorded on the audit trail")
	}

	previous := round2(order.PriceRate)
	corrected := round2(newRatePct)
	alreadyReceived := order.ProfitReceivedToDate
	if err := DB.Model(&models.Order{}).Where("id = ?", order.ID).
		Update("price_rate", corrected).Error; err != nil {
		return nil, err
	}
	order.PriceRate = corrected

	accrued, err := AccrueProfit(actor, order.ID, "")
	if err != nil {
		return nil, err
	}

	RecordOrderAudit(actor, auditLabel, order.ID, placementLabel(*order),
		fmt.Sprintf("%.4f%% → %.4f%% for the whole term, not just going forward — %s. "+
			"%.2f %s accrued immediately to correct recognised income; %.2f %s already credited stands and cash "+
			"still catches up on the next push.",
			previous, corrected, strings.TrimSpace(reason), accrued.Accrued, order.Currency,
			alreadyReceived, order.Currency))
	return &accrued.Order, nil
}

// accrueOneMonthFixedDepositProfit accrues exactly the next unaccrued month of
// a deposit and moves no cash — the monitor's step when profit is left to be
// received when it lands. Returns the amount accrued, zero when nothing new
// has ended.
func accrueOneMonthFixedDepositProfit(tx *gorm.DB, actor *models.User, order models.Order, asOf time.Time) (float64, error) {
	schedule, err := FixedDepositProfitScheduleFor(order.ID, asOf.Format(dateLayout))
	if err != nil {
		return 0, err
	}
	var cursor struct{ Accrued, Received float64 }
	if err := tx.Model(&models.Order{}).
		Select("profit_accrued_to_date AS accrued, profit_received_to_date AS received").
		Where("id = ?", order.ID).Scan(&cursor).Error; err != nil {
		return 0, err
	}
	next := nextUnpushedMonth(schedule.Months, effectiveAccrued(cursor.Accrued, cursor.Received))
	if len(next.Months) == 0 {
		return 0, nil
	}
	if err := accruePendingProfit(tx, actor.ID, order, schedule.ClientID, next.Months, asOf); err != nil {
		return 0, err
	}
	return round2(next.Months[0].AmountReceivable), nil
}

// settleCustodyFeesForMonths takes each named month's custody fee out of
// custody cash — Dr Custody Fee Payable, Cr custody cash — dated the month it
// was charged for. The accrual raised the payable; this is the cash actually
// leaving to pay the custodian, which is its own decision — see
// SettleOutstandingCustodyFees, the only caller that still settles a fixed
// deposit's own custody fee this way.
//
// A month whose fee has already been settled is skipped, so asking twice, or
// naming a month more than once, never takes the same fee out twice. Returns
// what it actually settled, in the order's own currency — less than the
// months' own total wherever some of them were already clear.
func settleCustodyFeesForMonths(tx *gorm.DB, actor *models.User, order models.Order, clientID string,
	months []ProfitScheduleMonth) (float64, error) {

	currency := strings.ToUpper(strings.TrimSpace(order.Currency))
	if currency == "" {
		currency = baseCurrency
	}
	var settledTotal float64
	for _, month := range months {
		fee := round2(month.CustodyFee)
		date := strings.TrimSpace(month.End)
		if fee <= 0 || date == "" {
			continue
		}
		var settled int64
		if err := tx.Model(&models.Transaction{}).
			Where("order_id = ? AND txn_date = ? AND debit_account = ? AND narration LIKE ? AND status = ?",
				order.ID, date, AccCustodyFeePayable, "Custody fee taken from%", models.TxnPosted).
			Count(&settled).Error; err != nil {
			return settledTotal, err
		}
		if settled > 0 {
			continue
		}
		fxRate := 1.0
		if currency != baseCurrency {
			rate, err := holdingExchangeRate(currency, date)
			if err != nil {
				return settledTotal, err
			}
			fxRate = rate
		}
		if err := settleCustodyFeeFromCash(tx, actor.ID, order.PortfolioID, clientID, order.ID,
			date, currency, fxRate, fee); err != nil {
			return settledTotal, err
		}
		// The fee leaves custody cash, so it leaves the portfolio's cash too —
		// otherwise the placement book keeps cash the ledger no longer has and
		// the cash reconciliation breaks by exactly the fees taken.
		if err := reversePortfolioCashCredit(tx, actor, order.PortfolioID, fee, currency,
			"custody fee taken from custody cash for "+date); err != nil {
			return settledTotal, err
		}
		settledTotal = round2(settledTotal + fee)
	}
	return settledTotal, nil
}

// SettleOutstandingCustodyFees takes every fixed-deposit placement's own
// elapsed custody fee out of its custody cash, wherever the custodian has not
// already been paid for it — the manual half of what a profit receipt used to
// settle automatically (see pushFixedDepositProfit). Triggered from the
// Payables screen's own Settle action, not from receiving profit, so a
// custody fee sits on Custody Fee Payable (2330) for as long as the desk
// leaves it there, the same as the final withholding tax and SIBK's own
// share already do.
//
// Safe to call as often as asked: a month already settled is skipped (see
// settleCustodyFeesForMonths), so running this twice in a row clears nothing
// the second time. Private Financing and Sukuk still settle their own custody
// fee at receipt — unchanged, and out of scope here.
func SettleOutstandingCustodyFees(actor *models.User) (float64, error) {
	var orders []models.Order
	if err := DB.Where("status = ?", OrderApproved).Find(&orders).Error; err != nil {
		return 0, err
	}

	asOf := time.Now().UTC().Format(dateLayout)
	var total float64
	err := DB.Transaction(func(tx *gorm.DB) error {
		for _, order := range orders {
			if investmentAccount(order.AssetClass) != AccFixedDeposits {
				continue
			}
			if order.PlacementDate == nil || order.MaturityDate == nil {
				continue
			}
			schedule, err := FixedDepositProfitScheduleFor(order.ID, asOf)
			if err != nil {
				// A placement with nothing a schedule can be built from (no
				// usable dates, no principal) has no custody fee to settle
				// either — skipped rather than failing every other order's
				// settlement over one bad row.
				continue
			}
			// Only a month the accrual cursor has actually reached has ever
			// raised the payable this settles — Elapsed alone just means the
			// calendar has passed it, which a month sitting unaccrued (no one
			// has pushed Receive for it yet, and the monitor has not either)
			// still does. Settling an unaccrued month would debit Custody Fee
			// Payable for a credit that was never posted, driving the account
			// into a balance that reads as negative rather than merely clear.
			var toSettle []ProfitScheduleMonth
			for _, month := range schedule.Months {
				if month.Accrued && round2(month.CustodyFee) > 0 {
					toSettle = append(toSettle, month)
				}
			}
			if len(toSettle) == 0 {
				continue
			}
			settled, err := settleCustodyFeesForMonths(tx, actor, order, schedule.ClientID, toSettle)
			if err != nil {
				return err
			}
			total = round2(total + settled)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	return total, nil
}
