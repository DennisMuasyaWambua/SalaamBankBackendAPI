package services

// The risk factors a customer is assessed against, and what each counts for.
//
// This is the firm's calibration of its own AML/CFT/CPF risk model, so it is
// data rather than constants: the risk and compliance desk retunes a weight
// as its understanding of the book changes, without a release. It is
// deliberately not the assessor's to touch — the route that writes here asks
// for aml_risk:configure, which only administrators and the risk/compliance
// desk hold, because an assessor who could move the weights could make the
// score come out wherever they wanted.
//
// Changing a weight changes what future assessments score. It never changes
// one already made: an assessment copies the weight each factor carried onto
// its own rows when it is scored.

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// The factor codes the template assesses. Stable identities: an assessment
// records the code, so renaming a factor later leaves past assessments
// readable.
const (
	AmlFactorCustomerType         = "CUSTOMER_TYPE"
	AmlFactorSourceOfWealth       = "SOURCE_OF_WEALTH"
	AmlFactorPoliticalExposure    = "POLITICAL_EXPOSURE"
	AmlFactorProductsUsed         = "INVESTMENT_PRODUCTS_USED"
	AmlFactorInstrumentComplex    = "INSTRUMENT_COMPLEXITY"
	AmlFactorCountryOfOperation   = "COUNTRY_OF_OPERATION"
	AmlFactorTransactionCountries = "TRANSACTION_COUNTRIES"
	AmlFactorExpectedActivity     = "EXPECTED_ACTIVITY_LEVEL"
	AmlFactorTransactionBehaviour = "TRANSACTION_BEHAVIOUR"
)

// defaultAmlFactors is the grid as the firm's template sets it out, used to
// seed a fresh install. Every factor starts weighted 1 — equal within its
// dimension — which scores exactly as the template's plain average does.
// Retuning happens in the database through the configure route, never here.
var defaultAmlFactors = []models.AmlRiskFactor{
	{
		Dimension: models.AmlDimensionCustomer, Code: AmlFactorCustomerType,
		Name:        "Customer Type",
		Description: "What kind of customer this is — an individual, a corporate, a bank or other financial institution, a trust or a pension scheme — and the inherent risk that carries.",
		Weight:      1, SortOrder: 10,
	},
	{
		Dimension: models.AmlDimensionCustomer, Code: AmlFactorSourceOfWealth,
		Name:        "Source of Wealth/Funds",
		Description: "Where the money being placed came from, and how well that is evidenced.",
		Weight:      1, SortOrder: 20,
	},
	{
		Dimension: models.AmlDimensionCustomer, Code: AmlFactorPoliticalExposure,
		Name:        "Political Exposure",
		Description: "Whether the customer, a beneficial owner or a close associate is a politically exposed person.",
		Weight:      1, SortOrder: 30,
	},
	{
		Dimension: models.AmlDimensionProduct, Code: AmlFactorProductsUsed,
		Name:        "Investment Products Used",
		Description: "The products the customer will hold, and how exposed each is to misuse.",
		Weight:      1, SortOrder: 10,
	},
	{
		Dimension: models.AmlDimensionProduct, Code: AmlFactorInstrumentComplex,
		Name:        "Complexity of Instruments",
		Description: "How complex the instruments are, and how far that complexity could obscure the beneficial owner or the flow of funds.",
		Weight:      1, SortOrder: 20,
	},
	{
		Dimension: models.AmlDimensionGeographic, Code: AmlFactorCountryOfOperation,
		Name:        "Country of Residence/Operation",
		Description: "Where the customer is resident or operates, against that jurisdiction's AML/CFT standing.",
		Weight:      1, SortOrder: 10,
	},
	{
		Dimension: models.AmlDimensionGeographic, Code: AmlFactorTransactionCountries,
		Name:        "Countries Involved in Transactions",
		Description: "The jurisdictions the customer's funds are expected to move through.",
		Weight:      1, SortOrder: 20,
	},
	{
		Dimension: models.AmlDimensionTransactional, Code: AmlFactorExpectedActivity,
		Name:        "Expected Activity Level",
		Description: "The size and frequency of activity expected, against what the customer's profile would explain.",
		Weight:      1, SortOrder: 10,
	},
	{
		Dimension: models.AmlDimensionTransactional, Code: AmlFactorTransactionBehaviour,
		Name:        "Transaction Behavior",
		Description: "How the customer actually transacts, and whether that matches what was expected of them.",
		Weight:      1, SortOrder: 20,
	},
}

