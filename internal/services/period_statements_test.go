package services

import (
	"testing"

	"fundmanagementbackend/internal/models"
)

// chartForAttribution is the handful of accounts an accrual actually touches,
// typed the way the firm's chart types them.
func chartForAttribution() map[string]models.LedgerAccount {
	return map[string]models.LedgerAccount{
		AccAccruedIncome:             {Code: AccAccruedIncome, Type: models.AccountAsset},
		AccFixedDepositIncome:        {Code: AccFixedDepositIncome, Type: models.AccountIncome},
		AccWithholdingTaxAtSource:    {Code: AccWithholdingTaxAtSource, Type: models.AccountExpense},
		AccWithholdingTaxFinal:       {Code: AccWithholdingTaxFinal, Type: models.AccountExpense},
		AccCustodyFeeExpense:         {Code: AccCustodyFeeExpense, Type: models.AccountExpense},
		AccFixedDepositManagementFee: {Code: AccFixedDepositManagementFee, Type: models.AccountExpense},
		AccFinalWHTPayable:           {Code: AccFinalWHTPayable, Type: models.AccountLiability},
		AccCustodyFeePayable:         {Code: AccCustodyFeePayable, Type: models.AccountLiability},
		AccFeePayableSIBK:            {Code: AccFeePayableSIBK, Type: models.AccountLiability},
	}
}

func accrualPosting(orderID, clientID, debit, credit string, amount float64) models.Transaction {
	return models.Transaction{
		TxnType:       models.TxnTypeJournal,
		TxnDate:       "2026-01-31",
		OrderID:       &orderID,
		ClientID:      &clientID,
		DebitAccount:  debit,
		CreditAccount: credit,
		BaseAmount:    amount,
	}
}

// One month's accrual on a placement, as accrualLegsFor writes it: gross
// profit of 1,000 — 900 paid over and 100 withheld at source — against 50 of
// final withholding, 30 of custody charges and a 164 profit-share to SIBK,
// leaving 656 for the client.
//
// The point of the test is that none of those figures are restated anywhere:
// a statement reads them back off the legs, so income credited less every
// expense debited against the same order has to come to the client's share.
func TestAssetProfitLineReadsTheAccrualLegsBack(t *testing.T) {
	orderID, clientID := "order-1", "client-1"

	legs := []models.Transaction{
		accrualPosting(orderID, clientID, AccAccruedIncome, AccFixedDepositIncome, 900),
		accrualPosting(orderID, clientID, AccWithholdingTaxAtSource, AccFixedDepositIncome, 100),
		accrualPosting(orderID, clientID, AccWithholdingTaxFinal, AccFinalWHTPayable, 50),
		accrualPosting(orderID, clientID, AccCustodyFeeExpense, AccCustodyFeePayable, 30),
		accrualPosting(orderID, clientID, AccFixedDepositManagementFee, AccFeePayableSIBK, 164),
	}

	accounts := chartForAttribution()
	earned := map[string]*assetProfit{}
	for _, leg := range legs {
		attributeAssetProfit(earned, leg, accounts)
	}

	lines := assetProfitLines(earned,
		map[string]orderLabel{orderID: {OrderNumber: "ODR000001", Counterparty: "BOA"}},
		map[string]string{clientID: "Taaj Financial Services"},
		map[string]string{})

	if len(lines) != 1 {
		t.Fatalf("expected one placement line, got %d", len(lines))
	}
	line := lines[0]

	for _, check := range []struct {
		name string
		got  float64
		want float64
	}{
		{"gross profit", line.GrossProfit, 1000},
		{"expenses", line.Expenses, 180},
		{"firm share", line.FirmShare, 164},
		{"client share", line.ClientShare, 656},
	} {
		if check.got != check.want {
			t.Errorf("%s = %.2f, want %.2f", check.name, check.got, check.want)
		}
	}

	// The whole of the gross is accounted for: nothing earned goes missing
	// between the two shares and the costs.
	if total := line.Expenses + line.FirmShare + line.ClientShare; total != line.GrossProfit {
		t.Errorf("expenses + shares = %.2f, want the gross %.2f", total, line.GrossProfit)
	}
	if line.ClientName != "Taaj Financial Services" || line.OrderNumber != "ODR000001" {
		t.Errorf("line is not labelled: %+v", line)
	}
}

// A placement that moved cash but earned nothing in the period — raised in
// the month it was placed — must not appear as a line of zeroes.
func TestAssetProfitLinesSkipAPlacementThatEarnedNothing(t *testing.T) {
	orderID := "order-1"
	investment := models.Transaction{
		TxnType:       models.TxnTypeInvestment,
		OrderID:       &orderID,
		DebitAccount:  AccFixedDepositsBOA,
		CreditAccount: AccCashBOAUSD,
		BaseAmount:    250_000,
	}

	earned := map[string]*assetProfit{}
	attributeAssetProfit(earned, investment, chartForAttribution())

	if lines := assetProfitLines(earned, nil, nil, nil); len(lines) != 0 {
		t.Fatalf("expected no profit lines, got %d: %+v", len(lines), lines)
	}
}

