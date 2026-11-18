package services

// Performance: what a mandate actually returned, and how that compares to
// the benchmark it is measured against.
//
// The guide (§6) asks for two returns and says plainly why both are needed:
//
//	"Time-weighted return is used to compare the manager against the
//	 benchmark, because it removes the effect of client deposits and
//	 withdrawals. Money-weighted return shows the client's own experience.
//	 Both are required, and both formulas are confirmed before they are
//	 built."
//
// That last sentence is why every convention this file takes is named on
// the result itself, in Basis, and repeated on screen. The arithmetic below
// is the standard one, but "standard" is not the same as "agreed", and a
// return nobody has signed off on should not be able to reach a client
// report looking like a fact. Until the business confirms these, the screen
// says so.
//
// What is deliberately NOT here: attribution in the Brinson sense —
// splitting excess return into allocation and selection effects. The guide
// names the screen "Performance & Attribution" but specifies no attribution
// formula anywhere, and inventing one would be exactly the thing §6 warns
// against. Excess return against the benchmark is reported; how it
// decomposes is left until somebody defines it.

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"
)

// The conventions this file computes on, stated once and carried onto every
// result so a reader never has to guess which variant produced a number.
const (
	// A true time-weighted return: the period is cut at every external cash
	// flow, each sub-period's return is computed on its own opening value,
	// and the sub-periods are chain-linked. This is what removes the effect
	// of client money, which is the whole reason TWR is the manager's
	// measure rather than the client's.
	performanceBasisTWR = "Time-weighted: chain-linked across sub-periods cut at each external cash flow. " +
		"A flow is treated as arriving at the end of its value date, so the day it lands earns no return on it."
	// Money-weighted: the internal rate of return over the same window,
	// solved by bisection, on an ACT/365 day count. This is the client's own
	// experience, because when they put money in changes it.
	performanceBasisMWR = "Money-weighted: the annualised internal rate of return over the window, " +
		"ACT/365, solved by bisection. Opening value is an inflow, deposits are inflows, " +
		"withdrawals and the closing value are outflows."
)

// performanceDayCount is the denominator annualising a return.
const performanceDayCount = 365.0

/* ---- What one measurement comes to -------------------------------------- */

// PerformanceSubPeriod is one chain-linked leg of a time-weighted return —
// kept on the result so the figure can be checked rather than trusted.
type PerformanceSubPeriod struct {
	From string `json:"from"`
	To   string `json:"to"`
	// The value the leg opened on, and the one it closed on before any flow
	// dated on the closing day.
	OpeningValue float64 `json:"opening_value"`
	ClosingValue float64 `json:"closing_value"`
	// External money arriving or leaving within the leg, net.
	NetFlow float64 `json:"net_flow"`
	// The leg's own return, as a percentage.
	ReturnPct float64 `json:"return_pct"`
}

// BenchmarkComparison is the index over the same window, and the difference.
type BenchmarkComparison struct {
	BenchmarkID   string  `json:"benchmark_id"`
	BenchmarkCode string  `json:"benchmark_code"`
	BenchmarkName string  `json:"benchmark_name"`
	OpeningLevel  float64 `json:"opening_level"`
	ClosingLevel  float64 `json:"closing_level"`
	ReturnPct     float64 `json:"return_pct"`
	// The manager's time-weighted return less the benchmark's — the figure
	// the comparison exists for. Against TWR rather than MWR on purpose:
	// the benchmark has no client money in it to remove.
	ExcessPct float64 `json:"excess_pct"`
}

