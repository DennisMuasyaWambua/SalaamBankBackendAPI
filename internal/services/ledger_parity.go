package services

// The cutover gate: does the ledger agree with the book the system runs on?
//
// docs/GAP_ANALYSIS.md §6 step 2 and docs/PHASE_3_4_SPEC.md §7.2 F4. The plan
// is a strangler: the ledger is built alongside what exists, both are kept,
// and the readers only move over once something has demonstrated the two
// agree for twenty consecutive business days. This file is that something.
//
// Read-only. A comparison must never be able to be the thing that broke what
// it was measuring.
//
// Three sources, and getting them straight is most of the work:
//
//	stored columns   portfolios.aum and portfolios.cash_balance, written when
//	                 events happen. PortfolioSummary calls the cash one stale
//	                 and no longer reads it, so these are shown for drift only
//	                 and nothing is gated on them.
//	order-implied    the sum of approved order amounts, per currency. This is
//	                 what the application actually displays today, because
//	                 PortfolioSummary computes AUM from the placement and cash
//	                 as the residual after orders.
//	ledger-derived   the cost base the posted entries replay to.
//
// The gate compares the last two, per currency. An earlier version of this
// file compared the ledger against PortfolioSummary.AUM less its CashBalance
// — which is itself the order-derived figure, so the comparison was
// tautological and passed by construction. Comparing against the orders table
// directly is what makes a disagreement mean something: the ledger is built
// from posted entries, the orders are the source records those entries were
// migrated from, and a difference says the migration missed something or
// counted it twice.
//
// Per currency, not converted. A portfolio holding KES and USD orders has two
// answers, and translating them into one at today's rate would make the
// comparison move whenever the rate did, which says nothing about whether the
// ledger is right.

import (
	"fmt"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"
	"fundmanagementbackend/internal/money"
)

// ParityCurrencyLine is one currency's comparison within a portfolio.
type ParityCurrencyLine struct {
	Currency string `json:"currency"`
	// The sum of approved order amounts in this currency: the source records
	// the ledger was migrated from, and what the application displays.
	OrderImplied money.Numeric `json:"order_implied"`
	// What the ledger's posted entries replay to.
	DerivedInvested money.Numeric `json:"derived_invested"`
	Difference      money.Numeric `json:"difference"`
	DerivedCash     money.Numeric `json:"derived_cash"`
	Matched         bool          `json:"matched"`
}

// ParityLine is one portfolio.
type ParityLine struct {
	PortfolioID   string `json:"portfolio_id"`
	PortfolioName string `json:"portfolio_name"`
	BaseCurrency  string `json:"base_currency"`

	// The raw columns, shown so their drift is visible. Nothing is gated on
	// them: the application has already stopped reading the cash one.
	StoredAUM  money.Numeric `json:"stored_aum"`
	StoredCash money.Numeric `json:"stored_cash"`

	Currencies []ParityCurrencyLine `json:"currencies"`

	// A portfolio with nothing in the ledger is not a disagreement — it is
	// one the migration has not reached. Counted apart, or the gate would
	// look broken for as long as the migration runs.
	InLedger bool   `json:"in_ledger"`
	Matched  bool   `json:"matched"`
	Reason   string `json:"reason,omitempty"`
}

// ParityReport is one run.
type ParityReport struct {
	AsOf           string    `json:"as_of"`
	RanAt          time.Time `json:"ran_at"`
	Portfolios     int       `json:"portfolios"`
	Matched        int       `json:"matched"`
	Exceptions     int       `json:"exceptions"`
	NotYetMigrated int       `json:"not_yet_migrated"`
	// True only when every migrated portfolio agrees and at least one has
	// been migrated. A report over an empty ledger must not read as a pass:
	// that is how a migration gets signed off before it has run.
	Clean bool         `json:"clean"`
	Lines []ParityLine `json:"lines"`
}

// parityTolerance absorbs the cent of rounding between the legacy float64
// columns and the decimal ledger. Anything larger is a disagreement.
var parityTolerance = mustNumeric("0.01")

