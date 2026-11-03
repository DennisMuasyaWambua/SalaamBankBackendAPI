package handlers

// The security master, the issuer register and the business calendar —
// Phase 1 of docs/PHASE_3_4_SPEC.md. Handlers bind and serialise only; every
// rule about what an instrument needs before it can be traded, and who may
// approve it, is in services/securities.go and services/business_calendar.go.

import (
	"net/http"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"
	"fundmanagementbackend/internal/services"

	"github.com/go-chi/chi/v5"
)

/* ---- Issuers ----------------------------------------------------------- */

// ListIssuersHandler GET /api/issuers
func ListIssuersHandler(w http.ResponseWriter, r *http.Request) {
	issuers, err := services.ListIssuers()
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, issuers)
}

// CreateIssuerHandler POST /api/issuers
func CreateIssuerHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input services.IssuerInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	issuer, err := services.CreateIssuer(actor, input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, issuer)
}

// UpdateIssuerHandler PATCH /api/issuers/{issuerID}
func UpdateIssuerHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input services.UpdateIssuerInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	issuer, err := services.UpdateIssuer(actor, chi.URLParam(r, "issuerID"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, issuer)
}

/* ---- Securities -------------------------------------------------------- */

// ListSecuritiesHandler GET /api/securities
func ListSecuritiesHandler(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	securities, err := services.ListSecurities(services.SecurityFilters{
		Status:         query.Get("status"),
		AssetClassCode: query.Get("asset_class"),
		IssuerID:       query.Get("issuer_id"),
		Search:         query.Get("q"),
		TradeableOnly:  strings.EqualFold(query.Get("tradeable"), "true"),
	})
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, securities)
}

// GetSecurityHandler GET /api/securities/{securityID}
func GetSecurityHandler(w http.ResponseWriter, r *http.Request) {
	security, err := services.GetSecurity(chi.URLParam(r, "securityID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, security)
}

// CreateSecurityHandler POST /api/securities
func CreateSecurityHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input services.SecurityInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	security, err := services.CreateSecurity(actor, input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, security)
}

// UpdateSecurityHandler PATCH /api/securities/{securityID}
func UpdateSecurityHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input services.SecurityInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	security, err := services.UpdateSecurity(actor, chi.URLParam(r, "securityID"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, security)
}

// ApproveSecurityHandler POST /api/securities/{securityID}/approve
func ApproveSecurityHandler(w http.ResponseWriter, r *http.Request) {
	actor, input, err := securityDecision(r)
	if err != nil {
		writeError(w, err)
		return
	}

	security, err := services.ApproveSecurity(actor, chi.URLParam(r, "securityID"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, security)
}

// SuspendSecurityHandler POST /api/securities/{securityID}/suspend
func SuspendSecurityHandler(w http.ResponseWriter, r *http.Request) {
	actor, input, err := securityDecision(r)
	if err != nil {
		writeError(w, err)
		return
	}

	security, err := services.SuspendSecurity(actor, chi.URLParam(r, "securityID"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, security)
}

// RetireSecurityHandler POST /api/securities/{securityID}/retire
func RetireSecurityHandler(w http.ResponseWriter, r *http.Request) {
	actor, input, err := securityDecision(r)
	if err != nil {
		writeError(w, err)
		return
	}

	security, err := services.RetireSecurity(actor, chi.URLParam(r, "securityID"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, security)
}

// SetShariahStatusHandler POST /api/securities/{securityID}/shariah
func SetShariahStatusHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input struct {
		Status string `json:"status"`
		Note   string `json:"note"`
	}
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	security, err := services.SetShariahStatus(actor, chi.URLParam(r, "securityID"),
		input.Status, input.Note)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, security)
}

func securityDecision(r *http.Request) (*models.User, services.SecurityDecisionInput, error) {
	actor, err := currentUser(r)
	if err != nil {
		return nil, services.SecurityDecisionInput{}, err
	}
	var input services.SecurityDecisionInput
	if err := decode(r, &input); err != nil {
		return nil, services.SecurityDecisionInput{}, err
	}
	return actor, input, nil
}

/* ---- Business calendar ------------------------------------------------- */

// GetBusinessCalendarHandler GET /api/calendars/{code}
func GetBusinessCalendarHandler(w http.ResponseWriter, r *http.Request) {
	calendar, err := services.GetBusinessCalendar(chi.URLParam(r, "code"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, calendar)
}

// AddHolidayHandler POST /api/calendars/{code}/holidays
//
// The Eids are declared by sighting and the gazette sometimes lands after the
// day it declares, so a holiday can be added in the past — see
// services.AddHoliday, which audits that case specially.
func AddHolidayHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input services.AddHolidayInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	input.CalendarCode = chi.URLParam(r, "code")

	calendar, err := services.AddHoliday(actor, input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, calendar)
}

// RemoveHolidayHandler DELETE /api/calendars/{code}/holidays/{date}
func RemoveHolidayHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	calendar, err := services.RemoveHoliday(actor,
		chi.URLParam(r, "code"), chi.URLParam(r, "date"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, calendar)
}

// SetSettlementRuleHandler POST /api/settlement-rules
func SetSettlementRuleHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input services.SetSettlementRuleInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	rule, err := services.SetSettlementRule(actor, input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, rule)
}

// SettlementDateHandler GET /api/settlement-date?asset_class=&market=&trade_date=
//
// Exposed so the order screen can show the settlement date as the operator
// types, rather than each client reimplementing a business-day walk.
func SettlementDateHandler(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()

	tradeDate := time.Now()
	if stated := strings.TrimSpace(query.Get("trade_date")); stated != "" {
		parsed, err := time.Parse("2006-01-02", stated)
		if err != nil {
			writeError(w, services.BadRequest("trade_date must be a date formatted YYYY-MM-DD"))
			return
		}
		tradeDate = parsed
	}

	cycle, err := services.SettlementDateFor(
		query.Get("asset_class"), query.Get("market"), tradeDate)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, cycle)
}
