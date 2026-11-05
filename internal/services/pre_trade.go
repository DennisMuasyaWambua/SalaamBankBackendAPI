package services

// Pre-trade checks: whether a proposed trade suits the client and whether it
// would leave the mandate within its limits. Conduct of Business reg 4, and
// §5.4 of docs/PHASE_3_4_SPEC.md.
//
// A check answers two separate questions and keeps them apart.
// Suitability — the client's own risk tolerance against the instrument —
// does not move trade by trade; it is a property of the client and the
// instrument, looked up from the matrix. Every mandate rule's outcome does
// move: it is measured on the book as it would stand after the trade, not
// as it stands now, which is the whole reason this file exists rather than
// simply calling EvaluateMandate before and after a trade is placed. By the
// time a trade has been placed, "before" has already happened.
//
// Two conditions stop the simulation outright rather than being folded into
// the results list: an unapproved security and no investment policy in
// force. Neither leaves anything meaningful to measure a trade against, and
// reporting a BLOCK alongside a page of figures computed on top of a
// security that cannot be traded at all would bury the one fact that
// matters. Everything else — a stale price, an insufficient holding to
// sell, every mandate rule — is evaluated together, because a trader
// benefits from seeing the whole picture even where one part of it already
// fails.
//
// Determinism, per §5.1: identical inputs must yield an identical result
// set. The inputs hash is what makes that a testable claim.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"
	"fundmanagementbackend/internal/money"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

/* ---- Running a check ---------------------------------------------------- */

// PreTradeCheckInput is one proposed trade.
type PreTradeCheckInput struct {
	OrderID        *string `json:"order_id,omitempty"`
	PortfolioID    string  `json:"portfolio_id"`
	SecurityID     string  `json:"security_id"`
	Side           string  `json:"side"`
	Quantity       string  `json:"quantity"`
	EstimatedPrice string  `json:"estimated_price"`
	// What dealing is expected to cost — commission, levies. Optional,
	// defaults to zero; always a reduction to NAV however the trade goes.
	EstimatedCosts string `json:"estimated_costs,omitempty"`
	TradeDate      string `json:"trade_date"`
}

// PreTradeRuleResult is one rule's before-and-after, or one of the four
// synthetic checks (security approval, mandate in force, price staleness,
// sufficient holding) that are not mandate_rules rows at all.
type PreTradeRuleResult struct {
	RuleID          string `json:"rule_id,omitempty"`
	RuleType        string `json:"rule_type"`
	ScopeKey        string `json:"scope_key,omitempty"`
	Severity        string `json:"severity"`
	Measure         string `json:"measure,omitempty"`
	Before          string `json:"before,omitempty"`
	After           string `json:"after,omitempty"`
	ThresholdMin    string `json:"threshold_min,omitempty"`
	ThresholdMax    string `json:"threshold_max,omitempty"`
	ThresholdSource string `json:"threshold_source,omitempty"`
	Outcome         string `json:"outcome"`
	Detail          string `json:"detail"`
}

// PreTradeCheckView is a stored check with its results parsed back out —
// Results is jsonb on the row and carries json:"-", so the API never answers
// with the raw column; this is what it answers with instead.
type PreTradeCheckView struct {
	models.PreTradeCheck
	Results []PreTradeRuleResult `json:"results"`
}

var preTradeSeverities = map[string]bool{models.GateHard: true, models.GateSoft: true}

