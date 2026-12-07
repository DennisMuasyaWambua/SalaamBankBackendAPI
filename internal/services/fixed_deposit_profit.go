package services

// The profit schedule a Wakala fixed deposit earns over its own term, month
// by month, and the same schedule rolled up for one client across every
// placement they hold.
//
// The arithmetic is the desk's, stated once here so the placement screen,
// the investment universe and any report all quote the same figure:
//
//	gross profit  = principal × annual profit rate × days held in the month
//	                ÷ the currency's day-count basis (360 USD, 365 otherwise)
//	withholding   = gross × WHT %, deducted twice — once at source by the
//	                bank, once as the final tax due to KRA
//	custody fee   = principal × custody fee % ÷ 12, a full month's fee in
//	                any month the deposit is held at all, except the final
//	                month of the term — the one running to maturity — which
//	                carries no custody fee at all; or, on the profit basis,
//	                a share of what the month itself earned, every month
//	net           = gross − every one of those
//	client share  = net × client share %, the firm taking the remainder
//
// Days held is End − Start within the month: a deposit placed on 1 January
// and running past month end is credited 30 days for January, not 31. That
// is the convention the desk specified; a placement captured with
// day_count=inclusive is counted End − Start + 1 instead.
//
// Every rate is a firm default that one placement may override, by carrying
// the key named against it in the order's own details bag — so a deposit
// negotiated at a different custody fee, or shared with the client on
// different terms, is worked out on its own terms rather than the firm's.

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"
)

// Firm default terms, in percent. These are what a placement is worked out
// under unless its own details bag says otherwise.
const (
	DefaultWithholdingTaxPct      = 15.0
	DefaultFinalWithholdingTaxPct = 15.0
	DefaultCustodyFeePct          = 0.1
	DefaultClientSharePct         = 80.0
	// BOA quotes its own custody fee — on the profit a month earns, not a
	// twelfth of an annual rate on the principal, the way every other
	// custodian's is — and carries no withholding of either kind on its own
	// Wakala placements: what it pays over is already final. See
	// defaultProfitScheduleTerms.
	DefaultBOACustodyFeePct = 1.0
)

// Statutory Kenyan rates Absa's own custody fee is grossed up by: 20%
// excise duty on the fee itself (KRA levies excise on a bank's own
// charges, not on the deposit's profit), then 16% VAT on the fee and that
// excise duty together — so the amount actually billed is more than the
// 0.1% p.a. on the principal alone. Struck only on the principal basis
// (every custodian but BOA — see CustodyFeeBasisPrincipal), never on
// BOA's own profit-basis fee, which the custodian prices and settles on
// its own terms with no such gross-up.
const (
	CustodyFeeExciseDutyPct = 20.0
	CustodyFeeVATPct        = 16.0
)

// custodyFeeWithExciseAndVAT grosses up a principal-basis custody fee the
// way Absa itself bills it: the 0.1% p.a. charge, then 20% excise duty on
// that charge, then 16% VAT on the charge and the excise duty together —
// so the amount owed is more than the base charge alone, in three steps
// rather than one flat multiplier, the same shape the custodian's own
// invoice totals in.
func custodyFeeWithExciseAndVAT(base float64) float64 {
	excise := round2(base * CustodyFeeExciseDutyPct / 100)
	vat := round2((base + excise) * CustodyFeeVATPct / 100)
	return round2(base + excise + vat)
}

// The two ways a custody fee is struck: a twelfth of an annual rate on the
// principal every month the deposit is held (every custodian but BOA), or a
// share of the profit that month itself actually earned (BOA).
const (
	CustodyFeeBasisPrincipal = "principal"
	CustodyFeeBasisProfit    = "profit"
)

// isBOACustodian matches the same way the ledger itself resolves a custody
// cash account — see cashAccountFor in accounting.go — so a placement that
// posts to BOA's account is also priced on BOA's own terms.
func isBOACustodian(name string) bool {
	custodian := strings.ToLower(strings.TrimSpace(name))
	return strings.Contains(custodian, "boa") || strings.Contains(custodian, "bank of africa")
}

// Day-count conventions. Exclusive is End − Start, the desk's stated rule,
// over windows running from the placement's own anniversary each month;
// inclusive counts the first day too, over those same anniversary windows.
// Monthly instead windows by the calendar — a stub from the placement date
// to the end of that month, a full calendar month at a time after, a final
// stub from the 1st to maturity — each still counted End − Start. See
// buildProfitMonths.
const (
	DayCountExclusive = "exclusive"
	DayCountInclusive = "inclusive"
	DayCountMonthly   = "monthly"
)

// maxScheduleMonths caps how long a term the schedule will expand, so a
// placement captured with a maturity centuries out cannot be used to ask
// the server for an unbounded response.
const maxScheduleMonths = 600

// The detail keys a placement overrides its terms with. Blank or unparseable
// leaves the firm default in place — a half-typed figure must never silently
// change what a client is paid.
const (
	detailWithholdingTaxPct      = "withholding_tax_pct"
	detailFinalWithholdingTaxPct = "final_withholding_tax_pct"
	detailCustodyFeePct          = "custody_fee_pct"
	detailCustodyFeeBasis        = "custody_fee_basis"
	detailClientSharePct         = "client_share_pct"
	detailDayCount               = "day_count"
	// "2026-02=12.5;2026-06=13" — a renegotiated profit rate, effective from
	// the first day of the month it names. See rateChangesFor.
	detailRateChanges = "rate_changes"
)

// profitMathDetailKeys are the detail fields that feed the schedule's own
// gross/expense/split arithmetic for a fixed deposit or sukuk — unlike the
// rest of an order's detail fields (a label, a reference, a convention
// name), these are struck into every ledger row ever posted against the
// order exactly as price_rate is. They are read fresh off the order on
// every schedule recompute, past months included, so editing one after
// anything has posted silently moves what every already-posted month
// *should* read without moving what was actually posted — exactly the
// disagreement a dated rate or split change exists to avoid for the rate
// and the split. See fixedDepositDetailsLocked.
var profitMathDetailKeys = []string{
	detailWithholdingTaxPct, detailFinalWithholdingTaxPct,
	detailCustodyFeePct, detailCustodyFeeBasis,
	detailClientSharePct, detailDayCount,
}

// fixedDepositDetailsLocked reports whether an edit would move one of a
// fixed deposit's or sukuk's own profit-math detail fields — see
// profitMathDetailKeys. Asset classes other than those two never use these
// keys, so their own detail fields are free to move as orderFinancialTermsChanged
// already allows once anything has posted.
func fixedDepositDetailsLocked(assetClass string, before, after models.OrderDetails) bool {
	if !isFixedDepositClass(assetClass) && !isSukukClass(assetClass) {
		return false
	}
	for _, key := range profitMathDetailKeys {
		if before[key] != after[key] {
			return true
		}
	}
	return false
}

// ProfitScheduleTerms are the rates one schedule was worked out under, and
// travel with it so a screen never has to assume which ones were applied.
type ProfitScheduleTerms struct {
	WithholdingTaxPct      float64 `json:"withholding_tax_pct"`
	FinalWithholdingTaxPct float64 `json:"final_withholding_tax_pct"`
	// Per annum on the principal, charged a twelfth at a time — or, on the
	// profit basis, a share of the month's own gross profit. Which one
	// CustodyFeePct means is named by CustodyFeeBasis.
	CustodyFeePct   float64 `json:"custody_fee_pct"`
	CustodyFeeBasis string  `json:"custody_fee_basis"`
	ClientSharePct  float64 `json:"client_share_pct"`
	// 360 for a USD placement, 365 for everything else.
	DayCountBasis int    `json:"day_count_basis"`
	DayCount      string `json:"day_count"`
	// A renegotiated profit rate, dated from the month it takes effect —
	// the same dated-change pattern a lease's rent rate uses. Earlier months
	// keep the rate they were struck at.
	RateChanges []FixedDepositRateChange `json:"rate_changes,omitempty"`
	// A renegotiated client/bank split, dated from the month it takes
	// effect — the same pattern RateChanges above and a facility's own
	// profit split use. Months before the change keep the split they were
	// struck at; see fixedDepositShareAt.
	ShareChanges []PrivateFinancingShareChange `json:"share_changes,omitempty"`
	// True where the placement carries terms of its own rather than the
	// firm defaults, so the screen can say so.
	Overridden bool `json:"overridden"`
}

