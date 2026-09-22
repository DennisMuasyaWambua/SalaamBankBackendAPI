package services

import (
	"strconv"
	"time"
)

// ReconciliationLine compares one portfolio's recorded balances against the
// positions its approved orders imply.
type ReconciliationLine struct {
	PortfolioID   string  `json:"portfolio_id"`
	PortfolioName string  `json:"portfolio_name"`
	ClientName    string  `json:"client_name"`
	Custodian     string  `json:"custodian"`
	LedgerAUM     float64 `json:"ledger_aum"`
	OrderPosition float64 `json:"order_position"`
	CashBalance   float64 `json:"cash_balance"`
	Difference    float64 `json:"difference"`
	Matched       bool    `json:"matched"`
	Reason        string  `json:"reason"`
}

type ReconciliationResult struct {
	RunAt      time.Time            `json:"run_at"`
	Matched    int                  `json:"matched"`
	Exceptions int                  `json:"exceptions"`
	Lines      []ReconciliationLine `json:"lines"`
}

// tolerance absorbs rounding on decimal(15,2) columns.
const reconciliationTolerance = 0.01

// RunReconciliation checks the internal ledger against order-derived positions.
// It is an internal consistency check: reconciling against an external
// custodian statement needs that statement to be ingested first.
func RunReconciliation() (*ReconciliationResult, error) {
	portfolios, err := ListPortfolios("")
	if err != nil {
		return nil, err
	}

	positions, err := committedByPortfolio()
	if err != nil {
		return nil, err
	}

	result := &ReconciliationResult{RunAt: time.Now(), Lines: []ReconciliationLine{}}

	for _, portfolio := range portfolios {
		position := positions[portfolio.ID]
		// Invested value should equal what approved orders committed.
		invested := portfolio.AUM - portfolio.CashBalance
		difference := invested - position
		matched := difference < reconciliationTolerance && difference > -reconciliationTolerance

		reason := ""
		if !matched {
			if difference > 0 {
				reason = "Ledger holds value with no approved order behind it"
			} else {
				reason = "Approved orders exceed the invested balance on the ledger"
			}
		}

		if matched {
			result.Matched++
		} else {
			result.Exceptions++
		}

		result.Lines = append(result.Lines, ReconciliationLine{
			PortfolioID:   portfolio.ID,
			PortfolioName: portfolio.Name,
			ClientName:    portfolio.ClientName,
			Custodian:     portfolio.Custodian,
			LedgerAUM:     portfolio.AUM,
			OrderPosition: position,
			CashBalance:   portfolio.CashBalance,
			Difference:    difference,
			Matched:       matched,
			Reason:        reason,
		})
	}

	return result, nil
}

// ValuationControl is one line of the NAV run's pre-conditions.
type ValuationControl struct {
	Label  string `json:"label"`
	Passed bool   `json:"passed"`
	Detail string `json:"detail"`
}

type ValuationResult struct {
	RunAt         time.Time          `json:"run_at"`
	GrossAssets   float64            `json:"gross_assets"`
	CashBalance   float64            `json:"cash_balance"`
	Invested      float64            `json:"invested"`
	NetAssetValue float64            `json:"net_asset_value"`
	Controls      []ValuationControl `json:"controls"`
}

// RunValuation totals the book and reports whether the controls that gate a
// final NAV are satisfied.
func RunValuation() (*ValuationResult, error) {
	summary, err := BuildDashboardSummary()
	if err != nil {
		return nil, err
	}

	reconciliation, err := RunReconciliation()
	if err != nil {
		return nil, err
	}

	var undatedApproved int64
	if err := DB.Table("orders").
		Where("status = ? AND maturity_date IS NULL", OrderApproved).
		Count(&undatedApproved).Error; err != nil {
		return nil, err
	}

	controls := []ValuationControl{
		{
			Label:  "Portfolio balances recorded",
			Passed: summary.PortfolioCount > 0,
			Detail: pluralise(summary.PortfolioCount, "portfolio", "portfolios"),
		},
		{
			Label:  "All orders cleared the approval queue",
			Passed: summary.PendingApprovals == 0,
			Detail: pluralise(summary.PendingApprovals, "approval outstanding", "approvals outstanding"),
		},
		{
			Label:  "Ledger agrees with approved positions",
			Passed: reconciliation.Exceptions == 0,
			Detail: pluralise(int64(reconciliation.Exceptions), "exception", "exceptions"),
		},
		{
			Label:  "Maturity dates captured on approved orders",
			Passed: undatedApproved == 0,
			Detail: pluralise(undatedApproved, "order undated", "orders undated"),
		},
	}

	return &ValuationResult{
		RunAt:         time.Now(),
		GrossAssets:   summary.TotalAUM,
		CashBalance:   summary.CashBalance,
		Invested:      summary.InvestedAmount,
		NetAssetValue: summary.TotalAUM,
		Controls:      controls,
	}, nil
}

func pluralise(count int64, singular, plural string) string {
	if count == 1 {
		return "1 " + singular
	}
	return strconv.FormatInt(count, 10) + " " + plural
}
