package services

// The posting engine: how a financial event becomes balanced, immutable
// double-entry lines. Phase 3 of docs/PHASE_3_4_SPEC.md.
//
// The shape of this file is deliberate. The line builders are pure functions
// over their inputs — no database, no clock — so every worked example in the
// spec can be checked without standing anything up, and so the rules that
// decide which account a leg lands on are readable in one place. Everything
// that needs the database (resolving a security, relieving cost against an
// actual holding, writing the rows) sits in PostTransaction around them.
//
// Two dates run through all of it. A holding, an income and an expense line
// take the trade date; a cash line takes the settlement date. That single
// distinction is what lets one query answer "what do we hold" and another
// answer "what can we spend", from the same entry — guide §4.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"
	"fundmanagementbackend/internal/money"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// ledgerLine is one leg before it is persisted: everything the database row
// needs except the identifiers the transaction assigns.
type ledgerLine struct {
	AccountCode string
	AccountRole string
	Side        string
	ValueDate   string
	Currency    string
	Amount      money.Numeric
	FXRate      money.Numeric
	Quantity    money.Numeric
	SecurityID  *string
	UnitPrice   *money.Numeric
}

// baseAmount is the leg restated into the portfolio's own currency, which is
// the figure the balance check works on. Rounded at the line, because that is
// the figure that gets stored and a sum of unrounded legs would balance in
// memory and not on disk.
func (l ledgerLine) baseAmount() money.Numeric {
	return l.Amount.Mul(l.FXRate).Money()
}

/* ---- Line builders: pure, one per event ------------------------------- */

// cashFlowSpec is a client paying money in or taking it out.
type cashFlowSpec struct {
	Direction string // models.LedgerCashDeposit or LedgerCashWithdrawal
	Amount    money.Numeric
	Currency  string
	FXRate    money.Numeric
	ValueDate string
}

// buildCashFlowLines moves client capital against trust cash.
//
// Both legs take the settlement date: a deposit is not the client's money in
// the portfolio until it has actually arrived, and dating the capital leg to
// anything else would show a contribution the cash does not back.
func buildCashFlowLines(spec cashFlowSpec) ([]ledgerLine, error) {
	if !spec.Amount.IsPositive() {
		return nil, BadRequest("A cash flow must be for more than nothing")
	}

	cash := ledgerLine{
		AccountCode: AccClientCash, AccountRole: models.RoleCash,
		ValueDate: spec.ValueDate, Currency: spec.Currency,
		Amount: spec.Amount, FXRate: spec.FXRate,
	}
	capital := ledgerLine{
		ValueDate: spec.ValueDate, Currency: spec.Currency,
		Amount: spec.Amount, FXRate: spec.FXRate,
		AccountRole: models.RoleClientCapital,
	}

	switch spec.Direction {
	case models.LedgerCashDeposit:
		cash.Side, capital.Side = models.SideDebit, models.SideCredit
		capital.AccountCode = AccClientContributions
	case models.LedgerCashWithdrawal:
		cash.Side, capital.Side = models.SideCredit, models.SideDebit
		capital.AccountCode = AccClientWithdrawals
	default:
		return nil, BadRequest("A cash flow is either a deposit or a withdrawal")
	}
	return []ledgerLine{cash, capital}, nil
}

// tradeSpec is a purchase or a sale as the ledger needs it. CostRelieved is
// supplied by the caller rather than worked out here, because relieving cost
// needs the holding as it actually stands — see relieveCost, which keeps the
// proportional rule in one place.
type tradeSpec struct {
	Side           string // models.LedgerTradeBuy or LedgerTradeSell
	SecurityID     string
	Quantity       money.Numeric
	UnitPrice      money.Numeric
	Costs          money.Numeric
	Currency       string
	FXRate         money.Numeric
	TradeDate      string
	CapitaliseCost bool // IFRS: anything but FVTPL capitalises into the holding
	CostRelieved   money.Numeric
}

