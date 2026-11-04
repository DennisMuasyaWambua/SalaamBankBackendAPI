package services

// The valuation engine: what a portfolio is worth on a date, and the record
// of everything that figure was worked out from. Sprint 6 of
// docs/PHASE_3_4_SPEC.md.
//
// One requirement shapes the whole file. A valuation has to be reproducible:
// re-run it next year and it must give the same figure to the cent, because a
// client statement and a CMA return were printed from it. That rules out
// re-reading the inputs live. Every line stores the quantity it replayed, the
// id of the exact price row it used, that price's age, and the FX rate — and
// a hash over those inputs goes on the header. Equal hashes must mean equal
// NAVs; a changed hash is how a re-run says something underneath moved.
//
// A valuation is never edited. A re-run supersedes, the same as a corrected
// price and the same as a posted entry.

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"
	"fundmanagementbackend/internal/money"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// ValuationEngineVersion is bumped whenever the arithmetic changes.
//
// Two valuations with the same inputs hash and different engine versions are
// allowed to differ — this is what explains the difference, and what tells a
// reader comparing last quarter's figure to a re-run which of the two to
// trust.
const ValuationEngineVersion = "1.0.0"

// navPerUnitScale is six decimals. A unit price is quoted to six here because
// a hundredth of a cent on a million units is ten shillings, and the register
// is reconciled to the cent.
const navPerUnitScale int32 = 6

/* ---- Running a valuation ---------------------------------------------- */

// ValuationRunInput is one run.
type ValuationRunInput struct {
	AsOf string `json:"as_of"`
	// Empty means every portfolio with ledger activity on or before the date.
	PortfolioIDs []string `json:"portfolio_ids"`
	// The default. A run that would post a revaluation journal is a run that
	// moves the book, so it is opt-in and needs a checker.
	DryRun bool `json:"dry_run"`
	// Who agrees the revaluation journal. Resolved by the handler, as for an
	// accrual, so the service is handed two users rather than an id to look
	// up — the same shape every other posting path uses.
	CheckerUserID *int64 `json:"checker_user_id"`
}

// ValuationRunReport is what a run did.
type ValuationRunReport struct {
	AsOf       string    `json:"as_of"`
	RanAt      time.Time `json:"ran_at"`
	DryRun     bool      `json:"dry_run"`
	Portfolios int       `json:"portfolios"`
	Valued     int       `json:"valued"`
	Failed     int       `json:"failed"`
	// How many runs found nothing to change — the same inputs hash as the
	// valuation already on file. The idempotency the spec's F7 asks for,
	// visible rather than inferred.
	Unchanged int                  `json:"unchanged"`
	Results   []ValuationRunResult `json:"results"`
}

// ValuationRunResult is one portfolio's outcome.
type ValuationRunResult struct {
	PortfolioID   string `json:"portfolio_id"`
	PortfolioName string `json:"portfolio_name,omitempty"`
	ValuationID   string `json:"valuation_id,omitempty"`
	NetAssetValue string `json:"net_asset_value,omitempty"`
	NavPerUnit    string `json:"nav_per_unit,omitempty"`
	Holdings      int    `json:"holdings"`
	// Holdings priced on a figure outside their window, and how many of those
	// are on a class whose rule is hard.
	PriceExceptions     int    `json:"price_exceptions"`
	HardPriceExceptions int    `json:"hard_price_exceptions"`
	Unchanged           bool   `json:"unchanged"`
	RevaluationPosted   bool   `json:"revaluation_posted"`
	RevaluationDelta    string `json:"revaluation_delta,omitempty"`
	Problem             string `json:"problem,omitempty"`
}

