package handlers

import (
	"net/http"
	"strconv"

	"fundmanagementbackend/internal/services"

	"github.com/go-chi/chi/v5"
)

/* ---- Risk appetite register ---- */

// RiskAppetiteHandler GET /api/risk-appetite?version=current|draft|<id>
func RiskAppetiteHandler(w http.ResponseWriter, r *http.Request) {
	view, err := services.GetRiskAppetite(r.URL.Query().Get("version"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

// RiskAppetiteVersionsHandler GET /api/risk-appetite/versions
func RiskAppetiteVersionsHandler(w http.ResponseWriter, r *http.Request) {
	versions, err := services.ListRiskAppetiteVersions()
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, versions)
}

// StartRiskAppetiteDraftHandler POST /api/risk-appetite/draft
func StartRiskAppetiteDraftHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	view, err := services.StartRiskAppetiteDraft(actor)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

// UpdateRiskLimitHandler PATCH /api/risk-appetite/limits/{limitID}
func UpdateRiskLimitHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var input services.LimitUpdate
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	limit, err := services.UpdateRiskAppetiteLimit(actor, chi.URLParam(r, "limitID"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, limit)
}

// PublishRiskAppetiteHandler POST /api/risk-appetite/versions/{versionID}/publish
func PublishRiskAppetiteHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var input services.PublishRiskAppetiteInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	view, err := services.PublishRiskAppetite(actor, chi.URLParam(r, "versionID"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

// RiskAppetiteDashboardHandler GET /api/risk-appetite/dashboard
func RiskAppetiteDashboardHandler(w http.ResponseWriter, r *http.Request) {
	rows, err := services.RiskAppetiteDashboard()
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rows)
}

// RecordMeasurementHandler POST /api/risk-appetite/measurements
func RecordMeasurementHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var input struct {
		LimitCode string  `json:"limit_code"`
		AsOf      string  `json:"as_of"`
		Value     float64 `json:"measured_value"`
		Note      string  `json:"note"`
	}
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	measurement, err := services.RecordMeasurement(actor, input.LimitCode, input.AsOf, input.Value, "MANUAL", input.Note)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, measurement)
}

/* ---- Compliance risk: screening ---- */

// StartScreeningHandler POST /api/clients/{clientID}/screenings
func StartScreeningHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	view, err := services.StartScreening(actor, chi.URLParam(r, "clientID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, view)
}

// ListClientScreeningsHandler GET /api/clients/{clientID}/screenings
func ListClientScreeningsHandler(w http.ResponseWriter, r *http.Request) {
	records, err := services.ListScreenings(chi.URLParam(r, "clientID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, records)
}

// GetScreeningHandler GET /api/screenings/{screeningID}
func GetScreeningHandler(w http.ResponseWriter, r *http.Request) {
	view, err := services.GetScreening(chi.URLParam(r, "screeningID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

// RecordScreeningFindingsHandler PUT /api/screenings/{screeningID}/findings
func RecordScreeningFindingsHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var input services.ScreeningFindings
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	view, err := services.RecordScreeningFindings(actor, chi.URLParam(r, "screeningID"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

// CompleteScreeningHandler POST /api/screenings/{screeningID}/complete
func CompleteScreeningHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	view, err := services.CompleteScreening(actor, chi.URLParam(r, "screeningID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

// DecideScreeningHandler POST /api/screenings/{screeningID}/decision
func DecideScreeningHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var input struct {
		Decision string `json:"decision"`
		Note     string `json:"note"`
	}
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	view, err := services.DecideScreening(actor, chi.URLParam(r, "screeningID"), input.Decision, input.Note)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

// UploadScreeningEvidenceHandler POST /api/screenings/{screeningID}/evidence
func UploadScreeningEvidenceHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	upload, file, ok := readUpload(w, r)
	if !ok {
		return
	}
	defer file.Close()

	evidence, err := services.AttachScreeningEvidence(r.Context(), actor,
		chi.URLParam(r, "screeningID"), r.FormValue("kind"), upload)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, evidence)
}

// DownloadScreeningEvidenceHandler GET /api/screenings/{screeningID}/evidence/{evidenceID}/download
func DownloadScreeningEvidenceHandler(w http.ResponseWriter, r *http.Request) {
	document, reader, err := services.OpenScreeningEvidence(r.Context(),
		chi.URLParam(r, "screeningID"), chi.URLParam(r, "evidenceID"))
	if err != nil {
		writeError(w, err)
		return
	}
	sendDocument(w, document, reader)
}

// ComplianceQueueHandler GET /api/risk/compliance-queue?state=
func ComplianceQueueHandler(w http.ResponseWriter, r *http.Request) {
	rows, err := services.ComplianceQueue(r.URL.Query().Get("state"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rows)
}

/* ---- Financial risk: the books ---- */

// StartFinancialRiskHandler POST /api/clients/{clientID}/financial-risk
func StartFinancialRiskHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var input services.StartFinancialRiskInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	view, err := services.StartFinancialRisk(actor, chi.URLParam(r, "clientID"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, view)
}

// ListClientFinancialRiskHandler GET /api/clients/{clientID}/financial-risk
func ListClientFinancialRiskHandler(w http.ResponseWriter, r *http.Request) {
	rows, err := services.ListFinancialRisk(chi.URLParam(r, "clientID"), r.URL.Query().Get("status"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rows)
}

// GetFinancialRiskHandler GET /api/financial-risk/{assessmentID}
func GetFinancialRiskHandler(w http.ResponseWriter, r *http.Request) {
	view, err := services.GetFinancialRisk(chi.URLParam(r, "assessmentID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

// UpdateFinancialFiguresHandler PUT /api/financial-risk/{assessmentID}/figures
func UpdateFinancialFiguresHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var input services.FinancialFiguresInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	view, err := services.UpdateFinancialFigures(actor, chi.URLParam(r, "assessmentID"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

// UpdateFinancialChecksHandler PUT /api/financial-risk/{assessmentID}/checks
func UpdateFinancialChecksHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var input struct {
		Checks []services.FinancialCheck `json:"checks"`
	}
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	view, err := services.UpdateFinancialChecks(actor, chi.URLParam(r, "assessmentID"), input.Checks)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

// SubmitFinancialRiskHandler POST /api/financial-risk/{assessmentID}/submit
func SubmitFinancialRiskHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	view, err := services.SubmitFinancialRisk(actor, chi.URLParam(r, "assessmentID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

// ReviewFinancialRiskHandler POST /api/financial-risk/{assessmentID}/review
func ReviewFinancialRiskHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var input struct {
		Decision string `json:"decision"`
		Note     string `json:"note"`
	}
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	view, err := services.ReviewFinancialRisk(actor, chi.URLParam(r, "assessmentID"), input.Decision, input.Note)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

// FinancialQueueHandler GET /api/risk/financial-queue?state=
func FinancialQueueHandler(w http.ResponseWriter, r *http.Request) {
	rows, err := services.FinancialQueue(r.URL.Query().Get("state"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rows)
}

/* ---- Eligibility and the KYC override ---- */

// ClientEligibilityHandler GET /api/clients/{clientID}/eligibility?placement=
func ClientEligibilityHandler(w http.ResponseWriter, r *http.Request) {
	placement, _ := strconv.ParseFloat(r.URL.Query().Get("placement"), 64)
	eligibility, err := services.CheckPortfolioEligibility(chi.URLParam(r, "clientID"), placement)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, eligibility)
}

// RequestKycExceptionHandler POST /api/clients/{clientID}/kyc-exceptions
func RequestKycExceptionHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var input services.ExceptionRequest
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	exception, err := services.RequestKycException(actor, chi.URLParam(r, "clientID"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, exception)
}

// ListKycExceptionsHandler GET /api/kyc-exceptions?client_id=&status=
func ListKycExceptionsHandler(w http.ResponseWriter, r *http.Request) {
	rows, err := services.ListKycExceptions(r.URL.Query().Get("client_id"), r.URL.Query().Get("status"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rows)
}

// ApproveKycExceptionHandler POST /api/kyc-exceptions/{exceptionID}/approve
func ApproveKycExceptionHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var input struct {
		Note string `json:"note"`
	}
	decode(r, &input)

	exception, err := services.ApproveKycException(actor, chi.URLParam(r, "exceptionID"), input.Note)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, exception)
}

// AcknowledgeKycExceptionHandler POST /api/kyc-exceptions/{exceptionID}/acknowledge
func AcknowledgeKycExceptionHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	exception, err := services.AcknowledgeKycException(actor, chi.URLParam(r, "exceptionID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, exception)
}

// RejectKycExceptionHandler POST /api/kyc-exceptions/{exceptionID}/reject
func RejectKycExceptionHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var input struct {
		Reason string `json:"reason"`
	}
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	exception, err := services.RejectKycException(actor, chi.URLParam(r, "exceptionID"), input.Reason)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, exception)
}

// UploadFinancialEvidenceHandler POST /api/financial-risk/{assessmentID}/checks/{key}/evidence
// — the copy behind one checklist item, which submitting requires for every
// critical item answered by hand.
func UploadFinancialEvidenceHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	upload, file, ok := readUpload(w, r)
	if !ok {
		return
	}
	defer file.Close()

	view, err := services.AttachFinancialEvidence(r.Context(), actor,
		chi.URLParam(r, "assessmentID"), chi.URLParam(r, "key"), upload)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, view)
}

// DownloadFinancialEvidenceHandler GET /api/financial-risk/{assessmentID}/checks/{key}/evidence
func DownloadFinancialEvidenceHandler(w http.ResponseWriter, r *http.Request) {
	document, reader, err := services.OpenFinancialEvidence(r.Context(),
		chi.URLParam(r, "assessmentID"), chi.URLParam(r, "key"))
	if err != nil {
		writeError(w, err)
		return
	}
	sendDocument(w, document, reader)
}

// RemoveFinancialEvidenceHandler DELETE /api/financial-risk/{assessmentID}/checks/{key}/evidence
func RemoveFinancialEvidenceHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	view, err := services.RemoveFinancialEvidence(actor,
		chi.URLParam(r, "assessmentID"), chi.URLParam(r, "key"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}
