package services

// The investment universe's Cash segment, read off the same custody cash
// accounts the general ledger posts to — one statement per account, in the
// shape a custodian's own statement reads: an opening balance, every
// posting since, a running balance after each, and the period's totals.
//
// This is deliberately built from the ledger (JournalEntry against the
// 1100-group custody accounts) rather than from the simpler figure the
// dashboard's own Cash KPI uses (AUM less what is invested — see
// computeBookAUM). That figure is a running total with no transaction
// history behind it; it cannot be unpacked into a line-by-line statement.
// The ledger can, because every posting that moved it — profit received,
// custody fees, a placement going out, a transfer to the firm's own
// account — was captured there as a journal entry in the first place. A
// difference between the two is not a bug in either: it is exactly what
// Custody & Reconciliation exists to catch, and seeing both is more useful
// than hiding one.
//
// "Cash by custodian" within this segment (custodianCashBalances, aum.go)
// is this same ledger, grouped by bank — not a third figure of its own —
// so it always agrees with the statements below it.

import (
	"strings"

	"fundmanagementbackend/internal/models"

	"gorm.io/gorm"
)

// cashLegsQuery is the shared starting point for every leg query this
// segment runs — one custody cash account's own statement, or every one of
// them for the control account — narrowed to one portfolio or one client
// where asked. A JournalEntry carries neither on its own, so narrowing by
// either joins back to the transaction it belongs to; with neither asked
// for, no join is added at all, leaving the plain, cheaper query every
// caller already ran before this existed.
func cashLegsQuery(portfolioID, clientID string) *gorm.DB {
	query := DB.Model(&models.JournalEntry{})
	portfolioID, clientID = strings.TrimSpace(portfolioID), strings.TrimSpace(clientID)
	if portfolioID == "" && clientID == "" {
		return query
	}
	query = query.Joins("JOIN transactions ON transactions.id = journal_entries.transaction_id").
		Select("journal_entries.*")
	if portfolioID != "" {
		query = query.Where("transactions.portfolio_id = ?", portfolioID)
	}
	if clientID != "" {
		query = query.Where("transactions.client_id = ?", clientID)
	}
	return query
}

// CashStatementLine is one posting against a custody cash account, read the
// way our own books keep it rather than the way a bank presents an account
// to its holder: a deposit or placement going out, and every fee, is a
// credit — the custody cash asset falling, the same side those classes
// always post to; a liquidation coming back and profit received are a
// debit — the asset rising. Nothing here is a special case keyed by
// category: it is simply leg.Side, unflipped.
type CashStatementLine struct {
	Date    string `json:"date"`
	EntryNo string `json:"entry_no"`
	// The transaction this leg is one side of — what a reader follows the
	// line through to, via GET /api/accounting/drilldown?transaction_id=,
	// to see both legs together with whichever order, portfolio and client
	// caused them.
	TransactionID string  `json:"transaction_id"`
	Category      string  `json:"category"`
	Details       string  `json:"details"`
	Debit         float64 `json:"debit"`  // money in — a liquidation, profit received
	Credit        float64 `json:"credit"` // money out — a deposit, a placement, a fee
	Balance       float64 `json:"balance"`
}

// CashAccountStatement is one custody cash account's statement over a
// period: the account it is, its currency, its opening balance, every
// posting against it in the period, and where it closes.
type CashAccountStatement struct {
	AccountCode string `json:"account_code"`
	AccountName string `json:"account_name"`
	Currency    string `json:"currency"`
	From        string `json:"from,omitempty"`
	To          string `json:"to,omitempty"`
	// Narrowed to one portfolio or one client where asked — echoed back so
	// a reader of the JSON sees what the figures were filtered to, not
	// just that they might have been.
	PortfolioID    string              `json:"portfolio_id,omitempty"`
	ClientID       string              `json:"client_id,omitempty"`
	OpeningBalance float64             `json:"opening_balance"`
	Lines          []CashStatementLine `json:"lines"`
	TotalDebit     float64             `json:"total_debit"`
	TotalCredit    float64             `json:"total_credit"`
	ClosingBalance float64             `json:"closing_balance"`
}