// buildTradeLines posts a trade on its trade date, with the cash left to the
// settlement bridge.
//
// A purchase debits the holding and credits a payable; a sale debits a
// receivable and credits the holding at the cost actually relieved, with the
// difference falling to realised gain or loss. Nothing here touches cash:
// that is what makes the two-date rule work, and what makes an unsettled
// trade visible as a payable rather than as money already gone.
func buildTradeLines(spec tradeSpec) ([]ledgerLine, error) {
	if !spec.Quantity.IsPositive() {
		return nil, BadRequest("A trade must be for a positive quantity")
	}
	if spec.UnitPrice.IsNegative() {
		return nil, BadRequest("A trade price cannot be negative")
	}

	consideration := spec.Quantity.Mul(spec.UnitPrice).Money()
	costs := spec.Costs.Money()
	unitPrice := spec.UnitPrice
	security := spec.SecurityID

	switch spec.Side {
	case models.LedgerTradeBuy:
		// Costs either capitalise into what the holding cost, or are expensed
		// as incurred. IFRS 9: FVTPL expenses them, everything else does not.
		holdingCost := consideration
		lines := []ledgerLine{}
		if spec.CapitaliseCost {
			holdingCost = consideration.Add(costs)
		}
		lines = append(lines, ledgerLine{
			AccountCode: AccClientInvestments, AccountRole: models.RoleHolding,
			Side: models.SideDebit, ValueDate: spec.TradeDate, Currency: spec.Currency,
			Amount: holdingCost, FXRate: spec.FXRate, Quantity: spec.Quantity,
			SecurityID: &security, UnitPrice: &unitPrice,
		})
		if !spec.CapitaliseCost && !costs.IsZero() {
			lines = append(lines, ledgerLine{
				AccountCode: AccClientTransactionCosts, AccountRole: models.RoleExpense,
				Side: models.SideDebit, ValueDate: spec.TradeDate, Currency: spec.Currency,
				Amount: costs, FXRate: spec.FXRate, SecurityID: &security,
			})
		}
		lines = append(lines, ledgerLine{
			AccountCode: AccClientUnsettledPurchases, AccountRole: models.RolePayableSettlement,
			Side: models.SideCredit, ValueDate: spec.TradeDate, Currency: spec.Currency,
			Amount: consideration.Add(costs), FXRate: spec.FXRate,
		})
		return lines, nil

	case models.LedgerTradeSell:
		proceeds := consideration.Sub(costs)
		relieved := spec.CostRelieved.Money()
		result := consideration.Sub(relieved) // gain if positive, loss if not

		lines := []ledgerLine{{
			AccountCode: AccClientUnsettledSales, AccountRole: models.RoleReceivableSettlement,
			Side: models.SideDebit, ValueDate: spec.TradeDate, Currency: spec.Currency,
			Amount: proceeds, FXRate: spec.FXRate,
		}}
		if !costs.IsZero() {
			lines = append(lines, ledgerLine{
				AccountCode: AccClientTransactionCosts, AccountRole: models.RoleExpense,
				Side: models.SideDebit, ValueDate: spec.TradeDate, Currency: spec.Currency,
				Amount: costs, FXRate: spec.FXRate, SecurityID: &security,
			})
		}
		if result.IsNegative() {
			lines = append(lines, ledgerLine{
				AccountCode: AccClientRealisedLoss, AccountRole: models.RoleRealisedProfitLoss,
				Side: models.SideDebit, ValueDate: spec.TradeDate, Currency: spec.Currency,
				Amount: result.Abs(), FXRate: spec.FXRate, SecurityID: &security,
			})
		}
		lines = append(lines, ledgerLine{
			AccountCode: AccClientInvestments, AccountRole: models.RoleHolding,
			Side: models.SideCredit, ValueDate: spec.TradeDate, Currency: spec.Currency,
			Amount: relieved, FXRate: spec.FXRate, Quantity: spec.Quantity.Neg(),
			SecurityID: &security, UnitPrice: &unitPrice,
		})
		if result.IsPositive() {
			lines = append(lines, ledgerLine{
				AccountCode: AccClientRealisedGain, AccountRole: models.RoleRealisedProfitLoss,
				Side: models.SideCredit, ValueDate: spec.TradeDate, Currency: spec.Currency,
				Amount: result, FXRate: spec.FXRate, SecurityID: &security,
			})
		}
		return lines, nil
	}
	return nil, BadRequest("A trade is either a buy or a sell")
}

