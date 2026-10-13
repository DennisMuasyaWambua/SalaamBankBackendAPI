// Accounting: the reporting half. Everything here is derived from posted
// transactions and their journal entries — a PENDING capture is deliberately
// invisible to the client funds ledger, the statements and the financial
// statements until a checker posts it.
package services

import (
	"math"
	"sort"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"

	"gorm.io/gorm"
)

// normaliseDate trims a date column that the driver hands back as a full
// timestamp ("2026-09-10T00:00:00Z") to the plain YYYY-MM-DD the API documents.
// Comparisons elsewhere rely on that fixed width to sort and bucket by date.
func normaliseDate(value string) string {
	if len(value) >= 10 {
		return value[:10]
	}
	return value
}

/* ---- Lookups shared by the accounting screens ---- */

func clientNameLookup() (map[string]string, error) {
	var profiles []models.ClientProfile
	if err := DB.Preload("IndividualDetails").Preload("CorporateDetails").
		Find(&profiles).Error; err != nil {
		return nil, err
	}
	names := make(map[string]string, len(profiles))
	for _, profile := range profiles {
		names[profile.ClientID] = clientDisplayName(profile)
	}
	return names, nil
}

func userNameLookup() (map[int64]string, error) {
	var users []models.User
	if err := DB.Find(&users).Error; err != nil {
		return nil, err
	}
	names := make(map[int64]string, len(users))
	for _, user := range users {
		names[user.ID] = user.Name
	}
	return names, nil
}

func accountLookup() (map[string]models.LedgerAccount, error) {
	accounts, err := ListLedgerAccounts()
	if err != nil {
		return nil, err
	}
	byCode := make(map[string]models.LedgerAccount, len(accounts))
	for _, account := range accounts {
		byCode[account.Code] = account
	}
	return byCode, nil
}

// postedTransactions returns everything that has reached the ledger, oldest
// first — the order a running balance has to be accumulated in.
func postedTransactions(filters TransactionFilters) ([]models.Transaction, error) {
	filters.Status = models.TxnPosted
	transactions, err := queryTransactions(filters)
	if err != nil {
		return nil, err
	}
	sort.SliceStable(transactions, func(i, j int) bool {
		if transactions[i].TxnDate != transactions[j].TxnDate {
			return transactions[i].TxnDate < transactions[j].TxnDate
		}
		return transactions[i].CreatedAt.Before(transactions[j].CreatedAt)
	})
	return transactions, nil
}

/* ---- KPI strip ---- */

type AccountingSummary struct {
	ClientFunds          float64 `json:"client_funds"`
	Receipts             float64 `json:"receipts"`
	Investments          float64 `json:"investments"`
	ProfitAllocated      float64 `json:"profit_allocated"`
	Fees                 float64 `json:"fees"`
	Withdrawals          float64 `json:"withdrawals"`
	PendingTransactions  int64   `json:"pending_transactions"`
	PostedTransactions   int64   `json:"posted_transactions"`
	ReversedTransactions int64   `json:"reversed_transactions"`
	Currency             string  `json:"currency"`
}

// BuildAccountingSummary totals the movement columns behind the hub's KPI
// strip. Amounts are in the reporting currency.
func BuildAccountingSummary() (*AccountingSummary, error) {
	transactions, err := postedTransactions(TransactionFilters{})
	if err != nil {
		return nil, err
	}

	summary := &AccountingSummary{Currency: baseCurrency}
	for _, transaction := range transactions {
		switch transaction.TxnType {
		case models.TxnTypeReceipt:
			summary.Receipts += transaction.BaseAmount
		case models.TxnTypeInvestment:
			summary.Investments += transaction.BaseAmount
		case models.TxnTypeProfit:
			summary.ProfitAllocated += transaction.BaseAmount
		case models.TxnTypeFee:
			summary.Fees += transaction.BaseAmount
		case models.TxnTypeWithdrawal:
			summary.Withdrawals += transaction.BaseAmount
		}
		// A transfer nets to nil across the two portfolios, so it does not move
		// the total client-funds figure.
		summary.ClientFunds += transaction.BaseAmount * fundsMovementSign[transaction.TxnType]
		if transaction.TxnType == models.TxnTypeTransfer {
			summary.ClientFunds += transaction.BaseAmount
		}
	}

	counts := []struct {
		status string
		target *int64
	}{
		{models.TxnPending, &summary.PendingTransactions},
		{models.TxnPosted, &summary.PostedTransactions},
		{models.TxnReversed, &summary.ReversedTransactions},
	}
	for _, item := range counts {
		if err := DB.Model(&models.Transaction{}).
			Where("status = ?", item.status).Count(item.target).Error; err != nil {
			return nil, err
		}
	}

	return summary, nil
}

/* ---- Client funds ledger ---- */

// FundsLedgerRow is one movement with the six control columns and the running
// balance of the portfolio it belongs to.
type FundsLedgerRow struct {
	TransactionID string  `json:"transaction_id"`
	Date          string  `json:"date"`
	ClientID      string  `json:"client_id"`
	ClientName    string  `json:"client_name"`
	PortfolioID   string  `json:"portfolio_id"`
	PortfolioName string  `json:"portfolio_name"`
	TxnType       string  `json:"txn_type"`
	Reference     string  `json:"reference"`
	Currency      string  `json:"currency"`
	Receipts      float64 `json:"receipts"`
	Investments   float64 `json:"investments"`
	Profit        float64 `json:"profit"`
	Fees          float64 `json:"fees"`
	Withdrawals   float64 `json:"withdrawals"`
	Transfers     float64 `json:"transfers"`
	Closing       float64 `json:"closing"`
}

