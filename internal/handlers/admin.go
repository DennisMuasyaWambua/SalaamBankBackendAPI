package handlers

import (
	"net/http"
	"strconv"

	"fundmanagementbackend/internal/services"

	"github.com/go-chi/chi/v5"
)

// DashboardSummaryHandler GET /api/dashboard/summary
func DashboardSummaryHandler(w http.ResponseWriter, r *http.Request) {
	summary, err := services.BuildDashboardSummary()
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, summary)

}

// DashboardDrilldownHandler GET /api/dashboard/drilldown?metric=&value=
// The rows behind one figure on the executive dashboard.
func DashboardDrilldownHandler(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	drilldown, err := services.BuildDashboardDrilldown(query.Get("metric"), query.Get("value"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, drilldown)
}

// ProfitTrendRangeHandler GET /api/dashboard/profit-trend?from=&to=
// The dashboard's own date filter — every other dashboard figure stays "as
// of now"; this is the one that reads over a window the caller picks.
func ProfitTrendRangeHandler(w http.ResponseWriter, r *http.Request) {
	query := r.URL.Query()
	trend, err := services.BuildProfitTrendRange(query.Get("from"), query.Get("to"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, trend)
}

// ListUsersHandler GET /api/admin/users
func ListUsersHandler(w http.ResponseWriter, r *http.Request) {
	users, err := services.ListUsers()
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, users)
}

// ListRolesHandler GET /api/admin/roles
func ListRolesHandler(w http.ResponseWriter, r *http.Request) {
	roles, err := services.ListRoles()
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, roles)
}

// ListPermissionsHandler GET /api/admin/permissions
func ListPermissionsHandler(w http.ResponseWriter, r *http.Request) {
	permissions, err := services.ListPermissions()
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, permissions)
}

// userIDParam reads the {userID} path segment.
func userIDParam(r *http.Request) (int64, error) {
	userID, err := strconv.ParseInt(chi.URLParam(r, "userID"), 10, 64)
	if err != nil {
		return 0, services.BadRequest("User id must be a number")
	}
	return userID, nil
}

// AssignRoleHandler PATCH /api/admin/users/{userID}/role
func AssignRoleHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	userID, err := userIDParam(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var input struct {
		Role string `json:"role"`
	}
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	user, err := services.AssignRole(actor, userID, input.Role)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, user)
}

// SuspendUserHandler POST /api/admin/users/{userID}/suspend
func SuspendUserHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	userID, err := userIDParam(r)
	if err != nil {
		writeError(w, err)
		return
	}

	user, err := services.SuspendUser(actor, userID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, user)
}

// ReinstateUserHandler POST /api/admin/users/{userID}/reinstate
func ReinstateUserHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	userID, err := userIDParam(r)
	if err != nil {
		writeError(w, err)
		return
	}

	user, err := services.ReinstateUser(actor, userID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, user)
}

// DeleteUserHandler DELETE /api/admin/users/{userID}
func DeleteUserHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	userID, err := userIDParam(r)
	if err != nil {
		writeError(w, err)
		return
	}

	if err := services.DeleteUser(actor, userID); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusNoContent, nil)
}

// SetRolePermissionsHandler PUT /api/admin/roles/{roleID}/permissions
func SetRolePermissionsHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	roleID, err := strconv.ParseInt(chi.URLParam(r, "roleID"), 10, 64)
	if err != nil {
		writeMessage(w, http.StatusBadRequest, "Role id must be a number")
		return
	}

	var input struct {
		Permissions []string `json:"permissions"`
	}
	if err := decode(r, &input); err != nil {
		writeError(w, err)
		return
	}

	role, err := services.SetRolePermissions(actor, roleID, input.Permissions)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, role)
}
