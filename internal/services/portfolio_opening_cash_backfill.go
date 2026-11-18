package services

import (
	"fmt"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"

	"gorm.io/gorm"
)

// Backfilling the opening cash balance onto portfolios raised before
// recordPortfolioOpeningCashReceipt existed (see portfolio_create.go).
//
// A portfolio's placement_amount has always been a figure the portfolio
// itself carries; until now, nothing ever posted it into the custody cash
// account it was actually placed with, so the Cash segment's own statement
// for that account opened at zero regardless of money a client had, in
// fact, already placed before a single order was ever raised against it.
// This reaches back for every portfolio raised before that fix and gives
// it the same opening receipt a new one gets automatically today — dated
// at the portfolio's own creation (its inception date for a legacy
// capture), so it still reads as the balance the account opened on,
// before any asset-class order.

// PortfolioOpeningCashBackfillResult is what one run did, or would do.
type PortfolioOpeningCashBackfillResult struct {
	Committed            bool                        `json:"committed"`
	RanAt                time.Time                   `json:"ran_at"`
	PortfoliosConsidered int                         `json:"portfolios_considered"`
	Posted               int                         `json:"posted"`
	AlreadyPosted        int                         `json:"already_posted"`
	Skipped              int                         `json:"skipped"`
	Entries              []PortfolioOpeningCashEntry `json:"entries"`
	Problems             []PortfolioOpeningCashSkip  `json:"problems,omitempty"`
}

// PortfolioOpeningCashEntry is one portfolio's opening receipt, posted or
// (on a dry run) only planned.
type PortfolioOpeningCashEntry struct {
	PortfolioID   string  `json:"portfolio_id"`
	PortfolioName string  `json:"portfolio_name"`
	Custodian     string  `json:"custodian"`
	Currency      string  `json:"currency"`
	Amount        float64 `json:"amount"`
	Date          string  `json:"date"`
	Reference     string  `json:"reference,omitempty"`
}

// PortfolioOpeningCashSkip is one portfolio this run would not touch, and
// why.
type PortfolioOpeningCashSkip struct {
	PortfolioID   string `json:"portfolio_id"`
	PortfolioName string `json:"portfolio_name"`
	Reason        string `json:"reason"`
}

// BackfillPortfolioOpeningCashReceipts reaches back over every existing
// portfolio and posts the opening cash receipt recordPortfolioOpeningCashReceipt
// now raises automatically for a new one — every portfolio raised before
// that existed is otherwise left with no ledger history behind its own
// placement_amount at all.
//
// Safe to run repeatedly: a portfolio that already carries a RECEIPT
// transaction — whether from a prior run of this same backfill, or from
// having been created after the automatic posting went in — is counted as
// AlreadyPosted and left untouched rather than given a second one.
//
// Nothing is written unless commit is true, the same as every other
// backfill in this package, and committing needs a maker and a different
// checker: posting client positions onto the books is not one person's
// call to make alone.
func BackfillPortfolioOpeningCashReceipts(maker, checker *models.User, commit bool) (*PortfolioOpeningCashBackfillResult, error) {
	if commit && (maker == nil || checker == nil || maker.ID == checker.ID) {
		return nil, Forbidden("Posting a backfilled opening balance needs a maker and a different checker")
	}

	var portfolios []models.Portfolio
	if err := DB.Order("created_at").Find(&portfolios).Error; err != nil {
		return nil, err
	}

	report := &PortfolioOpeningCashBackfillResult{
		Committed:            commit,
		RanAt:                time.Now(),
		PortfoliosConsidered: len(portfolios),
	}

	skip := func(portfolio models.Portfolio, reason string) {
		report.Skipped++
		report.Problems = append(report.Problems, PortfolioOpeningCashSkip{
			PortfolioID: portfolio.ID, PortfolioName: portfolio.Name, Reason: reason,
		})
	}

	for _, portfolio := range portfolios {
		if round2(portfolio.PlacementAmount) <= 0 {
			skip(portfolio, "No placement was ever made against this portfolio")
			continue
		}
		custodianName := strings.TrimSpace(portfolio.Custodian)
		if custodianName == "" {
			skip(portfolio, "No custodian is named on the portfolio")
			continue
		}

		var alreadyPosted int64
		if err := DB.Model(&models.Transaction{}).
			Where("portfolio_id = ? AND txn_type = ?", portfolio.ID, models.TxnTypeReceipt).
			Count(&alreadyPosted).Error; err != nil {
			return nil, err
		}
		if alreadyPosted > 0 {
			report.AlreadyPosted++
			continue
		}

		// Dated at the portfolio's own creation — its inception date where
		// one was given, for a legacy capture — so the receipt reads as the
		// balance the account opened on, not as money arriving only today.
		date := portfolio.CreatedAt.Format(dateLayout)
		if portfolio.InceptionDate != nil && strings.TrimSpace(*portfolio.InceptionDate) != "" {
			date = *portfolio.InceptionDate
		}

		entry := PortfolioOpeningCashEntry{
			PortfolioID:   portfolio.ID,
			PortfolioName: portfolio.Name,
			Custodian:     custodianName,
			Currency:      portfolio.Currency,
			Amount:        round2(portfolio.PlacementAmount),
			Date:          date,
		}

		if !commit {
			report.Entries = append(report.Entries, entry)
			continue
		}

		custodian := &models.Custodian{Name: custodianName}
		portfolioCopy := portfolio
		var reference string
		err := DB.Transaction(func(tx *gorm.DB) error {
			var txErr error
			reference, txErr = recordPortfolioOpeningCashReceipt(tx, maker.ID, &portfolioCopy, custodian, date)
			return txErr
		})
		if err != nil {
			skip(portfolio, err.Error())
			continue
		}
		entry.Reference = reference
		report.Posted++
		report.Entries = append(report.Entries, entry)
	}

	if commit {
		RecordAudit(maker, AuditModuleAccounting, "Backfilled portfolio opening cash balances",
			fmt.Sprintf("%d portfolios", report.Posted),
			fmt.Sprintf("%d posted, %d already posted, %d skipped, authorised by %s",
				report.Posted, report.AlreadyPosted, report.Skipped, checker.Name))
	}
	return report, nil
}
