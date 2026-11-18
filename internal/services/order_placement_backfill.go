package services

// Backfilling the principal draw-down onto orders raised before
// recordOrderInvestmentJournal existed.
//
// An order approved today draws custody cash down the moment it is
// captured — see recordOrderInvestmentJournal in orders.go, called from
// CreateOrder. An order raised before that posting existed carries an
// amount and an asset class but nothing ever moved in the ledger for it:
// the Cash segment's control account shows no credit for a placement that,
// on the book, plainly happened — and the asset class's own "orders
// placed" count reads zero against it for the same reason. This reaches
// back and gives such an order the same draw-down a new one gets
// automatically, dated at its own placement date.
//
// Deliberately scoped to orders still APPROVED — the live placements
// actually sitting in an asset class today. A placement already rolled
// over or liquidated is left alone and reported rather than guessed at:
//
//   - A rolled-over leg's predecessor was never itself drawn down or
//     released (see RolloverOrder and recordOrderPrincipalReleasedJournal's
//     own drawnDown == 0 guard) — the money is treated as continuing
//     straight through from one leg to the next. The chain's one genuine
//     cash-out happened whenever its very first leg was raised, which is
//     not recoverable from any later leg's own placement date, and posting
//     one there regardless would put the draw-down at the wrong point in
//     time rather than at the right one.
//   - A liquidated order's principal came back to cash on some day, but
//     the order carries no field recording when — only its status changed.
//     Backfilling the draw-down without also knowing the release's own date
//     would leave the asset account permanently overstated and cash
//     permanently understated by exactly that amount, which is a worse
//     misstatement than the gap being closed.
//
// Both are the same restraint ledger_backfill.go applies to a legacy order
// it cannot honestly represent: posting what the source record actually
// supports, and reporting — not inventing — what it does not.

import (
	"fmt"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"

	"gorm.io/gorm"
)

// OrderPlacementBackfillResult is what one run did, or would do.
type OrderPlacementBackfillResult struct {
	Committed        bool                          `json:"committed"`
	RanAt            time.Time                     `json:"ran_at"`
	OrdersConsidered int                           `json:"orders_considered"`
	Posted           int                           `json:"posted"`
	AlreadyPosted    int                           `json:"already_posted"`
	Skipped          int                           `json:"skipped"`
	Entries          []OrderPlacementBackfillEntry `json:"entries"`
	Problems         []OrderPlacementBackfillSkip  `json:"problems,omitempty"`
}

// OrderPlacementBackfillEntry is one order's draw-down, posted or (on a dry
// run) only planned.
type OrderPlacementBackfillEntry struct {
	OrderID     string  `json:"order_id"`
	OrderNumber string  `json:"order_number"`
	AssetClass  string  `json:"asset_class"`
	PortfolioID string  `json:"portfolio_id"`
	Amount      float64 `json:"amount"`
	Currency    string  `json:"currency"`
	Date        string  `json:"date"`
}

// OrderPlacementBackfillSkip is one order this run would not touch, and
// why.
type OrderPlacementBackfillSkip struct {
	OrderID     string `json:"order_id"`
	OrderNumber string `json:"order_number"`
	AssetClass  string `json:"asset_class"`
	Reason      string `json:"reason"`
}

