package services

// The price master: ingest, staleness, and the override that needs two
// people. Sprint 5 of docs/PHASE_3_4_SPEC.md.
//
// Everything here follows the rule the FX scrape already set: store the
// figure actually used. A valuation signed off last month has to be
// reproducible to the cent today, which it cannot be if its prices are
// re-read live — and a feed outage then degrades to the last published price
// rather than to no valuation.
//
// A price is never overwritten. A correction supersedes the old row, which
// stays on file pointing at its replacement, so the figure a historical
// valuation was struck on can always be shown. Same reason a posted ledger
// entry is reversed rather than edited.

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

var priceTypes = map[string]bool{
	models.PriceTypeClose: true, models.PriceTypeMid: true,
	models.PriceTypeClean: true, models.PriceTypeDirty: true,
	models.PriceTypeNAV: true, models.PriceTypeValuation: true,
}

var priceSources = map[string]bool{
	models.PriceSourceFeedNSE: true, models.PriceSourceFeedCBK: true,
	models.PriceSourceCustodian: true, models.PriceSourceCounterparty: true,
	models.PriceSourceOverride: true, models.PriceSourceModel: true,
	models.PriceSourceValuer: true,
}

var overrideReasons = map[string]bool{
	models.OverrideReasonNoFeed: true, models.OverrideReasonStaleFeed: true,
	models.OverrideReasonFeedError: true, models.OverrideReasonCorpAction: true,
	models.OverrideReasonIlliquid: true, models.OverrideReasonValuer: true,
}

/* ---- Ingest ------------------------------------------------------------ */

// PriceInput is one figure arriving.
type PriceInput struct {
	SecurityID string `json:"security_id"`
	// Accepted as an alternative to the id, because a feed file names
	// instruments by code rather than by our own identifiers.
	SecurityCode    string `json:"security_code"`
	PriceDate       string `json:"price_date"`
	PriceType       string `json:"price_type"`
	Price           string `json:"price"`
	Currency        string `json:"currency"`
	Source          string `json:"source"`
	SourceReference string `json:"source_reference"`
}

// PriceIngestResult is one row's outcome, so a bulk load reports per row
// rather than failing wholesale: a feed file with one bad line should land
// the other nine hundred.
type PriceIngestResult struct {
	SecurityCode string `json:"security_code"`
	PriceDate    string `json:"price_date"`
	PriceType    string `json:"price_type"`
	Accepted     bool   `json:"accepted"`
	Superseded   bool   `json:"superseded"`
	Unchanged    bool   `json:"unchanged"`
	PriceID      string `json:"price_id,omitempty"`
	Problem      string `json:"problem,omitempty"`
}

// PriceIngestReport is one load.
type PriceIngestReport struct {
	RanAt      time.Time           `json:"ran_at"`
	Submitted  int                 `json:"submitted"`
	Accepted   int                 `json:"accepted"`
	Superseded int                 `json:"superseded"`
	Unchanged  int                 `json:"unchanged"`
	Rejected   int                 `json:"rejected"`
	Results    []PriceIngestResult `json:"results"`
}