// CompareDerivedToLegacy reads every portfolio across the three sources.
//
// Returns a line per portfolio rather than a verdict, because the question a
// migration asks is never "does it match" but "which ones do not, and by how
// much" — a single boolean would have to be investigated from scratch every
// time it went false.
func CompareDerivedToLegacy(asOf string) (*ParityReport, error) {
	if strings.TrimSpace(asOf) == "" {
		asOf = time.Now().Format(dateLayout)
	}
	asOf = normaliseDate(asOf)

	// The raw rows, not PortfolioSummary: the summary computes its figures
	// from the orders, which is one of the things being compared.
	var portfolios []models.Portfolio
	if err := DB.Order("name").Find(&portfolios).Error; err != nil {
		return nil, err
	}

	ordersByPortfolio, err := approvedOrderAmountsByCurrency()
	if err != nil {
		return nil, err
	}

	report := &ParityReport{AsOf: asOf, RanAt: time.Now(), Portfolios: len(portfolios)}

	for _, portfolio := range portfolios {
		line := ParityLine{
			PortfolioID:   portfolio.ID,
			PortfolioName: portfolio.Name,
			BaseCurrency:  strings.ToUpper(strings.TrimSpace(portfolio.Currency)),
			StoredAUM:     money.NumericFromFloat(portfolio.AUM).Money(),
			StoredCash:    money.NumericFromFloat(portfolio.CashBalance).Money(),
		}

		derivedInvested, derivedCash, inLedger, err := derivedByCurrency(portfolio.ID, asOf)
		if err != nil {
			return nil, err
		}
		line.InLedger = inLedger

		// Every currency either side: one the orders name, one the ledger
		// holds. A currency in the ledger that no order explains is as much a
		// disagreement as a figure that differs.
		currencies := map[string]bool{}
		for currency := range ordersByPortfolio[portfolio.ID] {
			currencies[currency] = true
		}
		for currency := range derivedInvested {
			currencies[currency] = true
		}
		for currency := range derivedCash {
			currencies[currency] = true
		}

		allMatched := true
		for _, currency := range sortedKeys(currencies) {
			ordered := ordersByPortfolio[portfolio.ID][currency]
			derived := derivedInvested[currency]
			difference := ordered.Sub(derived).Money()
			matched := within(difference)
			if !matched {
				allMatched = false
			}
			line.Currencies = append(line.Currencies, ParityCurrencyLine{
				Currency:        currency,
				OrderImplied:    ordered.Money(),
				DerivedInvested: derived.Money(),
				Difference:      difference,
				DerivedCash:     derivedCash[currency].Money(),
				Matched:         matched,
			})
		}

		switch {
		case !inLedger:
			report.NotYetMigrated++
			line.Reason = "No ledger entries yet — the migration has not reached this portfolio"
		case allMatched:
			line.Matched = true
			report.Matched++
		default:
			report.Exceptions++
			line.Reason = parityReason(line)
		}
		report.Lines = append(report.Lines, line)
	}

	report.Clean = report.Exceptions == 0 && report.Matched > 0
	return report, nil
}

// approvedOrderAmountsByCurrency is the source records, per portfolio and
// currency, unconverted.
func approvedOrderAmountsByCurrency() (map[string]map[string]money.Numeric, error) {
	var rows []struct {
		PortfolioID string
		Currency    string
		Total       string
	}
	err := DB.Raw(`
		SELECT portfolio_id, upper(currency) AS currency, SUM(amount)::text AS total
		  FROM orders
		 WHERE status = ?
		 GROUP BY portfolio_id, upper(currency)`, OrderApproved).Scan(&rows).Error
	if err != nil {
		return nil, err
	}

	byPortfolio := map[string]map[string]money.Numeric{}
	for _, row := range rows {
		total, err := money.NumericFromString(row.Total)
		if err != nil {
			return nil, err
		}
		if byPortfolio[row.PortfolioID] == nil {
			byPortfolio[row.PortfolioID] = map[string]money.Numeric{}
		}
		byPortfolio[row.PortfolioID][row.Currency] = total
	}
	return byPortfolio, nil
}

// derivedByCurrency is what the ledger holds, per currency.
//
// Invested is cost base, not market value: the figure it is compared against
// is an order amount, which is also a cost. Comparing a cost against a
// valuation would diverge the moment a price moved and say nothing about
// whether the migration is sound.
func derivedByCurrency(portfolioID, asOf string) (
	invested map[string]money.Numeric, cash map[string]money.Numeric, inLedger bool, err error) {

	invested = map[string]money.Numeric{}
	cash = map[string]money.Numeric{}

	var lines int64
	if err = DB.Model(&models.TransactionLine{}).
		Where("portfolio_id = ?", portfolioID).Count(&lines).Error; err != nil {
		return
	}
	if lines == 0 {
		return invested, cash, false, nil
	}
	inLedger = true

	// Cost base per currency, straight off the holding lines: the position
	// replay groups by security, and what is wanted here is the currency.
	var holdings []struct {
		Currency string
		Total    string
	}
	err = DB.Raw(`
		SELECT currency,
		       COALESCE(SUM(CASE WHEN side = 'DEBIT' THEN amount ELSE -amount END), 0)::text AS total
		  FROM transaction_lines
		 WHERE portfolio_id = ? AND account_role = ? AND value_date <= ?
		 GROUP BY currency`,
		portfolioID, models.RoleHolding, asOf).Scan(&holdings).Error
	if err != nil {
		return
	}
	for _, holding := range holdings {
		var total money.Numeric
		if total, err = money.NumericFromString(holding.Total); err != nil {
			return
		}
		invested[strings.ToUpper(holding.Currency)] = total
	}

	balances, err := DeriveCash(portfolioID, asOf, BasisSettlementDate)
	if err != nil {
		return
	}
	for _, balance := range balances {
		cash[balance.Currency] = balance.Settled
	}
	return
}

