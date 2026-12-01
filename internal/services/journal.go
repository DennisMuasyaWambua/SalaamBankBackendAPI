package services

// The journal engine: the one way money reaches the ledger.
//
// This is the v8 template's accounting model. Every money event is a
// balanced journal of any number of lines, each line tagged with the client,
// portfolio, custodian and investment it belongs to. A journal is captured
// as a DRAFT or PENDING, waits for a different person to approve it while
// maker-checker is on, and only then writes its lines to journal_entries —
// which therefore only ever holds posted figures, so every ledger report
// stays free of unapproved amounts without having to filter for them.
//
// The controls, in the template's order:
//
//	capture   date in an open period, active postable accounts, no negative
//	          amounts, at least two lines, balanced in the journal's own
//	          currency (and in base currency, any rounding residue absorbed by
//	          the largest line on the short side), cash available counting
//	          pending outflows as well as posted ones.
//	approve   a different person (while maker-checker is on), still an open
//	          period, and no client's custody cash driven below zero.
//	reject    a checker, or the maker withdrawing it, with a reason.
//	reverse   a new journal with every line swapped, itself approved like any
//	          other; the original becomes REVERSED once it posts. A reversal
//	          is never itself reversed.
//
// A journal tagged to a client may ask for allocation: the engine works out
// the net profit or loss of its income and expense lines and adds
// Dr 3130 / Cr the client's trust account for it (the reverse for a loss),
// so every income and cost booked for a client reaches what the client is
// owed.
//
// While the ledger is not yet the book of record (see figures_source in
// system_settings.go) a cash shortfall is flagged on the journal rather than
// refused: the ledger's cash may still be incomplete for a portfolio whose
// money lived only in its placement amount, and refusing on that basis would
// stop real business. Once the ledger is the book of record the shortfall
// refuses the posting, as the template does.

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Journal sources: which module raised a journal.
const (
	JournalSourceManual         = "MANUAL"
	JournalSourceClientFunds    = "CLIENT_FUNDS"
	JournalSourceInvestment     = "INVESTMENT"
	JournalSourceProperty       = "PROPERTY"
	JournalSourceReceivables    = "RECEIVABLES"
	JournalSourcePayables       = "PAYABLES"
	JournalSourceBanking        = "BANKING"
	JournalSourceOpeningBalance = "OPENING_BALANCE"
	JournalSourceValuation      = "VALUATION"
)

// JournalLineInput is one line as a maker or a module describes it.
type JournalLineInput struct {
	Account       string  `json:"account"`
	Debit         float64 `json:"debit"`
	Credit        float64 `json:"credit"`
	ClientID      string  `json:"client_id"`
	PortfolioID   string  `json:"portfolio_id"`
	CustodianID   string  `json:"custodian_id"`
	OrderID       string  `json:"order_id"`
	InvestmentRef string  `json:"investment_ref"`
	Category      string  `json:"category"`
	Narrative     string  `json:"narrative"`

	// Base-currency figures carried exactly rather than restated at the
	// journal's rate — a reversal mirroring the entry it backs out.
	baseDebit, baseCredit float64
	exactBase             bool
}

// JournalInput is one journal to capture.
type JournalInput struct {
	TxnType  string
	Source   string
	Purpose  string
	Date     string
	Currency string
	// Base currency per unit of Currency; looked up on the journal's date
	// when not given.
	FXRate float64

	// The journal's own dimensions, and the default for any line that does
	// not name its own.
	ClientID           string
	PortfolioID        string
	CounterPortfolioID string
	OrderID            string
	CustodianID        string

	Reference   string
	Narration   string
	DocumentURL string
	Lines       []JournalLineInput

	// Allocate the net profit or loss to the client's trust funds.
	Allocate   bool
	Draft      bool
	IsOpening  bool
	Exceptions []string
	Meta       map[string]any

	// Check client cash availability at capture (pending outflows included).
	checkCash bool
	// Post at once regardless of maker-checker: a module whose own flow has
	// not yet moved onto approval, or an undo that must land in the same
	// transaction as the rest of it.
	postNow    bool
	reversalOf *models.Transaction
}

// lineDefaults are the dimensions a line takes when it does not name its own.
type lineDefaults struct {
	ClientID, PortfolioID, CustodianID, OrderID string
}

/* ---- Pure builders ---------------------------------------------------- */