// IngestPrices takes a feed load.
//
// A figure identical to the one already on file is left alone rather than
// superseded: a feed re-run should not fill the chain with rows that say the
// same thing. A figure that differs supersedes, which is what makes a
// corrected close visible as a correction.
//
// An override cannot be ingested through here. Setting a price by hand is the
// override path, which needs a second person — and a feed source that could
// write MANUAL_OVERRIDE would be a way round that.
func IngestPrices(actor *models.User, inputs []PriceInput) (*PriceIngestReport, error) {
	report := &PriceIngestReport{RanAt: time.Now(), Submitted: len(inputs)}

	for _, input := range inputs {
		result := PriceIngestResult{
			SecurityCode: strings.TrimSpace(input.SecurityCode),
			PriceDate:    normaliseDate(strings.TrimSpace(input.PriceDate)),
			PriceType:    strings.ToUpper(strings.TrimSpace(input.PriceType)),
		}

		price, superseded, unchanged, err := ingestOnePrice(actor, input)
		switch {
		case err != nil:
			result.Problem = err.Error()
			report.Rejected++
		case unchanged:
			result.Unchanged = true
			result.PriceID = price.ID
			report.Unchanged++
		default:
			result.Accepted = true
			result.Superseded = superseded
			result.PriceID = price.ID
			report.Accepted++
			if superseded {
				report.Superseded++
			}
		}
		if price != nil {
			result.SecurityCode = priceSecurityCode(price.SecurityID, result.SecurityCode)
		}
		report.Results = append(report.Results, result)
	}

	if report.Accepted > 0 {
		RecordAudit(actor, AuditModuleMarketData, "Ingested prices",
			fmt.Sprintf("%d prices", report.Accepted),
			fmt.Sprintf("%d accepted (%d superseding an earlier figure), %d unchanged, %d rejected",
				report.Accepted, report.Superseded, report.Unchanged, report.Rejected))
	}
	return report, nil
}

func ingestOnePrice(actor *models.User, input PriceInput) (
	price *models.Price, superseded, unchanged bool, err error) {

	security, err := resolveSecurityForPrice(input.SecurityID, input.SecurityCode)
	if err != nil {
		return nil, false, false, err
	}

	priceDate, err := requireDate(input.PriceDate, "price_date")
	if err != nil {
		return nil, false, false, err
	}
	// A price for a date that has not happened is a data error, not a
	// forecast: nothing downstream would know not to value on it.
	if priceDate > time.Now().Format(dateLayout) {
		return nil, false, false, BadRequest("A price cannot be dated in the future")
	}

	priceType := strings.ToUpper(strings.TrimSpace(input.PriceType))
	if priceType == "" {
		priceType = models.PriceTypeClose
	}
	if !priceTypes[priceType] {
		return nil, false, false, BadRequest("Unknown price type " + priceType)
	}

	source := strings.ToUpper(strings.TrimSpace(input.Source))
	if source == "" {
		return nil, false, false, BadRequest("Say where the price came from")
	}
	if !priceSources[source] {
		return nil, false, false, BadRequest("Unknown price source " + source)
	}
	if source == models.PriceSourceOverride {
		return nil, false, false, Forbidden(
			"A price set by hand goes through the override path, which needs a second person")
	}

	figure, err := money.NumericFromString(input.Price)
	if err != nil {
		return nil, false, false, BadRequest("price must be a decimal number")
	}
	if figure.IsNegative() {
		return nil, false, false, BadRequest("A price cannot be negative")
	}

	currency := strings.ToUpper(strings.TrimSpace(input.Currency))
	if currency == "" {
		currency = security.Currency
	}
	if currency != security.Currency {
		return nil, false, false, BadRequest(fmt.Sprintf(
			"%s is denominated in %s, and the price is in %s",
			security.Code, security.Currency, currency))
	}

	row := models.Price{
		ID: uuid.NewString(), SecurityID: security.ID,
		PriceDate: priceDate, PriceType: priceType,
		Price: figure, Currency: currency,
		Source: source, SourceReference: strings.TrimSpace(input.SourceReference),
		Status: models.PriceActive, IngestedAt: time.Now(),
	}
	if actor != nil {
		row.IngestedByUserID = &actor.ID
	}

	err = DB.Transaction(func(tx *gorm.DB) error {
		existing, found, err := activePriceOn(tx, security.ID, priceDate, priceType)
		if err != nil {
			return err
		}
		if found {
			// The same figure again: a re-run, not a correction.
			if existing.Price.Equal(figure) {
				price, unchanged = existing, true
				return nil
			}
			if err := tx.Model(&models.Price{}).Where("id = ?", existing.ID).
				Updates(map[string]any{
					"status":                 models.PriceSuperseded,
					"superseded_by_price_id": row.ID,
				}).Error; err != nil {
				return err
			}
			superseded = true
		}
		if err := tx.Create(&row).Error; err != nil {
			return err
		}
		price = &row
		return nil
	})
	if err != nil {
		return nil, false, false, err
	}
	// A corrected price moves every valuation struck on it, so the correction
	// is audited on its own rather than only counted in the load.
	if superseded {
		RecordAuditChange(actor, AuditModuleMarketData, "Superseded a price",
			security.Code+" on "+priceDate, "price",
			nil, figure.StringFixed(money.PresentScale))
	}
	return price, superseded, unchanged, nil
}