// BackfillOrderPlacementJournals reaches back over every order still
// APPROVED and posts the principal draw-down recordOrderInvestmentJournal
// now raises automatically on capture — every such order raised before that
// existed is otherwise left with no ledger history behind its own amount at
// all, invisible to the Cash segment's control account and to the
// asset-class register's own "orders placed" count.
//
// Safe to run repeatedly: an order that already carries a TxnTypeInvestment
// transaction — whether from a prior run of this same backfill, or from
// having been captured after the automatic posting went in — is counted as
// AlreadyPosted and left untouched rather than given a second one.
//
// Nothing is written unless commit is true, the same as every other
// backfill in this package, and committing needs a maker and a different
// checker: posting a placement's cash movement onto the books is not one
// person's call to make alone.
func BackfillOrderPlacementJournals(maker, checker *models.User, commit bool) (*OrderPlacementBackfillResult, error) {
	if commit && (maker == nil || checker == nil || maker.ID == checker.ID) {
		return nil, Forbidden("Posting a backfilled placement needs a maker and a different checker")
	}

	var orders []models.Order
	if err := DB.Where("status = ?", OrderApproved).Order("created_at").Find(&orders).Error; err != nil {
		return nil, err
	}

	report := &OrderPlacementBackfillResult{
		Committed: commit, RanAt: time.Now(), OrdersConsidered: len(orders),
	}

	skip := func(order models.Order, reason string) {
		report.Skipped++
		report.Problems = append(report.Problems, OrderPlacementBackfillSkip{
			OrderID: order.ID, OrderNumber: order.OrderNumber, AssetClass: order.AssetClass,
			Reason: reason,
		})
	}

	for _, order := range orders {
		if round2(order.Amount) <= 0 {
			skip(order, "The order is for nothing")
			continue
		}

		var alreadyPosted int64
		if err := DB.Model(&models.Transaction{}).
			Where("order_id = ? AND txn_type = ?", order.ID, models.TxnTypeInvestment).
			Count(&alreadyPosted).Error; err != nil {
			return nil, err
		}
		if alreadyPosted > 0 {
			report.AlreadyPosted++
			continue
		}

		var portfolio models.Portfolio
		if err := DB.Where("id = ?", order.PortfolioID).First(&portfolio).Error; err != nil {
			skip(order, "Its portfolio could not be read")
			continue
		}
		if strings.TrimSpace(portfolio.Custodian) == "" {
			skip(order, "No custodian is named on the portfolio")
			continue
		}

		// Dated at the order's own placement date, falling back to when it
		// was raised — the same fallback planBackfillEntry uses for the
		// position ledger's own migration, and for the same reason: dating
		// a historical draw-down to today would put it on the wrong day of
		// every statement run between then and now.
		//
		// Computed here rather than left to recordOrderInvestmentJournal's
		// own fallback, which defaults to today — right for a placement
		// being captured live, wrong for one being recovered years later.
		// Posted below with postOrderPrincipalMovement directly, passing
		// this same date, so a dry run's preview never disagrees with what
		// committing it actually writes.
		var date string
		switch {
		case order.PlacementDate != nil && strings.TrimSpace(*order.PlacementDate) != "":
			date = normaliseDate(*order.PlacementDate)
		case !order.CreatedAt.IsZero():
			date = order.CreatedAt.Format(dateLayout)
		default:
			// Raised with neither — a handful of the earliest seed rows
			// carry no creation timestamp at all. Posting at year one would
			// corrupt every statement's own date arithmetic; posting at
			// today would misdate a historical placement exactly as the
			// fallback above exists to avoid. Reported, not guessed at —
			// the same restraint planBackfillEntry applies to the one case
			// it cannot date honestly either.
			skip(order, "The order has neither a placement date nor a creation date to post its draw-down on")
			continue
		}

		entry := OrderPlacementBackfillEntry{
			OrderID: order.ID, OrderNumber: order.OrderNumber, AssetClass: order.AssetClass,
			PortfolioID: order.PortfolioID, Amount: round2(order.Amount),
			Currency: order.Currency, Date: date,
		}

		if !commit {
			report.Entries = append(report.Entries, entry)
			continue
		}

		orderCopy := order
		narration := fmt.Sprintf("Invested in %s — %s (backfilled)", order.AssetClass, placementLabel(order))
		err := DB.Transaction(func(tx *gorm.DB) error {
			return postOrderPrincipalMovement(tx, maker.ID, &orderCopy, &portfolio, date, narration, false)
		})
		if err != nil {
			skip(order, err.Error())
			continue
		}
		report.Posted++
		report.Entries = append(report.Entries, entry)
	}

	if commit {
		RecordAudit(maker, AuditModuleAccounting, "Backfilled order placement draw-downs",
			fmt.Sprintf("%d orders", report.Posted),
			fmt.Sprintf("%d posted, %d already posted, %d skipped, authorised by %s",
				report.Posted, report.AlreadyPosted, report.Skipped, checker.Name))
	}
	return report, nil
}