// EnsureAmlRiskFactorsSeeded lays down the template's grid on a fresh
// install. It never touches a catalogue that already has rows: the weights
// there are the firm's, and a boot must not restate them.
func EnsureAmlRiskFactorsSeeded() {
	var count int64
	if err := DB.Model(&models.AmlRiskFactor{}).Count(&count).Error; err != nil || count > 0 {
		return
	}
	now := time.Now()
	rows := make([]models.AmlRiskFactor, 0, len(defaultAmlFactors))
	for _, factor := range defaultAmlFactors {
		factor.ID = uuid.NewString()
		factor.Active = true
		factor.CreatedAt, factor.UpdatedAt = now, now
		rows = append(rows, factor)
	}
	if err := DB.Create(&rows).Error; err != nil {
		return
	}
}

// AmlDimensionWeights is one dimension of the grid with its factors.
type AmlDimensionWeights struct {
	Dimension string                 `json:"dimension"`
	Name      string                 `json:"name"`
	Factors   []models.AmlRiskFactor `json:"factors"`
	// What the dimension's weights add to, so a screen can show each factor's
	// share of its dimension without working it out itself.
	TotalWeight float64 `json:"total_weight"`
}

// AmlRiskGrid is the whole catalogue, grouped as the template prints it.
type AmlRiskGrid struct {
	Dimensions []AmlDimensionWeights `json:"dimensions"`
	// The bands a total score falls into, so the screen and the assessment
	// document agree on where the thresholds are.
	Bands []AmlRiskBand `json:"bands"`
}

// ListAmlRiskFactors returns the grid. Inactive factors are left out unless
// asked for: they exist only so past assessments still read.
func ListAmlRiskFactors(includeInactive bool) (*AmlRiskGrid, error) {
	query := DB.Order("sort_order, code")
	if !includeInactive {
		query = query.Where("active = ?", true)
	}
	var factors []models.AmlRiskFactor
	if err := query.Find(&factors).Error; err != nil {
		return nil, err
	}

	byDimension := map[string][]models.AmlRiskFactor{}
	for _, factor := range factors {
		byDimension[factor.Dimension] = append(byDimension[factor.Dimension], factor)
	}

	grid := &AmlRiskGrid{
		Dimensions: make([]AmlDimensionWeights, 0, len(models.AmlDimensions)),
		Bands:      AmlRiskBands(),
	}
	for _, dimension := range models.AmlDimensions {
		rows := byDimension[dimension]
		if rows == nil {
			rows = []models.AmlRiskFactor{}
		}
		total := 0.0
		for _, factor := range rows {
			total += factor.Weight
		}
		grid.Dimensions = append(grid.Dimensions, AmlDimensionWeights{
			Dimension:   dimension,
			Name:        models.AmlDimensionNames[dimension],
			Factors:     rows,
			TotalWeight: round4(total),
		})
	}
	return grid, nil
}

// activeAmlFactors is the grid an assessment is built from, in display order.
func activeAmlFactors() ([]models.AmlRiskFactor, error) {
	var factors []models.AmlRiskFactor
	err := DB.Where("active = ?", true).Order("dimension, sort_order, code").
		Find(&factors).Error
	return factors, err
}

// AmlFactorUpdate is what the risk desk may change about a factor. The code
// and the dimension are not among them: an assessment records the code, and
// moving a factor between dimensions would restate what past scores meant.
type AmlFactorUpdate struct {
	Name        *string  `json:"name"`
	Description *string  `json:"description"`
	Weight      *float64 `json:"weight"`
	Active      *bool    `json:"active"`
	SortOrder   *int     `json:"sort_order"`
}

// maxAmlFactorWeight caps a weight at something a person can reason about.
// The figure is relative, so a factor weighted a thousand against its
// neighbours is not a calibration but a mistake.
const maxAmlFactorWeight = 100

