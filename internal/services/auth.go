package services

import (
	"errors"
	"log/slog"
	"os"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"

	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

const defaultStaffDomain = "@salaaminvestments.com"

// StaffEmailDomain is the only domain allowed to hold an account, for both
// password and OAuth sign-up. Override with STAFF_EMAIL_DOMAIN.
func StaffEmailDomain() string {
	if domain := strings.TrimSpace(os.Getenv("STAFF_EMAIL_DOMAIN")); domain != "" {
		return strings.ToLower(domain)
	}
	return defaultStaffDomain
}

// IsStaffEmail reports whether an address belongs to the bank's domain.
func IsStaffEmail(email string) bool {
	return strings.HasSuffix(NormalizeEmail(email), StaffEmailDomain())
}

func NormalizeEmail(email string) string {
	return strings.ToLower(strings.TrimSpace(email))
}

// RegisterUser creates a password-backed staff account.
func RegisterUser(name, email, password string) (*models.User, error) {
	name = strings.TrimSpace(name)
	email = NormalizeEmail(email)

	if name == "" {
		return nil, errors.New("Name is required")
	}
	if !IsStaffEmail(email) {
		return nil, errors.New("Registration is limited to " + StaffEmailDomain() + " addresses")
	}
	if len(password) < 8 {
		return nil, errors.New("Password must be at least 8 characters")
	}

	var existing models.User
	err := DB.Where("email = ?", email).First(&existing).Error
	if err == nil {
		return nil, Conflict("An account with that email already exists")
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}

	hashed, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return nil, err
	}

	roleID, err := initialRoleID()
	if err != nil {
		return nil, err
	}

	user := models.User{
		Name:     name,
		Email:    email,
		Password: string(hashed),
		Provider: models.ProviderLocal,
		RoleID:   roleID,
	}
	if err := DB.Create(&user).Error; err != nil {
		return nil, err
	}

	return LoadUserWithPermissions(user.ID)
}

// AuthenticateUser verifies a password login.
func AuthenticateUser(email, password string) (*models.User, error) {
	email = NormalizeEmail(email)

	var user models.User
	if err := DB.Where("email = ?", email).First(&user).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, Unauthorized("Invalid email or password")
		}
		return nil, err
	}

	if user.Provider != models.ProviderLocal {
		return nil, errors.New("This account signs in with " + user.Provider + ". Use the single sign-on button.")
	}

	if err := bcrypt.CompareHashAndPassword([]byte(user.Password), []byte(password)); err != nil {
		return nil, Unauthorized("Invalid email or password")
	}
	if user.IsSuspended() {
		return nil, Forbidden(SuspendedAccountMessage)
	}

	touchLastLogin(&user)
	return LoadUserWithPermissions(user.ID)
}

// UpsertOAuthUser links or creates an account from a verified provider profile.
// The caller must already have checked the address belongs to the staff domain.
func UpsertOAuthUser(provider, providerID, name, email string) (*models.User, error) {
	email = NormalizeEmail(email)
	if !IsStaffEmail(email) {
		return nil, Forbidden("Only " + StaffEmailDomain() + " accounts can access this system")
	}

	var user models.User
	err := DB.Where("email = ?", email).First(&user).Error

	switch {
	case err == nil:
		if user.IsSuspended() {
			return nil, Forbidden(SuspendedAccountMessage)
		}
		// Adopt an existing account the first time it signs in with the provider.
		updates := map[string]any{"provider": provider, "provider_id": providerID}
		if strings.TrimSpace(user.Name) == "" && name != "" {
			updates["name"] = name
		}
		if err := DB.Model(&user).Updates(updates).Error; err != nil {
			return nil, err
		}

	case errors.Is(err, gorm.ErrRecordNotFound):
		roleID, roleErr := initialRoleID()
		if roleErr != nil {
			return nil, roleErr
		}
		if strings.TrimSpace(name) == "" {
			name = strings.Split(email, "@")[0]
		}
		user = models.User{
			Name:       name,
			Email:      email,
			Password:   "",
			Provider:   provider,
			ProviderID: providerID,
			RoleID:     roleID,
		}
		if err := DB.Create(&user).Error; err != nil {
			return nil, err
		}

	default:
		return nil, err
	}

	touchLastLogin(&user)
	return LoadUserWithPermissions(user.ID)
}

// LoadUserWithPermissions returns a user with its role and grants preloaded,
// which is what the RBAC middleware checks against.
func LoadUserWithPermissions(id int64) (*models.User, error) {
	var user models.User
	err := DB.Preload("Role.Permissions").First(&user, id).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("User not found")
		}
		return nil, err
	}
	return &user, nil
}

// EnsureBootstrapAdmin promotes the account named by BOOTSTRAP_ADMIN_EMAIL to
// ADMIN on boot.
//
// Role changes are guarded by admin:users and new sign-ups land on DEFAULT
// USER, so a database that already held accounts before RBAC existed has no
// way to mint its first administrator. This is that break-glass path; leaving
// the variable unset disables it.
func EnsureBootstrapAdmin() {
	email := NormalizeEmail(os.Getenv("BOOTSTRAP_ADMIN_EMAIL"))
	if email == "" {
		return
	}

	var role models.Role
	if err := DB.Where("name = ?", RoleAdmin).First(&role).Error; err != nil {
		slog.Error("Cannot bootstrap administrator: ADMIN role missing", "error", err)
		return
	}

	var user models.User
	if err := DB.Where("email = ?", email).First(&user).Error; err != nil {
		slog.Warn("BOOTSTRAP_ADMIN_EMAIL has no account yet; register it and restart", "email", email)
		return
	}

	if user.RoleID == role.ID {
		return
	}

	if err := DB.Model(&user).Update("role_id", role.ID).Error; err != nil {
		slog.Error("Failed to bootstrap administrator", "email", email, "error", err)
		return
	}

	slog.Info("Bootstrap administrator promoted", "email", email)
}

// initialRoleID bootstraps the very first account as ADMIN so the platform has
// someone who can assign roles; everyone after that starts with no access.
func initialRoleID() (int64, error) {
	var users int64
	if err := DB.Model(&models.User{}).Count(&users).Error; err != nil {
		return 0, err
	}

	roleName := RoleDefaultUser
	if users == 0 {
		roleName = RoleAdmin
	}

	var role models.Role
	if err := DB.Where("name = ?", roleName).First(&role).Error; err != nil {
		return 0, err
	}
	return role.ID, nil
}

func touchLastLogin(user *models.User) {
	now := time.Now()
	DB.Model(user).UpdateColumn("last_login_at", now)
}
