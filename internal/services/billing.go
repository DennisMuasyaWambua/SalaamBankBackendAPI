package services

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// This file implements the accounts-receivable (invoices) and accounts-payable
// (bills) sub-ledgers, plus the banking feed and the overview totals the
// accounting home screen shows. Every state change posts through the same
// double-entry ledger the rest of accounting uses, so the trial balance, P&L
// and balance sheet stay consistent without a separate posting step.

/* ---- Inputs ---- */

type CreateInvoiceInput struct {
	Number   string `json:"number"`
	Customer string `json:"customer"`
	ClientID string `json:"client_id"`
	// Set by the property module on a rent invoice; the accounting screen
	// leaves them blank.
	LeaseID       string  `json:"lease_id"`
	PropertyID    string  `json:"property_id"`
	Period        string  `json:"period"`
	Kind          string  `json:"kind"`
	IssueDate     string  `json:"issue_date"`
	DueDate       string  `json:"due_date"`
	IncomeAccount string  `json:"income_account"`
	Currency      string  `json:"currency"`
	Amount        float64 `json:"amount"`
	FXRate        float64 `json:"fx_rate"`
	Description   string  `json:"description"`

	// Set by the property module on a rent invoice raised from a rent
	// schedule row; left zero on any other invoice. See Invoice's own
	// comment in internal/models.
	RentAmount    float64 `json:"rent_amount"`
	ServiceAmount float64 `json:"service_amount"`
	TaxAmount     float64 `json:"tax_amount"`
	ClientShare   float64 `json:"client_share"`
	SIBKShare     float64 `json:"sibk_share"`
}

type CreateBillInput struct {
	Number   string `json:"number"`
	Supplier string `json:"supplier"`
	Category string `json:"category"`
	// Set by the property module on a property cost.
	PropertyID     string  `json:"property_id"`
	IssueDate      string  `json:"issue_date"`
	DueDate        string  `json:"due_date"`
	ExpenseAccount string  `json:"expense_account"`
	Currency       string  `json:"currency"`
	Amount         float64 `json:"amount"`
	FXRate         float64 `json:"fx_rate"`
	Description    string  `json:"description"`
}

// PaymentInput applies money to an invoice or a bill. A blank BankAccount
// falls back to the operating cash account.
type PaymentInput struct {
	Amount      float64 `json:"amount"`
	PaymentDate string  `json:"payment_date"`
	BankAccount string  `json:"bank_account"`
	FXRate      float64 `json:"fx_rate"`
	Reference   string  `json:"reference"`
}

/* ---- Invoices (accounts receivable) ---- */

func ListInvoices() ([]models.Invoice, error) {
	var invoices []models.Invoice
	if err := DB.Order("issue_date DESC, created_at DESC").Find(&invoices).Error; err != nil {
		return nil, err
	}
	return invoices, nil
}

