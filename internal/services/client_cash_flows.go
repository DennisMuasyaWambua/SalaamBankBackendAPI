package services

// Client cash flows: money in and out, with the source of funds Conduct of
// Business reg 26 requires captured with each investment.
//
// docs/GAP_ANALYSIS.md §4 flagged that source of funds was captured once on
// the AML profile and never again. Asking at onboarding tells you what a
// client said their money would be; asking per deposit tells you what this
// money actually was, and the two being comparable is the point.
//
// One action produces two records. The compliance file is written here; the
// money movement is a ledger draft, submitted for approval through the same
// maker-checker path as every other posting. Nothing moves on one signature.

import (
	"errors"
	"fmt"
	"strings"

	"fundmanagementbackend/internal/models"
	"fundmanagementbackend/internal/money"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

var cashFlowSources = map[string]bool{
	models.CashFlowSourceSalary: true, models.CashFlowSourceBusiness: true,
	models.CashFlowSourceInvestment: true, models.CashFlowSourceInheritance: true,
	models.CashFlowSourceShareholders: true, models.CashFlowSourceLoan: true,
	models.CashFlowSourceDisposal: true, models.CashFlowSourcePension: true,
	models.CashFlowSourceOther: true,
}

// RecordCashFlowInput is one movement as the desk takes it down.
type RecordCashFlowInput struct {
	PortfolioID string `json:"portfolio_id"`
	Direction   string `json:"direction"`
	Currency    string `json:"currency"`
	// Decimal as a string: a JSON number is a float as soon as anything
	// parses it.
	Amount        string `json:"amount"`
	ValueDate     string `json:"value_date"`
	CashAccountID string `json:"cash_account_id"`
	BankReference string `json:"bank_reference"`

	SourceOfFundsCategory    string `json:"source_of_funds_category"`
	SourceOfFundsDescription string `json:"source_of_funds_description"`
	SourceDocumentID         string `json:"source_document_id"`

	Narration string `json:"narration"`
}

// CashFlowView is one cash flow with where its ledger entry has got to.
type CashFlowView struct {
	models.ClientCashFlow
	PortfolioName string `json:"portfolio_name,omitempty"`
	ClientName    string `json:"client_name,omitempty"`
	// The trust account the money moved through, named rather than only
	// referenced: this is what evidences regs 28 to 30 on the screen.
	CashAccountLabel string `json:"cash_account_label,omitempty"`
	// Resolved through the draft rather than stored, so the two cannot drift.
	DraftState        string `json:"draft_state,omitempty"`
	LedgerReference   string `json:"ledger_reference,omitempty"`
	LedgerTransaction string `json:"ledger_transaction_id,omitempty"`
	Posted            bool   `json:"posted"`
}

// RecordClientCashFlow writes the compliance record and raises the ledger
// entry for one movement of client money.
//
// Reg 26 is enforced here, not advised: a category and a described source are
// required, and a category of OTHER needs evidence on file, because "other"
// with no explanation is the one answer that records nothing at all.
func RecordClientCashFlow(actor *models.User, input RecordCashFlowInput) (*CashFlowView, error) {
	direction := strings.ToUpper(strings.TrimSpace(input.Direction))
	if direction != models.CashFlowDeposit && direction != models.CashFlowWithdrawal {
		return nil, BadRequest("A cash flow is either a DEPOSIT or a WITHDRAWAL")
	}

	portfolio, err := getPortfolioRow(strings.TrimSpace(input.PortfolioID))
	if err != nil {
		return nil, err
	}

	currency := strings.ToUpper(strings.TrimSpace(input.Currency))
	if currency == "" {
		currency = strings.ToUpper(strings.TrimSpace(portfolio.Currency))
	}
	if len(currency) != 3 {
		return nil, BadRequest("The currency must be a three-letter ISO code")
	}

	amount, err := money.NumericFromString(input.Amount)
	if err != nil {
		return nil, BadRequest("amount must be a decimal number")
	}
	if !amount.IsPositive() {
		return nil, BadRequest("A cash flow must be for more than nothing")
	}
	amount = amount.Money()

	valueDate, err := requireDate(input.ValueDate, "value_date")
	if err != nil {
		return nil, err
	}

	category := strings.ToUpper(strings.TrimSpace(input.SourceOfFundsCategory))
	if !cashFlowSources[category] {
		return nil, BadRequest("State where the money came from — Conduct of Business reg 26")
	}
	description := strings.TrimSpace(input.SourceOfFundsDescription)
	if len(description) < 10 {
		return nil, BadRequest(
			"Describe the source of funds in at least 10 characters: a category on its own records nothing")
	}
	documentID := trimmedPointer(&input.SourceDocumentID)
	if category == models.CashFlowSourceOther && documentID == nil {
		return nil, BadRequest(
			"A source of funds recorded as OTHER needs supporting evidence on file")
	}

	// Regs 28 to 30: client money moves through a segregated trust account,
	// and the movement names which one. Required now that the register
	// exists — resolveTrustAccount falls back to the portfolio's primary
	// account for the currency, so the ordinary case needs nothing typed,
	// but a portfolio with no trust account on file is refused rather than
	// having its money recorded against nothing.
	account, err := resolveTrustAccount(portfolio.ID, currency, valueDate, input.CashAccountID)
	if err != nil {
		return nil, err
	}

	// The AML position at the time. Read and recorded, not used to refuse the
	// movement — see the note on the outcome constants.
	outcome, riskLevel, assessmentID, amlNote := assessCashFlowAML(portfolio, direction)

	flow := models.ClientCashFlow{
		ID:                       uuid.NewString(),
		PortfolioID:              portfolio.ID,
		ClientID:                 trimmedPointer(&portfolio.ClientID),
		Direction:                direction,
		Currency:                 currency,
		Amount:                   amount,
		ValueDate:                valueDate,
		CashAccountID:            &account.ID,
		BankReference:            strings.TrimSpace(input.BankReference),
		SourceOfFundsCategory:    category,
		SourceOfFundsDescription: description,
		SourceDocumentID:         documentID,
		AMLOutcome:               outcome,
		AMLRiskLevel:             riskLevel,
		AMLAssessmentID:          assessmentID,
		AMLNote:                  amlNote,
		CreatedByUserID:          actor.ID,
		CreatedByName:            actor.Name,
	}

	// The ledger side: a draft, submitted for approval. Captured first,
	// because it is the half that can be refused — a withdrawal beyond
	// settled cash fails here, and failing before the compliance record is
	// written keeps the two from disagreeing about what happened.
	ledgerType := models.LedgerCashDeposit
	if direction == models.CashFlowWithdrawal {
		ledgerType = models.LedgerCashWithdrawal
	}
	narration := strings.TrimSpace(input.Narration)
	if narration == "" {
		narration = fmt.Sprintf("%s — %s", titleWord(direction), description)
	}

	draft, err := CaptureLedgerDraft(actor, CaptureLedgerDraftInput{
		TransactionType: ledgerType,
		PortfolioID:     portfolio.ID,
		Payload: LedgerDraftPayload{
			Currency: currency, FXRate: "1",
			Amount:    amount.StringFixed(money.PresentScale),
			ValueDate: valueDate, Narration: narration,
		},
		MakerComment: fmt.Sprintf("Source of funds: %s. %s Through %s ending %s.",
			titleWord(category), description, account.BankName, account.Last4),
	})
	if err != nil {
		return nil, err
	}
	flow.DraftID = &draft.ID

	err = DB.Transaction(func(tx *gorm.DB) error {
		reference, err := nextCashFlowReference(tx)
		if err != nil {
			return err
		}
		flow.Reference = reference
		return tx.Create(&flow).Error
	})
	if err != nil {
		return nil, err
	}

	if _, err := SubmitLedgerDraft(actor, draft.ID); err != nil {
		// The compliance record stands either way: the money arrived and
		// there is now a record of it. The draft is left for the maker to
		// submit, rather than the whole thing being lost.
		RecordAudit(actor, AuditModuleAccounting, "Recorded a cash flow with an unsubmitted entry",
			flow.Reference, err.Error())
		return describeCashFlow(flow)
	}

	RecordAudit(actor, AuditModuleAccounting, "Recorded a client cash flow", flow.Reference,
		fmt.Sprintf("%s %s %s on %s through %s ending %s, source %s, AML %s",
			direction, currency, amount.StringFixed(money.PresentScale),
			valueDate, account.BankName, account.Last4, category, outcome))
	if outcome == models.CashFlowAMLEscalated {
		NotifyRole(NotifyInput{
			Role:  RoleRisk,
			Kind:  "CASH_FLOW_AML_ESCALATED",
			Title: "Cash flow " + flow.Reference + " needs an AML look",
			Message: fmt.Sprintf("%s %s on %s. %s",
				currency, amount.StringFixed(money.PresentScale), valueDate, amlNote),
			Link:     "/client-cash-flows",
			ClientID: portfolio.ClientID,
			Actor:    actor,
		})
	}
	return describeCashFlow(flow)
}

// assessCashFlowAML reads the client's current AML standing.
//
// A withdrawal is not screened on source of funds — the money is leaving, and
// where it came from was recorded when it arrived. A deposit against a client
// with no reviewed assessment, or one rated high, is escalated: the record
// stands and compliance is told, rather than the deposit being refused and
// client money sitting in a trust account with nothing on the books.
//
// This is not a per-transaction sanctions screen. That is a separate control
// and separate work — see docs/GAP_ANALYSIS.md §3.5.
func assessCashFlowAML(portfolio *models.Portfolio, direction string) (
	outcome, riskLevel string, assessmentID *string, note string) {

	if direction == models.CashFlowWithdrawal {
		return models.CashFlowAMLCleared, "", nil,
			"Not screened: a withdrawal carries no source of funds to assess"
	}
	if strings.TrimSpace(portfolio.ClientID) == "" {
		return models.CashFlowAMLEscalated, "", nil,
			"The portfolio names no client, so no AML standing could be read"
	}

	assessment, err := LatestReviewedAmlAssessment(portfolio.ClientID)
	if err != nil || assessment == nil {
		return models.CashFlowAMLEscalated, "", nil,
			"The client has no reviewed AML assessment on file"
	}

	id := assessment.ID
	level := strings.ToUpper(strings.TrimSpace(assessment.RiskLevel))
	if strings.Contains(level, "HIGH") {
		return models.CashFlowAMLEscalated, assessment.RiskLevel, &id,
			"The client is rated " + assessment.RiskLevel + "; a deposit needs enhanced scrutiny"
	}
	return models.CashFlowAMLCleared, assessment.RiskLevel, &id,
		"Cleared against the reviewed assessment of " + normaliseDate(assessment.AssessmentDate)
}

/* ---- Reading ----------------------------------------------------------- */

// CashFlowFilters narrows the register.
type CashFlowFilters struct {
	PortfolioID string
	ClientID    string
	Direction   string
	AMLOutcome  string
	From        string
	To          string
}

// ListClientCashFlows returns the register, newest first.
func ListClientCashFlows(filters CashFlowFilters) ([]CashFlowView, error) {
	query := DB.Model(&models.ClientCashFlow{})
	if filters.PortfolioID != "" {
		query = query.Where("portfolio_id = ?", filters.PortfolioID)
	}
	if filters.ClientID != "" {
		query = query.Where("client_id = ?", filters.ClientID)
	}
	if direction := strings.ToUpper(strings.TrimSpace(filters.Direction)); direction != "" {
		query = query.Where("direction = ?", direction)
	}
	if outcome := strings.ToUpper(strings.TrimSpace(filters.AMLOutcome)); outcome != "" {
		query = query.Where("aml_outcome = ?", outcome)
	}
	if from := strings.TrimSpace(filters.From); from != "" {
		query = query.Where("value_date >= ?", normaliseDate(from))
	}
	if to := strings.TrimSpace(filters.To); to != "" {
		query = query.Where("value_date <= ?", normaliseDate(to))
	}

	var flows []models.ClientCashFlow
	if err := query.Order("value_date DESC, created_at DESC").Limit(300).
		Find(&flows).Error; err != nil {
		return nil, err
	}

	views := make([]CashFlowView, 0, len(flows))
	for _, flow := range flows {
		view, err := describeCashFlow(flow)
		if err != nil {
			continue
		}
		views = append(views, *view)
	}
	return views, nil
}

// GetClientCashFlow returns one record.
func GetClientCashFlow(cashFlowID string) (*CashFlowView, error) {
	var flow models.ClientCashFlow
	if err := DB.Where("id = ?", cashFlowID).First(&flow).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("Cash flow not found")
		}
		return nil, err
	}
	return describeCashFlow(flow)
}

