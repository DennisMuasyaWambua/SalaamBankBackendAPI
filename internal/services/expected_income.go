package services

// When the book's profit is next due, and from what.
//
// The guide (§6) asks for income to be forecast and then matched as the
// cash arrives, rather than waiting for somebody to notice a receipt: a
// distribution that never turns up is only visible if it was expected.
// models.ExpectedIncomeItem has held the shape of that forecast since
// Sprint 4 and the day close already gates on it — gateExpectedIncomeOverdue
// counts rows past their pay date — but nothing ever wrote a row, so the
// gate has been passing on an empty table and no screen had a calendar to
// draw.
//
// This is the writer. It derives nothing of its own: each asset class
// already computes when its profit falls due, and this fans out over those
// same engines so the calendar and the placement's own schedule cannot
// disagree.
//
//	Wakala fixed deposit   FixedDepositProfitScheduleFor — a month at a time
//	Sukuk                  SukukCouponScheduleFor        — a coupon at a time
//	Private financing      PrivateFinancingScheduleFor   — a repayment at a time
//
// Three classes are deliberately absent. A special fund pays whatever its
// manager declares, on terms this firm does not set, so there is nothing to
// forecast from — see special_fund_profit.go; it is reported as unforecastable
// rather than silently left out. Investment property bills rent through the
// invoice register, which is already a record of money expected, and
// forecasting it here too would count it twice. Cash earns nothing to expect.

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"
	"fundmanagementbackend/internal/money"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

/* ---- Building the forecast --------------------------------------------- */

// expectedIncomeDraft is one payment a placement's own schedule says is
// still to come, before it is written as a row.
type expectedIncomeDraft struct {
	EventType   string
	PayDate     string
	PeriodStart string
	PeriodEnd   string
	Gross       float64
	Withholding float64
	Net         float64
	Currency    string
}

// forecastKey identifies one expected payment across rebuilds, so running
// the forecast twice updates the row it wrote last time rather than adding
// a second one. One payment is one order, one event and one date.
func forecastKey(orderID, eventType, payDate string) string {
	return fmt.Sprintf("ORDER:%s:%s:%s", orderID, eventType, payDate)
}

// ExpectedIncomeUnforecastable is a placement whose profit cannot be
// forecast, and why — stated rather than quietly skipped, because "nothing
// expected" and "nothing we can work out" read the same on a calendar and
// mean very different things.
type ExpectedIncomeUnforecastable struct {
	OrderID     string `json:"order_id"`
	OrderNumber string `json:"order_number"`
	AssetClass  string `json:"asset_class"`
	Reason      string `json:"reason"`
}

// ExpectedIncomeForecast is what one rebuild came to.
type ExpectedIncomeForecast struct {
	AsOf       string `json:"as_of"`
	Placements int    `json:"placements"`
	Written    int    `json:"written"`
	// Rows dropped because the payment they named has since been collected,
	// or the schedule behind it moved.
	Removed        int                            `json:"removed"`
	Unforecastable []ExpectedIncomeUnforecastable `json:"unforecastable,omitempty"`
}

