package handlers

import (
	"net/http"

	"fundmanagementbackend/internal/services"

	"github.com/go-chi/chi/v5"
)

/* ---- Investment universe profit share ---- */

// ListAssetClassProfitSharesHandler GET /api/asset-classes/{classID}/profit-share
// Pass classID "all" to read every class's history in one list.
func ListAssetClassProfitSharesHandler(w http.ResponseWriter, r *http.Request) {
	assetClass := r.URL.Query().Get("asset_class")
	shares, err := services.ListAssetClassProfitShares(assetClass)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, shares)
}

// ProposeAssetClassProfitShareHandler POST /api/asset-classes/profit-share
func ProposeAssetClassProfitShareHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input struct {
		AssetClass     string  `json:"asset_class"`
		ClientSharePct float64 `json:"client_share_pct"`
		EffectiveFrom  string  `json:"effective_from"`
		Notes          string  `json:"notes"`
	}
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	proposal, err := services.ProposeAssetClassProfitShare(actor, input.AssetClass,
		input.ClientSharePct, input.EffectiveFrom, input.Notes)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, proposal)
}

// ApproveAssetClassProfitShareHandler POST /api/asset-classes/profit-share/{id}/approve
func ApproveAssetClassProfitShareHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	proposal, err := services.ApproveAssetClassProfitShare(actor, chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, proposal)
}

// RejectAssetClassProfitShareHandler POST /api/asset-classes/profit-share/{id}/reject
func RejectAssetClassProfitShareHandler(w http.ResponseWriter, r *http.Request) {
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
	proposal, err := services.RejectAssetClassProfitShare(actor, chi.URLParam(r, "id"), input.Reason)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, proposal)
}