/* ---- Reading ----------------------------------------------------------- */

// PriceView is one price with how old it is and whether that is acceptable.
type PriceView struct {
	models.Price
	SecurityCode   string `json:"security_code,omitempty"`
	AssetClassCode string `json:"asset_class_code,omitempty"`
	// Business days between the price date and the date asked about.
	AgeBusinessDays int    `json:"age_business_days"`
	Stale           bool   `json:"stale"`
	Severity        string `json:"severity,omitempty"`
	// True when the figure is standing in for a date it was not struck on.
	CarriedForward bool `json:"carried_forward"`
}

// PriceAsAt is the figure a valuation should use for one security on one
// date: the price for that date, or the most recent one before it where the
// rule allows a figure to carry forward.
//
// Carrying forward is the honest default for a market that did not trade
// rather than a gap in the data, but it is bounded: past the staleness window
// the price is returned with Stale set, and a hard rule means a valuation
// cannot be signed off on it. A class whose rule forbids carrying forward
// gets nothing rather than a figure from another day.
func PriceAsAt(securityID, asOf, priceType string) (*PriceView, error) {
	security, err := loadSecurity(securityID)
	if err != nil {
		return nil, err
	}
	if priceType == "" {
		priceType = models.PriceTypeClose
	}
	asOf = normaliseDate(asOf)

	rule, err := stalenessRuleFor(security.AssetClassCode)
	if err != nil {
		return nil, err
	}

	var price models.Price
	err = DB.Where(`security_id = ? AND price_type = ? AND status = ? AND price_date <= ?`,
		security.ID, strings.ToUpper(priceType), models.PriceActive, asOf).
		Order("price_date DESC").First(&price).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound(fmt.Sprintf(
				"No %s price is on file for %s on or before %s",
				strings.ToLower(priceType), security.Code, asOf))
		}
		return nil, err
	}

	priceDate := normaliseDate(price.PriceDate)
	view := &PriceView{
		Price: price, SecurityCode: security.Code,
		AssetClassCode: security.AssetClassCode,
		CarriedForward: priceDate != asOf,
		Severity:       rule.Severity,
	}
	if view.CarriedForward && !rule.CarryForwardAllowed {
		return nil, Conflict(fmt.Sprintf(
			"%s has no price on %s, and its class is not valued on a carried-forward figure",
			security.Code, asOf))
	}

	view.AgeBusinessDays, err = priceAgeInBusinessDays(priceDate, asOf)
	if err != nil {
		return nil, err
	}
	view.Stale = view.AgeBusinessDays > rule.MaxAgeBusinessDays
	return view, nil
}

// PriceExceptionReport is what a valuation run would be unable to price.
type PriceExceptionReport struct {
	AsOf       string           `json:"as_of"`
	RanAt      time.Time        `json:"ran_at"`
	Holdings   int              `json:"holdings"`
	Priced     int              `json:"priced"`
	Stale      int              `json:"stale"`
	Missing    int              `json:"missing"`
	HardBlocks int              `json:"hard_blocks"`
	Exceptions []PriceException `json:"exceptions"`
}

// PriceException is one holding that cannot be priced acceptably.
type PriceException struct {
	PortfolioID    string `json:"portfolio_id"`
	SecurityID     string `json:"security_id"`
	SecurityCode   string `json:"security_code"`
	AssetClassCode string `json:"asset_class_code"`
	Kind           string `json:"kind"` // STALE or MISSING
	Severity       string `json:"severity"`
	AgeDays        int    `json:"age_business_days,omitempty"`
	LastPriceDate  string `json:"last_price_date,omitempty"`
	Detail         string `json:"detail"`
}