// RebuildExpectedIncome re-derives the forecast for every open placement.
//
// Safe to run as often as anyone likes: rows are keyed by the payment they
// name, so a rebuild updates what it wrote before. A row somebody has since
// confirmed, matched or written off is left exactly as it is — the forecast
// owns what is still only forecast, and nothing else.
func RebuildExpectedIncome(actor *models.User, asOf string) (*ExpectedIncomeForecast, error) {
	when := strings.TrimSpace(asOf)
	if when == "" {
		when = time.Now().Format(dateLayout)
	}
	when, err := requiredDate(when)
	if err != nil {
		return nil, err
	}

	var orders []models.Order
	if err := DB.Where("status = ?", OrderApproved).Find(&orders).Error; err != nil {
		return nil, err
	}

	result := &ExpectedIncomeForecast{AsOf: when, Unforecastable: []ExpectedIncomeUnforecastable{}}
	now := time.Now()

	for _, order := range orders {
		drafts, reason := expectedIncomeFor(order, when)
		if reason != "" {
			result.Unforecastable = append(result.Unforecastable, ExpectedIncomeUnforecastable{
				OrderID: order.ID, OrderNumber: order.OrderNumber,
				AssetClass: order.AssetClass, Reason: reason,
			})
			continue
		}
		if len(drafts) == 0 {
			continue
		}
		result.Placements++

		written, removed, err := writeExpectedIncome(order, drafts, now)
		if err != nil {
			return nil, err
		}
		result.Written += written
		result.Removed += removed
	}

	if actor != nil {
		RecordAudit(actor, AuditModuleAccounting, "Rebuilt the expected-income forecast",
			when, fmt.Sprintf("%d placement(s), %d payment(s) expected, %d no longer expected",
				result.Placements, result.Written, result.Removed))
	}
	return result, nil
}

// writeExpectedIncome puts one placement's drafts on the register and takes
// off whatever it used to expect and no longer does, in one transaction so
// the calendar is never half rebuilt.
func writeExpectedIncome(order models.Order, drafts []expectedIncomeDraft,
	now time.Time) (written int, removed int, err error) {

	keys := make([]string, 0, len(drafts))
	for _, draft := range drafts {
		keys = append(keys, forecastKey(order.ID, draft.EventType, draft.PayDate))
	}

	err = DB.Transaction(func(tx *gorm.DB) error {
		for index, draft := range drafts {
			key := keys[index]

			var existing models.ExpectedIncomeItem
			lookup := tx.Where("forecast_key = ?", key).First(&existing).Error
			if lookup == nil {
				// Anything past FORECAST has had a person or a receipt
				// involved; the forecast does not get to overwrite that.
				if existing.Status != models.ExpectedForecast {
					continue
				}
				if err := tx.Model(&existing).Updates(map[string]any{
					"period_start":         dateOrNil(draft.PeriodStart),
					"period_end":           dateOrNil(draft.PeriodEnd),
					"gross_expected":       money.NumericFromFloat(draft.Gross),
					"withholding_expected": money.NumericFromFloat(draft.Withholding),
					"net_expected":         money.NumericFromFloat(draft.Net),
					"currency":             draft.Currency,
					"updated_at":           now,
				}).Error; err != nil {
					return err
				}
				written++
				continue
			}
			if lookup != gorm.ErrRecordNotFound {
				return lookup
			}

			orderID := order.ID
			if err := tx.Create(&models.ExpectedIncomeItem{
				ID:                  uuid.NewString(),
				PortfolioID:         order.PortfolioID,
				OrderID:             &orderID,
				EventType:           draft.EventType,
				PeriodStart:         dateOrNil(draft.PeriodStart),
				PeriodEnd:           dateOrNil(draft.PeriodEnd),
				PayDate:             draft.PayDate,
				EntitledQuantity:    money.NumericFromFloat(0),
				GrossExpected:       money.NumericFromFloat(draft.Gross),
				WithholdingExpected: money.NumericFromFloat(draft.Withholding),
				NetExpected:         money.NumericFromFloat(draft.Net),
				Currency:            draft.Currency,
				Status:              models.ExpectedForecast,
				MatchedAmount:       money.NumericFromFloat(0),
				MatchVariance:       money.NumericFromFloat(0),
				ForecastKey:         key,
				CreatedAt:           now,
				UpdatedAt:           now,
			}).Error; err != nil {
				return err
			}
			written++
		}

		// What this placement used to expect and no longer does: a month
		// that has since been collected, or a schedule that moved under a
		// rate change. Only ever rows still untouched at FORECAST.
		stale := tx.Where("order_id = ? AND status = ?", order.ID, models.ExpectedForecast)
		if len(keys) > 0 {
			stale = stale.Where("forecast_key NOT IN ?", keys)
		}
		outcome := stale.Delete(&models.ExpectedIncomeItem{})
		if outcome.Error != nil {
			return outcome.Error
		}
		removed = int(outcome.RowsAffected)
		return nil
	})

	return written, removed, err
}