// cashStatementCategory is the short tag a posting carries on the
// statement, the way a bank's own carries "FEES" or "FUND TRF" beside the
// fuller narrative — read off the kind of transaction that raised it.
func cashStatementCategory(txnType string) string {
	labels := map[string]string{
		models.TxnTypeReceipt:        "Client Funds",
		models.TxnTypeInvestment:     "Investment",
		models.TxnTypeProfit:         "Profit Accrued",
		models.TxnTypeProfitReceived: "Profit Received",
		models.TxnTypeFee:            "Fees",
		models.TxnTypeWithdrawal:     "Withdrawal",
		models.TxnTypeTransfer:       "Fund Transfer",
		models.TxnTypeJournal:        "Journal",
	}
	if label, found := labels[txnType]; found {
		return label
	}
	return "Journal"
}

// transactionCategoryLookup is cashStatementCategory's label for a set of
// transactions, keyed by transaction ID — one query rather than one per
// posting, the same shape reversedTransactionIDs and accountLookup use.
func transactionCategoryLookup(transactionIDs []string) (map[string]string, error) {
	if len(transactionIDs) == 0 {
		return map[string]string{}, nil
	}
	var rows []struct {
		ID           string `gorm:"column:id"`
		TxnType      string `gorm:"column:txn_type"`
		DebitAccount string `gorm:"column:debit_account"`
	}
	if err := DB.Model(&models.Transaction{}).
		Select("id, txn_type, debit_account").
		Where("id IN ?", transactionIDs).
		Scan(&rows).Error; err != nil {
		return nil, err
	}
	categories := make(map[string]string, len(rows))
	for _, row := range rows {
		// A custody fee the custodian takes out of the account is posted as
		// a journal on purpose — TxnTypeFee means the management fee
		// charged to a client, and carries reporting weight a custody fee
		// must not (see settleCustodyFeeFromCash). It still reads as a fee
		// here, which is what it is: the payable it clears is what names
		// it, not the transaction type.
		if row.TxnType == models.TxnTypeJournal && row.DebitAccount == AccCustodyFeePayable {
			categories[row.ID] = "Fees"
			continue
		}
		categories[row.ID] = cashStatementCategory(row.TxnType)
	}
	return categories, nil
}

// transactionNativeAmountLookup is each transaction's own Amount — struck
// in whichever currency it was actually captured in, Currency alongside it
// — keyed by transaction ID. JournalEntry.Amount, by contrast, is always
// transaction.BaseAmount (see writeJournalPair): the general ledger nets
// everything in one currency, which is right for the ledger itself but
// wrong for a custody cash account's own statement, which is read in
// whatever currency that account actually holds. Every posting against a
// given cash account is in that account's own currency by construction —
// cashAccountFor is what chose the account by the transaction's currency
// in the first place — so this is always the figure to show there.
func transactionNativeAmountLookup(transactionIDs []string) (map[string]float64, error) {
	if len(transactionIDs) == 0 {
		return map[string]float64{}, nil
	}
	var rows []struct {
		ID     string  `gorm:"column:id"`
		Amount float64 `gorm:"column:amount"`
	}
	if err := DB.Model(&models.Transaction{}).
		Select("id, amount").
		Where("id IN ?", transactionIDs).
		Scan(&rows).Error; err != nil {
		return nil, err
	}
	amounts := make(map[string]float64, len(rows))
	for _, row := range rows {
		amounts[row.ID] = row.Amount
	}
	return amounts, nil
}

// cashAccountCurrency is the currency a custody cash account itself holds
// — not the book's own base currency every journal leg is netted in, but
// what the account is actually named and funded in, which is what
// transactionNativeAmountLookup's figures are struck in for every posting
// against it.
func cashAccountCurrency(accountCode string) string {
	switch accountCode {
	case AccCashBOAKES, AccCashAbsaKES:
		return "KES"
	case AccCashBOAUSD, AccCashAbsaUSD:
		return "USD"
	default:
		return baseCurrency
	}
}

// openingBalanceNarrationPrefix marks a receipt as the opening cash balance
// a portfolio's own placement raised the account with — see
// recordPortfolioOpeningCashReceipt — rather than an ordinary client
// receipt raised later (a top-up, say, captured the same way but never
// meant to read as the account's own opening position).
const openingBalanceNarrationPrefix = "Opening cash balance for "

