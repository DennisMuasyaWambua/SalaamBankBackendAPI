package services

import (
	"sort"
	"strings"

	"fundmanagementbackend/internal/models"
)

// Drilling into the executive dashboard.
//
// Every figure on the dashboard is already read live off the book rather
// than recorded once and left to go stale (see aum.go's bookAUM) — so a
// drilldown here does not compute anything new either. It reruns the same
// portfolio and order queries BuildDashboardSummary did, and simply hands
// back the rows instead of their sum, which is what "where is this number
// coming from" asks for.

// DashboardDrilldownLine is one portfolio or one approved order behind a
// dashboard figure.
type DashboardDrilldownLine struct {
	PortfolioID   string  `json:"portfolio_id"`
	PortfolioName string  `json:"portfolio_name"`
	ClientID      string  `json:"client_id,omitempty"`
	ClientName    string  `json:"client_name,omitempty"`
	Custodian     string  `json:"custodian,omitempty"`
	OrderID       string  `json:"order_id,omitempty"`
	OrderNumber   string  `json:"order_number,omitempty"`
	AssetClass    string  `json:"asset_class,omitempty"`
	Currency      string  `json:"currency"`
	// Amount is in the row's own currency; AmountUSD is what it contributes
	// to the figure above it, converted at today's published rate — the
	// same conversion aum.go's toUSD does, never a second one of its own.
	Amount    float64 `json:"amount"`
	AmountUSD float64 `json:"amount_usd"`
}

// DashboardDrilldown is what made up one figure on the executive dashboard.
type DashboardDrilldown struct {
	Metric string                    `json:"metric"`
	Value  string                    `json:"value,omitempty"`
	Label  string                    `json:"label"`
	Total  float64                   `json:"total"`
	Lines  []DashboardDrilldownLine  `json:"lines"`
}

type dashboardPortfolioMeta struct {
	Name        string
	ClientID    string
	ClientName  string
	Custodian   string
	CustodianID string
	Currency    string
}

func dashboardPortfolioMetaLookup() (map[string]dashboardPortfolioMeta, error) {
	var portfolios []models.Portfolio
	if err := DB.Find(&portfolios).Error; err != nil {
		return nil, err
	}
	clientNames, err := clientNameLookup()
	if err != nil {
		return nil, err
	}

	meta := make(map[string]dashboardPortfolioMeta, len(portfolios))
	for _, portfolio := range portfolios {
		custodianID := ""
		if portfolio.CustodianID != nil {
			custodianID = *portfolio.CustodianID
		}
		custodian := strings.TrimSpace(portfolio.Custodian)
		if custodian == "" {
			custodian = "Unassigned"
		}
		meta[portfolio.ID] = dashboardPortfolioMeta{
			Name:        portfolio.Name,
			ClientID:    portfolio.ClientID,
			ClientName:  clientNames[portfolio.ClientID],
			Custodian:   custodian,
			CustodianID: custodianID,
			Currency:    portfolio.Currency,
		}
	}
	return meta, nil
}

// sortDashboardLines puts the largest contribution first, the order every
// dashboard list reads best in.
func sortDashboardLines(lines []DashboardDrilldownLine) {
	sort.SliceStable(lines, func(i, j int) bool {
		if lines[i].AmountUSD != lines[j].AmountUSD {
			return lines[i].AmountUSD > lines[j].AmountUSD
		}
		return lines[i].PortfolioName < lines[j].PortfolioName
	})
}

// BuildDashboardDrilldown lists the rows behind one figure on the executive
// dashboard. metric names which figure; value narrows it further where the
// figure is itself a breakdown (an asset class, a custodian).
func BuildDashboardDrilldown(metric, value string) (*DashboardDrilldown, error) {
	metric = strings.ToLower(strings.TrimSpace(metric))
	value = strings.TrimSpace(value)

	book, err := computeBookAUM()
	if err != nil {
		return nil, err
	}
	meta, err := dashboardPortfolioMetaLookup()
	if err != nil {
		return nil, err
	}

	switch metric {
	case "total_aum":
		return dashboardAUMDrilldown(book, meta)
	case "invested":
		return dashboardInvestedDrilldown(book, meta, "")
	case "cash":
		return dashboardCashDrilldown(book, meta)
	case "accrued":
		return dashboardAccruedDrilldown(book, meta)
	case "allocation":
		if value == "" {
			return nil, BadRequest("allocation drilldown needs an asset class")
		}
		return dashboardAllocationDrilldown(book, meta, value)
	case "custodian":
		if value == "" {
			return nil, BadRequest("custodian drilldown needs a custodian")
		}
		return dashboardCustodianDrilldown(book, meta, value)
	default:
		return nil, BadRequest("unknown dashboard metric: " + metric)
	}
}

