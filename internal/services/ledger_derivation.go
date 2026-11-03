package services

// Positions and cash, derived from the ledger. Sprint 3 of
// docs/PHASE_3_4_SPEC.md.
//
// This is the guide's §1 principle made structural: every number must be
// reproducible from transactions, so holdings and cash are a sum over lines
// rather than balances kept beside them. Nothing here writes anything.
//
// Two bases, and the difference matters:
//
//	TRADE_DATE       what is held — a trade agreed today is held today
//	SETTLEMENT_DATE  what has actually moved — the custodian's own view
//
// A reconciliation against a custodian runs on the settlement basis; a
// valuation runs on the trade basis. Reporting one where the other is meant
// is the classic way a reconciliation appears to break for a week around
// every month end.

import (
	"fmt"
	"sort"
	"strings"

	"fundmanagementbackend/internal/models"
	"fundmanagementbackend/internal/money"
)

const (
	BasisTradeDate      = "TRADE_DATE"
	BasisSettlementDate = "SETTLEMENT_DATE"
)

// DerivedPosition is one holding, worked out by replaying the lines behind it.
type DerivedPosition struct {
	PortfolioID    string        `json:"portfolio_id"`
	SecurityID     string        `json:"security_id"`
	SecurityCode   string        `json:"security_code,omitempty"`
	SecurityName   string        `json:"security_name,omitempty"`
	AssetClassCode string        `json:"asset_class_code,omitempty"`
	Currency       string        `json:"currency,omitempty"`
	AsOf           string        `json:"as_of"`
	Basis          string        `json:"basis"`
	Quantity       money.Numeric `json:"quantity"`
	CostBase       money.Numeric `json:"cost_base"`
	// Cost over quantity, for display. Never used to relieve cost on a
	// disposal — relieveCost is proportional, and WE-2 shows why.
	AverageCost money.Numeric `json:"average_cost"`
	// What disposals out of this holding have realised, cumulatively.
	RealisedPnL money.Numeric `json:"realised_pnl"`
	// How many lines the figure was replayed from, so a reader can see that
	// the number has entries behind it rather than take it on trust.
	Lines int `json:"lines"`
}

// positionLine is one holding leg as the replay reads it.
type positionLine struct {
	SecurityID string
	Side       string
	Quantity   money.Numeric
	BaseAmount money.Numeric
	ValueDate  string
	SequenceNo int64
}

// DerivePositions replays every holding line for a portfolio up to a date.
//
// A replay rather than a SUM, because cost has to come off a disposal
// proportionally to the cost actually carried at that moment — which depends
// on what had been bought and sold before it. A group-by cannot express
// that, and a group-by that tried would quietly disagree with the realised
// gains already posted.
//
// Ordered by (value_date, sequence_no): the sequence is database-assigned, so
// two lines on the same date always replay in the order they were written.
func DerivePositions(portfolioID, asOf, basis string) ([]DerivedPosition, error) {
	basis = normaliseBasis(basis)
	dateColumn := positionDateColumn(basis)

	var lines []positionLine
	err := DB.Raw(fmt.Sprintf(`
		SELECT l.security_id, l.side, l.quantity, l.base_amount,
		       %s AS value_date, l.sequence_no
		  FROM transaction_lines l
		  JOIN ledger_transactions t ON t.id = l.transaction_id
		 WHERE l.portfolio_id = ?
		   AND l.account_role = ?
		   AND l.security_id IS NOT NULL
		   AND %s <= ?
		 ORDER BY %s, l.sequence_no`, dateColumn, dateColumn, dateColumn),
		portfolioID, models.RoleHolding, normaliseDate(asOf)).Scan(&lines).Error
	if err != nil {
		return nil, err
	}

	replayed := replayPositions(lines)
	positions := make([]DerivedPosition, 0, len(replayed))
	for _, state := range replayed {
		if state.Quantity.IsZero() && state.RealisedPnL.IsZero() {
			// Nothing held and nothing realised: the security never really
			// touched this portfolio, or its entries have been reversed out.
			continue
		}
		position := DerivedPosition{
			PortfolioID: portfolioID,
			SecurityID:  state.SecurityID,
			AsOf:        normaliseDate(asOf),
			Basis:       basis,
			Quantity:    state.Quantity,
			CostBase:    state.CostBase.Money(),
			RealisedPnL: state.RealisedPnL.Money(),
			Lines:       state.Lines,
		}
		if state.Quantity.IsPositive() {
			if average, err := state.CostBase.Div(state.Quantity); err == nil {
				position.AverageCost = average
			}
		}
		positions = append(positions, position)
	}

	if err := decoratePositions(positions); err != nil {
		return nil, err
	}
	sort.Slice(positions, func(i, j int) bool {
		if positions[i].AssetClassCode != positions[j].AssetClassCode {
			return positions[i].AssetClassCode < positions[j].AssetClassCode
		}
		return positions[i].SecurityCode < positions[j].SecurityCode
	})
	return positions, nil
}