// UpdateAmlRiskFactor retunes one factor. Reserved to the roles holding
// aml_risk:configure, which the route enforces.
//
// A dimension is never left with nothing in it: its score is the weighted
// mean of its factors, so the last active factor cannot be deactivated or
// weighted to nothing without the dimension ceasing to have a score at all,
// and the total ceasing to sit on the 4–12 scale the bands are drawn on.
func UpdateAmlRiskFactor(actor *models.User, factorID string, input AmlFactorUpdate) (*models.AmlRiskFactor, error) {
	var factor models.AmlRiskFactor
	if err := DB.Where("id = ? OR code = ?", factorID, strings.ToUpper(strings.TrimSpace(factorID))).
		First(&factor).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("Risk factor not found")
		}
		return nil, err
	}

	updates := map[string]any{"updated_at": time.Now(), "updated_by": actor.ID}
	var changes []string

	if input.Name != nil {
		name := strings.TrimSpace(*input.Name)
		if name == "" {
			return nil, BadRequest("The factor's name is required")
		}
		if len(name) > 160 {
			return nil, BadRequest("The factor's name must be 160 characters or fewer")
		}
		if name != factor.Name {
			updates["name"] = name
			changes = append(changes, fmt.Sprintf("renamed to %s", name))
		}
	}
	if input.Description != nil {
		updates["description"] = strings.TrimSpace(*input.Description)
	}
	if input.SortOrder != nil {
		updates["sort_order"] = *input.SortOrder
	}

	weight, active := factor.Weight, factor.Active
	if input.Weight != nil {
		weight = *input.Weight
		if weight <= 0 {
			return nil, BadRequest("A weight must be greater than nought. To stop assessing a factor, deactivate it instead.")
		}
		if weight > maxAmlFactorWeight {
			return nil, BadRequest(fmt.Sprintf("A weight is relative to the other factors in its dimension; %g is beyond the %d this allows.",
				weight, maxAmlFactorWeight))
		}
		if weight != factor.Weight {
			updates["weight"] = weight
			changes = append(changes, fmt.Sprintf("weight %g → %g", factor.Weight, weight))
		}
	}
	if input.Active != nil && *input.Active != factor.Active {
		active = *input.Active
		updates["active"] = active
		if active {
			changes = append(changes, "reactivated")
		} else {
			changes = append(changes, "deactivated")
		}
	}

	if !active {
		var remaining int64
		if err := DB.Model(&models.AmlRiskFactor{}).
			Where("dimension = ? AND active = ? AND id <> ?", factor.Dimension, true, factor.ID).
			Count(&remaining).Error; err != nil {
			return nil, err
		}
		if remaining == 0 {
			return nil, Conflict(fmt.Sprintf(
				"%s would be left with no factor to score. Every dimension needs at least one, since the total is the four dimensions added together.",
				models.AmlDimensionNames[factor.Dimension]))
		}
	}

	if err := DB.Model(&models.AmlRiskFactor{}).Where("id = ?", factor.ID).
		Updates(updates).Error; err != nil {
		return nil, err
	}

	if len(changes) > 0 {
		RecordAudit(actor, AuditModuleRisk, "Retuned AML risk factor", factor.Code,
			strings.Join(changes, "; "))
	}

	var updated models.AmlRiskFactor
	if err := DB.Where("id = ?", factor.ID).First(&updated).Error; err != nil {
		return nil, err
	}
	return &updated, nil
}

// CreateAmlRiskFactorInput adds a factor the template did not carry.
type CreateAmlRiskFactorInput struct {
	Dimension   string  `json:"dimension"`
	Code        string  `json:"code"`
	Name        string  `json:"name"`
	Description string  `json:"description"`
	Weight      float64 `json:"weight"`
	SortOrder   int     `json:"sort_order"`
}

// CreateAmlRiskFactor adds a factor to a dimension. Reserved to the same
// roles that may retune a weight: adding a factor changes what every future
// assessment scores just as surely as moving a weight does.
func CreateAmlRiskFactor(actor *models.User, input CreateAmlRiskFactorInput) (*models.AmlRiskFactor, error) {
	dimension, ok := matchChoice(input.Dimension, models.AmlDimensions)
	if !ok {
		return nil, BadRequest("Dimension must be one of " + strings.Join(models.AmlDimensions, ", "))
	}
	code := strings.ToUpper(strings.TrimSpace(input.Code))
	if code == "" {
		return nil, BadRequest("A factor needs a code; it is what an assessment records against it")
	}
	if len(code) > 60 {
		return nil, BadRequest("The code must be 60 characters or fewer")
	}
	name := strings.TrimSpace(input.Name)
	if name == "" {
		return nil, BadRequest("The factor's name is required")
	}
	weight := input.Weight
	if weight == 0 {
		weight = 1
	}
	if weight < 0 || weight > maxAmlFactorWeight {
		return nil, BadRequest(fmt.Sprintf("A weight must be greater than nought and at most %d", maxAmlFactorWeight))
	}

	var clash models.AmlRiskFactor
	err := DB.Where("code = ?", code).First(&clash).Error
	if err == nil {
		return nil, Conflict("A risk factor with the code " + code + " already exists")
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}

	now := time.Now()
	factor := models.AmlRiskFactor{
		ID:          uuid.NewString(),
		Dimension:   dimension,
		Code:        code,
		Name:        name,
		Description: strings.TrimSpace(input.Description),
		Weight:      weight,
		Active:      true,
		SortOrder:   input.SortOrder,
		UpdatedBy:   &actor.ID,
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	if err := DB.Create(&factor).Error; err != nil {
		return nil, err
	}
	RecordAudit(actor, AuditModuleRisk, "Added AML risk factor", factor.Code,
		fmt.Sprintf("%s, weighted %g", models.AmlDimensionNames[dimension], weight))
	return &factor, nil
}
