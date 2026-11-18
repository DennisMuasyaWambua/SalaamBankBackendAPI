package services

// The revaluation journal: how an unrealised gain gets into the book.
//
// A valuation on its own is a report. The book still carries investments at
// cost, which is right — cost is a fact and market value is an opinion that
// changes daily — so the difference is carried in its own pair of accounts:
// C1035 Investment Revaluation Carrying Adjustment against C3040 Unrealised
// Revaluation Reserve. Assets plus the adjustment is market value; the
// reserve is the unrealised gain, kept out of income until it is realised.
//
// Two things make this safe to run every day.
//
// It posts the *delta*. The entry is the movement between what C1035 already
// carries for a holding and what this valuation says it should, so running
// the valuation on Tuesday after Monday does not post Monday's gain twice.
// A re-run that finds the same inputs never gets this far — the engine
// short-circuits on the inputs hash — and a re-run after a corrected price
// posts only the correction.
//
// And it is reversible like everything else. Nothing here edits a posted
// entry; a wrong revaluation is backed out with a contra entry, and the
// valuation that produced it is superseded rather than amended.

import (
	"fmt"

	"fundmanagementbackend/internal/models"
	"fundmanagementbackend/internal/money"

	"gorm.io/gorm"
)

// postRevaluation writes the movement between the carrying adjustment already
// on file and what this valuation says it should be.
//
// Returns (nil, nil, nil) when there is nothing to post, which is the
// ordinary case on a day nothing moved — an entry with no amount is noise in
// the ledger, not a record of anything.
func postRevaluation(tx *gorm.DB, maker, checker *models.User,
	valuation models.PortfolioValuation, lines []models.PortfolioValuationLine) (
	*models.LedgerTransaction, *money.Numeric, error) {

	carried, err := carryingAdjustmentBySecurity(tx, valuation.PortfolioID, valuation.AsOf)
	if err != nil {
		return nil, nil, err
	}

	var journal []ledgerLine
	net := money.Numeric{}

	for _, line := range lines {
		// The target is the unrealised gain on the holding: market value in
		// base, less what it cost. Accrued profit is deliberately excluded —
		// it has its own receivable (C1040) posted by the accrual engine, and
		// counting it here would carry it twice.
		target := line.UnrealisedPnL
		delta := target.Sub(carried[line.SecurityID])
		if delta.IsZero() {
			continue
		}

		securityID := line.SecurityID
		side := models.SideDebit
		if delta.IsNegative() {
			side = models.SideCredit
		}
		journal = append(journal, ledgerLine{
			AccountCode: AccClientRevaluationCarrying, AccountRole: models.RoleRevaluation,
			Side: side, ValueDate: valuation.AsOf,
			Currency: valuation.BaseCurrency, Amount: delta.Abs(),
			FXRate: money.NumericFromInt(1), SecurityID: &securityID,
		})
		net = net.Add(delta)
	}

	if len(journal) == 0 {
		return nil, nil, nil
	}

	// The reserve takes the net of the movements. With gains on one holding
	// and losses on another the two sides of C1035 do not cancel, and this
	// single leg is what makes the entry balance.
	if !net.IsZero() {
		side := models.SideCredit
		if net.IsNegative() {
			side = models.SideDebit
		}
		journal = append(journal, ledgerLine{
			AccountCode: AccClientRevaluationReserve, AccountRole: models.RoleRevaluation,
			Side: side, ValueDate: valuation.AsOf,
			Currency: valuation.BaseCurrency, Amount: net.Abs(),
			FXRate: money.NumericFromInt(1),
		})
	}

	// Keyed on the valuation rather than on (portfolio, date).
	//
	// The specification named "reval:<portfolio>:<date>", which holds only
	// while there is one valuation per date. There is not: a corrected price
	// supersedes a valuation and the correction has to be able to post its
	// own delta for the same date. Keying on the valuation gives idempotency
	// where it is needed — one journal per valuation, however many times a
	// store is retried — while leaving a genuine correction postable. A true
	// re-run never reaches here anyway: the inputs hash matches and the
	// engine stops.
	key := fmt.Sprintf("reval:%s:%s:%s", valuation.PortfolioID, valuation.AsOf, valuation.ID)

	posted, err := postLedgerTransaction(tx, maker, checker, PostLedgerInput{
		TransactionType: models.LedgerRevaluation,
		PortfolioID:     valuation.PortfolioID,
		BaseCurrency:    valuation.BaseCurrency,
		TradeDate:       valuation.AsOf,
		SettlementDate:  valuation.AsOf,
		Narration: fmt.Sprintf("Revaluation to %s: carrying adjustment moved %s %s",
			valuation.AsOf, valuation.BaseCurrency, net.StringFixed(money.PresentScale)),
		IdempotencyKey: &key,
		SourceSystem:   "VALUATION",
		Lines:          journal,
	})
	if err != nil {
		return nil, nil, err
	}
	movement := net
	return posted, &movement, nil
}

// carryingAdjustmentBySecurity is what C1035 already holds per holding.
//
// Filtered by account code rather than by role, unusually for this package:
// C1035 and C3040 share the REVALUATION role — they are the two sides of the
// same adjustment — so the role alone cannot tell the asset leg from the
// reserve leg. The code is the only thing that distinguishes them, and
// getting it wrong would net the reserve against the adjustment and post
// double the movement.
func carryingAdjustmentBySecurity(tx *gorm.DB, portfolioID, asOf string) (
	map[string]money.Numeric, error) {

	var rows []struct {
		SecurityID string
		Balance    string
	}
	err := tx.Raw(`
		SELECT security_id,
		       COALESCE(SUM(CASE WHEN side = 'DEBIT' THEN base_amount
		                         ELSE -base_amount END), 0)::text AS balance
		  FROM transaction_lines
		 WHERE portfolio_id = ? AND account_code = ?
		   AND security_id IS NOT NULL AND value_date <= ?
		 GROUP BY security_id`,
		portfolioID, AccClientRevaluationCarrying, normaliseDate(asOf)).Scan(&rows).Error
	if err != nil {
		return nil, err
	}

	carried := make(map[string]money.Numeric, len(rows))
	for _, row := range rows {
		balance, err := money.NumericFromString(row.Balance)
		if err != nil {
			return nil, err
		}
		carried[row.SecurityID] = balance
	}
	return carried, nil
}

// UnrealisedGainFor is the carrying adjustment a portfolio holds, which is
// the unrealised gain the book has recognised. Read off the ledger, so it
// cannot disagree with the entries behind it.
func UnrealisedGainFor(portfolioID, asOf string) (money.Numeric, error) {
	var total string
	err := DB.Raw(`
		SELECT COALESCE(SUM(CASE WHEN side = 'DEBIT' THEN base_amount
		                         ELSE -base_amount END), 0)::text
		  FROM transaction_lines
		 WHERE portfolio_id = ? AND account_code = ? AND value_date <= ?`,
		portfolioID, AccClientRevaluationCarrying, normaliseDate(asOf)).Scan(&total).Error
	if err != nil {
		return money.Numeric{}, err
	}
	return money.NumericFromString(total)
}