// expectedIncomeFor is what one placement still expects to be paid, from
// the asset class's own schedule. A blank reason with no drafts means the
// placement is simply paid up; a reason means its profit cannot be worked
// out at all.
func expectedIncomeFor(order models.Order, asOf string) ([]expectedIncomeDraft, string) {
	currency := strings.ToUpper(strings.TrimSpace(order.Currency))
	if currency == "" {
		currency = baseCurrency
	}

	switch {
	case isSukukClass(order.AssetClass):
		schedule, err := SukukCouponScheduleFor(order.ID, asOf)
		if err != nil {
			return nil, "its coupon calendar could not be worked out: " + err.Error()
		}
		drafts := profitDrafts(schedule.Coupons, currency)
		// The paper itself comes back at par on the maturity date.
		drafts = appendMaturity(drafts, schedule.MaturityDate, schedule.FaceValue, currency)
		return drafts, ""

	case isFixedDepositClass(order.AssetClass):
		schedule, err := FixedDepositProfitScheduleFor(order.ID, asOf)
		if err != nil {
			return nil, "its profit schedule could not be worked out: " + err.Error()
		}
		drafts := profitDrafts(schedule.Months, currency)
		drafts = appendMaturity(drafts, schedule.MaturityDate, schedule.Principal, currency)
		return drafts, ""

	case isPrivateFinancingClass(order.AssetClass):
		schedule, err := PrivateFinancingScheduleFor(order.ID, asOf)
		if err != nil {
			return nil, "its repayment schedule could not be worked out: " + err.Error()
		}
		drafts := []expectedIncomeDraft{}
		for _, repayment := range schedule.Repayments {
			if repayment.Collected || round2(repayment.Profit) <= 0 {
				continue
			}
			// The principal is not forecast beside it: a facility amortises,
			// so the capital comes back inside these same repayments rather
			// than at a maturity, and listing both would double the row.
			drafts = append(drafts, expectedIncomeDraft{
				EventType: models.IncomeEventDistribution,
				PayDate:   normaliseDate(repayment.DueDate),
				PeriodEnd: normaliseDate(repayment.DueDate),
				Gross:     round2(repayment.Profit),
				Net:       round2(repayment.Profit),
				Currency:  currency,
			})
		}
		return drafts, ""

	case strings.EqualFold(strings.TrimSpace(order.AssetClass), "special fund"):
		return nil, "a special fund pays what its manager declares, so there is no schedule to forecast from"
	}

	return nil, ""
}

// profitDrafts turns the months of a schedule — a deposit's or a sukuk's,
// which share a shape — into the payments still to come. A month already
// pushed into cash is not expected: it has arrived.
func profitDrafts(months []ProfitScheduleMonth, currency string) []expectedIncomeDraft {
	drafts := make([]expectedIncomeDraft, 0, len(months))
	for _, month := range months {
		if month.Pushed || round2(month.GrossProfit) <= 0 {
			continue
		}
		drafts = append(drafts, expectedIncomeDraft{
			EventType:   models.IncomeEventDistribution,
			PayDate:     normaliseDate(month.End),
			PeriodStart: normaliseDate(month.Start),
			PeriodEnd:   normaliseDate(month.End),
			Gross:       round2(month.GrossProfit),
			Withholding: round2(month.WithholdingTax),
			// What the payer actually hands over, which is the figure a
			// receipt will be matched against — never the gross.
			Net:      round2(month.AmountReceivable),
			Currency: currency,
		})
	}
	return drafts
}

// appendMaturity adds the return of the capital itself on the day the
// placement runs out, where it has a date and an amount to state.
func appendMaturity(drafts []expectedIncomeDraft, maturityDate string,
	amount float64, currency string) []expectedIncomeDraft {

	date := normaliseDate(maturityDate)
	if date == "" || round2(amount) <= 0 {
		return drafts
	}
	return append(drafts, expectedIncomeDraft{
		EventType: models.IncomeEventMaturity,
		PayDate:   date,
		Gross:     round2(amount),
		Net:       round2(amount),
		Currency:  currency,
	})
}