// RunPreTradeCheck simulates a trade and records what it found.
//
// Every attempt is persisted, including a BLOCK on an unapproved security or
// a missing mandate: CoB reg 4 asks for the record of the check, not only of
// the checks that passed.
func RunPreTradeCheck(actor *models.User, input PreTradeCheckInput) (*PreTradeCheckView, error) {
	side := strings.ToUpper(strings.TrimSpace(input.Side))
	if side != models.PreTradeSideBuy && side != models.PreTradeSideSell {
		return nil, BadRequest("side must be BUY or SELL")
	}
	quantity, err := money.NumericFromString(strings.TrimSpace(input.Quantity))
	if err != nil || !quantity.IsPositive() {
		return nil, BadRequest("quantity must be a positive decimal number")
	}
	price, err := money.NumericFromString(strings.TrimSpace(input.EstimatedPrice))
	if err != nil || price.IsNegative() {
		return nil, BadRequest("estimated_price must be a decimal number")
	}
	costs, err := money.NumericFromString(orDefault(strings.TrimSpace(input.EstimatedCosts), "0"))
	if err != nil || costs.IsNegative() {
		return nil, BadRequest("estimated_costs must be a decimal number")
	}
	tradeDate, err := requireDate(input.TradeDate, "trade_date")
	if err != nil {
		return nil, err
	}

	portfolio, err := getPortfolioRow(input.PortfolioID)
	if err != nil {
		return nil, err
	}
	security, err := loadSecurity(input.SecurityID)
	if err != nil {
		return nil, err
	}
	client, err := getClientProfile(portfolio.ClientID)
	if err != nil {
		return nil, err
	}

	check := &models.PreTradeCheck{
		ID: uuid.NewString(), OrderID: input.OrderID,
		PortfolioID: portfolio.ID, SecurityID: security.ID, Side: side,
		Quantity: quantity, EstimatedPrice: price, EstimatedCosts: costs,
		TradeDate:            tradeDate,
		RiskToleranceAtCheck: client.RiskTolerance,
		CheckedByUserID:      actor.ID, CheckedByName: actor.Name, CheckedAt: time.Now(),
	}

	var results []PreTradeRuleResult

	// Step 1: the security has to be tradeable at all. Nothing past this
	// point means anything against an instrument the firm has not approved
	// or Shariah has not cleared.
	if !security.Tradeable() {
		results = append(results, PreTradeRuleResult{
			RuleType: "SECURITY_APPROVAL", Severity: models.GateHard,
			Outcome: models.OutcomeBlock,
			Detail: fmt.Sprintf("%s is not approved to trade (universe %s, Shariah %s)",
				security.Code, security.UniverseStatus, security.ShariahStatus),
		})
		return finaliseCheck(actor, check, results, models.OutcomeBlock, nil)
	}

	// Step 2: a mandate has to be in force to measure the trade against.
	mandate, err := PublishedIPS(portfolio.ID)
	if err != nil {
		return nil, err
	}
	if mandate == nil {
		results = append(results, PreTradeRuleResult{
			RuleType: "MANDATE_IN_FORCE", Severity: models.GateHard,
			Outcome: models.OutcomeBlock,
			Detail:  "no investment policy is in force for this portfolio",
		})
		return finaliseCheck(actor, check, results, models.OutcomeBlock, nil)
	}

	// Step 7 (reported alongside, resolved first since it does not depend on
	// the simulation): suitability.
	suitability, suitabilityDetail := assessSuitability(client.RiskTolerance, security.InstrumentType)
	check.SuitabilityOutcome = suitability

	// Steps 3 and 5: the book as it stands, and the trade's effect on it.
	before, after, delta, err := simulateTrade(portfolio, security, side, quantity, price, costs, tradeDate)
	if err != nil {
		return nil, err
	}

	// Step 4: the price the book would actually be struck on. Checked
	// against the system's own latest active price regardless of what
	// estimated_price the caller typed — that figure is for the consideration
	// math, not a way round the staleness gate.
	results = append(results, priceStalenessResult(security, tradeDate))

	// A sell cannot take a holding negative. Not in the spec's own algorithm,
	// and not a mandate rule — this system has no short positions anywhere,
	// and a pre-trade check is exactly where attempting one should be caught.
	if side == models.PreTradeSideSell {
		results = append(results, sufficientHoldingResult(before, quantity))
	}

	// Step 8: every rule that applies before a trade, before and after.
	rules, err := RulesInForceFor(portfolio.ID, tradeDate)
	if err != nil {
		return nil, err
	}
	for _, rule := range rules {
		if !rule.AppliesPreTrade {
			continue
		}
		results = append(results, evaluateRuleForTrade(rule, portfolio, security, tradeDate,
			before, after, delta))
	}

	// Step 9: BLOCK beats WARN beats PASS, suitability included — a trade
	// unsuitable for the client is refused exactly as a breached cap is.
	overall := suitability
	for _, result := range results {
		overall = worseOutcome(overall, result.Outcome)
	}

	return finaliseCheck(actor, check, results, overall, &suitabilityDetail)
}

