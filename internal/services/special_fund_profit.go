package services

import (
	"fmt"
	"strings"

	"fundmanagementbackend/internal/models"

	"gorm.io/gorm"
)

// Recognising a special fund's income.
//
// Every other asset class this file's siblings cover earns against a
// schedule the firm itself strikes — a deposit's rate, a sukuk's coupon, a
// facility's repayment terms — so the amount due can be computed ahead of
// being collected. A special fund (Mansa X, a private equity or
// infrastructure fund) pays over whatever the fund manager actually
// distributes, on terms this firm does not set; order_capture.go's own
// "expected_profit" field is a hint captured at subscription, never a
// formula to project future income from. So there is no schedule here,
// only a single action: record what a distribution actually paid, the
// same way DistributeProfit (ledger_accruals.go) reads a security's own
// payment advice rather than recomputing it from the terms. The whole
// advised amount is gross income — once it clears the same tax, custody
// fee and firm-share division every other class's profit does (see
// accrualLegsFor), which is what keeps this line commensurable with the
// rest of the income statement rather than a bare cash figure.

// RecordSpecialFundDistributionInput is what the desk is told when a
// distribution lands.
type RecordSpecialFundDistributionInput struct {
	// The gross amount the fund manager actually paid over, in the order's
	// own currency.
	Amount float64 `json:"amount"`
	Date   string  `json:"date"`
	Notes  string  `json:"notes"`
}

// SpecialFundDistributionResult is what one distribution came to, divided
// the same way every other asset class's profit is.
type SpecialFundDistributionResult struct {
	OrderID string                `json:"order_id"`
	Date    string                `json:"date"`
	Figures ProfitScheduleFigures `json:"figures"`
}

// RecordSpecialFundDistribution posts one special fund distribution: the
// accrual (income recognised, tax and custody fee carved off it, the
// firm's own share) and the cash leg that clears it, together, the same
// two-step shape every other class's profit runs on.
func RecordSpecialFundDistribution(actor *models.User, orderID string,
	input RecordSpecialFundDistributionInput) (*SpecialFundDistributionResult, error) {

	order, err := getOrder(orderID)
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(order.AssetClass, "special fund") {
		return nil, BadRequest("Only a special fund takes a distribution")
	}
	if order.Status != OrderApproved {
		return nil, Conflict("This special fund is not open, so there is nothing to distribute")
	}
	if input.Amount <= 0 {
		return nil, BadRequest("The amount distributed must be greater than zero")
	}
	date, err := requiredDate(input.Date)
	if err != nil {
		return nil, err
	}

	var portfolio models.Portfolio
	if err := DB.Select("client_id").Where("id = ?", order.PortfolioID).First(&portfolio).Error; err != nil {
		return nil, err
	}

	terms := defaultProfitScheduleTerms(order.Currency, "")
	clientPct := terms.ClientSharePct
	if configured := configuredClientSharePctFor("Special Fund", order.PlacementDate); configured != nil {
		clientPct = *configured
	}

	gross := round2(input.Amount)
	wht := round2(gross * terms.WithholdingTaxPct / 100)
	finalWHT := round2(gross * terms.FinalWithholdingTaxPct / 100)
	// Struck on what this distribution itself paid: there is no month to
	// strike a principal-twelfth custody fee on, since a special fund
	// distributes episodically rather than on a schedule the firm sets.
	fee := round2(gross * terms.CustodyFeePct / 100)
	expenses := round2(wht + finalWHT + fee)
	net := round2(gross - expenses)
	clientShare := round2(net * clientPct / 100)
	receivable := round2(gross - wht)

	figures := ProfitScheduleFigures{
		GrossProfit: gross, WithholdingTax: wht, FinalWithholdingTax: finalWHT, CustodyFee: fee,
		AmountReceivable: receivable, TotalExpenses: expenses, NetDistributable: net,
		ClientShare: clientShare, FirmShare: round2(net - clientShare),
	}

	label := placementLabel(*order)
	narration := fmt.Sprintf("Distribution received on %s", label)
	if err := DB.Transaction(func(tx *gorm.DB) error {
		legs := accrualLegsFor(order.AssetClass, figures, label, "")
		if err := postAccrualLegs(tx, actor.ID, order.PortfolioID, portfolio.ClientID, order.ID,
			date, order.Currency, legs); err != nil {
			return err
		}
		if err := recordProfitReceivedJournal(tx, actor.ID, order.PortfolioID, portfolio.ClientID, order.ID,
			date, receivable, order.Currency, narration); err != nil {
			return err
		}
		if err := creditPortfolioCash(tx, actor, order.PortfolioID, receivable, order.Currency, narration); err != nil {
			return err
		}
		return tx.Model(&models.Order{}).Where("id = ?", order.ID).
			Update("profit_received_to_date", gorm.Expr("profit_received_to_date + ?", receivable)).Error
	}); err != nil {
		return nil, err
	}

	notes := ""
	if trimmed := strings.TrimSpace(input.Notes); trimmed != "" {
		notes = " — " + trimmed
	}
	RecordAudit(actor, AuditModuleOrders, "Recorded special fund distribution", label,
		fmt.Sprintf("%.2f %s gross, %.2f client share%s", gross, order.Currency, clientShare, notes))

	return &SpecialFundDistributionResult{OrderID: order.ID, Date: date, Figures: figures}, nil
}
