package services

// Period statements read the ledger as a run of periods rather than as one
// flat list of movements: a client's funds and SIBK's own profit-share, each
// with an opening and a closing balance for every month, quarter, half or
// year in the range, and the placements that moved them.
//
// None of the arithmetic is new. Balances accumulate the same posted
// transactions the flat statement walks, and the comparison nets the same
// journal entries the trial balance does, so a period statement can never
// quote a figure the rest of the accounting module disagrees with. All this
// does is bucket those movements by date and attribute them to the placement
// and the client they were posted against.

import (
	"sort"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"
)

/* ---- Periods ---- */

// PeriodColumn names one bucket of a periodic report and the calendar span it
// covers.
type PeriodColumn struct {
	Period string `json:"period"` // 2026-01, 2026-Q1, 2026-H1, 2026
	Label  string `json:"label"`  // Jan 2026, Q1 2026, H1 2026, 2026
	Start  string `json:"start"`
	End    string `json:"end"`
}

// periodBucketOf is the bucket a posting date falls into. It reuses the
// profit report's own keys, so "Q1 2026" names the same span in an accounting
// statement as it does on the profit screen.
func periodBucketOf(date, granularity string) (string, string) {
	at, err := time.Parse(dateLayout, normaliseDate(date))
	if err != nil {
		return date, date
	}
	return profitPeriodKey(at.Format(monthPeriodLayout), at.Format("Jan 2006"), granularity)
}

// periodColumns is every bucket between two dates, in order. A period nothing
// was posted in still earns its column: a comparison that silently dropped
// the quiet quarters would read as though the book skipped them.
func periodColumns(from, to, granularity string) ([]PeriodColumn, error) {
	start, err := time.Parse(dateLayout, normaliseDate(from))
	if err != nil {
		return nil, BadRequest("from must be a date formatted YYYY-MM-DD")
	}
	end, err := time.Parse(dateLayout, normaliseDate(to))
	if err != nil {
		return nil, BadRequest("to must be a date formatted YYYY-MM-DD")
	}
	if end.Before(start) {
		return nil, BadRequest("The period ends before it starts")
	}

	columns := []PeriodColumn{}
	index := map[string]int{}
	// A bucket is always a whole number of calendar months, so walking the
	// range a month at a time can never split one across two columns.
	at := time.Date(start.Year(), start.Month(), 1, 0, 0, 0, 0, time.UTC)
	for months := 0; !at.After(end); at, months = at.AddDate(0, 1, 0), months+1 {
		if months >= maxScheduleMonths {
			return nil, BadRequest("That range is too long to report on — narrow the dates")
		}
		key, label := profitPeriodKey(at.Format(monthPeriodLayout), at.Format("Jan 2006"), granularity)
		monthEnd := at.AddDate(0, 1, -1).Format(dateLayout)
		if position, seen := index[key]; seen {
			columns[position].End = monthEnd
			continue
		}
		index[key] = len(columns)
		columns = append(columns, PeriodColumn{
			Period: key, Label: label, Start: at.Format(dateLayout), End: monthEnd,
		})
	}
	return columns, nil
}

// columnIndex maps a bucket key onto its position, so a transaction is filed
// in one lookup rather than a scan per movement.
func columnIndex(columns []PeriodColumn) map[string]int {
	index := make(map[string]int, len(columns))
	for position, column := range columns {
		index[column.Period] = position
	}
	return index
}

// statementRange fills in the dates a statement was asked for without: the
// year to date, which is the span a desk means by "this period".
func statementRange(from, to string) (string, string) {
	if strings.TrimSpace(to) == "" {
		to = time.Now().Format(dateLayout)
	}
	if strings.TrimSpace(from) == "" {
		from = time.Now().Format("2006") + "-01-01"
	}
	return normaliseDate(from), normaliseDate(to)
}

/* ---- Profit by placement ---- */

// AssetProfitLine is what one placement earned over a period and how it was
// divided between the client and the firm.
//
// The figures are read off the accrual legs themselves rather than recomputed
// from the schedule. Income credited against an order, less every expense
// debited against the same order, is by construction what is left for the
// client — so the line cannot disagree with the income statement the way a
// separately computed figure eventually would.
type AssetProfitLine struct {
	OrderID       string  `json:"order_id"`
	OrderNumber   string  `json:"order_number"`
	InstrumentID  string  `json:"instrument_id"`
	Counterparty  string  `json:"counterparty"`
	AssetClass    string  `json:"asset_class"`
	PortfolioID   string  `json:"portfolio_id"`
	PortfolioName string  `json:"portfolio_name"`
	ClientID      string  `json:"client_id"`
	ClientName    string  `json:"client_name"`
	GrossProfit   float64 `json:"gross_profit"`
	// Tax and custody charges. The firm's own profit-share is carried
	// separately below rather than folded in here, so the line reads as
	// gross − expenses − firm share = client share.
	Expenses    float64 `json:"expenses"`
	FirmShare   float64 `json:"firm_share"`
	ClientShare float64 `json:"client_share"`
}

// assetProfit accumulates one order's legs. Expenses here is every expense
// debit, the firm's profit-share included; the line above separates them.
type assetProfit struct {
	clientID  string
	gross     float64
	expenses  float64
	firmShare float64
}

// attributeAssetProfit folds one posted transaction into the running profit of
// the placement it was raised against. A transaction naming no order — a
// contribution, a withdrawal, a house journal — attributes to nothing.
func attributeAssetProfit(into map[string]*assetProfit, transaction models.Transaction,
	accounts map[string]models.LedgerAccount) {

	if transaction.OrderID == nil || strings.TrimSpace(*transaction.OrderID) == "" {
		return
	}
	orderID := strings.TrimSpace(*transaction.OrderID)

	entry, known := into[orderID]
	if !known {
		entry = &assetProfit{}
		if transaction.ClientID != nil {
			entry.clientID = strings.TrimSpace(*transaction.ClientID)
		}
		into[orderID] = entry
	}

	// One leg can count on both sides: withholding deducted at source debits
	// an expense and credits income, because it is part of the gross the bank
	// earned as well as a cost that never reaches the client.
	if accounts[transaction.CreditAccount].Type == models.AccountIncome {
		entry.gross += transaction.BaseAmount
	}
	if accounts[transaction.DebitAccount].Type == models.AccountExpense {
		entry.expenses += transaction.BaseAmount
	}
	if transaction.CreditAccount == AccFeePayableSIBK {
		entry.firmShare += transaction.BaseAmount
	}
}

// orderLabel is what a placement is called on a statement.
type orderLabel struct {
	OrderNumber  string
	InstrumentID string
	Counterparty string
	AssetClass   string
	PortfolioID  string
}