type FundsLedgerTotals struct {
	Receipts    float64 `json:"receipts"`
	Investments float64 `json:"investments"`
	Profit      float64 `json:"profit"`
	Fees        float64 `json:"fees"`
	Withdrawals float64 `json:"withdrawals"`
	Transfers   float64 `json:"transfers"`
	Closing     float64 `json:"closing"`
}

type FundsLedger struct {
	Rows     []FundsLedgerRow  `json:"rows"`
	Totals   FundsLedgerTotals `json:"totals"`
	Currency string            `json:"currency"`
}

// BuildFundsLedger renders the client funds ledger newest first, with each row
// carrying the closing balance of its own portfolio at that point.
func BuildFundsLedger(filters TransactionFilters) (*FundsLedger, error) {
	transactions, err := postedTransactions(filters)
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

	ledger := &FundsLedger{Rows: []FundsLedgerRow{}, Currency: baseCurrency}
	// Running balance per portfolio, accumulated oldest first.
	balances := make(map[string]float64)

	for _, transaction := range transactions {
		for _, movement := range fundsMovements(transaction) {
			balances[movement.portfolioID] += movement.signedAmount

			row := FundsLedgerRow{
				TransactionID: transaction.ID,
				Date:          transaction.TxnDate,
				PortfolioID:   movement.portfolioID,
				PortfolioName: portfolioNames[movement.portfolioID],
				TxnType:       transaction.TxnType,
				Reference:     transaction.Reference,
				Currency:      transaction.Currency,
				Closing:       round2(balances[movement.portfolioID]),
			}
			if transaction.ClientID != nil {
				row.ClientID = *transaction.ClientID
				row.ClientName = clientNames[*transaction.ClientID]
			}

			amount := transaction.BaseAmount
			switch transaction.TxnType {
			case models.TxnTypeReceipt:
				row.Receipts = amount
				ledger.Totals.Receipts += amount
			case models.TxnTypeInvestment:
				row.Investments = amount
				ledger.Totals.Investments += amount
			case models.TxnTypeProfit:
				row.Profit = amount
				ledger.Totals.Profit += amount
			case models.TxnTypeFee:
				row.Fees = amount
				ledger.Totals.Fees += amount
			case models.TxnTypeWithdrawal:
				row.Withdrawals = amount
				ledger.Totals.Withdrawals += amount
			case models.TxnTypeTransfer:
				row.Transfers = movement.signedAmount
				ledger.Totals.Transfers += movement.signedAmount
			}

			ledger.Rows = append(ledger.Rows, row)
		}
	}

	for _, balance := range balances {
		ledger.Totals.Closing += balance
	}
	ledger.Totals.Closing = round2(ledger.Totals.Closing)

	// Present newest first; the running balances were accumulated the other way.
	reverseLedgerRows(ledger.Rows)
	return ledger, nil
}

// fundsMovement is one portfolio's side of a transaction. Every type produces
// exactly one, except a transfer, which produces the paying and the receiving
// side.
type fundsMovement struct {
	portfolioID  string
	signedAmount float64
}

func fundsMovements(transaction models.Transaction) []fundsMovement {
	if transaction.PortfolioID == nil {
		return nil // a house journal touches no client money
	}

	sign := fundsMovementSign[transaction.TxnType]
	if sign == 0 && transaction.TxnType != models.TxnTypeTransfer {
		return nil
	}

	movements := []fundsMovement{
		{portfolioID: *transaction.PortfolioID, signedAmount: round2(transaction.BaseAmount * sign)},
	}
	if transaction.TxnType == models.TxnTypeTransfer && transaction.CounterPortfolioID != nil {
		movements = append(movements, fundsMovement{
			portfolioID:  *transaction.CounterPortfolioID,
			signedAmount: transaction.BaseAmount,
		})
	}
	return movements
}

func reverseLedgerRows(rows []FundsLedgerRow) {
	for left, right := 0, len(rows)-1; left < right; left, right = left+1, right-1 {
		rows[left], rows[right] = rows[right], rows[left]
	}
}

/* ---- Client statement ---- */

type StatementLine struct {
	Date        string  `json:"date"`
	Transaction string  `json:"transaction"`
	Reference   string  `json:"reference"`
	Currency    string  `json:"currency"`
	Debit       float64 `json:"debit"`
	Credit      float64 `json:"credit"`
	Balance     float64 `json:"balance"`
}

// ClientStatement is the control formula stated for one client and period:
// opening + receipts − investments + profit − fees − withdrawals ± transfers.
type ClientStatement struct {
	ClientID    string          `json:"client_id"`
	ClientName  string          `json:"client_name"`
	PortfolioID string          `json:"portfolio_id"`
	From        string          `json:"from"`
	To          string          `json:"to"`
	Currency    string          `json:"currency"`
	Opening     float64         `json:"opening"`
	Receipts    float64         `json:"receipts"`
	Investments float64         `json:"investments"`
	Profit      float64         `json:"profit"`
	Fees        float64         `json:"fees"`
	Withdrawals float64         `json:"withdrawals"`
	Transfers   float64         `json:"transfers"`
	Closing     float64         `json:"closing"`
	Lines       []StatementLine `json:"lines"`
}

