// Accounting: the capture and posting half. A Transaction is the business
// event; posting it writes the double-entry pair that reaches the ledger.
// Reporting off those entries lives in accounting_reports.go.
package services

import (
	"errors"
	"fmt"
	"log/slog"
	"math"
	"strconv"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Chart of accounts codes — the firm's own, from its Chart of Accounts
// workbook: a 3-level hierarchy (Class → Group → Account) rather than the
// flat list this used to be. Journal entries, posting rules
// and the financial statements all address the leaf ACCOUNT codes below;
// the Class and Group codes (1000, 1100, 1200, 2100, 2200, ...) are headings
// only — see EnsureChartOfAccountsSeeded and models.LedgerAccount.Postable.
//
// A few of the firm's accounts are per-custodian or per-client rather than
// one fixed code, so the posting engine resolves those dynamically instead
// of addressing a constant — see cashAccountFor and clientFundsAccount. The
// sentinel values below stand in for "resolve this dynamically" inside
// postingRules; resolveAccounts is the only place that reads them.
const (
	dynamicCashSentinel        = "DYNAMIC_CASH"
	dynamicClientFundsSentinel = "DYNAMIC_CLIENT_FUNDS"

	// Cash & Bank — Custody Accounts (1100 group). One account per custodian
	// and currency; cashAccountFor resolves which one a posting belongs on.
	AccCashBankGroup = "1100"
	AccCashBOAKES    = "1110"
	AccCashBOAUSD    = "1120"
	AccCashAbsaKES   = "1130"
	AccCashAbsaUSD   = "1140"
	// The firm's own operating cash, not a client-custody account — receives
	// SIBK's profit-share once it is swept out of custody, and is the
	// fallback for billing flows (invoices, bills) that have no custodian of
	// their own to resolve against.
	AccCashHouse = "1190"

	// Investments (1200 group).
	AccSukuk            = "1230"
	AccSpecialFunds     = "1240"
	AccPrivateFinancing = "1250"
	AccProperty         = "1260"
	// Wakala Fixed Deposits are booked per placement bank too (1210 BOA, 1220
	// Absa); AccFixedDeposits is the default an Investment posting resolves
	// to when the portfolio's custodian is not recognised as BOA specifically
	// — every placement on record today is Absa.
	AccFixedDepositsBOA = "1210"
	AccFixedDeposits    = "1220"
	// No single bucket in the firm's chart catches an asset class none of the
	// above recognise — Suspense (1390) is the nearest fit, and carries its
	// own note that it must clear to zero at month-end.
	AccOtherInvestments = "1390"

	// Receivables & Other Assets (1300 group).
	AccReceivables    = "1320"
	AccAccruedIncome  = "1310"
	AccRentReceivable = "1330"

	// Client Trust Funds (2100 group) — one account per client;
	// clientFundsAccount provisions and resolves them.
	AccClientTrustFundsGroup = "2100"
	// AccClientProfitsGroup holds client profit that is not in a trust funds
	// account: what a cutover carries forward, per client.
	AccClientProfitsGroup = "2200"

	// Payables & Accruals (2300 group). The three below are what a month's
	// profit accrual carves off the gross before anything is left for the
	// client: the manager's own profit-share, the custodian's own fee, and
	// the final withholding due to KRA. Each is cleared when the money is
	// actually remitted out of custody.
	AccPayables          = "2310"
	AccFeePayableSIBK    = "2320"
	AccCustodyFeePayable = "2330"
	AccFinalWHTPayable   = "2360"

	// Fund Equity (3100 group).
	AccRetainedEarnings = "3110"
	// Where a client journal's net profit or loss passes on its way to the
	// client's trust funds: the journal engine adds Dr 3130 / Cr the
	// client's trust account for a profit, the reverse for a loss, so every
	// income and cost booked for a client reaches what the client is owed.
	AccProfitAllocatedToClients = "3130"
	// The pivot an opening-balance batch's lines post against instead of a
	// counter-account of their own — see OpeningBalanceBatch. Its net
	// contribution across any correctly-balanced batch is always zero; it
	// never carries a balance on its own, and is never posted to by anything
	// else.
	AccOpeningBalanceEquity = "3140"

	// Investment Income (4100 group) / Other Income (4200 group). One income
	// line per asset class — what a period's accrual recognises the gross
	// profit in; see investmentIncomeAccount.
	AccFixedDepositIncome     = "4110"
	AccPrivateFinancingIncome = "4120"
	AccRentalIncome           = "4130"
	AccSukukIncome            = "4140"
	AccSpecialFundIncome      = "4150"
	// No generic "fee income" line exists in the firm's chart — billing flows
	// not tied to a specific asset class default to Other Income.
	AccFeeIncome = "4220"
	// Other Income (4200 group): the other half of the FX result below.
	AccFXGain = "4210"

	// Fund Management Costs (5100 group) — the manager's profit-share, one
	// line per asset class; see managementFeeAccount.
	AccFixedDepositManagementFee     = "5110"
	AccPrivateFinancingManagementFee = "5120"
	AccRentalManagementFee           = "5130"
	AccSukukManagementFee            = "5140"
	AccSpecialFundManagementFee      = "5150"

	// Tax & Custody Charges (5200 group) — what an accrual carves off a
	// period's gross profit before the manager and the client divide it.
	AccWithholdingTaxAtSource = "5210"
	AccWithholdingTaxFinal    = "5220"
	AccCustodyFeeExpense      = "5230"
					
	// Other Expenses (5300 group). Neither a general operating expense nor a
	// property expense has its own line in the firm's chart; both default to
	// Other Expenses.
	AccOperatingExpenses = "5310"
	AccPropertyExpenses  = "5310"
	// Where a facility's principal goes when it will not be recovered. Its
	// own line rather than Other Expenses, so an irrecoverable facility is
	// never lost among general costs on the income statement.
	AccPrivateFinancingWriteOff = "5340"
	AccBankCharges              = "5330"
	// The expense half of the FX result; AccFXGain is its income-side
	// counterpart. The P&L nets the two into a single "FX gain / (loss)" line
	// rather than showing a gain and a loss separately.
	AccFXLoss = "5320"
)

// baseCurrency is the reporting currency. Every journal entry is written in it;
// the transaction currency is retained on the transaction for the statement.
const baseCurrency = "USD"

const dateLayout = "2006-01-02"

// EnsureChartOfAccountsSeeded lays the firm's own chart down on a deployment
// that has none of it yet, and MigrateLegacyFlatChartOfAccounts carries any
// history posted before it existed onto the new codes. The constants above
// are the leaf codes the posting rules address; requireAccount enforces that
// the account exists, is active, and is a postable leaf before anything
// posts to it.

// postingRule is the debit/credit pair a transaction type posts to. An empty
// side is resolved at capture time — an investment's debit depends on the
// asset class it buys; Cash and Client Trust Funds resolve dynamically by
// custodian/currency and by client respectively, via the sentinels above.
type postingRule struct {
	Debit  string
	Credit string
}

var postingRules = map[string]postingRule{
	models.TxnTypeReceipt:    {Debit: dynamicCashSentinel, Credit: dynamicClientFundsSentinel},
	models.TxnTypeInvestment: {Debit: "", Credit: dynamicCashSentinel},
	// Profit earned on client assets belongs to the client, so it raises the
	// client-money liability rather than the manager's income. The manager's
	// own revenue is the fee below. Posting profit to income instead would
	// both overstate income and break the client-funds control, which nets
	// the funds ledger against the Client Trust Funds group.
	models.TxnTypeProfit: {Debit: AccAccruedIncome, Credit: dynamicClientFundsSentinel},
	// The other side of the entry above: cash landing in custody clears what
	// was recognised as receivable, and does not touch client funds again —
	// that liability was already raised when the profit was recognised.
	models.TxnTypeProfitReceived: {Debit: dynamicCashSentinel, Credit: AccAccruedIncome},
	models.TxnTypeFee:            {Debit: dynamicClientFundsSentinel, Credit: AccFeeIncome},
	models.TxnTypeWithdrawal:     {Debit: dynamicClientFundsSentinel, Credit: dynamicCashSentinel},
	// Both sides of a transfer sit in the client-money liability — the same
	// client's account on both legs if the two portfolios share an owner, a
	// genuine movement between two clients' accounts otherwise. See
	// resolveAccounts: the credit side resolves against the counter
	// portfolio's own client, not the originating one.
	models.TxnTypeTransfer: {Debit: dynamicClientFundsSentinel, Credit: dynamicClientFundsSentinel},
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

// movementSign is the client-funds control total's own sign for a posted
// transaction of a type fundsMovementSign names — every type with one
// fixed meaning, always touching the same kind of pair of accounts. A
// JOURNAL or OPENING_BALANCE transaction has no such fixed meaning and is
// never read through this: see isUntypedClientFundsMovement and
// clientFundsAmount instead, which both of this function's callers
// already special-case them to.
func movementSign(transaction models.Transaction) float64 {
	return fundsMovementSign[transaction.TxnType]
}

// isUntypedClientFundsMovement reports whether a transaction's effect on
// client funds has to be read off the accounts it actually touched rather
// than off a fixed answer for its type.
//
// Every type fundsMovementSign names has one fixed meaning: a Receipt
// always raises client funds, an Investment always lowers them, and so on
// — which accounts the posting happens to touch is beside the point. A
// JOURNAL or an OPENING_BALANCE transaction carries no such fixed meaning:
// accrualLegsFor posts most of a profit accrual's own legs as JOURNAL
// transactions that touch income and payable accounts only, but its last
// leg — crediting the client's own share straight onto their trust
// account — is a JOURNAL too, and very much moves client funds. Likewise
// most of an OpeningBalanceBatch's own lines post an asset account against
// the Opening Balance Equity pivot and never touch client funds, while the
// odd line opens the client-funds position itself — and the client-
// cutover wizard carries that same type while posting through the journal
// engine instead. Both types are answered by clientFundsAmount, not by a
// fixed sign.
func isUntypedClientFundsMovement(txnType string) bool {
	return txnType == models.TxnTypeJournal || txnType == models.TxnTypeOpeningBalance
}

// clientFundsAmount is how much of a transaction's own posting moved a
// client's own *uninvested* trust-funds residual by — positive where it
// raised the client's uninvested balance, negative where it reduced it,
// zero where this posting never touched client funds at all. This is the
// same residual fundsMovementSign's own fixed signs build up over time
// for every other type — a Receipt raises it (+1) when money arrives,
// an Investment lowers it (−1) once that money is placed — just read
// from a single combined posting instead of two separate ones.
//
// Never read off the transaction header's own Debit/CreditAccount pair:
// fillJournalHeader sets that to only the first debited line and the
// first credited line, as a plain-English summary for a one- or two-line
// posting — for a journal with many lines (a profit accrual's half-dozen
// legs, a cutover's own opening entry with a line per holding) it can
// land on two accounts that have nothing to do with client funds at all
// while the real client-funds line sits further down, unread. Every
// posted transaction's actual lines are in journal_entries regardless of
// how many it has (writeJournalPair writes them for every transaction
// type, not just a multi-line journal's), so that is the only place this
// ever reads from.
//
// A cutover's own opening entry raises the client's full funds position
// and places some of it in the same single posting — a Wakala deposit's
// own line debiting its sub-ledger account, say — rather than as a
// second, later transaction the way a placement ordinarily would. Left
// unnetted, the funds ledger would carry the client's whole position,
// invested principal included, forever — so any line here that debits an
// account the chart itself marks as a holding (NeedsHolding: a Wakala,
// Sukuk, Private Financing or Investment Property sub-ledger, or Accrued
// Income) nets back out exactly as a separate Investment transaction's
// own −1 sign would, leaving only what is still genuinely uninvested.
func clientFundsAmount(transaction models.Transaction) float64 {
	var entries []models.JournalEntry
	if err := DB.Where("transaction_id = ?", transaction.ID).Find(&entries).Error; err != nil {
		return 0
	}
	var amount float64
	for _, entry := range entries {
		switch {
		case isClientFundsAccount(entry.AccountCode):
			if entry.Side == models.SideCredit {
				amount += entry.Amount
			} else {
				amount -= entry.Amount
			}
		case isHeldInvestmentAccount(entry.AccountCode):
			if entry.Side == models.SideDebit {
				amount -= entry.Amount
			} else {
				amount += entry.Amount
			}
		}
	}
	return round2(amount)
}

// isClientFundsAccount reports whether code is one of the chart's own
// per-client trust-funds accounts — the 2100 group clientFundsAccount
// provisions, not the group heading itself.
func isClientFundsAccount(code string) bool {
	if code == "" {
		return false
	}
	var count int64
	DB.Model(&models.LedgerAccount{}).
		Where("code = ? AND parent_code = ?", code, AccClientTrustFundsGroup).
		Count(&count)
	return count > 0
}

// isHeldInvestmentAccount reports whether code is one of the chart's own
// investment-principal accounts — exactly investmentAccounts, the same
// list "Investments at cost" sums as the general ledger's own side of
// that reconciliation control, deliberately not NeedsHolding's broader
// set: Accrued Income is a holding a cutover's lines.csv must name too,
// but it is recognised profit, not principal once placed, so it must
// not net out of the client's own uninvested residual the way actually
// placing their money does.
func isHeldInvestmentAccount(code string) bool {
	for _, account := range investmentAccounts {
		if account == code {
			return true
		}
	}
	return false
}

// isFixedDepositClass reports whether an asset class is a Wakala Fixed
// Deposit — the one investment type the firm's chart books per placement
// bank rather than in a single account. Shared by investmentAccount and
// resolveAccounts, which also needs to know this ahead of resolving the
// posting itself.
func isFixedDepositClass(assetClass string) bool {
	normalised := strings.ToLower(assetClass)
	return strings.Contains(normalised, "deposit") || strings.Contains(normalised, "wakala")
}

// isPrivateFinancingClass reports whether an asset class is a financing
// facility — named for the class itself or for any of the structures one is
// written under, since the desk captures the structure as the class on some
// records and as a term on others.
//
// "Credit" is the name the class goes by now; "financing" is kept alongside
// it because an order is tagged with its class's name at capture, so records
// raised under the old name are still on the book and must keep resolving to
// the same accounts. Dropping it would quietly refile their principal into
// Suspense, which is where investmentAccount sends a class it does not
// recognise.
func isPrivateFinancingClass(assetClass string) bool {
	normalised := strings.ToLower(assetClass)
	return strings.Contains(normalised, "credit") ||
		strings.Contains(normalised, "financ") ||
		strings.Contains(normalised, "murabaha") ||
		strings.Contains(normalised, "ijara") ||
		strings.Contains(normalised, "musharak")
}

// investmentAccount maps an asset class onto the balance-sheet account the
// purchase is capitalised in. A Wakala Fixed Deposit resolves here to the
// Absa account — the only placement bank on record — and resolveAccounts
// overrides it to the BOA account where the portfolio's own custodian says
// otherwise.
func investmentAccount(assetClass string) string {
	normalised := strings.ToLower(assetClass)
	switch {
	case strings.Contains(normalised, "sukuk"):
		return AccSukuk
	case strings.Contains(normalised, "propert"), strings.Contains(normalised, "real estate"):
		return AccProperty
	case isFixedDepositClass(assetClass):
		return AccFixedDeposits
	case isPrivateFinancingClass(assetClass):
		return AccPrivateFinancing
	case strings.Contains(normalised, "special"), strings.Contains(normalised, "mansa"):
		return AccSpecialFunds
	default:
		return AccOtherInvestments
	}
}

// cashAccountFor resolves which of the firm's custody cash accounts a
// posting belongs on, by the portfolio's own custodian and the posting's
// currency — the firm's chart keeps one account per combination rather than
// a single blended cash account.
func cashAccountFor(custodianName, currency string) (string, error) {
	custodian := strings.ToLower(strings.TrimSpace(custodianName))
	ccy := strings.ToUpper(strings.TrimSpace(currency))
	switch {
	case strings.Contains(custodian, "absa") && ccy == "KES":
		return AccCashAbsaKES, nil
	case strings.Contains(custodian, "absa") && ccy == "USD":
		return AccCashAbsaUSD, nil
	case (strings.Contains(custodian, "boa") || strings.Contains(custodian, "bank of africa")) && ccy == "KES":
		return AccCashBOAKES, nil
	case (strings.Contains(custodian, "boa") || strings.Contains(custodian, "bank of africa")) && ccy == "USD":
		return AccCashBOAUSD, nil
	}
	label := strings.TrimSpace(custodianName)
	if label == "" {
		label = "this portfolio's custodian"
	}
	if ccy == "" {
		ccy = "this currency"
	}
	return "", BadRequest(fmt.Sprintf(
		"No custody cash account is set up for %s in %s. Add one to the chart of accounts, under Cash & Bank — Custody Accounts, first.",
		label, ccy))
}

// custodianBankLabel is cashAccountFor's own split read backwards: which
// bank one of the firm's custody cash accounts belongs to, so the Cash
// segment's by-custodian view can group the ledger's own accounts the same
// way a posting was ever routed onto one in the first place. Blank for an
// account cashAccountFor never resolves to — the house account — which the
// by-custodian view has no place for either, for the reason given where it
// is excluded elsewhere (see CashUniverseStatements).
func custodianBankLabel(accountCode string) string {
	switch accountCode {
	case AccCashBOAKES, AccCashBOAUSD:
		return "Bank of Africa"
	case AccCashAbsaKES, AccCashAbsaUSD:
		return "Absa"
	default:
		return ""
	}
}

// clientFundsAccount finds — or, the first time, provisions — the client's
// own Client Trust Funds account. The firm's chart keeps one per client
// rather than a single blended liability, so a new client's first movement
// is what creates their account, named after them, in the next free code
// under the group.
func clientFundsAccount(clientID string) (string, error) {
	if clientID == "" {
		return "", BadRequest("A client is required to resolve its trust funds account")
	}

	var existing models.LedgerAccount
	err := DB.Where("parent_code = ? AND client_id = ?", AccClientTrustFundsGroup, clientID).
		First(&existing).Error
	if err == nil {
		return existing.Code, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return "", err
	}

	profile, err := GetClient(clientID)
	if err != nil {
		return "", err
	}
	name := clientDisplayName(*profile)

	code, err := nextAccountCode(AccClientTrustFundsGroup)
	if err != nil {
		return "", err
	}

	account := models.LedgerAccount{
		Code: code, Name: "Client Trust Funds — " + name, Type: models.AccountLiability,
		Level: models.AccountLevelAccount, ParentCode: AccClientTrustFundsGroup,
		NormalBalance: models.NormalBalanceCredit, Statement: models.StatementBalanceSheet,
		Currency: "MULTI", ClientID: &clientID, IsActive: true, CreatedAt: time.Now(),
	}
	if err := DB.Create(&account).Error; err != nil {
		return "", err
	}
	return account.Code, nil
}

// nextAccountCode allocates the next free code under a Group — ten past
// whichever of its children's codes is highest, or ten past the group's own
// code if it has none yet. Matches the step the firm's own chart already
// uses between siblings (2110, 2120, ...).
func nextAccountCode(parentCode string) (string, error) {
	var children []models.LedgerAccount
	if err := DB.Where("parent_code = ?", parentCode).Find(&children).Error; err != nil {
		return "", err
	}
	parent, err := strconv.Atoi(parentCode)
	if err != nil {
		return "", fmt.Errorf("parent code %q is not numeric: %w", parentCode, err)
	}
	highest := parent
	taken := map[int]bool{}
	for _, child := range children {
		if n, err := strconv.Atoi(child.Code); err == nil {
			taken[n] = true
			if n > highest {
				highest = n
			}
		}
	}
	// The next step of ten, as the chart lays siblings out — but only while
	// it stays inside the group's own hundred. A group's tenth child would
	// otherwise land on the next group's code (the ninth client trust
	// account on 2200, Client Profits) and fail to post. Past that, fall back
	// to the first free code between the group and the next one.
	if next := highest + 10; next < parent+100 && !codeInUse(next) {
		return strconv.Itoa(next), nil
	}
	for next := parent + 1; next < parent+100; next++ {
		if !taken[next] && !codeInUse(next) {
			return strconv.Itoa(next), nil
		}
	}
	return "", fmt.Errorf("group %s has no free account codes left", parentCode)
}

func codeInUse(code int) bool {
	var count int64
	DB.Model(&models.LedgerAccount{}).Where("code = ?", strconv.Itoa(code)).Count(&count)
	return count > 0
}

/* ---- Chart of accounts ---- */

// chartOfAccountsSeed is the firm's own chart, from its Chart of Accounts
// workbook, laid down exactly as the workbook states it — 70 rows, Class
// down to Group down to Account, with the normal balance and statement the
// workbook gives each one. Two accounts the workbook names explicitly,
// Client Trust Funds for Rayan and for Taaj (2110, 2120), are deliberately
// left out here: clientFundsAccount provisions those — and every client
// after them — the first time a real movement needs one, named off the
// client's own record rather than typed in twice.
var chartOfAccountsSeed = []models.LedgerAccount{
	{Code: "1000", Name: "ASSETS", Level: "CLASS", ParentCode: "", Type: models.AccountAsset, NormalBalance: "DR", Statement: "BS", Notes: ""},
	{Code: "1100", Name: "Cash & Bank — Custody Accounts", Level: "GROUP", ParentCode: "1000", Type: models.AccountAsset, NormalBalance: "DR", Statement: "BS", Notes: ""},
	{Code: "1110", Name: "BOA Custody Account — KES", Level: "ACCOUNT", ParentCode: "1100", Type: models.AccountAsset, NormalBalance: "DR", Statement: "BS", Notes: ""},
	{Code: "1120", Name: "BOA Custody Account — USD", Level: "ACCOUNT", ParentCode: "1100", Type: models.AccountAsset, NormalBalance: "DR", Statement: "BS", Notes: ""},
	{Code: "1130", Name: "Absa Custody Account — KES (CR0012A)", Level: "ACCOUNT", ParentCode: "1100", Type: models.AccountAsset, NormalBalance: "DR", Statement: "BS", Notes: ""},
	{Code: "1140", Name: "Absa Custody Account — USD (CR0012A)", Level: "ACCOUNT", ParentCode: "1100", Type: models.AccountAsset, NormalBalance: "DR", Statement: "BS", Notes: "Profit received (net of WHT at source) is credited here monthly"},
	{Code: "1190", Name: "Cash — SIBK Office Account", Level: "ACCOUNT", ParentCode: "1100", Type: models.AccountAsset, NormalBalance: "DR", Statement: "BS", Notes: "Receives SIBK profit-share transferred out of custody"},
	{Code: "1200", Name: "Investments", Level: "GROUP", ParentCode: "1000", Type: models.AccountAsset, NormalBalance: "DR", Statement: "BS", Notes: ""},
	{Code: "1210", Name: "Wakala Fixed Deposit — BOA", Level: "ACCOUNT", ParentCode: "1200", Type: models.AccountAsset, NormalBalance: "DR", Statement: "BS", Notes: "One account per placement bank", NeedsHolding: true},
	{Code: "1220", Name: "Wakala Fixed Deposit — Absa", Level: "ACCOUNT", ParentCode: "1200", Type: models.AccountAsset, NormalBalance: "DR", Statement: "BS", Notes: "One account per placement bank", NeedsHolding: true},
	{Code: "1230", Name: "Sukuk Investments", Level: "ACCOUNT", ParentCode: "1200", Type: models.AccountAsset, NormalBalance: "DR", Statement: "BS", Notes: "One account per placement bank", NeedsHolding: true},
	{Code: "1240", Name: "Unit Trust (Special Fund) Investments", Level: "ACCOUNT", ParentCode: "1200", Type: models.AccountAsset, NormalBalance: "DR", Statement: "BS", Notes: "One account per placement bank"},
	{Code: "1250", Name: "Private Financing Receivable", Level: "ACCOUNT", ParentCode: "1200", Type: models.AccountAsset, NormalBalance: "DR", Statement: "BS", Notes: "One account per placement bank", NeedsHolding: true},
	{Code: "1260", Name: "Investment Property", Level: "ACCOUNT", ParentCode: "1200", Type: models.AccountAsset, NormalBalance: "DR", Statement: "BS", Notes: "One account per placement bank", NeedsHolding: true},
	{Code: "1300", Name: "Receivables & Other Assets", Level: "GROUP", ParentCode: "1000", Type: models.AccountAsset, NormalBalance: "DR", Statement: "BS", Notes: ""},
	{Code: "1310", Name: "Accrued Income", Level: "ACCOUNT", ParentCode: "1300", Type: models.AccountAsset, NormalBalance: "DR", Statement: "BS", Notes: "Profit accrued, net of WHT at source, not yet received", NeedsHolding: true},
	{Code: "1320", Name: "Accounts Receivable", Level: "ACCOUNT", ParentCode: "1300", Type: models.AccountAsset, NormalBalance: "DR", Statement: "BS", Notes: ""},
	{Code: "1330", Name: "Rent Receivable", Level: "ACCOUNT", ParentCode: "1300", Type: models.AccountAsset, NormalBalance: "DR", Statement: "BS", Notes: "New"},
	{Code: "1390", Name: "Suspense Account", Level: "ACCOUNT", ParentCode: "1300", Type: models.AccountAsset, NormalBalance: "DR", Statement: "BS", Notes: "Must clear to zero at month-end"},
	{Code: "2000", Name: "LIABILITIES", Level: "CLASS", ParentCode: "", Type: models.AccountLiability, NormalBalance: "CR", Statement: "BS", Notes: ""},
	{Code: "2100", Name: "Client Trust Funds", Level: "GROUP", ParentCode: "2000", Type: models.AccountLiability, NormalBalance: "CR", Statement: "BS", Notes: "One account per client — provisioned automatically on a client's first movement"},
	{Code: "2200", Name: "Client Profits", Level: "GROUP", ParentCode: "2000", Type: models.AccountLiability, NormalBalance: "CR", Statement: "BS", Notes: ""},
	{Code: "2210", Name: "Accrued Profits — Rayan", Level: "ACCOUNT", ParentCode: "2200", Type: models.AccountLiability, NormalBalance: "CR", Statement: "BS", Notes: "Workbook holds one combined Accrued Profits line; split per client"},
	{Code: "2220", Name: "Accrued Profits — Taaj", Level: "ACCOUNT", ParentCode: "2200", Type: models.AccountLiability, NormalBalance: "CR", Statement: "BS", Notes: ""},
	{Code: "2230", Name: "Client Control A/C — Rayan", Level: "ACCOUNT", ParentCode: "2200", Type: models.AccountLiability, NormalBalance: "CR", Statement: "BS", Notes: ""},
	{Code: "2240", Name: "Client Control A/C — Taaj", Level: "ACCOUNT", ParentCode: "2200", Type: models.AccountLiability, NormalBalance: "CR", Statement: "BS", Notes: ""},
	{Code: "2300", Name: "Payables & Accruals", Level: "GROUP", ParentCode: "2000", Type: models.AccountLiability, NormalBalance: "CR", Statement: "BS", Notes: ""},
	{Code: "2310", Name: "Accounts Payable", Level: "ACCOUNT", ParentCode: "2300", Type: models.AccountLiability, NormalBalance: "CR", Statement: "BS", Notes: ""},
	{Code: "2320", Name: "Fund Management Fee Payable — SIBK", Level: "ACCOUNT", ParentCode: "2300", Type: models.AccountLiability, NormalBalance: "CR", Statement: "BS", Notes: "Cleared when SIBK profit-share is transferred to SIBK Office account"},
	{Code: "2330", Name: "Custody Fee Payable", Level: "ACCOUNT", ParentCode: "2300", Type: models.AccountLiability, NormalBalance: "CR", Statement: "BS", Notes: "Paid from custody cash"},
	{Code: "2360", Name: "Final Withholding Tax Payable — KRA", Level: "ACCOUNT", ParentCode: "2300", Type: models.AccountLiability, NormalBalance: "CR", Statement: "BS", Notes: "Second WHT deduction, remitted from custody cash"},
	{Code: "2380", Name: "Output VAT Payable", Level: "ACCOUNT", ParentCode: "2300", Type: models.AccountLiability, NormalBalance: "CR", Statement: "BS", Notes: "Sales tax billed on rent invoices, remitted to KRA"},
	{Code: "2370", Name: "Rent Deposits — Salaam Building", Level: "ACCOUNT", ParentCode: "2300", Type: models.AccountLiability, NormalBalance: "CR", Statement: "BS", Notes: ""},
	{Code: "3000", Name: "EQUITY", Level: "CLASS", ParentCode: "", Type: models.AccountEquity, NormalBalance: "CR", Statement: "BS", Notes: ""},
	{Code: "3100", Name: "Fund Equity", Level: "GROUP", ParentCode: "3000", Type: models.AccountEquity, NormalBalance: "CR", Statement: "BS", Notes: ""},
	{Code: "3110", Name: "Retained Earnings", Level: "ACCOUNT", ParentCode: "3100", Type: models.AccountEquity, NormalBalance: "CR", Statement: "BS", Notes: ""},
	{Code: "3120", Name: "Current Year Net Income", Level: "ACCOUNT", ParentCode: "3100", Type: models.AccountEquity, NormalBalance: "CR", Statement: "BS", Notes: "Closed from income and expense accounts"},
	{Code: "3130", Name: "Profit Allocated to Client Trust Funds", Level: "ACCOUNT", ParentCode: "3100", Type: models.AccountEquity, NormalBalance: "DR", Statement: "BS", Notes: "Each client journal's net profit or loss, carried to the client's trust funds by the journal engine"},
	{Code: "3140", Name: "Opening Balance Equity", Level: "ACCOUNT", ParentCode: "3100", Type: models.AccountEquity, NormalBalance: "CR", Statement: "BS", Notes: "Pivot for opening-balance imports only — must clear to zero across every balanced batch"},
	{Code: "4000", Name: "INCOME", Level: "CLASS", ParentCode: "", Type: models.AccountIncome, NormalBalance: "CR", Statement: "IS", Notes: ""},
	{Code: "4100", Name: "Investment Income", Level: "GROUP", ParentCode: "4000", Type: models.AccountIncome, NormalBalance: "CR", Statement: "IS", Notes: ""},
	{Code: "4110", Name: "Wakala Fixed Deposit Income", Level: "ACCOUNT", ParentCode: "4100", Type: models.AccountIncome, NormalBalance: "CR", Statement: "IS", Notes: "Gross monthly profit"},
	{Code: "4120", Name: "Private Financing Income", Level: "ACCOUNT", ParentCode: "4100", Type: models.AccountIncome, NormalBalance: "CR", Statement: "IS", Notes: ""},
	{Code: "4130", Name: "Rental Income", Level: "ACCOUNT", ParentCode: "4100", Type: models.AccountIncome, NormalBalance: "CR", Statement: "IS", Notes: ""},
	{Code: "4140", Name: "Sukuk Bond Income", Level: "ACCOUNT", ParentCode: "4100", Type: models.AccountIncome, NormalBalance: "CR", Statement: "IS", Notes: ""},
	{Code: "4150", Name: "Unit Trust (Special Fund) Income", Level: "ACCOUNT", ParentCode: "4100", Type: models.AccountIncome, NormalBalance: "CR", Statement: "IS", Notes: ""},
	{Code: "4200", Name: "Other Income", Level: "GROUP", ParentCode: "4000", Type: models.AccountIncome, NormalBalance: "CR", Statement: "IS", Notes: ""},
	{Code: "4210", Name: "Foreign Exchange Gain", Level: "ACCOUNT", ParentCode: "4200", Type: models.AccountIncome, NormalBalance: "CR", Statement: "IS", Notes: "New — workbook converts KES to USD at 129"},
	{Code: "4220", Name: "Other Income", Level: "ACCOUNT", ParentCode: "4200", Type: models.AccountIncome, NormalBalance: "CR", Statement: "IS", Notes: ""},
	{Code: "4230", Name: "Unrealised Valuation Gain / (Loss)", Level: "ACCOUNT", ParentCode: "4200", Type: models.AccountIncome, NormalBalance: "CR", Statement: "IS", Notes: "Revaluation of holdings and investment property"},
	{Code: "4240", Name: "Realised Gain / (Loss) on Investments", Level: "ACCOUNT", ParentCode: "4200", Type: models.AccountIncome, NormalBalance: "CR", Statement: "IS", Notes: "Sale of sukuk, redemption of special funds"},
	{Code: "4800", Name: "SIBK Fee Income (SIBK books)", Level: "GROUP", ParentCode: "4000", Type: models.AccountIncome, NormalBalance: "CR", Statement: "IS", Notes: ""},
	{Code: "4810", Name: "Wakala Fixed Deposit Management fee", Level: "ACCOUNT", ParentCode: "4800", Type: models.AccountIncome, NormalBalance: "CR", Statement: "IS", Notes: "Mirror of 5110 in SIBK books"},
	{Code: "4820", Name: "Private Financing Management fees", Level: "ACCOUNT", ParentCode: "4800", Type: models.AccountIncome, NormalBalance: "CR", Statement: "IS", Notes: "Mirror of 5120 in SIBK books"},
	{Code: "4830", Name: "Rental Management fee", Level: "ACCOUNT", ParentCode: "4800", Type: models.AccountIncome, NormalBalance: "CR", Statement: "IS", Notes: "Mirror of 5130 in SIBK books"},
	{Code: "4840", Name: "Sukuk Bond Management fee", Level: "ACCOUNT", ParentCode: "4800", Type: models.AccountIncome, NormalBalance: "CR", Statement: "IS", Notes: "Mirror of 5140 in SIBK books"},
	{Code: "4850", Name: "Unit Trust (Special Fund) Management fee", Level: "ACCOUNT", ParentCode: "4800", Type: models.AccountIncome, NormalBalance: "CR", Statement: "IS", Notes: "Mirror of 5150 in SIBK books"},
	{Code: "5000", Name: "EXPENSES", Level: "CLASS", ParentCode: "", Type: models.AccountExpense, NormalBalance: "DR", Statement: "IS", Notes: ""},
	{Code: "5100", Name: "Fund Management Costs", Level: "GROUP", ParentCode: "5000", Type: models.AccountExpense, NormalBalance: "DR", Statement: "IS", Notes: ""},
	{Code: "5110", Name: "Wakala Fixed Deposit management fee", Level: "ACCOUNT", ParentCode: "5100", Type: models.AccountExpense, NormalBalance: "DR", Statement: "IS", Notes: "SIBK profit-share"},
	{Code: "5120", Name: "Private Financing management fees", Level: "ACCOUNT", ParentCode: "5100", Type: models.AccountExpense, NormalBalance: "DR", Statement: "IS", Notes: ""},
	{Code: "5130", Name: "Rental management fee", Level: "ACCOUNT", ParentCode: "5100", Type: models.AccountExpense, NormalBalance: "DR", Statement: "IS", Notes: ""},
	{Code: "5140", Name: "Sukuk Bond fee", Level: "ACCOUNT", ParentCode: "5100", Type: models.AccountExpense, NormalBalance: "DR", Statement: "IS", Notes: ""},
	{Code: "5150", Name: "Unit Trust (Special Fund) fee", Level: "ACCOUNT", ParentCode: "5100", Type: models.AccountExpense, NormalBalance: "DR", Statement: "IS", Notes: ""},
	{Code: "5200", Name: "Tax & Custody Charges", Level: "GROUP", ParentCode: "5000", Type: models.AccountExpense, NormalBalance: "DR", Statement: "IS", Notes: ""},
	{Code: "5210", Name: "Withholding Tax — at Source", Level: "ACCOUNT", ParentCode: "5200", Type: models.AccountExpense, NormalBalance: "DR", Statement: "IS", Notes: "First WHT deduction on monthly gross profit"},
	{Code: "5220", Name: "Withholding Tax — Final", Level: "ACCOUNT", ParentCode: "5200", Type: models.AccountExpense, NormalBalance: "DR", Statement: "IS", Notes: "Second WHT deduction on monthly gross profit"},
	{Code: "5230", Name: "Custody Fee", Level: "ACCOUNT", ParentCode: "5200", Type: models.AccountExpense, NormalBalance: "DR", Statement: "IS", Notes: ""},
	{Code: "5300", Name: "Other Expenses", Level: "GROUP", ParentCode: "5000", Type: models.AccountExpense, NormalBalance: "DR", Statement: "IS", Notes: ""},
	{Code: "5310", Name: "Other Expenses", Level: "ACCOUNT", ParentCode: "5300", Type: models.AccountExpense, NormalBalance: "DR", Statement: "IS", Notes: ""},
	{Code: "5320", Name: "Foreign Exchange Loss", Level: "ACCOUNT", ParentCode: "5300", Type: models.AccountExpense, NormalBalance: "DR", Statement: "IS", Notes: "New"},
	{Code: "5330", Name: "Bank Charges", Level: "ACCOUNT", ParentCode: "5300", Type: models.AccountExpense, NormalBalance: "DR", Statement: "IS", Notes: "New"},
	{Code: "5350", Name: "Property Expenses", Level: "ACCOUNT", ParentCode: "5300", Type: models.AccountExpense, NormalBalance: "DR", Statement: "IS", Notes: "Repairs, utilities, rates and other costs of investment property"},
	{Code: "5340", Name: "Private Financing Write-off", Level: "ACCOUNT", ParentCode: "5300", Type: models.AccountExpense, NormalBalance: "DR", Statement: "IS", Notes: "Facility principal charged off as irrecoverable; clears 1250"},
}

// EnsureChartOfAccountsSeeded lays the firm's own chart down the first time
// — never touching a code that already exists, so a deployment the risk
// desk or finance has already customised is left exactly as they made it.
//
// Checked and written as one batch rather than one round trip per code:
// against a managed Postgres instance behind a pooler, where every round
// trip costs what a local one does not, a one-row-at-a-time existence
// check over this whole chart is minutes of boot time it has no business
// costing — and on every boot after the first, where every code already
// exists, that cost buys nothing at all.
func EnsureChartOfAccountsSeeded() {
	var existingCodes []string
	if err := DB.Model(&models.LedgerAccount{}).Pluck("code", &existingCodes).Error; err != nil {
		slog.Error("Could not check which chart-of-accounts codes already exist", "error", err)
		return
	}
	known := make(map[string]bool, len(existingCodes))
	for _, code := range existingCodes {
		known[code] = true
	}

	now := time.Now()
	missing := make([]models.LedgerAccount, 0)
	for _, account := range chartOfAccountsSeed {
		if known[account.Code] {
			continue
		}
		account.IsActive = true
		account.Currency = "MULTI"
		account.CreatedAt = now
		missing = append(missing, account)
	}
	if len(missing) == 0 {
		return
	}
	if err := DB.Create(&missing).Error; err != nil {
		slog.Error("Could not seed the chart of accounts", "error", err)
	}
}

// EnsureNeedsHoldingBackfilled catches up a deployment whose sub-ledger
// accounts (1210, 1220, 1230, 1250, 1260, 1310) were seeded before
// NeedsHolding existed — EnsureChartOfAccountsSeeded never touches a code
// that already exists, so a fresh column needs its own pass rather than
// relying on the seed to carry it onto an already-seeded chart. A no-op once
// every account already agrees with chartOfAccountsSeed's own flag.
func EnsureNeedsHoldingBackfilled() {
	for _, account := range chartOfAccountsSeed {
		if !account.NeedsHolding {
			continue
		}
		if err := DB.Model(&models.LedgerAccount{}).
			Where("code = ? AND needs_holding = ?", account.Code, false).
			Update("needs_holding", true).Error; err != nil {
			slog.Error("Could not backfill needs_holding", "code", account.Code, "error", err)
		}
	}
}

// renamedCustodyFeeAccounts is the exact old name each account carried while
// the custody fee was grossed up with excise duty and VAT, mapped to the
// name chartOfAccountsSeed now carries now that neither is calculated —
// see RenameCustodyFeeAccountsOffVATAndExcise.
var renamedCustodyFeeAccounts = map[string]string{
	"2330": "Custody Fee Payable + VAT & Excise duty on custody fee",
	"5230": "Custody Fee + VAT and Excise duty on custody",
	// Not a custody account, but renamed by the same guarded rule: 3130 now
	// carries every client journal's allocated profit or loss, not only
	// distributions.
	"3130": "Profit Distributions to Clients (Drawings)",
}

// RenameCustodyFeeAccountsOffVATAndExcise relabels the two custody fee
// accounts on a deployment seeded before excise duty and VAT were removed
// from the fixed deposit schedule. EnsureChartOfAccountsSeeded never touches
// a code that already exists, so those accounts kept their old, now
// inaccurate names ("... + VAT & Excise duty ...") until this runs.
//
// Guarded by the exact old name, so it touches nothing finance has already
// renamed by hand through the Chart of Accounts screen — a rename found
// neither old nor new is left alone rather than overwritten, and the
// function is a no-op every boot after the first.
func RenameCustodyFeeAccountsOffVATAndExcise() {
	for code, oldName := range renamedCustodyFeeAccounts {
		newName := ""
		for _, account := range chartOfAccountsSeed {
			if account.Code == code {
				newName = account.Name
				break
			}
		}
		if newName == "" {
			continue
		}
		if err := DB.Model(&models.LedgerAccount{}).
			Where("code = ? AND name = ?", code, oldName).
			Update("name", newName).Error; err != nil {
			slog.Error("Could not rename a custody fee account off VAT and excise",
				"code", code, "error", err)
		}
	}
}

// MigrateLegacyFlatChartOfAccounts carries history posted under the system's
// old, single blended Cash (1000) and Profit Receivable (1100) accounts —
// before the firm's own chart existed — onto the firm's real equivalents.
// Every placement on record when the firm's chart was introduced was Absa,
// USD, so that is where 1000 lands (1140); 1100 was always the profit
// clearing account, which is 1310, Accrued Income, in the real chart.
//
// Guarded three ways: it only runs while something still points at the old
// codes, it insists the chart has already been seeded (so there is
// something to remap onto), and it refuses to guess if any of the legacy
// history is not the single case it knows how to carry forward — a currency
// other than USD — leaving it for a manual look rather than mis-filing it.
func MigrateLegacyFlatChartOfAccounts() {
	const legacyCash = "1000"
	const legacyProfitReceivable = "1100"
	const newCash = "1140"
	const newAccruedIncome = AccAccruedIncome

	var legacyCount int64
	if err := DB.Model(&models.Transaction{}).
		Where("debit_account IN ? OR credit_account IN ?",
			[]string{legacyCash, legacyProfitReceivable}, []string{legacyCash, legacyProfitReceivable}).
		Count(&legacyCount).Error; err != nil {
		slog.Error("Could not check for legacy chart-of-accounts history to migrate", "error", err)
		return
	}

	// Nothing was ever posted under either code — ClearSupersededLegacyChartOfAccounts
	// already dropped any leftover row before the chart below was seeded, so
	// there is nothing here to carry forward.
	if legacyCount == 0 {
		return
	}

	for _, code := range []string{newCash, newAccruedIncome} {
		var count int64
		if err := DB.Model(&models.LedgerAccount{}).Where("code = ?", code).Count(&count).Error; err != nil {
			slog.Error("Could not check the chart of accounts before migrating legacy history", "error", err)
			return
		}
		if count == 0 {
			slog.Error("Legacy chart-of-accounts history is waiting on the firm's own chart being seeded first",
				"missing_code", code)
			return
		}
	}

	var offCurrency int64
	if err := DB.Model(&models.Transaction{}).
		Where("(debit_account = ? OR credit_account = ?) AND currency <> ?", legacyCash, legacyCash, "USD").
		Count(&offCurrency).Error; err != nil {
		slog.Error("Could not check the currency of legacy chart-of-accounts history", "error", err)
		return
	}
	if offCurrency > 0 {
		slog.Error("Legacy cash history is not all USD — skipping the automatic migration; it needs a manual look",
			"non_usd_transactions", offCurrency)
		return
	}

	err := DB.Transaction(func(tx *gorm.DB) error {
		for _, move := range []struct{ from, to string }{{legacyCash, newCash}, {legacyProfitReceivable, newAccruedIncome}} {
			if err := tx.Model(&models.Transaction{}).Where("debit_account = ?", move.from).
				Update("debit_account", move.to).Error; err != nil {
				return err
			}
			if err := tx.Model(&models.Transaction{}).Where("credit_account = ?", move.from).
				Update("credit_account", move.to).Error; err != nil {
				return err
			}
			if err := tx.Model(&models.JournalEntry{}).Where("account_code = ?", move.from).
				Update("account_code", move.to).Error; err != nil {
				return err
			}
		}
		// The old blended accounts are superseded now that nothing points at
		// them — remove them so the chart shows only the real structure.
		return tx.Where("code IN ?", []string{legacyCash, legacyProfitReceivable}).
			Delete(&models.LedgerAccount{}).Error
	})
	if err != nil {
		slog.Error("Could not migrate legacy chart-of-accounts history", "error", err)
		return
	}
	slog.Info("Migrated legacy chart-of-accounts history onto the firm's own chart",
		"cash", newCash, "accrued_income", newAccruedIncome, "transactions", legacyCount)
}

// legacyFlatChartCodes are every code the system's old, flat chart of
// accounts used before the firm's own chart existed. Several of them
// collide with a Class or Group code in the firm's own chart (1000, 1100,
// 1200, 2100, 2200, 3000, 3100, 4100, 5000) or with a leaf the firm's own
// chart defines differently (1150, 1210, 1230, 1250), so
// EnsureChartOfAccountsSeeded would otherwise find the code already taken
// and skip laying its real definition down. 1000 and 1100 carry one more
// wrinkle: where either still carries real history, this sweep leaves it
// alone — the same as it would any other account with history — and
// MigrateLegacyFlatChartOfAccounts carries that history onto the firm's
// real accounts instead, freeing the two codes for cmd/main.go's second
// EnsureChartOfAccountsSeeded call to seed over, in the same boot.
var legacyFlatChartCodes = []string{
	"1000", "1100", "1150", "1200", "1210", "1220", "1230", "1240", "1250",
	"2100", "2200", "3000", "3100", "4000", "4100", "4400", "5000", "5100",
}

// ClearSupersededLegacyChartOfAccounts removes a leftover account from the
// old flat chart wherever the firm's own chart now uses that same code for
// something else — but only one that nothing has ever actually posted
// against. One a deployment has since posted to is left exactly as it is:
// that code simply stays unavailable to the firm's own seed until someone
// resolves it by hand, the same way a hand-customised account always wins
// over the seed.
func ClearSupersededLegacyChartOfAccounts() {
	for _, code := range legacyFlatChartCodes {
		var account models.LedgerAccount
		if err := DB.Where("code = ?", code).First(&account).Error; err != nil {
			continue
		}
		// Already a Class or Group heading — either the firm's own chart's
		// definition already landed here, or something deliberately set it
		// up that way. Either reading says leave it.
		if account.Level == models.AccountLevelClass || account.Level == models.AccountLevelGroup {
			continue
		}

		var journalCount, txnCount int64
		if err := DB.Model(&models.JournalEntry{}).Where("account_code = ?", code).Count(&journalCount).Error; err != nil {
			slog.Error("Could not check a legacy chart-of-accounts entry for history", "code", code, "error", err)
			continue
		}
		if err := DB.Model(&models.Transaction{}).
			Where("debit_account = ? OR credit_account = ?", code, code).
			Count(&txnCount).Error; err != nil {
			slog.Error("Could not check a legacy chart-of-accounts entry for history", "code", code, "error", err)
			continue
		}
		if journalCount > 0 || txnCount > 0 {
			continue
		}

		if err := DB.Where("code = ?", code).Delete(&models.LedgerAccount{}).Error; err != nil {
			slog.Error("Could not clear a superseded legacy chart-of-accounts entry", "code", code, "error", err)
		}
	}
}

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
	Code          string `json:"code"`
	Name          string `json:"name"`
	Type          string `json:"type"`
	Level         string `json:"level"`
	ParentCode    string `json:"parent_code"`
	NormalBalance string `json:"normal_balance"`
	Statement     string `json:"statement"`
	SubLedger     string `json:"sub_ledger"`
	Currency      string `json:"currency"`
	Notes         string `json:"notes"`
}

var validAccountTypes = map[string]bool{
	models.AccountAsset:     true,
	models.AccountLiability: true,
	models.AccountEquity:    true,
	models.AccountIncome:    true,
	models.AccountExpense:   true,
}

var validAccountLevels = map[string]bool{
	models.AccountLevelClass:   true,
	models.AccountLevelGroup:   true,
	models.AccountLevelAccount: true,
}

var validNormalBalances = map[string]bool{
	models.NormalBalanceDebit:  true,
	models.NormalBalanceCredit: true,
}

var validStatements = map[string]bool{
	models.StatementBalanceSheet: true,
	models.StatementIncome:       true,
}

// normaliseAccountFields applies every chart-of-accounts default and
// validity check shared by creating and editing an account: level defaults
// to a postable Account, a Class carries no parent and nothing else may omit
// one, and normal balance / statement fall back to what Type would normally
// imply so a maker is never forced to answer questions the sheet already
// settles for the common case.
func normaliseAccountFields(input *CreateAccountInput, accountType string) error {
	level := strings.ToUpper(strings.TrimSpace(input.Level))
	if level == "" {
		level = models.AccountLevelAccount
	}
	if !validAccountLevels[level] {
		return BadRequest("Level must be CLASS, GROUP or ACCOUNT")
	}
	input.Level = level

	parent := strings.TrimSpace(input.ParentCode)
	if level == models.AccountLevelClass {
		parent = ""
	} else if parent == "" {
		return BadRequest("A Group or Account needs a parent code — the heading it sits under")
	}
	if parent != "" {
		var parentAccount models.LedgerAccount
		if err := DB.Where("code = ?", parent).First(&parentAccount).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return BadRequest("Parent account " + parent + " does not exist")
			}
			return err
		}
		if parentAccount.Postable() {
			return BadRequest("Parent account " + parent + " is itself postable and cannot hold child accounts")
		}
	}
	input.ParentCode = parent

	normal := strings.ToUpper(strings.TrimSpace(input.NormalBalance))
	if normal == "" {
		if accountType == models.AccountLiability || accountType == models.AccountEquity || accountType == models.AccountIncome {
			normal = models.NormalBalanceCredit
		} else {
			normal = models.NormalBalanceDebit
		}
	}
	if !validNormalBalances[normal] {
		return BadRequest("Normal balance must be DR or CR")
	}
	input.NormalBalance = normal

	statement := strings.ToUpper(strings.TrimSpace(input.Statement))
	if statement == "" {
		if accountType == models.AccountIncome || accountType == models.AccountExpense {
			statement = models.StatementIncome
		} else {
			statement = models.StatementBalanceSheet
		}
	}
	if !validStatements[statement] {
		return BadRequest("Statement must be BS or IS")
	}
	input.Statement = statement

	return nil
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
	if err := normaliseAccountFields(&input, accountType); err != nil {
		return nil, err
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
		Code:          code,
		Name:          strings.TrimSpace(input.Name),
		Type:          accountType,
		Level:         input.Level,
		ParentCode:    input.ParentCode,
		NormalBalance: input.NormalBalance,
		Statement:     input.Statement,
		SubLedger:     strings.TrimSpace(input.SubLedger),
		Currency:      currency,
		Notes:         strings.TrimSpace(input.Notes),
		IsActive:      true,
		CreatedAt:     time.Now(),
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
type UpdateAccountInput = CreateAccountInput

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
	if err := normaliseAccountFields(&input, accountType); err != nil {
		return nil, err
	}
	// An account cannot become its own ancestor.
	if input.ParentCode == code {
		return nil, BadRequest("An account cannot be its own parent")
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
	account.Level = input.Level
	account.ParentCode = input.ParentCode
	account.NormalBalance = input.NormalBalance
	account.Statement = input.Statement
	account.SubLedger = strings.TrimSpace(input.SubLedger)
	account.Currency = currency
	account.Notes = strings.TrimSpace(input.Notes)

	if err := DB.Model(&models.LedgerAccount{}).Where("code = ?", code).
		Updates(map[string]any{
			"name":           account.Name,
			"type":           account.Type,
			"level":          account.Level,
			"parent_code":    account.ParentCode,
			"normal_balance": account.NormalBalance,
			"statement":      account.Statement,
			"sub_ledger":     account.SubLedger,
			"currency":       account.Currency,
			"notes":          account.Notes,
		}).Error; err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleAccounting, "Updated ledger account", account.Code,
		fmt.Sprintf("%s -> %s", previousName, account.Name))
	return &account, nil
}

