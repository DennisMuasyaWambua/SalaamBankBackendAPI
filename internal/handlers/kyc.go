package handlers

import (
	"io"
	"mime"
	"net/http"
	"strconv"
	"time"

	"fundmanagementbackend/internal/models"
	"fundmanagementbackend/internal/services"

	"github.com/go-chi/chi/v5"
)

// ClientKycHandler scores one client's file and lists their open alerts.
// GET /api/clients/{clientID}/kyc
func ClientKycHandler(w http.ResponseWriter, r *http.Request) {
	kyc, err := services.GetClientKyc(chi.URLParam(r, "clientID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, kyc)
}

// KycMonitorHandler GET /api/kyc/monitor?source=&status=
func KycMonitorHandler(w http.ResponseWriter, r *http.Request) {
	rows, err := services.KycMonitor(services.KycMonitorFilters{
		Source: r.URL.Query().Get("source"),
		Status: r.URL.Query().Get("status"),
	})
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, rows)
}

// KycAlertsHandler GET /api/kyc/alerts?client_id=&include_resolved=
func KycAlertsHandler(w http.ResponseWriter, r *http.Request) {
	includeResolved, _ := strconv.ParseBool(r.URL.Query().Get("include_resolved"))
	alerts, err := services.ListKycAlerts(r.URL.Query().Get("client_id"), includeResolved)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, alerts)
}

// RunKycSweepHandler runs the monitoring sweep now rather than waiting for
// the schedule. POST /api/kyc/alerts/run
func RunKycSweepHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	summary, err := services.RunKycAlertSweep(time.Now())
	if err != nil {
		writeError(w, err)
		return
	}
	services.RecordAudit(actor, services.AuditModuleClients, "Ran KYC monitoring sweep", "",
		strconv.Itoa(summary.AlertsRaised)+" raised, "+strconv.Itoa(summary.AlertsResolved)+" resolved")
	writeJSON(w, http.StatusOK, summary)
}

// UpdateClientDocumentHandler corrects a checklist item's description or
// expiry. PATCH /api/clients/{clientID}/documents/{checklistID}
func UpdateClientDocumentHandler(w http.ResponseWriter, r *http.Request) {
	var input services.KycDocumentUpdate
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}
	item, err := services.UpdateKycDocument(chi.URLParam(r, "clientID"), chi.URLParam(r, "checklistID"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, item)
}

// PreviewClientDocumentHandler shows a copy in the browser rather than saving
// it. GET /api/clients/{clientID}/documents/{checklistID}/preview
//
// Only a PDF or an image is sent inline — the browser renders those itself,
// without running anything in them. Any other type is served as a download,
// exactly as the download route would.
func PreviewClientDocumentHandler(w http.ResponseWriter, r *http.Request) {
	document, reader, err := services.OpenKycDocument(r.Context(),
		chi.URLParam(r, "clientID"), chi.URLParam(r, "checklistID"))
	if err != nil {
		writeError(w, err)
		return
	}
	if !previewable(document.ContentType) {
		sendDocument(w, document, reader)
		return
	}
	sendDocumentInline(w, document, reader)
}

func previewable(contentType string) bool {
	switch contentType {
	case "application/pdf", "image/png", "image/jpeg":
		return true
	}
	return false
}

// sendDocumentInline is sendDocument for a type the browser can display:
// the same headers, but an inline disposition so it renders in a frame.
func sendDocumentInline(w http.ResponseWriter, document *models.Document, reader io.ReadCloser) {
	defer reader.Close()
	w.Header().Set("Content-Type", document.ContentType)
	w.Header().Set("Content-Length", strconv.FormatInt(document.SizeBytes, 10))
	w.Header().Set("Content-Disposition",
		mime.FormatMediaType("inline", map[string]string{"filename": document.FileName}))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, no-store")
	w.WriteHeader(http.StatusOK)
	io.Copy(w, reader)
}