// BuildClientStatement derives the opening balance from everything posted
// before the period, then walks the period itself.
func BuildClientStatement(clientID, portfolioID, from, to string) (*ClientStatement, error) {
	clientID = strings.TrimSpace(clientID)
	if clientID == "" {
		return nil, BadRequest("A client is required for a statement")
	}

	clientNames, err := clientNameLookup()
	if err != nil {
		return nil, err
	}
	name, known := clientNames[clientID]
	if !known {
		return nil, NotFound("Client not found")
	}

	if strings.TrimSpace(to) == "" {
		to = time.Now().Format(dateLayout)
	}
	if strings.TrimSpace(from) == "" {
		from = time.Now().Format("2006") + "-01-01"
	}

	transactions, err := postedTransactions(TransactionFilters{
		ClientID:    clientID,
		PortfolioID: portfolioID,
		To:          to,
	})
	if err != nil {
		return nil, err
	}

	statement := &ClientStatement{
		ClientID:    clientID,
		ClientName:  name,
		PortfolioID: portfolioID,
		From:        from,
		To:          to,
		Currency:    baseCurrency,
		Lines:       []StatementLine{},
	}

	balance := 0.0
	for _, transaction := range transactions {
		movements := fundsMovements(transaction)
		for _, movement := range movements {
			if portfolioID != "" && movement.portfolioID != portfolioID {
				continue
			}
			balance += movement.signedAmount

			// Anything before the period start only builds the opening balance.
			if transaction.TxnDate < from {
				continue
			}

			line := StatementLine{
				Date:        transaction.TxnDate,
				Transaction: statementLabel(transaction.TxnType),
				Reference:   transaction.Reference,
				Currency:    transaction.Currency,
				Balance:     round2(balance),
			}
			if movement.signedAmount >= 0 {
				line.Credit = movement.signedAmount
			} else {
				line.Debit = -movement.signedAmount
			}
			statement.Lines = append(statement.Lines, line)

			switch transaction.TxnType {
			case models.TxnTypeReceipt:
				statement.Receipts += transaction.BaseAmount
			case models.TxnTypeInvestment:
				statement.Investments += transaction.BaseAmount
			case models.TxnTypeProfit:
				statement.Profit += transaction.BaseAmount
			case models.TxnTypeFee:
				statement.Fees += transaction.BaseAmount
			case models.TxnTypeWithdrawal:
				statement.Withdrawals += transaction.BaseAmount
			case models.TxnTypeTransfer:
				statement.Transfers += movement.signedAmount
			}
		}

		if transaction.TxnDate < from {
			statement.Opening = round2(balance)
		}
	}

	statement.Closing = round2(balance)
	return statement, nil
}

func statementLabel(txnType string) string {
	labels := map[string]string{
		models.TxnTypeReceipt:    "Contribution / receipt",
		models.TxnTypeInvestment: "Investment",
		models.TxnTypeProfit:     "Profit allocation",
		models.TxnTypeFee:        "Management fee",
		models.TxnTypeWithdrawal: "Withdrawal",
		models.TxnTypeTransfer:   "Transfer",
		models.TxnTypeJournal:    "Journal",
	}
	if label, found := labels[txnType]; found {
		return label
	}
	return txnType
}

/* ---- Investment accounting ---- */

// InvestmentAccountingRow reports one trade's cost against the profit it has
// accrued and the profit actually received against it.
//
// Realised and unrealised gains are deliberately absent: both need a market
// price for the instrument, and no price feed is modelled. Reporting them as
// zero would read as "no gain" rather than "not measured".
type InvestmentAccountingRow struct {
	OrderID          string  `json:"order_id"`
	Instrument       string  `json:"instrument"`
	AssetClass       string  `json:"asset_class"`
	PortfolioID      string  `json:"portfolio_id"`
	PortfolioName    string  `json:"portfolio_name"`
	TradeDate        string  `json:"trade_date"`
	MaturityDate     string  `json:"maturity_date"`
	Side             string  `json:"side"`
	Cost             float64 `json:"cost"`
	Rate             float64 `json:"rate"`
	AccruedProfit    float64 `json:"accrued_profit"`
	ProfitReceived   float64 `json:"profit_received"`
	Outstanding      float64 `json:"outstanding"`
	AccrualBasis     string  `json:"accrual_basis"`
	OrderStatus      string  `json:"order_status"`
	AccountingStatus string  `json:"accounting_status"`
	LedgerAccount    string  `json:"ledger_account"`
}

// rateBearing reports whether Order.PriceRate holds a profit rate, so a
// time-apportioned accrual is meaningful. A sukuk is captured on its own
// coupon rate (see order_capture.go) rather than a price, so it accrues the
// same way a deposit or a facility does; only a class with no rate field of
// its own — property, a special fund — reports zero instead.
func rateBearing(assetClass string) bool {
	account := investmentAccount(assetClass)
	return account == AccFixedDeposits || account == AccPrivateFinancing || account == AccSukuk
}

// earliestTradeYear guards the accrual against an order with no recorded trade
// date: Go's zero time reads as year 1, which would apportion two millennia of
// profit onto the placement.
const earliestTradeYear = 2000

