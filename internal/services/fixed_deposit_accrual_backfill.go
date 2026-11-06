package services

import (
	"fmt"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"

	"gorm.io/gorm"
)

// Backfilling the accrual a fixed deposit's already-collected profit never
// raised.
//
// Before profit_accrual.go existed, a push only ever posted the cash leg —
// Dr Custody Cash / Cr Accrued Income — clearing a receivable that nothing
// had ever raised. The fix changed every push from here on, but it could
// not reach back into profit a placement had already collected under the
// old shape, and a seed that reproduced that shape directly (rather than
// through pushFixedDepositProfit) carries the same gap. This file is that
// reach-back, for one placement named explicitly.
//
// Recognising income is a posting whoever asks for it — see
// RunProfitAccrual, which this follows exactly: nothing is written unless
// Commit is set, and committing needs a maker and a different checker.

// FixedDepositAccrualBackfillResult is what
// BackfillMissingFixedDepositAccrual did, or would do.
type FixedDepositAccrualBackfillResult struct {
	OrderID   string `json:"order_id"`
	Committed bool   `json:"committed"`
	// Every month the schedule says is already Pushed (cash received) that
	// carried no accrual behind it — what this run found, or posted.
	Months []ProfitScheduleMonth `json:"months"`
	Total  ProfitScheduleFigures `json:"total"`
}

// BackfillMissingFixedDepositAccrual raises the accrual behind whatever
// profit this placement has already had collected into cash without one —
// every month its own schedule says is Pushed, which is read off
// ProfitReceivedToDate (already correct; this never touches it) rather
// than off any accrual posting, since the whole point is that none exist.
//
// Refuses an order that already carries so much as one JOURNAL-type
// posting against it: this is a one-time reach-back for a placement the
// old path skipped in full, not a tool for patching a partial miss, which
// would risk a month being accrued twice. A dry run (commit false) needs
// no checker and writes nothing, so the figures can be read before anyone
// signs off on them.
func BackfillMissingFixedDepositAccrual(maker, checker *models.User, orderID string, commit bool,
) (*FixedDepositAccrualBackfillResult, error) {
	if commit && (maker == nil || checker == nil || maker.ID == checker.ID) {
		return nil, Forbidden("Posting a backfilled accrual needs a maker and a different checker")
	}

	order, err := getOrder(orderID)
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(order.AssetClass, fixedDepositAssetClass) {
		return nil, BadRequest("Only a fixed deposit placement earns a profit schedule to backfill")
	}

	var alreadyAccrued int64
	if err := DB.Model(&models.Transaction{}).
		Where("order_id = ? AND txn_type = ?", order.ID, models.TxnTypeJournal).
		Count(&alreadyAccrued).Error; err != nil {
		return nil, err
	}
	if alreadyAccrued > 0 {
		return nil, Conflict(
			"This placement already carries an accrual posting — refusing a backfill that could double one")
	}

	schedule, err := FixedDepositProfitScheduleFor(order.ID, time.Now().Format(dateLayout))
	if err != nil {
		return nil, err
	}

	missing := make([]ProfitScheduleMonth, 0, len(schedule.Months))
	var total ProfitScheduleFigures
	for _, month := range schedule.Months {
		if !month.Pushed {
			continue
		}
		missing = append(missing, month)
		total.GrossProfit = round2(total.GrossProfit + month.GrossProfit)
		total.WithholdingTax = round2(total.WithholdingTax + month.WithholdingTax)
		total.FinalWithholdingTax = round2(total.FinalWithholdingTax + month.FinalWithholdingTax)
		total.CustodyFee = round2(total.CustodyFee + month.CustodyFee)
		total.AmountReceivable = round2(total.AmountReceivable + month.AmountReceivable)
		total.TotalExpenses = round2(total.TotalExpenses + month.TotalExpenses)
		total.NetDistributable = round2(total.NetDistributable + month.NetDistributable)
		total.ClientShare = round2(total.ClientShare + month.ClientShare)
		total.FirmShare = round2(total.FirmShare + month.FirmShare)
	}

	result := &FixedDepositAccrualBackfillResult{OrderID: order.ID, Months: missing, Total: total}
	if len(missing) == 0 || !commit {
		return result, nil
	}

	if err := DB.Transaction(func(tx *gorm.DB) error {
		return accrueScheduledProfit(tx, maker.ID, *order, schedule.ClientID, missing)
	}); err != nil {
		return nil, err
	}
	result.Committed = true

	RecordAudit(maker, AuditModuleAccounting, "Backfilled missing profit accrual", placementLabel(*order),
		fmt.Sprintf("%d month(s) already received into cash but never accrued, %.2f gross / %.2f client share, approved by %s",
			len(missing), total.GrossProfit, total.ClientShare, checker.Name))
	return result, nil
}
