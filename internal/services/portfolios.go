package services

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// PortfolioSummary carries the owning client's display name alongside the
// portfolio, which is what the funds register lists.
//
// AUM and CashBalance both shadow the stored column of the same name (Go's
// JSON encoding lets an outer field of the same name win over an embedded
// one): AUM is the portfolio's placement amount, converted from its own
// currency to USD at today's published rate — what the client has under
// management, revalued for today's rate whether or not it has been deployed
// yet. CashBalance is AUM less whatever approved orders have actually
// invested: the uninvested residual, not the stale cash_balance column. Both
// are worked out fresh on every read, not a figure recorded once and never
// revisited.
type PortfolioSummary struct {
	models.Portfolio
	AUM                float64                 `json:"aum"`
	CashBalance        float64                 `json:"cash_balance"`
	ClientName         string                  `json:"client_name"`
	ManagerName        string                  `json:"manager_name"`
	FixedDepositOrders []FixedDepositOrderView `json:"fixed_deposit_orders,omitempty"`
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

	book, err := computeBookAUM()
	if err != nil {
		return nil, err
	}

	summaries := make([]PortfolioSummary, 0, len(portfolios))
	for _, portfolio := range portfolios {
		summaries = append(summaries, PortfolioSummary{
			Portfolio:   portfolio,
			AUM:         book.ByPortfolio[portfolio.ID],
			CashBalance: book.CashByPortfolio[portfolio.ID],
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

	rates, err := kesRates()
	if err != nil {
		return nil, err
	}

	aumUSD := toUSD(portfolio.PlacementAmount, portfolio.Currency, rates)
	cashUSD := aumUSD - investedFromOrders(portfolio.Orders, rates)

	allocationSaved := portfolio.CurrentAllocationVersion > 0
	receiptPosted, err := portfolioOpeningReceiptPosted(portfolio.ID)
	if err != nil {
		return nil, err
	}
	portfolio.CurrencyLocked = allocationSaved || receiptPosted
	portfolio.PlacementAmountLocked = allocationSaved

	return &PortfolioSummary{
		Portfolio:          *portfolio,
		AUM:                aumUSD,
		CashBalance:        cashUSD,
		ClientName:         clientName,
		ManagerName:        managerName,
		FixedDepositOrders: fixedDepositOrderViews(portfolio.Orders, time.Now()),
	}, nil
}

// DeletePortfolio removes a portfolio that never came to anything.
//
// Only one that carries no financial record: an order, a ledger movement or a
// place in a fund is history, and history is closed rather than deleted. What
// goes with it is the portfolio's own scaffolding — its mandate, the people
// assigned to it and the allocations drafted against it — none of which means
// anything once the portfolio is gone.
func DeletePortfolio(actor *models.User, portfolioID string) error {
	portfolio, err := GetPortfolio(portfolioID)
	if err != nil {
		return err
	}

	var orders int64
	if err := DB.Model(&models.Order{}).Where("portfolio_id = ?", portfolio.ID).
		Count(&orders).Error; err != nil {
		return err
	}
	if orders > 0 {
		return Conflict("This portfolio has orders against it. Close it instead; a portfolio with a record is never deleted.")
	}

	var movements int64
	if err := DB.Model(&models.Transaction{}).
		Where("portfolio_id = ? OR counter_portfolio_id = ?", portfolio.ID, portfolio.ID).
		Count(&movements).Error; err != nil {
		return err
	}
	if movements > 0 {
		return Conflict("This portfolio has money posted against it. Close it instead; a portfolio with a record is never deleted.")
	}

	var participations int64
	if err := DB.Model(&models.FundClient{}).Where("portfolio_id = ?", portfolio.ID).
		Count(&participations).Error; err != nil {
		return err
	}
	if participations > 0 {
		return Conflict("This portfolio participates in a fund. Exit it from the fund first.")
	}

	// A portfolio holding value is a portfolio holding client money, whatever
	// the absence of orders says.
	if portfolio.AUM != 0 || portfolio.CashBalance != 0 {
		return Conflict("This portfolio still holds a balance. Close it instead; a portfolio holding value is never deleted.")
	}

	err = DB.Transaction(func(tx *gorm.DB) error {
		var versions []models.PortfolioAllocationVersion
		if err := tx.Where("portfolio_id = ?", portfolio.ID).Find(&versions).Error; err != nil {
			return err
		}
		for _, version := range versions {
			if err := tx.Where("allocation_version_id = ?", version.ID).
				Delete(&models.PortfolioAllocation{}).Error; err != nil {
				return err
			}
		}
		if err := tx.Where("portfolio_id = ?", portfolio.ID).
			Delete(&models.PortfolioAllocationVersion{}).Error; err != nil {
			return err
		}
		if err := tx.Where("portfolio_id = ?", portfolio.ID).
			Delete(&models.PortfolioAssignment{}).Error; err != nil {
			return err
		}
		if err := tx.Where("portfolio_id = ?", portfolio.ID).
			Delete(&models.IPSMandate{}).Error; err != nil {
			return err
		}
		return tx.Where("id = ?", portfolio.ID).Delete(&models.Portfolio{}).Error
	})
	if err != nil {
		return err
	}

	RecordAudit(actor, AuditModulePortfolios, "Deleted portfolio", portfolio.ID,
		fmt.Sprintf("%s for client %s, which carried no orders or postings", portfolio.Name, portfolio.ClientID))
	return nil
}

// PortfolioAllocationBreakdown is one portfolio's approved orders grouped by
// asset class, each order converted from its own currency to KES before it is
// summed, each slice's share worked out of that portfolio's own live AUM —
// the same shape as the dashboard's book-wide allocation, scoped to a single
// client. It is what the card and detail views draw their pie charts from.
func PortfolioAllocationBreakdown(portfolioID string) ([]AllocationSlice, error) {
	var exists int64
	if err := DB.Model(&models.Portfolio{}).Where("id = ?", portfolioID).Count(&exists).Error; err != nil {
		return nil, err
	}
	if exists == 0 {
		return nil, NotFound("Portfolio not found")
	}

	rows, err := fetchApprovedOrderAmounts(portfolioID)
	if err != nil {
		return nil, err
	}
	rates, err := kesRates()
	if err != nil {
		return nil, err
	}

	slices := assetClassTotals(rows, rates)
	var total float64
	for _, slice := range slices {
		total += slice.Amount
	}
	for i := range slices {
		slices[i].Percent = shareOf(slices[i].Amount, total)
	}
	return slices, nil
}

// AllPortfolioAllocationBreakdowns is PortfolioAllocationBreakdown for every
// portfolio at once, keyed by portfolio id — what the card view's donuts read
// from, in one query rather than one request per card.
func AllPortfolioAllocationBreakdowns() (map[string][]AllocationSlice, error) {
	var portfolioIDs []string
	if err := DB.Model(&models.Portfolio{}).Pluck("id", &portfolioIDs).Error; err != nil {
		return nil, err
	}
	breakdowns := make(map[string][]AllocationSlice, len(portfolioIDs))
	for _, id := range portfolioIDs {
		breakdowns[id] = []AllocationSlice{}
	}

	rows, err := fetchApprovedOrderAmounts("")
	if err != nil {
		return nil, err
	}
	rates, err := kesRates()
	if err != nil {
		return nil, err
	}

	byPortfolio := map[string][]approvedOrderAmount{}
	for _, row := range rows {
		byPortfolio[row.PortfolioID] = append(byPortfolio[row.PortfolioID], row)
	}
	for portfolioID, portfolioRows := range byPortfolio {
		slices := assetClassTotals(portfolioRows, rates)
		var total float64
		for _, slice := range slices {
			total += slice.Amount
		}
		for i := range slices {
			slices[i].Percent = shareOf(slices[i].Amount, total)
		}
		breakdowns[portfolioID] = slices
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
