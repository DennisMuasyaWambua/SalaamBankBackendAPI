package handlers

import (
	"net/http"
	"strconv"

	"fundmanagementbackend/internal/services"

	"github.com/go-chi/chi/v5"
)

/* ---- The weighted factor grid ---- */

// ListAmlRiskFactorsHandler GET /api/aml-risk/factors?include_inactive=
func ListAmlRiskFactorsHandler(w http.ResponseWriter, r *http.Request) {
	includeInactive, _ := strconv.ParseBool(r.URL.Query().Get("include_inactive"))
	grid, err := services.ListAmlRiskFactors(includeInactive)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, grid)
}

// CreateAmlRiskFactorHandler POST /api/aml-risk/factors — adds a factor to a
// dimension. Behind aml_risk:configure.
func CreateAmlRiskFactorHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var input services.CreateAmlRiskFactorInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	factor, err := services.CreateAmlRiskFactor(actor, input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, factor)
}

// UpdateAmlRiskFactorHandler PATCH /api/aml-risk/factors/{factorID} — retunes
// a weight or default rating. Behind aml_risk:configure, which only
// administrators and the risk/compliance desk hold.
func UpdateAmlRiskFactorHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var input services.AmlFactorUpdate
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	factor, err := services.UpdateAmlRiskFactor(actor, chi.URLParam(r, "factorID"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, factor)
}

// SetAmlRiskFactorRulesHandler PUT /api/aml-risk/factors/{factorID}/rules —
// replaces a factor's whole scoring table: the firm's policy for what counts
// as low, medium or high within whatever the factor reads. Behind
// aml_risk:configure.
func SetAmlRiskFactorRulesHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var input []services.AmlFactorRuleInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	factor, err := services.SetAmlRiskFactorRules(actor, chi.URLParam(r, "factorID"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, factor)
}

// PreviewAmlAssessmentHandler POST /api/aml-risk/preview — scores the
// onboarding form as it currently stands, without a client and without
// writing anything, so the form can tabulate the customer's AML risk while
// it is still being filled in.
func PreviewAmlAssessmentHandler(w http.ResponseWriter, r *http.Request) {
	var input services.AmlPreviewInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	preview, err := services.PreviewAmlAssessment(input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, preview)
}

// AmlOnboardingQuestionsHandler GET /api/aml-risk/questions — the questions
// the senior risk desk has added to the onboarding form, so the capture form
// knows what to ask beyond the template's own fields.
func AmlOnboardingQuestionsHandler(w http.ResponseWriter, r *http.Request) {
	questions, err := services.AmlOnboardingQuestions()
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, questions)
}

/* ---- The assessments themselves ---- */

// ListClientAmlAssessmentsHandler GET /api/clients/{clientID}/aml-risk
func ListClientAmlAssessmentsHandler(w http.ResponseWriter, r *http.Request) {
	assessments, err := services.ListClientAmlAssessments(chi.URLParam(r, "clientID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, assessments)
}

// RecomputeAmlAssessmentHandler POST /api/clients/{clientID}/aml-risk —
// rescans the client's current file and recomputes their assessment. Saving
// the onboarding form already does this; this exists for when the risk desk
// retunes a factor and wants an existing draft refreshed against the new
// policy without the clerk having to resave the form.
func RecomputeAmlAssessmentHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	assessment, err := services.RecomputeAmlAssessment(actor, chi.URLParam(r, "clientID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, assessment)
}

// GetAmlAssessmentHandler GET /api/aml-risk/assessments/{assessmentID}
func GetAmlAssessmentHandler(w http.ResponseWriter, r *http.Request) {
	assessment, err := services.GetAmlAssessment(chi.URLParam(r, "assessmentID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, assessment)
}

// UpdateAmlAssessmentHandler PATCH /api/aml-risk/assessments/{assessmentID}
func UpdateAmlAssessmentHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var input services.AmlAssessmentInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	assessment, err := services.UpdateAmlAssessment(actor, chi.URLParam(r, "assessmentID"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, assessment)
}

// SubmitAmlAssessmentHandler POST /api/aml-risk/assessments/{assessmentID}/submit
func SubmitAmlAssessmentHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	assessment, err := services.SubmitAmlAssessment(actor, chi.URLParam(r, "assessmentID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, assessment)
}

// ReviewAmlAssessmentHandler POST /api/aml-risk/assessments/{assessmentID}/review
func ReviewAmlAssessmentHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var input services.AmlReviewInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	assessment, err := services.ReviewAmlAssessment(actor, chi.URLParam(r, "assessmentID"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, assessment)
}
