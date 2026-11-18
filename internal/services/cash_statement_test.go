package services

import (
	"testing"

	"fundmanagementbackend/internal/models"
)

// A cash statement is read by a desk against the custodian's own, so its
// arithmetic is pinned here against one: ABSA's USD custody statement for
// Salaam Investment Bank, 01 Jan 2026 to 01 Jun 2026 — opening 10,710.53,
// forty-four postings of Wakala profit received, custody fees, two Mansa X
// placements, a transfer to the firm's own account and a fixed deposit
// redemption, closing 132,479.14. Every running balance below is the bank's
// own.

// leg is a shorthand for one journal entry leg in the fixture below — only
// the fields buildCashStatementLines actually reads.
func leg(date, entryNo string, side string, amount float64) models.JournalEntry {
	return models.JournalEntry{
		EntryDate:     date,
		EntryNo:       entryNo,
		TransactionID: entryNo, // stands in; the fixture carries no categories
		Side:          side,
		Amount:        amount,
	}
}

// absaStatementLegs reproduces the custodian's own statement leg by leg — an
// opening balance posting dated before the window, then every movement on
// it. "In" (credit on the statement, a debit in our books — money raising
// the asset) and "out" (the reverse) follow the statement's own column.
func absaStatementLegs() []models.JournalEntry {
	in := func(date, entryNo string, amount float64) models.JournalEntry {
		return leg(date, entryNo, models.SideDebit, amount)
	}
	out := func(date, entryNo string, amount float64) models.JournalEntry {
		return leg(date, entryNo, models.SideCredit, amount)
	}
	return []models.JournalEntry{
		// The balance brought forward into the statement's own window.
		in("2025-12-20", "OPEN", 10_710.53),

		in("2026-01-05", "8381", 3_010.42),
		in("2026-01-05", "8382", 3_010.42),
		in("2026-01-05", "8383", 3_010.42),
		in("2026-01-05", "8384", 3_010.42),
		in("2026-01-05", "8385", 3_010.42),
		in("2026-01-05", "8386", 1_028.91),
		in("2026-01-05", "8387", 327.79),
		out("2026-01-21", "8987", 636.17),

		in("2026-02-02", "9359", 3_010.42),
		in("2026-02-02", "9360", 3_010.42),
		in("2026-02-02", "9361", 3_010.42),
		in("2026-02-02", "9362", 3_010.42),
		in("2026-02-02", "9363", 3_010.42),
		in("2026-02-02", "9364", 1_028.91),
		in("2026-02-02", "9365", 327.79),
		out("2026-02-19", "10047", 42_000.00),
		out("2026-02-19", "10049", 637.65),

		in("2026-03-03", "10452", 2_709.38),
		in("2026-03-03", "10453", 2_709.38),
		in("2026-03-03", "10454", 2_709.38),
		in("2026-03-03", "10455", 2_709.38),
		in("2026-03-03", "10456", 2_709.38),
		in("2026-03-03", "10457", 926.02),
		in("2026-03-03", "10458", 295.01),
		out("2026-03-30", "11453", 636.11),
		out("2026-03-31", "11567", 11_183.48),

		in("2026-04-01", "11641", 3_010.42),
		in("2026-04-01", "11642", 3_010.42),
		in("2026-04-01", "11643", 3_010.42),
		in("2026-04-01", "11644", 3_010.42),
		in("2026-04-01", "11645", 3_010.42),
		in("2026-04-01", "11649", 1_028.91),
		in("2026-04-01", "11651", 327.79),
		out("2026-04-30", "12532", 639.80),

		in("2026-05-04", "12576", 2_910.07),
		in("2026-05-04", "12577", 2_910.07),
		in("2026-05-04", "12578", 2_910.07),
		in("2026-05-04", "12579", 2_910.07),
		in("2026-05-04", "12580", 2_910.07),
		in("2026-05-04", "12581", 994.62),
		in("2026-05-04", "12582", 316.86),
		out("2026-05-07", "12695", 34_833.00),
		in("2026-05-25", "14410", 132_216.43),
		in("2026-05-25", "14411", 262.23),
	}
}