// finaliseCheck computes the inputs hash, draws the reference, persists the
// row, and returns the view a caller reads back.
func finaliseCheck(actor *models.User, check *models.PreTradeCheck,
	results []PreTradeRuleResult, overall string, suitabilityDetail *string) (
	*PreTradeCheckView, error) {

	check.OverallOutcome = overall
	if check.SuitabilityOutcome == "" {
		// Short-circuited before suitability was looked up — the instrument
		// could not be traded at all, so nothing was suitable either.
		check.SuitabilityOutcome = models.OutcomeBlock
	}
	check.SnapshotSHA256 = hashPreTradeInputs(check, results)

	payload, err := json.Marshal(results)
	if err != nil {
		return nil, err
	}
	check.Results = string(payload)

	err = withLedgerTransaction(func(tx *gorm.DB) error {
		reference, err := nextPreTradeCheckReference(tx)
		if err != nil {
			return err
		}
		check.Reference = reference
		return tx.Create(check).Error
	})
	if err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleAccounting, "Ran a pre-trade check",
		fmt.Sprintf("%s on %s, %s %s", check.Reference, portfolioLabel(check.PortfolioID),
			check.Side, check.Quantity.StringFixed(0)),
		fmt.Sprintf("%s overall", check.OverallOutcome))

	return &PreTradeCheckView{PreTradeCheck: *check, Results: results}, nil
}

/* ---- Suitability --------------------------------------------------------- */

// assessSuitability is step 7: the matrix cell for this client's tolerance
// and this instrument's type.
//
// A client with no risk tolerance on file is not read as PASS — that would
// be the dangerous default — nor as BLOCK, which would stop every legacy
// client with an incomplete file from trading at all. It is WARN, with the
// reason stated, so a human decides rather than either extreme deciding for
// them.
func assessSuitability(riskTolerance, instrumentType string) (outcome string, detail string) {
	riskTolerance = strings.TrimSpace(riskTolerance)
	if riskTolerance == "" {
		return models.OutcomeWarn, "the client's file carries no risk tolerance to check suitability against"
	}

	var rule models.SuitabilityRule
	err := DB.Where("upper(risk_tolerance) = ? AND instrument_type = ?",
		strings.ToUpper(riskTolerance), instrumentType).First(&rule).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return models.OutcomeWarn, fmt.Sprintf(
				"no suitability cell is on file for a %s client against %s",
				riskTolerance, instrumentType)
		}
		return models.OutcomeWarn, err.Error()
	}
	return rule.Outcome, fmt.Sprintf("%s client against %s: %s", riskTolerance, instrumentType, rule.Outcome)
}

/* ---- The simulation ------------------------------------------------------ */

// tradeSnapshot is the book on one side of the trade — before it, or after.
type tradeSnapshot struct {
	Valuation *models.PortfolioValuation
	Positions []DerivedPosition
}

// tradeDelta is what the trade moves, once and for every rule to read.
type tradeDelta struct {
	ConsiderationBase money.Numeric // signed: positive for a BUY, negative for a SELL
	CostsBase         money.Numeric
	FXRate            money.Numeric
}