// orderLabelLookup names the placements a statement attributed profit to.
// Deleting an order leaves its postings in the ledger, so a line whose order
// is gone still reports the figures under the id it was earned against.
func orderLabelLookup(ids []string) (map[string]orderLabel, error) {
	labels := map[string]orderLabel{}
	if len(ids) == 0 {
		return labels, nil
	}

	var orders []models.Order
	if err := DB.Where("id IN ?", ids).Find(&orders).Error; err != nil {
		return nil, err
	}
	for _, order := range orders {
		labels[order.ID] = orderLabel{
			OrderNumber:  order.OrderNumber,
			InstrumentID: order.InstrumentID,
			Counterparty: order.Counterparty,
			AssetClass:   order.AssetClass,
			PortfolioID:  order.PortfolioID,
		}
	}
	return labels, nil
}

// AssetClassProfit is what one asset class earned over a period — fixed
// deposits against private credit against property — which is the altitude a
// client reads their own statement at. The placements behind it are the line
// below; this is the line they add up to.
type AssetClassProfit struct {
	AssetClass  string  `json:"asset_class"`
	Placements  int     `json:"placements"`
	GrossProfit float64 `json:"gross_profit"`
	Expenses    float64 `json:"expenses"`
	FirmShare   float64 `json:"firm_share"`
	ClientShare float64 `json:"client_share"`
}

// assetClassProfit rolls placement lines up by the class they belong to,
// largest client share first. A placement whose order has been deleted keeps
// its profit on the statement under a heading of its own rather than being
// dropped from a total it is genuinely part of.
func assetClassProfit(lines []AssetProfitLine) []AssetClassProfit {
	byClass := map[string]*AssetClassProfit{}
	for _, line := range lines {
		class := strings.TrimSpace(line.AssetClass)
		if class == "" {
			class = "Unclassified"
		}
		entry, known := byClass[class]
		if !known {
			entry = &AssetClassProfit{AssetClass: class}
			byClass[class] = entry
		}
		entry.Placements++
		entry.GrossProfit += line.GrossProfit
		entry.Expenses += line.Expenses
		entry.FirmShare += line.FirmShare
		entry.ClientShare += line.ClientShare
	}

	classes := make([]AssetClassProfit, 0, len(byClass))
	for _, entry := range byClass {
		entry.GrossProfit = round2(entry.GrossProfit)
		entry.Expenses = round2(entry.Expenses)
		entry.FirmShare = round2(entry.FirmShare)
		entry.ClientShare = round2(entry.ClientShare)
		classes = append(classes, *entry)
	}
	sort.SliceStable(classes, func(i, j int) bool {
		if classes[i].ClientShare != classes[j].ClientShare {
			return classes[i].ClientShare > classes[j].ClientShare
		}
		return classes[i].AssetClass < classes[j].AssetClass
	})
	return classes
}

// totalClientShare is what a run of placements left for the client.
func totalClientShare(lines []AssetProfitLine) float64 {
	total := 0.0
	for _, line := range lines {
		total += line.ClientShare
	}
	return round2(total)
}

// assetProfitLines turns an accumulator into the lines a statement shows,
// largest client share first — the order the question "what earned this"
// wants answering in.
func assetProfitLines(earned map[string]*assetProfit, labels map[string]orderLabel,
	clientNames, portfolioNames map[string]string) []AssetProfitLine {

	lines := make([]AssetProfitLine, 0, len(earned))
	for orderID, entry := range earned {
		// An order that moved cash but earned nothing — a placement in the
		// month it was raised — carries no profit line.
		if round2(entry.gross) == 0 && round2(entry.expenses) == 0 {
			continue
		}
		label := labels[orderID]
		line := AssetProfitLine{
			OrderID:       orderID,
			OrderNumber:   label.OrderNumber,
			InstrumentID:  label.InstrumentID,
			Counterparty:  label.Counterparty,
			AssetClass:    label.AssetClass,
			PortfolioID:   label.PortfolioID,
			PortfolioName: portfolioNames[label.PortfolioID],
			ClientID:      entry.clientID,
			ClientName:    clientNames[entry.clientID],
			GrossProfit:   round2(entry.gross),
			Expenses:      round2(entry.expenses - entry.firmShare),
			FirmShare:     round2(entry.firmShare),
			ClientShare:   round2(entry.gross - entry.expenses),
		}
		lines = append(lines, line)
	}

	sort.SliceStable(lines, func(i, j int) bool {
		if lines[i].ClientShare != lines[j].ClientShare {
			return lines[i].ClientShare > lines[j].ClientShare
		}
		return lines[i].OrderID < lines[j].OrderID
	})
	return lines
}

/* ---- Client statement, period by period ---- */

// PeriodMovements are a statement period's control columns.
//
// Profit is counted as it is earned, not as it is allocated. The accrual is
// where a period's profit is actually recognised, placement by placement;
// the separate allocation that moves it into a client's trust-funds account
// is a transfer of an entitlement already earned, not income of its own, so
// it is reported beside the balance rather than added to it. Counting both
// would state the same profit twice — and on a book that accrues without
// ever posting the allocation, counting only the allocation states it as
// nothing at all.
type PeriodMovements struct {
	Receipts    float64 `json:"receipts"`
	Investments float64 `json:"investments"`
	// The client's share of what the period's placements earned.
	ProfitEarned float64 `json:"profit_earned"`
	// What of it has been moved into the client's trust-funds account.
	ProfitAllocated float64 `json:"profit_allocated"`
	Fees            float64 `json:"fees"`
	Withdrawals     float64 `json:"withdrawals"`
	Transfers       float64 `json:"transfers"`
	// What the columns above come to on the client's position, net.
	Movement float64 `json:"movement"`
}

// settleMovement states the control formula once, so a period row, the
// opening balance and the whole-span total can never disagree about it:
//
//	receipts − investments + profit earned − fees − withdrawals ± transfers
func settleMovement(movements *PeriodMovements) {
	movements.Movement = round2(movements.Receipts - movements.Investments +
		movements.ProfitEarned - movements.Fees - movements.Withdrawals + movements.Transfers)
}

// ClientPeriodRow is one period of a client's statement: what they opened
// with, what moved, what they closed on, and which placements earned the
// profit among it.
type ClientPeriodRow struct {
	PeriodColumn
	PeriodMovements
	Opening float64 `json:"opening"`
	Closing float64 `json:"closing"`
	// The period's profit by asset class, and the placements behind it.
	AssetClasses []AssetClassProfit `json:"asset_classes"`
	Assets       []AssetProfitLine  `json:"assets"`
}

// ClientPeriodStatement is one client's funds over a run of periods — or the
// whole book's, where no client is named.
type ClientPeriodStatement struct {
	ClientID    string `json:"client_id"`
	ClientName  string `json:"client_name"`
	PortfolioID string `json:"portfolio_id"`
	From        string `json:"from"`
	To          string `json:"to"`
	Period      string `json:"period"`
	Currency    string `json:"currency"`
	PeriodMovements
	Opening float64           `json:"opening"`
	Closing float64           `json:"closing"`
	Rows    []ClientPeriodRow `json:"rows"`
	// The whole span's profit by asset class, and the placements behind it,
	// largest client share first.
	AssetClasses []AssetClassProfit `json:"asset_classes"`
	Assets       []AssetProfitLine  `json:"assets"`
}

