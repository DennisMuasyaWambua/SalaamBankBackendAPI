package services

import (
	"testing"

	"fundmanagementbackend/internal/models"
)

// The scoring is pinned against the firm's own worked example — the template
// filled in for Salaam Bank Uganda — so a change to the arithmetic that would
// rate a customer differently fails here rather than in production.
//
// Customer type 3, source of wealth 1, political exposure 1; both product
// factors 1; both geographic factors 2; both transactional factors 1. The
// template's summary reads Customer 1.666667, Product 1, Geographic 2,
// Transactional 1 — all four reproduced exactly below.
//
// The total is 5.666667, not the 4.666667 the sample file prints. That cell
// adds only the first three dimensions; the transactional row sits outside
// its SUM. The template's own due diligence table settles which is right:
// Low 4–6, Medium 7–9, High 10–12 is a 4–12 scale, and only four dimensions
// each rated 1–3 reach it — three would top out at 9 and could never reach
// the high band at all. So the sum here is of all four. The example's
// customer lands in the same band either way.

func ratings(weighted map[string]float64, scored map[string]int) []models.AmlRiskAssessmentRating {
	dimensions := map[string]string{
		AmlFactorCustomerType:         models.AmlDimensionCustomer,
		AmlFactorSourceOfWealth:       models.AmlDimensionCustomer,
		AmlFactorPoliticalExposure:    models.AmlDimensionCustomer,
		AmlFactorProductsUsed:         models.AmlDimensionProduct,
		AmlFactorInstrumentComplex:    models.AmlDimensionProduct,
		AmlFactorCountryOfOperation:   models.AmlDimensionGeographic,
		AmlFactorTransactionCountries: models.AmlDimensionGeographic,
		AmlFactorExpectedActivity:     models.AmlDimensionTransactional,
		AmlFactorTransactionBehaviour: models.AmlDimensionTransactional,
	}
	rows := make([]models.AmlRiskAssessmentRating, 0, len(scored))
	for code, rating := range scored {
		weight, ok := weighted[code]
		if !ok {
			weight = 1
		}
		rows = append(rows, models.AmlRiskAssessmentRating{
			FactorCode: code, Dimension: dimensions[code],
			FactorName: code, Weight: weight, Rating: rating,
		})
	}
	return rows
}

// The template's own example: every weight equal, so the weighted mean is the
// plain mean the spreadsheet takes.
var templateExample = map[string]int{
	AmlFactorCustomerType: 3, AmlFactorSourceOfWealth: 1, AmlFactorPoliticalExposure: 1,
	AmlFactorProductsUsed: 1, AmlFactorInstrumentComplex: 1,
	AmlFactorCountryOfOperation: 2, AmlFactorTransactionCountries: 2,
	AmlFactorExpectedActivity: 1, AmlFactorTransactionBehaviour: 1,
}

func TestAmlScoreReproducesTheTemplateWithEqualWeights(t *testing.T) {
	score := scoreAmlRatings(ratings(nil, templateExample))

	for _, check := range []struct {
		dimension string
		want      float64
	}{
		{models.AmlDimensionCustomer, 1.6667},
		{models.AmlDimensionProduct, 1},
		{models.AmlDimensionGeographic, 2},
		{models.AmlDimensionTransactional, 1},
	} {
		if got := score.Dimensions[check.dimension]; got != check.want {
			t.Errorf("%s = %v, want %v", check.dimension, got, check.want)
		}
	}
	if score.Total != 5.6667 {
		t.Errorf("total = %v, want 5.6667", score.Total)
	}
	if score.Level != RatingLow {
		t.Errorf("level = %s, want %s", score.Level, RatingLow)
	}
	if score.DueDiligence != AmlDueDiligenceStandard {
		t.Errorf("due diligence = %q, want %q", score.DueDiligence, AmlDueDiligenceStandard)
	}
}

// A dimension's score is the weighted mean of its factors, so weighting the
// one high factor more pulls the dimension — and the total — up. Customer
// type 3 at weight 3 against two 1s at weight 1: (9+1+1)/5 = 2.2, which
// lifts the total from 5.6667 to 6.2 without any rating changing.
func TestAmlScoreWeightsPullTheirDimension(t *testing.T) {
	weights := map[string]float64{AmlFactorCustomerType: 3}
	score := scoreAmlRatings(ratings(weights, templateExample))

	if got := score.Dimensions[models.AmlDimensionCustomer]; got != 2.2 {
		t.Errorf("customer risk = %v, want 2.2", got)
	}
	if score.Total != 6.2 {
		t.Errorf("total = %v, want 6.2", score.Total)
	}
	// Still low: weighting moved the figure, not the band.
	if score.Level != RatingLow {
		t.Errorf("level = %s, want %s", score.Level, RatingLow)
	}
}

