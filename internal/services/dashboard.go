package services

import "fundmanagementbackend/internal/models"

type AllocationSlice struct {
	AssetClass string  `gorm:"column:asset_class" json:"asset_class"`
	Amount     float64 `gorm:"column:amount" json:"amount"`
}

type DashboardSummary struct {
	TotalAUM         float64           `json:"total_aum"`
	CashBalance      float64           `json:"cash_balance"`
	InvestedAmount   float64           `json:"invested_amount"`
	ClientCount      int64             `json:"client_count"`
	ActiveClients    int64             `json:"active_clients"`
	PendingKYC       int64             `json:"pending_kyc"`
	PortfolioCount   int64             `json:"portfolio_count"`
	OpenOrders       int64             `json:"open_orders"`
	PendingApprovals int64             `json:"pending_approvals"`
	Allocation       []AllocationSlice `json:"allocation"`
}

// BuildDashboardSummary aggregates the figures behind the executive dashboard
// from live portfolio, client and order data.
func BuildDashboardSummary() (*DashboardSummary, error) {
	summary := &DashboardSummary{Allocation: []AllocationSlice{}}

	var totals struct {
		AUM  float64 `gorm:"column:aum"`
		Cash float64 `gorm:"column:cash"`
	}
	if err := DB.Model(&models.Portfolio{}).
		Select("COALESCE(SUM(aum), 0) AS aum, COALESCE(SUM(cash_balance), 0) AS cash").
		Scan(&totals).Error; err != nil {
		return nil, err
	}
	summary.TotalAUM = totals.AUM
	summary.CashBalance = totals.Cash
	summary.InvestedAmount = totals.AUM - totals.Cash

	if err := DB.Model(&models.ClientProfile{}).Count(&summary.ClientCount).Error; err != nil {
		return nil, err
	}
	if err := DB.Model(&models.ClientProfile{}).Where("onboarding_status = ?", "ACTIVE").
		Count(&summary.ActiveClients).Error; err != nil {
		return nil, err
	}
	if err := DB.Model(&models.ClientProfile{}).Where("onboarding_status = ?", "PENDING").
		Count(&summary.PendingKYC).Error; err != nil {
		return nil, err
	}
	if err := DB.Model(&models.Portfolio{}).Count(&summary.PortfolioCount).Error; err != nil {
		return nil, err
	}
	if err := DB.Model(&models.Order{}).
		Where("status IN ?", []string{OrderPendingApproval, OrderChecked}).
		Count(&summary.OpenOrders).Error; err != nil {
		return nil, err
	}
	if err := DB.Model(&models.ApprovalRequest{}).
		Where("stage IN ?", []string{StageChecker, StageApprover}).
		Count(&summary.PendingApprovals).Error; err != nil {
		return nil, err
	}

	if err := DB.Model(&models.Order{}).
		Select("COALESCE(NULLIF(asset_class, ''), 'Unclassified') AS asset_class, COALESCE(SUM(amount), 0) AS amount").
		Where("status = ?", OrderApproved).
		Group("asset_class").
		Order("amount DESC").
		Scan(&summary.Allocation).Error; err != nil {
		return nil, err
	}

	return summary, nil
}