// BuildClientPeriodStatement walks a client's posted movements into period
// buckets, carrying the closing balance of one period into the opening of the
// next so the statement reads as a continuous running balance.
//
// Pass an empty client id for the whole book; every profit line then names
// the client it was earned for.
func BuildClientPeriodStatement(clientID, portfolioID, from, to, period string) (*ClientPeriodStatement, error) {
	granularity, err := resolveProfitPeriod(period)
	if err != nil {
		return nil, err
	}
	from, to = statementRange(from, to)

	columns, err := periodColumns(from, to, granularity)
	if err != nil {
		return nil, err
	}

	clientNames, err := clientNameLookup()
	if err != nil {
		return nil, err
	}
	clientID = strings.TrimSpace(clientID)
	name := ""
	if clientID != "" {
		known := false
		if name, known = clientNames[clientID]; !known {
			return nil, NotFound("Client not found")
		}
	}

	transactions, err := postedTransactions(TransactionFilters{
		ClientID:    clientID,
		PortfolioID: portfolioID,
		To:          to,
	})
	if err != nil {
		return nil, err
	}
	accounts, err := accountLookup()
	if err != nil {
		return nil, err
	}
	portfolioNames, err := portfolioNameLookup()
	if err != nil {
		return nil, err
	}

	statement := &ClientPeriodStatement{
		ClientID:    clientID,
		ClientName:  name,
		PortfolioID: portfolioID,
		From:        from,
		To:          to,
		Period:      granularity,
		Currency:    baseCurrency,
		Rows:        make([]ClientPeriodRow, len(columns)),
		Assets:      []AssetProfitLine{},
	}
	for position, column := range columns {
		statement.Rows[position].PeriodColumn = column
		statement.Rows[position].Assets = []AssetProfitLine{}
	}

	index := columnIndex(columns)
	// Everything dated before the range builds the opening balance, which is
	// accumulated exactly like a period so the formula behind it is the one
	// every row uses.
	var openingMovements PeriodMovements
	openingEarned := map[string]*assetProfit{}
	earnedByPeriod := make([]map[string]*assetProfit, len(columns))
	earnedOverSpan := map[string]*assetProfit{}

	for _, transaction := range transactions {
		date := normaliseDate(transaction.TxnDate)

		movements := &openingMovements
		earned := openingEarned
		if date >= from {
			position, known := index[date2bucket(date, granularity)]
			if !known {
				continue
			}
			movements = &statement.Rows[position].PeriodMovements
			if earnedByPeriod[position] == nil {
				earnedByPeriod[position] = map[string]*assetProfit{}
			}
			earned = earnedByPeriod[position]
		}

		for _, movement := range fundsMovements(transaction) {
			if portfolioID != "" && movement.portfolioID != portfolioID {
				continue
			}
			switch transaction.TxnType {
			case models.TxnTypeReceipt:
				movements.Receipts += transaction.BaseAmount
			case models.TxnTypeInvestment:
				movements.Investments += transaction.BaseAmount
			case models.TxnTypeProfit:
				movements.ProfitAllocated += transaction.BaseAmount
			case models.TxnTypeFee:
				movements.Fees += transaction.BaseAmount
			case models.TxnTypeWithdrawal:
				movements.Withdrawals += transaction.BaseAmount
			case models.TxnTypeTransfer:
				movements.Transfers += movement.signedAmount
			}
		}

		// Profit is attributed from the accrual legs, which move no client
		// money of their own and so are never seen by the loop above.
		attributeAssetProfit(earned, transaction, accounts)
		if date >= from {
			attributeAssetProfit(earnedOverSpan, transaction, accounts)
		}
	}

	orderIDs := make([]string, 0, len(earnedOverSpan)+len(openingEarned))
	for orderID := range earnedOverSpan {
		orderIDs = append(orderIDs, orderID)
	}
	for orderID := range openingEarned {
		orderIDs = append(orderIDs, orderID)
	}
	labels, err := orderLabelLookup(orderIDs)
	if err != nil {
		return nil, err
	}

	openingMovements.ProfitEarned = totalClientShare(
		assetProfitLines(openingEarned, labels, clientNames, portfolioNames))
	settleMovement(&openingMovements)
	statement.Opening = openingMovements.Movement

	// The closing balance of one period opens the next, so the running
	// balance is continuous even across a period nothing moved in.
	running := statement.Opening
	for position := range statement.Rows {
		row := &statement.Rows[position]

		if earned := earnedByPeriod[position]; earned != nil {
			row.Assets = assetProfitLines(earned, labels, clientNames, portfolioNames)
			row.AssetClasses = assetClassProfit(row.Assets)
			row.ProfitEarned = totalClientShare(row.Assets)
		}

		row.PeriodMovements = roundMovements(row.PeriodMovements)
		settleMovement(&row.PeriodMovements)
		row.Opening = round2(running)
		running = round2(running + row.Movement)
		row.Closing = running

		addMovements(&statement.PeriodMovements, row.PeriodMovements)
	}

	statement.PeriodMovements = roundMovements(statement.PeriodMovements)
	settleMovement(&statement.PeriodMovements)
	statement.Closing = round2(running)
	statement.Assets = assetProfitLines(earnedOverSpan, labels, clientNames, portfolioNames)
	statement.AssetClasses = assetClassProfit(statement.Assets)
	return statement, nil
}

// BalanceBreakdown is how a client-funds balance as of one date was arrived
// at — the same control formula a statement's Opening and Closing settle on
// (see settleMovement), with the profit line opened out to the placements
// that earned it. There is no single ledger account this balance reads off:
// a client's trust-funds account captures receipts, investments, fees,
// withdrawals and transfers, but the profit folded in here is recognised
// against the income and expense accounts the accrual posts to, long before
// any of it is swept into trust funds — so the breakdown is computed the
// same way the statement computes it, not read off one account's movements.
type BalanceBreakdown struct {
	AsOf        string `json:"as_of"`
	ClientID    string `json:"client_id"`
	ClientName  string `json:"client_name"`
	PortfolioID string `json:"portfolio_id"`
	Currency    string `json:"currency"`
	PeriodMovements
	// The profit line above, opened out: by asset class, and by the
	// placement that earned it — gross profit less tax, custody fee and
	// SIBK's own share, which is exactly what totalClientShare below adds
	// back up to.
	AssetClasses []AssetClassProfit `json:"asset_classes"`
	Assets       []AssetProfitLine  `json:"assets"`
}

