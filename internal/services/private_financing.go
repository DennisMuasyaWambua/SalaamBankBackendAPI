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
// The arithmetic:
//
//	principal per repayment = facility principal ÷ number of repayments,
//	                          the last repayment taking whatever rounding is
//	                          left so the parts add to exactly the whole
//	profit per repayment    = principal still owing before the repayment
//	                          × annual profit rate × months in the period ÷ 12
//	client share            = profit × client share %, the manager taking the
//	                          remainder
//
// One convention is worth being explicit about, because the reporting
// workbook is not consistent about it: profit here is worked out on the
// balance still owing — a reducing-balance facility — so a repayment early
// in the term carries more profit than one late in it. The workbook's own
// schedules split a flat total instead, which comes to the same money over
// a whole term but apportions it differently between periods. Reducing
// balance is the convention a facility is actually written on, so it is what
// the schedule states; a facility that genuinely pays a flat split needs its
// own term captured against it rather than this changed underneath.

import (
	"errors"
	"fmt"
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
)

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

// midMonthDay is the day semi-monthly instalments fall on, the other being
// whatever the month's last day happens to be.
const midMonthDay = 15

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
}

// cadenceFor reads a captured frequency. An unrecognised or missing one is
// monthly, the commonest case and the one the capture form offers first.
func cadenceFor(frequency string) repaymentCadence {
	switch strings.ToLower(strings.TrimSpace(frequency)) {
	case "semi-monthly", "semi monthly", "semimonthly", "twice monthly", "fortnightly":
		return repaymentCadence{PeriodsPerYear: 24, Months: 0, SemiMonthly: true}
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
		return semiMonthlyDue(firstDue, index)
	}
	step := cadence.Months
	if step <= 0 {
		step = 1
	}
	return addMonthsClamped(firstDue, step*index)
}

// semiMonthlyDue walks the semi-monthly grid: the 15th and the last day of
// each month, alternating. Two instalments a month cannot be stepped in whole
// months, and stepping a fixed fifteen days instead would drift off the
// calendar — twenty-four fifteen-day steps fall five days short of a year —
// so the grid is anchored to the month rather than to a day count.
//
// A facility whose first repayment was captured mid-month starts on the
// nearer rail of that grid: on or before the 15th starts on the 15th,
// after it starts on the month's last day. The captured date is therefore a
// starting point rather than an exact first instalment, which is what
// "semi-monthly" means — the capture form says so.
func semiMonthlyDue(firstDue time.Time, index int) time.Time {
	// Which rail the facility starts on: 0 is the 15th, 1 the month's end.
	startRail := 0
	if firstDue.Day() > midMonthDay {
		startRail = 1
	}

	rail := startRail + index
	monthOffset, half := rail/2, rail%2

	anchor := time.Date(firstDue.Year(), firstDue.Month()+time.Month(monthOffset), 1,
		0, 0, 0, 0, firstDue.Location())
	if half == 1 {
		// The month's own last day, whatever it is.
		return anchor.AddDate(0, 1, -1)
	}
	return time.Date(anchor.Year(), anchor.Month(), midMonthDay, 0, 0, 0, 0, anchor.Location())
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
	// True where the facility carries terms of its own rather than the firm's
	// defaults, so the screen can say so.
	Overridden bool `json:"overridden"`
}

