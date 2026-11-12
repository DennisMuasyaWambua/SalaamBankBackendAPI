package services

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Funds. A fund is the vehicle that holds securities — the Takaful Umbrella
// Fund of the holdings report; a portfolio remains a client's mandate, which
// may be invested through a fund or hold securities directly. Holdings roll
// up by region and asset class exactly as the report prints them, and what a
// deposit or sukuk earns is a PROFIT RATE with ACCRUED PROFIT.

var (
	fundTypes = []string{models.FundPension, models.FundUmbrella, models.FundSegregated,
		models.FundDiscretionary}
	fundRegions     = []string{models.RegionDomestic, models.RegionGlobal}
	instrumentTypes = []string{
		models.InstrumentCash, models.InstrumentFixedDeposit, models.InstrumentUnit																																																															Trust,
		models.InstrumentSukuk, models.InstrumentEquity, models.InstrumentProperty,
	}
	// Instruments that earn a profit rate. A unit trust, equity or property
	// holding earns a return, not a rate, so it carries neither.
	profitBearing = map[string]bool{
		models.InstrumentFixedDeposit: true,
		models.InstrumentSukuk:        true,
		models.InstrumentCash:         true,
	}
	profitRateRequired = map[string]bool{
		models.InstrumentFixedDeposit: true,
		models.InstrumentSukuk:        true,
	}
)

/* ---- The fund itself ---- */

type FundInput struct {
	Code             string `json:"code"`
	Name             string `json:"name"`
	FundType         string `json:"fund_type"`
	BaseCurrency     string `json:"base_currency"`
	InceptionDate    string `json:"inception_date"`
	CustodianID      string `json:"custodian_id"`
	Custodian        string `json:"custodian"`
	ManagerID        *int64 `json:"manager_id"`
	IPSDocumentID    string `json:"ips_document_id"`
	ShariahCompliant *bool  `json:"shariah_compliant"`
	Benchmark        string `json:"benchmark"`
	Status           string `json:"status"`
}

// CreateFund opens a fund. Its asset classes default to the firm universe (or
// the IPS bands where one is chosen) so it can take holdings straight away.
func CreateFund(actor *models.User, input FundInput) (*models.Fund, error) {
	code := strings.ToUpper(strings.TrimSpace(input.Code))
	if code == "" {
		return nil, BadRequest("A fund needs a code, such as TAUF")
	}
	if strings.TrimSpace(input.Name) == "" {
		return nil, BadRequest("A fund needs a name")
	}

	fundType := models.FundUmbrella
	if input.FundType != "" {
		match, ok := matchChoice(input.FundType, fundTypes)
		if !ok {
			return nil, BadRequest("Fund type must be PENSION, UMBRELLA, SEGREGATED or DISCRETIONARY")
		}
		fundType = match
	}
	currency := strings.ToUpper(strings.TrimSpace(input.BaseCurrency))
	if currency == "" {
		currency = baseCurrency
	}
	inception, err := optionalDate(input.InceptionDate)
	if err != nil {
		return nil, err
	}
	custodian, err := resolveCustodian(input.CustodianID, input.Custodian)
	if err != nil {
		return nil, err
	}

	fund := models.Fund{
		ID:               uuid.NewString(),
		Code:             code,
		Name:             strings.TrimSpace(input.Name),
		FundType:         fundType,
		BaseCurrency:     currency,
		Status:           models.FundDraft,
		InceptionDate:    inception,
		ManagerID:        input.ManagerID,
		ShariahCompliant: true,
		Benchmark:        strings.TrimSpace(input.Benchmark),
		CreatedBy:        actor.ID,
	}
	if input.ShariahCompliant != nil {
		fund.ShariahCompliant = *input.ShariahCompliant
	}
	if custodian != nil {
		fund.CustodianID, fund.Custodian = &custodian.ID, custodian.Name
	}
	if id := strings.TrimSpace(input.IPSDocumentID); id != "" {
		ips, err := GetIPS(id)
		if err != nil {
			return nil, err
		}
		fund.IPSDocumentID = &ips.ID
	}
	if status, ok := matchChoice(input.Status, []string{models.FundDraft, models.FundActive}); ok {
		fund.Status = status
	}
	if fund.ManagerID == nil {
		fund.ManagerID = &actor.ID
	}

	classes, err := defaultFundClasses(fund.ID, fund.IPSDocumentID)
	if err != nil {
		return nil, err
	}

	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Omit("Participants", "AssetClasses").Create(&fund).Error; err != nil {
			return err
		}
		if len(classes) > 0 {
			return tx.Create(&classes).Error
		}
		return nil
	})
	if err != nil {
		if isUniqueViolation(err) {
			return nil, Conflict("A fund with code " + code + " already exists")
		}
		return nil, err
	}

	RecordAudit(actor, AuditModulePortfolios, "Created fund", fund.Code,
		fmt.Sprintf("%s (%s, %s)", fund.Name, fund.FundType, fund.BaseCurrency))
	return &fund, nil
}

// defaultFundClasses seeds a fund's permitted classes from its IPS version,
// or from the firm universe when it has none.
func defaultFundClasses(fundID string, ipsID *string) ([]models.FundAssetClass, error) {
	rows := []models.FundAssetClass{}
	if ipsID != nil {
		ips, err := GetIPS(*ipsID)
		if err != nil {
			return nil, err
		}
		for _, rule := range ips.Rules {
			rows = append(rows, models.FundAssetClass{
				ID: uuid.NewString(), FundID: fundID, AssetClassID: rule.AssetClassID,
				MinPct: rule.MinPct, MaxPct: rule.MaxPct, TargetPct: rule.TargetPct, Source: "IPS",
			})
		}
		return rows, nil
	}
	classes, err := ListAssetClasses(false)
	if err != nil {
		return nil, err
	}
	for _, class := range classes {
		rows = append(rows, models.FundAssetClass{
			ID: uuid.NewString(), FundID: fundID, AssetClassID: class.ID,
			MinPct: class.MinPct, MaxPct: class.MaxPct, TargetPct: class.TargetPct, Source: "FUND",
		})
	}
	return rows, nil
}

// UpdateFund amends a fund. The code is fixed once it is active, because
// holdings and statements name it.
func UpdateFund(actor *models.User, fundID string, input FundInput) (*models.Fund, error) {
	fund, err := getFund(fundID)
	if err != nil {
		return nil, err
	}
	if code := strings.ToUpper(strings.TrimSpace(input.Code)); code != "" && code != fund.Code {
		if fund.Status != models.FundDraft {
			return nil, BadRequest("A fund's code cannot change once it is active")
		}
		fund.Code = code
	}
	setText(&fund.Name, input.Name)
	setText(&fund.Benchmark, input.Benchmark)
	if input.ManagerID != nil {
		fund.ManagerID = input.ManagerID
	}
	if input.ShariahCompliant != nil {
		fund.ShariahCompliant = *input.ShariahCompliant
	}
	if err := setDate(&fund.InceptionDate, input.InceptionDate, "Inception date"); err != nil {
		return nil, err
	}
	if input.CustodianID != "" || input.Custodian != "" {
		custodian, err := resolveCustodian(input.CustodianID, input.Custodian)
		if err != nil {
			return nil, err
		}
		if custodian != nil {
			fund.CustodianID, fund.Custodian = &custodian.ID, custodian.Name
		}
	}
	if id := strings.TrimSpace(input.IPSDocumentID); id != "" {
		ips, err := GetIPS(id)
		if err != nil {
			return nil, err
		}
		fund.IPSDocumentID = &ips.ID
	}
	if status, ok := matchChoice(input.Status, []string{models.FundDraft, models.FundActive, models.FundClosed}); ok {
		if status == models.FundClosed {
			if err := ensureFundEmpty(fund.ID); err != nil {
				return nil, err
			}
			now := time.Now()
			fund.ClosedAt = &now
		}
		fund.Status = status
	}

	if err := DB.Omit("Participants", "AssetClasses").Save(fund).Error; err != nil {
		return nil, err
	}
	RecordAudit(actor, AuditModulePortfolios, "Updated fund", fund.Code, fund.Name)
	return fund, nil
}