// BuildClientBalanceBreakdown is the exact arithmetic
// BuildClientPeriodStatement settles its Opening and Closing balances on
// (everything posted on or before asOf), read for its own sake rather than
// collapsed into a single number — so a figure on the statement can always
// be opened to see what it is the sum of. Pass an empty client id for the
// whole book.
func BuildClientBalanceBreakdown(clientID, portfolioID, asOf string) (*BalanceBreakdown, error) {
	asOf = normaliseDate(strings.TrimSpace(asOf))
	if asOf == "" {
		return nil, BadRequest("as_of is required")
	}

	clientNames, err := clientNameLookup()
	if err != nil {
		return nil, err
	}
	clientID = strings.TrimSpace(clientID)
	name := ""
	if clientID != "" {
		known := false
		if name, known = clientNames[clientID]; !known {
			return nil, NotFound("Client not found")
		}
	}

	transactions, err := postedTransactions(TransactionFilters{
		ClientID:    clientID,
		PortfolioID: portfolioID,
		To:          asOf,
	})
	if err != nil {
		return nil, err
	}
	accounts, err := accountLookup()
	if err != nil {
		return nil, err
	}
	portfolioNames, err := portfolioNameLookup()
	if err != nil {
		return nil, err
	}

	var movements PeriodMovements
	earned := map[string]*assetProfit{}
	for _, transaction := range transactions {
		for _, movement := range fundsMovements(transaction) {
			if portfolioID != "" && movement.portfolioID != portfolioID {
				continue
			}
			switch transaction.TxnType {
			case models.TxnTypeReceipt:
				movements.Receipts += transaction.BaseAmount
			case models.TxnTypeInvestment:
				movements.Investments += transaction.BaseAmount
			case models.TxnTypeProfit:
				movements.ProfitAllocated += transaction.BaseAmount
			case models.TxnTypeFee:
				movements.Fees += transaction.BaseAmount
			case models.TxnTypeWithdrawal:
				movements.Withdrawals += transaction.BaseAmount
			case models.TxnTypeTransfer:
				movements.Transfers += movement.signedAmount
			}
		}
		attributeAssetProfit(earned, transaction, accounts)
	}

	orderIDs := make([]string, 0, len(earned))
	for orderID := range earned {
		orderIDs = append(orderIDs, orderID)
	}
	labels, err := orderLabelLookup(orderIDs)
	if err != nil {
		return nil, err
	}

	assets := assetProfitLines(earned, labels, clientNames, portfolioNames)
	movements.ProfitEarned = totalClientShare(assets)
	movements = roundMovements(movements)
	settleMovement(&movements)

	return &BalanceBreakdown{
		AsOf: asOf, ClientID: clientID, ClientName: name, PortfolioID: portfolioID,
		Currency:        baseCurrency,
		PeriodMovements: movements,
		AssetClasses:    assetClassProfit(assets),
		Assets:          assets,
	}, nil
}

func addMovements(into *PeriodMovements, from PeriodMovements) {
	into.Receipts += from.Receipts
	into.Investments += from.Investments
	into.ProfitEarned += from.ProfitEarned
	into.ProfitAllocated += from.ProfitAllocated
	into.Fees += from.Fees
	into.Withdrawals += from.Withdrawals
	into.Transfers += from.Transfers
}

func roundMovements(movements PeriodMovements) PeriodMovements {
	return PeriodMovements{
		Receipts:        round2(movements.Receipts),
		Investments:     round2(movements.Investments),
		ProfitEarned:    round2(movements.ProfitEarned),
		ProfitAllocated: round2(movements.ProfitAllocated),
		Fees:            round2(movements.Fees),
		Withdrawals:     round2(movements.Withdrawals),
		Transfers:       round2(movements.Transfers),
		Movement:        round2(movements.Movement),
	}
}

/* ---- SIBK's own statement ---- */

// FirmClientProfit is what one client's holdings earned the firm over a
// period, and what of it has been settled out of custody.
type FirmClientProfit struct {
	ClientID   string  `json:"client_id"`
	ClientName string  `json:"client_name"`
	Earned     float64 `json:"earned"`
	Settled    float64 `json:"settled"`
}

// FirmPeriodRow is one period of SIBK's own account.
type FirmPeriodRow struct {
	PeriodColumn
	Opening float64 `json:"opening"`
	// The profit-share earned in the period, and the part of the balance
	// transferred out to the firm's own cash account.
	Earned  float64            `json:"earned"`
	Settled float64            `json:"settled"`
	Closing float64            `json:"closing"`
	Clients []FirmClientProfit `json:"clients"`
	// The period's profit by asset class, and the placements behind it.
	AssetClasses []AssetClassProfit `json:"asset_classes"`
	Assets       []AssetProfitLine  `json:"assets"`
}

// FirmStatement is SIBK's profit-share account read like a client's: what the
// firm earned from each client's holdings, period by period, what has been
// swept out of custody, and what is still owed to it.
//
// It runs on Fund Management Fee Payable — SIBK (2320), which the accrual
// credits with the firm's share of every placement's profit and the sweep to
// the firm's own cash account debits. That is the mirror of the client
// statement, which runs on the client trust-funds liability.
type FirmStatement struct {
	From        string `json:"from"`
	To          string `json:"to"`
	Period      string `json:"period"`
	Currency    string `json:"currency"`
	Account     string `json:"account"`
	AccountName string `json:"account_name"`

	Opening      float64 `json:"opening"`
	TotalEarned  float64 `json:"total_earned"`
	TotalSettled float64 `json:"total_settled"`
	Closing      float64 `json:"closing"`

	Rows []FirmPeriodRow `json:"rows"`
	// Every client that earned the firm anything over the whole span,
	// largest first.
	Clients []FirmClientProfit `json:"clients"`
	// The whole span's profit by asset class, and every placement behind it,
	// largest firm share first.
	AssetClasses []AssetClassProfit `json:"asset_classes"`
	Assets       []AssetProfitLine  `json:"assets"`
}

