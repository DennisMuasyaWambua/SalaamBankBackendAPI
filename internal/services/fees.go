package services

// Management fees: what the firm charges for running a mandate, accrued day
// by day so it is a liability of the portfolio as it is earned rather than a
// surprise when the invoice is raised.
//
// Three rules, and each one is the fix for a way fee accruals go wrong.
//
// Terms are resolved *per day*, not per run. A fee schedule that changes on
// 1 November must not touch an accrual for 31 October — the service charged
// that day was charged under the terms in force that day, and a run on
// 5 November that re-read "the current terms" would silently restate it. So
// the engine walks the days and asks which terms were in force on each.
//
// The posting is the delta of the rounded cumulative, never a rounded daily
// figure. A fee of 3,055.54191609 a day, rounded daily and summed over a
// year, drifts from the year's fee by the sum of 365 roundings. Accruing
// cumulatively and posting the difference puts the drift at nothing.
//
// And the period's terms are frozen when it opens. A mid-period rate change
// opens a new period rather than restating the days already accrued into the
// one running.

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"
	"fundmanagementbackend/internal/money"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// bpsDenominator is 10,000: a basis point is one hundredth of one percent.
// Kept as a named constant and divided last, so 125 bps on a nine-figure NAV
// never passes through a rounded 0.0125.
var bpsDenominator = money.NumericFromInt(10000)

/* ---- The terms --------------------------------------------------------- */

// FeeTermsInput is one fee schedule.
type FeeTermsInput struct {
	Scope       string  `json:"scope"`
	PortfolioID *string `json:"portfolio_id"`
	FundID      *string `json:"fund_id"`

	FeeType            string `json:"fee_type"`
	FeeBase            string `json:"fee_base"`
	AnnualRateBps      *int   `json:"annual_rate_bps"`
	DayCountConvention string `json:"day_count_convention"`
	AccrualFrequency   string `json:"accrual_frequency"`
	InvoiceFrequency   string `json:"invoice_frequency"`
	HurdleRateBps      *int   `json:"hurdle_rate_bps"`
	HighWaterMark      bool   `json:"high_water_mark"`
	EffectiveFrom      string `json:"effective_from"`
	Notes              string `json:"notes"`

	Tiers []FeeTierInput `json:"tiers"`
}

// FeeTierInput is one band of a tiered schedule.
type FeeTierInput struct {
	TierNo     int    `json:"tier_no"`
	LowerBound string `json:"lower_bound"`
	UpperBound string `json:"upper_bound"`
	RateBps    int    `json:"rate_bps"`
}