// PortfolioPerformance is one mandate's return over one window.
type PortfolioPerformance struct {
	PortfolioID   string `json:"portfolio_id"`
	PortfolioName string `json:"portfolio_name,omitempty"`
	ClientID      string `json:"client_id,omitempty"`
	ClientName    string `json:"client_name,omitempty"`

	From     string `json:"from"`
	To       string `json:"to"`
	Currency string `json:"currency"`

	OpeningValue float64 `json:"opening_value"`
	ClosingValue float64 `json:"closing_value"`
	Deposits     float64 `json:"deposits"`
	Withdrawals  float64 `json:"withdrawals"`
	NetFlows     float64 `json:"net_flows"`
	// Closing less opening less what the client put in: the money the
	// mandate actually made, as against the money it grew by.
	GainLoss float64 `json:"gain_loss"`

	// Nil where the window does not carry enough to compute one — which is
	// a different statement from zero, and is why these are pointers.
	TWRPct           *float64 `json:"twr_pct"`
	TWRAnnualisedPct *float64 `json:"twr_annualised_pct"`
	MWRPct           *float64 `json:"mwr_pct"`

	Benchmark  *BenchmarkComparison   `json:"benchmark,omitempty"`
	SubPeriods []PerformanceSubPeriod `json:"sub_periods"`

	// How many valuation points the return was struck on, and how many of
	// them were still drafts. A return computed over two points is arithmetic
	// rather than a performance record, and a reader should be told.
	ValuationPoints int `json:"valuation_points"`
	DraftPoints     int `json:"draft_points"`

	TWRBasis string `json:"twr_basis"`
	MWRBasis string `json:"mwr_basis"`
	// What stopped a figure being produced, or what qualifies it.
	Warnings []string `json:"warnings"`
}

/* ---- Computing it -------------------------------------------------------- */

// valuationPoint is one dated NAV, after a status check.
type valuationPoint struct {
	Date  string
	Value float64
	Draft bool
}

// flowPoint is one external cash flow on one date, signed: positive is money
// the client put in.
type flowPoint struct {
	Date   string
	Amount float64
}

// PerformanceQuery asks for one portfolio's return over one window.
type PerformanceQuery struct {
	PortfolioID string
	From        string
	To          string
	// Measured against this benchmark where given; the comparison is left
	// off entirely rather than guessed when it is not.
	BenchmarkID string
}