// PriceExceptions is the morning report: every holding the book cannot value
// on an acceptable price.
//
// Read off actual positions rather than the whole master, because an
// instrument nobody holds having no price is not an exception — it is simply
// not held. This is what the day close gates on in Phase 4.
func PriceExceptions(asOf string) (*PriceExceptionReport, error) {
	asOf = normaliseDate(strings.TrimSpace(asOf))
	if asOf == "" {
		asOf = time.Now().Format(dateLayout)
	}

	portfolios, err := portfoliosWithLedgerActivity(asOf)
	if err != nil {
		return nil, err
	}

	report := &PriceExceptionReport{AsOf: asOf, RanAt: time.Now()}
	seen := map[string]bool{}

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

			// One exception per security, however many portfolios hold it:
			// the fix is to the price, not to each holding.
			key := position.SecurityID
			if seen[key] {
				continue
			}
			seen[key] = true

			view, err := PriceAsAt(position.SecurityID, asOf, models.PriceTypeClose)
			if err != nil {
				rule, ruleErr := stalenessRuleFor(position.AssetClassCode)
				severity := models.StalenessHard
				if ruleErr == nil {
					severity = rule.Severity
				}
				report.Missing++
				if severity == models.StalenessHard {
					report.HardBlocks++
				}
				report.Exceptions = append(report.Exceptions, PriceException{
					PortfolioID: portfolioID, SecurityID: position.SecurityID,
					SecurityCode: position.SecurityCode, AssetClassCode: position.AssetClassCode,
					Kind: "MISSING", Severity: severity, Detail: err.Error(),
				})
				continue
			}
			if !view.Stale {
				report.Priced++
				continue
			}
			report.Stale++
			if view.Severity == models.StalenessHard {
				report.HardBlocks++
			}
			report.Exceptions = append(report.Exceptions, PriceException{
				PortfolioID: portfolioID, SecurityID: position.SecurityID,
				SecurityCode: view.SecurityCode, AssetClassCode: view.AssetClassCode,
				Kind: "STALE", Severity: view.Severity,
				AgeDays: view.AgeBusinessDays, LastPriceDate: normaliseDate(view.PriceDate),
				Detail: fmt.Sprintf("last priced %s, %d business days ago",
					normaliseDate(view.PriceDate), view.AgeBusinessDays),
			})
		}
	}
	return report, nil
}

// ListPrices is one security's price history, newest first, superseded rows
// included — the chain is the record of what was corrected and when.
func ListPrices(securityID, from, to string) ([]models.Price, error) {
	query := DB.Where("security_id = ?", securityID)
	if from = strings.TrimSpace(from); from != "" {
		query = query.Where("price_date >= ?", normaliseDate(from))
	}
	if to = strings.TrimSpace(to); to != "" {
		query = query.Where("price_date <= ?", normaliseDate(to))
	}
	var prices []models.Price
	err := query.Order("price_date DESC, ingested_at DESC").Limit(500).Find(&prices).Error
	return prices, err
}

/* ---- Overrides --------------------------------------------------------- */

// RequestPriceOverrideInput is somebody asking for a price by hand.
type RequestPriceOverrideInput struct {
	SecurityID         string `json:"security_id"`
	PriceDate          string `json:"price_date"`
	PriceType          string `json:"price_type"`
	ProposedPrice      string `json:"proposed_price"`
	ReasonCode         string `json:"reason_code"`
	Reason             string `json:"reason"`
	EvidenceDocumentID string `json:"evidence_document_id"`
}

