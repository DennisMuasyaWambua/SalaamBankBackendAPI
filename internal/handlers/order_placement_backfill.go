package handlers

import (
	"net/http"

	"fundmanagementbackend/internal/models"
	"fundmanagementbackend/internal/services"
)

// BackfillOrderPlacementsHandler POST /api/orders/backfill-placements
//
// Reaches back for every order raised before its own approval posted a
// principal draw-down automatically — see
// services.BackfillOrderPlacementJournals. Reports rather than posts unless
// the body says commit, and committing needs a named second signature, the
// same as every other backfill.
func BackfillOrderPlacementsHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input struct {
		CheckerUserID int64 `json:"checker_user_id"`
		Commit        bool  `json:"commit"`
	}
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	var checker *models.User
	if input.Commit {
		if checker, err = services.LedgerChecker(input.CheckerUserID, actor); err != nil {
			writeError(w, err)
			return
		}
	}

	result, err := services.BackfillOrderPlacementJournals(actor, checker, input.Commit)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}
