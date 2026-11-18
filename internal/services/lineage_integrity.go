package services

// Lineage integrity: whether every figure on the books can still be traced
// back to the transaction that made it.
//
// The drill-down (BuildDrilldown) answers "what is this figure made of" for
// a figure that *has* a lineage. This answers the question before it: is
// there anything on the books whose lineage is broken — a posting the
// statements still net but whose transaction is gone, a transaction that
// never reached the ledger at all, a leg against an account the chart does
// not define, a reference pointing at a record that no longer exists.
//
// None of these are hypothetical. The ledger is written as a strict pair
// (see writeJournalPair) and nothing here deletes a transaction out from
// under its legs on purpose, but a transaction *can* be removed while its
// journal entries stand — which is why the cash statement and the drill-down
// both carry explicit handling for a leg whose transaction has gone. That
// handling keeps the totals honest; it does not make the break visible.
// This does.
//
// Read-only. It reports; it never repairs. A broken lineage is a finding for
// whoever owns the books to decide on, not something to quietly rewrite —
// the same reasoning ledger_backfill.go applies to a legacy order it cannot
// honestly represent.

import (
	"fmt"
	"time"

	"gorm.io/gorm"
)

// The kinds of break this looks for. Each names what is wrong with the
// lineage rather than which table it was found in, since the point is what
// a reader can no longer trace.
const (
	LineageOrphanedLeg       = "ORPHANED_JOURNAL_LEG"
	LineageUnbookedTxn       = "TRANSACTION_NOT_IN_LEDGER"
	LineageUnbalancedTxn     = "TRANSACTION_DOES_NOT_BALANCE"
	LineageUnknownAccount    = "POSTING_TO_UNKNOWN_ACCOUNT"
	LineageDanglingOrder     = "REFERENCES_MISSING_ORDER"
	LineageDanglingPortfolio = "REFERENCES_MISSING_PORTFOLIO"
	LineageDanglingClient    = "REFERENCES_MISSING_CLIENT"
)

// maxLineageIssuesPerKind caps one kind of finding, so a badly broken book
// reports that it is badly broken without returning the whole ledger. The
// count is always the true one; only the listing is capped.
const maxLineageIssuesPerKind = 100

// LineageIssue is one figure that cannot account for itself.
type LineageIssue struct {
	Kind string `json:"kind"`
	// What a person needs to find it: the entry number or the transaction
	// reference, whichever names the broken thing.
	Reference string  `json:"reference,omitempty"`
	ID        string  `json:"id,omitempty"`
	Date      string  `json:"date,omitempty"`
	Account   string  `json:"account,omitempty"`
	Amount    float64 `json:"amount,omitempty"`
	// What is broken, in a sentence, so the finding reads without the
	// reader having to know the schema.
	Detail string `json:"detail"`
}

// LineageCheck is one check's own result, listed whether or not it found
// anything: a check that found nothing is evidence, and omitting it would
// leave a reader unable to tell "clean" from "never looked".
type LineageCheck struct {
	Kind    string `json:"kind"`
	Checked int64  `json:"checked"`
	Found   int64  `json:"found"`
	// True where Found exceeds what Issues lists for this kind.
	Capped bool `json:"capped"`
}

// LineageIntegrityReport is what one run found.
type LineageIntegrityReport struct {
	RanAt  time.Time      `json:"ran_at"`
	Checks []LineageCheck `json:"checks"`
	Issues []LineageIssue `json:"issues"`
	// The total across every check, which is not len(Issues) once a kind
	// has been capped.
	IssueCount int64 `json:"issue_count"`
	// True only when every check ran and none found anything.
	Clean bool `json:"clean"`
}