// buildJournalLines validates a journal's lines against the chart and works
// out each one's base-currency figure. Pure, so every rule can be checked
// without a database.
func buildJournalLines(inputs []JournalLineInput, fxRate float64, defaults lineDefaults,
	accounts map[string]models.LedgerAccount) ([]models.JournalLine, error) {

	if fxRate <= 0 {
		return nil, BadRequest("The exchange rate must be greater than zero")
	}
	lines := make([]models.JournalLine, 0, len(inputs))
	for i, input := range inputs {
		debit, credit := round2(input.Debit), round2(input.Credit)
		if debit < 0 || credit < 0 {
			return nil, BadRequest(fmt.Sprintf("Line %d: negative amounts are not allowed", i+1))
		}
		if debit == 0 && credit == 0 {
			continue
		}
		if debit > 0 && credit > 0 {
			return nil, BadRequest(fmt.Sprintf("Line %d: a line is either a debit or a credit, not both", i+1))
		}
		code := strings.TrimSpace(input.Account)
		if code == "" {
			return nil, BadRequest(fmt.Sprintf("Line %d: choose the account it posts to", i+1))
		}
		account, known := accounts[code]
		if !known || !account.IsActive {
			return nil, BadRequest(fmt.Sprintf(
				"Line %d: ledger account %s is not set up. Add it to the chart of accounts before posting.", i+1, code))
		}
		if !account.Postable() {
			return nil, BadRequest(fmt.Sprintf(
				"Line %d: ledger account %s is a heading in the chart of accounts, not a postable account.", i+1, code))
		}

		line := models.JournalLine{
			Account:       code,
			Debit:         debit,
			Credit:        credit,
			ClientID:      firstNonBlank(input.ClientID, defaults.ClientID),
			PortfolioID:   firstNonBlank(input.PortfolioID, defaults.PortfolioID),
			CustodianID:   firstNonBlank(input.CustodianID, defaults.CustodianID),
			OrderID:       firstNonBlank(input.OrderID, defaults.OrderID),
			InvestmentRef: strings.TrimSpace(input.InvestmentRef),
			Category:      strings.TrimSpace(input.Category),
			Narrative:     strings.TrimSpace(input.Narrative),
		}
		if input.exactBase {
			line.BaseDebit, line.BaseCredit = round2(input.baseDebit), round2(input.baseCredit)
		} else {
			line.BaseDebit, line.BaseCredit = round2(debit*fxRate), round2(credit*fxRate)
		}
		lines = append(lines, line)
	}

	if len(lines) < 2 {
		return nil, BadRequest("A journal needs at least two lines")
	}
	totalDebit, totalCredit := lineTotals(lines)
	if math.Abs(totalDebit-totalCredit) > 0.005 {
		return nil, BadRequest(fmt.Sprintf("The journal does not balance: debits %s against credits %s",
			plainAmount(totalDebit), plainAmount(totalCredit)))
	}
	absorbBaseResidual(lines)
	return lines, nil
}

// lineTotals sums a journal's debits and credits in its own currency.
func lineTotals(lines []models.JournalLine) (debit, credit float64) {
	for _, line := range lines {
		debit += line.Debit
		credit += line.Credit
	}
	return round2(debit), round2(credit)
}

// baseTotals sums a journal's debits and credits in base currency.
func baseTotals(lines []models.JournalLine) (debit, credit float64) {
	for _, line := range lines {
		debit += line.BaseDebit
		credit += line.BaseCredit
	}
	return round2(debit), round2(credit)
}

// absorbBaseResidual makes a journal balance in base currency as well as in
// its own. Restating each line at the rate rounds each one separately, so a
// journal that balances to the cent in shillings can be a cent out in
// dollars; the template puts that cent on the largest line on the short side
// rather than inventing a rounding account for it.
func absorbBaseResidual(lines []models.JournalLine) {
	debit, credit := baseTotals(lines)
	difference := round2(debit - credit)
	if difference == 0 {
		return
	}
	largest := -1
	for i, line := range lines {
		if difference > 0 && line.BaseCredit > 0 && (largest < 0 || line.BaseCredit > lines[largest].BaseCredit) {
			largest = i
		}
		if difference < 0 && line.BaseDebit > 0 && (largest < 0 || line.BaseDebit > lines[largest].BaseDebit) {
			largest = i
		}
	}
	if largest < 0 {
		return
	}
	if difference > 0 {
		lines[largest].BaseCredit = round2(lines[largest].BaseCredit + difference)
	} else {
		lines[largest].BaseDebit = round2(lines[largest].BaseDebit - difference)
	}
}

// allocationLines are the two lines that carry a client journal's net profit
// or loss to the client's trust funds: Dr 3130 / Cr trust for a profit, the
// reverse for a loss, nothing when the journal touches no income or expense.
func allocationLines(lines []models.JournalLine, accounts map[string]models.LedgerAccount,
	clientID, portfolioID, trustAccount string) []models.JournalLine {

	var net, netBase float64
	for _, line := range lines {
		switch accounts[line.Account].Type {
		case models.AccountIncome, models.AccountExpense:
			net += line.Credit - line.Debit
			netBase += line.BaseCredit - line.BaseDebit
		}
	}
	net, netBase = round2(net), round2(netBase)
	if math.Abs(net) < 0.005 && math.Abs(netBase) < 0.005 {
		return nil
	}

	line := func(account string, debit, credit, baseDebit, baseCredit float64) models.JournalLine {
		return models.JournalLine{
			Account: account, Debit: debit, Credit: credit, BaseDebit: baseDebit, BaseCredit: baseCredit,
			ClientID: clientID, PortfolioID: portfolioID, Category: models.LineAlloc,
			Narrative: "Profit allocated to client trust funds",
		}
	}
	if netBase > 0 || (netBase == 0 && net > 0) {
		return []models.JournalLine{
			line(AccProfitAllocatedToClients, net, 0, netBase, 0),
			line(trustAccount, 0, net, 0, netBase),
		}
	}
	return []models.JournalLine{
		line(trustAccount, -net, 0, -netBase, 0),
		line(AccProfitAllocatedToClients, 0, -net, 0, -netBase),
	}
}

// fillJournalHeader sets the header's back-compatible single-pair fields
// from its lines: the first debit and credit account, and the journal's size
// as its total debits.
func fillJournalHeader(header *models.Transaction, lines []models.JournalLine) {
	header.Amount, _ = lineTotals(lines)
	header.BaseAmount, _ = baseTotals(lines)
	header.DebitAccount, header.CreditAccount = "", ""
	for _, line := range lines {
		if header.DebitAccount == "" && (line.Debit > 0 || line.BaseDebit > 0) {
			header.DebitAccount = line.Account
		}
		if header.CreditAccount == "" && (line.Credit > 0 || line.BaseCredit > 0) {
			header.CreditAccount = line.Account
		}
	}
}

/* ---- Capture ---------------------------------------------------------- */