/* ---- Reading the calendar ---------------------------------------------- */

// ExpectedIncomeLine is one expected payment, with enough of the placement
// behind it to be read on a calendar without opening anything.
type ExpectedIncomeLine struct {
	ID        string `json:"id"`
	EventType string `json:"event_type"`
	Status    string `json:"status"`
	PayDate   string `json:"pay_date"`
	// YYYY-MM, so a calendar can group without parsing the date again.
	Period      string `json:"period"`
	PeriodStart string `json:"period_start,omitempty"`
	PeriodEnd   string `json:"period_end,omitempty"`

	AssetClass    string `json:"asset_class"`
	OrderID       string `json:"order_id,omitempty"`
	OrderNumber   string `json:"order_number,omitempty"`
	Instrument    string `json:"instrument,omitempty"`
	Counterparty  string `json:"counterparty,omitempty"`
	PortfolioID   string `json:"portfolio_id"`
	PortfolioName string `json:"portfolio_name,omitempty"`
	ClientID      string `json:"client_id,omitempty"`
	ClientName    string `json:"client_name,omitempty"`

	Currency    string  `json:"currency"`
	Gross       float64 `json:"gross_expected"`
	Withholding float64 `json:"withholding_expected"`
	Net         float64 `json:"net_expected"`
	// The net, converted at today's published rate, so classes and
	// currencies can be added into one total — the same conversion every
	// other figure in the app uses. See aum.go.
	NetBase float64 `json:"net_expected_base"`
	// Past its pay date with nothing matched against it. Reported here
	// rather than written onto the row: the status is the day close's to
	// move, not a read's.
	Overdue bool `json:"overdue"`
}

// ExpectedIncomeTotal is one slice of the calendar — an asset class, or a
// month — and what it comes to in the base currency.
type ExpectedIncomeTotal struct {
	Key     string  `json:"key"`
	Label   string  `json:"label"`
	Amount  float64 `json:"amount"`
	Count   int     `json:"count"`
	Overdue float64 `json:"overdue,omitempty"`
}

// ExpectedIncomeCalendar is when the book's profit is next due, by asset
// class and by month.
type ExpectedIncomeCalendar struct {
	From     string `json:"from"`
	To       string `json:"to"`
	Currency string `json:"currency"`
	// Everything still expected in the window, converted and summed, and
	// how much of it is already late.
	Total        float64 `json:"total"`
	OverdueTotal float64 `json:"overdue_total"`

	ByAssetClass []ExpectedIncomeTotal `json:"by_asset_class"`
	ByMonth      []ExpectedIncomeTotal `json:"by_month"`
	Lines        []ExpectedIncomeLine  `json:"lines"`

	// Placements whose profit cannot be forecast at all, so a reader can
	// tell an empty calendar from an unknowable one.
	Unforecastable []ExpectedIncomeUnforecastable `json:"unforecastable,omitempty"`
}

// ExpectedIncomeQuery narrows the calendar. Every field is optional; the
// default is everything still open, in date order.
type ExpectedIncomeQuery struct {
	From        string
	To          string
	EventType   string
	AssetClass  string
	PortfolioID string
	// Settled rows — matched, written off, cancelled — are left out unless
	// this is set: a calendar answers what is still coming.
	IncludeSettled bool
}

// openExpectedStatuses are the ones a forward calendar shows: still
// expected, or expected and late.
var openExpectedStatuses = []string{
	models.ExpectedForecast, models.ExpectedConfirmed,
	models.ExpectedOverdue, models.ExpectedPartMatched,
}