func TestCashStatementMatchesTheCustodiansOwn(t *testing.T) {
	opening, lines, totalDebit, totalCredit, closing :=
		buildCashStatementLines(absaStatementLegs(), map[string]string{}, map[string]bool{}, "2026-01-01", "2026-06-01")

	if opening != 10_710.53 {
		t.Errorf("opening balance = %.2f, want 10710.53", opening)
	}
	if len(lines) != 44 {
		t.Fatalf("got %d lines, want 44 — one per posting in the statement's own window", len(lines))
	}
	if totalDebit != 212_334.82 {
		t.Errorf("total debit (money in) = %.2f, want 212334.82", totalDebit)
	}
	if totalCredit != 90_566.21 {
		t.Errorf("total credit (money out) = %.2f, want 90566.21", totalCredit)
	}
	if closing != 132_479.14 {
		t.Errorf("closing balance = %.2f, want 132479.14", closing)
	}

	// A handful of the custodian's own running balances, spot-checked.
	for _, want := range []struct {
		index   int
		entryNo string
		balance float64
	}{
		{0, "8381", 13_720.95},
		{7, "8987", 26_483.16}, // the first custody fee, money out
		{15, "10047", 891.96},  // the first Mansa X placement
		{42, "14410", 132_216.91},
		{43, "14411", 132_479.14},
	} {
		line := lines[want.index]
		if line.EntryNo != want.entryNo {
			t.Fatalf("fixture: line %d is %s, want %s", want.index, line.EntryNo, want.entryNo)
		}
		if line.Balance != want.balance {
			t.Errorf("%s running balance = %.2f, want %.2f", line.EntryNo, line.Balance, want.balance)
		}
	}

	// The last line's balance is what the statement closes on.
	if got := lines[len(lines)-1].Balance; got != closing {
		t.Errorf("last line's balance = %.2f, want it to equal the closing balance %.2f", got, closing)
	}
}

// A liquidation or profit received is a debit in our own books — the asset
// rising — and a deposit, a placement, or a fee is a credit — the asset
// falling; the statement reads each leg exactly as it was posted, not
// flipped for a reader.
func TestCashStatementReadsDebitAndCreditAsPosted(t *testing.T) {
	legs := []models.JournalEntry{
		leg("2026-01-05", "8381", models.SideDebit, 3_010.42),
		leg("2026-01-21", "8987", models.SideCredit, 636.17),
	}
	_, lines, _, _, _ := buildCashStatementLines(legs, map[string]string{}, map[string]bool{}, "", "")

	if lines[0].Debit != 3_010.42 || lines[0].Credit != 0 {
		t.Errorf("a debit leg (a liquidation, profit received) should read as Debit 3010.42 / Credit 0, got Debit %.2f / Credit %.2f",
			lines[0].Debit, lines[0].Credit)
	}
	if lines[1].Credit != 636.17 || lines[1].Debit != 0 {
		t.Errorf("a credit leg (a deposit, a placement, a fee) should read as Credit 636.17 / Debit 0, got Credit %.2f / Debit %.2f",
			lines[1].Credit, lines[1].Debit)
	}
}

// A posting dated after the window closes affects neither the lines shown
// nor the running balance carried into them — it has not happened yet, as
// far as this statement is concerned.
func TestCashStatementExcludesPostingsAfterTheWindow(t *testing.T) {
	legs := []models.JournalEntry{
		leg("2026-01-05", "IN1", models.SideDebit, 100),
		leg("2026-07-01", "LATE", models.SideDebit, 999),
	}
	_, lines, totalDebit, _, closing := buildCashStatementLines(legs, map[string]string{}, map[string]bool{}, "", "2026-06-01")

	if len(lines) != 1 {
		t.Fatalf("got %d lines, want 1 — the late posting is outside the window", len(lines))
	}
	if totalDebit != 100 || closing != 100 {
		t.Errorf("total debit = %.2f and closing = %.2f, want both 100 — the late posting must not count",
			totalDebit, closing)
	}
}

