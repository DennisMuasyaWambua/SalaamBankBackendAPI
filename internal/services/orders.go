package services

import (
	"context"
	"errors"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Order lifecycle. An order executes on capture; the checker/approver stages
// remain only for one raised before that changed.
const (
	OrderPendingApproval = "PENDING_APPROVAL"
	OrderChecked         = "CHECKED"
	OrderApproved        = "APPROVED"
	OrderRejected        = "REJECTED"
)

// Approval stages mirror the order lifecycle on the approvals queue.
const (
	StageChecker  = "CHECKER"
	StageApprover = "APPROVER"
	StageApproved = "APPROVED"
	StageRejected = "REJECTED"
)

const ModuleOrder = "ORDER"

var validSides = map[string]bool{"BUY": true, "SELL": true, "PLACE": true}

// OrderSummary joins the order to the names the execution blotter displays.
type OrderSummary struct {
	models.Order
	PortfolioName string                  `json:"portfolio_name"`
	MakerName     string                  `json:"maker_name"`
	Approval      *models.ApprovalRequest `json:"approval"`
	Documents     int64                   `json:"documents"`
}

const fixedDepositAssetClass = "Fixed Deposit"

// FixedDepositOrderView is one fixed-deposit placement on a portfolio, with
// the current month's gross profit worked out against it — nil when the
// order carries no placement date to run the calculation from, so a caller
// can tell "nothing to compute from" apart from a genuine zero.
type FixedDepositOrderView struct {
	models.Order
	MonthlyGrossProfit *float64 `json:"monthly_gross_profit"`
}

// fixedDepositOrderViews narrows a portfolio's orders to its fixed-deposit
// placements — a rejected one was never actually placed, so it is left out —
// each carrying this month's gross profit.
func fixedDepositOrderViews(orders []models.Order, asOf time.Time) []FixedDepositOrderView {
	views := make([]FixedDepositOrderView, 0, len(orders))
	for _, order := range orders {
		if !strings.EqualFold(order.AssetClass, fixedDepositAssetClass) || order.Status == OrderRejected {
			continue
		}
		views = append(views, FixedDepositOrderView{
			Order:              order,
			MonthlyGrossProfit: fixedDepositMonthlyGrossProfit(order, asOf),
		})
	}
	return views
}

// fixedDepositMonthlyGrossProfit: principal × annual profit rate × a flat 30
// days / the currency's day-count basis — Act/360 for a USD placement,
// Act/365 for KES (and everything else, since the desk has named no other
// convention). The rate is taken to two decimal places, matching how it is
// shown on screen, so the figure here is exactly what a reader would get
// working it out by hand from what they see.
//
// Returns nil, not zero, when the order has no placement date to run the
// calculation from — an order raised before that field was required carries
// none. Returns zero for a deposit not yet placed, or already matured, as of
// asOf — it earns nothing outside its own term.
func fixedDepositMonthlyGrossProfit(order models.Order, asOf time.Time) *float64 {
	if order.PlacementDate == nil {
		return nil
	}
	placement, err := time.Parse(dateLayout, normaliseDate(*order.PlacementDate))
	if err != nil {
		return nil
	}
	if placement.After(asOf) {
		zero := 0.0
		return &zero
	}
	if order.MaturityDate != nil {
		if maturity, err := time.Parse(dateLayout, normaliseDate(*order.MaturityDate)); err == nil && maturity.Before(asOf) {
			zero := 0.0
			return &zero
		}
	}

	const daysPerMonth = 30
	basis := 365.0
	if strings.EqualFold(order.Currency, "USD") {
		basis = 360.0
	}
	rate := round2(order.PriceRate)
	profit := order.Amount * (rate / 100) * daysPerMonth / basis
	return &profit
}

// ListOrders returns the blotter, optionally narrowed to one status or one
// asset class — the private financing screen lists only its own facilities.
func ListOrders(status, assetClass string) ([]OrderSummary, error) {
	query := DB.Model(&models.Order{})
	if status != "" {
		query = query.Where("status = ?", strings.ToUpper(status))
	}
	if assetClass = strings.TrimSpace(assetClass); assetClass != "" {
		query = query.Where("lower(asset_class) = lower(?)", assetClass)
	}

	var orders []models.Order
	if err := query.Order("created_at DESC").Find(&orders).Error; err != nil {
		return nil, err
	}
	if len(orders) == 0 {
		return []OrderSummary{}, nil
	}

	orderIDs := make([]string, 0, len(orders))
	portfolioIDs := make([]string, 0, len(orders))
	makerIDs := make([]int64, 0, len(orders))
	for _, order := range orders {
		orderIDs = append(orderIDs, order.ID)
		portfolioIDs = append(portfolioIDs, order.PortfolioID)
		makerIDs = append(makerIDs, order.MakerID)
	}

	var portfolios []models.Portfolio
	if err := DB.Where("id IN ?", portfolioIDs).Find(&portfolios).Error; err != nil {
		return nil, err
	}
	portfolioNames := make(map[string]string, len(portfolios))
	for _, portfolio := range portfolios {
		portfolioNames[portfolio.ID] = portfolio.Name
	}

	var makers []models.User
	if err := DB.Where("id IN ?", makerIDs).Find(&makers).Error; err != nil {
		return nil, err
	}
	makerNames := make(map[int64]string, len(makers))
	for _, maker := range makers {
		makerNames[maker.ID] = maker.Name
	}

	var approvals []models.ApprovalRequest
	if err := DB.Where("module = ? AND reference_id IN ?", ModuleOrder, orderIDs).
		Find(&approvals).Error; err != nil {
		return nil, err
	}
	approvalsByOrder := make(map[string]models.ApprovalRequest, len(approvals))
	for _, approval := range approvals {
		approvalsByOrder[approval.ReferenceID] = approval
	}

	type documentCount struct {
		OwnerID string
		Count   int64
	}
	var documentCounts []documentCount
	err := DB.Model(&models.Document{}).
		Select("owner_id, count(*) AS count").
		Where("owner_type = ? AND owner_id IN ?", models.DocumentOwnerOrder, orderIDs).
		Group("owner_id").Scan(&documentCounts).Error
	if err != nil {
		return nil, err
	}
	documentsByOrder := make(map[string]int64, len(documentCounts))
	for _, c := range documentCounts {
		documentsByOrder[c.OwnerID] = c.Count
	}

	summaries := make([]OrderSummary, 0, len(orders))
	for _, order := range orders {
		summary := OrderSummary{
			Order:         order,
			PortfolioName: portfolioNames[order.PortfolioID],
			MakerName:     makerNames[order.MakerID],
			Documents:     documentsByOrder[order.ID],
		}
		if approval, found := approvalsByOrder[order.ID]; found {
			summary.Approval = &approval
		}
		summaries = append(summaries, summary)
	}
	return summaries, nil
}

type CreateOrderInput struct {
	PortfolioID  string  `json:"portfolio_id"`
	InstrumentID string  `json:"instrument_id"`
	AssetClass   string  `json:"asset_class"`
	Side         string  `json:"side"`
	Amount       float64 `json:"amount"`
	// What Amount is denominated in; the base currency where it is left out.
	Currency  string  `json:"currency"`
	PriceRate float64 `json:"price_rate"`
	// The date the money is placed. Defaults to today, since an order captured
	// without one is placed as it is captured.
	PlacementDate string `json:"placement_date"`
	MaturityDate  string `json:"maturity_date"`
	Counterparty  string `json:"counterparty"`
	Rationale     string `json:"rationale"`
}

// CreateOrder raises an order and executes it immediately — no separate
// checker or approver is required, and the caller is recorded against all
// three roles on the approval record for the audit trail.
func CreateOrder(actor *models.User, input CreateOrderInput) (*models.Order, error) {
	if _, err := GetPortfolio(input.PortfolioID); err != nil {
		return nil, err
	}
	if strings.TrimSpace(input.InstrumentID) == "" {
		return nil, BadRequest("Instrument is required")
	}

	side := strings.ToUpper(strings.TrimSpace(input.Side))
	if !validSides[side] {
		return nil, BadRequest("Side must be BUY, SELL or PLACE")
	}
	if input.Amount <= 0 {
		return nil, BadRequest("Amount must be greater than zero")
	}

	maturityDate, err := optionalDate(input.MaturityDate)
	if err != nil {
		return nil, err
	}
	placementDate, err := optionalDate(input.PlacementDate)
	if err != nil {
		return nil, err
	}
	if placementDate == nil {
		today := time.Now().Format(dateLayout)
		placementDate = &today
	}
	// A placement cannot mature before the day it is placed.
	if maturityDate != nil && *maturityDate < *placementDate {
		return nil, BadRequest("The maturity date falls before the placement date")
	}

	currency, err := orderCurrency(input.Currency)
	if err != nil {
		return nil, err
	}

	now := time.Now()
	order := models.Order{
		ID:            uuid.NewString(),
		PortfolioID:   input.PortfolioID,
		InstrumentID:  strings.TrimSpace(input.InstrumentID),
		AssetClass:    strings.TrimSpace(input.AssetClass),
		Side:          side,
		Amount:        input.Amount,
		Currency:      currency,
		PriceRate:     input.PriceRate,
		PlacementDate: placementDate,
		MaturityDate:  maturityDate,
		Counterparty:  strings.TrimSpace(input.Counterparty),
		Rationale:     strings.TrimSpace(input.Rationale),
		Status:        OrderApproved,
		MakerID:       actor.ID,
		CreatedAt:     now,
	}

	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Omit("Approval").Create(&order).Error; err != nil {
			return err
		}
		approval := models.ApprovalRequest{
			ID:          uuid.NewString(),
			ReferenceID: order.ID,
			Module:      ModuleOrder,
			Stage:       StageApproved,
			CheckerID:   &actor.ID,
			ApproverID:  &actor.ID,
			ApprovedAt:  &now,
		}
		return tx.Create(&approval).Error
	})
	if err != nil {
		return nil, err
	}

	return &order, nil
}

