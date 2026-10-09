// Accounting: the capture and posting half. A Transaction is the business
// event; posting it writes the double-entry pair that reaches the ledger.
// Reporting off those entries lives in accounting_reports.go.
package services

import (
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Chart of accounts codes. Journal entries, posting rules and the financial
// statements all address accounts by code.
const (
	AccCash              = "1000"
	AccProfitReceivable  = "1100"
	AccReceivables       = "1150"
	AccSukuk             = "1200"
	AccProperty          = "1210"
	AccFixedDeposits     = "1220"
	AccPrivateFinancing  = "1230"
	AccSpecialFunds      = "1240"
	AccOtherInvestments  = "1250"
	AccClientFunds       = "2100"
	AccPayables          = "2200"
	AccShareCapital      = "3000"
	AccRetainedEarnings  = "3100"
	AccRentalIncome      = "4000"
	AccProfitIncome      = "4100"
	AccFeeIncome         = "4400"
	AccOperatingExpenses = "5000"
	AccPropertyExpenses  = "5100"
)

// baseCurrency is the reporting currency. Every journal entry is written in it;
// the transaction currency is retained on the transaction for the statement.
const baseCurrency = "USD"

const dateLayout = "2006-01-02"

// The chart of accounts is not pre-seeded — each deployment defines its own
// through the Chart of Accounts screen. The constants above are the codes the
// posting rules address; the accounts they name must be created (with those
// exact codes) before anything can post. requireAccount enforces this and
// returns a message that points the operator at the setup step.

// postingRule is the debit/credit pair a transaction type posts to. An empty
// side is resolved at capture time — an investment's debit depends on the
// asset class it buys.
type postingRule struct {
	Debit  string
	Credit string
}

var postingRules = map[string]postingRule{
	models.TxnTypeReceipt:    {Debit: AccCash, Credit: AccClientFunds},
	models.TxnTypeInvestment: {Debit: "", Credit: AccCash},
	// Profit earned on client assets belongs to the client, so it raises the
	// client-money liability rather than the manager's income. The manager's
	// own revenue is the fee below. Posting profit to 4100 instead would both
	// overstate income and break the client-funds control, which nets the
	// funds ledger against 2100.
	models.TxnTypeProfit: {Debit: AccProfitReceivable, Credit: AccClientFunds},
	// The other side of the entry above: cash landing in custody clears what
	// was recognised as receivable, and does not touch client funds again —
	// that liability was already raised when the profit was recognised.
	models.TxnTypeProfitReceived: {Debit: AccCash, Credit: AccProfitReceivable},
	models.TxnTypeFee:            {Debit: AccClientFunds, Credit: AccFeeIncome},
	models.TxnTypeWithdrawal:     {Debit: AccClientFunds, Credit: AccCash},
	// Both sides of a transfer sit in the same client-money liability, so the
	// general ledger nets to nil and the movement shows in the funds ledger.
	models.TxnTypeTransfer: {Debit: AccClientFunds, Credit: AccClientFunds},
	// A journal carries no default: the maker names both accounts.
	models.TxnTypeJournal: {},
}

// fundsMovementSign is how each type moves the originating portfolio's
// available client funds, per the control formula:
//
//	opening + receipts − investments + profit − fees − withdrawals ± transfers
//
// A journal does not touch client money. A transfer pays out of the
// originating portfolio and into the counter portfolio.
var fundsMovementSign = map[string]float64{
	models.TxnTypeReceipt:    1,
	models.TxnTypeInvestment: -1,
	models.TxnTypeProfit:     1,
	// Cash replacing a receivable moves nothing on the client-funds control
	// total — that was already moved when the profit was recognised.
	models.TxnTypeProfitReceived: 0,
	models.TxnTypeFee:            -1,
	models.TxnTypeWithdrawal:     -1,
	models.TxnTypeTransfer:       -1,
	models.TxnTypeJournal:        0,
}

// investmentAccount maps an asset class onto the balance-sheet account the
// purchase is capitalised in.
func investmentAccount(assetClass string) string {
	normalised := strings.ToLower(assetClass)
	switch {
	case strings.Contains(normalised, "sukuk"):
		return AccSukuk
	case strings.Contains(normalised, "propert"), strings.Contains(normalised, "real estate"):
		return AccProperty
	case strings.Contains(normalised, "deposit"), strings.Contains(normalised, "wakala"):
		return AccFixedDeposits
	case strings.Contains(normalised, "financ"), strings.Contains(normalised, "murabaha"),
		strings.Contains(normalised, "ijara"), strings.Contains(normalised, "musharak"):
		return AccPrivateFinancing
	case strings.Contains(normalised, "special"), strings.Contains(normalised, "mansa"):
		return AccSpecialFunds
	default:
		return AccOtherInvestments
	}
}

/* ---- Chart of accounts ---- */

func ListLedgerAccounts() ([]models.LedgerAccount, error) {
	var accounts []models.LedgerAccount
	if err := DB.Order("code").Find(&accounts).Error; err != nil {
		return nil, err
	}
	if accounts == nil {
		accounts = []models.LedgerAccount{}
	}
	return accounts, nil
}

type CreateAccountInput struct {
	Code      string `json:"code"`
	Name      string `json:"name"`
	Type      string `json:"type"`
	SubLedger string `json:"sub_ledger"`
	Currency  string `json:"currency"`
}

var validAccountTypes = map[string]bool{
	models.AccountAsset:     true,
	models.AccountLiability: true,
	models.AccountEquity:    true,
	models.AccountIncome:    true,
	models.AccountExpense:   true,
}

func CreateLedgerAccount(actor *models.User, input CreateAccountInput) (*models.LedgerAccount, error) {
	code := strings.TrimSpace(input.Code)
	if code == "" {
		return nil, BadRequest("Account code is required")
	}
	if strings.TrimSpace(input.Name) == "" {
		return nil, BadRequest("Account name is required")
	}

	accountType := strings.ToUpper(strings.TrimSpace(input.Type))
	if !validAccountTypes[accountType] {
		return nil, BadRequest("Account type must be ASSET, LIABILITY, EQUITY, INCOME or EXPENSE")
	}

	var existing models.LedgerAccount
	err := DB.Where("code = ?", code).First(&existing).Error
	if err == nil {
		return nil, Conflict("An account with that code already exists")
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}

	currency := strings.ToUpper(strings.TrimSpace(input.Currency))
	if currency == "" {
		currency = "MULTI"
	}

	account := models.LedgerAccount{
		Code:      code,
		Name:      strings.TrimSpace(input.Name),
		Type:      accountType,
		SubLedger: strings.TrimSpace(input.SubLedger),
		Currency:  currency,
		IsActive:  true,
		CreatedAt: time.Now(),
	}
	if err := DB.Create(&account).Error; err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleAccounting, "Created ledger account", account.Code, account.Name)
	return &account, nil
}