// prepareJournal validates a journal and builds its header and lines without
// writing anything.
func prepareJournal(tx *gorm.DB, makerID int64, input JournalInput) (*models.Transaction, error) {
	txnType := strings.ToUpper(strings.TrimSpace(input.TxnType))
	if txnType == "" {
		txnType = models.TxnTypeJournal
	}
	date, err := requiredDate(input.Date)
	if err != nil {
		return nil, err
	}
	if err := assertJournalDateOpen(date); err != nil {
		return nil, err
	}
	currency := strings.ToUpper(strings.TrimSpace(input.Currency))
	if currency == "" {
		currency = baseCurrency
	}
	fxRate, err := journalFXRate(currency, date, input.FXRate)
	if err != nil {
		return nil, err
	}
	accounts, err := journalAccounts(tx)
	if err != nil {
		return nil, err
	}

	custodianID := strings.TrimSpace(input.CustodianID)
	if custodianID == "" {
		custodianID = portfolioCustodianID(tx, input.PortfolioID)
	}
	lines, err := buildJournalLines(input.Lines, fxRate, lineDefaults{
		ClientID: strings.TrimSpace(input.ClientID), PortfolioID: strings.TrimSpace(input.PortfolioID),
		CustodianID: custodianID, OrderID: strings.TrimSpace(input.OrderID),
	}, accounts)
	if err != nil {
		return nil, err
	}

	clientID := strings.TrimSpace(input.ClientID)
	if input.Allocate && clientID != "" {
		trust, err := clientFundsAccount(clientID)
		if err != nil {
			return nil, err
		}
		lines = append(lines, allocationLines(lines, accounts, clientID, strings.TrimSpace(input.PortfolioID), trust)...)
	}

	status := models.TxnPending
	if input.Draft {
		status = models.TxnDraft
	}
	reference := strings.TrimSpace(input.Reference)
	if reference == "" {
		reference = generateReference(txnType)
	}
	header := &models.Transaction{
		ID:                 uuid.NewString(),
		Reference:          reference,
		TxnType:            txnType,
		TxnDate:            date,
		PortfolioID:        optionalID(input.PortfolioID),
		ClientID:           optionalID(clientID),
		OrderID:            optionalID(input.OrderID),
		CounterPortfolioID: optionalID(input.CounterPortfolioID),
		Currency:           currency,
		FXRate:             fxRate,
		Narration:          strings.TrimSpace(input.Narration),
		DocumentURL:        strings.TrimSpace(input.DocumentURL),
		Status:             status,
		MakerID:            makerID,
		CreatedAt:          time.Now(),
		Source:             strings.TrimSpace(input.Source),
		Purpose:            strings.TrimSpace(input.Purpose),
		Meta:               models.JSONMap(input.Meta),
		ProposedLines:      lines,
		Exceptions:         models.StringList(input.Exceptions),
		IsOpening:          input.IsOpening,
	}
	if input.reversalOf != nil {
		header.ReversalOfID = &input.reversalOf.ID
	}
	fillJournalHeader(header, lines)
	return header, nil
}

// CaptureJournal records a journal — and posts it at once when maker-checker
// is off.
func CaptureJournal(actor *models.User, input JournalInput) (*models.Transaction, error) {
	var journal *models.Transaction
	err := DB.Transaction(func(tx *gorm.DB) error {
		var err error
		journal, err = captureJournalTx(tx, actor.ID, input)
		return err
	})
	if err != nil {
		return nil, err
	}
	auditJournal(actor, journal, "Captured journal")
	return journal, nil
}

// captureJournalTx is CaptureJournal inside a caller's own transaction.
func captureJournalTx(tx *gorm.DB, makerID int64, input JournalInput) (*models.Transaction, error) {
	journal, err := prepareJournal(tx, makerID, input)
	if err != nil {
		return nil, err
	}
	if input.checkCash && !input.Draft {
		if err := applyCashCheck(tx, journal, journal.ProposedLines, true); err != nil {
			return nil, err
		}
	}
	if err := tx.Create(journal).Error; err != nil {
		return nil, err
	}
	if !input.Draft && (input.postNow || !makerCheckerEnabledTx(tx)) {
		// Availability has just been checked against posted and pending
		// alike, which is the stricter of the two tests; posting at once
		// does not need the second.
		if err := postJournalTx(tx, makerID, journal, false); err != nil {
			return nil, err
		}
	}
	return journal, nil
}

// JournalRequest is a manual journal as the Accounting screen sends it.
type JournalRequest struct {
	Date        string             `json:"date"`
	Currency    string             `json:"currency"`
	FXRate      float64            `json:"fx_rate"`
	Reference   string             `json:"reference"`
	Narration   string             `json:"narration"`
	DocumentURL string             `json:"document_url"`
	Draft       bool               `json:"draft"`
	Lines       []JournalLineInput `json:"lines"`
}

func (request JournalRequest) input() JournalInput {
	return JournalInput{
		TxnType: models.TxnTypeJournal, Source: JournalSourceManual,
		Date: request.Date, Currency: request.Currency, FXRate: request.FXRate,
		Reference: request.Reference, Narration: request.Narration, DocumentURL: request.DocumentURL,
		Draft: request.Draft, Lines: request.Lines,
		// The template never allocates a manual journal: an adjustment says
		// exactly what it moves, client trust funds included.
		Allocate:  false,
		checkCash: true,
	}
}

// CaptureManualJournal records a maker's multi-line journal.
func CaptureManualJournal(actor *models.User, request JournalRequest) (*models.Transaction, error) {
	return CaptureJournal(actor, request.input())
}