// CheckOrder records the check — kept for an order still sitting in the
// legacy PENDING_APPROVAL stage. No separation is enforced any more: the
// maker may check their own order.
func CheckOrder(actor *models.User, orderID string) (*models.ApprovalRequest, error) {
	_, approval, err := loadOrderApproval(orderID)
	if err != nil {
		return nil, err
	}

	if approval.Stage != StageChecker {
		return nil, Conflict("This order is not awaiting a checker")
	}

	approval.CheckerID = &actor.ID
	approval.Stage = StageApprover

	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Save(approval).Error; err != nil {
			return err
		}
		return tx.Model(&models.Order{}).Where("id = ?", orderID).
			Update("status", OrderChecked).Error
	})
	if err != nil {
		return nil, err
	}

	return approval, nil
}

// ApproveOrder is the final authority — kept for an order still sitting in
// the legacy CHECKED stage. No separation is enforced any more.
func ApproveOrder(actor *models.User, orderID string) (*models.ApprovalRequest, error) {
	_, approval, err := loadOrderApproval(orderID)
	if err != nil {
		return nil, err
	}

	if approval.Stage != StageApprover {
		return nil, Conflict("This order has not been checked yet")
	}

	now := time.Now()
	approval.ApproverID = &actor.ID
	approval.ApprovedAt = &now
	approval.Stage = StageApproved

	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Save(approval).Error; err != nil {
			return err
		}
		return tx.Model(&models.Order{}).Where("id = ?", orderID).
			Update("status", OrderApproved).Error
	})
	if err != nil {
		return nil, err
	}

	return approval, nil
}