// BuildExpectedIncomeCalendar reads the forecast back as a calendar: every
// payment still expected in the window, rolled up by asset class and by
// month.
//
// The asset class comes from the order the forecast hangs off rather than
// being stored on the row, so a placement reclassified on the register
// moves on this calendar too rather than keeping whatever it was called on
// the day the forecast ran.
func BuildExpectedIncomeCalendar(query ExpectedIncomeQuery) (*ExpectedIncomeCalendar, error) {
	from := normaliseDate(strings.TrimSpace(query.From))
	to := normaliseDate(strings.TrimSpace(query.To))

	items := []models.ExpectedIncomeItem{}
	lookup := DB.Model(&models.ExpectedIncomeItem{})
	if from != "" {
		lookup = lookup.Where("pay_date >= ?", from)
	}
	if to != "" {
		lookup = lookup.Where("pay_date <= ?", to)
	}
	if event := strings.TrimSpace(query.EventType); event != "" {
		lookup = lookup.Where("event_type = ?", strings.ToUpper(event))
	}
	if portfolio := strings.TrimSpace(query.PortfolioID); portfolio != "" {
		lookup = lookup.Where("portfolio_id = ?", portfolio)
	}
	if !query.IncludeSettled {
		lookup = lookup.Where("status IN ?", openExpectedStatuses)
	}
	if err := lookup.Order("pay_date").Find(&items).Error; err != nil {
		return nil, err
	}

	orders, err := ordersBehindExpectedIncome(items)
	if err != nil {
		return nil, err
	}
	portfolios, clients, err := placementsBehindExpectedIncome(items)
	if err != nil {
		return nil, err
	}
	rates, err := kesRates()
	if err != nil {
		return nil, err
	}

	calendar := &ExpectedIncomeCalendar{
		From: from, To: to, Currency: baseCurrency,
		ByAssetClass: []ExpectedIncomeTotal{}, ByMonth: []ExpectedIncomeTotal{},
		Lines: []ExpectedIncomeLine{},
	}
	today := time.Now().Format(dateLayout)
	wanted := strings.TrimSpace(query.AssetClass)

	byClass := map[string]*ExpectedIncomeTotal{}
	byMonth := map[string]*ExpectedIncomeTotal{}
	classOrder := []string{}
	monthOrder := []string{}

	for _, item := range items {
		line := ExpectedIncomeLine{
			ID: item.ID, EventType: item.EventType, Status: item.Status,
			PayDate:     normaliseDate(item.PayDate),
			PeriodStart: normaliseDate(dateOrBlank(item.PeriodStart)),
			PeriodEnd:   normaliseDate(dateOrBlank(item.PeriodEnd)),
			PortfolioID: item.PortfolioID,
			Currency:    item.Currency, Gross: item.GrossExpected.Float(),
			Withholding: item.WithholdingExpected.Float(), Net: item.NetExpected.Float(),
		}
		if len(line.PayDate) >= 7 {
			line.Period = line.PayDate[:7]
		}
		line.Overdue = line.PayDate != "" && line.PayDate < today

		if item.OrderID != nil {
			if order, found := orders[*item.OrderID]; found {
				line.OrderID = order.ID
				line.OrderNumber = order.OrderNumber
				line.Instrument = order.InstrumentID
				line.Counterparty = order.Counterparty
				line.AssetClass = strings.TrimSpace(order.AssetClass)
			}
		}
		if line.AssetClass == "" {
			line.AssetClass = "Unclassified"
		}
		if wanted != "" && !strings.EqualFold(line.AssetClass, wanted) {
			continue
		}
		line.PortfolioName = portfolios[item.PortfolioID].Name
		line.ClientID = portfolios[item.PortfolioID].ClientID
		line.ClientName = clients[line.ClientID]

		line.NetBase = round2(toUSD(line.Net, line.Currency, rates))
		calendar.Total += line.NetBase
		if line.Overdue {
			calendar.OverdueTotal += line.NetBase
		}

		addExpectedTotal(byClass, &classOrder, line.AssetClass, line.AssetClass, line)
		if line.Period != "" {
			addExpectedTotal(byMonth, &monthOrder, line.Period, expectedMonthLabel(line.Period), line)
		}
		calendar.Lines = append(calendar.Lines, line)
	}

	calendar.Total = round2(calendar.Total)
	calendar.OverdueTotal = round2(calendar.OverdueTotal)

	for _, key := range classOrder {
		byClass[key].Amount = round2(byClass[key].Amount)
		byClass[key].Overdue = round2(byClass[key].Overdue)
		calendar.ByAssetClass = append(calendar.ByAssetClass, *byClass[key])
	}
	sort.SliceStable(calendar.ByAssetClass, func(i, j int) bool {
		return calendar.ByAssetClass[i].Amount > calendar.ByAssetClass[j].Amount
	})

	// Months read forward in time, not largest first: this one is a calendar.
	sort.Strings(monthOrder)
	for _, key := range monthOrder {
		byMonth[key].Amount = round2(byMonth[key].Amount)
		byMonth[key].Overdue = round2(byMonth[key].Overdue)
		calendar.ByMonth = append(calendar.ByMonth, *byMonth[key])
	}

	return calendar, nil
}