// dashboardAUMDrilldown: every portfolio's own placement, converted — the
// rows bookAUM.ByPortfolio sums into Total AUM — plus every registered
// property, which BuildDashboardSummary folds into TotalAUM the same way
// (property is never placed through an order, so it sits outside the
// portfolio placements book.ByPortfolio sums).
func dashboardAUMDrilldown(book *bookAUM, meta map[string]dashboardPortfolioMeta) (*DashboardDrilldown, error) {
	lines := make([]DashboardDrilldownLine, 0, len(book.ByPortfolio))
	var total float64
	for portfolioID, aumUSD := range book.ByPortfolio {
		info := meta[portfolioID]
		amountUSD := round2(aumUSD)
		total += amountUSD
		lines = append(lines, DashboardDrilldownLine{
			PortfolioID: portfolioID, PortfolioName: info.Name,
			ClientID: info.ClientID, ClientName: info.ClientName,
			Custodian: info.Custodian, Currency: info.Currency,
			AmountUSD: amountUSD,
		})
	}

	propertyLines, propertyTotal, propertyClass, err := dashboardPropertyLines(book, meta)
	if err != nil {
		return nil, err
	}
	lines = append(lines, propertyLines...)
	total += propertyTotal

	sortDashboardLines(lines)
	label := "Every portfolio's own placement, converted to USD at today's published rate."
	if propertyClass != "" {
		label += " Property is carried at its acquisition value, the same as every other slice of this total."
	}
	return &DashboardDrilldown{
		Metric: "total_aum", Label: label, Total: round2(total), Lines: lines,
	}, nil
}

// dashboardPropertyLines is every registered property, converted to USD at
// its total value at acquisition (see propertyTotalValue) — the same
// figure BuildDashboardSummary adds to TotalAUM and to the allocation
// slice named by the register's own property class. Returns an empty slice
// and a blank class name where the register has no property class, or
// nothing is registered under it.
func dashboardPropertyLines(book *bookAUM, meta map[string]dashboardPortfolioMeta) (
	[]DashboardDrilldownLine, float64, string, error) {

	classes, err := ListAssetClasses(false)
	if err != nil {
		return nil, 0, "", err
	}
	propertyClass := ""
	for _, class := range classes {
		if isPropertyAssetClass(class.Name) {
			propertyClass = class.Name
			break
		}
	}
	if propertyClass == "" {
		return nil, 0, "", nil
	}

	var properties []models.Property
	if err := DB.Find(&properties).Error; err != nil {
		return nil, 0, "", err
	}
	lines := make([]DashboardDrilldownLine, 0, len(properties))
	var total float64
	for _, property := range properties {
		portfolioID := ""
		// A property that names no portfolio still has to land under some
		// custodian bucket, the same "Unassigned" one a portfolio with no
		// custodian falls into (see BuildDashboardSummary), or it vanishes
		// from every custodian-grouped view while still counting toward
		// TotalAUM.
		info := dashboardPortfolioMeta{Custodian: "Unassigned"}
		if property.PortfolioID != nil {
			portfolioID = *property.PortfolioID
			info = meta[portfolioID]
		}
		currency := strings.ToUpper(strings.TrimSpace(property.Currency))
		if currency == "" {
			currency = baseCurrency
		}
		totalValue := propertyTotalValue(property)
		amountUSD := round2(toUSD(totalValue, currency, book.Rates))
		total += amountUSD
		lines = append(lines, DashboardDrilldownLine{
			PortfolioID: portfolioID, PortfolioName: info.Name,
			ClientID: info.ClientID, ClientName: info.ClientName, Custodian: info.Custodian,
			OrderNumber: property.Reference, AssetClass: propertyClass,
			Currency: currency, Amount: totalValue, AmountUSD: amountUSD,
		})
	}
	return lines, round2(total), propertyClass, nil
}

