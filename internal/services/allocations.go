package services

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Portfolio creation and allocation. The gate decides whether a portfolio may
// be activated; the allocation decides how the placement is spread, within the
// bands the IPS sets. A legacy portfolio is captured as it stands — its
// breaches are warnings, never refusals — because it records what the firm
// already holds rather than what it is choosing to hold now.

// AllocationLineInput is one class's share.
type AllocationLineInput struct {
	AssetClassCode string  `json:"asset_class_code"`
	Pct            float64 `json:"pct"`
}

// AllocationInput is a whole allocation version.
type AllocationInput struct {
	Lines         []AllocationLineInput `json:"lines"`
	IsPartial     bool                  `json:"is_partial"`
	Justification string                `json:"justification"`
	EffectiveFrom string                `json:"effective_from"`
}

// AllocationViolation is one reason an allocation cannot be saved.
type AllocationViolation struct {
	Line           int     `json:"line"`
	AssetClassCode string  `json:"asset_class_code,omitempty"`
	Rule           string  `json:"rule"` // MIN | MAX | SUM | DUPLICATE | UNKNOWN_CLASS
	Limit          float64 `json:"limit"`
	Actual         float64 `json:"actual"`
	Message        string  `json:"message"`
}

// AllocationCheck is what validation found.
type AllocationCheck struct {
	TotalPct   float64                      `json:"total_pct"`
	Violations []AllocationViolation        `json:"violations"`
	Warnings   []string                     `json:"warnings"`
	Lines      []models.PortfolioAllocation `json:"-"`
}

// validateAllocation checks the lines against the rules in force. Legacy
// captures take the same checks but keep the findings as warnings.
func validateAllocation(portfolio *models.Portfolio, input AllocationInput, legacy bool) (*AllocationCheck, error) {
	rules, err := allocationRules(portfolio)
	if err != nil {
		return nil, err
	}
	classes, err := ListAssetClasses(true)
	if err != nil {
		return nil, err
	}
	byCode := map[string]models.AssetClass{}
	for _, class := range classes {
		byCode[strings.ToUpper(class.Code)] = class
	}
	return checkAllocation(portfolio.PlacementAmount, byCode, rules, input, legacy), nil
}

