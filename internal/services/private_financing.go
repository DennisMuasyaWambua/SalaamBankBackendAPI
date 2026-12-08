package services

// A private financing facility over its own life: the repayment schedule it
// amortises on, the repayments actually collected against it, and closing it
// out — paid off early, or written off when it will not be.
//
// How a facility differs from a fixed deposit, and why it needs its own file:
//
//   - A deposit returns its principal once, at maturity. A facility returns
//     it piece by piece, so the principal owing falls over the term and the
//     profit earned falls with it. The schedule below is that declining
//     balance.
//   - A deposit's profit is taxed and charged custody at source. A facility's
//     is not: nothing is withheld, nothing is charged, so the profit divides
//     straight between the client and the manager.
//   - A deposit splits its profit with the client keeping most of it. A
//     facility is the other way round — the manager takes the larger share,
//     the client the smaller — so the split is captured per facility rather
//     than assumed, and may be changed while the facility runs.
//
// The arithmetic, on the flat basis a facility is ordinarily written on:
//
//	financed principal      = facility principal − any advance paid at the
//	                          outset, which is never scheduled
//	total profit            = financed principal × annual profit rate × years
//	repayment               = (financed principal + total profit) ÷ number of
//	                          repayments — the same amount every time
//	principal per repayment = financed principal ÷ number of repayments
//	profit per repayment    = repayment − principal, so the term's profit
//	                          divides evenly between its repayments
//	custody fee             = profit × custody fee %, off the top
//	client share            = (profit − custody fee) × the client's share of
//	                          net profit, the manager taking the remainder
//
// The last repayment takes whatever rounding is left on both the principal
// and the cost price, so the schedule returns exactly the principal financed
// and exactly the profit the term earns.
//
// A facility written on a reducing balance instead captures that against
// itself (see ProfitBasisReducingBalance), and its profit each period is
// worked out on what is still owing when the repayment falls — the same
// money over a whole term, apportioned differently between periods.
//
// Two further things a facility does that a deposit does not:
//
//   - Semi-monthly repayments fall on two days of the month — the 12th and
//     the 24th unless the facility names its own — which is a grid no whole
//     number of months can step; see semiMonthlyDue.
//   - The split may be renegotiated while the facility runs, so each change
//     is recorded against the month it takes effect from and every repayment
//     is divided on the split in force when it falls. Nothing already
//     collected is ever restated; see PrivateFinancingShareChange.

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"

	"gorm.io/gorm"
)

// privateCreditAssetClass is the name the class goes by. Orders raised
// before it was renamed carry "Private Financing" instead, which
// isPrivateFinancingClass still recognises — see the note there.
const privateCreditAssetClass = "Private Credit"

// DefaultPrivateFinancingClientSharePct is what a facility divides its
// profit on where it states no split of its own: the client keeps this, the
// manager the rest. The reverse weighting of a deposit, which is why it has
// its own default rather than sharing DefaultClientSharePct.
const DefaultPrivateFinancingClientSharePct = 30.0

// DefaultPrivateCreditCustodyFeePct is the custodian's cut of a facility's
// profit. Charged on the profit each repayment earns rather than on the
// principal a twelfth at a time the way a deposit's is, so it is a straight
// share of profit and not a rate per annum.
const DefaultPrivateCreditCustodyFeePct = 1.0

// maxFacilityRepayments caps how long a schedule will expand, the same guard
// maxScheduleMonths puts on a deposit's term.
const maxFacilityRepayments = 600

// The detail keys a facility is captured with. The split reuses the deposit's
// own key, so one override reads the same way whichever class carries it.
const (
	detailRepayments         = "repayments"
	detailRepaymentFrequency = "repayment_frequency"
	detailFirstRepayment     = "first_repayment_date"
	detailProfitBasis        = "profit_basis"
	detailAdvance            = "advance"
	detailFacilityYears      = "facility_years"
	detailSemiMonthlyDays    = "semi_monthly_days"
	detailShareChanges       = "client_share_changes"
)

// How a facility apportions its profit between its repayments.
//
//   - Flat: the term's whole profit is struck once, on the principal
//     financed, and divided evenly between the repayments. Every repayment
//     is the same amount and carries the same profit. This is how a facility
//     is quoted and how the reporting workbook schedules one, so it is the
//     default.
//   - Reducing balance: profit is worked out each period on what is still
//     owing, so a repayment early in the term carries more profit than one
//     late in it. The same money over a whole term, apportioned differently
//     between periods.
//
// Which one a facility is written on is a commercial term, not a house
// convention, so it is captured against the facility — see
// detailProfitBasis.
const (
	ProfitBasisFlat            = "flat"
	ProfitBasisReducingBalance = "reducing_balance"
)

// DefaultPrivateCreditProfitBasis is how a facility apportions its profit
// where it states nothing: flat, as a facility is quoted.
const DefaultPrivateCreditProfitBasis = ProfitBasisFlat

// defaultSemiMonthlyDays are the two days of the month a semi-monthly
// facility repays on where it names no days of its own: the 12th and the
// 24th, which is how the facilities on the book are written.
//
// A facility repaying on the 15th and the month's last day captures
// "15,31" instead — a day past the end of a short month clamps to its last,
// so 31 is how month-end is said here.
var defaultSemiMonthlyDays = [2]int{12, 24}

// addMonthsClamped advances a date by whole months, holding its day of the
// month rather than letting it spill into the next one: a repayment falling
// on the 31st moves to the 30th in a thirty-day month, and to the 28th or
// 29th in February — not forward to the 1st of the month after.
//
// Go's own AddDate normalises that overflow forward instead, which would
// walk a month-end schedule off its own dates one period at a time, and
// month-end is how most facilities are written.
func addMonthsClamped(from time.Time, months int) time.Time {
	year, month, day := from.Date()
	// Day 1 of the target month, so the month arithmetic cannot overflow on
	// the day before the clamp is applied. A month index past December
	// rolls the year over, which is what we want.
	target := time.Date(year, month+time.Month(months), 1, 0, 0, 0, 0, from.Location())
	if last := target.AddDate(0, 1, -1).Day(); day > last {
		day = last
	}
	return time.Date(target.Year(), target.Month(), day, 0, 0, 0, 0, from.Location())
}

// repaymentCadence is how often a facility repays: how many periods a year
// it has, which is what a period's profit is worked out from, and how its
// dates step.
//
// Months is the ordinary case. Semi-monthly cannot be expressed in whole
// months, so it steps on its own grid instead — see semiMonthlyDue.
type repaymentCadence struct {
	PeriodsPerYear int
	Months         int
	SemiMonthly    bool
	// The two days of the month a semi-monthly facility repays on, in
	// ascending order. Ignored by every other cadence.
	Days [2]int
}

// on is the same cadence repaying on the given two days of the month.
func (cadence repaymentCadence) on(days [2]int) repaymentCadence {
	cadence.Days = days
	return cadence
}

// cadenceFor reads a captured frequency. An unrecognised or missing one is
// monthly, the commonest case and the one the capture form offers first.
func cadenceFor(frequency string) repaymentCadence {
	switch strings.ToLower(strings.TrimSpace(frequency)) {
	case "semi-monthly", "semi monthly", "semimonthly", "twice monthly", "fortnightly":
		return repaymentCadence{PeriodsPerYear: 24, Months: 0, SemiMonthly: true,
			Days: defaultSemiMonthlyDays}
	case "quarterly":
		return repaymentCadence{PeriodsPerYear: 4, Months: 3}
	case "semi-annual", "semi annual", "semiannual":
		return repaymentCadence{PeriodsPerYear: 2, Months: 6}
	case "annual", "yearly":
		return repaymentCadence{PeriodsPerYear: 1, Months: 12}
	default:
		return repaymentCadence{PeriodsPerYear: 12, Months: 1}
	}
}

