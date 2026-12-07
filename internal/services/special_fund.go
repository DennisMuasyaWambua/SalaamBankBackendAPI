package services

// The special fund register and the service around its monthly schedule:
// which holdings exist, what has been recorded against each month, and what
// closing one does. The arithmetic itself is in special_fund_schedule.go,
// kept free of the database so it can be checked against a worked example on
// its own; this file is what feeds it and what writes the result down.

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

/* ---- The register ---- */

// SpecialFundPlacement is one subscription into a fund, as the register
// lists it. Amount is the order's own; AmountUSD is the same money in the
// book's currency at the rate in force on the day it was actually placed —
// never today's, which would restate a historical subscription every
// morning and move a total that has not changed.
type SpecialFundPlacement struct {
	OrderID       string  `json:"order_id"`
	OrderNumber   string  `json:"order_number"`
	PlacementDate *string `json:"placement_date"`
	MaturityDate  *string `json:"maturity_date"`
	Amount        float64 `json:"amount"`
	Currency      string  `json:"currency"`
	USDRate       float64 `json:"usd_rate"`
	AmountUSD     float64 `json:"amount_usd"`
}

// SpecialFund is one holding — a fund within a portfolio — and everything
// that has gone into it.
type SpecialFund struct {
	Key      string `json:"key"`
	FundName string `json:"fund_name"`
	// The special fund type captured on the earliest subscription — Mansa
	// X, a private equity fund, an infrastructure fund, and so on. Read off
	// the order rather than held here, so it is whatever the desk actually
	// captured rather than a second place that could drift from it.
	FundType      string `json:"fund_type,omitempty"`
	PortfolioID   string `json:"portfolio_id"`
	PortfolioName string `json:"portfolio_name"`
	ClientID      string `json:"client_id"`
	ClientName    string `json:"client_name"`
	Custodian     string `json:"custodian"`

	Currency     string                 `json:"currency"`
	TotalPlaced  float64                `json:"total_placed"`
	Placements   []SpecialFundPlacement `json:"placements"`
	FirstPlaced  string                 `json:"first_placed,omitempty"`
	OpenMonths   int                    `json:"open_months"`
	ClosedMonths int                    `json:"closed_months"`

	// The holding's own schedule, rolled up to now — the same totals its
	// monthly schedule foots to, so the register and the schedule can never
	// disagree about what a fund has made. See specialFundRowsAndTotals.
	GrossProfit  float64 `json:"gross_profit"`
	CustodyFees  float64 `json:"custody_fees"`
	NetProfit    float64 `json:"net_profit"`
	CurrentValue float64 `json:"current_value"`
}

// specialFundKey addresses one holding in a URL. The portfolio goes first
// because it is a UUID and so cannot contain the separator; a fund's name
// can carry anything a desk types, including a pipe, so the split is on the
// first separator only and the remainder is the name whatever is in it.
func specialFundKey(portfolioID, fundName string) string {
	return portfolioID + "|" + fundName
}

// ParseSpecialFundKey reads a key back into the pair it addresses.
func ParseSpecialFundKey(key string) (portfolioID, fundName string, err error) {
	portfolioID, fundName, found := strings.Cut(strings.TrimSpace(key), "|")
	if !found || strings.TrimSpace(portfolioID) == "" || strings.TrimSpace(fundName) == "" {
		return "", "", BadRequest("A special fund is addressed as <portfolio id>|<fund name>")
	}
	return portfolioID, fundName, nil
}

// specialFundOrderRow is what the register's own join returns.
type specialFundOrderRow struct {
	OrderID     string `gorm:"column:order_id"`
	OrderNumber string `gorm:"column:order_number"`
	FundName    string `gorm:"column:fund_name"`
	// The special fund type captured at subscription — Mansa X, a private
	// equity fund, and so on. See order_capture.go's own "fund_type" field.
	FundType      string  `gorm:"column:fund_type"`
	Amount        float64 `gorm:"column:amount"`
	Currency      string  `gorm:"column:currency"`
	PlacementDate *string `gorm:"column:placement_date"`
	MaturityDate  *string `gorm:"column:maturity_date"`
	PortfolioID   string  `gorm:"column:portfolio_id"`
	PortfolioName string  `gorm:"column:portfolio_name"`
	ClientID      string  `gorm:"column:client_id"`
	Custodian     string  `gorm:"column:custodian"`
}