// BuildInvestmentAccounting joins the order book to the accounting postings
// made against it.
func BuildInvestmentAccounting(assetClass string) ([]InvestmentAccountingRow, error) {
	var orders []models.Order
	if err := DB.Order("created_at DESC").Find(&orders).Error; err != nil {
		return nil, err
	}
	if len(orders) == 0 {
		return []InvestmentAccountingRow{}, nil
	}

	portfolioNames, err := portfolioNameLookup()
	if err != nil {
		return nil, err
	}

	profitReceived, investmentPosted, err := postingsByOrder()
	if err != nil {
		return nil, err
	}

	filter := strings.ToLower(strings.TrimSpace(assetClass))
	rows := make([]InvestmentAccountingRow, 0, len(orders))

	for _, order := range orders {
		if filter != "" && !strings.Contains(strings.ToLower(order.AssetClass), filter) {
			continue
		}

		row := InvestmentAccountingRow{
			OrderID:        order.ID,
			Instrument:     order.InstrumentID,
			AssetClass:     order.AssetClass,
			PortfolioID:    order.PortfolioID,
			PortfolioName:  portfolioNames[order.PortfolioID],
			TradeDate:      order.CreatedAt.Format(dateLayout),
			Side:           order.Side,
			Cost:           order.Amount,
			Rate:           order.PriceRate,
			ProfitReceived: profitReceived[order.ID],
			OrderStatus:    order.Status,
			LedgerAccount:  investmentAccount(order.AssetClass),
		}
		// An order with no recorded trade date shows none, rather than the
		// year-1 date the zero time would render as.
		if order.CreatedAt.Year() < earliestTradeYear {
			row.TradeDate = ""
		}
		if order.MaturityDate != nil {
			row.MaturityDate = normaliseDate(*order.MaturityDate)
		}

		row.AccruedProfit, row.AccrualBasis = accrueProfit(order)
		row.Outstanding = round2(row.AccruedProfit - row.ProfitReceived)

		row.AccountingStatus = "Pending post"
		if investmentPosted[order.ID] {
			row.AccountingStatus = "Posted"
		}

		rows = append(rows, row)
	}

	return rows, nil
}

// accrueProfit apportions the placement rate over the days the placement has
// actually run, stopping at maturity so a matured placement does not keep
// accruing. It returns zero and the reason wherever an accrual would be
// meaningless — a figure that merely looks calculated is worse than none.
func accrueProfit(order models.Order) (float64, string) {
	if !rateBearing(order.AssetClass) {
		return 0, "Not accrued — this class carries no profit rate to accrue"
	}
	if order.Status != OrderApproved {
		return 0, "Not accrued — the order is not approved, so nothing is placed yet"
	}
	if order.PriceRate <= 0 {
		return 0, "Not accrued — no placement rate recorded"
	}

	if order.CreatedAt.Year() < earliestTradeYear {
		return 0, "Not accrued — the order carries no usable trade date"
	}

	// Whole days only. Accruing on the clock would give the screen a different
	// figure on every refresh, which is not what an accounting report should do.
	start := midnight(order.CreatedAt)
	end := midnight(time.Now())
	if order.MaturityDate != nil {
		maturity, err := time.Parse(dateLayout, normaliseDate(*order.MaturityDate))
		if err == nil && maturity.Before(end) {
			end = maturity
		}
	}

	days := end.Sub(start).Hours() / 24
	if days <= 0 {
		return 0, "Not accrued — the placement has not started"
	}

	return round2(order.Amount * (order.PriceRate / 100) * (days / 365)),
		"Actual/365 on the placement rate, from the trade date"
}

// midnight drops the time of day so an accrual counts whole days.
func midnight(value time.Time) time.Time {
	year, month, day := value.UTC().Date()
	return time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
}

// postingsByOrder totals posted profit per order and reports which orders have
// had their purchase capitalised.
func postingsByOrder() (map[string]float64, map[string]bool, error) {
	var transactions []models.Transaction
	if err := DB.Where("status = ? AND order_id IS NOT NULL", models.TxnPosted).
		Find(&transactions).Error; err != nil {
		return nil, nil, err
	}

	profit := make(map[string]float64)
	posted := make(map[string]bool)
	for _, transaction := range transactions {
		switch transaction.TxnType {
		// PROFIT recognises what is owed, against a receivable — nothing has
		// been paid yet. PROFIT_RECEIVED is the cash that actually lands in
		// custody against it, which is what "received" means here.
		case models.TxnTypeProfitReceived:
			profit[*transaction.OrderID] += transaction.BaseAmount
		case models.TxnTypeInvestment:
			posted[*transaction.OrderID] = true
		}
	}
	return profit, posted, nil
}

/* ---- General ledger ---- */

// GeneralLedgerRow presents the two legs of one entry number as a single line,
// which is how a journal reads on paper.
type GeneralLedgerRow struct {
	EntryNo       string  `json:"entry_no"`
	EntryDate     string  `json:"entry_date"`
	Narrative     string  `json:"narrative"`
	TransactionID string  `json:"transaction_id"`
	DebitAccount  string  `json:"debit_account"`
	DebitName     string  `json:"debit_name"`
	CreditAccount string  `json:"credit_account"`
	CreditName    string  `json:"credit_name"`
	Amount        float64 `json:"amount"`
	Currency      string  `json:"currency"`
	Status        string  `json:"status"`
}