// dashboardInvestedDrilldown: every approved order, which is what
// bookAUM.Invested sums. Pass an asset class to narrow it to one.
func dashboardInvestedDrilldown(book *bookAUM, meta map[string]dashboardPortfolioMeta,
	assetClass string) (*DashboardDrilldown, error) {

	var orders []models.Order
	query := DB.Where("status = ?", OrderApproved)
	if assetClass != "" {
		query = query.Where("COALESCE(NULLIF(asset_class, ''), 'Unclassified') = ?", assetClass)
	}
	if err := query.Find(&orders).Error; err != nil {
		return nil, err
	}

	lines := make([]DashboardDrilldownLine, 0, len(orders))
	var total float64
	for _, order := range orders {
		info := meta[order.PortfolioID]
		currency := strings.ToUpper(strings.TrimSpace(order.Currency))
		if currency == "" {
			currency = baseCurrency
		}
		class := strings.TrimSpace(order.AssetClass)
		if class == "" {
			class = "Unclassified"
		}
		amount := orderAUMAmount(order)
		amountUSD := round2(toUSD(amount, currency, book.Rates))
		total += amountUSD
		lines = append(lines, DashboardDrilldownLine{
			PortfolioID: order.PortfolioID, PortfolioName: info.Name,
			ClientID: info.ClientID, ClientName: info.ClientName,
			Custodian: info.Custodian, OrderID: order.ID, OrderNumber: order.OrderNumber,
			AssetClass: class, Currency: currency, Amount: round2(amount), AmountUSD: amountUSD,
		})
	}
	sortDashboardLines(lines)

	label := "Every approved order, converted to USD at today's published rate."
	metric, value := "invested", ""
	if assetClass != "" {
		label = "Every approved order placed in " + assetClass + ", converted to USD at today's published rate."
		metric, value = "allocation", assetClass
	}
	return &DashboardDrilldown{
		Metric: metric, Value: value, Label: label, Total: round2(total), Lines: lines,
	}, nil
}

// dashboardAllocationDrilldown narrows invested to one asset class, adding
// the individual properties behind that slice where the class is property —
// which is never placed through an order, so dashboardInvestedDrilldown's
// order query alone would show nothing for it.
func dashboardAllocationDrilldown(book *bookAUM, meta map[string]dashboardPortfolioMeta,
	assetClass string) (*DashboardDrilldown, error) {

	if !isPropertyAssetClass(assetClass) {
		return dashboardInvestedDrilldown(book, meta, assetClass)
	}

	lines, total, _, err := dashboardPropertyLines(book, meta)
	if err != nil {
		return nil, err
	}
	sortDashboardLines(lines)

	return &DashboardDrilldown{
		Metric: "allocation", Value: assetClass,
		Label: "Every property registered under " + assetClass + ", at its acquisition value.",
		Total: total, Lines: lines,
	}, nil
}

// dashboardCashDrilldown: every portfolio's placement less what it has
// invested via approved orders — the residual bookAUM.Cash sums.
func dashboardCashDrilldown(book *bookAUM, meta map[string]dashboardPortfolioMeta) (*DashboardDrilldown, error) {
	lines := make([]DashboardDrilldownLine, 0, len(book.CashByPortfolio))
	for portfolioID, cashUSD := range book.CashByPortfolio {
		info := meta[portfolioID]
		lines = append(lines, DashboardDrilldownLine{
			PortfolioID: portfolioID, PortfolioName: info.Name,
			ClientID: info.ClientID, ClientName: info.ClientName,
			Custodian: info.Custodian, Currency: info.Currency,
			AmountUSD: round2(cashUSD),
		})
	}
	sortDashboardLines(lines)
	return &DashboardDrilldown{
		Metric: "cash",
		Label:  "Every portfolio's placement less what it has invested via approved orders — what is left uninvested.",
		Total:  round2(book.Cash),
		Lines:  lines,
	}, nil
}

