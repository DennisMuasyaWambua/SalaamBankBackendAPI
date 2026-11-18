package services

// The way in to the ledger: capture, amend, submit, approve.
//
// Nothing reaches the ledger except through an approved draft, which is what
// makes the immutability guarantee on the other side worth having — the
// posted table takes only finished entries, so it never needs an "editable
// until" state to complicate it.
//
// Money crosses this boundary as decimal strings, never as JSON numbers: a
// JSON number is a float as soon as anything parses it, and 4,339,125.00 is
// not a figure to hand to a float.

import (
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

// LedgerDraftPayload is one instruction. Which fields apply depends on the
// type; resolveDraftLines says which, and refuses what does not add up.
type LedgerDraftPayload struct {
	// Common
	Currency  string `json:"currency"`
	FXRate    string `json:"fx_rate"`
	Narration string `json:"narration"`

	// Cash flows
	Amount    string `json:"amount,omitempty"`
	ValueDate string `json:"value_date,omitempty"`

	// Trades
	SecurityID     string `json:"security_id,omitempty"`
	Quantity       string `json:"quantity,omitempty"`
	UnitPrice      string `json:"unit_price,omitempty"`
	Costs          string `json:"costs,omitempty"`
	TradeDate      string `json:"trade_date,omitempty"`
	SettlementDate string `json:"settlement_date,omitempty"`

	// Settlement of an earlier trade
	SettlesTransactionID string `json:"settles_transaction_id,omitempty"`
}

// CaptureLedgerDraftInput opens a draft.
type CaptureLedgerDraftInput struct {
	TransactionType string             `json:"transaction_type"`
	PortfolioID     string             `json:"portfolio_id"`
	Payload         LedgerDraftPayload `json:"payload"`
	MakerComment    string             `json:"maker_comment"`
}

// LedgerDraftView is a draft with the entry it would post, worked out but not
// written.
//
// Showing the legs before approval is the point: a checker approving a
// double-entry they cannot see is approving a form, not an entry. The lines
// here are recomputed on every read, so what is shown is what would post.
type LedgerDraftView struct {
	models.TransactionDraft
	Payload  LedgerDraftPayload  `json:"parsed_payload"`
	Preview  []LedgerLinePreview `json:"preview"`
	Balanced bool                `json:"balanced"`
	Problem  string              `json:"problem,omitempty"`
}

// LedgerLinePreview is one leg as the screen shows it.
type LedgerLinePreview struct {
	AccountCode string        `json:"account_code"`
	AccountName string        `json:"account_name"`
	AccountRole string        `json:"account_role"`
	Side        string        `json:"side"`
	ValueDate   string        `json:"value_date"`
	Currency    string        `json:"currency"`
	Amount      money.Numeric `json:"amount"`
	BaseAmount  money.Numeric `json:"base_amount"`
	Quantity    money.Numeric `json:"quantity"`
}

/* ---- Capture and amend ------------------------------------------------- */

// CaptureLedgerDraft takes down an instruction without posting anything.
func CaptureLedgerDraft(actor *models.User, input CaptureLedgerDraftInput) (*LedgerDraftView, error) {
	transactionType := strings.ToUpper(strings.TrimSpace(input.TransactionType))
	if !draftableTypes[transactionType] {
		return nil, BadRequest("A draft is a cash flow, a trade or a settlement")
	}
	if strings.TrimSpace(input.PortfolioID) == "" {
		return nil, BadRequest("Name the portfolio the entry belongs to")
	}

	draft := models.TransactionDraft{
		ID:              uuid.NewString(),
		TransactionType: transactionType,
		PortfolioID:     strings.TrimSpace(input.PortfolioID),
		State:           models.DraftOpen,
		MakerComment:    strings.TrimSpace(input.MakerComment),
		Version:         1,
		CreatedByUserID: actor.ID,
		CreatedByName:   actor.Name,
	}
	payload, err := json.Marshal(input.Payload)
	if err != nil {
		return nil, BadRequest("The instruction could not be read")
	}
	draft.Payload = string(payload)
	draft.PayloadSHA256 = sha256OfPayload(&draft.Payload)

	// Resolved before it is stored, so an instruction that cannot become a
	// balanced entry is refused at capture rather than discovered by whoever
	// comes to approve it.
	if _, err := resolveDraftLines(draft); err != nil {
		return nil, err
	}

	err = DB.Transaction(func(tx *gorm.DB) error {
		reference, err := nextDraftReference(tx)
		if err != nil {
			return err
		}
		draft.Reference = reference
		if err := tx.Omit("Versions").Create(&draft).Error; err != nil {
			return err
		}
		return appendDraftVersion(tx, draft, actor)
	})
	if err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleAccounting, "Captured a ledger draft", draft.Reference,
		transactionType+" on portfolio "+draft.PortfolioID)
	return describeDraft(draft)
}

