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

// toKES converts one figure into shillings. A currency CBK has not priced
// today — the rate table not yet seeded, or one this system does not track —
// is carried through unconverted rather than dropped: a visibly approximate
// total beats a dashboard that silently omits a whole placement.
func toKES(amount float64, currency string, rates map[string]float64) float64 {
	currency = strings.ToUpper(strings.TrimSpace(currency))
	if currency == "" || currency == baseCurrency {
		return amount
	}
	if rate, ok := rates[currency]; ok && rate > 0 {
		return amount * rate
	}
	slog.Warn("No exchange rate on file; amount carried unconverted into a KES total",
		"currency", currency, "amount", amount)
	return amount
}

// investedFromOrders sums one portfolio's already-loaded orders — the shape
// GetPortfolio hands back, with Orders preloaded — rather than requerying:
// each approved order converted from its own currency to KES and summed.
// This is the invested half of AUM; see bookAUM for the whole of it, cash
// included.
func investedFromOrders(orders []models.Order, rates map[string]float64) float64 {
	var total float64
	for _, order := range orders {
		if order.Status != OrderApproved {
			continue
		}
		total += toKES(order.Amount, order.Currency, rates)
	}
	return total
}

// investedByPortfolio is every portfolio's approved placements, converted to
// KES and summed per portfolio — the invested half of AUM, before its cash
// balance is added. See bookAUM.
func investedByPortfolio(rows []approvedOrderAmount, rates map[string]float64) map[string]float64 {
	totals := make(map[string]float64, len(rows))
	for _, row := range rows {
		totals[row.PortfolioID] += toKES(row.Amount, row.Currency, rates)
	}
	return totals
}

// bookAUM is the live, FX-converted picture of the whole book: what has
// actually been placed via approved orders, plus whatever cash sits
// uninvested. Everywhere in the app that shows "AUM" means their sum — this
// is the one place that sum is worked out, so every screen agrees on it.
type bookAUM struct {
	// ByPortfolio is each portfolio's own AUM — invested plus its own cash —
	// in KES.
	ByPortfolio map[string]float64
	// CashByPortfolio is each portfolio's own cash balance alone, in KES —
	// the uninvested half of ByPortfolio, for a screen that shows cash on its
	// own rather than folded into AUM.
	CashByPortfolio map[string]float64
	// Invested is the book-wide total placed via approved orders.
	Invested float64
	// Cash is the book-wide total sitting uninvested, each portfolio's own
	// cash_balance converted from its own currency.
	Cash float64
	// OrderAmounts is the raw approved-order rows this was built from, kept
	// so a caller that also needs the asset-class split does not requery.
	OrderAmounts []approvedOrderAmount
	// Rates is the KES-per-unit table this was converted with, kept for the
	// same reason.
	Rates map[string]float64
}

// Total is what "Assets Under Management" means: invested plus cash.
func (b *bookAUM) Total() float64 { return b.Invested + b.Cash }

// computeBookAUM is the live AUM of the whole book, worked out fresh from
// approved orders and each portfolio's cash balance — never a figure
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
		ID       string  `gorm:"column:id"`
		Currency string  `gorm:"column:currency"`
		Cash     float64 `gorm:"column:cash_balance"`
	}
	if err := DB.Model(&models.Portfolio{}).
		Select("id, currency, cash_balance").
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
		cashKES := toKES(portfolio.Cash, portfolio.Currency, rates)
		book.CashByPortfolio[portfolio.ID] = cashKES
		book.Cash += cashKES
		book.Invested += invested[portfolio.ID]
		book.ByPortfolio[portfolio.ID] = invested[portfolio.ID] + cashKES
	}
	return book, nil
}

// assetClassTotals sums rows by asset class, in KES, ordered largest first —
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
		totals[row.AssetClass] += toKES(row.Amount, row.Currency, rates)
	}
	slices := make([]AllocationSlice, 0, len(order))
	for _, class := range order {
		slices = append(slices, AllocationSlice{AssetClass: class, Amount: totals[class]})
	}
	sort.Slice(slices, func(i, j int) bool { return slices[i].Amount > slices[j].Amount })
	return slices
}