// BuildPortfolioPerformance measures one mandate over one window.
//
// Returns a result with nil returns and a stated reason rather than an
// error where the window cannot carry a figure: "we cannot compute this,
// and here is why" is a useful answer on a performance screen, and zero is
// not.
func BuildPortfolioPerformance(query PerformanceQuery) (*PortfolioPerformance, error) {
	portfolioID := strings.TrimSpace(query.PortfolioID)
	if portfolioID == "" {
		return nil, BadRequest("Name the portfolio to measure")
	}
	from, err := requiredDate(query.From)
	if err != nil {
		return nil, BadRequest("from must be a date formatted YYYY-MM-DD")
	}
	to, err := requiredDate(query.To)
	if err != nil {
		return nil, BadRequest("to must be a date formatted YYYY-MM-DD")
	}
	if from >= to {
		return nil, BadRequest("The window must end after it starts")
	}

	var portfolio models.Portfolio
	if err := DB.Where("id = ?", portfolioID).First(&portfolio).Error; err != nil {
		return nil, NotFound("Portfolio not found")
	}

	result := &PortfolioPerformance{
		PortfolioID: portfolio.ID, PortfolioName: portfolio.Name,
		ClientID: portfolio.ClientID, From: from, To: to,
		Currency:   baseCurrency,
		SubPeriods: []PerformanceSubPeriod{}, Warnings: []string{},
		TWRBasis: performanceBasisTWR, MWRBasis: performanceBasisMWR,
	}
	if names, err := clientNameLookup(); err == nil {
		result.ClientName = names[portfolio.ClientID]
	}

	points, err := valuationSeries(portfolioID, from, to)
	if err != nil {
		return nil, err
	}
	result.ValuationPoints = len(points)
	for _, point := range points {
		if point.Draft {
			result.DraftPoints++
		}
	}

	flows, err := externalFlows(portfolioID, from, to)
	if err != nil {
		return nil, err
	}
	for _, flow := range flows {
		if flow.Amount >= 0 {
			result.Deposits += flow.Amount
		} else {
			result.Withdrawals += -flow.Amount
		}
	}
	result.Deposits = round2(result.Deposits)
	result.Withdrawals = round2(result.Withdrawals)
	result.NetFlows = round2(result.Deposits - result.Withdrawals)

	if len(points) < 2 {
		result.Warnings = append(result.Warnings, fmt.Sprintf(
			"Only %d valuation point(s) in this window — a return needs at least an opening and a closing value. Run the day close over this period, or widen the window.",
			len(points)))
		return result, nil
	}

	result.OpeningValue = round2(points[0].Value)
	result.ClosingValue = round2(points[len(points)-1].Value)
	result.GainLoss = round2(result.ClosingValue - result.OpeningValue - result.NetFlows)
	if result.DraftPoints > 0 {
		result.Warnings = append(result.Warnings, fmt.Sprintf(
			"%d of %d valuations in this window are still drafts, so this return is provisional.",
			result.DraftPoints, result.ValuationPoints))
	}

	// Time-weighted.
	subPeriods, twr, ok := timeWeightedReturn(points, flows)
	result.SubPeriods = subPeriods
	if ok {
		pct := roundReturn(twr * 100)
		result.TWRPct = &pct
		if annualised, fine := annualise(twr, from, to); fine {
			value := roundReturn(annualised * 100)
			result.TWRAnnualisedPct = &value
		}
	} else {
		result.Warnings = append(result.Warnings,
			"The time-weighted return could not be chain-linked: a sub-period opened on a value of zero or less, so its return is undefined.")
	}

	// Money-weighted.
	if mwr, solved := moneyWeightedReturn(points, flows); solved {
		pct := roundReturn(mwr * 100)
		result.MWRPct = &pct
	} else {
		result.Warnings = append(result.Warnings,
			"The money-weighted return did not converge over this window — the cash flows do not bracket a single rate.")
	}

	// Benchmark.
	if benchmarkID := strings.TrimSpace(query.BenchmarkID); benchmarkID != "" {
		comparison, err := benchmarkOver(benchmarkID, from, to)
		if err != nil {
			return nil, err
		}
		if comparison == nil {
			result.Warnings = append(result.Warnings,
				"No benchmark level is on file at both ends of this window, so no comparison is shown.")
		} else {
			if result.TWRPct != nil {
				comparison.ExcessPct = roundReturn(*result.TWRPct - comparison.ReturnPct)
			}
			result.Benchmark = comparison
		}
	}

	return result, nil
}

// valuationSeries is the portfolio's NAV on each date in the window, oldest
// first. A superseded valuation is left out — it has been replaced, and a
// return struck on a figure the firm has withdrawn would be indefensible.
func valuationSeries(portfolioID, from, to string) ([]valuationPoint, error) {
	var rows []models.PortfolioValuation
	if err := DB.Where("portfolio_id = ? AND as_of >= ? AND as_of <= ? AND status <> ?",
		portfolioID, from, to, models.PortfolioValuationSuperseded).
		Order("as_of").Find(&rows).Error; err != nil {
		return nil, err
	}

	// One point per date: where a date carries both a draft and a final,
	// the final is the one that counts.
	byDate := map[string]valuationPoint{}
	order := []string{}
	for _, row := range rows {
		date := normaliseDate(row.AsOf)
		point := valuationPoint{
			Date: date, Value: row.NetAssetValue.Float(),
			Draft: row.Status != models.PortfolioValuationFinal,
		}
		if existing, seen := byDate[date]; seen {
			if existing.Draft && !point.Draft {
				byDate[date] = point
			}
			continue
		}
		byDate[date] = point
		order = append(order, date)
	}

	sort.Strings(order)
	points := make([]valuationPoint, 0, len(order))
	for _, date := range order {
		points = append(points, byDate[date])
	}
	return points, nil
}

