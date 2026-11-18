package services

// The customer AML/CFT/CPF risk assessment, computed at onboarding.
//
// Every rating on it is computed, not picked: each factor reads one piece of
// the client's own captured data and looks it up against that factor's rule
// table (aml_risk_factors.go) to get a rating, exactly the way a weight
// turns a rating into the factor's share of its dimension. Saving the
// client's onboarding details recomputes the whole assessment from whatever
// is on file at that moment, so the figure on screen is always what today's
// data and today's rules say — never a stale manual judgement call.
//
// How it scores, which is the whole of it:
//
//	factor rating   = the client's captured value, looked up in that
//	                  factor's rule table; the factor's default rating
//	                  where nothing matches or nothing was captured
//	dimension score = Σ(weight × rating) ÷ Σ(weight), over the factors in
//	                  that dimension — a weighted mean, so the score sits
//	                  in 1–3 whatever the weights are
//	total score     = the four dimension scores added, so 4–12
//	risk level      = LOW below 7, MEDIUM below 10, HIGH at 10 and above
//
// Those bands are the firm's template's own — Low 4–6, Medium 7–9, High
// 10–12 — read as thresholds so a fractional score has somewhere to fall.
//
// The scoring summary and the weight and rating each factor carried are
// written onto the assessment when it is computed. A later retuning of a
// weight or a rule changes what the next save computes; it never restates a
// rating already made — which is why only a DRAFT (or a rejected,
// superseded draft) is ever recomputed. Once reviewed, an assessment is
// evidence of a decision the firm made on a given day under a given
// calibration, and is never rewritten under the reviewer.

