package handlers

import (
	"net/http"

	"fundmanagementbackend/internal/services"
)

// ExchangeRatesHandler GET /api/fx/rates
//
// Returns the latest published CBK rate for every tracked currency, each with
// the date it was published for. Rates exist on business days only, so a
// caller must render that date rather than imply the figure is today's.
func ExchangeRatesHandler(w http.ResponseWriter, r *http.Request) {
	rates, err := services.GetExchangeRates()
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rates)
}
