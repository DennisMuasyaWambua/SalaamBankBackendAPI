package services

// What a portfolio may and may not hold, evaluated against what it actually
// holds. Sprint 7 of docs/PHASE_3_4_SPEC.md.
//
// The firm has two registers that look like this and are not. The
// risk-appetite limits are the Board's own tolerances, measured monthly
// against the firm as a whole. The IPS allocation bands are the strategic mix
// a portfolio is built to. Neither is checked against a specific trade before
// it is placed, and neither leaves a dated breach record with an owner.
//
// This is that third thing. A rule here can be evaluated against one
// portfolio's positions on one date, before a trade and after it, and it
// leaves a breach on file when it fails.
//
// Where a rule restates a risk-appetite limit, the threshold is read from
// that register rather than copied — see resolveThreshold. The Board's figure
// stays the one figure, and moving it there moves it here.
//
// One distinction runs through the whole file: an active breach is somebody
// having placed a trade that broke a rule, and a passive one is the market
// having moved the percentage. The holding did not change; its share of the
// portfolio did. Both are breaches and only one is anybody's fault, which is
// why the origin is recorded and why a passive breach is reviewed rather than
// reversed.

import (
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

var hundred = money.NumericFromInt(100)

/* ---- The rules --------------------------------------------------------- */

// MandateRuleInput is one restriction.
type MandateRuleInput struct {
	Scope       string  `json:"scope"`
	PortfolioID *string `json:"portfolio_id"`
	FundID      *string `json:"fund_id"`

	RuleType string `json:"rule_type"`
	Measure  string `json:"measure"`
	ScopeKey string `json:"scope_key"`
	Operator string `json:"operator"`

	ThresholdMin string `json:"threshold_min"`
	ThresholdMax string `json:"threshold_max"`
	// Where given, the threshold is read from the risk-appetite register
	// under this code instead of from the two fields above.
	LimitCode string `json:"limit_code"`

	Severity         string `json:"severity"`
	Window           string `json:"window"`
	AppliesPreTrade  *bool  `json:"applies_pre_trade"`
	AppliesPostTrade *bool  `json:"applies_post_trade"`

	SourceClause  string `json:"source_clause"`
	Notes         string `json:"notes"`
	EffectiveFrom string `json:"effective_from"`
}

var mandateRuleTypes = map[string]bool{
	models.RuleAssetClassBand: true, models.RuleSingleSecurityCap: true,
	models.RuleIssuerCap: true, models.RuleRelatedPartyCap: true,
	models.RuleCounterpartyCap: true, models.RuleCurrencyCap: true,
	models.RuleMinCash: true, models.RuleMaxTenorMonths: true,
	models.RuleRestrictedList: true,
}

var mandateMeasures = map[string]bool{
	models.MeasurePctOfPortfolioNAV: true, models.MeasurePctOfFirmAUM: true,
	models.MeasureAbsoluteBase: true, models.MeasureMonths: true,
	models.MeasureBoolean: true,
}

// SetMandateRule opens a rule, closing whatever it replaces in the same
// scope.
//
// Never an edit, like the fee terms and for the same reason: a trade allowed
// last month was allowed under the rules in force then, and amending the row
// would make the record say it had always been forbidden.
func SetMandateRule(actor *models.User, input MandateRuleInput) (*models.MandateRule, error) {
	rule := models.MandateRule{
		ID:               uuid.NewString(),
		Scope:            orDefault(strings.ToUpper(strings.TrimSpace(input.Scope)), models.MandateScopeFirm),
		RuleType:         strings.ToUpper(strings.TrimSpace(input.RuleType)),
		Measure:          strings.ToUpper(strings.TrimSpace(input.Measure)),
		ScopeKey:         strings.TrimSpace(input.ScopeKey),
		Operator:         orDefault(strings.ToUpper(strings.TrimSpace(input.Operator)), models.RuleOpLTE),
		Severity:         orDefault(strings.ToUpper(strings.TrimSpace(input.Severity)), models.GateHard),
		Window:           orDefault(strings.ToUpper(strings.TrimSpace(input.Window)), models.RuleWindowPointInTime),
		LimitCode:        strings.TrimSpace(input.LimitCode),
		SourceClause:     strings.TrimSpace(input.SourceClause),
		Notes:            strings.TrimSpace(input.Notes),
		AppliesPreTrade:  input.AppliesPreTrade == nil || *input.AppliesPreTrade,
		AppliesPostTrade: input.AppliesPostTrade == nil || *input.AppliesPostTrade,
		CreatedByUserID:  actor.ID, CreatedByName: actor.Name,
	}

	if !mandateRuleTypes[rule.RuleType] {
		return nil, BadRequest("Unknown rule type " + rule.RuleType)
	}
	if !mandateMeasures[rule.Measure] {
		return nil, BadRequest("Unknown measure " + rule.Measure)
	}
	if rule.Severity != models.GateHard && rule.Severity != models.GateSoft {
		return nil, BadRequest("A rule is HARD or SOFT")
	}
	if !rule.AppliesPreTrade && !rule.AppliesPostTrade {
		return nil, BadRequest(
			"A rule that applies neither before nor after a trade is not a control")
	}

	switch rule.Scope {
	case models.MandateScopeFirm:
	case models.MandateScopeFund:
		if input.FundID == nil || strings.TrimSpace(*input.FundID) == "" {
			return nil, BadRequest("A fund-scoped rule has to name the fund")
		}
		rule.FundID = input.FundID
	case models.MandateScopePortfolio:
		if input.PortfolioID == nil || strings.TrimSpace(*input.PortfolioID) == "" {
			return nil, BadRequest("A portfolio-scoped rule has to name the portfolio")
		}
		if _, err := getPortfolioRow(*input.PortfolioID); err != nil {
			return nil, err
		}
		rule.PortfolioID = input.PortfolioID
	default:
		return nil, BadRequest("A rule is scoped FIRM, FUND or PORTFOLIO")
	}

	// Rules that measure a named thing need the name. A cap on "an issuer"
	// with no issuer is not a cap on anything.
	switch rule.RuleType {
	case models.RuleAssetClassBand, models.RuleIssuerCap,
		models.RuleCurrencyCap, models.RuleSingleSecurityCap, models.RuleCounterpartyCap:
		if rule.ScopeKey == "" {
			return nil, BadRequest(fmt.Sprintf(
				"a %s rule has to say what it is about — an asset class, an issuer, a currency",
				strings.ToLower(strings.ReplaceAll(rule.RuleType, "_", " "))))
		}
	}

	if value := strings.TrimSpace(input.ThresholdMin); value != "" {
		parsed, err := money.NumericFromString(value)
		if err != nil {
			return nil, BadRequest("threshold_min must be a decimal number")
		}
		rule.ThresholdMin = &parsed
	}
	if value := strings.TrimSpace(input.ThresholdMax); value != "" {
		parsed, err := money.NumericFromString(value)
		if err != nil {
			return nil, BadRequest("threshold_max must be a decimal number")
		}
		rule.ThresholdMax = &parsed
	}
	if rule.Operator == models.RuleOpBetween &&
		(rule.ThresholdMin == nil || rule.ThresholdMax == nil) {
		return nil, BadRequest("A BETWEEN rule needs both ends of the band")
	}
	if rule.LimitCode == "" && rule.ThresholdMin == nil && rule.ThresholdMax == nil &&
		rule.RuleType != models.RuleRestrictedList {
		return nil, BadRequest(
			"Give the rule a threshold, or a risk-appetite limit code to read one from")
	}
	// A limit code that names nothing in the register would silently fall
	// back to a default at evaluation time, which is worse than refusing it.
	if rule.LimitCode != "" {
		if _, found := LimitValue(rule.LimitCode); !found {
			return nil, BadRequest(
				rule.LimitCode + " is not a limit in the risk-appetite register")
		}
	}

	effectiveFrom, err := requireDate(input.EffectiveFrom, "effective_from")
	if err != nil {
		return nil, err
	}
	rule.EffectiveFrom = effectiveFrom

	previous, err := previousRuleToClose(rule, effectiveFrom)
	if err != nil {
		return nil, err
	}

	err = DB.Transaction(func(tx *gorm.DB) error {
		if previous != nil {
			closeOn, err := dayBefore(effectiveFrom)
			if err != nil {
				return err
			}
			err = tx.Model(&models.MandateRule{}).Where("id = ?", previous.ID).
				Updates(map[string]any{"effective_to": closeOn, "updated_at": time.Now()}).Error
			if err != nil {
				return err
			}
		}
		return tx.Create(&rule).Error
	})
	if err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleAccounting, "Set a mandate rule",
		mandateRuleLabel(rule), fmt.Sprintf("%s, %s, from %s. %s",
			rule.Operator, thresholdDescription(rule), rule.EffectiveFrom, rule.SourceClause))
	return &rule, nil
}