// externalFlows is the client's own money in and out over the window,
// signed positive for a deposit. These are what the time-weighted return
// removes and the money-weighted return is driven by.
func externalFlows(portfolioID, from, to string) ([]flowPoint, error) {
	var rows []models.ClientCashFlow
	if err := DB.Where("portfolio_id = ? AND value_date >= ? AND value_date <= ?",
		portfolioID, from, to).Order("value_date").Find(&rows).Error; err != nil {
		return nil, err
	}

	flows := make([]flowPoint, 0, len(rows))
	for _, row := range rows {
		amount := row.Amount.Float()
		if row.Direction == models.CashFlowWithdrawal {
			amount = -amount
		}
		flows = append(flows, flowPoint{Date: normaliseDate(row.ValueDate), Amount: amount})
	}
	return flows, nil
}

// timeWeightedReturn chain-links the sub-periods between valuation points.
//
// A flow is treated as arriving at the end of its value date: the leg that
// ends on that date earns its return on the capital it opened with, and the
// money that arrived joins the next leg. That convention is stated on every
// result because the alternative — treating a flow as arriving at the start
// — produces a different number from the same data.
func timeWeightedReturn(points []valuationPoint, flows []flowPoint) ([]PerformanceSubPeriod, float64, bool) {
	flowsByDate := map[string]float64{}
	for _, flow := range flows {
		flowsByDate[flow.Date] += flow.Amount
	}

	subPeriods := make([]PerformanceSubPeriod, 0, len(points)-1)
	compounded := 1.0
	ok := true

	for i := 1; i < len(points); i++ {
		opening := points[i-1].Value
		closing := points[i].Value
		// Flows dated inside the leg, including on its closing date — the
		// closing value already contains them, so they are taken back out
		// before the leg's own return is measured.
		netFlow := 0.0
		for date, amount := range flowsByDate {
			if date > points[i-1].Date && date <= points[i].Date {
				netFlow += amount
			}
		}

		leg := PerformanceSubPeriod{
			From: points[i-1].Date, To: points[i].Date,
			OpeningValue: round2(opening), ClosingValue: round2(closing),
			NetFlow: round2(netFlow),
		}
		if opening > 0 {
			legReturn := (closing - netFlow - opening) / opening
			leg.ReturnPct = roundReturn(legReturn * 100)
			compounded *= 1 + legReturn
		} else {
			// A leg opening on nothing has no return to measure. Reported
			// rather than skipped silently, because skipping it would make
			// the chain quietly wrong.
			ok = false
		}
		subPeriods = append(subPeriods, leg)
	}

	return subPeriods, compounded - 1, ok
}

// moneyWeightedReturn solves the internal rate of return over the window by
// bisection — the same approach the sukuk pricing sheet takes to yield, and
// for the same reason: there is no closed form, and a bisection over a
// bracketed range cannot run away.
//
// The cash flow series, from the portfolio's point of view: the opening
// value is money already in at the start, deposits add to it, withdrawals
// take from it, and the closing value is what it is all worth at the end.
func moneyWeightedReturn(points []valuationPoint, flows []flowPoint) (float64, bool) {
	start, err := time.Parse(dateLayout, points[0].Date)
	if err != nil {
		return 0, false
	}
	end, err := time.Parse(dateLayout, points[len(points)-1].Date)
	if err != nil {
		return 0, false
	}
	years := end.Sub(start).Hours() / 24 / performanceDayCount
	if years <= 0 {
		return 0, false
	}

	opening := points[0].Value
	closing := points[len(points)-1].Value

	type datedFlow struct {
		years  float64
		amount float64
	}
	dated := make([]datedFlow, 0, len(flows))
	for _, flow := range flows {
		when, err := time.Parse(dateLayout, flow.Date)
		if err != nil {
			continue
		}
		elapsed := when.Sub(start).Hours() / 24 / performanceDayCount
		if elapsed < 0 || elapsed > years {
			continue
		}
		dated = append(dated, datedFlow{years: elapsed, amount: flow.amountOrZero()})
	}

	// NPV at a rate: everything the client put in is discounted against what
	// the portfolio is finally worth. The root is the money-weighted return.
	npv := func(rate float64) float64 {
		discount := func(t float64) float64 { return math.Pow(1+rate, t) }
		value := -opening
		for _, flow := range dated {
			value -= flow.amount / discount(flow.years)
		}
		return value + closing/discount(years)
	}

	low, high := -0.9999, 10.0
	lowValue, highValue := npv(low), npv(high)
	if math.IsNaN(lowValue) || math.IsNaN(highValue) || lowValue*highValue > 0 {
		return 0, false
	}

	for range 200 {
		mid := (low + high) / 2
		midValue := npv(mid)
		if math.Abs(midValue) < 1e-9 {
			return mid, true
		}
		if lowValue*midValue < 0 {
			high = mid
		} else {
			low, lowValue = mid, midValue
		}
	}
	rate := (low + high) / 2
	if math.IsNaN(rate) || math.IsInf(rate, 0) {
		return 0, false
	}
	return rate, true
}

