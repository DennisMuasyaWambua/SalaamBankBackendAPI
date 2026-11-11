package services

// Model portfolios, drift, and rebalancing across many mandates at once.
//
// The guide's §3 asks for three things on one screen — "Model portfolios,
// drift per client, rebalancing across many portfolios" — and its glossary
// defines rebalancing as "trading a portfolio back to its target allocation
// or model". The three are really one chain: a model states the split, drift
// measures how far a mandate has moved from it, and a proposal says what it
// would take to close the gap.
//
// Where the target comes from. A portfolio following a model is measured
// against the model; one that follows none is measured against its own
// approved allocation version (allocations.go), which is the authority for a
// mandate allocated on its own terms. Both are expressed against the same
// asset-class register, so drift means the same thing either way and a list
// mixing the two is still comparable.
//
// Where the actual holding comes from. assetClassTotals over the portfolio's
// approved orders, plus its uninvested cash — the same figures the dashboard,
// the portfolio page and the investment universe all read. Deliberately the
// same source rather than the Phase 3 ledger: the two books are not yet in
// step (see aum.go and the ledger parity gate), and a drift figure that
// disagreed with the allocation shown on the portfolio's own page would be
// worse than useless.
//
// What this never does is place an order. A model is stated at asset-class
// level; which sukuk, which deposit, which counterparty is a dealer's
// decision, made on the orders screen under the approval every other order
// gets. A proposal here is the arithmetic, not the instruction.

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

/* ---- Keeping models ------------------------------------------------------ */

// ModelAllocationInput is one line of a model as the desk states it.
type ModelAllocationInput struct {
	AssetClassID string  `json:"asset_class_id"`
	TargetPct    float64 `json:"target_pct"`
	MinPct       float64 `json:"min_pct"`
	MaxPct       float64 `json:"max_pct"`
}

// ModelPortfolioInput is a model and its lines together: a model without an
// allocation is not a model, so the two are saved as one act.
type ModelPortfolioInput struct {
	Code              string                 `json:"code"`
	Name              string                 `json:"name"`
	Description       string                 `json:"description"`
	RiskTolerance     string                 `json:"risk_tolerance"`
	DriftTolerancePct float64                `json:"drift_tolerance_pct"`
	Lines             []ModelAllocationInput `json:"lines"`
}

// modelTotalTolerance is the rounding a model's lines may miss 100% by. Two
// decimal places across a dozen lines will not always land exactly.
const modelTotalTolerance = 0.01

// defaultDriftTolerancePct is how far a holding may sit from its target
// before the model asks for it back, where a model does not say.
const defaultDriftTolerancePct = 5.0

// CreateModelPortfolio opens a model as a draft.
//
// Drafts rather than live targets on purpose: a model drives what many
// clients' money is traded into, so it takes the same approve-before-use
// discipline an allocation version does, and for the same reason.
func CreateModelPortfolio(actor *models.User, input ModelPortfolioInput) (*models.ModelPortfolio, error) {
	code := strings.ToUpper(strings.TrimSpace(input.Code))
	name := strings.TrimSpace(input.Name)
	if code == "" {
		return nil, BadRequest("A model needs a code")
	}
	if name == "" {
		return nil, BadRequest("A model needs a name")
	}

	var clash models.ModelPortfolio
	err := DB.Where("code = ?", code).First(&clash).Error
	if err == nil {
		return nil, Conflict("A model with the code " + code + " already exists")
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}

	tolerance := input.DriftTolerancePct
	if tolerance <= 0 {
		tolerance = defaultDriftTolerancePct
	}

	model := models.ModelPortfolio{
		ID: uuid.NewString(), Code: code, Name: name,
		Description:   strings.TrimSpace(input.Description),
		RiskTolerance: strings.TrimSpace(input.RiskTolerance),
		// Carried onto every line that does not set its own band.
		DriftTolerancePct: round2(tolerance),
		Status:            models.ModelPortfolioDraft,
		CreatedByUserID:   actor.ID,
		CreatedAt:         time.Now(), UpdatedAt: time.Now(),
	}

	lines, err := modelLinesFrom(model, input.Lines)
	if err != nil {
		return nil, err
	}

	if err := DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Omit("Lines").Create(&model).Error; err != nil {
			return err
		}
		if len(lines) == 0 {
			return nil
		}
		return tx.Create(&lines).Error
	}); err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModulePortfolios, "Created a model portfolio", model.Code,
		fmt.Sprintf("%s, %d line(s), drift tolerance %.2f%%", model.Name, len(lines), model.DriftTolerancePct))
	// Reloaded rather than returning the rows just built: those carry the
	// asset-class id but not the asset class itself, and a caller handed a
	// model whose lines cannot name their own class has to go and fetch it
	// again to show anything.
	return getModelPortfolio(model.ID)
}

