package handlers

import (
	"net/http"
	"strconv"

	"fundmanagementbackend/internal/services"

	"github.com/go-chi/chi/v5"
)

// Notifications are the caller's own: every route here reads or writes only
// what is addressed to the signed-in user, so none of them needs a
// permission beyond being signed in.

// ListNotificationsHandler GET /api/notifications?include_read=&limit=
func ListNotificationsHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	includeRead, _ := strconv.ParseBool(r.URL.Query().Get("include_read"))
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))

	list, err := services.ListNotifications(actor, includeRead, limit)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

// MarkNotificationReadHandler POST /api/notifications/{notificationID}/read
func MarkNotificationReadHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	if err := services.MarkNotificationRead(actor, chi.URLParam(r, "notificationID")); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// MarkAllNotificationsReadHandler POST /api/notifications/read-all
func MarkAllNotificationsReadHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	if err := services.MarkAllNotificationsRead(actor); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// DeleteNotificationHandler DELETE /api/notifications/{notificationID}
func DeleteNotificationHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	if err := services.DeleteNotification(actor, chi.URLParam(r, "notificationID")); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// ClearReadNotificationsHandler POST /api/notifications/clear-read
func ClearReadNotificationsHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	if err := services.ClearReadNotifications(actor); err != nil {
		writeError(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