// dueAt is the day the repayment at the given index falls, counting from the
// first.
func (cadence repaymentCadence) dueAt(firstDue time.Time, index int) time.Time {
	if cadence.SemiMonthly {
		return semiMonthlyDue(firstDue, index, cadence.Days)
	}
	step := cadence.Months
	if step <= 0 {
		step = 1
	}
	return addMonthsClamped(firstDue, step*index)
}

// semiMonthlyDue walks the semi-monthly grid: the facility's two days of the
// month, alternating — the 12th and the 24th by default. Two instalments a
// month cannot be stepped in whole months, and stepping a fixed fifteen days
// instead would drift off the calendar — twenty-four fifteen-day steps fall
// five days short of a year — so the grid is anchored to the month rather
// than to a day count.
//
// A day past the end of a short month clamps to that month's last, so a
// facility repaying on the 15th and the 31st falls on the 15th and the
// month's own end, February included.
//
// A facility whose first repayment was captured between the two rails starts
// on the later one: a date on or before the first day starts on that day,
// anything after it starts on the second. The captured date is therefore a
// starting point rather than an exact first instalment, which is what
// "semi-monthly" means — the capture form says so.
func semiMonthlyDue(firstDue time.Time, index int, days [2]int) time.Time {
	first, second := semiMonthlyRails(days)

	// Which rail the facility starts on: 0 is the earlier day, 1 the later.
	startRail := 0
	if firstDue.Day() > first {
		startRail = 1
	}

	rail := startRail + index
	monthOffset, half := rail/2, rail%2

	anchor := time.Date(firstDue.Year(), firstDue.Month()+time.Month(monthOffset), 1,
		0, 0, 0, 0, firstDue.Location())

	day := first
	if half == 1 {
		day = second
	}
	if last := anchor.AddDate(0, 1, -1).Day(); day > last {
		day = last
	}
	return time.Date(anchor.Year(), anchor.Month(), day, 0, 0, 0, 0, anchor.Location())
}

// semiMonthlyRails puts a captured pair of days in ascending order, falling
// back to the house pair where either is not a day of a month.
func semiMonthlyRails(days [2]int) (int, int) {
	first, second := days[0], days[1]
	if first < 1 || first > 31 || second < 1 || second > 31 || first == second {
		first, second = defaultSemiMonthlyDays[0], defaultSemiMonthlyDays[1]
	}
	if first > second {
		first, second = second, first
	}
	return first, second
}

// parseSemiMonthlyDays reads a captured pair of repayment days — "12,24",
// "12 & 24", "15/31" — and returns whether it said anything usable.
func parseSemiMonthlyDays(raw string) ([2]int, bool) {
	fields := strings.FieldsFunc(raw, func(r rune) bool {
		return r < '0' || r > '9'
	})
	if len(fields) != 2 {
		return defaultSemiMonthlyDays, false
	}
	var days [2]int
	for i, field := range fields {
		value, err := strconv.Atoi(field)
		if err != nil || value < 1 || value > 31 {
			return defaultSemiMonthlyDays, false
		}
		days[i] = value
	}
	if days[0] == days[1] {
		return defaultSemiMonthlyDays, false
	}
	first, second := semiMonthlyRails(days)
	return [2]int{first, second}, true
}

/* ---- Terms ---- */

// PrivateFinancingTerms are the terms one facility's schedule was worked out
// under, and travel with it so a screen never has to assume the split.
type PrivateFinancingTerms struct {
	// Charged on the profit each repayment earns, and taken off before the
	// client and the firm divide what is left — not a rate per annum on the
	// principal the way a deposit's custody fee is.
	CustodyFeePct  float64 `json:"custody_fee_pct"`
	ClientSharePct float64 `json:"client_share_pct"`
	// What the manager takes — stated rather than left to be inferred, since
	// it is the larger share on a facility and a reader should not have to
	// subtract to find it.
	FirmSharePct float64 `json:"firm_share_pct"`
	Repayments   int     `json:"repayments"`
	Frequency    string  `json:"repayment_frequency"`
	// How many repayments fall in a year, which is what each period's profit
	// is worked out from: 24 semi-monthly, 12 monthly, 4 quarterly, and so on.
	PeriodsPerYear int `json:"periods_per_year"`
	// How the term's profit is apportioned between its repayments — flat or
	// reducing balance. See ProfitBasisFlat.
	ProfitBasis string `json:"profit_basis"`
	// How long the facility runs, in years. Captured where the facility was
	// quoted in years — which is how one is quoted — and otherwise worked
	// out from the repayments and the cadence. The whole term's profit is
	// struck on it under a flat basis.
	Years float64 `json:"years"`
	// Paid over at the outset, so it is never financed and never scheduled:
	// the schedule amortises the principal less this.
	Advance float64 `json:"advance"`
	// The two days of the month a semi-monthly facility repays on. Empty for
	// every other cadence, which steps in whole months.
	SemiMonthlyDays []int `json:"semi_monthly_days,omitempty"`
	// How the split has been renegotiated over the facility's life, oldest
	// first. Each applies from the start of the month it names, to every
	// repayment falling in that month or later — see shareAt.
	ShareChanges []PrivateFinancingShareChange `json:"share_changes,omitempty"`
	// True where the facility carries terms of its own rather than the firm's
	// defaults, so the screen can say so.
	Overridden bool `json:"overridden"`
}

// PrivateFinancingShareChange is one renegotiation of how a facility's
// profit divides, and the month it takes effect from.
//
// A change bites from the start of a month rather than from a day inside
// one: both of a semi-monthly month's repayments move together, and no
// repayment is ever divided on two different splits.
type PrivateFinancingShareChange struct {
	// The month the change applies from, as YYYY-MM.
	EffectiveFrom  string  `json:"effective_from"`
	ClientSharePct float64 `json:"client_share_pct"`
	FirmSharePct   float64 `json:"firm_share_pct"`
}

// shareAt is the client's share of net profit in force on the given due
// date: the facility's base split, moved on by every change effective that
// month or earlier.
//
// Nothing is restated. A repayment that fell in a month before a change
// keeps the split it was always on, which is what makes a renegotiation
// safe to record against a facility already part-collected.
func (terms PrivateFinancingTerms) shareAt(due time.Time) float64 {
	share := terms.ClientSharePct
	month := due.Format("2006-01")
	for _, change := range terms.ShareChanges {
		if change.EffectiveFrom <= month {
			share = change.ClientSharePct
		}
	}
	return share
}

// parseShareChanges reads the renegotiations captured against a facility —
// "2026-08=80;2027-01=60", oldest first once sorted. A clause that does not
// name a month and a percentage between 0 and 100 is dropped rather than
// guessed at: it would otherwise pay a client a figure nobody agreed.
func parseShareChanges(raw string) []PrivateFinancingShareChange {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}

	changes := make([]PrivateFinancingShareChange, 0, 4)
	for _, clause := range strings.FieldsFunc(raw, func(r rune) bool { return r == ';' || r == ',' }) {
		month, share, ok := strings.Cut(clause, "=")
		if !ok {
			continue
		}
		month = strings.TrimSpace(month)
		if _, err := time.Parse("2006-01", month); err != nil {
			continue
		}
		value, err := strconv.ParseFloat(strings.TrimSuffix(strings.TrimSpace(share), "%"), 64)
		if err != nil || value < 0 || value > 100 {
			continue
		}
		changes = append(changes, PrivateFinancingShareChange{
			EffectiveFrom:  month,
			ClientSharePct: value,
			FirmSharePct:   round2(100 - value),
		})
	}
	// Oldest first, so shareAt can walk them and let the latest applicable
	// one stand. Two changes naming the same month collapse to the last
	// captured, which is the one the desk meant.
	sort.SliceStable(changes, func(i, j int) bool {
		return changes[i].EffectiveFrom < changes[j].EffectiveFrom
	})
	return changes
}