// amountOrZero keeps a malformed flow from poisoning the solve.
func (f flowPoint) amountOrZero() float64 {
	if math.IsNaN(f.Amount) || math.IsInf(f.Amount, 0) {
		return 0
	}
	return f.Amount
}

// annualise scales a period return to a year. Left off entirely for windows
// under a month: annualising a fortnight produces a number that looks like a
// forecast and is not one.
func annualise(periodReturn float64, from, to string) (float64, bool) {
	start, err := time.Parse(dateLayout, from)
	if err != nil {
		return 0, false
	}
	end, err := time.Parse(dateLayout, to)
	if err != nil {
		return 0, false
	}
	days := end.Sub(start).Hours() / 24
	if days < 28 {
		return 0, false
	}
	years := days / performanceDayCount
	if 1+periodReturn <= 0 {
		return 0, false
	}
	return math.Pow(1+periodReturn, 1/years) - 1, true
}

// benchmarkOver is the index's own return across the same window, from the
// last level on or before each end. Nil where either end has no level: a
// comparison drawn from a level that does not exist is worse than none.
func benchmarkOver(benchmarkID, from, to string) (*BenchmarkComparison, error) {
	var benchmark models.Benchmark
	if err := DB.Where("id = ?", benchmarkID).First(&benchmark).Error; err != nil {
		return nil, NotFound("Benchmark not found")
	}

	opening, err := BenchmarkLevelAsAt(benchmarkID, from)
	if err != nil || opening == nil {
		return nil, nil
	}
	closing, err := BenchmarkLevelAsAt(benchmarkID, to)
	if err != nil || closing == nil {
		return nil, nil
	}

	openingLevel := opening.Level.Float()
	closingLevel := closing.Level.Float()
	if openingLevel <= 0 {
		return nil, nil
	}

	return &BenchmarkComparison{
		BenchmarkID: benchmark.ID, BenchmarkCode: benchmark.Code, BenchmarkName: benchmark.Name,
		OpeningLevel: roundReturn(openingLevel), ClosingLevel: roundReturn(closingLevel),
		ReturnPct: roundReturn((closingLevel/openingLevel - 1) * 100),
	}, nil
}

// roundReturn is the rounding returns are carried at. Money rounds to two
// places (round2); a return does not — a basis point is a hundredth of a
// percent, and rounding one away would lose the thing being measured.
//
// Deliberately not financial_risk.go's own round4, which adds a half and
// truncates: that rounds -1.23456 to -1.2345 rather than -1.2346, because
// truncation runs toward zero. A ratio on a risk assessment is rarely
// negative so it never mattered there; a performance return is negative
// whenever the mandate lost money, which is exactly when nobody will accept
// a figure that has been quietly rounded in the firm's favour.
func roundReturn(value float64) float64 {
	return math.Round(value*10000) / 10000
}
