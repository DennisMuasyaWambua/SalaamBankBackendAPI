package services

// The profit report reads the fixed deposit profit schedule over whichever
// period the desk wants it — a month, a quarter, a half year or a year — and
// says for each one what profit was generated, what tax and expense came off
// it, what is left, and which placements generated it.
//
// None of the arithmetic lives here. Profit, withholding tax, custody fees,
// excise duty and VAT are worked out once in fixed_deposit_profit.go, so the
// placement screen, the investment universe and this report cannot quote
// different figures; all this does is bucket those months and add them up.

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
)

// The periods a profit report can be read over.
const (
	ProfitPeriodMonthly    = "monthly"
	ProfitPeriodQuarterly  = "quarterly"
	ProfitPeriodSemiAnnual = "semi-annual"
	ProfitPeriodAnnual     = "annual"
)

// AvailableProfitPeriods is the catalogue, in the order a screen offers them.
var AvailableProfitPeriods = []string{
	ProfitPeriodMonthly,
	ProfitPeriodQuarterly,
	ProfitPeriodSemiAnnual,
	ProfitPeriodAnnual,
}

// monthPeriodLayout is how the schedule keys a calendar month.
const monthPeriodLayout = "2006-01"

// ProfitReportSource is one placement's contribution — what generated the
// profit. Its figures are in shillings, so placements held in different
// currencies read side by side under the period they sit in.
type ProfitReportSource struct {
	OrderID       string  `json:"order_id"`
	InstrumentID  string  `json:"instrument_id"`
	Counterparty  string  `json:"counterparty"`
	Bank          string  `json:"bank"`
	PortfolioID   string  `json:"portfolio_id"`
	PortfolioName string  `json:"portfolio_name"`
	ClientID      string  `json:"client_id"`
	ClientName    string  `json:"client_name"`
	Custodian     string  `json:"custodian"`
	Currency      string  `json:"currency"`
	Principal     float64 `json:"principal"`
	PrincipalKES  float64 `json:"principal_kes"`
	ProfitRate    float64 `json:"profit_rate"`
	PlacementDate string  `json:"placement_date"`
	MaturityDate  string  `json:"maturity_date"`
	ProfitScheduleFigures
}

// ProfitReportPeriod is one row of the report: a month, quarter, half year or
// year, and the placements that earned it.
type ProfitReportPeriod struct {
	ProfitScheduleMonth
	Sources []ProfitReportSource `json:"sources"`
}

// PortfolioProfitReport is the profit one client's holdings — or the whole
// book — generated, period by period, with the placements behind it.
type PortfolioProfitReport struct {
	// client where the report was asked for one client, general otherwise.
	Scope      string `json:"scope"`
	ClientID   string `json:"client_id"`
	ClientName string `json:"client_name"`
	AssetClass string `json:"asset_class"`
	// The period the rows are rolled up to.
	Period string `json:"period"`
	AsOf   string `json:"as_of"`
	// Always KES: placements in more than one currency can only be added up
	// in a common one.
	Currency      string   `json:"currency"`
	MixedCurrency bool     `json:"mixed_currency"`
	Currencies    []string `json:"currencies"`

	PrincipalKES   float64              `json:"principal_kes"`
	PlacementCount int                  `json:"placement_count"`
	Periods        []ProfitReportPeriod `json:"periods"`
	// Each placement's own total over the whole span, largest first.
	Sources []ProfitReportSource `json:"sources"`
	// The whole span, and the part of it already run. EarnedToDate is counted
	// month by month, so it is not the sum of the elapsed periods: a quarter
	// two months into its run has earned something while the quarter itself
	// has not finished.
	Total        ProfitScheduleFigures `json:"total"`
	EarnedToDate ProfitScheduleFigures `json:"earned_to_date"`
}

// resolveProfitPeriod reads the caller's period, defaulting to monthly.
func resolveProfitPeriod(period string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(period)) {
	case "":
		return ProfitPeriodMonthly, nil
	case ProfitPeriodMonthly:
		return ProfitPeriodMonthly, nil
	case ProfitPeriodQuarterly:
		return ProfitPeriodQuarterly, nil
	case ProfitPeriodSemiAnnual:
		return ProfitPeriodSemiAnnual, nil
	case ProfitPeriodAnnual:
		return ProfitPeriodAnnual, nil
	default:
		return "", BadRequest("period must be one of " + strings.Join(AvailableProfitPeriods, ", "))
	}
}