// FixedDepositRateChange is one renegotiation of a placement's own profit
// rate, effective from the first month-window on or after the month it
// names. A Wakala deposit often runs annual to maturity on a sequence of
// monthly rollovers, and the bank's quoted rate can move between them
// without the desk wanting to close the placement out and raise a fresh
// one each time — this is how that is captured instead.
type FixedDepositRateChange struct {
	EffectiveFrom string  `json:"effective_from"`
	RatePct       float64 `json:"rate_pct"`
}

// ProfitScheduleFigures is what one month, or a run of them, comes to. The
// same shape serves a row, a total and the earned-to-date figure.
type ProfitScheduleFigures struct {
	Days                int     `json:"days"`
	GrossProfit         float64 `json:"gross_profit"`
	WithholdingTax      float64 `json:"withholding_tax"`
	FinalWithholdingTax float64 `json:"final_withholding_tax"`
	CustodyFee          float64 `json:"custody_fee"`
	// What the bank actually pays out — gross less the withholding it
	// deducts at source, before any of the firm's own expenses are taken
	// off. This is the cash that lands in the custody account; everything
	// below carves up what is already sitting there, which is why it is
	// never negative the way NetDistributable can be if expenses outrun a
	// thin month's profit.
	AmountReceivable float64 `json:"amount_receivable"`
	TotalExpenses    float64 `json:"total_expenses"`
	NetDistributable float64 `json:"net_distributable"`
	ClientShare      float64 `json:"client_share"`
	FirmShare        float64 `json:"firm_share"`
}

// ProfitScheduleMonth is one month of a placement's term.
type ProfitScheduleMonth struct {
	Period string `json:"period"` // 2026-01
	Label  string `json:"label"`  // Jan 2026
	// The days actually covered within the month: the later of the month's
	// first day and the placement date, to the earlier of its last day and
	// maturity.
	Start string `json:"start"`
	End   string `json:"end"`
	ProfitScheduleFigures
	CumulativeGross float64 `json:"cumulative_gross"`
	// Days held from the start of the term to the end of this month, so the
	// schedule reads as an accrual in days as well as in money: profit is
	// earned by the day, and this is the count the cumulative gross beside
	// it was worked out over.
	CumulativeDays int `json:"cumulative_days"`
	// True once the month has run to its end on or before the as-of date —
	// what has been earned, as against what is still projected.
	Elapsed bool `json:"elapsed"`
	// True once this month's own amount receivable has already been pushed
	// into cash — see nextUnpushedMonth, which this is read off, so the two
	// can never disagree about which month is next. Always false on a month
	// that has not elapsed: nothing pushes ahead of what has actually run.
	Pushed bool `json:"pushed"`
	// True once this month's profit has been accrued — raised as income with
	// its fees and tax payables — whether or not the cash has been received
	// yet. A month is Pushed only if it is Accrued; the converse is the
	// "accrued, awaiting receipt" state.
	Accrued bool `json:"accrued"`
}

// FixedDepositProfitSchedule is one placement's whole term.
type FixedDepositProfitSchedule struct {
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
	// Shillings per unit of the placement's currency, as the schedule was
	// converted at; 1 for a KES placement.
	KESRate       float64 `json:"kes_rate"`
	ProfitRate    float64 `json:"profit_rate"`
	PlacementDate string  `json:"placement_date"`
	MaturityDate  string  `json:"maturity_date"`
	Status        string  `json:"status"`
	AsOf          string  `json:"as_of"`

	Terms  ProfitScheduleTerms   `json:"terms"`
	Months []ProfitScheduleMonth `json:"months"`
	// The whole term, and the part of it already run.
	Total        ProfitScheduleFigures `json:"total"`
	EarnedToDate ProfitScheduleFigures `json:"earned_to_date"`
	// How much of this placement's profit has already been pushed into
	// cash, in its own currency. Months carry their own Pushed flag against
	// this already; it is repeated here for a screen that wants the running
	// figure without summing the months itself.
	ProfitReceivedToDate float64 `json:"profit_received_to_date"`
	// How far the profit has been accrued into the ledger — at or ahead of
	// ProfitReceivedToDate.
	ProfitAccruedToDate float64 `json:"profit_accrued_to_date"`
}

// ClientFixedDepositSchedule is every placement one client holds, each with
// its own schedule, plus the months combined — converted to shillings, since
// a client may hold placements in more than one currency and only a common
// currency can be added up.
type ClientFixedDepositSchedule struct {
	ClientID   string `json:"client_id"`
	ClientName string `json:"client_name"`
	AssetClass string `json:"asset_class"`
	AsOf       string `json:"as_of"`
	Currency   string `json:"currency"` // always KES: the combined figures
	// True where the placements span more than one currency, so the screen
	// can say the combined column is converted rather than added.
	MixedCurrency bool     `json:"mixed_currency"`
	Currencies    []string `json:"currencies"`

	PrincipalKES float64                      `json:"principal_kes"`
	Deposits     []FixedDepositProfitSchedule `json:"deposits"`
	Months       []ProfitScheduleMonth        `json:"months"`
	Total        ProfitScheduleFigures        `json:"total"`
	EarnedToDate ProfitScheduleFigures        `json:"earned_to_date"`
}

/* ---- Terms ---- */

// defaultProfitScheduleTerms are the firm's, for a placement in the given
// currency and custodian. The day-count basis follows the currency alone —
// 360 for USD, 365 for everything else, whoever holds it — but the custody
// fee and the withholding follow the custodian: BOA quotes its own custody
// fee on the profit a month actually earns rather than a twelfth of an
// annual rate on the principal, and carries no withholding of either kind
// on its own Wakala placements, since what it pays over is already final.
// Every other custodian — Absa included — stays on the firm's standard
// principal-based fee and the statutory withholding.
func defaultProfitScheduleTerms(currency, custodian string) ProfitScheduleTerms {
	basis := 365
	if strings.EqualFold(strings.TrimSpace(currency), "USD") {
		basis = 360
	}
	terms := ProfitScheduleTerms{
		WithholdingTaxPct:      DefaultWithholdingTaxPct,
		FinalWithholdingTaxPct: DefaultFinalWithholdingTaxPct,
		CustodyFeePct:          DefaultCustodyFeePct,
		CustodyFeeBasis:        CustodyFeeBasisPrincipal,
		ClientSharePct:         DefaultClientSharePct,
		DayCountBasis:          basis,
		DayCount:               DayCountExclusive,
	}
	if isBOACustodian(custodian) {
		terms.CustodyFeePct = DefaultBOACustodyFeePct
		terms.CustodyFeeBasis = CustodyFeeBasisProfit
		terms.WithholdingTaxPct = 0
		terms.FinalWithholdingTaxPct = 0
	}
	return terms
}