// RejectOrder can be exercised by anyone, the maker included.
func RejectOrder(actor *models.User, orderID string) (*models.ApprovalRequest, error) {
	_, approval, err := loadOrderApproval(orderID)
	if err != nil {
		return nil, err
	}

	if approval.Stage == StageApproved || approval.Stage == StageRejected {
		return nil, Conflict("This order has already been decided")
	}

	approval.Stage = StageRejected

	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Save(approval).Error; err != nil {
			return err
		}
		return tx.Model(&models.Order{}).Where("id = ?", orderID).
			Update("status", OrderRejected).Error
	})
	if err != nil {
		return nil, err
	}

	return approval, nil
}

// DeleteOrder removes an order raised in error — a test entry, a duplicate,
// one keyed against the wrong portfolio.
//
// Refused once the ledger has posted anything against it: a Transaction
// carries OrderID for exactly this reason, so investment accounting can show
// profit received per trade, and deleting the order out from under a posted
// transaction would orphan it. An order with a posting is rejected instead,
// which leaves the record in place; one with nothing posted is gone
// entirely, its own documents and approval request going with it.
func DeleteOrder(ctx context.Context, actor *models.User, orderID string) error {
	order, err := getOrder(orderID)
	if err != nil {
		return err
	}

	var postings int64
	if err := DB.Model(&models.Transaction{}).Where("order_id = ?", order.ID).
		Count(&postings).Error; err != nil {
		return err
	}
	if postings > 0 {
		return Conflict("This order has money posted against it in the ledger. Reject it instead; an order with a posting is never deleted.")
	}

	docs, err := ListOrderDocuments(order.ID)
	if err != nil {
		return err
	}
	for _, doc := range docs {
		if err := DeleteOrderDocument(ctx, actor, order.ID, doc.ID); err != nil {
			return err
		}
	}

	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("module = ? AND reference_id = ?", ModuleOrder, order.ID).
			Delete(&models.ApprovalRequest{}).Error; err != nil {
			return err
		}
		return tx.Delete(&models.Order{}, "id = ?", order.ID).Error
	})
	if err != nil {
		return err
	}

	reference := order.Counterparty
	if reference == "" {
		reference = order.InstrumentID
	}
	RecordAudit(actor, AuditModuleOrders, "Deleted order", reference, "")
	return nil
}