// checkAllocation is the rule check itself, with the asset classes and the
// bands already looked up. Separating it from the lookups keeps the arithmetic
// — which is where the refusals come from — reasonable on its own.
func checkAllocation(placement float64, byCode map[string]models.AssetClass, rules map[string]allocationRule,
	input AllocationInput, legacy bool) *AllocationCheck {

	check := &AllocationCheck{Violations: []AllocationViolation{}, Warnings: []string{}}
	seen := map[string]bool{}
	cashLikeID := ""
	for _, rule := range rules {
		if rule.cashLike {
			cashLikeID = rule.classID
		}
	}

	for i, line := range input.Lines {
		class, known := byCode[strings.ToUpper(strings.TrimSpace(line.AssetClassCode))]
		if !known {
			check.Violations = append(check.Violations, AllocationViolation{
				Line: i, AssetClassCode: line.AssetClassCode, Rule: "UNKNOWN_CLASS",
				Message: "Unknown asset class " + line.AssetClassCode,
			})
			continue
		}
		if seen[class.ID] {
			check.Violations = append(check.Violations, AllocationViolation{
				Line: i, AssetClassCode: class.Code, Rule: "DUPLICATE",
				Message: class.Name + " appears more than once",
			})
			continue
		}
		seen[class.ID] = true

		rule, ok := rules[class.ID]
		if !ok {
			rule = allocationRule{classID: class.ID, min: class.MinPct, max: class.MaxPct, target: class.TargetPct}
		}
		if line.Pct < 0 || line.Pct > 100 {
			check.Violations = append(check.Violations, AllocationViolation{
				Line: i, AssetClassCode: class.Code, Rule: "MAX", Limit: 100, Actual: line.Pct,
				Message: "A share runs from 0 to 100 percent",
			})
			continue
		}
		if line.Pct < rule.min-0.005 {
			check.Violations = append(check.Violations, AllocationViolation{
				Line: i, AssetClassCode: class.Code, Rule: "MIN", Limit: rule.min, Actual: line.Pct,
				Message: fmt.Sprintf("%s is %.2f%%, below the %.2f%% minimum", class.Name, line.Pct, rule.min),
			})
		}
		if line.Pct > rule.max+0.005 {
			check.Violations = append(check.Violations, AllocationViolation{
				Line: i, AssetClassCode: class.Code, Rule: "MAX", Limit: rule.max, Actual: line.Pct,
				Message: fmt.Sprintf("%s is %.2f%%, above the %.2f%% maximum", class.Name, line.Pct, rule.max),
			})
		}
		// Drifting from the strategic target is a judgement call, not a breach.
		if math.Abs(line.Pct-rule.target) > 5 {
			check.Warnings = append(check.Warnings, fmt.Sprintf("%s is %.2f%%, %.2f points from the %.2f%% strategic target",
				class.Name, line.Pct, math.Abs(line.Pct-rule.target), rule.target))
		}

		check.TotalPct += line.Pct
		check.Lines = append(check.Lines, models.PortfolioAllocation{
			ID:           uuid.NewString(),
			AssetClassID: class.ID,
			TargetPct:    line.Pct,
			Amount:       round2(placement * line.Pct / 100),
			RuleMin:      rule.min,
			RuleMax:      rule.max,
			RuleTarget:   rule.target,
		})
	}

	check.TotalPct = round2(check.TotalPct)
	if math.Abs(check.TotalPct-100) > 0.01 {
		if input.IsPartial {
			// The remainder is booked to the cash-like class, which must
			// still be able to hold it.
			if cashLikeID == "" {
				check.Violations = append(check.Violations, AllocationViolation{
					Rule: "SUM", Limit: 100, Actual: check.TotalPct,
					Message: "A partial allocation needs a cash-like asset class to hold the remainder",
				})
			} else if strings.TrimSpace(input.Justification) == "" || len(strings.TrimSpace(input.Justification)) < 20 {
				check.Violations = append(check.Violations, AllocationViolation{
					Rule: "SUM", Limit: 100, Actual: check.TotalPct,
					Message: "A partial allocation needs a justification of at least 20 characters",
				})
			} else {
				check.Warnings = append(check.Warnings, fmt.Sprintf(
					"Partial allocation: %.2f%% allocated, %.2f%% left in cash pending approval",
					check.TotalPct, 100-check.TotalPct))
			}
		} else {
			check.Violations = append(check.Violations, AllocationViolation{
				Rule: "SUM", Limit: 100, Actual: check.TotalPct,
				Message: fmt.Sprintf("The allocation adds up to %.2f%%, not 100%%", check.TotalPct),
			})
		}
	}

	// A legacy capture records what is held; nothing about it is refused.
	if legacy {
		for _, violation := range check.Violations {
			check.Warnings = append(check.Warnings, violation.Message)
		}
		check.Violations = []AllocationViolation{}
	}
	return check
}

type allocationRule struct {
	classID  string
	min      float64
	max      float64
	target   float64
	cashLike bool
}

// allocationRules are the bands in force for a portfolio: its IPS version's
// where it has one, the firm universe otherwise.
func allocationRules(portfolio *models.Portfolio) (map[string]allocationRule, error) {
	rules := map[string]allocationRule{}

	classes, err := ListAssetClasses(false)
	if err != nil {
		return nil, err
	}
	for _, class := range classes {
		rules[class.ID] = allocationRule{
			classID: class.ID, min: class.MinPct, max: class.MaxPct,
			target: class.TargetPct, cashLike: class.IsCashLike,
		}
	}

	if portfolio.IPSDocumentID != nil {
		ips, err := GetIPS(*portfolio.IPSDocumentID)
		if err != nil {
			return nil, err
		}
		for _, rule := range ips.Rules {
			existing := rules[rule.AssetClassID]
			rules[rule.AssetClassID] = allocationRule{
				classID: rule.AssetClassID, min: rule.MinPct, max: rule.MaxPct,
				target: rule.TargetPct, cashLike: existing.cashLike,
			}
		}
	}
	return rules, nil
}

// SuggestAllocation fills the classes from their strategic targets, clipped
// to their bands and balanced to exactly 100 %.
func SuggestAllocation(portfolioID string) ([]AllocationLineInput, error) {
	portfolio, err := GetPortfolio(portfolioID)
	if err != nil {
		return nil, err
	}
	rules, err := allocationRules(portfolio)
	if err != nil {
		return nil, err
	}
	classes, err := ListAssetClasses(false)
	if err != nil {
		return nil, err
	}
	return balanceToHundred(classes, rules)
}