// ReplaceModelAllocation rewrites a draft model's lines.
//
// Only while it is a draft: once a model is approved, mandates are being
// traded against it, and changing the target under them silently is exactly
// what versioning exists to prevent. An approved model is retired and
// replaced rather than edited.
func ReplaceModelAllocation(actor *models.User, modelID string, lines []ModelAllocationInput) (
	*models.ModelPortfolio, error) {

	model, err := getModelPortfolio(modelID)
	if err != nil {
		return nil, err
	}
	if model.Status != models.ModelPortfolioDraft {
		return nil, Conflict("Only a draft model can be re-allocated — retire this one and raise its replacement")
	}

	rows, err := modelLinesFrom(*model, lines)
	if err != nil {
		return nil, err
	}

	if err := DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("model_id = ?", model.ID).Delete(&models.ModelAllocation{}).Error; err != nil {
			return err
		}
		if len(rows) == 0 {
			return nil
		}
		return tx.Create(&rows).Error
	}); err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModulePortfolios, "Re-allocated a model portfolio", model.Code,
		fmt.Sprintf("%d line(s)", len(rows)))
	return getModelPortfolio(model.ID)
}

// modelLinesFrom validates an allocation and turns it into rows.
//
// The total is checked but a model that misses 100% is refused rather than
// warned about, unlike a portfolio's own allocation version — that one
// captures legacy mandates as they actually stand, whereas a model is
// written from scratch by somebody choosing the numbers.
func modelLinesFrom(model models.ModelPortfolio, inputs []ModelAllocationInput) ([]models.ModelAllocation, error) {
	if len(inputs) == 0 {
		return []models.ModelAllocation{}, nil
	}

	seen := map[string]bool{}
	total := 0.0
	rows := make([]models.ModelAllocation, 0, len(inputs))

	for _, input := range inputs {
		assetClassID := strings.TrimSpace(input.AssetClassID)
		if assetClassID == "" {
			return nil, BadRequest("Every line names an asset class")
		}
		if seen[assetClassID] {
			return nil, BadRequest("An asset class appears twice in this model")
		}
		seen[assetClassID] = true

		var assetClass models.AssetClass
		if err := DB.Where("id = ?", assetClassID).First(&assetClass).Error; err != nil {
			return nil, BadRequest("One of the lines names an asset class that is not on the register")
		}
		if input.TargetPct < 0 || input.TargetPct > 100 {
			return nil, BadRequest(assetClass.Name + ": a target is between 0 and 100 percent")
		}

		minPct, maxPct := input.MinPct, input.MaxPct
		if minPct == 0 && maxPct == 0 {
			// No band of its own: the model's tolerance either side, clamped
			// so a band never runs past the ends of the scale.
			minPct = math.Max(0, input.TargetPct-model.DriftTolerancePct)
			maxPct = math.Min(100, input.TargetPct+model.DriftTolerancePct)
		}
		if minPct > input.TargetPct || maxPct < input.TargetPct {
			return nil, BadRequest(assetClass.Name + ": the target has to sit inside its own band")
		}

		total += input.TargetPct
		rows = append(rows, models.ModelAllocation{
			ID: uuid.NewString(), ModelID: model.ID, AssetClassID: assetClassID,
			TargetPct: round2(input.TargetPct),
			MinPct:    round2(minPct), MaxPct: round2(maxPct),
			CreatedAt: time.Now(),
		})
	}

	if math.Abs(total-100) > modelTotalTolerance {
		return nil, BadRequest(fmt.Sprintf(
			"A model's targets add to %.2f%%, not 100%% — a model is the whole of a mandate, not part of it", total))
	}
	return rows, nil
}

