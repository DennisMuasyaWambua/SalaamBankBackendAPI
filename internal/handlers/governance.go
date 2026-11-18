package handlers

// The two governance registers: complaints (Conduct of Business reg 16) and
// conflicts of interest (reg 12). Handlers bind and serialise only — every
// rule about who may do what to a file, and what a file needs before it can
// move, is in services/complaints.go and services/conflicts.go.

import (
	"net/http"
	"time"

	"fundmanagementbackend/internal/services"

	"github.com/go-chi/chi/v5"
)

/* ---- Complaints ------------------------------------------------------- */

// ListComplaintsHandler GET /api/complaints?status=&owner=
func ListComplaintsHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	complaints, err := services.ListComplaints(
		r.URL.Query().Get("status"), r.URL.Query().Get("owner"), actor)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, complaints)
}

// ComplaintsOverviewHandler GET /api/complaints/overview
func ComplaintsOverviewHandler(w http.ResponseWriter, r *http.Request) {
	overview, err := services.GetComplaintsOverview()
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, overview)
}

// GetComplaintHandler GET /api/complaints/{complaintID}
func GetComplaintHandler(w http.ResponseWriter, r *http.Request) {
	complaint, err := services.GetComplaint(chi.URLParam(r, "complaintID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, complaint)
}

// LogComplaintHandler POST /api/complaints
func LogComplaintHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input services.LogComplaintInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	complaint, err := services.LogComplaint(actor, input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, complaint)
}

// AddComplaintUpdateHandler POST /api/complaints/{complaintID}/updates
func AddComplaintUpdateHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input services.AddComplaintUpdateInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	complaint, err := services.AddComplaintUpdate(actor, chi.URLParam(r, "complaintID"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, complaint)
}

// SetComplaintStatusHandler POST /api/complaints/{complaintID}/status
func SetComplaintStatusHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input services.SetComplaintStatusInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	complaint, err := services.SetComplaintStatus(actor, chi.URLParam(r, "complaintID"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, complaint)
}

// ResolveComplaintHandler POST /api/complaints/{complaintID}/resolve
func ResolveComplaintHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input services.ResolveComplaintInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	complaint, err := services.ResolveComplaint(actor, chi.URLParam(r, "complaintID"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, complaint)
}

// CloseComplaintHandler POST /api/complaints/{complaintID}/close
func CloseComplaintHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input services.CloseComplaintInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	complaint, err := services.CloseComplaint(actor, chi.URLParam(r, "complaintID"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, complaint)
}

// EscalateComplaintHandler POST /api/complaints/{complaintID}/escalate
func EscalateComplaintHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input services.EscalateComplaintInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	complaint, err := services.EscalateComplaint(actor, chi.URLParam(r, "complaintID"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, complaint)
}

// ReopenComplaintHandler POST /api/complaints/{complaintID}/reopen
func ReopenComplaintHandler(w http.ResponseWriter, r *http.Request) {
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

	complaint, err := services.ReopenComplaint(actor, chi.URLParam(r, "complaintID"), input.Reason)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, complaint)
}

// ReassignComplaintHandler POST /api/complaints/{complaintID}/owner
func ReassignComplaintHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input struct {
		OwnerUserID int64 `json:"owner_user_id"`
	}
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	complaint, err := services.ReassignComplaint(actor, chi.URLParam(r, "complaintID"), input.OwnerUserID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, complaint)
}

// RunComplaintSweepHandler POST /api/complaints/sweep
//
// The sweep runs itself daily; this is for a desk that wants the register
// re-read now rather than waiting for the next pass — the same reason the KYC
// sweep is exposed.
func RunComplaintSweepHandler(w http.ResponseWriter, r *http.Request) {
	summary, err := services.RunComplaintSweep(time.Now())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, summary)
}

/* ---- Conflicts of interest -------------------------------------------- */

// ListConflictsHandler GET /api/conflicts?status=&category=
func ListConflictsHandler(w http.ResponseWriter, r *http.Request) {
	conflicts, err := services.ListConflicts(
		r.URL.Query().Get("status"), r.URL.Query().Get("category"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, conflicts)
}

// ConflictsOverviewHandler GET /api/conflicts/overview
func ConflictsOverviewHandler(w http.ResponseWriter, r *http.Request) {
	overview, err := services.GetConflictsOverview()
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, overview)
}

// GetConflictHandler GET /api/conflicts/{conflictID}
func GetConflictHandler(w http.ResponseWriter, r *http.Request) {
	conflict, err := services.GetConflict(chi.URLParam(r, "conflictID"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, conflict)
}

// RecordConflictHandler POST /api/conflicts
func RecordConflictHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input services.RecordConflictInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	conflict, err := services.RecordConflict(actor, input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, conflict)
}

// MitigateConflictHandler POST /api/conflicts/{conflictID}/mitigate
func MitigateConflictHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input services.MitigateConflictInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	conflict, err := services.MitigateConflict(actor, chi.URLParam(r, "conflictID"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, conflict)
}

// DiscloseConflictHandler POST /api/conflicts/{conflictID}/disclose
func DiscloseConflictHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input services.DiscloseConflictInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	conflict, err := services.DiscloseConflict(actor, chi.URLParam(r, "conflictID"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, conflict)
}

// ReviewConflictHandler POST /api/conflicts/{conflictID}/review
func ReviewConflictHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input services.ReviewConflictInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	conflict, err := services.ReviewConflict(actor, chi.URLParam(r, "conflictID"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, conflict)
}

// CloseConflictHandler POST /api/conflicts/{conflictID}/close
func CloseConflictHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input services.CloseConflictInput
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	conflict, err := services.CloseConflict(actor, chi.URLParam(r, "conflictID"), input)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, conflict)
}
