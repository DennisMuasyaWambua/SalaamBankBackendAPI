package services

// The cash control account.
//
// Every custody cash account the Cash segment covers, consolidated into one
// statement: a stated opening position, then each movement since in date
// order with a running balance, and each of those movements labelled by the
// asset class that caused it. A control account's whole purpose is to tie —
// its balance is the subsidiary accounts' own balances added up — so
// AccountCodes names exactly which accounts it controls rather than leaving
// a reader to assume.
//
// Two things separate it from the per-account statements beside it
// (BuildCashAccountStatement), and both are deliberate:
//
// It runs in the book's base currency, not an account's own. A statement for
// one account can be read in whatever that account holds, because every
// posting against it is in that one currency. A control account spans a KES
// account and a USD one, and a running balance down a column that changed
// units halfway would be arithmetic on unlike things. So each line is taken
// at the rate it was actually posted at — JournalEntry.Amount, which is
// always the transaction's own base amount — and never revalued at today's
// rate, which would silently restate every historical line each morning and
// leave the running balance meaning nothing in particular.
//
// And it carries the asset class, which a cash account itself has no idea
// about: that is read through the order each posting was raised against.
// A movement raised against no order at all — the opening receipt a
// portfolio's placement raises, a custody fee, a transfer — has no asset
// class to name, and reads under what it actually is instead.

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"
)

// CashControlLine is one movement on the control account: which custody
// account it hit, what asset class caused it, and the consolidated running
// balance once it had.
type CashControlLine struct {
	Date    string `json:"date"`
	EntryNo string `json:"entry_no"`
	// What a reader follows the line through to — see CashStatementLine's
	// own transaction_id, which the Cash segment already drills on.
	TransactionID string `json:"transaction_id"`
	AccountCode   string `json:"account_code"`
	AccountName   string `json:"account_name"`
	// The class of asset the movement was raised against, or — where it was
	// raised against no order — what the movement itself is.
	AssetClass string `json:"asset_class"`
	// What the movement is, in the words a custodian's own cash movement
	// statement uses: Buy Fixed Deposit, Sell Sukuk, Contribution,
	// Withdrawal, Custody Fee. See cashMovementVerb — the ledger's own
	// transaction type is too coarse to tell a placement from the
	// liquidation that reverses it, since both are an INVESTMENT.
	Movement string  `json:"movement"`
	Category string  `json:"category"`
	Details  string  `json:"details"`
	Debit    float64 `json:"debit"`  // money in — a liquidation, profit received
	Credit   float64 `json:"credit"` // money out — a placement, a fee
	Balance  float64 `json:"balance"`
}

// CashControlAssetClassTotal is one asset class's whole effect on cash over
// the period — what it drew down, what it returned, and the two netted.
type CashControlAssetClassTotal struct {
	AssetClass string  `json:"asset_class"`
	In         float64 `json:"in"`
	Out        float64 `json:"out"`
	Net        float64 `json:"net"`
	Postings   int     `json:"postings"`
}

// CashControlAccount is the control account over one period.
type CashControlAccount struct {
	// The date the opening balance is struck at — the close of business
	// that day. Blank runs from the accounts' own inception.
	AsAt string `json:"as_at"`
	// The first day the period actually covers: the day after AsAt.
	From string `json:"from,omitempty"`
	To   string `json:"to,omitempty"`
	// Always the book's base currency. See this file's own note on why a
	// consolidated running balance cannot be read in anything else.
	Currency string `json:"currency"`
	// Exactly which accounts this controls, so the tie is checkable rather
	// than assumed.
	AccountCodes   []string                     `json:"account_codes"`
	OpeningBalance float64                      `json:"opening_balance"`
	Lines          []CashControlLine            `json:"lines"`
	ByAssetClass   []CashControlAssetClassTotal `json:"by_asset_class"`
	TotalDebit     float64                      `json:"total_debit"`
	TotalCredit    float64                      `json:"total_credit"`
	ClosingBalance float64                      `json:"closing_balance"`
}

// cashMovementSource is everything a movement needs to be described the way
// a custodian's own statement describes it: what kind of posting it was,
// and — where an order raised it — the instrument's own terms.
type cashMovementSource struct {
	ID           string  `gorm:"column:id"`
	TxnType      string  `gorm:"column:txn_type"`
	DebitAccount string  `gorm:"column:debit_account"`
	AssetClass   string  `gorm:"column:asset_class"`
	Counterparty string  `gorm:"column:counterparty"`
	PriceRate    float64 `gorm:"column:price_rate"`
	MaturityDate string  `gorm:"column:maturity_date"`
}