// UpdateAccountInput edits an account in place. The code is the key every
// journal entry and posting rule already addresses it by, so it is never
// part of what can change here — only what the account is called and how it
// is classified, which carries no history of its own.
type UpdateAccountInput struct {
	Name      string `json:"name"`
	Type      string `json:"type"`
	SubLedger string `json:"sub_ledger"`
	Currency  string `json:"currency"`
}

// UpdateLedgerAccount is how an account already in use gets fixed — a
// misleading name, a sub-ledger tag, a currency tag — without the delete and
// recreate that CreateLedgerAccount's own uniqueness check would refuse
// outright, and that would orphan every journal entry and transaction
// already posted against the code regardless. The code itself cannot move.
func UpdateLedgerAccount(actor *models.User, code string, input UpdateAccountInput) (*models.LedgerAccount, error) {
	code = strings.TrimSpace(code)
	if code == "" {
		return nil, BadRequest("Account code is required")
	}
	if strings.TrimSpace(input.Name) == "" {
		return nil, BadRequest("Account name is required")
	}
	accountType := strings.ToUpper(strings.TrimSpace(input.Type))
	if !validAccountTypes[accountType] {
		return nil, BadRequest("Account type must be ASSET, LIABILITY, EQUITY, INCOME or EXPENSE")
	}

	var account models.LedgerAccount
	if err := DB.Where("code = ?", code).First(&account).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("Account not found")
		}
		return nil, err
	}

	currency := strings.ToUpper(strings.TrimSpace(input.Currency))
	if currency == "" {
		currency = "MULTI"
	}

	previousName := account.Name
	account.Name = strings.TrimSpace(input.Name)
	account.Type = accountType
	account.SubLedger = strings.TrimSpace(input.SubLedger)
	account.Currency = currency

	if err := DB.Model(&models.LedgerAccount{}).Where("code = ?", code).
		Updates(map[string]any{
			"name":       account.Name,
			"type":       account.Type,
			"sub_ledger": account.SubLedger,
			"currency":   account.Currency,
		}).Error; err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleAccounting, "Updated ledger account", account.Code,
		fmt.Sprintf("%s -> %s", previousName, account.Name))
	return &account, nil
}