// termsFor reads whatever the placement states for itself over the firm
// defaults. A percentage outside 0–100 is refused rather than applied: it
// would otherwise pay a client more than the deposit earned, or less than
// nothing.
//
// configuredClientSharePct is the asset class's own approved default, as of
// the month this placement started, where one has ever been approved for
// it — resolved by the caller, which has the database this calculation
// itself is kept clear of. Pass nil where none applies, and the firm's
// hardcoded default stands.
func termsFor(currency, custodian string, configuredClientSharePct *float64,
	details models.OrderDetails) ProfitScheduleTerms {
	terms := defaultProfitScheduleTerms(currency, custodian)
	if configuredClientSharePct != nil {
		terms.ClientSharePct = *configuredClientSharePct
	}
	if len(details) == 0 {
		return terms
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
	override(detailWithholdingTaxPct, &terms.WithholdingTaxPct)
	override(detailFinalWithholdingTaxPct, &terms.FinalWithholdingTaxPct)
	override(detailCustodyFeePct, &terms.CustodyFeePct)
	override(detailClientSharePct, &terms.ClientSharePct)
	// Matched by substring rather than an exact value: the capture form
	// offers a reader-friendly label ("Profit (% of profit earned)"), not
	// the bare basis name, and this reads whichever basis word it contains.
	if basis := strings.ToLower(strings.TrimSpace(details[detailCustodyFeeBasis])); basis != "" {
		switch {
		case strings.Contains(basis, CustodyFeeBasisProfit):
			terms.CustodyFeeBasis = CustodyFeeBasisProfit
			terms.Overridden = true
		case strings.Contains(basis, CustodyFeeBasisPrincipal):
			terms.CustodyFeeBasis = CustodyFeeBasisPrincipal
			terms.Overridden = true
		}
	}
	// Matched by substring rather than an exact value, the same reason as
	// CustodyFeeBasis above: the capture form offers a reader-friendly label
	// ("Inclusive (End date − start date +1)", "Monthly (flat 30 days a
	// month)"), not the bare word.
	if dayCount := strings.ToLower(strings.TrimSpace(details[detailDayCount])); dayCount != "" {
		switch {
		case strings.Contains(dayCount, DayCountMonthly):
			terms.DayCount = DayCountMonthly
			terms.Overridden = true
		case strings.Contains(dayCount, DayCountInclusive):
			terms.DayCount = DayCountInclusive
			terms.Overridden = true
		}
	}
	terms.RateChanges = parseFixedDepositRateChanges(details[detailRateChanges])
	if len(terms.RateChanges) > 0 {
		terms.Overridden = true
	}
	terms.ShareChanges = parseShareChanges(details[detailShareChanges])
	if len(terms.ShareChanges) > 0 {
		terms.Overridden = true
	}
	return terms
}

// parseFixedDepositRateChanges reads the renegotiations captured against a
// placement — "2026-02=12.5;2026-06=13", oldest first once sorted — the
// same shape and the same drop-rather-than-guess rule a facility's own
// profit-split changes use; see parseShareChanges.
func parseFixedDepositRateChanges(raw string) []FixedDepositRateChange {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	changes := make([]FixedDepositRateChange, 0, 4)
	for _, clause := range strings.FieldsFunc(raw, func(r rune) bool { return r == ';' || r == ',' }) {
		month, rate, ok := strings.Cut(clause, "=")
		if !ok {
			continue
		}
		month = strings.TrimSpace(month)
		if _, err := time.Parse("2006-01", month); err != nil {
			continue
		}
		value, err := strconv.ParseFloat(strings.TrimSpace(rate), 64)
		if err != nil || value < 0 {
			continue
		}
		changes = append(changes, FixedDepositRateChange{EffectiveFrom: month, RatePct: value})
	}
	sort.SliceStable(changes, func(i, j int) bool {
		return changes[i].EffectiveFrom < changes[j].EffectiveFrom
	})
	return changes
}

// encodeFixedDepositRateChanges renders changes back into the one string the
// placement stores them in.
func encodeFixedDepositRateChanges(changes []FixedDepositRateChange) string {
	clauses := make([]string, 0, len(changes))
	for _, change := range changes {
		clauses = append(clauses, fmt.Sprintf("%s=%s",
			change.EffectiveFrom, strconv.FormatFloat(change.RatePct, 'f', -1, 64)))
	}
	return strings.Join(clauses, ";")
}

// rateAt is the rate in force for a month window starting on `period`
// ("2006-01"): the base rate the placement was struck at, unless a dated
// change on or before that month has since overtaken it — the latest one
// standing, the same "walk forward, latest applicable wins" rule a
// facility's profit split is read by.
func rateAt(base float64, changes []FixedDepositRateChange, period string) float64 {
	rate := base
	for _, change := range changes {
		if change.EffectiveFrom <= period {
			rate = change.RatePct
		} else {
			break
		}
	}
	return rate
}

// fixedDepositShareAt is the client's share in force for a month window
// ending on `period` ("2006-01"): the base split the placement was struck
// at, unless a dated change on or before that month has since overtaken it
// — the same "walk forward, latest applicable wins" rule rateAt above and a
// facility's own profit split (shareAt) are read by. Months before a change
// keep the split they were struck at; nothing already scheduled is restated.
func fixedDepositShareAt(base float64, changes []PrivateFinancingShareChange, period string) float64 {
	share := base
	for _, change := range changes {
		if change.EffectiveFrom <= period {
			share = change.ClientSharePct
		} else {
			break
		}
	}
	return share
}

/* ---- The schedule itself ---- */

var monthNames = [...]string{"Jan", "Feb", "Mar", "Apr", "May", "Jun",
	"Jul", "Aug", "Sep", "Oct", "Nov", "Dec"}

// buildProfitMonths expands one placement's term. Kept free of the database
// so the arithmetic can be checked on its own.
//
// The last month absorbs the rounding: every earlier month is rounded to the
// cent on its own, and the final one is whatever is left of the term's total,
// so the months add to exactly what the whole term earns rather than to a
// figure a cent or two out from it.
func buildProfitMonths(principal, ratePct float64, start, maturity, asOf time.Time, terms ProfitScheduleTerms) []ProfitScheduleMonth {
	if !maturity.After(start) || principal <= 0 {
		return []ProfitScheduleMonth{}
	}
	basis := float64(terms.DayCountBasis)
	if basis <= 0 {
		basis = 365
	}

	type window struct {
		start, end time.Time
		days       int
		// The rate in force for this window — the placement's own rate,
		// unless a dated change had already taken effect by its start. See
		// rateAt: a deposit rolling over monthly can be repriced between
		// legs without being closed out and reraised each time.
		rate float64
		// Whether this window ran its own full period — a whole calendar
		// month (Monthly) or a whole anniversary month (otherwise) — rather
		// than being cut short by maturity landing inside it. See the
		// custody fee below: a principal-basis fee exempts only a window
		// maturity actually cut short, not every term's last window
		// regardless, since a term that lands exactly on a period boundary
		// (a one-month Wakala deposit placed on the 1st, say) completes
		// that period in full and owes the custodian for it the same as
		// any other.
		complete bool
	}
	windows := make([]window, 0, 12)

	if terms.DayCount == DayCountMonthly {
		// Monthly: windows follow the calendar, not the placement's own
		// anniversary — the first one a stub from the placement date to
		// the end of that same calendar month, every one after it a whole
		// calendar month, and the last a stub from the 1st to maturity. A
		// deposit placed 18 August runs 18–31 Aug, then Sep, Oct, …, then
		// a final 1–18 Aug stub a year on — never 18th-to-17th.
		//
		// Days held counts inclusive of a window's own ending date whenever
		// it starts on the 1st — a whole calendar month counts both ends,
		// so September reads 30 and October 31, their own true lengths,
		// and the term's own last window counts the maturity date itself
		// the same way wherever it too opens on the 1st. The placement's
		// own first, partial month is the one exception: it does not
		// start on the 1st, and is counted End − Start like any other
		// partial span struck from a date that is not itself a month's
		// open — placed 18 August, the 13 days left in that month are the
		// 19th to the 31st, the 18th itself being the day the deposit was
		// struck rather than a day it has already earned a day's profit
		// for.
		cursor := start
		for len(windows) < maxScheduleMonths && cursor.Before(maturity) {
			firstOfNextMonth := time.Date(cursor.Year(), cursor.Month()+1, 1, 0, 0, 0, 0, cursor.Location())
			naturalEnd := firstOfNextMonth.AddDate(0, 0, -1)
			to := naturalEnd
			if !to.Before(maturity) {
				to = maturity
			}
			days := int(math.Round(to.Sub(cursor).Hours() / 24))
			if cursor.Day() == 1 {
				days++
			}
			if days < 0 {
				days = 0
			}
			rate := rateAt(ratePct, terms.RateChanges, cursor.Format("2006-01"))
			windows = append(windows, window{start: cursor, end: to, days: days, rate: rate, complete: to.Equal(naturalEnd)})
			if !to.Before(maturity) {
				break
			}
			cursor = to.AddDate(0, 0, 1)
		}
	} else {
		// Windows run from the placement's own start date, monthly, not from
		// the first of the calendar month it happens to fall in — a deposit
		// placed on 13 December rolls over on the 13th of every month after,
		// not on the 1st. A term placed exactly on the 1st still behaves
		// exactly as a calendar-month schedule always did: the two are the
		// same cursor.
		cursor := start
		for len(windows) < maxScheduleMonths && cursor.Before(maturity) {
			next := cursor.AddDate(0, 1, 0)
			from := cursor
			naturalEnd := next.AddDate(0, 0, -1)
			var to time.Time
			if next.Before(maturity) && naturalEnd.Format("2006-01") != maturity.Format("2006-01") {
				// Another rollover follows: this window hands off to it the day
				// before that one starts, the same "month-end day left for
				// nobody" convention a calendar-month window always ran on.
				to = naturalEnd
			} else {
				// This is the last rollover of the term — it runs all the way to
				// maturity, whether or not that date happens to fall exactly on
				// a monthly anniversary. Stopping one day short here (as a naive
				// "next minus a day" would, when the term is an exact whole
				// number of months — the ordinary case) would both under-credit
				// the final day and misdate everything the rollover posts for
				// it, since the schedule's own end date is what that posting is
				// dated on.
				//
				// It is also where a term maturing a few days past its own
				// monthly anniversary lands. Rows are keyed and labelled by the
				// month they end in (see Period below), so carving such a term
				// at the anniversary would put the same month on the schedule
				// twice — a near-full row and a stub of a few days, both reading
				// "May 2026" — which is exactly what keying on the end month is
				// meant to prevent: "a period running 13 Dec to 12 Jan is one
				// month's profit received in January, not split between the
				// two". So when the handoff and maturity fall in the same month,
				// there is no handoff: this window runs to maturity and the
				// month is one row, counted End − Start over its whole run like
				// every other.
				//
				// Only rows that would have shared a label are ever joined this
				// way. A placement whose windows each end in a month of their
				// own is untouched, however many months it runs.
				to = maturity
			}
			days := int(math.Round(to.Sub(from).Hours() / 24))
			if terms.DayCount == DayCountInclusive {
				days++
			}
			if days < 0 {
				days = 0
			}
			rate := rateAt(ratePct, terms.RateChanges, from.Format("2006-01"))
			windows = append(windows, window{
				start: from, end: to, days: days, rate: rate,
				complete: !maturity.Before(naturalEnd),
			})
			if !to.Before(maturity) {
				// This window reached maturity, so the term is fully covered —
				// whether it ended on an anniversary or ran past one to get
				// here. Advancing to the next anniversary anyway would add the
				// very stub the branch above exists to avoid.
				break
			}
			cursor = next
		}
	}

	// The term's own total is the sum of what each window earns at its own
	// rate: a single multiplication only works when the rate never moves
	// across the term, and once a rollover can reprice it, there is no one
	// rate left to multiply the whole span by. Summed unrounded and rounded
	// once at the end, the same as the single multiplication it replaces —
	// rounding each window's own contribution first would drift the total a
	// cent or two from what the months below actually add up to.
	termGrossExact := 0.0
	for _, w := range windows {
		termGrossExact += principal * (w.rate / 100) * float64(w.days) / basis
	}
	termGross := round2(termGrossExact)

	months := make([]ProfitScheduleMonth, 0, len(windows))
	runningGross, cumulative := 0.0, 0.0
	runningDays := 0
	for i, w := range windows {
		gross := round2(principal * (w.rate / 100) * float64(w.days) / basis)
		if i == len(windows)-1 {
			gross = round2(termGross - runningGross)
		}
		runningGross = round2(runningGross + gross)
		cumulative = runningGross
		runningDays += w.days

		wht := round2(gross * terms.WithholdingTaxPct / 100)
		finalWHT := round2(gross * terms.FinalWithholdingTaxPct / 100)
		// Struck on the principal, a twelfth of the annual rate, for every
		// custodian but one that instead takes a share of what the month
		// itself actually earned — see CustodyFeeBasis. A month with nothing
		// held in it earns no fee either way.
		//
		// A month maturity cuts short is exempt only on the principal
		// basis, where the fee is a twelfth of an annual charge for holding
		// the asset through a month the deposit does not complete — see
		// window.complete. It is not exempt merely for being the term's
		// last window: a one-month Wakala deposit placed on the 1st
		// completes that month in full and owes the fee for it the same
		// as any other, it is simply the only month there is. A fee struck
		// on the month's own profit needs no such relief either way — it
		// already scales with what was earned.
		var fee float64
		onProfit := terms.CustodyFeeBasis == CustodyFeeBasisProfit
		if w.days > 0 && (onProfit || w.complete || i != len(windows)-1) {
			if onProfit {
				fee = round2(gross * terms.CustodyFeePct / 100)
			} else {
				fee = custodyFeeWithExciseAndVAT(principal * (terms.CustodyFeePct / 100) / 12)
			}
		}
		expenses := round2(wht + finalWHT + fee)
		net := round2(gross - expenses)
		clientSharePct := fixedDepositShareAt(terms.ClientSharePct, terms.ShareChanges, w.end.Format("2006-01"))
		clientShare := round2(net * clientSharePct / 100)
		// What the bank actually pays into custody: gross less only the
		// withholding it deducts at source — none of the firm's own
		// downstream expenses, which are settled separately.
		receivable := round2(gross - wht)

		months = append(months, ProfitScheduleMonth{
			// Keyed and labelled by the month the period ends in — the month
			// its profit is actually received, in a rollover — not the month
			// it started in: a period running 13 Dec to 12 Jan is one month's
			// profit received in January, not split between the two.
			Period: w.end.Format("2006-01"),
			Label:  fmt.Sprintf("%s %d", monthNames[int(w.end.Month())-1], w.end.Year()),
			Start:  w.start.Format(dateLayout),
			End:    w.end.Format(dateLayout),
			ProfitScheduleFigures: ProfitScheduleFigures{
				Days:                w.days,
				GrossProfit:         gross,
				WithholdingTax:      wht,
				FinalWithholdingTax: finalWHT,
				CustodyFee:          fee,
				AmountReceivable:    receivable,
				TotalExpenses:       expenses,
				NetDistributable:    net,
				ClientShare:         clientShare,
				FirmShare:           round2(net - clientShare),
			},
			CumulativeGross: cumulative,
			CumulativeDays:  runningDays,
			Elapsed:         !w.end.After(asOf),
		})
	}
	return months
}

// addFigures accumulates one month into a running total, scaled by rate so
// the same function serves both a placement's own total and a client's
// combined one in shillings.
func addFigures(total *ProfitScheduleFigures, month ProfitScheduleFigures, rate float64) {
	total.Days += month.Days
	total.GrossProfit += month.GrossProfit * rate
	total.WithholdingTax += month.WithholdingTax * rate
	total.FinalWithholdingTax += month.FinalWithholdingTax * rate
	total.CustodyFee += month.CustodyFee * rate
	total.AmountReceivable += month.AmountReceivable * rate
	total.TotalExpenses += month.TotalExpenses * rate
	total.NetDistributable += month.NetDistributable * rate
	total.ClientShare += month.ClientShare * rate
	total.FirmShare += month.FirmShare * rate
}

func roundFigures(figures ProfitScheduleFigures) ProfitScheduleFigures {
	figures.GrossProfit = round2(figures.GrossProfit)
	figures.WithholdingTax = round2(figures.WithholdingTax)
	figures.FinalWithholdingTax = round2(figures.FinalWithholdingTax)
	figures.CustodyFee = round2(figures.CustodyFee)
	figures.AmountReceivable = round2(figures.AmountReceivable)
	figures.TotalExpenses = round2(figures.TotalExpenses)
	figures.NetDistributable = round2(figures.NetDistributable)
	figures.ClientShare = round2(figures.ClientShare)
	figures.FirmShare = round2(figures.FirmShare)
	return figures
}

// summariseMonths totals a schedule twice over: the whole term, and only the
// months that have already run.
func summariseMonths(months []ProfitScheduleMonth, rate float64) (total, earned ProfitScheduleFigures) {
	for _, month := range months {
		addFigures(&total, month.ProfitScheduleFigures, rate)
		if month.Elapsed {
			addFigures(&earned, month.ProfitScheduleFigures, rate)
		}
	}
	return roundFigures(total), roundFigures(earned)
}

/* ---- Pushing a placement's profit into cash, one month or all at once ---- */

// pushTolerance absorbs the rounding a figure already carries through two
// decimal places — not a real gap, just float64 doing float64 things — so
// it is never mistaken for a sliver of unpushed profit.
const pushTolerance = 0.005

// profitSelection is the months one push covers, and what they come to. The
// months travel with the amount because a push does two things to the ledger
// at once: it accrues each month it covers — the income earned, the tax and
// fees carved off it, the manager's share of what is left — and then clears
// the resulting receivable with the cash. Both halves have to name exactly
// the same months or the receivable they meet on is left with a residue, so
// Amount is summed from Months rather than worked out alongside them.
type profitSelection struct {
	Months []ProfitScheduleMonth
	Amount float64
	// The period a one-month push covers, for its narration. Empty where the
	// selection spans however many months a backlog runs to.
	Period string
}

// selectionOf totals the months chosen, less whatever of the first of them
// was already collected.
//
// That subtraction only ever bites where a push landed off a month boundary,
// which happens if a placement's terms are edited after one: the months are
// recomputed on the new terms, so a figure that used to sit exactly on a
// boundary no longer does. The months are still accrued whole — a month's
// income is earned whether or not part of it was collected early — while the
// cash collected is only what is genuinely still owed, so the two meet
// correctly on Accrued Income rather than collecting a slice of a month
// twice.
func selectionOf(months []ProfitScheduleMonth, period string, alreadyCollected float64) profitSelection {
	amount := 0.0
	for _, month := range months {
		amount = round2(amount + month.AmountReceivable)
	}
	if alreadyCollected > 0 {
		amount = round2(amount - alreadyCollected)
	}
	return profitSelection{Months: months, Amount: amount, Period: period}
}

// nextUnpushedMonth is the one elapsed month whose own amount receivable has
// not yet been pushed, in term order — the desk's own "push profit" button
// moves exactly this and nothing more, so a placement several months behind
// catches up one push at a time rather than in one lump covering a backlog.
//
// pushedToDate is the order's own running total so far. Assumes every push
// before this one also stopped at a month boundary — true as long as this
// is the only way profit is ever pushed one month at a time — so the
// months already covered by it align exactly with whole months in the
// schedule, and the first one that does not is the next to push.
func nextUnpushedMonth(months []ProfitScheduleMonth, pushedToDate float64) profitSelection {
	cumulative := 0.0
	for _, month := range months {
		if !month.Elapsed {
			break
		}
		before := cumulative
		cumulative = round2(cumulative + month.AmountReceivable)
		if cumulative > pushedToDate+pushTolerance {
			return selectionOf([]ProfitScheduleMonth{month}, month.Period,
				collectedWithin(pushedToDate, before))
		}
	}
	return profitSelection{}
}

// collectedWithin is how much of the month starting at a given cumulative
// point was already collected — nothing in the ordinary case, where a push
// stopped exactly on the boundary before it.
func collectedWithin(pushedToDate, cumulativeBefore float64) float64 {
	if overlap := round2(pushedToDate - cumulativeBefore); overlap > 0 {
		return overlap
	}
	return 0
}

// allUnpushedProfit is every elapsed month's amount receivable not yet
// pushed — the whole backlog in one selection. Used only when a placement is
// closing for good, at its own liquidation or the matured leg of a rollover:
// nothing may be left stranded once there is no order left open to push it
// from, so closing out pushes however many months that takes in one go,
// rather than one at a time like the desk's own button.
//
// Walks the same cumulative line nextUnpushedMonth does, so the two can never
// disagree about which months are still owed.
func allUnpushedProfit(months []ProfitScheduleMonth, pushedToDate float64) profitSelection {
	cumulative, alreadyCollected := 0.0, 0.0
	owed := make([]ProfitScheduleMonth, 0, len(months))
	for _, month := range months {
		if !month.Elapsed {
			break
		}
		before := cumulative
		cumulative = round2(cumulative + month.AmountReceivable)
		if cumulative > pushedToDate+pushTolerance {
			if len(owed) == 0 {
				alreadyCollected = collectedWithin(pushedToDate, before)
			}
			owed = append(owed, month)
		}
	}
	return selectionOf(owed, "", alreadyCollected)
}

// markPushedMonths sets Pushed on every month already covered by
// pushedToDate, on the same cumulative walk nextUnpushedMonth takes — so a
// screen reading Pushed off each row and a push actually made against the
// placement can never name a different month as next. Returns a new slice;
// the one passed in is left as it was.
func markPushedMonths(months []ProfitScheduleMonth, pushedToDate float64) []ProfitScheduleMonth {
	marked := make([]ProfitScheduleMonth, len(months))
	cumulative := 0.0
	for i, month := range months {
		if month.Elapsed {
			cumulative = round2(cumulative + month.AmountReceivable)
			month.Pushed = cumulative <= pushedToDate+pushTolerance
		}
		marked[i] = month
	}
	return marked
}

/* ---- Loading a placement ---- */

// scheduleOrderRow is one placement with the names its schedule is headed by.
type scheduleOrderRow struct {
	OrderID       string  `gorm:"column:order_id"`
	InstrumentID  string  `gorm:"column:instrument_id"`
	Counterparty  string  `gorm:"column:counterparty"`
	AssetClass    string  `gorm:"column:asset_class"`
	Currency      string  `gorm:"column:currency"`
	Amount        float64 `gorm:"column:amount"`
	PriceRate     float64 `gorm:"column:price_rate"`
	Status        string  `gorm:"column:status"`
	PlacementDate *string `gorm:"column:placement_date"`
	MaturityDate  *string `gorm:"column:maturity_date"`
	// The details bag comes back raw: this is a joined row rather than a
	// model, so the driver hands the jsonb column over without the order
	// model's own decoding.
	Details       []byte `gorm:"column:details"`
	PortfolioID   string `gorm:"column:portfolio_id"`
	PortfolioName string `gorm:"column:portfolio_name"`
	ClientID      string `gorm:"column:client_id"`
	Custodian     string `gorm:"column:custodian"`
	// How much of this placement's profit has already been pushed into
	// cash, in its own currency — see postFixedDepositProfitReceived in
	// orders.go, the one place that advances it.
	ProfitReceivedToDate float64 `gorm:"column:profit_received_to_date"`
	// How far the same profit has been accrued; see Order.ProfitAccruedToDate.
	ProfitAccruedToDate float64 `gorm:"column:profit_accrued_to_date"`
	// The mandate's own client-share override, where the portfolio carries
	// one — see scheduleFor, which prefers this over the asset class's
	// approved default.
	ManagementFeeClientSharePct *float64 `gorm:"column:management_fee_client_share_pct"`
}

// orderDetails decodes the raw bag, treating anything unreadable as empty:
// the terms fall back to the firm's, which is what a placement carrying no
// details of its own is worked out on anyway.
func (row scheduleOrderRow) orderDetails() models.OrderDetails {
	if len(row.Details) == 0 {
		return nil
	}
	var details models.OrderDetails
	if err := json.Unmarshal(row.Details, &details); err != nil {
		slog.Warn("Placement details could not be read; scheduling it on the firm's standard terms",
			"order", row.OrderID, "error", err)
		return nil
	}
	return details
}

const scheduleOrderSelect = "orders.id AS order_id, orders.instrument_id, orders.counterparty, " +
	"orders.asset_class, orders.currency, orders.amount, orders.price_rate, orders.status, " +
	"orders.placement_date, orders.maturity_date, orders.details, orders.profit_received_to_date, orders.profit_accrued_to_date, " +
	"portfolios.id AS portfolio_id, portfolios.name AS portfolio_name, portfolios.client_id, " +
	"COALESCE(NULLIF(portfolios.custodian, ''), 'Unassigned') AS custodian, " +
	"portfolios.management_fee_client_share_pct"

// resolveAsOf reads the caller's as-of date, defaulting to today. The date
// only decides which months count as already earned; it never changes the
// schedule itself.
func resolveAsOf(asOf string) (time.Time, error) {
	asOf = strings.TrimSpace(asOf)
	if asOf == "" {
		now := time.Now().UTC()
		return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC), nil
	}
	parsed, err := time.Parse(dateLayout, normaliseDate(asOf))
	if err != nil {
		return time.Time{}, BadRequest("as_of must be a date formatted YYYY-MM-DD")
	}
	return parsed, nil
}