// cashMovementLookup reads what each of a set of transactions actually was,
// keyed by transaction ID — the posting's own type and account, and the
// order's terms where one raised it. A cash account knows only that money
// moved; everything that names the movement lives on the other side of it.
//
// Left-joined, since plenty of movements are raised against no order at
// all: a client's own placement arriving, a custody fee, a transfer.
func cashMovementLookup(transactionIDs []string) (map[string]cashMovementSource, error) {
	if len(transactionIDs) == 0 {
		return map[string]cashMovementSource{}, nil
	}
	var rows []cashMovementSource
	if err := DB.Model(&models.Transaction{}).
		Select(`transactions.id,
			transactions.txn_type,
			transactions.debit_account,
			COALESCE(orders.asset_class, '') AS asset_class,
			COALESCE(orders.counterparty, '') AS counterparty,
			COALESCE(orders.price_rate, 0) AS price_rate,
			COALESCE(orders.maturity_date::text, '') AS maturity_date`).
		Joins("LEFT JOIN orders ON orders.id = transactions.order_id").
		Where("transactions.id IN ?", transactionIDs).
		Scan(&rows).Error; err != nil {
		return nil, err
	}
	sources := make(map[string]cashMovementSource, len(rows))
	for _, row := range rows {
		sources[row.ID] = row
	}
	return sources, nil
}

// cashMovementVerb names a movement the way a custodian's own cash movement
// statement names it — Buy Fixed Deposit, Sell Sukuk, Contribution,
// Withdrawal, Custody Fee — rather than by the ledger's own transaction
// type, which is too coarse to be read on a statement. An INVESTMENT is
// both a placement going out and the principal coming back on liquidation;
// only which side of cash it landed on tells the two apart.
//
// moneyIn is whether the custody account was debited — money arriving.
func cashMovementVerb(source cashMovementSource, moneyIn bool) string {
	class := strings.TrimSpace(source.AssetClass)
	switch source.TxnType {
	case models.TxnTypeInvestment:
		if class == "" {
			class = "Investment"
		}
		if moneyIn {
			return "Sell " + class
		}
		return "Buy " + class
	case models.TxnTypeProfitReceived, models.TxnTypeProfit:
		return "Profit"
	case models.TxnTypeReceipt:
		return "Contribution"
	case models.TxnTypeWithdrawal:
		return "Withdrawal"
	case models.TxnTypeTransfer:
		return "Transfer"
	case models.TxnTypeFee:
		return "Fee"
	case models.TxnTypeJournal:
		if source.DebitAccount == AccCustodyFeePayable {
			return "Custody Fee"
		}
	}
	return cashStatementCategory(source.TxnType)
}

// cashMovementDescription is the fuller sentence a custodian's statement
// carries beside the verb — the instrument, who it sits with, at what rate
// and to what maturity. Falls back to the posting's own narrative where
// there is no order to describe, which is already a sentence.
func cashMovementDescription(source cashMovementSource, narrative string, moneyIn bool) string {
	if source.TxnType != models.TxnTypeInvestment || strings.TrimSpace(source.AssetClass) == "" {
		return narrative
	}

	opening := "Purchase: "
	if moneyIn {
		opening = "Sale: "
	}
	description := opening + source.AssetClass
	if party := strings.TrimSpace(source.Counterparty); party != "" {
		description += " placed with " + party
	}
	if source.PriceRate > 0 {
		description += fmt.Sprintf(" @ %.4f%%", source.PriceRate)
	}
	if maturity := normaliseDate(strings.TrimSpace(source.MaturityDate)); maturity != "" {
		description += " maturing on " + maturity
	}
	return description
}

