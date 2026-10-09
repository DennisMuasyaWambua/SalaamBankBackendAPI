package handlers

import (
	"net/http"

	"fundmanagementbackend/internal/services"

	"github.com/go-chi/chi/v5"
)

// The onboarding process, one endpoint per move a desk makes. Each is
// permissioned to the desk the process puts it with, so the hand-offs are
// enforced by the route rather than relied on by convention.

// SubmitClientOnboardingHandler hands a captured file to compliance, refusing
// one whose documents are not yet complete.
// POST /api/clients/{clientID}/onboarding/submit
func SubmitClientOnboardingHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	profile, err := services.SubmitClientForScreening(actor, chi.URLParam(r, "clientID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, profile)
}

// DecideClientRiskHandler is the risk desk's decision on a customer, taken on
// the AML/CFT/CPF score the file carries: approve and send it to legal, or
// reject the client.
// POST /api/clients/{clientID}/onboarding/risk-decision
func DecideClientRiskHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var input services.RiskDecisionInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	profile, err := services.DecideClientRisk(actor, chi.URLParam(r, "clientID"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, profile)
}

// DecideClientOnboardingHandler is legal's decision on a file: approve it,
// send it back to be put right, or decline the client.
// POST /api/clients/{clientID}/onboarding/decision
func DecideClientOnboardingHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var input services.OnboardingDecisionInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	profile, err := services.DecideClientOnboarding(actor, chi.URLParam(r, "clientID"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, profile)
}

// RecordClientAgreementHandler records the executed client agreement and the
// customer mandate against an approved file.
// POST /api/clients/{clientID}/onboarding/agreement
func RecordClientAgreementHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var input services.ClientAgreementInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	profile, err := services.RecordClientAgreement(actor, chi.URLParam(r, "clientID"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, profile)
}

// ListAgreementDocumentsHandler GET /api/clients/{clientID}/agreement-documents
func ListAgreementDocumentsHandler(w http.ResponseWriter, r *http.Request) {
	documents, err := services.ListAgreementDocuments(chi.URLParam(r, "clientID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, documents)
}

// UploadAgreementDocumentHandler files a scanned copy of the signed client
// agreement or the customer mandate. A multipart body with a "file" part
// and a "category" of either "Client Agreement" or "Customer Mandate".
// POST /api/clients/{clientID}/agreement-documents
func UploadAgreementDocumentHandler(w http.ResponseWriter, r *http.Request) {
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
	if upload.Category == "" {
		upload.Category = r.FormValue("category")
	}

	document, err := services.UploadAgreementDocument(r.Context(), actor,
		chi.URLParam(r, "clientID"), upload.Category, upload)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, document)
}

// DownloadAgreementDocumentHandler GET /api/clients/{clientID}/agreement-documents/{documentID}/download
func DownloadAgreementDocumentHandler(w http.ResponseWriter, r *http.Request) {
	document, reader, err := services.OpenAgreementDocument(r.Context(),
		chi.URLParam(r, "clientID"), chi.URLParam(r, "documentID"))
	if err != nil {
		writeError(w, err)
		return
	}
	sendDocument(w, document, reader)
}

// DeleteAgreementDocumentHandler DELETE /api/clients/{clientID}/agreement-documents/{documentID}
func DeleteAgreementDocumentHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	err = services.DeleteAgreementDocument(r.Context(), actor,
		chi.URLParam(r, "clientID"), chi.URLParam(r, "documentID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusNoContent, nil)
}

// ActivateClientHandler puts an approved client with an executed agreement on
// the books.
// POST /api/clients/{clientID}/onboarding/activate
func ActivateClientHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	profile, err := services.ActivateClientOnboarding(actor, chi.URLParam(r, "clientID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, profile)
}