// profitPeriodKey is the bucket a calendar month falls into and what that
// bucket is called. The keys sort chronologically as strings — 2026-03 before
// 2026-Q2 before 2027 — which is what orders the report.
//
// A row the schedule did not key by calendar month stands as its own bucket
// rather than being folded somewhere it does not belong.
func profitPeriodKey(period, label, granularity string) (string, string) {
	at, err := time.Parse(monthPeriodLayout, period)
	if err != nil {
		return period, label
	}
	year, month := at.Year(), int(at.Month())

	switch granularity {
	case ProfitPeriodQuarterly:
		quarter := (month-1)/3 + 1
		return fmt.Sprintf("%d-Q%d", year, quarter), fmt.Sprintf("Q%d %d", quarter, year)
	case ProfitPeriodSemiAnnual:
		half := (month-1)/6 + 1
		return fmt.Sprintf("%d-H%d", year, half), fmt.Sprintf("H%d %d", half, year)
	case ProfitPeriodAnnual:
		return strconv.Itoa(year), strconv.Itoa(year)
	default:
		return period, label
	}
}

// aggregateProfitPeriods buckets a monthly series into the period asked for.
// Monthly hands the series back as it stands.
//
// A period's figures are its months added and rounded once at the end, and
// its cumulative gross is restated as the running total over the periods. It
// opens on the earliest month's start and closes on the latest one's end, and
// counts as earned only once every month in it has run — the same rule the
// combined schedule applies across placements. Days are the months' days
// added: the days in the period that a placement was actually held.
func aggregateProfitPeriods(months []ProfitScheduleMonth, granularity string) []ProfitScheduleMonth {
	buckets := make(map[string]*ProfitScheduleMonth, len(months))
	for _, month := range months {
		key, label := profitPeriodKey(month.Period, month.Label, granularity)
		entry, ok := buckets[key]
		if !ok {
			entry = &ProfitScheduleMonth{
				Period: key,
				Label:  label,
				Start:  month.Start,
				End:    month.End,
				// Narrowed by every month that has not run.
				Elapsed: true,
			}
			buckets[key] = entry
		}
		if month.Start < entry.Start {
			entry.Start = month.Start
		}
		if month.End > entry.End {
			entry.End = month.End
		}
		entry.Elapsed = entry.Elapsed && month.Elapsed
		addFigures(&entry.ProfitScheduleFigures, month.ProfitScheduleFigures, 1)
	}

	keys := make([]string, 0, len(buckets))
	for key := range buckets {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	rows := make([]ProfitScheduleMonth, 0, len(keys))
	cumulative := 0.0
	cumulativeDays := 0
	for _, key := range keys {
		entry := buckets[key]
		entry.ProfitScheduleFigures = roundFigures(entry.ProfitScheduleFigures)
		cumulative = round2(cumulative + entry.GrossProfit)
		entry.CumulativeGross = cumulative
		cumulativeDays += entry.Days
		entry.CumulativeDays = cumulativeDays
		rows = append(rows, *entry)
	}
	return rows
}

// sourceOf names a placement, with no figures against it yet.
func sourceOf(deposit FixedDepositProfitSchedule) ProfitReportSource {
	return ProfitReportSource{
		OrderID:       deposit.OrderID,
		InstrumentID:  deposit.InstrumentID,
		Counterparty:  deposit.Counterparty,
		Bank:          deposit.Bank,
		PortfolioID:   deposit.PortfolioID,
		PortfolioName: deposit.PortfolioName,
		ClientID:      deposit.ClientID,
		ClientName:    deposit.ClientName,
		Custodian:     deposit.Custodian,
		Currency:      deposit.Currency,
		Principal:     deposit.Principal,
		PrincipalKES:  deposit.PrincipalKES,
		ProfitRate:    deposit.ProfitRate,
		PlacementDate: deposit.PlacementDate,
		MaturityDate:  deposit.MaturityDate,
	}
}

// sortProfitSources puts the largest earner first, which is the order the
// question "what generated this" wants answering in. Ties fall back to the
// order id so the same report twice reads the same way.
func sortProfitSources(sources []ProfitReportSource) {
	sort.SliceStable(sources, func(i, j int) bool {
		if sources[i].GrossProfit != sources[j].GrossProfit {
			return sources[i].GrossProfit > sources[j].GrossProfit
		}
		return sources[i].OrderID < sources[j].OrderID
	})
}

// profitSourcesByPeriod attributes each period's profit to the placements
// that earned it, converted to shillings at each placement's own rate.
//
// Each placement's figures are rounded on their own, so a period's sources
// can sit a cent either side of the period total they explain where the book
// spans more than one currency.
func profitSourcesByPeriod(deposits []FixedDepositProfitSchedule, granularity string) map[string][]ProfitReportSource {
	byPeriod := map[string]map[string]*ProfitReportSource{}
	for _, deposit := range deposits {
		for _, month := range deposit.Months {
			key, _ := profitPeriodKey(month.Period, month.Label, granularity)
			placements, ok := byPeriod[key]
			if !ok {
				placements = map[string]*ProfitReportSource{}
				byPeriod[key] = placements
			}
			entry, ok := placements[deposit.OrderID]
			if !ok {
				source := sourceOf(deposit)
				entry = &source
				placements[deposit.OrderID] = entry
			}
			addFigures(&entry.ProfitScheduleFigures, month.ProfitScheduleFigures, deposit.KESRate)
		}
	}

	sources := make(map[string][]ProfitReportSource, len(byPeriod))
	for key, placements := range byPeriod {
		rows := make([]ProfitReportSource, 0, len(placements))
		for _, placement := range placements {
			placement.ProfitScheduleFigures = roundFigures(placement.ProfitScheduleFigures)
			rows = append(rows, *placement)
		}
		sortProfitSources(rows)
		sources[key] = rows
	}
	return sources
}

// profitSourceTotals is each placement's whole span, in shillings.
func profitSourceTotals(deposits []FixedDepositProfitSchedule) []ProfitReportSource {
	rows := make([]ProfitReportSource, 0, len(deposits))
	for _, deposit := range deposits {
		source := sourceOf(deposit)
		addFigures(&source.ProfitScheduleFigures, deposit.Total, deposit.KESRate)
		source.ProfitScheduleFigures = roundFigures(source.ProfitScheduleFigures)
		rows = append(rows, source)
	}
	sortProfitSources(rows)
	return rows
}

// BuildPortfolioProfitReport is the profit one client's holdings generated,
// read over the given period. Pass an empty client id for the whole book.
func BuildPortfolioProfitReport(clientID, asOf, period string) (*PortfolioProfitReport, error) {
	granularity, err := resolveProfitPeriod(period)
	if err != nil {
		return nil, err
	}

	schedule, err := ClientFixedDepositProfitSchedule(clientID, asOf)
	if err != nil {
		return nil, err
	}

	scope := "general"
	if strings.TrimSpace(clientID) != "" {
		scope = "client"
	}

	sources := profitSourcesByPeriod(schedule.Deposits, granularity)
	rows := aggregateProfitPeriods(schedule.Months, granularity)
	periods := make([]ProfitReportPeriod, 0, len(rows))
	for _, row := range rows {
		earners := sources[row.Period]
		if earners == nil {
			earners = []ProfitReportSource{}
		}
		periods = append(periods, ProfitReportPeriod{ProfitScheduleMonth: row, Sources: earners})
	}

	return &PortfolioProfitReport{
		Scope:          scope,
		ClientID:       schedule.ClientID,
		ClientName:     schedule.ClientName,
		AssetClass:     schedule.AssetClass,
		Period:         granularity,
		AsOf:           schedule.AsOf,
		Currency:       schedule.Currency,
		MixedCurrency:  schedule.MixedCurrency,
		Currencies:     schedule.Currencies,
		PrincipalKES:   schedule.PrincipalKES,
		PlacementCount: len(schedule.Deposits),
		Periods:        periods,
		Sources:        profitSourceTotals(schedule.Deposits),
		Total:          schedule.Total,
		EarnedToDate:   schedule.EarnedToDate,
	}, nil
}
