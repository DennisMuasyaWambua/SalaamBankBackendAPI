package services

import (
	"fmt"
	"sort"
	"strconv"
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
	clientPct := fixedDepositShareAt(specialFundBaseSharePct(*order), parseShareChanges(order.Details[detailShareChanges]), date[:7])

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

/* ---- Renegotiating a fund's own client/bank split ---- */

// specialFundBaseSharePct is the split a fund divides its profit on before
// any dated change — the asset class's own approved default as of the month
// it was placed, overridden by the fund's own flat client_share_pct where
// one is on file. Pass this to fixedDepositShareAt with the fund's own
// ShareChanges to read what is actually in force on a given date.
func specialFundBaseSharePct(order models.Order) float64 {
	clientPct := DefaultClientSharePct
	if configured := configuredClientSharePctFor("Special Fund", order.PlacementDate); configured != nil {
		clientPct = *configured
	}
	if raw := strings.TrimSpace(order.Details[detailClientSharePct]); raw != "" {
		if value, err := strconv.ParseFloat(strings.TrimSuffix(raw, "%"), 64); err == nil && value >= 0 && value <= 100 {
			clientPct = value
		}
	}
	return clientPct
}

// SpecialFundTerms is what a fund currently divides its profit on — the
// base split and any dated renegotiation of it, the same shape a fixed
// deposit's own terms carry their ShareChanges in.
type SpecialFundTerms struct {
	ClientSharePct float64                        `json:"client_share_pct"`
	ShareChanges   []PrivateFinancingShareChange `json:"share_changes"`
}

// SpecialFundTermsFor reads what a fund currently divides its profit on —
// the figure the next distribution would apply, and every dated change on
// file.
func SpecialFundTermsFor(orderID string) (*SpecialFundTerms, error) {
	order, err := requireSpecialFund(orderID)
	if err != nil {
		return nil, err
	}
	return &SpecialFundTerms{
		ClientSharePct: specialFundBaseSharePct(*order),
		ShareChanges:   parseShareChanges(order.Details[detailShareChanges]),
	}, nil
}

// requireSpecialFund loads an order and checks it is a special fund — the
// one class a distribution split renegotiation applies to.
func requireSpecialFund(orderID string) (*models.Order, error) {
	order, err := getOrder(orderID)
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(order.AssetClass, "special fund") {
		return nil, BadRequest("Only a special fund carries a distribution split to renegotiate this way")
	}
	return order, nil
}

// AddSpecialFundShareChange renegotiates a fund's own client/bank split from
// the month named onward — the same dated-change pattern a fixed deposit's
// own split and a sukuk holding's coupon split use. A distribution already
// recorded keeps the split it was posted on; only one dated from this
// change's month onward reads the new figure.
func AddSpecialFundShareChange(actor *models.User, orderID, effectiveFrom string, clientSharePct float64) (*models.Order, error) {
	order, err := requireSpecialFund(orderID)
	if err != nil {
		return nil, err
	}
	if clientSharePct < 0 || clientSharePct > 100 {
		return nil, BadRequest("The client's share must be between 0 and 100 per cent")
	}
	if order.Status != OrderApproved {
		return nil, Conflict("This fund is not open, so its split no longer decides anything")
	}

	month, err := resolveShareChangeMonth(effectiveFrom)
	if err != nil {
		return nil, err
	}

	existing := parseShareChanges(order.Details[detailShareChanges])
	changes := make([]PrivateFinancingShareChange, 0, len(existing)+1)
	for _, change := range existing {
		if change.EffectiveFrom != month {
			changes = append(changes, change)
		}
	}
	changes = append(changes, PrivateFinancingShareChange{
		EffectiveFrom:  month,
		ClientSharePct: round2(clientSharePct),
		FirmSharePct:   round2(100 - clientSharePct),
	})
	sort.SliceStable(changes, func(i, j int) bool {
		return changes[i].EffectiveFrom < changes[j].EffectiveFrom
	})

	details := order.Details
	if details == nil {
		details = models.OrderDetails{}
	}
	details[detailShareChanges] = encodeShareChanges(changes)

	if err := DB.Model(&models.Order{}).Where("id = ?", order.ID).
		Update("details", details).Error; err != nil {
		return nil, err
	}
	order.Details = details

	previous := fixedDepositShareAt(specialFundBaseSharePct(*order), existing, month)

	RecordOrderAudit(actor, "Renegotiated special fund split", order.ID, placementLabel(*order),
		fmt.Sprintf("client share %.2f%% → %.2f%%, effective %s; distributions recorded before then keep their original split",
			previous, round2(clientSharePct), month))
	return order, nil
}

// RemoveSpecialFundShareChange drops one dated split change, reverting that
// month onward to whatever split was in force immediately before it.
func RemoveSpecialFundShareChange(actor *models.User, orderID, month string) (*models.Order, error) {
	order, err := requireSpecialFund(orderID)
	if err != nil {
		return nil, err
	}

	existing := parseShareChanges(order.Details[detailShareChanges])
	changes := make([]PrivateFinancingShareChange, 0, len(existing))
	removed := false
	for _, change := range existing {
		if change.EffectiveFrom == month {
			removed = true
			continue
		}
		changes = append(changes, change)
	}
	if !removed {
		return nil, NotFound("No split change is on file for that month")
	}

	details := order.Details
	if details == nil {
		details = models.OrderDetails{}
	}
	details[detailShareChanges] = encodeShareChanges(changes)

	if err := DB.Model(&models.Order{}).Where("id = ?", order.ID).
		Update("details", details).Error; err != nil {
		return nil, err
	}
	order.Details = details

	RecordOrderAudit(actor, "Removed a special fund split change", order.ID, placementLabel(*order),
		fmt.Sprintf("the %s change; that month onward now reverts to the split in force before it", month))
	return order, nil
}
