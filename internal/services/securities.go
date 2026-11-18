package services

// The security master and the issuer register.
//
// docs/GAP_ANALYSIS.md §3.1 named this as the gap blocking every other one:
// Order.InstrumentID is free text, so nothing in the system can answer "what
// is this instrument, who issued it, what does it pay and may we hold it".
// Prices, accruals, issuer concentration and the related-party cap all hang
// off answers this file provides.
//
// Two rules the guide states and this enforces:
//
//   - A security must not be traded unless approved in the investment
//     universe. Approval is a state with an approver on it, and whoever added
//     the instrument cannot be the one who approves it.
//   - Terms are required once an instrument pays. A dated instrument with no
//     day-count convention cannot be accrued, and letting one onto the master
//     without it only moves the failure to the valuation run.
//
// Nothing here rewrites Order.InstrumentID or FundHolding.SecurityCode. Those
// stay free text until the ledger work links them, with its own backfill —
// see the note in models/market_data.go.

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

var validInstrumentTypes = map[string]bool{
	models.InstrumentCash: true, models.InstrumentFixedDeposit: true,
	models.InstrumentUnitTrust: true, models.InstrumentSukuk: true,
	models.InstrumentEquity: true, models.InstrumentProperty: true,
}

var validQuotations = map[string]bool{
	models.QuotationUnit: true, models.QuotationPctPar: true, models.QuotationYield: true,
}

var validIFRSClassifications = map[string]bool{
	models.IFRSFairValueProfitLoss: true, models.IFRSFairValueOCI: true,
	models.IFRSAmortisedCost: true,
}

var validDayCounts = map[string]bool{
	"ACT_365": true, "ACT_360": true, "D30_360": true, "ACT_ACT": true,
}

var validDistributionFrequencies = map[int]bool{0: true, 1: true, 2: true, 4: true, 12: true}

/* ---- Issuers ----------------------------------------------------------- */

// IssuerView is one issuer with how much of the master it stands behind.
type IssuerView struct {
	models.Issuer
	Securities int64 `json:"securities"`
}

// ListIssuers returns the register, active first, each with the number of
// securities naming it — so deactivating one shows what it would touch.
func ListIssuers() ([]IssuerView, error) {
	var issuers []models.Issuer
	if err := DB.Order("active DESC, name").Find(&issuers).Error; err != nil {
		return nil, err
	}
	if len(issuers) == 0 {
		return []IssuerView{}, nil
	}

	type count struct {
		IssuerID   string
		Securities int64
	}
	var counts []count
	err := DB.Model(&models.Security{}).
		Select("issuer_id, count(*) AS securities").Group("issuer_id").Scan(&counts).Error
	if err != nil {
		return nil, err
	}
	byIssuer := make(map[string]int64, len(counts))
	for _, c := range counts {
		byIssuer[c.IssuerID] = c.Securities
	}

	views := make([]IssuerView, 0, len(issuers))
	for _, issuer := range issuers {
		views = append(views, IssuerView{Issuer: issuer, Securities: byIssuer[issuer.ID]})
	}
	return views, nil
}

// IssuerInput is an issuer as it is added or amended.
type IssuerInput struct {
	Name             string `json:"name"`
	LEI              string `json:"lei"`
	CountryCode      string `json:"country_code"`
	Sector           string `json:"sector"`
	IsRelatedParty   bool   `json:"is_related_party"`
	RelatedPartyNote string `json:"related_party_note"`
}

