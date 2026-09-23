package services

import (
	"strings"
	"testing"

	"fundmanagementbackend/internal/models"
)

// Allocation is the one place a portfolio can be refused on arithmetic alone,
// so the bands, the total and the legacy exemption are pinned here. The class
// lookups are passed in, which keeps the check itself free of a database.

func universe() []models.AssetClass {
	return []models.AssetClass{
		{ID: "cls-cash", Code: "CASH", Name: "Cash and near cash", MinPct: 5, TargetPct: 20, MaxPct: 40,
			IsCashLike: true, Active: true, SortOrder: 1},
		{ID: "cls-fd", Code: "FD", Name: "Wakala fixed deposits", MinPct: 10, TargetPct: 45, MaxPct: 70,
			Active: true, SortOrder: 2},
		{ID: "cls-sukuk", Code: "SUKUK", Name: "Sukuk", MinPct: 0, TargetPct: 35, MaxPct: 60,
			Active: true, SortOrder: 3},
	}
}

func lookups(classes []models.AssetClass) (map[string]models.AssetClass, map[string]allocationRule) {
	byCode := map[string]models.AssetClass{}
	rules := map[string]allocationRule{}
	for _, class := range classes {
		byCode[class.Code] = class
		rules[class.ID] = allocationRule{
			classID: class.ID, min: class.MinPct, max: class.MaxPct,
			target: class.TargetPct, cashLike: class.IsCashLike,
		}
	}
	return byCode, rules
}

func lines(pairs ...any) []AllocationLineInput {
	out := []AllocationLineInput{}
	for i := 0; i < len(pairs); i += 2 {
		out = append(out, AllocationLineInput{AssetClassCode: pairs[i].(string), Pct: pairs[i+1].(float64)})
	}
	return out
}

func ruleCodes(check *AllocationCheck) string {
	found := make([]string, 0, len(check.Violations))
	for _, violation := range check.Violations {
		found = append(found, violation.Rule)
	}
	return strings.Join(found, ",")
}

func TestCheckAllocationAcceptsAWellFormedSpread(t *testing.T) {
	byCode, rules := lookups(universe())
	check := checkAllocation(20_000_000, byCode, rules,
		AllocationInput{Lines: lines("CASH", 20.0, "FD", 45.0, "SUKUK", 35.0)}, false)

	if len(check.Violations) != 0 {
		t.Fatalf("an allocation on its targets should be accepted: %s", ruleCodes(check))
	}
	if check.TotalPct != 100 {
		t.Fatalf("total: got %v, want 100", check.TotalPct)
	}
	if len(check.Lines) != 3 || check.Lines[0].Amount != 4_000_000 {
		t.Fatalf("amounts should follow the placement: %+v", check.Lines)
	}
	if check.Lines[1].RuleMax != 70 {
		t.Fatalf("the bands in force should be frozen onto the line: %+v", check.Lines[1])
	}
	if len(check.Warnings) != 0 {
		t.Fatalf("nothing drifted, so nothing to warn about: %v", check.Warnings)
	}
}

func TestCheckAllocationRefusesOutOfBandAndUnbalancedLines(t *testing.T) {
	byCode, rules := lookups(universe())
	check := checkAllocation(20_000_000, byCode, rules,
		AllocationInput{Lines: lines("CASH", 2.0, "FD", 80.0, "SUKUK", 35.0)}, false)

	if got := ruleCodes(check); got != "MIN,MAX,SUM" {
		t.Fatalf("violations: got %q, want MIN,MAX,SUM", got)
	}
	if !strings.Contains(check.Violations[1].Message, "above the 70.00% maximum") {
		t.Fatalf("the message should name the limit: %q", check.Violations[1].Message)
	}
	if !strings.Contains(check.Violations[2].Message, "117.00%") {
		t.Fatalf("the sum violation should name the total: %q", check.Violations[2].Message)
	}
}

