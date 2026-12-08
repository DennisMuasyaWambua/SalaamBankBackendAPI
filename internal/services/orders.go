package services

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Order lifecycle. An order executes on capture; the checker/approver stages
// remain only for one raised before that changed. RolledOver and Liquidated
// are terminal outcomes a fixed-deposit placement reaches once its term is
// dealt with — the first replaced by a successor order, the second cashed
// out with nothing to replace it. Both drop out of every AUM and invested
// figure the same way Rejected does, being no longer Approved.
const (
	OrderPendingApproval = "PENDING_APPROVAL"
	OrderChecked         = "CHECKED"
	OrderApproved        = "APPROVED"
	OrderRejected        = "REJECTED"
	OrderRolledOver      = "ROLLED_OVER"
	OrderLiquidated      = "LIQUIDATED"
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
	// The order's own amount converted to KES at today's published rate — the
	// same conversion every other total in the app uses (see aum.go) — so the
	// blotter can be shown in any currency the reader switches to, not just
	// the one each order happened to be placed in.
	AmountKES float64 `json:"amount_kes"`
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
// placements — a rejected one was never actually placed, so it is left out,
// but a rolled-over or liquidated one stays, its own term having genuinely
// run — each carrying this month's gross profit.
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
// none. Returns zero for a deposit not yet placed, already matured as of
// asOf, or already rolled over or liquidated — none of those earns anything
// from now on.
func fixedDepositMonthlyGrossProfit(order models.Order, asOf time.Time) *float64 {
	if order.PlacementDate == nil {
		return nil
	}
	if order.Status != OrderApproved {
		zero := 0.0
		return &zero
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

	// Most recently placed first. A blotter is read from the newest placement
	// down, and the date that matters is when the money went out, not when
	// someone got round to keying it; an order with no placement date yet
	// falls back to when it was captured.
	var orders []models.Order
	if err := query.Order("placement_date DESC NULLS LAST, created_at DESC").Find(&orders).Error; err != nil {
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

	rates, err := kesRates()
	if err != nil {
		return nil, err
	}

	summaries := make([]OrderSummary, 0, len(orders))
	for _, order := range orders {
		summary := OrderSummary{
			Order:         order,
			PortfolioName: portfolioNames[order.PortfolioID],
			MakerName:     makerNames[order.MakerID],
			Documents:     documentsByOrder[order.ID],
			AmountKES:     round2(toUSD(order.Amount, order.Currency, rates)),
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
	// An explicit ledger account to post the principal to, overriding the
	// asset class's own automatic resolution. Blank — the ordinary case —
	// leaves it to resolve itself exactly as it always has.
	AccountCode string `json:"account_code"`
	// The asset class's own terms, keyed as its capture spec names them.
	// Anything the spec does not name is dropped; see order_capture.go.
	Details map[string]string `json:"details"`
}

// buildOrder validates an order's own terms and returns the row ready to
// insert, not yet written — shared by a fresh capture and the second leg of
// a rollover, so both are held to exactly the same rules.
func buildOrder(actor *models.User, portfolioID string, input CreateOrderInput) (*models.Order, error) {
	if _, err := GetPortfolio(portfolioID); err != nil {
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

	details, err := normaliseOrderDetails(input.AssetClass, input.Details)
	if err != nil {
		return nil, err
	}

	accountCode, err := resolveOrderAccountCodeOverride(input.AccountCode)
	if err != nil {
		return nil, err
	}

	order := &models.Order{
		ID:            uuid.NewString(),
		PortfolioID:   portfolioID,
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
		AccountCode:   accountCode,
		Details:       details,
		Status:        OrderApproved,
		MakerID:       actor.ID,
		CreatedAt:     time.Now(),
	}
	attachSukukCounterpartPrice(order)
	return order, nil
}

// resolveOrderAccountCodeOverride validates a caller-named ledger account the
// same way a GENERIC opening-balance line is validated — requireAccount
// confirms it is real, active and postable — rather than trusting it on
// faith just because a person typed a code that happens to parse. Blank
// stays blank: an order left to resolve its own account automatically never
// has to name one.
func resolveOrderAccountCodeOverride(raw string) (*string, error) {
	code := strings.ToUpper(strings.TrimSpace(raw))
	if code == "" {
		return nil, nil
	}
	if err := requireAccount(code); err != nil {
		return nil, err
	}
	return &code, nil
}

// insertApprovedOrder writes the order and its already-decided approval
// record together, within a caller-supplied transaction — the maker is
// recorded against all three roles, since no separate checker or approver is
// required any more.
func insertApprovedOrder(tx *gorm.DB, actor *models.User, order *models.Order) error {
	number, err := nextOrderNumber(tx)
	if err != nil {
		return err
	}
	order.OrderNumber = number

	if err := tx.Omit("Approval").Create(order).Error; err != nil {
		return err
	}
	approval := models.ApprovalRequest{
		ID:          uuid.NewString(),
		ReferenceID: order.ID,
		Module:      ModuleOrder,
		Stage:       StageApproved,
		CheckerID:   &actor.ID,
		ApproverID:  &actor.ID,
		ApprovedAt:  &order.CreatedAt,
	}
	return tx.Create(&approval).Error
}

// placementLabel is what a fixed-deposit placement is known by on screen and
// in the audit trail: the counterparty it was placed with, or the instrument
// reference when none was stated.
func placementLabel(order models.Order) string {
	if order.Counterparty != "" {
		return order.Counterparty
	}
	return order.InstrumentID
}

func orderDateLabel(date *string) string {
	if date == nil || strings.TrimSpace(*date) == "" {
		return "unspecified"
	}
	return *date
}

// CreateOrder raises an order and executes it immediately — no separate
// checker or approver is required, and the caller is recorded against all
// three roles on the approval record for the audit trail.
func CreateOrder(actor *models.User, input CreateOrderInput) (*models.Order, error) {
	order, err := buildOrder(actor, input.PortfolioID, input)
	if err != nil {
		return nil, err
	}
	portfolio, err := GetPortfolio(input.PortfolioID)
	if err != nil {
		return nil, err
	}

	if err := DB.Transaction(func(tx *gorm.DB) error {
		if err := insertApprovedOrder(tx, actor, order); err != nil {
			return err
		}
		return recordOrderInvestmentJournal(tx, actor.ID, order, portfolio)
	}); err != nil {
		return nil, err
	}

	RecordOrderAudit(actor, "Created order", order.ID, order.OrderNumber,
		fmt.Sprintf("%.2f %s placed at %.2f%%; starts %s, matures %s",
			order.Amount, order.Currency, order.PriceRate,
			orderDateLabel(order.PlacementDate), orderDateLabel(order.MaturityDate)))
	return order, nil
}

// recordOrderInvestmentJournal posts the cash draw-down an order's own
// approval represents: debit the asset class's own capitalisation account
// (investmentAccount — a BOA-custodied Fixed Deposit capitalises onto its
// own account, the same override resolveAccounts applies for a manual
// capture), credit the portfolio's custody cash account in the order's own
// currency. It is the TxnTypeInvestment posting rule already defined in
// postingRules, raised automatically the instant an order is created
// rather than left to a manual Transaction capture — CreateOrder commits
// the order as fully approved in one step with no separate checker left to
// post it by hand, so the draw-down is posted under that same authority.
//
// Property is never reached here: it is acquired into its own register,
// not through an order (see property.go) — so cash placed into a property
// deal still draws down nothing automatically, the one asset class this
// does not yet cover.
func recordOrderInvestmentJournal(tx *gorm.DB, actorID int64, order *models.Order, portfolio *models.Portfolio) error {
	date := time.Now().Format(dateLayout)
	if order.PlacementDate != nil && strings.TrimSpace(*order.PlacementDate) != "" {
		date = *order.PlacementDate
	}
	narration := fmt.Sprintf("Invested in %s — %s", order.AssetClass, placementLabel(*order))
	return postOrderPrincipalMovement(tx, actorID, order, portfolio, date, narration, false)
}

// recordOrderPrincipalReleasedJournal is recordOrderInvestmentJournal run
// backwards: the principal comes back out of the asset it was capitalised
// into and lands in custody cash, which is what a liquidation actually does
// to the money. The two are deliberately the one function — a release that
// resolved its accounts even slightly differently from the draw-down it
// reverses would strand a balance on whichever account the two disagreed
// about.
//
// A placement that never drew down never releases: everything raised before
// the draw-down existed carries no TxnTypeInvestment posting of its own, and
// crediting cash for one would be inventing money the ledger never saw
// leave. So the release mirrors the draw-down's own existence, not merely
// its arithmetic.
func recordOrderPrincipalReleasedJournal(tx *gorm.DB, actorID int64, order *models.Order,
	portfolio *models.Portfolio, date string) error {

	var drawnDown int64
	if err := tx.Model(&models.Transaction{}).
		Where("order_id = ? AND txn_type = ?", order.ID, models.TxnTypeInvestment).
		Count(&drawnDown).Error; err != nil {
		return err
	}
	if drawnDown == 0 {
		return nil
	}

	narration := fmt.Sprintf("Principal released from %s — %s", order.AssetClass, placementLabel(*order))
	return postOrderPrincipalMovement(tx, actorID, order, portfolio, date, narration, true)
}

// postOrderPrincipalMovement posts a placement's principal moving between
// custody cash and the asset class's own capitalisation account — out of
// cash when it is placed, back into cash when it is released. releasing
// swaps which side each account takes; everything else about the two is the
// same posting, which is the point.
//
// The asset side is investmentAccount's own answer, with the BOA override
// resolveAccounts applies for a manual capture: a BOA-custodied Fixed
// Deposit capitalises onto its own account — unless the order itself names
// an explicit account (AccountCode), which wins over every automatic rule,
// the BOA override included.
func postOrderPrincipalMovement(tx *gorm.DB, actorID int64, order *models.Order,
	portfolio *models.Portfolio, date, narration string, releasing bool) error {

	if round2(order.Amount) <= 0 {
		return nil
	}

	asset := investmentAccount(order.AssetClass)
	if isFixedDepositClass(order.AssetClass) && strings.Contains(strings.ToLower(portfolio.Custodian), "boa") {
		asset = AccFixedDepositsBOA
	}
	if order.AccountCode != nil && strings.TrimSpace(*order.AccountCode) != "" {
		asset = strings.TrimSpace(*order.AccountCode)
	}
	cash, err := cashAccountFor(portfolio.Custodian, order.Currency)
	if err != nil {
		return err
	}
	if err := requireAccount(asset); err != nil {
		return err
	}
	if err := requireAccount(cash); err != nil {
		return err
	}

	debit, credit := asset, cash
	if releasing {
		debit, credit = cash, asset
	}

	fxRate := 1.0
	currency := strings.ToUpper(strings.TrimSpace(order.Currency))
	if currency == "" {
		currency = baseCurrency
	} else if currency != baseCurrency {
		rate, err := holdingExchangeRate(currency, date)
		if err != nil {
			return err
		}
		fxRate = rate
	}

	now := time.Now()
	txn := &models.Transaction{
		ID:            uuid.NewString(),
		Reference:     generateReference(models.TxnTypeInvestment),
		TxnType:       models.TxnTypeInvestment,
		TxnDate:       date,
		PortfolioID:   &order.PortfolioID,
		ClientID:      &portfolio.ClientID,
		OrderID:       &order.ID,
		Currency:      currency,
		Amount:        round2(order.Amount),
		FXRate:        fxRate,
		BaseAmount:    round2(order.Amount * fxRate),
		DebitAccount:  debit,
		CreditAccount: credit,
		Narration:     narration,
		Status:        models.TxnPosted,
		MakerID:       actorID,
		CheckerID:     &actorID,
		PostedAt:      &now,
		CreatedAt:     now,
	}
	if err := tx.Create(txn).Error; err != nil {
		return err
	}
	return writeJournalPair(tx, txn, narration)
}

// OrderDetailFor is one order exactly as it is on file — every field an
// edit form seeds itself from, and UpdateOrder reads and writes.
func OrderDetailFor(orderID string) (*models.Order, error) {
	order, err := getOrder(orderID)
	if err != nil {
		return nil, err
	}
	locked, err := orderTermsLocked(order.ID)
	if err != nil {
		return nil, err
	}
	order.TermsLocked = locked
	return order, nil
}

// orderTermsLocked reports whether anything has ever posted against an
// order — the point past which UpdateOrder refuses to move its financial
// terms. See UpdateOrder's own reasoning.
func orderTermsLocked(orderID string) (bool, error) {
	var postings int64
	if err := DB.Model(&models.Transaction{}).Where("order_id = ?", orderID).
		Count(&postings).Error; err != nil {
		return false, err
	}
	return postings > 0, nil
}

// UpdateOrderInput carries every field CreateOrderInput does over an order
// already on file, except the asset class and side themselves — those name
// what kind of order it is, not its terms, and changing either out from
// under a placement already classified by it would be a different order in
// substance.
type UpdateOrderInput struct {
	PortfolioID   string            `json:"portfolio_id"`
	InstrumentID  string            `json:"instrument_id"`
	Amount        float64           `json:"amount"`
	Currency      string            `json:"currency"`
	PriceRate     float64           `json:"price_rate"`
	PlacementDate string            `json:"placement_date"`
	MaturityDate  string            `json:"maturity_date"`
	Counterparty  string            `json:"counterparty"`
	Rationale     string            `json:"rationale"`
	// An explicit ledger account to post the principal to; see
	// CreateOrderInput.AccountCode. A financial term like the rest of this
	// struct — locked once anything has posted, same as amount or currency.
	AccountCode string            `json:"account_code"`
	Details     map[string]string `json:"details"`
}

// orderFinancialTermsChanged reports whether an edit would move any of the
// figures a posting already struck from the order as it stood: what it was
// placed through, how much, in what currency, at what rate, and on what
// date. Everything else on an order — its own label, who it is placed
// with, when it falls due, the note a desk left on it, the class's own
// detail fields — describes the placement without being frozen into any
// ledger row, and so can still be corrected once money has moved.
func orderFinancialTermsChanged(before models.Order, after updatedOrderTerms) bool {
	beforeAccount := ""
	if before.AccountCode != nil {
		beforeAccount = *before.AccountCode
	}
	return before.PortfolioID != after.PortfolioID ||
		round2(before.Amount) != round2(after.Amount) ||
		before.Currency != after.Currency ||
		before.PriceRate != after.PriceRate ||
		optionalDatePtr(before.PlacementDate) != after.PlacementDate ||
		beforeAccount != after.AccountCode
}

// optionalDatePtr reads a nullable date field back the same way optionalDate
// reads a submitted one: "" for absent, and normalised otherwise — a stored
// date can carry a full RFC3339 timestamp where the request's own has
// already been trimmed to just "2026-11-11" by optionalDate, and the two
// must compare equal when they name the same day regardless of which
// spelling either happens to arrive in.
func optionalDatePtr(date *string) string {
	if date == nil {
		return ""
	}
	return normaliseDate(*date)
}

// updatedOrderTerms is the handful of fields orderFinancialTermsChanged
// actually compares, named rather than passed as a bare models.Order so a
// caller cannot accidentally compare a field this check was never meant to
// gate.
type updatedOrderTerms struct {
	PortfolioID   string
	Amount        float64
	Currency      string
	PriceRate     float64
	PlacementDate string
	AccountCode   string
}

// UpdateOrder corrects an order's own details — the same fields CreateOrder
// captures, minus what names the order rather than describes it.
//
// Once anything has posted against the order, its financial terms — the
// portfolio it was placed through, the amount, the currency, the rate, the
// date it was placed on — can no longer move: a posting already in the
// ledger was struck from those figures, and changing them out from under
// that posting is exactly the history-rewriting this system otherwise
// refuses. The same freeze catches a fixed deposit's or sukuk's own
// withholding tax, custody fee, client share and day-count detail fields —
// see fixedDepositDetailsLocked — since those are struck into every ledger
// row just as surely as the rate is, even though they live in Details
// rather than their own column. Everything else — the instrument's own
// label, who it is placed with, when it falls due, the rationale on file,
// every other class's own detail fields — is never struck into a ledger
// row, so correcting a typo in any of them is unaffected by whether money
// has moved. A dated rate or split change corrects the rate or the split
// *going forward* instead, without that risk.
//
// Allowed on a liquidated placement too, for the same reason: liquidation
// always has postings against it, so orderTermsLocked already freezes its
// financial terms below — only the non-financial fields move.
//
// Refused outright once the order has been rolled over into a successor:
// at that point it is no longer the record of an open placement at all, and
// nothing on it — financial or otherwise — is this order's own to correct
// any more.
func UpdateOrder(actor *models.User, orderID string, input UpdateOrderInput) (*models.Order, error) {
	order, err := getOrder(orderID)
	if err != nil {
		return nil, err
	}
	if order.Status != OrderApproved && order.Status != OrderLiquidated {
		return nil, Conflict("Only an open or liquidated order's own terms can be corrected this way")
	}

	locked, err := orderTermsLocked(order.ID)
	if err != nil {
		return nil, err
	}

	var successors int64
	if err := DB.Model(&models.Order{}).Where("rollover_of_id = ?", order.ID).
		Count(&successors).Error; err != nil {
		return nil, err
	}
	if successors > 0 {
		return nil, Conflict("This placement was rolled over into another placement, so its own terms can no longer move.")
	}

	portfolioID := order.PortfolioID
	if chosen := strings.TrimSpace(input.PortfolioID); chosen != "" {
		if _, err := GetPortfolio(chosen); err != nil {
			return nil, err
		}
		portfolioID = chosen
	}
	instrumentID := strings.TrimSpace(input.InstrumentID)
	if instrumentID == "" {
		return nil, BadRequest("The instrument is required")
	}
	if input.Amount <= 0 {
		return nil, BadRequest("Amount must be greater than zero")
	}
	currency, err := orderCurrency(input.Currency)
	if err != nil {
		return nil, err
	}
	placementDate, err := optionalDate(input.PlacementDate)
	if err != nil {
		return nil, err
	}
	if placementDate == nil {
		return nil, BadRequest("The placement date is required")
	}
	maturityDate, err := optionalDate(input.MaturityDate)
	if err != nil {
		return nil, err
	}
	if maturityDate != nil && *maturityDate < *placementDate {
		return nil, BadRequest("The maturity date falls before the placement date")
	}
	details, err := normaliseOrderDetails(order.AssetClass, input.Details)
	if err != nil {
		return nil, err
	}
	accountCode, err := resolveOrderAccountCodeOverride(input.AccountCode)
	if err != nil {
		return nil, err
	}
	accountCodeValue := ""
	if accountCode != nil {
		accountCodeValue = *accountCode
	}

	if locked {
		requested := updatedOrderTerms{
			PortfolioID: portfolioID, Amount: input.Amount, Currency: currency,
			PriceRate: input.PriceRate, PlacementDate: optionalDatePtr(placementDate),
			AccountCode: accountCodeValue,
		}
		if orderFinancialTermsChanged(*order, requested) {
			return nil, Conflict("This order has money posted against it in the ledger, so its amount, " +
				"currency, rate, placement date, ledger account and portfolio can no longer move. The " +
				"instrument label, counterparty, maturity date, rationale and the class's own detail fields " +
				"can still be corrected — leave the rest as it stood, or use a dated rate or split change for the rate.")
		}
		if fixedDepositDetailsLocked(order.AssetClass, order.Details, details) {
			return nil, Conflict("This placement has money posted against it in the ledger, so its withholding " +
				"tax, custody fee, client share and day-count terms can no longer move — the schedule would " +
				"recompute every past month at the new figure without the ledger ever catching up to it. Use a " +
				"dated split change to move the split going forward, or raise a correction with Finance if the " +
				"figure was wrong from the start.")
		}
	}

	before := fmt.Sprintf("%s %.2f %s", placementLabel(*order), order.Amount, order.Currency)

	updated := *order
	updated.PortfolioID = portfolioID
	updated.InstrumentID = instrumentID
	updated.Amount = round2(input.Amount)
	updated.Currency = currency
	updated.PriceRate = input.PriceRate
	updated.PlacementDate = placementDate
	updated.MaturityDate = maturityDate
	updated.Counterparty = strings.TrimSpace(input.Counterparty)
	updated.Rationale = strings.TrimSpace(input.Rationale)
	updated.AccountCode = accountCode
	updated.Details = details
	// The one asset-class-derived figure a capture also sets, kept in step
	// with whatever the edit just changed — see attachSukukCounterpartPrice.
	attachSukukCounterpartPrice(&updated)

	if err := DB.Model(&models.Order{}).Where("id = ?", order.ID).Updates(map[string]any{
		"portfolio_id":   updated.PortfolioID,
		"instrument_id":  updated.InstrumentID,
		"amount":         updated.Amount,
		"currency":       updated.Currency,
		"price_rate":     updated.PriceRate,
		"placement_date": updated.PlacementDate,
		"maturity_date":  updated.MaturityDate,
		"counterparty":   updated.Counterparty,
		"rationale":      updated.Rationale,
		"account_code":   updated.AccountCode,
		"details":        updated.Details,
	}).Error; err != nil {
		return nil, err
	}

	result, err := getOrder(order.ID)
	if err != nil {
		return nil, err
	}

	RecordOrderAudit(actor, "Edited order", result.ID, result.OrderNumber,
		before+" → "+fmt.Sprintf("%s %.2f %s", placementLabel(*result), result.Amount, result.Currency))
	return result, nil
}

// FixedDepositPlacementActivity returns the exact-id audit events for one
// placement and every placement connected to it by rollover.
func FixedDepositPlacementActivity(orderID string) ([]models.AuditLog, error) {
	order, err := getOrder(orderID)
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(order.AssetClass, fixedDepositAssetClass) {
		return nil, BadRequest("Activity history is only available for fixed deposit placements")
	}

	var portfolioOrders []models.Order
	if err := DB.Where("portfolio_id = ? AND lower(asset_class) = lower(?)",
		order.PortfolioID, fixedDepositAssetClass).
		Order("created_at ASC").Find(&portfolioOrders).Error; err != nil {
		return nil, err
	}
	byID := make(map[string]models.Order, len(portfolioOrders))
	children := make(map[string][]string, len(portfolioOrders))
	for _, candidate := range portfolioOrders {
		byID[candidate.ID] = candidate
		if candidate.RolloverOfID != nil {
			children[*candidate.RolloverOfID] = append(children[*candidate.RolloverOfID], candidate.ID)
		}
	}

	lineage := make([]string, 0, len(portfolioOrders))
	visited := map[string]bool{}
	queue := []string{order.ID}
	for len(queue) > 0 {
		currentID := queue[0]
		queue = queue[1:]
		if visited[currentID] {
			continue
		}
		visited[currentID] = true
		lineage = append(lineage, currentID)

		current, exists := byID[currentID]
		if !exists {
			continue
		}
		if current.RolloverOfID != nil {
			queue = append(queue, *current.RolloverOfID)
		}
		queue = append(queue, children[currentID]...)
	}

	var events []models.AuditLog
	if err := DB.Where("module = ? AND entity_id IN ?", AuditModuleOrders, lineage).
		Order("created_at ASC").Find(&events).Error; err != nil {
		return nil, err
	}
	if events == nil {
		events = []models.AuditLog{}
	}
	return events, nil
}

// RolloverInput is the successor placement's own terms — everything but the
// portfolio, asset class and side, which it takes from the placement it is
// replacing.
type RolloverInput struct {
	InstrumentID  string  `json:"instrument_id"`
	Amount        float64 `json:"amount"`
	Currency      string  `json:"currency"`
	PriceRate     float64 `json:"price_rate"`
	PlacementDate string  `json:"placement_date"`
	MaturityDate  string  `json:"maturity_date"`
	Counterparty  string  `json:"counterparty"`
	Rationale     string  `json:"rationale"`
	// The successor's own class-specific terms. Left out, the matured
	// placement's are carried forward — a rollover usually keeps the same
	// bank and settlement account, and re-keying them would invite a typo.
	Details map[string]string `json:"details"`
}

// RolloverOrder closes out a fixed-deposit placement and raises its
// successor in the same transaction, the new order's RolloverOfID carrying
// the link between the two forward. The matured placement's own figures are
// left exactly as they were; only its status changes, so what it actually
// earned over its own term is never rewritten.
func RolloverOrder(actor *models.User, orderID string, input RolloverInput) (*models.Order, error) {
	order, err := getOrder(orderID)
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(order.AssetClass, fixedDepositAssetClass) {
		return nil, BadRequest("Only a fixed deposit placement can be rolled over")
	}
	if order.Status != OrderApproved {
		return nil, Conflict("This placement is not open, so there is nothing to roll over")
	}

	details := input.Details
	if len(details) == 0 {
		details = order.Details
	}

	successor, err := buildOrder(actor, order.PortfolioID, CreateOrderInput{
		InstrumentID:  input.InstrumentID,
		AssetClass:    fixedDepositAssetClass,
		Side:          order.Side,
		Amount:        input.Amount,
		Currency:      input.Currency,
		PriceRate:     input.PriceRate,
		PlacementDate: input.PlacementDate,
		MaturityDate:  input.MaturityDate,
		Counterparty:  input.Counterparty,
		Rationale:     input.Rationale,
		Details:       details,
	})
	if err != nil {
		return nil, err
	}
	successor.RolloverOfID = &order.ID

	// The successor's own start date is also the day the rollover is dated:
	// the matured leg's profit is credited as of the same moment the new
	// one begins, not whatever day the desk happened to click the button.
	// Unlike a liquidation this is not refused for falling in the past — a
	// rollover ordinarily follows its own placement's maturity date, which
	// has usually already passed by the time the desk gets to processing
	// it, and crediting profit only up to that date (not up to today) is
	// the correct figure: nothing accrues past a placement's own maturity.
	effectiveDate, err := resolveAsOf(*successor.PlacementDate)
	if err != nil {
		return nil, err
	}

	if err := DB.Transaction(func(tx *gorm.DB) error {
		if err := insertApprovedOrder(tx, actor, successor); err != nil {
			return err
		}
		if err := tx.Model(&models.Order{}).Where("id = ?", order.ID).
			Update("status", OrderRolledOver).Error; err != nil {
			return err
		}
		_, err := postFixedDepositProfitReceived(tx, actor, *order, effectiveDate)
		return err
	}); err != nil {
		return nil, err
	}

	RecordOrderAudit(actor, "Rolled over placement", order.ID,
		placementLabel(*order),
		fmt.Sprintf("into %s, %.2f %s", placementLabel(*successor), successor.Amount, successor.Currency))
	return successor, nil
}

// ReverseRollover undoes a rollover raised in error — the wrong successor,
// the wrong date, a placement that should have been liquidated instead. It
// is RolloverOrder run backwards: every posting the matured leg earned at
// the moment of the rollover is reversed with a contra entry, its status
// goes back to Approved, and the successor it was rolled into is removed —
// never edited or deleted the way RolloverOrder itself never rewrites the
// matured leg's own figures.
//
// Pass the successor's own order id — the placement the rollover produced,
// not the one it matured. Refused once the successor carries history of its
// own: a posting against it, or a further rollover raised from it. Undoing
// the original rollover at that point would strand whatever came after it,
// so the desk is pointed at liquidating or rolling over again instead —
// the same choice DeleteOrder offers an order a posting has reached.
func ReverseRollover(ctx context.Context, actor *models.User, successorOrderID string) error {
	successor, err := getOrder(successorOrderID)
	if err != nil {
		return err
	}
	if successor.RolloverOfID == nil {
		return BadRequest("This placement is not the result of a rollover, so there is nothing to reverse")
	}

	predecessor, err := getOrder(*successor.RolloverOfID)
	if err != nil {
		return err
	}
	if predecessor.Status != OrderRolledOver {
		return Conflict("The placement this was rolled over from is not marked as rolled over")
	}

	var successorPostings int64
	if err := DB.Model(&models.Transaction{}).Where("order_id = ?", successor.ID).
		Count(&successorPostings).Error; err != nil {
		return err
	}
	if successorPostings > 0 {
		return Conflict("This placement already has money posted against it in the ledger, so the rollover that raised it can no longer be undone")
	}

	var furtherRollover int64
	if err := DB.Model(&models.Order{}).Where("rollover_of_id = ?", successor.ID).
		Count(&furtherRollover).Error; err != nil {
		return err
	}
	if furtherRollover > 0 {
		return Conflict("This placement has itself been rolled over into another one. Reverse that rollover first.")
	}

	// Everything the rollover posted against the matured leg — the accrual
	// legs and the catch-up profit receipt — all carrying its own order id,
	// the same way every placement's postings do.
	//
	// reversal_of_id IS NULL excludes a contra entry left by an earlier
	// reversal of this same placement: a placement rolled over, reversed,
	// then rolled over again carries both the old contra pair and the new
	// cycle's own postings under the one order id, and only the latter are
	// what this rollover actually posted. Without it, reverseTransactionTx
	// would refuse outright the moment it reached the old contra — a
	// reversal is never itself reversed — and this whole undo would fail.
	var transactions []models.Transaction
	if err := DB.Where("order_id = ? AND status = ? AND reversal_of_id IS NULL",
		predecessor.ID, models.TxnPosted).
		Find(&transactions).Error; err != nil {
		return err
	}

	reason := fmt.Sprintf("Reversal of the rollover into %s", placementLabel(*successor))
	err = DB.Transaction(func(tx *gorm.DB) error {
		var profitReceivedReversed float64
		for i := range transactions {
			if _, err := reverseTransactionTx(tx, actor, &transactions[i], reason); err != nil {
				return err
			}
			// The catch-up profit receipt is the one leg that also moved the
			// placement's own running totals — profit_received_to_date and the
			// portfolio's placement amount — rather than only the ledger, so
			// those two are put back alongside the contra entry rather than
			// left to disagree with it.
			if transactions[i].TxnType == models.TxnTypeProfitReceived {
				profitReceivedReversed += transactions[i].Amount
			}
		}

		if err := tx.Model(&models.Order{}).Where("id = ?", predecessor.ID).
			Update("status", OrderApproved).Error; err != nil {
			return err
		}
		if profitReceivedReversed > 0 {
			if err := tx.Model(&models.Order{}).Where("id = ?", predecessor.ID).
				Update("profit_received_to_date",
					gorm.Expr("profit_received_to_date - ?", round2(profitReceivedReversed))).Error; err != nil {
				return err
			}
			if err := reversePortfolioCashCredit(tx, actor, predecessor.PortfolioID,
				profitReceivedReversed, predecessor.Currency, reason); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return err
	}

	// The successor itself was never posted against — checked above — so it
	// is removed outright rather than rejected, the same rule DeleteOrder
	// applies to any other order with nothing in the ledger behind it.
	if err := DeleteOrder(ctx, actor, successor.ID); err != nil {
		return err
	}

	RecordOrderAudit(actor, "Reversed rollover", predecessor.ID, placementLabel(*predecessor),
		fmt.Sprintf("Rollover into %s undone; placement restored to Approved", placementLabel(*successor)))
	return nil
}

// LiquidateOrder cashes out a fixed-deposit placement, before or at its own
// maturity: the placement is closed with nothing to replace it, so what it
// held joins the portfolio's cash rather than staying invested — both the
// principal, released back out of the asset it was capitalised into, and
// whatever profit it had earned and not yet had pushed.
//
// The principal leg matters because a placement now draws cash down when it
// is raised (see recordOrderInvestmentJournal). Before that, the Cash figure
// was worked out fresh from whatever was still Approved, so liquidating
// moved it simply by leaving that set and nothing needed posting. Cash is
// read off the ledger now, so money that went out on placement has to come
// back on liquidation or it never comes back at all.
//
// Irreversible: once liquidated, a placement is not reopened, only rolled
// over or raised afresh.
//
// effectiveDate is the day the cash-out is dated — today if left blank, or
// any other day, past or future: it decides how much profit has accrued to
// be credited alongside it, the same as a rollover's own placement date
// does for the leg it closes out.
func LiquidateOrder(actor *models.User, orderID string, effectiveDate string) (*models.Order, error) {
	order, err := getOrder(orderID)
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(order.AssetClass, fixedDepositAssetClass) {
		return nil, BadRequest("Only a fixed deposit placement can be liquidated")
	}
	if order.Status != OrderApproved {
		return nil, Conflict("This placement is not open, so there is nothing to liquidate")
	}

	asOf, err := resolveAsOf(effectiveDate)
	if err != nil {
		return nil, err
	}

	portfolio, err := GetPortfolio(order.PortfolioID)
	if err != nil {
		return nil, err
	}

	if err := DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&models.Order{}).Where("id = ?", order.ID).
			Update("status", OrderLiquidated).Error; err != nil {
			return err
		}
		if _, err := postFixedDepositProfitReceived(tx, actor, *order, asOf); err != nil {
			return err
		}
		return recordOrderPrincipalReleasedJournal(tx, actor.ID, order, portfolio,
			asOf.Format(dateLayout))
	}); err != nil {
		return nil, err
	}
	order.Status = OrderLiquidated

	RecordOrderAudit(actor, "Liquidated placement", order.ID, placementLabel(*order),
		fmt.Sprintf("%.2f %s freed to cash, effective %s", order.Amount, order.Currency, asOf.Format(dateLayout)))
	return order, nil
}

// pushFixedDepositProfit books a fixed deposit's profit in full: first the
// accrual for each month being pushed — the income it earned, the tax and
// fees carved off it, the manager's share of what is left — then the cash
// leg, what the bank actually paid out net of the withholding it deducts at
// source, against its portfolio's custody account. Run inside the caller's
// own transaction, so a push is never left half done.
//
// The two halves meet on Accrued Income: the accrual raises the receivable,
// the cash leg clears it. They are posted together, against exactly the
// months the selector names, so the receivable can never be cleared without
// having been raised — which is what left Accrued Income holding a credit
// balance for as long as only the cash half was posted.
//
// How much is pushed is entirely the selector's call: nextUnpushedMonth
// moves one month, allUnpushedProfit moves however many months are left
// unpushed in one go. Either way the order's running ProfitReceivedToDate
// advances by exactly what was pushed, so the same profit can never be
// pushed twice regardless of which selector keeps being used on it.
//
// Returns the amount actually pushed, in the order's own currency — zero,
// not an error, when the selector finds nothing new to push.
func pushFixedDepositProfit(tx *gorm.DB, actor *models.User, order models.Order, asOf time.Time, strict bool,
	narrate func(period string) string,
	selectMonths func(months []ProfitScheduleMonth, pushedToDate float64) profitSelection) (float64, error) {

	schedule, err := FixedDepositProfitScheduleFor(order.ID, asOf.Format(dateLayout))
	if err != nil {
		return 0, err
	}
	selection := selectMonths(schedule.Months, order.ProfitReceivedToDate)
	delta := round2(selection.Amount)
	if delta <= 0 {
		return 0, nil
	}

	narration := narrate(selection.Period)

	if err := receiptAccrual(tx, actor.ID, order, schedule.ClientID, selection.Months, asOf, strict); err != nil {
		return 0, err
	}
	// The custody fee stays on Custody Fee Payable (2330) until someone
	// settles it from the Payables screen — see SettleOutstandingCustodyFees
	// — rather than being taken out of custody cash the moment profit is
	// received. Receiving a month's profit and paying the custodian its own
	// fee out of it are now two separate decisions, the same way the final
	// withholding tax and SIBK's own share already are.
	if err := recordProfitReceivedJournal(tx, actor.ID, order.PortfolioID, schedule.ClientID, order.ID,
		asOf.Format(dateLayout), delta, schedule.Currency, narration); err != nil {
		return 0, err
	}
	if err := creditPortfolioCash(tx, actor, order.PortfolioID, delta, schedule.Currency, narration); err != nil {
		return 0, err
	}
	if err := tx.Model(&models.Order{}).Where("id = ?", order.ID).
		Update("profit_received_to_date", gorm.Expr("profit_received_to_date + ?", delta)).Error; err != nil {
		return 0, err
	}
	return delta, nil
}

// postFixedDepositProfitReceived pushes everything a placement has left
// unpushed, in one go — used when it is closing for good, at its own
// liquidation or the matured leg of a rollover, where nothing may be left
// stranded once there is no order left open to push it from.
func postFixedDepositProfitReceived(tx *gorm.DB, actor *models.User, order models.Order, asOf time.Time) (float64, error) {
	return pushFixedDepositProfit(tx, actor, order, asOf, false,
		func(string) string {
			return fmt.Sprintf("Profit received on %s, net of withholding tax deducted at source",
				placementLabel(order))
		},
		allUnpushedProfit)
}

// pushOneMonthFixedDepositProfit pushes exactly the next unpushed month's
// profit and no more — the desk's own "push profit" button, over a
// placement still open. See PushFixedDepositProfit.
func pushOneMonthFixedDepositProfit(tx *gorm.DB, actor *models.User, order models.Order, asOf time.Time, strict bool) (float64, error) {
	return pushFixedDepositProfit(tx, actor, order, asOf, strict,
		func(period string) string {
			return fmt.Sprintf("Profit received on %s for %s, net of withholding tax deducted at source",
				placementLabel(order), period)
		},
		nextUnpushedMonth)
}

// PushFixedDepositProfit is the desk's own move: crediting one month of a
// fixed deposit's profit into its portfolio's cash balance and the ledger,
// without closing the placement out — a periodic realisation over an open
// term, rather than something that only ever happens at its end. Exactly
// one month at a time, however many have actually elapsed unpushed: a
// placement several months behind catches up one push per click, the same
// as it would have running on schedule. Reserved to the same authority as
// raising the placement in the first place, since it moves real money the
// same way rolling one over or liquidating it does.
//
// receivedOn is the day the cash actually landed, which the caller states —
// the same convention RecordPrivateFinancingRepayment's own collectedOn
// uses, and for the same reason: cash is banked on a date, routinely
// recorded a day or two later, and that date both dates the posting and is
// the as-of date the schedule is read at. Blank is today. A future date is
// refused, the same as a repayment collected before it falls due.
//
// Pushing again before another month has elapsed is harmless: it finds
// nothing newly earned and credits nothing.
func PushFixedDepositProfit(actor *models.User, orderID, receivedOn string) (*FixedDepositPushResult, error) {
	order, err := getOrder(orderID)
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(order.AssetClass, fixedDepositAssetClass) {
		return nil, BadRequest("Only a fixed deposit placement earns a profit schedule to push")
	}
	if order.Status != OrderApproved {
		return nil, Conflict("This placement is not open, so there is nothing to push")
	}

	at, err := resolveAsOf(receivedOn)
	if err != nil {
		return nil, BadRequest("The receipt date must be a date formatted YYYY-MM-DD")
	}
	if err := refuseFutureDate(at); err != nil {
		return nil, err
	}

	var pushed float64
	if err := DB.Transaction(func(tx *gorm.DB) error {
		var err error
		pushed, err = pushOneMonthFixedDepositProfit(tx, actor, *order, at, true)
		return err
	}); err != nil {
		return nil, err
	}
	order.ProfitReceivedToDate += pushed

	if pushed > 0 {
		RecordOrderAudit(actor, "Pushed profit to cash", order.ID, placementLabel(*order),
			fmt.Sprintf("%.2f %s credited to the portfolio's cash balance, dated %s",
				pushed, order.Currency, at.Format(dateLayout)))
	}
	return &FixedDepositPushResult{Order: *order, Pushed: pushed}, nil
}

// FixedDepositPushResult is a push's outcome: the placement as it now
// stands, and exactly how much of its profit this particular push moved —
// zero when nothing had newly accrued since the last one, which the caller
// tells apart from an error by reading Pushed rather than catching one.
type FixedDepositPushResult struct {
	models.Order
	Pushed float64 `json:"pushed"`
}

// SetOpeningAccruedProfit seeds a fixed-deposit placement's running
// ProfitReceivedToDate at cutover — a historical placement captured into
// this system after it had already been earning for a while, whose early
// months were already accrued and collected under the old book before this
// one existed.
//
// This reuses ProfitReceivedToDate rather than adding a parallel field on
// purpose: nextUnpushedMonth and allUnpushedProfit already walk the
// schedule's cumulative amount receivable against exactly this figure to
// decide which months are still owed (see fixed_deposit_profit.go), so
// seeding it here is enough on its own to stop the accrual engine from
// re-accruing — and re-recognising as this period's own income — months
// that were already closed out before migration. Nothing else needs to
// know the difference between profit collected through this system and
// profit carried over at cutover.
//
// Refused once any profit has actually been pushed through this system —
// this is a one-time cutover figure, not a correcting entry, and seeding it
// over the top of real pushes already made would understate what has
// genuinely been collected since. The placement's own principal posting
// (raised the moment it was captured) is unrelated and never blocks this:
// what matters is whether profit specifically has started moving.
func SetOpeningAccruedProfit(actor *models.User, orderID string, amount float64, reason string) (*models.Order, error) {
	order, err := getOrder(orderID)
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(order.AssetClass, fixedDepositAssetClass) {
		return nil, BadRequest("Only a fixed deposit placement carries a profit schedule to seed")
	}
	if amount < 0 {
		return nil, BadRequest("The opening accrued amount cannot be negative")
	}
	if order.ProfitReceivedToDate != 0 {
		return nil, Conflict("This placement already has profit pushed or seeded against it, " +
			"so there is nothing left at cutover to carry over")
	}

	before := order.ProfitReceivedToDate
	if err := DB.Model(&models.Order{}).Where("id = ?", order.ID).
		Update("profit_received_to_date", round2(amount)).Error; err != nil {
		return nil, err
	}
	order.ProfitReceivedToDate = round2(amount)

	narration := strings.TrimSpace(reason)
	if narration == "" {
		narration = "Opening accrued profit at cutover"
	}
	RecordOrderAudit(actor, "Seeded opening accrued profit", order.ID, placementLabel(*order),
		fmt.Sprintf("%.2f %s → %.2f %s — %s", before, order.Currency,
			order.ProfitReceivedToDate, order.Currency, narration))
	return order, nil
}

// systemActor is the user an automatic, unattended posting is attributed to
// — the firm's own first administrator, since there is no desk behind a
// monitor's own click. Nil where no admin account exists yet to stand in
// for one; the caller logs and skips the run rather than posting under
// nobody's name.
func systemActor() *models.User {
	var role models.Role
	if err := DB.Where("name = ?", RoleAdmin).First(&role).Error; err != nil {
		return nil
	}
	var user models.User
	if err := DB.Where("role_id = ?", role.ID).Order("id").First(&user).Error; err != nil {
		return nil
	}
	return &user
}

// AutoPushFixedDepositProfit runs PushFixedDepositProfit's own move — one
// month's profit credited to cash and the ledger — over every open fixed
// deposit, instead of waiting for someone to click it. A placement rolled
// over or pushed monthly by hand already earns this way; this is what
// makes it happen for one left to run to a maturity months or years out,
// which otherwise sits earning nothing the books ever recognise until
// somebody remembers it.
//
// Each placement catches all the way up in one run — one push per elapsed
// month, same as clicking the button that many times — rather than only
// the single month a human would ordinarily push. Safe to run as often as
// anyone likes: a placement with nothing newly elapsed costs nothing.
//
// Two ways to keep this off a placement: SettingProfitAutoPush is the
// firm-wide switch, off for every placement everywhere; a portfolio's own
// AutoProfitEnabled is the narrower one, off for just that portfolio's
// placements — a cutover just captured being the usual reason, so whoever
// is reviewing it can step each one through by hand (Accrue, then Receive)
// without the monitor racing ahead of them. Both default to on.
func AutoPushFixedDepositProfit(actor *models.User) (pushed int, byCurrency map[string]float64, err error) {
	byCurrency = map[string]float64{}
	if !ProfitAutoPushEnabled() {
		return 0, byCurrency, nil
	}
	receive := ProfitAutoReceiveEnabled()
	var orders []models.Order
	if err = DB.Joins("JOIN portfolios ON portfolios.id = orders.portfolio_id").
		Where("orders.status = ? AND lower(orders.asset_class) = lower(?) AND portfolios.auto_profit_enabled",
			OrderApproved, fixedDepositAssetClass).
		Find(&orders).Error; err != nil {
		return 0, nil, err
	}

	now := time.Now()
	for _, order := range orders {
		for {
			var amount float64
			txErr := DB.Transaction(func(tx *gorm.DB) error {
				var pushErr error
				if !receive {
					amount, pushErr = accrueOneMonthFixedDepositProfit(tx, actor, order, now)
				} else {
					amount, pushErr = pushOneMonthFixedDepositProfit(tx, actor, order, now, false)
				}
				return pushErr
			})
			if txErr != nil {
				slog.Error("Automatic fixed-deposit profit push failed",
					"order", order.OrderNumber, "error", txErr)
				break
			}
			if amount <= 0 {
				break
			}
			byCurrency[order.Currency] += amount
			pushed++
			if receive {
				order.ProfitReceivedToDate += amount
				RecordOrderAudit(actor, "Pushed profit to cash", order.ID, placementLabel(order),
					fmt.Sprintf("%.2f %s credited to the portfolio's cash balance (automatic monthly push)",
						amount, order.Currency))
			} else {
				order.ProfitAccruedToDate = effectiveAccrued(order.ProfitAccruedToDate, order.ProfitReceivedToDate) + amount
				RecordOrderAudit(actor, "Accrued profit", order.ID, placementLabel(order),
					fmt.Sprintf("%.2f %s accrued, awaiting receipt (automatic monthly accrual)", amount, order.Currency))
			}
		}
	}
	return pushed, byCurrency, nil
}

// SetPortfolioAutoProfit opts one portfolio in or out of the automatic
// profit monitor — see Portfolio.AutoProfitEnabled. The usual moment to
// turn it off is right after a cutover is captured against this portfolio,
// so every placement it just brought in can be stepped through by hand
// instead of the next scheduled run racing ahead of whoever is reviewing
// it; turning it back on lets the monitor resume from wherever those
// placements then stand, the same as any other placement.
func SetPortfolioAutoProfit(actor *models.User, portfolioID string, enabled bool) (*models.Portfolio, error) {
	portfolio, err := GetPortfolio(portfolioID)
	if err != nil {
		return nil, err
	}
	if portfolio.AutoProfitEnabled == enabled {
		return portfolio, nil
	}
	if err := DB.Model(&models.Portfolio{}).Where("id = ?", portfolioID).
		Update("auto_profit_enabled", enabled).Error; err != nil {
		return nil, err
	}
	portfolio.AutoProfitEnabled = enabled

	action := "Paused automatic profit accrual"
	detail := "The daily monitor will no longer accrue or receive profit for this portfolio's placements " +
		"until this is turned back on."
	if enabled {
		action = "Resumed automatic profit accrual"
		detail = "The daily monitor will accrue (and, if that setting is also on, receive) this portfolio's " +
			"placements again from wherever each one currently stands."
	}
	RecordAudit(actor, AuditModulePortfolios, action, portfolio.Name, detail)
	return portfolio, nil
}

// StartFixedDepositProfitMonitor runs the automatic monthly profit push
// once now and then every interval, for the life of the process — the same
// shape StartKycMonitor runs on. A failed run is logged and the next one
// still fires.
func StartFixedDepositProfitMonitor(interval time.Duration) {
	run := func() {
		actor := systemActor()
		if actor == nil {
			slog.Warn("Fixed-deposit profit monitor skipped: no admin account exists yet to post as")
			return
		}
		pushed, byCurrency, err := AutoPushFixedDepositProfit(actor)
		if err != nil {
			slog.Error("Automatic fixed-deposit profit push failed", "error", err)
			return
		}
		if pushed > 0 {
			slog.Info("Automatic fixed-deposit profit push complete",
				"months_pushed", pushed, "by_currency", byCurrency)
		}
	}
	go func() {
		run()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for range ticker.C {
			run()
		}
	}()
	slog.Info("Fixed-deposit profit monitor scheduled", "interval", interval)
}

// creditPortfolioCash adds a received amount onto a portfolio's placement
// amount — which is what its displayed cash balance is computed from, AUM
// less whatever is still invested — so money actually received shows up
// there rather than only in the firm's own books. Converted from the
// amount's own currency into the portfolio's, since the two need not match.
//
// A zero or negative amount credits nothing: there is nothing to add.
func creditPortfolioCash(tx *gorm.DB, actor *models.User, portfolioID string, amount float64, currency, detail string) error {
	if amount <= 0 {
		return nil
	}

	var portfolio models.Portfolio
	if err := tx.Select("id, name, currency").Where("id = ?", portfolioID).First(&portfolio).Error; err != nil {
		return err
	}

	rates, err := kesRates()
	if err != nil {
		return err
	}
	credited := round2(convertCurrency(amount, currency, portfolio.Currency, rates))

	if err := tx.Model(&models.Portfolio{}).Where("id = ?", portfolioID).
		Update("placement_amount", gorm.Expr("placement_amount + ?", credited)).Error; err != nil {
		return err
	}

	RecordAudit(actor, AuditModulePortfolios, "Credited profit to custody", portfolio.Name,
		fmt.Sprintf("%.2f %s added to the placement amount — %s", credited, portfolio.Currency, detail))
	return nil
}

// reversePortfolioCashCredit undoes creditPortfolioCash's own write — the
// mirror ReverseRollover needs when the rollover it is undoing pushed
// profit into the portfolio's placement amount. Converted at today's rate,
// the same way the original credit was: an undo run the same day it was
// posted lands on exactly the figure it reverses, and one left longer
// drifts by whatever the rate has moved since, which is the same
// approximation every other FX conversion in this file carries.
func reversePortfolioCashCredit(tx *gorm.DB, actor *models.User, portfolioID string, amount float64, currency, detail string) error {
	if amount <= 0 {
		return nil
	}

	var portfolio models.Portfolio
	if err := tx.Select("id, name, currency").Where("id = ?", portfolioID).First(&portfolio).Error; err != nil {
		return err
	}

	rates, err := kesRates()
	if err != nil {
		return err
	}
	debited := round2(convertCurrency(amount, currency, portfolio.Currency, rates))

	if err := tx.Model(&models.Portfolio{}).Where("id = ?", portfolioID).
		Update("placement_amount", gorm.Expr("placement_amount - ?", debited)).Error; err != nil {
		return err
	}

	RecordAudit(actor, AuditModulePortfolios, "Reversed profit credited to custody", portfolio.Name,
		fmt.Sprintf("%.2f %s removed from the placement amount — %s", debited, portfolio.Currency, detail))
	return nil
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

	var successors int64
	if err := DB.Model(&models.Order{}).Where("rollover_of_id = ?", order.ID).
		Count(&successors).Error; err != nil {
		return err
	}
	if successors > 0 {
		return Conflict("This placement was rolled over into another placement. Delete that one first, or leave both on record.")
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

	RecordOrderAudit(actor, "Deleted order", order.ID, placementLabel(*order), "")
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
		return baseCurrency, nil
	}
	for _, known := range []string{"USD", "KES", "GBP", "EUR"} {
		if currency == known {
			return currency, nil
		}
	}
	return "", BadRequest("Currency must be one of KES, USD, GBP or EUR")
}