// ensureFundEmpty refuses to close a fund that still has participants or
// portfolios pointing at it.
func ensureFundEmpty(fundID string) error {
	var participants int64
	if err := DB.Model(&models.FundClient{}).
		Where("fund_id = ? AND exited_on IS NULL", fundID).Count(&participants).Error; err != nil {
		return err
	}
	if participants > 0 {
		return Conflict(fmt.Sprintf("%d client(s) still participate in this fund", participants))
	}
	var portfolios int64
	if err := DB.Model(&models.Portfolio{}).
		Where("fund_id = ? AND status <> ?", fundID, PortfolioClosed).Count(&portfolios).Error; err != nil {
		return err
	}
	if portfolios > 0 {
		return Conflict(fmt.Sprintf("%d portfolio(s) are still invested through this fund", portfolios))
	}
	return nil
}

func getFund(fundID string) (*models.Fund, error) {
	var fund models.Fund
	if err := DB.Where("id = ? OR upper(code) = ?", fundID, strings.ToUpper(fundID)).First(&fund).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("Fund not found")
		}
		return nil, err
	}
	return &fund, nil
}

// FundView is a fund with its participants, classes and latest figures.
type FundView struct {
	models.Fund
	ParticipantCount int                   `json:"participant_count"`
	ClassMix         []FundClassMixRow     `json:"class_mix"`
	LastValuation    *models.FundValuation `json:"last_valuation,omitempty"`
	// AUMUsd is AUM converted from the fund's own base currency to US
	// dollars at today's published rate — a fund priced in KES or GBP still
	// rolls up into one comparable total, the same conversion every other
	// AUM figure in the app goes through. See aum.go.
	AUMUsd float64 `json:"aum_usd"`
}

// FundClassMixRow is what the fund actually holds in a class against the band
// it is permitted.
type FundClassMixRow struct {
	AssetClassID   string  `json:"asset_class_id"`
	AssetClassCode string  `json:"asset_class_code"`
	AssetClassName string  `json:"asset_class_name"`
	MarketValue    float64 `json:"market_value"`
	Pct            float64 `json:"pct"`
	MinPct         float64 `json:"min_allocation_pct"`
	MaxPct         float64 `json:"max_allocation_pct"`
	TargetPct      float64 `json:"strategic_target_pct"`
	WithinBand     bool    `json:"within_band"`
}

// GetFund returns one fund with everything the detail screen shows.
func GetFund(fundID string) (*FundView, error) {
	fund, err := getFund(fundID)
	if err != nil {
		return nil, err
	}
	if fund.InceptionDate != nil {
		trimmed := normaliseDate(*fund.InceptionDate)
		fund.InceptionDate = &trimmed
	}
	if fund.LastValuationOn != nil {
		trimmed := normaliseDate(*fund.LastValuationOn)
		fund.LastValuationOn = &trimmed
	}

	if err := DB.Where("fund_id = ?", fund.ID).Order("joined_on").
		Find(&fund.Participants).Error; err != nil {
		return nil, err
	}
	for i := range fund.Participants {
		if profile, err := getClientProfile(fund.Participants[i].ClientID); err == nil {
			full, err := loadClient(DB, profile.ClientID)
			if err == nil {
				fund.Participants[i].ClientName = clientDisplayName(*full)
			}
		}
		if fund.Participants[i].ExitedOn != nil {
			trimmed := normaliseDate(*fund.Participants[i].ExitedOn)
			fund.Participants[i].ExitedOn = &trimmed
		}
		fund.Participants[i].JoinedOn = normaliseDate(fund.Participants[i].JoinedOn)
	}
	if err := DB.Preload("AssetClass").Where("fund_id = ?", fund.ID).
		Find(&fund.AssetClasses).Error; err != nil {
		return nil, err
	}

	view := FundView{Fund: *fund, ClassMix: []FundClassMixRow{}}
	for _, participant := range fund.Participants {
		if participant.ExitedOn == nil {
			view.ParticipantCount++
		}
	}
	rates, err := kesRates()
	if err != nil {
		return nil, err
	}
	view.AUMUsd = toUSD(fund.AUM, fund.BaseCurrency, rates)

	valuation, err := latestFinalValuation(fund.ID)
	if err != nil {
		return nil, err
	}
	if valuation != nil {
		view.LastValuation = valuation
	}
	// A fund that has never been valued still has a mix: every class it may
	// hold, at nothing. An empty valuation id sums no holdings.
	valuationID := ""
	if valuation != nil {
		valuationID = valuation.ID
	}
	mix, err := classMix(fund, valuationID)
	if err != nil {
		return nil, err
	}
	view.ClassMix = mix
	return &view, nil
}

// ListFunds returns the register.
func ListFunds(status, fundType string) ([]FundView, error) {
	var funds []models.Fund
	query := DB.Order("code")
	if status != "" {
		query = query.Where("status = ?", strings.ToUpper(status))
	}
	if fundType != "" {
		query = query.Where("fund_type = ?", strings.ToUpper(fundType))
	}
	if err := query.Find(&funds).Error; err != nil {
		return nil, err
	}

	type countRow struct {
		FundID string `gorm:"column:fund_id"`
		Count  int    `gorm:"column:count"`
	}
	var counts []countRow
	if err := DB.Model(&models.FundClient{}).
		Select("fund_id, COUNT(*) AS count").Where("exited_on IS NULL").
		Group("fund_id").Scan(&counts).Error; err != nil {
		return nil, err
	}
	byFund := map[string]int{}
	for _, row := range counts {
		byFund[row.FundID] = row.Count
	}

	rates, err := kesRates()
	if err != nil {
		return nil, err
	}

	views := make([]FundView, 0, len(funds))
	for _, fund := range funds {
		if fund.LastValuationOn != nil {
			trimmed := normaliseDate(*fund.LastValuationOn)
			fund.LastValuationOn = &trimmed
		}
		// The register counts participants rather than listing them, but the
		// field is still a list: null would make a caller guess.
		fund.Participants = []models.FundClient{}
		view := FundView{
			Fund:             fund,
			ParticipantCount: byFund[fund.ID],
			ClassMix:         []FundClassMixRow{},
			AUMUsd:           toUSD(fund.AUM, fund.BaseCurrency, rates),
		}

		valuation, err := latestFinalValuation(fund.ID)
		if err != nil {
			return nil, err
		}
		valuationID := ""
		if valuation != nil {
			valuationID = valuation.ID
			view.LastValuation = valuation
		}
		current := fund
		mix, err := classMix(&current, valuationID)
		if err != nil {
			return nil, err
		}
		view.ClassMix = mix

		views = append(views, view)
	}
	return views, nil
}

/* ---- Participants ---- */

type AdmitClientInput struct {
	ClientID    string  `json:"client_id"`
	PortfolioID string  `json:"portfolio_id"`
	Units       float64 `json:"units"`
	JoinedOn    string  `json:"joined_on"`
	Notes       string  `json:"notes"`
}

