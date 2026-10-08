package services

// The senior risk desk's half of the onboarding chain: it defines what is
// collected from a client, not only what each answer counts for. These cover
// the join between the two — a question the senior officer defines, an answer
// the clerk gives, and the rating the risk officer then decides on.
//
// The thing worth protecting here is that an answer can never be recorded
// that the factor's own rules could not match. An answer like that would
// score at the default rating and read on the assessment as though nobody had
// asked the question at all, which is the one failure that would be invisible
// to every desk in the chain.

import (
	"strings"
	"testing"

	"fundmanagementbackend/internal/models"
)

// selectFactor is a custom SELECT question with its scoring table, as the
// senior risk officer would create one.
func selectFactor() models.AmlRiskFactor {
	return models.AmlRiskFactor{
		ID: "f1", Code: "CASH_INTENSIVE", Dimension: models.AmlDimensionCustomer,
		Name: "Cash-intensive business", Prompt: "Is the client's business cash intensive?",
		Source: models.AmlFactorCustom, InputType: models.AmlInputSelect,
		RuleType: models.AmlRuleLookup, Weight: 1, DefaultRating: models.AmlRatingMedium,
		Rules: []models.AmlRiskFactorRule{
			{MatchValue: "NOT_CASH", Rating: models.AmlRatingLow, SortOrder: 0},
			{MatchValue: "PARTLY_CASH", Rating: models.AmlRatingMedium, SortOrder: 1},
			{MatchValue: "MOSTLY_CASH", Rating: models.AmlRatingHigh, SortOrder: 2},
		},
	}
}

func numberFactor() models.AmlRiskFactor {
	return models.AmlRiskFactor{
		ID: "f2", Code: "STAFF_COUNT", Dimension: models.AmlDimensionCustomer,
		Name: "Employees", Prompt: "How many people does the client employ?",
		Source: models.AmlFactorCustom, InputType: models.AmlInputNumber,
		RuleType: models.AmlRuleThreshold, Weight: 1, DefaultRating: models.AmlRatingMedium,
		Rules: []models.AmlRiskFactorRule{
			{UpperBound: amlFloat(10), Rating: models.AmlRatingHigh, SortOrder: 0},
			{UpperBound: nil, Rating: models.AmlRatingLow, SortOrder: 1},
		},
	}
}

func booleanFactor() models.AmlRiskFactor {
	return models.AmlRiskFactor{
		ID: "f3", Code: "ADVERSE_MEDIA", Dimension: models.AmlDimensionCustomer,
		Name: "Adverse media", Prompt: "Has adverse media been found on the client?",
		Source: models.AmlFactorCustom, InputType: models.AmlInputBoolean,
		RuleType: models.AmlRuleLookup, Weight: 1, DefaultRating: models.AmlRatingMedium,
		Rules: []models.AmlRiskFactorRule{
			{MatchValue: "FALSE", Rating: models.AmlRatingLow, SortOrder: 0},
			{MatchValue: "TRUE", Rating: models.AmlRatingHigh, SortOrder: 1},
		},
	}
}

/* ---- The input type decides how answers are scored ---- */

func TestRuleTypeFollowsFromTheInputType(t *testing.T) {
	for _, check := range []struct {
		inputType string
		want      string
	}{
		{models.AmlInputNumber, models.AmlRuleThreshold},
		{models.AmlInputSelect, models.AmlRuleLookup},
		{models.AmlInputBoolean, models.AmlRuleLookup},
	} {
		if got := ruleTypeForInput(check.inputType); got != check.want {
			t.Errorf("%s scores by %s, want %s", check.inputType, got, check.want)
		}
	}
}

/* ---- An answer the rules could not match is refused, not stored ---- */

func TestSelectAnswerMustBeOneOfTheOfferedOptions(t *testing.T) {
	factor := selectFactor()

	// Case and surrounding space are the clerk's, not the answer's.
	for _, raw := range []string{"MOSTLY_CASH", "mostly_cash", "  MostLy_Cash  "} {
		got, err := normaliseAmlAnswer(factor, raw)
		if err != nil {
			t.Fatalf("%q was refused: %v", raw, err)
		}
		if got != "MOSTLY_CASH" {
			t.Errorf("%q normalised to %q, want MOSTLY_CASH", raw, got)
		}
	}

	// An option the senior officer never offered has no rating, so it must
	// not be recorded as though it had one.
	if _, err := normaliseAmlAnswer(factor, "ALL_CASH"); err == nil {
		t.Fatal("an answer outside the factor's own options was accepted")
	} else if !strings.Contains(err.Error(), "NOT_CASH") {
		t.Errorf("the refusal should name the options on offer, got %q", err)
	}
}

func TestSelectQuestionWithNoScoringTableSaysSo(t *testing.T) {
	factor := selectFactor()
	factor.Rules = nil

	_, err := normaliseAmlAnswer(factor, "ANYTHING")
	if err == nil {
		t.Fatal("a question with no options accepted an answer")
	}
	// The clerk cannot fix this; the senior risk officer has to.
	if !strings.Contains(err.Error(), "senior risk officer") {
		t.Errorf("the refusal should say whose move it is, got %q", err)
	}
}