import (
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"fundmanagementbackend/internal/branding"
	"fundmanagementbackend/internal/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// The band thresholds, on the 4–12 scale the four dimensions add up to.
// A score below amlMediumFrom is low; below amlHighFrom, medium; at or above
// it, high.
const (
	amlMediumFrom = 7.0
	amlHighFrom   = 10.0
)

// The due diligence each band calls for, in the template's own words.
const (
	AmlDueDiligenceStandard = "Standard KYC/CDD"
	AmlDueDiligenceEnhanced = "Enhanced documentation, closer monitoring"
	AmlDueDiligenceEDD      = "EDD, senior approval, STRs"
)

// AmlRiskBand is one row of the template's due diligence table.
type AmlRiskBand struct {
	Level string `json:"level"`
	// The band as it reads on the template, e.g. "4 – 6".
	Range string `json:"range"`
	// Inclusive lower bound and exclusive upper bound on the total score.
	From         float64 `json:"from"`
	To           float64 `json:"to"`
	DueDiligence string  `json:"due_diligence"`
}

// AmlRiskBands is the due diligence table, lowest band first. The ranges are
// worked out from the number of dimensions rather than written down twice, so
// they stay true to the scale the scores are actually on.
func AmlRiskBands() []AmlRiskBand {
	dimensions := float64(len(models.AmlDimensions))
	return []AmlRiskBand{
		{
			Level: RatingLow, From: dimensions, To: amlMediumFrom,
			Range:        fmt.Sprintf("%g – %g", dimensions, amlMediumFrom-1),
			DueDiligence: AmlDueDiligenceStandard,
		},
		{
			Level: RatingMedium, From: amlMediumFrom, To: amlHighFrom,
			Range:        fmt.Sprintf("%g – %g", amlMediumFrom, amlHighFrom-1),
			DueDiligence: AmlDueDiligenceEnhanced,
		},
		{
			Level: RatingHigh, From: amlHighFrom, To: dimensions * 3,
			Range:        fmt.Sprintf("%g – %g", amlHighFrom, dimensions*3),
			DueDiligence: AmlDueDiligenceEDD,
		},
	}
}

// amlLevelFor places a total score in its band.
func amlLevelFor(total float64) (level, dueDiligence string) {
	switch {
	case total >= amlHighFrom:
		return RatingHigh, AmlDueDiligenceEDD
	case total >= amlMediumFrom:
		return RatingMedium, AmlDueDiligenceEnhanced
	default:
		return RatingLow, AmlDueDiligenceStandard
	}
}

// AmlScore is what a set of ratings comes to.
type AmlScore struct {
	Dimensions   map[string]float64
	Total        float64
	Level        string
	DueDiligence string
}

// scoreAmlRatings works the ratings up into the scoring summary. Only
// dimensions with something rated in them contribute: a half-finished draft
// scores what it has.
func scoreAmlRatings(ratings []models.AmlRiskAssessmentRating) AmlScore {
	type bucket struct{ weighted, weight float64 }
	buckets := map[string]*bucket{}
	for _, rating := range ratings {
		if rating.Rating <= 0 || rating.Weight <= 0 {
			continue
		}
		entry, ok := buckets[rating.Dimension]
		if !ok {
			entry = &bucket{}
			buckets[rating.Dimension] = entry
		}
		entry.weighted += rating.Weight * float64(rating.Rating)
		entry.weight += rating.Weight
	}

	score := AmlScore{Dimensions: map[string]float64{}}
	for _, dimension := range models.AmlDimensions {
		entry, ok := buckets[dimension]
		if !ok || entry.weight == 0 {
			continue
		}
		value := round4(entry.weighted / entry.weight)
		score.Dimensions[dimension] = value
		score.Total += value
	}
	score.Total = round4(score.Total)
	score.Level, score.DueDiligence = amlLevelFor(score.Total)
	return score
}

/* ---- Turning the client's own data into a rating -----------------------
   Each factor is wired here, by code, to the one piece of the client's file
   it reads. This wiring — which field feeds which factor — is a system
   design decision; what counts as low, medium or high within that field is
   the firm's own policy, set as that factor's rules. */

// amlScoringContext is everything a factor's rule might need, read off one
// client's file at the moment the assessment is computed.
type amlScoringContext struct {
	ClientType             string
	Country                string // nationality, or place of incorporation
	IsPEP                  bool
	SourceOfFundsCategory  string
	ExpectedProduct        string
	TransactionCountries   string // comma-separated
	ExpectedActivityAmount float64
	TransactionPattern     string

	// The clerk's answers to the senior risk desk's own questions, keyed by
	// factor code. Where the fields above are the template's — each wired in
	// code to the factor that reads it — these are open-ended, so a factor
	// added today finds its input here without a release.
	Answers map[string]string
}

// amlContextFor reads the scoring inputs off a loaded client profile. tx is
// whatever connection the caller is already working on, so this reads inside
// the same transaction a client save is writing in.
func amlContextFor(tx *gorm.DB, profile *models.ClientProfile) (amlScoringContext, error) {
	ctx := amlScoringContext{ClientType: profile.ClientType}

	if profile.IndividualDetails != nil {
		ctx.Country = profile.IndividualDetails.Nationality
	}
	if profile.CorporateDetails != nil {
		ctx.Country = profile.CorporateDetails.PlaceOfIncorporation
		for _, owner := range profile.CorporateDetails.BeneficialOwners {
			if owner.IsPEP {
				ctx.IsPEP = true
				break
			}
		}
	}

	var aml models.ClientAmlProfile
	err := tx.Where("client_id = ?", profile.ClientID).First(&aml).Error
	if err == nil {
		if aml.IsPEP {
			ctx.IsPEP = true
		}
		ctx.SourceOfFundsCategory = aml.SourceOfFundsCategory
		ctx.ExpectedProduct = aml.ExpectedProduct
		ctx.TransactionCountries = aml.TransactionCountries
		ctx.ExpectedActivityAmount = aml.ExpectedActivityAmount
		ctx.TransactionPattern = aml.TransactionPattern
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return ctx, err
	}

	var answers []models.ClientAmlAnswer
	if err := tx.Where("client_id = ?", profile.ClientID).Find(&answers).Error; err != nil {
		return ctx, err
	}
	ctx.Answers = make(map[string]string, len(answers))
	for _, answer := range answers {
		ctx.Answers[answer.FactorCode] = answer.Value
	}
	return ctx, nil
}

// amlLookupInput is the raw value a LOOKUP factor reads off the context —
// blank where nothing has been captured for it yet.
func amlLookupInput(code string, ctx amlScoringContext) string {
	switch code {
	case AmlFactorCustomerType:
		return ctx.ClientType
	case AmlFactorSourceOfWealth:
		return ctx.SourceOfFundsCategory
	case AmlFactorPoliticalExposure:
		return boolToken(ctx.IsPEP)
	case AmlFactorProductsUsed, AmlFactorInstrumentComplex:
		return ctx.ExpectedProduct
	case AmlFactorCountryOfOperation:
		return ctx.Country
	case AmlFactorTransactionCountries:
		return ctx.TransactionCountries
	case AmlFactorTransactionBehaviour:
		return ctx.TransactionPattern
	default:
		// Not one of the template's factors, so its input is whatever the
		// clerk answered to the question the senior risk desk attached to it.
		return ctx.Answers[code]
	}
}

// amlThresholdInput is the number a THRESHOLD factor reads off the context.
func amlThresholdInput(code string, ctx amlScoringContext) (float64, bool) {
	switch code {
	case AmlFactorExpectedActivity:
		return ctx.ExpectedActivityAmount, true
	default:
		// As above: a custom NUMBER question's answer is kept as text, since
		// the answers table has no idea what any one question is asking for.
		raw := strings.TrimSpace(ctx.Answers[code])
		if raw == "" {
			return 0, false
		}
		value, err := strconv.ParseFloat(raw, 64)
		if err != nil {
			return 0, false
		}
		return value, true
	}
}

// ratingForLookup finds the rule matching value, case-insensitively and
// trimmed. The factor's default rating stands in for anything unmatched.
func ratingForLookup(rules []models.AmlRiskFactorRule, value string, defaultRating int) int {
	value = strings.ToUpper(strings.TrimSpace(value))
	if value == "" {
		return defaultRating
	}
	for _, rule := range rules {
		if rule.MatchValue == value {
			return rule.Rating
		}
	}
	return defaultRating
}

// ratingForThreshold places value in the first band, ordered by upper bound,
// that it does not exceed. A row with no upper bound is the catch-all.
func ratingForThreshold(rules []models.AmlRiskFactorRule, value float64, defaultRating int) int {
	sorted := make([]models.AmlRiskFactorRule, len(rules))
	copy(sorted, rules)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].UpperBound == nil {
			return false
		}
		if sorted[j].UpperBound == nil {
			return true
		}
		return *sorted[i].UpperBound < *sorted[j].UpperBound
	})
	for _, rule := range sorted {
		if rule.UpperBound == nil || value <= *rule.UpperBound {
			return rule.Rating
		}
	}
	return defaultRating
}