// ApproveModelPortfolio puts a model into use. Whoever wrote it cannot be
// whoever approves it: a target that drives many clients' trades is a
// posting in everything but name.
func ApproveModelPortfolio(actor *models.User, modelID string) (*models.ModelPortfolio, error) {
	model, err := getModelPortfolio(modelID)
	if err != nil {
		return nil, err
	}
	if model.Status != models.ModelPortfolioDraft {
		return nil, Conflict("Only a draft model can be approved")
	}
	if model.CreatedByUserID == actor.ID {
		return nil, Forbidden("Whoever wrote a model cannot also approve it")
	}
	if len(model.Lines) == 0 {
		return nil, BadRequest("A model with no allocation cannot be approved")
	}

	now := time.Now()
	actorID := actor.ID
	if err := DB.Model(&models.ModelPortfolio{}).Where("id = ?", model.ID).
		Updates(map[string]any{
			"status": models.ModelPortfolioActive, "approved_by_user_id": actorID,
			"approved_at": now, "updated_at": now,
		}).Error; err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModulePortfolios, "Approved a model portfolio", model.Code, model.Name)
	return getModelPortfolio(model.ID)
}

// RetireModelPortfolio takes a model out of use without deleting it: the
// mandates that followed it were traded against it, and that history has to
// stay readable. Portfolios still pointing at it fall back to their own
// approved allocation.
func RetireModelPortfolio(actor *models.User, modelID string) (*models.ModelPortfolio, error) {
	model, err := getModelPortfolio(modelID)
	if err != nil {
		return nil, err
	}
	if model.Status == models.ModelPortfolioRetired {
		return nil, Conflict("This model is already retired")
	}

	if err := DB.Model(&models.ModelPortfolio{}).Where("id = ?", model.ID).
		Updates(map[string]any{
			"status": models.ModelPortfolioRetired, "updated_at": time.Now(),
		}).Error; err != nil {
		return nil, err
	}

	var following int64
	DB.Model(&models.Portfolio{}).Where("model_portfolio_id = ?", model.ID).Count(&following)
	RecordAudit(actor, AuditModulePortfolios, "Retired a model portfolio", model.Code,
		fmt.Sprintf("%d portfolio(s) were following it and now fall back to their own allocation", following))
	return getModelPortfolio(model.ID)
}

// AssignPortfolioToModel puts a mandate on a model, or takes it off one when
// given a blank model.
func AssignPortfolioToModel(actor *models.User, portfolioID, modelID string) (*models.Portfolio, error) {
	var portfolio models.Portfolio
	if err := DB.Where("id = ?", portfolioID).First(&portfolio).Error; err != nil {
		return nil, NotFound("Portfolio not found")
	}

	modelID = strings.TrimSpace(modelID)
	detail := "Follows its own allocation"
	var assigned *string
	if modelID != "" {
		model, err := getModelPortfolio(modelID)
		if err != nil {
			return nil, err
		}
		if model.Status != models.ModelPortfolioActive {
			return nil, BadRequest("Only an approved model can be followed")
		}
		assigned = &model.ID
		detail = "Follows " + model.Code + " " + model.Name
	}

	if err := DB.Model(&models.Portfolio{}).Where("id = ?", portfolio.ID).
		Update("model_portfolio_id", assigned).Error; err != nil {
		return nil, err
	}
	portfolio.ModelPortfolioID = assigned

	RecordAudit(actor, AuditModulePortfolios, "Set a portfolio's model", portfolio.Name, detail)
	return &portfolio, nil
}

func getModelPortfolio(id string) (*models.ModelPortfolio, error) {
	var model models.ModelPortfolio
	err := DB.Preload("Lines.AssetClass").Where("id = ?", id).First(&model).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("Model portfolio not found")
		}
		return nil, err
	}
	sort.SliceStable(model.Lines, func(i, j int) bool {
		return model.Lines[i].TargetPct > model.Lines[j].TargetPct
	})
	return &model, nil
}

// GetModelPortfolio is the same lookup, exported.
func GetModelPortfolio(id string) (*models.ModelPortfolio, error) { return getModelPortfolio(id) }