// Doubling every weight in a dimension changes nothing: the weights are
// relative, since the dimension divides by their total.
func TestAmlScoreWeightsAreRelative(t *testing.T) {
	plain := scoreAmlRatings(ratings(nil, templateExample))
	doubled := scoreAmlRatings(ratings(map[string]float64{
		AmlFactorCustomerType: 2, AmlFactorSourceOfWealth: 2, AmlFactorPoliticalExposure: 2,
		AmlFactorProductsUsed: 2, AmlFactorInstrumentComplex: 2,
		AmlFactorCountryOfOperation: 2, AmlFactorTransactionCountries: 2,
		AmlFactorExpectedActivity: 2, AmlFactorTransactionBehaviour: 2,
	}, templateExample))

	if plain.Total != doubled.Total {
		t.Errorf("doubling every weight changed the total: %v then %v", plain.Total, doubled.Total)
	}
}

// The scale: all low is 4, all high is 12, and the bands fall where the
// template's due diligence table says they do.
func TestAmlScoreSpansFourToTwelve(t *testing.T) {
	allLow := map[string]int{}
	allHigh := map[string]int{}
	for code := range templateExample {
		allLow[code] = models.AmlRatingLow
		allHigh[code] = models.AmlRatingHigh
	}

	low := scoreAmlRatings(ratings(nil, allLow))
	if low.Total != 4 || low.Level != RatingLow {
		t.Errorf("all low = %v/%s, want 4/%s", low.Total, low.Level, RatingLow)
	}
	high := scoreAmlRatings(ratings(nil, allHigh))
	if high.Total != 12 || high.Level != RatingHigh {
		t.Errorf("all high = %v/%s, want 12/%s", high.Total, high.Level, RatingHigh)
	}
	if high.DueDiligence != AmlDueDiligenceEDD {
		t.Errorf("all high calls for %q, want %q", high.DueDiligence, AmlDueDiligenceEDD)
	}
}

// The band edges, read as the template's integer ranges: 4–6 low, 7–9
// medium, 10–12 high. A fraction between two of its rows falls in the lower
// band, which is the only reading that leaves no score unplaced.
func TestAmlLevelBands(t *testing.T) {
	for _, check := range []struct {
		total float64
		level string
	}{
		{4, RatingLow}, {6, RatingLow}, {6.99, RatingLow},
		{7, RatingMedium}, {9, RatingMedium}, {9.99, RatingMedium},
		{10, RatingHigh}, {12, RatingHigh},
	} {
		level, _ := amlLevelFor(check.total)
		if level != check.level {
			t.Errorf("total %v = %s, want %s", check.total, level, check.level)
		}
	}
}

// A dimension nothing has been rated in yet is left out rather than counted
// as nought, so a half-finished draft shows what it has instead of a total
// that reads as a low-risk customer.
func TestAmlScoreIgnoresUnratedDimensions(t *testing.T) {
	score := scoreAmlRatings(ratings(nil, map[string]int{
		AmlFactorCustomerType: 3, AmlFactorSourceOfWealth: 3, AmlFactorPoliticalExposure: 3,
	}))
	if got := score.Dimensions[models.AmlDimensionCustomer]; got != 3 {
		t.Errorf("customer risk = %v, want 3", got)
	}
	if _, rated := score.Dimensions[models.AmlDimensionProduct]; rated {
		t.Error("product risk was scored with nothing rated in it")
	}
	if score.Total != 3 {
		t.Errorf("total = %v, want 3 — only the rated dimension counts", score.Total)
	}
}

// ratingForLookup matches exact values, case- and whitespace-insensitively,
// and falls back to the factor's own default for anything unmatched — never
// silently to "low".
func TestRatingForLookup(t *testing.T) {
	rules := []models.AmlRiskFactorRule{
		{MatchValue: "INDIVIDUAL", Rating: 1},
		{MatchValue: "CORPORATE", Rating: 2},
	}
	if got := ratingForLookup(rules, "corporate", 9); got != 2 {
		t.Errorf("exact match (case-insensitive) = %d, want 2", got)
	}
	if got := ratingForLookup(rules, "  INDIVIDUAL  ", 9); got != 1 {
		t.Errorf("match with surrounding whitespace = %d, want 1", got)
	}
	if got := ratingForLookup(rules, "PENSION", 9); got != 9 {
		t.Errorf("unmatched value = %d, want the default rating 9", got)
	}
	if got := ratingForLookup(rules, "", 9); got != 9 {
		t.Errorf("blank value = %d, want the default rating 9", got)
	}
}