// CreateIssuer adds an issuer. Names are unique case-insensitively, because
// issuer exposure is only meaningful if the same institution is one row.
func CreateIssuer(actor *models.User, input IssuerInput) (*models.Issuer, error) {
	name := strings.TrimSpace(input.Name)
	if name == "" {
		return nil, BadRequest("The issuer's name is required")
	}
	if len(name) > 200 {
		return nil, BadRequest("The issuer's name must be 200 characters or fewer")
	}
	// A related-party flag with nothing written against it is an assertion
	// nobody owns, and reg 39's 10% cap is measured off it.
	if input.IsRelatedParty && len(strings.TrimSpace(input.RelatedPartyNote)) < 10 {
		return nil, BadRequest("Say how this issuer is related to the firm, in at least 10 characters")
	}

	var existing models.Issuer
	err := DB.Where("lower(name) = lower(?)", name).First(&existing).Error
	if err == nil {
		return nil, Conflict("An issuer named " + existing.Name + " is already on the register")
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}

	issuer := models.Issuer{
		ID:               uuid.NewString(),
		Name:             name,
		LEI:              strings.ToUpper(strings.TrimSpace(input.LEI)),
		CountryCode:      countryOr(input.CountryCode),
		Sector:           strings.TrimSpace(input.Sector),
		IsRelatedParty:   input.IsRelatedParty,
		RelatedPartyNote: strings.TrimSpace(input.RelatedPartyNote),
		Active:           true,
		CreatedByUserID:  actor.ID,
	}
	if err := DB.Create(&issuer).Error; err != nil {
		return nil, err
	}

	detail := issuer.CountryCode
	if issuer.IsRelatedParty {
		detail += ", flagged a related party: " + issuer.RelatedPartyNote
	}
	RecordAudit(actor, AuditModuleMarketData, "Added issuer", issuer.Name, detail)
	return &issuer, nil
}

// UpdateIssuerInput carries only what is changing.
type UpdateIssuerInput struct {
	Name             *string `json:"name"`
	LEI              *string `json:"lei"`
	CountryCode      *string `json:"country_code"`
	Sector           *string `json:"sector"`
	IsRelatedParty   *bool   `json:"is_related_party"`
	RelatedPartyNote *string `json:"related_party_note"`
	Active           *bool   `json:"active"`
}

// UpdateIssuer amends the register.
//
// The related-party flag is audited with its old and new value, because it is
// the input to a hard regulatory cap: turning it off quietly would raise the
// firm's related-party headroom by whatever that issuer holds, and reg 39 is
// the one limit where that must never go unrecorded.
func UpdateIssuer(actor *models.User, issuerID string, input UpdateIssuerInput) (*models.Issuer, error) {
	issuer, err := getIssuer(issuerID)
	if err != nil {
		return nil, err
	}

	updates := map[string]any{"updated_at": time.Now()}
	var changes []string

	if input.Name != nil {
		name := strings.TrimSpace(*input.Name)
		if name == "" {
			return nil, BadRequest("The issuer's name is required")
		}
		if !strings.EqualFold(name, issuer.Name) {
			var clash models.Issuer
			err := DB.Where("lower(name) = lower(?) AND id <> ?", name, issuer.ID).First(&clash).Error
			if err == nil {
				return nil, Conflict("An issuer named " + clash.Name + " is already on the register")
			}
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, err
			}
		}
		if name != issuer.Name {
			updates["name"] = name
			changes = append(changes, "renamed from "+issuer.Name+" to "+name)
		}
	}
	if input.LEI != nil {
		updates["lei"] = strings.ToUpper(strings.TrimSpace(*input.LEI))
	}
	if input.CountryCode != nil {
		updates["country_code"] = countryOr(*input.CountryCode)
	}
	if input.Sector != nil {
		updates["sector"] = strings.TrimSpace(*input.Sector)
	}

	note := issuer.RelatedPartyNote
	if input.RelatedPartyNote != nil {
		note = strings.TrimSpace(*input.RelatedPartyNote)
		updates["related_party_note"] = note
	}
	if input.IsRelatedParty != nil && *input.IsRelatedParty != issuer.IsRelatedParty {
		if *input.IsRelatedParty && len(note) < 10 {
			return nil, BadRequest("Say how this issuer is related to the firm, in at least 10 characters")
		}
		if !*input.IsRelatedParty && len(note) < 10 {
			return nil, BadRequest("Say why this issuer is no longer a related party, in at least 10 characters")
		}
		updates["is_related_party"] = *input.IsRelatedParty
		changes = append(changes, fmt.Sprintf("related-party flag %v to %v — %s",
			issuer.IsRelatedParty, *input.IsRelatedParty, note))
		// Recorded with its before and after, not only in the narrative: this
		// flag is what the Licensing Regs 2025 reg 39 cap is measured off, and
		// it is the one change here that must be reconstructible field by
		// field years later.
		RecordAuditChange(actor, AuditModuleMarketData, "Changed related-party status",
			issuer.Name, "is_related_party", issuer.IsRelatedParty, *input.IsRelatedParty)
	}
	if input.Active != nil && *input.Active != issuer.Active {
		// Deactivating an issuer that still backs a tradeable security would
		// leave the master asserting something the register denies.
		if !*input.Active {
			var live int64
			err := DB.Model(&models.Security{}).
				Where("issuer_id = ? AND universe_status = ?", issuer.ID, models.UniverseApproved).
				Count(&live).Error
			if err != nil {
				return nil, err
			}
			if live > 0 {
				return nil, Conflict(fmt.Sprintf(
					"%s still backs %d approved securities. Suspend those first.", issuer.Name, live))
			}
		}
		updates["active"] = *input.Active
		changes = append(changes, activeLabel(*input.Active))
	}

	if err := DB.Model(&models.Issuer{}).Where("id = ?", issuer.ID).Updates(updates).Error; err != nil {
		return nil, err
	}
	updated, err := getIssuer(issuerID)
	if err != nil {
		return nil, err
	}
	if len(changes) > 0 {
		RecordAudit(actor, AuditModuleMarketData, "Updated issuer", updated.Name,
			strings.Join(changes, "; "))
	}
	return updated, nil
}