// replayState is one security's running position during a replay.
type replayState struct {
	SecurityID  string
	Quantity    money.Numeric
	CostBase    money.Numeric
	RealisedPnL money.Numeric
	Lines       int
}

// replayPositions walks the lines in order, keeping each security's quantity
// and cost. Pure, so the ordering rule can be tested exhaustively without a
// database.
//
// An acquisition adds its own base amount to cost. A disposal takes cost off
// in proportion to what is held at that moment, and whatever the credit was
// for beyond that proportion is what the entry realised — which is the same
// figure buildTradeLines posted to realised gain or loss at the time, so the
// two can never drift.
func replayPositions(lines []positionLine) []replayState {
	order := []string{}
	states := map[string]*replayState{}

	for _, line := range lines {
		state, ok := states[line.SecurityID]
		if !ok {
			state = &replayState{SecurityID: line.SecurityID}
			states[line.SecurityID] = state
			order = append(order, line.SecurityID)
		}
		state.Lines++

		if line.Side == models.SideDebit {
			state.Quantity = state.Quantity.Add(line.Quantity)
			state.CostBase = state.CostBase.Add(line.BaseAmount)
			continue
		}

		// A credit on a holding account is a disposal. Quantity is already
		// signed negative on the line, so adding it reduces the position.
		disposed := line.Quantity.Abs()
		relieved := line.BaseAmount
		if state.Quantity.IsPositive() && disposed.LessThan(state.Quantity) {
			if proportional, err := state.CostBase.ProRate(disposed, state.Quantity); err == nil {
				relieved = proportional.Money()
			}
		} else if disposed.Equal(state.Quantity) {
			// Selling the lot relieves the lot, exactly — no rounding.
			relieved = state.CostBase
		}
		state.RealisedPnL = state.RealisedPnL.Add(line.BaseAmount.Sub(relieved))
		state.Quantity = state.Quantity.Add(line.Quantity)
		state.CostBase = state.CostBase.Sub(relieved)
	}

	out := make([]replayState, 0, len(order))
	for _, securityID := range order {
		out = append(out, *states[securityID])
	}
	return out
}

// decoratePositions fills in what a screen needs to name a holding, in one
// query rather than one per row.
func decoratePositions(positions []DerivedPosition) error {
	if len(positions) == 0 {
		return nil
	}
	ids := make([]string, 0, len(positions))
	for _, position := range positions {
		ids = append(ids, position.SecurityID)
	}

	var securities []models.Security
	if err := DB.Where("id IN ?", ids).Find(&securities).Error; err != nil {
		return err
	}
	byID := make(map[string]models.Security, len(securities))
	for _, security := range securities {
		byID[security.ID] = security
	}
	for i := range positions {
		if security, ok := byID[positions[i].SecurityID]; ok {
			positions[i].SecurityCode = security.Code
			positions[i].SecurityName = security.Name
			positions[i].AssetClassCode = security.AssetClassCode
			positions[i].Currency = security.Currency
		}
	}
	return nil
}