func TestNumberAnswerMustBeANonNegativeNumber(t *testing.T) {
	factor := numberFactor()

	got, err := normaliseAmlAnswer(factor, " 42 ")
	if err != nil {
		t.Fatalf("42 was refused: %v", err)
	}
	if got != "42" {
		t.Errorf("stored %q, want 42", got)
	}

	for _, raw := range []string{"", "a few", "-1"} {
		if _, err := normaliseAmlAnswer(factor, raw); err == nil {
			t.Errorf("%q was accepted as an answer to a number question", raw)
		}
	}
}

func TestBooleanAnswerIsNormalisedToTheKeysTheRulesUse(t *testing.T) {
	factor := booleanFactor()

	for _, raw := range []string{"true", "YES", "y", "1"} {
		if got, err := normaliseAmlAnswer(factor, raw); err != nil || got != "TRUE" {
			t.Errorf("%q → %q, %v; want TRUE", raw, got, err)
		}
	}
	for _, raw := range []string{"false", "NO", "n", "0"} {
		if got, err := normaliseAmlAnswer(factor, raw); err != nil || got != "FALSE" {
			t.Errorf("%q → %q, %v; want FALSE", raw, got, err)
		}
	}
	if _, err := normaliseAmlAnswer(factor, "maybe"); err == nil {
		t.Error("a yes/no question accepted \"maybe\"")
	}
}

// The normalised yes/no is the same token boolToken produces for the built-in
// Political Exposure factor, which is what lets one rules table serve both.
func TestBooleanAnswersAgreeWithTheBuiltInBoolToken(t *testing.T) {
	factor := booleanFactor()
	for _, flag := range []bool{true, false} {
		got, err := normaliseAmlAnswer(factor, boolToken(flag))
		if err != nil {
			t.Fatalf("boolToken(%v) was refused: %v", flag, err)
		}
		if got != boolToken(flag) {
			t.Errorf("boolToken(%v) = %q but normalised to %q", flag, boolToken(flag), got)
		}
	}
}

/* ---- A defined question is refused a table its answers cannot match ---- */

func TestBooleanQuestionRulesMustBeKeyedTrueAndFalse(t *testing.T) {
	factor := booleanFactor()

	_, err := buildFactorRules(factor, []AmlFactorRuleInput{
		{MatchValue: "TRUE", Rating: models.AmlRatingHigh},
		{MatchValue: "FALSE", Rating: models.AmlRatingLow},
	})
	if err != nil {
		t.Fatalf("TRUE/FALSE was refused: %v", err)
	}

	// Anything else could never be produced by an answer, so the table would
	// score every client at the default rating without saying why.
	_, err = buildFactorRules(factor, []AmlFactorRuleInput{
		{MatchValue: "YES", Rating: models.AmlRatingHigh},
		{MatchValue: "NO", Rating: models.AmlRatingLow},
	})
	if err == nil {
		t.Fatal("a yes/no question accepted rules keyed YES/NO, which no answer can match")
	}
}

func TestThresholdRulesComeBackInScoringOrder(t *testing.T) {
	factor := numberFactor()

	rules, err := buildFactorRules(factor, []AmlFactorRuleInput{
		{UpperBound: nil, Rating: models.AmlRatingLow},
		{UpperBound: amlFloat(100), Rating: models.AmlRatingMedium},
		{UpperBound: amlFloat(10), Rating: models.AmlRatingHigh},
	})
	if err != nil {
		t.Fatalf("a threshold table was refused: %v", err)
	}
	// ratingForThreshold takes the first band a value does not exceed, so the
	// catch-all has to be last however it was sent.
	if rules[0].UpperBound == nil || *rules[0].UpperBound != 10 {
		t.Errorf("first band = %v, want 10", rules[0].UpperBound)
	}
	if rules[len(rules)-1].UpperBound != nil {
		t.Error("the catch-all band is not last")
	}
}

func TestOnlyOneThresholdRowMayBeTheCatchAll(t *testing.T) {
	_, err := buildFactorRules(numberFactor(), []AmlFactorRuleInput{
		{UpperBound: nil, Rating: models.AmlRatingLow},
		{UpperBound: nil, Rating: models.AmlRatingHigh},
	})
	if err == nil {
		t.Fatal("two catch-all bands were accepted")
	}
}

/* ---- The clerk's answer is what the risk officer's score is built on ---- */