// AdmitClientToFund admits a client as a participant. The eligibility gate
// applies here as it does to a portfolio: joining a fund is placing money.
func AdmitClientToFund(actor *models.User, fundID string, input AdmitClientInput) (*models.FundClient, error) {
	fund, err := getFund(fundID)
	if err != nil {
		return nil, err
	}
	if fund.Status == models.FundClosed {
		return nil, BadRequest("This fund is closed")
	}

	profile, err := loadClient(DB, input.ClientID)
	if err != nil {
		return nil, err
	}
	eligibility, err := evaluateEligibility(profile, 0)
	if err != nil {
		return nil, err
	}
	if !eligibility.Eligible {
		return nil, &Error{Status: 400, Message: eligibility.Reason}
	}

	// A segregated fund belongs to one client.
	if fund.FundType == models.FundSegregated {
		var existing int64
		if err := DB.Model(&models.FundClient{}).
			Where("fund_id = ? AND exited_on IS NULL", fund.ID).Count(&existing).Error; err != nil {
			return nil, err
		}
		if existing > 0 {
			return nil, BadRequest("A segregated fund can only have one participating client")
		}
	}

	joined, err := optionalDate(input.JoinedOn)
	if err != nil {
		return nil, err
	}
	if joined == nil {
		today := time.Now().Format(dateLayout)
		joined = &today
	}
	if input.Units < 0 {
		return nil, BadRequest("Units cannot be negative")
	}

	participation := models.FundClient{
		ID:         uuid.NewString(),
		FundID:     fund.ID,
		ClientID:   profile.ClientID,
		Units:      input.Units,
		JoinedOn:   *joined,
		AssignedBy: actor.ID,
		Notes:      strings.TrimSpace(input.Notes),
	}
	if id := strings.TrimSpace(input.PortfolioID); id != "" {
		portfolio, err := GetPortfolio(id)
		if err != nil {
			return nil, err
		}
		if portfolio.ClientID != profile.ClientID {
			return nil, BadRequest("That portfolio belongs to another client")
		}
		participation.PortfolioID = &portfolio.ID
	}

	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&participation).Error; err != nil {
			return err
		}
		if participation.PortfolioID != nil {
			if err := tx.Model(&models.Portfolio{}).Where("id = ?", *participation.PortfolioID).
				Updates(map[string]any{"fund_id": fund.ID, "units": participation.Units}).Error; err != nil {
				return err
			}
		}
		return recomputeParticipation(tx, fund.ID)
	})
	if err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModulePortfolios, "Admitted client to fund", fund.Code,
		fmt.Sprintf("%s — %.6f units", clientDisplayName(*profile), participation.Units))
	return &participation, nil
}

// ExitFundParticipation records a client leaving.
func ExitFundParticipation(actor *models.User, fundID, participationID, exitedOn string) error {
	var participation models.FundClient
	err := DB.Where("id = ? AND fund_id = ?", participationID, fundID).First(&participation).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return NotFound("Participation not found on this fund")
		}
		return err
	}
	if participation.ExitedOn != nil {
		return Conflict("This participation has already ended")
	}
	exit, err := optionalDate(exitedOn)
	if err != nil {
		return err
	}
	if exit == nil {
		today := time.Now().Format(dateLayout)
		exit = &today
	}

	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&models.FundClient{}).Where("id = ?", participation.ID).
			Updates(map[string]any{"exited_on": *exit, "participation_pct": 0}).Error; err != nil {
			return err
		}
		if participation.PortfolioID != nil {
			if err := tx.Model(&models.Portfolio{}).Where("id = ?", *participation.PortfolioID).
				Updates(map[string]any{"fund_id": nil, "units": 0}).Error; err != nil {
				return err
			}
		}
		return recomputeParticipation(tx, fundID)
	})
	if err != nil {
		return err
	}
	RecordAudit(actor, AuditModulePortfolios, "Recorded fund exit", fundID, participation.ClientID)
	return nil
}

// recomputeParticipation shares the fund out by units.
func recomputeParticipation(tx *gorm.DB, fundID string) error {
	var participants []models.FundClient
	if err := tx.Where("fund_id = ? AND exited_on IS NULL", fundID).Find(&participants).Error; err != nil {
		return err
	}
	total := 0.0
	for _, participant := range participants {
		total += participant.Units
	}
	for _, participant := range participants {
		pct := 0.0
		if total > 0 {
			pct = round4(participant.Units / total * 100)
		}
		if err := tx.Model(&models.FundClient{}).Where("id = ?", participant.ID).
			Update("participation_pct", pct).Error; err != nil {
			return err
		}
	}
	if total > 0 {
		// Units are the source of truth, so the shares always add to 100;
		// this guards a bad import rather than normal traffic.
		var sum float64
		if err := tx.Model(&models.FundClient{}).
			Where("fund_id = ? AND exited_on IS NULL", fundID).
			Select("COALESCE(SUM(participation_pct), 0)").Scan(&sum).Error; err != nil {
			return err
		}
		if sum > 100.01 {
			return BadRequest("Participations add up to more than 100%")
		}
	}
	return nil
}

/* ---- Permitted asset classes ---- */

type FundClassInput struct {
	AssetClassCode string  `json:"asset_class_code"`
	MinPct         float64 `json:"min_allocation_pct"`
	MaxPct         float64 `json:"max_allocation_pct"`
	TargetPct      float64 `json:"strategic_target_pct"`
}

// SetFundAssetClasses replaces the classes a fund may hold.
func SetFundAssetClasses(actor *models.User, fundID string, inputs []FundClassInput) (*FundView, error) {
	fund, err := getFund(fundID)
	if err != nil {
		return nil, err
	}

	rows := make([]models.FundAssetClass, 0, len(inputs))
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
		rows = append(rows, models.FundAssetClass{
			ID: uuid.NewString(), FundID: fund.ID, AssetClassID: class.ID,
			MinPct: input.MinPct, MaxPct: input.MaxPct, TargetPct: input.TargetPct, Source: "FUND",
		})
	}
	if len(rows) > 0 {
		if sumMin > 100 {
			return nil, BadRequest(fmt.Sprintf("The minimums add up to %.2f%% — the fund could never be fully invested", sumMin))
		}
		if sumMax < 100 {
			return nil, BadRequest(fmt.Sprintf("The maximums add up to %.2f%% — the fund could never be fully invested", sumMax))
		}
	}

	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("fund_id = ?", fund.ID).Delete(&models.FundAssetClass{}).Error; err != nil {
			return err
		}
		if len(rows) == 0 {
			return nil
		}
		return tx.Create(&rows).Error
	})
	if err != nil {
		return nil, err
	}
	RecordAudit(actor, AuditModulePortfolios, "Set fund asset classes", fund.Code,
		fmt.Sprintf("%d class(es)", len(rows)))
	return GetFund(fund.ID)
}

/* ---- Valuations and holdings ---- */

// StartedValuation is the draft that was opened, and what came into it from
// the fund's last finalised position.
type StartedValuation struct {
	models.FundValuation
	// Holdings copied in from the last finalised valuation.
	CarriedForward int `json:"carried_forward"`
	// Holdings not copied because they had matured by the new date.
	MaturedLeftOut int `json:"matured_left_out"`
	// True where a draft for the date was already open, so nothing was copied.
	AlreadyOpen bool `json:"already_open"`
}

// StartValuation opens a draft valuation for a date.
//
// carryForward seeds the draft with what the fund already holds, which is what
// makes adding one security to a fund an addition rather than a restatement:
// finalising writes the fund's AUM from the draft's holdings alone, so a draft
// holding nothing but the new line would drop everything else the fund holds.
// It is a choice rather than the default because a full custodian extract is
// imported into an empty draft, and the import appends rather than replaces.
func StartValuation(actor *models.User, fundID, valuationDate string, carryForward bool) (*StartedValuation, error) {
	fund, err := getFund(fundID)
	if err != nil {
		return nil, err
	}
	date, err := optionalDate(valuationDate)
	if err != nil {
		return nil, err
	}
	if date == nil {
		today := time.Now().Format(dateLayout)
		date = &today
	}

	var existing models.FundValuation
	err = DB.Where("fund_id = ? AND valuation_date = ?", fund.ID, *date).First(&existing).Error
	if err == nil {
		if existing.Status == models.ValuationFinal {
			return nil, Conflict("The valuation for " + *date + " is final; a finalised valuation is never edited")
		}
		existing.ValuationDate = normaliseDate(existing.ValuationDate)
		// Nothing is carried into a draft that is already open: its lines are
		// there, and copying again would double them.
		return &StartedValuation{FundValuation: existing, AlreadyOpen: true}, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}

	valuation := models.FundValuation{
		ID:            uuid.NewString(),
		FundID:        fund.ID,
		ValuationDate: *date,
		Status:        models.ValuationDraft,
		PreparedBy:    actor.ID,
		Source:        "MANUAL",
	}
	if err := DB.Omit("Holdings").Create(&valuation).Error; err != nil {
		return nil, err
	}
	valuation.ValuationDate = normaliseDate(valuation.ValuationDate)

	started := &StartedValuation{FundValuation: valuation}
	detail := *date
	if carryForward {
		carried, matured, err := carryForwardHoldings(fund, &started.FundValuation)
		if err != nil {
			return nil, err
		}
		started.CarriedForward, started.MaturedLeftOut = carried, matured
		detail = fmt.Sprintf("%s, carried %d holding(s) forward", *date, carried)
		if matured > 0 {
			detail += fmt.Sprintf(", left %d matured behind", matured)
		}
	}
	RecordAudit(actor, AuditModulePortfolios, "Opened fund valuation", fund.Code, detail)
	return started, nil
}