// AmendLedgerDraft replaces the instruction. The maker's own, and only while
// it is still a draft: once submitted, it is withdrawn and recaptured rather
// than changed under a checker who may already be reading it.
func AmendLedgerDraft(actor *models.User, draftID string, input CaptureLedgerDraftInput) (*LedgerDraftView, error) {
	draft, err := loadDraft(draftID)
	if err != nil {
		return nil, err
	}
	if draft.State != models.DraftOpen {
		return nil, Conflict("Only a draft still being prepared can be amended")
	}
	if draft.CreatedByUserID != actor.ID {
		return nil, Forbidden("A draft is amended by whoever captured it")
	}

	payload, err := json.Marshal(input.Payload)
	if err != nil {
		return nil, BadRequest("The instruction could not be read")
	}
	amended := *draft
	amended.Payload = string(payload)
	amended.PayloadSHA256 = sha256OfPayload(&amended.Payload)
	amended.Version = draft.Version + 1
	if comment := strings.TrimSpace(input.MakerComment); comment != "" {
		amended.MakerComment = comment
	}
	if _, err := resolveDraftLines(amended); err != nil {
		return nil, err
	}

	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&models.TransactionDraft{}).Where("id = ?", draft.ID).
			Updates(map[string]any{
				"payload":        amended.Payload,
				"payload_sha256": amended.PayloadSHA256,
				"version":        amended.Version,
				"maker_comment":  amended.MakerComment,
				"updated_at":     time.Now(),
			}).Error; err != nil {
			return err
		}
		// Every version is kept, so what a checker approved is never in doubt.
		return appendDraftVersion(tx, amended, actor)
	})
	if err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleAccounting, "Amended a ledger draft", draft.Reference,
		fmt.Sprintf("version %d", amended.Version))
	return describeDraft(amended)
}

// SubmitLedgerDraft hands the draft to a checker.
func SubmitLedgerDraft(actor *models.User, draftID string) (*LedgerDraftView, error) {
	draft, err := loadDraft(draftID)
	if err != nil {
		return nil, err
	}
	if draft.State != models.DraftOpen {
		return nil, Conflict("This draft is not being prepared any more")
	}
	if draft.CreatedByUserID != actor.ID {
		return nil, Forbidden("A draft is submitted by whoever captured it")
	}
	if _, err := resolveDraftLines(*draft); err != nil {
		return nil, err
	}

	err = DB.Model(&models.TransactionDraft{}).Where("id = ?", draft.ID).
		Updates(map[string]any{
			"state": models.DraftPendingApproval, "updated_at": time.Now(),
		}).Error
	if err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleAccounting, "Submitted a ledger draft", draft.Reference, "")
	NotifyRole(NotifyInput{
		Role:    RoleFinanceManager,
		Kind:    "LEDGER_AWAITING_APPROVAL",
		Title:   draft.Reference + " is awaiting approval",
		Message: draft.CreatedByName + " captured a " + strings.ToLower(draft.TransactionType) + " for posting.",
		Link:    "/ledger/drafts/" + draft.ID,
		Actor:   actor,
	})
	return describeDraft(*draft)
}

// ApproveLedgerDraft posts the entry.
//
// This is the only path into the ledger. The checker cannot be the maker, and
// the lines are rebuilt here rather than trusted from the preview — a preview
// computed an hour ago against a position that has since moved must not be
// what gets written.
func ApproveLedgerDraft(actor *models.User, draftID, comment string) (*models.LedgerTransaction, error) {
	draft, err := loadDraft(draftID)
	if err != nil {
		return nil, err
	}
	if draft.State != models.DraftPendingApproval {
		return nil, Conflict("This draft is not awaiting approval")
	}
	if draft.CreatedByUserID == actor.ID {
		return nil, Forbidden("Whoever captured this entry cannot also post it")
	}

	maker, err := draftMaker(*draft)
	if err != nil {
		return nil, err
	}

	var posted *models.LedgerTransaction
	err = withLedgerTransaction(func(tx *gorm.DB) error {
		input, err := resolveDraftLines(*draft)
		if err != nil {
			return err
		}
		input.Payload = &draft.Payload
		input.IdempotencyKey = draft.IdempotencyKey

		posted, err = postLedgerTransaction(tx, maker, actor, *input)
		if err != nil {
			return err
		}
		return tx.Model(&models.TransactionDraft{}).Where("id = ?", draft.ID).
			Updates(map[string]any{
				"state":                 models.DraftPosted,
				"posted_transaction_id": posted.ID,
				"checker_comment":       strings.TrimSpace(comment),
				"updated_at":            time.Now(),
			}).Error
	})
	if err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleAccounting, "Posted a ledger entry", posted.Reference,
		fmt.Sprintf("%s from draft %s captured by %s",
			posted.TransactionType, draft.Reference, draft.CreatedByName))
	return posted, nil
}