func getIssuer(issuerID string) (*models.Issuer, error) {
	var issuer models.Issuer
	if err := DB.Where("id = ?", issuerID).First(&issuer).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("Issuer not found")
		}
		return nil, err
	}
	return &issuer, nil
}

/* ---- Securities -------------------------------------------------------- */

// SecurityView is one instrument with the two things a desk asks about it
// that are not columns: whether it can be traded now, and its settlement
// cycle.
type SecurityView struct {
	models.Security
	Tradeable      bool   `json:"tradeable"`
	SettlementDays int    `json:"settlement_days"`
	SettlementNote string `json:"settlement_note"`
	DaysToMaturity *int   `json:"days_to_maturity,omitempty"`
}

// SecurityFilters narrows the master.
type SecurityFilters struct {
	Status         string
	AssetClassCode string
	IssuerID       string
	Search         string
	TradeableOnly  bool
}

// ListSecurities returns the master, what can be traded first.
func ListSecurities(filters SecurityFilters) ([]SecurityView, error) {
	query := DB.Preload("Issuer").Preload("AssetClass")

	switch strings.ToUpper(strings.TrimSpace(filters.Status)) {
	case "", "ALL":
	case "LIVE":
		query = query.Where("universe_status IN ?",
			[]string{models.UniversePending, models.UniverseApproved, models.UniverseSuspended})
	default:
		query = query.Where("universe_status = ?", strings.ToUpper(strings.TrimSpace(filters.Status)))
	}
	if code := strings.ToUpper(strings.TrimSpace(filters.AssetClassCode)); code != "" {
		query = query.Where("asset_class_code = ?", code)
	}
	if issuer := strings.TrimSpace(filters.IssuerID); issuer != "" {
		query = query.Where("issuer_id = ?", issuer)
	}
	if search := strings.TrimSpace(filters.Search); search != "" {
		like := "%" + strings.ToLower(search) + "%"
		query = query.Where("lower(code) LIKE ? OR lower(name) LIKE ? OR lower(coalesce(isin,'')) LIKE ?",
			like, like, like)
	}
	if filters.TradeableOnly {
		query = query.Where("universe_status = ? AND shariah_status = ?",
			models.UniverseApproved, models.ShariahApproved)
	}

	var securities []models.Security
	err := query.Order(`CASE universe_status WHEN 'APPROVED' THEN 0 WHEN 'PENDING' THEN 1
		WHEN 'SUSPENDED' THEN 2 ELSE 3 END, asset_class_code, code`).Find(&securities).Error
	if err != nil {
		return nil, err
	}

	today := truncateToDay(time.Now())
	views := make([]SecurityView, 0, len(securities))
	for _, security := range securities {
		views = append(views, describeSecurity(security, today))
	}
	return views, nil
}

// GetSecurity returns one instrument.
func GetSecurity(securityID string) (*SecurityView, error) {
	security, err := loadSecurity(securityID)
	if err != nil {
		return nil, err
	}
	view := describeSecurity(*security, truncateToDay(time.Now()))
	return &view, nil
}