// carryForwardHoldings copies the fund's last finalised position into a new
// draft. An instrument that had matured by the new date is left behind rather
// than carried: it is no longer held, and a holding past its maturity is one
// the valuation would refuse anyway.
func carryForwardHoldings(fund *models.Fund, valuation *models.FundValuation) (carried, matured int, err error) {
	previous, err := latestFinalValuation(fund.ID)
	if err != nil || previous == nil {
		return 0, 0, err
	}

	var holdings []models.FundHolding
	if err := DB.Where("fund_valuation_id = ?", previous.ID).Find(&holdings).Error; err != nil {
		return 0, 0, err
	}

	copies := make([]models.FundHolding, 0, len(holdings))
	for _, holding := range holdings {
		if holding.MaturityDate != nil && normaliseDate(*holding.MaturityDate) < valuation.ValuationDate {
			matured++
			continue
		}
		holding.ID = uuid.NewString()
		holding.FundValuationID = valuation.ID
		// The preloaded relation and the previous row's timestamps belong to
		// the line it was copied from, not to this one.
		holding.AssetClass = nil
		holding.CreatedAt, holding.UpdatedAt = time.Time{}, time.Time{}
		copies = append(copies, holding)
	}
	if len(copies) == 0 {
		return 0, matured, nil
	}

	if err := DB.Create(&copies).Error; err != nil {
		return 0, 0, err
	}
	if err := recomputeValuation(DB, valuation); err != nil {
		return 0, 0, err
	}
	return len(copies), matured, nil
}

// HoldingInput is one line of the holdings report.
type HoldingInput struct {
	SecurityCode   string  `json:"security_code"`
	SecurityName   string  `json:"security_name"`
	InstrumentType string  `json:"instrument_type"`
	AssetClassCode string  `json:"asset_class_code"`
	ClientID       string  `json:"client_id"`
	Region         string  `json:"region"`
	MaturityDate   string  `json:"maturity_date"`
	ProfitRatePct  float64 `json:"profit_rate_pct"`
	Holding        float64 `json:"holding"`
	MarketPrice    float64 `json:"market_price"`
	// Nil derives it from the price or the nominal; zero means the holding is
	// worth nothing, which is a figure a written-down asset really carries.
	MarketValue   *float64 `json:"market_value"`
	BookValue     float64  `json:"book_value"`
	AccruedProfit float64  `json:"accrued_profit"`
	AverageCost   float64  `json:"average_cost"`
	Currency      string   `json:"currency"`
	ExchangeRate  *float64 `json:"exchange_rate"`
	// What the statement prints as this line's share of the fund. Optional:
	// left out, only the computed share is reported.
	StatedPctOfMarketValue *float64 `json:"stated_pct_of_market_value"`
	Counterparty           string   `json:"counterparty"`
	Notes                  string   `json:"notes"`
}

// AddHolding records one line against a draft valuation.
func AddHolding(actor *models.User, fundID, valuationID string, input HoldingInput) (*models.FundHolding, error) {
	valuation, err := draftValuation(fundID, valuationID)
	if err != nil {
		return nil, err
	}
	holding, err := buildHolding(fundID, valuation, input)
	if err != nil {
		return nil, err
	}
	if err := DB.Create(holding).Error; err != nil {
		return nil, err
	}
	if err := recomputeValuation(DB, valuation); err != nil {
		return nil, err
	}
	return holding, nil
}

// buildHolding validates one line and fills what it can derive.
func buildHolding(fundID string, valuation *models.FundValuation, input HoldingInput) (*models.FundHolding, error) {
	if strings.TrimSpace(input.SecurityCode) == "" || strings.TrimSpace(input.SecurityName) == "" {
		return nil, BadRequest("A holding needs a security code and name")
	}
	instrument, ok := matchChoice(input.InstrumentType, instrumentTypes)
	if !ok {
		return nil, BadRequest("Instrument type must be one of: " + strings.Join(instrumentTypes, ", "))
	}
	class, err := assetClassByCode(input.AssetClassCode)
	if err != nil {
		return nil, err
	}

	// The fund may only hold what it is permitted to hold.
	var permitted int64
	if err := DB.Model(&models.FundAssetClass{}).
		Where("fund_id = ? AND asset_class_id = ?", fundID, class.ID).Count(&permitted).Error; err != nil {
		return nil, err
	}
	if permitted == 0 {
		return nil, BadRequest(class.Name + " is not a permitted asset class for this fund")
	}

	region := models.RegionDomestic
	if input.Region != "" {
		match, ok := matchChoice(input.Region, fundRegions)
		if !ok {
			return nil, BadRequest("Region must be DOMESTIC or GLOBAL")
		}
		region = match
	}
	maturity, err := optionalDate(input.MaturityDate)
	if err != nil {
		return nil, err
	}
	if maturity != nil && *maturity < valuation.ValuationDate {
		return nil, BadRequest(input.SecurityCode + " matured on " + *maturity + ", before the valuation date")
	}

	if input.ProfitRatePct < 0 || input.ProfitRatePct > 100 {
		return nil, BadRequest("A profit rate runs from 0 to 100 percent")
	}
	if profitRateRequired[instrument] && input.ProfitRatePct == 0 {
		return nil, BadRequest(input.SecurityCode + " is a " + instrument + " and needs a profit rate")
	}
	if !profitBearing[instrument] && (input.ProfitRatePct != 0 || input.AccruedProfit != 0) {
		return nil, BadRequest(input.SecurityCode + " earns a return rather than a profit rate; leave the rate and accrued profit blank")
	}
	marketValue, bookValue, accruedProfit := derivedFigures(instrument, input)
	if marketValue < 0 || bookValue < 0 {
		return nil, BadRequest("Market and book values cannot be negative")
	}
	if pct := input.StatedPctOfMarketValue; pct != nil && (*pct < 0 || *pct > 100) {
		return nil, BadRequest("A share of the fund runs from 0 to 100 percent")
	}

	// A holding may be attributed to one participating client, where the fund
	// is run that way. It has to be a client the fund actually carries.
	var clientID *string
	if id := strings.TrimSpace(input.ClientID); id != "" {
		var participation models.FundClient
		err := DB.Where("fund_id = ? AND client_id = ? AND exited_on IS NULL", fundID, id).
			First(&participation).Error
		if err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, BadRequest("That client does not participate in this fund; admit them first")
			}
			return nil, err
		}
		clientID = &id
	}

	currency := strings.ToUpper(strings.TrimSpace(input.Currency))
	if currency == "" {
		currency = baseCurrency
	}
	rate := 1.0
	if input.ExchangeRate != nil {
		rate = *input.ExchangeRate
	} else if currency != baseCurrency {
		// Fall back to the rate table the rest of the platform uses.
		converted, err := holdingExchangeRate(currency, valuation.ValuationDate)
		if err != nil {
			return nil, err
		}
		rate = converted
	}
	if rate <= 0 {
		return nil, BadRequest("An exchange rate must be above zero")
	}

	return &models.FundHolding{
		ID:                     uuid.NewString(),
		FundValuationID:        valuation.ID,
		FundID:                 fundID,
		SecurityCode:           strings.TrimSpace(input.SecurityCode),
		SecurityName:           strings.TrimSpace(input.SecurityName),
		InstrumentType:         instrument,
		AssetClassID:           class.ID,
		ClientID:               clientID,
		Region:                 region,
		MaturityDate:           maturity,
		ProfitRatePct:          input.ProfitRatePct,
		Holding:                input.Holding,
		MarketPrice:            input.MarketPrice,
		MarketValue:            marketValue,
		BookValue:              bookValue,
		AccruedProfit:          accruedProfit,
		AverageCost:            input.AverageCost,
		Currency:               currency,
		ExchangeRate:           rate,
		StatedPctOfMarketValue: input.StatedPctOfMarketValue,
		Counterparty:           strings.TrimSpace(input.Counterparty),
		Notes:                  strings.TrimSpace(input.Notes),
	}, nil
}

