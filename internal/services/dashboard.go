package services

import (
	"sort"
	"time"

	"fundmanagementbackend/internal/models"
)

// AllocationSlice is the value approved orders have placed in one asset class.
// Percent is the slice's share of total AUM, not of the invested amount, so
// the reader can see at once how much of the book each class carries and how
// much sits in cash.
type AllocationSlice struct {
	AssetClass string  `gorm:"column:asset_class" json:"asset_class"`
	Amount     float64 `gorm:"column:amount" json:"amount"`
	Percent    float64 `gorm:"-" json:"percent"`
}

// CustodianAUM is the live AUM of every portfolio a custodian holds.
// CustodianID is blank for portfolios that name no custodian at all; they are
// gathered under "Unassigned" so the card still accounts for the whole book.
type CustodianAUM struct {
	CustodianID string  `gorm:"column:custodian_id" json:"custodian_id"`
	Custodian   string  `gorm:"column:custodian" json:"custodian"`
	Portfolios  int64   `gorm:"column:portfolios" json:"portfolios"`
	AUM         float64 `gorm:"column:aum" json:"aum"`
	Percent     float64 `gorm:"-" json:"percent"`
}

// ProfitPoint is one calendar month of profit earned on client assets.
type ProfitPoint struct {
	Period string  `json:"period"` // YYYY-MM
	Amount float64 `json:"amount"`
}

// ProfitTrend is the last twelve months of profit, one point per month with
// empty months filled in at zero so a chart draws a continuous axis.
type ProfitTrend struct {
	// What the series is made of, stated on the payload so the card can
	// say so rather than leave the reader to guess.
	Basis  string        `json:"basis"`
	From   string        `json:"from"` // first month, YYYY-MM
	To     string        `json:"to"`   // last (current) month, YYYY-MM
	Total  float64       `json:"total"`
	Points []ProfitPoint `json:"points"`
}

type DashboardSummary struct {
	TotalAUM float64 `json:"total_aum"`
	// PlacementAmount is what clients have actually placed — every
	// portfolio's own placement_amount, converted to USD — before property
	// is folded in below. TotalAUM is this plus property's acquisition
	// value; the two agree exactly where no property is registered.
	PlacementAmount  float64           `json:"placement_amount"`
	CashBalance      float64           `json:"cash_balance"`
	InvestedAmount   float64           `json:"invested_amount"`
	// AccruedIncomeNet is profit earned but not yet received, less payables,
	// from client cutovers — shown as its own line so it is not left in the
	// "Unallocated" residual.
	AccruedIncomeNet float64           `json:"accrued_income_net"`
	ClientCount      int64             `json:"client_count"`
	ActiveClients    int64             `json:"active_clients"`
	PendingKYC       int64             `json:"pending_kyc"`
	PortfolioCount   int64             `json:"portfolio_count"`
	OpenOrders       int64             `json:"open_orders"`
	PendingApprovals int64             `json:"pending_approvals"`
	Allocation       []AllocationSlice `json:"allocation"`
	// Active entries in the custodian register. A deactivated custodian is
	// not counted even though portfolios may still name it; those still show
	// under AUMByCustodian, since the assets are held there regardless.
	CustodianCount int64          `json:"custodian_count"`
	AUMByCustodian []CustodianAUM `json:"aum_by_custodian"`
	ProfitTrend    ProfitTrend    `json:"profit_trend"`
}

// profitTrendMonths is the window the dashboard chart covers, current month
// included.
const profitTrendMonths = 12

const profitTrendBasis = "Profit earned on client assets: every posting against an income-type ledger account, in the base currency — the same accounts the Profit & Loss statement reads"