// encodeShareChanges renders changes back into the one string the facility
// stores them in.
func encodeShareChanges(changes []PrivateFinancingShareChange) string {
	clauses := make([]string, 0, len(changes))
	for _, change := range changes {
		clauses = append(clauses, fmt.Sprintf("%s=%s",
			change.EffectiveFrom, strconv.FormatFloat(change.ClientSharePct, 'f', -1, 64)))
	}
	return strings.Join(clauses, ";")
}

// privateFinancingTermsFor reads whatever the facility states for itself over
// the firm's defaults. A percentage outside 0–100 is refused rather than
// applied: it would otherwise pay a client more than the facility earned, or
// less than nothing.
// configuredClientSharePct is the asset class's own approved default, as of
// the month this facility started, where one has ever been approved for
// Private Credit — resolved by the caller, which has the database this
// calculation itself is kept clear of. Pass nil where none applies, and the
// firm's hardcoded default stands.
func privateFinancingTermsFor(details models.OrderDetails, configuredClientSharePct *float64) PrivateFinancingTerms {
	terms := PrivateFinancingTerms{
		CustodyFeePct:  DefaultPrivateCreditCustodyFeePct,
		ClientSharePct: DefaultPrivateFinancingClientSharePct,
		Frequency:      "Monthly",
		ProfitBasis:    DefaultPrivateCreditProfitBasis,
	}
	if configuredClientSharePct != nil {
		terms.ClientSharePct = *configuredClientSharePct
	}

	override := func(key string, target *float64) {
		raw := strings.TrimSpace(details[key])
		if raw == "" {
			return
		}
		value, err := strconv.ParseFloat(strings.TrimSuffix(raw, "%"), 64)
		if err != nil || value < 0 || value > 100 {
			return
		}
		*target = value
		terms.Overridden = true
	}
	override(detailCustodyFeePct, &terms.CustodyFeePct)
	override(detailClientSharePct, &terms.ClientSharePct)

	if raw := strings.TrimSpace(details[detailRepaymentFrequency]); raw != "" {
		terms.Frequency = raw
	}
	if raw := strings.TrimSpace(details[detailRepayments]); raw != "" {
		if value, err := strconv.Atoi(raw); err == nil && value > 0 {
			terms.Repayments = value
		}
	}
	if raw := strings.TrimSpace(details[detailFacilityYears]); raw != "" {
		if value, err := strconv.ParseFloat(raw, 64); err == nil && value > 0 {
			terms.Years = value
			terms.Overridden = true
		}
	}
	if raw := strings.TrimSpace(details[detailAdvance]); raw != "" {
		if value, err := strconv.ParseFloat(raw, 64); err == nil && value > 0 {
			terms.Advance = round2(value)
			terms.Overridden = true
		}
	}
	if strings.EqualFold(strings.TrimSpace(details[detailProfitBasis]), ProfitBasisReducingBalance) ||
		strings.Contains(strings.ToLower(details[detailProfitBasis]), "reducing") {
		terms.ProfitBasis = ProfitBasisReducingBalance
		terms.Overridden = true
	}
	terms.ShareChanges = parseShareChanges(details[detailShareChanges])

	cadence := cadenceFor(terms.Frequency)
	if days, ok := parseSemiMonthlyDays(details[detailSemiMonthlyDays]); ok {
		cadence = cadence.on(days)
		terms.Overridden = true
	}
	if cadence.SemiMonthly {
		terms.SemiMonthlyDays = []int{cadence.Days[0], cadence.Days[1]}
	}
	terms.PeriodsPerYear = cadence.PeriodsPerYear

	// The term and the repayment count each imply the other, so whichever
	// was captured fills the other in. A facility quoted in years — which is
	// how one is quoted — need not also have its repayments counted out by
	// hand; one captured repayment by repayment still states its own term.
	switch {
	case terms.Repayments <= 0 && terms.Years > 0:
		terms.Repayments = int(math.Round(terms.Years * float64(terms.PeriodsPerYear)))
	case terms.Years <= 0 && terms.Repayments > 0:
		terms.Years = float64(terms.Repayments) / float64(terms.PeriodsPerYear)
	}

	terms.FirmSharePct = round2(100 - terms.ClientSharePct)
	return terms
}

// cadenceForTerms is the cadence a facility actually repays on, its own
// semi-monthly days included.
func cadenceForTerms(terms PrivateFinancingTerms) repaymentCadence {
	cadence := cadenceFor(terms.Frequency)
	if len(terms.SemiMonthlyDays) == 2 {
		cadence = cadence.on([2]int{terms.SemiMonthlyDays[0], terms.SemiMonthlyDays[1]})
	}
	return cadence
}

/* ---- The schedule ---- */

// PrivateFinancingRepayment is one scheduled repayment of a facility.
type PrivateFinancingRepayment struct {
	Number  int    `json:"number"`
	DueDate string `json:"due_date"`
	// The period the repayment covers, in the same shape a deposit's month
	// carries, so both accrue through the same path.
	Period string `json:"period"`
	Label  string `json:"label"`
	// What is owing before this repayment, which is what its profit is
	// worked out on, and what is left after it.
	OpeningBalance float64 `json:"opening_balance"`
	Principal      float64 `json:"principal"`
	// What the facility earned over the period, before anything comes off it.
	Profit float64 `json:"profit"`
	// The custodian's cut of that profit, taken off before the client and the
	// firm divide what is left.
	CustodyFee float64 `json:"custody_fee"`
	// Profit less the custody fee — what there actually is to share.
	NetProfit float64 `json:"net_profit"`
	// Principal and gross profit together: what the borrower pays over.
	Total float64 `json:"total"`
	// What is still owing on the principal once this repayment is in.
	ClosingBalance float64 `json:"closing_balance"`
	// What is left of the whole cost price — principal and profit together —
	// once this repayment is in. The borrower's own view of the facility,
	// where the closing balance above is the lender's.
	EndingBalance float64 `json:"ending_balance"`
	ClientShare   float64 `json:"client_share"`
	FirmShare     float64 `json:"firm_share"`
	// The split this repayment was divided on, which may differ from the
	// facility's current one where the split has since been renegotiated.
	ClientSharePct float64 `json:"client_share_pct"`
	FirmSharePct   float64 `json:"firm_share_pct"`
	// Which year of the facility's term the repayment falls in, counting
	// from one — what the schedule groups on.
	FacilityYear int `json:"facility_year"`
	// True once the repayment's due date has passed — what is owed, as
	// against what is still to come.
	Due bool `json:"due"`
	// True once this repayment has actually been collected.
	Collected bool `json:"collected"`
	// True once this repayment's profit has been accrued — raised as income —
	// whether or not the cash has been collected. A collected repayment is
	// always accrued.
	Accrued bool `json:"accrued"`
}