// DeriveCash is a portfolio's cash by currency on the stated basis.
//
// The settlement basis is the honest one for cash and is the default: money
// moves on its settlement date. The trade basis is offered because a
// valuation that runs on trade-date positions sometimes wants the matching
// cash view, and because showing them side by side is how an operator sees
// what is still in flight.
func DeriveCash(portfolioID, asOf, basis string) ([]LedgerCashPosition, error) {
	basis = normaliseBasis(basis)
	dateColumn := positionDateColumn(basis)

	var rows []struct {
		Currency   string
		Settled    string
		Receivable string
		Payable    string
	}
	err := DB.Raw(fmt.Sprintf(`
		SELECT l.currency,
		       COALESCE(SUM(CASE WHEN l.account_role = 'CASH'
		            THEN CASE WHEN l.side = 'DEBIT' THEN l.amount ELSE -l.amount END
		            ELSE 0 END), 0)::text AS settled,
		       COALESCE(SUM(CASE WHEN l.account_role = 'RECEIVABLE_SETTLEMENT'
		            THEN CASE WHEN l.side = 'DEBIT' THEN l.amount ELSE -l.amount END
		            ELSE 0 END), 0)::text AS receivable,
		       COALESCE(SUM(CASE WHEN l.account_role = 'PAYABLE_SETTLEMENT'
		            THEN CASE WHEN l.side = 'CREDIT' THEN l.amount ELSE -l.amount END
		            ELSE 0 END), 0)::text AS payable
		  FROM transaction_lines l
		  JOIN ledger_transactions t ON t.id = l.transaction_id
		 WHERE l.portfolio_id = ? AND %s <= ?
		 GROUP BY l.currency
		 ORDER BY l.currency`, dateColumn),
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

// LedgerTrialBalance is the whole book netted by account, which is the one
// figure that has to be zero whatever has been posted.
type LedgerTrialBalance struct {
	PortfolioID string                `json:"portfolio_id,omitempty"`
	AsOf        string                `json:"as_of"`
	Accounts    []TrialBalanceAccount `json:"accounts"`
	Debits      money.Numeric         `json:"total_debits"`
	Credits     money.Numeric         `json:"total_credits"`
	Difference  money.Numeric         `json:"difference"`
	Balanced    bool                  `json:"balanced"`
}

// TrialBalanceAccount is one account's net position.
type TrialBalanceAccount struct {
	AccountCode string        `json:"account_code"`
	AccountName string        `json:"account_name"`
	AccountRole string        `json:"account_role"`
	Debits      money.Numeric `json:"debits"`
	Credits     money.Numeric `json:"credits"`
	Net         money.Numeric `json:"net"`
}

// DeriveTrialBalance is the proof the ledger holds together. Offered per
// portfolio and across the book, because both questions get asked: a client
// statement has to balance on its own, and so does the whole ledger.
func DeriveTrialBalance(portfolioID, asOf string) (*LedgerTrialBalance, error) {
	where := "l.value_date <= ?"
	args := []any{normaliseDate(asOf)}
	if strings.TrimSpace(portfolioID) != "" {
		where = "l.portfolio_id = ? AND " + where
		args = append([]any{portfolioID}, args...)
	}

	var rows []struct {
		AccountCode string
		Debits      string
		Credits     string
	}
	err := DB.Raw(fmt.Sprintf(`
		SELECT l.account_code,
		       COALESCE(SUM(CASE WHEN l.side='DEBIT'  THEN l.base_amount ELSE 0 END), 0)::text AS debits,
		       COALESCE(SUM(CASE WHEN l.side='CREDIT' THEN l.base_amount ELSE 0 END), 0)::text AS credits
		  FROM transaction_lines l
		 WHERE %s
		 GROUP BY l.account_code
		 ORDER BY l.account_code`, where), args...).Scan(&rows).Error
	if err != nil {
		return nil, err
	}

	balance := &LedgerTrialBalance{PortfolioID: portfolioID, AsOf: normaliseDate(asOf)}
	for _, row := range rows {
		debits, err := money.NumericFromString(row.Debits)
		if err != nil {
			return nil, err
		}
		credits, err := money.NumericFromString(row.Credits)
		if err != nil {
			return nil, err
		}
		account := TrialBalanceAccount{
			AccountCode: row.AccountCode,
			Debits:      debits.Money(),
			Credits:     credits.Money(),
			Net:         debits.Sub(credits).Money(),
		}
		if definition, err := ledgerAccount(row.AccountCode); err == nil {
			account.AccountName = definition.Name
			account.AccountRole = definition.AccountRole
		}
		balance.Accounts = append(balance.Accounts, account)
		balance.Debits = balance.Debits.Add(debits)
		balance.Credits = balance.Credits.Add(credits)
	}
	balance.Debits = balance.Debits.Money()
	balance.Credits = balance.Credits.Money()
	balance.Difference = balance.Debits.Sub(balance.Credits).Money()
	balance.Balanced = balance.Difference.IsZero()
	return balance, nil
}

func normaliseBasis(basis string) string {
	if strings.EqualFold(strings.TrimSpace(basis), BasisTradeDate) {
		return BasisTradeDate
	}
	return BasisSettlementDate
}

// positionDateColumn is which date a basis reads.
//
// The trade basis uses the line's own value date, which for a holding leg is
// the trade date — that is how the line was written. The settlement basis
// reads the header's settlement date, so a trade done but not settled is
// excluded until the money has actually moved.
func positionDateColumn(basis string) string {
	if basis == BasisTradeDate {
		return "l.value_date"
	}
	return "t.settlement_date"
}
