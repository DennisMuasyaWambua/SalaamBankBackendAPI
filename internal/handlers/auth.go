package handlers

import (
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"time"

	"fundmanagementbackend/internal/auth"
	"fundmanagementbackend/internal/mail"
	"fundmanagementbackend/internal/models"
	"fundmanagementbackend/internal/services"
)

type sessionResponse struct {
	Token       string       `json:"token"`
	ExpiresAt   time.Time    `json:"expires_at"`
	User        *models.User `json:"user"`
	Permissions []string     `json:"permissions"`
}

func writeSession(w http.ResponseWriter, status int, user *models.User) {
	token, expiresAt, err := auth.IssueToken(user)
	if err != nil {
		slog.Error("Failed to issue token", "error", err)
		writeMessage(w, http.StatusInternalServerError, "Authentication is not configured")
		return
	}

	writeJSON(w, status, sessionResponse{
		Token:       token,
		ExpiresAt:   expiresAt,
		User:        user,
		Permissions: user.PermissionNames(),
	})
}

// ManualRegistrationHandler creates a password-backed staff account.
// POST /api/auth/register
func ManualRegistrationHandler(w http.ResponseWriter, r *http.Request) {
	var payload struct {
		Name     string `json:"name"`
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if err := decode(r, &payload); err != nil {
		writeError(w, err)
		return
	}

	user, err := services.RegisterUser(payload.Name, payload.Email, payload.Password)
	if err != nil {
		writeError(w, err)
		return
	}

	writeSession(w, http.StatusCreated, user)
}

// LoginHandler exchanges staff credentials for a bearer token.
// POST /api/auth/login
func LoginHandler(w http.ResponseWriter, r *http.Request) {
	var payload struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}
	if err := decode(r, &payload); err != nil {
		writeError(w, err)
		return
	}

	user, err := services.AuthenticateUser(payload.Email, payload.Password)
	if err != nil {
		writeError(w, err)
		return
	}

	writeSession(w, http.StatusOK, user)
}

// MeHandler returns the caller with the permissions their role grants, which is
// what the frontend uses to decide which screens to offer.
// GET /api/auth/me
func MeHandler(w http.ResponseWriter, r *http.Request) {
	user, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"user":        user,
		"permissions": user.PermissionNames(),
	})
}

// OauthStartHandler begins the Microsoft round-trip.
// GET /api/auth/oauth/microsoft
func OauthStartHandler(w http.ResponseWriter, r *http.Request) {
	config, err := auth.MicrosoftConfig()
	if err != nil {
		redirectToLogin(w, r, err.Error())
		return
	}

	state, cookie, err := auth.NewState()
	if err != nil {
		slog.Error("Failed to create OAuth state", "error", err)
		redirectToLogin(w, r, "Could not start Microsoft sign-in")
		return
	}

	http.SetCookie(w, cookie)
	http.Redirect(w, r, auth.AuthCodeURL(config, state), http.StatusTemporaryRedirect)
}

// OauthCallbackHandler completes the round-trip, provisions or adopts the
// account, and hands the browser a single-use code for the frontend to redeem.
// GET /api/auth/oauth/microsoft/callback
func OauthCallbackHandler(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, auth.ClearStateCookie())

	if providerError := r.URL.Query().Get("error"); providerError != "" {
		redirectToLogin(w, r, "Microsoft sign-in was cancelled")
		return
	}

	stateCookie, err := r.Cookie(auth.StateCookieName)
	if err != nil || stateCookie.Value == "" || stateCookie.Value != r.URL.Query().Get("state") {
		slog.Warn("OAuth state mismatch", "remote", r.RemoteAddr)
		redirectToLogin(w, r, "Sign-in request expired, please try again")
		return
	}

	config, err := auth.MicrosoftConfig()
	if err != nil {
		redirectToLogin(w, r, err.Error())
		return
	}

	profile, err := auth.FetchMicrosoftProfile(r.Context(), config, r.URL.Query().Get("code"))
	if err != nil {
		slog.Warn("OAuth profile rejected", "error", err)
		redirectToLogin(w, r, err.Error())
		return
	}

	user, err := services.UpsertOAuthUser(
		models.ProviderMicrosoft, profile.ID, profile.DisplayName, profile.Email())
	if err != nil {
		var serviceErr *services.Error
		if errors.As(err, &serviceErr) {
			redirectToLogin(w, r, serviceErr.Message)
			return
		}
		slog.Error("Failed to provision OAuth user", "error", err)
		redirectToLogin(w, r, "Could not complete sign-in")
		return
	}

	code, err := auth.NewHandoffCode(user.ID)
	if err != nil {
		slog.Error("Failed to create handoff code", "error", err)
		redirectToLogin(w, r, "Could not complete sign-in")
		return
	}

	target := auth.FrontendURL() + "/auth/callback?code=" + url.QueryEscape(code)
	http.Redirect(w, r, target, http.StatusTemporaryRedirect)
}