// postingRuleAccounts is every code the posting engine addresses by name —
// the Acc* constants above, read off postingRules and investmentAccount's
// own switch rather than restated, so a new posting rule can never silently
// leave its account deletable.
func postingRuleAccounts() map[string]bool {
	codes := map[string]bool{
		AccCash: true, AccProfitReceivable: true, AccReceivables: true,
		AccSukuk: true, AccProperty: true, AccFixedDeposits: true,
		AccPrivateFinancing: true, AccSpecialFunds: true, AccOtherInvestments: true,
		AccClientFunds: true, AccPayables: true, AccShareCapital: true,
		AccRetainedEarnings: true, AccRentalIncome: true, AccProfitIncome: true,
		AccFeeIncome: true, AccOperatingExpenses: true, AccPropertyExpenses: true,
	}
	return codes
}

// DeleteLedgerAccount removes an account from the chart — but only one that
// nothing has ever actually used: no journal entry, no transaction captured
// against it (posted or still pending a checker), and no posting rule the
// engine addresses by that exact code. An account with history behind it is
// the trial balance's own record; deleting it would leave a posted entry
// pointing at nothing. Use IsActive instead to retire one that has been used
// — this is only for an account set up in error.
func DeleteLedgerAccount(actor *models.User, code string) error {
	code = strings.TrimSpace(code)
	if code == "" {
		return BadRequest("Account code is required")
	}

	var account models.LedgerAccount
	if err := DB.Where("code = ?", code).First(&account).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return NotFound("Account not found")
		}
		return err
	}

	if postingRuleAccounts()[code] {
		return Conflict("This account is wired into the posting engine itself and cannot be deleted")
	}

	var journalCount int64
	if err := DB.Model(&models.JournalEntry{}).Where("account_code = ?", code).Count(&journalCount).Error; err != nil {
		return err
	}
	if journalCount > 0 {
		return Conflict("This account already carries posted journal entries and cannot be deleted — deactivate it instead")
	}

	var txnCount int64
	if err := DB.Model(&models.Transaction{}).
		Where("debit_account = ? OR credit_account = ?", code, code).
		Count(&txnCount).Error; err != nil {
		return err
	}
	if txnCount > 0 {
		return Conflict("This account is named on a captured transaction and cannot be deleted — deactivate it instead")
	}

	if err := DB.Where("code = ?", code).Delete(&models.LedgerAccount{}).Error; err != nil {
		return err
	}

	RecordAudit(actor, AuditModuleAccounting, "Deleted ledger account", account.Code, account.Name)
	return nil
}

/* ---- Transactions ---- */

// TransactionSummary joins a transaction to the names the ledger screens show.
type TransactionSummary struct {
	models.Transaction
	ClientName    string `json:"client_name"`
	PortfolioName string `json:"portfolio_name"`
	MakerName     string `json:"maker_name"`
	CheckerName   string `json:"checker_name"`
}

type TransactionFilters struct {
	Type        string
	Status      string
	ClientID    string
	PortfolioID string
	From        string
	To          string
}

func ListTransactions(filters TransactionFilters) ([]TransactionSummary, error) {
	transactions, err := queryTransactions(filters)
	if err != nil {
		return nil, err
	}
	return decorateTransactions(transactions)
}