// derivedFigures fills the money columns a custodian statement leaves to
// arithmetic, so an operator keys the nominal and the price and the rest
// follows. An explicit figure always wins: these fill blanks, never overwrite.
//
// How the price applies depends on how the instrument is quoted. A deposit or
// sukuk is quoted per 100 of nominal, and its book value is the nominal put
// in; the difference between the two is what it has earned and not yet been
// paid, which is the accrued profit. A unit trust, equity or property holding
// is quoted per unit and its book value is units at average cost, so the same
// difference there is an unrealised gain rather than profit — and those
// instruments carry no accrued profit at all.
func derivedFigures(instrument string, input HoldingInput) (marketValue, bookValue, accruedProfit float64) {
	bookValue, accruedProfit = input.BookValue, input.AccruedProfit
	quotedPerHundred := profitBearing[instrument]
	stated := input.MarketValue != nil
	if stated {
		marketValue = *input.MarketValue
	}

	if !stated && input.Holding != 0 && input.MarketPrice != 0 {
		if quotedPerHundred {
			marketValue = round2(input.Holding * input.MarketPrice / 100)
		} else {
			marketValue = round2(input.Holding * input.MarketPrice)
		}
	}
	if bookValue == 0 {
		switch {
		case quotedPerHundred:
			bookValue = round2(input.Holding)
		case input.AverageCost != 0:
			bookValue = round2(input.Holding * input.AverageCost)
		}
	}
	// A settlement account or certificate of deposit is not priced at all —
	// the custodian statement leaves that column empty and states the profit
	// it has earned instead. What it is worth is then what was put in plus
	// what it has earned.
	if !stated && marketValue == 0 && quotedPerHundred && bookValue != 0 {
		marketValue = round2(bookValue + accruedProfit)
	}
	// Only where there is a market value to compare against: without one the
	// difference would be the whole book value, read as a loss. A holding
	// written down to nothing has lost its book value, not earned profit.
	if accruedProfit == 0 && quotedPerHundred && marketValue != 0 {
		accruedProfit = round2(marketValue - bookValue)
	}
	return marketValue, bookValue, accruedProfit
}

// holdingExchangeRate reads the rate to convert one unit of a currency into
// US dollars — the currency the book is kept in — on or before a date, from
// the rate table the rest of the platform uses. CBK quotes everything
// against the shilling, never directly against the dollar, so this crosses
// through it: the currency's own KES-per-unit rate on that date, divided by
// the dollar's KES-per-unit rate on the same date.
func holdingExchangeRate(currency, date string) (float64, error) {
	kesPerUnit, err := kesPerUnitOn(currency, date)
	if err != nil {
		return 0, err
	}
	kesPerUSD, err := kesPerUnitOn(baseCurrency, date)
	if err != nil {
		return 0, err
	}
	return kesPerUnit / kesPerUSD, nil
}

// kesPerUnitOn reads one currency's published rate on or before a date. The
// shilling needs no lookup: CBK never publishes a rate for itself, and one
// unit of it is always worth exactly one shilling.
//
// A date with nothing published on or before it — a placement rolled over
// or liquidated well after it actually matured, say, landing before the
// rate table's own history begins — falls back to the earliest rate on
// file for the currency rather than refusing the posting outright. That is
// an approximation, not the rate actually in force that day, so it is
// logged; but it is a far closer one than either failing a transaction the
// desk has every right to process, or (worse) treating the currency as
// though it were shillings one-for-one. See convertCurrency's own
// carry-through for the same reasoning applied to a currency with no rate
// at all.
func kesPerUnitOn(currency, date string) (float64, error) {
	currency = strings.ToUpper(strings.TrimSpace(currency))
	if currency == "KES" {
		return 1, nil
	}
	var rate models.ExchangeRate
	err := DB.Where("currency = ? AND rate_date <= ?", currency, date).
		Order("rate_date DESC").First(&rate).Error
	if err == nil {
		if rate.KESPerUnit <= 0 {
			return 0, BadRequest("The recorded rate for " + currency + " is not usable")
		}
		return rate.KESPerUnit, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return 0, err
	}

	var earliest models.ExchangeRate
	fallbackErr := DB.Where("currency = ?", currency).
		Order("rate_date ASC").First(&earliest).Error
	if fallbackErr != nil || earliest.KESPerUnit <= 0 {
		return 0, BadRequest("No exchange rate for " + currency + " on or before " + date)
	}
	slog.Warn("No exchange rate on or before this date; using the earliest one on file instead",
		"currency", currency, "date", date, "used_date", earliest.RateDate)
	return earliest.KESPerUnit, nil
}

func draftValuation(fundID, valuationID string) (*models.FundValuation, error) {
	var valuation models.FundValuation
	err := DB.Where("id = ? AND fund_id = ?", valuationID, fundID).First(&valuation).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("Valuation not found on this fund")
		}
		return nil, err
	}
	if valuation.Status == models.ValuationFinal {
		return nil, Conflict("This valuation is final and cannot be changed")
	}
	valuation.ValuationDate = normaliseDate(valuation.ValuationDate)
	return &valuation, nil
}

// DeleteHolding removes a line from a draft valuation.
func DeleteHolding(actor *models.User, fundID, valuationID, holdingID string) error {
	valuation, err := draftValuation(fundID, valuationID)
	if err != nil {
		return err
	}
	if err := DB.Where("id = ? AND fund_valuation_id = ?", holdingID, valuationID).
		Delete(&models.FundHolding{}).Error; err != nil {
		return err
	}
	return recomputeValuation(DB, valuation)
}

// recomputeValuation totals the holdings in the fund's base currency.
func recomputeValuation(db *gorm.DB, valuation *models.FundValuation) error {
	var holdings []models.FundHolding
	if err := db.Where("fund_valuation_id = ?", valuation.ID).Find(&holdings).Error; err != nil {
		return err
	}
	market, book, accrued := 0.0, 0.0, 0.0
	for _, holding := range holdings {
		market += holding.MarketValue * holding.ExchangeRate
		book += holding.BookValue * holding.ExchangeRate
		accrued += holding.AccruedProfit * holding.ExchangeRate
	}
	valuation.TotalMarketValue = round2(market)
	valuation.TotalBookValue = round2(book)
	valuation.TotalAccruedProfit = round2(accrued)
	valuation.TotalAssets = round2(market + valuation.UnsettledCreationsLiquidations)
	return db.Omit("Holdings").Save(valuation).Error
}