// CreateInvoice raises a receivable: Dr Accounts Receivable, Cr the income
// account it bills to. The invoice opens unpaid.
func CreateInvoice(actor *models.User, input CreateInvoiceInput) (*models.Invoice, error) {
	customer := strings.TrimSpace(input.Customer)
	if customer == "" {
		return nil, BadRequest("A customer or client is required")
	}
	if input.Amount <= 0 {
		return nil, BadRequest("The invoice amount must be greater than zero")
	}
	income := strings.TrimSpace(input.IncomeAccount)
	if income == "" {
		income = AccFeeIncome
	}
	if err := requireAccount(income); err != nil {
		return nil, err
	}
	if err := requireAccount(AccReceivables); err != nil {
		return nil, err
	}

	issue, err := requiredDate(input.IssueDate)
	if err != nil {
		return nil, err
	}
	due, err := optionalBillingDate(input.DueDate)
	if err != nil {
		return nil, err
	}

	invoice := models.Invoice{
		ID:            uuid.NewString(),
		Number:        billingNumber(input.Number, "INV"),
		Customer:      customer,
		Kind:          strings.TrimSpace(input.Kind),
		Period:        strings.TrimSpace(input.Period),
		IssueDate:     issue,
		DueDate:       due,
		IncomeAccount: income,
		Currency:      currencyOrBase(input.Currency),
		Amount:        round2(input.Amount),
		Paid:          0,
		Status:        models.BillingOpen,
		Description:   strings.TrimSpace(input.Description),
		CreatedBy:     actor.ID,
		CreatedAt:     time.Now(),
		RentAmount:    round2(input.RentAmount),
		ServiceAmount: round2(input.ServiceAmount),
		TaxAmount:     round2(input.TaxAmount),
		ClientShare:   round2(input.ClientShare),
		SIBKShare:     round2(input.SIBKShare),
	}
	if clientID := strings.TrimSpace(input.ClientID); clientID != "" {
		invoice.ClientID = &clientID
	}
	if leaseID := strings.TrimSpace(input.LeaseID); leaseID != "" {
		invoice.LeaseID = &leaseID
	}
	if propertyID := strings.TrimSpace(input.PropertyID); propertyID != "" {
		invoice.PropertyID = &propertyID
	}

	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&invoice).Error; err != nil {
			return err
		}
		return recordBillingJournal(tx, actor.ID, issue, AccReceivables, income,
			invoice.Amount, input.FXRate, invoice.Currency,
			"Invoice "+invoice.Number+" — "+customer)
	})
	if err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleAccounting, "Raised invoice", invoice.Number,
		customer+" "+invoice.Currency+" "+plainAmount(invoice.Amount))
	return &invoice, nil
}

// ReceiveInvoicePayment clears part or all of a receivable into cash: Dr Cash,
// Cr Accounts Receivable.
func ReceiveInvoicePayment(actor *models.User, invoiceID string, input PaymentInput) (*models.Invoice, error) {
	var invoice models.Invoice
	if err := DB.Where("id = ?", invoiceID).First(&invoice).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("Invoice not found")
		}
		return nil, err
	}

	amount, cash, date, err := preparePayment(input, invoice.Amount-invoice.Paid, "invoice")
	if err != nil {
		return nil, err
	}

	invoice.Paid = round2(invoice.Paid + amount)
	invoice.Status = settledStatus(invoice.Paid, invoice.Amount)

	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&invoice).Updates(map[string]any{"paid": invoice.Paid, "status": invoice.Status}).Error; err != nil {
			return err
		}
		return recordBillingJournal(tx, actor.ID, date, cash, AccReceivables,
			amount, input.FXRate, invoice.Currency,
			"Receipt against invoice "+invoice.Number)
	})
	if err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleAccounting, "Received invoice payment", invoice.Number,
		invoice.Currency+" "+plainAmount(amount))
	return &invoice, nil
}

/* ---- Bills (accounts payable) ---- */

func ListBills() ([]models.Bill, error) {
	var bills []models.Bill
	if err := DB.Order("issue_date DESC, created_at DESC").Find(&bills).Error; err != nil {
		return nil, err
	}
	return bills, nil
}