// ListApprovals returns the outstanding approval queue across modules.
func ListApprovals(includeDecided bool) ([]models.ApprovalRequest, error) {
	query := DB.Order("id")
	if !includeDecided {
		query = query.Where("stage IN ?", []string{StageChecker, StageApprover})
	}

	var approvals []models.ApprovalRequest
	if err := query.Find(&approvals).Error; err != nil {
		return nil, err
	}
	return approvals, nil
}

func loadOrderApproval(orderID string) (*models.Order, *models.ApprovalRequest, error) {
	var order models.Order
	if err := DB.Where("id = ?", orderID).First(&order).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, NotFound("Order not found")
		}
		return nil, nil, err
	}

	var approval models.ApprovalRequest
	err := DB.Where("module = ? AND reference_id = ?", ModuleOrder, orderID).First(&approval).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil, NotFound("No approval is open for this order")
		}
		return nil, nil, err
	}

	return &order, &approval, nil
}

// orderCurrency settles what an order's amount is denominated in. The set is
// the one the rest of the platform prices in, so a holding keyed off an order
// can be valued against the same rate table.
func orderCurrency(value string) (string, error) {
	currency := strings.ToUpper(strings.TrimSpace(value))
	if currency == "" {
		return "KES", nil
	}
	for _, known := range []string{"KES", "USD", "GBP", "EUR"} {
		if currency == known {
			return currency, nil
		}
	}
	return "", BadRequest("Currency must be one of KES, USD, GBP or EUR")
}
