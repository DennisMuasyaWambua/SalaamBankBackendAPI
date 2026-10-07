package handlers

import (
	"net/http"
	"strings"

	"fundmanagementbackend/internal/services"

	"github.com/go-chi/chi/v5"
)

// ListClientsHandler returns the client register with derived portfolio and KYC
// figures. GET /api/clients
func ListClientsHandler(w http.ResponseWriter, r *http.Request) {
	clients, err := services.ListClients(services.ClientFilters{
		ClientType: r.URL.Query().Get("type"),
		Status:     r.URL.Query().Get("status"),
		Source:     r.URL.Query().Get("source"),
		Origin:     r.URL.Query().Get("origin"),
	})
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, clients)
}

// GetClientHandler returns one profile with every related record.
// GET /api/clients/{clientID}
func GetClientHandler(w http.ResponseWriter, r *http.Request) {
	client, err := services.GetClient(chi.URLParam(r, "clientID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, client)
}

// CreateClientHandler onboards a client from the onboarding form. POST /api/clients
func CreateClientHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input services.ClientInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	client, err := services.CreateClient(actor, input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, client)
}

// UpdateClientHandler amends any part of the onboarding form; fields left
// out keep their value. PATCH /api/clients/{clientID}
func UpdateClientHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input services.ClientInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	client, err := services.UpdateClient(actor, chi.URLParam(r, "clientID"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, client)
}

// DeleteClientHandler removes a client whose file never came to anything.
// DELETE /api/clients/{clientID}
func DeleteClientHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	if err := services.DeleteClient(r.Context(), actor, chi.URLParam(r, "clientID")); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// AddBankAccountHandler POST /api/clients/{clientID}/bank-accounts
func AddBankAccountHandler(w http.ResponseWriter, r *http.Request) {
	var input services.BankAccountInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	account, err := services.AddBankAccount(chi.URLParam(r, "clientID"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, account)
}

// ListClientDocumentsHandler GET /api/clients/{clientID}/documents
func ListClientDocumentsHandler(w http.ResponseWriter, r *http.Request) {
	documents, err := services.ListKycDocuments(chi.URLParam(r, "clientID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, documents)
}

// AddDocumentHandler adds a Part D checklist item. POST /api/clients/{clientID}/documents
//
// A multipart body uploads the copy itself: a "file" part plus
// "document_type" and, for a director's ID or an "Other" document, a
// "description". A JSON body records a copy held elsewhere by link.
func AddDocumentHandler(w http.ResponseWriter, r *http.Request) {
	clientID := chi.URLParam(r, "clientID")

	if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/") {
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
			upload.Category = r.FormValue("document_type")
		}

		document, err := services.UploadKycDocument(r.Context(), actor, clientID, upload)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, document)
		return
	}

	var input services.DocumentInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	document, err := services.AddDocument(clientID, input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, document)
}

// DownloadClientDocumentHandler GET /api/clients/{clientID}/documents/{checklistID}/download
func DownloadClientDocumentHandler(w http.ResponseWriter, r *http.Request) {
	document, reader, err := services.OpenKycDocument(r.Context(),
		chi.URLParam(r, "clientID"), chi.URLParam(r, "checklistID"))
	if err != nil {
		writeError(w, err)
		return
	}
	sendDocument(w, document, reader)
}

// DeleteClientDocumentHandler DELETE /api/clients/{clientID}/documents/{checklistID}
func DeleteClientDocumentHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	err = services.DeleteKycDocument(r.Context(), actor,
		chi.URLParam(r, "clientID"), chi.URLParam(r, "checklistID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusNoContent, nil)
}

// VerifyDocumentHandler signs off a KYC checklist item.
// POST /api/clients/{clientID}/documents/{checklistID}/verify
func VerifyDocumentHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	document, err := services.VerifyDocument(actor,
		chi.URLParam(r, "clientID"), chi.URLParam(r, "checklistID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, document)
}

// SetObjectivesHandler PUT /api/clients/{clientID}/objectives
func SetObjectivesHandler(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Objectives     []string `json:"objectives"`
		OtherObjective string   `json:"other_objective"`
	}
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	objectives, err := services.SetObjectives(chi.URLParam(r, "clientID"), input.Objectives, input.OtherObjective)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, objectives)
}