// CreateBill accrues a payable: Dr the expense account, Cr Payables.
func CreateBill(actor *models.User, input CreateBillInput) (*models.Bill, error) {
	supplier := strings.TrimSpace(input.Supplier)
	if supplier == "" {
		return nil, BadRequest("A supplier is required")
	}
	if input.Amount <= 0 {
		return nil, BadRequest("The bill amount must be greater than zero")
	}
	expense := strings.TrimSpace(input.ExpenseAccount)
	if expense == "" {
		expense = AccOperatingExpenses
	}
	if err := requireAccount(expense); err != nil {
		return nil, err
	}
	if err := requireAccount(AccPayables); err != nil {
		return nil, err
	}

	issue, err := requiredDate(input.IssueDate)
	if err != nil {
		return nil, err
	}
	due, err := optionalBillingDate(input.DueDate)
	if err != nil {
		return nil, err
	}

	currency := currencyOrBase(input.Currency)
	amount := round2(input.Amount)
	if err := rejectDuplicateBill(actor.ID, supplier, expense, currency, issue, amount); err != nil {
		return nil, err
	}

	bill := models.Bill{
		ID:             uuid.NewString(),
		Number:         billingNumber(input.Number, "BILL"),
		Supplier:       supplier,
		Category:       strings.TrimSpace(input.Category),
		IssueDate:      issue,
		DueDate:        due,
		ExpenseAccount: expense,
		Currency:       currency,
		Amount:         amount,
		Paid:           0,
		Status:         models.BillingOpen,
		Description:    strings.TrimSpace(input.Description),
		CreatedBy:      actor.ID,
		CreatedAt:      time.Now(),
	}
	if propertyID := strings.TrimSpace(input.PropertyID); propertyID != "" {
		bill.PropertyID = &propertyID
	}

	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&bill).Error; err != nil {
			return err
		}
		return recordBillingJournal(tx, actor.ID, issue, expense, AccPayables,
			bill.Amount, input.FXRate, bill.Currency,
			"Bill "+bill.Number+" — "+supplier)
	})
	if err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleAccounting, "Entered bill", bill.Number,
		supplier+" "+bill.Currency+" "+plainAmount(bill.Amount))
	return &bill, nil
}

// duplicateBillWindow is how long a repeat of the same bill, from the same
// preparer, reads as a double submission rather than a second genuine bill —
// a double-click or a frontend retry on a slow response lands within
// seconds; a supplier's own second invoice for the same amount practically
// never does. Short enough that a preparer who really does mean to enter two
// identical bills just waits it out rather than needing an override.
const duplicateBillWindow = 2 * time.Minute

// rejectDuplicateBill refuses a bill that only auto-numbering would have let
// through twice. billingNumber's own auto-generated number is unique to the
// second, so two submissions of the same blank-numbered bill more than a
// second apart — the common case for a double-click or a retried request —
// each get a different number, sail past Bill.Number's unique index, and
// each post their own Dr expense / Cr payables leg: a genuine double
// posting, not merely a duplicate row. This catches that by refusing a
// second bill with the same supplier, expense account, currency and amount
// from the same preparer within duplicateBillWindow, regardless of what
// number either carries.
func rejectDuplicateBill(preparerID int64, supplier, expenseAccount, currency, issueDate string, amount float64) error {
	var count int64
	if err := DB.Model(&models.Bill{}).
		Where("created_by = ? AND supplier = ? AND expense_account = ? AND currency = ? AND issue_date = ? AND amount = ? AND created_at > ?",
			preparerID, supplier, expenseAccount, currency, issueDate, amount, time.Now().Add(-duplicateBillWindow)).
		Count(&count).Error; err != nil {
		return err
	}
	if count > 0 {
		return Conflict(fmt.Sprintf(
			"A bill for %s — %s %s, dated %s — was just entered; wait a couple of minutes if this is really a second, separate bill",
			supplier, currency, plainAmount(amount), issueDate))
	}
	return nil
}

// PayBill clears part or all of a payable out of cash: Dr Payables, Cr Cash.
func PayBill(actor *models.User, billID string, input PaymentInput) (*models.Bill, error) {
	var bill models.Bill
	if err := DB.Where("id = ?", billID).First(&bill).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("Bill not found")
		}
		return nil, err
	}

	amount, cash, date, err := preparePayment(input, bill.Amount-bill.Paid, "bill")
	if err != nil {
		return nil, err
	}

	bill.Paid = round2(bill.Paid + amount)
	bill.Status = settledStatus(bill.Paid, bill.Amount)

	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&bill).Updates(map[string]any{"paid": bill.Paid, "status": bill.Status}).Error; err != nil {
			return err
		}
		return recordBillingJournal(tx, actor.ID, date, AccPayables, cash,
			amount, input.FXRate, bill.Currency,
			"Payment of bill "+bill.Number)
	})
	if err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleAccounting, "Paid bill", bill.Number,
		bill.Currency+" "+plainAmount(amount))
	return &bill, nil
}

/* ---- Banking feed ---- */