// BuildGeneralLedger lists posted entries newest first, optionally narrowed to
// one account or period.
func BuildGeneralLedger(accountCode, from, to string) ([]GeneralLedgerRow, error) {
	query := DB.Model(&models.JournalEntry{})
	if value := strings.TrimSpace(from); value != "" {
		query = query.Where("entry_date >= ?", value)
	}
	if value := strings.TrimSpace(to); value != "" {
		query = query.Where("entry_date <= ?", value)
	}

	// Narrowing by account still has to return both legs of a matching entry,
	// so the filter selects entry numbers rather than rows.
	if code := strings.TrimSpace(accountCode); code != "" {
		var entryNos []string
		if err := DB.Model(&models.JournalEntry{}).
			Where("account_code = ?", code).
			Distinct().Pluck("entry_no", &entryNos).Error; err != nil {
			return nil, err
		}
		if len(entryNos) == 0 {
			return []GeneralLedgerRow{}, nil
		}
		query = query.Where("entry_no IN ?", entryNos)
	}

	var entries []models.JournalEntry
	if err := query.Order("entry_date DESC, entry_no DESC").Find(&entries).Error; err != nil {
		return nil, err
	}
	if len(entries) == 0 {
		return []GeneralLedgerRow{}, nil
	}
	for i := range entries {
		entries[i].EntryDate = normaliseDate(entries[i].EntryDate)
	}

	accounts, err := accountLookup()
	if err != nil {
		return nil, err
	}
	reversedTransactions, err := reversedTransactionIDs()
	if err != nil {
		return nil, err
	}

	byEntry := make(map[string]*GeneralLedgerRow)
	order := make([]string, 0, len(entries)/2)

	for _, entry := range entries {
		row, seen := byEntry[entry.EntryNo]
		if !seen {
			row = &GeneralLedgerRow{
				EntryNo:       entry.EntryNo,
				EntryDate:     entry.EntryDate,
				Narrative:     entry.Narrative,
				TransactionID: entry.TransactionID,
				Amount:        entry.Amount,
				Currency:      entry.Currency,
				Status:        "Posted",
			}
			if reversedTransactions[entry.TransactionID] {
				row.Status = "Reversed"
			}
			byEntry[entry.EntryNo] = row
			order = append(order, entry.EntryNo)
		}

		name := accounts[entry.AccountCode].Name
		if entry.Side == models.SideDebit {
			row.DebitAccount = entry.AccountCode
			row.DebitName = name
		} else {
			row.CreditAccount = entry.AccountCode
			row.CreditName = name
		}
	}

	rows := make([]GeneralLedgerRow, 0, len(order))
	for _, entryNo := range order {
		rows = append(rows, *byEntry[entryNo])
	}
	return rows, nil
}

func reversedTransactionIDs() (map[string]bool, error) {
	var ids []string
	if err := DB.Model(&models.Transaction{}).
		Where("status = ?", models.TxnReversed).Pluck("id", &ids).Error; err != nil {
		return nil, err
	}
	reversed := make(map[string]bool, len(ids))
	for _, id := range ids {
		reversed[id] = true
	}
	return reversed, nil
}

/* ---- Chart of accounts: movement over a date range ---- */

// sideTotals is one account's debits and credits over some window, kept
// apart rather than netted: the chart of accounts shows both columns.
type sideTotals struct {
	debit  float64
	credit float64
}

// accountSideTotals sums debits and credits per account over whatever window
// the caller's query describes. Journal entries are only written when a
// transaction is posted, so this is already "posted only" without a status
// filter of its own — a pending transaction has no lines to find.
func accountSideTotals(query *gorm.DB) (map[string]sideTotals, error) {
	var rows []struct {
		AccountCode string  `gorm:"column:account_code"`
		Side        string  `gorm:"column:side"`
		Total       float64 `gorm:"column:total"`
	}
	if err := query.Model(&models.JournalEntry{}).
		Select("account_code, side, COALESCE(SUM(amount), 0) AS total").
		Group("account_code, side").Scan(&rows).Error; err != nil {
		return nil, err
	}

	totals := make(map[string]sideTotals, len(rows))
	for _, row := range rows {
		running := totals[row.AccountCode]
		if row.Side == models.SideDebit {
			running.debit += row.Total
		} else {
			running.credit += row.Total
		}
		totals[row.AccountCode] = running
	}
	return totals, nil
}

// AccountMovementRow is one line of the chart of accounts over a date range:
// where the account stood going in, what moved through it, and where it
// stands coming out. Opening, Movement and Closing are all stated on the
// account's own natural side, so a credit-normal account reads positive
// when it is in credit rather than being shown as a negative debit.
type AccountMovementRow struct {
	Code          string  `json:"code"`
	Name          string  `json:"name"`
	Type          string  `json:"type"`
	Level         string  `json:"level"`
	ParentCode    string  `json:"parent_code"`
	NormalBalance string  `json:"normal_balance"`
	Statement     string  `json:"statement"`
	Opening       float64 `json:"opening"`
	Debits        float64 `json:"debits"`
	Credits       float64 `json:"credits"`
	Movement      float64 `json:"movement"`
	Closing       float64 `json:"closing"`
}

// AccountMovements is the whole chart over one range, headings included.
type AccountMovements struct {
	From         string               `json:"from"`
	To           string               `json:"to"`
	Currency     string               `json:"currency"`
	Rows         []AccountMovementRow `json:"rows"`
	TotalDebits  float64              `json:"total_debits"`
	TotalCredits float64              `json:"total_credits"`
	// Every posting writes an equal debit and credit, so the two totals
	// agree over any range unless the ledger has been corrupted.
	Balanced bool `json:"balanced"`
}