// ratingForThreshold places a value in the first band it does not exceed,
// and a catch-all row (no upper bound) wins over anything higher than every
// finite band.
func TestRatingForThreshold(t *testing.T) {
	rules := []models.AmlRiskFactorRule{
		{UpperBound: amlFloat(1_000_000), Rating: 1},
		{UpperBound: amlFloat(10_000_000), Rating: 2},
		{UpperBound: nil, Rating: 3},
	}
	for _, check := range []struct {
		amount float64
		want   int
	}{
		{0, 1}, {1_000_000, 1}, {1_000_000.01, 2},
		{10_000_000, 2}, {10_000_001, 3}, {1_000_000_000, 3},
	} {
		if got := ratingForThreshold(rules, check.amount, 9); got != check.want {
			t.Errorf("amount %v = %d, want %d", check.amount, got, check.want)
		}
	}
	if got := ratingForThreshold(nil, 500, 9); got != 9 {
		t.Errorf("no rules at all = %d, want the default rating 9", got)
	}
}

// Political exposure is a boolean, keyed TRUE/FALSE, not left-alone-means-low:
// a factor with no rules for either value falls to the configured default,
// the same as any other unmatched lookup.
func TestPoliticalExposureIsALookupOnTrueFalse(t *testing.T) {
	factor := models.AmlRiskFactor{
		Code: AmlFactorPoliticalExposure, RuleType: models.AmlRuleLookup,
		DefaultRating: models.AmlRatingMedium,
		Rules: []models.AmlRiskFactorRule{
			{MatchValue: "TRUE", Rating: models.AmlRatingHigh},
			{MatchValue: "FALSE", Rating: models.AmlRatingLow},
		},
	}
	if rating, _ := computeFactorRating(factor, amlScoringContext{IsPEP: true}); rating != models.AmlRatingHigh {
		t.Errorf("PEP = %d, want HIGH", rating)
	}
	if rating, _ := computeFactorRating(factor, amlScoringContext{IsPEP: false}); rating != models.AmlRatingLow {
		t.Errorf("not PEP = %d, want LOW", rating)
	}
}

// Transaction countries takes the worst of the countries actually declared,
// not an average and not just the first one — the point of the factor is
// that one bad jurisdiction is enough.
func TestTransactionCountriesTakesTheWorstDeclared(t *testing.T) {
	factor := models.AmlRiskFactor{
		Code: AmlFactorTransactionCountries, RuleType: models.AmlRuleLookup,
		DefaultRating: models.AmlRatingLow,
		Rules: []models.AmlRiskFactorRule{
			{MatchValue: "KENYA", Rating: models.AmlRatingLow},
			{MatchValue: "UGANDA", Rating: models.AmlRatingMedium},
			{MatchValue: "NORTH KOREA", Rating: models.AmlRatingHigh},
		},
	}
	rating, basis := computeFactorRating(factor, amlScoringContext{
		TransactionCountries: "Kenya, Uganda, North Korea",
	})
	if rating != models.AmlRatingHigh {
		t.Errorf("worst of three declared = %d, want HIGH", rating)
	}
	if basis == "" {
		t.Error("basis should name which country drove the rating")
	}

	// Nothing declared: the factor's own default, not a crash.
	rating, _ = computeFactorRating(factor, amlScoringContext{})
	if rating != models.AmlRatingLow {
		t.Errorf("nothing declared = %d, want the factor's default LOW", rating)
	}
}

// Every factor the template carries is seeded, under the dimension it
// belongs to, so a fresh install assesses the whole grid.
func TestDefaultAmlFactorsCoverEveryDimension(t *testing.T) {
	if len(defaultAmlFactors) != 9 {
		t.Fatalf("the template carries 9 factors, the defaults carry %d", len(defaultAmlFactors))
	}
	counts := map[string]int{}
	for _, seed := range defaultAmlFactors {
		if seed.Factor.Weight <= 0 {
			t.Errorf("%s is seeded with a weight of %g", seed.Factor.Code, seed.Factor.Weight)
		}
		if len(seed.Rules) == 0 && seed.Factor.Code != AmlFactorCountryOfOperation &&
			seed.Factor.Code != AmlFactorTransactionCountries {
			t.Errorf("%s is seeded with no rules, so it will always score its default rating", seed.Factor.Code)
		}
		counts[seed.Factor.Dimension]++
	}
	for _, dimension := range models.AmlDimensions {
		if counts[dimension] == 0 {
			t.Errorf("%s has no factor seeded against it", dimension)
		}
	}
}
