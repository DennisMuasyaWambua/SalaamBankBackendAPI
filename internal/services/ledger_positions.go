package services

// A single derivation query, landing early out of necessity.
//
// Positions and cash are Sprint 3 of docs/PHASE_3_4_SPEC.md, and the full
// shape of them — both bases, materialisation, the verification pass —
// belongs there. But a sale cannot be posted without knowing what is held
// and what it cost: cost relief is proportional to the cost actually
// carried, and that figure only exists in the ledger. So the one query the
// posting engine needs is here, and the screens that read positions come
// with the rest of Sprint 3.
//
// Derived, never stored. This is the whole point of the ledger: holdings are
// a sum over lines, so they cannot disagree with the entries behind them.

import (
	"fundmanagementbackend/internal/models"
	"fundmanagementbackend/internal/money"
)

// LedgerHolding is what one portfolio holds of one security, as at a date,
// on a trade-date basis.
type LedgerHolding struct {
	PortfolioID string        `json:"portfolio_id"`
	SecurityID  string        `json:"security_id"`
	AsOf        string        `json:"as_of"`
	Quantity    money.Numeric `json:"quantity"`
	CostBase    money.Numeric `json:"cost_base"`
	// Cost divided by quantity, for display only. Never used to relieve cost
	// on a disposal — see relieveCost, and WE-2 for why.
	AverageCost money.Numeric `json:"average_cost"`
}

// holdingAsAt sums the holding lines for one portfolio and security up to and
// including a date.
//
// Trade-date basis, which is what a position is: a trade agreed today is held
// today, whatever date its cash settles on. Reversals need no special
// handling — a reversal posts its own contra lines, so the sum already
// accounts for it.
func holdingAsAt(portfolioID, securityID, asOf string) (*LedgerHolding, error) {
	var row struct {
		Quantity string
		CostBase string
	}
	err := DB.Raw(`
		SELECT COALESCE(SUM(quantity), 0)::text AS quantity,
		       COALESCE(SUM(CASE WHEN side = 'DEBIT'
		                         THEN base_amount ELSE -base_amount END), 0)::text AS cost_base
		  FROM transaction_lines
		 WHERE portfolio_id = ?
		   AND security_id = ?
		   AND account_role = ?
		   AND value_date <= ?`,
		portfolioID, securityID, models.RoleHolding, normaliseDate(asOf)).Scan(&row).Error
	if err != nil {
		return nil, err
	}

	quantity, err := money.NumericFromString(row.Quantity)
	if err != nil {
		return nil, err
	}
	cost, err := money.NumericFromString(row.CostBase)
	if err != nil {
		return nil, err
	}

	holding := &LedgerHolding{
		PortfolioID: portfolioID,
		SecurityID:  securityID,
		AsOf:        normaliseDate(asOf),
		Quantity:    quantity,
		CostBase:    cost.Money(),
	}
	if quantity.IsPositive() {
		average, err := cost.Div(quantity)
		if err != nil {
			return nil, err
		}
		holding.AverageCost = average
	}
	return holding, nil
}

// LedgerCashPosition is one currency's cash in a portfolio, split the way the
// guide asks a cash screen to show it: what is settled, and what is still to
// come either way.
type LedgerCashPosition struct {
	Currency string        `json:"currency"`
	Settled  money.Numeric `json:"settled_cash"`
	// Trades done but not yet settled. Shown apart from settled cash because
	// money that has not moved is not money that can be spent.
	Receivable money.Numeric `json:"unsettled_receivable"`
	Payable    money.Numeric `json:"unsettled_payable"`
	Projected  money.Numeric `json:"projected_cash"`
}