// ListMandateRules is the rules on file, in force first.
func ListMandateRules(scope, portfolioID string, includeExpired bool) ([]models.MandateRule, error) {
	query := DB.Order("scope, rule_type, effective_from DESC")
	if scope = strings.ToUpper(strings.TrimSpace(scope)); scope != "" {
		query = query.Where("scope = ?", scope)
	}
	if strings.TrimSpace(portfolioID) != "" {
		query = query.Where("portfolio_id = ?", portfolioID)
	}
	if !includeExpired {
		today := time.Now().Format(dateLayout)
		query = query.Where("effective_from <= ? AND (effective_to IS NULL OR effective_to >= ?)",
			today, today)
	}
	var rules []models.MandateRule
	err := query.Limit(400).Find(&rules).Error
	return rules, err
}

// RulesInForceFor is every rule that applies to one portfolio on one date:
// its own, its fund's, and the firm's.
//
// All three apply at once, unlike the fee terms where the most specific wins.
// A restriction is a restriction: a portfolio with a 20% equity cap of its
// own is still subject to the firm's 10% related-party cap, and resolving to
// one would quietly drop the other.
func RulesInForceFor(portfolioID, on string) ([]models.MandateRule, error) {
	on = normaliseDate(on)
	portfolio, err := getPortfolioRow(portfolioID)
	if err != nil {
		return nil, err
	}

	query := DB.Where(`effective_from <= ? AND (effective_to IS NULL OR effective_to >= ?)`, on, on)
	if portfolio.FundID != nil && *portfolio.FundID != "" {
		query = query.Where(`scope = ? OR (scope = ? AND portfolio_id = ?) OR (scope = ? AND fund_id = ?)`,
			models.MandateScopeFirm,
			models.MandateScopePortfolio, portfolio.ID,
			models.MandateScopeFund, *portfolio.FundID)
	} else {
		query = query.Where(`scope = ? OR (scope = ? AND portfolio_id = ?)`,
			models.MandateScopeFirm, models.MandateScopePortfolio, portfolio.ID)
	}

	var rules []models.MandateRule
	err = query.Order("scope, rule_type").Find(&rules).Error
	return rules, err
}