// refuseFutureDate is the guard every manual cash-receipt date shares —
// PushFixedDepositProfit's own receivedOn, CollectSukukCoupon's and
// CollectAllSukukCoupons' collectedOn, RecordPrivateFinancingRepayment's own
// collectedOn. A date after today would let profit be received before it has
// actually fallen due, and post cash into a period that has not happened yet.
func refuseFutureDate(at time.Time) error {
	today := time.Now().UTC()
	todayMidnight := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, time.UTC)
	if at.After(todayMidnight) {
		return BadRequest("Profit cannot be received on a future date")
	}
	return nil
}

// scheduleFor works one loaded placement up into its schedule. Returns a
// service error the caller can pass straight back when the placement carries
// nothing to compute from.
func scheduleFor(row scheduleOrderRow, names map[string]string, rates map[string]float64, asOf time.Time) (*FixedDepositProfitSchedule, error) {
	if row.PlacementDate == nil || strings.TrimSpace(*row.PlacementDate) == "" {
		return nil, BadRequest("This placement carries no start date, so there is nothing to run a profit schedule from")
	}
	if row.MaturityDate == nil || strings.TrimSpace(*row.MaturityDate) == "" {
		return nil, BadRequest("This placement carries no maturity date, so its profit schedule has no end to run to")
	}
	start, err := time.Parse(dateLayout, normaliseDate(*row.PlacementDate))
	if err != nil {
		return nil, BadRequest("This placement's start date is not a date the schedule can be run from")
	}
	maturity, err := time.Parse(dateLayout, normaliseDate(*row.MaturityDate))
	if err != nil {
		return nil, BadRequest("This placement's maturity date is not a date the schedule can be run to")
	}
	if !maturity.After(start) {
		return nil, BadRequest("This placement matures on or before it starts, so there is no term to schedule")
	}
	if row.Amount <= 0 {
		return nil, BadRequest("This placement carries no principal, so there is no profit to schedule")
	}

	details := row.orderDetails()
	configured := configuredClientSharePctFor(row.AssetClass, row.PlacementDate)
	// The mandate's own split, where its portfolio carries one, stands over
	// the asset class's approved default — the floor a placement falls back
	// to when it states no split of its own is this mandate's, not the
	// asset class's, once the mandate has stated one. A placement's own
	// detail override, read inside termsFor below, still wins over both.
	if row.ManagementFeeClientSharePct != nil {
		configured = row.ManagementFeeClientSharePct
	}
	terms := termsFor(row.Currency, row.Custodian, configured, details)
	rate := round2(row.PriceRate)
	months := buildProfitMonths(row.Amount, rate, start, maturity, asOf, terms)
	months = markPushedMonths(months, row.ProfitReceivedToDate)
	months = markAccruedMonths(months, effectiveAccrued(row.ProfitAccruedToDate, row.ProfitReceivedToDate))
	total, earned := summariseMonths(months, 1)

	kesRate := 1.0
	if currency := strings.ToUpper(strings.TrimSpace(row.Currency)); currency != "" && currency != baseCurrency {
		if published, ok := rates[currency]; ok && published > 0 {
			kesRate = published
		}
	}

	return &FixedDepositProfitSchedule{
		OrderID:              row.OrderID,
		InstrumentID:         row.InstrumentID,
		Counterparty:         row.Counterparty,
		Bank:                 strings.TrimSpace(details["bank"]),
		PortfolioID:          row.PortfolioID,
		PortfolioName:        row.PortfolioName,
		ClientID:             row.ClientID,
		ClientName:           names[row.ClientID],
		Custodian:            row.Custodian,
		Currency:             row.Currency,
		Principal:            row.Amount,
		PrincipalKES:         round2(row.Amount * kesRate),
		KESRate:              kesRate,
		ProfitRate:           rate,
		PlacementDate:        start.Format(dateLayout),
		MaturityDate:         maturity.Format(dateLayout),
		Status:               row.Status,
		AsOf:                 asOf.Format(dateLayout),
		Terms:                terms,
		Months:               months,
		Total:                total,
		EarnedToDate:         earned,
		ProfitReceivedToDate: row.ProfitReceivedToDate,
		ProfitAccruedToDate:  effectiveAccrued(row.ProfitAccruedToDate, row.ProfitReceivedToDate),
	}, nil
}