// settlementSpec bridges a trade to the cash that settles it.
type settlementSpec struct {
	Side           string // the side of the trade being settled
	Amount         money.Numeric
	Currency       string
	FXRate         money.Numeric
	SettlementDate string
}

// buildSettlementLines clears the payable or receivable a trade raised,
// against trust cash, on the settlement date.
//
// This is the leg that makes "settled cash" mean something. Until it posts,
// the money is still in the account and the obligation is visible as a
// payable — which is exactly what the guide asks a cash screen to show.
func buildSettlementLines(spec settlementSpec) ([]ledgerLine, error) {
	if !spec.Amount.IsPositive() {
		return nil, BadRequest("A settlement must be for more than nothing")
	}

	cash := ledgerLine{
		AccountCode: AccClientCash, AccountRole: models.RoleCash,
		ValueDate: spec.SettlementDate, Currency: spec.Currency,
		Amount: spec.Amount, FXRate: spec.FXRate,
	}
	bridge := ledgerLine{
		ValueDate: spec.SettlementDate, Currency: spec.Currency,
		Amount: spec.Amount, FXRate: spec.FXRate,
	}

	switch spec.Side {
	case models.LedgerTradeBuy:
		bridge.AccountCode, bridge.AccountRole = AccClientUnsettledPurchases, models.RolePayableSettlement
		bridge.Side, cash.Side = models.SideDebit, models.SideCredit
	case models.LedgerTradeSell:
		bridge.AccountCode, bridge.AccountRole = AccClientUnsettledSales, models.RoleReceivableSettlement
		bridge.Side, cash.Side = models.SideCredit, models.SideDebit
	default:
		return nil, BadRequest("A settlement belongs to either a buy or a sell")
	}
	return []ledgerLine{cash, bridge}, nil
}

// mirrorLines turns a posted entry into its exact contra.
//
// Every leg flips side and negates its quantity, and each keeps its original
// value date. Keeping the dates is what makes the reversal actually undo the
// entry: a contra dated today would leave the position wrong on every date in
// between, which is the whole failure a reversal exists to avoid.
func mirrorLines(original []models.TransactionLine) []ledgerLine {
	mirrored := make([]ledgerLine, 0, len(original))
	for _, line := range original {
		side := models.SideCredit
		if line.Side == models.SideCredit {
			side = models.SideDebit
		}
		mirrored = append(mirrored, ledgerLine{
			AccountCode: line.AccountCode,
			AccountRole: line.AccountRole,
			Side:        side,
			ValueDate:   normaliseDate(line.ValueDate),
			Currency:    line.Currency,
			Amount:      line.Amount,
			FXRate:      line.FXRate,
			Quantity:    line.Quantity.Neg(),
			SecurityID:  line.SecurityID,
			UnitPrice:   line.UnitPrice,
		})
	}
	return mirrored
}

/* ---- The balance invariant -------------------------------------------- */

// assertBalanced is invariant I1, checked in the service before the database
// checks it again.
//
// Both checks earn their place. The service check names the offending legs
// while they are still in hand, which a deferred constraint trigger firing at
// COMMIT cannot do; the trigger catches anything that reaches the table by
// another route. Belt and braces, on the one rule the whole ledger rests on.
func assertBalanced(lines []ledgerLine, transactionType string) error {
	if len(lines) < 2 {
		return Conflict("A transaction needs at least two lines to balance")
	}

	debits, credits := money.Numeric{}, money.Numeric{}
	perCurrency := map[string]money.Numeric{}
	for _, line := range lines {
		base := line.baseAmount()
		switch line.Side {
		case models.SideDebit:
			debits = debits.Add(base)
			perCurrency[line.Currency] = perCurrency[line.Currency].Add(line.Amount)
		case models.SideCredit:
			credits = credits.Add(base)
			perCurrency[line.Currency] = perCurrency[line.Currency].Sub(line.Amount)
		default:
			return BadRequest("Every line is either a debit or a credit")
		}
	}

	if !debits.Equal(credits) {
		return Conflict(fmt.Sprintf(
			"This entry does not balance: debits %s against credits %s",
			debits.StringFixed(money.PresentScale), credits.StringFixed(money.PresentScale)))
	}

	// A single-currency event must also balance within its currency. An FX
	// conversion deliberately does not — that is the entire point of one —
	// so it is the one type exempted.
	if transactionType == models.LedgerFXConversion {
		return nil
	}
	for currency, net := range perCurrency {
		if !net.IsZero() {
			return Conflict(fmt.Sprintf(
				"This entry does not balance in %s: %s left over",
				currency, net.StringFixed(money.PresentScale)))
		}
	}
	return nil
}

