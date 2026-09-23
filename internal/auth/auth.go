package auth

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"
	"fundmanagementbackend/internal/services"

	"github.com/golang-jwt/jwt/v5"
)

const (
	TokenTTL = 8 * time.Hour
	issuer   = "salaam-fund-management"
)

type contextKey struct{}

var userContextKey contextKey

// ErrMissingSecret is returned when JWT_SECRET is absent or too weak to sign with.
var ErrMissingSecret = errors.New("JWT_SECRET must be set to at least 32 characters")

func signingKey() ([]byte, error) {
	secret := os.Getenv("JWT_SECRET")
	if len(secret) < 32 {
		return nil, ErrMissingSecret
	}
	return []byte(secret), nil
}

// CheckConfiguration surfaces signing misconfiguration at boot rather than on
// the first login attempt.
func CheckConfiguration() error {
	_, err := signingKey()
	return err
}

// IssueToken mints a bearer token identifying the user. Permissions are
// deliberately not embedded: they are re-read per request so a role change
// takes effect immediately instead of when the token expires.
func IssueToken(user *models.User) (string, time.Time, error) {
	key, err := signingKey()
	if err != nil {
		return "", time.Time{}, err
	}

	expiresAt := time.Now().Add(TokenTTL)
	claims := jwt.RegisteredClaims{
		Subject:   strconv.FormatInt(user.ID, 10),
		Issuer:    issuer,
		IssuedAt:  jwt.NewNumericDate(time.Now()),
		ExpiresAt: jwt.NewNumericDate(expiresAt),
	}

	signed, err := jwt.NewWithClaims(jwt.SigningMethodHS256, claims).SignedString(key)
	if err != nil {
		return "", time.Time{}, err
	}
	return signed, expiresAt, nil
}

func parseToken(raw string) (userID int64, issuedAt time.Time, err error) {
	key, err := signingKey()
	if err != nil {
		return 0, time.Time{}, err
	}

	claims := &jwt.RegisteredClaims{}
	token, err := jwt.ParseWithClaims(
		raw,
		claims,
		func(*jwt.Token) (any, error) { return key, nil },
		jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}),
		jwt.WithIssuer(issuer),
		jwt.WithExpirationRequired(),
	)
	if err != nil || !token.Valid {
		return 0, time.Time{}, errors.New("invalid token")
	}

	id, err := strconv.ParseInt(claims.Subject, 10, 64)
	if err != nil {
		return 0, time.Time{}, err
	}
	if claims.IssuedAt != nil {
		issuedAt = claims.IssuedAt.Time
	}
	return id, issuedAt, nil
}

// Authenticate resolves the bearer token into the authenticated user and puts
// it on the request context with its role and permissions preloaded.
func Authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw := bearerToken(r)
		if raw == "" {
			writeJSON(w, http.StatusUnauthorized, "Missing bearer token")
			return
		}

		userID, issuedAt, err := parseToken(raw)
		if err != nil {
			if errors.Is(err, ErrMissingSecret) {
				slog.Error("Cannot verify tokens", "error", err)
				writeJSON(w, http.StatusInternalServerError, "Authentication is not configured")
				return
			}
			writeJSON(w, http.StatusUnauthorized, "Invalid or expired session")
			return
		}

		user, err := services.LoadUserWithPermissions(userID)
		if err != nil {
			writeJSON(w, http.StatusUnauthorized, "Session is no longer valid")
			return
		}

		// A password reset or change stamps PasswordChangedAt, retiring every
		// token minted before it — so a stolen or shared session dies the
		// moment the password is replaced. The one-second slack absorbs the
		// truncation of the token's IssuedAt claim to whole seconds.
		if user.PasswordChangedAt != nil && issuedAt.Add(time.Second).Before(*user.PasswordChangedAt) {
			writeJSON(w, http.StatusUnauthorized, "Your session ended because the password was changed")
			return
		}

		// Checked per request for the same reason permissions are: a suspension
		// has to bite on the very next call, not when the token expires.
		if user.IsSuspended() {
			slog.Warn("Suspended account refused", "user", user.Email)
			writeJSON(w, http.StatusUnauthorized, services.SuspendedAccountMessage)
			return
		}

		ctx := context.WithValue(r.Context(), userContextKey, user)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// RequirePermission blocks the request unless the caller's role grants the
// named permission. Must be mounted after Authenticate.
func RequirePermission(permission string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			user, ok := UserFromContext(r.Context())
			if !ok {
				writeJSON(w, http.StatusUnauthorized, "Not authenticated")
				return
			}

			if !user.HasPermission(permission) {
				slog.Warn("Permission denied",
					"user", user.Email, "role", user.Role.Name, "permission", permission)
				writeJSON(w, http.StatusForbidden, "Your role does not grant "+permission)
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}

// RequireAnyPermission admits the request if the caller holds at least one of
// the listed permissions, for actions open to more than one control stage.
func RequireAnyPermission(permissions ...string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			user, ok := UserFromContext(r.Context())
			if !ok {
				writeJSON(w, http.StatusUnauthorized, "Not authenticated")
				return
			}

			for _, permission := range permissions {
				if user.HasPermission(permission) {
					next.ServeHTTP(w, r)
					return
				}
			}

			slog.Warn("Permission denied",
				"user", user.Email, "role", user.Role.Name, "requires", permissions)
			writeJSON(w, http.StatusForbidden,
				"Your role does not grant "+strings.Join(permissions, " or "))
		})
	}
}

// UserFromContext returns the authenticated user placed by Authenticate.
func UserFromContext(ctx context.Context) (*models.User, bool) {
	user, ok := ctx.Value(userContextKey).(*models.User)
	return user, ok
}

func bearerToken(r *http.Request) string {
	header := r.Header.Get("Authorization")
	if header == "" {
		return ""
	}
	scheme, token, found := strings.Cut(header, " ")
	if !found || !strings.EqualFold(scheme, "Bearer") {
		return ""
	}
	return strings.TrimSpace(token)
}

func writeJSON(w http.ResponseWriter, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	json.NewEncoder(w).Encode(map[string]string{"message": message})
}