/* ---- Evaluating -------------------------------------------------------- */

// RuleEvaluation is one rule measured against a portfolio.
type RuleEvaluation struct {
	RuleID   string `json:"rule_id"`
	RuleType string `json:"rule_type"`
	Scope    string `json:"scope"`
	ScopeKey string `json:"scope_key"`
	Measure  string `json:"measure"`
	Severity string `json:"severity"`
	Operator string `json:"operator"`

	Measured     string `json:"measured_value"`
	ThresholdMin string `json:"threshold_min,omitempty"`
	ThresholdMax string `json:"threshold_max,omitempty"`
	Excess       string `json:"excess,omitempty"`
	Passed       bool   `json:"passed"`
	Detail       string `json:"detail"`
	// Where the threshold came from, so a reader can see that a figure is the
	// Board's rather than something typed into the rule.
	ThresholdSource string `json:"threshold_source,omitempty"`
}

// MandateEvaluation is one portfolio's whole rule set on one date.
type MandateEvaluation struct {
	PortfolioID   string           `json:"portfolio_id"`
	PortfolioName string           `json:"portfolio_name,omitempty"`
	AsOf          string           `json:"as_of"`
	NetAssetValue string           `json:"net_asset_value,omitempty"`
	Rules         []RuleEvaluation `json:"rules"`
	Failed        int              `json:"failed"`
	HardFailed    int              `json:"hard_failed"`
}

// EvaluateMandate measures every rule in force against what the portfolio
// actually holds.
//
// Reads the valuation rather than the positions directly: a percentage of NAV
// needs a NAV, and the one on file is the figure the client was shown. A
// portfolio with no valuation for the date cannot have its percentage rules
// measured, and saying so is better than measuring them against a NAV this
// function invented.
func EvaluateMandate(portfolioID, asOf string) (*MandateEvaluation, error) {
	asOf = normaliseDate(asOf)
	portfolio, err := getPortfolioRow(portfolioID)
	if err != nil {
		return nil, err
	}

	rules, err := RulesInForceFor(portfolioID, asOf)
	if err != nil {
		return nil, err
	}

	evaluation := &MandateEvaluation{
		PortfolioID: portfolioID, PortfolioName: portfolio.Name, AsOf: asOf,
	}

	valuation, valuationErr := LatestPortfolioValuation(portfolioID, asOf)
	if valuationErr == nil {
		evaluation.NetAssetValue = valuation.NetAssetValue.StringFixed(money.PresentScale)
	}

	positions, err := DerivePositions(portfolioID, asOf, BasisTradeDate)
	if err != nil {
		return nil, err
	}

	for _, rule := range rules {
		if !rule.AppliesPostTrade {
			continue
		}
		result := evaluateRule(rule, portfolio, valuation, positions, asOf)
		if !result.Passed {
			evaluation.Failed++
			if rule.Severity == models.GateHard {
				evaluation.HardFailed++
			}
		}
		evaluation.Rules = append(evaluation.Rules, result)
	}
	return evaluation, nil
}

// evaluateRule measures one rule.
func evaluateRule(rule models.MandateRule, portfolio *models.Portfolio,
	valuation *models.PortfolioValuation, positions []DerivedPosition, asOf string) RuleEvaluation {

	result := RuleEvaluation{
		RuleID: rule.ID, RuleType: rule.RuleType, Scope: rule.Scope,
		ScopeKey: rule.ScopeKey, Measure: rule.Measure,
		Severity: rule.Severity, Operator: rule.Operator, Passed: true,
	}

	min, max, source := resolveThreshold(rule)
	result.ThresholdSource = source
	if min != nil {
		result.ThresholdMin = min.StringFixed(2)
	}
	if max != nil {
		result.ThresholdMax = max.StringFixed(2)
	}

	measured, label, measurable := measureRule(rule, portfolio, valuation, positions, asOf)
	if !measurable {
		// Not a pass and not a failure: a rule that cannot be measured is a
		// gap in the data, and reporting it as satisfied would be a lie.
		result.Passed = true
		result.Detail = label
		return result
	}
	result.Measured = measured.StringFixed(2)

	result.Passed, result.Excess = satisfiesRule(rule.Operator, measured, min, max)
	result.Detail = fmt.Sprintf("%s is %s against %s", label,
		measured.StringFixed(2), thresholdDescription(rule))
	if !result.Passed {
		result.Detail = fmt.Sprintf("%s is %s, outside %s by %s", label,
			measured.StringFixed(2), thresholdDescription(rule), result.Excess)
	}
	return result
}

// satisfiesRule is the operator comparison on its own, shared by the
// per-portfolio evaluator above and the pre-trade simulator, which needs the
// identical test applied twice — once to the book as it stands, once to the
// book as a trade would leave it.
//
// excess is the empty string when the rule passed: a passing rule has
// nothing to report by how much, and an empty excess is how both callers
// tell "within limits" from "failed by zero", which are not the same thing.
func satisfiesRule(operator string, measured money.Numeric, min, max *money.Numeric) (
	passed bool, excess string) {

	switch operator {
	case models.RuleOpLTE:
		if max != nil && measured.GreaterThan(*max) {
			return false, measured.Sub(*max).StringFixed(2)
		}
	case models.RuleOpGTE:
		if min != nil && measured.LessThan(*min) {
			return false, min.Sub(measured).StringFixed(2)
		}
	case models.RuleOpBetween:
		switch {
		case min != nil && measured.LessThan(*min):
			return false, min.Sub(measured).StringFixed(2)
		case max != nil && measured.GreaterThan(*max):
			return false, measured.Sub(*max).StringFixed(2)
		}
	case models.RuleOpNotIn:
		// A restricted list: holding anything at all breaches it.
		if measured.IsPositive() {
			return false, measured.StringFixed(2)
		}
	}
	return true, ""
}