// balanceToHundred starts every class at its strategic target, clipped to its
// band, then spreads whatever is left over across the classes in proportion to
// the room each has — so the suggestion lands on exactly 100%.
func balanceToHundred(classes []models.AssetClass, rules map[string]allocationRule) ([]AllocationLineInput, error) {
	values := make([]float64, len(classes))
	for i, class := range classes {
		rule := rules[class.ID]
		values[i] = math.Min(math.Max(rule.target, rule.min), rule.max)
	}

	for iteration := 0; iteration < 20; iteration++ {
		total := 0.0
		for _, value := range values {
			total += value
		}
		residual := 100 - total
		if math.Abs(residual) < 0.005 {
			break
		}

		capacity := 0.0
		for i, class := range classes {
			rule := rules[class.ID]
			if residual > 0 {
				capacity += rule.max - values[i]
			} else {
				capacity += values[i] - rule.min
			}
		}
		if capacity <= 0.005 {
			return nil, unbalanceable()
		}
		for i, class := range classes {
			rule := rules[class.ID]
			headroom := rule.max - values[i]
			if residual < 0 {
				headroom = values[i] - rule.min
			}
			// Spreading in proportion to the room each class has can still
			// overshoot where one class is far tighter than the rest, so every
			// value is held inside its own band and the remainder carried into
			// the next pass.
			values[i] = math.Min(math.Max(values[i]+residual*(headroom/capacity), rule.min), rule.max)
		}
	}

	lines := make([]AllocationLineInput, 0, len(classes))
	allocated := 0.0
	for _, class := range classes {
		value := round2(values[len(lines)])
		allocated += value
		lines = append(lines, AllocationLineInput{AssetClassCode: class.Code, Pct: value})
	}
	// Rounding has to land somewhere. It goes on the line with the most room
	// left, so the suggestion never comes back outside the bands it was
	// suggested from.
	if diff := round2(100 - allocated); diff != 0 && len(lines) > 0 {
		best, room := 0, 0.0
		for i, class := range classes {
			rule := rules[class.ID]
			slack := rule.max - lines[i].Pct
			if diff < 0 {
				slack = lines[i].Pct - rule.min
			}
			if i == 0 || slack > room {
				best, room = i, slack
			}
		}
		if room+0.005 < math.Abs(diff) {
			return nil, unbalanceable()
		}
		lines[best].Pct = round2(lines[best].Pct + diff)
	}
	return lines, nil
}

func unbalanceable() error {
	return BadRequest("The bands cannot be balanced to 100% — widen a maximum or lower a minimum")
}