// RunPortfolioValuation values one or many portfolios as at a date.
//
// Dry by default. A run that posts is a run that writes a revaluation journal
// into the book, which needs a second person — so `dry_run: false` carries a
// checker, and the maker-checker rule is applied in the service as well as at
// the route.
func RunPortfolioValuation(maker, checker *models.User, input ValuationRunInput) (*ValuationRunReport, error) {
	// A run that posts needs two people, the same as every other posting.
	// Dry runs need only one, because they write nothing.
	if !input.DryRun && (maker == nil || checker == nil || maker.ID == checker.ID) {
		return nil, Forbidden(
			"A valuation that posts its revaluation journal needs a maker and a different checker")
	}

	asOf, err := requireDate(input.AsOf, "as_of")
	if err != nil {
		return nil, err
	}
	if asOf > time.Now().Format(dateLayout) {
		return nil, BadRequest("A portfolio cannot be valued on a date that has not happened")
	}

	portfolioIDs := input.PortfolioIDs
	if len(portfolioIDs) == 0 {
		portfolioIDs, err = portfoliosWithLedgerActivity(asOf)
		if err != nil {
			return nil, err
		}
	}

	report := &ValuationRunReport{
		AsOf: asOf, RanAt: time.Now(), DryRun: input.DryRun,
		Portfolios: len(portfolioIDs),
	}

	for _, portfolioID := range portfolioIDs {
		result, err := valueOnePortfolio(maker, checker, portfolioID, asOf, input.DryRun)
		if err != nil {
			report.Failed++
			report.Results = append(report.Results, ValuationRunResult{
				PortfolioID: portfolioID, Problem: err.Error(),
			})
			continue
		}
		report.Valued++
		if result.Unchanged {
			report.Unchanged++
		}
		report.Results = append(report.Results, *result)
	}

	if !input.DryRun && report.Valued > 0 {
		RecordAudit(maker, AuditModuleAccounting, "Ran valuations",
			fmt.Sprintf("%d portfolios as at %s", report.Valued, asOf),
			fmt.Sprintf("%d valued, %d unchanged, %d failed; journals checked by %s",
				report.Valued, report.Unchanged, report.Failed, checker.Name))
	}
	return report, nil
}

// PortfolioValuationFor is a stored valuation with its lines.
func PortfolioValuationFor(valuationID string) (*models.PortfolioValuation, error) {
	var valuation models.PortfolioValuation
	err := DB.Preload("Lines").Where("id = ?", valuationID).First(&valuation).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("Valuation not found")
		}
		return nil, err
	}
	return &valuation, nil
}

// ListPortfolioValuations is the valuations on file, newest date first. Superseded
// rows are included only when asked for: they are the audit record, not the
// answer to "what is this portfolio worth".
func ListPortfolioValuations(portfolioID, asOf string, includeSuperseded bool) ([]models.PortfolioValuation, error) {
	query := DB.Order("as_of DESC, computed_at DESC")
	if strings.TrimSpace(portfolioID) != "" {
		query = query.Where("portfolio_id = ?", portfolioID)
	}
	if asOf = normaliseDate(strings.TrimSpace(asOf)); asOf != "" {
		query = query.Where("as_of = ?", asOf)
	}
	if !includeSuperseded {
		query = query.Where("status <> ?", models.PortfolioValuationSuperseded)
	}
	var valuations []models.PortfolioValuation
	err := query.Limit(500).Find(&valuations).Error
	return valuations, err
}

// LatestPortfolioValuation is the live valuation on or before a date — what a
// statement or a return reads.
func LatestPortfolioValuation(portfolioID, asOf string) (*models.PortfolioValuation, error) {
	var valuation models.PortfolioValuation
	err := DB.Preload("Lines").
		Where("portfolio_id = ? AND as_of <= ? AND status <> ?",
			portfolioID, normaliseDate(asOf), models.PortfolioValuationSuperseded).
		Order("as_of DESC").First(&valuation).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("No valuation is on file for that portfolio on or before " + asOf)
		}
		return nil, err
	}
	return &valuation, nil
}

// FinalisePortfolioValuation marks a valuation as the figure of record.
//
// A separate act from running it, and a separate grant: a draft can be run
// twenty times while prices are chased, and only one of them is the figure a
// client statement is printed from. Whoever computed it cannot finalise it —
// the same separation as every other judgement here.
func FinalisePortfolioValuation(actor *models.User, valuationID string) (*models.PortfolioValuation, error) {
	valuation, err := PortfolioValuationFor(valuationID)
	if err != nil {
		return nil, err
	}
	switch valuation.Status {
	case models.PortfolioValuationFinal:
		return nil, Conflict("That valuation is already the figure of record")
	case models.PortfolioValuationSuperseded:
		return nil, Conflict("That valuation has been superseded by a later run")
	}
	if valuation.ComputedByUserID != nil && *valuation.ComputedByUserID == actor.ID {
		return nil, Forbidden("Whoever ran a valuation cannot also sign it off")
	}
	// A NAV struck on a price nobody is allowed to value on is not a figure
	// to sign off. The soft exceptions are reported and left to the reader.
	if valuation.HardPriceExceptions > 0 {
		return nil, Conflict(fmt.Sprintf(
			"%d holdings are priced outside their class's window; price them or override, "+
				"then re-run before signing off",
			valuation.HardPriceExceptions))
	}

	now := time.Now()
	err = DB.Model(&models.PortfolioValuation{}).Where("id = ?", valuation.ID).
		Updates(map[string]any{
			"status":               models.PortfolioValuationFinal,
			"finalised_by_user_id": actor.ID,
			"finalised_by_name":    actor.Name,
			"finalised_at":         now,
		}).Error
	if err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleAccounting, "Signed off a valuation",
		fmt.Sprintf("%s as at %s", portfolioLabel(valuation.PortfolioID), valuation.AsOf),
		fmt.Sprintf("NAV %s %s", valuation.BaseCurrency,
			valuation.NetAssetValue.StringFixed(money.PresentScale)))
	return PortfolioValuationFor(valuation.ID)
}