/* ---- Cost relief ------------------------------------------------------ */

// relieveCost works out what a disposal takes off the holding's cost.
//
// Proportional to the cost actually carried, never average cost times
// quantity: the second form is off by fractions of a cent that accumulate,
// and over a long holding the difference is a cost base that no longer ties
// to the quantity. See money.Amount.ProRate and the worked example in
// docs/PHASE_3_4_SPEC.md §6 WE-2.
func relieveCost(heldQuantity, heldCost, soldQuantity money.Numeric) (money.Numeric, error) {
	if soldQuantity.GreaterThan(heldQuantity) {
		return money.Numeric{}, Conflict(fmt.Sprintf(
			"Cannot sell %s when only %s is held",
			soldQuantity.StringFixed(4), heldQuantity.StringFixed(4)))
	}
	if heldQuantity.IsZero() {
		return money.Numeric{}, Conflict("There is no holding to sell")
	}
	// Multiply first, divide last.
	relieved, err := heldCost.ProRate(soldQuantity, heldQuantity)
	if err != nil {
		return money.Numeric{}, err
	}
	return relieved.Money(), nil
}

/* ---- Posting ----------------------------------------------------------- */

// PostLedgerInput is a complete, already-approved instruction. Assembled by
// the draft-approval path rather than taken straight from a request: nothing
// reaches the ledger without a checker.
type PostLedgerInput struct {
	TransactionType    string
	PortfolioID        string
	CounterPortfolioID *string
	SecurityID         *string
	OrderID            *string
	BaseCurrency       string
	TradeDate          string
	SettlementDate     string
	Narration          string
	Payload            *string
	IdempotencyKey     *string
	// Set only on a reversal, naming what it backs out. Carried on the input
	// rather than patched on afterwards: ck_ledger_reversal_shape requires
	// the type and this column to agree, and it is checked on the INSERT —
	// a header written as a REVERSAL with this still null is refused, as it
	// should be.
	ReversalOfTransactionID *string
	SourceSystem            string
	Lines                   []ledgerLine
}