// RequestPriceOverride records the request. Nothing is priced yet.
//
// The reason has to run to twenty characters and carry a code from a closed
// list, because this is the record an inspector asks for when a valuation
// turns on a hand-typed figure — and "price looked wrong" answers nothing a
// year later.
func RequestPriceOverride(actor *models.User, input RequestPriceOverrideInput) (*models.PriceOverrideRequest, error) {
	security, err := loadSecurity(strings.TrimSpace(input.SecurityID))
	if err != nil {
		return nil, err
	}
	priceDate, err := requireDate(input.PriceDate, "price_date")
	if err != nil {
		return nil, err
	}
	priceType := strings.ToUpper(strings.TrimSpace(input.PriceType))
	if priceType == "" {
		priceType = models.PriceTypeClose
	}
	if !priceTypes[priceType] {
		return nil, BadRequest("Unknown price type " + priceType)
	}

	proposed, err := money.NumericFromString(input.ProposedPrice)
	if err != nil {
		return nil, BadRequest("proposed_price must be a decimal number")
	}
	if proposed.IsNegative() {
		return nil, BadRequest("A price cannot be negative")
	}

	reasonCode := strings.ToUpper(strings.TrimSpace(input.ReasonCode))
	if !overrideReasons[reasonCode] {
		return nil, BadRequest(
			"Pick why the price is being overridden: no feed, a stale feed, a feed error, " +
				"a corporate action, an illiquid instrument or a valuer's report")
	}
	reason := strings.TrimSpace(input.Reason)
	if len(reason) < 20 {
		return nil, BadRequest(
			"Say why the price is being overridden, in at least 20 characters — this is the " +
				"record behind any valuation struck on it")
	}
	// A valuer's report is the evidence; a request citing one without it on
	// file is citing nothing.
	evidence := trimmedPointer(&input.EvidenceDocumentID)
	if reasonCode == models.OverrideReasonValuer && evidence == nil {
		return nil, BadRequest("An override citing a valuer's report needs the report on file")
	}

	var open models.PriceOverrideRequest
	err = DB.Where(`security_id = ? AND price_date = ? AND price_type = ? AND state = ?`,
		security.ID, priceDate, priceType, models.OverridePending).First(&open).Error
	if err == nil {
		return nil, Conflict("An override for that price is already awaiting a decision")
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}

	request := models.PriceOverrideRequest{
		ID: uuid.NewString(), SecurityID: security.ID,
		PriceDate: priceDate, PriceType: priceType,
		ProposedPrice: proposed, Currency: security.Currency,
		ReasonCode: reasonCode, Reason: reason, EvidenceDocumentID: evidence,
		State:             models.OverridePending,
		RequestedByUserID: actor.ID, RequestedByName: actor.Name,
	}
	if existing, found, err := activePriceOn(DB, security.ID, priceDate, priceType); err == nil && found {
		previous := existing.Price
		request.PreviousPrice = &previous
		request.PreviousPriceID = &existing.ID
	}

	if err := DB.Create(&request).Error; err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleMarketData, "Requested a price override",
		security.Code+" on "+priceDate,
		fmt.Sprintf("%s to %s — %s: %s", previousLabel(request.PreviousPrice),
			proposed.StringFixed(money.PresentScale), reasonCode, reason))
	NotifyRole(NotifyInput{
		Role:  RoleFinanceManager,
		Kind:  "PRICE_OVERRIDE_AWAITING",
		Title: "A price override on " + security.Code + " needs approval",
		Message: fmt.Sprintf("%s asked for %s on %s to be %s %s. %s",
			actor.Name, security.Code, priceDate, security.Currency,
			proposed.StringFixed(money.PresentScale), reason),
		Link:  "/prices",
		Actor: actor,
	})
	return &request, nil
}