// FinaliseValuation locks the holdings, records the warnings where a class
// sits outside its band, and writes the fund's AUM.
func FinaliseValuation(actor *models.User, fundID, valuationID string, unsettled float64) (*FundHoldingsReport, error) {
	valuation, err := draftValuation(fundID, valuationID)
	if err != nil {
		return nil, err
	}
	fund, err := getFund(fundID)
	if err != nil {
		return nil, err
	}
	valuation.UnsettledCreationsLiquidations = unsettled
	if err := recomputeValuation(DB, valuation); err != nil {
		return nil, err
	}

	// A band breach is a warning, not a refusal: this is a valuation of what
	// is held, not an instruction to hold it.
	mix, err := classMix(fund, valuation.ID)
	if err != nil {
		return nil, err
	}
	warnings := []string{}
	for _, row := range mix {
		if !row.WithinBand {
			warnings = append(warnings, fmt.Sprintf("%s is %.2f%%, outside the permitted %.2f–%.2f%%",
				row.AssetClassName, row.Pct, row.MinPct, row.MaxPct))
		}
	}

	now := time.Now()
	valuation.Status = models.ValuationFinal
	valuation.FinalisedBy = &actor.ID
	valuation.FinalisedAt = &now
	valuation.Warnings = strings.Join(warnings, "\n")

	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Omit("Holdings").Save(valuation).Error; err != nil {
			return err
		}
		if err := tx.Model(&models.Fund{}).Where("id = ?", fund.ID).
			Updates(map[string]any{
				"aum":               valuation.TotalAssets,
				"last_valuation_on": valuation.ValuationDate,
			}).Error; err != nil {
			return err
		}
		// Each participant's portfolio carries its share of the fund.
		var participants []models.FundClient
		if err := tx.Where("fund_id = ? AND exited_on IS NULL AND portfolio_id IS NOT NULL", fund.ID).
			Find(&participants).Error; err != nil {
			return err
		}
		for _, participant := range participants {
			share := valuation.TotalAssets * participant.ParticipationPct / 100
			if err := tx.Model(&models.Portfolio{}).Where("id = ?", *participant.PortfolioID).
				Update("aum", round2(share)).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	// The holdings feed the concentration and liquidity limits of the register.
	if err := measureHoldingLimits(valuation.ValuationDate); err != nil {
		return nil, err
	}

	detail := fmt.Sprintf("%s: total assets %.2f %s", valuation.ValuationDate, valuation.TotalAssets, fund.BaseCurrency)
	if len(warnings) > 0 {
		detail += fmt.Sprintf(" (%d band warning(s))", len(warnings))
	}
	RecordAudit(actor, AuditModulePortfolios, "Finalised fund valuation", fund.Code, detail)
	return FundHoldings(fundID, valuation.ValuationDate)
}

// classMix is what the fund holds per class, against its permitted band.
func classMix(fund *models.Fund, valuationID string) ([]FundClassMixRow, error) {
	var permitted []models.FundAssetClass
	if err := DB.Preload("AssetClass").Where("fund_id = ?", fund.ID).Find(&permitted).Error; err != nil {
		return nil, err
	}
	type sumRow struct {
		AssetClassID string  `gorm:"column:asset_class_id"`
		Total        float64 `gorm:"column:total"`
	}
	var sums []sumRow
	if err := DB.Model(&models.FundHolding{}).
		Select("asset_class_id, COALESCE(SUM(market_value * exchange_rate), 0) AS total").
		Where("fund_valuation_id = ?", valuationID).
		Group("asset_class_id").Scan(&sums).Error; err != nil {
		return nil, err
	}
	byClass := map[string]float64{}
	total := 0.0
	for _, row := range sums {
		byClass[row.AssetClassID] = row.Total
		total += row.Total
	}

	rows := make([]FundClassMixRow, 0, len(permitted))
	for _, class := range permitted {
		value := byClass[class.AssetClassID]
		pct := 0.0
		if total > 0 {
			pct = round2(value / total * 100)
		}
		row := FundClassMixRow{
			AssetClassID: class.AssetClassID, MarketValue: round2(value), Pct: pct,
			MinPct: class.MinPct, MaxPct: class.MaxPct, TargetPct: class.TargetPct,
			WithinBand: pct >= class.MinPct-0.005 && pct <= class.MaxPct+0.005,
		}
		if class.AssetClass != nil {
			row.AssetClassCode, row.AssetClassName = class.AssetClass.Code, class.AssetClass.Name
		}
		rows = append(rows, row)
	}
	return rows, nil
}

func latestFinalValuation(fundID string) (*models.FundValuation, error) {
	var valuation models.FundValuation
	err := DB.Where("fund_id = ? AND status = ?", fundID, models.ValuationFinal).
		Order("valuation_date DESC").First(&valuation).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	valuation.ValuationDate = normaliseDate(valuation.ValuationDate)
	return &valuation, nil
}

// ListFundValuations returns a fund's valuation history.
func ListFundValuations(fundID string) ([]models.FundValuation, error) {
	rows := []models.FundValuation{}
	if err := DB.Where("fund_id = ?", fundID).Order("valuation_date DESC").Find(&rows).Error; err != nil {
		return nil, err
	}
	for i := range rows {
		rows[i].ValuationDate = normaliseDate(rows[i].ValuationDate)
	}
	return rows, nil
}

/* ---- The holdings report ---- */

// HoldingRow is one printed line: the stored holding plus what the report
// derives — the base-currency value and the two percentage columns.
type HoldingRow struct {
	models.FundHolding
	AssetClassCode   string  `json:"asset_class_code"`
	AssetClassName   string  `json:"asset_class_name"`
	MarketValueBase  float64 `json:"market_value_base"`
	PctOfMarketValue float64 `json:"pct_of_market_value"`
	PctByClass       float64 `json:"pct_by_class"`
}

// ClassBlock is "Total for class — Fixed Deposits".
type ClassBlock struct {
	AssetClassCode string       `json:"asset_class_code"`
	AssetClassName string       `json:"asset_class_name"`
	Holdings       []HoldingRow `json:"holdings"`
	MarketValue    float64      `json:"market_value"`
	BookValue      float64      `json:"book_value"`
	AccruedProfit  float64      `json:"accrued_profit"`
	PctOfTotal     float64      `json:"pct_of_total"`
}

// RegionBlock is "Total for Domestic" / "Total for Global".
type RegionBlock struct {
	Region        string       `json:"region"`
	Classes       []ClassBlock `json:"classes"`
	MarketValue   float64      `json:"market_value"`
	BookValue     float64      `json:"book_value"`
	AccruedProfit float64      `json:"accrued_profit"`
	PctOfTotal    float64      `json:"pct_of_total"`
}

// FundHoldingsReport is the report as the TAUF extract prints it.
type FundHoldingsReport struct {
	FundID                         string        `json:"fund_id"`
	FundCode                       string        `json:"fund_code"`
	FundName                       string        `json:"fund_name"`
	Currency                       string        `json:"currency"`
	ValuationID                    string        `json:"valuation_id"`
	ValuationDate                  string        `json:"valuation_date"`
	Status                         string        `json:"status"`
	Regions                        []RegionBlock `json:"regions"`
	TotalMarketValue               float64       `json:"total_market_value"`
	TotalBookValue                 float64       `json:"total_book_value"`
	TotalAccruedProfit             float64       `json:"total_accrued_profit"`
	UnsettledCreationsLiquidations float64       `json:"unsettled_creations_liquidations"`
	TotalAssets                    float64       `json:"total_assets"`
	Warnings                       []string      `json:"warnings"`
	GeneratedAt                    string        `json:"generated_at"`
}

// FundHoldings builds the report for a valuation date (the latest when the
// date is blank).
func FundHoldings(fundID, valuationDate string) (*FundHoldingsReport, error) {
	fund, err := getFund(fundID)
	if err != nil {
		return nil, err
	}

	var valuation models.FundValuation
	query := DB.Where("fund_id = ?", fund.ID)
	if date := strings.TrimSpace(valuationDate); date != "" {
		query = query.Where("valuation_date = ?", date)
	} else {
		query = query.Order("valuation_date DESC")
	}
	if err := query.First(&valuation).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("No valuation for this fund")
		}
		return nil, err
	}

	var holdings []models.FundHolding
	if err := DB.Preload("AssetClass").Where("fund_valuation_id = ?", valuation.ID).
		Order("region, security_code").Find(&holdings).Error; err != nil {
		return nil, err
	}
	if err := nameHoldingClients(holdings); err != nil {
		return nil, err
	}

	return buildHoldingsReport(fund, valuation, holdings), nil
}

// nameHoldingClients fills in the display name of each attributed client, in
// one pass rather than a lookup per row.
func nameHoldingClients(holdings []models.FundHolding) error {
	wanted := map[string]bool{}
	for _, holding := range holdings {
		if holding.ClientID != nil {
			wanted[*holding.ClientID] = true
		}
	}
	if len(wanted) == 0 {
		return nil
	}

	ids := make([]string, 0, len(wanted))
	for id := range wanted {
		ids = append(ids, id)
	}
	var profiles []models.ClientProfile
	if err := DB.Preload("IndividualDetails").Preload("CorporateDetails").
		Where("client_id IN ?", ids).Find(&profiles).Error; err != nil {
		return err
	}
	names := make(map[string]string, len(profiles))
	for _, profile := range profiles {
		names[profile.ClientID] = clientDisplayName(profile)
	}
	for i := range holdings {
		if holdings[i].ClientID != nil {
			holdings[i].ClientName = names[*holdings[i].ClientID]
		}
	}
	return nil
}