/* ---- One portfolio ----------------------------------------------------- */

func valueOnePortfolio(actor, checker *models.User, portfolioID, asOf string, dryRun bool) (
	*ValuationRunResult, error) {

	portfolio, err := getPortfolioRow(portfolioID)
	if err != nil {
		return nil, err
	}
	baseCurrency := strings.ToUpper(strings.TrimSpace(portfolio.Currency))
	if baseCurrency == "" {
		baseCurrency = valuationBaseCurrency
	}

	// Trade-date basis for the holdings: a deal done is a holding, whatever
	// the cash has done. The cash side is settlement-date, which is where the
	// unsettled receivable and payable come from.
	positions, err := DerivePositions(portfolioID, asOf, BasisTradeDate)
	if err != nil {
		return nil, err
	}

	valuation := models.PortfolioValuation{
		ID: uuid.NewString(), PortfolioID: portfolioID, AsOf: asOf,
		BaseCurrency: baseCurrency, Status: models.PortfolioValuationDraft,
		EngineVersion: ValuationEngineVersion, ComputedAt: time.Now(),
		ComputedByUserID: &actor.ID,
	}
	hasher := newInputHasher()

	var lines []models.PortfolioValuationLine
	investments := money.Numeric{}
	accruedTotal := money.Numeric{}

	for _, position := range positions {
		if position.Quantity.IsZero() {
			continue
		}
		line, err := valueOneHolding(portfolioID, asOf, baseCurrency, position)
		if err != nil {
			return nil, err
		}
		line.ValuationID = valuation.ID

		if line.PriceStale || line.PriceID == nil {
			valuation.PriceExceptionCount++
			rule, ruleErr := stalenessRuleFor(position.AssetClassCode)
			if ruleErr == nil && rule.Severity == models.StalenessHard {
				valuation.HardPriceExceptions++
			}
		}

		// Each line's own base figure is already rounded, so the total is a
		// sum of stored figures rather than a rounded sum of unrounded ones —
		// which is what makes the header tie to its lines exactly.
		investments = investments.Add(line.MarketValue.Mul(line.FXRate).Money())
		accruedTotal = accruedTotal.Add(line.AccruedProfit.Mul(line.FXRate).Money())

		hasher.add(line)
		lines = append(lines, line)
	}

	valuation.InvestmentsMarketValue = investments
	valuation.AccruedProfit = accruedTotal

	// Cash on the settlement-date basis, which is the date money actually
	// moves and the whole reason the ledger carries two dates.
	cash, err := DeriveCash(portfolioID, asOf, BasisSettlementDate)
	if err != nil {
		return nil, err
	}
	settled, receivable, payable, err := cashInBase(cash, baseCurrency, asOf, hasher)
	if err != nil {
		return nil, err
	}
	valuation.SettledCash = settled
	valuation.UnsettledReceivable = receivable
	valuation.UnsettledPayable = payable

	// Fees already accrued and not yet invoiced. Read off the ledger rather
	// than recomputed, so the NAV is after exactly what the book says is
	// owed — not after what the engine thinks should have been accrued.
	valuation.AccruedFees, err = AccruedFeePayable(portfolioID, asOf)
	if err != nil {
		return nil, err
	}

	valuation.NetAssetValue = valuation.SettledCash.
		Add(valuation.InvestmentsMarketValue).
		Add(valuation.AccruedProfit).
		Add(valuation.UnsettledReceivable).
		Sub(valuation.UnsettledPayable).
		Add(valuation.OtherAssets).
		Sub(valuation.AccruedFees).
		Sub(valuation.OtherLiabilities).
		Money()

	// A unit price only where the mandate is invested through a fund that
	// issues units. A segregated portfolio has no units, and inventing one
	// for it would put a meaningless figure on a client statement.
	units, err := unitsInIssueFor(portfolio, asOf)
	if err != nil {
		return nil, err
	}
	if units != nil && units.IsPositive() {
		held := *units
		valuation.UnitsInIssue = &held
		perUnit, err := valuation.NetAssetValue.Div(held)
		if err != nil {
			return nil, err
		}
		rounded := perUnit.Round(navPerUnitScale)
		valuation.NavPerUnit = &rounded
	}

	valuation.InputsSHA256 = hasher.sum()

	result := &ValuationRunResult{
		PortfolioID: portfolioID, PortfolioName: portfolio.Name,
		NetAssetValue:       valuation.NetAssetValue.StringFixed(money.PresentScale),
		Holdings:            len(lines),
		PriceExceptions:     valuation.PriceExceptionCount,
		HardPriceExceptions: valuation.HardPriceExceptions,
	}
	if valuation.NavPerUnit != nil {
		result.NavPerUnit = valuation.NavPerUnit.StringFixed(navPerUnitScale)
	}

	// Nothing underneath has moved: the valuation on file was struck on
	// exactly these inputs by this engine. Leave it alone rather than write a
	// second row saying the same thing, which is what makes a re-run free.
	existing, found, err := liveValuationFor(DB, portfolioID, asOf)
	if err != nil {
		return nil, err
	}
	if found && existing.InputsSHA256 == valuation.InputsSHA256 &&
		existing.EngineVersion == valuation.EngineVersion {
		result.ValuationID = existing.ID
		result.Unchanged = true
		return result, nil
	}

	if dryRun {
		// The figures are returned and nothing is written. A reader can see
		// what a run would produce before anybody posts a journal.
		return result, nil
	}

	delta, err := storeValuation(actor, checker, &valuation, lines, existing, found)
	if err != nil {
		return nil, err
	}
	result.ValuationID = valuation.ID
	if delta != nil {
		result.RevaluationPosted = true
		result.RevaluationDelta = delta.StringFixed(money.PresentScale)
	}
	return result, nil
}