// simulateTrade builds the before and after snapshots — steps 3, 5 and 6.
//
// "After" is built by adjusting the live, derived book rather than the last
// stored valuation: a pre-trade check run mid-morning wants this morning's
// prices and this morning's positions, not yesterday's close. The figures it
// produces are never written anywhere; nothing here can be mistaken for an
// actual valuation.
func simulateTrade(portfolio *models.Portfolio, security *models.Security, side string,
	quantity, price, costs money.Numeric, tradeDate string) (
	before, after tradeSnapshot, delta tradeDelta, err error) {

	baseCurrency := strings.ToUpper(strings.TrimSpace(portfolio.Currency))
	if baseCurrency == "" {
		baseCurrency = valuationBaseCurrency
	}

	positions, err := DerivePositions(portfolio.ID, tradeDate, BasisTradeDate)
	if err != nil {
		return before, after, delta, err
	}

	currency := strings.ToUpper(security.Currency)
	if currency == "" {
		currency = baseCurrency
	}
	rate := money.NumericFromInt(1)
	if currency != baseCurrency {
		view, rateErr := RateAsAt(currency, tradeDate)
		if rateErr != nil {
			return before, after, delta, rateErr
		}
		rate = view.KESPer
	}

	considerationNative, err := marketValueOf(quantity, price, security.PriceQuotation)
	if err != nil {
		return before, after, delta, err
	}
	considerationBase := considerationNative.Mul(rate).Money()
	costsBase := costs.Mul(rate).Money()
	if side == models.PreTradeSideSell {
		considerationBase = considerationBase.Neg()
	}
	delta = tradeDelta{ConsiderationBase: considerationBase, CostsBase: costsBase, FXRate: rate}

	beforeLines, beforeNAV, err := liveValuationLines(portfolio.ID, tradeDate, baseCurrency, positions)
	if err != nil {
		return before, after, delta, err
	}
	before = tradeSnapshot{
		Valuation: &models.PortfolioValuation{NetAssetValue: beforeNAV, Lines: beforeLines},
		Positions: positions,
	}

	afterLines, afterPositions := applyDeltaToSnapshot(beforeLines, positions, security, quantity, side, considerationBase)
	// A trade that only swaps cash for a holding of equal value does not
	// move NAV; only what it costs to deal does, whichever direction the
	// trade runs.
	afterNAV := beforeNAV.Sub(costsBase)
	after = tradeSnapshot{
		Valuation: &models.PortfolioValuation{NetAssetValue: afterNAV, Lines: afterLines},
		Positions: afterPositions,
	}
	return before, after, delta, nil
}

// liveValuationLines re-derives what RunPortfolioValuation would, without
// writing anything: one line per holding at today's prices, and the NAV they
// sum to. Reuses the same per-holding pricing and cash derivation the real
// engine runs on, so a pre-trade "before" figure cannot disagree with what a
// valuation run at the same moment would say.
func liveValuationLines(portfolioID, asOf, baseCurrency string, positions []DerivedPosition) (
	[]models.PortfolioValuationLine, money.Numeric, error) {

	var lines []models.PortfolioValuationLine
	investments := money.Numeric{}
	for _, position := range positions {
		if position.Quantity.IsZero() {
			continue
		}
		line, err := valueOneHolding(portfolioID, asOf, baseCurrency, position)
		if err != nil {
			return nil, money.Numeric{}, err
		}
		lines = append(lines, line)
		investments = investments.Add(line.MarketValueBase)
	}

	cash, err := DeriveCash(portfolioID, asOf, BasisSettlementDate)
	if err != nil {
		return nil, money.Numeric{}, err
	}
	settled, receivable, payable, err := cashInBase(cash, baseCurrency, asOf, newInputHasher())
	if err != nil {
		return nil, money.Numeric{}, err
	}
	fees, err := AccruedFeePayable(portfolioID, asOf)
	if err != nil {
		return nil, money.Numeric{}, err
	}

	nav := settled.Add(investments).Add(receivable).Sub(payable).Sub(fees).Money()
	return lines, nav, nil
}