// transactionOpeningBalanceLookup is which of a set of transactions are a
// portfolio's own opening cash receipt, keyed by transaction ID — read off
// the one TxnTypeReceipt + narration shape recordPortfolioOpeningCashReceipt
// ever posts, so a later, ordinary client receipt is never mistaken for one.
func transactionOpeningBalanceLookup(transactionIDs []string) (map[string]bool, error) {
	if len(transactionIDs) == 0 {
		return map[string]bool{}, nil
	}
	var rows []struct {
		ID        string `gorm:"column:id"`
		TxnType   string `gorm:"column:txn_type"`
		Narration string `gorm:"column:narration"`
	}
	if err := DB.Model(&models.Transaction{}).
		Select("id, txn_type, narration").
		Where("id IN ?", transactionIDs).
		Scan(&rows).Error; err != nil {
		return nil, err
	}
	opening := make(map[string]bool, len(rows))
	for _, row := range rows {
		// Two shapes read as an account's own opening position, whatever its
		// date: a portfolio's own lump-sum opening receipt (the narration
		// shape above), and a line of a general OpeningBalanceBatch (see
		// opening_balance.go) — every leg that type ever posts belongs to
		// the account's starting position by construction, not to a window
		// a statement happens to be filtered to.
		opening[row.ID] = row.TxnType == models.TxnTypeOpeningBalance ||
			(row.TxnType == models.TxnTypeReceipt &&
				strings.HasPrefix(row.Narration, openingBalanceNarrationPrefix))
	}
	return opening, nil
}

// buildCashStatementLines is the arithmetic half of a statement, kept free
// of the database so it can be checked on its own: every leg already in
// date order, folded into an opening balance, the lines in the window, and
// the period's totals.
//
// from and to narrow which postings are shown — blank on either leaves that
// end open. The opening balance always nets every posting before the
// window starts regardless, so a statement for May opens on the account's
// true position that day rather than on zero.
//
// forceOpening names the legs — by transaction ID — that fold into the
// opening balance regardless of from: a portfolio's own opening cash
// receipt (see transactionOpeningBalanceLookup) is always the account's
// starting position, not a dated line within whatever window happens to be
// open, including the account's own full, unfiltered history.
func buildCashStatementLines(legs []models.JournalEntry, categories map[string]string,
	forceOpening map[string]bool, from, to string) (opening float64, lines []CashStatementLine, totalDebit, totalCredit, closing float64) {

	lines = []CashStatementLine{}

	// The opening position is settled in full before a single line is
	// drawn. It has to be: a leg that belongs to the opening balance
	// whatever its date — a portfolio's own opening receipt — can fall
	// anywhere in date order, and a balance that only picked it up on
	// reaching it would be understated on every line above and the
	// opening itself would quietly absorb the movements already listed.
	for _, leg := range legs {
		if !belongsToOpeningBalance(leg, forceOpening, from) {
			continue
		}
		in, out := cashLegSides(leg)
		opening = round2(opening + in - out)
	}

	// Then the movements in the window, running on from that opening.
	running := opening
	for _, leg := range legs {
		if belongsToOpeningBalance(leg, forceOpening, from) {
			continue
		}
		date := normaliseDate(leg.EntryDate)
		if to != "" && date > to {
			continue
		}

		in, out := cashLegSides(leg)
		running = round2(running + in - out)
		lines = append(lines, CashStatementLine{
			Date:          date,
			EntryNo:       leg.EntryNo,
			TransactionID: leg.TransactionID,
			Category:      categories[leg.TransactionID],
			Details:       leg.Narrative,
			Debit:         round2(in),
			Credit:        round2(out),
			Balance:       running,
		})
		totalDebit = round2(totalDebit + in)
		totalCredit = round2(totalCredit + out)
	}
	closing = running
	return
}

// cashLegSides splits one leg into money in and money out, read exactly as
// the leg's own side — a debit (a liquidation, profit received) rises the
// custody asset, a credit (a deposit, a placement, a fee) falls it. See
// CashStatementLine's own comment: nothing here is flipped for a reader.
func cashLegSides(leg models.JournalEntry) (in, out float64) {
	if leg.Side == models.SideDebit {
		return leg.Amount, 0
	}
	return 0, leg.Amount
}

// belongsToOpeningBalance reports whether a leg makes up the position a
// statement opens on rather than a movement within it: anything before the
// window starts, and a portfolio's own opening cash receipt whatever its
// date (see transactionOpeningBalanceLookup).
func belongsToOpeningBalance(leg models.JournalEntry, forceOpening map[string]bool, from string) bool {
	if forceOpening[leg.TransactionID] {
		return true
	}
	return from != "" && normaliseDate(leg.EntryDate) < from
}