// postLedgerTransaction writes one balanced, immutable entry.
//
// Maker and checker are both required and must differ. The check is here as
// well as on the route because the route only knows what permission the
// caller holds, and identity is a different question — the rule this system
// applies to orders, allocations, the CMA return and now every posting.
func postLedgerTransaction(tx *gorm.DB, maker, checker *models.User, input PostLedgerInput) (*models.LedgerTransaction, error) {
	if maker == nil || checker == nil {
		return nil, Forbidden("A posting needs both a maker and a checker")
	}
	if maker.ID == checker.ID {
		return nil, Forbidden("Whoever captured this entry cannot also post it")
	}
	if len(input.Lines) == 0 {
		return nil, Conflict("There is nothing to post")
	}
	if err := assertBalanced(input.Lines, input.TransactionType); err != nil {
		return nil, err
	}
	if err := assertDatesOpen(input.Lines); err != nil {
		return nil, err
	}

	tradeDate, err := time.Parse(dateLayout, normaliseDate(input.TradeDate))
	if err != nil {
		return nil, BadRequest("trade_date must be a date formatted YYYY-MM-DD")
	}
	settlementDate, err := time.Parse(dateLayout, normaliseDate(input.SettlementDate))
	if err != nil {
		return nil, BadRequest("settlement_date must be a date formatted YYYY-MM-DD")
	}
	if settlementDate.Before(tradeDate) {
		return nil, BadRequest("A trade cannot settle before it was agreed")
	}

	reference, err := nextLedgerReference(tx)
	if err != nil {
		return nil, err
	}

	header := models.LedgerTransaction{
		ID:                      uuid.NewString(),
		Reference:               reference,
		TransactionType:         input.TransactionType,
		PortfolioID:             input.PortfolioID,
		CounterPortfolioID:      input.CounterPortfolioID,
		SecurityID:              input.SecurityID,
		OrderID:                 input.OrderID,
		BaseCurrency:            strings.ToUpper(input.BaseCurrency),
		TradeDate:               tradeDate.Format(dateLayout),
		SettlementDate:          settlementDate.Format(dateLayout),
		Narration:               strings.TrimSpace(input.Narration),
		Payload:                 input.Payload,
		PayloadSHA256:           sha256OfPayload(input.Payload),
		Status:                  models.LedgerPosted,
		ReversalOfTransactionID: input.ReversalOfTransactionID,
		SourceSystem:            orDefault(input.SourceSystem, "MANUAL"),
		IdempotencyKey:          input.IdempotencyKey,
		EnteredByUserID:         maker.ID,
		EnteredByName:           maker.Name,
		ApprovedByUserID:        checker.ID,
		ApprovedByName:          checker.Name,
		PostedAt:                time.Now(),
	}
	if err := tx.Omit("Lines").Create(&header).Error; err != nil {
		return nil, err
	}

	rows := make([]models.TransactionLine, 0, len(input.Lines))
	for i, line := range input.Lines {
		account, err := ledgerAccount(line.AccountCode)
		if err != nil {
			return nil, err
		}
		if account.RequiresSecurity && line.SecurityID == nil {
			return nil, Conflict(account.Name + " needs the security the line belongs to")
		}
		rows = append(rows, models.TransactionLine{
			ID:            uuid.NewString(),
			TransactionID: header.ID,
			LineNo:        i + 1,
			AccountCode:   account.Code,
			AccountRole:   account.AccountRole,
			PortfolioID:   input.PortfolioID,
			SecurityID:    line.SecurityID,
			Side:          line.Side,
			ValueDate:     line.ValueDate,
			Currency:      strings.ToUpper(line.Currency),
			Amount:        line.Amount.Money(),
			FXRate:        line.FXRate,
			BaseAmount:    line.baseAmount(),
			Quantity:      line.Quantity,
			UnitPrice:     line.UnitPrice,
			CreatedAt:     time.Now(),
		})
	}
	if err := tx.Create(&rows).Error; err != nil {
		return nil, err
	}
	header.Lines = rows
	return &header, nil
}

// assertDatesOpen refuses a posting onto a locked business date.
//
// The service half of the day-lock guard — see assertLinesNotBackdated in
// day_close.go for the check and day_close_schema.go for the trigger that
// enforces the same rule against anything that does not come through here.
// This one exists to fail with a sentence a caller can act on; the trigger
// exists because the service is not the only way into transaction_lines.
func assertDatesOpen(lines []ledgerLine) error {
	return assertLinesNotBackdated(lines)
}

// ReverseLedgerTransaction backs out a posted entry with its exact contra.
//
// The original is never touched beyond the two flag columns the immutability
// trigger allows, and the contra carries the original's value dates so the
// position is right on every date in between. A reversal is itself a posting,
// so it needs its own checker — and the person who entered the original
// cannot be the one who reverses it.
func ReverseLedgerTransaction(maker, checker *models.User, transactionID, reason string) (*models.LedgerTransaction, error) {
	reason = strings.TrimSpace(reason)
	if len(reason) < 20 {
		return nil, BadRequest("Say why this entry is being reversed, in at least 20 characters")
	}

	original, err := loadLedgerTransaction(transactionID)
	if err != nil {
		return nil, err
	}
	if original.Reversed {
		return nil, Conflict("This entry has already been reversed by " + reversalLabel(original))
	}
	if original.TransactionType == models.LedgerReversal {
		return nil, Conflict("A reversal is not itself reversible — post a fresh entry instead")
	}
	if maker != nil && original.EnteredByUserID == maker.ID {
		return nil, Forbidden("Whoever captured the original entry cannot also reverse it")
	}

	var reversal *models.LedgerTransaction
	err = DB.Transaction(func(tx *gorm.DB) error {
		input := PostLedgerInput{
			TransactionType:         models.LedgerReversal,
			PortfolioID:             original.PortfolioID,
			SecurityID:              original.SecurityID,
			OrderID:                 original.OrderID,
			BaseCurrency:            original.BaseCurrency,
			TradeDate:               normaliseDate(original.TradeDate),
			SettlementDate:          normaliseDate(original.SettlementDate),
			Narration:               "Reversal of " + original.Reference + ": " + reason,
			SourceSystem:            original.SourceSystem,
			ReversalOfTransactionID: &original.ID,
			Lines:                   mirrorLines(original.Lines),
		}
		posted, err := postLedgerTransaction(tx, maker, checker, input)
		if err != nil {
			return err
		}
		// The one permitted mutation of a posted entry, and the only columns
		// the immutability trigger lets through.
		if err := tx.Model(&models.LedgerTransaction{}).Where("id = ?", original.ID).
			Updates(map[string]any{
				"reversed":                   true,
				"reversed_by_transaction_id": posted.ID,
				"status":                     models.LedgerReversed,
			}).Error; err != nil {
			return err
		}
		reversal = posted
		return nil
	})
	if err != nil {
		return nil, err
	}

	RecordAudit(maker, AuditModuleAccounting, "Reversed a ledger entry",
		original.Reference, reversal.Reference+": "+reason)
	return reversal, nil
}