// RejectLedgerDraft sends it back with a reason.
func RejectLedgerDraft(actor *models.User, draftID, comment string) (*LedgerDraftView, error) {
	draft, err := loadDraft(draftID)
	if err != nil {
		return nil, err
	}
	if draft.State != models.DraftPendingApproval {
		return nil, Conflict("This draft is not awaiting approval")
	}
	if draft.CreatedByUserID == actor.ID {
		return nil, Forbidden("A draft is not rejected by whoever captured it")
	}
	comment = strings.TrimSpace(comment)
	if len(comment) < 10 {
		return nil, BadRequest("Say what is wrong with it, in at least 10 characters")
	}

	err = DB.Model(&models.TransactionDraft{}).Where("id = ?", draft.ID).
		Updates(map[string]any{
			"state": models.DraftRejected, "checker_comment": comment,
			"updated_at": time.Now(),
		}).Error
	if err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleAccounting, "Rejected a ledger draft", draft.Reference, comment)
	NotifyUser(draft.CreatedByUserID, NotifyInput{
		Kind:    "LEDGER_REJECTED",
		Title:   draft.Reference + " was sent back",
		Message: comment,
		Link:    "/ledger/drafts/" + draft.ID,
		Actor:   actor,
	})
	return describeDraft(*draft)
}

// WithdrawLedgerDraft is the maker taking it back.
func WithdrawLedgerDraft(actor *models.User, draftID string) (*LedgerDraftView, error) {
	draft, err := loadDraft(draftID)
	if err != nil {
		return nil, err
	}
	if draft.State == models.DraftPosted {
		return nil, Conflict("This entry has been posted. Reverse it instead")
	}
	if draft.CreatedByUserID != actor.ID {
		return nil, Forbidden("A draft is withdrawn by whoever captured it")
	}

	err = DB.Model(&models.TransactionDraft{}).Where("id = ?", draft.ID).
		Updates(map[string]any{
			"state": models.DraftWithdrawn, "updated_at": time.Now(),
		}).Error
	if err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleAccounting, "Withdrew a ledger draft", draft.Reference, "")
	return describeDraft(*draft)
}

/* ---- Reading ----------------------------------------------------------- */

// ListLedgerDrafts returns drafts, the ones awaiting a decision first.
func ListLedgerDrafts(state, portfolioID string) ([]LedgerDraftView, error) {
	query := DB.Model(&models.TransactionDraft{})
	switch strings.ToUpper(strings.TrimSpace(state)) {
	case "", "ALL":
	case "OPEN":
		query = query.Where("state IN ?", []string{models.DraftOpen, models.DraftPendingApproval})
	default:
		query = query.Where("state = ?", strings.ToUpper(strings.TrimSpace(state)))
	}
	if portfolioID != "" {
		query = query.Where("portfolio_id = ?", portfolioID)
	}

	var drafts []models.TransactionDraft
	err := query.Order(`CASE state WHEN 'PENDING_APPROVAL' THEN 0 WHEN 'DRAFT' THEN 1
		ELSE 2 END, created_at DESC`).Limit(200).Find(&drafts).Error
	if err != nil {
		return nil, err
	}

	views := make([]LedgerDraftView, 0, len(drafts))
	for _, draft := range drafts {
		view, err := describeDraft(draft)
		if err != nil {
			continue
		}
		views = append(views, *view)
	}
	return views, nil
}

// GetLedgerDraft returns one draft with its versions and its preview.
func GetLedgerDraft(draftID string) (*LedgerDraftView, error) {
	var draft models.TransactionDraft
	err := DB.Preload("Versions", func(db *gorm.DB) *gorm.DB {
		return db.Order("version")
	}).Where("id = ?", draftID).First(&draft).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("Draft not found")
		}
		return nil, err
	}
	return describeDraft(draft)
}