// BankMovement is one cash-account posting, presented as money in or out the
// way a bank statement reads.
type BankMovement struct {
	Date      string  `json:"date"`
	EntryNo   string  `json:"entry_no"`
	Account   string  `json:"account"`
	Narrative string  `json:"narrative"`
	Currency  string  `json:"currency"`
	MoneyIn   float64 `json:"money_in"`
	MoneyOut  float64 `json:"money_out"`
}

// cashAccounts are the general-ledger codes whose movements the banking feed
// presents. A debit to cash is money in; a credit is money out. The firm's
// chart keeps one cash account per custodian and currency rather than a
// single blended one, so the feed covers all of them.
var cashAccounts = []string{AccCashBOAKES, AccCashBOAUSD, AccCashAbsaKES, AccCashAbsaUSD, AccCashHouse}

// ListBankMovements is the banking feed, newest first — every custody and
// house cash account's own movements, capped at 200 rows. from/to narrow it
// to a date window (the dashboard's own cash-movement card uses this; the
// Accounting module's own Banking tab leaves both blank for its usual
// most-recent-200 view).
func ListBankMovements(from, to string) ([]BankMovement, error) {
	query := DB.Where("account_code IN ?", cashAccounts)
	if value := strings.TrimSpace(from); value != "" {
		query = query.Where("entry_date >= ?", value)
	}
	if value := strings.TrimSpace(to); value != "" {
		query = query.Where("entry_date <= ?", value)
	}
	var legs []models.JournalEntry
	if err := query.Order("entry_date DESC, created_at DESC").Limit(200).Find(&legs).Error; err != nil {
		return nil, err
	}

	movements := make([]BankMovement, 0, len(legs))
	for _, leg := range legs {
		m := BankMovement{
			Date:      leg.EntryDate,
			EntryNo:   leg.EntryNo,
			Account:   leg.AccountCode,
			Narrative: leg.Narrative,
			Currency:  leg.Currency,
		}
		if leg.Side == models.SideDebit {
			m.MoneyIn = leg.Amount
		} else {
			m.MoneyOut = leg.Amount
		}
		movements = append(movements, m)
	}
	return movements, nil
}

/* ---- Overview ---- */

// AgeingSummary buckets outstanding balances by how overdue they are, which is
// what the receivables and payables stat strips show.
type AgeingSummary struct {
	OpenCount   int64   `json:"open_count"`
	Outstanding float64 `json:"outstanding"`
	Current     float64 `json:"current"`
	Days1To30   float64 `json:"days_1_30"`
	Days31To90  float64 `json:"days_31_90"`
	Days90Plus  float64 `json:"days_90_plus"`
}

// BillingOverview is the accounting-home snapshot: receivables and payables
// ageing plus the counts the health panel lists.
type BillingOverview struct {
	Receivables     AgeingSummary `json:"receivables"`
	Payables        AgeingSummary `json:"payables"`
	JournalsPending int64         `json:"journals_pending"`
	BankAccounts    int64         `json:"bank_accounts"`
	BankMovements   int64         `json:"bank_movements"`
}

func GetBillingOverview() (*BillingOverview, error) {
	overview := &BillingOverview{}

	invoices, err := ListInvoices()
	if err != nil {
		return nil, err
	}
	for _, inv := range invoices {
		accumulateAgeing(&overview.Receivables, inv.Amount-inv.Paid, inv.DueDate, inv.IssueDate, inv.Status)
	}

	bills, err := ListBills()
	if err != nil {
		return nil, err
	}
	for _, bill := range bills {
		accumulateAgeing(&overview.Payables, bill.Amount-bill.Paid, bill.DueDate, bill.IssueDate, bill.Status)
	}

	if err := DB.Model(&models.Transaction{}).
		Where("txn_type = ? AND status = ?", models.TxnTypeJournal, models.TxnPending).
		Count(&overview.JournalsPending).Error; err != nil {
		return nil, err
	}
	if err := DB.Model(&models.LedgerAccount{}).
		Where("sub_ledger = ? AND is_active = ?", "Cash", true).
		Count(&overview.BankAccounts).Error; err != nil {
		return nil, err
	}
	if err := DB.Model(&models.JournalEntry{}).
		Where("account_code IN ?", cashAccounts).
		Count(&overview.BankMovements).Error; err != nil {
		return nil, err
	}

	return overview, nil
}