// SecurityInput is an instrument as it is added.
type SecurityInput struct {
	Code                  string   `json:"code"`
	ISIN                  string   `json:"isin"`
	Name                  string   `json:"name"`
	IssuerID              string   `json:"issuer_id"`
	AssetClassCode        string   `json:"asset_class_code"`
	InstrumentType        string   `json:"instrument_type"`
	MarketCode            string   `json:"market_code"`
	Currency              string   `json:"currency"`
	FaceValue             *float64 `json:"face_value"`
	ProfitRatePct         *float64 `json:"profit_rate_pct"`
	DistributionFrequency *int     `json:"distribution_frequency"`
	FirstDistributionDate string   `json:"first_distribution_date"`
	MaturityDate          string   `json:"maturity_date"`
	DayCountConvention    string   `json:"day_count_convention"`
	WithholdingRatePct    float64  `json:"withholding_rate_pct"`
	PriceQuotation        string   `json:"price_quotation"`
	IFRSClassification    string   `json:"ifrs_classification"`
	ShariahStatus         string   `json:"shariah_status"`
	ShariahNote           string   `json:"shariah_note"`
}

// CreateSecurity adds an instrument to the master, unapproved.
//
// It opens PENDING however complete the submission is: the guide's rule is
// that an instrument is not tradeable until the firm has approved it, and an
// instrument that arrived approved because its paperwork was tidy would make
// that rule decorative.
func CreateSecurity(actor *models.User, input SecurityInput) (*SecurityView, error) {
	code := strings.ToUpper(strings.TrimSpace(input.Code))
	if code == "" {
		return nil, BadRequest("The security's code is required")
	}
	name := strings.TrimSpace(input.Name)
	if name == "" {
		return nil, BadRequest("The security's name is required")
	}

	var clash models.Security
	err := DB.Where("upper(code) = ?", code).First(&clash).Error
	if err == nil {
		return nil, Conflict("A security coded " + clash.Code + " is already on the master")
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}

	issuer, err := getIssuer(strings.TrimSpace(input.IssuerID))
	if err != nil {
		return nil, err
	}
	if !issuer.Active {
		return nil, BadRequest(issuer.Name + " is deactivated and cannot issue new securities")
	}

	assetClass, err := activeAssetClassByCode(input.AssetClassCode)
	if err != nil {
		return nil, err
	}

	security := models.Security{
		ID:                 uuid.NewString(),
		Code:               code,
		Name:               name,
		IssuerID:           issuer.ID,
		AssetClassID:       assetClass.ID,
		AssetClassCode:     assetClass.Code,
		WithholdingRatePct: input.WithholdingRatePct,
		UniverseStatus:     models.UniversePending,
		CreatedByUserID:    actor.ID,
		CreatedByName:      actor.Name,
	}
	if err := applySecurityTerms(&security, input); err != nil {
		return nil, err
	}

	if isin := strings.ToUpper(strings.TrimSpace(input.ISIN)); isin != "" {
		if len(isin) != 12 {
			return nil, BadRequest("An ISIN is 12 characters")
		}
		var isinClash models.Security
		err := DB.Where("isin = ?", isin).First(&isinClash).Error
		if err == nil {
			return nil, Conflict("ISIN " + isin + " is already held by " + isinClash.Code)
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
		security.ISIN = &isin
	}

	if err := DB.Create(&security).Error; err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleMarketData, "Added security", security.Code,
		fmt.Sprintf("%s, %s, %s, issued by %s — awaiting approval",
			security.Name, security.AssetClassCode, security.Currency, issuer.Name))
	NotifyRole(NotifyInput{
		Role:    RoleRisk,
		Kind:    "SECURITY_AWAITING_APPROVAL",
		Title:   security.Code + " is awaiting universe approval",
		Message: security.Name + " was added by " + actor.Name + " and cannot be traded until approved.",
		Link:    "/securities",
		Actor:   actor,
	})
	return GetSecurity(security.ID)
}