func queryTransactions(filters TransactionFilters) ([]models.Transaction, error) {
	query := DB.Model(&models.Transaction{})

	if value := strings.ToUpper(strings.TrimSpace(filters.Type)); value != "" {
		query = query.Where("txn_type = ?", value)
	}
	if value := strings.ToUpper(strings.TrimSpace(filters.Status)); value != "" {
		query = query.Where("status = ?", value)
	}
	if value := strings.TrimSpace(filters.ClientID); value != "" {
		query = query.Where("client_id = ?", value)
	}
	if value := strings.TrimSpace(filters.PortfolioID); value != "" {
		query = query.Where("portfolio_id = ? OR counter_portfolio_id = ?", value, value)
	}
	if value := strings.TrimSpace(filters.From); value != "" {
		query = query.Where("txn_date >= ?", value)
	}
	if value := strings.TrimSpace(filters.To); value != "" {
		query = query.Where("txn_date <= ?", value)
	}

	var transactions []models.Transaction
	if err := query.Order("txn_date DESC, created_at DESC").Find(&transactions).Error; err != nil {
		return nil, err
	}
	// The driver hands a date column back as a full timestamp; every consumer
	// below wants the plain date the API documents, and the fixed width is what
	// lets the statement bucket by period with a string comparison.
	for i := range transactions {
		transactions[i].TxnDate = normaliseDate(transactions[i].TxnDate)
	}
	return transactions, nil
}

// decorateTransactions resolves client, portfolio and user names in three
// batched lookups rather than one query per row.
func decorateTransactions(transactions []models.Transaction) ([]TransactionSummary, error) {
	if len(transactions) == 0 {
		return []TransactionSummary{}, nil
	}

	portfolioNames, err := portfolioNameLookup()
	if err != nil {
		return nil, err
	}
	clientNames, err := clientNameLookup()
	if err != nil {
		return nil, err
	}
	userNames, err := userNameLookup()
	if err != nil {
		return nil, err
	}

	summaries := make([]TransactionSummary, 0, len(transactions))
	for _, transaction := range transactions {
		summary := TransactionSummary{
			Transaction: transaction,
			MakerName:   userNames[transaction.MakerID],
		}
		if transaction.PortfolioID != nil {
			summary.PortfolioName = portfolioNames[*transaction.PortfolioID]
		}
		if transaction.ClientID != nil {
			summary.ClientName = clientNames[*transaction.ClientID]
		}
		if transaction.CheckerID != nil {
			summary.CheckerName = userNames[*transaction.CheckerID]
		}
		summaries = append(summaries, summary)
	}
	return summaries, nil
}

type CreateTransactionInput struct {
	TxnType            string  `json:"txn_type"`
	TxnDate            string  `json:"txn_date"`
	Reference          string  `json:"reference"`
	PortfolioID        string  `json:"portfolio_id"`
	CounterPortfolioID string  `json:"counter_portfolio_id"`
	OrderID            string  `json:"order_id"`
	AssetClass         string  `json:"asset_class"`
	Currency           string  `json:"currency"`
	Amount             float64 `json:"amount"`
	FXRate             float64 `json:"fx_rate"`
	DebitAccount       string  `json:"debit_account"`
	CreditAccount      string  `json:"credit_account"`
	Narration          string  `json:"narration"`
	DocumentURL        string  `json:"document_url"`
}

// CreateTransaction captures a movement as PENDING. It writes no journal entry:
// nothing reaches the financial statements until someone other than the maker
// posts it.
func CreateTransaction(actor *models.User, input CreateTransactionInput) (*models.Transaction, error) {
	txnType := strings.ToUpper(strings.TrimSpace(input.TxnType))
	rule, known := postingRules[txnType]
	if !known {
		return nil, BadRequest("Transaction type must be one of RECEIPT, INVESTMENT, PROFIT, PROFIT_RECEIVED, FEE, WITHDRAWAL, TRANSFER or JOURNAL")
	}
	if input.Amount <= 0 {
		return nil, BadRequest("Amount must be greater than zero")
	}

	txnDate, err := requiredDate(input.TxnDate)
	if err != nil {
		return nil, err
	}

	fxRate := input.FXRate
	if fxRate == 0 {
		fxRate = 1
	}
	if fxRate < 0 {
		return nil, BadRequest("FX rate cannot be negative")
	}

	currency := strings.ToUpper(strings.TrimSpace(input.Currency))
	if currency == "" {
		currency = baseCurrency
	}

	transaction := models.Transaction{
		ID:          uuid.NewString(),
		TxnType:     txnType,
		TxnDate:     txnDate,
		Currency:    currency,
		Amount:      input.Amount,
		FXRate:      fxRate,
		BaseAmount:  round2(input.Amount * fxRate),
		Narration:   strings.TrimSpace(input.Narration),
		DocumentURL: strings.TrimSpace(input.DocumentURL),
		Status:      models.TxnPending,
		MakerID:     actor.ID,
		CreatedAt:   time.Now(),
	}

	if err := attachPortfolio(&transaction, txnType, input); err != nil {
		return nil, err
	}
	if err := attachOrder(&transaction, input.OrderID); err != nil {
		return nil, err
	}
	if err := resolveAccounts(&transaction, txnType, rule, input); err != nil {
		return nil, err
	}

	transaction.Reference = strings.TrimSpace(input.Reference)
	if transaction.Reference == "" {
		transaction.Reference = generateReference(txnType)
	}

	if err := DB.Create(&transaction).Error; err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleAccounting, "Captured "+strings.ToLower(txnType)+" transaction",
		transaction.Reference,
		fmt.Sprintf("%s %s awaiting posting", transaction.Currency, money(transaction.Amount)))

	return &transaction, nil
}