// SetFeeTerms opens a new schedule and closes whatever it replaces.
//
// Never an edit. A fee charged last month was charged under the terms in
// force then, and amending the row would restate every accrual already
// posted under it — so the old row is closed the day before the new one
// starts and both stay on file.
func SetFeeTerms(actor *models.User, input FeeTermsInput) (*models.MandateFeeTerms, error) {
	scope := strings.ToUpper(strings.TrimSpace(input.Scope))
	if scope == "" {
		scope = models.FeeScopeFirm
	}

	terms := models.MandateFeeTerms{
		ID: uuid.NewString(), Scope: scope,
		FeeType:          strings.ToUpper(strings.TrimSpace(input.FeeType)),
		FeeBase:          strings.ToUpper(strings.TrimSpace(input.FeeBase)),
		AnnualRateBps:    input.AnnualRateBps,
		AccrualFrequency: orDefault(strings.ToUpper(input.AccrualFrequency), models.FeeAccrualDaily),
		InvoiceFrequency: orDefault(strings.ToUpper(input.InvoiceFrequency), "MONTHLY"),
		HurdleRateBps:    input.HurdleRateBps,
		HighWaterMark:    input.HighWaterMark,
		Notes:            strings.TrimSpace(input.Notes),
		CreatedByUserID:  actor.ID, CreatedByName: actor.Name,
	}
	if terms.FeeType == "" {
		terms.FeeType = models.FeeTypeManagement
	}
	if terms.FeeBase == "" {
		terms.FeeBase = models.FeeBaseAverageDailyNAV
	}

	switch terms.FeeType {
	case models.FeeTypeManagement, models.FeeTypePerformance, models.FeeTypeAdmin:
	default:
		return nil, BadRequest("A fee is MANAGEMENT, PERFORMANCE or ADMIN")
	}
	switch terms.FeeBase {
	case models.FeeBaseClosingNAV, models.FeeBaseAverageDailyNAV, models.FeeBaseCommitted:
	default:
		return nil, BadRequest("A fee is charged on the closing NAV, the average daily NAV, " +
			"or committed capital")
	}

	// The convention is required, not defaulted. A year's fee on ACT/360 is
	// 1.4% more than on ACT/365, and guessing which was agreed is not the
	// engine's call to make.
	terms.DayCountConvention = strings.ToUpper(strings.TrimSpace(input.DayCountConvention))
	if !ValidDayCount(terms.DayCountConvention) {
		return nil, BadRequest(
			"Say which day-count convention the fee is accrued on: ACT_365, ACT_360, " +
				"D30_360 or ACT_ACT")
	}

	switch scope {
	case models.FeeScopeFirm:
		// Nothing to name: this is the default every mandate falls back to.
	case models.FeeScopeFund:
		if input.FundID == nil || strings.TrimSpace(*input.FundID) == "" {
			return nil, BadRequest("A fund-scoped fee has to name the fund")
		}
		terms.FundID = input.FundID
	case models.FeeScopePortfolio:
		if input.PortfolioID == nil || strings.TrimSpace(*input.PortfolioID) == "" {
			return nil, BadRequest("A portfolio-scoped fee has to name the portfolio")
		}
		if _, err := getPortfolioRow(*input.PortfolioID); err != nil {
			return nil, err
		}
		terms.PortfolioID = input.PortfolioID
	default:
		return nil, BadRequest("A fee schedule is scoped FIRM, FUND or PORTFOLIO")
	}

	effectiveFrom, err := requireDate(input.EffectiveFrom, "effective_from")
	if err != nil {
		return nil, err
	}
	terms.EffectiveFrom = effectiveFrom

	tiers, err := buildFeeTiers(terms.ID, input.Tiers)
	if err != nil {
		return nil, err
	}
	// One or the other has to say what the rate is.
	if len(tiers) == 0 && (terms.AnnualRateBps == nil || *terms.AnnualRateBps <= 0) {
		return nil, BadRequest("Give the fee a rate in basis points, or a set of tiers")
	}
	if terms.AnnualRateBps != nil && *terms.AnnualRateBps > 1000 {
		// 10% a year. Not impossible, but far enough outside a management
		// fee that it is much more likely somebody typed a percentage where
		// basis points were asked for.
		return nil, BadRequest(fmt.Sprintf(
			"%d basis points is %.2f%% a year — if that is meant, say so in the notes; "+
				"otherwise 125 bps is 1.25%%",
			*terms.AnnualRateBps, float64(*terms.AnnualRateBps)/100))
	}

	previous, err := previousTermsToClose(terms, effectiveFrom)
	if err != nil {
		return nil, err
	}

	err = DB.Transaction(func(tx *gorm.DB) error {
		if previous != nil {
			closeOn, err := dayBefore(effectiveFrom)
			if err != nil {
				return err
			}
			if err := tx.Model(&models.MandateFeeTerms{}).Where("id = ?", previous.ID).
				Updates(map[string]any{"effective_to": closeOn, "updated_at": time.Now()}).Error; err != nil {
				return err
			}
		}
		if err := tx.Create(&terms).Error; err != nil {
			return err
		}
		for _, tier := range tiers {
			row := tier
			if err := tx.Create(&row).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	RecordAuditChange(actor, AuditModuleAccounting, "Set fee terms",
		feeTermsLabel(terms), "annual_rate_bps",
		previousRateLabel(previous), rateLabel(terms.AnnualRateBps, len(tiers)))
	return &terms, nil
}

// ListFeeTerms is the schedules on file, the most recently effective first.
func ListFeeTerms(scope, portfolioID, fundID string) ([]models.MandateFeeTerms, error) {
	query := DB.Preload("Tiers").Order("effective_from DESC, scope")
	if scope = strings.ToUpper(strings.TrimSpace(scope)); scope != "" {
		query = query.Where("scope = ?", scope)
	}
	if strings.TrimSpace(portfolioID) != "" {
		query = query.Where("portfolio_id = ?", portfolioID)
	}
	if strings.TrimSpace(fundID) != "" {
		query = query.Where("fund_id = ?", fundID)
	}
	var terms []models.MandateFeeTerms
	err := query.Limit(200).Find(&terms).Error
	return terms, err
}

// FeeTermsInForce is the schedule that applied to a portfolio on a date.
//
// Most specific wins: the portfolio's own terms, then its fund's, then the
// firm's default. This is the same resolution order the IPS, the asset-class
// universe and the risk-appetite limits already use, and it is what lets the
// firm set one schedule and vary it where a client negotiated something else.
func FeeTermsInForce(portfolioID, feeType, on string) (*models.MandateFeeTerms, error) {
	on = normaliseDate(on)
	feeType = strings.ToUpper(strings.TrimSpace(feeType))
	if feeType == "" {
		feeType = models.FeeTypeManagement
	}

	portfolio, err := getPortfolioRow(portfolioID)
	if err != nil {
		return nil, err
	}

	// Each candidate in order of specificity. The first that has terms in
	// force on the date wins; a portfolio with its own schedule never falls
	// through to the firm's.
	type candidate struct {
		scope string
		id    *string
		field string
	}
	candidates := []candidate{
		{models.FeeScopePortfolio, &portfolio.ID, "portfolio_id"},
	}
	if portfolio.FundID != nil && *portfolio.FundID != "" {
		candidates = append(candidates, candidate{models.FeeScopeFund, portfolio.FundID, "fund_id"})
	}
	candidates = append(candidates, candidate{models.FeeScopeFirm, nil, ""})

	for _, option := range candidates {
		query := DB.Preload("Tiers").
			Where(`scope = ? AND fee_type = ? AND effective_from <= ?
			       AND (effective_to IS NULL OR effective_to >= ?)`,
				option.scope, feeType, on, on)
		if option.id != nil {
			query = query.Where(option.field+" = ?", *option.id)
		}
		var terms models.MandateFeeTerms
		err := query.Order("effective_from DESC").First(&terms).Error
		if err == nil {
			return &terms, nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
	}
	return nil, NotFound(fmt.Sprintf(
		"No %s fee terms were in force on %s for that portfolio, and the firm has no default",
		strings.ToLower(feeType), on))
}

/* ---- Accruing ---------------------------------------------------------- */

// FeeAccrualRunInput is one accrual run.
type FeeAccrualRunInput struct {
	AsOf         string   `json:"as_of"`
	PortfolioIDs []string `json:"portfolio_ids"`
	FeeType      string   `json:"fee_type"`
	// Nothing is posted unless this is set, so the figures can be read before
	// anything reaches the ledger.
	Commit bool `json:"commit"`
}

// FeeAccrualResult is one portfolio's accrual.
type FeeAccrualResult struct {
	PortfolioID   string `json:"portfolio_id"`
	PortfolioName string `json:"portfolio_name,omitempty"`
	FeeType       string `json:"fee_type"`
	PeriodStart   string `json:"period_start"`
	PeriodEnd     string `json:"period_end"`
	AccruedFrom   string `json:"accrued_from"`
	AccruedTo     string `json:"accrued_to"`
	Days          int    `json:"days"`
	RateBps       int    `json:"annual_rate_bps"`
	Convention    string `json:"day_count_convention"`
	FeeBase       string `json:"fee_base"`
	// The base the last day was charged on, so a reader can check the
	// arithmetic against the valuation.
	LastBase string `json:"last_base"`
	// What the period has earned in total, and what this run posted.
	Cumulative string `json:"cumulative"`
	Delta      string `json:"delta"`
	Reference  string `json:"reference,omitempty"`
	Problem    string `json:"problem,omitempty"`
}

// FeeAccrualRunReport is what a run did, or would do.
type FeeAccrualRunReport struct {
	AsOf       string             `json:"as_of"`
	Committed  bool               `json:"committed"`
	RanAt      time.Time          `json:"ran_at"`
	Portfolios int                `json:"portfolios"`
	Posted     int                `json:"posted"`
	Nothing    int                `json:"nothing_to_accrue"`
	Skipped    int                `json:"skipped"`
	Accruals   []FeeAccrualResult `json:"accruals"`
}

// RunFeeAccrual accrues the management fee to a date.
//
// Walks the days rather than taking the period in one step, because the terms
// and the NAV both change daily and the fee is the sum over days of what each
// day earned.
func RunFeeAccrual(maker, checker *models.User, input FeeAccrualRunInput) (*FeeAccrualRunReport, error) {
	if input.Commit && (maker == nil || checker == nil || maker.ID == checker.ID) {
		return nil, Forbidden("Posting a fee accrual needs a maker and a different checker")
	}

	asOf, err := requireDate(input.AsOf, "as_of")
	if err != nil {
		return nil, err
	}
	if asOf > time.Now().Format(dateLayout) {
		return nil, BadRequest("A fee cannot be accrued for a date that has not happened")
	}
	feeType := strings.ToUpper(strings.TrimSpace(input.FeeType))
	if feeType == "" {
		feeType = models.FeeTypeManagement
	}

	portfolioIDs := input.PortfolioIDs
	if len(portfolioIDs) == 0 {
		if portfolioIDs, err = portfoliosWithLedgerActivity(asOf); err != nil {
			return nil, err
		}
	}

	report := &FeeAccrualRunReport{
		AsOf: asOf, Committed: input.Commit, RanAt: time.Now(),
		Portfolios: len(portfolioIDs),
	}

	for _, portfolioID := range portfolioIDs {
		result, err := accrueFeeForPortfolio(maker, checker, portfolioID, feeType, asOf, input.Commit)
		if err != nil {
			report.Skipped++
			report.Accruals = append(report.Accruals, FeeAccrualResult{
				PortfolioID: portfolioID, FeeType: feeType, Problem: err.Error(),
			})
			continue
		}
		if result.Delta == "" || result.Delta == "0.00" {
			report.Nothing++
		} else if input.Commit {
			report.Posted++
		}
		report.Accruals = append(report.Accruals, *result)
	}

	if input.Commit && report.Posted > 0 {
		RecordAudit(maker, AuditModuleAccounting, "Accrued fees to the ledger",
			fmt.Sprintf("%d portfolios to %s", report.Posted, asOf),
			fmt.Sprintf("Checked by %s", checker.Name))
	}
	return report, nil
}

func accrueFeeForPortfolio(maker, checker *models.User, portfolioID, feeType, asOf string, commit bool) (
	*FeeAccrualResult, error) {

	portfolio, err := getPortfolioRow(portfolioID)
	if err != nil {
		return nil, err
	}
	currency := strings.ToUpper(strings.TrimSpace(portfolio.Currency))
	if currency == "" {
		currency = valuationBaseCurrency
	}

	asOfDate, err := time.Parse(dateLayout, asOf)
	if err != nil {
		return nil, BadRequest("as_of must be a date formatted YYYY-MM-DD")
	}
	periodStart, periodEnd := invoicePeriodFor(asOfDate)

	state, err := loadOrOpenFeeState(portfolioID, feeType, currency, periodStart, periodEnd, asOf)
	if err != nil {
		return nil, err
	}

	result := &FeeAccrualResult{
		PortfolioID: portfolioID, PortfolioName: portfolio.Name, FeeType: feeType,
		PeriodStart: state.PeriodStart, PeriodEnd: state.PeriodEnd,
		RateBps: state.AnnualRateBps, Convention: state.Convention, FeeBase: state.FeeBase,
	}

	// Walk from the day after the last one accrued, through the as-at date.
	from, err := time.Parse(dateLayout, state.AccruedTo)
	if err != nil {
		return nil, err
	}
	cursor := from.AddDate(0, 0, 1)
	if cursor.After(asOfDate) {
		// Already accrued to here. Not an error — a run repeated on the same
		// day must do nothing rather than accrue the day twice.
		result.AccruedTo = state.AccruedTo
		result.Cumulative = state.CumulativePosted.StringFixed(money.PresentScale)
		result.Delta = "0.00"
		return result, nil
	}
	result.AccruedFrom = cursor.Format(dateLayout)

	exact := state.CumulativeExact
	days := 0
	lastBase := money.Numeric{}

	for ; !cursor.After(asOfDate); cursor = cursor.AddDate(0, 0, 1) {
		day := cursor.Format(dateLayout)

		// The terms as they stood on *that* day. A schedule effective
		// tomorrow does not touch today's accrual.
		terms, err := FeeTermsInForce(portfolioID, feeType, day)
		if err != nil {
			return nil, err
		}
		base, err := feeBaseFor(portfolioID, day, terms.FeeBase)
		if err != nil {
			return nil, err
		}
		if base.IsZero() {
			// Nothing to charge a fee on. The day still counts as accrued, so
			// a portfolio that was empty on Monday is not charged for Monday
			// again on Tuesday.
			days++
			lastBase = base
			continue
		}
		lastBase = base

		// One day of the year, on the convention the terms name. The
		// fraction is deferred rather than evaluated — see day_count.go.
		fraction := YearFractionFor(terms.DayCountConvention,
			cursor.AddDate(0, 0, -1), cursor)

		rate, err := rateForBase(terms, base)
		if err != nil {
			return nil, err
		}
		// base × bps ÷ 10,000 × days ÷ denominator, all at the calculation
		// scale, divided last.
		annual, err := base.ProRate(rate, bpsDenominator)
		if err != nil {
			return nil, err
		}
		dayAmount, err := annual.ProRate(fraction.Numerator, fraction.Denominator)
		if err != nil {
			return nil, err
		}
		exact = exact.Add(dayAmount)
		days++
	}

	cumulative := exact.Money()
	delta := cumulative.Sub(state.CumulativePosted)

	result.AccruedTo = asOf
	result.Days = days
	result.LastBase = lastBase.StringFixed(money.PresentScale)
	result.Cumulative = cumulative.StringFixed(money.PresentScale)
	result.Delta = delta.StringFixed(money.PresentScale)

	if !commit || delta.IsZero() {
		return result, nil
	}

	// A fee accrual that has gone backwards means the base was restated
	// downwards mid-period — a superseded valuation, usually. Refused rather
	// than posted as a negative fee: the period should be closed and reopened
	// on the corrected figures, which is a decision rather than a side effect.
	if delta.IsNegative() {
		return nil, Conflict(fmt.Sprintf(
			"the fee accrued for %s has gone backwards by %s; close the period and reopen it",
			portfolio.Name, delta.Abs().StringFixed(money.PresentScale)))
	}

	lines := []ledgerLine{
		{
			AccountCode: AccClientFeeExpense, AccountRole: models.RoleExpense,
			Side: models.SideDebit, ValueDate: asOf,
			Currency: currency, Amount: delta, FXRate: money.NumericFromInt(1),
		},
		{
			AccountCode: AccClientFeePayable, AccountRole: models.RoleAccruedExpense,
			Side: models.SideCredit, ValueDate: asOf,
			Currency: currency, Amount: delta, FXRate: money.NumericFromInt(1),
		},
	}

	key := fmt.Sprintf("fee:%s:%s:%s", portfolioID, feeType, asOf)
	err = withLedgerTransaction(func(tx *gorm.DB) error {
		posted, err := postLedgerTransaction(tx, maker, checker, PostLedgerInput{
			TransactionType: models.LedgerFeeAccrual,
			PortfolioID:     portfolioID,
			BaseCurrency:    currency,
			TradeDate:       asOf,
			SettlementDate:  asOf,
			Narration: fmt.Sprintf("%s fee accrued to %s (%d bps, %s, %d days on %s)",
				strings.ToLower(feeType), asOf, state.AnnualRateBps,
				state.Convention, days, strings.ToLower(strings.ReplaceAll(state.FeeBase, "_", " "))),
			IdempotencyKey: &key,
			SourceSystem:   "FEE_ACCRUAL",
			Lines:          lines,
		})
		if err != nil {
			return err
		}
		result.Reference = posted.Reference

		state.CumulativePosted = cumulative
		state.CumulativeExact = exact
		state.AccruedTo = asOf
		state.UpdatedAt = time.Now()
		return tx.Save(state).Error
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// AccruedFeePayable is what the portfolio owes in fees and has not been
// invoiced for — read off the ledger, so a valuation is after exactly what
// the book says is owed rather than after what the engine thinks should have
// been accrued.
func AccruedFeePayable(portfolioID, asOf string) (money.Numeric, error) {
	var total string
	err := DB.Raw(`
		SELECT COALESCE(SUM(CASE WHEN side = 'CREDIT' THEN base_amount
		                         ELSE -base_amount END), 0)::text
		  FROM transaction_lines
		 WHERE portfolio_id = ? AND account_code = ? AND value_date <= ?`,
		portfolioID, AccClientFeePayable, normaliseDate(asOf)).Scan(&total).Error
	if err != nil {
		return money.Numeric{}, err
	}
	return money.NumericFromString(total)
}

// ListFeeAccrualState is the running accruals, for the screen that has to
// show what is sitting on the payable and why.
func ListFeeAccrualState(portfolioID string) ([]models.FeeAccrualState, error) {
	query := DB.Order("period_start DESC, fee_type")
	if strings.TrimSpace(portfolioID) != "" {
		query = query.Where("portfolio_id = ?", portfolioID)
	}
	var states []models.FeeAccrualState
	err := query.Limit(500).Find(&states).Error
	return states, err
}

/* ---- internals -------------------------------------------------------- */

// feeBaseFor is what the day's fee is charged on.
//
// Read off the valuation for that day, which is the figure the client was
// shown — and *before* the fee accrual, because charging a fee on a NAV that
// is already net of the fee would compound it against the client.
func feeBaseFor(portfolioID, day, feeBase string) (money.Numeric, error) {
	switch strings.ToUpper(strings.TrimSpace(feeBase)) {
	case models.FeeBaseCommitted:
		// Committed capital is what the client undertook to place, not what
		// is invested. Taken off the portfolio's own figure.
		portfolio, err := getPortfolioRow(portfolioID)
		if err != nil {
			return money.Numeric{}, err
		}
		return money.NumericFromFloat(portfolio.PlacementAmount), nil
	default:
		// CLOSING_NAV and AVERAGE_DAILY_NAV both read that day's NAV. They
		// differ only in what the period's total means: a closing-NAV fee
		// charges one day's NAV for the whole period, an average-daily fee
		// charges each day its own — and since this engine accrues daily, the
		// average falls out of the arithmetic rather than needing an average
		// to be computed.
		valuation, err := LatestPortfolioValuation(portfolioID, day)
		if err != nil {
			var serviceError *Error
			if errors.As(err, &serviceError) && serviceError.Status == http.StatusNotFound {
				// No valuation yet for that day. Not an error: the fee for a
				// day nobody has valued cannot be worked out, and accruing it
				// on a guess would be worse than accruing nothing.
				return money.Numeric{}, nil
			}
			return money.Numeric{}, err
		}
		// Gross of the fee already accrued, which is the base the fee is
		// agreed on.
		return valuation.NetAssetValue.Add(valuation.AccruedFees), nil
	}
}

// rateForBase is the annual rate in basis points, flat or tiered.
//
// Where tiers exist they replace the flat rate, and the fee is the sum over
// the bands the base actually reaches — not the rate of the band it lands in.
// On a base of 600 million against bands at 500 million the two readings
// differ by real money, and the first is what a tiered schedule means.
func rateForBase(terms *models.MandateFeeTerms, base money.Numeric) (money.Numeric, error) {
	if len(terms.Tiers) == 0 {
		if terms.AnnualRateBps == nil {
			return money.Numeric{}, Conflict(
				"those fee terms have neither a rate nor any tiers")
		}
		return money.NumericFromInt(int64(*terms.AnnualRateBps)), nil
	}

	// The blended rate: each band's own rate weighted by how much of the base
	// falls in it. Expressed as a rate rather than an amount so the rest of
	// the arithmetic — the day fraction, the rounding — stays in one place.
	weighted := money.Numeric{}
	for _, tier := range terms.Tiers {
		lower := tier.LowerBound
		if base.LessThan(lower) || base.Equal(lower) {
			continue
		}
		upper := base
		if tier.UpperBound != nil && tier.UpperBound.LessThan(base) {
			upper = *tier.UpperBound
		}
		slice := upper.Sub(lower)
		if !slice.IsPositive() {
			continue
		}
		weighted = weighted.Add(slice.Mul(money.NumericFromInt(int64(tier.RateBps))))
	}
	if weighted.IsZero() {
		return money.Numeric{}, nil
	}
	return weighted.Div(base)
}

// loadOrOpenFeeState finds the period's state or opens it, freezing the terms
// in force at the open.
func loadOrOpenFeeState(portfolioID, feeType, currency, periodStart, periodEnd, asOf string) (
	*models.FeeAccrualState, error) {

	var state models.FeeAccrualState
	err := DB.Where("portfolio_id = ? AND fee_type = ? AND period_start = ?",
		portfolioID, feeType, periodStart).First(&state).Error
	if err == nil {
		return &state, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}

	terms, err := FeeTermsInForce(portfolioID, feeType, periodStart)
	if err != nil {
		return nil, err
	}
	rate := 0
	if terms.AnnualRateBps != nil {
		rate = *terms.AnnualRateBps
	}

	// Accrued to the day before the period opens, so the first run accrues
	// the period's first day rather than skipping it.
	accruedTo, err := dayBefore(periodStart)
	if err != nil {
		return nil, err
	}

	state = models.FeeAccrualState{
		PortfolioID: portfolioID, FeeType: feeType,
		PeriodStart: periodStart, PeriodEnd: periodEnd,
		Currency: currency, AccruedTo: accruedTo,
		FeeTermsID: terms.ID, AnnualRateBps: rate,
		Convention: terms.DayCountConvention, FeeBase: terms.FeeBase,
		UpdatedAt: time.Now(),
	}
	if err := DB.Create(&state).Error; err != nil {
		return nil, err
	}
	return &state, nil
}

// invoicePeriodFor is the calendar month the date falls in, which is how the
// firm invoices.
func invoicePeriodFor(asOf time.Time) (start, end string) {
	first := time.Date(asOf.Year(), asOf.Month(), 1, 0, 0, 0, 0, time.UTC)
	last := first.AddDate(0, 1, -1)
	return first.Format(dateLayout), last.Format(dateLayout)
}

func buildFeeTiers(feeTermsID string, inputs []FeeTierInput) ([]models.MandateFeeTier, error) {
	if len(inputs) == 0 {
		return nil, nil
	}
	tiers := make([]models.MandateFeeTier, 0, len(inputs))
	for index, input := range inputs {
		lower, err := money.NumericFromString(orDefault(input.LowerBound, "0"))
		if err != nil {
			return nil, BadRequest("A tier's lower bound must be a decimal number")
		}
		if lower.IsNegative() {
			return nil, BadRequest("A tier's lower bound cannot be negative")
		}
		tier := models.MandateFeeTier{
			FeeTermsID: feeTermsID, TierNo: index + 1,
			LowerBound: lower, RateBps: input.RateBps,
		}
		if strings.TrimSpace(input.UpperBound) != "" {
			upper, err := money.NumericFromString(input.UpperBound)
			if err != nil {
				return nil, BadRequest("A tier's upper bound must be a decimal number")
			}
			if !upper.GreaterThan(lower) {
				return nil, BadRequest("A tier's upper bound has to be above its lower bound")
			}
			tier.UpperBound = &upper
		}
		if input.RateBps < 0 || input.RateBps > 1000 {
			return nil, BadRequest("A tier's rate runs from 0 to 1,000 basis points")
		}
		tiers = append(tiers, tier)
	}
	// Bands have to meet exactly. A gap would charge nothing on the base that
	// falls in it, and an overlap would charge twice.
	for index := 1; index < len(tiers); index++ {
		previous := tiers[index-1]
		if previous.UpperBound == nil {
			return nil, BadRequest("Only the top tier may be open-ended")
		}
		if !previous.UpperBound.Equal(tiers[index].LowerBound) {
			return nil, BadRequest(
				"The tiers have to meet exactly: each one starts where the last one ends")
		}
	}
	return tiers, nil
}

// previousTermsToClose is the schedule the new one replaces, in the same
// scope, still open on the day it starts.
func previousTermsToClose(terms models.MandateFeeTerms, effectiveFrom string) (
	*models.MandateFeeTerms, error) {

	query := DB.Where(`scope = ? AND fee_type = ?
	                   AND effective_from <= ? AND (effective_to IS NULL OR effective_to >= ?)`,
		terms.Scope, terms.FeeType, effectiveFrom, effectiveFrom)
	switch terms.Scope {
	case models.FeeScopePortfolio:
		query = query.Where("portfolio_id = ?", *terms.PortfolioID)
	case models.FeeScopeFund:
		query = query.Where("fund_id = ?", *terms.FundID)
	}

	var previous models.MandateFeeTerms
	err := query.Order("effective_from DESC").First(&previous).Error
	if err == nil {
		return &previous, nil
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	return nil, err
}

func dayBefore(date string) (string, error) {
	parsed, err := time.Parse(dateLayout, normaliseDate(date))
	if err != nil {
		return "", BadRequest("Unreadable date " + date)
	}
	return parsed.AddDate(0, 0, -1).Format(dateLayout), nil
}

func feeTermsLabel(terms models.MandateFeeTerms) string {
	switch terms.Scope {
	case models.FeeScopePortfolio:
		return fmt.Sprintf("%s fee for %s from %s",
			strings.ToLower(terms.FeeType), portfolioLabel(*terms.PortfolioID), terms.EffectiveFrom)
	case models.FeeScopeFund:
		return fmt.Sprintf("%s fee for fund %s from %s",
			strings.ToLower(terms.FeeType), *terms.FundID, terms.EffectiveFrom)
	default:
		return fmt.Sprintf("firm default %s fee from %s",
			strings.ToLower(terms.FeeType), terms.EffectiveFrom)
	}
}

func rateLabel(bps *int, tiers int) string {
	if tiers > 0 {
		return fmt.Sprintf("%d tiers", tiers)
	}
	if bps == nil {
		return "no rate"
	}
	return fmt.Sprintf("%d bps", *bps)
}

func previousRateLabel(previous *models.MandateFeeTerms) any {
	if previous == nil {
		return nil
	}
	return rateLabel(previous.AnnualRateBps, len(previous.Tiers))
}