// UpdateSecurity amends an instrument's terms.
//
// Amending an approved security returns it to PENDING. Terms are what the
// accrual and the valuation read: changing a profit rate or a maturity after
// approval changes what the instrument is, and the approval on file was given
// for the old terms.
func UpdateSecurity(actor *models.User, securityID string, input SecurityInput) (*SecurityView, error) {
	security, err := loadSecurity(securityID)
	if err != nil {
		return nil, err
	}
	if security.UniverseStatus == models.UniverseRetired {
		return nil, Conflict("A retired security cannot be amended")
	}

	before := *security
	if strings.TrimSpace(input.AssetClassCode) != "" {
		assetClass, err := activeAssetClassByCode(input.AssetClassCode)
		if err != nil {
			return nil, err
		}
		security.AssetClassID, security.AssetClassCode = assetClass.ID, assetClass.Code
	}
	if issuerID := strings.TrimSpace(input.IssuerID); issuerID != "" && issuerID != security.IssuerID {
		issuer, err := getIssuer(issuerID)
		if err != nil {
			return nil, err
		}
		if !issuer.Active {
			return nil, BadRequest(issuer.Name + " is deactivated")
		}
		security.IssuerID = issuer.ID
	}
	if name := strings.TrimSpace(input.Name); name != "" {
		security.Name = name
	}
	security.WithholdingRatePct = input.WithholdingRatePct
	if err := applySecurityTerms(security, input); err != nil {
		return nil, err
	}

	changes := describeTermChanges(before, *security)
	// Only a change that moves what the instrument pays or when it matures
	// withdraws the approval. A corrected spelling does not.
	if security.UniverseStatus == models.UniverseApproved && len(changes) > 0 {
		security.UniverseStatus = models.UniversePending
		security.ApprovedByUserID = nil
		security.ApprovedByName = ""
		security.ApprovedAt = nil
		security.StatusNote = "Returned for approval: " + strings.Join(changes, "; ")
	}
	security.UpdatedAt = time.Now()

	if err := DB.Save(security).Error; err != nil {
		return nil, err
	}

	detail := strings.Join(changes, "; ")
	if detail == "" {
		detail = "no change to terms"
	}
	RecordAudit(actor, AuditModuleMarketData, "Updated security", security.Code, detail)
	return GetSecurity(security.ID)
}

// SecurityDecisionInput is the approval, suspension or retirement.
type SecurityDecisionInput struct {
	Note string `json:"note"`
}

// ApproveSecurity admits an instrument to the investment universe.
//
// Whoever added it cannot approve it. The same separation as every other
// judgement in this system, and for the same reason: the person who wants to
// trade something is the last person who should decide whether it may be
// traded.
func ApproveSecurity(actor *models.User, securityID string, input SecurityDecisionInput) (*SecurityView, error) {
	security, err := loadSecurity(securityID)
	if err != nil {
		return nil, err
	}
	if security.UniverseStatus == models.UniverseApproved {
		return nil, Conflict("This security is already approved")
	}
	if security.UniverseStatus == models.UniverseRetired {
		return nil, Conflict("A retired security cannot be approved")
	}
	if security.CreatedByUserID == actor.ID {
		return nil, Forbidden("Whoever added a security cannot also approve it for trading")
	}
	// The Shariah screen is a separate gate, and approving into the universe
	// does not stand in for it.
	if security.ShariahStatus == models.ShariahExcluded {
		return nil, Conflict("This instrument has been excluded by the Shariah screen and cannot be approved")
	}
	if err := requireTermsForAccrual(*security); err != nil {
		return nil, err
	}

	now := time.Now()
	updates := map[string]any{
		"universe_status":     models.UniverseApproved,
		"approved_by_user_id": actor.ID,
		"approved_by_name":    actor.Name,
		"approved_at":         now,
		"status_note":         strings.TrimSpace(input.Note),
		"updated_at":          now,
	}
	if err := DB.Model(&models.Security{}).Where("id = ?", security.ID).Updates(updates).Error; err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleMarketData, "Approved security for trading", security.Code,
		"Added by "+security.CreatedByName+"; "+strings.TrimSpace(input.Note))
	return GetSecurity(security.ID)
}

// SuspendSecurity stops an instrument being traded without retiring it — an
// issuer in difficulty, a Shariah review reopened. Existing holdings are
// untouched: a suspension is about new trades, and nothing here reaches into
// a portfolio.
func SuspendSecurity(actor *models.User, securityID string, input SecurityDecisionInput) (*SecurityView, error) {
	note := strings.TrimSpace(input.Note)
	if len(note) < 10 {
		return nil, BadRequest("Say why the security is being suspended, in at least 10 characters")
	}
	return setSecurityStatus(actor, securityID, models.UniverseSuspended, note,
		"Suspended security")
}