// PrivateFinancingSchedule is one facility's whole term.
type PrivateFinancingSchedule struct {
	OrderID       string  `json:"order_id"`
	OrderNumber   string  `json:"order_number"`
	InstrumentID  string  `json:"instrument_id"`
	Counterparty  string  `json:"counterparty"`
	Structure     string  `json:"structure"`
	PortfolioID   string  `json:"portfolio_id"`
	PortfolioName string  `json:"portfolio_name"`
	ClientID      string  `json:"client_id"`
	ClientName    string  `json:"client_name"`
	Currency      string  `json:"currency"`
	Principal     float64 `json:"principal"`
	ProfitRate    float64 `json:"profit_rate"`
	DisbursedOn   string  `json:"disbursed_on"`
	FinalDue      string  `json:"final_due"`
	Status        string  `json:"status"`
	AsOf          string  `json:"as_of"`

	// Settled at the outset, so never financed and never scheduled.
	Advance float64 `json:"advance"`
	// The principal less the advance: what the schedule below amortises.
	FinancedPrincipal float64 `json:"financed_principal"`
	// The financed principal and the whole term's profit together — what the
	// facility costs the borrower over its life.
	CostPrice float64 `json:"cost_price"`
	// What each repayment comes to, principal and profit together. Every
	// repayment but the last on a flat facility; indicative on a
	// reducing-balance one, where each repayment differs.
	PaymentPerRepayment float64 `json:"payment_per_repayment"`

	Terms      PrivateFinancingTerms       `json:"terms"`
	Repayments []PrivateFinancingRepayment `json:"repayments"`
	// The same repayments rolled up two ways, so a screen can show the term
	// by calendar month or by facility year without re-deriving either: a
	// semi-monthly facility's two repayments in a month are one line in
	// Months, and a year of them is one line in Years.
	Months []PrivateFinancingPeriod `json:"months"`
	Years  []PrivateFinancingPeriod `json:"years"`

	// The whole term, and the part of it already collected.
	TotalPrincipal float64 `json:"total_principal"`
	TotalProfit    float64 `json:"total_profit"`
	TotalCustody   float64 `json:"total_custody_fee"`
	TotalNetProfit float64 `json:"total_net_profit"`
	TotalClient    float64 `json:"total_client_share"`
	TotalFirm      float64 `json:"total_firm_share"`

	PrincipalRepaidToDate float64 `json:"principal_repaid_to_date"`
	ProfitReceivedToDate  float64 `json:"profit_received_to_date"`
	// How far the profit has been accrued; at or ahead of ProfitReceivedToDate.
	ProfitAccruedToDate float64 `json:"profit_accrued_to_date"`

	// What the facility has earned so far this calendar year, and what the
	// whole year will earn — the reading a desk wants part way through a
	// multi-year term, where the term's own total says nothing about how the
	// year is going.
	//
	// Year to date means every repayment falling in this calendar year that
	// has already fallen due; scheduled means the year's repayments whether
	// or not they have. Earned, not collected: a repayment that has fallen
	// due counts here even where nobody has yet pressed collect, which is
	// what distinguishes these from ProfitReceivedToDate above.
	YearToDateYear     int     `json:"year_to_date_year"`
	ProfitYearToDate   float64 `json:"profit_year_to_date"`
	ClientYearToDate   float64 `json:"client_share_year_to_date"`
	FirmYearToDate     float64 `json:"firm_share_year_to_date"`
	CustodyYearToDate  float64 `json:"custody_fee_year_to_date"`
	ProfitThisYear     float64 `json:"profit_scheduled_this_year"`
	RepaymentsToDate   int     `json:"repayments_due_year_to_date"`
	RepaymentsThisYear int     `json:"repayments_scheduled_this_year"`
	// What is still owing on the facility — the figure the receivable in the
	// ledger should agree with.
	Outstanding float64 `json:"outstanding"`
}

// PrivateFinancingPeriod is a run of consecutive repayments taken together —
// a calendar month, or a year of the facility's term — so a semi-monthly
// facility can be read a line a month rather than two.
//
// The balances are the run's last repayment's, which is what is owing once
// the whole run is in; everything else is the run's total.
type PrivateFinancingPeriod struct {
	Number int `json:"number"`
	// "Aug 2026" for a month, "Year 2" for a year.
	Label string `json:"label"`
	// YYYY-MM for a month; empty for a year.
	Period string `json:"period,omitempty"`
	// Which year of the term a month falls in; the year itself for a year.
	FacilityYear int `json:"facility_year"`
	// The repayment numbers the run covers, and when they fall.
	FirstNumber int      `json:"first_number"`
	LastNumber  int      `json:"last_number"`
	DueDates    []string `json:"due_dates"`

	OpeningBalance float64 `json:"opening_balance"`
	Principal      float64 `json:"principal"`
	Profit         float64 `json:"profit"`
	CustodyFee     float64 `json:"custody_fee"`
	NetProfit      float64 `json:"net_profit"`
	Total          float64 `json:"total"`
	ClosingBalance float64 `json:"closing_balance"`
	EndingBalance  float64 `json:"ending_balance"`
	ClientShare    float64 `json:"client_share"`
	FirmShare      float64 `json:"firm_share"`
	// Every distinct split the run was divided on — one figure ordinarily,
	// two where the split was renegotiated part way through a year.
	ClientSharePcts []float64 `json:"client_share_pcts"`

	// True once every repayment in the run has fallen due, and once every
	// one of them has been collected.
	Due       bool `json:"due"`
	Collected bool `json:"collected"`
}

// groupRepayments rolls repayments up into runs, keyed however the caller
// says — by calendar month, or by year of the term.
func groupRepayments(repayments []PrivateFinancingRepayment,
	key func(PrivateFinancingRepayment) string,
	label func(PrivateFinancingRepayment) string) []PrivateFinancingPeriod {

	periods := make([]PrivateFinancingPeriod, 0, len(repayments))
	index := make(map[string]int, len(repayments))

	for _, repayment := range repayments {
		at, seen := index[key(repayment)]
		if !seen {
			index[key(repayment)] = len(periods)
			at = len(periods)
			periods = append(periods, PrivateFinancingPeriod{
				Number:         len(periods) + 1,
				Label:          label(repayment),
				FacilityYear:   repayment.FacilityYear,
				FirstNumber:    repayment.Number,
				OpeningBalance: repayment.OpeningBalance,
				DueDates:       make([]string, 0, 2),
				Due:            true,
				Collected:      true,
			})
		}

		period := &periods[at]
		period.LastNumber = repayment.Number
		period.DueDates = append(period.DueDates, repayment.DueDate)
		period.Principal = round2(period.Principal + repayment.Principal)
		period.Profit = round2(period.Profit + repayment.Profit)
		period.CustodyFee = round2(period.CustodyFee + repayment.CustodyFee)
		period.NetProfit = round2(period.NetProfit + repayment.NetProfit)
		period.Total = round2(period.Total + repayment.Total)
		period.ClientShare = round2(period.ClientShare + repayment.ClientShare)
		period.FirmShare = round2(period.FirmShare + repayment.FirmShare)
		period.ClosingBalance = repayment.ClosingBalance
		period.EndingBalance = repayment.EndingBalance
		period.Due = period.Due && repayment.Due
		period.Collected = period.Collected && repayment.Collected

		if !containsFloat(period.ClientSharePcts, repayment.ClientSharePct) {
			period.ClientSharePcts = append(period.ClientSharePcts, repayment.ClientSharePct)
		}
	}
	return periods
}

func containsFloat(values []float64, want float64) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