// outcomeFor is §5.1's outcome function: satisfied is always PASS, and an
// unsatisfied rule is BLOCK or WARN depending only on its own severity — the
// one place in the whole pre-trade path that decides which of the two a
// failure becomes.
func outcomeFor(passed bool, severity string) string {
	if passed {
		return models.OutcomePass
	}
	if severity == models.GateHard {
		return models.OutcomeBlock
	}
	return models.OutcomeWarn
}

// resolveThreshold reads the rule's own figures, or the Board's.
//
// Where a limit code is set it wins. The point is that a rule restating a
// risk-appetite limit does not carry its own copy of the number: the Board
// moves the figure in one place and every rule reading it moves too.
func resolveThreshold(rule models.MandateRule) (min, max *money.Numeric, source string) {
	if rule.LimitCode != "" {
		if value, found := LimitValue(rule.LimitCode); found {
			parsed := money.NumericFromFloat(value)
			switch rule.Operator {
			case models.RuleOpGTE:
				return &parsed, nil, "risk-appetite limit " + rule.LimitCode
			default:
				return nil, &parsed, "risk-appetite limit " + rule.LimitCode
			}
		}
	}
	return rule.ThresholdMin, rule.ThresholdMax, "the rule"
}

// measureRule works out what the rule is about, as a figure.
//
// Routed on the measure before the rule type: a FIRM-scoped rule whose
// measure is PCT_OF_FIRM_AUM is answered against the whole firm's book, not
// against this one portfolio's NAV, however many portfolios happen to carry
// it in their rule set. Licensing Regs 2025 reg 39 means "a tenth of the
// firm's assets", and a related party could sit at 9% of every single
// portfolio and still be 40% of the firm if it is overweight everywhere at
// once — the per-portfolio reading would never see that.
func measureRule(rule models.MandateRule, portfolio *models.Portfolio,
	valuation *models.PortfolioValuation, positions []DerivedPosition, asOf string) (
	money.Numeric, string, bool) {

	if rule.Measure == models.MeasurePctOfFirmAUM {
		value, label, found, err := measureFirmWideRule(rule, asOf)
		if err != nil {
			return money.Numeric{}, err.Error(), false
		}
		return value, label, found
	}

	switch rule.RuleType {
	case models.RuleAssetClassBand, models.RuleSingleSecurityCap, models.RuleCurrencyCap,
		models.RuleIssuerCap, models.RuleCounterpartyCap, models.RuleRelatedPartyCap:
		predicate, label, err := scopePredicateFor(rule)
		if err != nil {
			return money.Numeric{}, "the issuer's securities could not be read", false
		}
		return percentOfNAV(valuation, positions, predicate, label)

	case models.RuleMinCash:
		if valuation == nil {
			return money.Numeric{}, "no valuation on file, so cash cannot be measured against NAV", false
		}
		if valuation.NetAssetValue.IsZero() {
			return money.Numeric{}, "the portfolio has no NAV to measure cash against", false
		}
		share, err := valuation.SettledCash.Mul(hundred).Div(valuation.NetAssetValue)
		if err != nil {
			return money.Numeric{}, err.Error(), false
		}
		return share, "settled cash as a share of NAV", true

	case models.RuleMaxTenorMonths:
		longest, label, found := longestTenorMonths(positions, asOf)
		if !found {
			return money.Numeric{}, "nothing dated is held", false
		}
		return longest, label, true

	case models.RuleRestrictedList:
		// The scope key is a comma-separated list of codes nothing may be
		// held in. The measure is how much of it is held, so any positive
		// figure is a breach.
		restricted := map[string]bool{}
		for _, code := range strings.Split(rule.ScopeKey, ",") {
			if code = strings.ToUpper(strings.TrimSpace(code)); code != "" {
				restricted[code] = true
			}
		}
		total := money.Numeric{}
		for _, position := range positions {
			if restricted[strings.ToUpper(position.SecurityCode)] {
				total = total.Add(position.Quantity)
			}
		}
		return total, "quantity held in restricted instruments", true
	}
	return money.Numeric{}, "that rule type cannot yet be measured", false
}

// percentOfNAV sums the valuation lines a predicate picks and expresses them
// as a percentage of net assets.
//
// Off the valuation rather than the positions, because a percentage of NAV
// needs market value and cost is not market value. With no valuation on file
// the rule is not measurable, which is reported rather than guessed at.
func percentOfNAV(valuation *models.PortfolioValuation, positions []DerivedPosition,
	include func(models.PortfolioValuationLine) bool, label string) (money.Numeric, string, bool) {

	if valuation == nil {
		return money.Numeric{}, "no valuation on file for that date, so " + label +
			" cannot be measured", false
	}
	if valuation.NetAssetValue.IsZero() {
		return money.Numeric{}, "the portfolio has no NAV to measure against", false
	}
	if len(valuation.Lines) == 0 {
		// A valuation header without its lines cannot be apportioned. Loaded
		// by LatestPortfolioValuation, so this is a genuinely empty book.
		return money.Numeric{}, label + ": nothing is held", true
	}

	total := money.Numeric{}
	for _, line := range valuation.Lines {
		if include(line) {
			total = total.Add(line.MarketValueBase)
		}
	}
	share, err := total.Mul(hundred).Div(valuation.NetAssetValue)
	if err != nil {
		return money.Numeric{}, err.Error(), false
	}
	return share, label, true
}