// ListModelPortfolios is every model, drafts included unless asked otherwise.
func ListModelPortfolios(activeOnly bool) ([]models.ModelPortfolio, error) {
	query := DB.Preload("Lines.AssetClass")
	if activeOnly {
		query = query.Where("status = ?", models.ModelPortfolioActive)
	}
	models_ := []models.ModelPortfolio{}
	if err := query.Order("code").Find(&models_).Error; err != nil {
		return nil, err
	}
	return models_, nil
}

/* ---- Drift ---------------------------------------------------------------- */

// DriftLine is one asset class's distance from its target.
type DriftLine struct {
	AssetClassID   string  `json:"asset_class_id,omitempty"`
	AssetClassName string  `json:"asset_class_name"`
	TargetPct      float64 `json:"target_pct"`
	ActualPct      float64 `json:"actual_pct"`
	// Actual less target. Negative is underweight — the mandate holds less
	// of this class than the model asks for.
	DriftPct float64 `json:"drift_pct"`
	MinPct   float64 `json:"min_pct"`
	MaxPct   float64 `json:"max_pct"`
	// Outside the band, as against merely off target. A portfolio can sit
	// well inside its band and still not be on target, which is why both
	// are reported.
	OutsideBand bool `json:"outside_band"`
	// Held, but the target names this class nowhere — so the target for it
	// is none at all. Flagged separately because "8% over a 40% target" and
	// "8% of something this mandate should not hold" read identically as a
	// percentage and mean very different things.
	OffModel bool `json:"off_model"`

	ActualValue float64 `json:"actual_value"`
	TargetValue float64 `json:"target_value"`
	// What it would take to close the gap: positive is a buy.
	TradeValue float64 `json:"trade_value"`
}

// PortfolioDrift is one mandate measured against whatever target governs it.
type PortfolioDrift struct {
	PortfolioID   string `json:"portfolio_id"`
	PortfolioName string `json:"portfolio_name"`
	ClientID      string `json:"client_id,omitempty"`
	ClientName    string `json:"client_name,omitempty"`

	// Which target this was measured against, and what it is called — a list
	// mixing model-driven and self-allocated mandates has to say which is
	// which.
	TargetSource string `json:"target_source"` // MODEL, ALLOCATION or NONE
	ModelID      string `json:"model_id,omitempty"`
	ModelCode    string `json:"model_code,omitempty"`

	Currency   string  `json:"currency"`
	TotalValue float64 `json:"total_value"`

	Lines []DriftLine `json:"lines"`

	// The largest absolute drift on any line — what a list sorts on, because
	// it is the one number that says how far out a mandate is.
	MaxDriftPct float64 `json:"max_drift_pct"`
	// Lines outside their band.
	LinesOutsideBand int `json:"lines_outside_band"`
	// Worth rebalancing at all: something is outside its band.
	NeedsRebalancing bool `json:"needs_rebalancing"`

	// Why no drift could be measured, where none could.
	Note string `json:"note,omitempty"`
}

// The targets drift can be measured against.
const (
	DriftTargetModel      = "MODEL"
	DriftTargetAllocation = "ALLOCATION"
	DriftTargetNone       = "NONE"
)

// BuildPortfolioDrift measures one mandate against its model, or against its
// own approved allocation where it follows none.
func BuildPortfolioDrift(portfolioID string) (*PortfolioDrift, error) {
	var portfolio models.Portfolio
	if err := DB.Where("id = ?", portfolioID).First(&portfolio).Error; err != nil {
		return nil, NotFound("Portfolio not found")
	}

	book, err := computeBookAUM()
	if err != nil {
		return nil, err
	}
	names, err := clientNameLookup()
	if err != nil {
		return nil, err
	}
	return driftFor(portfolio, book, names)
}

