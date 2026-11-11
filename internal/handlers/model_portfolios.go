package handlers

// Model portfolios, drift and rebalancing — the guide's §3.
//
// Writing a model takes the portfolio-write right; approving one takes the
// approve right and refuses the author, because an approved model is what
// many clients' money is traded towards. Drift and proposals are reads:
// nothing here places an order, by design.

import (
	"net/http"

	"fundmanagementbackend/internal/services"

	"github.com/go-chi/chi/v5"
)

// ListModelPortfoliosHandler GET /api/models?active=true
func ListModelPortfoliosHandler(w http.ResponseWriter, r *http.Request) {
	models_, err := services.ListModelPortfolios(r.URL.Query().Get("active") == "true")
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, models_)
}

// GetModelPortfolioHandler GET /api/models/{modelID}
func GetModelPortfolioHandler(w http.ResponseWriter, r *http.Request) {
	model, err := services.GetModelPortfolio(chi.URLParam(r, "modelID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, model)
}

// CreateModelPortfolioHandler POST /api/models
func CreateModelPortfolioHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var input services.ModelPortfolioInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	model, err := services.CreateModelPortfolio(actor, input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, model)
}

// ReplaceModelAllocationHandler PUT /api/models/{modelID}/allocation
//
// Drafts only: an approved model is retired and replaced rather than edited,
// because mandates are already being traded against it.
func ReplaceModelAllocationHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var input struct {
		Lines []services.ModelAllocationInput `json:"lines"`
	}
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	model, err := services.ReplaceModelAllocation(actor, chi.URLParam(r, "modelID"), input.Lines)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, model)
}

// ApproveModelPortfolioHandler POST /api/models/{modelID}/approve
func ApproveModelPortfolioHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	model, err := services.ApproveModelPortfolio(actor, chi.URLParam(r, "modelID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, model)
}

// RetireModelPortfolioHandler POST /api/models/{modelID}/retire
func RetireModelPortfolioHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	model, err := services.RetireModelPortfolio(actor, chi.URLParam(r, "modelID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, model)
}

// AssignPortfolioModelHandler PUT /api/portfolios/{portfolioID}/model
//
// A blank model_id takes the mandate off its model, which then falls back to
// its own approved allocation.
func AssignPortfolioModelHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var input struct {
		ModelID string `json:"model_id"`
	}
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	portfolio, err := services.AssignPortfolioToModel(actor, chi.URLParam(r, "portfolioID"), input.ModelID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, portfolio)
}

// ListPortfolioDriftHandler GET /api/models/drift?model_id=
//
// Every mandate measured against whatever target governs it, worst drift
// first. Narrowed to one model's followers where a model is named.
func ListPortfolioDriftHandler(w http.ResponseWriter, r *http.Request) {
	drifts, err := services.ListPortfolioDrift(r.URL.Query().Get("model_id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, drifts)
}

// PortfolioDriftHandler GET /api/portfolios/{portfolioID}/drift
func PortfolioDriftHandler(w http.ResponseWriter, r *http.Request) {
	drift, err := services.BuildPortfolioDrift(chi.URLParam(r, "portfolioID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, drift)
}

// RebalanceProposalHandler GET /api/models/rebalance?model_id=
//
// What it would take to bring every mandate back to target. A proposal and
// nothing more: no order is raised here, because a model is stated at
// asset-class level and which instrument to trade is a dealer's decision.
func RebalanceProposalHandler(w http.ResponseWriter, r *http.Request) {
	proposal, err := services.BuildRebalanceProposal(r.URL.Query().Get("model_id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, proposal)
}
