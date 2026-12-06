package services

import (
	"fmt"
	"log/slog"
	"strings"

	"fundmanagementbackend/internal/models"
)

// A position brought onto the books by a client cutover already carries its
// history: the opening journal states the Accrued Income, the payables and the
// client's funds as they stood on the cutover date. The profit engine, left to
// itself, would schedule the placement from its original start date and
// recognise every earlier month a second time — income and fee payables
// doubled, and cash received against a receivable that was never raised twice.
//
// So approving a cutover advances each promoted position's own cursor past
// the cutover date: whatever its schedule says had fallen due on or before
// that date counts as already recognised and collected under the old book.
// Everything after it accrues normally, month by month, exactly as the
// prototype's `accFrom = as-at + 1` does. The date is kept on the order so a
// screen can show where the books begin.

// cutoverCursor is how far a position's schedule is treated as already done.
type cutoverCursor struct {
	profit    float64 // ProfitReceivedToDate
	principal float64 // PrincipalRepaidToDate (financing only)
}

// sumElapsedReceivable is the cumulative amount receivable of every month the
// schedule marks as fallen due — the same running total nextUnpushedMonth
// walks, so a cursor set to it lands exactly on a month boundary.
func sumElapsedReceivable(months []ProfitScheduleMonth) float64 {
	total := 0.0
	for _, month := range months {
		if !month.Elapsed {
			break
		}
		total = round2(total + month.AmountReceivable)
	}
	return total
}

// openingCursorFor works out the cursor for one promoted order as of the
// cutover date. Classes that earn nothing on a schedule (special funds, say)
// have no cursor to set and return zeros.
func openingCursorFor(order models.Order, cutover string) (cutoverCursor, error) {
	if !isFixedDepositClass(order.AssetClass) && !strings.Contains(strings.ToLower(order.AssetClass), "sukuk") &&
		!isPrivateFinancingClass(order.AssetClass) {
		return cutoverCursor{}, nil
	}
	months, err := scheduleMonthsFor(order, cutover)
	if err != nil {
		return cutoverCursor{}, err
	}
	cursor := cutoverCursor{profit: sumElapsedReceivable(months)}
	if isPrivateFinancingClass(order.AssetClass) {
		schedule, err := PrivateFinancingScheduleFor(order.ID, cutover)
		if err != nil {
			return cutoverCursor{}, err
		}
		for _, repayment := range schedule.Repayments {
			if !repayment.Due {
				break
			}
			cursor.principal = round2(cursor.principal + repayment.Principal)
		}
	}
	return cursor, nil
}

// seedOrderFromCutover stamps the cutover date on a promoted order and moves
// its profit (and, for financing, principal) cursor past it. Run after the
// order is committed, since the schedules read it back through DB.
func seedOrderFromCutover(actor *models.User, order *models.Order, cutover string) error {
	if len(cutover) > 10 {
		cutover = cutover[:10]
	}
	cursor, err := openingCursorFor(*order, cutover)
	if err != nil {
		// A holding with no usable terms (no maturity, say) simply has no
		// schedule to move; validation already warned about it.
		slog.Warn("Cutover cursor not seeded", "order", order.ID, "error", err)
		cursor = cutoverCursor{}
	}
	updates := map[string]any{"cutover_date": cutover}
	if cursor.profit > 0 {
		// Accrued and received both: the opening journal carries the income
		// and the receivable, so neither event is owed again for these months.
		updates["profit_received_to_date"] = cursor.profit
		updates["profit_accrued_to_date"] = cursor.profit
	}
	if cursor.principal > 0 {
		updates["principal_repaid_to_date"] = cursor.principal
	}
	if err := DB.Model(&models.Order{}).Where("id = ?", order.ID).Updates(updates).Error; err != nil {
		return err
	}
	order.CutoverDate = &cutover
	order.ProfitReceivedToDate = cursor.profit
	order.ProfitAccruedToDate = cursor.profit
	order.PrincipalRepaidToDate = cursor.principal
	RecordOrderAudit(actor, "Seeded cutover cursor", order.ID, placementLabel(*order),
		fmt.Sprintf("Profit to %s treated as already booked: %.2f %s profit, %.2f %s principal",
			cutover, cursor.profit, order.Currency, cursor.principal, order.Currency))
	return nil
}

// orderAssetClassFor is the asset class a promoted holding's order carries.
// A holdings.csv names its class however the desk writes it ("Wakala", "WAKALA
// Fixed Deposit"), but every profit path — the schedule, the monthly push, the
// auto-push monitor, the rollover — matches the order's class exactly against
// the catalogue's own name. An order stored under the CSV's spelling is
// invisible to all of them and would never accrue, so the order takes the
// catalogue's name; the holding keeps what was uploaded.
func orderAssetClassFor(assetClass string) string {
	switch {
	case isFixedDepositClass(assetClass):
		return fixedDepositAssetClass
	case strings.Contains(strings.ToLower(assetClass), "sukuk"):
		return "Sukuk"
	case isPrivateFinancingClass(assetClass):
		return privateCreditAssetClass
	}
	return strings.TrimSpace(assetClass)
}

// BackfillCutoverOrders brings orders raised by an earlier cutover approval up
// to what approval does now: stored under the catalogue's asset-class name, and
// stamped with the cutover date and a profit cursor past it. Without it such an
// order is invisible to the profit schedule and the monitor ("WAKALA" is not
// "Fixed Deposit"), and once renamed alone would accrue from its original start
// date on top of what the opening journal carries. Safe to run on every boot:
// it only touches orders that have no cutover date yet.
//
// Must run before the profit monitor starts, so no month is accrued in between.
func BackfillCutoverOrders() {
	type row struct {
		OrderID      string
		CutoverDate  string
		HoldingClass string
	}
	var rows []row
	if err := DB.Table("client_holdings h").
		Select("h.order_id AS order_id, to_char(b.cutover_date, 'YYYY-MM-DD') AS cutover_date, h.asset_class AS holding_class").
		Joins("JOIN client_onboarding_batches b ON b.id = h.batch_id").
		Joins("JOIN orders o ON o.id = h.order_id").
		Where("b.status = ? AND h.order_id IS NOT NULL AND o.cutover_date IS NULL", models.OnboardingApproved).
		Scan(&rows).Error; err != nil {
		slog.Error("Could not look for cutover orders to backfill", "error", err)
		return
	}
	for _, r := range rows {
		var order models.Order
		if err := DB.First(&order, "id = ?", r.OrderID).Error; err != nil {
			continue
		}
		canonical := orderAssetClassFor(order.AssetClass)
		if canonical != order.AssetClass {
			if err := DB.Model(&models.Order{}).Where("id = ?", order.ID).
				Update("asset_class", canonical).Error; err != nil {
				slog.Error("Could not normalise a cutover order's asset class", "order", order.ID, "error", err)
				continue
			}
			order.AssetClass = canonical
		}
		if err := seedOrderFromCutover(nil, &order, r.CutoverDate); err != nil {
			slog.Error("Could not seed a cutover order's profit cursor", "order", order.ID, "error", err)
		}
	}
	if len(rows) > 0 {
		slog.Info("Backfilled cutover orders", "orders", len(rows))
	}
}