// cashAsAt derives a portfolio's cash by currency, as at a date.
//
// Settlement-date basis for the cash itself: that is the date the money
// actually moves, and the whole reason the ledger carries two dates.
func cashAsAt(portfolioID, asOf string) ([]LedgerCashPosition, error) {
	var rows []struct {
		Currency   string
		Settled    string
		Receivable string
		Payable    string
	}
	err := DB.Raw(`
		SELECT currency,
		       COALESCE(SUM(CASE WHEN account_role = 'CASH'
		            THEN CASE WHEN side = 'DEBIT' THEN amount ELSE -amount END
		            ELSE 0 END), 0)::text AS settled,
		       COALESCE(SUM(CASE WHEN account_role = 'RECEIVABLE_SETTLEMENT'
		            THEN CASE WHEN side = 'DEBIT' THEN amount ELSE -amount END
		            ELSE 0 END), 0)::text AS receivable,
		       COALESCE(SUM(CASE WHEN account_role = 'PAYABLE_SETTLEMENT'
		            THEN CASE WHEN side = 'CREDIT' THEN amount ELSE -amount END
		            ELSE 0 END), 0)::text AS payable
		  FROM transaction_lines
		 WHERE portfolio_id = ? AND value_date <= ?
		 GROUP BY currency
		 ORDER BY currency`,
		portfolioID, normaliseDate(asOf)).Scan(&rows).Error
	if err != nil {
		return nil, err
	}

	positions := make([]LedgerCashPosition, 0, len(rows))
	for _, row := range rows {
		settled, err := money.NumericFromString(row.Settled)
		if err != nil {
			return nil, err
		}
		receivable, err := money.NumericFromString(row.Receivable)
		if err != nil {
			return nil, err
		}
		payable, err := money.NumericFromString(row.Payable)
		if err != nil {
			return nil, err
		}
		positions = append(positions, LedgerCashPosition{
			Currency:   row.Currency,
			Settled:    settled.Money(),
			Receivable: receivable.Money(),
			Payable:    payable.Money(),
			Projected:  settled.Add(receivable).Sub(payable).Money(),
		})
	}
	return positions, nil
}

// settledCash is the figure a withdrawal is checked against: money that has
// actually arrived, in one currency, as at a date.
func settledCash(portfolioID, currency, asOf string) (money.Numeric, error) {
	positions, err := cashAsAt(portfolioID, asOf)
	if err != nil {
		return money.Numeric{}, err
	}
	for _, position := range positions {
		if position.Currency == currency {
			return position.Settled, nil
		}
	}
	return money.Numeric{}, nil
}

/* ---- The read API for what the ledger derives ------------------------- */

// PortfolioHoldings is every security a portfolio holds as at a date.
//
// A holding whose quantity has gone to zero is left out: it is history, and
// what a positions screen asks is what is held now. The entries behind it are
// still there, which is the point of deriving rather than storing.
func PortfolioHoldings(portfolioID, asOf string) ([]LedgerHolding, error) {
	var rows []struct {
		SecurityID string
		Quantity   string
		CostBase   string
	}
	err := DB.Raw(`
		SELECT security_id,
		       SUM(quantity)::text AS quantity,
		       SUM(CASE WHEN side = 'DEBIT'
		                THEN base_amount ELSE -base_amount END)::text AS cost_base
		  FROM transaction_lines
		 WHERE portfolio_id = ? AND account_role = ? AND value_date <= ?
		   AND security_id IS NOT NULL
		 GROUP BY security_id
		HAVING SUM(quantity) <> 0
		 ORDER BY security_id`,
		portfolioID, models.RoleHolding, normaliseDate(asOf)).Scan(&rows).Error
	if err != nil {
		return nil, err
	}

	holdings := make([]LedgerHolding, 0, len(rows))
	for _, row := range rows {
		quantity, err := money.NumericFromString(row.Quantity)
		if err != nil {
			return nil, err
		}
		cost, err := money.NumericFromString(row.CostBase)
		if err != nil {
			return nil, err
		}
		holding := LedgerHolding{
			PortfolioID: portfolioID,
			SecurityID:  row.SecurityID,
			AsOf:        normaliseDate(asOf),
			Quantity:    quantity,
			CostBase:    cost.Money(),
		}
		if quantity.IsPositive() {
			if average, err := cost.Div(quantity); err == nil {
				holding.AverageCost = average
			}
		}
		holdings = append(holdings, holding)
	}
	return holdings, nil
}

// PortfolioCash is a portfolio's cash by currency, settled and pending shown
// apart — the shape the guide asks a cash screen to take.
func PortfolioCash(portfolioID, asOf string) ([]LedgerCashPosition, error) {
	return cashAsAt(portfolioID, asOf)
}

// LedgerChecker resolves the second signature on a reversal. A reversal is a
// posting, so it needs a checker who is not the caller — the request names
// one rather than the system picking, because who signed is a fact about the
// decision and not a detail to be inferred later.
func LedgerChecker(checkerUserID int64, maker *models.User) (*models.User, error) {
	if checkerUserID == 0 {
		return nil, BadRequest("Name who is approving the reversal")
	}
	if maker != nil && checkerUserID == maker.ID {
		return nil, Forbidden("A reversal needs a second person to approve it")
	}
	var checker models.User
	if err := DB.Where("id = ?", checkerUserID).First(&checker).Error; err != nil {
		return nil, BadRequest("The approver named does not exist")
	}
	if checker.IsSuspended() {
		return nil, BadRequest(checker.Name + " is suspended and cannot approve a posting")
	}
	return &checker, nil
}