// BuildFirmStatement reads the firm's profit-share account over a run of
// periods. Pass an empty range for the year to date.
func BuildFirmStatement(from, to, period string) (*FirmStatement, error) {
	granularity, err := resolveProfitPeriod(period)
	if err != nil {
		return nil, err
	}
	from, to = statementRange(from, to)

	columns, err := periodColumns(from, to, granularity)
	if err != nil {
		return nil, err
	}

	accounts, err := accountLookup()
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

	// Everything that has ever touched the account, up to the end of the
	// range: the opening balance is the part of it dated before the start.
	var transactions []models.Transaction
	query := DB.Model(&models.Transaction{}).
		Where("status = ?", models.TxnPosted).
		Where("debit_account = ? OR credit_account = ?", AccFeePayableSIBK, AccFeePayableSIBK).
		Where("txn_date <= ?", to)
	if err := query.Find(&transactions).Error; err != nil {
		return nil, err
	}
	sort.SliceStable(transactions, func(i, j int) bool {
		left, right := normaliseDate(transactions[i].TxnDate), normaliseDate(transactions[j].TxnDate)
		if left != right {
			return left < right
		}
		return transactions[i].CreatedAt.Before(transactions[j].CreatedAt)
	})

	statement := &FirmStatement{
		From: from, To: to, Period: granularity, Currency: baseCurrency,
		Account:     AccFeePayableSIBK,
		AccountName: accounts[AccFeePayableSIBK].Name,
		Rows:        make([]FirmPeriodRow, len(columns)),
		Clients:     []FirmClientProfit{},
		Assets:      []AssetProfitLine{},
	}
	for position, column := range columns {
		statement.Rows[position].PeriodColumn = column
		statement.Rows[position].Clients = []FirmClientProfit{}
		statement.Rows[position].Assets = []AssetProfitLine{}
		statement.Rows[position].AssetClasses = []AssetClassProfit{}
	}

	index := columnIndex(columns)
	byPeriodClient := make([]map[string]*FirmClientProfit, len(columns))
	earnedByPeriod := make([]map[string]*assetProfit, len(columns))
	overSpanClient := map[string]*FirmClientProfit{}
	earnedOverSpan := map[string]*assetProfit{}

	balance := 0.0
	for _, transaction := range transactions {
		date := normaliseDate(transaction.TxnDate)
		// A credit raises what the firm is owed; the sweep out debits it.
		earned, settled := 0.0, 0.0
		if transaction.CreditAccount == AccFeePayableSIBK {
			earned = transaction.BaseAmount
		}
		if transaction.DebitAccount == AccFeePayableSIBK {
			settled = transaction.BaseAmount
		}
		balance += earned - settled

		if date < from {
			statement.Opening = round2(balance)
			continue
		}
		position, known := index[date2bucket(date, granularity)]
		if !known {
			continue
		}

		row := &statement.Rows[position]
		row.Earned += earned
		row.Settled += settled

		clientID := ""
		if transaction.ClientID != nil {
			clientID = strings.TrimSpace(*transaction.ClientID)
		}
		if byPeriodClient[position] == nil {
			byPeriodClient[position] = map[string]*FirmClientProfit{}
			earnedByPeriod[position] = map[string]*assetProfit{}
		}
		addFirmClientProfit(byPeriodClient[position], clientID, clientNames[clientID], earned, settled)
		addFirmClientProfit(overSpanClient, clientID, clientNames[clientID], earned, settled)
	}

	// A placement's profit is only whole when every leg of it is counted, and
	// the account statement above reads just the one leg that credits the
	// firm. So the breakdown is attributed from the whole ledger over the
	// range and then narrowed to the placements that actually earned the firm
	// something — otherwise a line would report the firm's share against a
	// gross of nothing, and state the client's share as a negative.
	inRange, err := postedTransactions(TransactionFilters{From: from, To: to})
	if err != nil {
		return nil, err
	}
	for _, transaction := range inRange {
		position, known := index[date2bucket(normaliseDate(transaction.TxnDate), granularity)]
		if !known {
			continue
		}
		if earnedByPeriod[position] == nil {
			earnedByPeriod[position] = map[string]*assetProfit{}
		}
		attributeAssetProfit(earnedByPeriod[position], transaction, accounts)
		attributeAssetProfit(earnedOverSpan, transaction, accounts)
	}

	orderIDs := make([]string, 0, len(earnedOverSpan))
	for orderID := range earnedOverSpan {
		orderIDs = append(orderIDs, orderID)
	}
	labels, err := orderLabelLookup(orderIDs)
	if err != nil {
		return nil, err
	}

	// Only what the firm itself earned belongs on the firm's own statement.
	firmEarners := func(lines []AssetProfitLine) []AssetProfitLine {
		kept := make([]AssetProfitLine, 0, len(lines))
		for _, line := range lines {
			if line.FirmShare != 0 {
				kept = append(kept, line)
			}
		}
		return kept
	}

	running := statement.Opening
	for position := range statement.Rows {
		row := &statement.Rows[position]
		row.Opening = round2(running)
		row.Earned = round2(row.Earned)
		row.Settled = round2(row.Settled)
		running = round2(running + row.Earned - row.Settled)
		row.Closing = running
		row.Clients = sortFirmClients(byPeriodClient[position])

		if earned := earnedByPeriod[position]; earned != nil {
			row.Assets = firmEarners(
				assetProfitLines(earned, labels, clientNames, portfolioNames))
			row.AssetClasses = assetClassProfit(row.Assets)
		}

		statement.TotalEarned += row.Earned
		statement.TotalSettled += row.Settled
	}

	statement.TotalEarned = round2(statement.TotalEarned)
	statement.TotalSettled = round2(statement.TotalSettled)
	statement.Closing = round2(running)
	statement.Clients = sortFirmClients(overSpanClient)

	// The firm's share is what this statement is about, so the placements are
	// ranked by it rather than by what the client took.
	assets := firmEarners(assetProfitLines(earnedOverSpan, labels, clientNames, portfolioNames))
	sort.SliceStable(assets, func(i, j int) bool {
		if assets[i].FirmShare != assets[j].FirmShare {
			return assets[i].FirmShare > assets[j].FirmShare
		}
		return assets[i].OrderID < assets[j].OrderID
	})
	statement.Assets = assets
	statement.AssetClasses = assetClassProfit(assets)

	return statement, nil
}

// date2bucket is periodBucketOf's key alone, for callers that have no use for
// the label.
func date2bucket(date, granularity string) string {
	key, _ := periodBucketOf(date, granularity)
	return key
}

func addFirmClientProfit(into map[string]*FirmClientProfit, clientID, clientName string, earned, settled float64) {
	entry, known := into[clientID]
	if !known {
		entry = &FirmClientProfit{ClientID: clientID, ClientName: clientName}
		into[clientID] = entry
	}
	entry.Earned += earned
	entry.Settled += settled
}

// sortFirmClients ranks the firm's earners, largest first. A sweep out of
// custody carries no client of its own, so it files under a blank id and is
// labelled for what it is rather than left nameless.
func sortFirmClients(byClient map[string]*FirmClientProfit) []FirmClientProfit {
	clients := make([]FirmClientProfit, 0, len(byClient))
	for _, entry := range byClient {
		entry.Earned = round2(entry.Earned)
		entry.Settled = round2(entry.Settled)
		if entry.Earned == 0 && entry.Settled == 0 {
			continue
		}
		if entry.ClientName == "" {
			entry.ClientName = "Transferred to SIBK office account"
		}
		clients = append(clients, *entry)
	}
	sort.SliceStable(clients, func(i, j int) bool {
		if clients[i].Earned != clients[j].Earned {
			return clients[i].Earned > clients[j].Earned
		}
		return clients[i].ClientName < clients[j].ClientName
	})
	return clients
}

/* ---- Comparison across periods ---- */

// ComparisonLine is one income or expense account read across every period in
// the range. Amounts align with the periods, position for position.
type ComparisonLine struct {
	Code    string    `json:"code"`
	Name    string    `json:"name"`
	Type    string    `json:"type"`
	Amounts []float64 `json:"amounts"`
	Total   float64   `json:"total"`
}