// BuildDashboardSummary aggregates the figures behind the executive dashboard
// from live portfolio, client and order data.
func BuildDashboardSummary() (*DashboardSummary, error) {
	summary := &DashboardSummary{
		Allocation:     []AllocationSlice{},
		AUMByCustodian: []CustodianAUM{},
	}

	// Live, not a figure someone typed in once: every approved order, in
	// whatever currency it was placed in, converted to shillings at today's
	// published rate, plus every portfolio's own cash balance converted the
	// same way. See aum.go.
	book, err := computeBookAUM()
	if err != nil {
		return nil, err
	}
	summary.TotalAUM = book.Total()
	summary.PlacementAmount = summary.TotalAUM
	summary.InvestedAmount = book.Invested
	summary.AccruedIncomeNet = round2(book.NetAccrued)

	// Not book.Cash — AUM less what has been invested, a derived running
	// total with no line-by-line record of its own — but what the custody
	// cash accounts in the investment universe's own Cash segment actually
	// hold, the same figure "Cash by custodian" there totals to. The two
	// can disagree (a placement or receipt recognised before its own cash
	// movement reaches the ledger, say); where they do, TotalAUM is left
	// exactly as computed above — the gap falls into the allocation ring's
	// own "Unallocated" line below rather than quietly resizing AUM to
	// match a lagging ledger.
	cashUSD, err := custodyCashTotalUSD()
	if err != nil {
		return nil, err
	}
	summary.CashBalance = cashUSD

	if err := DB.Model(&models.ClientProfile{}).Count(&summary.ClientCount).Error; err != nil {
		return nil, err
	}
	if err := DB.Model(&models.ClientProfile{}).Where("onboarding_status = ?", "ACTIVE").
		Count(&summary.ActiveClients).Error; err != nil {
		return nil, err
	}
	if err := DB.Model(&models.ClientProfile{}).Where("onboarding_status = ?", "PENDING").
		Count(&summary.PendingKYC).Error; err != nil {
		return nil, err
	}
	if err := DB.Model(&models.Portfolio{}).Count(&summary.PortfolioCount).Error; err != nil {
		return nil, err
	}
	if err := DB.Model(&models.Order{}).
		Where("status IN ?", []string{OrderPendingApproval, OrderChecked}).
		Count(&summary.OpenOrders).Error; err != nil {
		return nil, err
	}
	if err := DB.Model(&models.ApprovalRequest{}).
		Where("stage IN ?", []string{StageChecker, StageApprover}).
		Count(&summary.PendingApprovals).Error; err != nil {
		return nil, err
	}

	summary.Allocation = assetClassTotals(book.OrderAmounts, book.Rates)

	// Property is never placed through an order — it is acquired into its
	// own register and revalued there (see services/property.go) — so
	// assetClassTotals, which only ever finds money by matching an order's
	// own asset_class, can never surface it. Folded in here the same way
	// ListAssetClassesWithAmounts folds it into the Investment Universe
	// page, under whichever name the class is actually registered as, and
	// it joins TotalAUM too so the allocation shares — and the
	// "Unallocated" residual below them — still add up to the whole book.
	// It also has to join AUMByCustodian below for the same reason, or that
	// card's rows stop summing to TotalAUM the moment a property is on the
	// register.
	//
	// Carried at what was paid for it, not today's valuation: every other
	// slice here is approved orders at their placed amount, so property's
	// slice is its own placed amount — each property's own total value at
	// acquisition (acquisition_value plus other_costs; see
	// propertyTotalValue), converted to USD like everything else — for the
	// same reason a bond's slice is its face value and not a mark-to-market
	// price.
	classes, err := ListAssetClasses(false)
	if err != nil {
		return nil, err
	}
	var propertyByPortfolio map[string]float64
	for _, class := range classes {
		if !isPropertyAssetClass(class.Name) {
			continue
		}
		propertyTotal, byPortfolio, err := propertyAUMByPortfolio(book.Rates)
		if err != nil {
			return nil, err
		}
		propertyByPortfolio = byPortfolio
		if propertyTotal > 0 {
			summary.TotalAUM += propertyTotal
			summary.Allocation = append(summary.Allocation, AllocationSlice{
				AssetClass: class.Name,
				Amount:     propertyTotal,
			})
		}
		break
	}
	sort.Slice(summary.Allocation, func(i, j int) bool {
		return summary.Allocation[i].Amount > summary.Allocation[j].Amount
	})
	for i := range summary.Allocation {
		summary.Allocation[i].Percent = shareOf(summary.Allocation[i].Amount, summary.TotalAUM)
	}

	if err := DB.Model(&models.Custodian{}).Where("active = ?", true).
		Count(&summary.CustodianCount).Error; err != nil {
		return nil, err
	}

	// Grouped on the id and the name together: a portfolio created before the
	// register existed carries a name but no id, and still deserves its own
	// line rather than being lumped in with the unassigned. AUM here is the
	// same live, converted figure as everywhere else — each portfolio's share
	// of book.ByPortfolio, rolled up by custodian rather than summed from a
	// column nothing keeps current.
	type portfolioCustodian struct {
		PortfolioID string `gorm:"column:portfolio_id"`
		CustodianID string `gorm:"column:custodian_id"`
		Custodian   string `gorm:"column:custodian"`
	}
	var portfolioCustodians []portfolioCustodian
	if err := DB.Model(&models.Portfolio{}).
		Select("id AS portfolio_id, COALESCE(custodian_id, '') AS custodian_id, " +
			"COALESCE(NULLIF(custodian, ''), 'Unassigned') AS custodian").
		Scan(&portfolioCustodians).Error; err != nil {
		return nil, err
	}
	custodianTotals := map[string]*CustodianAUM{}
	custodianOrder := []string{}
	for _, row := range portfolioCustodians {
		key := row.CustodianID + "\x00" + row.Custodian
		entry, seen := custodianTotals[key]
		if !seen {
			entry = &CustodianAUM{CustodianID: row.CustodianID, Custodian: row.Custodian}
			custodianTotals[key] = entry
			custodianOrder = append(custodianOrder, key)
		}
		entry.Portfolios++
		entry.AUM += book.ByPortfolio[row.PortfolioID]
		entry.AUM += propertyByPortfolio[row.PortfolioID]
	}
	// A property that names no portfolio is still part of TotalAUM (see
	// above), so it needs a home here too, or the custodian cards would
	// fall short of the total by exactly that amount. It joins the same
	// "Unassigned" bucket a portfolio with no custodian falls into.
	if amount := propertyByPortfolio[""]; amount != 0 {
		key := "\x00Unassigned"
		entry, seen := custodianTotals[key]
		if !seen {
			entry = &CustodianAUM{Custodian: "Unassigned"}
			custodianTotals[key] = entry
			custodianOrder = append(custodianOrder, key)
		}
		entry.AUM += amount
	}
	for _, key := range custodianOrder {
		entry := custodianTotals[key]
		entry.Percent = shareOf(entry.AUM, summary.TotalAUM)
		summary.AUMByCustodian = append(summary.AUMByCustodian, *entry)
	}
	sort.Slice(summary.AUMByCustodian, func(i, j int) bool {
		if summary.AUMByCustodian[i].AUM != summary.AUMByCustodian[j].AUM {
			return summary.AUMByCustodian[i].AUM > summary.AUMByCustodian[j].AUM
		}
		return summary.AUMByCustodian[i].Custodian < summary.AUMByCustodian[j].Custodian
	})

	trend, err := buildProfitTrend(time.Now())
	if err != nil {
		return nil, err
	}
	summary.ProfitTrend = *trend

	return summary, nil
}

