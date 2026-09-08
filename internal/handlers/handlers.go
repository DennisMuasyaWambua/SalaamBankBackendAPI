package handlers

import (
	"encoding/json"
	"fundmanagementbackend/internal/models"
	"fundmanagementbackend/internal/services"
	"log/slog"
	"net/http"

	"golang.org/x/crypto/bcrypt"
)

func isSalaamEmail(email string) bool {
	return email != "" && email[len(email)-15:] == "@salaaminvestments.com"
}

func ManualRegistrationHandler(w http.ResponseWriter, r *http.Request) {
	var payload struct {
		Name     string `json:"name"`
		Email    string `json:"email"`
		Password string `json:"password"`
	}

	if !isSalaamEmail(payload.Email) {
		slog.Error("Invalid email domain", "email", payload.Email)
		http.Error(w, "Invalid email domain. system is only available for Salaam Investment Bank staff.", http.StatusBadRequest)
		return
	}

	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		slog.Error("Failed to decode request body", "error", err)
		http.Error(w, "Invalid request payload", http.StatusBadRequest)
		return
	}

	defer r.Body.Close()

	if r.Method != http.MethodPost {
		slog.Error("Method not allowed", "method", r.Method)
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}

	hashedPassword, err := bcrypt.GenerateFromPassword([]byte(payload.Password), bcrypt.DefaultCost)
	if err != nil {
		slog.Error("Failed to hash password", "error", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}

	user := models.User{
		Name:     payload.Name,
		Email:    payload.Email,
		Password: string(hashedPassword),
	}

	var defaultRole models.Role
	if err := services.DB.Where("name = ?", "DEFAULT USER").First(&defaultRole).Error; err != nil {
		slog.Error("Failed to find default user role", "error", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}
	user.RoleID = defaultRole.ID

	err = services.DB.Create(&user).Error
	if err != nil {
		slog.Error("Failed to create user", "error", err)
		http.Error(w, "Internal server error", http.StatusInternalServerError)
		return
	}

	w.WriteHeader(http.StatusCreated)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"message": "User registered successfully"})

}
func OauthRegistrationHandler(w http.ResponseWriter, r *http.Request) {

}
func LoginHandler(w http.ResponseWriter, r *http.Request) {}
