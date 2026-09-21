package handlers

import (
	"net/http"

	"fundmanagementbackend/internal/services"

	"github.com/go-chi/chi/v5"
)

// ListClientsHandler returns the client register with derived portfolio and KYC
// figures. GET /api/clients
func ListClientsHandler(w http.ResponseWriter, r *http.Request) {
	clients, err := services.ListClients(services.ClientFilters{
		ClientType: r.URL.Query().Get("type"),
		Status:     r.URL.Query().Get("status"),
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
	var input services.ClientInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	client, err := services.UpdateClient(chi.URLParam(r, "clientID"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, client)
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

// AddDocumentHandler POST /api/clients/{clientID}/documents
func AddDocumentHandler(w http.ResponseWriter, r *http.Request) {
	var input services.DocumentInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	document, err := services.AddDocument(chi.URLParam(r, "clientID"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, document)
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