// buildFacilityRepayments expands one facility's term. Kept free of the
// database so the arithmetic can be checked on its own.
//
// The principal passed in is the facility's whole principal; the advance,
// where the facility carries one, was settled at the outset and is never
// scheduled, so what amortises here is the principal less it.
//
// The last repayment absorbs the rounding, on the principal and on the cost
// price both: every earlier one is rounded to the cent, and the final one is
// whatever is left, so the repayments return exactly the principal financed
// and exactly the profit the term earns rather than a cent or two away from
// either.
func buildFacilityRepayments(principal, ratePct float64, firstDue time.Time, asOf time.Time,
	terms PrivateFinancingTerms) []PrivateFinancingRepayment {

	count := terms.Repayments
	financed := round2(principal - terms.Advance)
	if count <= 0 || count > maxFacilityRepayments || financed <= 0 {
		return []PrivateFinancingRepayment{}
	}
	cadence := cadenceForTerms(terms)
	perYear := cadence.PeriodsPerYear
	if perYear <= 0 {
		perYear = 12
	}

	// A flat facility strikes the whole term's profit once, on the years it
	// runs for, and divides it evenly; a reducing-balance one works each
	// period's out on what is still owing when it falls.
	flat := terms.ProfitBasis != ProfitBasisReducingBalance
	years := terms.Years
	if years <= 0 {
		years = float64(count) / float64(perYear)
	}
	totalProfit := round2(financed * ratePct / 100 * years)
	costPrice := round2(financed + totalProfit)
	payment := round2(costPrice / float64(count))
	principalPer := round2(financed / float64(count))
	periodRate := (ratePct / 100) / float64(perYear)

	repayments := make([]PrivateFinancingRepayment, 0, count)
	owing, remaining := financed, costPrice
	for i := 0; i < count; i++ {
		due := cadence.dueAt(firstDue, i)
		last := i == count-1

		var amount, profit, total float64
		if flat {
			amount, total = principalPer, payment
			if last {
				// Whatever is left of each, so both close at exactly zero.
				amount, total = round2(owing), round2(remaining)
			}
			profit = round2(total - amount)
		} else {
			amount = principalPer
			if last {
				amount = round2(owing)
			}
			profit = round2(owing * periodRate)
			total = round2(amount + profit)
		}

		// The custodian's cut of the profit first, and only what is left is
		// the client's and the firm's to divide — on the split in force the
		// month this repayment falls, not necessarily the current one.
		custodyFee := round2(profit * terms.CustodyFeePct / 100)
		net := round2(profit - custodyFee)
		clientPct := terms.shareAt(due)
		clientShare := round2(net * clientPct / 100)
		closing := round2(owing - amount)
		ending := round2(remaining - total)

		repayments = append(repayments, PrivateFinancingRepayment{
			Number:         i + 1,
			DueDate:        due.Format(dateLayout),
			Period:         due.Format("2006-01"),
			Label:          fmt.Sprintf("%s %d", monthNames[int(due.Month())-1], due.Year()),
			OpeningBalance: round2(owing),
			Principal:      amount,
			Profit:         profit,
			CustodyFee:     custodyFee,
			NetProfit:      net,
			Total:          total,
			ClosingBalance: closing,
			EndingBalance:  ending,
			ClientShare:    clientShare,
			FirmShare:      round2(net - clientShare),
			ClientSharePct: clientPct,
			FirmSharePct:   round2(100 - clientPct),
			FacilityYear:   i/perYear + 1,
			Due:            !due.After(asOf),
		})
		owing, remaining = closing, ending
	}
	return repayments
}

// figuresFor renders one repayment's profit in the shape the shared accrual
// posts from. A facility withholds no tax, so the whole gross profit is
// receivable and the withholding legs carry nothing — accrualLegsFor drops
// those rather than posting them as nothing. The custody fee does carry, and
// is settled out of custody separately from the profit itself.
func (repayment PrivateFinancingRepayment) figuresFor() ProfitScheduleFigures {
	return ProfitScheduleFigures{
		GrossProfit: repayment.Profit,
		// Nothing is deducted at source on a facility, so all of it is paid
		// over; the custody fee below is a claim against it, not a deduction
		// from it.
		AmountReceivable: repayment.Profit,
		CustodyFee:       repayment.CustodyFee,
		TotalExpenses:    repayment.CustodyFee,
		NetDistributable: repayment.NetProfit,
		ClientShare:      repayment.ClientShare,
		FirmShare:        repayment.FirmShare,
	}
}

// asScheduleMonth renders one repayment as the period shape accrueScheduledProfit
// walks, so a facility accrues down exactly the same path a deposit does.
func (repayment PrivateFinancingRepayment) asScheduleMonth() ProfitScheduleMonth {
	return ProfitScheduleMonth{
		Period:                repayment.Period,
		Label:                 repayment.Label,
		Start:                 repayment.DueDate,
		End:                   repayment.DueDate,
		ProfitScheduleFigures: repayment.figuresFor(),
		Elapsed:               repayment.Due,
	}
}

/* ---- Loading one facility's schedule ---- */

// requireFacility loads an order and insists it is a financing facility, so
// every entry point below refuses a deposit or a sukuk the same way.
func requireFacility(orderID string) (*models.Order, error) {
	order, err := getOrder(orderID)
	if err != nil {
		return nil, err
	}
	if !isPrivateFinancingClass(order.AssetClass) {
		return nil, BadRequest("Only a private financing facility has a repayment schedule")
	}
	return order, nil
}

// CorrectPrivateFinancingRate fixes the profit rate a financing facility
// was raised at in the first place — not a renegotiation from some
// repayment onward, but the figure being wrong from day one. Shares
// CorrectFixedDepositRate's own correct-then-accrue mechanics; see
// correctPlacementRateAndAccrue.
func CorrectPrivateFinancingRate(actor *models.User, orderID string, newRatePct float64, reason string) (*models.Order, error) {
	order, err := requireFacility(orderID)
	if err != nil {
		return nil, err
	}
	return correctPlacementRateAndAccrue(actor, order, newRatePct, reason, "Corrected private financing rate (data-entry fix)")
}

// facilityFirstDue is the day the first repayment falls, as captured, or one
// period after the money went out where the facility states none.
func facilityFirstDue(order models.Order, terms PrivateFinancingTerms) (time.Time, error) {
	if raw := strings.TrimSpace(order.Details[detailFirstRepayment]); raw != "" {
		parsed, err := time.Parse(dateLayout, normaliseDate(raw))
		if err == nil {
			return parsed, nil
		}
	}
	if order.PlacementDate == nil || strings.TrimSpace(*order.PlacementDate) == "" {
		return time.Time{}, BadRequest(
			"This facility carries neither a first repayment date nor a disbursement date, so its schedule has nothing to run from")
	}
	disbursed, err := time.Parse(dateLayout, normaliseDate(*order.PlacementDate))
	if err != nil {
		return time.Time{}, BadRequest("This facility's disbursement date is not a date a schedule can run from")
	}
	// One period on from the disbursement, whatever a period is here. For a
	// semi-monthly facility that is the next rail of its own grid rather
	// than a whole month: money out on the 1st repays on the 12th, not on
	// the 24th. The grid's own snap already moves a date forward onto a
	// rail, so a whole period is only stepped where that snap lands on the
	// disbursement day itself — nothing repays the day it is advanced.
	cadence := cadenceForTerms(terms)
	if cadence.SemiMonthly {
		if snapped := cadence.dueAt(disbursed, 0); snapped.After(disbursed) {
			return snapped, nil
		}
	}
	return cadence.dueAt(disbursed, 1), nil
}

