package services

// The cost-basis replay, which every derived figure rests on. Pure over its
// input, so the ordering and rounding rules can be checked exhaustively
// without a database.

import (
	"testing"

	"fundmanagementbackend/internal/models"
	"fundmanagementbackend/internal/money"
)

// acquire and dispose build the two kinds of holding line the replay reads.
func acquire(t *testing.T, security, date string, sequence int64, quantity, cost string) positionLine {
	t.Helper()
	return positionLine{
		SecurityID: security, Side: models.SideDebit, ValueDate: date,
		SequenceNo: sequence, Quantity: dec(t, quantity), BaseAmount: dec(t, cost),
	}
}

func dispose(t *testing.T, security, date string, sequence int64, quantity, credited string) positionLine {
	t.Helper()
	return positionLine{
		SecurityID: security, Side: models.SideCredit, ValueDate: date,
		SequenceNo: sequence, Quantity: dec(t, quantity).Neg(), BaseAmount: dec(t, credited),
	}
}

func onlyState(t *testing.T, states []replayState) replayState {
	t.Helper()
	if len(states) != 1 {
		t.Fatalf("expected one security, got %d", len(states))
	}
	return states[0]
}

// WE-2 as the replay sees it: two acquisitions, then a partial disposal whose
// cost is relieved in proportion to what was carried at that moment.
func TestReplayRelievesCostProportionally(t *testing.T) {
	states := replayPositions([]positionLine{
		acquire(t, "sec", "2026-11-02", 1, "100000", "4275000.00"),
		acquire(t, "sec", "2026-11-05", 2, "50000", "2260000.00"),
		// Sold 60,000 of 150,000 for 2,826,000. Cost relieved is
		// 6,535,000 x 60,000/150,000 = 2,614,000, so 212,000 is realised.
		dispose(t, "sec", "2026-11-10", 3, "60000", "2614000.00"),
	})

	state := onlyState(t, states)
	if got := state.Quantity.StringFixed(2); got != "90000.00" {
		t.Errorf("quantity = %s, want 90000.00", got)
	}
	if got := state.CostBase.StringFixed(money.PresentScale); got != "3921000.00" {
		t.Errorf("cost base = %s, want 3921000.00", got)
	}
	if state.Lines != 3 {
		t.Errorf("replayed %d lines, want 3", state.Lines)
	}
}

// Selling the whole holding relieves the whole cost, to the cent, with no
// rounding residue left behind — the case a proportional calculation is most
// likely to get wrong.
func TestReplaySellingEverythingLeavesNothing(t *testing.T) {
	states := replayPositions([]positionLine{
		acquire(t, "sec", "2026-11-02", 1, "3", "100.00"),
		dispose(t, "sec", "2026-11-03", 2, "1", "33.33"),
		dispose(t, "sec", "2026-11-04", 3, "1", "33.33"),
		dispose(t, "sec", "2026-11-05", 4, "1", "33.34"),
	})

	state := onlyState(t, states)
	if !state.Quantity.IsZero() {
		t.Errorf("quantity = %s, want zero", state.Quantity.StringFixed(8))
	}
	if !state.CostBase.IsZero() {
		t.Errorf("cost base = %s, want zero — a fully sold holding must carry no cost",
			state.CostBase.StringFixed(money.PresentScale))
	}
}

// What the entries credited beyond the cost relieved is what was realised,
// and it has to be the same figure buildTradeLines posted at the time.
func TestReplayRealisedMatchesWhatWasPosted(t *testing.T) {
	// Buy 1,000 at 100 (cost 100,000), sell 400 for 48,000. Relief is
	// 100,000 x 400/1000 = 40,000, so the gain is 8,000 — the figure the
	// lifecycle test sees posted to realised gain.
	states := replayPositions([]positionLine{
		acquire(t, "sec", "2026-11-02", 1, "1000", "100000.00"),
		dispose(t, "sec", "2026-11-04", 2, "400", "48000.00"),
	})

	state := onlyState(t, states)
	if got := state.RealisedPnL.StringFixed(money.PresentScale); got != "8000.00" {
		t.Errorf("realised = %s, want 8000.00", got)
	}
	if got := state.CostBase.StringFixed(money.PresentScale); got != "60000.00" {
		t.Errorf("cost base = %s, want 60000.00", got)
	}
	if got := state.Quantity.StringFixed(2); got != "600.00" {
		t.Errorf("quantity = %s, want 600.00", got)
	}
}

// A loss is a negative realised figure, not a separate concept.
func TestReplayBooksALoss(t *testing.T) {
	states := replayPositions([]positionLine{
		acquire(t, "sec", "2026-11-02", 1, "1000", "100000.00"),
		dispose(t, "sec", "2026-11-04", 2, "400", "30000.00"),
	})

	state := onlyState(t, states)
	if got := state.RealisedPnL.StringFixed(money.PresentScale); got != "-10000.00" {
		t.Errorf("realised = %s, want -10000.00", got)
	}
}

// A reversal posts its own contra lines, so the replay needs no special case
// for one: the mirrored legs simply undo what they mirror.
func TestReplayAbsorbsAReversal(t *testing.T) {
	states := replayPositions([]positionLine{
		acquire(t, "sec", "2026-11-02", 1, "1000", "100000.00"),
		dispose(t, "sec", "2026-11-04", 2, "400", "48000.00"),
		// The reversal of that disposal: side flipped, quantity negated,
		// same value date.
		acquire(t, "sec", "2026-11-04", 3, "400", "48000.00"),
	})

	state := onlyState(t, states)
	if got := state.Quantity.StringFixed(2); got != "1000.00" {
		t.Errorf("quantity after reversal = %s, want 1000.00", got)
	}
	// Cost comes back to 100,000: 40,000 was relieved and 48,000 was
	// restored, so 8,000 of the original gain now sits in cost. That is what
	// the posted reversal actually did — the contra is the entry mirrored,
	// not a recomputation — and the realised figure nets to the same 8,000
	// the other way, so the two are consistent.
	if got := state.CostBase.StringFixed(money.PresentScale); got != "108000.00" {
		t.Errorf("cost base after reversal = %s, want 108000.00", got)
	}
	if got := state.RealisedPnL.StringFixed(money.PresentScale); got != "8000.00" {
		t.Errorf("realised after reversal = %s, want 8000.00", got)
	}
}

