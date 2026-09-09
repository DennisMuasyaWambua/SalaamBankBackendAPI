package auth

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"fundmanagementbackend/internal/services"

	"golang.org/x/oauth2"
	"golang.org/x/oauth2/microsoft"
)

const (
	StateCookieName  = "sib_oauth_state"
	stateTTL         = 10 * time.Minute
	exchangeCodeTTL  = 2 * time.Minute
	graphMeEndpoint  = "https://graph.microsoft.com/v1.0/me"
	defaultAADTenant = "organizations" // work/school accounts only, never personal Microsoft accounts
)

// ErrOAuthNotConfigured is returned when the Microsoft credentials are absent.
var ErrOAuthNotConfigured = errors.New("Microsoft sign-in is not configured: set MICROSOFT_OAUTH_CLIENT_ID and MICROSOFT_OAUTH_CLIENT_SECRET")

// FrontendURL is where the browser is sent once the provider round-trip ends.
func FrontendURL() string {
	if value := strings.TrimSpace(os.Getenv("FRONTEND_URL")); value != "" {
		return strings.TrimSuffix(value, "/")
	}
	return "http://localhost:3000"
}

func redirectURL() string {
	if value := strings.TrimSpace(os.Getenv("OAUTH_REDIRECT_URL")); value != "" {
		return value
	}
	return "http://localhost:8080/api/auth/oauth/microsoft/callback"
}

// tenant identifies which Entra ID directory may sign in. Pinning this to the
// bank's tenant GUID is the strongest control; the default still excludes
// personal Microsoft accounts, and the email domain is checked either way.
func tenant() string {
	if value := strings.TrimSpace(os.Getenv("MICROSOFT_OAUTH_TENANT_ID")); value != "" {
		return value
	}
	return defaultAADTenant
}

// MicrosoftConfig builds the OAuth client from the environment.
func MicrosoftConfig() (*oauth2.Config, error) {
	clientID := strings.TrimSpace(os.Getenv("MICROSOFT_OAUTH_CLIENT_ID"))
	clientSecret := strings.TrimSpace(os.Getenv("MICROSOFT_OAUTH_CLIENT_SECRET"))
	if clientID == "" || clientSecret == "" {
		return nil, ErrOAuthNotConfigured
	}

	return &oauth2.Config{
		ClientID:     clientID,
		ClientSecret: clientSecret,
		RedirectURL:  redirectURL(),
		Endpoint:     microsoft.AzureADEndpoint(tenant()),
		Scopes:       []string{"openid", "profile", "email", "offline_access", "User.Read"},
	}, nil
}

// AuthCodeURL builds the consent URL. domain_hint sends the user straight to
// the bank's sign-in page; it is only a hint, so the callback re-checks the
// address that actually comes back.
func AuthCodeURL(config *oauth2.Config, state string) string {
	domain := strings.TrimPrefix(services.StaffEmailDomain(), "@")
	return config.AuthCodeURL(
		state,
		oauth2.AccessTypeOffline,
		oauth2.SetAuthURLParam("domain_hint", domain),
		oauth2.SetAuthURLParam("prompt", "select_account"),
	)
}

// NewState returns a random CSRF state value and the cookie that carries it.
func NewState() (string, *http.Cookie, error) {
	buffer := make([]byte, 32)
	if _, err := rand.Read(buffer); err != nil {
		return "", nil, err
	}
	state := hex.EncodeToString(buffer)

	cookie := &http.Cookie{
		Name:     StateCookieName,
		Value:    state,
		Path:     "/",
		HttpOnly: true,
		Secure:   isProduction(),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(stateTTL.Seconds()),
	}
	return state, cookie, nil
}

// ClearStateCookie expires the CSRF cookie once the round-trip completes.
func ClearStateCookie() *http.Cookie {
	return &http.Cookie{
		Name:     StateCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   isProduction(),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	}
}

// MicrosoftProfile is the subset of the Graph /me response we rely on.
type MicrosoftProfile struct {
	ID                string `json:"id"`
	DisplayName       string `json:"displayName"`
	Mail              string `json:"mail"`
	UserPrincipalName string `json:"userPrincipalName"`
}

// Email prefers the mailbox address; Graph leaves `mail` null on accounts with
// no Exchange licence, where the UPN is the working address.
func (p *MicrosoftProfile) Email() string {
	if strings.TrimSpace(p.Mail) != "" {
		return p.Mail
	}
	return p.UserPrincipalName
}

// FetchMicrosoftProfile exchanges the authorization code and reads the profile.
func FetchMicrosoftProfile(ctx context.Context, config *oauth2.Config, code string) (*MicrosoftProfile, error) {
	token, err := config.Exchange(ctx, code)
	if err != nil {
		return nil, errors.New("could not complete sign-in with Microsoft")
	}

	request, err := http.NewRequestWithContext(ctx, http.MethodGet, graphMeEndpoint, nil)
	if err != nil {
		return nil, err
	}

	response, err := config.Client(ctx, token).Do(request)
	if err != nil {
		return nil, errors.New("could not read your Microsoft profile")
	}
	defer response.Body.Close()

	if response.StatusCode != http.StatusOK {
		return nil, errors.New("could not read your Microsoft profile")
	}

	var profile MicrosoftProfile
	if err := json.NewDecoder(response.Body).Decode(&profile); err != nil {
		return nil, err
	}

	if !services.IsStaffEmail(profile.Email()) {
		return nil, errors.New("only " + services.StaffEmailDomain() + " accounts can access this system")
	}

	return &profile, nil
}

/* ---------------------------------------------------------------------------
   One-time handoff codes.

   The provider callback is a browser redirect, so the session token cannot be
   returned in the response body. Rather than putting a JWT in a query string —
   where it lands in browser history, proxy and server logs — the callback hands
   over a short-lived single-use code that the frontend server swaps for the
   token over a back channel.
--------------------------------------------------------------------------- */

type handoff struct {
	userID    int64
	expiresAt time.Time
}

var (
	handoffMu    sync.Mutex
	handoffCodes = make(map[string]handoff)
)

// NewHandoffCode issues a single-use code for the freshly authenticated user.
func NewHandoffCode(userID int64) (string, error) {
	buffer := make([]byte, 32)
	if _, err := rand.Read(buffer); err != nil {
		return "", err
	}
	code := hex.EncodeToString(buffer)

	handoffMu.Lock()
	defer handoffMu.Unlock()

	purgeExpiredLocked()
	handoffCodes[code] = handoff{userID: userID, expiresAt: time.Now().Add(exchangeCodeTTL)}

	return code, nil
}

// ConsumeHandoffCode redeems a code exactly once.
func ConsumeHandoffCode(code string) (int64, bool) {
	handoffMu.Lock()
	defer handoffMu.Unlock()

	entry, found := handoffCodes[code]
	if !found {
		return 0, false
	}
	delete(handoffCodes, code)

	if time.Now().After(entry.expiresAt) {
		return 0, false
	}
	return entry.userID, true
}

func purgeExpiredLocked() {
	now := time.Now()
	for code, entry := range handoffCodes {
		if now.After(entry.expiresAt) {
			delete(handoffCodes, code)
		}
	}
}

func isProduction() bool {
	return strings.EqualFold(os.Getenv("APP_ENV"), "production")
}