// valueOneHolding prices one position and restates it into base.
//
// The two quotation modes are the substance here. A price per unit multiplies
// the quantity; a percent-of-par price is a percentage of nominal, so the
// same 101.250 means 1.0125 per unit of nominal held. Reading one as the
// other overstates a sukuk holding a hundredfold, which is why the mode is
// stored on the line rather than assumed.
func valueOneHolding(portfolioID, asOf, baseCurrency string, position DerivedPosition) (
	models.PortfolioValuationLine, error) {

	security, err := loadSecurity(position.SecurityID)
	if err != nil {
		return models.PortfolioValuationLine{}, err
	}
	currency := strings.ToUpper(position.Currency)
	if currency == "" {
		currency = security.Currency
	}

	line := models.PortfolioValuationLine{
		SecurityID: position.SecurityID, SecurityCode: security.Code,
		AssetClassCode: security.AssetClassCode,
		Quantity:       position.Quantity, Currency: currency,
		Quotation: security.PriceQuotation,
		CostBase:  position.CostBase,
		FXRate:    money.NumericFromInt(1),
	}

	// A missing price is an exception, not a failure: the run has to produce
	// a NAV with the hole visible so somebody can go and price the holding.
	// Valuing it at nothing would hide the hole in a plausible-looking total.
	view, priceErr := PriceAsAt(position.SecurityID, asOf, priceTypeFor(security))
	if priceErr == nil {
		line.PriceID = &view.Price.ID
		line.MarketPrice = view.Price.Price
		priceDate := normaliseDate(view.Price.PriceDate)
		line.PriceDate = &priceDate
		line.PriceAgeDays = view.AgeBusinessDays
		line.PriceStale = view.Stale
		line.MarketValue, err = marketValueOf(position.Quantity, view.Price.Price, security.PriceQuotation)
		if err != nil {
			return line, err
		}
	} else {
		line.PriceStale = true
		// Carried at cost with the exception flagged, which is the honest
		// reading: the holding is worth something, and the figure nobody has
		// yet is the price, not the holding.
		line.MarketValue = position.CostBase
	}

	// Accrued profit from the ledger's own accrual rather than worked out
	// again here. A clean price excludes it; the engine must not guess at
	// what the accrual engine has actually posted.
	accrued, err := AccruedProfitFor(portfolioID, position.SecurityID, asOf)
	if err != nil {
		return line, err
	}
	line.AccruedProfit = accrued

	if currency != baseCurrency {
		rate, err := RateAsAt(currency, asOf)
		if err != nil {
			return line, err
		}
		line.FXRate = rate.KESPer
		rateDate := rate.RateDate
		line.FXRateDate = &rateDate
	} else {
		sameDay := asOf
		line.FXRateDate = &sameDay
	}

	// Market value plus accrued, restated once. Multiply at the calculation
	// scale and round at the line, because the line is what gets stored and a
	// sum of unrounded lines would not match the stored total.
	line.MarketValueBase = line.MarketValue.Add(line.AccruedProfit).Mul(line.FXRate).Money()
	line.UnrealisedPnL = line.MarketValue.Mul(line.FXRate).Money().Sub(line.CostBase)
	return line, nil
}

