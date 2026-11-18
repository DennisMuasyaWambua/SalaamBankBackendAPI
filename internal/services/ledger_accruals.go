package services

// The accrual engine: profit earned but not yet paid, and the distribution
// that settles it. Sprint 4 of docs/PHASE_3_4_SPEC.md.
//
// The cumulative method is the whole design, and it is worth being explicit
// about why. A day's accrual is the difference between the rounded
// cumulative figure to that date and what has already been posted — never a
// rounded daily amount posted repeatedly. On a 12.5% sukuk over 50,000,000
// the daily figure is 17,123.287671..., and posting 17,123.29 for 31 days
// overstates the month by seven cents. Those cents compound over a term and
// end as a balance on an accrual account that nobody can account for.
//
// Taking the difference instead means the series is exact at every single
// date, individual days occasionally differ by a cent, and the final period
// absorbs the residual — which is the same rule the fixed-deposit schedule
// already follows and the one money.Allocate implements for splits.

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"
	"fundmanagementbackend/internal/money"

	"gorm.io/gorm"
)

// AccrualResult is one posting, or what one would be.
type AccrualResult struct {
	PortfolioID  string `json:"portfolio_id"`
	SecurityID   string `json:"security_id"`
	SecurityCode string `json:"security_code,omitempty"`
	PeriodStart  string `json:"period_start"`
	PeriodEnd    string `json:"period_end"`
	AccruedTo    string `json:"accrued_to"`
	Currency     string `json:"currency"`
	// What the period has earned to the date accrued, exactly.
	Cumulative money.Numeric `json:"cumulative"`
	// What this posting adds: the cumulative figure less what had gone out.
	Delta     money.Numeric `json:"delta"`
	DayCount  string        `json:"day_count_convention"`
	Days      int           `json:"days"`
	Reference string        `json:"reference,omitempty"`
}

// AccrueProfitInput is one accrual run.
type AccrualRunInput struct {
	AsOf         string   `json:"as_of"`
	PortfolioIDs []string `json:"portfolio_ids"`
	// Nothing is posted unless this is set, so the figures can be read
	// before anything reaches the ledger.
	Commit bool `json:"commit"`
}

// AccrualRunReport is what a run did, or would do.
type AccrualRunReport struct {
	AsOf      string          `json:"as_of"`
	Committed bool            `json:"committed"`
	RanAt     time.Time       `json:"ran_at"`
	Holdings  int             `json:"holdings_considered"`
	Posted    int             `json:"posted"`
	Nothing   int             `json:"nothing_to_accrue"`
	Skipped   int             `json:"skipped"`
	Accruals  []AccrualResult `json:"accruals"`
	Problems  []string        `json:"problems,omitempty"`
}

// RunProfitAccrual accrues every dated holding to a date.
//
// Reads positions from the ledger, so it accrues what is actually held
// rather than what an order said would be held. A holding in an instrument
// that pays nothing is skipped silently; one whose terms are incomplete is
// reported, because an instrument that cannot be accrued is a gap in the
// master rather than a fact about the holding.
func RunProfitAccrual(maker, checker *models.User, input AccrualRunInput) (*AccrualRunReport, error) {
	if input.Commit && (maker == nil || checker == nil || maker.ID == checker.ID) {
		return nil, Forbidden("Posting an accrual needs a maker and a different checker")
	}

	asOf := normaliseDate(strings.TrimSpace(input.AsOf))
	if asOf == "" {
		asOf = time.Now().Format(dateLayout)
	}
	asOfDate, err := time.Parse(dateLayout, asOf)
	if err != nil {
		return nil, BadRequest("as_of must be a date formatted YYYY-MM-DD")
	}

	portfolios := input.PortfolioIDs
	if len(portfolios) == 0 {
		if portfolios, err = portfoliosWithLedgerActivity(asOf); err != nil {
			return nil, err
		}
	}

	report := &AccrualRunReport{AsOf: asOf, Committed: input.Commit, RanAt: time.Now()}

	for _, portfolioID := range portfolios {
		positions, err := DerivePositions(portfolioID, asOf, BasisTradeDate)
		if err != nil {
			return nil, err
		}
		for _, position := range positions {
			if !position.Quantity.IsPositive() {
				continue
			}
			report.Holdings++

			security, err := loadSecurity(position.SecurityID)
			if err != nil {
				report.Skipped++
				report.Problems = append(report.Problems,
					fmt.Sprintf("%s: %v", position.SecurityID, err))
				continue
			}
			if !security.Dated() {
				// Pays nothing on a schedule: not a problem, just not an
				// accruing instrument.
				continue
			}
			if err := requireTermsForAccrual(*security); err != nil {
				report.Skipped++
				report.Problems = append(report.Problems,
					fmt.Sprintf("%s cannot be accrued: %v", security.Code, err))
				continue
			}

			result, err := accrueHolding(maker, checker, portfolioID, *security,
				position, asOfDate, input.Commit)
			if err != nil {
				report.Skipped++
				report.Problems = append(report.Problems,
					fmt.Sprintf("%s: %v", security.Code, err))
				continue
			}
			if result == nil || result.Delta.IsZero() {
				report.Nothing++
				continue
			}
			if input.Commit {
				report.Posted++
			}
			report.Accruals = append(report.Accruals, *result)
		}
	}

	if input.Commit && report.Posted > 0 {
		RecordAudit(maker, AuditModuleAccounting, "Accrued profit to the ledger",
			asOf, fmt.Sprintf("%d holdings accrued, authorised by %s",
				report.Posted, checker.Name))
	}
	return report, nil
}