// PeriodComparison is the income statement read period by period rather than
// as one span, so a month, quarter or year can be set against the ones before
// it. Each period's column is exactly what the P&L would report had it been
// asked for that period alone.
type PeriodComparison struct {
	From     string           `json:"from"`
	To       string           `json:"to"`
	Period   string           `json:"period"`
	Currency string           `json:"currency"`
	Periods  []PeriodColumn   `json:"periods"`
	Income   []ComparisonLine `json:"income"`
	Expenses []ComparisonLine `json:"expenses"`
	// Totals, aligned with Periods the same way the lines are.
	TotalIncome  []float64 `json:"total_income"`
	TotalExpense []float64 `json:"total_expense"`
	NetProfit    []float64 `json:"net_profit"`
}

// BuildPeriodComparison nets the same journal entries the P&L does, bucketed
// by period instead of summed over the whole range.
func BuildPeriodComparison(from, to, period string) (*PeriodComparison, error) {
	granularity, err := resolveProfitPeriod(period)
	if err != nil {
		return nil, err
	}
	from, to = statementRange(from, to)

	columns, err := periodColumns(from, to, granularity)
	if err != nil {
		return nil, err
	}
	index := columnIndex(columns)

	var rows []struct {
		AccountCode string  `gorm:"column:account_code"`
		Side        string  `gorm:"column:side"`
		EntryDate   string  `gorm:"column:entry_date"`
		Total       float64 `gorm:"column:total"`
	}
	if err := DB.Model(&models.JournalEntry{}).
		Where("entry_date >= ? AND entry_date <= ?", from, to).
		Select("account_code, side, entry_date, COALESCE(SUM(amount), 0) AS total").
		Group("account_code, side, entry_date").Scan(&rows).Error; err != nil {
		return nil, err
	}

	// Net by account and period, debits positive — the same convention
	// accountBalances uses, so the presentation below can be identical.
	nets := map[string][]float64{}
	for _, row := range rows {
		position, known := index[date2bucket(row.EntryDate, granularity)]
		if !known {
			continue
		}
		series, started := nets[row.AccountCode]
		if !started {
			series = make([]float64, len(columns))
			nets[row.AccountCode] = series
		}
		if row.Side == models.SideDebit {
			series[position] += row.Total
		} else {
			series[position] -= row.Total
		}
	}

	accounts, err := ListLedgerAccounts()
	if err != nil {
		return nil, err
	}

	comparison := &PeriodComparison{
		From: from, To: to, Period: granularity, Currency: baseCurrency,
		Periods:      columns,
		Income:       []ComparisonLine{},
		Expenses:     []ComparisonLine{},
		TotalIncome:  make([]float64, len(columns)),
		TotalExpense: make([]float64, len(columns)),
		NetProfit:    make([]float64, len(columns)),
	}

	for _, account := range accounts {
		series, posted := nets[account.Code]
		if !posted {
			continue
		}
		// Income reads as credits less debits so that both sections are
		// positive, exactly as the P&L presents them.
		sign := 1.0
		var into *[]ComparisonLine
		var totals []float64
		switch account.Type {
		case models.AccountIncome:
			sign, into, totals = -1, &comparison.Income, comparison.TotalIncome
		case models.AccountExpense:
			into, totals = &comparison.Expenses, comparison.TotalExpense
		default:
			continue
		}

		line := ComparisonLine{Code: account.Code, Name: account.Name, Type: account.Type,
			Amounts: make([]float64, len(columns))}
		for position, net := range series {
			amount := round2(net * sign)
			line.Amounts[position] = amount
			line.Total += amount
			totals[position] += amount
		}
		if line.Total == 0 && !anyNonZero(line.Amounts) {
			continue
		}
		line.Total = round2(line.Total)
		*into = append(*into, line)
	}

	for position := range columns {
		comparison.TotalIncome[position] = round2(comparison.TotalIncome[position])
		comparison.TotalExpense[position] = round2(comparison.TotalExpense[position])
		comparison.NetProfit[position] = round2(
			comparison.TotalIncome[position] - comparison.TotalExpense[position])
	}
	return comparison, nil
}

func anyNonZero(values []float64) bool {
	for _, value := range values {
		if value != 0 {
			return true
		}
	}
	return false
}

/* ---- Drill-down ---- */

// DrilldownFilters narrow the ledger to the postings behind one figure. Every
// field is optional and they compound: an account and a period answer "what
// made up this trial balance row", a client and a period answer "what moved
// this client's funds", the firm's fee account and a client answer "what did
// this client earn SIBK".
type DrilldownFilters struct {
	Account string
	// A figure summed across several accounts at once — "Cash by
	// custodian"'s own total for one bank, say, which is more than one
	// custody account added together — rather than one named by Account
	// alone. The two are never both set by the same caller.
	Accounts []string
	Side     string // debit, credit, or blank for both
	// Narrows to one posting's own two legs — following one line on a
	// statement straight to where it came from, rather than every posting
	// that ever touched the same account.
	TransactionID string
	ClientID      string
	PortfolioID   string
	OrderID       string
	TxnType       string
	From          string
	To            string
}

// DrilldownEntry is one posting behind a figure, with everything needed to
// recognise it and to open the record it came from.
type DrilldownEntry struct {
	EntryNo       string `json:"entry_no"`
	TransactionID string `json:"transaction_id"`
	Date          string `json:"date"`
	Reference     string `json:"reference"`
	TxnType       string `json:"txn_type"`
	Narrative     string `json:"narrative"`
	AccountCode   string `json:"account_code"`
	AccountName   string `json:"account_name"`
	// The account on the other side of this posting — where a credit went
	// to, or where a debit came from. A journal leg on its own says how much
	// moved and which account it touched, never which way the money
	// actually went; naming the other half is what turns the row from a
	// figure into a movement, and is what a reader follows to find where it
	// originated. Blank where the transaction behind the posting has since
	// been removed and there is no other half left to name.
	ContraAccountCode string  `json:"contra_account_code,omitempty"`
	ContraAccountName string  `json:"contra_account_name,omitempty"`
	Side              string  `json:"side"`
	ClientID          string  `json:"client_id"`
	ClientName        string  `json:"client_name"`
	PortfolioID       string  `json:"portfolio_id"`
	PortfolioName     string  `json:"portfolio_name"`
	OrderID           string  `json:"order_id"`
	OrderNumber       string  `json:"order_number"`
	Counterparty      string  `json:"counterparty"`
	Amount            float64 `json:"amount"`
	// Debits positive and credits negative, the convention every statement
	// above nets on, so the entries add up to the figure drilled into.
	Signed float64 `json:"signed"`
}