// ListPortfolioDrift measures every mandate, worst drift first — the list a
// manager rebalances from.
//
// Narrowed to one model's followers where a model is named, which is what
// "rebalancing across many portfolios" actually operates on.
func ListPortfolioDrift(modelID string) ([]PortfolioDrift, error) {
	query := DB.Model(&models.Portfolio{})
	if modelID = strings.TrimSpace(modelID); modelID != "" {
		query = query.Where("model_portfolio_id = ?", modelID)
	}
	var portfolios []models.Portfolio
	if err := query.Find(&portfolios).Error; err != nil {
		return nil, err
	}

	book, err := computeBookAUM()
	if err != nil {
		return nil, err
	}
	names, err := clientNameLookup()
	if err != nil {
		return nil, err
	}

	drifts := make([]PortfolioDrift, 0, len(portfolios))
	for _, portfolio := range portfolios {
		drift, err := driftFor(portfolio, book, names)
		if err != nil {
			return nil, err
		}
		drifts = append(drifts, *drift)
	}

	sort.SliceStable(drifts, func(i, j int) bool { return drifts[i].MaxDriftPct > drifts[j].MaxDriftPct })
	return drifts, nil
}

// driftFor does the measuring for one portfolio against whichever target
// governs it.
func driftFor(portfolio models.Portfolio, book *bookAUM, clients map[string]string) (*PortfolioDrift, error) {
	drift := &PortfolioDrift{
		PortfolioID: portfolio.ID, PortfolioName: portfolio.Name,
		ClientID: portfolio.ClientID, ClientName: clients[portfolio.ClientID],
		Currency: baseCurrency, TargetSource: DriftTargetNone,
		Lines: []DriftLine{},
	}

	total := book.ByPortfolio[portfolio.ID]
	drift.TotalValue = round2(total)

	targets, source, modelID, modelCode, err := targetsFor(portfolio)
	if err != nil {
		return nil, err
	}
	drift.TargetSource = source
	drift.ModelID = modelID
	drift.ModelCode = modelCode
	if source == DriftTargetNone {
		drift.Note = "This mandate follows no model and has no approved allocation, so there is no target to measure against."
		return drift, nil
	}
	if total <= 0 {
		drift.Note = "This mandate holds nothing yet, so there is no allocation to drift from its target."
		return drift, nil
	}

	actual, err := actualAllocation(portfolio.ID, book)
	if err != nil {
		return nil, err
	}

	// Every class named by either side: a class held but not in the target
	// is drift too, and the one most worth seeing.
	classNames := map[string]string{}
	for name := range actual {
		classNames[name] = name
	}
	for name := range targets {
		classNames[name] = name
	}

	ordered := make([]string, 0, len(classNames))
	for name := range classNames {
		ordered = append(ordered, name)
	}
	sort.Strings(ordered)

	for _, name := range ordered {
		target, inTarget := targets[name]
		actualValue := actual[name]
		actualPct := actualValue / total * 100

		line := DriftLine{
			AssetClassID: target.assetClassID, AssetClassName: name,
			TargetPct: round2(target.targetPct), ActualPct: round2(actualPct),
			DriftPct: round2(actualPct - target.targetPct),
			MinPct:   round2(target.minPct), MaxPct: round2(target.maxPct),
			ActualValue: round2(actualValue),
			TargetValue: round2(total * target.targetPct / 100),
			OffModel:    !inTarget,
		}
		line.TradeValue = round2(line.TargetValue - line.ActualValue)

		switch {
		case !inTarget:
			// Held, but the target says nothing about this class at all —
			// so the target is none of it. The most off-model a position
			// can be, and the one a rebalance most needs to see: anything
			// held here is outside, however small the percentage looks.
			line.OutsideBand = actualValue > 0
		case target.maxPct > 0 || target.minPct > 0:
			line.OutsideBand = actualPct < target.minPct || actualPct > target.maxPct
		default:
			// In the target, but with no band stated: only the target
			// itself is meaningful, and any holding at all against a 0%
			// target is still outside it.
			line.OutsideBand = target.targetPct == 0 && actualValue > 0
		}
		if line.OutsideBand {
			drift.LinesOutsideBand++
		}
		if absolute := math.Abs(line.DriftPct); absolute > drift.MaxDriftPct {
			drift.MaxDriftPct = absolute
		}
		drift.Lines = append(drift.Lines, line)
	}

	sort.SliceStable(drift.Lines, func(i, j int) bool {
		return math.Abs(drift.Lines[i].DriftPct) > math.Abs(drift.Lines[j].DriftPct)
	})
	drift.MaxDriftPct = round2(drift.MaxDriftPct)
	drift.NeedsRebalancing = drift.LinesOutsideBand > 0
	return drift, nil
}

