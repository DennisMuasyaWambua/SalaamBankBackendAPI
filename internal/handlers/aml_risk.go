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
// a weight. Behind aml_risk:configure, which only administrators and the
// risk/compliance desk hold.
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

// StartAmlAssessmentHandler POST /api/clients/{clientID}/aml-risk — opens an
// assessment with the grid laid out and the identification block filled from
// the client's own file.
func StartAmlAssessmentHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	assessment, err := services.StartAmlAssessment(actor, chi.URLParam(r, "clientID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, assessment)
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
