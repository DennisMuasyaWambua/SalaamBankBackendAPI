package services

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Asset classes and the Investment Policy Statement. The classes are the
// firm's investment universe, each with the band an allocation must stay
// inside and the strategic target it aims at; an IPS version may narrow those
// bands for the portfolios built on it.

// defaultAssetClasses seed a fresh install with the universe the holdings
// report uses: cash, wakala fixed deposits, sukuk and property. Σmin ≤ 100 ≤
// Σmax; the targets add to 85, short of 100 by the 15% that was Unit trusts'
// before the firm retired it — see retiredAssetClassCodes and
// DeactivateRetiredAssetClasses — which UniverseFeasibility surfaces as a
// warning rather than an error until whoever owns the IPS rebalances it.
var defaultAssetClasses = []models.AssetClass{
	{Code: "CASH", Name: "Cash", MinPct: 5, TargetPct: 10, MaxPct: 30, IsCashLike: true, SortOrder: 1,
		Description: "Settlement accounts, call deposits and certificates of deposit."},
	// Name matches fixedDepositAssetClass exactly — every fixed-deposit order
	// is tagged with that literal string at capture, and the book-wide total
	// only finds an order by matching this class's name against it.
	{Code: "WAKALA_FD", Name: "Fixed Deposit", MinPct: 20, TargetPct: 45, MaxPct: 70, SortOrder: 2,
		Description: "Shariah-compliant term deposits with Islamic banks (Wakala structure)."},
	{Code: "SUKUK", Name: "Sukuk", MinPct: 0, TargetPct: 20, MaxPct: 40, SortOrder: 3,
		Description: "Sovereign and corporate sukuk."},
	{Code: "PROPERTY", Name: "Property", MinPct: 0, TargetPct: 10, MaxPct: 25, SortOrder: 5,
		Description: "Income-producing real estate held by the fund."},
	// Added after the universe above was first seeded, so it carries no
	// strategic target of its own: giving it one here would retroactively
	// change what every fund's 100% allocation is read against, which is a
	// call for whoever owns the IPS to make, not a default to assume.
	// EnsureAssetClassesBackfilled adds this to a deployment seeded before it
	// existed; the name must match privateCreditAssetClass exactly, since the
	// book-wide total only finds an order by matching this class's name
	// against it — see the equivalent note on WAKALA_FD above.
	{Code: "PRIVATE_CREDIT", Name: "Private Credit", MinPct: 0, TargetPct: 0, MaxPct: 20, SortOrder: 7,
		Description: "Financing facilities (Murabaha, Ijara, Musharakah and similar structures) written against client portfolios."},
}

// EnsureAssetClassesSeeded creates the universe on a fresh install.
func EnsureAssetClassesSeeded() {
	var count int64
	if err := DB.Model(&models.AssetClass{}).Count(&count).Error; err != nil || count > 0 {
		return
	}
	rows := make([]models.AssetClass, 0, len(defaultAssetClasses))
	for _, class := range defaultAssetClasses {
		class.ID = uuid.NewString()
		class.Active = true
		rows = append(rows, class)
	}
	if err := DB.Create(&rows).Error; err != nil {
		return
	}
}

// EnsureAssetClassesBackfilled adds a class introduced after a deployment's
// universe was first seeded — a no-op everywhere that class already exists,
// by Code, which is the one field SaveAssetClass never lets change (see
// isCashAssetClass). Checked by Code rather than Name so a deployment that
// has already renamed the class locally is left alone.
//
// Only runs for classes this function explicitly lists — adding a row here
// is adding a specific class, not catching the whole seed up, since a
// deployment may have deliberately deleted one of the originals.
func EnsureAssetClassesBackfilled() {
	for _, code := range []string{"PRIVATE_CREDIT"} {
		var existing models.AssetClass
		err := DB.Where("code = ?", code).First(&existing).Error
		if err == nil {
			continue
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			continue
		}
		class, found := findDefaultAssetClass(code)
		if !found {
			continue
		}
		class.ID = uuid.NewString()
		class.Active = true
		DB.Create(&class)
	}
}

