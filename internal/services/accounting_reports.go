// Accounting: the reporting half. Everything here is derived from posted
// transactions and their journal entries — a PENDING capture is deliberately
// invisible to the client funds ledger, the statements and the financial
// statements until a checker posts it.
package services

import (
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"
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
	all, err := queryTransactions(filters)
	if err != nil {
		return nil, err
	}
	// A reversed transaction drops out here (it is REVERSED, not POSTED), so
	// its reversal must drop out with it: a reversal carries the original's
	// type, and counting it alone would book a reversed withdrawal as a
	// second withdrawal. The pair nets to nothing, which is what the ledger
	// says too.
	transactions := all[:0]
	for _, transaction := range all {
		if transaction.ReversalOfID == nil {
			transactions = append(transactions, transaction)
		}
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
		if isUntypedClientFundsMovement(transaction.TxnType) {
			summary.ClientFunds += clientFundsAmount(transaction)
		} else {
			summary.ClientFunds += transaction.BaseAmount * movementSign(transaction)
		}
		if transaction.TxnType == models.TxnTypeTransfer {
			summary.ClientFunds += transaction.BaseAmount
		}
	}

	// A cutover's opening position is not a typed receipt or profit
	// transaction, so the loop above has not seen it (cutoverClientFundsPosition
	// nets out whatever of its own journals the loop above did see, so this
	// never double-counts). A profit accrual's own client-share leg IS a
	// JOURNAL transaction the loop above has already read correctly, through
	// clientFundsAmount — see isUntypedClientFundsMovement — so it must not be
	// added again here; accrualProfitCreditedToClients still feeds
	// ProfitAllocated, which the loop above never touches for a JOURNAL.
	cutover, err := cutoverClientFundsPosition()
	if err != nil {
		return nil, err
	}
	accrued, err := accrualProfitCreditedToClients()
	if err != nil {
		return nil, err
	}
	summary.ClientFunds += cutover
	summary.ProfitAllocated += accrued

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

	// A journal or an opening-balance posting has no one fixed meaning the
	// way a receipt or an investment does — accrualLegsFor's own per-leg
	// transactions, a cutover's opening entry, and an ordinary manual
	// adjustment are all typed this way, and only some of them touch client
	// funds at all. So these two are read off whichever accounts the
	// posting actually touched — its own header pair where it has one
	// (accrualLegsFor's own legs do), its journal_entries where it does not
	// (the journal engine's own multi-line postings do not) — rather than
	// a fixed per-type sign; see clientFundsAmount.
	if isUntypedClientFundsMovement(transaction.TxnType) {
		amount := clientFundsAmount(transaction)
		if round2(amount) == 0 {
			return nil
		}
		return []fundsMovement{{portfolioID: *transaction.PortfolioID, signedAmount: round2(amount)}}
	}

	sign := movementSign(transaction)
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

	portfolioSharePct, err := portfolioClientSharePctLookup()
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

		row.AccruedProfit, row.AccrualBasis = accrueProfit(order, portfolioSharePct[order.PortfolioID])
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
func accrueProfit(order models.Order, portfolioSharePct *float64) (float64, string) {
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

	gross := order.Amount * (order.PriceRate / 100) * (days / 365)

	// A fixed deposit's accrual is the client's own entitled share, not the
	// placement's whole return — the same split the profit schedule posts
	// against the ledger (see scheduleFor in fixed_deposit_profit.go), so this
	// screen never shows a figure the client funds ledger could not back. The
	// asset class's own approved default stands unless the portfolio carries
	// its own mandate split, and a flat override on the order itself, where
	// one is set, wins over both.
	if investmentAccount(order.AssetClass) == AccFixedDeposits {
		sharePct := DefaultClientSharePct
		if configured := configuredClientSharePctFor(order.AssetClass, order.PlacementDate); configured != nil {
			sharePct = *configured
		}
		if portfolioSharePct != nil {
			sharePct = *portfolioSharePct
		}
		if raw := strings.TrimSpace(order.Details[detailClientSharePct]); raw != "" {
			if value, err := strconv.ParseFloat(strings.TrimSuffix(raw, "%"), 64); err == nil && value >= 0 && value <= 100 {
				sharePct = value
			}
		}
		return round2(gross * sharePct / 100),
			"Actual/365 on the placement rate, from the trade date, at the client's " + formatPct(sharePct) + "% share"
	}

	return round2(gross), "Actual/365 on the placement rate, from the trade date"
}

// portfolioClientSharePctLookup maps each portfolio to its own fixed-deposit
// client-share override, where it carries one — see
// Portfolio.ManagementFeeClientSharePct. A portfolio absent from the map, or
// mapped to nil, defers to the asset class's own approved default.
func portfolioClientSharePctLookup() (map[string]*float64, error) {
	var portfolios []models.Portfolio
	if err := DB.Find(&portfolios).Error; err != nil {
		return nil, err
	}
	pct := make(map[string]*float64, len(portfolios))
	for _, portfolio := range portfolios {
		pct[portfolio.ID] = portfolio.ManagementFeeClientSharePct
	}
	return pct, nil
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
	// so the filter selects entry numbers rather than rows. A curated
	// statement line can aggregate several accounts (e.g. "Deposits" is 1210
	// and 1220 together), so the caller may pass a comma-separated list.
	if code := strings.TrimSpace(accountCode); code != "" {
		codes := strings.Split(code, ",")
		for i, value := range codes {
			codes[i] = strings.TrimSpace(value)
		}

		var entryNos []string
		if err := DB.Model(&models.JournalEntry{}).
			Where("account_code IN ?", codes).
			Distinct().Pluck("entry_no", &entryNos).Error; err != nil {
			return nil, err
		}
		if len(entryNos) == 0 {
			return []GeneralLedgerRow{}, nil
		}
		query = query.Where("entry_no IN ?", entryNos)
	}

	var entries []models.JournalEntry
	if err := query.Order("entry_date DESC, entry_no DESC, side DESC, account_code").Find(&entries).Error; err != nil {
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

	// A journal's lines share one entry number. A journal of one debit and
	// one credit reads as a single row, as it always has; a journal of more
	// lines reads as one row per line, the debit or credit column filled in
	// as the line is — pairing them up would have to invent which debit a
	// given credit belongs to.
	groups := make(map[string][]models.JournalEntry)
	order := make([]string, 0, len(entries)/2)
	for _, entry := range entries {
		key := entry.EntryNo + "|" + entry.TransactionID
		if _, seen := groups[key]; !seen {
			order = append(order, key)
		}
		groups[key] = append(groups[key], entry)
	}

	rows := make([]GeneralLedgerRow, 0, len(entries))
	for _, key := range order {
		legs := groups[key]
		status := "Posted"
		if reversedTransactions[legs[0].TransactionID] {
			status = "Reversed"
		}
		row := func(entry models.JournalEntry) GeneralLedgerRow {
			narrative := entry.Narrative
			if strings.TrimSpace(entry.LineNarrative) != "" && len(legs) > 2 {
				narrative = entry.LineNarrative
			}
			return GeneralLedgerRow{
				EntryNo: entry.EntryNo, EntryDate: entry.EntryDate, Narrative: narrative,
				TransactionID: entry.TransactionID, Amount: entry.Amount, Currency: entry.Currency,
				Status: status,
			}
		}

		if len(legs) == 2 && legs[0].Side != legs[1].Side && legs[0].Amount == legs[1].Amount {
			paired := row(legs[0])
			for _, leg := range legs {
				if leg.Side == models.SideDebit {
					paired.DebitAccount, paired.DebitName = leg.AccountCode, accounts[leg.AccountCode].Name
				} else {
					paired.CreditAccount, paired.CreditName = leg.AccountCode, accounts[leg.AccountCode].Name
				}
			}
			rows = append(rows, paired)
			continue
		}
		for _, leg := range legs {
			line := row(leg)
			if leg.Side == models.SideDebit {
				line.DebitAccount, line.DebitName = leg.AccountCode, accounts[leg.AccountCode].Name
			} else {
				line.CreditAccount, line.CreditName = leg.AccountCode, accounts[leg.AccountCode].Name
			}
			rows = append(rows, line)
		}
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

// StatementRow is one line of a financial statement. Codes carries every GL
// account the line aggregates when there is more than one (e.g. "Deposits" is
// 1210 and 1220 together); Code is set too, to whichever of them is first,
// so a single-account line can still be addressed the old way.
type StatementRow struct {
	Code   string   `json:"code,omitempty"`
	Codes  []string `json:"codes,omitempty"`
	Name   string   `json:"name"`
	Amount float64  `json:"amount"`
}

// namedRow is a line backed by one or more GL accounts, signed so a positive
// figure always reads as "more of this line" — income and liability-side
// amounts are negated from their natural (credit) balance.
func namedRow(name string, net map[string]float64, negate bool, codes ...string) StatementRow {
	amount := sumCodes(net, codes...)
	if negate {
		amount = -amount
	}
	row := StatementRow{Name: name, Amount: round2(amount)}
	if len(codes) == 1 {
		row.Code = codes[0]
	} else {
		row.Codes = codes
	}
	return row
}

// netByAccountCode indexes a set of balances by account code, for the lookups
// the curated statements below do repeatedly.
func netByAccountCode(balances []accountBalance) map[string]float64 {
	net := make(map[string]float64, len(balances))
	for _, balance := range balances {
		net[balance.account.Code] = balance.net
	}
	return net
}

func sumCodes(net map[string]float64, codes ...string) float64 {
	var total float64
	for _, code := range codes {
		total += net[code]
	}
	return total
}

func codeInScope(code string, scope []string) bool {
	if scope == nil {
		return true
	}
	return slices.Contains(scope, code)
}

// sweepRemaining is what keeps a curated statement honest: every non-zero
// account of accountType, optionally narrowed to scope, that a named line
// above hasn't already claimed (consumed), surfaces here as its own row
// instead of silently disappearing because it has no dedicated line in the
// template this report follows.
func sweepRemaining(balances []accountBalance, accountType string, scope []string, consumed map[string]bool) []StatementRow {
	rows := []StatementRow{}
	for _, balance := range balances {
		if balance.account.Type != accountType || balance.net == 0 {
			continue
		}
		if consumed[balance.account.Code] || !codeInScope(balance.account.Code, scope) {
			continue
		}
		amount := balance.net
		if accountType == models.AccountIncome || accountType == models.AccountLiability || accountType == models.AccountEquity {
			amount = -amount
		}
		rows = append(rows, StatementRow{Code: balance.account.Code, Name: balance.account.Name, Amount: round2(amount)})
	}
	return rows
}

func sumRows(rows []StatementRow) float64 {
	var total float64
	for _, row := range rows {
		total += row.Amount
	}
	return round2(total)
}

// cumulativeIncomeLessExpense is every Income account's balance less every
// Expense account's balance, since inception. Until a journal is closed,
// income and expense accounts are themselves part of the balance-sheet
// identity (assets = liabilities + equity + (income − expense)); this is
// what fundedByClients' RECEIPT/PROFIT/WITHDRAWAL/FEE sums cannot see,
// because it is not yet any client's PROFIT.
func cumulativeIncomeLessExpense(balances []accountBalance) float64 {
	var total float64
	for _, balance := range balances {
		if balance.account.Type == models.AccountIncome || balance.account.Type == models.AccountExpense {
			total -= balance.net
		}
	}
	return total
}

// ClientProfitShare is one client's share of PROFIT TO CLIENTS for the
// period — the "of which" line of the firm's own P&L layout.
type ClientProfitShare struct {
	ClientID   string  `json:"client_id"`
	ClientName string  `json:"client_name"`
	Amount     float64 `json:"amount"`
}

// clientProfitShares is each client's share of PROFIT TO CLIENTS for the
// period, read the same way a client's own period statement reads it — off
// the accrual legs themselves (see attributeAssetProfit), not off a posted
// PROFIT transaction. Nothing in this system ever creates one: TxnTypeProfit
// is wired into the control formula and the chart of accounts, but no
// accrual or distribution path posts a transaction of that type — a
// client's entitlement lives only as the figure the accrual arithmetic
// comes to. Reading that same figure here is what keeps this line from
// ever disagreeing with what the client's own statement says they are
// owed; direct expenses (property transfer taxes, write-offs) are still
// booked at firm level, not against a specific client, so PROFIT TO
// CLIENTS above and the sum of these shares can differ by that much.
func clientProfitShares(from, to string) ([]ClientProfitShare, error) {
	transactions, err := postedTransactions(TransactionFilters{From: from, To: to})
	if err != nil {
		return nil, err
	}
	accounts, err := accountLookup()
	if err != nil {
		return nil, err
	}
	names, err := clientNameLookup()
	if err != nil {
		return nil, err
	}

	earned := map[string]*assetProfit{}
	for _, transaction := range transactions {
		attributeAssetProfit(earned, transaction, accounts)
	}
	return shareClientProfit(earned, names), nil
}

// shareClientProfit sums each order's client share (gross less every
// expense debited against it, the firm's own share included — see
// assetProfit) by the client it was earned for, largest first: the "of
// which" line of the P&L. An order attributed to no client (a house
// journal has none) is skipped rather than shown under a blank name.
func shareClientProfit(earned map[string]*assetProfit, names map[string]string) []ClientProfitShare {
	totals := make(map[string]float64)
	order := make([]string, 0, len(earned))
	for _, entry := range earned {
		id := strings.TrimSpace(entry.clientID)
		if id == "" {
			continue
		}
		if _, seen := totals[id]; !seen {
			order = append(order, id)
		}
		totals[id] += entry.gross - entry.expenses
	}

	shares := make([]ClientProfitShare, 0, len(order))
	for _, id := range order {
		shares = append(shares, ClientProfitShare{ClientID: id, ClientName: names[id], Amount: round2(totals[id])})
	}
	sort.SliceStable(shares, func(i, j int) bool { return shares[i].Amount > shares[j].Amount })
	return shares
}

// sibkManagementFeeAccounts are the manager's profit-share, one per asset
// class — together the "Financial Services Charge (SIBK)" the P&L carves
// off a period's income before anything is left for the client.
var sibkManagementFeeAccounts = []string{
	AccFixedDepositManagementFee, AccPrivateFinancingManagementFee,
	AccRentalManagementFee, AccSukukManagementFee, AccSpecialFundManagementFee,
}

type ProfitAndLoss struct {
	From     string `json:"from"`
	To       string `json:"to"`
	Currency string `json:"currency"`

	Income      []StatementRow `json:"income"`
	TotalIncome float64        `json:"total_income"`

	Deductions      []StatementRow `json:"deductions"`
	TotalDeductions float64        `json:"total_deductions"`

	NetIncomeAttributableToClients float64 `json:"net_income_attributable_to_clients"`

	DirectExpenses      []StatementRow `json:"direct_expenses"`
	TotalDirectExpenses float64        `json:"total_direct_expenses"`

	ProfitToClients float64             `json:"profit_to_clients"`
	ClientShares    []ClientProfitShare `json:"client_shares"`
}

// BuildProfitAndLoss curates the income statement into the firm's own
// layout: income by asset class, the deductions a period's profit accrual
// carves off before anything is left for the client, and a per-client split
// of what that leaves. Every named line is backed by one or more accounts in
// the chart; sweepRemaining guarantees a posting to an account outside the
// named lines still surfaces rather than silently disappearing.
func BuildProfitAndLoss(from, to string) (*ProfitAndLoss, error) {
	balances, err := accountBalances(from, to)
	if err != nil {
		return nil, err
	}
	net := netByAccountCode(balances)

	report := &ProfitAndLoss{From: from, To: to, Currency: baseCurrency}

	income := []StatementRow{
		namedRow("Income — Investment Property", net, true, AccRentalIncome),
		namedRow("Income — Deposits", net, true, AccFixedDepositIncome),
		namedRow("Income — Sukuk Bonds", net, true, AccSukukIncome),
		namedRow("Income — Special Funds", net, true, AccSpecialFundIncome),
		namedRow("Income — Private Financing", net, true, AccPrivateFinancingIncome),
		{
			Name: "Income — FX gain / (loss)", Codes: []string{AccFXGain, AccFXLoss},
			Amount: round2(-net[AccFXGain] - net[AccFXLoss]),
		},
	}
	incomeConsumed := map[string]bool{
		AccRentalIncome: true, AccFixedDepositIncome: true, AccSukukIncome: true,
		AccSpecialFundIncome: true, AccPrivateFinancingIncome: true,
		AccFXGain: true, AccFXLoss: true,
	}
	income = append(income, sweepRemaining(balances, models.AccountIncome, nil, incomeConsumed)...)
	report.Income = income
	report.TotalIncome = sumRows(income)

	deductions := []StatementRow{
		namedRow("Less: withholding tax at source", net, false, AccWithholdingTaxAtSource),
		namedRow("Less: final withholding tax", net, false, AccWithholdingTaxFinal),
		namedRow("Less: custody fees", net, false, AccCustodyFeeExpense),
		namedRow("Less: Financial Services Charge (SIBK)", net, false, sibkManagementFeeAccounts...),
	}
	deductionsConsumed := map[string]bool{
		AccFXLoss: true, AccWithholdingTaxAtSource: true,
		AccWithholdingTaxFinal: true, AccCustodyFeeExpense: true,
	}
	for _, code := range sibkManagementFeeAccounts {
		deductionsConsumed[code] = true
	}
	report.Deductions = deductions
	report.TotalDeductions = sumRows(deductions)

	report.NetIncomeAttributableToClients = round2(report.TotalIncome - report.TotalDeductions)

	direct := sweepRemaining(balances, models.AccountExpense, nil, deductionsConsumed)
	report.DirectExpenses = direct
	report.TotalDirectExpenses = sumRows(direct)

	report.ProfitToClients = round2(report.NetIncomeAttributableToClients - report.TotalDirectExpenses)

	shares, err := clientProfitShares(from, to)
	if err != nil {
		return nil, err
	}
	report.ClientShares = shares

	return report, nil
}

type BalanceSheet struct {
	AsAt     string `json:"as_at"`
	Currency string `json:"currency"`

	Assets      []StatementRow `json:"assets"`
	TotalAssets float64        `json:"total_assets"`

	Liabilities      []StatementRow `json:"liabilities"`
	TotalLiabilities float64        `json:"total_liabilities"`

	// NetAssetsAUM is what the fund actually holds, net of what it owes
	// outright (the Liabilities above) — before setting that against the
	// client money it represents.
	NetAssetsAUM float64 `json:"net_assets_aum"`

	// FundedBy is how NetAssetsAUM breaks down as client money: what clients
	// have put in and taken out, and what profit has been credited and paid
	// out. ClientFunds is its total.
	FundedBy    []StatementRow `json:"funded_by"`
	ClientFunds float64        `json:"client_funds"`

	// OtherEquity is whatever sits in the Client Profits (2200) or Fund
	// Equity (3100) groups outside the movements FundedBy already accounts
	// for — normally empty, since nothing the app posts writes to either
	// group; a non-zero row here is a hand-written journal.
	OtherEquity      []StatementRow `json:"other_equity"`
	TotalOtherEquity float64        `json:"total_other_equity"`

	// Balanced is the real double-entry identity: assets equal liabilities
	// plus equity. ClientFundsLedger is the Client Trust Funds group (2100)
	// as actually posted — the liability side of that identity.
	ClientFundsLedger float64 `json:"client_funds_ledger"`
	Balanced          bool    `json:"balanced"`

	// Difference is the template's own control line: ClientFundsLedger less
	// the bottom-up ClientFunds total above. Both are sums over the same
	// transactions grouped differently, so this is normally zero; non-zero
	// only if a hand-written journal reached 2100 outside the RECEIPT /
	// PROFIT / WITHDRAWAL / FEE categories FundedBy sums.
	Difference        float64 `json:"difference"`
	DifferenceMatched bool    `json:"difference_matched"`
}

// BuildBalanceSheet states the position as at a date, in the firm's own
// layout: assets by type, netted against what is owed outright to reach the
// assets under management, then how that AUM is funded by client money.
func BuildBalanceSheet(asAt string) (*BalanceSheet, error) {
	if strings.TrimSpace(asAt) == "" {
		asAt = time.Now().Format(dateLayout)
	}

	balances, err := accountBalances("", asAt)
	if err != nil {
		return nil, err
	}
	net := netByAccountCode(balances)

	sheet := &BalanceSheet{AsAt: asAt, Currency: baseCurrency}

	cashCodes, err := childAccountCodes(AccCashBankGroup)
	if err != nil {
		return nil, err
	}
	assets := []StatementRow{
		namedRow("Cash at bank", net, false, cashCodes...),
		namedRow("Investment property (cost)", net, false, AccProperty),
		namedRow("Deposits (fixed and Wakala)", net, false, AccFixedDepositsBOA, AccFixedDeposits),
		namedRow("Sukuk bonds", net, false, AccSukuk),
		namedRow("Special funds", net, false, AccSpecialFunds),
		namedRow("Private financing", net, false, AccPrivateFinancing),
		namedRow("Accrued profit receivable", net, false, AccAccruedIncome),
	}
	assetsConsumed := map[string]bool{
		AccProperty: true, AccFixedDepositsBOA: true, AccFixedDeposits: true,
		AccSukuk: true, AccSpecialFunds: true, AccPrivateFinancing: true, AccAccruedIncome: true,
	}
	for _, code := range cashCodes {
		assetsConsumed[code] = true
	}
	assets = append(assets, sweepRemaining(balances, models.AccountAsset, nil, assetsConsumed)...)
	sheet.Assets = assets
	sheet.TotalAssets = sumRows(assets)

	payablesCodes := []string{AccFeePayableSIBK, AccCustodyFeePayable, AccFinalWHTPayable}
	liabilities := []StatementRow{
		namedRow("Payables — FSC, custody fees & final tax", net, true, payablesCodes...),
	}
	liabilitiesConsumed := map[string]bool{}
	for _, code := range payablesCodes {
		liabilitiesConsumed[code] = true
	}
	payablesGroup, err := childAccountCodes("2300")
	if err != nil {
		return nil, err
	}
	liabilities = append(liabilities, sweepRemaining(balances, models.AccountLiability, payablesGroup, liabilitiesConsumed)...)
	sheet.Liabilities = liabilities
	sheet.TotalLiabilities = sumRows(liabilities)

	sheet.NetAssetsAUM = round2(sheet.TotalAssets - sheet.TotalLiabilities)

	fundedBy, clientFunds, err := fundedByClients(asAt)
	if err != nil {
		return nil, err
	}
	sheet.FundedBy = fundedBy
	sheet.ClientFunds = clientFunds

	clientProfitsGroup, err := childAccountCodes("2200")
	if err != nil {
		return nil, err
	}
	fundEquityGroup, err := childAccountCodes("3100")
	if err != nil {
		return nil, err
	}
	otherEquity := append(
		sweepRemaining(balances, models.AccountLiability, clientProfitsGroup, map[string]bool{}),
		sweepRemaining(balances, models.AccountEquity, fundEquityGroup, map[string]bool{})...,
	)
	// Income is only client money once it has actually been credited to a
	// client via a PROFIT transaction (that is what raises the Client Trust
	// Funds liability). Income the firm has recognised but not yet allocated
	// that way — a rental invoice just raised, say — sits nowhere else on the
	// balance sheet, so without this line the two sides would disagree by
	// exactly that amount. It is temporary: a real closing entry would move
	// it into Retained Earnings (3110) or a client's PROFIT credit instead.
	if undistributed := round2(cumulativeIncomeLessExpense(balances)); undistributed != 0 {
		otherEquity = append(otherEquity, StatementRow{
			Name: "Income recognised, not yet credited to a client", Amount: undistributed,
		})
	}
	sheet.OtherEquity = otherEquity
	sheet.TotalOtherEquity = sumRows(otherEquity)

	clientFundsChildren, err := childAccountCodes(AccClientTrustFundsGroup)
	if err != nil {
		return nil, err
	}
	sheet.ClientFundsLedger = round2(-sumCodes(net, clientFundsChildren...))

	sheet.Balanced = math.Abs(sheet.NetAssetsAUM-(sheet.ClientFundsLedger+sheet.TotalOtherEquity)) < reconciliationTolerance
	sheet.Difference = round2(sheet.ClientFundsLedger - sheet.ClientFunds)
	sheet.DifferenceMatched = math.Abs(sheet.Difference) < reconciliationTolerance

	return sheet, nil
}

// fundedByClients is the cumulative, since-inception movement of client
// money up to asAt: what has been put in and taken out, and what profit has
// been credited and paid out. Capital withdrawn and profit paid out are not
// tagged apart on a withdrawal today, so profit paid out is approximated as
// withdrawals capped at cumulative profit credited, with the remainder read
// as capital withdrawn.
func fundedByClients(asAt string) ([]StatementRow, float64, error) {
	transactions, err := postedTransactions(TransactionFilters{To: asAt})
	if err != nil {
		return nil, 0, err
	}

	var capitalContributed, totalWithdrawn, cumulativeProfit, feesCharged float64
	for _, transaction := range transactions {
		switch transaction.TxnType {
		case models.TxnTypeReceipt:
			capitalContributed += transaction.BaseAmount
		case models.TxnTypeWithdrawal:
			totalWithdrawn += transaction.BaseAmount
		case models.TxnTypeProfit:
			cumulativeProfit += transaction.BaseAmount
		case models.TxnTypeFee:
			feesCharged += transaction.BaseAmount
		}
	}

	profitPaidOut := math.Min(totalWithdrawn, cumulativeProfit)
	capitalWithdrawn := totalWithdrawn - profitPaidOut

	rows := []StatementRow{
		{Name: "Capital contributed", Amount: round2(capitalContributed)},
		{Name: "Capital withdrawn / returned", Amount: round2(-capitalWithdrawn)},
		{Name: "Cumulative profit credited", Amount: round2(cumulativeProfit)},
		{Name: "Profit paid out", Amount: round2(-profitPaidOut)},
	}
	if feesCharged != 0 {
		rows = append(rows, StatementRow{Name: "Management fees charged to clients", Amount: round2(-feesCharged)})
	}
	return rows, sumRows(rows), nil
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

	// The placement book's own cash and invested cost. Invested is what the
	// approved orders hold, not AUM less cash: AUM also carries the accrued
	// income and payables a cutover brings in, which sit beside the
	// investments rather than inside them.
	book, err := computeBookAUM()
	if err != nil {
		return nil, err
	}
	portfolioCash, portfolioInvested := book.Cash, book.Invested

	var glInvestments float64
	for _, code := range investmentAccounts {
		glInvestments += netByCode[code]
	}

	result := &AccountingReconciliation{
		RunAt: time.Now(), Currency: baseCurrency, Controls: []AccountingControl{},
	}

	// Client funds. The two sides measure different things and have to be put
	// on the same footing first. The client-money liability is the Client
	// Trust Funds group (2100) plus the Client Profits group (2200, where a
	// cutover carries profit brought forward), every client's own account
	// summed; the funds ledger tracks what is left uninvested. The posting
	// rules make the difference exactly the cost of what has been invested,
	// so
	//
	//	uninvested client funds = trust funds + client profits − investments at cost
	//
	// The funds ledger is built from typed transactions, and one thing reaches
	// the client's claim without being one: a cutover's opening position,
	// posted from its own lines rather than a typed transaction the ledger's
	// own loop reads. That is added to the funds ledger's side from its own
	// source, so the comparison is the same claim measured twice rather than
	// the ledger against a sub-ledger that has never heard of it. A profit
	// accrual's own client-share leg is NOT added here a second time: it is a
	// JOURNAL transaction, and the funds ledger already reads it correctly off
	// its own journal_entries — see isUntypedClientFundsMovement and
	// clientFundsAmount — so adding accrualProfitCreditedToClients here as
	// well would double it.
	// A break here means something reached a client account with no source
	// behind it — a hand-written journal against it, most likely.
	trustNet, err := sumNetByParent(netByCode, AccClientTrustFundsGroup)
	if err != nil {
		return nil, err
	}
	profitsNet, err := sumNetByParent(netByCode, AccClientProfitsGroup)
	if err != nil {
		return nil, err
	}
	cutoverPosition, err := cutoverClientFundsPosition()
	if err != nil {
		return nil, err
	}
	result.add(AccountingControl{
		Control: "Client funds control",
		SourceA: "General ledger 2100 + 2200 groups less investments",
		SourceB: "Client funds ledger + cutover opening position",
		AmountA: round2(-trustNet - profitsNet - glInvestments),
		AmountB: round2(ledger.Totals.Closing + cutoverPosition),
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

// clientMoneyGroups are the two groups a client's claim lives in.
var clientMoneyGroups = []string{AccClientTrustFundsGroup, AccClientProfitsGroup}

// clientMoneyCodes is every account under the client-money groups.
func clientMoneyCodes() (map[string]bool, error) {
	codes := map[string]bool{}
	for _, group := range clientMoneyGroups {
		children, err := childAccountCodes(group)
		if err != nil {
			return nil, err
		}
		for _, code := range children {
			codes[code] = true
		}
	}
	return codes, nil
}

// cutoverClientFundsPosition is the uninvested client money the approved
// client cutovers opened, worked out from the cutovers' own lines rather than
// the ledger: the claim they put on client accounts (credits less debits on
// 2100 and 2200 accounts) less the cost of the investments they brought on
// (debits on 12xx accounts). In USD at each cutover's own date.
//
// The funds ledger itself is left out of this on purpose: a cutover's journal
// is typed OPENING_BALANCE, so the funds ledger may already count part of it,
// and that part is taken back out so nothing is counted twice.
func cutoverClientFundsPosition() (float64, error) {
	var batches []models.ClientOnboardingBatch
	if err := DB.Preload("Lines").
		Where("status = ?", models.OnboardingApproved).Find(&batches).Error; err != nil {
		return 0, err
	}
	if len(batches) == 0 {
		return 0, nil
	}
	client, err := clientMoneyCodes()
	if err != nil {
		return 0, err
	}
	invest := map[string]bool{}
	for _, code := range investmentAccounts {
		invest[code] = true
	}

	var position float64
	journalIDs := map[string]bool{}
	for _, batch := range batches {
		date := batch.CutoverDate
		if len(date) > 10 {
			date = date[:10]
		}
		for _, line := range batch.Lines {
			code := strings.ToUpper(strings.TrimSpace(line.AccountCode))
			currency := strings.ToUpper(strings.TrimSpace(line.Currency))
			if currency == "" {
				currency = baseCurrency
			}
			rate, err := holdingExchangeRate(currency, date)
			if err != nil {
				return 0, err
			}
			switch {
			case client[code]:
				position += (line.Credit - line.Debit) * rate
			case invest[code]:
				position -= (line.Debit - line.Credit) * rate
			}
		}
		for _, id := range strings.Split(batch.JournalIDs, ",") {
			if id = strings.TrimSpace(id); id != "" {
				journalIDs[id] = true
			}
		}
	}

	// Whatever of those journals the funds ledger already counted.
	if len(journalIDs) > 0 {
		transactions, err := postedTransactions(TransactionFilters{})
		if err != nil {
			return 0, err
		}
		for _, transaction := range transactions {
			if !journalIDs[transaction.ID] {
				continue
			}
			for _, movement := range fundsMovements(transaction) {
				position -= movement.signedAmount
			}
		}
	}
	return round2(position), nil
}

// accrualProfitCreditedToClients is the profit accruals have credited to
// client accounts: journals that take income to a client-money account (the
// client's share of what an investment earned), net of any reversed. Accruals
// are journals, which the funds ledger does not count, so they are added from
// here — the transactions themselves, not the ledger lines the control's other
// side reads.
func accrualProfitCreditedToClients() (float64, error) {
	client, err := clientMoneyCodes()
	if err != nil {
		return 0, err
	}
	if len(client) == 0 {
		return 0, nil
	}
	income, err := incomeAccountCodes()
	if err != nil {
		return 0, err
	}
	var rows []models.Transaction
	if err := DB.Where("txn_type = ? AND status = ?", models.TxnTypeJournal, models.TxnPosted).
		Find(&rows).Error; err != nil {
		return 0, err
	}
	var total float64
	for _, row := range rows {
		switch {
		case income[row.DebitAccount] && client[row.CreditAccount]:
			total += row.BaseAmount
		case client[row.DebitAccount] && income[row.CreditAccount]:
			total -= row.BaseAmount
		}
	}
	return round2(total), nil
}

// incomeAccountCodes is every account the chart types as income.
func incomeAccountCodes() (map[string]bool, error) {
	var codes []string
	if err := DB.Model(&models.LedgerAccount{}).Where("type = ?", models.AccountIncome).
		Pluck("code", &codes).Error; err != nil {
		return nil, err
	}
	out := make(map[string]bool, len(codes))
	for _, code := range codes {
		out[code] = true
	}
	return out, nil
}