// accrueHolding works out and optionally posts one holding's accrual.
func accrueHolding(maker, checker *models.User, portfolioID string,
	security models.Security, position DerivedPosition,
	asOf time.Time, commit bool) (*AccrualResult, error) {

	periodStart, periodEnd, err := accrualPeriodFor(security, asOf)
	if err != nil {
		return nil, err
	}
	// Nothing accrues before the instrument starts paying.
	if asOf.Before(periodStart) {
		return nil, nil
	}

	// The accrual runs to the as-at date, or to the period end if that has
	// passed: a period never accrues beyond what it is for.
	accrueTo := asOf
	if accrueTo.After(periodEnd) {
		accrueTo = periodEnd
	}

	state, err := loadOrOpenAccrualState(portfolioID, security, position, periodStart, periodEnd)
	if err != nil {
		return nil, err
	}
	if state.SettledAt != nil {
		// The period has been paid and cleared; accruing it again would
		// re-recognise income already distributed.
		return nil, nil
	}

	fraction := YearFractionFor(state.DayCount, periodStart, accrueTo)
	principal := money.New(state.Principal, state.Currency)
	rate, err := state.RatePct.Div(money.NumericFromInt(100))
	if err != nil {
		return nil, err
	}

	// Multiply first, divide last — see the file comment and day_count.go.
	annual := principal.Scale(rate)
	cumulative, err := fraction.Apply(annual)
	if err != nil {
		return nil, err
	}
	cumulative = cumulative.Money()

	delta, err := cumulative.Sub(money.New(state.CumulativePosted, state.Currency))
	if err != nil {
		return nil, err
	}

	result := &AccrualResult{
		PortfolioID:  portfolioID,
		SecurityID:   security.ID,
		SecurityCode: security.Code,
		PeriodStart:  periodStart.Format(dateLayout),
		PeriodEnd:    periodEnd.Format(dateLayout),
		AccruedTo:    accrueTo.Format(dateLayout),
		Currency:     state.Currency,
		Cumulative:   cumulative.Number,
		Delta:        delta.Number,
		DayCount:     fraction.Convention,
		Days:         fraction.Days,
	}
	if delta.IsZero() || !commit {
		return result, nil
	}
	// A negative delta would mean the cumulative figure has gone backwards —
	// a changed rate or principal mid-period. Refused rather than posted as
	// a contra: the period should be closed and reopened on the new terms.
	if delta.IsNegative() {
		return nil, Conflict(fmt.Sprintf(
			"the accrued figure for %s has gone backwards by %s; close the period and reopen it on the new terms",
			security.Code, delta.Abs().Number.StringFixed(money.PresentScale)))
	}

	securityID := security.ID
	lines := []ledgerLine{
		{
			AccountCode: AccClientAccruedProfit, AccountRole: models.RoleAccruedIncome,
			Side: models.SideDebit, ValueDate: accrueTo.Format(dateLayout),
			Currency: state.Currency, Amount: delta.Number,
			FXRate: money.NumericFromInt(1), SecurityID: &securityID,
		},
		{
			AccountCode: AccClientProfitIncome, AccountRole: models.RoleIncome,
			Side: models.SideCredit, ValueDate: accrueTo.Format(dateLayout),
			Currency: state.Currency, Amount: delta.Number,
			FXRate: money.NumericFromInt(1), SecurityID: &securityID,
		},
	}

	// One accrual per holding per date, whatever reruns the schedule.
	key := fmt.Sprintf("accrual:%s:%s:%s", portfolioID, security.ID, accrueTo.Format(dateLayout))
	err = withLedgerTransaction(func(tx *gorm.DB) error {
		posted, err := postLedgerTransaction(tx, maker, checker, PostLedgerInput{
			TransactionType: models.LedgerProfitAccrual,
			PortfolioID:     portfolioID,
			SecurityID:      &securityID,
			BaseCurrency:    state.Currency,
			TradeDate:       accrueTo.Format(dateLayout),
			SettlementDate:  accrueTo.Format(dateLayout),
			Narration: fmt.Sprintf("Profit accrued on %s to %s (%s, %d days)",
				security.Code, accrueTo.Format(dateLayout), fraction.Convention, fraction.Days),
			IdempotencyKey: &key,
			SourceSystem:   "ACCRUAL",
			Lines:          lines,
		})
		if err != nil {
			return err
		}
		result.Reference = posted.Reference

		state.CumulativePosted = cumulative.Number
		state.AccruedTo = accrueTo.Format(dateLayout)
		state.UpdatedAt = time.Now()
		return tx.Save(state).Error
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// accrualPeriodFor is the coupon period the as-at date falls in.
//
// Worked from the first distribution date and the frequency rather than
// stored per period: a schedule generated once and then amended is a schedule
// that disagrees with the instrument, and the terms are the authority.
func accrualPeriodFor(security models.Security, asOf time.Time) (start, end time.Time, err error) {
	if security.DistributionFrequency == nil || *security.DistributionFrequency <= 0 {
		return start, end, Conflict(security.Code + " pays nothing on a schedule")
	}
	months := 12 / *security.DistributionFrequency

	anchor := security.FirstDistributionDate
	if anchor == nil {
		return start, end, Conflict(security.Code +
			" has no first distribution date, so its periods cannot be worked out")
	}
	first, parseErr := time.Parse(dateLayout, normaliseDate(*anchor))
	if parseErr != nil {
		return start, end, BadRequest(security.Code + " has an unreadable first distribution date")
	}

	// The period before the first payment starts one interval earlier.
	start = first.AddDate(0, -months, 0)
	end = first
	// Strictly after, not "not before". On the pay date itself the period
	// that is ending is still the current one: the day is accrued and then
	// distributed, in that order. Rolling forward on the pay date instead
	// opens the next period with nothing in it and leaves the one being paid
	// short of its final day — which then settles for less than it earned.
	for asOf.After(end) {
		// Stop at maturity: nothing accrues past redemption.
		if security.MaturityDate != nil {
			if maturity, err := time.Parse(dateLayout, normaliseDate(*security.MaturityDate)); err == nil {
				if !end.Before(maturity) {
					return start, maturity, nil
				}
			}
		}
		start = end
		end = end.AddDate(0, months, 0)
	}
	return start, end, nil
}

// loadOrOpenAccrualState reads the running state, opening a period on first
// sight.
//
// The principal and rate are frozen when the period opens. A holding that
// changes size mid-period keeps accruing on what it was: re-striking the
// whole period on today's quantity would retrospectively change profit that
// has already been recognised and distributed.
func loadOrOpenAccrualState(portfolioID string, security models.Security,
	position DerivedPosition, periodStart, periodEnd time.Time) (*models.AccrualState, error) {

	var state models.AccrualState
	err := DB.Where("portfolio_id = ? AND security_id = ? AND period_start = ?",
		portfolioID, security.ID, periodStart.Format(dateLayout)).First(&state).Error
	if err == nil {
		return &state, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}

	// The accrual is struck on the face value held, which for a percent-of-par
	// instrument is the nominal and for a unit-priced one is the quantity.
	principal := position.Quantity
	if security.FaceValue != nil && *security.FaceValue > 0 &&
		security.PriceQuotation == models.QuotationPctPar {
		principal = money.NumericFromFloat(*security.FaceValue)
	}

	rate := money.Numeric{}
	if security.ProfitRatePct != nil {
		rate = money.NumericFromFloat(*security.ProfitRatePct)
	}

	state = models.AccrualState{
		PortfolioID: portfolioID, SecurityID: security.ID,
		PeriodStart: periodStart.Format(dateLayout),
		PeriodEnd:   periodEnd.Format(dateLayout),
		AccruedTo:   periodStart.Format(dateLayout),
		Currency:    security.Currency,
		DayCount:    security.DayCountConvention,
		Principal:   principal,
		RatePct:     rate,
		UpdatedAt:   time.Now(),
	}
	if err := DB.Create(&state).Error; err != nil {
		return nil, err
	}
	return &state, nil
}

/* ---- Distribution ------------------------------------------------------ */

// DistributeProfitInput is one payment arriving.
type DistributeProfitInput struct {
	PortfolioID string `json:"portfolio_id"`
	SecurityID  string `json:"security_id"`
	PeriodStart string `json:"period_start"`
	PayDate     string `json:"pay_date"`
	// What actually arrived, net of whatever was deducted at source. Stated
	// rather than computed: the advice is the authority on what was paid.
	NetReceived string `json:"net_received"`
	Withholding string `json:"withholding"`
}

// DistributeProfit settles an accrued period against the cash that arrived.
//
// Three legs: cash for what was received, withholding recoverable for what
// the registrar kept, and the accrued receivable cleared for the whole. The
// accrual is then marked settled, so the period can never be accrued again.
//
// The gross is taken as net plus withholding rather than recomputed from the
// terms, because the advice is what actually happened — and where that
// differs from what was accrued, the difference is posted to income rather
// than hidden, which is what makes an under- or over-accrual visible.
func DistributeProfit(maker, checker *models.User, input DistributeProfitInput) (*models.LedgerTransaction, error) {
	if maker == nil || checker == nil || maker.ID == checker.ID {
		return nil, Forbidden("Posting a distribution needs a maker and a different checker")
	}

	security, err := loadSecurity(strings.TrimSpace(input.SecurityID))
	if err != nil {
		return nil, err
	}
	payDate, err := requireDate(input.PayDate, "pay_date")
	if err != nil {
		return nil, err
	}
	periodStart, err := requireDate(input.PeriodStart, "period_start")
	if err != nil {
		return nil, err
	}

	net, err := money.NumericFromString(input.NetReceived)
	if err != nil {
		return nil, BadRequest("net_received must be a decimal number")
	}
	withholding, err := decimalOr(input.Withholding, "0")
	if err != nil {
		return nil, BadRequest("withholding must be a decimal number")
	}
	if !net.IsPositive() {
		return nil, BadRequest("A distribution must be for more than nothing")
	}
	gross := net.Add(withholding).Money()

	var state models.AccrualState
	err = DB.Where("portfolio_id = ? AND security_id = ? AND period_start = ?",
		strings.TrimSpace(input.PortfolioID), security.ID, periodStart).First(&state).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, Conflict(
				"No accrual is open for that period, so there is nothing for the distribution to settle")
		}
		return nil, err
	}
	if state.SettledAt != nil {
		return nil, Conflict("That period has already been distributed")
	}

	accrued := state.CumulativePosted
	securityID := security.ID
	currency := state.Currency
	one := money.NumericFromInt(1)

	lines := []ledgerLine{{
		AccountCode: AccClientCash, AccountRole: models.RoleCash,
		Side: models.SideDebit, ValueDate: payDate, Currency: currency,
		Amount: net.Money(), FXRate: one,
	}}
	if withholding.IsPositive() {
		lines = append(lines, ledgerLine{
			AccountCode: AccClientWithholding, AccountRole: models.RoleWithholdingTax,
			Side: models.SideDebit, ValueDate: payDate, Currency: currency,
			Amount: withholding.Money(), FXRate: one,
		})
	}
	// Clear exactly what was accrued, so the receivable goes to zero.
	if accrued.IsPositive() {
		lines = append(lines, ledgerLine{
			AccountCode: AccClientAccruedProfit, AccountRole: models.RoleAccruedIncome,
			Side: models.SideCredit, ValueDate: payDate, Currency: currency,
			Amount: accrued, FXRate: one, SecurityID: &securityID,
		})
	}
	// Whatever the payment differs from the accrual by is income this period
	// — an under-accrual credited, an over-accrual debited back.
	difference := gross.Sub(accrued).Money()
	if difference.IsPositive() {
		lines = append(lines, ledgerLine{
			AccountCode: AccClientProfitIncome, AccountRole: models.RoleIncome,
			Side: models.SideCredit, ValueDate: payDate, Currency: currency,
			Amount: difference, FXRate: one, SecurityID: &securityID,
		})
	} else if difference.IsNegative() {
		lines = append(lines, ledgerLine{
			AccountCode: AccClientProfitIncome, AccountRole: models.RoleIncome,
			Side: models.SideDebit, ValueDate: payDate, Currency: currency,
			Amount: difference.Abs(), FXRate: one, SecurityID: &securityID,
		})
	}

	key := fmt.Sprintf("distribution:%s:%s:%s", state.PortfolioID, security.ID, payDate)
	var posted *models.LedgerTransaction
	err = withLedgerTransaction(func(tx *gorm.DB) error {
		var err error
		posted, err = postLedgerTransaction(tx, maker, checker, PostLedgerInput{
			TransactionType: models.LedgerProfitDistribution,
			PortfolioID:     state.PortfolioID,
			SecurityID:      &securityID,
			BaseCurrency:    currency,
			TradeDate:       payDate, SettlementDate: payDate,
			Narration: fmt.Sprintf("Profit distribution on %s for the period to %s",
				security.Code, normaliseDate(state.PeriodEnd)),
			Payload: marshalPayload(map[string]string{
				"net_received": net.StringFixed(money.PresentScale),
				"withholding":  withholding.StringFixed(money.PresentScale),
				"accrued":      accrued.StringFixed(money.PresentScale),
			}),
			IdempotencyKey: &key,
			SourceSystem:   "DISTRIBUTION",
			Lines:          lines,
		})
		if err != nil {
			return err
		}
		settled := time.Now()
		return tx.Model(&models.AccrualState{}).
			Where("portfolio_id = ? AND security_id = ? AND period_start = ?",
				state.PortfolioID, security.ID, state.PeriodStart).
			Updates(map[string]any{"settled_at": settled, "updated_at": settled}).Error
	})
	if err != nil {
		return nil, err
	}

	RecordAudit(maker, AuditModuleAccounting, "Posted a profit distribution", posted.Reference,
		fmt.Sprintf("%s %s net on %s, %s withheld, %s accrued; authorised by %s",
			currency, net.StringFixed(money.PresentScale), payDate,
			withholding.StringFixed(money.PresentScale),
			accrued.StringFixed(money.PresentScale), checker.Name))
	return posted, nil
}

// AccruedProfitFor is what one holding has accrued and not yet been paid,
// which is what a valuation adds to market value.
func AccruedProfitFor(portfolioID, securityID, asOf string) (money.Numeric, error) {
	var total string
	err := DB.Raw(`
		SELECT COALESCE(SUM(CASE WHEN side = 'DEBIT' THEN amount ELSE -amount END), 0)::text
		  FROM transaction_lines
		 WHERE portfolio_id = ? AND security_id = ?
		   AND account_role = ? AND value_date <= ?`,
		portfolioID, securityID, models.RoleAccruedIncome, normaliseDate(asOf)).Scan(&total).Error
	if err != nil {
		return money.Numeric{}, err
	}
	return money.NumericFromString(total)
}

// ListAccrualState is the running accruals, for the screen that has to show
// what is sitting on the receivable and why.
func ListAccrualState(portfolioID string) ([]models.AccrualState, error) {
	query := DB.Order("period_start DESC, security_id")
	if strings.TrimSpace(portfolioID) != "" {
		query = query.Where("portfolio_id = ?", portfolioID)
	}
	var states []models.AccrualState
	err := query.Limit(500).Find(&states).Error
	return states, err
}
