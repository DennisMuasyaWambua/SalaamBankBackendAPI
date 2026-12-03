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

// isSukukClass matches the asset class the same way the income and
// management-fee mappings do, so a sukuk is valued, booked and charged on one
// consistent reading of what it is.
func isSukukClass(assetClass string) bool {
	return strings.Contains(strings.ToLower(strings.TrimSpace(assetClass)), "sukuk")
}

// orderAUMAmount is what one approved order contributes to assets under
// management, in the order's own currency.
//
// Every class counts at its own amount but one. A sukuk counts at its clean
// value — the price actually paid for the paper itself — rather than at its
// nominal: paper bought at 98 is 98 of assets under management, not 100, and
// the accrued profit bought from the seller is a receivable rather than a
// holding. The nominal stands in only where the order does not yet carry
// enough to price it, so an incompletely captured trade reads as its face
// value rather than dropping out of the book altogether.
func orderAUMAmount(order models.Order) float64 {
	if !isSukukClass(order.AssetClass) || !sukukPricingComplete(order) {
		return order.Amount
	}
	breakdown := computeSukukBreakdown(order)
	if breakdown.CleanValue <= 0 {
		return order.Amount
	}
	return round2(breakdown.CleanValue)
}

// fetchApprovedOrderAmounts is the book, or one portfolio's slice of it, in
// its rawest useful shape: approved money, by class and by currency, not yet
// converted or summed. Pass "" for the whole book.
//
// Everything but a sukuk is summed in the database, which is where summing
// belongs. A sukuk's clean value has to be derived from its own pricing — the
// basis it was quoted on, its coupon calendar, the accrual to the trade date
// — so those orders are read out and priced one by one; there are never many
// of them, and the alternative is a figure the pricing sheet disagrees with.
func fetchApprovedOrderAmounts(portfolioID string) ([]approvedOrderAmount, error) {
	query := DB.Model(&models.Order{}).
		Select("portfolio_id, COALESCE(NULLIF(asset_class, ''), 'Unclassified') AS asset_class, "+
			"COALESCE(NULLIF(currency, ''), ?) AS currency, COALESCE(SUM(amount), 0) AS amount", baseCurrency).
		Where("status = ?", OrderApproved).
		Where("COALESCE(asset_class, '') NOT ILIKE ?", "%sukuk%").
		Group("portfolio_id, asset_class, currency")
	if portfolioID != "" {
		query = query.Where("portfolio_id = ?", portfolioID)
	}
	var rows []approvedOrderAmount
	if err := query.Scan(&rows).Error; err != nil {
		return nil, err
	}

	sukukQuery := DB.Model(&models.Order{}).
		Where("status = ?", OrderApproved).
		Where("asset_class ILIKE ?", "%sukuk%")
	if portfolioID != "" {
		sukukQuery = sukukQuery.Where("portfolio_id = ?", portfolioID)
	}
	var sukuk []models.Order
	if err := sukukQuery.Find(&sukuk).Error; err != nil {
		return nil, err
	}

	// Priced individually, then folded into the same class/currency buckets
	// the aggregate above produced, so every caller downstream is unaware
	// that one class was worked out differently.
	byBucket := map[approvedOrderAmount]float64{}
	order := []approvedOrderAmount{}
	for _, holding := range sukuk {
		currency := strings.ToUpper(strings.TrimSpace(holding.Currency))
		if currency == "" {
			currency = baseCurrency
		}
		class := strings.TrimSpace(holding.AssetClass)
		if class == "" {
			class = "Unclassified"
		}
		bucket := approvedOrderAmount{
			PortfolioID: holding.PortfolioID, AssetClass: class, Currency: currency,
		}
		if _, seen := byBucket[bucket]; !seen {
			order = append(order, bucket)
		}
		byBucket[bucket] += orderAUMAmount(holding)
	}
	for _, bucket := range order {
		bucket.Amount = round2(byBucket[bucket])
		rows = append(rows, bucket)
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
//
// Valued through orderAUMAmount, the same as the book-wide figure, so a
// portfolio opened on its own page never reads differently from the same
// portfolio inside the book's total.
func investedFromOrders(orders []models.Order, rates map[string]float64) float64 {
	var total float64
	for _, order := range orders {
		if order.Status != OrderApproved {
			continue
		}
		total += toUSD(orderAUMAmount(order), order.Currency, rates)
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
	// NetAccrued is profit earned but not yet received, less what is owed,
	// across every portfolio a client cutover has filled in — in USD. It is
	// the part of AUM that is neither invested nor cash.
	NetAccrued float64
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
		AccruedIncome   float64 `gorm:"column:accrued_income"`
		Payables        float64 `gorm:"column:payables"`
	}
	if err := DB.Model(&models.Portfolio{}).
		Select("id, currency, placement_amount, accrued_income, payables").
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
		// Cash is what was placed less what is invested — accrued income and
		// payables sit beside it, not inside it, so a cutover's accrued
		// profit never inflates cash and its payables never shrink it. AUM
		// is the whole of what the client owns net of what is owed.
		placedUSD := toUSD(portfolio.PlacementAmount, portfolio.Currency, rates)
		aumUSD := toUSD(portfolio.PlacementAmount+portfolio.AccruedIncome-portfolio.Payables, portfolio.Currency, rates)
		investedUSD := invested[portfolio.ID]
		cashUSD := placedUSD - investedUSD
		book.ByPortfolio[portfolio.ID] = aumUSD
		book.CashByPortfolio[portfolio.ID] = cashUSD
		book.Invested += investedUSD
		book.NetAccrued += toUSD(portfolio.AccruedIncome-portfolio.Payables, portfolio.Currency, rates)
		book.Cash += cashUSD
	}
	return book, nil
}

// CustodianCashBalance is one custodian bank's share of the book's cash:
// the closing balance of every custody cash account it holds, read straight
// off the Custody cash statement those accounts post to (see
// CashUniverseStatements) — not a figure derived from AUM and approved
// orders, which is a running total with no line-by-line record behind it
// and can disagree with what has actually been posted. Grouping the
// statements this way, rather than reading it off the portfolios' own
// custodian field, means a figure here is always exactly what its own
// statement, opened below it, adds up to.
type CustodianCashBalance struct {
	CustodianID string  `json:"custodian_id"`
	Custodian   string  `json:"custodian"`
	AmountKES   float64 `json:"amount_kes"`
	// Every custody account summed into AmountKES — what a reader follows
	// this figure through to, via GET /api/accounting/drilldown?accounts=,
	// to see every posting behind it. Converted at today's rate for the
	// figure above; the postings listed are each at the rate they were
	// actually struck at, so a currency that has moved since a posting
	// will not sum back to exactly the same total — the same gap Custody &
	// Reconciliation exists to catch, not a bug in either figure.
	AccountCodes []string `json:"account_codes"`
}

// custodianCashBalances splits the Cash segment's ledger by the bank each
// custody cash account belongs to (see custodianBankLabel), largest first —
// so "Cash by custodian" is always the sum of the Custody cash statements
// shown alongside it, not a second, independent running total that can
// drift from them. Takes the statements rather than building them itself,
// so a caller that already has them — AssetClassPlacements, for one — need
// not query the ledger twice for the same period.
//
// Each statement is now read in its own account's native currency (see
// BuildCashAccountStatement) rather than uniformly in the book's base
// currency, so a bank holding both a KES and a USD account — every one of
// them does — cannot simply have its statements' closing balances added:
// that would add unlike currencies together. Each is converted to USD
// first, at today's published rate, the same as every other figure this
// segment totals in it.
func custodianCashBalances(statements []CashAccountStatement) ([]CustodianCashBalance, error) {
	rates, err := kesRates()
	if err != nil {
		return nil, err
	}

	totals := map[string]float64{}
	codes := map[string][]string{}
	order := []string{}
	for _, statement := range statements {
		label := custodianBankLabel(statement.AccountCode)
		if label == "" {
			continue
		}
		if _, seen := totals[label]; !seen {
			order = append(order, label)
		}
		totals[label] += toUSD(statement.ClosingBalance, statement.Currency, rates)
		codes[label] = append(codes[label], statement.AccountCode)
	}

	balances := make([]CustodianCashBalance, 0, len(order))
	for _, label := range order {
		balances = append(balances, CustodianCashBalance{
			CustodianID:  label,
			Custodian:    label,
			AmountKES:    round2(totals[label]),
			AccountCodes: codes[label],
		})
	}
	sort.Slice(balances, func(i, j int) bool { return balances[i].AmountKES > balances[j].AmountKES })
	return balances, nil
}

// custodyCashTotalUSD is the investment universe's own answer to "how much
// cash is there": every custody cash account's closing balance, across
// every bank, converted to USD — custodianCashBalances' own total. Used
// wherever a figure needs to read what the custodian accounts actually
// hold rather than computeBookAUM's derived running total (AUM less what
// has been invested), which can run ahead of the ledger whenever a
// placement or receipt is recorded before its own cash movement is.
func custodyCashTotalUSD() (float64, error) {
	statements, err := CashUniverseStatements("", "", "", "")
	if err != nil {
		return 0, err
	}
	balances, err := custodianCashBalances(statements)
	if err != nil {
		return 0, err
	}
	total := 0.0
	for _, balance := range balances {
		total += balance.AmountKES
	}
	return round2(total), nil
}

// propertyAUMByPortfolio is every registered property's total value at
// acquisition (see propertyTotalValue), converted to USD at its own
// currency's published rate and bucketed by the portfolio that funded it —
// "" for a property that names none. TotalAUM, the property allocation
// slice and the AUM-by-custodian breakdown all fold this in (see
// BuildDashboardSummary), so the three agree with each other and with
// dashboardPropertyLines, which does the same per-property conversion for
// line-level detail.
//
// Summing acquisition_value straight in SQL, the way BuildPropertySummary
// does for its own KPI card, silently adds different currencies together
// once more than one property is on the register in a non-base currency;
// this converts each one first, the same as every other AUM figure in the
// app.
func propertyAUMByPortfolio(rates map[string]float64) (total float64, byPortfolio map[string]float64, err error) {
	var properties []models.Property
	if err := DB.Find(&properties).Error; err != nil {
		return 0, nil, err
	}
	byPortfolio = make(map[string]float64, len(properties))
	for _, property := range properties {
		currency := strings.ToUpper(strings.TrimSpace(property.Currency))
		if currency == "" {
			currency = baseCurrency
		}
		amountUSD := round2(toUSD(propertyTotalValue(property), currency, rates))
		total += amountUSD
		portfolioID := ""
		if property.PortfolioID != nil {
			portfolioID = *property.PortfolioID
		}
		byPortfolio[portfolioID] += amountUSD
	}
	return round2(total), byPortfolio, nil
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