// PrivateFinancingScheduleFor is one facility's repayment schedule, with what
// has already been collected marked against it.
func PrivateFinancingScheduleFor(orderID, asOf string) (*PrivateFinancingSchedule, error) {
	order, err := requireFacility(orderID)
	if err != nil {
		return nil, err
	}
	at, err := resolveAsOf(asOf)
	if err != nil {
		return nil, err
	}

	configured := configuredClientSharePctFor(order.AssetClass, order.PlacementDate)
	terms := privateFinancingTermsFor(order.Details, configured)
	if terms.Repayments <= 0 {
		return nil, BadRequest(
			"This facility carries no number of repayments, so there is no schedule to run. Capture it against the facility first.")
	}
	firstDue, err := facilityFirstDue(*order, terms)
	if err != nil {
		return nil, err
	}

	repayments := buildFacilityRepayments(order.Amount, order.PriceRate, firstDue, at, terms)
	markCollectedRepayments(repayments, order.PrincipalRepaidToDate)
	markAccruedRepayments(repayments, effectiveAccrued(order.ProfitAccruedToDate, order.ProfitReceivedToDate))

	portfolio, err := GetPortfolio(order.PortfolioID)
	if err != nil {
		return nil, err
	}

	schedule := &PrivateFinancingSchedule{
		OrderID:               order.ID,
		OrderNumber:           order.OrderNumber,
		InstrumentID:          order.InstrumentID,
		Counterparty:          order.Counterparty,
		Structure:             order.Details["structure"],
		PortfolioID:           order.PortfolioID,
		PortfolioName:         portfolio.Name,
		ClientID:              portfolio.ClientID,
		Currency:              order.Currency,
		Principal:             round2(order.Amount),
		Advance:               terms.Advance,
		FinancedPrincipal:     round2(order.Amount - terms.Advance),
		ProfitRate:            order.PriceRate,
		Status:                order.Status,
		AsOf:                  at.Format(dateLayout),
		Terms:                 terms,
		Repayments:            repayments,
		PrincipalRepaidToDate: round2(order.PrincipalRepaidToDate),
		ProfitReceivedToDate:  round2(order.ProfitReceivedToDate),
		ProfitAccruedToDate:   round2(effectiveAccrued(order.ProfitAccruedToDate, order.ProfitReceivedToDate)),
		Outstanding:           round2(order.Amount - terms.Advance - order.PrincipalRepaidToDate),
	}
	schedule.Months = groupRepayments(repayments,
		func(r PrivateFinancingRepayment) string { return r.Period },
		func(r PrivateFinancingRepayment) string { return r.Label })
	schedule.Years = groupRepayments(repayments,
		func(r PrivateFinancingRepayment) string { return strconv.Itoa(r.FacilityYear) },
		func(r PrivateFinancingRepayment) string { return fmt.Sprintf("Year %d", r.FacilityYear) })
	if order.PlacementDate != nil {
		schedule.DisbursedOn = normaliseDate(*order.PlacementDate)
	}
	if len(repayments) > 0 {
		schedule.FinalDue = repayments[len(repayments)-1].DueDate
	}
	if name, err := clientDisplayNameFor(portfolio.ClientID); err == nil {
		schedule.ClientName = name
	}

	for _, repayment := range repayments {
		schedule.TotalPrincipal = round2(schedule.TotalPrincipal + repayment.Principal)
		schedule.TotalProfit = round2(schedule.TotalProfit + repayment.Profit)
		schedule.TotalCustody = round2(schedule.TotalCustody + repayment.CustodyFee)
		schedule.TotalNetProfit = round2(schedule.TotalNetProfit + repayment.NetProfit)
		schedule.TotalClient = round2(schedule.TotalClient + repayment.ClientShare)
		schedule.TotalFirm = round2(schedule.TotalFirm + repayment.FirmShare)
	}
	schedule.CostPrice = round2(schedule.TotalPrincipal + schedule.TotalProfit)
	if len(repayments) > 0 {
		schedule.PaymentPerRepayment = repayments[0].Total
	}
	schedule.sumYearToDate(at.Year())
	return schedule, nil
}

// sumYearToDate fills in how the facility's current calendar year is going:
// what it has earned so far in the year, and what the whole year will earn.
//
// A facility runs for years, so the term's totals say nothing about the year
// a reader is actually in — and the facility year the schedule groups on is
// not a calendar year either, since it counts from whenever the money went
// out. This is the calendar year, which is the one a report is drawn up for.
func (schedule *PrivateFinancingSchedule) sumYearToDate(year int) {
	schedule.YearToDateYear = year
	prefix := strconv.Itoa(year)

	for _, repayment := range schedule.Repayments {
		if !strings.HasPrefix(repayment.DueDate, prefix) {
			continue
		}
		schedule.RepaymentsThisYear++
		schedule.ProfitThisYear = round2(schedule.ProfitThisYear + repayment.Profit)
		if !repayment.Due {
			continue
		}
		schedule.RepaymentsToDate++
		schedule.ProfitYearToDate = round2(schedule.ProfitYearToDate + repayment.Profit)
		schedule.CustodyYearToDate = round2(schedule.CustodyYearToDate + repayment.CustodyFee)
		schedule.ClientYearToDate = round2(schedule.ClientYearToDate + repayment.ClientShare)
		schedule.FirmYearToDate = round2(schedule.FirmYearToDate + repayment.FirmShare)
	}
}

// markCollectedRepayments flags each repayment already covered by what has
// been repaid, walking the same cumulative line the collection itself walks
// — so a screen reading Collected off each row and a repayment actually
// recorded can never name a different one as next.
func markCollectedRepayments(repayments []PrivateFinancingRepayment, repaidToDate float64) {
	cumulative := 0.0
	for i := range repayments {
		cumulative = round2(cumulative + repayments[i].Principal)
		repayments[i].Collected = cumulative <= repaidToDate+pushTolerance
	}
}

// markAccruedRepayments flags each repayment whose profit the accrual cursor
// already covers, on the same cumulative walk the accrual itself takes (amount
// receivable, which for a facility is the repayment's profit).
func markAccruedRepayments(repayments []PrivateFinancingRepayment, accruedToDate float64) {
	cumulative := 0.0
	for i := range repayments {
		cumulative = round2(cumulative + repayments[i].Profit)
		repayments[i].Accrued = accruedToDate > 0 && cumulative <= accruedToDate+pushTolerance
	}
}

// nextUncollectedRepayment is the one repayment now due whose principal has
// not yet been collected, in term order — one collection moves exactly this
// and no more, so a facility several periods behind catches up one
// repayment at a time.
func nextUncollectedRepayment(repayments []PrivateFinancingRepayment,
	repaidToDate float64) *PrivateFinancingRepayment {

	cumulative := 0.0
	for i := range repayments {
		if !repayments[i].Due {
			break
		}
		cumulative = round2(cumulative + repayments[i].Principal)
		if cumulative > repaidToDate+pushTolerance {
			return &repayments[i]
		}
	}
	return nil
}

// uncollectedRepayments is every repayment now due and not yet collected —
// the whole backlog, used when a facility is closing for good and nothing
// may be left stranded.
func uncollectedRepayments(repayments []PrivateFinancingRepayment,
	repaidToDate float64) []PrivateFinancingRepayment {

	cumulative := 0.0
	owed := make([]PrivateFinancingRepayment, 0, len(repayments))
	for i := range repayments {
		if !repayments[i].Due {
			break
		}
		cumulative = round2(cumulative + repayments[i].Principal)
		if cumulative > repaidToDate+pushTolerance {
			owed = append(owed, repayments[i])
		}
	}
	return owed
}

