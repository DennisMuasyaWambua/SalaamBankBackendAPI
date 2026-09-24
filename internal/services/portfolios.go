package services

import (
	"errors"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// PortfolioSummary carries the owning client's display name alongside the
// portfolio, which is what the funds register lists.
type PortfolioSummary struct {
	models.Portfolio
	ClientName  string `json:"client_name"`
	ManagerName string `json:"manager_name"`
}

func ListPortfolios(clientID string) ([]PortfolioSummary, error) {
	query := DB.Preload("IPS")
	if clientID != "" {
		query = query.Where("client_id = ?", clientID)
	}

	var portfolios []models.Portfolio
	if err := query.Order("created_at DESC").Find(&portfolios).Error; err != nil {
		return nil, err
	}
	if len(portfolios) == 0 {
		return []PortfolioSummary{}, nil
	}

	clientIDs := make([]string, 0, len(portfolios))
	managerIDs := make([]int64, 0, len(portfolios))
	for _, portfolio := range portfolios {
		clientIDs = append(clientIDs, portfolio.ClientID)
		managerIDs = append(managerIDs, portfolio.ManagerID)
	}

	var profiles []models.ClientProfile
	if err := DB.Preload("IndividualDetails").Preload("CorporateDetails").
		Where("client_id IN ?", clientIDs).Find(&profiles).Error; err != nil {
		return nil, err
	}
	namesByClient := make(map[string]string, len(profiles))
	for _, profile := range profiles {
		namesByClient[profile.ClientID] = clientDisplayName(profile)
	}

	var managers []models.User
	if err := DB.Where("id IN ?", managerIDs).Find(&managers).Error; err != nil {
		return nil, err
	}
	namesByManager := make(map[int64]string, len(managers))
	for _, manager := range managers {
		namesByManager[manager.ID] = manager.Name
	}

	summaries := make([]PortfolioSummary, 0, len(portfolios))
	for _, portfolio := range portfolios {
		summaries = append(summaries, PortfolioSummary{
			Portfolio:   portfolio,
			ClientName:  namesByClient[portfolio.ClientID],
			ManagerName: namesByManager[portfolio.ManagerID],
		})
	}
	return summaries, nil
}

func GetPortfolio(portfolioID string) (*models.Portfolio, error) {
	var portfolio models.Portfolio
	err := DB.Preload("IPS").Preload("Orders").Where("id = ?", portfolioID).First(&portfolio).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("Portfolio not found")
		}
		return nil, err
	}
	return &portfolio, nil
}

// GetPortfolioSummary is GetPortfolio with the client and manager display
// names attached, the same shape ListPortfolios sends — what the detail
// screen renders alongside the asset-class breakdown.
func GetPortfolioSummary(portfolioID string) (*PortfolioSummary, error) {
	portfolio, err := GetPortfolio(portfolioID)
	if err != nil {
		return nil, err
	}

	var profile models.ClientProfile
	clientName := ""
	if err := DB.Preload("IndividualDetails").Preload("CorporateDetails").
		Where("client_id = ?", portfolio.ClientID).First(&profile).Error; err == nil {
		clientName = clientDisplayName(profile)
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}

	var manager models.User
	managerName := ""
	if err := DB.Where("id = ?", portfolio.ManagerID).First(&manager).Error; err == nil {
		managerName = manager.Name
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}

	return &PortfolioSummary{Portfolio: *portfolio, ClientName: clientName, ManagerName: managerName}, nil
}

// PortfolioAllocationBreakdown is one portfolio's approved orders grouped by
// asset class, each slice's share worked out of that portfolio's own AUM —
// the same shape as the dashboard's book-wide allocation, scoped to a single
// client. It is what the card and detail views draw their pie charts from.
func PortfolioAllocationBreakdown(portfolioID string) ([]AllocationSlice, error) {
	portfolio, err := GetPortfolio(portfolioID)
	if err != nil {
		return nil, err
	}

	slices := []AllocationSlice{}
	if err := DB.Model(&models.Order{}).
		Select("COALESCE(NULLIF(asset_class, ''), 'Unclassified') AS asset_class, COALESCE(SUM(amount), 0) AS amount").
		Where("portfolio_id = ? AND status = ?", portfolioID, OrderApproved).
		Group("asset_class").
		Order("amount DESC").
		Scan(&slices).Error; err != nil {
		return nil, err
	}
	for i := range slices {
		slices[i].Percent = shareOf(slices[i].Amount, portfolio.AUM)
	}
	return slices, nil
}