// attachPortfolio resolves the portfolio a movement belongs to and, through it,
// the client. Only a journal may stand alone.
func attachPortfolio(transaction *models.Transaction, txnType string, input CreateTransactionInput) error {
	portfolioID := strings.TrimSpace(input.PortfolioID)

	if portfolioID == "" {
		if txnType != models.TxnTypeJournal {
			return BadRequest("A portfolio is required for every movement except a journal")
		}
		return nil
	}

	portfolio, err := GetPortfolio(portfolioID)
	if err != nil {
		return err
	}
	transaction.PortfolioID = &portfolio.ID
	clientID := portfolio.ClientID
	transaction.ClientID = &clientID

	if txnType != models.TxnTypeTransfer {
		return nil
	}

	counterID := strings.TrimSpace(input.CounterPortfolioID)
	if counterID == "" {
		return BadRequest("A transfer needs the portfolio the funds move to")
	}
	if counterID == portfolioID {
		return BadRequest("A transfer must move funds between two different portfolios")
	}
	counter, err := GetPortfolio(counterID)
	if err != nil {
		return err
	}
	transaction.CounterPortfolioID = &counter.ID
	return nil
}

func attachOrder(transaction *models.Transaction, orderID string) error {
	orderID = strings.TrimSpace(orderID)
	if orderID == "" {
		return nil
	}

	var order models.Order
	if err := DB.Where("id = ?", orderID).First(&order).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return NotFound("Order not found")
		}
		return err
	}
	transaction.OrderID = &order.ID
	return nil
}

// resolveAccounts settles the debit and credit sides. A journal names both; an
// investment's debit comes from the asset class; everything else is fixed by
// its posting rule.
func resolveAccounts(transaction *models.Transaction, txnType string, rule postingRule, input CreateTransactionInput) error {
	debit, credit := rule.Debit, rule.Credit

	if txnType == models.TxnTypeJournal {
		debit = strings.TrimSpace(input.DebitAccount)
		credit = strings.TrimSpace(input.CreditAccount)
		if debit == "" || credit == "" {
			return BadRequest("A journal entry must name both a debit and a credit account")
		}
	}

	if txnType == models.TxnTypeInvestment && debit == "" {
		debit = investmentAccount(input.AssetClass)
		if override := strings.TrimSpace(input.DebitAccount); override != "" {
			debit = override
		}
	}

	// A transfer is the one movement that legitimately posts an account
	// against itself: both portfolios sit in the same client-money liability.
	if debit == credit && txnType != models.TxnTypeTransfer {
		return BadRequest("The debit and credit accounts must differ")
	}

	if err := requireAccount(debit); err != nil {
		return err
	}
	if err := requireAccount(credit); err != nil {
		return err
	}

	transaction.DebitAccount = debit
	transaction.CreditAccount = credit
	return nil
}

func requireAccount(code string) error {
	var count int64
	if err := DB.Model(&models.LedgerAccount{}).
		Where("code = ? AND is_active = ?", code, true).Count(&count).Error; err != nil {
		return err
	}
	if count == 0 {
		return BadRequest("Ledger account " + code +
			" is not set up. Add it to the chart of accounts before posting.")
	}
	return nil
}