// specialFundOrders reads every approved special fund subscription, oldest
// first — the order a running total has to accumulate in. Narrowed to one
// holding when both portfolioID and fundName are given.
//
// Approved only: a subscription still waiting on a checker has placed no
// money, and the fund's own name is read from the instrument, which is what
// the special fund's capture spec labels "Fund name".
func specialFundOrders(portfolioID, fundName string) ([]specialFundOrderRow, error) {
	query := DB.Table("orders").
		Select("orders.id AS order_id, orders.order_number, orders.instrument_id AS fund_name, "+
			"COALESCE(orders.details->>'fund_type', '') AS fund_type, "+
			"orders.amount, orders.currency, orders.placement_date, orders.maturity_date, "+
			"portfolios.id AS portfolio_id, portfolios.name AS portfolio_name, portfolios.client_id, "+
			"COALESCE(NULLIF(portfolios.custodian, ''), 'Unassigned') AS custodian").
		Joins("JOIN portfolios ON portfolios.id = orders.portfolio_id").
		Where("orders.status = ?", OrderApproved).
		Where("lower(orders.asset_class) LIKE ? OR lower(orders.asset_class) LIKE ?", "%special%", "%mansa%").
		Order("orders.placement_date ASC NULLS FIRST, orders.created_at ASC")
	if strings.TrimSpace(portfolioID) != "" {
		query = query.Where("orders.portfolio_id = ?", portfolioID)
	}
	if strings.TrimSpace(fundName) != "" {
		query = query.Where("orders.instrument_id = ?", fundName)
	}

	var rows []specialFundOrderRow
	if err := query.Scan(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}

// toSpecialFundPlacement converts one subscription to the book's currency at
// the rate in force on its own placement date.
func toSpecialFundPlacement(row specialFundOrderRow) (SpecialFundPlacement, error) {
	rate := 1.0
	currency := strings.ToUpper(strings.TrimSpace(row.Currency))
	if currency == "" {
		currency = baseCurrency
	}
	if currency != baseCurrency {
		on := ""
		if row.PlacementDate != nil {
			on = normaliseDate(*row.PlacementDate)
		}
		if on == "" {
			on = time.Now().Format(dateLayout)
		}
		converted, err := holdingExchangeRate(currency, on)
		if err != nil {
			return SpecialFundPlacement{}, err
		}
		rate = converted
	}
	return SpecialFundPlacement{
		OrderID:       row.OrderID,
		OrderNumber:   row.OrderNumber,
		PlacementDate: row.PlacementDate,
		MaturityDate:  row.MaturityDate,
		Amount:        round2(row.Amount),
		Currency:      currency,
		USDRate:       rate,
		AmountUSD:     round2(row.Amount * rate),
	}, nil
}

// collectSpecialFunds groups subscriptions into holdings, newest-heaviest
// first. Shared by the register and by the single-fund lookup so the two
// can never disagree about what a holding is.
func collectSpecialFunds(rows []specialFundOrderRow, names map[string]string) []SpecialFund {
	index := map[string]*SpecialFund{}
	order := []string{}
	for _, row := range rows {
		fundName := strings.TrimSpace(row.FundName)
		if fundName == "" {
			// Nothing to key a schedule on. A subscription captured with no
			// fund named is left out rather than pooled into a bucket of
			// its own, which would quietly merge unrelated holdings.
			continue
		}
		key := specialFundKey(row.PortfolioID, fundName)
		fund, seen := index[key]
		if !seen {
			fund = &SpecialFund{
				Key: key, FundName: fundName, FundType: strings.TrimSpace(row.FundType),
				PortfolioID: row.PortfolioID, PortfolioName: row.PortfolioName,
				ClientID: row.ClientID, ClientName: names[row.ClientID],
				Custodian: row.Custodian, Currency: baseCurrency,
			}
			index[key] = fund
			order = append(order, key)
		}
		// Rows arrive oldest-first (specialFundOrders' own order), so a
		// later subscription's type — if a desk ever recorded one
		// differently from the first — never overwrites what the fund was
		// originally subscribed as.
		placement, err := toSpecialFundPlacement(row)
		if err != nil {
			// A rate that cannot be read leaves the subscription at its own
			// face value rather than dropping it from the holding, the same
			// carry-through kesPerUnitOn itself applies: a total short by a
			// whole placement is worse than one converted at par.
			placement = SpecialFundPlacement{
				OrderID: row.OrderID, OrderNumber: row.OrderNumber,
				PlacementDate: row.PlacementDate, MaturityDate: row.MaturityDate,
				Amount: round2(row.Amount), Currency: row.Currency,
				USDRate: 1, AmountUSD: round2(row.Amount),
			}
		}
		fund.Placements = append(fund.Placements, placement)
		fund.TotalPlaced = round2(fund.TotalPlaced + placement.AmountUSD)
		if placement.PlacementDate != nil {
			if date := normaliseDate(*placement.PlacementDate); date != "" &&
				(fund.FirstPlaced == "" || date < fund.FirstPlaced) {
				fund.FirstPlaced = date
			}
		}
	}

	funds := make([]SpecialFund, 0, len(order))
	for _, key := range order {
		funds = append(funds, *index[key])
	}
	sort.SliceStable(funds, func(i, j int) bool {
		if funds[i].TotalPlaced != funds[j].TotalPlaced {
			return funds[i].TotalPlaced > funds[j].TotalPlaced
		}
		return funds[i].FundName < funds[j].FundName
	})
	return funds
}

// ListSpecialFunds is the register: one row per holding, with every
// subscription that built it and how far its schedule has been signed off.
func ListSpecialFunds() ([]SpecialFund, error) {
	rows, err := specialFundOrders("", "")
	if err != nil {
		return nil, err
	}
	names, err := clientNameLookup()
	if err != nil {
		return nil, err
	}
	funds := collectSpecialFunds(rows, names)
	if len(funds) == 0 {
		return []SpecialFund{}, nil
	}

	// How far each holding has been signed off — one query rather than one
	// per fund.
	var months []models.SpecialFundMonth
	if err := DB.Select("portfolio_id, fund_name, closed").Find(&months).Error; err != nil {
		return nil, err
	}
	progress := map[string][2]int{}
	for _, month := range months {
		key := specialFundKey(month.PortfolioID, month.FundName)
		counts := progress[key]
		if month.Closed {
			counts[1]++
		} else {
			counts[0]++
		}
		progress[key] = counts
	}
	for i := range funds {
		counts := progress[funds[i].Key]
		funds[i].OpenMonths, funds[i].ClosedMonths = counts[0], counts[1]

		// Rolled up from the holding's own schedule, so the register's
		// summary never disagrees with what the schedule itself foots to —
		// gross profit and custody fees over every month recorded so far,
		// the net of the two, and what the holding is worth after it.
		_, _, totals, _, err := specialFundRowsAndTotals(funds[i])
		if err != nil {
			// A fund with nothing dated to run a schedule from (see
			// firstSpecialFundMonth) is left at its placement figures
			// alone rather than failing the whole register for every
			// other holding on it.
			continue
		}
		funds[i].GrossProfit = totals.GrossProfit
		funds[i].CustodyFees = totals.TotalCustody
		funds[i].NetProfit = totals.NetProfit
		funds[i].CurrentValue = round2(funds[i].TotalPlaced + totals.NetProfit)
	}
	return funds, nil
}

// getSpecialFund loads one holding, refusing a key no approved subscription
// stands behind.
func getSpecialFund(portfolioID, fundName string) (*SpecialFund, error) {
	rows, err := specialFundOrders(portfolioID, fundName)
	if err != nil {
		return nil, err
	}
	names, err := clientNameLookup()
	if err != nil {
		return nil, err
	}
	funds := collectSpecialFunds(rows, names)
	if len(funds) == 0 {
		return nil, NotFound("No open special fund subscription stands behind that fund")
	}
	return &funds[0], nil
}

/* ---- The rates a fund is worked out under ---- */

// SpecialFundSettingsFor is the rates in force for one holding — its own
// where it has any on file, the firm's defaults otherwise.
func SpecialFundSettingsFor(portfolioID, fundName string) (SpecialFundRates, error) {
	var stored models.SpecialFundSettings
	err := DB.Where("portfolio_id = ? AND fund_name = ?", portfolioID, fundName).First(&stored).Error
	if err != nil {
		if errorIsNotFound(err) {
			return defaultSpecialFundRates(), nil
		}
		return SpecialFundRates{}, err
	}
	return SpecialFundRates{
		CustodyRatePct: stored.CustodyRatePct,
		ExciseDutyPct:  stored.ExciseDutyPct,
		VATPct:         stored.VATPct,
		ClientSharePct: stored.ClientSharePct,
	}, nil
}

// SaveSpecialFundSettings sets the rates one holding is worked out under.
// Only months not yet closed are affected: a closed month keeps the rates it
// was actually closed on, so a change here never rewrites a signed-off
// figure. The caller is told how many months the change does and does not
// reach, rather than left to find out.
type SpecialFundSettingsResult struct {
	Rates          SpecialFundRates `json:"rates"`
	MonthsAffected int              `json:"months_affected"`
	MonthsClosed   int              `json:"months_closed"`
}

func SaveSpecialFundSettings(actor *models.User, portfolioID, fundName string,
	rates SpecialFundRates) (*SpecialFundSettingsResult, error) {

	fund, err := getSpecialFund(portfolioID, fundName)
	if err != nil {
		return nil, err
	}
	if err := validateSpecialFundRates(rates); err != nil {
		return nil, err
	}

	var stored models.SpecialFundSettings
	err = DB.Where("portfolio_id = ? AND fund_name = ?", portfolioID, fundName).First(&stored).Error
	switch {
	case err == nil:
	case errorIsNotFound(err):
		stored = models.SpecialFundSettings{
			ID: uuid.NewString(), PortfolioID: portfolioID, FundName: fundName,
		}
	default:
		return nil, err
	}
	before, err := SpecialFundSettingsFor(portfolioID, fundName)
	if err != nil {
		return nil, err
	}

	stored.CustodyRatePct = rates.CustodyRatePct
	stored.ExciseDutyPct = rates.ExciseDutyPct
	stored.VATPct = rates.VATPct
	stored.ClientSharePct = rates.ClientSharePct
	stored.UpdatedBy = actor.ID
	if err := DB.Save(&stored).Error; err != nil {
		return nil, err
	}

	var open, closed int64
	DB.Model(&models.SpecialFundMonth{}).
		Where("portfolio_id = ? AND fund_name = ? AND closed = ?", portfolioID, fundName, false).
		Count(&open)
	DB.Model(&models.SpecialFundMonth{}).
		Where("portfolio_id = ? AND fund_name = ? AND closed = ?", portfolioID, fundName, true).
		Count(&closed)

	RecordAudit(actor, AuditModuleOrders, "Amended special fund settings", fund.FundName,
		fmt.Sprintf("custody %.4f%%→%.4f%% p.a., excise %.2f%%→%.2f%%, VAT %.2f%%→%.2f%%, client share %.2f%%→%.2f%%; %d closed month(s) keep the rates they were closed on",
			before.CustodyRatePct, rates.CustodyRatePct, before.ExciseDutyPct, rates.ExciseDutyPct,
			before.VATPct, rates.VATPct, before.ClientSharePct, rates.ClientSharePct, closed))

	return &SpecialFundSettingsResult{
		Rates: rates, MonthsAffected: int(open), MonthsClosed: int(closed),
	}, nil
}

func validateSpecialFundRates(rates SpecialFundRates) error {
	for _, check := range []struct {
		label string
		value float64
	}{
		{"The custody rate", rates.CustodyRatePct},
		{"The excise duty", rates.ExciseDutyPct},
		{"VAT", rates.VATPct},
		{"The client share", rates.ClientSharePct},
	} {
		if check.value < 0 || check.value > 100 {
			return BadRequest(check.label + " must be between 0 and 100 per cent")
		}
	}
	return nil
}

/* ---- The schedule ---- */

// SpecialFundSchedule is one holding, month by month.
type SpecialFundSchedule struct {
	Fund     SpecialFund               `json:"fund"`
	Rates    SpecialFundRates          `json:"rates"`
	Currency string                    `json:"currency"`
	Months   []SpecialFundMonthRow     `json:"months"`
	Totals   SpecialFundScheduleTotals `json:"totals"`
	// The first month that cannot be closed yet and why, so the desk is told
	// what is outstanding rather than having to scan the table for it.
	NextToClose string `json:"next_to_close,omitempty"`
}

// BuildSpecialFundSchedule expands one holding into its months, from the
// month of its first subscription to the current month. Every month in
// between has a row whether anything was recorded against it or not: the
// custodian charges on the month-end value regardless, so a month with no
// profit is a cost, not an absence.
func BuildSpecialFundSchedule(portfolioID, fundName string) (*SpecialFundSchedule, error) {
	fund, err := getSpecialFund(portfolioID, fundName)
	if err != nil {
		return nil, err
	}
	rates, rows, totals, nextToClose, err := specialFundRowsAndTotals(*fund)
	if err != nil {
		return nil, err
	}
	return &SpecialFundSchedule{
		Fund: *fund, Rates: rates, Currency: baseCurrency,
		Months: rows, Totals: totals, NextToClose: nextToClose,
	}, nil
}

// specialFundRowsAndTotals is the month-by-month arithmetic half of
// BuildSpecialFundSchedule, taking an already-loaded fund rather than
// reloading one — what ListSpecialFunds needs to enrich the register with
// each holding's own totals without the register and the schedule calling
// each other in a circle.
func specialFundRowsAndTotals(fund SpecialFund) (
	rates SpecialFundRates, rows []SpecialFundMonthRow, totals SpecialFundScheduleTotals,
	nextToClose string, err error) {

	rates, err = SpecialFundSettingsFor(fund.PortfolioID, fund.FundName)
	if err != nil {
		return
	}

	start, ok := monthIndex(firstSpecialFundMonth(fund))
	if !ok {
		err = BadRequest("This fund has no dated subscription to run a schedule from")
		return
	}
	now, _ := monthIndex(time.Now().Format("2006-01"))
	if now < start {
		now = start
	}

	// Every subscription lands on exactly one month of the schedule, so the
	// total placed down the schedule always equals the holding's own. That
	// is not presentation: with no market value recorded the custodian's
	// charge is struck on placed-to-date, so a subscription that fell off
	// the schedule would quietly under-charge every month after it.
	//
	// An undated subscription opens the schedule — it is on the books now
	// and has to be somewhere — and one dated into the future is clamped
	// onto the last month rather than being charged in a month that has not
	// happened. A subscription dated before the opening month cannot occur:
	// the opening month is the earliest placement's own.
	placedByMonth := map[int]float64{}
	for _, placement := range fund.Placements {
		index, dated := specialFundPlacementMonth(placement)
		switch {
		case !dated || index < start:
			index = start
		case index > now:
			index = now
		}
		placedByMonth[index] = round2(placedByMonth[index] + placement.AmountUSD)
	}

	var stored []models.SpecialFundMonth
	if err = DB.Where("portfolio_id = ? AND fund_name = ?", fund.PortfolioID, fund.FundName).
		Find(&stored).Error; err != nil {
		return
	}
	recorded := map[string]models.SpecialFundMonth{}
	for _, month := range stored {
		recorded[month.Month] = month
	}

	inputs := make([]specialFundMonthInput, 0, now-start+1)
	for index := start; index <= now; index++ {
		input := specialFundMonthInput{PlacedInMonth: placedByMonth[index]}
		if month, found := recorded[monthKey(index)]; found {
			input.GrossProfit = month.GrossProfit
			input.MarketValue = month.MarketValue
			input.Closed = month.Closed
			input.ClosedAt = month.ClosedAt
			if month.Closed {
				snapshot := specialFundSnapshotRow(month)
				input.Snapshot = &snapshot
			}
		}
		inputs = append(inputs, input)
	}

	rows = buildSpecialFundSchedule(start, inputs, rates)
	totals = totalSpecialFundSchedule(rows)
	for _, row := range rows {
		if !row.Closed {
			nextToClose = row.Month
			break
		}
	}
	return
}

// firstSpecialFundMonth is the month the schedule opens on: the earliest
// subscription's own. A holding whose subscriptions carry no placement date
// at all falls back to the current month, so it still has a schedule to
// record against rather than no page at all.
func firstSpecialFundMonth(fund SpecialFund) string {
	if fund.FirstPlaced != "" {
		return fund.FirstPlaced[:7]
	}
	return time.Now().Format("2006-01")
}

func specialFundPlacementMonth(placement SpecialFundPlacement) (int, bool) {
	if placement.PlacementDate == nil {
		return 0, false
	}
	date := normaliseDate(*placement.PlacementDate)
	if len(date) < 7 {
		return 0, false
	}
	return monthIndex(date[:7])
}

// specialFundSnapshotRow reads a closed month back exactly as it was signed
// off — figures and the rates they were struck under — rather than working
// it out again from whatever the fund's settings say today.
func specialFundSnapshotRow(month models.SpecialFundMonth) SpecialFundMonthRow {
	basis := specialFundBasisProfitLessFees
	if month.GrossProfit == 0 {
		basis = specialFundBasisFeesOnly
	}
	return SpecialFundMonthRow{
		Month:                month.Month,
		PlacedInMonth:        month.ClosedPlacedInMonth,
		PlacedToDate:         month.ClosedPlacedToDate,
		GrossProfit:          month.GrossProfit,
		MarketValue:          month.ClosedMarketValue,
		CustodyFee:           month.ClosedCustodyFee,
		ExciseDuty:           month.ClosedExciseDuty,
		VAT:                  month.ClosedVAT,
		TotalCustody:         month.ClosedTotalCustody,
		NetProfit:            month.ClosedNetProfit,
		ClientShare:          month.ClosedClientShare,
		FirmShare:            month.ClosedFirmShare,
		Basis:                basis,
		Closed:               true,
		ClosedAt:             month.ClosedAt,
		PostedTransactionIDs: splitSpecialFundTransactionIDs(month.ClosedTransactionIDs),
		Rates: SpecialFundRates{
			CustodyRatePct: month.ClosedCustodyRatePct,
			ExciseDutyPct:  month.ClosedExciseDutyPct,
			VATPct:         month.ClosedVATPct,
			ClientSharePct: month.ClosedClientSharePct,
		},
	}
}

/* ---- Recording a month's two inputs ---- */

// RecordSpecialFundMonthInput is what the desk is told for one month. Each
// figure is optional: the profit and the month-end value arrive from the
// fund manager and the custodian at different times, so either can be
// recorded without the other.
type RecordSpecialFundMonthInput struct {
	Month       string   `json:"month"`
	GrossProfit *float64 `json:"gross_profit"`
	MarketValue *float64 `json:"market_value"`
	Notes       string   `json:"notes"`
}

// RecordSpecialFundMonth records what a fund earned over a month and what it
// was worth at the end of it. Both are recorded against the holding as a
// whole, never against one subscription: the fund manager declares one
// figure for the holding, and apportioning it across the placements that
// built it would be inventing a split nobody stated.
//
// A closed month is refused. Reopening one is not an edit — it is undoing an
// accounting entry — so it is deliberately not offered here.
func RecordSpecialFundMonth(actor *models.User, portfolioID, fundName string,
	input RecordSpecialFundMonthInput) (*SpecialFundSchedule, error) {

	fund, err := getSpecialFund(portfolioID, fundName)
	if err != nil {
		return nil, err
	}
	month, err := resolveShareChangeMonth(input.Month)
	if err != nil {
		return nil, err
	}
	if input.GrossProfit == nil && input.MarketValue == nil {
		return nil, BadRequest("Record the month's profit, its market value, or both")
	}
	if input.MarketValue != nil && *input.MarketValue < 0 {
		return nil, BadRequest("A market value cannot be negative")
	}

	var stored models.SpecialFundMonth
	err = DB.Where("portfolio_id = ? AND fund_name = ? AND month = ?", portfolioID, fundName, month).
		First(&stored).Error
	switch {
	case err == nil:
		if stored.Closed {
			return nil, Conflict("The " + month + " month is closed, so its figures no longer change")
		}
	case errorIsNotFound(err):
		stored = models.SpecialFundMonth{
			ID: uuid.NewString(), PortfolioID: portfolioID, FundName: fundName, Month: month,
		}
	default:
		return nil, err
	}

	detail := []string{}
	if input.GrossProfit != nil {
		detail = append(detail, fmt.Sprintf("profit %.2f → %.2f", stored.GrossProfit, round2(*input.GrossProfit)))
		stored.GrossProfit = round2(*input.GrossProfit)
	}
	if input.MarketValue != nil {
		was := "none"
		if stored.MarketValue != nil {
			was = fmt.Sprintf("%.2f", *stored.MarketValue)
		}
		value := round2(*input.MarketValue)
		detail = append(detail, fmt.Sprintf("market value %s → %.2f", was, value))
		stored.MarketValue = &value
	}
	stored.RecordedBy = actor.ID
	if err := DB.Save(&stored).Error; err != nil {
		return nil, err
	}

	notes := ""
	if trimmed := strings.TrimSpace(input.Notes); trimmed != "" {
		notes = " — " + trimmed
	}
	RecordAudit(actor, AuditModuleOrders, "Recorded a special fund month", fund.FundName,
		fmt.Sprintf("%s: %s%s", month, strings.Join(detail, ", "), notes))

	return BuildSpecialFundSchedule(portfolioID, fundName)
}

/* ---- Closing a month ---- */

// CloseSpecialFundMonth signs a month off and posts it.
//
// A month cannot be closed until its month-end market value is recorded: the
// custodian charges on that value, and closing on the schedule's own
// estimate would post a fee the custodian never billed. Months are closed in
// order, since each one's running total placed is what the next opens on.
//
// Closing is what reaches the ledger: the gross profit as special fund
// income, the custodian's charge as a payable, and SIBK's own share of what
// is left — the same five-leg shape every other asset class's profit accrues
// through (see accrualLegsFor), minus the withholding tax, which a special
// fund does not bear. The client's share is not a leg of its own there
// either: it is what remains once the firm's expenses and share are taken
// off, exactly as it is for every other class.
//
// A month that made a loss posts only the custody charge. There is no income
// to recognise and no share for the firm to take, and postAccrualLegs drops
// a leg of nothing or less rather than booking a negative one.
func CloseSpecialFundMonth(actor *models.User, portfolioID, fundName, month string) (*SpecialFundSchedule, error) {
	fund, err := getSpecialFund(portfolioID, fundName)
	if err != nil {
		return nil, err
	}
	month, err = resolveShareChangeMonth(month)
	if err != nil {
		return nil, err
	}

	schedule, err := BuildSpecialFundSchedule(portfolioID, fundName)
	if err != nil {
		return nil, err
	}
	var row *SpecialFundMonthRow
	for i := range schedule.Months {
		if schedule.Months[i].Month == month {
			row = &schedule.Months[i]
			break
		}
	}
	if row == nil {
		return nil, NotFound("The " + month + " month is not on this fund's schedule")
	}
	if row.Closed {
		return nil, Conflict("The " + month + " month is already closed")
	}
	if row.MarketValueEstimated {
		return nil, BadRequest("Record the month-end market value for " + month +
			" before closing it — the custodian charges on that value, not on an estimate")
	}
	if schedule.NextToClose != "" && schedule.NextToClose != month {
		return nil, Conflict("Close " + schedule.NextToClose + " first — each month opens on the one before it")
	}

	var portfolio models.Portfolio
	if err := DB.Select("client_id").Where("id = ?", portfolioID).First(&portfolio).Error; err != nil {
		return nil, err
	}

	// The month's postings are attributed to the subscription that opened
	// the holding. The income is the whole holding's, not one placement's,
	// so any attribution is a label rather than a measurement; the earliest
	// is the one that does not move as later top-ups arrive, which keeps a
	// month already posted pointing where it always did.
	anchor := specialFundAnchorOrder(*fund)
	if anchor == "" {
		return nil, BadRequest("This fund has no subscription to post its month against")
	}

	figures := ProfitScheduleFigures{
		GrossProfit: row.GrossProfit,
		// A special fund bears no withholding of either kind, so the whole
		// gross is recognised and nothing is deducted at source.
		WithholdingTax:      0,
		FinalWithholdingTax: 0,
		CustodyFee:          row.TotalCustody,
		AmountReceivable:    row.GrossProfit,
		TotalExpenses:       row.TotalCustody,
		NetDistributable:    row.NetProfit,
		ClientShare:         row.ClientShare,
		FirmShare:           row.FirmShare,
	}
	closingDate := specialFundMonthEnd(month)
	now := time.Now()

	clientFundsCode, err := clientFundsAccount(portfolio.ClientID)
	if err != nil {
		return nil, err
	}
	if locked, err := LatestLockedDay(); err != nil {
		return nil, err
	} else if locked != "" && closingDate <= locked {
		return nil, Conflict(fmt.Sprintf(
			"%s is on or before %s, which is locked; reopen the day to close this month", closingDate, locked))
	}

	if err := DB.Transaction(func(tx *gorm.DB) error {
		legs := accrualLegsFor(specialFundAssetClass, figures, fund.FundName, month, clientFundsCode)
		posted, err := postAccrualLegsOnly(tx, actor.ID, portfolioID, portfolio.ClientID, anchor,
			closingDate, baseCurrency, legs)
		if err != nil {
			return err
		}

		var stored models.SpecialFundMonth
		err = tx.Where("portfolio_id = ? AND fund_name = ? AND month = ?", portfolioID, fundName, month).
			First(&stored).Error
		switch {
		case err == nil:
		case errorIsNotFound(err):
			stored = models.SpecialFundMonth{
				ID: uuid.NewString(), PortfolioID: portfolioID, FundName: fundName,
				Month: month, GrossProfit: row.GrossProfit, RecordedBy: actor.ID,
			}
		default:
			return err
		}
		if stored.Closed {
			return Conflict("The " + month + " month is already closed")
		}

		stored.Closed = true
		stored.ClosedAt = &now
		stored.ClosedBy = &actor.ID
		stored.ClosedPlacedInMonth = row.PlacedInMonth
		stored.ClosedPlacedToDate = row.PlacedToDate
		stored.ClosedMarketValue = row.MarketValue
		stored.ClosedCustodyFee = row.CustodyFee
		stored.ClosedExciseDuty = row.ExciseDuty
		stored.ClosedVAT = row.VAT
		stored.ClosedTotalCustody = row.TotalCustody
		stored.ClosedNetProfit = row.NetProfit
		stored.ClosedClientShare = row.ClientShare
		stored.ClosedFirmShare = row.FirmShare
		// The link back to the ledger. Without it a signed-off month's
		// figures could only be matched to the postings they produced by
		// date and narration, which is a guess rather than a reference —
		// and the one thing a closed month must be able to do is show
		// exactly what it put on the books.
		stored.ClosedTransactionIDs = strings.Join(posted, ",")
		stored.ClosedCustodyRatePct = row.Rates.CustodyRatePct
		stored.ClosedExciseDutyPct = row.Rates.ExciseDutyPct
		stored.ClosedVATPct = row.Rates.VATPct
		stored.ClosedClientSharePct = row.Rates.ClientSharePct
		return tx.Save(&stored).Error
	}); err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleOrders, "Closed a special fund month", fund.FundName,
		fmt.Sprintf("%s: gross %.2f less custody %.2f = net %.2f, client %.2f / SIBK %.2f on a market value of %.2f",
			month, row.GrossProfit, row.TotalCustody, row.NetProfit,
			row.ClientShare, row.FirmShare, row.MarketValue))

	return BuildSpecialFundSchedule(portfolioID, fundName)
}