// postingRuleAccounts is every static code the posting engine addresses by
// name — the Acc* constants above, read off postingRules and
// investmentAccount's own switch rather than restated, so a new posting rule
// can never silently leave its account deletable. The dynamic ones (Cash,
// Client Trust Funds) are not constants at all, so they have nothing to list
// here — DeleteLedgerAccount's own Level check protects their group headings
// instead, and a client's own trust-funds account is protected the ordinary
// way, by carrying real history the moment it is provisioned.
func postingRuleAccounts() map[string]bool {
	codes := map[string]bool{
		AccCashBOAKES: true, AccCashBOAUSD: true, AccCashAbsaKES: true,
		AccCashAbsaUSD: true, AccCashHouse: true,
		AccAccruedIncome: true, AccReceivables: true,
		AccSukuk: true, AccProperty: true, AccFixedDeposits: true, AccFixedDepositsBOA: true,
		AccPrivateFinancing: true, AccSpecialFunds: true, AccOtherInvestments: true,
		AccPayables: true, AccRetainedEarnings: true, AccRentalIncome: true,
		// AccOperatingExpenses and AccPropertyExpenses are the same code
		// (5310, Other Expenses) — one entry covers both.
		AccFeeIncome: true, AccOperatingExpenses: true,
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

	if !account.Postable() {
		var childCount int64
		if err := DB.Model(&models.LedgerAccount{}).Where("parent_code = ?", code).Count(&childCount).Error; err != nil {
			return err
		}
		if childCount > 0 {
			return Conflict("This is a heading with accounts still under it and cannot be deleted")
		}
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
	transaction.Source = sourceForTxnType(txnType)

	if err := DB.Transaction(func(tx *gorm.DB) error {
		return captureSinglePairTx(tx, actor.ID, &transaction)
	}); err != nil {
		return nil, err
	}

	outcome := "awaiting posting"
	if transaction.Status == models.TxnPosted {
		outcome = "posted (maker-checker is off)"
	}
	RecordAudit(actor, AuditModuleAccounting, "Captured "+strings.ToLower(txnType)+" transaction",
		transaction.Reference,
		fmt.Sprintf("%s %s %s", transaction.Currency, plainAmount(transaction.Amount), outcome))

	return &transaction, nil
}

// captureSinglePairTx records a one-debit-one-credit capture as a pending
// journal: its two lines worked out from the header, client cash checked
// against posted and pending outflows, and posted at once when maker-checker
// is off.
func captureSinglePairTx(tx *gorm.DB, makerID int64, transaction *models.Transaction) error {
	lines, err := legacyJournalLines(tx, transaction)
	if err != nil {
		return err
	}
	transaction.ProposedLines = lines
	if err := assertJournalDateOpen(normaliseDate(transaction.TxnDate)); err != nil {
		return err
	}
	if err := applyCashCheck(tx, transaction, lines, true); err != nil {
		return err
	}
	if err := tx.Create(transaction).Error; err != nil {
		return err
	}
	if !makerCheckerEnabledTx(tx) {
		return postJournalTx(tx, makerID, transaction, false)
	}
	return nil
}

// sourceForTxnType is the module a manual capture of a given type belongs to.
func sourceForTxnType(txnType string) string {
	switch txnType {
	case models.TxnTypeJournal:
		return JournalSourceManual
	case models.TxnTypeInvestment, models.TxnTypeProfit, models.TxnTypeProfitReceived:
		return JournalSourceInvestment
	default:
		return JournalSourceClientFunds
	}
}

// UpdateTransaction corrects a capture that has not been posted yet.
//
// Only while it is pending, and only by the maker who captured it. Once a
// checker has posted it the entry is in the ledger and the ledger is never
// rewritten — a posted entry is corrected by reversing it, which leaves both
// the original and the contra on record. And a capture is the maker's own: a
// checker who could edit what they are about to approve would be both halves
// of the separation the posting rule exists to enforce.
//
// Everything is re-derived from the input rather than patched field by field,
// so an edit that changes the type or the portfolio cannot leave the accounts
// or the counter-portfolio of the old one behind.
func UpdateTransaction(actor *models.User, transactionID string, input CreateTransactionInput) (*models.Transaction, error) {
	existing, err := loadTransaction(transactionID)
	if err != nil {
		return nil, err
	}

	switch existing.Status {
	case models.TxnPosted:
		return nil, Conflict("This transaction has been posted to the ledger. Reverse it instead; a posted entry is never edited.")
	case models.TxnReversed:
		return nil, Conflict("This transaction has been reversed, so it can no longer be edited")
	case models.TxnRejected:
		return nil, Conflict("This transaction was rejected, so it can no longer be edited; capture it again")
	}
	if existing.MakerID != actor.ID {
		return nil, Forbidden("Only whoever captured this transaction can edit it")
	}
	if len(existing.ProposedLines) > 2 {
		return nil, Conflict("This is a multi-line journal; edit it from the journal screen")
	}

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

	updated := models.Transaction{
		ID:          existing.ID,
		TxnType:     txnType,
		TxnDate:     txnDate,
		Currency:    currency,
		Amount:      input.Amount,
		FXRate:      fxRate,
		BaseAmount:  round2(input.Amount * fxRate),
		Narration:   strings.TrimSpace(input.Narration),
		DocumentURL: strings.TrimSpace(input.DocumentURL),
		Status:      existing.Status,
		MakerID:     existing.MakerID,
		CreatedAt:   existing.CreatedAt,
	}

	if err := attachPortfolio(&updated, txnType, input); err != nil {
		return nil, err
	}
	if err := attachOrder(&updated, input.OrderID); err != nil {
		return nil, err
	}
	if err := resolveAccounts(&updated, txnType, rule, input); err != nil {
		return nil, err
	}

	// The reference is what the capture is known by; a blank one on the way
	// in keeps the reference it already carries rather than minting another.
	updated.Reference = strings.TrimSpace(input.Reference)
	if updated.Reference == "" {
		updated.Reference = existing.Reference
	}
	updated.Source = existing.Source
	if updated.Source == "" {
		updated.Source = sourceForTxnType(txnType)
	}

	if err := DB.Transaction(func(tx *gorm.DB) error {
		lines, err := legacyJournalLines(tx, &updated)
		if err != nil {
			return err
		}
		updated.ProposedLines = lines
		if err := assertJournalDateOpen(txnDate); err != nil {
			return err
		}
		if err := applyCashCheck(tx, &updated, lines, true); err != nil {
			return err
		}
		return tx.Save(&updated).Error
	}); err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleAccounting, "Edited pending transaction", updated.Reference,
		fmt.Sprintf("Was %s %s Dr %s / Cr %s; now %s %s Dr %s / Cr %s",
			existing.Currency, plainAmount(existing.Amount), existing.DebitAccount, existing.CreditAccount,
			updated.Currency, plainAmount(updated.Amount), updated.DebitAccount, updated.CreditAccount))

	return &updated, nil
}

// DeleteTransaction discards a capture that was raised in error.
//
// The same two gates as editing, for the same reasons: only while pending,
// and only by the maker who raised it. A pending capture has no journal
// entries behind it — those are written when a checker posts — so discarding
// one leaves nothing stranded in the ledger. A posted entry is reversed
// instead, which keeps both the original and the contra on record.
func DeleteTransaction(actor *models.User, transactionID string) error {
	transaction, err := loadTransaction(transactionID)
	if err != nil {
		return err
	}

	switch transaction.Status {
	case models.TxnPosted:
		return Conflict("This transaction has been posted to the ledger. Reverse it instead; a posted entry is never deleted.")
	case models.TxnReversed:
		return Conflict("This transaction has been reversed, so there is nothing left to delete")
	}
	if transaction.MakerID != actor.ID {
		return Forbidden("Only whoever captured this transaction can delete it")
	}

	if err := DB.Delete(&models.Transaction{}, "id = ?", transaction.ID).Error; err != nil {
		return err
	}

	RecordAudit(actor, AuditModuleAccounting, "Deleted pending transaction", transaction.Reference,
		fmt.Sprintf("%s %s Dr %s / Cr %s, discarded before posting",
			transaction.Currency, plainAmount(transaction.Amount),
			transaction.DebitAccount, transaction.CreditAccount))

	return nil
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

// resolveAccounts settles the debit and credit sides. A journal names both;
// an investment's debit comes from the asset class (and, for a Wakala Fixed
// Deposit, the placement bank); Cash and Client Trust Funds resolve
// dynamically by custodian/currency and by client; everything else is fixed
// by its posting rule.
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
		if isFixedDepositClass(input.AssetClass) && transaction.PortfolioID != nil {
			if portfolio, perr := GetPortfolio(*transaction.PortfolioID); perr == nil &&
				strings.Contains(strings.ToLower(portfolio.Custodian), "boa") {
				debit = AccFixedDepositsBOA
			}
		}
		if override := strings.TrimSpace(input.DebitAccount); override != "" {
			debit = override
		}
	}

	if debit == dynamicCashSentinel || credit == dynamicCashSentinel {
		if transaction.PortfolioID == nil {
			return BadRequest("A portfolio is required to resolve which custody cash account this posts to")
		}
		portfolio, err := GetPortfolio(*transaction.PortfolioID)
		if err != nil {
			return err
		}
		cashCode, err := cashAccountFor(portfolio.Custodian, transaction.Currency)
		if err != nil {
			return err
		}
		if debit == dynamicCashSentinel {
			debit = cashCode
		}
		if credit == dynamicCashSentinel {
			credit = cashCode
		}
	}

	if debit == dynamicClientFundsSentinel {
		code, err := clientFundsAccount(stringValue(transaction.ClientID))
		if err != nil {
			return err
		}
		debit = code
	}
	if credit == dynamicClientFundsSentinel {
		// The receiving side of a transfer belongs to whichever client the
		// counter-portfolio is for — not necessarily the one making it.
		creditClientID := stringValue(transaction.ClientID)
		if txnType == models.TxnTypeTransfer {
			counter, err := GetPortfolio(stringValue(transaction.CounterPortfolioID))
			if err != nil {
				return err
			}
			creditClientID = counter.ClientID
		}
		code, err := clientFundsAccount(creditClientID)
		if err != nil {
			return err
		}
		credit = code
	}

	// A transfer is the one movement that legitimately posts an account
	// against itself — when both portfolios belong to the same client.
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

// stringValue reads a nullable string field, empty where it is nil.
func stringValue(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func requireAccount(code string) error {
	var account models.LedgerAccount
	err := DB.Where("code = ? AND is_active = ?", code, true).First(&account).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return BadRequest("Ledger account " + code +
			" is not set up. Add it to the chart of accounts before posting.")
	}
	if err != nil {
		return err
	}
	if !account.Postable() {
		return BadRequest("Ledger account " + code +
			" is a heading (" + account.Level + ") in the chart of accounts, not a postable account.")
	}
	return nil
}

// PostTransaction is the checker's action: the journal engine's approval,
// which writes the lines in the same database transaction that flips the
// status, so a posted transaction can never exist without its journal
// entries.
func PostTransaction(actor *models.User, transactionID string) (*models.Transaction, error) {
	return ApproveJournal(actor, transactionID)
}

// ReverseTransaction raises the reversal of a posted transaction. It is a
// journal like any other: it waits for a checker while maker-checker is on,
// and the original is marked REVERSED once it posts.
func ReverseTransaction(actor *models.User, transactionID, reason, date string) (*models.Transaction, error) {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		original, err := loadTransaction(transactionID)
		if err != nil {
			return nil, err
		}
		reason = "Reversal of " + original.Reference
	}
	return ReverseJournal(actor, transactionID, reason, date)
}