/* ---- Resolution: payload to lines ------------------------------------- */

var draftableTypes = map[string]bool{
	models.LedgerCashDeposit:     true,
	models.LedgerCashWithdrawal:  true,
	models.LedgerTradeBuy:        true,
	models.LedgerTradeSell:       true,
	models.LedgerTradeSettlement: true,
}

// resolveDraftLines turns an instruction into the entry it would post.
//
// Called at capture, at amend, at submit, at every read, and again inside the
// approval transaction. That repetition is deliberate: the answer depends on
// the book as it stands — a settlement date on the business calendar, a cost
// base that moves with every trade — so a draft is re-resolved rather than
// carrying a stale answer from whenever it was typed.
func resolveDraftLines(draft models.TransactionDraft) (*PostLedgerInput, error) {
	var payload LedgerDraftPayload
	if err := json.Unmarshal([]byte(draft.Payload), &payload); err != nil {
		return nil, BadRequest("The stored instruction could not be read")
	}

	currency := strings.ToUpper(strings.TrimSpace(payload.Currency))
	if len(currency) != 3 {
		return nil, BadRequest("The currency must be a three-letter ISO code")
	}
	fxRate, err := decimalOr(payload.FXRate, "1")
	if err != nil {
		return nil, BadRequest("fx_rate must be a decimal number")
	}
	if !fxRate.IsPositive() {
		return nil, BadRequest("An FX rate must be greater than zero")
	}

	base := PostLedgerInput{
		TransactionType: draft.TransactionType,
		PortfolioID:     draft.PortfolioID,
		BaseCurrency:    currency,
		Narration:       strings.TrimSpace(payload.Narration),
		SourceSystem:    "DRAFT",
	}

	switch draft.TransactionType {
	case models.LedgerCashDeposit, models.LedgerCashWithdrawal:
		amount, err := money.NumericFromString(payload.Amount)
		if err != nil {
			return nil, BadRequest("amount must be a decimal number")
		}
		valueDate, err := requireDate(payload.ValueDate, "value_date")
		if err != nil {
			return nil, err
		}
		// A withdrawal can only take money that has actually arrived.
		if draft.TransactionType == models.LedgerCashWithdrawal {
			available, err := settledCash(draft.PortfolioID, currency, valueDate)
			if err != nil {
				return nil, err
			}
			if amount.GreaterThan(available) {
				return nil, Conflict(fmt.Sprintf(
					"Only %s %s is settled on %s; a withdrawal cannot take more",
					currency, available.StringFixed(money.PresentScale), valueDate))
			}
		}
		lines, err := buildCashFlowLines(cashFlowSpec{
			Direction: draft.TransactionType, Amount: amount,
			Currency: currency, FXRate: fxRate, ValueDate: valueDate,
		})
		if err != nil {
			return nil, err
		}
		base.TradeDate, base.SettlementDate = valueDate, valueDate
		base.Lines = lines
		return &base, nil

	case models.LedgerTradeBuy, models.LedgerTradeSell:
		security, err := loadSecurity(strings.TrimSpace(payload.SecurityID))
		if err != nil {
			return nil, err
		}
		if !security.Tradeable() {
			return nil, Conflict(security.Code +
				" is not approved for trading — the universe or the Shariah screen has not cleared it")
		}
		if security.Currency != currency {
			return nil, BadRequest(security.Code + " is denominated in " + security.Currency)
		}
		quantity, err := money.NumericFromString(payload.Quantity)
		if err != nil {
			return nil, BadRequest("quantity must be a decimal number")
		}
		unitPrice, err := money.NumericFromString(payload.UnitPrice)
		if err != nil {
			return nil, BadRequest("unit_price must be a decimal number")
		}
		costs, err := decimalOr(payload.Costs, "0")
		if err != nil {
			return nil, BadRequest("costs must be a decimal number")
		}
		tradeDate, err := requireDate(payload.TradeDate, "trade_date")
		if err != nil {
			return nil, err
		}

		// The settlement date comes from the business calendar unless it is
		// stated — Sprint 1's settlement rules, counted in working days.
		settlementDate := strings.TrimSpace(payload.SettlementDate)
		if settlementDate == "" {
			parsed, err := time.Parse(dateLayout, tradeDate)
			if err != nil {
				return nil, BadRequest("trade_date must be a date formatted YYYY-MM-DD")
			}
			cycle, err := SettlementDateFor(security.AssetClassCode, security.MarketCode, parsed)
			if err != nil {
				return nil, err
			}
			settlementDate = cycle.SettlementDate
		} else {
			if settlementDate, err = requireDate(settlementDate, "settlement_date"); err != nil {
				return nil, err
			}
		}

		spec := tradeSpec{
			Side: draft.TransactionType, SecurityID: security.ID,
			Quantity: quantity, UnitPrice: unitPrice, Costs: costs,
			Currency: currency, FXRate: fxRate, TradeDate: tradeDate,
			// IFRS 9: everything but FVTPL capitalises its costs.
			CapitaliseCost: security.IFRSClassification != models.IFRSFairValueProfitLoss,
		}
		if draft.TransactionType == models.LedgerTradeSell {
			holding, err := holdingAsAt(draft.PortfolioID, security.ID, tradeDate)
			if err != nil {
				return nil, err
			}
			relieved, err := relieveCost(holding.Quantity, holding.CostBase, quantity)
			if err != nil {
				return nil, err
			}
			spec.CostRelieved = relieved
		}

		lines, err := buildTradeLines(spec)
		if err != nil {
			return nil, err
		}
		securityID := security.ID
		base.SecurityID = &securityID
		base.TradeDate, base.SettlementDate = tradeDate, settlementDate
		base.Lines = lines
		return &base, nil

	case models.LedgerTradeSettlement:
		trade, err := loadLedgerTransaction(strings.TrimSpace(payload.SettlesTransactionID))
		if err != nil {
			return nil, err
		}
		if trade.TransactionType != models.LedgerTradeBuy &&
			trade.TransactionType != models.LedgerTradeSell {
			return nil, BadRequest("Only a buy or a sell is settled")
		}
		if trade.PortfolioID != draft.PortfolioID {
			return nil, BadRequest("The settlement must be on the same portfolio as the trade")
		}
		if trade.Reversed {
			return nil, Conflict("That trade has been reversed and needs no settlement")
		}
		// The amount is the leg the trade left outstanding, read off the
		// entry rather than retyped: a settlement for a different figure
		// would leave the bridge account carrying a balance forever.
		outstanding, err := settlementOutstanding(*trade)
		if err != nil {
			return nil, err
		}
		if outstanding.IsZero() {
			return nil, Conflict(trade.Reference + " has already settled")
		}

		lines, err := buildSettlementLines(settlementSpec{
			Side: trade.TransactionType, Amount: outstanding,
			Currency: trade.Lines[0].Currency, FXRate: trade.Lines[0].FXRate,
			SettlementDate: normaliseDate(trade.SettlementDate),
		})
		if err != nil {
			return nil, err
		}
		base.BaseCurrency = trade.BaseCurrency
		base.SecurityID = trade.SecurityID
		base.OrderID = trade.OrderID
		base.TradeDate = normaliseDate(trade.TradeDate)
		base.SettlementDate = normaliseDate(trade.SettlementDate)
		if base.Narration == "" {
			base.Narration = "Settlement of " + trade.Reference
		}
		base.Lines = lines
		return &base, nil
	}
	return nil, BadRequest("That is not something this ledger posts")
}