// profitRow is one posted profit movement: the date it fell on and its value
// in the base currency.
type profitRow struct {
	TxnDate    string  `gorm:"column:txn_date"`
	BaseAmount float64 `gorm:"column:base_amount"`
}

// profitTrendStart is the first day of the trailing window that ends at the
// month `now` falls in.
func profitTrendStart(now time.Time) time.Time {
	firstOfMonth := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)
	return firstOfMonth.AddDate(0, -(profitTrendMonths - 1), 0)
}

// buildProfitTrend sums income recognised by calendar month over the
// trailing window that ends at the month `now` falls in.
func buildProfitTrend(now time.Time) (*ProfitTrend, error) {
	rows, err := incomeRows(profitTrendStart(now).Format(dateLayout), now.Format(dateLayout))
	if err != nil {
		return nil, err
	}
	return bucketProfitTrend(now, rows), nil
}

// incomeRows is every posting against an income-type ledger account within
// a date range, one row per journal leg, signed the way income reads — a
// credit (income recognised) positive, a debit (a reversal, or a contra
// entry correcting one) negative — so summing them by month is this firm's
// own definition of "profit earned", the same ledger accounts BuildProfitAndLoss
// reads rather than a single transaction type.
//
// This is deliberately not scoped to models.TxnTypeProfit: the fixed-deposit
// profit-accrual engine (accrualLegsFor) recognises income through ordinary
// JOURNAL-type postings against these same accounts, which a transaction-type
// filter would miss entirely — the one thing that actually earns this firm
// most of its profit would otherwise never appear on its own trend.
func incomeRows(from, to string) ([]profitRow, error) {
	accounts, err := ListLedgerAccounts()
	if err != nil {
		return nil, err
	}
	codes := make([]string, 0, len(accounts))
	for _, account := range accounts {
		if account.Type == models.AccountIncome && account.Level == "ACCOUNT" {
			codes = append(codes, account.Code)
		}
	}
	if len(codes) == 0 {
		return nil, nil
	}

	var legs []struct {
		EntryDate string
		Side      string
		Amount    float64
	}
	if err := DB.Model(&models.JournalEntry{}).
		Select("entry_date, side, amount").
		Where("account_code IN ? AND entry_date >= ? AND entry_date <= ?", codes, from, to).
		Scan(&legs).Error; err != nil {
		return nil, err
	}

	rows := make([]profitRow, 0, len(legs))
	for _, leg := range legs {
		amount := leg.Amount
		if leg.Side == models.SideDebit {
			amount = -amount
		}
		rows = append(rows, profitRow{TxnDate: leg.EntryDate, BaseAmount: amount})
	}
	return rows, nil
}