// FixedDepositProfitScheduleFor is one placement's schedule, by order id.
func FixedDepositProfitScheduleFor(orderID, asOf string) (*FixedDepositProfitSchedule, error) {
	at, err := resolveAsOf(asOf)
	if err != nil {
		return nil, err
	}

	var rows []scheduleOrderRow
	err = DB.Table("orders").Select(scheduleOrderSelect).
		Joins("JOIN portfolios ON portfolios.id = orders.portfolio_id").
		Where("orders.id = ?", orderID).Scan(&rows).Error
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return nil, NotFound("Placement not found")
	}
	row := rows[0]
	if !strings.EqualFold(row.AssetClass, fixedDepositAssetClass) {
		return nil, BadRequest("Only a fixed deposit placement earns a profit schedule")
	}
	if row.Status == OrderRejected {
		return nil, BadRequest("This placement was rejected, so it never ran and earned nothing")
	}

	rates, err := kesRates()
	if err != nil {
		return nil, err
	}
	names, err := clientNameLookup()
	if err != nil {
		return nil, err
	}
	return scheduleFor(row, names, rates, at)
}

// scheduleScope narrows the placements a combined schedule is built from.
// Both blank is the whole book; a fund is scoped by the portfolios invested
// through it rather than by whoever the client of record is, since a fund's
// placements belong to its unit holders between them.
type scheduleScope struct {
	ClientID string
	FundID   string
}