// computeFactorRating is one factor's rating and what it was computed from,
// for display on the assessment.
func computeFactorRating(factor models.AmlRiskFactor, ctx amlScoringContext) (rating int, basis string) {
	if factor.RuleType == models.AmlRuleThreshold {
		value, ok := amlThresholdInput(factor.Code, ctx)
		if !ok {
			return factor.DefaultRating, amlNoInputBasis(factor)
		}
		return ratingForThreshold(factor.Rules, value, factor.DefaultRating),
			fmt.Sprintf("Computed from %s", formatKES(value))
	}

	// TRANSACTION_COUNTRIES reads a comma-separated list; the worst-rated
	// entry decides the factor, the same policy table as a single country.
	if factor.Code == AmlFactorTransactionCountries {
		raw := strings.TrimSpace(amlLookupInput(factor.Code, ctx))
		if raw == "" {
			return factor.DefaultRating, "None declared"
		}
		best, bestName := -1, ""
		for _, part := range strings.Split(raw, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			r := ratingForLookup(factor.Rules, part, factor.DefaultRating)
			if r > best {
				best, bestName = r, part
			}
		}
		if bestName == "" {
			return factor.DefaultRating, "None declared"
		}
		return best, fmt.Sprintf("Highest-risk of those declared: %s", titleCase(bestName))
	}

	value := strings.TrimSpace(amlLookupInput(factor.Code, ctx))
	if value == "" {
		return factor.DefaultRating, amlNoInputBasis(factor)
	}
	if factor.InputType == models.AmlInputBoolean {
		answer := "No"
		if value == "TRUE" {
			answer = "Yes"
		}
		return ratingForLookup(factor.Rules, value, factor.DefaultRating),
			fmt.Sprintf("Answered %s", answer)
	}
	if factor.Source == models.AmlFactorCustom {
		return ratingForLookup(factor.Rules, value, factor.DefaultRating),
			fmt.Sprintf("Answered %s", titleCase(value))
	}
	return ratingForLookup(factor.Rules, value, factor.DefaultRating),
		fmt.Sprintf("Computed from %s", titleCase(value))
}

// amlNoInputBasis says why a factor fell back to its default rating. The two
// cases read alike on a screen but mean different things: a built-in factor
// with nothing captured is a gap in the client's file, while a custom
// question left blank is a question the clerk did not answer.
func amlNoInputBasis(factor models.AmlRiskFactor) string {
	if factor.Source == models.AmlFactorCustom {
		return "Not answered — default rating applied"
	}
	return "No input captured — default rating applied"
}

func formatKES(amount float64) string {
	return "KES " + strconv.FormatFloat(round2(amount), 'f', 2, 64)
}

// titleCase renders a classification code ("BUSINESS_INCOME") as a reader
// would say it ("Business income"). strings.Title is deprecated for not
// handling Unicode casing properly; every value this formats is an
// ASCII code this app itself defined, so that limitation does not apply.
func titleCase(value string) string {
	words := strings.Fields(strings.ToLower(strings.ReplaceAll(value, "_", " ")))
	for i, word := range words {
		if word == "" {
			continue
		}
		words[i] = strings.ToUpper(word[:1]) + word[1:]
	}
	return strings.Join(words, " ")
}

// applyAmlScore writes the scoring summary onto the assessment from its
// Ratings.
func applyAmlScore(assessment *models.AmlRiskAssessment) {
	score := scoreAmlRatings(assessment.Ratings)
	assessment.CustomerScore = score.Dimensions[models.AmlDimensionCustomer]
	assessment.ProductScore = score.Dimensions[models.AmlDimensionProduct]
	assessment.GeographicScore = score.Dimensions[models.AmlDimensionGeographic]
	assessment.TransactionalScore = score.Dimensions[models.AmlDimensionTransactional]
	assessment.TotalScore = score.Total
	assessment.RiskLevel = score.Level
	assessment.DueDiligence = score.DueDiligence
}