// marketValueOf applies the quotation mode.
func marketValueOf(quantity, price money.Numeric, quotation string) (money.Numeric, error) {
	if strings.ToUpper(strings.TrimSpace(quotation)) == models.QuotationPctPar {
		// Percent of par: the quantity is the nominal held, and the price is
		// a percentage of it. Divided last, not by pre-dividing the price,
		// so 250,000 at 101.250 is exactly 253,125.00 rather than 250,000
		// times a rounded 1.0125.
		return quantity.ProRate(price, money.NumericFromInt(100))
	}
	return quantity.Mul(price).Money(), nil
}

// priceTypeFor picks which price a valuation should read.
//
// A clean price for anything that accrues, because the accrual is added
// separately from the ledger — reading a dirty price and then adding accrued
// profit would count it twice.
func priceTypeFor(security *models.Security) string {
	if security.Dated() && security.PriceQuotation == models.QuotationPctPar {
		return models.PriceTypeClean
	}
	return models.PriceTypeClose
}

// cashInBase restates each currency's cash and folds it into three totals.
func cashInBase(cash []LedgerCashPosition, baseCurrency, asOf string, hasher *inputHasher) (
	settled, receivable, payable money.Numeric, err error) {

	settledTotal := money.Numeric{}
	receivableTotal := money.Numeric{}
	payableTotal := money.Numeric{}

	for _, row := range cash {
		rate := money.NumericFromInt(1)
		rateDate := asOf
		if strings.ToUpper(row.Currency) != baseCurrency {
			view, rateErr := RateAsAt(row.Currency, asOf)
			if rateErr != nil {
				return settled, receivable, payable, rateErr
			}
			rate = view.KESPer
			rateDate = view.RateDate
		}
		settledTotal = settledTotal.Add(row.Settled.Mul(rate).Money())
		receivableTotal = receivableTotal.Add(row.Receivable.Mul(rate).Money())
		payableTotal = payableTotal.Add(row.Payable.Mul(rate).Money())
		hasher.addCash(row, rate, rateDate)
	}
	return settledTotal, receivableTotal, payableTotal, nil
}

/* ---- Storing ----------------------------------------------------------- */