func parityReason(line ParityLine) string {
	reasons := []string{}
	for _, currency := range line.Currencies {
		if currency.Matched {
			continue
		}
		direction := "more than"
		if currency.Difference.IsNegative() {
			direction = "less than"
		}
		reasons = append(reasons, fmt.Sprintf(
			"in %s the approved orders total %s %s the ledger derives (%s against %s)",
			currency.Currency, direction,
			currency.Difference.Abs().StringFixed(money.PresentScale),
			currency.OrderImplied.StringFixed(money.PresentScale),
			currency.DerivedInvested.StringFixed(money.PresentScale)))
	}
	return strings.Join(reasons, "; ")
}

func within(difference money.Numeric) bool {
	return difference.Abs().Cmp(parityTolerance) <= 0
}

func sortedKeys(set map[string]bool) []string {
	keys := make([]string, 0, len(set))
	for key := range set {
		keys = append(keys, key)
	}
	for i := 1; i < len(keys); i++ {
		for j := i; j > 0 && keys[j] < keys[j-1]; j-- {
			keys[j], keys[j-1] = keys[j-1], keys[j]
		}
	}
	return keys
}

// mustNumeric is for literals in this file, which cannot fail to parse.
func mustNumeric(value string) money.Numeric {
	parsed, err := money.NumericFromString(value)
	if err != nil {
		panic("services: bad numeric literal " + value)
	}
	return parsed
}

/* ---- Projecting the derived figures back ------------------------------- */

// ProjectLegacyBalances writes the ledger's figures into the stored columns.
//
// The last step of the migration, and off by default. Until the comparison
// has been clean for twenty business days the stored columns are the record
// and the ledger is the challenger; after cutover the relationship inverts,
// and this is what keeps the older readers working without rewriting them —
// the columns become a projection rather than a record.
//
// Only portfolios the ledger holds entries for are touched, and only in the
// portfolio's own base currency: a portfolio holding two currencies cannot be
// collapsed into one stored column honestly, so it is reported and skipped
// rather than converted at a rate that would make the figure drift daily.
func ProjectLegacyBalances(maker, checker *models.User, asOf string,
	portfolioIDs []string, commit bool) (*BackfillReport, error) {

	if maker == nil || checker == nil || maker.ID == checker.ID {
		return nil, Forbidden("Projecting the ledger onto the stored columns needs two people")
	}

	report, err := CompareDerivedToLegacy(asOf)
	if err != nil {
		return nil, err
	}

	wanted := map[string]bool{}
	for _, id := range portfolioIDs {
		wanted[id] = true
	}

	out := &BackfillReport{Committed: commit, RanAt: time.Now()}
	for _, line := range report.Lines {
		if !line.InLedger {
			continue
		}
		if len(wanted) > 0 && !wanted[line.PortfolioID] {
			continue
		}
		if len(line.Currencies) > 1 {
			out.Skipped++
			out.Problems = append(out.Problems, BackfillSkip{
				OrderID: line.PortfolioID,
				Reason: fmt.Sprintf(
					"%s holds %d currencies; one stored column cannot carry them honestly",
					line.PortfolioName, len(line.Currencies)),
			})
			continue
		}
		if len(line.Currencies) == 0 {
			continue
		}

		figures := line.Currencies[0]
		aum := figures.DerivedInvested.Add(figures.DerivedCash).Money()
		entry := BackfillEntry{
			PortfolioID: line.PortfolioID,
			Currency:    figures.Currency,
			Cost:        aum,
			TradeDate:   report.AsOf,
		}
		if !commit {
			out.Entries = append(out.Entries, entry)
			continue
		}

		err := DB.Model(&models.Portfolio{}).Where("id = ?", line.PortfolioID).
			Updates(map[string]any{
				"aum":          aum.Float(),
				"cash_balance": figures.DerivedCash.Float(),
			}).Error
		if err != nil {
			return out, err
		}
		out.Posted++
		out.Entries = append(out.Entries, entry)
		RecordAuditChange(maker, AuditModuleAccounting,
			"Projected the ledger onto the stored balances", line.PortfolioName,
			"aum_and_cash",
			map[string]string{
				"aum":  line.StoredAUM.StringFixed(money.PresentScale),
				"cash": line.StoredCash.StringFixed(money.PresentScale),
			},
			map[string]string{
				"aum":  aum.StringFixed(money.PresentScale),
				"cash": figures.DerivedCash.StringFixed(money.PresentScale),
			})
	}
	return out, nil
}