// rateAmlFactors runs every factor against one client's captured data. The
// single place a rating is ever produced: the stored assessment and the
// onboarding form's live preview both come through here, so what the clerk
// is shown while filling the form is what gets recorded when they save it.
func rateAmlFactors(factors []models.AmlRiskFactor, ctx amlScoringContext,
	assessmentID string, now time.Time) []models.AmlRiskAssessmentRating {

	ratings := make([]models.AmlRiskAssessmentRating, 0, len(factors))
	for _, factor := range factors {
		rating, basis := computeFactorRating(factor, ctx)
		ratings = append(ratings, models.AmlRiskAssessmentRating{
			ID:           uuid.NewString(),
			AssessmentID: assessmentID,
			FactorID:     factor.ID,
			FactorCode:   factor.Code,
			Dimension:    factor.Dimension,
			FactorName:   factor.Name,
			Weight:       factor.Weight,
			Rating:       rating,
			Basis:        basis,
			SortOrder:    factor.SortOrder,
			CreatedAt:    now,
			UpdatedAt:    now,
		})
	}
	return ratings
}

/* ---- The live preview the onboarding form tabulates ---- */

// AmlPreviewInput is the AML-relevant part of the onboarding form as it
// currently stands on screen — before there is a client to attach it to, and
// before anything is saved.
type AmlPreviewInput struct {
	ClientType string `json:"client_type"`
	// Nationality for an individual, place of incorporation for a corporate:
	// whichever of the two the form is showing.
	Country string `json:"country"`
	// The client's own flag, and whether any director or beneficial owner
	// listed on the form carries one. Either is enough, which is the rule
	// the stored assessment applies too — kept here rather than in the
	// browser so both arrive at it the same way.
	IsPEP                  bool    `json:"is_pep"`
	BeneficialOwnerIsPEP   bool    `json:"beneficial_owner_is_pep"`
	SourceOfFundsCategory  string  `json:"source_of_funds_category"`
	ExpectedProduct        string  `json:"expected_product"`
	TransactionCountries   string  `json:"transaction_countries"`
	ExpectedActivityAmount float64 `json:"expected_activity_amount"`
	TransactionPattern     string  `json:"transaction_pattern"`

	// Answers to the senior risk desk's own questions, keyed by factor code,
	// exactly as the client save carries them — so the figure the clerk
	// watches while filling the form in includes them too.
	Answers map[string]string `json:"aml_answers"`
}

// AmlPreview is what the form tabulates: the same dimensions, scores, band
// and due diligence a saved assessment carries, with no assessment behind it.
type AmlPreview struct {
	Dimensions         []AmlAssessedDimension `json:"dimensions"`
	Bands              []AmlRiskBand          `json:"bands"`
	CustomerScore      float64                `json:"customer_score"`
	ProductScore       float64                `json:"product_score"`
	GeographicScore    float64                `json:"geographic_score"`
	TransactionalScore float64                `json:"transactional_score"`
	TotalScore         float64                `json:"total_score"`
	RiskLevel          string                 `json:"risk_level"`
	DueDiligence       string                 `json:"due_diligence"`
}

// previewAnswers puts the answers on the form into the shape the factors'
// rules match, dropping any it cannot. A preview writes nothing and is
// redrawn on every keystroke, so a half-typed number must show the score so
// far rather than an error the way a save does — which is the one place the
// two paths are deliberately allowed to differ.
func previewAnswers(factors []models.AmlRiskFactor, answers map[string]string) map[string]string {
	if len(answers) == 0 {
		return nil
	}
	normalised := make(map[string]string, len(answers))
	for _, factor := range factors {
		if factor.Source != models.AmlFactorCustom {
			continue
		}
		raw, ok := answers[factor.Code]
		if !ok || strings.TrimSpace(raw) == "" {
			continue
		}
		if value, err := normaliseAmlAnswer(factor, raw); err == nil {
			normalised[factor.Code] = value
		}
	}
	return normalised
}