// One period's closing balance is the next one's opening balance. The rows
// carry both, so the two have to be derived from a single running figure
// rather than computed twice — otherwise a statement eventually shows a month
// opening on a balance the month before it did not close on.
func TestSettleMovementStatesTheControlFormulaOnce(t *testing.T) {
	movements := PeriodMovements{
		Receipts: 1000, Investments: 250, ProfitEarned: 80,
		Fees: 15, Withdrawals: 100, Transfers: -40,
		// Allocating earned profit into the trust account moves an
		// entitlement already counted, so it must not move the balance.
		ProfitAllocated: 80,
	}
	settleMovement(&movements)

	if want := 1000.0 - 250 + 80 - 15 - 100 - 40; movements.Movement != want {
		t.Errorf("movement = %.2f, want %.2f", movements.Movement, want)
	}
}

// A run of periods reads as one continuous balance: every row opens where the
// row before it closed, including across periods nothing was posted in.
func TestPeriodRowsRunAsAContinuousBalance(t *testing.T) {
	opening := 500.0
	rows := []ClientPeriodRow{
		{PeriodMovements: PeriodMovements{Receipts: 100}},
		{}, // a quiet period still carries the balance forward
		{PeriodMovements: PeriodMovements{ProfitEarned: 33.33, Withdrawals: 10}},
		{PeriodMovements: PeriodMovements{Withdrawals: 623.33}},
	}

	running := opening
	for position := range rows {
		row := &rows[position]
		settleMovement(&row.PeriodMovements)
		row.Opening = round2(running)
		running = round2(running + row.Movement)
		row.Closing = running
	}

	for position := 1; position < len(rows); position++ {
		if rows[position].Opening != rows[position-1].Closing {
			t.Errorf("period %d opens on %.2f but period %d closed on %.2f",
				position, rows[position].Opening, position-1, rows[position-1].Closing)
		}
	}
	if last := rows[len(rows)-1].Closing; last != 0 {
		t.Errorf("closing balance = %.2f, want 0 — the movements net to the opening", last)
	}
}

func TestPeriodColumnsCoverEveryBucketInTheRange(t *testing.T) {
	tests := []struct {
		name        string
		from, to    string
		granularity string
		want        []string
		labels      []string
	}{
		{
			name: "monthly", from: "2026-01-15", to: "2026-03-02",
			granularity: ProfitPeriodMonthly,
			want:        []string{"2026-01", "2026-02", "2026-03"},
			labels:      []string{"Jan 2026", "Feb 2026", "Mar 2026"},
		},
		{
			name: "quarterly across a year end", from: "2025-11-01", to: "2026-04-30",
			granularity: ProfitPeriodQuarterly,
			want:        []string{"2025-Q4", "2026-Q1", "2026-Q2"},
			labels:      []string{"Q4 2025", "Q1 2026", "Q2 2026"},
		},
		{
			name: "annual", from: "2025-06-01", to: "2026-02-01",
			granularity: ProfitPeriodAnnual,
			want:        []string{"2025", "2026"},
			labels:      []string{"2025", "2026"},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			columns, err := periodColumns(test.from, test.to, test.granularity)
			if err != nil {
				t.Fatalf("periodColumns: %v", err)
			}
			if len(columns) != len(test.want) {
				t.Fatalf("got %d columns, want %d: %+v", len(columns), len(test.want), columns)
			}
			for i, column := range columns {
				if column.Period != test.want[i] {
					t.Errorf("column %d = %q, want %q", i, column.Period, test.want[i])
				}
				if column.Label != test.labels[i] {
					t.Errorf("column %d label = %q, want %q", i, column.Label, test.labels[i])
				}
			}
		})
	}
}

// A quarter's column spans the whole quarter, not just the months the range
// happened to clip — the header names the period, so it has to mean it.
func TestPeriodColumnSpansTheWholeBucket(t *testing.T) {
	columns, err := periodColumns("2026-01-01", "2026-03-31", ProfitPeriodQuarterly)
	if err != nil {
		t.Fatalf("periodColumns: %v", err)
	}
	if len(columns) != 1 {
		t.Fatalf("expected one quarter, got %d", len(columns))
	}
	if columns[0].Start != "2026-01-01" || columns[0].End != "2026-03-31" {
		t.Errorf("Q1 spans %s → %s, want 2026-01-01 → 2026-03-31", columns[0].Start, columns[0].End)
	}
}

func TestPeriodColumnsRefuseABackwardsRange(t *testing.T) {
	if _, err := periodColumns("2026-06-01", "2026-01-01", ProfitPeriodMonthly); err == nil {
		t.Fatal("expected a range that ends before it starts to be refused")
	}
}

// Every posting date in a bucket keys to that bucket, whatever shape the
// driver hands the date back in.
func TestPeriodBucketOfKeysByCalendarPeriod(t *testing.T) {
	tests := []struct {
		date, granularity, want string
	}{
		{"2026-02-28", ProfitPeriodMonthly, "2026-02"},
		{"2026-02-28T00:00:00Z", ProfitPeriodMonthly, "2026-02"},
		{"2026-08-14", ProfitPeriodQuarterly, "2026-Q3"},
		{"2026-08-14", ProfitPeriodSemiAnnual, "2026-H2"},
		{"2026-08-14", ProfitPeriodAnnual, "2026"},
	}
	for _, test := range tests {
		if got := date2bucket(test.date, test.granularity); got != test.want {
			t.Errorf("date2bucket(%q, %q) = %q, want %q",
				test.date, test.granularity, got, test.want)
		}
	}
}