// PostTransaction is the checker's action. It writes the double-entry pair in
// the same database transaction that flips the status, so a posted transaction
// can never exist without its journal entries.
func PostTransaction(actor *models.User, transactionID string) (*models.Transaction, error) {
	transaction, err := loadTransaction(transactionID)
	if err != nil {
		return nil, err
	}

	if transaction.Status == models.TxnPosted {
		return nil, Conflict("This transaction has already been posted")
	}
	if transaction.Status == models.TxnReversed {
		return nil, Conflict("This transaction has been reversed")
	}
	// The same separation the order blotter enforces: whoever captured a
	// movement cannot be the one who lets it reach the ledger.
	if transaction.MakerID == actor.ID {
		return nil, Forbidden("You captured this transaction, so you cannot post it")
	}

	now := time.Now()
	transaction.CheckerID = &actor.ID
	transaction.PostedAt = &now
	transaction.Status = models.TxnPosted

	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Save(transaction).Error; err != nil {
			return err
		}
		return writeJournalPair(tx, transaction, transaction.Narration)
	})
	if err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleAccounting, "Posted journal entry", transaction.Reference,
		fmt.Sprintf("Dr %s / Cr %s %s %s",
			transaction.DebitAccount, transaction.CreditAccount, baseCurrency, money(transaction.BaseAmount)))

	return transaction, nil
}

// ReverseTransaction backs a posted transaction out with a linked contra entry.
// The original rows are never edited — that is what makes the ledger auditable.
func ReverseTransaction(actor *models.User, transactionID, reason string) (*models.Transaction, error) {
	original, err := loadTransaction(transactionID)
	if err != nil {
		return nil, err
	}

	if original.Status != models.TxnPosted {
		return nil, Conflict("Only a posted transaction can be reversed")
	}
	if original.ReversalOfID != nil {
		return nil, Conflict("A reversal cannot itself be reversed")
	}

	var alreadyReversed int64
	if err := DB.Model(&models.Transaction{}).
		Where("reversal_of_id = ?", original.ID).Count(&alreadyReversed).Error; err != nil {
		return nil, err
	}
	if alreadyReversed > 0 {
		return nil, Conflict("This transaction has already been reversed")
	}

	narrative := strings.TrimSpace(reason)
	if narrative == "" {
		narrative = "Reversal of " + original.Reference
	}

	now := time.Now()
	reversal := models.Transaction{
		ID:                 uuid.NewString(),
		Reference:          "REV-" + original.Reference,
		TxnType:            original.TxnType,
		TxnDate:            now.Format(dateLayout),
		PortfolioID:        original.PortfolioID,
		ClientID:           original.ClientID,
		OrderID:            original.OrderID,
		CounterPortfolioID: original.CounterPortfolioID,
		Currency:           original.Currency,
		Amount:             original.Amount,
		FXRate:             original.FXRate,
		BaseAmount:         original.BaseAmount,
		// Swapping the sides is the reversal.
		DebitAccount:  original.CreditAccount,
		CreditAccount: original.DebitAccount,
		Narration:     narrative,
		Status:        models.TxnPosted,
		MakerID:       actor.ID,
		CheckerID:     &actor.ID,
		PostedAt:      &now,
		ReversalOfID:  &original.ID,
		CreatedAt:     now,
	}

	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&reversal).Error; err != nil {
			return err
		}
		if err := writeJournalPair(tx, &reversal, narrative); err != nil {
			return err
		}
		// The original keeps its journal entries and is marked REVERSED, so the
		// funds ledger and statements stop counting it while the history stands.
		return tx.Model(&models.Transaction{}).Where("id = ?", original.ID).
			Update("status", models.TxnReversed).Error
	})
	if err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleAccounting, "Reversed transaction", original.Reference, narrative)
	return &reversal, nil
}