// settlementOutstanding is what a trade still owes or is still owed: the
// balance left on its bridge account across every entry that touches it.
func settlementOutstanding(trade models.LedgerTransaction) (money.Numeric, error) {
	role := models.RolePayableSettlement
	if trade.TransactionType == models.LedgerTradeSell {
		role = models.RoleReceivableSettlement
	}

	var raised money.Numeric
	for _, line := range trade.Lines {
		if line.AccountRole == role {
			raised = raised.Add(line.Amount)
		}
	}

	// Anything already settled against it, found by the bridge account on
	// the same portfolio and settlement date.
	var cleared string
	err := DB.Raw(`
		SELECT COALESCE(SUM(l.amount), 0)::text
		  FROM transaction_lines l
		  JOIN ledger_transactions t ON t.id = l.transaction_id
		 WHERE l.portfolio_id = ? AND l.account_role = ?
		   AND t.transaction_type = ?
		   AND t.settlement_date = ?`,
		trade.PortfolioID, role, models.LedgerTradeSettlement,
		normaliseDate(trade.SettlementDate)).Scan(&cleared).Error
	if err != nil {
		return money.Numeric{}, err
	}
	settled, err := money.NumericFromString(cleared)
	if err != nil {
		return money.Numeric{}, err
	}
	return raised.Sub(settled).Money(), nil
}