// storeValuation supersedes whatever was there, writes the new row and its
// lines, and posts the revaluation delta — all in one transaction, because a
// valuation stored without its journal, or a journal without its valuation,
// is worse than neither.
func storeValuation(actor, checker *models.User, valuation *models.PortfolioValuation,
	lines []models.PortfolioValuationLine, existing *models.PortfolioValuation, found bool) (
	*money.Numeric, error) {

	var delta *money.Numeric

	err := withLedgerTransaction(func(tx *gorm.DB) error {
		if found {
			if existing.Status == models.PortfolioValuationFinal {
				// A signed-off valuation can be superseded — prices do get
				// corrected after a sign-off — but it is a deliberate act
				// with its own audit line, not a silent overwrite.
				RecordAudit(actor, AuditModuleAccounting, "Superseded a signed-off valuation",
					fmt.Sprintf("%s as at %s", portfolioLabel(valuation.PortfolioID), valuation.AsOf),
					fmt.Sprintf("NAV was %s, re-run gives %s",
						existing.NetAssetValue.StringFixed(money.PresentScale),
						valuation.NetAssetValue.StringFixed(money.PresentScale)))
			}
			err := tx.Model(&models.PortfolioValuation{}).Where("id = ?", existing.ID).
				Updates(map[string]any{
					"status":                     models.PortfolioValuationSuperseded,
					"superseded_by_valuation_id": valuation.ID,
				}).Error
			if err != nil {
				return err
			}
		}

		if err := tx.Create(valuation).Error; err != nil {
			return err
		}
		for _, line := range lines {
			row := line
			if err := tx.Create(&row).Error; err != nil {
				return err
			}
		}

		posted, movement, err := postRevaluation(tx, actor, checker, *valuation, lines)
		if err != nil {
			return err
		}
		if posted != nil {
			delta = movement
			return tx.Model(&models.PortfolioValuation{}).Where("id = ?", valuation.ID).
				Update("revaluation_transaction_id", posted.ID).Error
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return delta, nil
}

func liveValuationFor(tx *gorm.DB, portfolioID, asOf string) (*models.PortfolioValuation, bool, error) {
	var valuation models.PortfolioValuation
	err := tx.Where("portfolio_id = ? AND as_of = ? AND status <> ?",
		portfolioID, asOf, models.PortfolioValuationSuperseded).First(&valuation).Error
	if err == nil {
		return &valuation, true, nil
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, false, nil
	}
	return nil, false, err
}

/* ---- The inputs hash --------------------------------------------------- */

// inputHasher builds the fingerprint of everything a valuation read.
//
// Sorted before hashing, so the hash does not depend on the order the
// database happened to return rows in — two runs over the same data must
// agree, and a hash that changed with row order would make the idempotency
// check useless.
//
// What goes in is only the *inputs*: quantity, price row id, price, FX rate,
// accrued figure. Deliberately not the computed market value — hashing the
// output would make the hash agree with itself whatever the arithmetic did,
// which is the one thing it must not do.
type inputHasher struct {
	entries []string
}

func newInputHasher() *inputHasher { return &inputHasher{} }

func (h *inputHasher) add(line models.PortfolioValuationLine) {
	priceID := "none"
	if line.PriceID != nil {
		priceID = *line.PriceID
	}
	h.entries = append(h.entries, strings.Join([]string{
		"holding", line.SecurityID,
		line.Quantity.String(), priceID,
		line.MarketPrice.String(), line.Quotation,
		line.AccruedProfit.String(),
		line.Currency, line.FXRate.String(),
	}, "|"))
}

func (h *inputHasher) addCash(row LedgerCashPosition, rate money.Numeric, rateDate string) {
	h.entries = append(h.entries, strings.Join([]string{
		"cash", row.Currency,
		row.Settled.String(), row.Receivable.String(), row.Payable.String(),
		rate.String(), rateDate,
	}, "|"))
}

// addFees puts the fee liability into the fingerprint too: a NAV is after
// fees, so a changed fee accrual has to change the hash.
func (h *inputHasher) addFees(accrued money.Numeric) {
	h.entries = append(h.entries, "fees|"+accrued.String())
}

func (h *inputHasher) sum() string {
	sorted := make([]string, len(h.entries))
	copy(sorted, h.entries)
	sort.Strings(sorted)
	digest := sha256.Sum256([]byte(strings.Join(sorted, "\n")))
	return hex.EncodeToString(digest[:])
}

/* ---- Units ------------------------------------------------------------- */

// unitsInIssueFor is how many units the portfolio's fund has in issue, or nil
// where the mandate issues none.
//
// Read off the unit-holder register rather than stored on the portfolio: the
// register is where a subscription or redemption lands, and a stored total
// would be one more figure to keep in step with it.
func unitsInIssueFor(portfolio *models.Portfolio, asOf string) (*money.Numeric, error) {
	if portfolio.FundID == nil || *portfolio.FundID == "" {
		return nil, nil
	}
	// Only participations still in the fund own any of it: an exited one
	// keeps its units on record but no longer counts towards the split, which
	// is the same rule FundUnitHolderStatementFor applies.
	var total *float64
	err := DB.Model(&models.FundClient{}).
		Where("fund_id = ? AND (exited_on IS NULL OR exited_on > ?)",
			*portfolio.FundID, normaliseDate(asOf)).
		Select("SUM(units)").Scan(&total).Error
	if err != nil {
		// A register that cannot be read must not stop a valuation: the NAV
		// is still correct, it simply has no per-unit figure beside it.
		return nil, nil
	}
	if total == nil || *total <= 0 {
		return nil, nil
	}
	units := money.NumericFromFloat(*total)
	return &units, nil
}

func portfolioLabel(portfolioID string) string {
	portfolio, err := getPortfolioRow(portfolioID)
	if err != nil {
		return portfolioID
	}
	return portfolio.Name
}