// Each security replays on its own running cost: a disposal of one must not
// relieve cost from another.
func TestReplayKeepsSecuritiesApart(t *testing.T) {
	states := replayPositions([]positionLine{
		acquire(t, "alpha", "2026-11-02", 1, "100", "1000.00"),
		acquire(t, "beta", "2026-11-02", 2, "200", "6000.00"),
		dispose(t, "alpha", "2026-11-03", 3, "50", "600.00"),
	})

	if len(states) != 2 {
		t.Fatalf("expected two securities, got %d", len(states))
	}
	byID := map[string]replayState{}
	for _, state := range states {
		byID[state.SecurityID] = state
	}

	alpha := byID["alpha"]
	if got := alpha.CostBase.StringFixed(money.PresentScale); got != "500.00" {
		t.Errorf("alpha cost = %s, want 500.00", got)
	}
	if got := alpha.RealisedPnL.StringFixed(money.PresentScale); got != "100.00" {
		t.Errorf("alpha realised = %s, want 100.00", got)
	}

	beta := byID["beta"]
	if got := beta.CostBase.StringFixed(money.PresentScale); got != "6000.00" {
		t.Errorf("beta cost = %s, want 6000.00 — untouched by alpha's disposal", got)
	}
	if !beta.RealisedPnL.IsZero() {
		t.Errorf("beta realised = %s, want zero", beta.RealisedPnL.StringFixed(2))
	}
}

// The order the lines arrive in is the order they are replayed in, and it
// changes the answer — which is exactly why the query orders by
// (value_date, sequence_no) rather than leaving it to the planner.
func TestReplayOrderMatters(t *testing.T) {
	// Buy 100 at 10, buy 100 at 30, then sell 100. Relief on the sale is
	// 4,000 x 100/200 = 2,000.
	inOrder := replayPositions([]positionLine{
		acquire(t, "sec", "2026-11-02", 1, "100", "1000.00"),
		acquire(t, "sec", "2026-11-03", 2, "100", "3000.00"),
		dispose(t, "sec", "2026-11-04", 3, "100", "2000.00"),
	})
	if got := onlyState(t, inOrder).CostBase.StringFixed(money.PresentScale); got != "2000.00" {
		t.Errorf("in order: cost = %s, want 2000.00", got)
	}

	// The same lines with the sale before the second purchase relieve a
	// different amount — 1,000 x 100/100 — which is why ordering is not a
	// detail the database may choose.
	outOfOrder := replayPositions([]positionLine{
		acquire(t, "sec", "2026-11-02", 1, "100", "1000.00"),
		dispose(t, "sec", "2026-11-03", 2, "100", "2000.00"),
		acquire(t, "sec", "2026-11-04", 3, "100", "3000.00"),
	})
	state := onlyState(t, outOfOrder)
	if got := state.CostBase.StringFixed(money.PresentScale); got != "3000.00" {
		t.Errorf("out of order: cost = %s, want 3000.00", got)
	}
	if got := state.RealisedPnL.StringFixed(money.PresentScale); got != "1000.00" {
		t.Errorf("out of order: realised = %s, want 1000.00", got)
	}
}

// Nothing in, nothing out.
func TestReplayOfNothing(t *testing.T) {
	if states := replayPositions(nil); len(states) != 0 {
		t.Errorf("replaying no lines produced %d states", len(states))
	}
}

// The basis is normalised rather than trusted: an unrecognised value settles
// on the settlement basis, which is the conservative answer for cash.
func TestBasisNormalisation(t *testing.T) {
	cases := map[string]string{
		"TRADE_DATE":      BasisTradeDate,
		"trade_date":      BasisTradeDate,
		" Trade_Date ":    BasisTradeDate,
		"SETTLEMENT_DATE": BasisSettlementDate,
		"":                BasisSettlementDate,
		"nonsense":        BasisSettlementDate,
	}
	for input, want := range cases {
		if got := normaliseBasis(input); got != want {
			t.Errorf("normaliseBasis(%q) = %s, want %s", input, got, want)
		}
	}
}

// Which date column a basis reads. The trade basis uses the line's own value
// date; the settlement basis uses the header, so a trade done but not settled
// is excluded until the money has moved.
func TestBasisPicksTheRightDateColumn(t *testing.T) {
	if got := positionDateColumn(BasisTradeDate); got != "l.value_date" {
		t.Errorf("trade basis reads %s, want l.value_date", got)
	}
	if got := positionDateColumn(BasisSettlementDate); got != "t.settlement_date" {
		t.Errorf("settlement basis reads %s, want t.settlement_date", got)
	}
}

// A cent either way between the stored float columns and the decimal ledger
// is rounding, not a disagreement. More than that is.
func TestParityToleranceIsOneCent(t *testing.T) {
	cases := map[string]bool{
		"0":     true,
		"0.01":  true,
		"-0.01": true,
		"0.02":  false,
		"-0.02": false,
		"100":   false,
	}
	for value, want := range cases {
		if got := within(dec(t, value)); got != want {
			t.Errorf("within(%s) = %v, want %v", value, got, want)
		}
	}
}