// BuildLineageIntegrityReport runs every lineage check over the books.
//
// Each check is its own query rather than one joined sweep: they look for
// different breaks, a failure in one should not cost the others, and the
// counts are what tell a reader whether a clean result means clean or means
// the check never reached anything.
func BuildLineageIntegrityReport() (*LineageIntegrityReport, error) {
	report := &LineageIntegrityReport{RanAt: time.Now(), Issues: []LineageIssue{}}

	add := func(check LineageCheck, issues []LineageIssue) {
		check.Capped = check.Found > int64(len(issues))
		report.Checks = append(report.Checks, check)
		report.IssueCount += check.Found
		report.Issues = append(report.Issues, issues...)
	}

	orphans, checked, found, err := lineageOrphanedLegs()
	if err != nil {
		return nil, err
	}
	add(LineageCheck{Kind: LineageOrphanedLeg, Checked: checked, Found: found}, orphans)

	unbooked, checked, found, err := lineageUnbookedTransactions()
	if err != nil {
		return nil, err
	}
	add(LineageCheck{Kind: LineageUnbookedTxn, Checked: checked, Found: found}, unbooked)

	unbalanced, checked, found, err := lineageUnbalancedTransactions()
	if err != nil {
		return nil, err
	}
	add(LineageCheck{Kind: LineageUnbalancedTxn, Checked: checked, Found: found}, unbalanced)

	unknown, checked, found, err := lineageUnknownAccounts()
	if err != nil {
		return nil, err
	}
	add(LineageCheck{Kind: LineageUnknownAccount, Checked: checked, Found: found}, unknown)

	for _, dangling := range []struct {
		kind   string
		column string
		table  string
		key    string
		label  string
	}{
		{LineageDanglingOrder, "order_id", "orders", "id", "placement"},
		{LineageDanglingPortfolio, "portfolio_id", "portfolios", "id", "portfolio"},
		{LineageDanglingClient, "client_id", "client_profiles", "client_id", "client"},
	} {
		issues, checked, found, err := lineageDanglingReference(
			dangling.kind, dangling.column, dangling.table, dangling.key, dangling.label)
		if err != nil {
			return nil, err
		}
		add(LineageCheck{Kind: dangling.kind, Checked: checked, Found: found}, issues)
	}

	report.Clean = report.IssueCount == 0
	return report, nil
}

// lineageOrphanedLegs finds postings the statements still net but whose
// transaction is gone — a figure in the trial balance with nothing behind
// it. The most serious break here, because the figure still counts.
func lineageOrphanedLegs() ([]LineageIssue, int64, int64, error) {
	var checked int64
	if err := DB.Table("journal_entries").Count(&checked).Error; err != nil {
		return nil, 0, 0, err
	}

	// A fresh builder per use: a *gorm.DB carries the clauses already added
	// to it, so counting and then selecting from the same one would run the
	// second query with the first one's state still on it.
	base := func() *gorm.DB {
		return DB.Table("journal_entries").
			Joins("LEFT JOIN transactions ON transactions.id = journal_entries.transaction_id").
			Where("transactions.id IS NULL")
	}

	var found int64
	if err := base().Count(&found).Error; err != nil {
		return nil, checked, 0, err
	}

	var rows []struct {
		ID          string  `gorm:"column:id"`
		EntryNo     string  `gorm:"column:entry_no"`
		EntryDate   string  `gorm:"column:entry_date"`
		AccountCode string  `gorm:"column:account_code"`
		Amount      float64 `gorm:"column:amount"`
	}
	if err := base().
		Select("journal_entries.id, journal_entries.entry_no, journal_entries.entry_date, " +
			"journal_entries.account_code, journal_entries.amount").
		Order("journal_entries.entry_date DESC").
		Limit(maxLineageIssuesPerKind).Scan(&rows).Error; err != nil {
		return nil, checked, found, err
	}

	issues := make([]LineageIssue, 0, len(rows))
	for _, row := range rows {
		issues = append(issues, LineageIssue{
			Kind: LineageOrphanedLeg, Reference: row.EntryNo, ID: row.ID,
			Date: normaliseDate(row.EntryDate), Account: row.AccountCode, Amount: round2(row.Amount),
			Detail: "The transaction this posting was written by no longer exists, so the figure it " +
				"still contributes to the statements cannot be traced to anything.",
		})
	}
	return issues, checked, found, nil
}