// buildHoldingsReport groups a valuation's holdings the way the report reads —
// region, then asset class, then the securities themselves — and works out
// every subtotal and percentage. It touches nothing but its arguments, so the
// shape of the report stands on its own.
func buildHoldingsReport(fund *models.Fund, valuation models.FundValuation, holdings []models.FundHolding) *FundHoldingsReport {
	report := &FundHoldingsReport{
		FundID: fund.ID, FundCode: fund.Code, FundName: fund.Name,
		Currency: fund.BaseCurrency, ValuationID: valuation.ID,
		ValuationDate: normaliseDate(valuation.ValuationDate), Status: valuation.Status,
		UnsettledCreationsLiquidations: valuation.UnsettledCreationsLiquidations,
		GeneratedAt:                    time.Now().Format("2006-01-02 15:04:05"),
		Regions:                        []RegionBlock{},
		Warnings:                       []string{},
	}
	if strings.TrimSpace(valuation.Warnings) != "" {
		report.Warnings = strings.Split(valuation.Warnings, "\n")
	}

	// Grand total first: the "% Mkt Val" column is a share of the whole fund.
	grandTotal := 0.0
	for _, holding := range holdings {
		grandTotal += holding.MarketValue * holding.ExchangeRate
	}

	// Group region → class, in the report's order.
	for _, region := range fundRegions {
		regionHoldings := []models.FundHolding{}
		for _, holding := range holdings {
			if holding.Region == region {
				regionHoldings = append(regionHoldings, holding)
			}
		}
		if len(regionHoldings) == 0 {
			continue
		}

		block := RegionBlock{Region: region, Classes: []ClassBlock{}}
		byClass := map[string][]models.FundHolding{}
		order := []string{}
		for _, holding := range regionHoldings {
			if _, seen := byClass[holding.AssetClassID]; !seen {
				order = append(order, holding.AssetClassID)
			}
			byClass[holding.AssetClassID] = append(byClass[holding.AssetClassID], holding)
		}
		sort.SliceStable(order, func(i, j int) bool {
			return classSortKey(byClass[order[i]][0]) < classSortKey(byClass[order[j]][0])
		})

		for _, classID := range order {
			rows := byClass[classID]
			classTotal := 0.0
			for _, holding := range rows {
				classTotal += holding.MarketValue * holding.ExchangeRate
			}

			class := ClassBlock{Holdings: []HoldingRow{}}
			if rows[0].AssetClass != nil {
				class.AssetClassCode, class.AssetClassName = rows[0].AssetClass.Code, rows[0].AssetClass.Name
			}
			for _, holding := range rows {
				base := holding.MarketValue * holding.ExchangeRate
				row := HoldingRow{FundHolding: holding, MarketValueBase: round2(base)}
				if holding.AssetClass != nil {
					row.AssetClassCode, row.AssetClassName = holding.AssetClass.Code, holding.AssetClass.Name
				}
				if grandTotal > 0 {
					row.PctOfMarketValue = round2(base / grandTotal * 100)
				}
				if classTotal > 0 {
					row.PctByClass = round2(base / classTotal * 100)
				}
				if row.MaturityDate != nil {
					trimmed := normaliseDate(*row.MaturityDate)
					row.MaturityDate = &trimmed
				}
				class.Holdings = append(class.Holdings, row)
				class.MarketValue += base
				class.BookValue += holding.BookValue * holding.ExchangeRate
				class.AccruedProfit += holding.AccruedProfit * holding.ExchangeRate
			}
			class.MarketValue, class.BookValue = round2(class.MarketValue), round2(class.BookValue)
			class.AccruedProfit = round2(class.AccruedProfit)
			if grandTotal > 0 {
				class.PctOfTotal = round2(class.MarketValue / grandTotal * 100)
			}

			block.Classes = append(block.Classes, class)
			block.MarketValue += class.MarketValue
			block.BookValue += class.BookValue
			block.AccruedProfit += class.AccruedProfit
		}
		block.MarketValue, block.BookValue = round2(block.MarketValue), round2(block.BookValue)
		block.AccruedProfit = round2(block.AccruedProfit)
		if grandTotal > 0 {
			block.PctOfTotal = round2(block.MarketValue / grandTotal * 100)
		}
		report.Regions = append(report.Regions, block)
	}

	report.TotalMarketValue = round2(grandTotal)
	for _, region := range report.Regions {
		report.TotalBookValue += region.BookValue
		report.TotalAccruedProfit += region.AccruedProfit
	}
	report.TotalBookValue = round2(report.TotalBookValue)
	report.TotalAccruedProfit = round2(report.TotalAccruedProfit)
	report.TotalAssets = round2(report.TotalMarketValue + report.UnsettledCreationsLiquidations)
	return report
}

func classSortKey(holding models.FundHolding) string {
	if holding.AssetClass != nil {
		return fmt.Sprintf("%04d%s", holding.AssetClass.SortOrder, holding.AssetClass.Code)
	}
	return holding.AssetClassID
}

/* ---- CSV import ---- */

// ImportRowResult is what became of one line of an import.
type ImportRowResult struct {
	Row      int      `json:"row"`
	Status   string   `json:"status"` // CREATED | ERROR
	Security string   `json:"security_code,omitempty"`
	Messages []string `json:"messages,omitempty"`
}

// ImportSummary is the result of a holdings import.
type ImportSummary struct {
	DryRun  bool              `json:"dry_run"`
	Created int               `json:"created"`
	Errors  int               `json:"errors"`
	Rows    []ImportRowResult `json:"rows"`
}

// holdingCSVColumns are the report's own headings, so a custodian extract
// loads unchanged. "Interest" is accepted on input as an alias for the
// profit columns, and never used anywhere else.
var holdingCSVAliases = map[string]string{
	"security code": "security_code", "security name": "security_name",
	"maturity date": "maturity_date", "profit rate %": "profit_rate_pct",
	"profit rate": "profit_rate_pct", "interest rate %": "profit_rate_pct",
	"interest rate": "profit_rate_pct", "holding": "holding",
	"market price": "market_price", "market value": "market_value",
	"book value": "book_value", "accrued profit": "accrued_profit",
	"accrued interest": "accrued_profit", "average cost": "average_cost",
	"region": "region", "exch rate": "exchange_rate", "exchange rate": "exchange_rate",
	"instrument type": "instrument_type", "asset class": "asset_class_code",
	"asset class code": "asset_class_code", "currency": "currency",
	"counterparty": "counterparty", "notes": "notes",
}