// ApprovePriceOverride makes the override the active price.
//
// The approver cannot be the requester. A hand-typed price moves every
// valuation that reads it, so it is held to the same separation as a posting
// — and the approval is written to the audit trail with the old and new
// figures, which is the evidence that the two people were different.
func ApprovePriceOverride(actor *models.User, requestID, note string) (*models.Price, error) {
	request, err := loadOverrideRequest(requestID)
	if err != nil {
		return nil, err
	}
	if request.State != models.OverridePending {
		return nil, Conflict("That override has already been decided")
	}
	if request.RequestedByUserID == actor.ID {
		return nil, Forbidden("Whoever asked for a price override cannot also approve it")
	}

	security, err := loadSecurity(request.SecurityID)
	if err != nil {
		return nil, err
	}

	price := models.Price{
		ID: uuid.NewString(), SecurityID: request.SecurityID,
		PriceDate: normaliseDate(request.PriceDate), PriceType: request.PriceType,
		Price: request.ProposedPrice, Currency: request.Currency,
		Source:            models.PriceSourceOverride,
		SourceReference:   "Override " + request.ID,
		Status:            models.PriceActive,
		OverrideRequestID: &request.ID,
		IngestedByUserID:  &actor.ID,
		IngestedAt:        time.Now(),
	}

	now := time.Now()
	err = DB.Transaction(func(tx *gorm.DB) error {
		existing, found, err := activePriceOn(tx, request.SecurityID,
			normaliseDate(request.PriceDate), request.PriceType)
		if err != nil {
			return err
		}
		if found {
			if err := tx.Model(&models.Price{}).Where("id = ?", existing.ID).
				Updates(map[string]any{
					"status":                 models.PriceSuperseded,
					"superseded_by_price_id": price.ID,
				}).Error; err != nil {
				return err
			}
		}
		if err := tx.Create(&price).Error; err != nil {
			return err
		}
		return tx.Model(&models.PriceOverrideRequest{}).Where("id = ?", request.ID).
			Updates(map[string]any{
				"state":              models.OverrideApproved,
				"resulting_price_id": price.ID,
				"decided_by_user_id": actor.ID,
				"decided_by_name":    actor.Name,
				"decided_at":         now,
				"decision_note":      strings.TrimSpace(note),
				"updated_at":         now,
			}).Error
	})
	if err != nil {
		return nil, err
	}

	// The audit event the spec names. Not a ledger transaction — an override
	// has no second side to balance against — so this is where the approval
	// is recorded, with the figures either side of it.
	RecordAuditChange(actor, AuditModuleMarketData, "PRICE_OVERRIDE_APPROVAL",
		security.Code+" on "+normaliseDate(request.PriceDate), "price",
		previousValue(request.PreviousPrice),
		request.ProposedPrice.StringFixed(money.PresentScale))
	RecordAudit(actor, AuditModuleMarketData, "Approved a price override",
		security.Code+" on "+normaliseDate(request.PriceDate),
		fmt.Sprintf("Requested by %s: %s. %s", request.RequestedByName,
			request.Reason, strings.TrimSpace(note)))
	return &price, nil
}

// RejectPriceOverride turns the request down, with a reason.
func RejectPriceOverride(actor *models.User, requestID, note string) (*models.PriceOverrideRequest, error) {
	request, err := loadOverrideRequest(requestID)
	if err != nil {
		return nil, err
	}
	if request.State != models.OverridePending {
		return nil, Conflict("That override has already been decided")
	}
	if request.RequestedByUserID == actor.ID {
		return nil, Forbidden("An override is not turned down by whoever asked for it")
	}
	note = strings.TrimSpace(note)
	if len(note) < 10 {
		return nil, BadRequest("Say why the override is being refused, in at least 10 characters")
	}

	now := time.Now()
	err = DB.Model(&models.PriceOverrideRequest{}).Where("id = ?", request.ID).
		Updates(map[string]any{
			"state": models.OverrideRejected, "decided_by_user_id": actor.ID,
			"decided_by_name": actor.Name, "decided_at": now,
			"decision_note": note, "updated_at": now,
		}).Error
	if err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleMarketData, "Rejected a price override",
		request.SecurityID, note)
	NotifyUser(request.RequestedByUserID, NotifyInput{
		Kind: "PRICE_OVERRIDE_REJECTED", Title: "Your price override was refused",
		Message: note, Link: "/prices", Actor: actor,
	})
	return loadOverrideRequest(requestID)
}