// maxProfitTrendRangeMonths caps a caller-chosen range, so a chart asked for
// "everything" draws at most this many points rather than one per month
// since the firm's first posting.
const maxProfitTrendRangeMonths = 60

// BuildProfitTrendRange is the dashboard's own profit trend, over whatever
// window the reader picked rather than the fixed trailing twelve months
// BuildDashboardSummary always shows — the one piece of the dashboard the
// date filter actually narrows; AUM and Cash stay "as of now" the same as
// everywhere else, since there is no approved order or ledger balance to
// read as of a day that is not today.
func BuildProfitTrendRange(from, to string) (*ProfitTrend, error) {
	toDate, err := optionalDate(to)
	if err != nil {
		return nil, err
	}
	end := time.Now()
	if toDate != nil {
		if parsed, err := time.Parse(dateLayout, *toDate); err == nil {
			end = parsed
		}
	}
	end = time.Date(end.Year(), end.Month(), 1, 0, 0, 0, 0, time.UTC)

	fromDate, err := optionalDate(from)
	if err != nil {
		return nil, err
	}
	start := profitTrendStart(end)
	if fromDate != nil {
		if parsed, err := time.Parse(dateLayout, *fromDate); err == nil {
			start = time.Date(parsed.Year(), parsed.Month(), 1, 0, 0, 0, 0, time.UTC)
		}
	}
	if start.After(end) {
		return nil, BadRequest("The range's start must not be after its end")
	}
	if months := monthsBetween(start, end); months > maxProfitTrendRangeMonths {
		start = end.AddDate(0, -(maxProfitTrendRangeMonths - 1), 0)
	}

	rows, err := incomeRows(start.Format(dateLayout), end.AddDate(0, 1, 0).AddDate(0, 0, -1).Format(dateLayout))
	if err != nil {
		return nil, err
	}
	return bucketProfitTrendRange(start, end, rows), nil
}

func monthsBetween(start, end time.Time) int {
	return (end.Year()-start.Year())*12 + int(end.Month()-start.Month()) + 1
}

// bucketProfitTrendRange is bucketProfitTrend generalised to an arbitrary
// start and end month instead of always ending at "now".
func bucketProfitTrendRange(start, end time.Time, rows []profitRow) *ProfitTrend {
	byMonth := make(map[string]float64, monthsBetween(start, end))
	for _, row := range rows {
		date := normaliseDate(row.TxnDate)
		if len(date) < 7 {
			continue
		}
		byMonth[date[:7]] += row.BaseAmount
	}

	trend := &ProfitTrend{
		Basis:  profitTrendBasis,
		From:   start.Format("2006-01"),
		To:     end.Format("2006-01"),
		Points: make([]ProfitPoint, 0, monthsBetween(start, end)),
	}
	for month := start; !month.After(end); month = month.AddDate(0, 1, 0) {
		period := month.Format("2006-01")
		amount := round2(byMonth[period])
		trend.Points = append(trend.Points, ProfitPoint{Period: period, Amount: amount})
		trend.Total += amount
	}
	trend.Total = round2(trend.Total)
	return trend
}

// bucketProfitTrend folds the rows into one point per month of the window,
// oldest first, with months that saw no profit present at zero. A row dated
// outside the window is ignored rather than trusted to the query that
// fetched it.
func bucketProfitTrend(now time.Time, rows []profitRow) *ProfitTrend {
	start := profitTrendStart(now)
	end := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)

	byMonth := make(map[string]float64, profitTrendMonths)
	for _, row := range rows {
		date := normaliseDate(row.TxnDate)
		if len(date) < 7 {
			continue
		}
		byMonth[date[:7]] += row.BaseAmount
	}

	trend := &ProfitTrend{
		Basis:  profitTrendBasis,
		From:   start.Format("2006-01"),
		To:     end.Format("2006-01"),
		Points: make([]ProfitPoint, 0, profitTrendMonths),
	}
	for month := start; !month.After(end); month = month.AddDate(0, 1, 0) {
		period := month.Format("2006-01")
		amount := round2(byMonth[period])
		trend.Points = append(trend.Points, ProfitPoint{Period: period, Amount: amount})
		trend.Total += amount
	}
	trend.Total = round2(trend.Total)
	return trend
}

// shareOf is part as a percentage of whole, to two places; nil when there is
// no whole to be a share of.
func shareOf(part, whole float64) float64 {
	if whole <= 0 {
		return 0
	}
	return round2(part / whole * 100)
}