// applyDeltaToSnapshot is step 6's apply(snapshot, delta): the traded
// security's line and position adjusted by the trade, everything else
// carried over unchanged.
func applyDeltaToSnapshot(lines []models.PortfolioValuationLine, positions []DerivedPosition,
	security *models.Security, quantity money.Numeric, side string, considerationBase money.Numeric) (
	[]models.PortfolioValuationLine, []DerivedPosition) {

	afterLines := make([]models.PortfolioValuationLine, len(lines))
	copy(afterLines, lines)
	afterPositions := make([]DerivedPosition, len(positions))
	copy(afterPositions, positions)

	quantityDelta := quantity
	if side == models.PreTradeSideSell {
		quantityDelta = quantity.Neg()
	}

	foundLine := false
	for index, line := range afterLines {
		if line.SecurityID == security.ID {
			line.MarketValueBase = line.MarketValueBase.Add(considerationBase)
			afterLines[index] = line
			foundLine = true
			break
		}
	}
	if !foundLine {
		afterLines = append(afterLines, models.PortfolioValuationLine{
			SecurityID: security.ID, SecurityCode: security.Code,
			AssetClassCode: security.AssetClassCode, Currency: security.Currency,
			Quotation: security.PriceQuotation, MarketValueBase: considerationBase,
		})
	}

	foundPosition := false
	for index, position := range afterPositions {
		if position.SecurityID == security.ID {
			position.Quantity = position.Quantity.Add(quantityDelta)
			afterPositions[index] = position
			foundPosition = true
			break
		}
	}
	if !foundPosition {
		afterPositions = append(afterPositions, DerivedPosition{
			SecurityID: security.ID, SecurityCode: security.Code,
			AssetClassCode: security.AssetClassCode, Currency: security.Currency,
			Quantity: quantityDelta,
		})
	}
	return afterLines, afterPositions
}

/* ---- Evaluating one rule against the trade -------------------------------- */

// evaluateRuleForTrade is step 8 for one rule: measured before, measured
// after, and the outcome the after figure gives.
//
// A FIRM-scoped, PCT_OF_FIRM_AUM rule is answered against the whole firm's
// sums with this one trade's delta added in — §5.2's SQL exactly. Every other
// rule is answered by calling the ordinary per-portfolio evaluator twice,
// once against each snapshot, which is what guarantees a pre-trade "after"
// can never disagree with what the post-trade sweep would say about the
// identical position the next morning: it is the same function.
func evaluateRuleForTrade(rule models.MandateRule, portfolio *models.Portfolio, security *models.Security,
	tradeDate string, before, after tradeSnapshot, delta tradeDelta) PreTradeRuleResult {

	result := PreTradeRuleResult{
		RuleID: rule.ID, RuleType: rule.RuleType, ScopeKey: rule.ScopeKey,
		Severity: rule.Severity, Measure: rule.Measure,
	}

	if rule.Measure == models.MeasurePctOfFirmAUM {
		firmAUM, exposure, label, found, err := firmWideSums(rule, tradeDate)
		if err != nil {
			result.Outcome = models.OutcomeWarn
			result.Detail = err.Error()
			return result
		}
		if !found {
			result.Outcome = models.OutcomePass
			result.Detail = label
			return result
		}
		min, max, source := resolveThreshold(rule)
		result.ThresholdSource = source
		if min != nil {
			result.ThresholdMin = min.StringFixed(2)
		}
		if max != nil {
			result.ThresholdMax = max.StringFixed(2)
		}

		beforeShare, _ := exposure.Mul(hundred).Div(firmAUM)
		result.Before = beforeShare.StringFixed(2)

		included, err := securityCountsTowardRule(rule, security)
		if err != nil {
			result.Outcome = models.OutcomeWarn
			result.Detail = err.Error()
			return result
		}
		afterExposure := exposure
		if included {
			afterExposure = exposure.Add(delta.ConsiderationBase)
		}
		afterAUM := firmAUM.Sub(delta.CostsBase)
		if afterAUM.IsZero() {
			result.Outcome = models.OutcomeWarn
			result.Detail = "the firm would have no AUM to measure against"
			return result
		}
		afterShare, divErr := afterExposure.Mul(hundred).Div(afterAUM)
		if divErr != nil {
			result.Outcome = models.OutcomeWarn
			result.Detail = divErr.Error()
			return result
		}
		result.After = afterShare.StringFixed(2)

		passed, excess := satisfiesRule(rule.Operator, afterShare, min, max)
		result.Outcome = outcomeFor(passed, rule.Severity)
		result.Detail = fmt.Sprintf("%s moves from %s%% to %s%% against %s",
			label, result.Before, result.After, thresholdDescription(rule))
		if !passed {
			result.Detail += fmt.Sprintf(" — outside by %s", excess)
		}
		return result
	}

	beforeEval := evaluateRule(rule, portfolio, before.Valuation, before.Positions, tradeDate)
	afterEval := evaluateRule(rule, portfolio, after.Valuation, after.Positions, tradeDate)

	result.Before = beforeEval.Measured
	result.After = afterEval.Measured
	result.ThresholdMin = afterEval.ThresholdMin
	result.ThresholdMax = afterEval.ThresholdMax
	result.ThresholdSource = afterEval.ThresholdSource
	result.Outcome = outcomeFor(afterEval.Passed, rule.Severity)
	result.Detail = afterEval.Detail
	return result
}