// modelTarget is one class's target and band, whichever source stated it.
type modelTarget struct {
	assetClassID string
	targetPct    float64
	minPct       float64
	maxPct       float64
}

// targetsFor is the allocation governing one portfolio, keyed by asset-class
// name: the model it follows, or its own approved allocation version.
func targetsFor(portfolio models.Portfolio) (map[string]modelTarget, string, string, string, error) {
	targets := map[string]modelTarget{}

	if portfolio.ModelPortfolioID != nil {
		model, err := getModelPortfolio(*portfolio.ModelPortfolioID)
		if err == nil && model.Status == models.ModelPortfolioActive {
			for _, line := range model.Lines {
				name := ""
				if line.AssetClass != nil {
					name = line.AssetClass.Name
				}
				if name == "" {
					continue
				}
				targets[name] = modelTarget{
					assetClassID: line.AssetClassID, targetPct: line.TargetPct,
					minPct: line.MinPct, maxPct: line.MaxPct,
				}
			}
			if len(targets) > 0 {
				return targets, DriftTargetModel, model.ID, model.Code, nil
			}
		}
	}

	version, err := CurrentAllocation(portfolio.ID)
	if err != nil {
		return nil, "", "", "", err
	}
	if version == nil {
		return targets, DriftTargetNone, "", "", nil
	}
	for _, line := range version.Lines {
		name := ""
		if line.AssetClass != nil {
			name = line.AssetClass.Name
		}
		if name == "" {
			continue
		}
		targets[name] = modelTarget{
			assetClassID: line.AssetClassID, targetPct: line.TargetPct,
			minPct: line.RuleMin, maxPct: line.RuleMax,
		}
	}
	if len(targets) == 0 {
		return targets, DriftTargetNone, "", "", nil
	}
	return targets, DriftTargetAllocation, "", "", nil
}

// actualAllocation is what the mandate actually holds, by asset-class name
// and converted, plus its uninvested cash — the same figures the portfolio's
// own page shows, read the same way.
func actualAllocation(portfolioID string, book *bookAUM) (map[string]float64, error) {
	rows, err := fetchApprovedOrderAmounts(portfolioID)
	if err != nil {
		return nil, err
	}

	actual := map[string]float64{}
	for _, slice := range assetClassTotals(rows, book.Rates) {
		actual[slice.AssetClass] += slice.Amount
	}

	// Cash is never placed through an order, so it never appears in the
	// rows above — but it is unquestionably part of what the mandate holds,
	// and a model that targets cash has to be measured against it. Named by
	// whatever the register calls its cash class, so the line matches the
	// model's own.
	if cash := book.CashByPortfolio[portfolioID]; cash != 0 {
		classes, err := ListAssetClasses(false)
		if err != nil {
			return nil, err
		}
		cashName := "Cash"
		for _, class := range classes {
			if isCashAssetClass(class) {
				cashName = class.Name
				break
			}
		}
		actual[cashName] += cash
	}
	return actual, nil
}

/* ---- Rebalancing --------------------------------------------------------- */

// RebalanceLine is one trade a proposal asks for.
type RebalanceLine struct {
	PortfolioID   string `json:"portfolio_id"`
	PortfolioName string `json:"portfolio_name"`
	ClientName    string `json:"client_name,omitempty"`

	AssetClassID   string `json:"asset_class_id,omitempty"`
	AssetClassName string `json:"asset_class_name"`

	// BUY or SELL — which way the gap closes.
	Side      string  `json:"side"`
	Amount    float64 `json:"amount"`
	Currency  string  `json:"currency"`
	ActualPct float64 `json:"actual_pct"`
	TargetPct float64 `json:"target_pct"`
	DriftPct  float64 `json:"drift_pct"`
}