// BuildCashAccountStatement is one custody cash account's statement: an
// opening balance, every posting in the period in date order with a
// running balance after each, and the period's totals — debit and credit
// read exactly as our own books post them, not flipped for a reader.
//
// In the account's own currency, not the book's base currency every
// journal leg is netted in: each leg's amount is substituted for its own
// transaction's native Amount (see transactionNativeAmountLookup) before
// the arithmetic runs, so a KES-named custody account's statement actually
// reads in KES — what it holds — rather than in the USD every ledger leg
// is otherwise recorded in. A leg whose transaction has since been removed
// keeps its own JournalEntry.Amount (base currency) rather than vanishing
// from the statement — see buildCashStatementLines' own reasoning for why
// a gone transaction still stands.
func BuildCashAccountStatement(accountCode, from, to, portfolioID, clientID string) (*CashAccountStatement, error) {
	accounts, err := accountLookup()
	if err != nil {
		return nil, err
	}
	account, known := accounts[accountCode]
	if !known {
		return nil, NotFound("Account not found")
	}

	var legs []models.JournalEntry
	if err := cashLegsQuery(portfolioID, clientID).
		Where("journal_entries.account_code = ?", accountCode).
		Order("journal_entries.entry_date ASC, journal_entries.created_at ASC").Find(&legs).Error; err != nil {
		return nil, err
	}

	txnIDs := make([]string, 0, len(legs))
	for _, leg := range legs {
		txnIDs = append(txnIDs, leg.TransactionID)
	}
	categories, err := transactionCategoryLookup(txnIDs)
	if err != nil {
		return nil, err
	}
	nativeAmounts, err := transactionNativeAmountLookup(txnIDs)
	if err != nil {
		return nil, err
	}
	openingReceipts, err := transactionOpeningBalanceLookup(txnIDs)
	if err != nil {
		return nil, err
	}
	for i, leg := range legs {
		// A leg's own native amount comes first. The transaction's Amount is
		// only right when the transaction has a single cash leg; a journal
		// that posts many lines in one transaction (a client cutover, say)
		// carries the whole journal's total there, which would otherwise
		// replace this leg's own figure and inflate the account.
		if leg.NativeAmount > 0 {
			legs[i].Amount = leg.NativeAmount
			continue
		}
		if amount, found := nativeAmounts[leg.TransactionID]; found {
			legs[i].Amount = amount
		}
	}

	fromDate := strings.TrimSpace(from)
	toDate := strings.TrimSpace(to)
	opening, lines, totalDebit, totalCredit, closing :=
		buildCashStatementLines(legs, categories, openingReceipts, fromDate, toDate)

	return &CashAccountStatement{
		AccountCode:    accountCode,
		AccountName:    account.Name,
		Currency:       cashAccountCurrency(accountCode),
		From:           fromDate,
		To:             toDate,
		PortfolioID:    strings.TrimSpace(portfolioID),
		ClientID:       strings.TrimSpace(clientID),
		OpeningBalance: opening,
		Lines:          lines,
		TotalDebit:     totalDebit,
		TotalCredit:    totalCredit,
		ClosingBalance: closing,
	}, nil
}

// CashUniverseStatements is every custody cash account's statement over the
// given period — the Cash section of the investment universe. Every
// account the banking feed covers is included even where it carries no
// postings in the period, the same way a custodian still issues a
// statement for an account that saw no activity: its opening and closing
// balances are the answer, not an absent row.
//
// The one exception is SIBK's own office account (1190): it receives the
// firm's profit-share once swept out of custody, so it is the firm's own
// money, not a client's, and has no place on a page read as client cash by
// custodian. See custodianCashBalances/computeBookAUM in aum.go, which the
// universe's own cash total is struck from and which never counts it
// either, for the same reason.
func CashUniverseStatements(from, to, portfolioID, clientID string) ([]CashAccountStatement, error) {
	statements := make([]CashAccountStatement, 0, len(cashAccounts))
	for _, code := range cashAccounts {
		if code == AccCashHouse {
			continue
		}
		statement, err := BuildCashAccountStatement(code, from, to, portfolioID, clientID)
		if err != nil {
			return nil, err
		}
		statements = append(statements, *statement)
	}
	return statements, nil
}