// PreviewAmlAssessment scores the onboarding form as it stands, without
// writing anything. Read-only and clientless on purpose: the clerk sees what
// the customer scores while they are still filling the form in, and saving
// records exactly this against the client.
func PreviewAmlAssessment(input AmlPreviewInput) (*AmlPreview, error) {
	factors, err := activeAmlFactors()
	if err != nil {
		return nil, err
	}

	ctx := amlScoringContext{
		ClientType:             strings.ToUpper(strings.TrimSpace(input.ClientType)),
		Country:                input.Country,
		IsPEP:                  input.IsPEP || input.BeneficialOwnerIsPEP,
		SourceOfFundsCategory:  input.SourceOfFundsCategory,
		ExpectedProduct:        input.ExpectedProduct,
		TransactionCountries:   input.TransactionCountries,
		ExpectedActivityAmount: input.ExpectedActivityAmount,
		TransactionPattern:     input.TransactionPattern,
		Answers:                previewAnswers(factors, input.Answers),
	}

	ratings := rateAmlFactors(factors, ctx, "", time.Now())
	score := scoreAmlRatings(ratings)

	return &AmlPreview{
		Dimensions:         groupAmlRatings(ratings, score),
		Bands:              AmlRiskBands(),
		CustomerScore:      score.Dimensions[models.AmlDimensionCustomer],
		ProductScore:       score.Dimensions[models.AmlDimensionProduct],
		GeographicScore:    score.Dimensions[models.AmlDimensionGeographic],
		TransactionalScore: score.Dimensions[models.AmlDimensionTransactional],
		TotalScore:         score.Total,
		RiskLevel:          score.Level,
		DueDiligence:       score.DueDiligence,
	}, nil
}

/* ---- Reading an assessment ---- */

// AmlAssessmentView is an assessment with the grid it was scored on, grouped
// as the template prints it.
type AmlAssessmentView struct {
	models.AmlRiskAssessment
	ClientName string                 `json:"client_name"`
	Dimensions []AmlAssessedDimension `json:"dimensions"`
	Bands      []AmlRiskBand          `json:"bands"`
}

// AmlAssessedDimension is one dimension of an assessment: its factors as
// computed, the weights they carried, and what that came to.
type AmlAssessedDimension struct {
	Dimension   string                           `json:"dimension"`
	Name        string                           `json:"name"`
	Ratings     []models.AmlRiskAssessmentRating `json:"ratings"`
	TotalWeight float64                          `json:"total_weight"`
	Score       float64                          `json:"score"`
}

// groupAmlRatings lays a set of computed ratings out dimension by dimension,
// in the template's order, each with what its factors weigh and what the
// dimension came to. Shared by the stored assessment and the onboarding
// form's live preview so the two can never tabulate the same figures
// differently.
func groupAmlRatings(ratings []models.AmlRiskAssessmentRating, score AmlScore) []AmlAssessedDimension {
	byDimension := map[string][]models.AmlRiskAssessmentRating{}
	for _, rating := range ratings {
		byDimension[rating.Dimension] = append(byDimension[rating.Dimension], rating)
	}

	grouped := make([]AmlAssessedDimension, 0, len(models.AmlDimensions))
	for _, dimension := range models.AmlDimensions {
		rows := byDimension[dimension]
		sort.SliceStable(rows, func(i, j int) bool {
			if rows[i].SortOrder != rows[j].SortOrder {
				return rows[i].SortOrder < rows[j].SortOrder
			}
			return rows[i].FactorCode < rows[j].FactorCode
		})
		if rows == nil {
			rows = []models.AmlRiskAssessmentRating{}
		}
		total := 0.0
		for _, row := range rows {
			total += row.Weight
		}
		grouped = append(grouped, AmlAssessedDimension{
			Dimension:   dimension,
			Name:        models.AmlDimensionNames[dimension],
			Ratings:     rows,
			TotalWeight: round4(total),
			Score:       score.Dimensions[dimension],
		})
	}
	return grouped
}

func viewAmlAssessment(assessment models.AmlRiskAssessment, clientName string) *AmlAssessmentView {
	score := scoreAmlRatings(assessment.Ratings)
	return &AmlAssessmentView{
		AmlRiskAssessment: assessment,
		ClientName:        clientName,
		Dimensions:        groupAmlRatings(assessment.Ratings, score),
		Bands:             AmlRiskBands(),
	}
}

func getAmlAssessment(assessmentID string) (*models.AmlRiskAssessment, error) {
	var assessment models.AmlRiskAssessment
	err := DB.Preload("Ratings").Where("id = ?", assessmentID).First(&assessment).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("Risk assessment not found")
		}
		return nil, err
	}
	assessment.AssessmentDate = normaliseDate(assessment.AssessmentDate)
	if assessment.NextReviewDate != nil {
		trimmed := normaliseDate(*assessment.NextReviewDate)
		assessment.NextReviewDate = &trimmed
	}
	return &assessment, nil
}

// GetAmlAssessment returns one assessment in full.
func GetAmlAssessment(assessmentID string) (*AmlAssessmentView, error) {
	assessment, err := getAmlAssessment(assessmentID)
	if err != nil {
		return nil, err
	}
	profile, err := loadClient(DB, assessment.ClientID)
	if err != nil {
		return nil, err
	}
	return viewAmlAssessment(*assessment, clientDisplayName(*profile)), nil
}