// specialFundAnchorOrder is the subscription a month's postings are
// attributed to — the earliest on file, so the attribution does not move as
// later top-ups arrive.
func specialFundAnchorOrder(fund SpecialFund) string {
	anchor := ""
	earliest := ""
	for _, placement := range fund.Placements {
		date := ""
		if placement.PlacementDate != nil {
			date = normaliseDate(*placement.PlacementDate)
		}
		if anchor == "" || (date != "" && (earliest == "" || date < earliest)) {
			anchor, earliest = placement.OrderID, date
		}
	}
	return anchor
}

// specialFundMonthEnd is the day a month's accrual is dated: its last, so
// the income lands in the period that actually earned it rather than on the
// day the desk got to it.
func specialFundMonthEnd(month string) string {
	parsed, err := time.Parse("2006-01", month)
	if err != nil {
		return time.Now().Format(dateLayout)
	}
	return parsed.AddDate(0, 1, -1).Format(dateLayout)
}

// splitSpecialFundTransactionIDs reads the comma-separated link a closed
// month stores back into the list the schedule reports. A month closed
// before the link was recorded simply has none, which reads as an absent
// list rather than an empty-string entry that would look like a reference
// to nothing.
func splitSpecialFundTransactionIDs(stored string) []string {
	ids := []string{}
	for _, id := range strings.Split(stored, ",") {
		if id = strings.TrimSpace(id); id != "" {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	return ids
}