// lineageUnbookedTransactions finds posted transactions that never reached
// the journal — money recorded as settled with nothing in the ledger to
// show for it, which is the mirror image of an orphaned leg.
func lineageUnbookedTransactions() ([]LineageIssue, int64, int64, error) {
	var checked int64
	if err := DB.Table("transactions").Where("status = ?", "POSTED").
		Count(&checked).Error; err != nil {
		return nil, 0, 0, err
	}

	base := func() *gorm.DB {
		return DB.Table("transactions").
			Joins("LEFT JOIN journal_entries ON journal_entries.transaction_id = transactions.id").
			Where("transactions.status = ? AND journal_entries.id IS NULL", "POSTED")
	}

	var found int64
	if err := base().Count(&found).Error; err != nil {
		return nil, checked, 0, err
	}

	var rows []struct {
		ID        string  `gorm:"column:id"`
		Reference string  `gorm:"column:reference"`
		TxnDate   string  `gorm:"column:txn_date"`
		Amount    float64 `gorm:"column:base_amount"`
	}
	if err := base().
		Select("transactions.id, transactions.reference, transactions.txn_date, transactions.base_amount").
		Order("transactions.txn_date DESC").
		Limit(maxLineageIssuesPerKind).Scan(&rows).Error; err != nil {
		return nil, checked, found, err
	}

	issues := make([]LineageIssue, 0, len(rows))
	for _, row := range rows {
		issues = append(issues, LineageIssue{
			Kind: LineageUnbookedTxn, Reference: row.Reference, ID: row.ID,
			Date: normaliseDate(row.TxnDate), Amount: round2(row.Amount),
			Detail: "Marked posted, but no journal entry was ever written for it — the statements " +
				"do not carry this money at all.",
		})
	}
	return issues, checked, found, nil
}

// lineageUnbalancedTransactions finds transactions whose own legs do not
// agree. Every posting is written as a strict debit-and-credit pair (see
// writeJournalPair), so a transaction whose sides differ has had something
// happen to it since.
func lineageUnbalancedTransactions() ([]LineageIssue, int64, int64, error) {
	var checked int64
	if err := DB.Table("journal_entries").
		Distinct("transaction_id").Count(&checked).Error; err != nil {
		return nil, 0, 0, err
	}

	var rows []struct {
		TransactionID string  `gorm:"column:transaction_id"`
		Debit         float64 `gorm:"column:debit"`
		Credit        float64 `gorm:"column:credit"`
	}
	// Rounded to the cent before comparing: the ledger stores money to two
	// places and a float sum of equal pairs can still differ in the noise
	// below that, which would report every transaction on the book.
	if err := DB.Table("journal_entries").
		Select("transaction_id, " +
			"round(sum(case when side = 'DEBIT' then amount else 0 end)::numeric, 2) AS debit, " +
			"round(sum(case when side = 'CREDIT' then amount else 0 end)::numeric, 2) AS credit").
		Group("transaction_id").
		Having("round(sum(case when side = 'DEBIT' then amount else 0 end)::numeric, 2) <> " +
			"round(sum(case when side = 'CREDIT' then amount else 0 end)::numeric, 2)").
		Scan(&rows).Error; err != nil {
		return nil, checked, 0, err
	}

	found := int64(len(rows))
	if len(rows) > maxLineageIssuesPerKind {
		rows = rows[:maxLineageIssuesPerKind]
	}
	issues := make([]LineageIssue, 0, len(rows))
	for _, row := range rows {
		issues = append(issues, LineageIssue{
			Kind: LineageUnbalancedTxn, ID: row.TransactionID,
			Amount: round2(row.Debit - row.Credit),
			Detail: fmt.Sprintf("Its legs do not agree: %.2f debited against %.2f credited. "+
				"Every posting is written as a matching pair, so one side has been changed or removed since.",
				row.Debit, row.Credit),
		})
	}
	return issues, checked, found, nil
}