// ListPriceOverrides returns the requests, those awaiting a decision first.
func ListPriceOverrides(state string) ([]models.PriceOverrideRequest, error) {
	query := DB.Order(`CASE state WHEN 'PENDING' THEN 0 ELSE 1 END, created_at DESC`)
	if state = strings.ToUpper(strings.TrimSpace(state)); state != "" && state != "ALL" {
		query = query.Where("state = ?", state)
	}
	var requests []models.PriceOverrideRequest
	err := query.Limit(200).Find(&requests).Error
	return requests, err
}

/* ---- Staleness rules --------------------------------------------------- */

// defaultStalenessRules are the windows as the firm runs today. Editable in
// the database; these only seed a fresh install.
var defaultStalenessRules = []models.PriceStalenessRule{
	{AssetClassCode: "SUKUK", MaxAgeBusinessDays: 5, Severity: models.StalenessHard,
		CarryForwardAllowed: true,
		Notes:               "Thinly traded, so a few days without a trade is normal; a week is not."},
	{AssetClassCode: "CASH", MaxAgeBusinessDays: 0, Severity: models.StalenessSoft,
		CarryForwardAllowed: false,
		Notes:               "Valued at face; no market price to carry forward."},
	{AssetClassCode: "WAKALA_FD", MaxAgeBusinessDays: 0, Severity: models.StalenessSoft,
		CarryForwardAllowed: false,
		Notes:               "Valued on its own profit schedule rather than on a price."},
	{AssetClassCode: "PRIVATE_CREDIT", MaxAgeBusinessDays: 0, Severity: models.StalenessSoft,
		CarryForwardAllowed: false,
		Notes:               "Valued on the facility's repayment schedule."},
	// Retired to new allocations but still held, and priced on a published
	// NAV rather than a trade, so a few days between figures is normal.
	{AssetClassCode: "UNIT_TRUST", MaxAgeBusinessDays: 5, Severity: models.StalenessSoft,
		CarryForwardAllowed: true,
		Notes:               "Valued on the manager's published NAV."},
	{AssetClassCode: "PROPERTY", MaxAgeBusinessDays: 365, Severity: models.StalenessSoft,
		CarryForwardAllowed: true,
		Notes:               "Valued on an independent valuation report, which is annual."},
}

// EnsureStalenessRulesSeeded puts the windows on file, once. A rule the firm
// has since changed is left alone.
func EnsureStalenessRulesSeeded() {
	for _, rule := range defaultStalenessRules {
		row := rule
		row.UpdatedAt = time.Now()
		if err := DB.Where("asset_class_code = ?", row.AssetClassCode).
			FirstOrCreate(&row).Error; err != nil {
			slog.Error("Could not seed a price staleness rule",
				"asset_class", row.AssetClassCode, "error", err)
		}
	}
}

// SetStalenessRule changes a window.
//
// Audited with its old and new values: widening a window is how a stale book
// stops looking stale, and that has to be a visible decision rather than a
// quiet one.
func SetStalenessRule(actor *models.User, input models.PriceStalenessRule) (*models.PriceStalenessRule, error) {
	code := strings.ToUpper(strings.TrimSpace(input.AssetClassCode))
	if _, err := assetClassByCode(code); err != nil {
		return nil, err
	}
	if input.MaxAgeBusinessDays < 0 || input.MaxAgeBusinessDays > 400 {
		return nil, BadRequest("A staleness window runs from 0 to 400 business days")
	}
	severity := strings.ToUpper(strings.TrimSpace(input.Severity))
	if severity != models.StalenessHard && severity != models.StalenessSoft {
		return nil, BadRequest("Severity is HARD or SOFT")
	}

	before, _ := stalenessRuleFor(code)
	rule := models.PriceStalenessRule{
		AssetClassCode: code, MaxAgeBusinessDays: input.MaxAgeBusinessDays,
		Severity: severity, CarryForwardAllowed: input.CarryForwardAllowed,
		Notes: strings.TrimSpace(input.Notes), UpdatedAt: time.Now(),
	}
	if err := DB.Save(&rule).Error; err != nil {
		return nil, err
	}

	RecordAuditChange(actor, AuditModuleMarketData, "Changed a price staleness window",
		code, "max_age_business_days",
		map[string]any{"days": before.MaxAgeBusinessDays, "severity": before.Severity},
		map[string]any{"days": rule.MaxAgeBusinessDays, "severity": rule.Severity})
	return &rule, nil
}

