package services

import (
	"log/slog"
	"sort"
	"strings"

	"fundmanagementbackend/internal/models"
)

// Assets under management, on demand.
//
// An order is placed in whatever currency the instrument is denominated in —
// KES, USD, GBP or EUR — and a portfolio's own currency need not match every
// order raised against it. A total that adds those numbers together with the
// currency label ignored is not a total, it is a coincidence: this file is
// the one place that conversion happens, so every screen that shows AUM or
// an asset-class split agrees with every other, and moves as the published
// rate moves rather than sitting at whatever figure was typed in once and
// never touched again.

// approvedOrderAmount is one portfolio's approved-order total in one asset
// class and one currency — the raw material every AUM and allocation figure
// in the app is built from.
type approvedOrderAmount struct {
	PortfolioID string  `gorm:"column:portfolio_id"`
	AssetClass  string  `gorm:"column:asset_class"`
	Currency    string  `gorm:"column:currency"`
	Amount      float64 `gorm:"column:amount"`
}

// fetchApprovedOrderAmounts is the book, or one portfolio's slice of it, in
// its rawest useful shape: approved money, by class and by currency, not yet
// converted or summed. Pass "" for the whole book.
//
// A sukuk counts at its face value here, like every other class counts at
// its own Amount: the nominal is the position, and the premium or discount
// and the accrued profit paid on top of it are matters for the ledger (the
// clean value is carried at 1230, the accrued at 1310), not for what the
// book says is held in sukuk.
func fetchApprovedOrderAmounts(portfolioID string) ([]approvedOrderAmount, error) {
	query := DB.Model(&models.Order{}).
		Select("portfolio_id, COALESCE(NULLIF(asset_class, ''), 'Unclassified') AS asset_class, "+
			"COALESCE(NULLIF(currency, ''), ?) AS currency, COALESCE(SUM(amount), 0) AS amount", baseCurrency).
		Where("status = ?", OrderApproved).
		Group("portfolio_id, asset_class, currency")
	if portfolioID != "" {
		query = query.Where("portfolio_id = ?", portfolioID)
	}
	var rows []approvedOrderAmount
	if err := query.Scan(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// kesRates is shillings per unit for every currency CBK publishes, fetched
// once so converting many rows never requeries per row.
func kesRates() (map[string]float64, error) {
	set, err := GetExchangeRates()
	if err != nil {
		return nil, err
	}
	rates := make(map[string]float64, len(set.Rates))
	for _, rate := range set.Rates {
		rates[rate.Currency] = rate.KESPerUnit
	}
	return rates, nil
}

// toUSD converts one figure into US dollars — the currency the book is kept
// in. See convertCurrency: this is that, fixed to the base as its target.
func toUSD(amount float64, currency string, rates map[string]float64) float64 {
	return convertCurrency(amount, currency, baseCurrency, rates)
}

// convertCurrency moves one figure from one currency into another — a
// placement's own currency into a portfolio's, say, where the two need not
// match. CBK quotes every currency against the shilling, never directly
// against each other, so this crosses through it: the source's own
// KES-per-unit rate divided by the target's. Converting a currency into
// itself is a no-op without needing a rate for it at all, which matters for
// the base currency: CBK has no reason to publish a rate against itself.
//
// A currency CBK has not priced today — the rate table not yet seeded, one
// this system does not track, or the target's own rate being unavailable —
// is carried through unconverted rather than dropped: a visibly approximate
// total beats one that silently omits a whole placement.
func convertCurrency(amount float64, currency, target string, rates map[string]float64) float64 {
	currency = strings.ToUpper(strings.TrimSpace(currency))
	target = strings.ToUpper(strings.TrimSpace(target))
	if currency == "" || currency == target {
		return amount
	}
	kesPerTarget, ok := rates[target]
	if !ok || kesPerTarget <= 0 {
		slog.Warn("No exchange rate on file for the target currency; amount carried unconverted",
			"currency", currency, "target", target, "amount", amount)
		return amount
	}
	if rate, ok := rates[currency]; ok && rate > 0 {
		return amount * rate / kesPerTarget
	}
	slog.Warn("No exchange rate on file; amount carried unconverted",
		"currency", currency, "target", target, "amount", amount)
	return amount
}

// investedFromOrders sums one portfolio's already-loaded orders — the shape
// GetPortfolio hands back, with Orders preloaded — rather than requerying:
// each approved order converted from its own currency to USD and summed.
// This is the invested half of AUM; see bookAUM for the whole of it, cash
// included.
func investedFromOrders(orders []models.Order, rates map[string]float64) float64 {
	var total float64
	for _, order := range orders {
		if order.Status != OrderApproved {
			continue
		}
		total += toUSD(order.Amount, order.Currency, rates)
	}
	return total
}

// investedByPortfolio is every portfolio's approved placements, converted to
// USD and summed per portfolio — the invested half of AUM, before its cash
// balance is added. See bookAUM.
func investedByPortfolio(rows []approvedOrderAmount, rates map[string]float64) map[string]float64 {
	totals := make(map[string]float64, len(rows))
	for _, row := range rows {
		totals[row.PortfolioID] += toUSD(row.Amount, row.Currency, rates)
	}
	return totals
}

// bookAUM is the live, FX-converted picture of the whole book. AUM is what
// the client placed — converted to USD at today's rate, so it moves with FX
// even when nothing else changes. Cash is what AUM has not yet been put to
// work as: placed, less whatever approved orders have actually deployed.
// Everywhere in the app that shows "AUM" or "cash balance" means these — this
// is the one place they are worked out, so every screen agrees on them.
type bookAUM struct {
	// ByPortfolio is each portfolio's own AUM — its placement amount,
	// converted to USD — in USD.
	ByPortfolio map[string]float64
	// CashByPortfolio is each portfolio's own cash balance, in USD: AUM less
	// whatever it has invested via approved orders. Negative means approved
	// orders exceed what was ever placed — a reconciliation problem worth
	// surfacing, not a figure to clamp away.
	CashByPortfolio map[string]float64
	// Invested is the book-wide total placed via approved orders.
	Invested float64
	// Cash is the book-wide total sitting uninvested: total AUM less total
	// invested.
	Cash float64
	// OrderAmounts is the raw approved-order rows this was built from, kept
	// so a caller that also needs the asset-class split does not requery.
	OrderAmounts []approvedOrderAmount
	// Rates is the KES-per-unit table this was converted with, kept for the
	// same reason.
	Rates map[string]float64
}

// Total is what "Assets Under Management" means: every portfolio's own AUM,
// summed.
func (b *bookAUM) Total() float64 {
	var total float64
	for _, aum := range b.ByPortfolio {
		total += aum
	}
	return total
}

// computeBookAUM is the live AUM of the whole book, worked out fresh from
// each portfolio's placement amount and its approved orders — never a figure
// recorded once and left to go stale.
func computeBookAUM() (*bookAUM, error) {
	orderAmounts, err := fetchApprovedOrderAmounts("")
	if err != nil {
		return nil, err
	}
	rates, err := kesRates()
	if err != nil {
		return nil, err
	}
	invested := investedByPortfolio(orderAmounts, rates)

	var portfolios []struct {
		ID              string  `gorm:"column:id"`
		Currency        string  `gorm:"column:currency"`
		PlacementAmount float64 `gorm:"column:placement_amount"`
	}
	if err := DB.Model(&models.Portfolio{}).
		Select("id, currency, placement_amount").
		Scan(&portfolios).Error; err != nil {
		return nil, err
	}

	book := &bookAUM{
		ByPortfolio:     make(map[string]float64, len(portfolios)),
		CashByPortfolio: make(map[string]float64, len(portfolios)),
		OrderAmounts:    orderAmounts,
		Rates:           rates,
	}
	for _, portfolio := range portfolios {
		aumUSD := toUSD(portfolio.PlacementAmount, portfolio.Currency, rates)
		investedUSD := invested[portfolio.ID]
		cashUSD := aumUSD - investedUSD
		book.ByPortfolio[portfolio.ID] = aumUSD
		book.CashByPortfolio[portfolio.ID] = cashUSD
		book.Invested += investedUSD
		book.Cash += cashUSD
	}
	return book, nil
}

// CustodianCashBalance is one custodian's share of the book's uninvested
// cash: every portfolio it holds, summed from the live cash balance (see
// bookAUM) rather than a figure recorded on the custodian itself.
type CustodianCashBalance struct {
	CustodianID string  `json:"custodian_id"`
	Custodian   string  `json:"custodian"`
	AmountKES   float64 `json:"amount_kes"`
}

// custodianCashBalances splits the book's uninvested cash by the custodian
// each portfolio names, largest first. A portfolio with no custodian on file
// is grouped under "Unassigned".
func custodianCashBalances() ([]CustodianCashBalance, error) {
	book, err := computeBookAUM()
	if err != nil {
		return nil, err
	}

	var portfolios []struct {
		ID          string  `gorm:"column:id"`
		CustodianID *string `gorm:"column:custodian_id"`
		Custodian   string  `gorm:"column:custodian"`
	}
	if err := DB.Model(&models.Portfolio{}).
		Select("id, custodian_id, custodian").
		Scan(&portfolios).Error; err != nil {
		return nil, err
	}

	totals := map[string]float64{}
	names := map[string]string{}
	order := []string{}
	for _, portfolio := range portfolios {
		key := ""
		if portfolio.CustodianID != nil {
			key = *portfolio.CustodianID
		}
		name := "Unassigned"
		if strings.TrimSpace(portfolio.Custodian) != "" {
			name = portfolio.Custodian
		}
		if _, seen := names[key]; !seen {
			order = append(order, key)
		}
		names[key] = name
		totals[key] += book.CashByPortfolio[portfolio.ID]
	}

	balances := make([]CustodianCashBalance, 0, len(order))
	for _, key := range order {
		balances = append(balances, CustodianCashBalance{
			CustodianID: key,
			Custodian:   names[key],
			AmountKES:   round2(totals[key]),
		})
	}
	sort.Slice(balances, func(i, j int) bool { return balances[i].AmountKES > balances[j].AmountKES })
	return balances, nil
}

// assetClassTotals sums rows by asset class, in USD, ordered largest first —
// the book-wide split when rows cover every portfolio, or one portfolio's
// own split when they have already been narrowed to it.
func assetClassTotals(rows []approvedOrderAmount, rates map[string]float64) []AllocationSlice {
	totals := map[string]float64{}
	seen := map[string]bool{}
	order := []string{}
	for _, row := range rows {
		if !seen[row.AssetClass] {
			seen[row.AssetClass] = true
			order = append(order, row.AssetClass)
		}
		totals[row.AssetClass] += toUSD(row.Amount, row.Currency, rates)
	}
	slices := make([]AllocationSlice, 0, len(order))
	for _, class := range order {
		slices = append(slices, AllocationSlice{AssetClass: class, Amount: totals[class]})
	}
	sort.Slice(slices, func(i, j int) bool { return slices[i].Amount > slices[j].Amount })
	return slices
}
