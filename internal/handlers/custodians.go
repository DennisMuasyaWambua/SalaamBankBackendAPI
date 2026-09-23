package handlers

import (
	"net/http"

	"fundmanagementbackend/internal/services"

	"github.com/go-chi/chi/v5"
)

// ListCustodiansHandler GET /api/custodians
func ListCustodiansHandler(w http.ResponseWriter, r *http.Request) {
	custodians, err := services.ListCustodians()
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, custodians)
}

// CreateCustodianHandler POST /api/custodians
func CreateCustodianHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input services.CustodianInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	custodian, err := services.CreateCustodian(actor, input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, custodian)
}

// UpdateCustodianHandler PATCH /api/custodians/{custodianID}
func UpdateCustodianHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input services.UpdateCustodianInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	custodian, err := services.UpdateCustodian(actor, chi.URLParam(r, "custodianID"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, custodian)
}