// RebalanceProposal is what it would take to bring a set of mandates back to
// their targets.
//
// A proposal, never an instruction: nothing here raises an order. A model is
// stated at asset-class level, and which instrument actually gets bought is a
// dealer's decision taken on the orders screen under the usual approval.
type RebalanceProposal struct {
	ModelID   string `json:"model_id,omitempty"`
	ModelCode string `json:"model_code,omitempty"`

	// Only mandates with something outside its band are proposed for, so a
	// run does not generate trades for rounding.
	PortfoliosConsidered int `json:"portfolios_considered"`
	PortfoliosProposed   int `json:"portfolios_proposed"`

	Currency string `json:"currency"`
	// These two should agree to within rounding, and that is worth checking
	// when reading a proposal: rebalancing reallocates a fixed pot rather
	// than adding to it, so if every line is included the buys and the
	// sells net to nothing. A proposal that buys more than it sells is one
	// that has quietly dropped a line — which is exactly what happened
	// while an off-model holding was being passed over as "no band stated".
	TotalBuy  float64 `json:"total_buy"`
	TotalSell float64 `json:"total_sell"`

	Lines []RebalanceLine `json:"lines"`
	// Mandates skipped, and why — a manager rebalancing a model needs to
	// know which of its followers were left out as much as which were not.
	Skipped []RebalanceSkip `json:"skipped,omitempty"`
}

// RebalanceSkip is one mandate left out of a proposal, and why.
type RebalanceSkip struct {
	PortfolioID   string `json:"portfolio_id"`
	PortfolioName string `json:"portfolio_name"`
	Reason        string `json:"reason"`
}

// minimumRebalanceValue keeps a proposal from asking for a trade too small
// to be worth placing. Expressed in the base currency.
const minimumRebalanceValue = 1000.0

// BuildRebalanceProposal works out the trades that would bring every mandate
// following a model — or every mandate at all, where none is named — back to
// its target.
//
// Only lines actually outside their band are proposed for. A mandate 0.4%
// off target is not worth a trade, and a screen that asked for one anyway
// would be ignored within a week.
func BuildRebalanceProposal(modelID string) (*RebalanceProposal, error) {
	drifts, err := ListPortfolioDrift(modelID)
	if err != nil {
		return nil, err
	}

	proposal := &RebalanceProposal{
		Currency: baseCurrency,
		Lines:    []RebalanceLine{}, Skipped: []RebalanceSkip{},
		PortfoliosConsidered: len(drifts),
	}
	if modelID = strings.TrimSpace(modelID); modelID != "" {
		if model, err := getModelPortfolio(modelID); err == nil {
			proposal.ModelID = model.ID
			proposal.ModelCode = model.Code
		}
	}

	for _, drift := range drifts {
		if drift.TargetSource == DriftTargetNone {
			proposal.Skipped = append(proposal.Skipped, RebalanceSkip{
				PortfolioID: drift.PortfolioID, PortfolioName: drift.PortfolioName,
				Reason: "no model and no approved allocation to measure against",
			})
			continue
		}
		if !drift.NeedsRebalancing {
			continue
		}

		proposed := 0
		for _, line := range drift.Lines {
			if !line.OutsideBand {
				continue
			}
			amount := math.Abs(line.TradeValue)
			if amount < minimumRebalanceValue {
				continue
			}
			side := "BUY"
			if line.TradeValue < 0 {
				side = "SELL"
			}
			if side == "BUY" {
				proposal.TotalBuy += amount
			} else {
				proposal.TotalSell += amount
			}
			proposal.Lines = append(proposal.Lines, RebalanceLine{
				PortfolioID: drift.PortfolioID, PortfolioName: drift.PortfolioName,
				ClientName:   drift.ClientName,
				AssetClassID: line.AssetClassID, AssetClassName: line.AssetClassName,
				Side: side, Amount: round2(amount), Currency: baseCurrency,
				ActualPct: line.ActualPct, TargetPct: line.TargetPct, DriftPct: line.DriftPct,
			})
			proposed++
		}
		if proposed > 0 {
			proposal.PortfoliosProposed++
		} else {
			proposal.Skipped = append(proposal.Skipped, RebalanceSkip{
				PortfolioID: drift.PortfolioID, PortfolioName: drift.PortfolioName,
				Reason: fmt.Sprintf("off target, but every trade it needs is under %s",
					plainAmount(minimumRebalanceValue)),
			})
		}
	}

	proposal.TotalBuy = round2(proposal.TotalBuy)
	proposal.TotalSell = round2(proposal.TotalSell)
	return proposal, nil
}