// BuildAccountMovements is the chart of accounts with figures against it:
// opening balance, the debits and credits of the period, and the closing
// balance, for every account and for the Group and Class headings above
// them, which roll up what sits beneath.
//
// Opening runs from the beginning of the ledger rather than from the start
// of a financial year. Nothing in this system closes income and expense
// into 3120 Current Year Net Income — there is no year-end close and no
// financial-year start on file — so a cumulative opening is what the ledger
// actually holds. Give the firm's year-start and the income and expense
// rows can be reset from it instead.
func BuildAccountMovements(from, to string) (*AccountMovements, error) {
	accounts, err := ListLedgerAccounts()
	if err != nil {
		return nil, err
	}

	period, err := accountSideTotals(dateWindow(DB, from, to))
	if err != nil {
		return nil, err
	}
	// Opening is everything posted strictly before the range opens.
	opening := map[string]sideTotals{}
	if start := strings.TrimSpace(from); start != "" {
		opening, err = accountSideTotals(DB.Where("entry_date < ?", start))
		if err != nil {
			return nil, err
		}
	}

	// Headings carry no postings of their own; they total what hangs below
	// them, so each account's figures are added to every ancestor too.
	parents := make(map[string]string, len(accounts))
	for _, account := range accounts {
		parents[account.Code] = account.ParentCode
	}
	rolledPeriod := rollUpToParents(period, parents)
	rolledOpening := rollUpToParents(opening, parents)

	movements := &AccountMovements{
		From: from, To: to, Currency: baseCurrency, Rows: []AccountMovementRow{},
	}
	for _, account := range accounts {
		periodSide := rolledPeriod[account.Code]
		openingSide := rolledOpening[account.Code]

		row := AccountMovementRow{
			Code:          account.Code,
			Name:          account.Name,
			Type:          account.Type,
			Level:         account.Level,
			ParentCode:    account.ParentCode,
			NormalBalance: account.NormalBalance,
			Statement:     account.Statement,
			Opening:       round2(onNaturalSide(account, openingSide.debit-openingSide.credit)),
			Debits:        round2(periodSide.debit),
			Credits:       round2(periodSide.credit),
			Movement:      round2(onNaturalSide(account, periodSide.debit-periodSide.credit)),
		}
		row.Closing = round2(row.Opening + row.Movement)
		movements.Rows = append(movements.Rows, row)

		// Only postable accounts are totalled: adding the headings as well
		// would count every figure two or three times over.
		if account.Postable() {
			movements.TotalDebits += periodSide.debit
			movements.TotalCredits += periodSide.credit
		}
	}

	movements.TotalDebits = round2(movements.TotalDebits)
	movements.TotalCredits = round2(movements.TotalCredits)
	movements.Balanced = math.Abs(movements.TotalDebits-movements.TotalCredits) < reconciliationTolerance
	return movements, nil
}

// dateWindow narrows a query to an inclusive date range, either end of
// which may be left blank for an unbounded one.
func dateWindow(query *gorm.DB, from, to string) *gorm.DB {
	if value := strings.TrimSpace(from); value != "" {
		query = query.Where("entry_date >= ?", value)
	}
	if value := strings.TrimSpace(to); value != "" {
		query = query.Where("entry_date <= ?", value)
	}
	return query
}

// rollUpToParents adds every account's own figures onto each heading above
// it, so a Group reads as the sum of its accounts and a Class as the sum of
// its Groups. The walk is depth-capped: a chart whose parent links somehow
// formed a loop would otherwise never finish.
func rollUpToParents(totals map[string]sideTotals, parents map[string]string) map[string]sideTotals {
	rolled := make(map[string]sideTotals, len(totals))
	for code, side := range totals {
		rolled[code] = side
	}
	for code, side := range totals {
		parent := parents[code]
		for depth := 0; parent != "" && depth < 8; depth++ {
			running := rolled[parent]
			running.debit += side.debit
			running.credit += side.credit
			rolled[parent] = running
			parent = parents[parent]
		}
	}
	return rolled
}

// onNaturalSide restates a debit-positive figure the way the account is
// normally read: a credit-normal account in credit reads positive.
func onNaturalSide(account models.LedgerAccount, debitPositive float64) float64 {
	if strings.EqualFold(strings.TrimSpace(account.NormalBalance), "CR") {
		return -debitPositive
	}
	return debitPositive
}

/* ---- Financial statements ---- */

// accountBalance is the net movement on one account: debits less credits.
// A positive figure is a debit balance.
type accountBalance struct {
	account models.LedgerAccount
	net     float64
}

// accountBalances nets every posted journal entry by account. Every statement
// below is a presentation of this one aggregate.
func accountBalances(from, to string) ([]accountBalance, error) {
	query := DB.Model(&models.JournalEntry{})
	if value := strings.TrimSpace(from); value != "" {
		query = query.Where("entry_date >= ?", value)
	}
	if value := strings.TrimSpace(to); value != "" {
		query = query.Where("entry_date <= ?", value)
	}

	var rows []struct {
		AccountCode string  `gorm:"column:account_code"`
		Side        string  `gorm:"column:side"`
		Total       float64 `gorm:"column:total"`
	}
	if err := query.Select("account_code, side, COALESCE(SUM(amount), 0) AS total").
		Group("account_code, side").Scan(&rows).Error; err != nil {
		return nil, err
	}

	nets := make(map[string]float64)
	for _, row := range rows {
		if row.Side == models.SideDebit {
			nets[row.AccountCode] += row.Total
		} else {
			nets[row.AccountCode] -= row.Total
		}
	}

	accounts, err := ListLedgerAccounts()
	if err != nil {
		return nil, err
	}

	balances := make([]accountBalance, 0, len(accounts))
	for _, account := range accounts {
		balances = append(balances, accountBalance{account: account, net: round2(nets[account.Code])})
	}
	return balances, nil
}

type TrialBalanceRow struct {
	Code   string  `json:"code"`
	Name   string  `json:"name"`
	Type   string  `json:"type"`
	Debit  float64 `json:"debit"`
	Credit float64 `json:"credit"`
}

type TrialBalance struct {
	From        string            `json:"from"`
	To          string            `json:"to"`
	Currency    string            `json:"currency"`
	Rows        []TrialBalanceRow `json:"rows"`
	TotalDebit  float64           `json:"total_debit"`
	TotalCredit float64           `json:"total_credit"`
	Balanced    bool              `json:"balanced"`
}