func accumulateAgeing(summary *AgeingSummary, outstanding float64, due, issue, status string) {
	if status == models.BillingPaid || outstanding <= 0 {
		return
	}
	summary.OpenCount++
	summary.Outstanding = round2(summary.Outstanding + outstanding)

	reference := due
	if strings.TrimSpace(reference) == "" {
		reference = issue
	}
	days := daysOverdue(reference)
	switch {
	case days <= 0:
		summary.Current = round2(summary.Current + outstanding)
	case days <= 30:
		summary.Days1To30 = round2(summary.Days1To30 + outstanding)
	case days <= 90:
		summary.Days31To90 = round2(summary.Days31To90 + outstanding)
	default:
		summary.Days90Plus = round2(summary.Days90Plus + outstanding)
	}
}

func daysOverdue(date string) int {
	parsed, err := time.Parse(dateLayout, strings.TrimSpace(date))
	if err != nil {
		return 0
	}
	return int(time.Since(parsed).Hours() / 24)
}

/* ---- Shared helpers ---- */

// recordBillingJournal writes a balanced, posted journal pair for a billing
// event. These postings carry their own authorisation — the invoice, bill or
// payment is the control — so, unlike a manual journal, they do not wait on a
// separate checker.
func recordBillingJournal(tx *gorm.DB, actorID int64, date, debit, credit string, amount, fxRate float64, currency, narration string) error {
	if fxRate <= 0 {
		fxRate = 1
	}
	base := round2(amount * fxRate)
	now := time.Now()
	txn := &models.Transaction{
		ID:            uuid.NewString(),
		Reference:     generateReference(models.TxnTypeJournal),
		TxnType:       models.TxnTypeJournal,
		TxnDate:       date,
		Currency:      currency,
		Amount:        round2(amount),
		FXRate:        fxRate,
		BaseAmount:    base,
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

// preparePayment validates a payment against an outstanding balance and
// resolves the cash account it settles through.
func preparePayment(input PaymentInput, outstanding float64, kind string) (amount float64, cash, date string, err error) {
	amount = round2(input.Amount)
	if amount <= 0 {
		return 0, "", "", BadRequest("The payment amount must be greater than zero")
	}
	if amount > round2(outstanding)+0.005 {
		return 0, "", "", BadRequest("The payment exceeds the outstanding balance on this " + kind)
	}

	cash = strings.TrimSpace(input.BankAccount)
	if cash == "" {
		// A billing payment (an invoice, a bill) is not a custodian movement
		// with a portfolio to resolve a cash account from — it settles
		// through the firm's own operating cash unless the maker names a
		// specific custody account instead.
		cash = AccCashHouse
	}
	if err := requireAccount(cash); err != nil {
		return 0, "", "", err
	}

	date, err = requiredDate(input.PaymentDate)
	if err != nil {
		return 0, "", "", err
	}
	return amount, cash, date, nil
}

func settledStatus(paid, amount float64) string {
	if paid >= round2(amount)-0.005 {
		return models.BillingPaid
	}
	if paid > 0 {
		return models.BillingPartPaid
	}
	return models.BillingOpen
}

func optionalBillingDate(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", nil
	}
	if _, err := time.Parse(dateLayout, value); err != nil {
		return "", BadRequest("Dates must be formatted YYYY-MM-DD")
	}
	return value, nil
}

func currencyOrBase(value string) string {
	value = strings.ToUpper(strings.TrimSpace(value))
	if value == "" {
		return baseCurrency
	}
	return value
}

// billingNumber keeps a caller-supplied document number, or mints a
// time-ordered one when none is given.
func billingNumber(supplied, prefix string) string {
	if trimmed := strings.TrimSpace(supplied); trimmed != "" {
		return trimmed
	}
	return prefix + "-" + time.Now().Format("20060102-150405")
}
