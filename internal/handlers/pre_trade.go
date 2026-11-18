package handlers

// Pre-trade checks and the suitability matrix — Sprint 8 of
// docs/PHASE_3_4_SPEC.md. Binding and serialising only: whether a trade
// suits the client and whether it would leave the mandate within its
// limits are both in services/pre_trade.go.

import (
	"net/http"

	"fundmanagementbackend/internal/services"

	"github.com/go-chi/chi/v5"
)

// RunPreTradeCheckHandler POST /api/compliance/pre-trade-check
//
// Persists every attempt, including a BLOCK — CoB reg 4 asks for the record
// of the check, not only of the checks that passed.
func RunPreTradeCheckHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input services.PreTradeCheckInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	check, err := services.RunPreTradeCheck(actor, input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, check)
}

// ListPreTradeChecksHandler GET /api/compliance/pre-trade-checks?portfolio_id=&order_id=
func ListPreTradeChecksHandler(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	checks, err := services.ListPreTradeChecks(query.Get("portfolio_id"), query.Get("order_id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, checks)
}

// GetPreTradeCheckHandler GET /api/compliance/pre-trade-checks/{checkID}
func GetPreTradeCheckHandler(w http.ResponseWriter, r *http.Request) {
	check, err := services.PreTradeCheckFor(chi.URLParam(r, "checkID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, check)
}

// RunOrderPreTradeCheckHandler POST /api/orders/{orderID}/pre-trade-check
//
// The per-order convenience route: runs the same simulation using the
// order's own terms and links the result to it, without changing how
// CreateOrder itself works or what it requires.
func RunOrderPreTradeCheckHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input services.PreTradeCheckInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	orderID := chi.URLParam(r, "orderID")
	input.OrderID = &orderID

	check, err := services.RunPreTradeCheck(actor, input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, check)
}

/* ---- Suitability matrix ------------------------------------------------- */

// ListSuitabilityMatrixHandler GET /api/compliance/suitability-matrix
func ListSuitabilityMatrixHandler(w http.ResponseWriter, r *http.Request) {
	rules, err := services.ListSuitabilityMatrix()
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rules)
}

// SetSuitabilityCellHandler PUT /api/compliance/suitability-matrix/{riskTolerance}/{instrumentType}
func SetSuitabilityCellHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input struct {
		Outcome string `json:"outcome"`
		Notes   string `json:"notes"`
	}
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	rule, err := services.SetSuitabilityCell(actor,
		chi.URLParam(r, "riskTolerance"), chi.URLParam(r, "instrumentType"),
		input.Outcome, input.Notes)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rule)
}