// RetireSecurity closes an instrument out: matured, redeemed, sold down.
// Never deleted — a past holding, a past price and a past trade all name it.
func RetireSecurity(actor *models.User, securityID string, input SecurityDecisionInput) (*SecurityView, error) {
	note := strings.TrimSpace(input.Note)
	if len(note) < 10 {
		return nil, BadRequest("Say why the security is being retired, in at least 10 characters")
	}
	return setSecurityStatus(actor, securityID, models.UniverseRetired, note, "Retired security")
}

// SetShariahStatus records the Shariah board's own view, which gates trading
// independently of the firm's commercial approval.
func SetShariahStatus(actor *models.User, securityID, status, note string) (*SecurityView, error) {
	security, err := loadSecurity(securityID)
	if err != nil {
		return nil, err
	}
	status = strings.ToUpper(strings.TrimSpace(status))
	if status != models.ShariahApproved && status != models.ShariahUnderReview &&
		status != models.ShariahExcluded {
		return nil, BadRequest("Shariah status must be APPROVED, UNDER_REVIEW or EXCLUDED")
	}
	note = strings.TrimSpace(note)
	if status == models.ShariahExcluded && len(note) < 10 {
		return nil, BadRequest("Say why the instrument is excluded, in at least 10 characters")
	}

	updates := map[string]any{
		"shariah_status": status,
		"shariah_note":   note,
		"updated_at":     time.Now(),
	}
	// An exclusion withdraws the ability to trade immediately. It does not
	// retire the instrument: what is already held still has to be valued and
	// reported while it is unwound.
	if status == models.ShariahExcluded && security.UniverseStatus == models.UniverseApproved {
		updates["universe_status"] = models.UniverseSuspended
		updates["status_note"] = "Suspended by the Shariah screen: " + note
	}
	if err := DB.Model(&models.Security{}).Where("id = ?", security.ID).Updates(updates).Error; err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleMarketData, "Set Shariah status", security.Code,
		security.ShariahStatus+" → "+status+"; "+note)
	return GetSecurity(security.ID)
}

/* ---- internals -------------------------------------------------------- */

func setSecurityStatus(actor *models.User, securityID, status, note, action string) (*SecurityView, error) {
	security, err := loadSecurity(securityID)
	if err != nil {
		return nil, err
	}
	if security.UniverseStatus == status {
		return nil, Conflict("This security is already " + strings.ToLower(status))
	}

	err = DB.Model(&models.Security{}).Where("id = ?", security.ID).
		Updates(map[string]any{
			"universe_status": status,
			"status_note":     note,
			"updated_at":      time.Now(),
		}).Error
	if err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleMarketData, action, security.Code,
		security.UniverseStatus+" → "+status+"; "+note)
	return GetSecurity(security.ID)
}

func loadSecurity(securityID string) (*models.Security, error) {
	var security models.Security
	err := DB.Preload("Issuer").Preload("AssetClass").
		Where("id = ?", securityID).First(&security).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("Security not found")
		}
		return nil, err
	}
	return &security, nil
}

// describeSecurity adds what the master works out rather than stores: the
// settlement cycle in force and how long an instrument has left to run.
func describeSecurity(security models.Security, today time.Time) SecurityView {
	view := SecurityView{Security: security, Tradeable: security.Tradeable()}

	if cycle, err := SettlementDateFor(security.AssetClassCode, security.MarketCode, today); err == nil {
		view.SettlementDays = cycle.SettlementDays
		view.SettlementNote = fmt.Sprintf("T+%d", cycle.SettlementDays)
		if cycle.Assumed {
			view.SettlementNote += " (no cycle configured for this class)"
		}
	}
	if security.MaturityDate != nil {
		if maturity, err := time.Parse(dateLayout, normaliseDate(*security.MaturityDate)); err == nil {
			days := int(maturity.Sub(today).Hours() / 24)
			view.DaysToMaturity = &days
		}
	}
	return view
}