// lineageUnknownAccounts finds postings against an account the chart does
// not define. The trial balance groups by account, so a posting to an
// account that is not there lands in a row nothing explains.
func lineageUnknownAccounts() ([]LineageIssue, int64, int64, error) {
	var checked int64
	if err := DB.Table("journal_entries").Count(&checked).Error; err != nil {
		return nil, 0, 0, err
	}

	base := func() *gorm.DB {
		return DB.Table("journal_entries").
			Joins("LEFT JOIN ledger_accounts ON ledger_accounts.code = journal_entries.account_code").
			Where("ledger_accounts.code IS NULL")
	}

	var found int64
	if err := base().Count(&found).Error; err != nil {
		return nil, checked, 0, err
	}

	var rows []struct {
		ID          string  `gorm:"column:id"`
		EntryNo     string  `gorm:"column:entry_no"`
		EntryDate   string  `gorm:"column:entry_date"`
		AccountCode string  `gorm:"column:account_code"`
		Amount      float64 `gorm:"column:amount"`
	}
	if err := base().
		Select("journal_entries.id, journal_entries.entry_no, journal_entries.entry_date, " +
			"journal_entries.account_code, journal_entries.amount").
		Order("journal_entries.entry_date DESC").
		Limit(maxLineageIssuesPerKind).Scan(&rows).Error; err != nil {
		return nil, checked, found, err
	}

	issues := make([]LineageIssue, 0, len(rows))
	for _, row := range rows {
		issues = append(issues, LineageIssue{
			Kind: LineageUnknownAccount, Reference: row.EntryNo, ID: row.ID,
			Date: normaliseDate(row.EntryDate), Account: row.AccountCode, Amount: round2(row.Amount),
			Detail: "Posted to account " + row.AccountCode + ", which the chart of accounts does not define.",
		})
	}
	return issues, checked, found, nil
}

// lineageDanglingReference finds transactions pointing at a record that is
// no longer there — a posting that still names the placement, portfolio or
// client it was raised for, where that thing has since gone. The money is
// traceable to the transaction; the context the drill-down reads is not.
func lineageDanglingReference(kind, column, table, key, label string) ([]LineageIssue, int64, int64, error) {
	var checked int64
	if err := DB.Table("transactions").
		Where(column + " IS NOT NULL AND " + column + " <> ''").
		Count(&checked).Error; err != nil {
		return nil, 0, 0, err
	}

	base := func() *gorm.DB {
		return DB.Table("transactions").
			Joins(fmt.Sprintf("LEFT JOIN %s ON %s.%s = transactions.%s", table, table, key, column)).
			Where(fmt.Sprintf("transactions.%s IS NOT NULL AND transactions.%s <> '' AND %s.%s IS NULL",
				column, column, table, key))
	}

	var found int64
	if err := base().Count(&found).Error; err != nil {
		return nil, checked, 0, err
	}

	var rows []struct {
		ID        string  `gorm:"column:id"`
		Reference string  `gorm:"column:reference"`
		TxnDate   string  `gorm:"column:txn_date"`
		Missing   string  `gorm:"column:missing"`
		Amount    float64 `gorm:"column:base_amount"`
	}
	if err := base().
		Select(fmt.Sprintf("transactions.id, transactions.reference, transactions.txn_date, "+
			"transactions.base_amount, transactions.%s AS missing", column)).
		Order("transactions.txn_date DESC").
		Limit(maxLineageIssuesPerKind).Scan(&rows).Error; err != nil {
		return nil, checked, found, err
	}

	issues := make([]LineageIssue, 0, len(rows))
	for _, row := range rows {
		issues = append(issues, LineageIssue{
			Kind: kind, Reference: row.Reference, ID: row.ID,
			Date: normaliseDate(row.TxnDate), Amount: round2(row.Amount),
			Detail: fmt.Sprintf("Raised against %s %s, which no longer exists — the posting stands, "+
				"but what it was for cannot be read back.", label, row.Missing),
		})
	}
	return issues, checked, found, nil
}