// dashboardAccruedDrilldown: the two raw figures behind each portfolio's own
// net-accrued contribution — accrued income receivable and payables,
// brought forward by a client cutover rather than itemised on the ledger
// (there is no per-holding breakdown to list, only these two portfolio-level
// numbers) — shown as their own signed lines rather than only the net, so a
// reader can see which half of the figure is pulling it which way.
// AssetClass is repurposed as a line label here (receivable vs payable),
// the same way dashboardPropertyLines repurposes OrderNumber for a
// property's own reference — neither drilldown is really about an asset
// class or an order, but reusing the existing columns needs no schema change.
func dashboardAccruedDrilldown(book *bookAUM, meta map[string]dashboardPortfolioMeta) (*DashboardDrilldown, error) {
	var portfolios []struct {
		ID            string  `gorm:"column:id"`
		Currency      string  `gorm:"column:currency"`
		AccruedIncome float64 `gorm:"column:accrued_income"`
		Payables      float64 `gorm:"column:payables"`
	}
	if err := DB.Model(&models.Portfolio{}).
		Select("id, currency, accrued_income, payables").
		Scan(&portfolios).Error; err != nil {
		return nil, err
	}

	lines := make([]DashboardDrilldownLine, 0, len(portfolios)*2)
	for _, portfolio := range portfolios {
		if round2(portfolio.AccruedIncome) == 0 && round2(portfolio.Payables) == 0 {
			continue
		}
		info := meta[portfolio.ID]
		currency := strings.ToUpper(strings.TrimSpace(portfolio.Currency))
		if currency == "" {
			currency = baseCurrency
		}
		if round2(portfolio.AccruedIncome) != 0 {
			amount := round2(portfolio.AccruedIncome)
			lines = append(lines, DashboardDrilldownLine{
				PortfolioID: portfolio.ID, PortfolioName: info.Name,
				ClientID: info.ClientID, ClientName: info.ClientName, Custodian: info.Custodian,
				AssetClass: "Accrued income receivable", Currency: currency,
				Amount: amount, AmountUSD: round2(toUSD(amount, currency, book.Rates)),
			})
		}
		if round2(portfolio.Payables) != 0 {
			amount := round2(-portfolio.Payables)
			lines = append(lines, DashboardDrilldownLine{
				PortfolioID: portfolio.ID, PortfolioName: info.Name,
				ClientID: info.ClientID, ClientName: info.ClientName, Custodian: info.Custodian,
				AssetClass: "Payables (custody fee, tax, management fee)", Currency: currency,
				Amount: amount, AmountUSD: round2(toUSD(amount, currency, book.Rates)),
			})
		}
	}
	sortDashboardLines(lines)

	return &DashboardDrilldown{
		Metric: "accrued",
		Label:  "Each portfolio's accrued income receivable, less payables (custody fee, tax, management fee) brought forward at client cutover — the two figures behind the net shown above.",
		Total:  round2(book.NetAccrued),
		Lines:  lines,
	}, nil
}

// dashboardCustodianDrilldown: every portfolio held with one custodian,
// keyed the same way BuildDashboardSummary grouped AUMByCustodian — the
// custodian id if the portfolio names one, its custodian name otherwise, so
// the key passed back here must be built the same way the summary's rows
// were (custodian_id, or "name:"+custodian for one with none).
func dashboardCustodianDrilldown(book *bookAUM, meta map[string]dashboardPortfolioMeta,
	key string) (*DashboardDrilldown, error) {

	lines := []DashboardDrilldownLine{}
	var total float64
	var custodianLabel string
	for portfolioID, info := range meta {
		rowKey := info.CustodianID
		if rowKey == "" {
			rowKey = "name:" + info.Custodian
		}
		if rowKey != key {
			continue
		}
		custodianLabel = info.Custodian
		amountUSD := round2(book.ByPortfolio[portfolioID])
		total += amountUSD
		lines = append(lines, DashboardDrilldownLine{
			PortfolioID: portfolioID, PortfolioName: info.Name,
			ClientID: info.ClientID, ClientName: info.ClientName,
			Custodian: info.Custodian, Currency: info.Currency, AmountUSD: amountUSD,
		})
	}

	// Property is never placed through an order, so it is absent from
	// meta/book.ByPortfolio above — but it joins this custodian's AUM in
	// BuildDashboardSummary too, and has to join its drilldown the same way
	// or the total shown here would fall short of the card it explains.
	propertyLines, _, _, err := dashboardPropertyLines(book, meta)
	if err != nil {
		return nil, err
	}
	for _, line := range propertyLines {
		rowKey := "name:" + line.Custodian
		if portfolioID := line.PortfolioID; portfolioID != "" {
			if info, ok := meta[portfolioID]; ok && info.CustodianID != "" {
				rowKey = info.CustodianID
			}
		}
		if rowKey != key {
			continue
		}
		custodianLabel = line.Custodian
		total += line.AmountUSD
		lines = append(lines, line)
	}

	sortDashboardLines(lines)

	label := "Every portfolio held with this custodian, converted to USD at today's published rate."
	if custodianLabel != "" {
		label = "Every portfolio held with " + custodianLabel + ", converted to USD at today's published rate."
	}
	return &DashboardDrilldown{
		Metric: "custodian", Value: key, Label: label, Total: round2(total), Lines: lines,
	}, nil
}