// applySecurityTerms validates and sets the terms common to create and
// update. The conditional requirements are the point: an instrument that pays
// needs a convention and a rate, and one that does not must not carry them.
func applySecurityTerms(security *models.Security, input SecurityInput) error {
	instrumentType := strings.ToUpper(strings.TrimSpace(input.InstrumentType))
	if instrumentType == "" {
		instrumentType = security.InstrumentType
	}
	if !validInstrumentTypes[instrumentType] {
		return BadRequest("Instrument type must be one of CA, FD, UT, SK, EQ or PR")
	}
	security.InstrumentType = instrumentType

	currency := strings.ToUpper(strings.TrimSpace(input.Currency))
	if currency == "" {
		currency = security.Currency
	}
	if len(currency) != 3 {
		return BadRequest("The currency must be a three-letter ISO code")
	}
	security.Currency = currency

	marketCode := strings.ToUpper(strings.TrimSpace(input.MarketCode))
	if marketCode == "" {
		marketCode = security.MarketCode
	}
	if marketCode == "" {
		marketCode = models.MarketOTC
	}
	security.MarketCode = marketCode

	quotation := strings.ToUpper(strings.TrimSpace(input.PriceQuotation))
	if quotation == "" {
		quotation = security.PriceQuotation
	}
	if quotation == "" {
		quotation = models.QuotationUnit
	}
	if !validQuotations[quotation] {
		return BadRequest("Price quotation must be UNIT, PCT_PAR or YIELD")
	}
	security.PriceQuotation = quotation

	classification := strings.ToUpper(strings.TrimSpace(input.IFRSClassification))
	if classification == "" {
		classification = security.IFRSClassification
	}
	if classification == "" {
		classification = models.IFRSFairValueProfitLoss
	}
	if !validIFRSClassifications[classification] {
		return BadRequest("IFRS classification must be FVTPL, FVOCI or AMORTISED_COST")
	}
	security.IFRSClassification = classification

	if shariah := strings.ToUpper(strings.TrimSpace(input.ShariahStatus)); shariah != "" {
		if shariah != models.ShariahApproved && shariah != models.ShariahUnderReview &&
			shariah != models.ShariahExcluded {
			return BadRequest("Shariah status must be APPROVED, UNDER_REVIEW or EXCLUDED")
		}
		security.ShariahStatus = shariah
	} else if security.ShariahStatus == "" {
		security.ShariahStatus = models.ShariahUnderReview
	}
	security.ShariahNote = strings.TrimSpace(input.ShariahNote)

	// A price quoted as a percentage of par is meaningless without a face
	// value to apply it to.
	security.FaceValue = input.FaceValue
	if security.PriceQuotation == models.QuotationPctPar &&
		(security.FaceValue == nil || *security.FaceValue <= 0) {
		return BadRequest("An instrument quoted as a percentage of par needs a face value")
	}

	security.ProfitRatePct = input.ProfitRatePct
	if security.ProfitRatePct != nil && (*security.ProfitRatePct < 0 || *security.ProfitRatePct > 100) {
		return BadRequest("The profit rate must be between 0 and 100 percent")
	}
	if input.WithholdingRatePct < 0 || input.WithholdingRatePct > 100 {
		return BadRequest("The withholding rate must be between 0 and 100 percent")
	}

	security.DistributionFrequency = input.DistributionFrequency
	if security.DistributionFrequency != nil && !validDistributionFrequencies[*security.DistributionFrequency] {
		return BadRequest("Distributions a year must be 0, 1, 2, 4 or 12")
	}

	if convention := strings.ToUpper(strings.TrimSpace(input.DayCountConvention)); convention != "" {
		if !validDayCounts[convention] {
			return BadRequest("The day-count convention must be ACT_365, ACT_360, D30_360 or ACT_ACT")
		}
		security.DayCountConvention = convention
	}

	security.FirstDistributionDate = nil
	if err := setDate(&security.FirstDistributionDate, input.FirstDistributionDate,
		"First distribution date"); err != nil {
		return err
	}
	security.MaturityDate = nil
	if err := setDate(&security.MaturityDate, input.MaturityDate, "Maturity date"); err != nil {
		return err
	}
	return nil
}