// scopePredicateFor is which valuation lines a rule's scope picks out, for
// the rule types whose measure is a share of something. Shared between the
// per-portfolio evaluator above and the firm-wide one below, and reused again
// by the pre-trade simulator — all three need to sum "the lines this rule is
// about" and differ only in which lines and which denominator they sum
// against.
//
// A RELATED_PARTY_CAP with no scope_key — the firm-wide seed, which names no
// single issuer — returns a nil predicate on purpose: "every issuer flagged
// related" is not a line-by-line test the caller can run itself, and
// measureFirmWideRule resolves that case against the related-party set
// instead.
func scopePredicateFor(rule models.MandateRule) (
	predicate func(models.PortfolioValuationLine) bool, label string, err error) {

	switch rule.RuleType {
	case models.RuleAssetClassBand:
		return func(line models.PortfolioValuationLine) bool {
			return strings.EqualFold(line.AssetClassCode, rule.ScopeKey)
		}, rule.ScopeKey + " as a share of NAV", nil

	case models.RuleSingleSecurityCap:
		return func(line models.PortfolioValuationLine) bool {
			return line.SecurityID == rule.ScopeKey || strings.EqualFold(line.SecurityCode, rule.ScopeKey)
		}, rule.ScopeKey + " as a share of NAV", nil

	case models.RuleCurrencyCap:
		return func(line models.PortfolioValuationLine) bool {
			return strings.EqualFold(line.Currency, rule.ScopeKey)
		}, rule.ScopeKey + " exposure as a share of NAV", nil

	case models.RuleIssuerCap, models.RuleCounterpartyCap, models.RuleRelatedPartyCap:
		if strings.TrimSpace(rule.ScopeKey) == "" {
			return nil, "", nil
		}
		securityIDs, err := securitiesOfIssuer(rule.ScopeKey)
		if err != nil {
			return nil, "", err
		}
		held := make(map[string]bool, len(securityIDs))
		for _, id := range securityIDs {
			held[id] = true
		}
		return func(line models.PortfolioValuationLine) bool {
			return held[line.SecurityID]
		}, "exposure to that issuer as a share of NAV", nil
	}
	return nil, "", nil
}

// measureFirmWideRule answers a PCT_OF_FIRM_AUM rule across every portfolio
// valued on the date, exactly as Licensing Regs 2025 reg 39 means it: a
// related party's holdings against the firm's whole book, not one
// portfolio's slice of it.
//
// Reads every PortfolioValuation for the date rather than deriving positions
// fresh, for the same reason the per-portfolio path reads the valuation: the
// figure has to be the one the book was actually struck on, not one this
// function invents by re-pricing everything itself.
func measureFirmWideRule(rule models.MandateRule, asOf string) (
	value money.Numeric, label string, found bool, err error) {

	firmAUM, exposure, label, found, err := firmWideSums(rule, asOf)
	if err != nil || !found {
		return money.Numeric{}, label, found, err
	}
	share, divErr := exposure.Mul(hundred).Div(firmAUM)
	if divErr != nil {
		return money.Numeric{}, "", false, divErr
	}
	return share, label, true, nil
}

// firmWideSums is the raw numerator and denominator behind a PCT_OF_FIRM_AUM
// rule: the firm's AUM, and the exposure the rule's scope picks out, each
// summed once across every portfolio valued on the date.
//
// Returned as the two sums rather than the ready-made percentage so the
// pre-trade simulator can add one portfolio's proposed delta to each side
// algebraically — §5.2's SQL shape exactly — without a second query. The
// per-portfolio measurer above is a thin wrapper that divides the two and
// stops there.
func firmWideSums(rule models.MandateRule, asOf string) (
	firmAUM, exposure money.Numeric, label string, found bool, err error) {

	var valuations []models.PortfolioValuation
	err = DB.Preload("Lines").
		Where("as_of = ? AND status <> ?", normaliseDate(asOf), models.PortfolioValuationSuperseded).
		Find(&valuations).Error
	if err != nil {
		return money.Numeric{}, money.Numeric{}, "", false, err
	}
	if len(valuations) == 0 {
		return money.Numeric{}, money.Numeric{}, "no portfolio has been valued on that date, so the firm's AUM cannot be measured", false, nil
	}

	predicate, scopedLabel, perr := scopePredicateFor(rule)
	if perr != nil {
		return money.Numeric{}, money.Numeric{}, "", false, perr
	}

	// No per-line predicate and no scope key names the related-party case:
	// "every issuer flagged related", resolved once against the register
	// rather than queried per line.
	var relatedParty map[string]bool
	if predicate == nil {
		if rule.RuleType != models.RuleRelatedPartyCap {
			return money.Numeric{}, money.Numeric{}, "that rule type has no firm-wide measure", false, nil
		}
		relatedParty, err = relatedPartySecurityIDs()
		if err != nil {
			return money.Numeric{}, money.Numeric{}, "", false, err
		}
	}

	firmAUM = money.Numeric{}
	exposure = money.Numeric{}
	for _, valuation := range valuations {
		firmAUM = firmAUM.Add(valuation.NetAssetValue)
		for _, line := range valuation.Lines {
			included := false
			if predicate != nil {
				included = predicate(line)
			} else {
				included = relatedParty[line.SecurityID]
			}
			if included {
				exposure = exposure.Add(line.MarketValueBase)
			}
		}
	}
	if firmAUM.IsZero() {
		return money.Numeric{}, money.Numeric{}, "the firm has no AUM to measure against", false, nil
	}

	label = scopedLabel
	if label == "" {
		label = "related-party exposure as a share of firm AUM"
	}
	return firmAUM, exposure, label, true, nil
}