/* ---- The two synthetic checks --------------------------------------------- */

// priceStalenessResult is step 4: the system's own latest active price,
// checked regardless of the estimated_price the caller supplied.
func priceStalenessResult(security *models.Security, tradeDate string) PreTradeRuleResult {
	view, err := PriceAsAt(security.ID, tradeDate, priceTypeFor(security))
	if err != nil {
		return PreTradeRuleResult{
			RuleType: "PRICES_STALE", Severity: models.GateHard,
			Outcome: models.OutcomeBlock,
			Detail:  err.Error(),
		}
	}
	if !view.Stale {
		return PreTradeRuleResult{
			RuleType: "PRICES_STALE", Severity: view.Severity, Outcome: models.OutcomePass,
			Detail: fmt.Sprintf("last priced %s, %d business days old", view.PriceDate, view.AgeBusinessDays),
		}
	}
	return PreTradeRuleResult{
		RuleType: "PRICES_STALE", Severity: view.Severity,
		Outcome: outcomeFor(false, view.Severity),
		Detail: fmt.Sprintf("%s last priced %s (%d business days ago)",
			security.Code, view.PriceDate, view.AgeBusinessDays),
	}
}

// sufficientHoldingResult is the long-only guard: a sell cannot exceed what
// is actually held. Not in the spec's own algorithm and not a mandate rule —
// this ledger has no mechanism for a short position anywhere, and a
// pre-trade check is exactly where attempting one should be caught rather
// than at the posting itself.
func sufficientHoldingResult(before tradeSnapshot, quantity money.Numeric) PreTradeRuleResult {
	held := money.Numeric{}
	for _, position := range before.Positions {
		held = position.Quantity
		break
	}
	for _, position := range before.Positions {
		if position.Quantity.IsPositive() {
			held = position.Quantity
		}
	}
	if !quantity.GreaterThan(held) {
		return PreTradeRuleResult{
			RuleType: "SUFFICIENT_HOLDING", Severity: models.GateHard, Outcome: models.OutcomePass,
			Before: held.StringFixed(0), Detail: fmt.Sprintf("%s held, %s asked for",
				held.StringFixed(0), quantity.StringFixed(0)),
		}
	}
	return PreTradeRuleResult{
		RuleType: "SUFFICIENT_HOLDING", Severity: models.GateHard, Outcome: models.OutcomeBlock,
		Before: held.StringFixed(0),
		Detail: fmt.Sprintf("only %s is held; %s was asked for — this book carries no short positions",
			held.StringFixed(0), quantity.StringFixed(0)),
	}
}

/* ---- Reading -------------------------------------------------------------- */

// PreTradeCheckFor is one check, with its results parsed.
func PreTradeCheckFor(checkID string) (*PreTradeCheckView, error) {
	var check models.PreTradeCheck
	err := DB.Where("id = ? OR reference = ?", checkID, strings.ToUpper(checkID)).First(&check).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("Pre-trade check not found")
		}
		return nil, err
	}
	return viewOf(check)
}

// ListPreTradeChecks is the checks on file, newest first.
func ListPreTradeChecks(portfolioID, orderID string) ([]PreTradeCheckView, error) {
	query := DB.Order("checked_at DESC")
	if strings.TrimSpace(portfolioID) != "" {
		query = query.Where("portfolio_id = ?", portfolioID)
	}
	if strings.TrimSpace(orderID) != "" {
		query = query.Where("order_id = ?", orderID)
	}
	var checks []models.PreTradeCheck
	if err := query.Limit(200).Find(&checks).Error; err != nil {
		return nil, err
	}
	views := make([]PreTradeCheckView, 0, len(checks))
	for _, check := range checks {
		view, err := viewOf(check)
		if err != nil {
			continue
		}
		views = append(views, *view)
	}
	return views, nil
}

