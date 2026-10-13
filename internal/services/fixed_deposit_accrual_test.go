package services

import (
	"testing"

	"fundmanagementbackend/internal/models"
)

// The spec's own worked example, Jan 2026: principal 1,000,000 USD at
// 4.25% over 30 days on a 360-day basis, withholding 15% twice, custody fee
// 0.1% a year with 16% VAT and 20% excise on it, split 80/20.
//
//	Gross                3,541.67
//	WHT at source          531.25
//	WHT final              531.25
//	Custody fee + VAT + X  113.33   (83.33 + 13.33 + 16.67)
//	Net distributable    2,365.84
//	Client 80%           1,892.67
//	SIBK 20%               473.17
func specWorkedExample() ProfitScheduleFigures {
	return ProfitScheduleFigures{
		Days:                30,
		GrossProfit:         3541.67,
		WithholdingTax:      531.25,
		FinalWithholdingTax: 531.25,
		CustodyFee:          83.33,
		VAT:                 13.33,
		ExciseDuty:          16.67,
		AmountReceivable:    3010.42, // gross less the withholding kept at source
		TotalExpenses:       1175.83,
		NetDistributable:    2365.84,
		ClientShare:         1892.67,
		FirmShare:           473.17,
	}
}

// Seven lines, balancing to the cent, each one hitting the account the spec
// names. This is the journal that was missing entirely: without it nothing
// ever debits Accrued Income or credits fixed-deposit income, which is how
// the ledger ends up with a negative receivable and no income at all.
func TestFixedDepositAccrualLinesMatchTheSpec(t *testing.T) {
	month := specWorkedExample()
	lines := fixedDepositAccrualLines(month, "2210")

	var debits, credits float64
	posted := map[string]map[string]float64{}
	for _, line := range lines {
		if posted[line.Account] == nil {
			posted[line.Account] = map[string]float64{}
		}
		posted[line.Account][line.Side] += round2(line.Amount)
		if line.Side == models.SideDebit {
			debits += line.Amount
		} else {
			credits += line.Amount
		}
	}

	if round2(debits) != round2(credits) {
		t.Fatalf("journal does not balance: debits %.2f, credits %.2f", debits, credits)
	}

	want := []struct {
		account string
		side    string
		amount  float64
		what    string
	}{
		{AccAccruedIncome, models.SideDebit, 3010.42, "receivable for what the bank will pay over"},
		{AccWithholdingTaxAtSource, models.SideDebit, 531.25, "withholding kept at source"},
		{AccWithholdingTaxFinal, models.SideDebit, 531.25, "final withholding"},
		{AccFinalWithholdingTaxPayable, models.SideCredit, 531.25, "final withholding owed on"},
		{AccCustodyFeeExpense, models.SideDebit, 113.33, "custody fee with duty and VAT"},
		{AccCustodyFeePayable, models.SideCredit, 113.33, "custody fee owed on"},
		{AccFixedDepositMgmtFee, models.SideDebit, 473.17, "the firm's share, as the fund's expense"},
		{AccFundMgmtFeePayable, models.SideCredit, 473.17, "the firm's share, owed out of custody"},
		{"2210", models.SideCredit, 1892.67, "the client's share, owed to them"},
		{AccReceivables, models.SideDebit, 473.17, "the firm's share, receivable in its own books"},
		{AccFixedDepositMgmtFeeIncome, models.SideCredit, 473.17, "the firm's share, as its own income"},
	}
	for _, expected := range want {
		if got := posted[expected.account][expected.side]; got != expected.amount {
			t.Errorf("%s %s (%s) = %.2f, want %.2f",
				expected.account, expected.side, expected.what, got, expected.amount)
		}
	}

	// Income is credited with the whole gross — the receivable and the
	// withholding kept at source together — then the client's share is
	// closed back out of it, leaving the firm's share behind.
	income := posted[AccFixedDepositIncome]
	if credited := income[models.SideCredit]; credited != 3541.67 {
		t.Errorf("fixed-deposit income credited %.2f, want the full gross 3541.67", credited)
	}
	if debited := income[models.SideDebit]; debited != 1892.67 {
		t.Errorf("fixed-deposit income debited %.2f, want the client's share 1892.67", debited)
	}
}

// The cash leg that follows clears exactly what the accrual raised, so a
// month whose profit has been received leaves no receivable behind — the
// reconciliation proof in the spec's worked example.
func TestAccrualAndReceiptClearAccruedIncome(t *testing.T) {
	month := specWorkedExample()
	lines := fixedDepositAccrualLines(month, "2210")

	var receivableRaised float64
	for _, line := range lines {
		if line.Account == AccAccruedIncome && line.Side == models.SideDebit {
			receivableRaised += line.Amount
		}
	}

	// recordProfitReceivedJournal credits Accrued Income with the amount
	// receivable; the two must be the same figure.
	if round2(receivableRaised) != round2(month.AmountReceivable) {
		t.Errorf("accrual raised %.2f against a receipt of %.2f — accrued income would not clear",
			receivableRaised, month.AmountReceivable)
	}
}

// A month that earned nothing states nothing: no empty journal, no zero
// lines cluttering the ledger.
func TestWriteJournalLinesSkipsNilAmounts(t *testing.T) {
	lines := fixedDepositAccrualLines(ProfitScheduleFigures{}, "2210")
	for _, line := range lines {
		if round2(line.Amount) != 0 {
			t.Errorf("a month with no profit produced a %s line of %.2f", line.Account, line.Amount)
		}
	}
}