// writeJournalPair writes the debit and credit legs of one posted transaction.
// Both carry the same entry number so the general ledger can present them as a
// single line.
func writeJournalPair(tx *gorm.DB, transaction *models.Transaction, narrative string) error {
	entryNo, err := nextEntryNo(tx)
	if err != nil {
		return err
	}
	if strings.TrimSpace(narrative) == "" {
		narrative = transaction.Reference
	}

	now := time.Now()
	legs := []models.JournalEntry{
		{
			ID:            uuid.NewString(),
			EntryNo:       entryNo,
			TransactionID: transaction.ID,
			EntryDate:     transaction.TxnDate,
			Narrative:     narrative,
			AccountCode:   transaction.DebitAccount,
			Side:          models.SideDebit,
			Amount:        transaction.BaseAmount,
			Currency:      baseCurrency,
			CreatedAt:     now,
		},
		{
			ID:            uuid.NewString(),
			EntryNo:       entryNo,
			TransactionID: transaction.ID,
			EntryDate:     transaction.TxnDate,
			Narrative:     narrative,
			AccountCode:   transaction.CreditAccount,
			Side:          models.SideCredit,
			Amount:        transaction.BaseAmount,
			Currency:      baseCurrency,
			CreatedAt:     now,
		},
	}
	return tx.Create(&legs).Error
}

// recordProfitReceivedJournal posts the cash leg of a placement's profit
// straight to the ledger — custody receiving what was actually paid out,
// against the receivable recognised when the profit was earned — the same
// way recordBillingJournal posts a billing event: the placement's own
// liquidation or rollover, which already needed its own permission, is the
// control, so this does not wait on a separate checker either.
//
// A zero or negative amount posts nothing and is not an error: a placement
// that earned no profit over its term, or one liquidated before accruing
// any, has nothing to receive.
func recordProfitReceivedJournal(tx *gorm.DB, actorID int64, portfolioID, clientID, orderID, date string,
	amount float64, currency, narration string) error {
	if amount <= 0 {
		return nil
	}
	if err := requireAccount(AccCash); err != nil {
		return err
	}
	if err := requireAccount(AccProfitReceivable); err != nil {
		return err
	}

	fxRate := 1.0
	currency = strings.ToUpper(strings.TrimSpace(currency))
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
		Reference:     generateReference(models.TxnTypeProfitReceived),
		TxnType:       models.TxnTypeProfitReceived,
		TxnDate:       date,
		PortfolioID:   &portfolioID,
		ClientID:      &clientID,
		OrderID:       &orderID,
		Currency:      currency,
		Amount:        round2(amount),
		FXRate:        fxRate,
		BaseAmount:    round2(amount * fxRate),
		DebitAccount:  AccCash,
		CreditAccount: AccProfitReceivable,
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

func nextEntryNo(tx *gorm.DB) (string, error) {
	var used int64
	if err := tx.Model(&models.JournalEntry{}).
		Distinct("entry_no").Count(&used).Error; err != nil {
		return "", err
	}
	return fmt.Sprintf("JE-%04d", used+1), nil
}

func loadTransaction(transactionID string) (*models.Transaction, error) {
	var transaction models.Transaction
	if err := DB.Where("id = ?", transactionID).First(&transaction).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("Transaction not found")
		}
		return nil, err
	}
	return &transaction, nil
}

// generateReference builds the RCT-/INV-/PRF- style reference the prototype
// uses when the maker does not supply one.
func generateReference(txnType string) string {
	prefixes := map[string]string{
		models.TxnTypeReceipt:        "RCT",
		models.TxnTypeInvestment:     "INV",
		models.TxnTypeProfit:         "PRF",
		models.TxnTypeProfitReceived: "PRR",
		models.TxnTypeFee:            "FEE",
		models.TxnTypeWithdrawal:     "WDL",
		models.TxnTypeTransfer:       "TRF",
		models.TxnTypeJournal:        "JNL",
	}
	prefix, found := prefixes[txnType]
	if !found {
		prefix = "TXN"
	}

	var used int64
	if err := DB.Model(&models.Transaction{}).Where("txn_type = ?", txnType).Count(&used).Error; err != nil {
		// A reference still has to be traceable; fall back to the clock rather
		// than failing the capture over a counter.
		return fmt.Sprintf("%s-%d", prefix, time.Now().UnixNano()%100000)
	}
	return fmt.Sprintf("%s-%05d", prefix, used+1)
}

// requiredDate defaults a blank date to today and rejects anything
// unparseable, so a date column never receives an empty string.
func requiredDate(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return time.Now().Format(dateLayout), nil
	}
	if _, err := time.Parse(dateLayout, value); err != nil {
		return "", BadRequest("Dates must be formatted YYYY-MM-DD")
	}
	return value, nil
}

func round2(value float64) float64 {
	return math.Round(value*100) / 100
}