// ListClientAmlAssessments returns a client's assessments, newest first.
func ListClientAmlAssessments(clientID string) ([]AmlAssessmentView, error) {
	profile, err := loadClient(DB, clientID)
	if err != nil {
		return nil, err
	}
	var assessments []models.AmlRiskAssessment
	if err := DB.Preload("Ratings").Where("client_id = ?", clientID).
		Order("assessment_date DESC, created_at DESC").Find(&assessments).Error; err != nil {
		return nil, err
	}
	name := clientDisplayName(*profile)
	views := make([]AmlAssessmentView, 0, len(assessments))
	for _, assessment := range assessments {
		assessment.AssessmentDate = normaliseDate(assessment.AssessmentDate)
		if assessment.NextReviewDate != nil {
			trimmed := normaliseDate(*assessment.NextReviewDate)
			assessment.NextReviewDate = &trimmed
		}
		views = append(views, *viewAmlAssessment(assessment, name))
	}
	return views, nil
}

// LatestAmlAssessment is the client's most recent assessment, or nil where
// they have none yet.
func LatestAmlAssessment(clientID string) (*models.AmlRiskAssessment, error) {
	var assessment models.AmlRiskAssessment
	err := DB.Preload("Ratings").Where("client_id = ?", clientID).
		Order("assessment_date DESC, created_at DESC").First(&assessment).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	return &assessment, nil
}

// LatestReviewedAmlAssessment is the client's current, approved assessment,
// or nil where they have none.
func LatestReviewedAmlAssessment(clientID string) (*models.AmlRiskAssessment, error) {
	var assessment models.AmlRiskAssessment
	err := DB.Where("client_id = ? AND status = ?", clientID, models.AmlAssessmentReviewed).
		Order("assessment_date DESC, created_at DESC").First(&assessment).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, nil
		}
		return nil, err
	}
	assessment.AssessmentDate = normaliseDate(assessment.AssessmentDate)
	return &assessment, nil
}

/* ---- Computing it from the client's own file ---- */

// RecomputeAmlAssessment rescans one client's current file and recomputes
// their AML/CFT/CPF assessment from it. Safe to call as often as the file
// changes: a REVIEWED assessment is left untouched — it is the firm's
// decision on record — but a DRAFT, SUBMITTED or REJECTED one is replaced
// outright, since there is nothing in a computed figure worth preserving
// once the data behind it has moved on.
func RecomputeAmlAssessment(actor *models.User, clientID string) (*AmlAssessmentView, error) {
	profile, err := loadClient(DB, clientID)
	if err != nil {
		return nil, err
	}
	var result *models.AmlRiskAssessment
	err = DB.Transaction(func(tx *gorm.DB) error {
		var writeErr error
		result, writeErr = recomputeAmlAssessmentTx(tx, actor, profile)
		return writeErr
	})
	if err != nil {
		return nil, err
	}
	if result == nil {
		// Frozen: the latest assessment is already REVIEWED.
		return GetAmlAssessment((func() string {
			latest, _ := LatestReviewedAmlAssessment(clientID)
			if latest != nil {
				return latest.ID
			}
			return ""
		})())
	}
	return viewAmlAssessment(*result, clientDisplayName(*profile)), nil
}

