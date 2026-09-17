// Package handlers adapts HTTP requests onto the service layer. Handlers parse
// input, delegate, and render — business rules live in internal/services.
package handlers

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"fundmanagementbackend/internal/auth"
	"fundmanagementbackend/internal/models"
	"fundmanagementbackend/internal/services"
)

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if payload == nil {
		return
	}
	if err := json.NewEncoder(w).Encode(payload); err != nil {
		slog.Error("Failed to encode response", "error", err)
	}
}

func writeMessage(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"message": message})
}

// writeError renders a service error with its intended status, and hides the
// detail of anything unexpected behind a 500.
func writeError(w http.ResponseWriter, err error) {
	var serviceErr *services.Error
	if errors.As(err, &serviceErr) {
		writeMessage(w, serviceErr.Status, serviceErr.Message)
		return
	}
	slog.Error("Unhandled request failure", "error", err)
	writeMessage(w, http.StatusInternalServerError, "Internal server error")
}

func decode(r *http.Request, destination any) error {
	defer r.Body.Close()
	if err := json.NewDecoder(r.Body).Decode(destination); err != nil {
		return services.BadRequest("Invalid request payload")
	}
	return nil
}

// currentUser returns the caller established by the Authenticate middleware.
func currentUser(r *http.Request) (*models.User, error) {
	user, ok := auth.UserFromContext(r.Context())
	if !ok {
		return nil, services.Unauthorized("Not authenticated")
	}
	return user, nil
}

// SearchHandler GET /api/search?q=
func SearchHandler(w http.ResponseWriter, r *http.Request) {
	actor, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}
	response, err := services.Search(actor, r.URL.Query().Get("q"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, response)
}
