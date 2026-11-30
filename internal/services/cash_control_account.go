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
	// The account on the other side of this posting — where a credit went
	// to, or where a debit came from. Cash is only ever one half of an
	// entry, so naming the other half is what makes the line a movement
	// rather than a figure: a 400,000 credit against Wakala Fixed Deposits
	// is a placement, the same credit against Client Trust Funds is a
	// client taking their money back, and the column is what tells them
	// apart at a glance. Blank where the transaction behind the posting has
	// since been removed and there is no other half left to name.
	ContraAccountCode string `json:"contra_account_code,omitempty"`
	ContraAccountName string `json:"contra_account_name,omitempty"`
	// The order the movement was raised against — what a credit for a
	// placement actually bought, named the way the blotter names it
	// ("ODR000022") rather than by a UUID a reader cannot say out loud.
	// Together with AssetClass this is what turns the credit column into a
	// list of the orders placed into each class: narrow the movements to
	// Fixed Deposit and every credit there is a deposit actually placed,
	// by its own order number. Blank on a movement no order raised — a
	// client's own placement arriving, a custody fee, a transfer — which
	// is exactly the set of credits that bought nothing.
	OrderID     string `json:"order_id,omitempty"`
	OrderNumber string `json:"order_number,omitempty"`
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
	// The distinct orders this class's cash actually bought — every order
	// with a credit of custody cash against it, counted once however many
	// postings it took. Out says how much the class drew down; this says
	// how many placements that was, and the credit lines under it name
	// them. Nought on a class whose movements bought nothing, which is
	// what a fee or a transfer is.
	OrdersPlaced int `json:"orders_placed"`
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
	AccountCodes []string `json:"account_codes"`
	// Narrowed to one portfolio or one client where asked — echoed back so
	// a reader of the JSON sees what the figures were filtered to.
	PortfolioID    string  `json:"portfolio_id,omitempty"`
	ClientID       string  `json:"client_id,omitempty"`
	OpeningBalance float64 `json:"opening_balance"`
	// The postings the opening balance is made of, in date order with a
	// running balance — what the period started from, rather than a figure
	// to be taken on trust. Every other number on this statement can be
	// followed to the ledger; without these the opening balance would be
	// the one that could not, and it is usually the largest.
	OpeningLines   []CashControlLine            `json:"opening_lines"`
	Lines          []CashControlLine            `json:"lines"`
	ByAssetClass   []CashControlAssetClassTotal `json:"by_asset_class"`
	TotalDebit     float64                      `json:"total_debit"`
	TotalCredit    float64                      `json:"total_credit"`
	ClosingBalance float64                      `json:"closing_balance"`
}

// cashMovementSource is everything a movement needs to be described the way
// a custodian's own statement describes it: what kind of posting it was, the
// two accounts it was struck between, and — where an order raised it — the
// instrument's own terms.
type cashMovementSource struct {
	ID      string `gorm:"column:id"`
	TxnType string `gorm:"column:txn_type"`
	// Both halves of the entry. Every posting is written as a strict pair —
	// one debit leg against DebitAccount and one credit leg against
	// CreditAccount, see writeJournalPair — so whichever of the two is not
	// the cash account is the contra side of a cash movement, and
	// contraAccountOf is what picks it.
	DebitAccount  string `gorm:"column:debit_account"`
	CreditAccount string `gorm:"column:credit_account"`
	// The order the movement was raised against, where one was. Blank on
	// every movement that no order caused — a client's own placement
	// arriving, a custody fee, a transfer between accounts.
	OrderID      string  `gorm:"column:order_id"`
	OrderNumber  string  `gorm:"column:order_number"`
	AssetClass   string  `gorm:"column:asset_class"`
	Counterparty string  `gorm:"column:counterparty"`
	PriceRate    float64 `gorm:"column:price_rate"`
	MaturityDate string  `gorm:"column:maturity_date"`
}

// contraAccountOf is the account on the other side of a cash posting: a leg
// sitting on the debit side was paired with the transaction's credit account
// and the other way round. A transfer between two custody accounts names
// each as the other's contra, which is exactly right — the control account
// shows both legs, since both are movements of the cash it controls.
//
// Blank where the transaction behind the leg is gone, the same way the rest
// of the statement leaves such a posting standing rather than dropping it.
func contraAccountOf(source cashMovementSource, side string) string {
	if side == models.SideDebit {
		return source.CreditAccount
	}
	return source.DebitAccount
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
			transactions.credit_account,
			COALESCE(orders.id, '') AS order_id,
			COALESCE(orders.order_number, '') AS order_number,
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

	fold := foldCashControl(legs, accounts, categories, sources, forceOpening, from, to)
	return fold.Opening, fold.Lines, fold.TotalDebit, fold.TotalCredit, fold.Closing
}

// cashControlFold is everything folding a run of legs comes to — including
// the postings the opening position is made of, which the figure alone
// cannot show.
type cashControlFold struct {
	Opening float64
	// The postings that add up to Opening, in date order with a running
	// balance, so the opening figure can be accounted for rather than
	// asserted. Carried separately from Lines because they are not
	// movements in the period: they are what the period started from.
	OpeningLines []CashControlLine
	Lines        []CashControlLine
	TotalDebit   float64
	TotalCredit  float64
	Closing      float64
}