func TestCustomAnswersScoreThroughTheirOwnRules(t *testing.T) {
	ctx := amlScoringContext{Answers: map[string]string{
		"CASH_INTENSIVE": "MOSTLY_CASH",
		"STAFF_COUNT":    "4",
		"ADVERSE_MEDIA":  "TRUE",
	}}

	for _, check := range []struct {
		factor models.AmlRiskFactor
		want   int
	}{
		{selectFactor(), models.AmlRatingHigh},  // MOSTLY_CASH
		{numberFactor(), models.AmlRatingHigh},  // 4, inside the ≤10 band
		{booleanFactor(), models.AmlRatingHigh}, // TRUE
	} {
		rating, basis := computeFactorRating(check.factor, ctx)
		if rating != check.want {
			t.Errorf("%s rated %d, want %d (basis %q)", check.factor.Code, rating, check.want, basis)
		}
		if basis == "" {
			t.Errorf("%s gave no basis for its rating", check.factor.Code)
		}
	}
}

// A number answer is kept as text, since the answers table cannot know what
// any one question asks for. It still has to band as a number.
func TestNumberAnswersBandAsNumbersNotText(t *testing.T) {
	factor := numberFactor()

	// 9 ≤ 10 is high; 100 falls to the catch-all and is low. Compared as
	// text, "100" sorts below "9" and both would land in the same band.
	for _, check := range []struct {
		answer string
		want   int
	}{
		{"9", models.AmlRatingHigh},
		{"100", models.AmlRatingLow},
	} {
		ctx := amlScoringContext{Answers: map[string]string{factor.Code: check.answer}}
		if rating, _ := computeFactorRating(factor, ctx); rating != check.want {
			t.Errorf("%s employees rated %d, want %d", check.answer, rating, check.want)
		}
	}
}

// An unanswered question has to be distinguishable from one that was never
// asked: both fall back to the default rating, but only one is a gap the
// clerk can close.
func TestUnansweredQuestionsSayTheyWereNotAnswered(t *testing.T) {
	empty := amlScoringContext{}

	for _, factor := range []models.AmlRiskFactor{selectFactor(), numberFactor(), booleanFactor()} {
		rating, basis := computeFactorRating(factor, empty)
		if rating != factor.DefaultRating {
			t.Errorf("%s rated %d with nothing answered, want the default %d",
				factor.Code, rating, factor.DefaultRating)
		}
		if !strings.Contains(basis, "Not answered") {
			t.Errorf("%s basis = %q, want it to say the question was not answered", factor.Code, basis)
		}
	}

	// A built-in factor with nothing captured reads differently, because
	// there is no question behind it to have gone unanswered.
	builtIn := models.AmlRiskFactor{
		Code: AmlFactorSourceOfWealth, Source: models.AmlFactorBuiltIn,
		RuleType: models.AmlRuleLookup, DefaultRating: models.AmlRatingMedium,
	}
	if _, basis := computeFactorRating(builtIn, empty); !strings.Contains(basis, "No input captured") {
		t.Errorf("built-in basis = %q, want it to read as a gap in the file", basis)
	}
}

/* ---- The live preview and the save agree on what an answer means ---- */

func TestPreviewScoresTheSameAnswersTheSaveWouldStore(t *testing.T) {
	factors := []models.AmlRiskFactor{selectFactor(), numberFactor(), booleanFactor()}

	got := previewAnswers(factors, map[string]string{
		"CASH_INTENSIVE": "mostly_cash",
		"ADVERSE_MEDIA":  "yes",
	})
	want := map[string]string{"CASH_INTENSIVE": "MOSTLY_CASH", "ADVERSE_MEDIA": "TRUE"}

	if len(got) != len(want) {
		t.Fatalf("preview normalised %d answers, want %d: %v", len(got), len(want), got)
	}
	for code, value := range want {
		if got[code] != value {
			t.Errorf("%s previewed as %q, want %q", code, got[code], value)
		}
	}
}

// A preview is redrawn on every keystroke, so a half-typed answer shows the
// score so far rather than the error a save would raise. This is the one
// place the two paths are allowed to differ, and it only ever drops an
// answer — it never invents a rating for one.
func TestPreviewDropsAnswersItCannotScoreRatherThanFailing(t *testing.T) {
	factors := []models.AmlRiskFactor{selectFactor(), numberFactor()}

	got := previewAnswers(factors, map[string]string{
		"CASH_INTENSIVE": "ALL_CASH", // never offered
		"STAFF_COUNT":    "-",        // mid-keystroke
		"NO_SUCH_FACTOR": "whatever",
	})
	if len(got) != 0 {
		t.Errorf("preview kept answers it cannot score: %v", got)
	}
}

func TestPreviewIgnoresAnswersSentForBuiltInFactors(t *testing.T) {
	builtIn := models.AmlRiskFactor{
		Code: AmlFactorSourceOfWealth, Source: models.AmlFactorBuiltIn,
		InputType: models.AmlInputSelect, RuleType: models.AmlRuleLookup,
	}
	got := previewAnswers([]models.AmlRiskFactor{builtIn},
		map[string]string{AmlFactorSourceOfWealth: "SALARY"})

	// A built-in factor reads its own field of the form; an answer posted
	// against it must not shadow that.
	if len(got) != 0 {
		t.Errorf("a built-in factor took an answer: %v", got)
	}
}