// UpdateJournal changes a draft or pending journal. Only its maker may, and
// only before it posts: a posted journal is corrected by reversal.
func UpdateJournal(actor *models.User, journalID string, request JournalRequest) (*models.Transaction, error) {
	var updated *models.Transaction
	err := DB.Transaction(func(tx *gorm.DB) error {
		existing, err := lockJournal(tx, journalID)
		if err != nil {
			return err
		}
		if existing.Status != models.TxnDraft && existing.Status != models.TxnPending {
			return Conflict("Only a draft or pending journal can be edited; reverse a posted one instead")
		}
		if existing.MakerID != actor.ID {
			return Forbidden("Only whoever prepared this journal can edit it")
		}

		input := request.input()
		input.TxnType = existing.TxnType
		input.Source = existing.Source
		input.Purpose = existing.Purpose
		input.Draft = existing.Status == models.TxnDraft
		next, err := prepareJournal(tx, existing.MakerID, input)
		if err != nil {
			return err
		}
		next.ID = existing.ID
		next.CreatedAt = existing.CreatedAt
		if strings.TrimSpace(request.Reference) == "" {
			next.Reference = existing.Reference
		}
		if next.Status == models.TxnPending {
			if err := applyCashCheck(tx, next, next.ProposedLines, true); err != nil {
				return err
			}
		}
		if err := tx.Save(next).Error; err != nil {
			return err
		}
		updated = next
		return nil
	})
	if err != nil {
		return nil, err
	}
	auditJournal(actor, updated, "Edited journal before posting")
	return updated, nil
}