// remainingRepayments is every repayment not yet collected whether or not it
// has fallen due — what an early payoff settles, since a borrower clearing a
// facility ahead of time pays off the whole balance, not just the arrears.
func remainingRepayments(repayments []PrivateFinancingRepayment,
	repaidToDate float64) []PrivateFinancingRepayment {

	cumulative := 0.0
	owed := make([]PrivateFinancingRepayment, 0, len(repayments))
	for i := range repayments {
		cumulative = round2(cumulative + repayments[i].Principal)
		if cumulative > repaidToDate+pushTolerance {
			owed = append(owed, repayments[i])
		}
	}
	return owed
}

/* ---- Collecting a repayment ---- */

// PrivateFinancingRepaymentResult is what one collection came to.
type PrivateFinancingRepaymentResult struct {
	OrderID string `json:"order_id"`
	Period  string `json:"period"`
	// The day the money came in, which is what the postings are dated.
	CollectedOn string  `json:"collected_on"`
	Principal   float64 `json:"principal"`
	Profit      float64 `json:"profit"`
	Total       float64 `json:"total"`
	Currency    string  `json:"currency"`
	// What is still owing once this is in.
	Outstanding float64 `json:"outstanding"`
	Collected   bool    `json:"collected"`
	Message     string  `json:"message"`
}

// collectRepayments books a set of repayments against a facility: the profit
// is accrued and its cash collected the same way a deposit's is, and the
// principal is collected against the facility's own receivable, which is
// what actually runs the facility down.
//
// Run inside the caller's own transaction, so a collection is never left
// half done. Returns what was collected, in the facility's own currency.
func collectRepayments(tx *gorm.DB, actor *models.User, order models.Order, clientID string,
	repayments []PrivateFinancingRepayment, asOf time.Time, strict bool) (principal, profit float64, err error) {

	if len(repayments) == 0 {
		return 0, 0, nil
	}

	label := placementLabel(order)
	months := make([]ProfitScheduleMonth, 0, len(repayments))
	for _, repayment := range repayments {
		principal = round2(principal + repayment.Principal)
		profit = round2(profit + repayment.Profit)
		months = append(months, repayment.asScheduleMonth())
	}

	// The profit half: recognise it, carve the manager's share off it, then
	// collect the cash against the receivable that raised.
	if err := receiptAccrual(tx, actor.ID, order, clientID, months, asOf, strict); err != nil {
		return 0, 0, err
	}
	if profit > 0 {
		narration := fmt.Sprintf("Profit collected on %s", label)
		if len(repayments) == 1 {
			narration = fmt.Sprintf("Profit collected on %s for %s", label, repayments[0].Period)
		}
		if _, err := settleCustodyFeesForMonths(tx, actor, order, clientID, months); err != nil {
			return 0, 0, err
		}
		if err := recordProfitReceivedJournal(tx, actor.ID, order.PortfolioID, clientID, order.ID,
			asOf.Format(dateLayout), profit, order.Currency, narration); err != nil {
			return 0, 0, err
		}
	}

	// The principal half: money coming back, not income — it clears the
	// facility's receivable rather than touching the income statement.
	if principal > 0 {
		narration := fmt.Sprintf("Principal repaid on %s", label)
		if len(repayments) == 1 {
			narration = fmt.Sprintf("Principal repaid on %s for %s", label, repayments[0].Period)
		}
		if err := recordPrincipalRepaidJournal(tx, actor.ID, order, clientID,
			asOf.Format(dateLayout), principal, narration); err != nil {
			return 0, 0, err
		}
	}

	// Both halves land in custody, so both raise the portfolio's cash.
	total := round2(principal + profit)
	if total > 0 {
		if err := creditPortfolioCash(tx, actor, order.PortfolioID, total, order.Currency,
			fmt.Sprintf("repayment collected on %s", label)); err != nil {
			return 0, 0, err
		}
	}

	if err := tx.Model(&models.Order{}).Where("id = ?", order.ID).
		Updates(map[string]any{
			"principal_repaid_to_date": gorm.Expr("principal_repaid_to_date + ?", principal),
			"profit_received_to_date":  gorm.Expr("profit_received_to_date + ?", profit),
		}).Error; err != nil {
		return 0, 0, err
	}
	return principal, profit, nil
}

// RecordPrivateFinancingRepayment collects the next repayment now due on a
// facility — exactly one, however many have fallen due unpaid, so a facility
// in arrears catches up one collection per click the same way a deposit
// catches up one push at a time. Reserved to the same authority as
// disbursing the facility in the first place, since it moves real money.
//
// Collecting again before another repayment falls due is harmless: it finds
// nothing newly owed and collects nothing.
// collectedOn is the day the money actually came in, which the caller
// states: cash is banked on a date, and it is routinely recorded a day or
// two later. Blank is today, the ordinary case.
//
// The date does two things at once, deliberately. It dates the postings, so
// the ledger says when the money arrived rather than when somebody typed it
// in; and it is the as-of date the schedule is read at, so what counts as
// having fallen due is judged on that same day. Those cannot sensibly
// differ: collecting as at the 12th means collecting the repayment that was
// due by the 12th.
//
// A date in the future is refused. It would let a repayment be collected
// before it falls due, and post cash into a period that has not happened.
func RecordPrivateFinancingRepayment(actor *models.User, orderID, collectedOn string) (*PrivateFinancingRepaymentResult, error) {
	order, err := requireFacility(orderID)
	if err != nil {
		return nil, err
	}
	if order.Status != OrderApproved {
		return nil, Conflict("This facility is not open, so there is nothing to collect")
	}

	at, err := resolveAsOf(collectedOn)
	if err != nil {
		return nil, BadRequest("The collection date must be a date formatted YYYY-MM-DD")
	}
	if err := refuseFutureDate(at); err != nil {
		return nil, err
	}

	schedule, err := PrivateFinancingScheduleFor(order.ID, at.Format(dateLayout))
	if err != nil {
		return nil, err
	}

	next := nextUncollectedRepayment(schedule.Repayments, order.PrincipalRepaidToDate)
	if next == nil {
		return &PrivateFinancingRepaymentResult{
			OrderID: order.ID, Currency: order.Currency,
			Outstanding: schedule.Outstanding, Collected: false,
			Message: fmt.Sprintf(
				"No repayment had fallen due on this facility as at %s that has not already been collected.",
				at.Format(dateLayout)),
		}, nil
	}

	var principal, profit float64
	if err := DB.Transaction(func(tx *gorm.DB) error {
		var err error
		principal, profit, err = collectRepayments(tx, actor, *order, schedule.ClientID,
			[]PrivateFinancingRepayment{*next}, at, true)
		return err
	}); err != nil {
		return nil, err
	}

	outstanding := round2(schedule.Outstanding - principal)
	RecordAudit(actor, AuditModuleOrders, "Collected facility repayment", placementLabel(*order),
		fmt.Sprintf("%.2f %s principal and %.2f profit for %s, collected %s; %.2f still owing",
			principal, order.Currency, profit, next.Period, at.Format(dateLayout), outstanding))

	return &PrivateFinancingRepaymentResult{
		OrderID: order.ID, Period: next.Period, CollectedOn: at.Format(dateLayout),
		Principal: principal, Profit: profit, Total: round2(principal + profit),
		Currency: order.Currency, Outstanding: outstanding, Collected: true,
		Message: fmt.Sprintf("Repayment %d of %d collected, dated %s.",
			next.Number, len(schedule.Repayments), at.Format(dateLayout)),
	}, nil
}