// recomputeAmlAssessmentTx does the actual work, inside the caller's own
// transaction — CreateClient and UpdateClient call this directly so the
// assessment is always in step with the client row it was just computed
// from, written or not written in the same atomic save.
//
// Returns the new assessment, or nil (and no error) when the latest one on
// file is REVIEWED and so left alone.
func recomputeAmlAssessmentTx(tx *gorm.DB, actor *models.User, profile *models.ClientProfile) (*models.AmlRiskAssessment, error) {
	var latest models.AmlRiskAssessment
	err := tx.Where("client_id = ?", profile.ClientID).
		Order("created_at DESC").First(&latest).Error
	switch {
	case err == nil && latest.Status == models.AmlAssessmentReviewed:
		return nil, nil
	case err != nil && !errors.Is(err, gorm.ErrRecordNotFound):
		return nil, err
	}

	var factors []models.AmlRiskFactor
	if err := tx.Preload("Rules").Where("active = ?", true).
		Order("dimension, sort_order, code").Find(&factors).Error; err != nil {
		return nil, err
	}
	if len(factors) == 0 {
		// Nothing configured yet — leave the client save to succeed with no
		// assessment rather than fail it over missing setup.
		return nil, nil
	}

	ctx, err := amlContextFor(tx, profile)
	if err != nil {
		return nil, err
	}

	now := time.Now()
	assessment := models.AmlRiskAssessment{
		ID:              uuid.NewString(),
		ClientID:        profile.ClientID,
		InstitutionName: branding.LegalName,
		AssessmentDate:  now.Format(dateLayout),
		AssessedByID:    actor.ID,
		AssessedByName:  actor.Name,
		Status:          models.AmlAssessmentDraft,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	fillIdentificationFrom(&assessment, profile, ctx)

	ratings := rateAmlFactors(factors, ctx, assessment.ID, now)
	assessment.Ratings = ratings
	applyAmlScore(&assessment)

	if latest.ID != "" {
		if err := tx.Where("assessment_id = ?", latest.ID).
			Delete(&models.AmlRiskAssessmentRating{}).Error; err != nil {
			return nil, err
		}
		if err := tx.Delete(&latest).Error; err != nil {
			return nil, err
		}
	}
	if err := tx.Omit("Ratings").Create(&assessment).Error; err != nil {
		return nil, err
	}
	if err := tx.Create(&ratings).Error; err != nil {
		return nil, err
	}

	return &assessment, nil
}

// fillIdentificationFrom copies the template's identification block off the
// client's file and the scoring context. What the file does not hold — who
// introduced the customer — is left for the assessor to fill in by hand on
// the assessment screen.
func fillIdentificationFrom(assessment *models.AmlRiskAssessment, profile *models.ClientProfile, ctx amlScoringContext) {
	assessment.EntityName = clientDisplayName(*profile)
	assessment.CustomerType = profile.ClientType
	assessment.Nationality = ctx.Country
	assessment.SourceOfWealth = ctx.SourceOfFundsCategory

	if detail := profile.IndividualDetails; detail != nil {
		assessment.NatureOfBusiness = strings.Trim(strings.Join(
			[]string{detail.Occupation, detail.EmployerName}, " · "), " ·")
		if detail.IDPassportNumber != nil {
			assessment.IdentityNumber = *detail.IDPassportNumber
		}
		if detail.KRAPIN != nil {
			assessment.TaxNumber = *detail.KRAPIN
		}
	}
	if detail := profile.CorporateDetails; detail != nil {
		assessment.NatureOfBusiness = detail.NatureOfBusiness
		if detail.RegistrationNumber != nil {
			assessment.IdentityNumber = *detail.RegistrationNumber
		}
		if detail.KRAPIN != nil {
			assessment.TaxNumber = *detail.KRAPIN
		}
	}
}

/* ---- Everything about the assessment that is not computed ---- */

// AmlAssessmentInput is what the assessor may still change by hand on a
// draft — the identification details the client's file does not carry, and
// the monitoring and review block. Every rating is computed; none of them
// is here to set.
type AmlAssessmentInput struct {
	IntroducedBy *string `json:"introduced_by"`

	NextReviewDate      *string `json:"next_review_date"`
	MonitoringFrequency *string `json:"monitoring_frequency"`
	FlagsRaised         *string `json:"flags_raised"`
	SuspiciousFiled     *string `json:"suspicious_transactions_filed"`
}

// UpdateAmlAssessment saves the assessor's notes. Only a draft may be
// edited: once submitted the document is evidence, and a correction to it is
// a rejection and a fresh computation rather than a quiet rewrite.
func UpdateAmlAssessment(actor *models.User, assessmentID string, input AmlAssessmentInput) (*AmlAssessmentView, error) {
	assessment, err := getAmlAssessment(assessmentID)
	if err != nil {
		return nil, err
	}
	if assessment.Status != models.AmlAssessmentDraft {
		return nil, Conflict("This assessment has been " + strings.ToLower(assessment.Status) +
			" and is no longer a draft. Its ratings are computed from the client's file, so correct that and save it to recompute a fresh one.")
	}

	setText := func(target *string, value *string, label string, max int) error {
		if value == nil {
			return nil
		}
		trimmed := strings.TrimSpace(*value)
		if len(trimmed) > max {
			return BadRequest(fmt.Sprintf("%s must be %d characters or fewer", label, max))
		}
		*target = trimmed
		return nil
	}

	for _, field := range []struct {
		target *string
		value  *string
		label  string
		max    int
	}{
		{&assessment.IntroducedBy, input.IntroducedBy, "Who introduced the customer", 200},
		{&assessment.MonitoringFrequency, input.MonitoringFrequency, "The monitoring frequency", 40},
		{&assessment.FlagsRaised, input.FlagsRaised, "The flags raised", 2000},
		{&assessment.SuspiciousFiled, input.SuspiciousFiled, "The suspicious transactions filed", 2000},
	} {
		if err := setText(field.target, field.value, field.label, field.max); err != nil {
			return nil, err
		}
	}
	if input.NextReviewDate != nil {
		if err := setDate(&assessment.NextReviewDate, *input.NextReviewDate, "The next review date"); err != nil {
			return nil, err
		}
	}
	assessment.UpdatedAt = time.Now()

	if err := DB.Model(&models.AmlRiskAssessment{}).Where("id = ?", assessment.ID).
		Updates(map[string]any{
			"introduced_by":        assessment.IntroducedBy,
			"next_review_date":     assessment.NextReviewDate,
			"monitoring_frequency": assessment.MonitoringFrequency,
			"flags_raised":         assessment.FlagsRaised,
			"suspicious_filed":     assessment.SuspiciousFiled,
			"updated_at":           assessment.UpdatedAt,
		}).Error; err != nil {
		return nil, err
	}

	return GetAmlAssessment(assessment.ID)
}

/* ---- Submitting and reviewing ---- */

// SubmitAmlAssessment hands the client's current computed assessment to the
// reviewer.
func SubmitAmlAssessment(actor *models.User, assessmentID string) (*AmlAssessmentView, error) {
	assessment, err := getAmlAssessment(assessmentID)
	if err != nil {
		return nil, err
	}
	if err := submitAmlAssessmentTx(DB, actor, assessment); err != nil {
		return nil, err
	}
	return GetAmlAssessment(assessment.ID)
}

func submitAmlAssessmentTx(tx *gorm.DB, actor *models.User, assessment *models.AmlRiskAssessment) error {
	if assessment.Status != models.AmlAssessmentDraft {
		return Conflict("Only a draft assessment can be submitted; this one is " +
			strings.ToLower(assessment.Status) + ".")
	}
	if len(assessment.Ratings) == 0 {
		return BadRequest("No risk factors are configured, so there is nothing to submit")
	}
	if strings.TrimSpace(assessment.SourceOfWealth) == "" {
		return BadRequest("Capture the client's source of funds before submitting the assessment")
	}

	now := time.Now()
	if err := tx.Model(&models.AmlRiskAssessment{}).Where("id = ?", assessment.ID).
		Updates(map[string]any{
			"status":       models.AmlAssessmentSubmitted,
			"submitted_at": now,
			"updated_at":   now,
		}).Error; err != nil {
		return err
	}
	RecordAudit(actor, AuditModuleRisk, "Submitted AML risk assessment", assessment.ClientID,
		fmt.Sprintf("Total %.2f — %s (%s)", assessment.TotalScore, assessment.RiskLevel, assessment.DueDiligence))
	return nil
}

// AmlReviewInput is the reviewer's decision.
type AmlReviewInput struct {
	// APPROVE or REJECT.
	Decision string `json:"decision"`
	// The reviewer's designation, as the template's approvals block records
	// it — Risk Manager, Compliance Manager, and so on.
	Designation string `json:"designation"`
	Note        string `json:"note"`
}

const (
	AmlReviewApprove = "APPROVE"
	AmlReviewReject  = "REJECT"
)

// ReviewAmlAssessment records the second pair of eyes. An approved
// assessment is what the onboarding gate reads, and moves the file from
// CAPTURE to SCREENING once its KYC documents are also complete. A rejected
// one leaves the client's data as it stands — correcting it and saving the
// onboarding form again computes a fresh draft to submit instead.
//
// Four eyes: the assessor may not review their own work. The same switch the
// screening uses governs it, so a single-officer deployment can stand it
// down rather than deadlock.
func ReviewAmlAssessment(actor *models.User, assessmentID string, input AmlReviewInput) (*AmlAssessmentView, error) {
	decision, ok := matchChoice(input.Decision, []string{AmlReviewApprove, AmlReviewReject})
	if !ok {
		return nil, BadRequest("Decision must be APPROVE or REJECT")
	}
	note := strings.TrimSpace(input.Note)
	if decision == AmlReviewReject && note == "" {
		return nil, BadRequest("Say what is wrong with the assessment you are rejecting")
	}

	assessment, err := getAmlAssessment(assessmentID)
	if err != nil {
		return nil, err
	}
	if assessment.Status != models.AmlAssessmentSubmitted {
		return nil, Conflict("Only a submitted assessment can be reviewed; this one is " +
			strings.ToLower(assessment.Status) + ".")
	}
	if screeningFourEyes() && assessment.AssessedByID == actor.ID {
		return nil, Forbidden("The officer who prepared an assessment cannot also review it")
	}

	now := time.Now()
	status := models.AmlAssessmentReviewed
	if decision == AmlReviewReject {
		status = models.AmlAssessmentRejected
	}

	err = DB.Model(&models.AmlRiskAssessment{}).Where("id = ?", assessment.ID).
		Updates(map[string]any{
			"status":           status,
			"reviewed_by":      actor.ID,
			"reviewed_by_name": actor.Name,
			"reviewer_role":    strings.TrimSpace(input.Designation),
			"reviewed_at":      now,
			"review_note":      note,
			"updated_at":       now,
		}).Error
	if err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleRisk, "Reviewed AML risk assessment", assessment.ClientID,
		fmt.Sprintf("%s — total %.2f, %s", strings.ToLower(decision), assessment.TotalScore, assessment.RiskLevel))

	// Reviewing the assessment does not move the file on by itself. The risk
	// officer's decision on the client is what does that, and it marks the
	// assessment reviewed as part of making it — see DecideClientRisk.

	return GetAmlAssessment(assessment.ID)
}