// requireTermsForAccrual is checked at approval rather than at capture: an
// instrument can be put on the master while its terms are still being
// confirmed, but it cannot be traded until they are, because the accrual and
// the valuation have no defaults to fall back on.
func requireTermsForAccrual(security models.Security) error {
	if !security.Dated() {
		return nil
	}
	if security.DayCountConvention == "" {
		return Conflict("A security that pays distributions needs a day-count convention before it can be approved")
	}
	if security.ProfitRatePct == nil {
		return Conflict("A security that pays distributions needs a profit rate before it can be approved")
	}
	if security.FaceValue == nil || *security.FaceValue <= 0 {
		return Conflict("A security that pays distributions needs a face value before it can be approved")
	}
	return nil
}

// describeTermChanges lists what moved, so the audit trail says which change
// withdrew an approval rather than only that one did.
func describeTermChanges(before, after models.Security) []string {
	var changes []string
	if before.AssetClassCode != after.AssetClassCode {
		changes = append(changes, "asset class "+before.AssetClassCode+" → "+after.AssetClassCode)
	}
	if before.IssuerID != after.IssuerID {
		changes = append(changes, "issuer changed")
	}
	if before.Currency != after.Currency {
		changes = append(changes, "currency "+before.Currency+" → "+after.Currency)
	}
	if before.InstrumentType != after.InstrumentType {
		changes = append(changes, "instrument type "+before.InstrumentType+" → "+after.InstrumentType)
	}
	if before.PriceQuotation != after.PriceQuotation {
		changes = append(changes, "quotation "+before.PriceQuotation+" → "+after.PriceQuotation)
	}
	if before.IFRSClassification != after.IFRSClassification {
		changes = append(changes, "IFRS classification "+before.IFRSClassification+" → "+after.IFRSClassification)
	}
	if before.DayCountConvention != after.DayCountConvention {
		changes = append(changes, "day count "+before.DayCountConvention+" → "+after.DayCountConvention)
	}
	if !sameFloat(before.ProfitRatePct, after.ProfitRatePct) {
		changes = append(changes, "profit rate "+floatLabel(before.ProfitRatePct)+" → "+floatLabel(after.ProfitRatePct))
	}
	if !sameFloat(before.FaceValue, after.FaceValue) {
		changes = append(changes, "face value "+floatLabel(before.FaceValue)+" → "+floatLabel(after.FaceValue))
	}
	if before.WithholdingRatePct != after.WithholdingRatePct {
		changes = append(changes, fmt.Sprintf("withholding %.4f → %.4f",
			before.WithholdingRatePct, after.WithholdingRatePct))
	}
	if !sameInt(before.DistributionFrequency, after.DistributionFrequency) {
		changes = append(changes, "distribution frequency changed")
	}
	if !sameDate(before.MaturityDate, after.MaturityDate) {
		changes = append(changes, "maturity "+dateLabel(before.MaturityDate)+" → "+dateLabel(after.MaturityDate))
	}
	if !sameDate(before.FirstDistributionDate, after.FirstDistributionDate) {
		changes = append(changes, "first distribution date changed")
	}
	return changes
}

// activeAssetClassByCode resolves against the firm's own investment universe
// — assetClassByCode in asset_classes.go does the lookup — and adds the two
// conditions the master needs on top: a class has to be named, and a class
// retired from the universe cannot take new instruments.
func activeAssetClassByCode(code string) (*models.AssetClass, error) {
	if strings.TrimSpace(code) == "" {
		return nil, BadRequest("Name the asset class the security belongs to")
	}
	assetClass, err := assetClassByCode(code)
	if err != nil {
		return nil, err
	}
	if !assetClass.Active {
		return nil, BadRequest(assetClass.Name + " has been retired from the investment universe")
	}
	return assetClass, nil
}

func countryOr(code string) string {
	code = strings.ToUpper(strings.TrimSpace(code))
	if len(code) != 2 {
		return "KE"
	}
	return code
}

func activeLabel(active bool) string {
	if active {
		return "reactivated"
	}
	return "deactivated"
}

func sameFloat(a, b *float64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func sameInt(a, b *int) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func sameDate(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return normaliseDate(*a) == normaliseDate(*b)
}

func floatLabel(value *float64) string {
	if value == nil {
		return "unset"
	}
	return fmt.Sprintf("%.4f", *value)
}

func dateLabel(value *string) string {
	if value == nil {
		return "unset"
	}
	return normaliseDate(*value)
}