// SaveAllocation writes a new version and makes it the active one.
func SaveAllocation(actor *models.User, portfolioID string, input AllocationInput) (*models.PortfolioAllocationVersion, error) {
	portfolio, err := GetPortfolio(portfolioID)
	if err != nil {
		return nil, err
	}
	// Once the firm is choosing the allocation, the bands apply in full —
	// even on a portfolio whose opening position was captured from paper.
	check, err := validateAllocation(portfolio, input, false)
	if err != nil {
		return nil, err
	}
	if len(check.Violations) > 0 {
		return nil, allocationError(check)
	}

	effective, err := optionalDate(input.EffectiveFrom)
	if err != nil {
		return nil, err
	}
	if effective == nil {
		today := time.Now().Format(dateLayout)
		effective = &today
	}

	version := models.PortfolioAllocationVersion{
		ID:            uuid.NewString(),
		PortfolioID:   portfolio.ID,
		Version:       portfolio.CurrentAllocationVersion + 1,
		Status:        models.AllocationActive,
		TotalPct:      check.TotalPct,
		IsPartial:     input.IsPartial,
		Justification: strings.TrimSpace(input.Justification),
		Warnings:      strings.Join(check.Warnings, "\n"),
		CreatedBy:     actor.ID,
		EffectiveFrom: effective,
	}
	// A partial allocation waits for the Finance Manager.
	if input.IsPartial {
		version.Status = models.AllocationDraft
	}

	err = DB.Transaction(func(tx *gorm.DB) error {
		if version.Status == models.AllocationActive {
			if err := tx.Model(&models.PortfolioAllocationVersion{}).
				Where("portfolio_id = ? AND status = ?", portfolio.ID, models.AllocationActive).
				Update("status", models.AllocationSuperseded).Error; err != nil {
				return err
			}
		}
		if err := tx.Omit("Lines").Create(&version).Error; err != nil {
			return err
		}
		for i := range check.Lines {
			check.Lines[i].AllocationVersionID = version.ID
		}
		if len(check.Lines) > 0 {
			if err := tx.Create(&check.Lines).Error; err != nil {
				return err
			}
		}
		if version.Status == models.AllocationActive {
			return tx.Model(&models.Portfolio{}).Where("id = ?", portfolio.ID).
				Update("current_allocation_version", version.Version).Error
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModulePortfolios, "Saved portfolio allocation", portfolio.ID,
		fmt.Sprintf("Version %d, %d line(s), %.2f%%%s", version.Version, len(check.Lines), check.TotalPct,
			map[bool]string{true: " (partial, awaiting approval)"}[input.IsPartial]))
	return GetAllocation(version.ID)
}

// ApproveAllocation is the Finance Manager's sign-off on a partial version.
func ApproveAllocation(actor *models.User, versionID string) (*models.PortfolioAllocationVersion, error) {
	version, err := GetAllocation(versionID)
	if err != nil {
		return nil, err
	}
	if version.Status != models.AllocationDraft {
		return nil, Conflict("Only a draft allocation awaits approval")
	}
	if version.CreatedBy == actor.ID {
		return nil, Forbidden("The person who proposed a partial allocation cannot approve it")
	}

	now := time.Now()
	version.Status = models.AllocationActive
	version.ApprovedBy = &actor.ID
	version.ApprovedAt = &now

	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&models.PortfolioAllocationVersion{}).
			Where("portfolio_id = ? AND status = ? AND id <> ?", version.PortfolioID, models.AllocationActive, version.ID).
			Update("status", models.AllocationSuperseded).Error; err != nil {
			return err
		}
		if err := tx.Omit("Lines").Save(version).Error; err != nil {
			return err
		}
		return tx.Model(&models.Portfolio{}).Where("id = ?", version.PortfolioID).
			Update("current_allocation_version", version.Version).Error
	})
	if err != nil {
		return nil, err
	}
	RecordAudit(actor, AuditModulePortfolios, "Approved partial allocation", version.PortfolioID,
		fmt.Sprintf("Version %d at %.2f%%", version.Version, version.TotalPct))
	return GetAllocation(version.ID)
}

// GetAllocation returns one version with its lines.
func GetAllocation(versionID string) (*models.PortfolioAllocationVersion, error) {
	var version models.PortfolioAllocationVersion
	err := DB.Preload("Lines.AssetClass").Where("id = ?", versionID).First(&version).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("Allocation version not found")
		}
		return nil, err
	}
	if version.EffectiveFrom != nil {
		trimmed := normaliseDate(*version.EffectiveFrom)
		version.EffectiveFrom = &trimmed
	}
	return &version, nil
}

// ListAllocations returns a portfolio's allocation history.
func ListAllocations(portfolioID string) ([]models.PortfolioAllocationVersion, error) {
	rows := []models.PortfolioAllocationVersion{}
	if err := DB.Preload("Lines.AssetClass").Where("portfolio_id = ?", portfolioID).
		Order("version DESC").Find(&rows).Error; err != nil {
		return nil, err
	}
	for i := range rows {
		if rows[i].EffectiveFrom != nil {
			trimmed := normaliseDate(*rows[i].EffectiveFrom)
			rows[i].EffectiveFrom = &trimmed
		}
	}
	return rows, nil
}

// CurrentAllocation is the version in force.
func CurrentAllocation(portfolioID string) (*models.PortfolioAllocationVersion, error) {
	var version models.PortfolioAllocationVersion
	err := DB.Preload("Lines.AssetClass").
		Where("portfolio_id = ? AND status = ?", portfolioID, models.AllocationActive).
		Order("version DESC").First(&version).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &version, nil
}

// allocationError renders the violations as one refusal the UI can unpack.
func allocationError(check *AllocationCheck) error {
	messages := make([]string, 0, len(check.Violations))
	for _, violation := range check.Violations {
		messages = append(messages, violation.Message)
	}
	return &Error{Status: 400, Message: strings.Join(messages, "; ")}
}