// A portfolio's own opening cash receipt folds into the opening balance
// even on the account's full, unfiltered history (from and to both blank)
// — it is always the account's starting position, never an ordinary line,
// regardless of what window is open. See recordPortfolioOpeningCashReceipt
// and transactionOpeningBalanceLookup.
func TestCashStatementForcesAnOpeningReceiptIntoTheOpeningBalance(t *testing.T) {
	legs := []models.JournalEntry{
		leg("2026-09-09", "OPEN1", models.SideDebit, 620_000_000),
		leg("2026-09-09", "OPEN2", models.SideDebit, 414_254_477.13),
		leg("2026-11-13", "LATER", models.SideDebit, 1_457.99),
	}
	forceOpening := map[string]bool{"OPEN1": true, "OPEN2": true}

	opening, lines, _, _, closing :=
		buildCashStatementLines(legs, map[string]string{}, forceOpening, "", "")

	if opening != 1_034_254_477.13 {
		t.Errorf("opening balance = %.2f, want 1034254477.13 — both opening receipts, dated the same day as everything else", opening)
	}
	if len(lines) != 1 {
		t.Fatalf("got %d lines, want 1 — the opening receipts are folded in, not listed", len(lines))
	}
	if lines[0].EntryNo != "LATER" {
		t.Errorf("the only line should be the later posting, got %s", lines[0].EntryNo)
	}
	if closing != 1_034_255_935.12 {
		t.Errorf("closing balance = %.2f, want 1034255935.12", closing)
	}
}

// An opening receipt dated after movements that are already on the
// statement still makes up the opening position — it does not get picked
// up partway down the running balance. A portfolio captured late, or
// backfilled, lands exactly here: the receipt carries a date of its own
// that can fall anywhere, and every line's balance has to stand on the
// full opening position regardless.
func TestCashStatementOpeningReceiptCountsWhereverItFallsInDateOrder(t *testing.T) {
	legs := []models.JournalEntry{
		leg("2026-03-02", "PLACE", models.SideCredit, 400),
		leg("2026-09-09", "OPEN", models.SideDebit, 1_000),
		leg("2026-10-01", "PROFIT", models.SideDebit, 50),
	}
	forceOpening := map[string]bool{"OPEN": true}

	opening, lines, totalDebit, totalCredit, closing :=
		buildCashStatementLines(legs, map[string]string{}, forceOpening, "", "")

	if opening != 1_000 {
		t.Errorf("opening = %.2f, want 1000.00 — the receipt, undiluted by the movements listed", opening)
	}
	if len(lines) != 2 {
		t.Fatalf("got %d lines, want 2 — the receipt is folded in, not listed", len(lines))
	}
	if lines[0].Balance != 600 {
		t.Errorf("first line's balance = %.2f, want 600.00 — it opens on 1000, not on nothing", lines[0].Balance)
	}
	if closing != 650 {
		t.Errorf("closing = %.2f, want 650.00", closing)
	}
	// The whole point of a statement: it has to tie.
	if tie := round2(opening + totalDebit - totalCredit); tie != closing {
		t.Errorf("opening + in − out = %.2f, want it to equal the closing balance %.2f", tie, closing)
	}
}

// Each custody cash account's statement reads in the currency it actually
// holds, not the book's base currency every journal leg is netted in.
func TestCashAccountCurrencyMatchesTheCodeItIsPostedUnder(t *testing.T) {
	for code, want := range map[string]string{
		AccCashBOAKES:  "KES",
		AccCashBOAUSD:  "USD",
		AccCashAbsaKES: "KES",
		AccCashAbsaUSD: "USD",
		AccCashHouse:   baseCurrency,
	} {
		if got := cashAccountCurrency(code); got != want {
			t.Errorf("%s currency = %s, want %s", code, got, want)
		}
	}
}

func TestCashStatementCategoryLabelsEveryTxnType(t *testing.T) {
	for txnType, want := range map[string]string{
		models.TxnTypeReceipt:        "Client Funds",
		models.TxnTypeInvestment:     "Investment",
		models.TxnTypeProfit:         "Profit Accrued",
		models.TxnTypeProfitReceived: "Profit Received",
		models.TxnTypeFee:            "Fees",
		models.TxnTypeWithdrawal:     "Withdrawal",
		models.TxnTypeTransfer:       "Fund Transfer",
		models.TxnTypeJournal:        "Journal",
	} {
		if got := cashStatementCategory(txnType); got != want {
			t.Errorf("%s category = %q, want %q", txnType, got, want)
		}
	}
	// An unrecognised type is not left blank: it reads as a journal, the
	// same fallback a hand-posted entry would carry.
	if got := cashStatementCategory("SOMETHING_NEW"); got != "Journal" {
		t.Errorf("unknown txn type category = %q, want \"Journal\"", got)
	}
}