// Drilldown is what made up one figure.
type Drilldown struct {
	Account     string           `json:"account"`
	AccountName string           `json:"account_name"`
	Side        string           `json:"side"`
	From        string           `json:"from"`
	To          string           `json:"to"`
	Currency    string           `json:"currency"`
	Entries     []DrilldownEntry `json:"entries"`
	TotalDebit  float64          `json:"total_debit"`
	TotalCredit float64          `json:"total_credit"`
	// Debits less credits — the trial balance's own convention, which is
	// what an account's row there states. It is nought whenever both legs of
	// every transaction are listed, which is most of the time: see Movement
	// for the figure the list actually comes to.
	Net float64 `json:"net"`
	// What the postings listed add up to, and what to call it. Which of the
	// totals above that is depends on how the list was narrowed, and taking
	// the wrong one is how a drill-down comes to quote a number the figure
	// it was opened from never claimed. See movementOf.
	Movement      float64 `json:"movement"`
	MovementLabel string  `json:"movement_label"`
	Count         int     `json:"count"`
	// True where there were more postings behind the figure than one
	// answer carries, so the list — and every total struck from it — is
	// of what is listed, not of the figure that was clicked. Said outright
	// because the alternative is a drill-down that silently disagrees with
	// the number it was opened from and gives a reader no way to tell.
	// Narrow the range or the account to bring it back under the cap.
	Truncated bool `json:"truncated"`
	Limit     int  `json:"limit"`
}

// movementOf is the figure a drill-down's own postings come to:
//
//	one side only — that side's total, every listed leg being posted to it
//	one account   — the account's own movement, signed the way the account
//	                reads: a payable grows on the credit side, an asset on
//	                the debit, so a liability statement is never quoted the
//	                negative of what it is owed
//	neither       — both legs of every transaction are listed, so the two
//	                totals are the same figure and either states what was
//	                posted; netting them is nought and says nothing
func movementOf(drilldown *Drilldown, account models.LedgerAccount) (float64, string) {
	switch drilldown.Side {
	case models.SideDebit:
		return drilldown.TotalDebit, "Total debited"
	case models.SideCredit:
		return drilldown.TotalCredit, "Total credited"
	}
	if strings.TrimSpace(drilldown.Account) == "" {
		return drilldown.TotalDebit, "Total posted"
	}

	label := "Movement on " + drilldown.Account
	if creditNormal(account) {
		return round2(drilldown.TotalCredit - drilldown.TotalDebit), label
	}
	return drilldown.Net, label
}

// creditNormal reports whether an account's balance grows on the credit
// side. The chart states it outright; an account added without that stated
// falls back on what its type implies, which is the same answer everywhere
// the chart does state it.
func creditNormal(account models.LedgerAccount) bool {
	switch strings.ToUpper(strings.TrimSpace(account.NormalBalance)) {
	case models.NormalBalanceCredit:
		return true
	case models.NormalBalanceDebit:
		return false
	}
	switch account.Type {
	case models.AccountLiability, models.AccountEquity, models.AccountIncome:
		return true
	default:
		return false
	}
}

// maxDrilldownEntries caps one answer, so drilling into a control account
// that every posting touches cannot be used to ask for the whole ledger.
const maxDrilldownEntries = 1000