// OauthExchangeHandler swaps a single-use handoff code for a bearer token. The
// frontend server calls this over a back channel, never the browser.
// POST /api/auth/oauth/exchange
func OauthExchangeHandler(w http.ResponseWriter, r *http.Request) {
	var payload struct {
		Code string `json:"code"`
	}
	if err := decode(r, &payload); err != nil {
		writeError(w, err)
		return
	}

	userID, ok := auth.ConsumeHandoffCode(payload.Code)
	if !ok {
		writeMessage(w, http.StatusUnauthorized, "Sign-in code is invalid or has already been used")
		return
	}

	user, err := services.LoadUserWithPermissions(userID)
	if err != nil {
		writeError(w, err)
		return
	}

	writeSession(w, http.StatusOK, user)
}

// ForgotPasswordHandler starts the reset flow: if the address belongs to a
// password account, an email carries a single-use link. The response is the
// same whether or not the account exists, so the endpoint cannot be used to
// discover who is registered.
// POST /api/auth/forgot-password
func ForgotPasswordHandler(w http.ResponseWriter, r *http.Request) {
	var payload struct {
		Email string `json:"email"`
	}
	if err := decode(r, &payload); err != nil {
		writeError(w, err)
		return
	}

	request, err := services.RequestPasswordReset(payload.Email)
	if err != nil {
		writeError(w, err)
		return
	}
	if request != nil {
		go sendResetEmail(request)
	}

	writeMessage(w, http.StatusOK,
		"If that email belongs to a staff account, a reset link is on its way.")
}

// ResetPasswordHandler redeems an emailed token and signs the user in with a
// fresh token, so they land straight in the app.
// POST /api/auth/reset-password
func ResetPasswordHandler(w http.ResponseWriter, r *http.Request) {
	var payload struct {
		Token    string `json:"token"`
		Password string `json:"password"`
	}
	if err := decode(r, &payload); err != nil {
		writeError(w, err)
		return
	}

	user, err := services.ResetPassword(payload.Token, payload.Password)
	if err != nil {
		writeError(w, err)
		return
	}

	writeSession(w, http.StatusOK, user)
}

// ChangePasswordHandler updates the signed-in user's password after checking
// the current one. Mounted behind Authenticate.
// POST /api/auth/change-password
func ChangePasswordHandler(w http.ResponseWriter, r *http.Request) {
	user, err := currentUser(r)
	if err != nil {
		writeError(w, err)
		return
	}

	var payload struct {
		CurrentPassword string `json:"current_password"`
		NewPassword     string `json:"new_password"`
	}
	if err := decode(r, &payload); err != nil {
		writeError(w, err)
		return
	}

	if err := services.ChangePassword(user, payload.CurrentPassword, payload.NewPassword); err != nil {
		writeError(w, err)
		return
	}

	// The old token is now retired; hand back a fresh one so this session lives.
	writeSession(w, http.StatusOK, user)
}

// sendResetEmail composes and delivers the reset link. It runs off the request
// path, so a slow mailbox never holds up the caller, and a delivery failure is
// logged rather than surfaced (which would leak whether the address exists).
func sendResetEmail(request *services.PasswordResetRequest) {
	link := auth.FrontendURL() + "/reset-password?token=" + url.QueryEscape(request.Token)
	body := "Hello " + request.User.Name + ",\n\n" +
		"We received a request to reset the password on your Salaam Fund Management " +
		"account. Open the link below within the hour to choose a new one:\n\n" +
		link + "\n\n" +
		"If you did not ask for this, you can ignore this email; your password stays " +
		"the same.\n\n" +
		"Salaam Investment Bank"

	if err := mail.Send(request.User.Email, "Reset your Salaam Fund Management password", body); err != nil {
		slog.Error("Failed to send password reset email", "email", request.User.Email, "error", err)
	}
}

func redirectToLogin(w http.ResponseWriter, r *http.Request, message string) {
	target := auth.FrontendURL() + "/login?error=" + url.QueryEscape(message)
	http.Redirect(w, r, target, http.StatusTemporaryRedirect)
}