/* ---- internals -------------------------------------------------------- */

// The draft is its own approval record: its state says where it is, and the
// posted entry carries entered_by and approved_by for ever.
//
// It was going to reuse models.ApprovalRequest, in the same shape as orders
// and the CMA return. That table cannot take it: Order declares
// `Approval ApprovalRequest gorm:"foreignKey:ReferenceID"`, so AutoMigrate
// has put a foreign key from approval_requests.reference_id to orders.id, and
// a row referencing anything else is refused outright — despite the Module
// column suggesting otherwise. Weakening that constraint to fit the ledger in
// would trade away real integrity on the orders blotter for a row that adds
// nothing here.
//
// The consequence worth noting: a ledger draft awaiting approval does not
// appear on the /approvals screen, which reads approval_requests. The drafts
// list is where it shows up instead. A single inbox across every
// maker-checker flow is the guide’s "My Tasks & Approvals" screen, and
// its own piece of work.

func describeDraft(draft models.TransactionDraft) (*LedgerDraftView, error) {
	view := &LedgerDraftView{TransactionDraft: draft}
	if err := json.Unmarshal([]byte(draft.Payload), &view.Payload); err != nil {
		view.Problem = "The stored instruction could not be read"
		return view, nil
	}

	input, err := resolveDraftLines(draft)
	if err != nil {
		// A draft whose instruction no longer resolves is still readable, and
		// says why — a position that has moved since capture is the ordinary
		// case, not an error worth hiding the draft behind.
		view.Problem = err.Error()
		return view, nil
	}

	for _, line := range input.Lines {
		account, err := ledgerAccount(line.AccountCode)
		if err != nil {
			view.Problem = err.Error()
			return view, nil
		}
		view.Preview = append(view.Preview, LedgerLinePreview{
			AccountCode: line.AccountCode,
			AccountName: account.Name,
			AccountRole: line.AccountRole,
			Side:        line.Side,
			ValueDate:   line.ValueDate,
			Currency:    line.Currency,
			Amount:      line.Amount.Money(),
			BaseAmount:  line.baseAmount(),
			Quantity:    line.Quantity,
		})
	}
	view.Balanced = assertBalanced(input.Lines, draft.TransactionType) == nil
	return view, nil
}

func loadDraft(draftID string) (*models.TransactionDraft, error) {
	var draft models.TransactionDraft
	if err := DB.Where("id = ?", draftID).First(&draft).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("Draft not found")
		}
		return nil, err
	}
	return &draft, nil
}

func draftMaker(draft models.TransactionDraft) (*models.User, error) {
	var maker models.User
	if err := DB.Where("id = ?", draft.CreatedByUserID).First(&maker).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			// The entry still needs a maker on it, and the draft recorded the
			// name at capture — a user removed since does not make the entry
			// unpostable, but the record keeps who it was.
			return &models.User{ID: draft.CreatedByUserID, Name: draft.CreatedByName}, nil
		}
		return nil, err
	}
	return &maker, nil
}

func appendDraftVersion(tx *gorm.DB, draft models.TransactionDraft, actor *models.User) error {
	return tx.Create(&models.TransactionDraftVersion{
		DraftID:        draft.ID,
		Version:        draft.Version,
		Payload:        draft.Payload,
		PayloadSHA256:  draft.PayloadSHA256,
		EditedByUserID: actor.ID,
		EditedByName:   actor.Name,
		EditedAt:       time.Now(),
	}).Error
}

func nextDraftReference(tx *gorm.DB) (string, error) {
	var next int64
	if err := tx.Raw(`SELECT nextval('ledger_draft_reference_seq')`).Scan(&next).Error; err != nil {
		return "", err
	}
	return fmt.Sprintf("DFT%08d", next), nil
}

func decimalOr(value, fallback string) (money.Numeric, error) {
	if strings.TrimSpace(value) == "" {
		value = fallback
	}
	return money.NumericFromString(value)
}

func requireDate(value, field string) (string, error) {
	parsed, err := time.Parse(dateLayout, normaliseDate(strings.TrimSpace(value)))
	if err != nil {
		return "", BadRequest(field + " must be a date formatted YYYY-MM-DD")
	}
	return parsed.Format(dateLayout), nil
}