// reverseTransactionTx backs a posted transaction out at once, inside a
// caller's own transaction — for an undo (a rollover's, say) that has to land
// all together or not at all. Dated today.
func reverseTransactionTx(tx *gorm.DB, actor *models.User, original *models.Transaction, reason string) (*models.Transaction, error) {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		reason = "Reversal of " + original.Reference
	}
	return reverseJournalTx(tx, actor.ID, original, reason, "", true)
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

	portfolio, err := GetPortfolio(portfolioID)
	if err != nil {
		return err
	}
	cashAccount, err := cashAccountFor(portfolio.Custodian, currency)
	if err != nil {
		return err
	}
	if err := requireAccount(cashAccount); err != nil {
		return err
	}
	if err := requireAccount(AccAccruedIncome); err != nil {
		return err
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
		DebitAccount:  cashAccount,
		CreditAccount: AccAccruedIncome,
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

// recordPrincipalRepaidJournal posts principal coming back on a financing
// facility: cash into custody against the facility's own receivable. Not
// income and never on the income statement — the money was always the
// fund's, it was only out on loan, so this clears what the disbursement
// capitalised rather than recognising anything.
//
// Run inside the caller's own transaction. A zero or negative amount posts
// nothing and is not an error.
func recordPrincipalRepaidJournal(tx *gorm.DB, actorID int64, order models.Order, clientID, date string,
	amount float64, narration string) error {

	if round2(amount) <= 0 {
		return nil
	}

	currency := strings.ToUpper(strings.TrimSpace(order.Currency))
	if currency == "" {
		currency = baseCurrency
	}
	fxRate := 1.0
	if currency != baseCurrency {
		rate, err := holdingExchangeRate(currency, date)
		if err != nil {
			return err
		}
		fxRate = rate
	}

	portfolio, err := GetPortfolio(order.PortfolioID)
	if err != nil {
		return err
	}
	cashAccount, err := cashAccountFor(portfolio.Custodian, currency)
	if err != nil {
		return err
	}
	receivable := investmentAccount(order.AssetClass)
	if err := requireAccount(cashAccount); err != nil {
		return err
	}
	if err := requireAccount(receivable); err != nil {
		return err
	}

	now := time.Now()
	txn := &models.Transaction{
		ID:            uuid.NewString(),
		Reference:     generateReference(models.TxnTypeJournal),
		TxnType:       models.TxnTypeJournal,
		TxnDate:       date,
		PortfolioID:   &order.PortfolioID,
		ClientID:      &clientID,
		OrderID:       &order.ID,
		Currency:      currency,
		Amount:        round2(amount),
		FXRate:        fxRate,
		BaseAmount:    round2(amount * fxRate),
		DebitAccount:  cashAccount,
		CreditAccount: receivable,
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

// writeOffFacility charges what is still owing on a facility off as
// irrecoverable, clearing its receivable. No cash moves and no profit is
// recognised: the point of a write-off is that neither ever will.
//
// Run inside the caller's own transaction.
func writeOffFacility(tx *gorm.DB, actor *models.User, order models.Order, clientID, date string,
	outstanding float64) error {

	if round2(outstanding) <= 0 {
		return nil
	}

	narration := fmt.Sprintf("Facility written off as irrecoverable — %s", placementLabel(order))
	legs := []accrualLeg{{
		Debit:  AccPrivateFinancingWriteOff,
		Credit: investmentAccount(order.AssetClass),
		Amount: round2(outstanding),
		Detail: narration,
	}}
	_, err := postAccrualLegsOnly(tx, actor.ID, order.PortfolioID, clientID, order.ID,
		date, order.Currency, legs)
	return err
}

func nextEntryNo(tx *gorm.DB) (string, error) {
	// A sequence rather than a count of the numbers already used: two
	// postings at the same moment would count the same total and share a
	// number, and the general ledger groups a journal's lines by it.
	var next int64
	if err := tx.Raw(`SELECT nextval('journal_entry_no_seq')`).Scan(&next).Error; err != nil {
		return "", err
	}
	return fmt.Sprintf("JE-%04d", next), nil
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
		models.TxnTypeOpeningBalance: "OBL",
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
	rounded := math.Round(value*100) / 100
	// Negating a zero leaves negative zero, which renders as "-0.00" and
	// reads as an error on a statement — a reader seeing it on an account
	// with no entries reasonably assumes something is broken. Every income
	// row on the profit and loss is negated (income is a credit balance), so
	// an untouched account hits this on every report.
	if rounded == 0 {
		return 0
	}
	return rounded
}