// BuildTrialBalance presents each account's net on its natural side. Because
// every posting writes an equal debit and credit, the two columns agree unless
// the ledger has been corrupted — which is exactly what the check is for.
func BuildTrialBalance(from, to string) (*TrialBalance, error) {
	balances, err := accountBalances(from, to)
	if err != nil {
		return nil, err
	}

	trialBalance := &TrialBalance{From: from, To: to, Currency: baseCurrency, Rows: []TrialBalanceRow{}}
	for _, balance := range balances {
		if balance.net == 0 {
			continue
		}
		row := TrialBalanceRow{
			Code: balance.account.Code,
			Name: balance.account.Name,
			Type: balance.account.Type,
		}
		if balance.net > 0 {
			row.Debit = balance.net
			trialBalance.TotalDebit += balance.net
		} else {
			row.Credit = -balance.net
			trialBalance.TotalCredit += -balance.net
		}
		trialBalance.Rows = append(trialBalance.Rows, row)
	}

	trialBalance.TotalDebit = round2(trialBalance.TotalDebit)
	trialBalance.TotalCredit = round2(trialBalance.TotalCredit)
	trialBalance.Balanced = math.Abs(trialBalance.TotalDebit-trialBalance.TotalCredit) < reconciliationTolerance
	return trialBalance, nil
}

type StatementRow struct {
	Code   string  `json:"code"`
	Name   string  `json:"name"`
	Amount float64 `json:"amount"`
}

type ProfitAndLoss struct {
	From         string         `json:"from"`
	To           string         `json:"to"`
	Currency     string         `json:"currency"`
	Income       []StatementRow `json:"income"`
	Expenses     []StatementRow `json:"expenses"`
	TotalIncome  float64        `json:"total_income"`
	TotalExpense float64        `json:"total_expense"`
	NetProfit    float64        `json:"net_profit"`
}

// BuildProfitAndLoss reports income as credits less debits and expenses the
// other way round, so both read positive.
func BuildProfitAndLoss(from, to string) (*ProfitAndLoss, error) {
	balances, err := accountBalances(from, to)
	if err != nil {
		return nil, err
	}

	report := &ProfitAndLoss{
		From: from, To: to, Currency: baseCurrency,
		Income: []StatementRow{}, Expenses: []StatementRow{},
	}

	for _, balance := range balances {
		switch balance.account.Type {
		case models.AccountIncome:
			amount := -balance.net
			if amount == 0 {
				continue
			}
			report.Income = append(report.Income, StatementRow{balance.account.Code, balance.account.Name, amount})
			report.TotalIncome += amount
		case models.AccountExpense:
			amount := balance.net
			if amount == 0 {
				continue
			}
			report.Expenses = append(report.Expenses, StatementRow{balance.account.Code, balance.account.Name, amount})
			report.TotalExpense += amount
		}
	}

	report.TotalIncome = round2(report.TotalIncome)
	report.TotalExpense = round2(report.TotalExpense)
	report.NetProfit = round2(report.TotalIncome - report.TotalExpense)
	return report, nil
}

type BalanceSheet struct {
	AsAt                   string         `json:"as_at"`
	Currency               string         `json:"currency"`
	Assets                 []StatementRow `json:"assets"`
	Liabilities            []StatementRow `json:"liabilities"`
	Equity                 []StatementRow `json:"equity"`
	TotalAssets            float64        `json:"total_assets"`
	TotalLiabilities       float64        `json:"total_liabilities"`
	TotalEquity            float64        `json:"total_equity"`
	TotalLiabilitiesEquity float64        `json:"total_liabilities_equity"`
	Balanced               bool           `json:"balanced"`
}

// BuildBalanceSheet states the position as at a date. The period's result is
// carried into equity as its own line, which is what makes the two sides agree
// before any year-end close has been run.
func BuildBalanceSheet(asAt string) (*BalanceSheet, error) {
	if strings.TrimSpace(asAt) == "" {
		asAt = time.Now().Format(dateLayout)
	}

	balances, err := accountBalances("", asAt)
	if err != nil {
		return nil, err
	}
	profitAndLoss, err := BuildProfitAndLoss("", asAt)
	if err != nil {
		return nil, err
	}

	sheet := &BalanceSheet{
		AsAt: asAt, Currency: baseCurrency,
		Assets: []StatementRow{}, Liabilities: []StatementRow{}, Equity: []StatementRow{},
	}

	for _, balance := range balances {
		if balance.net == 0 {
			continue
		}
		switch balance.account.Type {
		case models.AccountAsset:
			sheet.Assets = append(sheet.Assets, StatementRow{balance.account.Code, balance.account.Name, balance.net})
			sheet.TotalAssets += balance.net
		case models.AccountLiability:
			amount := -balance.net
			sheet.Liabilities = append(sheet.Liabilities, StatementRow{balance.account.Code, balance.account.Name, amount})
			sheet.TotalLiabilities += amount
		case models.AccountEquity:
			amount := -balance.net
			sheet.Equity = append(sheet.Equity, StatementRow{balance.account.Code, balance.account.Name, amount})
			sheet.TotalEquity += amount
		}
	}

	sheet.Equity = append(sheet.Equity, StatementRow{
		Code: "", Name: "Profit for the period", Amount: profitAndLoss.NetProfit,
	})
	sheet.TotalEquity += profitAndLoss.NetProfit

	sheet.TotalAssets = round2(sheet.TotalAssets)
	sheet.TotalLiabilities = round2(sheet.TotalLiabilities)
	sheet.TotalEquity = round2(sheet.TotalEquity)
	sheet.TotalLiabilitiesEquity = round2(sheet.TotalLiabilities + sheet.TotalEquity)
	sheet.Balanced = math.Abs(sheet.TotalAssets-sheet.TotalLiabilitiesEquity) < reconciliationTolerance
	return sheet, nil
}

