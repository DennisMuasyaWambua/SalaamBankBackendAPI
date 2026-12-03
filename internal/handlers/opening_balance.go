package handlers

import (
	"net/http"

	"fundmanagementbackend/internal/services"

	"github.com/go-chi/chi/v5"
)

// CreateOpeningBalanceBatchHandler POST /api/opening-balance-batches —
// captures a client's historical position as a Draft; nothing posts yet.
func CreateOpeningBalanceBatchHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var input services.CreateOpeningBalanceBatchInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	batch, err := services.CreateOpeningBalanceBatch(actor, input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, batch)
}

// ListOpeningBalanceBatchesHandler GET /api/opening-balance-batches?client_id=&portfolio_id=
func ListOpeningBalanceBatchesHandler(w http.ResponseWriter, r *http.Request) {
	clientID := r.URL.Query().Get("client_id")
	if clientID == "" {
		writeError(w, services.BadRequest("Name the client"))
		return
	}
	batches, err := services.ListOpeningBalanceBatches(clientID, r.URL.Query().Get("portfolio_id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, batches)
}

// GetOpeningBalanceBatchHandler GET /api/opening-balance-batches/{batchID}
func GetOpeningBalanceBatchHandler(w http.ResponseWriter, r *http.Request) {
	batch, err := services.GetOpeningBalanceBatch(chi.URLParam(r, "batchID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, batch)
}

// PostOpeningBalanceBatchHandler POST /api/opening-balance-batches/{batchID}/post
// — writes the batch's lines to the ledger. Self-approval is allowed: the
// poster may be whoever captured it.
func PostOpeningBalanceBatchHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	batch, err := services.PostOpeningBalanceBatch(actor, chi.URLParam(r, "batchID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, batch)
}

// DeleteOpeningBalanceBatchHandler DELETE /api/opening-balance-batches/{batchID}
// — only a batch still being prepared; a posted one is corrected by editing
// it instead (see UpdateOpeningBalanceBatchHandler).
func DeleteOpeningBalanceBatchHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	if err := services.DeleteOpeningBalanceBatch(actor, chi.URLParam(r, "batchID")); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusNoContent, nil)
}

// UpdateOpeningBalanceBatchHandler PUT /api/opening-balance-batches/{batchID}
// — corrects a batch in place, Draft or Posted. A Posted batch's standing
// Transactions are reversed with their own contra entries before the
// corrected lines post fresh; see services.UpdateOpeningBalanceBatch.
func UpdateOpeningBalanceBatchHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var input services.CreateOpeningBalanceBatchInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	batch, err := services.UpdateOpeningBalanceBatch(actor, chi.URLParam(r, "batchID"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, batch)
}

// ParseOpeningBalanceWorkbookHandler POST /api/opening-balance-batches/parse-excel
// — reads an uploaded workbook into a batch preview. Nothing is saved; the
// caller reviews and completes the suggested lines before calling
// CreateOpeningBalanceBatchHandler with them.
func ParseOpeningBalanceWorkbookHandler(w http.ResponseWriter, r *http.Request) {
	if _, err := currentUser(r); err != nil {
		writeError(w, err)
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, services.MaxDocumentBytes+(1<<20))
	if err := r.ParseMultipartForm(8 << 20); err != nil {
		writeMessage(w, http.StatusBadRequest, "Expected a multipart upload with a file part")
		return
	}
	part, _, err := r.FormFile("file")
	if err != nil {
		writeMessage(w, http.StatusBadRequest, "Attach the workbook in a part named \"file\"")
		return
	}
	defer part.Close()

	preview, err := services.ParseOpeningBalanceWorkbook(part, r.FormValue("sheet"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, preview)
}
