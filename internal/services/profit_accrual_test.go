package services

import (
	"testing"
)

// An accrual is only right if it says the same thing the schedule says. The
// schedule works out what a month earned and how it divides; these pin the
// legs that carry that onto the ledger — checked without a database, the
// same way the schedule arithmetic is.

// sumLegs totals the legs touching one account, by side.
func sumLegs(legs []accrualLeg, account string) (debited, credited float64) {
	for _, leg := range legs {
		if leg.Debit == account {
			debited = round2(debited + leg.Amount)
		}
		if leg.Credit == account {
			credited = round2(credited + leg.Amount)
		}
	}
	return debited, credited
}

// Every leg is a balanced pair on its own, so the set balances by
// construction — but the income recognised must be the whole gross the month
// earned, not just the part the custodian hands over.
func TestAccrualRecognisesTheWholeGrossAsIncome(t *testing.T) {
	month := exampleMonths(t)[0]
	legs := accrualLegsFor(fixedDepositAssetClass, month.ProfitScheduleFigures, "Absa — CR0012A", month.Period, "2110")

	_, credited := sumLegs(legs, AccFixedDepositIncome)
	if credited != month.GrossProfit {
		t.Errorf("income credited = %.2f, want the month's whole gross %.2f", credited, month.GrossProfit)
	}
}

// What the custodian will actually pay — gross less only the withholding
// deducted at source — is what sits as a receivable, because that is exactly
// what the cash leg later clears.
func TestAccrualRaisesAReceivableForWhatWillActuallyBePaid(t *testing.T) {
	month := exampleMonths(t)[0]
	legs := accrualLegsFor(fixedDepositAssetClass, month.ProfitScheduleFigures, "Absa — CR0012A", month.Period, "2110")

	debited, _ := sumLegs(legs, AccAccruedIncome)
	if debited != month.AmountReceivable {
		t.Errorf("receivable raised = %.2f, want %.2f", debited, month.AmountReceivable)
	}
	if month.AmountReceivable != round2(month.GrossProfit-month.WithholdingTax) {
		t.Fatalf("fixture: receivable %.2f is not gross %.2f less WHT at source %.2f",
			month.AmountReceivable, month.GrossProfit, month.WithholdingTax)
	}
}

// The point of the whole exercise: income less every claim against it leaves
// precisely the client's share. If these drift apart, the income statement
// stops agreeing with what the client is told they earned.
func TestAccrualLeavesExactlyTheClientShare(t *testing.T) {
	for _, month := range exampleMonths(t) {
		legs := accrualLegsFor(fixedDepositAssetClass, month.ProfitScheduleFigures, "Absa — CR0012A", month.Period, "2110")

		_, income := sumLegs(legs, AccFixedDepositIncome)
		expenses := 0.0
		for _, account := range []string{
			AccWithholdingTaxAtSource,
			AccWithholdingTaxFinal,
			AccCustodyFeeExpense,
			AccFixedDepositManagementFee,
		} {
			debited, _ := sumLegs(legs, account)
			expenses = round2(expenses + debited)
		}

		if left := round2(income - expenses); left != month.ClientShare {
			t.Errorf("%s: income %.2f less expenses %.2f leaves %.2f, want the client's share %.2f",
				month.Period, income, expenses, left, month.ClientShare)
		}
	}
}

// The client's own share is not left as an unswept balance in income — it is
// carried onto their own Client Trust Funds account as a real liability, in
// the same move that leaves the income account's own net balance at zero for
// its share. See the sixth leg's own comment in accrualLegsFor.
func TestAccrualPostsTheClientsShareAsALiability(t *testing.T) {
	for _, month := range exampleMonths(t) {
		legs := accrualLegsFor(fixedDepositAssetClass, month.ProfitScheduleFigures, "Absa — CR0012A", month.Period, "2110")

		debited, credited := sumLegs(legs, "2110")
		if credited != month.ClientShare {
			t.Errorf("%s: client funds credited = %.2f, want the client's share %.2f",
				month.Period, credited, month.ClientShare)
		}
		if debited != 0 {
			t.Errorf("%s: client funds debited = %.2f, want nothing — an accrual never takes client money away",
				month.Period, debited)
		}

		incomeDebited, _ := sumLegs(legs, AccFixedDepositIncome)
		if incomeDebited != month.ClientShare {
			t.Errorf("%s: income debited back out = %.2f, want the client's share %.2f",
				month.Period, incomeDebited, month.ClientShare)
		}
	}
}

// The manager's share is charged to its own asset class's line, and raised as
// a payable rather than paid — it is swept out of custody separately.
func TestAccrualChargesTheManagementFeeToItsOwnAssetClass(t *testing.T) {
	month := exampleMonths(t)[0]
	legs := accrualLegsFor(fixedDepositAssetClass, month.ProfitScheduleFigures, "Absa — CR0012A", month.Period, "2110")

	debited, _ := sumLegs(legs, AccFixedDepositManagementFee)
	if debited != month.FirmShare {
		t.Errorf("management fee = %.2f, want the firm's share %.2f", debited, month.FirmShare)
	}
	_, payable := sumLegs(legs, AccFeePayableSIBK)
	if payable != month.FirmShare {
		t.Errorf("fee payable raised = %.2f, want %.2f", payable, month.FirmShare)
	}

	// A financing facility's fee is the same shape on a different line, so
	// one asset class's costs never land on another's.
	financing := accrualLegsFor("Private Financing", month.ProfitScheduleFigures, "AEL 3", month.Period, "2110")
	if debited, _ := sumLegs(financing, AccPrivateFinancingManagementFee); debited != month.FirmShare {
		t.Errorf("financing management fee = %.2f, want %.2f on 5120", debited, month.FirmShare)
	}
	if debited, _ := sumLegs(financing, AccFixedDepositManagementFee); debited != 0 {
		t.Errorf("financing charged %.2f to the fixed deposit fee line", debited)
	}
}

// The final month carries no custody fee, and a facility carries neither tax
// nor custody charges at all — those legs must simply not be posted rather
// than posted as nothing.
func TestAccrualDropsLegsThatComeToNothing(t *testing.T) {
	months := exampleMonths(t)
	final := months[len(months)-1]
	if final.CustodyFee != 0 {
		t.Fatalf("fixture: final month should carry no custody fee, got %.2f", final.CustodyFee)
	}

	legs := accrualLegsFor(fixedDepositAssetClass, final.ProfitScheduleFigures, "Absa — CR0012A", final.Period, "2110")
	for _, leg := range legs {
		if leg.Debit == AccCustodyFeeExpense && round2(leg.Amount) > 0 {
			t.Errorf("final month posted a custody fee of %.2f", leg.Amount)
		}
	}

	// postAccrualLegs is what actually skips them; prove the set it would
	// post carries nothing empty.
	bare := ProfitScheduleFigures{GrossProfit: 100, AmountReceivable: 100, NetDistributable: 100,
		ClientShare: 70, FirmShare: 30}
	for _, leg := range accrualLegsFor("Private Financing", bare, "AEL 3", "2026-01", "2110") {
		switch leg.Debit {
		case AccWithholdingTaxAtSource, AccWithholdingTaxFinal, AccCustodyFeeExpense:
			if round2(leg.Amount) > 0 {
				t.Errorf("a facility with no tax or custody terms still posted %s of %.2f",
					leg.Debit, leg.Amount)
			}
		}
	}
}
