package services

import (
	"testing"

	"fundmanagementbackend/internal/models"
)

// A Group reads as the sum of its accounts and a Class as the sum of its
// Groups, so one posting to a custody account has to show up on 1100 and
// 1000 above it as well — without being counted twice on the account that
// actually carries it.
func TestRollUpToParents(t *testing.T) {
	parents := map[string]string{
		"1130": "1100", // Absa custody KES sits under Cash & custody
		"1140": "1100",
		"1100": "1000", // which sits under Assets
		"1000": "",
	}
	totals := map[string]sideTotals{
		"1130": {debit: 500, credit: 200},
		"1140": {debit: 300, credit: 100},
	}

	rolled := rollUpToParents(totals, parents)

	check := func(code string, debit, credit float64) {
		t.Helper()
		got := rolled[code]
		if got.debit != debit || got.credit != credit {
			t.Errorf("%s = {debit %v, credit %v}, want {debit %v, credit %v}",
				code, got.debit, got.credit, debit, credit)
		}
	}
	check("1130", 500, 200) // the account keeps its own, unduplicated
	check("1140", 300, 100)
	check("1100", 800, 300) // the group totals both accounts
	check("1000", 800, 300) // the class totals the group
}

// Opening, movement and closing are stated the way each account is actually
// read: a credit-normal account in credit reads positive, not as a negative
// debit. This is what makes the spec's closing formula come out right in
// both directions — Dr-normal adds debits less credits, Cr-normal adds
// credits less debits.
func TestOnNaturalSideAndClosingFormula(t *testing.T) {
	custody := models.LedgerAccount{Code: "1140", NormalBalance: "DR"}
	payable := models.LedgerAccount{Code: "2360", NormalBalance: "CR"}

	// 500 in, 200 out on a debit-normal account: +300 either way of reading.
	if got := onNaturalSide(custody, 500-200); got != 300 {
		t.Errorf("debit-normal movement = %v, want 300", got)
	}
	// 500 credited, 200 debited on a credit-normal payable: it is 300 in
	// credit, which must read +300 rather than −300.
	if got := onNaturalSide(payable, 200-500); got != 300 {
		t.Errorf("credit-normal movement = %v, want 300", got)
	}

	// Closing = opening + movement, on the natural side, for both.
	openingCustody := onNaturalSide(custody, 1000)
	if closing := openingCustody + onNaturalSide(custody, 500-200); closing != 1300 {
		t.Errorf("debit-normal closing = %v, want 1300", closing)
	}
	openingPayable := onNaturalSide(payable, -1000) // 1000 in credit
	if closing := openingPayable + onNaturalSide(payable, 200-500); closing != 1300 {
		t.Errorf("credit-normal closing = %v, want 1300", closing)
	}
}

// An account with no normal balance recorded falls back to reading as
// debit-normal rather than silently flipping sign.
func TestOnNaturalSideDefaultsToDebit(t *testing.T) {
	unset := models.LedgerAccount{Code: "9999"}
	if got := onNaturalSide(unset, 250); got != 250 {
		t.Errorf("unset normal balance = %v, want 250 (read as debit-normal)", got)
	}
}