// foldCashControlLines is the control account's arithmetic, kept free of the
// database so it can be checked on its own: every leg already in date order
// across every account it controls, folded into an opening position, the
// movements in the window with a running balance after each, and the
// period's totals.
//
// It is deliberately not buildCashStatementLines. That one reads a single
// account in that account's own currency and knows nothing of asset
// classes; this one spans accounts, stays in base currency throughout, and
// carries the class each movement came from. Sharing one function would
// mean one of the two lying about what it is.
//
// forceOpening names the legs that belong to the opening position whatever
// the date — a portfolio's own opening cash receipt, the same rule the
// per-account statements apply. See transactionOpeningBalanceLookup.
func foldCashControlLines(legs []models.JournalEntry, accounts map[string]models.LedgerAccount,
	categories map[string]string, sources map[string]cashMovementSource, forceOpening map[string]bool,
	from, to string) (opening float64, lines []CashControlLine, totalDebit, totalCredit, closing float64) {

	lines = []CashControlLine{}

	// The opening position first, in full, before any line is drawn — see
	// buildCashStatementLines for why a leg that belongs to the opening
	// cannot be picked up partway down a running balance.
	for _, leg := range legs {
		if !belongsToOpeningBalance(leg, forceOpening, from) {
			continue
		}
		in, out := cashLegSides(leg)
		opening = round2(opening + in - out)
	}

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

		source := sources[leg.TransactionID]
		moneyIn := in > 0
		assetClass := strings.TrimSpace(source.AssetClass)
		if assetClass == "" {
			// Raised against no order, so there is no class to name: it
			// reads as whatever the movement itself is — client funds
			// placed, a custody fee, a transfer out.
			assetClass = categories[leg.TransactionID]
		}

		lines = append(lines, CashControlLine{
			Date:          date,
			EntryNo:       leg.EntryNo,
			TransactionID: leg.TransactionID,
			AccountCode:   leg.AccountCode,
			AccountName:   accounts[leg.AccountCode].Name,
			AssetClass:    assetClass,
			Movement:      cashMovementVerb(source, moneyIn),
			Category:      categories[leg.TransactionID],
			Details:       cashMovementDescription(source, leg.Narrative, moneyIn),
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

// summariseCashControlByAssetClass totals what each class did to cash over
// the period, heaviest drawdown first — which is the question the control
// account is usually opened to answer: what has been consuming the cash.
func summariseCashControlByAssetClass(lines []CashControlLine) []CashControlAssetClassTotal {
	index := map[string]*CashControlAssetClassTotal{}
	order := []string{}
	for _, line := range lines {
		class := line.AssetClass
		if class == "" {
			class = "Unclassified"
		}
		total, seen := index[class]
		if !seen {
			total = &CashControlAssetClassTotal{AssetClass: class}
			index[class] = total
			order = append(order, class)
		}
		total.In = round2(total.In + line.Debit)
		total.Out = round2(total.Out + line.Credit)
		total.Postings++
	}

	totals := make([]CashControlAssetClassTotal, 0, len(order))
	for _, class := range order {
		total := index[class]
		total.Net = round2(total.In - total.Out)
		totals = append(totals, *total)
	}
	sort.Slice(totals, func(i, j int) bool {
		if totals[i].Out != totals[j].Out {
			return totals[i].Out > totals[j].Out
		}
		return totals[i].In > totals[j].In
	})
	return totals
}

// BuildCashControlAccount is the Cash segment's own control account: the
// consolidated position across every custody cash account as at asAt, then
// every movement since, each labelled with the asset class behind it.
//
// asAt is the date the opening balance is struck at — the close of business
// that day — so the period itself opens the morning after. Blank runs from
// the accounts' own inception, which opens at nothing.
//
// SIBK's own office account is excluded, the same as everywhere else this
// segment reads: it holds the firm's money once swept out of custody, not a
// client's. AccountCodes on the result says so outright, so what the
// control account does and does not tie to is never left to be inferred.
func BuildCashControlAccount(asAt, to string) (*CashControlAccount, error) {
	codes := make([]string, 0, len(cashAccounts))
	for _, code := range cashAccounts {
		if code == AccCashHouse {
			continue
		}
		codes = append(codes, code)
	}

	accounts, err := accountLookup()
	if err != nil {
		return nil, err
	}

	var legs []models.JournalEntry
	if err := DB.Where("account_code IN ?", codes).
		Order("entry_date ASC, created_at ASC").Find(&legs).Error; err != nil {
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
	sources, err := cashMovementLookup(txnIDs)
	if err != nil {
		return nil, err
	}
	openingReceipts, err := transactionOpeningBalanceLookup(txnIDs)
	if err != nil {
		return nil, err
	}

	asAtDate := normaliseDate(strings.TrimSpace(asAt))
	from := ""
	if asAtDate != "" {
		parsed, err := time.Parse(dateLayout, asAtDate)
		if err != nil {
			return nil, BadRequest("as_at must be a date, written YYYY-MM-DD")
		}
		from = parsed.AddDate(0, 0, 1).Format(dateLayout)
	}
	toDate := normaliseDate(strings.TrimSpace(to))
	if toDate != "" && from != "" && toDate < from {
		return nil, BadRequest("The period ends before it opens")
	}

	opening, lines, totalDebit, totalCredit, closing := foldCashControlLines(
		legs, accounts, categories, sources, openingReceipts, from, toDate)

	return &CashControlAccount{
		AsAt:           asAtDate,
		From:           from,
		To:             toDate,
		Currency:       baseCurrency,
		AccountCodes:   codes,
		OpeningBalance: opening,
		Lines:          lines,
		ByAssetClass:   summariseCashControlByAssetClass(lines),
		TotalDebit:     totalDebit,
		TotalCredit:    totalCredit,
		ClosingBalance: closing,
	}, nil
}