// AllPortfolioAllocationBreakdowns is PortfolioAllocationBreakdown for every
// portfolio at once, keyed by portfolio id — what the card view's donuts read
// from, in one query rather than one request per card.
func AllPortfolioAllocationBreakdowns() (map[string][]AllocationSlice, error) {
	var portfolios []models.Portfolio
	if err := DB.Select("id", "aum").Find(&portfolios).Error; err != nil {
		return nil, err
	}
	aumByPortfolio := make(map[string]float64, len(portfolios))
	breakdowns := make(map[string][]AllocationSlice, len(portfolios))
	for _, portfolio := range portfolios {
		aumByPortfolio[portfolio.ID] = portfolio.AUM
		breakdowns[portfolio.ID] = []AllocationSlice{}
	}

	type portfolioAssetRow struct {
		PortfolioID string  `gorm:"column:portfolio_id"`
		AssetClass  string  `gorm:"column:asset_class"`
		Amount      float64 `gorm:"column:amount"`
	}
	var rows []portfolioAssetRow
	if err := DB.Model(&models.Order{}).
		Select("portfolio_id, COALESCE(NULLIF(asset_class, ''), 'Unclassified') AS asset_class, COALESCE(SUM(amount), 0) AS amount").
		Where("status = ?", OrderApproved).
		Group("portfolio_id, asset_class").
		Order("amount DESC").
		Scan(&rows).Error; err != nil {
		return nil, err
	}

	for _, row := range rows {
		breakdowns[row.PortfolioID] = append(breakdowns[row.PortfolioID], AllocationSlice{
			AssetClass: row.AssetClass,
			Amount:     row.Amount,
			Percent:    shareOf(row.Amount, aumByPortfolio[row.PortfolioID]),
		})
	}
	return breakdowns, nil
}

type CreatePortfolioInput struct {
	ClientID    string `json:"client_id"`
	Name        string `json:"name"`
	MandateType string `json:"mandate_type"`
	// Either the register id or, for callers that predate the register, the
	// custodian's name. The name must still be one the register holds.
	CustodianID string  `json:"custodian_id"`
	Custodian   string  `json:"custodian"`
	AUM         float64 `json:"aum"`
	CashBalance float64 `json:"cash_balance"`
	ManagerID   int64   `json:"manager_id"`
}

func CreatePortfolio(actor *models.User, input CreatePortfolioInput) (*models.Portfolio, error) {
	if strings.TrimSpace(input.Name) == "" {
		return nil, BadRequest("Portfolio name is required")
	}
	if _, err := GetClient(input.ClientID); err != nil {
		return nil, err
	}
	if input.AUM < 0 || input.CashBalance < 0 {
		return nil, BadRequest("AUM and cash balance cannot be negative")
	}

	managerID := input.ManagerID
	if managerID == 0 {
		managerID = actor.ID
	}

	custodian, err := resolveCustodian(input.CustodianID, input.Custodian)
	if err != nil {
		return nil, err
	}

	portfolio := models.Portfolio{
		ID:          uuid.NewString(),
		ClientID:    input.ClientID,
		ManagerID:   managerID,
		Name:        strings.TrimSpace(input.Name),
		MandateType: strings.TrimSpace(input.MandateType),
		AUM:         input.AUM,
		CashBalance: input.CashBalance,
		CreatedAt:   time.Now(),
	}
	if custodian != nil {
		portfolio.CustodianID = &custodian.ID
		portfolio.Custodian = custodian.Name
	}
	if err := DB.Create(&portfolio).Error; err != nil {
		return nil, err
	}
	return &portfolio, nil
}

type IPSInput struct {
	MinCashPct     float64 `json:"min_cash_pct"`
	SukukMaxPct    float64 `json:"sukuk_max_pct"`
	PropertyMaxPct float64 `json:"property_max_pct"`
	ReviewDate     string  `json:"review_date"`
}

// UpsertIPS writes the mandate limits the pre-trade checks are measured against.
func UpsertIPS(portfolioID string, input IPSInput) (*models.IPSMandate, error) {
	if _, err := GetPortfolio(portfolioID); err != nil {
		return nil, err
	}
	for _, pct := range []float64{input.MinCashPct, input.SukukMaxPct, input.PropertyMaxPct} {
		if pct < 0 || pct > 100 {
			return nil, BadRequest("Mandate limits must be between 0 and 100")
		}
	}

	reviewDate := time.Now().AddDate(1, 0, 0)
	if input.ReviewDate != "" {
		parsed, err := time.Parse("2006-01-02", input.ReviewDate)
		if err != nil {
			return nil, BadRequest("Review date must be formatted YYYY-MM-DD")
		}
		reviewDate = parsed
	}

	var mandate models.IPSMandate
	err := DB.Where("portfolio_id = ?", portfolioID).First(&mandate).Error

	switch {
	case err == nil:
		mandate.MinCashPct = input.MinCashPct
		mandate.SukukMaxPct = input.SukukMaxPct
		mandate.PropertyMaxPct = input.PropertyMaxPct
		mandate.ReviewDate = reviewDate
		if err := DB.Save(&mandate).Error; err != nil {
			return nil, err
		}
	case errors.Is(err, gorm.ErrRecordNotFound):
		mandate = models.IPSMandate{
			ID:             uuid.NewString(),
			PortfolioID:    portfolioID,
			MinCashPct:     input.MinCashPct,
			SukukMaxPct:    input.SukukMaxPct,
			PropertyMaxPct: input.PropertyMaxPct,
			ReviewDate:     reviewDate,
		}
		if err := DB.Create(&mandate).Error; err != nil {
			return nil, err
		}
	default:
		return nil, err
	}

	return &mandate, nil
}

func ListIPSMandates() ([]models.IPSMandate, error) {
	var mandates []models.IPSMandate
	if err := DB.Find(&mandates).Error; err != nil {
		return nil, err
	}
	return mandates, nil
}