// LinkPreTradeCheckToOrder records which order a speculative check became.
func LinkPreTradeCheckToOrder(checkID, orderID string) error {
	return DB.Model(&models.PreTradeCheck{}).Where("id = ?", checkID).
		Update("order_id", orderID).Error
}

func viewOf(check models.PreTradeCheck) (*PreTradeCheckView, error) {
	var results []PreTradeRuleResult
	if check.Results != "" {
		if err := json.Unmarshal([]byte(check.Results), &results); err != nil {
			return nil, err
		}
	}
	return &PreTradeCheckView{PreTradeCheck: check, Results: results}, nil
}

/* ---- Suitability matrix CRUD ---------------------------------------------- */

// defaultSuitabilityMatrix is the firm's starting view of what suits whom,
// editable thereafter through the matrix screen. CA and FD are never
// refused: cash and a Wakala deposit carry no market risk beyond the bank's
// own credit, which this firm's approval of the counterparty already
// stands behind.
var defaultSuitabilityMatrix = []models.SuitabilityRule{
	{RiskTolerance: "Conservative", InstrumentType: models.InstrumentCash, Outcome: models.OutcomePass},
	{RiskTolerance: "Conservative", InstrumentType: models.InstrumentFixedDeposit, Outcome: models.OutcomePass},
	{RiskTolerance: "Conservative", InstrumentType: models.InstrumentSukuk, Outcome: models.OutcomePass},
	{RiskTolerance: "Conservative", InstrumentType: models.InstrumentUnitTrust, Outcome: models.OutcomeWarn,
		Notes: "A pooled vehicle's own mix may run ahead of a conservative mandate; checked case by case."},
	{RiskTolerance: "Conservative", InstrumentType: models.InstrumentProperty, Outcome: models.OutcomeWarn,
		Notes: "Illiquid and lot-sized; suits a conservative client only in modest size."},
	{RiskTolerance: "Conservative", InstrumentType: models.InstrumentEquity, Outcome: models.OutcomeBlock,
		Notes: "Market risk a conservative mandate is not built to carry."},

	{RiskTolerance: "Moderate", InstrumentType: models.InstrumentCash, Outcome: models.OutcomePass},
	{RiskTolerance: "Moderate", InstrumentType: models.InstrumentFixedDeposit, Outcome: models.OutcomePass},
	{RiskTolerance: "Moderate", InstrumentType: models.InstrumentSukuk, Outcome: models.OutcomePass},
	{RiskTolerance: "Moderate", InstrumentType: models.InstrumentUnitTrust, Outcome: models.OutcomePass},
	{RiskTolerance: "Moderate", InstrumentType: models.InstrumentProperty, Outcome: models.OutcomePass},
	{RiskTolerance: "Moderate", InstrumentType: models.InstrumentEquity, Outcome: models.OutcomeWarn,
		Notes: "Within a moderate mandate's tolerance in reasonable size; flagged rather than passed outright."},

	{RiskTolerance: "Aggressive", InstrumentType: models.InstrumentCash, Outcome: models.OutcomePass},
	{RiskTolerance: "Aggressive", InstrumentType: models.InstrumentFixedDeposit, Outcome: models.OutcomePass},
	{RiskTolerance: "Aggressive", InstrumentType: models.InstrumentSukuk, Outcome: models.OutcomePass},
	{RiskTolerance: "Aggressive", InstrumentType: models.InstrumentUnitTrust, Outcome: models.OutcomePass},
	{RiskTolerance: "Aggressive", InstrumentType: models.InstrumentProperty, Outcome: models.OutcomePass},
	{RiskTolerance: "Aggressive", InstrumentType: models.InstrumentEquity, Outcome: models.OutcomePass},
}