func foldCashControl(legs []models.JournalEntry, accounts map[string]models.LedgerAccount,
	categories map[string]string, sources map[string]cashMovementSource, forceOpening map[string]bool,
	from, to string) cashControlFold {

	fold := cashControlFold{OpeningLines: []CashControlLine{}, Lines: []CashControlLine{}}

	// The opening position first, in full, before any line is drawn — see
	// buildCashStatementLines for why a leg that belongs to the opening
	// cannot be picked up partway down a running balance. Each of those
	// legs is kept as its own line too: an opening balance a reader cannot
	// open is the one figure on the statement that has to be taken on
	// trust, and there is no reason for it to be.
	for _, leg := range legs {
		if !belongsToOpeningBalance(leg, forceOpening, from) {
			continue
		}
		in, out := cashLegSides(leg)
		fold.Opening = round2(fold.Opening + in - out)
		fold.OpeningLines = append(fold.OpeningLines,
			cashControlLineOf(leg, accounts, categories, sources, fold.Opening))
	}

	running := fold.Opening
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
		fold.Lines = append(fold.Lines,
			cashControlLineOf(leg, accounts, categories, sources, running))
		fold.TotalDebit = round2(fold.TotalDebit + in)
		fold.TotalCredit = round2(fold.TotalCredit + out)
	}
	fold.Closing = running
	return fold
}

// cashControlLineOf reads one leg into the line the statement shows for it,
// at the running balance it leaves behind. Shared by the opening block and
// the period's own movements so the two are described identically — an
// opening posting that read differently from the same posting a day later
// would be the same money told two ways.
func cashControlLineOf(leg models.JournalEntry, accounts map[string]models.LedgerAccount,
	categories map[string]string, sources map[string]cashMovementSource, balance float64) CashControlLine {

	in, out := cashLegSides(leg)
	source := sources[leg.TransactionID]
	moneyIn := in > 0
	assetClass := strings.TrimSpace(source.AssetClass)
	if assetClass == "" {
		// Raised against no order, so there is no class to name: it
		// reads as whatever the movement itself is — client funds
		// placed, a custody fee, a transfer out.
		assetClass = categories[leg.TransactionID]
	}

	contra := contraAccountOf(source, leg.Side)
	return CashControlLine{
		Date:              normaliseDate(leg.EntryDate),
		EntryNo:           leg.EntryNo,
		TransactionID:     leg.TransactionID,
		AccountCode:       leg.AccountCode,
		AccountName:       accounts[leg.AccountCode].Name,
		ContraAccountCode: contra,
		ContraAccountName: accounts[contra].Name,
		OrderID:           source.OrderID,
		OrderNumber:       source.OrderNumber,
		AssetClass:        assetClass,
		Movement:          cashMovementVerb(source, moneyIn),
		Category:          categories[leg.TransactionID],
		Details:           cashMovementDescription(source, leg.Narrative, moneyIn),
		Debit:             round2(in),
		Credit:            round2(out),
		Balance:           balance,
	}
}

// summariseCashControlByAssetClass totals what each class did to cash over
// the period, heaviest drawdown first — which is the question the control
// account is usually opened to answer: what has been consuming the cash.
func summariseCashControlByAssetClass(lines []CashControlLine) []CashControlAssetClassTotal {
	index := map[string]*CashControlAssetClassTotal{}
	order := []string{}
	// Which orders a class has already been credited for, so a placement
	// settled over two postings counts as the one order it is.
	placed := map[string]map[string]bool{}
	for _, line := range lines {
		class := line.AssetClass
		if class == "" {
			class = "Unclassified"
		}
		total, seen := index[class]
		if !seen {
			total = &CashControlAssetClassTotal{AssetClass: class}
			index[class] = total
			placed[class] = map[string]bool{}
			order = append(order, class)
		}
		total.In = round2(total.In + line.Debit)
		total.Out = round2(total.Out + line.Credit)
		total.Postings++
		// Credit only: money out of custody is what bought the order. The
		// debit that comes back on liquidation is the same order returning
		// cash, not a second placement into the class.
		if line.Credit > 0 && line.OrderID != "" && !placed[class][line.OrderID] {
			placed[class][line.OrderID] = true
			total.OrdersPlaced++
		}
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
func BuildCashControlAccount(asAt, to, portfolioID, clientID string) (*CashControlAccount, error) {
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
	if err := cashLegsQuery(portfolioID, clientID).
		Where("journal_entries.account_code IN ?", codes).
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

	fold := foldCashControl(legs, accounts, categories, sources, openingReceipts, from, toDate)
	opening, lines := fold.Opening, fold.Lines
	totalDebit, totalCredit, closing := fold.TotalDebit, fold.TotalCredit, fold.Closing

	return &CashControlAccount{
		AsAt:           asAtDate,
		From:           from,
		To:             toDate,
		Currency:       baseCurrency,
		AccountCodes:   codes,
		PortfolioID:    strings.TrimSpace(portfolioID),
		ClientID:       strings.TrimSpace(clientID),
		OpeningBalance: opening,
		OpeningLines:   fold.OpeningLines,
		Lines:          lines,
		ByAssetClass:   summariseCashControlByAssetClass(lines),
		TotalDebit:     totalDebit,
		TotalCredit:    totalCredit,
		ClosingBalance: closing,
	}, nil
}