func findDefaultAssetClass(code string) (models.AssetClass, bool) {
	for _, class := range defaultAssetClasses {
		if class.Code == code {
			return class, true
		}
	}
	return models.AssetClass{}, false
}

// retiredAssetClassCodes are classes the firm has stopped offering to new
// allocations. Dropped from defaultAssetClasses so a fresh install never
// seeds them; DeactivateRetiredAssetClasses catches up a deployment seeded
// before they were retired.
var retiredAssetClassCodes = []string{"EQUITY", "UNIT_TRUST"}

// DeactivateRetiredAssetClasses turns off a class the firm no longer offers,
// on a deployment that seeded it before it was retired — a no-op everywhere
// it is already inactive. Classes are deactivated rather than deleted, the
// same as SaveAssetClass's own deactivation path, so a portfolio allocation
// or fund holding still carrying one by its stable code is left exactly as
// it was — ensureClassUnused is what checks for that, and a class it is still
// held by is skipped rather than deactivated out from under it, left for
// whoever owns the IPS to retire by hand once it is actually unused.
func DeactivateRetiredAssetClasses() {
	for _, code := range retiredAssetClassCodes {
		var class models.AssetClass
		if err := DB.Where("code = ? AND active = ?", code, true).First(&class).Error; err != nil {
			continue
		}
		if err := ensureClassUnused(class.ID); err != nil {
			continue
		}
		DB.Model(&models.AssetClass{}).Where("id = ?", class.ID).Update("active", false)
	}
}

// isCashAssetClass reports whether a class is literally the book's cash —
// the one class whose "amount placed" is the uninvested cash balance rather
// than a sum of orders, and whose own detail page drills into custodians
// rather than placements. This is Code, not IsCashLike: IsCashLike marks
// whichever class absorbs the remainder of a partial allocation, a register
// choice that need not be Cash at all, and a user has in fact added a
// Special Fund class also marked cash-like — treating that flag as "this is
// the book's cash" would show the whole firm's uninvested cash balance
// against Special Fund instead of what is actually subscribed to one.
// Code is the right test: it is assigned once, at creation, and the model
// refuses ever to change it (see SaveAssetClass), so it stays this class's
// stable identity across any rename.
func isCashAssetClass(class models.AssetClass) bool {
	return strings.EqualFold(strings.TrimSpace(class.Code), "CASH")
}

// RenameCashAssetClass catches up a deployment seeded before the CASH class
// was renamed from "Cash and near cash" to "Cash" — a no-op once it has run.
func RenameCashAssetClass() {
	DB.Model(&models.AssetClass{}).
		Where("code = ? AND name = ?", "CASH", "Cash and near cash").
		Update("name", "Cash")
}

// ListAssetClasses returns the universe in display order.
func ListAssetClasses(includeInactive bool) ([]models.AssetClass, error) {
	classes := []models.AssetClass{}
	query := DB.Order("sort_order, code")
	if !includeInactive {
		query = query.Where("active = ?", true)
	}
	if err := query.Find(&classes).Error; err != nil {
		return nil, err
	}
	return classes, nil
}

// AssetClassView is one line of the universe with what the book has actually
// placed in it.
type AssetClassView struct {
	models.AssetClass
	AmountKES float64 `json:"amount_kes"`
}