// ClientFixedDepositProfitSchedule is every fixed deposit one client holds,
// each with its own schedule, and the months combined in shillings. Pass an
// empty client id for the whole book.
func ClientFixedDepositProfitSchedule(clientID, asOf string) (*ClientFixedDepositSchedule, error) {
	return fixedDepositProfitSchedule(scheduleScope{ClientID: strings.TrimSpace(clientID)}, asOf)
}

// FundFixedDepositProfitSchedule is every fixed deposit held through one
// fund — what the fund itself earned, before it is divided among the unit
// holders who own it.
func FundFixedDepositProfitSchedule(fundID, asOf string) (*ClientFixedDepositSchedule, error) {
	return fixedDepositProfitSchedule(scheduleScope{FundID: strings.TrimSpace(fundID)}, asOf)
}

// fixedDepositProfitSchedule builds the combined schedule over whichever
// placements the scope admits.
//
// A placement carrying no dates to run a schedule from is left out rather
// than failing the call: one incomplete order must not hide a client's other
// placements from them.
func fixedDepositProfitSchedule(scope scheduleScope, asOf string) (*ClientFixedDepositSchedule, error) {
	at, err := resolveAsOf(asOf)
	if err != nil {
		return nil, err
	}

	query := DB.Table("orders").Select(scheduleOrderSelect).
		Joins("JOIN portfolios ON portfolios.id = orders.portfolio_id").
		Where("orders.asset_class = ? AND orders.status = ?", fixedDepositAssetClass, OrderApproved)
	clientID := scope.ClientID
	if clientID != "" {
		query = query.Where("portfolios.client_id = ?", clientID)
	}
	if scope.FundID != "" {
		query = query.Where("portfolios.fund_id = ?", scope.FundID)
	}
	// Newest placement first, which is the order the register and the
	// by-placement list are read in. The months each schedule expands into
	// are keyed by period and sorted on their own, so this only decides the
	// order the placements themselves are listed in.
	var rows []scheduleOrderRow
	if err := query.Order("orders.placement_date DESC NULLS LAST, orders.created_at DESC").
		Scan(&rows).Error; err != nil {
		return nil, err
	}

	rates, err := kesRates()
	if err != nil {
		return nil, err
	}
	names, err := clientNameLookup()
	if err != nil {
		return nil, err
	}

	result := &ClientFixedDepositSchedule{
		ClientID:   clientID,
		ClientName: names[clientID],
		AssetClass: fixedDepositAssetClass,
		AsOf:       at.Format(dateLayout),
		Currency:   baseCurrency,
		Deposits:   make([]FixedDepositProfitSchedule, 0, len(rows)),
		Months:     []ProfitScheduleMonth{},
	}

	// Combined months, keyed by period so placements with different terms
	// still line up on the calendar.
	combined := map[string]*ProfitScheduleMonth{}
	currencies := map[string]bool{}
	for _, row := range rows {
		schedule, err := scheduleFor(row, names, rates, at)
		if err != nil {
			var incomplete *Error
			if errors.As(err, &incomplete) && incomplete.Status == http.StatusBadRequest {
				continue
			}
			return nil, err
		}
		result.Deposits = append(result.Deposits, *schedule)
		result.PrincipalKES += schedule.PrincipalKES
		currencies[strings.ToUpper(strings.TrimSpace(schedule.Currency))] = true

		for _, month := range schedule.Months {
			entry, ok := combined[month.Period]
			if !ok {
				entry = &ProfitScheduleMonth{
					Period: month.Period, Label: month.Label,
					Start: month.Start, End: month.End, Elapsed: month.Elapsed,
					Pushed: true, Accrued: true,
				}
				combined[month.Period] = entry
			}
			// The combined row spans every placement running that month, so
			// it opens on the earliest start and closes on the latest end,
			// and counts as earned only once every one of them has run —
			// and, the same way, as pushed only once every one of them has
			// had this month's profit credited.
			if month.Start < entry.Start {
				entry.Start = month.Start
			}
			if month.End > entry.End {
				entry.End = month.End
			}
			entry.Elapsed = entry.Elapsed && month.Elapsed
			entry.Pushed = entry.Pushed && month.Pushed
			entry.Accrued = entry.Accrued && month.Accrued
			// Days on a combined row is the longest any one placement was
			// held that month, not the sum: a client holding three deposits
			// through January held them for January, not for ninety days.
			longest := entry.Days
			addFigures(&entry.ProfitScheduleFigures, month.ProfitScheduleFigures, schedule.KESRate)
			if month.Days > longest {
				longest = month.Days
			}
			entry.Days = longest
		}
	}

	periods := make([]string, 0, len(combined))
	for period := range combined {
		periods = append(periods, period)
	}
	sort.Strings(periods)

	cumulative := 0.0
	cumulativeDays := 0
	for _, period := range periods {
		entry := combined[period]
		entry.ProfitScheduleFigures = roundFigures(entry.ProfitScheduleFigures)
		cumulative = round2(cumulative + entry.GrossProfit)
		entry.CumulativeGross = cumulative
		// Each month contributes the longest any one placement was held in
		// it, so the running count is calendar days under profit rather than
		// placement-days summed across holdings.
		cumulativeDays += entry.Days
		entry.CumulativeDays = cumulativeDays
		result.Months = append(result.Months, *entry)
		addFigures(&result.Total, entry.ProfitScheduleFigures, 1)
		if entry.Elapsed {
			addFigures(&result.EarnedToDate, entry.ProfitScheduleFigures, 1)
		}
	}
	// Days on the roll-up would only be a sum of unlike things; the months
	// themselves carry the day counts that mean something.
	result.Total.Days, result.EarnedToDate.Days = 0, 0
	result.Total = roundFigures(result.Total)
	result.EarnedToDate = roundFigures(result.EarnedToDate)
	result.PrincipalKES = round2(result.PrincipalKES)

	result.Currencies = make([]string, 0, len(currencies))
	for currency := range currencies {
		if currency != "" {
			result.Currencies = append(result.Currencies, currency)
		}
	}
	sort.Strings(result.Currencies)
	result.MixedCurrency = len(result.Currencies) > 1

	return result, nil
}