// ListStalenessRules returns the windows.
func ListStalenessRules() ([]models.PriceStalenessRule, error) {
	var rules []models.PriceStalenessRule
	err := DB.Order("asset_class_code").Find(&rules).Error
	return rules, err
}

/* ---- internals -------------------------------------------------------- */

// stalenessRuleFor falls back to a hard three-day window for a class with no
// rule on file. Conservative on purpose: an unconfigured class reporting its
// prices as never stale would hide exactly what this is for.
func stalenessRuleFor(assetClassCode string) (models.PriceStalenessRule, error) {
	var rule models.PriceStalenessRule
	err := DB.Where("asset_class_code = ?", strings.ToUpper(strings.TrimSpace(assetClassCode))).
		First(&rule).Error
	if err == nil {
		return rule, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return rule, err
	}
	return models.PriceStalenessRule{
		AssetClassCode: assetClassCode, MaxAgeBusinessDays: 3,
		Severity: models.StalenessHard, CarryForwardAllowed: true,
		Notes: "No rule on file; the conservative default applies.",
	}, nil
}

func activePriceOn(tx *gorm.DB, securityID, priceDate, priceType string) (*models.Price, bool, error) {
	var price models.Price
	err := tx.Where(`security_id = ? AND price_date = ? AND price_type = ? AND status = ?`,
		securityID, priceDate, priceType, models.PriceActive).First(&price).Error
	if err == nil {
		return &price, true, nil
	}
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, false, nil
	}
	return nil, false, err
}

func resolveSecurityForPrice(securityID, securityCode string) (*models.Security, error) {
	if id := strings.TrimSpace(securityID); id != "" {
		return loadSecurity(id)
	}
	code := strings.ToUpper(strings.TrimSpace(securityCode))
	if code == "" {
		return nil, BadRequest("Name the security the price is for")
	}
	var security models.Security
	if err := DB.Where("upper(code) = ?", code).First(&security).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("No security on the master is coded " + code)
		}
		return nil, err
	}
	return &security, nil
}

// priceAgeInBusinessDays counts working days, so a Friday price is one day
// old on Monday rather than three.
func priceAgeInBusinessDays(priceDate, asOf string) (int, error) {
	from, err := time.Parse(dateLayout, priceDate)
	if err != nil {
		return 0, nil
	}
	to, err := time.Parse(dateLayout, asOf)
	if err != nil {
		return 0, nil
	}
	calendar, err := LoadCalendar(CalendarKenya)
	if err != nil {
		// A missing calendar must not make every price unreadable; fall back
		// to calendar days, which overstates the age and so errs towards
		// reporting an exception rather than hiding one.
		return int(to.Sub(from).Hours() / 24), nil
	}
	return calendar.BusinessDaysBetween(from, to), nil
}

func loadOverrideRequest(requestID string) (*models.PriceOverrideRequest, error) {
	var request models.PriceOverrideRequest
	if err := DB.Where("id = ?", requestID).First(&request).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("Override request not found")
		}
		return nil, err
	}
	return &request, nil
}

func priceSecurityCode(securityID, fallback string) string {
	if security, err := loadSecurity(securityID); err == nil {
		return security.Code
	}
	return fallback
}

func previousLabel(previous *money.Numeric) string {
	if previous == nil {
		return "no price"
	}
	return previous.StringFixed(money.PresentScale)
}

func previousValue(previous *money.Numeric) any {
	if previous == nil {
		return nil
	}
	return previous.StringFixed(money.PresentScale)
}