// ListAssetClassesWithAmounts is ListAssetClasses, each class carrying the
// book-wide amount placed in it — every approved order tagged with this
// class's name at capture, converted to KES the same way every other total
// in the app is, so this figure agrees with the dashboard's and the
// portfolio's own regardless of what currency any individual order was
// placed in. Cash is the exception: it is never "placed" via an order, so
// its figure is the book's actual uninvested cash balance instead (see
// custodianCashBalances) — see isCashAssetClass for why that is Cash's own
// Code, not every class a user has marked cash-like.
func ListAssetClassesWithAmounts(includeInactive bool) ([]AssetClassView, error) {
	classes, err := ListAssetClasses(includeInactive)
	if err != nil {
		return nil, err
	}
	orderAmounts, err := fetchApprovedOrderAmounts("")
	if err != nil {
		return nil, err
	}
	rates, err := kesRates()
	if err != nil {
		return nil, err
	}
	totals := map[string]float64{}
	for _, slice := range assetClassTotals(orderAmounts, rates) {
		totals[slice.AssetClass] = slice.Amount
	}

	var cash float64
	for _, class := range classes {
		if isCashAssetClass(class) {
			book, err := computeBookAUM()
			if err != nil {
				return nil, err
			}
			cash = book.Cash
			break
		}
	}

	// Property, like cash, is never placed through an order: a building is
	// acquired into its own register and revalued there, so what the book
	// holds in it is the register's own current value, not a sum of order
	// amounts — which would read nought. See services/property.go.
	var property float64
	for _, class := range classes {
		if isPropertyAssetClass(class.Name) {
			summary, err := BuildPropertySummary()
			if err != nil {
				return nil, err
			}
			property = summary.InvestmentBalance
			break
		}
	}

	views := make([]AssetClassView, 0, len(classes))
	for _, class := range classes {
		amount := totals[class.Name]
		switch {
		case isCashAssetClass(class):
			amount = cash
		case isPropertyAssetClass(class.Name):
			amount = property
		}
		views = append(views, AssetClassView{AssetClass: class, AmountKES: round2(amount)})
	}
	return views, nil
}