/* ---- Renegotiating a placement's own profit rate ---- */

// requireFixedDeposit loads an order and checks it is a fixed deposit — the
// one class whose profit rate a rollover-free rate change applies to.
func requireFixedDeposit(orderID string) (*models.Order, error) {
	order, err := getOrder(orderID)
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(order.AssetClass, fixedDepositAssetClass) {
		return nil, BadRequest("Only a fixed deposit placement carries a profit rate to renegotiate this way")
	}
	return order, nil
}

// AddFixedDepositRateChange renegotiates a placement's own profit rate from
// the month named onward — a monthly-rollover Wakala deposit can be
// repriced between legs without closing the placement out and raising a
// fresh one each time. Months before the change keep the rate they were
// struck at; see rateAt.
func AddFixedDepositRateChange(actor *models.User, orderID, effectiveFrom string, ratePct float64) (*models.Order, error) {
	order, err := requireFixedDeposit(orderID)
	if err != nil {
		return nil, err
	}
	if ratePct < 0 {
		return nil, BadRequest("The rate cannot be negative")
	}
	if order.Status != OrderApproved {
		return nil, Conflict("This placement is not open, so its rate no longer decides anything")
	}

	month, err := resolveShareChangeMonth(effectiveFrom)
	if err != nil {
		return nil, err
	}

	existing := parseFixedDepositRateChanges(order.Details[detailRateChanges])
	changes := make([]FixedDepositRateChange, 0, len(existing)+1)
	for _, change := range existing {
		if change.EffectiveFrom != month {
			changes = append(changes, change)
		}
	}
	changes = append(changes, FixedDepositRateChange{EffectiveFrom: month, RatePct: round2(ratePct)})
	sort.SliceStable(changes, func(i, j int) bool {
		return changes[i].EffectiveFrom < changes[j].EffectiveFrom
	})

	details := order.Details
	if details == nil {
		details = models.OrderDetails{}
	}
	details[detailRateChanges] = encodeFixedDepositRateChanges(changes)

	if err := DB.Model(&models.Order{}).Where("id = ?", order.ID).
		Update("details", details).Error; err != nil {
		return nil, err
	}
	order.Details = details

	previous := rateAt(round2(order.PriceRate), existing, month)
	RecordOrderAudit(actor, "Renegotiated deposit profit rate", order.ID, placementLabel(*order),
		fmt.Sprintf("%.2f%% → %.2f%%, effective %s; months before then keep the rate they were struck at",
			previous, round2(ratePct), month))
	return order, nil
}