// privateFinancingTermsFor reads whatever the facility states for itself over
// the firm's defaults. A percentage outside 0–100 is refused rather than
// applied: it would otherwise pay a client more than the facility earned, or
// less than nothing.
func privateFinancingTermsFor(details models.OrderDetails) PrivateFinancingTerms {
	terms := PrivateFinancingTerms{
		CustodyFeePct:  DefaultPrivateCreditCustodyFeePct,
		ClientSharePct: DefaultPrivateFinancingClientSharePct,
		Frequency:      "Monthly",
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

	terms.FirmSharePct = round2(100 - terms.ClientSharePct)
	terms.PeriodsPerYear = cadenceFor(terms.Frequency).PeriodsPerYear
	return terms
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
	Total          float64 `json:"total"`
	ClosingBalance float64 `json:"closing_balance"`
	ClientShare    float64 `json:"client_share"`
	FirmShare      float64 `json:"firm_share"`
	// True once the repayment's due date has passed — what is owed, as
	// against what is still to come.
	Due bool `json:"due"`
	// True once this repayment has actually been collected.
	Collected bool `json:"collected"`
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

	Terms      PrivateFinancingTerms       `json:"terms"`
	Repayments []PrivateFinancingRepayment `json:"repayments"`

	// The whole term, and the part of it already collected.
	TotalPrincipal float64 `json:"total_principal"`
	TotalProfit    float64 `json:"total_profit"`
	TotalCustody   float64 `json:"total_custody_fee"`
	TotalNetProfit float64 `json:"total_net_profit"`
	TotalClient    float64 `json:"total_client_share"`
	TotalFirm      float64 `json:"total_firm_share"`

	PrincipalRepaidToDate float64 `json:"principal_repaid_to_date"`
	ProfitReceivedToDate  float64 `json:"profit_received_to_date"`
	// What is still owing on the facility — the figure the receivable in the
	// ledger should agree with.
	Outstanding float64 `json:"outstanding"`
}

// buildFacilityRepayments expands one facility's term. Kept free of the
// database so the arithmetic can be checked on its own.
//
// The last repayment absorbs the rounding on the principal: every earlier
// one is rounded to the cent, and the final one is whatever is left owing,
// so the repayments return exactly the principal advanced rather than a cent
// or two away from it.
func buildFacilityRepayments(principal, ratePct float64, firstDue time.Time, asOf time.Time,
	terms PrivateFinancingTerms) []PrivateFinancingRepayment {

	count := terms.Repayments
	if count <= 0 || count > maxFacilityRepayments || principal <= 0 {
		return []PrivateFinancingRepayment{}
	}
	cadence := cadenceFor(terms.Frequency)
	perYear := cadence.PeriodsPerYear
	if perYear <= 0 {
		perYear = 12
	}

	perRepayment := round2(principal / float64(count))
	periodRate := (ratePct / 100) / float64(perYear)

	repayments := make([]PrivateFinancingRepayment, 0, count)
	owing := principal
	for i := 0; i < count; i++ {
		due := cadence.dueAt(firstDue, i)

		amount := perRepayment
		if i == count-1 {
			amount = round2(owing)
		}
		// Profit on what is still owing, then the custodian's cut of that
		// profit, and only what is left is the client's and the firm's to
		// divide.
		profit := round2(owing * periodRate)
		custodyFee := round2(profit * terms.CustodyFeePct / 100)
		net := round2(profit - custodyFee)
		clientShare := round2(net * terms.ClientSharePct / 100)
		closing := round2(owing - amount)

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
			Total:          round2(amount + profit),
			ClosingBalance: closing,
			ClientShare:    clientShare,
			FirmShare:      round2(net - clientShare),
			Due:            !due.After(asOf),
		})
		owing = closing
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
	// One period on from the disbursement, whatever a period is here — which
	// for a semi-monthly facility is the next rail of its own grid rather
	// than a whole month.
	return cadenceFor(terms.Frequency).dueAt(disbursed, 1), nil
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

	terms := privateFinancingTermsFor(order.Details)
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
		ProfitRate:            order.PriceRate,
		Status:                order.Status,
		AsOf:                  at.Format(dateLayout),
		Terms:                 terms,
		Repayments:            repayments,
		PrincipalRepaidToDate: round2(order.PrincipalRepaidToDate),
		ProfitReceivedToDate:  round2(order.ProfitReceivedToDate),
		Outstanding:           round2(order.Amount - order.PrincipalRepaidToDate),
	}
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
	return schedule, nil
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
	OrderID   string  `json:"order_id"`
	Period    string  `json:"period"`
	Principal float64 `json:"principal"`
	Profit    float64 `json:"profit"`
	Total     float64 `json:"total"`
	Currency  string  `json:"currency"`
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
	repayments []PrivateFinancingRepayment, asOf time.Time) (principal, profit float64, err error) {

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
	if err := accrueScheduledProfit(tx, actor.ID, order, clientID, months); err != nil {
		return 0, 0, err
	}
	if profit > 0 {
		narration := fmt.Sprintf("Profit collected on %s", label)
		if len(repayments) == 1 {
			narration = fmt.Sprintf("Profit collected on %s for %s", label, repayments[0].Period)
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
func RecordPrivateFinancingRepayment(actor *models.User, orderID string) (*PrivateFinancingRepaymentResult, error) {
	order, err := requireFacility(orderID)
	if err != nil {
		return nil, err
	}
	if order.Status != OrderApproved {
		return nil, Conflict("This facility is not open, so there is nothing to collect")
	}

	now := time.Now()
	schedule, err := PrivateFinancingScheduleFor(order.ID, now.Format(dateLayout))
	if err != nil {
		return nil, err
	}

	next := nextUncollectedRepayment(schedule.Repayments, order.PrincipalRepaidToDate)
	if next == nil {
		return &PrivateFinancingRepaymentResult{
			OrderID: order.ID, Currency: order.Currency,
			Outstanding: schedule.Outstanding, Collected: false,
			Message: "No repayment has fallen due on this facility since the last one was collected.",
		}, nil
	}

	var principal, profit float64
	if err := DB.Transaction(func(tx *gorm.DB) error {
		var err error
		principal, profit, err = collectRepayments(tx, actor, *order, schedule.ClientID,
			[]PrivateFinancingRepayment{*next}, now)
		return err
	}); err != nil {
		return nil, err
	}

	outstanding := round2(order.Amount - order.PrincipalRepaidToDate - principal)
	RecordAudit(actor, AuditModuleOrders, "Collected facility repayment", placementLabel(*order),
		fmt.Sprintf("%.2f %s principal and %.2f profit for %s; %.2f still owing",
			principal, order.Currency, profit, next.Period, outstanding))

	return &PrivateFinancingRepaymentResult{
		OrderID: order.ID, Period: next.Period,
		Principal: principal, Profit: profit, Total: round2(principal + profit),
		Currency: order.Currency, Outstanding: outstanding, Collected: true,
		Message: fmt.Sprintf("Repayment %d of %d collected.", next.Number, len(schedule.Repayments)),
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

	outstanding := round2(order.Amount - order.PrincipalRepaidToDate)
	var collected, profit float64

	if err := DB.Transaction(func(tx *gorm.DB) error {
		switch outcome {
		case FacilityPaidOff:
			var err error
			collected, profit, err = collectRepayments(tx, actor, *order, schedule.ClientID,
				remainingRepayments(schedule.Repayments, order.PrincipalRepaidToDate), asOf)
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
// Only what has not yet been collected moves: a repayment already collected
// was divided on the terms in force when it was, and its postings stand. The
// change is forward-looking by construction — the schedule is worked out
// fresh from the facility's terms each time it is read, and only uncollected
// repayments are ever accrued — so nothing already on the ledger is
// rewritten.
func UpdatePrivateFinancingSplit(actor *models.User, orderID string, clientSharePct float64) (*models.Order, error) {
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

	was := privateFinancingTermsFor(order.Details)

	details := order.Details
	if details == nil {
		details = models.OrderDetails{}
	}
	details[detailClientSharePct] = strconv.FormatFloat(clientSharePct, 'f', -1, 64)

	if err := DB.Model(&models.Order{}).Where("id = ?", order.ID).
		Update("details", details).Error; err != nil {
		return nil, err
	}
	order.Details = details

	RecordAudit(actor, AuditModuleOrders, "Changed facility profit split", placementLabel(*order),
		fmt.Sprintf("client share %.2f%% → %.2f%%, manager %.2f%% → %.2f%%; applies to repayments not yet collected",
			was.ClientSharePct, clientSharePct, was.FirmSharePct, round2(100-clientSharePct)))
	return order, nil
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