// EnsureSuitabilityMatrixSeeded puts the starting matrix on file, once. A
// cell the firm has since changed is left exactly as it stands.
func EnsureSuitabilityMatrixSeeded() {
	var count int64
	if err := DB.Model(&models.SuitabilityRule{}).Count(&count).Error; err != nil || count > 0 {
		return
	}
	for _, rule := range defaultSuitabilityMatrix {
		row := rule
		row.UpdatedAt = time.Now()
		if err := DB.Create(&row).Error; err != nil {
			slogErrorSeed("suitability matrix cell", row.RiskTolerance+"/"+row.InstrumentType, err)
		}
	}
}

// ListSuitabilityMatrix is the matrix as it stands.
func ListSuitabilityMatrix() ([]models.SuitabilityRule, error) {
	var rules []models.SuitabilityRule
	err := DB.Order("risk_tolerance, instrument_type").Find(&rules).Error
	return rules, err
}

// SetSuitabilityCell changes what a client of this tolerance may be sold of
// this instrument type.
//
// Audited with the old and new outcome: widening a cell from BLOCK to PASS
// is how an unsuitable instrument starts reaching clients it should not, and
// that has to be a visible decision.
func SetSuitabilityCell(actor *models.User, riskTolerance, instrumentType, outcome, notes string) (
	*models.SuitabilityRule, error) {

	riskTolerance = strings.TrimSpace(riskTolerance)
	instrumentType = strings.ToUpper(strings.TrimSpace(instrumentType))
	outcome = strings.ToUpper(strings.TrimSpace(outcome))
	if riskTolerance == "" {
		return nil, BadRequest("Name the risk tolerance this cell is for")
	}
	if outcome != models.OutcomePass && outcome != models.OutcomeWarn && outcome != models.OutcomeBlock {
		return nil, BadRequest("A suitability cell is PASS, WARN or BLOCK")
	}

	var before models.SuitabilityRule
	DB.Where("upper(risk_tolerance) = ? AND instrument_type = ?",
		strings.ToUpper(riskTolerance), instrumentType).First(&before)

	rule := models.SuitabilityRule{
		RiskTolerance: riskTolerance, InstrumentType: instrumentType,
		Outcome: outcome, Notes: strings.TrimSpace(notes),
		UpdatedByName: actor.Name, UpdatedAt: time.Now(),
	}
	if err := DB.Save(&rule).Error; err != nil {
		return nil, err
	}

	RecordAuditChange(actor, AuditModuleAccounting, "Changed a suitability cell",
		riskTolerance+" / "+instrumentType, "outcome", before.Outcome, outcome)
	return &rule, nil
}

/* ---- internals ------------------------------------------------------------ */

// worseOutcome is the roll-up ordering: BLOCK outranks WARN outranks PASS.
func worseOutcome(a, b string) string {
	rank := map[string]int{models.OutcomePass: 0, models.OutcomeWarn: 1, models.OutcomeBlock: 2}
	if rank[b] > rank[a] {
		return b
	}
	return a
}

// hashPreTradeInputs is §5.1's determinism claim, made checkable: the same
// portfolio, security, side, quantity, price, date and rule set must always
// hash the same. Over the inputs each result was computed from, not the
// outcomes themselves — hashing the outcome would make the hash agree with
// itself however the arithmetic behaved, which is what an inputs hash exists
// to rule out.
func hashPreTradeInputs(check *models.PreTradeCheck, results []PreTradeRuleResult) string {
	parts := []string{
		check.PortfolioID, check.SecurityID, check.Side,
		check.Quantity.String(), check.EstimatedPrice.String(), check.EstimatedCosts.String(),
		check.TradeDate, check.RiskToleranceAtCheck,
	}
	for _, result := range results {
		parts = append(parts, result.RuleID, result.RuleType, result.Before, result.After)
	}
	digest := sha256.Sum256([]byte(strings.Join(parts, "|")))
	return hex.EncodeToString(digest[:])
}

func nextPreTradeCheckReference(tx *gorm.DB) (string, error) {
	var next int64
	if err := tx.Raw(`SELECT nextval('pre_trade_check_seq')`).Scan(&next).Error; err != nil {
		return "", err
	}
	return fmt.Sprintf("PTC%07d", next), nil
}

func slogErrorSeed(what, which string, err error) {
	slog.Error("Could not seed a "+what, "which", which, "error", err)
}