/* ---- internals -------------------------------------------------------- */

// describeCashFlow resolves where the ledger entry has got to, through the
// draft rather than from a copied column.
func describeCashFlow(flow models.ClientCashFlow) (*CashFlowView, error) {
	view := &CashFlowView{ClientCashFlow: flow}

	var portfolio models.Portfolio
	if err := DB.Where("id = ?", flow.PortfolioID).First(&portfolio).Error; err == nil {
		view.PortfolioName = portfolio.Name
	}
	if flow.ClientID != nil {
		if profile, err := getClientProfile(*flow.ClientID); err == nil {
			view.ClientName = clientDisplayName(*profile)
		}
	}

	if flow.CashAccountID != nil {
		if account, err := getCashAccount(*flow.CashAccountID); err == nil {
			view.CashAccountLabel = fmt.Sprintf("%s %s ending %s",
				account.BankName, account.Currency, account.Last4)
		}
	}

	if flow.DraftID == nil {
		return view, nil
	}
	var draft models.TransactionDraft
	if err := DB.Where("id = ?", *flow.DraftID).First(&draft).Error; err != nil {
		return view, nil
	}
	view.DraftState = draft.State
	if draft.PostedTransactionID == nil {
		return view, nil
	}
	view.Posted = true
	view.LedgerTransaction = *draft.PostedTransactionID
	var posted models.LedgerTransaction
	if err := DB.Where("id = ?", *draft.PostedTransactionID).First(&posted).Error; err == nil {
		view.LedgerReference = posted.Reference
	}
	return view, nil
}

// getPortfolioRow reads the raw row. GetPortfolio returns a summary with
// figures computed from the orders, and none of that is wanted here.
func getPortfolioRow(portfolioID string) (*models.Portfolio, error) {
	if portfolioID == "" {
		return nil, BadRequest("Name the portfolio the money moved through")
	}
	var portfolio models.Portfolio
	if err := DB.Where("id = ?", portfolioID).First(&portfolio).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("Portfolio not found")
		}
		return nil, err
	}
	return &portfolio, nil
}

func nextCashFlowReference(tx *gorm.DB) (string, error) {
	var next int64
	if err := tx.Raw(`SELECT nextval('cash_flow_reference_seq')`).Scan(&next).Error; err != nil {
		return "", err
	}
	return fmt.Sprintf("CF%08d", next), nil
}

// titleWord is search.go's — one rendering of a status word for the whole
// package rather than two that could drift.