type AssetClassInput struct {
	Code        string   `json:"code"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	ShariahNote string   `json:"shariah_note"`
	MinPct      *float64 `json:"min_allocation_pct"`
	MaxPct      *float64 `json:"max_allocation_pct"`
	TargetPct   *float64 `json:"strategic_target_pct"`
	IsCashLike  *bool    `json:"is_cash_like"`
	Active      *bool    `json:"active"`
	SortOrder   *int     `json:"sort_order"`
}

// SaveAssetClass creates or amends one class, then checks the universe still
// admits a valid allocation.
func SaveAssetClass(actor *models.User, id string, input AssetClassInput) (*models.AssetClass, error) {
	creating := id == ""
	// Built empty and only filled in below: GORM's First folds a non-zero
	// primary key already on the destination into the query it runs, ANDed
	// with the WHERE clause given it — a class struct pre-seeded with a
	// fresh random ID here would turn every edit's own lookup into "id = ?
	// AND id = <that random ID>", which a genuine row can never match.
	var class models.AssetClass
	if creating {
		class = models.AssetClass{ID: uuid.NewString(), Active: true, CreatedBy: actor.ID}
	} else if err := DB.Where("id = ?", id).First(&class).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("Asset class not found")
		}
		return nil, err
	}
	before := class

	if code := strings.ToUpper(strings.TrimSpace(input.Code)); code != "" {
		if !creating && code != class.Code {
			return nil, BadRequest("An asset class code cannot be changed once allocations reference it")
		}
		class.Code = code
	}
	setText(&class.Name, input.Name)
	setText(&class.Description, input.Description)
	setText(&class.ShariahNote, input.ShariahNote)
	if input.MinPct != nil {
		class.MinPct = *input.MinPct
	}
	if input.MaxPct != nil {
		class.MaxPct = *input.MaxPct
	}
	if input.TargetPct != nil {
		class.TargetPct = *input.TargetPct
	}
	if input.IsCashLike != nil {
		class.IsCashLike = *input.IsCashLike
	}
	if input.SortOrder != nil {
		class.SortOrder = *input.SortOrder
	}
	if input.Active != nil && !*input.Active && class.Active {
		if err := ensureClassUnused(class.ID); err != nil {
			return nil, err
		}
		class.Active = false
	} else if input.Active != nil {
		class.Active = *input.Active
	}

	if class.Code == "" || class.Name == "" {
		return nil, BadRequest("An asset class needs a code and a name")
	}
	if err := validateBand(class.Name, class.MinPct, class.TargetPct, class.MaxPct); err != nil {
		return nil, err
	}

	if err := DB.Save(&class).Error; err != nil {
		if isUniqueViolation(err) {
			return nil, Conflict("An asset class with code " + class.Code + " already exists")
		}
		return nil, err
	}

	// The universe as a whole must still admit a 100 % allocation.
	if err := checkUniverseFeasible(); err != nil {
		DB.Save(&before) // put it back rather than leave the catalogue unusable
		return nil, err
	}

	action := "Created asset class"
	if !creating {
		action = "Amended asset class"
	}
	RecordAudit(actor, AuditModulePortfolios, action, class.Code,
		fmt.Sprintf("%s: min %.2f%%, target %.2f%%, max %.2f%%", class.Name, class.MinPct, class.TargetPct, class.MaxPct))
	return &class, nil
}

// validateBand: 0 ≤ min ≤ target ≤ max ≤ 100.
func validateBand(label string, min, target, max float64) error {
	if min < 0 || max > 100 {
		return BadRequest(label + ": percentages run from 0 to 100")
	}
	if min > max {
		return BadRequest(label + ": the minimum cannot exceed the maximum")
	}
	if target < min || target > max {
		return BadRequest(fmt.Sprintf("%s: the strategic target %.2f%% must sit between %.2f%% and %.2f%%", label, target, min, max))
	}
	return nil
}

// AssetClassFeasibility is the footer the maintenance screen shows.
type AssetClassFeasibility struct {
	SumMin    float64 `json:"sum_min"`
	SumTarget float64 `json:"sum_target"`
	SumMax    float64 `json:"sum_max"`
	Feasible  bool    `json:"feasible"`
	Warning   string  `json:"warning,omitempty"`
	Error     string  `json:"error,omitempty"`
}

// UniverseFeasibility reports whether the active classes admit an allocation
// that reaches exactly 100 %.
func UniverseFeasibility() (AssetClassFeasibility, error) {
	classes, err := ListAssetClasses(false)
	if err != nil {
		return AssetClassFeasibility{}, err
	}
	result := AssetClassFeasibility{Feasible: true}
	for _, class := range classes {
		result.SumMin += class.MinPct
		result.SumTarget += class.TargetPct
		result.SumMax += class.MaxPct
	}
	result.SumMin, result.SumTarget, result.SumMax = round2(result.SumMin), round2(result.SumTarget), round2(result.SumMax)

	switch {
	case result.SumMin > 100:
		result.Feasible = false
		result.Error = fmt.Sprintf("The minimums add up to %.2f%% — no allocation can reach 100%%", result.SumMin)
	case result.SumMax < 100:
		result.Feasible = false
		result.Error = fmt.Sprintf("The maximums add up to %.2f%% — no allocation can reach 100%%", result.SumMax)
	case result.SumTarget != 100:
		result.Warning = fmt.Sprintf("The strategic targets add up to %.2f%%, not 100%%", result.SumTarget)
	}
	return result, nil
}

func checkUniverseFeasible() error {
	feasibility, err := UniverseFeasibility()
	if err != nil {
		return err
	}
	if !feasibility.Feasible {
		return BadRequest(feasibility.Error)
	}
	return nil
}

// ensureClassUnused refuses to deactivate a class an active allocation or a
// fund holding still references.
func ensureClassUnused(classID string) error {
	var allocations int64
	if err := DB.Model(&models.PortfolioAllocation{}).
		Joins("JOIN portfolio_allocation_versions v ON v.id = portfolio_allocations.allocation_version_id").
		Where("portfolio_allocations.asset_class_id = ? AND v.status = ?", classID, models.AllocationActive).
		Count(&allocations).Error; err != nil {
		return err
	}
	if allocations > 0 {
		return Conflict(fmt.Sprintf("%d active allocation(s) still use this class", allocations))
	}
	var holdings int64
	if err := DB.Model(&models.FundHolding{}).Where("asset_class_id = ?", classID).Count(&holdings).Error; err != nil {
		return err
	}
	if holdings > 0 {
		return Conflict(fmt.Sprintf("%d fund holding(s) still use this class", holdings))
	}
	return nil
}

func assetClassByCode(code string) (*models.AssetClass, error) {
	var class models.AssetClass
	err := DB.Where("upper(code) = ?", strings.ToUpper(strings.TrimSpace(code))).First(&class).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, BadRequest("Unknown asset class " + code)
		}
		return nil, err
	}
	return &class, nil
}

// assetClassByName looks a class up by its display name — what an order or
// the asset-class-summary endpoint is given, rather than its stable code.
func assetClassByName(name string) (*models.AssetClass, error) {
	var class models.AssetClass
	err := DB.Where("name = ?", strings.TrimSpace(name)).First(&class).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, BadRequest("Unknown asset class " + name)
		}
		return nil, err
	}
	return &class, nil
}

func isUniqueViolation(err error) bool {
	return err != nil && strings.Contains(strings.ToLower(err.Error()), "duplicate key")
}

// errorIsNotFound reports whether a query simply found nothing, which is
// routinely an answer rather than a failure — a fund with no settings row
// yet is on the firm's defaults, not broken. Named alongside
// isUniqueViolation above since both exist to keep callers from reading
// GORM's sentinels directly.
func errorIsNotFound(err error) bool {
	return errors.Is(err, gorm.ErrRecordNotFound)
}

/* ---- Investment Policy Statement ---- */

var ipsDocuments = documentOwner{
	Type:        models.DocumentOwnerIPS,
	StoragePath: "ips",
	AuditModule: AuditModulePortfolios,
	NotFound:    "IPS document not found",
	Exists:      func(string) error { return nil }, // the version row is created alongside the file
}

// UploadIPSInput is a new draft version.
type UploadIPSInput struct {
	Scope         string `json:"scope"`
	PortfolioID   string `json:"portfolio_id"`
	FundID        string `json:"fund_id"`
	Title         string `json:"title"`
	ChangeSummary string `json:"change_summary"`
}

// UploadIPS files a policy document as a new DRAFT version, copying the
// allocation rules of the version it supersedes so an editor starts from
// what is in force.
func UploadIPS(ctx context.Context, actor *models.User, input UploadIPSInput, upload DocumentUpload) (*models.IPSDocument, error) {
	scope := strings.ToUpper(strings.TrimSpace(input.Scope))
	if scope == "" {
		scope = models.IPSScopeFirm
	}
	if scope != models.IPSScopeFirm && scope != models.IPSScopeFund && scope != models.IPSScopePortfolio {
		return nil, BadRequest("Scope must be FIRM (the whole investment universe), FUND, or PORTFOLIO")
	}
	var portfolioID, fundID *string
	switch scope {
	case models.IPSScopePortfolio:
		id := strings.TrimSpace(input.PortfolioID)
		if id == "" {
			return nil, BadRequest("A portfolio-scoped IPS needs the portfolio")
		}
		if _, err := GetPortfolio(id); err != nil {
			return nil, err
		}
		portfolioID = &id
	case models.IPSScopeFund:
		id := strings.TrimSpace(input.FundID)
		if id == "" {
			return nil, BadRequest("A fund-scoped IPS needs the fund")
		}
		if _, err := getFund(id); err != nil {
			return nil, err
		}
		fundID = &id
	}
	title := strings.TrimSpace(input.Title)
	if title == "" {
		title = "Investment Policy Statement"
	}

	// Version = one past the highest for this scope and title.
	var highest models.IPSDocument
	version := 1
	query := DB.Where("scope = ? AND title = ?", scope, title)
	if portfolioID != nil {
		query = query.Where("portfolio_id = ?", *portfolioID)
	} else {
		query = query.Where("portfolio_id IS NULL")
	}
	if fundID != nil {
		query = query.Where("fund_id = ?", *fundID)
	} else {
		query = query.Where("fund_id IS NULL")
	}
	if err := query.Order("version DESC").First(&highest).Error; err == nil {
		version = highest.Version + 1
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}

	id := uuid.NewString()
	upload.Category = "Investment Policy Statement"
	if upload.Description == "" {
		upload.Description = fmt.Sprintf("%s v%d", title, version)
	}
	document, err := attachDocument(ctx, actor, ipsDocuments, id, upload)
	if err != nil {
		return nil, err
	}

	ips := models.IPSDocument{
		ID:            id,
		Scope:         scope,
		PortfolioID:   portfolioID,
		FundID:        fundID,
		Title:         title,
		Version:       version,
		Status:        models.IPSDraft,
		DocumentID:    document.ID,
		SHA256:        document.SHA256,
		ChangeSummary: strings.TrimSpace(input.ChangeSummary),
		UploadedBy:    actor.ID,
	}
	if highest.ID != "" {
		ips.SupersedesID = &highest.ID
	}

	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Omit("Rules", "Document").Create(&ips).Error; err != nil {
			return err
		}
		// Copy the rules of the version in force, or the firm defaults.
		rules, err := seedRulesFor(tx, ips.ID, highest.ID)
		if err != nil {
			return err
		}
		if len(rules) > 0 {
			return tx.Create(&rules).Error
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModulePortfolios, "Uploaded IPS draft", ips.ID,
		fmt.Sprintf("%s v%d (%s)", title, version, document.FileName))
	return GetIPS(ips.ID)
}

// seedRulesFor copies the previous version's rules, or the firm defaults.
func seedRulesFor(tx *gorm.DB, ipsID, previousID string) ([]models.IPSAllocationRule, error) {
	rules := []models.IPSAllocationRule{}
	if previousID != "" {
		var previous []models.IPSAllocationRule
		if err := tx.Where(&models.IPSAllocationRule{IPSDocumentID: previousID}).
			Find(&previous).Error; err != nil {
			return nil, err
		}
		for _, rule := range previous {
			rules = append(rules, models.IPSAllocationRule{
				ID: uuid.NewString(), IPSDocumentID: ipsID, AssetClassID: rule.AssetClassID,
				MinPct: rule.MinPct, MaxPct: rule.MaxPct, TargetPct: rule.TargetPct,
			})
		}
		return rules, nil
	}

	var classes []models.AssetClass
	if err := tx.Where("active = ?", true).Order("sort_order").Find(&classes).Error; err != nil {
		return nil, err
	}
	for _, class := range classes {
		rules = append(rules, models.IPSAllocationRule{
			ID: uuid.NewString(), IPSDocumentID: ipsID, AssetClassID: class.ID,
			MinPct: class.MinPct, MaxPct: class.MaxPct, TargetPct: class.TargetPct,
		})
	}
	return rules, nil
}

// GetIPS returns one version with its rules.
func GetIPS(id string) (*models.IPSDocument, error) {
	var ips models.IPSDocument
	err := DB.Preload("Document").Preload("Rules.AssetClass").
		Where("id = ?", id).First(&ips).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("IPS version not found")
		}
		return nil, err
	}
	if ips.EffectiveFrom != nil {
		trimmed := normaliseDate(*ips.EffectiveFrom)
		ips.EffectiveFrom = &trimmed
	}
	return &ips, nil
}

// ListIPS returns the versions of a scope, newest first.
func ListIPS(scope, portfolioID, fundID string) ([]models.IPSDocument, error) {
	rows := []models.IPSDocument{}
	query := DB.Preload("Document").Preload("Rules.AssetClass").Order("title, version DESC")
	if scope != "" {
		query = query.Where("scope = ?", strings.ToUpper(scope))
	}
	if portfolioID != "" {
		query = query.Where("portfolio_id = ?", portfolioID)
	}
	if fundID != "" {
		query = query.Where("fund_id = ?", fundID)
	}
	if err := query.Find(&rows).Error; err != nil {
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

// PublishedIPS is the firm policy in force, or a portfolio's own.
func PublishedIPS(portfolioID string) (*models.IPSDocument, error) {
	var ips models.IPSDocument
	query := DB.Preload("Rules.AssetClass").Where("status = ?", models.IPSPublished)
	if portfolioID != "" {
		if err := query.Where("scope = ? AND portfolio_id = ?", models.IPSScopePortfolio, portfolioID).
			First(&ips).Error; err == nil {
			return &ips, nil
		}
		query = DB.Preload("Rules.AssetClass").Where("status = ?", models.IPSPublished)
	}
	err := query.Where("scope = ?", models.IPSScopeFirm).First(&ips).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &ips, nil
}

// PublishedFundIPS is the policy in force for a fund: the fund's own where
// one is published, the firm's universe-wide policy otherwise.
func PublishedFundIPS(fundID string) (*models.IPSDocument, error) {
	if strings.TrimSpace(fundID) != "" {
		var ips models.IPSDocument
		err := DB.Preload("Rules.AssetClass").
			Where("status = ? AND scope = ? AND fund_id = ?",
				models.IPSPublished, models.IPSScopeFund, fundID).First(&ips).Error
		if err == nil {
			return &ips, nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
	}
	return PublishedIPS("")
}

// IPSRuleInput is one class's band under a draft version.
type IPSRuleInput struct {
	AssetClassCode string  `json:"asset_class_code"`
	MinPct         float64 `json:"min_allocation_pct"`
	MaxPct         float64 `json:"max_allocation_pct"`
	TargetPct      float64 `json:"strategic_target_pct"`
}

// SetIPSRules replaces a draft version's allocation rules.
func SetIPSRules(actor *models.User, ipsID string, inputs []IPSRuleInput) (*models.IPSDocument, error) {
	ips, err := GetIPS(ipsID)
	if err != nil {
		return nil, err
	}
	if ips.Status != models.IPSDraft {
		return nil, Conflict("A published version's rules are fixed; upload a new version to change them")
	}

	rules := make([]models.IPSAllocationRule, 0, len(inputs))
	sumMin, sumMax := 0.0, 0.0
	seen := map[string]bool{}
	for _, input := range inputs {
		class, err := assetClassByCode(input.AssetClassCode)
		if err != nil {
			return nil, err
		}
		if seen[class.ID] {
			return nil, BadRequest("Asset class " + class.Code + " appears twice")
		}
		seen[class.ID] = true
		if err := validateBand(class.Name, input.MinPct, input.TargetPct, input.MaxPct); err != nil {
			return nil, err
		}
		sumMin += input.MinPct
		sumMax += input.MaxPct
		rules = append(rules, models.IPSAllocationRule{
			ID: uuid.NewString(), IPSDocumentID: ipsID, AssetClassID: class.ID,
			MinPct: input.MinPct, MaxPct: input.MaxPct, TargetPct: input.TargetPct,
		})
	}
	if sumMin > 100 {
		return nil, BadRequest(fmt.Sprintf("The minimums add up to %.2f%% — no allocation can reach 100%%", sumMin))
	}
	if sumMax < 100 {
		return nil, BadRequest(fmt.Sprintf("The maximums add up to %.2f%% — no allocation can reach 100%%", sumMax))
	}

	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where(&models.IPSAllocationRule{IPSDocumentID: ipsID}).
			Delete(&models.IPSAllocationRule{}).Error; err != nil {
			return err
		}
		if len(rules) == 0 {
			return nil
		}
		return tx.Create(&rules).Error
	})
	if err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModulePortfolios, "Set IPS allocation rules", ipsID,
		fmt.Sprintf("%d class band(s)", len(rules)))
	return GetIPS(ipsID)
}

// PublishIPSInput carries what publication records.
type PublishIPSInput struct {
	EffectiveFrom string `json:"effective_from"`
	ChangeSummary string `json:"change_summary"`
}

// PublishIPS makes a draft the version in force. The one it supersedes is
// retired, but no portfolio is rewritten: each keeps the version it was
// built on and is prompted to re-align.
func PublishIPS(actor *models.User, ipsID string, input PublishIPSInput) (*models.IPSDocument, error) {
	ips, err := GetIPS(ipsID)
	if err != nil {
		return nil, err
	}
	if ips.Status != models.IPSDraft {
		return nil, Conflict("Only a draft can be published")
	}
	if strings.TrimSpace(input.ChangeSummary) == "" && strings.TrimSpace(ips.ChangeSummary) == "" {
		return nil, BadRequest("Say what changed in this version")
	}
	// The uploader is not the publisher: the policy that governs allocations
	// gets a second pair of eyes, as the order blotter does.
	if ips.UploadedBy == actor.ID && !actor.HasPermission(PermAdminRoles) {
		return nil, Forbidden("The person who uploaded a version cannot publish it")
	}
	effective, err := optionalDate(input.EffectiveFrom)
	if err != nil {
		return nil, err
	}
	if effective == nil {
		today := time.Now().Format(dateLayout)
		effective = &today
	}
	floor, err := addDays(time.Now().Format(dateLayout), -30)
	if err != nil {
		return nil, err
	}
	if *effective < floor {
		return nil, BadRequest("The effective date cannot be more than 30 days in the past")
	}

	now := time.Now()
	setText(&ips.ChangeSummary, input.ChangeSummary)
	ips.Status = models.IPSPublished
	ips.EffectiveFrom = effective
	ips.PublishedBy = &actor.ID
	ips.PublishedAt = &now

	err = DB.Transaction(func(tx *gorm.DB) error {
		retire := tx.Model(&models.IPSDocument{}).
			Where("status = ? AND scope = ? AND id <> ?", models.IPSPublished, ips.Scope, ips.ID)
		if ips.PortfolioID != nil {
			retire = retire.Where("portfolio_id = ?", *ips.PortfolioID)
		} else {
			retire = retire.Where("portfolio_id IS NULL")
		}
		if ips.FundID != nil {
			retire = retire.Where("fund_id = ?", *ips.FundID)
		} else {
			retire = retire.Where("fund_id IS NULL")
		}
		if err := retire.Update("status", models.IPSSuperseded).Error; err != nil {
			return err
		}
		if err := tx.Omit("Rules", "Document").Save(ips).Error; err != nil {
			return err
		}
		// A fund-scoped policy is what bands that fund, so publishing it is
		// what puts the bands in force.
		if ips.FundID != nil {
			return applyFundPolicyBands(tx, *ips.FundID, ips.Rules)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModulePortfolios, "Published IPS version", ips.ID,
		fmt.Sprintf("%s v%d effective %s. %s", ips.Title, ips.Version, *effective, ips.ChangeSummary))
	return GetIPS(ips.ID)
}

// applyFundPolicyBands puts a fund-scoped policy's bands in force on its fund.
//
// Classes the policy names are set to its bands; classes it names that the
// fund did not carry are added. A class the fund still holds but the policy
// omits is left in place rather than removed — dropping it would orphan real
// holdings, and the valuation flags it as outside its band anyway.
func applyFundPolicyBands(tx *gorm.DB, fundID string, rules []models.IPSAllocationRule) error {
	var existing []models.FundAssetClass
	if err := tx.Where("fund_id = ?", fundID).Find(&existing).Error; err != nil {
		return err
	}
	byClass := map[string]models.FundAssetClass{}
	for _, row := range existing {
		byClass[row.AssetClassID] = row
	}

	for _, rule := range rules {
		row, carried := byClass[rule.AssetClassID]
		if !carried {
			row = models.FundAssetClass{
				ID: uuid.NewString(), FundID: fundID, AssetClassID: rule.AssetClassID,
			}
		}
		row.MinPct, row.MaxPct, row.TargetPct = rule.MinPct, rule.MaxPct, rule.TargetPct
		row.Source = "IPS"
		if err := tx.Save(&row).Error; err != nil {
			return err
		}
	}
	return nil
}

// OpenIPSDocument returns the policy file for preview or download.
func OpenIPSDocument(ctx context.Context, ipsID string) (*models.Document, ioReadCloser, error) {
	ips, err := GetIPS(ipsID)
	if err != nil {
		return nil, nil, err
	}
	return openDocument(ctx, ipsDocuments, ips.ID, ips.DocumentID)
}