func TestCheckAllocationRefusesUnknownAndRepeatedClasses(t *testing.T) {
	byCode, rules := lookups(universe())
	check := checkAllocation(1_000_000, byCode, rules,
		AllocationInput{Lines: lines("EQUITY", 10.0, "FD", 45.0, "fd", 45.0)}, false)

	if got := ruleCodes(check); got != "UNKNOWN_CLASS,DUPLICATE,SUM" {
		t.Fatalf("violations: got %q, want UNKNOWN_CLASS,DUPLICATE,SUM", got)
	}
	// The repeat is dropped rather than counted twice, so the total is the
	// 45 % that was accepted.
	if check.TotalPct != 45 {
		t.Fatalf("total: got %v, want 45", check.TotalPct)
	}
}

// Drifting from the strategic target is a judgement call, not a breach.
func TestCheckAllocationWarnsOnDriftFromTarget(t *testing.T) {
	byCode, rules := lookups(universe())
	check := checkAllocation(1_000_000, byCode, rules,
		AllocationInput{Lines: lines("CASH", 35.0, "FD", 45.0, "SUKUK", 20.0)}, false)

	if len(check.Violations) != 0 {
		t.Fatalf("every line is within its band: %s", ruleCodes(check))
	}
	if len(check.Warnings) != 2 {
		t.Fatalf("cash and sukuk both drifted more than 5 points: %v", check.Warnings)
	}
	if !strings.Contains(check.Warnings[0], "strategic target") {
		t.Fatalf("warning should say what it drifted from: %q", check.Warnings[0])
	}
}

func TestCheckAllocationPartialNeedsCashAndAJustification(t *testing.T) {
	byCode, rules := lookups(universe())
	partial := AllocationInput{Lines: lines("FD", 45.0, "SUKUK", 35.0), IsPartial: true}

	check := checkAllocation(1_000_000, byCode, rules, partial, false)
	if got := ruleCodes(check); got != "SUM" {
		t.Fatalf("a partial allocation with no justification should be refused: %q", got)
	}
	if !strings.Contains(check.Violations[0].Message, "at least 20 characters") {
		t.Fatalf("the refusal should say what is missing: %q", check.Violations[0].Message)
	}

	partial.Justification = "Awaiting the sukuk auction on 30 September before the balance is placed"
	check = checkAllocation(1_000_000, byCode, rules, partial, false)
	if len(check.Violations) != 0 {
		t.Fatalf("a justified partial allocation should be accepted: %s", ruleCodes(check))
	}
	if len(check.Warnings) == 0 || !strings.Contains(check.Warnings[len(check.Warnings)-1], "left in cash pending approval") {
		t.Fatalf("the remainder should be called out: %v", check.Warnings)
	}

	// With no cash-like class there is nothing to hold the remainder.
	noCash := universe()[1:]
	byCode, rules = lookups(noCash)
	check = checkAllocation(1_000_000, byCode, rules, partial, false)
	if !strings.Contains(check.Violations[0].Message, "cash-like asset class") {
		t.Fatalf("got %q, want a refusal about the cash-like class", check.Violations[0].Message)
	}
}

// A legacy capture records what the firm already holds, so its breaches are
// reported and never refused.
func TestCheckAllocationNeverRefusesALegacyCapture(t *testing.T) {
	byCode, rules := lookups(universe())
	input := AllocationInput{Lines: lines("CASH", 2.0, "FD", 80.0, "SUKUK", 35.0)}

	check := checkAllocation(20_000_000, byCode, rules, input, true)
	if len(check.Violations) != 0 {
		t.Fatalf("a legacy capture should refuse nothing: %s", ruleCodes(check))
	}
	if len(check.Warnings) < 3 {
		t.Fatalf("every finding should survive as a warning: %v", check.Warnings)
	}
	if len(check.Lines) != 3 {
		t.Fatalf("the holdings should still be recorded: %d lines", len(check.Lines))
	}
}