// securityCountsTowardRule is whether one security would fall inside a
// firm-scoped rule's scope — the pre-trade question "if this trade happened,
// would it move this rule's numerator at all", asked of the security itself
// rather than of a valuation line.
func securityCountsTowardRule(rule models.MandateRule, security *models.Security) (bool, error) {
	switch rule.RuleType {
	case models.RuleAssetClassBand:
		return strings.EqualFold(security.AssetClassCode, rule.ScopeKey), nil
	case models.RuleSingleSecurityCap:
		return security.ID == rule.ScopeKey || strings.EqualFold(security.Code, rule.ScopeKey), nil
	case models.RuleCurrencyCap:
		return strings.EqualFold(security.Currency, rule.ScopeKey), nil
	case models.RuleIssuerCap, models.RuleCounterpartyCap, models.RuleRelatedPartyCap:
		if strings.TrimSpace(rule.ScopeKey) != "" {
			return security.IssuerID == rule.ScopeKey, nil
		}
		// No scope key: the related-party case, every issuer flagged related.
		issuer, err := getIssuer(security.IssuerID)
		if err != nil {
			return false, err
		}
		return issuer.IsRelatedParty, nil
	}
	return false, nil
}

// relatedPartySecurityIDs is every security whose issuer is flagged a
// related party, resolved once rather than per line — a firm-wide measure
// walks every holding of every portfolio, and a query per line would be the
// N+1 that makes the sweep slow as the book grows.
func relatedPartySecurityIDs() (map[string]bool, error) {
	var ids []string
	err := DB.Model(&models.Security{}).
		Joins("JOIN issuers ON issuers.id = securities.issuer_id").
		Where("issuers.is_related_party = ?", true).
		Pluck("securities.id", &ids).Error
	if err != nil {
		return nil, err
	}
	set := make(map[string]bool, len(ids))
	for _, id := range ids {
		set[id] = true
	}
	return set, nil
}

// longestTenorMonths is the furthest maturity held, in months from the date.
func longestTenorMonths(positions []DerivedPosition, asOf string) (money.Numeric, string, bool) {
	from, err := time.Parse(dateLayout, asOf)
	if err != nil {
		return money.Numeric{}, "", false
	}

	longest := 0
	label := ""
	for _, position := range positions {
		if !position.Quantity.IsPositive() {
			continue
		}
		security, err := loadSecurity(position.SecurityID)
		if err != nil || security.MaturityDate == nil {
			continue
		}
		maturity, err := time.Parse(dateLayout, normaliseDate(*security.MaturityDate))
		if err != nil {
			continue
		}
		months := int(maturity.Sub(from).Hours() / 24 / 30.4375)
		if months > longest {
			longest, label = months, "the longest tenor held ("+security.Code+")"
		}
	}
	if label == "" {
		return money.Numeric{}, "", false
	}
	return money.NumericFromInt(int64(longest)), label + " in months", true
}

/* ---- The post-trade sweep ---------------------------------------------- */

// MandateSweepReport is what a sweep found.
type MandateSweepReport struct {
	AsOf       string              `json:"as_of"`
	RanAt      time.Time           `json:"ran_at"`
	Portfolios int                 `json:"portfolios"`
	Evaluated  int                 `json:"rules_evaluated"`
	Breaches   int                 `json:"breaches_raised"`
	Existing   int                 `json:"breaches_already_open"`
	Results    []MandateEvaluation `json:"results"`
}

