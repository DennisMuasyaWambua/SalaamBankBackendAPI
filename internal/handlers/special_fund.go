package handlers

import (
	"net/http"

	"fundmanagementbackend/internal/services"
)

// The special fund register and its monthly schedule.
//
// A fund is addressed by the `key` the register hands back — the portfolio
// and the fund's own name together, since a fund's monthly profit and value
// are declared for one holding and a holding belongs to one client. Passing
// the key back rather than composing it keeps the two in step.

// ListSpecialFundsHandler GET /api/special-fund
func ListSpecialFundsHandler(w http.ResponseWriter, r *http.Request) {
	funds, err := services.ListSpecialFunds()
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"funds": funds})
}

// SpecialFundScheduleHandler GET /api/special-fund/schedule?key=
//
// The holding month by month, from its first subscription to the current
// month: what went in, what was declared, what the custodian takes and how
// the remainder divides.
func SpecialFundScheduleHandler(w http.ResponseWriter, r *http.Request) {
	portfolioID, fundName, err := services.ParseSpecialFundKey(r.URL.Query().Get("key"))
	if err != nil {
		writeError(w, err)
		return
	}
	schedule, err := services.BuildSpecialFundSchedule(portfolioID, fundName)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, schedule)
}

// RecordSpecialFundMonthHandler POST /api/special-fund/months?key=
//
// Records what the fund manager declared for a month and what the holding
// was worth at the end of it. Either figure alone is accepted: the two
// arrive from different places at different times.
func RecordSpecialFundMonthHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	portfolioID, fundName, err := services.ParseSpecialFundKey(r.URL.Query().Get("key"))
	if err != nil {
		writeError(w, err)
		return
	}
	var input services.RecordSpecialFundMonthInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	schedule, err := services.RecordSpecialFundMonth(actor, portfolioID, fundName, input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, schedule)
}

// CloseSpecialFundMonthHandler POST /api/special-fund/months/close?key=
//
// Signs a month off and posts it. Refused until the month-end market value
// is recorded — the custodian charges on that value, not on the schedule's
// own estimate — and months close in order, each opening on the one before.
func CloseSpecialFundMonthHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	portfolioID, fundName, err := services.ParseSpecialFundKey(r.URL.Query().Get("key"))
	if err != nil {
		writeError(w, err)
		return
	}
	var input struct {
		Month string `json:"month"`
	}
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	schedule, err := services.CloseSpecialFundMonth(actor, portfolioID, fundName, input.Month)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, schedule)
}

// SpecialFundSettingsHandler GET /api/special-fund/settings?key=
func SpecialFundSettingsHandler(w http.ResponseWriter, r *http.Request) {
	portfolioID, fundName, err := services.ParseSpecialFundKey(r.URL.Query().Get("key"))
	if err != nil {
		writeError(w, err)
		return
	}
	rates, err := services.SpecialFundSettingsFor(portfolioID, fundName)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rates)
}

// SaveSpecialFundSettingsHandler PUT /api/special-fund/settings?key=
//
// Sets the rates one fund is worked out under. Months already closed keep
// the rates they were closed on; the response says how many that is.
func SaveSpecialFundSettingsHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	portfolioID, fundName, err := services.ParseSpecialFundKey(r.URL.Query().Get("key"))
	if err != nil {
		writeError(w, err)
		return
	}
	var input services.SpecialFundRates
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	result, err := services.SaveSpecialFundSettings(actor, portfolioID, fundName, input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}
