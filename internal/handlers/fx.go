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

// RateAsAtHandler GET /api/fx/rate?currency=&as_of=
//
// The rate a valuation on a past date must convert at — the figure published
// on that date, or the last one before it. Distinct from /fx/rates, which is
// today's: re-running last quarter's valuation at today's rate would change
// a figure that has already been reported.
func RateAsAtHandler(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	rate, err := services.RateAsAt(query.Get("currency"), query.Get("as_of"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rate)
}