/* ---- Reading ----------------------------------------------------------- */

// GetLedgerTransaction returns one entry with its lines in posting order.
func GetLedgerTransaction(transactionID string) (*models.LedgerTransaction, error) {
	return loadLedgerTransaction(transactionID)
}

// LedgerFilters narrows the blotter.
type LedgerFilters struct {
	PortfolioID string
	SecurityID  string
	Type        string
	From        string
	To          string
	Limit       int
}

// ListLedgerTransactions returns entries newest first.
func ListLedgerTransactions(filters LedgerFilters) ([]models.LedgerTransaction, error) {
	query := DB.Preload("Lines", func(db *gorm.DB) *gorm.DB {
		return db.Order("line_no")
	})
	if filters.PortfolioID != "" {
		query = query.Where("portfolio_id = ?", filters.PortfolioID)
	}
	if filters.SecurityID != "" {
		query = query.Where("security_id = ?", filters.SecurityID)
	}
	if filters.Type != "" {
		query = query.Where("transaction_type = ?", strings.ToUpper(filters.Type))
	}
	if from := strings.TrimSpace(filters.From); from != "" {
		query = query.Where("trade_date >= ?", normaliseDate(from))
	}
	if to := strings.TrimSpace(filters.To); to != "" {
		query = query.Where("trade_date <= ?", normaliseDate(to))
	}
	limit := filters.Limit
	if limit <= 0 || limit > 500 {
		limit = 200
	}

	var transactions []models.LedgerTransaction
	err := query.Order("trade_date DESC, posted_at DESC").Limit(limit).Find(&transactions).Error
	return transactions, err
}

func loadLedgerTransaction(transactionID string) (*models.LedgerTransaction, error) {
	var transaction models.LedgerTransaction
	err := DB.Preload("Lines", func(db *gorm.DB) *gorm.DB {
		return db.Order("line_no")
	}).Where("id = ?", transactionID).First(&transaction).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("Ledger entry not found")
		}
		return nil, err
	}
	return &transaction, nil
}

/* ---- internals -------------------------------------------------------- */

func nextLedgerReference(tx *gorm.DB) (string, error) {
	var next int64
	if err := tx.Raw(`SELECT nextval('ledger_reference_seq')`).Scan(&next).Error; err != nil {
		return "", err
	}
	return fmt.Sprintf("TXN%010d", next), nil
}

func sha256OfPayload(payload *string) string {
	if payload == nil || *payload == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(*payload))
	return hex.EncodeToString(sum[:])
}

func orDefault(value, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}

func reversalLabel(transaction *models.LedgerTransaction) string {
	if transaction.ReversedByTransactionID == nil {
		return "an earlier entry"
	}
	var reversal models.LedgerTransaction
	if err := DB.Where("id = ?", *transaction.ReversedByTransactionID).
		First(&reversal).Error; err != nil {
		return "an earlier entry"
	}
	return reversal.Reference
}

// marshalPayload keeps exactly what was instructed, so a posted entry can be
// read back against the request that produced it.
func marshalPayload(value any) *string {
	if value == nil {
		return nil
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	text := string(encoded)
	return &text
}