/* ---- Accounting reconciliation ---- */

// investmentAccounts are the balance-sheet accounts a purchase is capitalised
// in; together they are the invested position the ledger carries.
var investmentAccounts = []string{
	AccSukuk, AccProperty, AccFixedDeposits, AccFixedDepositsBOA,
	AccPrivateFinancing, AccSpecialFunds, AccOtherInvestments,
}

// childAccountCodes lists the accounts directly under a Group heading — the
// firm's chart books some balances (cash, client trust funds) one account
// per custodian or per client rather than as a single code, so a report that
// wants the whole balance sums across whichever of these actually exist
// rather than naming one.
func childAccountCodes(parentCode string) ([]string, error) {
	var codes []string
	if err := DB.Model(&models.LedgerAccount{}).Where("parent_code = ?", parentCode).
		Pluck("code", &codes).Error; err != nil {
		return nil, err
	}
	return codes, nil
}

// sumNetByParent totals every child account's net balance under a Group.
func sumNetByParent(netByCode map[string]float64, parentCode string) (float64, error) {
	codes, err := childAccountCodes(parentCode)
	if err != nil {
		return 0, err
	}
	var total float64
	for _, code := range codes {
		total += netByCode[code]
	}
	return total, nil
}

// AccountingControl is one ledger-against-source comparison.
type AccountingControl struct {
	Control    string  `json:"control"`
	SourceA    string  `json:"source_a"`
	SourceB    string  `json:"source_b"`
	AmountA    float64 `json:"amount_a"`
	AmountB    float64 `json:"amount_b"`
	Difference float64 `json:"difference"`
	Matched    bool    `json:"matched"`
	Owner      string  `json:"owner"`
	Reason     string  `json:"reason"`
}

type AccountingReconciliation struct {
	RunAt      time.Time           `json:"run_at"`
	Currency   string              `json:"currency"`
	Matched    int                 `json:"matched"`
	Exceptions int                 `json:"exceptions"`
	Controls   []AccountingControl `json:"controls"`
}

// BuildAccountingReconciliation compares the general ledger control accounts
// against the sub-ledgers that ought to agree with them.
func BuildAccountingReconciliation() (*AccountingReconciliation, error) {
	balances, err := accountBalances("", "")
	if err != nil {
		return nil, err
	}
	netByCode := make(map[string]float64, len(balances))
	for _, balance := range balances {
		netByCode[balance.account.Code] = balance.net
	}

	ledger, err := BuildFundsLedger(TransactionFilters{})
	if err != nil {
		return nil, err
	}

	portfolios, err := ListPortfolios("")
	if err != nil {
		return nil, err
	}
	var portfolioCash, portfolioInvested float64
	for _, portfolio := range portfolios {
		portfolioCash += portfolio.CashBalance
		portfolioInvested += portfolio.AUM - portfolio.CashBalance
	}

	var glInvestments float64
	for _, code := range investmentAccounts {
		glInvestments += netByCode[code]
	}

	result := &AccountingReconciliation{
		RunAt: time.Now(), Currency: baseCurrency, Controls: []AccountingControl{},
	}

	// Client funds. The two sides measure different things and have to be put
	// on the same footing first: the Client Trust Funds group (2100) — every
	// client's own account, summed — is the whole client-money liability,
	// while the funds ledger tracks what is left uninvested. The posting
	// rules make the difference exactly the cost of what has been invested,
	// so
	//
	//	funds ledger closing = client trust funds − investments at cost
	//
	// A break here means something reached a trust funds account without a
	// matching movement — a hand-written journal against it, most likely.
	clientFundsNet, err := sumNetByParent(netByCode, AccClientTrustFundsGroup)
	if err != nil {
		return nil, err
	}
	result.add(AccountingControl{
		Control: "Client funds control",
		SourceA: "General ledger 2100 group less investments",
		SourceB: "Client funds ledger",
		AmountA: round2(-clientFundsNet - glInvestments),
		AmountB: ledger.Totals.Closing,
		Owner:   "Finance",
	})

	// Cash: every custody cash account, summed, against the cash recorded on
	// portfolios.
	cashNet, err := sumNetByParent(netByCode, AccCashBankGroup)
	if err != nil {
		return nil, err
	}
	result.add(AccountingControl{
		Control: "Cash at bank", SourceA: "General ledger 1100 group", SourceB: "Portfolio cash balances",
		AmountA: round2(cashNet), AmountB: round2(portfolioCash), Owner: "Treasury",
	})

	// Investments: capitalised cost against the invested value on portfolios.
	// This one legitimately breaks while a portfolio's AUM is set directly
	// rather than built up from postings.
	result.add(AccountingControl{
		Control: "Investments at cost", SourceA: "General ledger 12xx", SourceB: "Portfolio invested value",
		AmountA: round2(glInvestments), AmountB: round2(portfolioInvested), Owner: "Investments",
	})

	return result, nil
}

func (r *AccountingReconciliation) add(control AccountingControl) {
	control.Difference = round2(control.AmountA - control.AmountB)
	control.Matched = math.Abs(control.Difference) < reconciliationTolerance

	if control.Matched {
		r.Matched++
	} else {
		r.Exceptions++
		if control.Difference > 0 {
			control.Reason = "The general ledger carries more than the sub-ledger supports"
		} else {
			control.Reason = "The sub-ledger carries more than has been posted to the ledger"
		}
	}
	r.Controls = append(r.Controls, control)
}
