package handlers

// Contract notes and settlement tracking — Conduct of Business reg 14.
//
// Generating raises notes from trades and writes nothing a client sees, so
// it takes the order-write right. Issuing and logging delivery are what the
// regulation actually puts a deadline and an evidence trail on, so each
// records who did it.

import (
	"net/http"

	"fundmanagementbackend/internal/services"

	"github.com/go-chi/chi/v5"
)

// SettlementsHandler GET /api/settlements
//
// The screen: every contract note with its reg 14 deadline, whether it was
// met, and when the trade behind it settles. Narrowed by ?from= &to=
// &portfolio_id= &status=, or ?outstanding=true for only what is still owed.
func SettlementsHandler(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	view, err := services.BuildSettlementsView(services.SettlementsQuery{
		From:            query.Get("from"),
		To:              query.Get("to"),
		PortfolioID:     query.Get("portfolio_id"),
		Status:          query.Get("status"),
		OutstandingOnly: query.Get("outstanding") == "true",
	})
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

// GenerateContractNotesHandler POST /api/settlements/generate
//
// Raises a note for every approved trade that has not got one. One note per
// trade, so this is safe to run as often as is useful.
func GenerateContractNotesHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var input struct {
		AsOf string `json:"as_of"`
	}
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	result, err := services.GenerateContractNotes(actor, input.AsOf)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

// IssueContractNoteHandler POST /api/settlements/{id}/issue
//
// The act reg 14 puts the next-trading-day deadline on. Whether it was met
// is decided by the calendar afterwards, never by whoever presses this.
func IssueContractNoteHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	note, err := services.IssueContractNote(actor, chi.URLParam(r, "id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, note)
}

// RecordContractNoteDeliveryHandler POST /api/settlements/{id}/delivery
//
// The delivery log reg 14 asks for: how the note reached the client, where
// it went, and when — including where it did not arrive.
func RecordContractNoteDeliveryHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	var input services.RecordContractNoteDeliveryInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	note, err := services.RecordContractNoteDelivery(actor, chi.URLParam(r, "id"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, note)
}