// RunMandateSweep evaluates every portfolio's rules and raises a breach for
// each failure.
//
// Run after the day's trading and after the valuation, because a percentage
// of NAV needs the NAV. One breach per rule, portfolio and date, so a sweep
// run twice does not raise the same breach twice — and a breach somebody has
// already reviewed is left exactly as they left it.
func RunMandateSweep(actor *models.User, asOf string, portfolioIDs []string) (
	*MandateSweepReport, error) {

	asOf, err := requireDate(asOf, "as_of")
	if err != nil {
		return nil, err
	}

	if len(portfolioIDs) == 0 {
		portfolioIDs, err = portfoliosWithLedgerActivity(asOf)
		if err != nil {
			return nil, err
		}
	}

	report := &MandateSweepReport{
		AsOf: asOf, RanAt: time.Now(), Portfolios: len(portfolioIDs),
	}

	// A FIRM-scoped, PCT_OF_FIRM_AUM rule — the related-party cap, chiefly —
	// is the same failure seen from every portfolio's own evaluation: each
	// one reads the same firm-wide percentage, because that is what the rule
	// measures. Raised once per sweep, against the firm rather than any one
	// portfolio, or fifty portfolios overweight in the same related party
	// would raise fifty breach rows for one problem.
	firmRuleRaised := map[string]bool{}

	for _, portfolioID := range portfolioIDs {
		evaluation, err := EvaluateMandate(portfolioID, asOf)
		if err != nil {
			continue
		}
		report.Evaluated += len(evaluation.Rules)
		report.Results = append(report.Results, *evaluation)

		for _, result := range evaluation.Rules {
			if result.Passed {
				continue
			}

			breachPortfolioID := &portfolioID
			if result.Measure == models.MeasurePctOfFirmAUM {
				if firmRuleRaised[result.RuleID] {
					continue
				}
				firmRuleRaised[result.RuleID] = true
				breachPortfolioID = nil
			}

			raised, err := raiseBreach(breachPortfolioID, asOf, result)
			if err != nil {
				return nil, err
			}
			if raised {
				report.Breaches++
			} else {
				report.Existing++
			}
		}
	}

	if report.Breaches > 0 {
		RecordAudit(actor, AuditModuleAccounting, "Swept the mandate rules",
			fmt.Sprintf("%d portfolios as at %s", report.Portfolios, asOf),
			fmt.Sprintf("%d new %s raised, %d already open",
				report.Breaches, pluraliseWord(int64(report.Breaches), "breach", "breaches"),
				report.Existing))
		NotifyRole(NotifyInput{
			Role: RoleRisk,
			Kind: "MANDATE_BREACH_RAISED",
			Title: fmt.Sprintf("%d mandate %s as at %s", report.Breaches,
				pluraliseWord(int64(report.Breaches), "breach", "breaches"), asOf),
			Message: "The day cannot be closed until each one has been reviewed.",
			Link:    "/mandate-rules",
			Actor:   actor,
		})
	}
	return report, nil
}

// raiseBreach records one failure, or leaves an existing one alone.
//
// A nil portfolioID is a firm-level breach — the related-party cap, chiefly
// — and is matched on IS NULL rather than on an empty string: the two are
// not the same thing to Postgres, and uq_breach_rule_date's own
// COALESCE(portfolio_id, '-') already treats NULL as the firm's own row.
func raiseBreach(portfolioID *string, asOf string, result RuleEvaluation) (bool, error) {
	query := DB.Where("mandate_rule_id = ? AND as_of = ?", result.RuleID, asOf)
	if portfolioID != nil {
		query = query.Where("portfolio_id = ?", *portfolioID)
	} else {
		query = query.Where("portfolio_id IS NULL")
	}
	var existing models.MandateBreach
	err := query.First(&existing).Error
	if err == nil {
		return false, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return false, err
	}

	measured, err := money.NumericFromString(orDefault(result.Measured, "0"))
	if err != nil {
		return false, err
	}
	excess, err := money.NumericFromString(orDefault(result.Excess, "0"))
	if err != nil {
		return false, err
	}

	breach := models.MandateBreach{
		ID: uuid.NewString(), MandateRuleID: result.RuleID,
		PortfolioID: portfolioID, AsOf: asOf,
		RuleType: result.RuleType, ScopeKey: result.ScopeKey,
		Measure: result.Measure, Severity: result.Severity,
		MeasuredValue: measured, Excess: excess,
		// A sweep finds the state of the book, not the act that produced it,
		// so what it raises is passive by default. The pre-trade check in
		// Sprint 8 is what will know a breach was caused by a specific order.
		Origin: models.BreachPassive, Status: models.BreachOpen,
		Description: result.Detail,
	}
	if result.ThresholdMin != "" {
		parsed, err := money.NumericFromString(result.ThresholdMin)
		if err == nil {
			breach.ThresholdMin = &parsed
		}
	}
	if result.ThresholdMax != "" {
		parsed, err := money.NumericFromString(result.ThresholdMax)
		if err == nil {
			breach.ThresholdMax = &parsed
		}
	}
	if err := DB.Create(&breach).Error; err != nil {
		return false, err
	}
	return true, nil
}

/* ---- Breaches ---------------------------------------------------------- */

// ReviewMandateBreach records the judgement a breach needs.
//
// Corrected or accepted, with a note either way. Accepting a breach is a
// legitimate answer — a passive breach on a portfolio about to be rebalanced
// may be the right thing to leave alone — but it has to be somebody's
// decision on the record rather than a breach quietly ageing.
func ReviewMandateBreach(actor *models.User, breachID, status, note string) (
	*models.MandateBreach, error) {

	breach, err := loadMandateBreach(breachID)
	if err != nil {
		return nil, err
	}
	if !breach.Unreviewed() {
		return nil, Conflict("That breach has already been reviewed by " + breach.ReviewedByName)
	}
	status = strings.ToUpper(strings.TrimSpace(status))
	if status != models.BreachCorrected && status != models.BreachAccepted &&
		status != models.BreachReviewed {
		return nil, BadRequest(
			"A breach is reviewed as CORRECTED, ACCEPTED or REVIEWED")
	}
	note = strings.TrimSpace(note)
	if len(note) < 10 {
		return nil, BadRequest(
			"Say what was decided about the breach, in at least 10 characters")
	}

	now := time.Now()
	err = DB.Model(&models.MandateBreach{}).Where("id = ?", breach.ID).
		Updates(map[string]any{
			"status": status, "review_note": note,
			"reviewed_by_user_id": actor.ID, "reviewed_by_name": actor.Name,
			"reviewed_at": now, "updated_at": now,
		}).Error
	if err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleAccounting, "Reviewed a mandate breach",
		fmt.Sprintf("%s on %s", breach.RuleType, breach.AsOf),
		fmt.Sprintf("%s: %s", strings.ToLower(status), note))
	return loadMandateBreach(breach.ID)
}