func addExpectedTotal(totals map[string]*ExpectedIncomeTotal, order *[]string,
	key, label string, line ExpectedIncomeLine) {

	entry, seen := totals[key]
	if !seen {
		entry = &ExpectedIncomeTotal{Key: key, Label: label}
		totals[key] = entry
		*order = append(*order, key)
	}
	entry.Amount += line.NetBase
	entry.Count++
	if line.Overdue {
		entry.Overdue += line.NetBase
	}
}

// dateOrNil is a date column's value, or nothing where there is no date to
// put in it. A `date` column refuses an empty string, and a maturity covers
// no period, so the absence has to be a NULL rather than a blank.
func dateOrNil(value string) *string {
	trimmed := normaliseDate(strings.TrimSpace(value))
	if trimmed == "" {
		return nil
	}
	return &trimmed
}

// expectedMonthLabel turns 2026-03 into "Mar 2026" for a calendar heading.
func expectedMonthLabel(period string) string {
	parsed, err := time.Parse("2006-01", period)
	if err != nil {
		return period
	}
	return parsed.Format("Jan 2006")
}

func ordersBehindExpectedIncome(items []models.ExpectedIncomeItem) (map[string]models.Order, error) {
	ids := []string{}
	seen := map[string]bool{}
	for _, item := range items {
		if item.OrderID == nil || seen[*item.OrderID] {
			continue
		}
		seen[*item.OrderID] = true
		ids = append(ids, *item.OrderID)
	}
	orders := map[string]models.Order{}
	if len(ids) == 0 {
		return orders, nil
	}
	var rows []models.Order
	if err := DB.Where("id IN ?", ids).Find(&rows).Error; err != nil {
		return nil, err
	}
	for _, order := range rows {
		orders[order.ID] = order
	}
	return orders, nil
}

// placementPortfolio is the little of a portfolio a calendar line needs.
type placementPortfolio struct {
	Name     string
	ClientID string
}

func placementsBehindExpectedIncome(items []models.ExpectedIncomeItem) (
	map[string]placementPortfolio, map[string]string, error) {

	ids := []string{}
	seen := map[string]bool{}
	for _, item := range items {
		if seen[item.PortfolioID] {
			continue
		}
		seen[item.PortfolioID] = true
		ids = append(ids, item.PortfolioID)
	}
	portfolios := map[string]placementPortfolio{}
	if len(ids) == 0 {
		return portfolios, map[string]string{}, nil
	}

	var rows []models.Portfolio
	if err := DB.Select("id, name, client_id").Where("id IN ?", ids).Find(&rows).Error; err != nil {
		return nil, nil, err
	}
	for _, portfolio := range rows {
		portfolios[portfolio.ID] = placementPortfolio{
			Name: portfolio.Name, ClientID: portfolio.ClientID,
		}
	}
	clients, err := clientNameLookup()
	if err != nil {
		return nil, nil, err
	}
	return portfolios, clients, nil
}