/* ---- The suggestion engine ---- */

func totalOf(suggestion []AllocationLineInput) float64 {
	total := 0.0
	for _, line := range suggestion {
		total += line.Pct
	}
	return round2(total)
}

func TestBalanceToHundredLeavesBalancedTargetsAlone(t *testing.T) {
	classes := universe()
	_, rules := lookups(classes)

	suggestion, err := balanceToHundred(classes, rules)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if totalOf(suggestion) != 100 {
		t.Fatalf("total: got %v, want 100", totalOf(suggestion))
	}
	for _, line := range suggestion {
		if line.Pct != map[string]float64{"CASH": 20, "FD": 45, "SUKUK": 35}[line.AssetClassCode] {
			t.Fatalf("targets already summing to 100 should be returned as they are: %+v", suggestion)
		}
	}
}

func TestBalanceToHundredFillsAndTrimsWithinTheBands(t *testing.T) {
	short := universe()
	short[0].TargetPct, short[1].TargetPct, short[2].TargetPct = 10, 30, 20 // sums to 60
	_, rules := lookups(short)

	suggestion, err := balanceToHundred(short, rules)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if totalOf(suggestion) != 100 {
		t.Fatalf("a short set of targets should be filled to 100: got %v", totalOf(suggestion))
	}
	for i, line := range suggestion {
		if line.Pct < short[i].MinPct || line.Pct > short[i].MaxPct {
			t.Fatalf("%s at %.2f%% left its band %.2f–%.2f", line.AssetClassCode, line.Pct, short[i].MinPct, short[i].MaxPct)
		}
	}

	over := universe()
	over[0].TargetPct, over[1].TargetPct, over[2].TargetPct = 40, 60, 40 // sums to 140
	_, rules = lookups(over)

	suggestion, err = balanceToHundred(over, rules)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if totalOf(suggestion) != 100 {
		t.Fatalf("an over-subscribed set of targets should be trimmed to 100: got %v", totalOf(suggestion))
	}
}

func TestBalanceToHundredRefusesBandsThatCannotReachOneHundred(t *testing.T) {
	narrow := []models.AssetClass{
		{ID: "cls-cash", Code: "CASH", Name: "Cash", MinPct: 5, TargetPct: 5, MaxPct: 10},
		{ID: "cls-fd", Code: "FD", Name: "Fixed deposits", MinPct: 10, TargetPct: 10, MaxPct: 20},
	}
	_, rules := lookups(narrow)

	if _, err := balanceToHundred(narrow, rules); err == nil {
		t.Fatal("maxima summing to 30% cannot reach 100% and should be refused")
	}
}

/* ---- The bands themselves ---- */

func TestValidateBand(t *testing.T) {
	cases := []struct {
		name                string
		min, target, max    float64
		wantErr, wantSubstr string
	}{
		{name: "a sensible band", min: 5, target: 20, max: 40},
		{name: "a fixed weight", min: 20, target: 20, max: 20},
		{name: "negative minimum", min: -1, target: 20, max: 40, wantErr: "yes", wantSubstr: "0 to 100"},
		{name: "maximum above 100", min: 5, target: 20, max: 101, wantErr: "yes", wantSubstr: "0 to 100"},
		{name: "inverted band", min: 50, target: 20, max: 40, wantErr: "yes", wantSubstr: "cannot exceed"},
		{name: "target outside the band", min: 5, target: 50, max: 40, wantErr: "yes", wantSubstr: "must sit between"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := validateBand("Cash", c.min, c.target, c.max)
			if c.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected refusal: %v", err)
				}
				return
			}
			if err == nil {
				t.Fatal("expected a refusal")
			}
			if !strings.Contains(err.Error(), c.wantSubstr) {
				t.Fatalf("got %q, want it to mention %q", err.Error(), c.wantSubstr)
			}
		})
	}
}