/* ---- Closing a facility out ---- */

// How a facility may be closed. A payoff and a write-off are the same event
// to the order — it stops being open — and opposite events to the ledger,
// so which one it is must be stated rather than guessed.
const (
	FacilityPaidOff    = "paid_off"
	FacilityWrittenOff = "written_off"
)

// LiquidatePrivateFinancing closes a facility out before its term runs:
//
//   - Paid off: the borrower settles what is left, so every repayment not yet
//     collected is collected at once — principal and the profit earned to the
//     day it is settled — and the facility closes with nothing owing.
//   - Written off: the money will not be recovered, so what is still owing is
//     charged off against expenses and the receivable cleared. No profit is
//     recognised on a facility being written off: it was never earned.
//
// Irreversible either way: once closed, a facility is not reopened, only
// raised afresh.
func LiquidatePrivateFinancing(actor *models.User, orderID, outcome, effectiveDate string) (*models.Order, error) {
	order, err := requireFacility(orderID)
	if err != nil {
		return nil, err
	}
	if order.Status != OrderApproved {
		return nil, Conflict("This facility is not open, so there is nothing to close")
	}

	outcome = strings.ToLower(strings.TrimSpace(outcome))
	if outcome != FacilityPaidOff && outcome != FacilityWrittenOff {
		return nil, BadRequest(
			"Say how the facility closed: \"paid_off\" where the borrower settled it, \"written_off\" where the money will not be recovered")
	}

	asOf, err := resolveAsOf(effectiveDate)
	if err != nil {
		return nil, err
	}
	schedule, err := PrivateFinancingScheduleFor(order.ID, asOf.Format(dateLayout))
	if err != nil {
		return nil, err
	}

	// What the schedule still has owing, the advance already out of it.
	outstanding := schedule.Outstanding
	var collected, profit float64

	if err := DB.Transaction(func(tx *gorm.DB) error {
		switch outcome {
		case FacilityPaidOff:
			var err error
			collected, profit, err = collectRepayments(tx, actor, *order, schedule.ClientID,
				remainingRepayments(schedule.Repayments, order.PrincipalRepaidToDate), asOf, false)
			if err != nil {
				return err
			}
		case FacilityWrittenOff:
			if err := writeOffFacility(tx, actor, *order, schedule.ClientID,
				asOf.Format(dateLayout), outstanding); err != nil {
				return err
			}
			if err := tx.Model(&models.Order{}).Where("id = ?", order.ID).
				Update("principal_repaid_to_date", round2(order.Amount)).Error; err != nil {
				return err
			}
		}
		return tx.Model(&models.Order{}).Where("id = ?", order.ID).
			Update("status", OrderLiquidated).Error
	}); err != nil {
		return nil, err
	}
	order.Status = OrderLiquidated

	switch outcome {
	case FacilityPaidOff:
		RecordAudit(actor, AuditModuleOrders, "Settled facility", placementLabel(*order),
			fmt.Sprintf("paid off early, effective %s: %.2f %s principal and %.2f profit collected",
				asOf.Format(dateLayout), collected, order.Currency, profit))
	case FacilityWrittenOff:
		RecordAudit(actor, AuditModuleOrders, "Wrote off facility", placementLabel(*order),
			fmt.Sprintf("written off, effective %s: %.2f %s charged off as irrecoverable",
				asOf.Format(dateLayout), outstanding, order.Currency))
	}
	return order, nil
}

/* ---- Changing the split ---- */

// UpdatePrivateFinancingSplit changes how a facility divides its profit
// between the client and the manager, while it runs.
//
// The change is recorded against the month it takes effect from — the
// current month where the caller names none — rather than written over the
// facility's split. Every repayment falling in that month or later divides
// on the new figure; every earlier one keeps the split it was always on and
// is not restated, which is what makes this safe on a facility already part
// collected. Both of a semi-monthly month's repayments move together: a
// change bites at a month boundary, never inside one.
//
// A second change naming a month already changed replaces it, so a figure
// entered wrongly is corrected rather than layered over.
func UpdatePrivateFinancingSplit(actor *models.User, orderID string, clientSharePct float64,
	effectiveFrom string) (*models.Order, error) {

	order, err := requireFacility(orderID)
	if err != nil {
		return nil, err
	}
	if clientSharePct < 0 || clientSharePct > 100 {
		return nil, BadRequest("The client's share must be between 0 and 100 per cent")
	}
	if order.Status != OrderApproved {
		return nil, Conflict("This facility is not open, so its split no longer decides anything")
	}

	month, err := resolveShareChangeMonth(effectiveFrom)
	if err != nil {
		return nil, err
	}

	was := privateFinancingTermsFor(order.Details, configuredClientSharePctFor(order.AssetClass, order.PlacementDate))
	changes := make([]PrivateFinancingShareChange, 0, len(was.ShareChanges)+1)
	for _, change := range was.ShareChanges {
		if change.EffectiveFrom != month {
			changes = append(changes, change)
		}
	}
	changes = append(changes, PrivateFinancingShareChange{
		EffectiveFrom:  month,
		ClientSharePct: clientSharePct,
		FirmSharePct:   round2(100 - clientSharePct),
	})
	sort.SliceStable(changes, func(i, j int) bool {
		return changes[i].EffectiveFrom < changes[j].EffectiveFrom
	})

	details := order.Details
	if details == nil {
		details = models.OrderDetails{}
	}
	details[detailShareChanges] = encodeShareChanges(changes)

	if err := DB.Model(&models.Order{}).Where("id = ?", order.ID).
		Update("details", details).Error; err != nil {
		return nil, err
	}
	order.Details = details

	// What the facility was dividing on immediately before the change takes
	// effect — the figure the desk is actually moving away from, which on a
	// facility renegotiated before is not necessarily its base split.
	previous := was.ClientSharePct
	for _, change := range was.ShareChanges {
		if change.EffectiveFrom <= month {
			previous = change.ClientSharePct
		}
	}

	RecordAudit(actor, AuditModuleOrders, "Changed facility profit split", placementLabel(*order),
		fmt.Sprintf("client share %.2f%% → %.2f%%, manager %.2f%% → %.2f%%, effective %s; repayments falling before then keep their original split",
			previous, clientSharePct, round2(100-previous), round2(100-clientSharePct), month))
	return order, nil
}

// resolveShareChangeMonth reads the month a split change applies from,
// defaulting to the current one. A full date is accepted and taken back to
// its month, since a change bites at a month boundary either way.
func resolveShareChangeMonth(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Now().UTC().Format("2006-01"), nil
	}
	if parsed, err := time.Parse("2006-01", raw); err == nil {
		return parsed.Format("2006-01"), nil
	}
	if parsed, err := time.Parse(dateLayout, normaliseDate(raw)); err == nil {
		return parsed.Format("2006-01"), nil
	}
	return "", BadRequest("effective_from must be a month formatted YYYY-MM")
}

/* ---- Helpers ---- */

// clientDisplayNameFor is the client's own name, for a schedule that wants to
// show whose facility it is. A missing client is not an error here: the
// schedule is still correct without the name.
func clientDisplayNameFor(clientID string) (string, error) {
	if strings.TrimSpace(clientID) == "" {
		return "", errors.New("no client")
	}
	profile, err := GetClient(clientID)
	if err != nil {
		return "", err
	}
	return clientDisplayName(*profile), nil
}