// BuildDrilldown lists the postings behind a figure.
//
// It reads journal entries rather than transactions, because the journal is
// what the trial balance, the P&L and the balance sheet are netted from — a
// drill-down built off anything else would eventually quote a total the
// statement above it does not. The transaction each entry was written by is
// joined back on for the context the journal itself does not carry: who the
// client was, which placement it was raised against, what kind of movement it
// was.
func BuildDrilldown(filters DrilldownFilters) (*Drilldown, error) {
	query := DB.Model(&models.JournalEntry{})
	if code := strings.TrimSpace(filters.Account); code != "" {
		query = query.Where("account_code = ?", code)
	} else if len(filters.Accounts) > 0 {
		query = query.Where("account_code IN ?", filters.Accounts)
	}
	if transactionID := strings.TrimSpace(filters.TransactionID); transactionID != "" {
		query = query.Where("transaction_id = ?", transactionID)
	}
	side := strings.ToUpper(strings.TrimSpace(filters.Side))
	switch side {
	case "":
	case models.SideDebit, models.SideCredit:
		query = query.Where("side = ?", side)
	default:
		return nil, BadRequest("side must be " + models.SideDebit + " or " + models.SideCredit)
	}
	if value := strings.TrimSpace(filters.From); value != "" {
		query = query.Where("entry_date >= ?", normaliseDate(value))
	}
	if value := strings.TrimSpace(filters.To); value != "" {
		query = query.Where("entry_date <= ?", normaliseDate(value))
	}

	wantClient := strings.TrimSpace(filters.ClientID)
	wantPortfolio := strings.TrimSpace(filters.PortfolioID)
	wantOrder := strings.TrimSpace(filters.OrderID)
	wantType := strings.ToUpper(strings.TrimSpace(filters.TxnType))

	// Who a posting was for lives on the transaction, not on the journal
	// entry, so narrowing by client, portfolio, placement or kind has to
	// reach the query itself rather than the rows it comes back with. The
	// cap below is applied by the database: filtering after it would take
	// the newest thousand postings on the account and *then* look for the
	// placement inside them, so drilling into anything older would come
	// back short — or empty — with nothing on the answer to say so. The
	// figure a reader clicked would simply fail to account for itself.
	if wantClient != "" || wantPortfolio != "" || wantOrder != "" || wantType != "" {
		owners := DB.Model(&models.Transaction{}).Select("id")
		if wantClient != "" {
			owners = owners.Where("client_id = ?", wantClient)
		}
		if wantPortfolio != "" {
			owners = owners.Where("portfolio_id = ?", wantPortfolio)
		}
		if wantOrder != "" {
			owners = owners.Where("order_id = ?", wantOrder)
		}
		if wantType != "" {
			owners = owners.Where("txn_type = ?", wantType)
		}
		query = query.Where("transaction_id IN (?)", owners)
	}

	// One row past the cap, so a list that had to stop can say it stopped
	// rather than quietly present a part of the answer as the whole of it.
	var entries []models.JournalEntry
	if err := query.Order("entry_date DESC, entry_no DESC").
		Limit(maxDrilldownEntries + 1).Find(&entries).Error; err != nil {
		return nil, err
	}
	truncated := len(entries) > maxDrilldownEntries
	if truncated {
		entries = entries[:maxDrilldownEntries]
	}

	accounts, err := accountLookup()
	if err != nil {
		return nil, err
	}
	transactions, err := transactionLookup(entries)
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

	orderIDs := []string{}
	seenOrderID := map[string]bool{}
	addOrderID := func(id *string) {
		if id == nil {
			return
		}
		trimmed := strings.TrimSpace(*id)
		if trimmed == "" || seenOrderID[trimmed] {
			return
		}
		seenOrderID[trimmed] = true
		orderIDs = append(orderIDs, trimmed)
	}
	for _, transaction := range transactions {
		addOrderID(transaction.OrderID)
	}
	// A multi-line journal — a client-cutover batch raising several holdings
	// under one transaction, say — carries no single order of its own at the
	// transaction's own level; each line's own OrderID, where posting set
	// one, is what actually names which placement that line belongs to. See
	// writeJournalLines, which already writes it onto every entry.
	for _, entry := range entries {
		addOrderID(entry.OrderID)
	}
	labels, err := orderLabelLookup(orderIDs)
	if err != nil {
		return nil, err
	}

	drilldown := &Drilldown{
		Account:     strings.TrimSpace(filters.Account),
		AccountName: accounts[strings.TrimSpace(filters.Account)].Name,
		Side:        side,
		From:        normaliseDate(strings.TrimSpace(filters.From)),
		To:          normaliseDate(strings.TrimSpace(filters.To)),
		Currency:    baseCurrency,
		Entries:     []DrilldownEntry{},
	}

	// Narrowed to one transaction's own two legs (see CashStatementLine's
	// follow-through), both of them are necessarily struck in that one
	// transaction's own currency — unlike an account or a period, which can
	// span postings in more than one, and whose totals have to stay in base
	// currency to mean anything summed together. Reading those two legs in
	// the account alone would show the base-currency figure a reader just
	// saw restated in whatever currency that account's own statement reads
	// in, under a different number for the same money.
	nativeTxnID := strings.TrimSpace(filters.TransactionID)
	if nativeTxnID != "" {
		if transaction, found := transactions[nativeTxnID]; found {
			drilldown.Currency = transaction.Currency
		}
	}

	// The same four narrowings the query above already applied, re-checked
	// here on what came back: an entry whose transaction has since gone
	// cannot answer any of them, and the query cannot see that from the
	// journal side alone.
	for _, entry := range entries {
		transaction, found := transactions[entry.TransactionID]
		// An entry whose transaction is gone still stands in the ledger, and
		// every statement still nets it — so it is listed rather than
		// dropped, or the drill-down would quote a total the figure above it
		// does not. It can only fall out of a filter it has no way of
		// answering: there is nothing left to say which client it was for.
		if !found && (wantClient != "" || wantPortfolio != "" || wantOrder != "" || wantType != "") {
			continue
		}

		clientID, portfolioID, orderID := "", "", ""
		if transaction.ClientID != nil {
			clientID = strings.TrimSpace(*transaction.ClientID)
		}
		if transaction.PortfolioID != nil {
			portfolioID = strings.TrimSpace(*transaction.PortfolioID)
		}
		// The line's own placement, where posting named one, stands over the
		// transaction's — a multi-line journal has no one order of its own at
		// the header, only each line's. Falls back to the header's, which is
		// the only placement a transaction captured before per-line
		// dimensions existed has ever carried.
		if entry.OrderID != nil && strings.TrimSpace(*entry.OrderID) != "" {
			orderID = strings.TrimSpace(*entry.OrderID)
		} else if transaction.OrderID != nil {
			orderID = strings.TrimSpace(*transaction.OrderID)
		}

		if wantClient != "" && clientID != wantClient {
			continue
		}
		if wantPortfolio != "" && portfolioID != wantPortfolio {
			continue
		}
		if wantOrder != "" && orderID != wantOrder {
			continue
		}
		if wantType != "" && transaction.TxnType != wantType {
			continue
		}

		if len(drilldown.Entries) >= maxDrilldownEntries {
			break
		}

		amount := entry.Amount
		if nativeTxnID != "" {
			amount = transaction.Amount
		}
		signed := amount
		if entry.Side == models.SideCredit {
			signed = -amount
		}
		label := labels[orderID]
		// A line's own InvestmentRef — the holding_id a client-cutover batch
		// raised it against — is what names the placement where no real
		// order was ever resolved: a cutover line's own OrderID is never set
		// (see SubmitOnboardingBatch), only its InvestmentRef, because the
		// holding it names may not have been raised as a live order at all.
		// Carried through as the order number a reader sees, so several
		// lines against the same control account still read as several
		// different placements rather than one unexplained repeat.
		if label.OrderNumber == "" {
			if ref := strings.TrimSpace(entry.InvestmentRef); ref != "" {
				label.OrderNumber = ref
			}
		}

		// The other half of the pair this leg belongs to. Every posting is
		// written as one debit against one credit (see writeJournalPair), so
		// whichever of the transaction's two accounts is not this leg's own
		// is where the money came from or went to.
		contra := transaction.CreditAccount
		if entry.Side == models.SideCredit {
			contra = transaction.DebitAccount
		}

		drilldown.Entries = append(drilldown.Entries, DrilldownEntry{
			EntryNo:           entry.EntryNo,
			TransactionID:     entry.TransactionID,
			Date:              normaliseDate(entry.EntryDate),
			Reference:         transaction.Reference,
			TxnType:           transaction.TxnType,
			Narrative:         entry.Narrative,
			AccountCode:       entry.AccountCode,
			AccountName:       accounts[entry.AccountCode].Name,
			ContraAccountCode: contra,
			ContraAccountName: accounts[contra].Name,
			Side:              entry.Side,
			ClientID:          clientID,
			ClientName:        clientNames[clientID],
			PortfolioID:       portfolioID,
			PortfolioName:     portfolioNames[portfolioID],
			OrderID:           orderID,
			OrderNumber:       label.OrderNumber,
			Counterparty:      label.Counterparty,
			Amount:            round2(amount),
			Signed:            round2(signed),
		})

		if entry.Side == models.SideDebit {
			drilldown.TotalDebit += amount
		} else {
			drilldown.TotalCredit += amount
		}
	}

	drilldown.TotalDebit = round2(drilldown.TotalDebit)
	drilldown.TotalCredit = round2(drilldown.TotalCredit)
	drilldown.Net = round2(drilldown.TotalDebit - drilldown.TotalCredit)
	drilldown.Movement, drilldown.MovementLabel =
		movementOf(drilldown, accounts[strings.TrimSpace(filters.Account)])
	drilldown.Count = len(drilldown.Entries)
	// Either the database had more than the cap, or the loop above stopped
	// on reaching it. Both mean the same thing to a reader: this is part of
	// the answer.
	drilldown.Truncated = truncated || drilldown.Count >= maxDrilldownEntries
	drilldown.Limit = maxDrilldownEntries
	return drilldown, nil
}

// transactionLookup fetches the transactions a run of journal entries was
// written by, keyed by id.
func transactionLookup(entries []models.JournalEntry) (map[string]models.Transaction, error) {
	if len(entries) == 0 {
		return map[string]models.Transaction{}, nil
	}

	ids := make([]string, 0, len(entries))
	seen := map[string]bool{}
	for _, entry := range entries {
		if seen[entry.TransactionID] {
			continue
		}
		seen[entry.TransactionID] = true
		ids = append(ids, entry.TransactionID)
	}

	var transactions []models.Transaction
	if err := DB.Where("id IN ?", ids).Find(&transactions).Error; err != nil {
		return nil, err
	}
	byID := make(map[string]models.Transaction, len(transactions))
	for _, transaction := range transactions {
		byID[transaction.ID] = transaction
	}
	return byID, nil
}