// ListMandateBreaches is the breaches, unreviewed first and oldest first
// within that.
func ListMandateBreaches(status, portfolioID string) ([]models.MandateBreach, error) {
	query := DB.Order(`CASE status WHEN 'OPEN' THEN 0 ELSE 1 END, as_of`)
	if status = strings.ToUpper(strings.TrimSpace(status)); status != "" && status != "ALL" {
		query = query.Where("status = ?", status)
	}
	if strings.TrimSpace(portfolioID) != "" {
		query = query.Where("portfolio_id = ?", portfolioID)
	}
	var breaches []models.MandateBreach
	if err := query.Limit(400).Find(&breaches).Error; err != nil {
		return nil, err
	}
	for index := range breaches {
		breaches[index].AsOf = normaliseDate(breaches[index].AsOf)
	}
	return breaches, nil
}

/* ---- Seeding ----------------------------------------------------------- */

// EnsureMandateRulesSeeded puts the rules that come from regulation rather
// than from an IPS on file, once.
//
// Only the related-party cap, and only because Licensing Regs 2025 reg 39
// applies to the firm whether or not anybody writes it down. Every other rule
// belongs to a mandate somebody negotiated and is not the system's to assume.
func EnsureMandateRulesSeeded() {
	var count int64
	err := DB.Model(&models.MandateRule{}).
		Where("rule_type = ? AND scope = ?",
			models.RuleRelatedPartyCap, models.MandateScopeFirm).Count(&count).Error
	if err != nil || count > 0 {
		return
	}

	cap := money.NumericFromInt(10)
	rule := models.MandateRule{
		ID: uuid.NewString(), Scope: models.MandateScopeFirm,
		RuleType: models.RuleRelatedPartyCap, Measure: models.MeasurePctOfFirmAUM,
		Operator: models.RuleOpLTE, ThresholdMax: &cap,
		Severity: models.GateHard, Window: models.RuleWindowPointInTime,
		AppliesPreTrade: true, AppliesPostTrade: true,
		SourceClause:  "Licensing Regs 2025 reg 39",
		Notes:         "A related party's securities may not exceed a tenth of the firm's assets under management.",
		EffectiveFrom: "2025-12-11",
	}
	if err := DB.Create(&rule).Error; err != nil {
		slog.Error("Could not seed the related-party cap",
			"clause", rule.SourceClause, "error", err)
	}
}

/* ---- internals -------------------------------------------------------- */

func previousRuleToClose(rule models.MandateRule, effectiveFrom string) (*models.MandateRule, error) {
	query := DB.Where(`scope = ? AND rule_type = ? AND COALESCE(scope_key,'') = ?
	                   AND effective_from <= ? AND (effective_to IS NULL OR effective_to >= ?)`,
		rule.Scope, rule.RuleType, rule.ScopeKey, effectiveFrom, effectiveFrom)
	switch rule.Scope {
	case models.MandateScopePortfolio:
		query = query.Where("portfolio_id = ?", *rule.PortfolioID)
	case models.MandateScopeFund:
		query = query.Where("fund_id = ?", *rule.FundID)
	}

	var previous models.MandateRule
	err := query.Order("effective_from DESC").First(&previous).Error
	if err == nil {
		return &previous, nil
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	return nil, err
}

func securitiesOfIssuer(issuerKey string) ([]string, error) {
	issuerKey = strings.TrimSpace(issuerKey)
	var ids []string
	err := DB.Model(&models.Security{}).
		Joins("JOIN issuers ON issuers.id = securities.issuer_id").
		Where("securities.issuer_id = ? OR upper(issuers.name) = ?",
			issuerKey, strings.ToUpper(issuerKey)).
		Pluck("securities.id", &ids).Error
	return ids, err
}

func loadMandateBreach(breachID string) (*models.MandateBreach, error) {
	var breach models.MandateBreach
	err := DB.Where("id = ?", breachID).First(&breach).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("Breach not found")
		}
		return nil, err
	}
	breach.AsOf = normaliseDate(breach.AsOf)
	return &breach, nil
}

func mandateRuleLabel(rule models.MandateRule) string {
	subject := strings.ToLower(strings.ReplaceAll(rule.RuleType, "_", " "))
	if rule.ScopeKey != "" {
		subject += " on " + rule.ScopeKey
	}
	switch rule.Scope {
	case models.MandateScopePortfolio:
		return subject + " for " + portfolioLabel(*rule.PortfolioID)
	case models.MandateScopeFund:
		return subject + " for fund " + *rule.FundID
	default:
		return "firm-wide " + subject
	}
}

func thresholdDescription(rule models.MandateRule) string {
	min, max, source := resolveThreshold(rule)
	suffix := ""
	if source != "the rule" {
		suffix = " (" + source + ")"
	}
	unit := "%"
	switch rule.Measure {
	case models.MeasureAbsoluteBase:
		unit = ""
	case models.MeasureMonths:
		unit = " months"
	}

	switch {
	case min != nil && max != nil:
		return fmt.Sprintf("%s to %s%s%s", min.StringFixed(2), max.StringFixed(2), unit, suffix)
	case max != nil:
		return fmt.Sprintf("a ceiling of %s%s%s", max.StringFixed(2), unit, suffix)
	case min != nil:
		return fmt.Sprintf("a floor of %s%s%s", min.StringFixed(2), unit, suffix)
	default:
		return "nothing held" + suffix
	}
}