// CorrectFixedDepositRate fixes the rate the placement was raised at in the
// first place — not a renegotiation from some month onward, but the figure
// being wrong from day one, the way a unit mismatch at cutover (a fraction
// typed where the field wants a percentage, say) leaves every month since
// under-accrued. UpdateOrder refuses this once anything has posted, on
// purpose — see orderFinancialTermsChanged — because an ordinary edit has no
// way to tell "this was always wrong" from "renegotiate from here on", and
// silently moving a rate that real cash has already been pushed against is
// exactly the history-rewriting this system otherwise never allows. This is
// the deliberate, audited exception: it requires a reason, and it never
// touches a ledger row already posted — see correctPlacementRateAndAccrue,
// which recomputes the schedule at the corrected rate and accrues the catch-up
// immediately (no cash moves; that still waits for the next push). Refused
// outright once a dated rate change is already on file — the two would fight
// over which rate a given month runs at, and a placement needing both is not
// what this is for.
func CorrectFixedDepositRate(actor *models.User, orderID string, newRatePct float64, reason string) (*models.Order, error) {
	order, err := requireFixedDeposit(orderID)
	if err != nil {
		return nil, err
	}
	if len(parseFixedDepositRateChanges(order.Details[detailRateChanges])) > 0 {
		return nil, Conflict("This placement already carries a dated rate change — remove it first, " +
			"or use a dated rate change instead of correcting the placement's own rate")
	}
	return correctPlacementRateAndAccrue(actor, order, newRatePct, reason, "Corrected deposit profit rate (data-entry fix)")
}

// RemoveFixedDepositRateChange drops one dated rate change, reverting that
// month onward to whatever rate was in force immediately before it.
func RemoveFixedDepositRateChange(actor *models.User, orderID, month string) (*models.Order, error) {
	order, err := requireFixedDeposit(orderID)
	if err != nil {
		return nil, err
	}

	existing := parseFixedDepositRateChanges(order.Details[detailRateChanges])
	changes := make([]FixedDepositRateChange, 0, len(existing))
	removed := false
	for _, change := range existing {
		if change.EffectiveFrom == month {
			removed = true
			continue
		}
		changes = append(changes, change)
	}
	if !removed {
		return nil, NotFound("No rate change is on file for that month")
	}

	details := order.Details
	if details == nil {
		details = models.OrderDetails{}
	}
	details[detailRateChanges] = encodeFixedDepositRateChanges(changes)

	if err := DB.Model(&models.Order{}).Where("id = ?", order.ID).
		Update("details", details).Error; err != nil {
		return nil, err
	}
	order.Details = details

	RecordOrderAudit(actor, "Removed a deposit rate change", order.ID, placementLabel(*order),
		fmt.Sprintf("the %s change; that month onward now reverts to the rate in force before it", month))
	return order, nil
}

/* ---- Renegotiating a placement's own client/bank split ---- */

// AddFixedDepositShareChange renegotiates a placement's own client/bank
// split from the month named onward — the same dated-change pattern this
// placement's own rate uses (AddFixedDepositRateChange) and a facility's
// profit split uses (UpdatePrivateFinancingSplit). Months before the change
// keep the split they were struck at; see fixedDepositShareAt. Nothing
// already scheduled or posted is restated.
func AddFixedDepositShareChange(actor *models.User, orderID, effectiveFrom string, clientSharePct float64) (*models.Order, error) {
	order, err := requireFixedDeposit(orderID)
	if err != nil {
		return nil, err
	}
	if clientSharePct < 0 || clientSharePct > 100 {
		return nil, BadRequest("The client's share must be between 0 and 100 per cent")
	}
	if order.Status != OrderApproved {
		return nil, Conflict("This placement is not open, so its split no longer decides anything")
	}

	month, err := resolveShareChangeMonth(effectiveFrom)
	if err != nil {
		return nil, err
	}

	existing := parseShareChanges(order.Details[detailShareChanges])
	changes := make([]PrivateFinancingShareChange, 0, len(existing)+1)
	for _, change := range existing {
		if change.EffectiveFrom != month {
			changes = append(changes, change)
		}
	}
	changes = append(changes, PrivateFinancingShareChange{
		EffectiveFrom:  month,
		ClientSharePct: round2(clientSharePct),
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

	// What the placement was dividing on immediately before the change takes
	// effect — the figure the desk is actually moving away from, which on a
	// placement renegotiated before is not necessarily its base split.
	previous := fixedDepositShareAt(DefaultClientSharePct, existing, month)
	if configured := configuredClientSharePctFor(order.AssetClass, order.PlacementDate); configured != nil {
		previous = fixedDepositShareAt(*configured, existing, month)
	}
	if raw := strings.TrimSpace(order.Details[detailClientSharePct]); raw != "" {
		if value, err := strconv.ParseFloat(strings.TrimSuffix(raw, "%"), 64); err == nil && value >= 0 && value <= 100 {
			previous = fixedDepositShareAt(value, existing, month)
		}
	}

	RecordOrderAudit(actor, "Renegotiated deposit profit split", order.ID, placementLabel(*order),
		fmt.Sprintf("client share %.2f%% → %.2f%%, effective %s; months before then keep their original split",
			previous, round2(clientSharePct), month))
	return order, nil
}

// RemoveFixedDepositShareChange drops one dated split change, reverting that
// month onward to whatever split was in force immediately before it.
func RemoveFixedDepositShareChange(actor *models.User, orderID, month string) (*models.Order, error) {
	order, err := requireFixedDeposit(orderID)
	if err != nil {
		return nil, err
	}

	existing := parseShareChanges(order.Details[detailShareChanges])
	changes := make([]PrivateFinancingShareChange, 0, len(existing))
	removed := false
	for _, change := range existing {
		if change.EffectiveFrom == month {
			removed = true
			continue
		}
		changes = append(changes, change)
	}
	if !removed {
		return nil, NotFound("No split change is on file for that month")
	}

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

	RecordOrderAudit(actor, "Removed a deposit split change", order.ID, placementLabel(*order),
		fmt.Sprintf("the %s change; that month onward now reverts to the split in force before it", month))
	return order, nil
}