// SubmitJournal sends a draft for approval — and posts it at once when
// maker-checker is off.
func SubmitJournal(actor *models.User, journalID string) (*models.Transaction, error) {
	var journal *models.Transaction
	err := DB.Transaction(func(tx *gorm.DB) error {
		var err error
		journal, err = lockJournal(tx, journalID)
		if err != nil {
			return err
		}
		if journal.Status != models.TxnDraft {
			return Conflict("Only a draft can be submitted for approval")
		}
		lines, err := journalLinesOf(tx, journal)
		if err != nil {
			return err
		}
		if err := applyCashCheck(tx, journal, lines, true); err != nil {
			return err
		}
		journal.Status = models.TxnPending
		journal.MakerID = actor.ID
		if err := tx.Model(&models.Transaction{}).Where("id = ?", journal.ID).
			Updates(map[string]any{"status": journal.Status, "maker_id": actor.ID, "exceptions": journal.Exceptions}).Error; err != nil {
			return err
		}
		if !makerCheckerEnabledTx(tx) {
			return postJournalTx(tx, actor.ID, journal, false)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	auditJournal(actor, journal, "Submitted journal for approval")
	return journal, nil
}

/* ---- Approval --------------------------------------------------------- */

// ApproveJournal posts a pending journal: its lines reach the ledger and
// every report that reads it.
func ApproveJournal(actor *models.User, journalID string) (*models.Transaction, error) {
	var journal *models.Transaction
	err := DB.Transaction(func(tx *gorm.DB) error {
		var err error
		journal, err = lockJournal(tx, journalID)
		if err != nil {
			return err
		}
		switch journal.Status {
		case models.TxnPending:
		case models.TxnDraft:
			return Conflict("This journal is still a draft; submit it for approval first")
		case models.TxnPosted, models.TxnReversed:
			return Conflict("This journal has already been posted")
		default:
			return Conflict("This journal is " + strings.ToLower(journal.Status) + ", not pending")
		}
		if makerCheckerEnabledTx(tx) && journal.MakerID == actor.ID {
			return Forbidden("You prepared this journal, so a different person must approve it")
		}
		return postJournalTx(tx, actor.ID, journal, true)
	})
	if err != nil {
		return nil, err
	}
	auditJournal(actor, journal, "Approved and posted journal")
	return journal, nil
}

// RejectJournal turns a draft or pending journal down. It stays on record
// for the audit trail and has no accounting effect.
func RejectJournal(actor *models.User, journalID, reason string) (*models.Transaction, error) {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return nil, BadRequest("Say why the journal is being rejected")
	}
	var journal *models.Transaction
	err := DB.Transaction(func(tx *gorm.DB) error {
		var err error
		journal, err = lockJournal(tx, journalID)
		if err != nil {
			return err
		}
		if journal.Status != models.TxnPending && journal.Status != models.TxnDraft {
			return Conflict("Only a draft or pending journal can be rejected; reverse a posted one instead")
		}
		if journal.MakerID != actor.ID && !actor.HasPermission(PermAccountingPost) {
			return Forbidden("Only a checker, or whoever prepared it, can reject this journal")
		}

		now := time.Now()
		journal.Status = models.TxnRejected
		journal.RejectedByID = &actor.ID
		journal.RejectedAt = &now
		journal.RejectionReason = reason
		if err := tx.Model(&models.Transaction{}).Where("id = ?", journal.ID).Updates(map[string]any{
			"status": journal.Status, "rejected_by_id": actor.ID, "rejected_at": now, "rejection_reason": reason,
		}).Error; err != nil {
			return err
		}
		if hooks, found := journalHooks[journal.Purpose]; found && hooks.Rejected != nil && journal.ReversalOfID == nil {
			return hooks.Rejected(tx, journal)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	auditJournal(actor, journal, "Rejected journal: "+reason)
	return journal, nil
}

// ReverseJournal raises the journal that backs a posted one out: every line
// swapped, dated today (or the original's date, if that is later). It is
// approved like any other journal; the original is marked REVERSED when it
// posts.
func ReverseJournal(actor *models.User, journalID, reason, date string) (*models.Transaction, error) {
	original, err := loadTransaction(journalID)
	if err != nil {
		return nil, err
	}
	var reversal *models.Transaction
	err = DB.Transaction(func(tx *gorm.DB) error {
		var err error
		reversal, err = reverseJournalTx(tx, actor.ID, original, reason, date, false)
		return err
	})
	if err != nil {
		return nil, err
	}
	auditJournal(actor, reversal, "Raised reversal of "+original.Reference+": "+strings.TrimSpace(reason))
	return reversal, nil
}

// reverseJournalTx raises a reversal inside a caller's own transaction.
// postNow posts it at once whatever maker-checker says — for an undo that has
// to land together with the rest of what it undoes.
func reverseJournalTx(tx *gorm.DB, makerID int64, original *models.Transaction, reason, date string,
	postNow bool) (*models.Transaction, error) {

	if original.Status != models.TxnPosted {
		return nil, Conflict("Only a posted journal can be reversed; a pending one is rejected or edited instead")
	}
	if original.ReversalOfID != nil {
		return nil, Conflict("A reversal cannot itself be reversed — post a new adjustment instead")
	}
	var open int64
	if err := tx.Model(&models.Transaction{}).
		Where("reversal_of_id = ? AND status IN ?", original.ID,
			[]string{models.TxnDraft, models.TxnPending, models.TxnPosted}).
		Count(&open).Error; err != nil {
		return nil, err
	}
	if open > 0 {
		return nil, Conflict("This journal has already been reversed, or has a reversal waiting for approval")
	}
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return nil, BadRequest("Say why the journal is being reversed")
	}

	originalDate := normaliseDate(original.TxnDate)
	if strings.TrimSpace(date) == "" {
		date = time.Now().Format(dateLayout)
		if date < originalDate {
			date = originalDate
		}
	}

	var entries []models.JournalEntry
	if err := tx.Where("transaction_id = ?", original.ID).Order("created_at, id").Find(&entries).Error; err != nil {
		return nil, err
	}
	if len(entries) == 0 {
		return nil, Conflict("This journal has no posted lines to reverse")
	}
	fxRate := original.FXRate
	if fxRate <= 0 {
		fxRate = 1
	}
	lines := make([]JournalLineInput, 0, len(entries))
	for _, entry := range entries {
		native := entry.NativeAmount
		if strings.TrimSpace(entry.NativeCurrency) == "" {
			// A line written before lines carried their own currency.
			native = round2(entry.Amount / fxRate)
			if len(entries) == 2 {
				native = original.Amount
			}
		}
		line := JournalLineInput{
			Account: entry.AccountCode, ClientID: stringValue(entry.ClientID),
			PortfolioID: stringValue(entry.PortfolioID), CustodianID: stringValue(entry.CustodianID),
			OrderID: stringValue(entry.OrderID), InvestmentRef: entry.InvestmentRef,
			Category: entry.Category, Narrative: entry.LineNarrative, exactBase: true,
		}
		if entry.Side == models.SideDebit {
			line.Credit, line.baseCredit = native, entry.Amount
		} else {
			line.Debit, line.baseDebit = native, entry.Amount
		}
		lines = append(lines, line)
	}

	return captureJournalTx(tx, makerID, JournalInput{
		TxnType: original.TxnType, Source: original.Source, Purpose: original.Purpose,
		Date: date, Currency: original.Currency, FXRate: fxRate,
		ClientID: stringValue(original.ClientID), PortfolioID: stringValue(original.PortfolioID),
		CounterPortfolioID: stringValue(original.CounterPortfolioID), OrderID: stringValue(original.OrderID),
		Reference: "REV-" + original.Reference,
		Narration: fmt.Sprintf("Reversal of %s: %s", original.Reference, reason),
		Lines:     lines, IsOpening: original.IsOpening,
		Meta:    map[string]any{"reversing": original.ID},
		postNow: postNow, reversalOf: original,
	})
}

/* ---- Posting ---------------------------------------------------------- */

// postJournalTx writes a journal's lines to the ledger and marks it posted.
// checkCash runs the template's negative-cash test against posted figures.
func postJournalTx(tx *gorm.DB, checkerID int64, journal *models.Transaction, checkCash bool) error {
	if err := assertJournalDateOpen(normaliseDate(journal.TxnDate)); err != nil {
		return err
	}
	lines, err := journalLinesOf(tx, journal)
	if err != nil {
		return err
	}
	if checkCash {
		if err := applyCashCheck(tx, journal, lines, false); err != nil {
			return err
		}
	}
	if err := writeJournalLines(tx, journal, lines, journal.Narration); err != nil {
		return err
	}

	now := time.Now()
	journal.Status = models.TxnPosted
	journal.CheckerID = &checkerID
	journal.PostedAt = &now
	if err := tx.Model(&models.Transaction{}).Where("id = ?", journal.ID).Updates(map[string]any{
		"status": journal.Status, "checker_id": checkerID, "posted_at": now, "exceptions": journal.Exceptions,
	}).Error; err != nil {
		return err
	}

	if journal.ReversalOfID != nil {
		var original models.Transaction
		if err := tx.Where("id = ?", *journal.ReversalOfID).First(&original).Error; err != nil {
			return err
		}
		if err := tx.Model(&models.Transaction{}).Where("id = ?", original.ID).
			Update("status", models.TxnReversed).Error; err != nil {
			return err
		}
		original.Status = models.TxnReversed
		if hooks, found := journalHooks[original.Purpose]; found && hooks.Reversed != nil {
			return hooks.Reversed(tx, &original, journal)
		}
		return nil
	}
	if hooks, found := journalHooks[journal.Purpose]; found && hooks.Posted != nil {
		return hooks.Posted(tx, journal)
	}
	return nil
}

// writeJournalLines writes one posted journal's lines, all under one entry
// number.
func writeJournalLines(tx *gorm.DB, journal *models.Transaction, lines []models.JournalLine, narrative string) error {
	entryNo, err := nextEntryNo(tx)
	if err != nil {
		return err
	}
	if strings.TrimSpace(narrative) == "" {
		narrative = journal.Reference
	}
	currency := strings.ToUpper(strings.TrimSpace(journal.Currency))
	if currency == "" {
		currency = baseCurrency
	}
	fxRate := journal.FXRate
	if fxRate <= 0 {
		fxRate = 1
	}
	date := normaliseDate(journal.TxnDate)
	now := time.Now()

	entries := make([]models.JournalEntry, 0, len(lines))
	for _, line := range lines {
		side, base, native := models.SideDebit, line.BaseDebit, line.Debit
		if line.Debit == 0 && line.BaseDebit == 0 {
			side, base, native = models.SideCredit, line.BaseCredit, line.Credit
		}
		entries = append(entries, models.JournalEntry{
			ID:             uuid.NewString(),
			EntryNo:        entryNo,
			TransactionID:  journal.ID,
			EntryDate:      date,
			Narrative:      narrative,
			AccountCode:    line.Account,
			Side:           side,
			Amount:         base,
			Currency:       baseCurrency,
			CreatedAt:      now,
			ClientID:       optionalID(line.ClientID),
			PortfolioID:    optionalID(line.PortfolioID),
			CustodianID:    optionalID(line.CustodianID),
			OrderID:        optionalID(line.OrderID),
			InvestmentRef:  line.InvestmentRef,
			Category:       line.Category,
			LineNarrative:  line.Narrative,
			NativeAmount:   native,
			NativeCurrency: currency,
			FXRate:         fxRate,
		})
	}
	return tx.Create(&entries).Error
}

// writeJournalPair posts a transaction a module has already written as
// POSTED — the path every module took before the journal engine, kept so
// each one moves onto approval in its own time. It applies the same period
// lock and writes the same line dimensions as an approved journal does.
func writeJournalPair(tx *gorm.DB, transaction *models.Transaction, narrative string) error {
	if err := assertJournalDateOpen(normaliseDate(transaction.TxnDate)); err != nil {
		return err
	}
	lines, err := journalLinesOf(tx, transaction)
	if err != nil {
		return err
	}
	return writeJournalLines(tx, transaction, lines, narrative)
}

/* ---- Journal hooks ---------------------------------------------------- */

// journalHookSet lets a module's own record follow its journal: an order
// becomes approved when its placement posts, an invoice is paid when its
// receipt posts, and so on. Each runs inside the posting's own transaction.
type journalHookSet struct {
	Posted   func(tx *gorm.DB, journal *models.Transaction) error
	Rejected func(tx *gorm.DB, journal *models.Transaction) error
	Reversed func(tx *gorm.DB, original, reversal *models.Transaction) error
}

var journalHooks = map[string]journalHookSet{}

// registerJournalHooks installs a module's hooks for one journal purpose.
func registerJournalHooks(purpose string, hooks journalHookSet) {
	journalHooks[purpose] = hooks
}

/* ---- Lines of an existing journal ------------------------------------- */

// journalLinesOf is a journal's lines: the proposed lines it was captured
// with, or — for a transaction captured before journals carried lines — its
// single debit and credit, with dimensions taken from the header.
func journalLinesOf(tx *gorm.DB, journal *models.Transaction) ([]models.JournalLine, error) {
	if len(journal.ProposedLines) > 0 {
		return []models.JournalLine(journal.ProposedLines), nil
	}
	return legacyJournalLines(tx, journal)
}

// legacyJournalLines expresses a one-debit-one-credit transaction as two
// journal lines.
func legacyJournalLines(tx *gorm.DB, journal *models.Transaction) ([]models.JournalLine, error) {
	accounts, err := journalAccounts(tx)
	if err != nil {
		return nil, err
	}
	clientID := stringValue(journal.ClientID)
	portfolioID := stringValue(journal.PortfolioID)
	custodianID := portfolioCustodianID(tx, portfolioID)
	category := legacyLineCategory(journal, accounts)

	debit := models.JournalLine{
		Account: journal.DebitAccount, Debit: journal.Amount, BaseDebit: journal.BaseAmount,
		ClientID: clientID, PortfolioID: portfolioID, CustodianID: custodianID,
		OrderID: stringValue(journal.OrderID), Category: category,
	}
	credit := models.JournalLine{
		Account: journal.CreditAccount, Credit: journal.Amount, BaseCredit: journal.BaseAmount,
		ClientID: clientID, PortfolioID: portfolioID, CustodianID: custodianID,
		OrderID: stringValue(journal.OrderID), Category: category,
	}
	// A transfer pays out of one portfolio into another, possibly another
	// client's: the receiving side belongs to the counter portfolio.
	if journal.TxnType == models.TxnTypeTransfer && journal.CounterPortfolioID != nil {
		var counter models.Portfolio
		if err := tx.Select("id, client_id, custodian_id").Where("id = ?", *journal.CounterPortfolioID).
			First(&counter).Error; err == nil {
			credit.PortfolioID = counter.ID
			credit.ClientID = counter.ClientID
			credit.CustodianID = stringValue(counter.CustodianID)
		}
	}
	return []models.JournalLine{debit, credit}, nil
}

// legacyLineCategory is what a one-pair transaction's lines did to the
// client's money, read off its type.
func legacyLineCategory(journal *models.Transaction, accounts map[string]models.LedgerAccount) string {
	switch journal.TxnType {
	case models.TxnTypeReceipt:
		if strings.HasPrefix(journal.Narration, openingBalanceNarrationPrefix) {
			return models.LineOpening
		}
		return models.LineReceipt
	case models.TxnTypeInvestment:
		// The same type carries a placement out of cash and its principal
		// back in when it is released; money coming back is proceeds.
		if isCustodyCashAccount(journal.DebitAccount) {
			return models.LineProceeds
		}
		return models.LineInvestment
	case models.TxnTypeProfitReceived:
		return models.LineProceeds
	case models.TxnTypeFee:
		return models.LineFee
	case models.TxnTypeWithdrawal:
		return models.LineWithdrawal
	case models.TxnTypeTransfer:
		return models.LineTransfer
	case models.TxnTypeOpeningBalance:
		return models.LineOpening
	case models.TxnTypeJournal:
		// The accrual leg that carried a client's share straight out of
		// income onto their trust account, before allocation was the
		// engine's job: it is the allocation.
		debit, credit := accounts[journal.DebitAccount], accounts[journal.CreditAccount]
		if debit.Type == models.AccountIncome && credit.ParentCode == AccClientTrustFundsGroup {
			return models.LineAlloc
		}
	}
	return ""
}

/* ---- Cash availability ------------------------------------------------ */

// applyCashCheck runs the client cash test on a journal's lines. A shortfall
// refuses the journal once the ledger is the book of record, and is flagged
// on it until then.
func applyCashCheck(tx *gorm.DB, journal *models.Transaction, lines []models.JournalLine, includePending bool) error {
	shortfalls, err := cashShortfalls(tx, lines, includePending, journal.ID)
	if err != nil {
		return err
	}
	if len(shortfalls) == 0 {
		return nil
	}
	if LedgerIsBookOfRecord() {
		return Conflict(strings.Join(shortfalls, "; "))
	}
	for _, shortfall := range shortfalls {
		if !containsString(journal.Exceptions, shortfall) {
			journal.Exceptions = append(journal.Exceptions, shortfall)
		}
	}
	return nil
}

type clientCashKey struct{ account, clientID string }

// cashShortfalls lists every client custody cash account a journal would
// overdraw. includePending counts other journals still waiting for approval
// as already spent — the availability test at capture; the test at posting
// counts posted figures only.
func cashShortfalls(tx *gorm.DB, lines []models.JournalLine, includePending bool, excludeID string) ([]string, error) {
	effects := map[clientCashKey]float64{}
	for _, line := range lines {
		if line.ClientID == "" || !isCustodyCashAccount(line.Account) {
			continue
		}
		effects[clientCashKey{line.Account, line.ClientID}] += line.Debit - line.Credit
	}
	keys := make([]clientCashKey, 0, len(effects))
	for key, effect := range effects {
		if round2(effect) < 0 {
			keys = append(keys, key)
		}
	}
	if len(keys) == 0 {
		return nil, nil
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].account != keys[j].account {
			return keys[i].account < keys[j].account
		}
		return keys[i].clientID < keys[j].clientID
	})

	accounts, err := journalAccounts(tx)
	if err != nil {
		return nil, err
	}
	names, err := clientNameLookup()
	if err != nil {
		return nil, err
	}
	var shortfalls []string
	for _, key := range keys {
		available, err := clientCashBalance(tx, key.account, key.clientID, includePending, excludeID)
		if err != nil {
			return nil, err
		}
		need := round2(-effects[key])
		if round2(available-need) < -0.005 {
			name := names[key.clientID]
			if name == "" {
				name = key.clientID
			}
			shortfalls = append(shortfalls, fmt.Sprintf(
				"Insufficient client funds in %s for %s: available %s, this entry needs %s",
				accounts[key.account].Name, name, plainAmount(available), plainAmount(need)))
		}
	}
	return shortfalls, nil
}

// clientCashBalance is one client's balance on one custody cash account, in
// the account's own currency.
func clientCashBalance(tx *gorm.DB, account, clientID string, includePending bool, excludeID string) (float64, error) {
	var posted float64
	if err := tx.Model(&models.JournalEntry{}).
		Select(`COALESCE(SUM(CASE WHEN side = ? THEN 1 ELSE -1 END *
			CASE WHEN COALESCE(native_currency, '') <> '' THEN native_amount ELSE amount END), 0)`,
			models.SideDebit).
		Where("account_code = ? AND client_id = ?", account, clientID).
		Scan(&posted).Error; err != nil {
		return 0, err
	}
	if !includePending {
		return round2(posted), nil
	}

	var pending []models.Transaction
	query := tx.Where("status = ?", models.TxnPending)
	if excludeID != "" {
		query = query.Where("id <> ?", excludeID)
	}
	if err := query.Find(&pending).Error; err != nil {
		return 0, err
	}
	total := posted
	for i := range pending {
		lines, err := journalLinesOf(tx, &pending[i])
		if err != nil {
			return 0, err
		}
		for _, line := range lines {
			if line.Account == account && line.ClientID == clientID {
				total += line.Debit - line.Credit
			}
		}
	}
	return round2(total), nil
}

// ClientCashAvailable is what a client can still spend from one custody cash
// account: posted balance less every outflow still waiting for approval.
func ClientCashAvailable(clientID, account string) (float64, error) {
	return clientCashBalance(DB, account, clientID, true, "")
}

/* ---- Reading a journal ------------------------------------------------ */

// JournalLineView is one line as the journal screen shows it.
type JournalLineView struct {
	models.JournalLine
	AccountName   string `json:"account_name"`
	ClientName    string `json:"client_name,omitempty"`
	PortfolioName string `json:"portfolio_name,omitempty"`
}

// JournalView is a journal with its lines and its history.
type JournalView struct {
	TransactionSummary
	Lines    []JournalLineView   `json:"journal_lines"`
	Reversal *models.Transaction `json:"reversal,omitempty"`
	Audit    []models.AuditLog   `json:"audit"`
	// The reference of the journal this one reverses, when it is a reversal.
	ReversesReference string `json:"reverses_reference,omitempty"`
}

// GetJournal reads one journal: the lines it posted, or would post.
func GetJournal(journalID string) (*JournalView, error) {
	journal, err := loadTransaction(journalID)
	if err != nil {
		return nil, err
	}
	journal.TxnDate = normaliseDate(journal.TxnDate)
	summaries, err := decorateTransactions([]models.Transaction{*journal})
	if err != nil {
		return nil, err
	}

	var lines []models.JournalLine
	if journal.Status == models.TxnPosted || journal.Status == models.TxnReversed {
		var entries []models.JournalEntry
		if err := DB.Where("transaction_id = ?", journal.ID).Order("created_at, id").Find(&entries).Error; err != nil {
			return nil, err
		}
		for _, entry := range entries {
			lines = append(lines, lineFromEntry(entry))
		}
	} else if lines, err = journalLinesOf(DB, journal); err != nil {
		return nil, err
	}

	accounts, err := journalAccounts(DB)
	if err != nil {
		return nil, err
	}
	clientNames, err := clientNameLookup()
	if err != nil {
		return nil, err
	}
	portfolioNames, err := portfolioNameLookup()
	if err != nil {
		return nil, err
	}
	view := &JournalView{TransactionSummary: summaries[0], Lines: make([]JournalLineView, 0, len(lines))}
	for _, line := range lines {
		view.Lines = append(view.Lines, JournalLineView{
			JournalLine: line, AccountName: accounts[line.Account].Name,
			ClientName: clientNames[line.ClientID], PortfolioName: portfolioNames[line.PortfolioID],
		})
	}

	var reversal models.Transaction
	if err := DB.Where("reversal_of_id = ? AND status <> ?", journal.ID, models.TxnRejected).
		Order("created_at DESC").First(&reversal).Error; err == nil {
		view.Reversal = &reversal
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	if journal.ReversalOfID != nil {
		if original, err := loadTransaction(*journal.ReversalOfID); err == nil {
			view.ReversesReference = original.Reference
		}
	}
	if err := DB.Where("reference = ?", journal.Reference).Order("created_at DESC").Find(&view.Audit).Error; err != nil {
		return nil, err
	}
	return view, nil
}

// lineFromEntry reads a posted entry back as a journal line.
func lineFromEntry(entry models.JournalEntry) models.JournalLine {
	line := models.JournalLine{
		Account: entry.AccountCode, ClientID: stringValue(entry.ClientID),
		PortfolioID: stringValue(entry.PortfolioID), CustodianID: stringValue(entry.CustodianID),
		OrderID: stringValue(entry.OrderID), InvestmentRef: entry.InvestmentRef,
		Category: entry.Category, Narrative: entry.LineNarrative,
	}
	native := entry.NativeAmount
	if strings.TrimSpace(entry.NativeCurrency) == "" {
		native = entry.Amount
	}
	if entry.Side == models.SideDebit {
		line.Debit, line.BaseDebit = native, entry.Amount
	} else {
		line.Credit, line.BaseCredit = native, entry.Amount
	}
	return line
}

/* ---- Helpers ---------------------------------------------------------- */

// assertJournalDateOpen refuses a date on or before the latest locked day.
// The trigger in journal_schema.go is the database's half of the same rule.
func assertJournalDateOpen(date string) error {
	locked, err := LatestLockedDay()
	if err != nil {
		return err
	}
	if locked != "" && date <= locked {
		return Conflict(fmt.Sprintf(
			"%s is on or before %s, which is locked. Post in an open period, or have the day reopened first.",
			date, locked))
	}
	return nil
}

// journalFXRate is the base-currency value of one unit of currency.
func journalFXRate(currency, date string, supplied float64) (float64, error) {
	if currency == baseCurrency {
		return 1, nil
	}
	if supplied > 0 {
		return supplied, nil
	}
	if supplied < 0 {
		return 0, BadRequest("The exchange rate cannot be negative")
	}
	return holdingExchangeRate(currency, date)
}

// journalAccounts is the chart of accounts by code.
func journalAccounts(tx *gorm.DB) (map[string]models.LedgerAccount, error) {
	var accounts []models.LedgerAccount
	if err := tx.Find(&accounts).Error; err != nil {
		return nil, err
	}
	byCode := make(map[string]models.LedgerAccount, len(accounts))
	for _, account := range accounts {
		byCode[account.Code] = account
	}
	return byCode, nil
}

// portfolioCustodianID is the custodian a portfolio's assets are held with.
func portfolioCustodianID(tx *gorm.DB, portfolioID string) string {
	portfolioID = strings.TrimSpace(portfolioID)
	if portfolioID == "" {
		return ""
	}
	var portfolio models.Portfolio
	if err := tx.Select("id, custodian_id").Where("id = ?", portfolioID).First(&portfolio).Error; err != nil {
		return ""
	}
	return stringValue(portfolio.CustodianID)
}

// lockJournal reads a journal for update, so two people acting on it at the
// same moment cannot both succeed.
func lockJournal(tx *gorm.DB, journalID string) (*models.Transaction, error) {
	var journal models.Transaction
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", journalID).First(&journal).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, NotFound("Journal not found")
	}
	if err != nil {
		return nil, err
	}
	return &journal, nil
}

func auditJournal(actor *models.User, journal *models.Transaction, action string) {
	if journal == nil {
		return
	}
	RecordAudit(actor, AuditModuleAccounting, action, journal.Reference,
		fmt.Sprintf("%s %s %s — %s", strings.ToLower(journal.Status), journal.Currency,
			plainAmount(journal.Amount), journal.Narration))
}

func optionalID(value string) *string {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	return &value
}

func firstNonBlank(values ...string) string {
	for _, value := range values {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func containsString(list []string, want string) bool {
	for _, value := range list {
		if value == want {
			return true
		}
	}
	return false
}