// ImportHoldings loads a CSV of holdings into a draft valuation. A dry run
// validates every row and writes nothing.
func ImportHoldings(actor *models.User, fundID, valuationID string, reader io.Reader, dryRun bool) (*ImportSummary, error) {
	valuation, err := draftValuation(fundID, valuationID)
	if err != nil {
		return nil, err
	}

	records, err := csv.NewReader(reader).ReadAll()
	if err != nil {
		return nil, BadRequest("The file could not be read as CSV: " + err.Error())
	}
	if len(records) < 2 {
		return nil, BadRequest("The file has no rows")
	}

	index := map[string]int{}
	for i, heading := range records[0] {
		key := strings.ToLower(strings.TrimSpace(heading))
		if mapped, ok := holdingCSVAliases[key]; ok {
			index[mapped] = i
		}
	}
	for _, required := range []string{"security_code", "security_name", "instrument_type", "asset_class_code", "market_value"} {
		if _, ok := index[required]; !ok {
			return nil, BadRequest("The file is missing a column for " + required)
		}
	}

	get := func(row []string, field string) string {
		if i, ok := index[field]; ok && i < len(row) {
			return strings.TrimSpace(row[i])
		}
		return ""
	}
	number := func(row []string, field string) float64 {
		value := strings.ReplaceAll(get(row, field), ",", "")
		parsed, _ := strconv.ParseFloat(value, 64)
		return parsed
	}
	// A column that may legitimately be nought — a holding written down to
	// nothing — has to tell a blank from a zero.
	optionalNumber := func(row []string, field string) *float64 {
		if strings.TrimSpace(get(row, field)) == "" {
			return nil
		}
		value := number(row, field)
		return &value
	}

	entries := make([]holdingEntry, 0, len(records)-1)
	for number0, row := range records[1:] {
		if strings.TrimSpace(strings.Join(row, "")) == "" {
			continue
		}
		input := HoldingInput{
			SecurityCode:   get(row, "security_code"),
			SecurityName:   get(row, "security_name"),
			InstrumentType: get(row, "instrument_type"),
			AssetClassCode: get(row, "asset_class_code"),
			Region:         get(row, "region"),
			MaturityDate:   normaliseImportedDate(get(row, "maturity_date")),
			ProfitRatePct:  number(row, "profit_rate_pct"),
			Holding:        number(row, "holding"),
			MarketPrice:    number(row, "market_price"),
			MarketValue:    optionalNumber(row, "market_value"),
			BookValue:      number(row, "book_value"),
			AccruedProfit:  number(row, "accrued_profit"),
			AverageCost:    number(row, "average_cost"),
			Currency:       get(row, "currency"),
			Counterparty:   get(row, "counterparty"),
			Notes:          get(row, "notes"),
		}
		if rate := number(row, "exchange_rate"); rate > 0 {
			input.ExchangeRate = &rate
		}
		// 1-based, plus the header, so a refusal names the line of the file
		// the operator is looking at.
		entries = append(entries, holdingEntry{Row: number0 + 2, Input: input})
	}

	summary, err := recordHoldings(fundID, valuation, entries, dryRun)
	if err != nil {
		return nil, err
	}
	if !dryRun && summary.Errors == 0 {
		RecordAudit(actor, AuditModulePortfolios, "Imported fund holdings", fundID,
			fmt.Sprintf("%d holding(s) into the valuation of %s", summary.Created, valuation.ValuationDate))
	}
	return summary, nil
}

// holdingEntry is one line to record, numbered as the operator sees it: the
// line of the file it was imported from, or its place in a keyed statement.
type holdingEntry struct {
	Row   int
	Input HoldingInput
}

// AddHoldings records a keyed statement — many lines in one pass — against a
// draft valuation.
//
// A statement is checked as a whole: every line is validated before any is
// written, and one refused line writes none of them. Keying twenty securities
// only to have the eighteenth refused should leave nothing half-recorded to
// reconcile, and the operator with the statement still on screen to correct.
func AddHoldings(actor *models.User, fundID, valuationID string, inputs []HoldingInput) (*ImportSummary, error) {
	valuation, err := draftValuation(fundID, valuationID)
	if err != nil {
		return nil, err
	}
	if len(inputs) == 0 {
		return nil, BadRequest("No holdings were given")
	}

	entries := make([]holdingEntry, 0, len(inputs))
	for i, input := range inputs {
		entries = append(entries, holdingEntry{Row: i + 1, Input: input})
	}

	summary, err := recordHoldings(fundID, valuation, entries, false)
	if err != nil {
		return nil, err
	}
	if summary.Errors == 0 {
		RecordAudit(actor, AuditModulePortfolios, "Recorded fund holdings", fundID,
			fmt.Sprintf("%d holding(s) into the valuation of %s", summary.Created, valuation.ValuationDate))
	}
	return summary, nil
}

// recordHoldings validates every line and, unless this is a dry run or any of
// them was refused, writes them together and re-totals the valuation.
func recordHoldings(fundID string, valuation *models.FundValuation, entries []holdingEntry,
	dryRun bool) (*ImportSummary, error) {

	summary := &ImportSummary{DryRun: dryRun, Rows: []ImportRowResult{}}
	holdings := make([]models.FundHolding, 0, len(entries))

	for _, entry := range entries {
		result := ImportRowResult{Row: entry.Row, Security: entry.Input.SecurityCode}
		holding, err := buildHolding(fundID, valuation, entry.Input)
		if err != nil {
			result.Status = "ERROR"
			result.Messages = []string{err.Error()}
			summary.Errors++
		} else {
			result.Status = "CREATED"
			holdings = append(holdings, *holding)
			summary.Created++
		}
		summary.Rows = append(summary.Rows, result)
	}

	if dryRun || summary.Errors > 0 {
		if summary.Errors > 0 {
			summary.Created = 0
		}
		return summary, nil
	}

	err := DB.Transaction(func(tx *gorm.DB) error {
		if len(holdings) > 0 {
			if err := tx.Create(&holdings).Error; err != nil {
				return err
			}
		}
		return recomputeValuation(tx, valuation)
	})
	if err != nil {
		return nil, err
	}
	return summary, nil
}

// normaliseImportedDate accepts the report's own formats.
func normaliseImportedDate(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	for _, layout := range []string{"2006-01-02", "02/01/2006", "02-01-2006", "2 January 2006", "02 Jan 2006"} {
		if parsed, err := time.Parse(layout, value); err == nil {
			return parsed.Format(dateLayout)
		}
	}
	return value
}

/* ---- Feeding the risk appetite register ---- */

// measureHoldingLimits computes the concentration and liquidity figures the
// register watches, from the latest final valuation of every fund.
func measureHoldingLimits(asOf string) error {
	type row struct {
		Counterparty string  `gorm:"column:counterparty"`
		Total        float64 `gorm:"column:total"`
	}
	var exposures []row
	if err := DB.Raw(`
		SELECT COALESCE(NULLIF(h.counterparty, ''), h.security_name) AS counterparty,
		       SUM(h.market_value * h.exchange_rate) AS total
		FROM fund_holdings h
		JOIN fund_valuations v ON v.id = h.fund_valuation_id
		WHERE v.status = ? AND v.id IN (
			SELECT DISTINCT ON (fund_id) id FROM fund_valuations
			WHERE status = ? ORDER BY fund_id, valuation_date DESC)
		GROUP BY 1 ORDER BY total DESC`, models.ValuationFinal, models.ValuationFinal).
		Scan(&exposures).Error; err != nil {
		return err
	}
	total := 0.0
	for _, exposure := range exposures {
		total += exposure.Total
	}
	if total <= 0 {
		return nil
	}

	if len(exposures) > 0 {
		if _, err := RecordMeasurement(nil, LimitSingleCounterparty, asOf,
			round2(exposures[0].Total/total*100), "SYSTEM",
			"Largest counterparty: "+exposures[0].Counterparty); err != nil {
			return err
		}
	}
	top5 := 0.0
	for i, exposure := range exposures {
		if i == 5 {
			break
		}
		top5 += exposure.Total
	}
	if _, err := RecordMeasurement(nil, LimitTop5Counterparty, asOf, round2(top5/total*100), "SYSTEM",
		"Top five counterparties by market value"); err != nil {
		return err
	}

	// Cash and near cash, and the share held in foreign currency.
	var cash, foreign float64
	if err := DB.Raw(`
		SELECT COALESCE(SUM(CASE WHEN h.instrument_type = ? THEN h.market_value * h.exchange_rate ELSE 0 END), 0),
		       COALESCE(SUM(CASE WHEN h.currency <> 'USD' THEN h.market_value * h.exchange_rate ELSE 0 END), 0)
		FROM fund_holdings h
		JOIN fund_valuations v ON v.id = h.fund_valuation_id
		WHERE v.status = ? AND v.id IN (
			SELECT DISTINCT ON (fund_id) id FROM fund_valuations
			WHERE status = ? ORDER BY fund_id, valuation_date DESC)`,
		models.InstrumentCash, models.ValuationFinal, models.ValuationFinal).
		Row().Scan(&cash, &foreign); err != nil {
		return err
	}
	if _, err := RecordMeasurement(nil, LimitCashNearCash, asOf, round2(cash/total*100), "SYSTEM",
		"Cash and near cash across funds"); err != nil {
		return err
	}
	if _, err := RecordMeasurement(nil, LimitFXOpenPosition, asOf, round2(foreign/total*100), "SYSTEM",
		"Holdings denominated in a currency other than KES"); err != nil {
		return err
	}
	return nil
}
