package services

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"time"

	"fundmanagementbackend/internal/models"

	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
)

const (
	// ResetTokenTTL is how long an emailed reset link stays valid.
	ResetTokenTTL = time.Hour
	// resetRequestInterval stops a mailbox being flooded by repeated requests.
	resetRequestInterval = time.Minute
	minPasswordLength    = 8

	AuditModuleAuth = "Authentication"
)

// PasswordResetRequest is what the caller needs to deliver a reset link. The
// raw token exists only here and in the email; the table holds its hash.
type PasswordResetRequest struct {
	User  *models.User
	Token string
}

// RequestPasswordReset issues a single-use reset token for a password-backed
// account. It returns nil, nil when no such account exists or one was issued a
// moment ago, so the caller can answer identically either way and the endpoint
// does not reveal which addresses are registered.
func RequestPasswordReset(email string) (*PasswordResetRequest, error) {
	email = NormalizeEmail(email)
	if email == "" {
		return nil, BadRequest("Email is required")
	}

	var user models.User
	if err := DB.Where("email = ?", email).First(&user).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			slog.Info("Password reset requested for unknown address", "email", email)
			return nil, nil
		}
		return nil, err
	}
	if user.Provider != models.ProviderLocal {
		slog.Info("Password reset requested for single sign-on account",
			"email", email, "provider", user.Provider)
		return nil, nil
	}
	if user.IsSuspended() {
		slog.Info("Password reset requested for suspended account", "email", email)
		return nil, nil
	}

	var recent int64
	err := DB.Model(&models.PasswordResetToken{}).
		Where("user_id = ? AND created_at > ?", user.ID, time.Now().Add(-resetRequestInterval)).
		Count(&recent).Error
	if err != nil {
		return nil, err
	}
	if recent > 0 {
		slog.Info("Password reset throttled", "email", email)
		return nil, nil
	}

	raw, hash, err := newResetToken()
	if err != nil {
		return nil, err
	}

	err = DB.Transaction(func(tx *gorm.DB) error {
		// One live link per account: a fresh request supersedes the last one.
		if err := tx.Model(&models.PasswordResetToken{}).
			Where("user_id = ? AND used_at IS NULL", user.ID).
			Update("used_at", time.Now()).Error; err != nil {
			return err
		}
		return tx.Create(&models.PasswordResetToken{
			UserID:    user.ID,
			TokenHash: hash,
			ExpiresAt: time.Now().Add(ResetTokenTTL),
		}).Error
	})
	if err != nil {
		return nil, err
	}

	return &PasswordResetRequest{User: &user, Token: raw}, nil
}

// ResetPassword redeems an emailed token and sets a new password.
func ResetPassword(rawToken, password string) (*models.User, error) {
	if rawToken == "" {
		return nil, BadRequest("Reset token is required")
	}
	if err := validatePassword(password); err != nil {
		return nil, err
	}

	var token models.PasswordResetToken
	err := DB.Where("token_hash = ?", hashToken(rawToken)).First(&token).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, BadRequest("This reset link is invalid or has already been used")
		}
		return nil, err
	}
	if token.UsedAt != nil {
		return nil, BadRequest("This reset link is invalid or has already been used")
	}
	if time.Now().After(token.ExpiresAt) {
		return nil, BadRequest("This reset link has expired. Request a new one.")
	}

	var user models.User
	if err := DB.First(&user, token.UserID).Error; err != nil {
		return nil, err
	}
	if user.Provider != models.ProviderLocal {
		return nil, BadRequest("This account signs in with " + user.Provider + " and has no password")
	}

	hashed, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return nil, err
	}

	now := time.Now()
	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&user).Updates(map[string]any{
			"password":            string(hashed),
			"password_changed_at": now,
		}).Error; err != nil {
			return err
		}
		return tx.Model(&token).Update("used_at", now).Error
	})
	if err != nil {
		return nil, err
	}

	RecordAudit(&user, AuditModuleAuth, "Reset password via emailed link", user.Email, "")
	return LoadUserWithPermissions(user.ID)
}

// ChangePassword lets a signed-in user replace their password after proving
// they know the current one.
func ChangePassword(user *models.User, current, next string) error {
	if user.Provider != models.ProviderLocal {
		return BadRequest("This account signs in with " + user.Provider + " and has no password to change")
	}
	if current == "" {
		return BadRequest("Current password is required")
	}
	if err := validatePassword(next); err != nil {
		return err
	}
	if err := bcrypt.CompareHashAndPassword([]byte(user.Password), []byte(current)); err != nil {
		return Unauthorized("Current password is incorrect")
	}
	if current == next {
		return BadRequest("New password must differ from the current one")
	}

	hashed, err := bcrypt.GenerateFromPassword([]byte(next), bcrypt.DefaultCost)
	if err != nil {
		return err
	}

	now := time.Now()
	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(user).Updates(map[string]any{
			"password":            string(hashed),
			"password_changed_at": now,
		}).Error; err != nil {
			return err
		}
		// Any reset link still in flight belonged to the old password.
		return tx.Model(&models.PasswordResetToken{}).
			Where("user_id = ? AND used_at IS NULL", user.ID).
			Update("used_at", now).Error
	})
	if err != nil {
		return err
	}

	RecordAudit(user, AuditModuleAuth, "Changed password", user.Email, "")
	return nil
}

func validatePassword(password string) error {
	if len(password) < minPasswordLength {
		return BadRequest("Password must be at least 8 characters")
	}
	return nil
}

func newResetToken() (raw, hash string, err error) {
	buffer := make([]byte, 32)
	if _, err := rand.Read(buffer); err != nil {
		return "", "", err
	}
	raw = hex.EncodeToString(buffer)
	return raw, hashToken(raw), nil
}

func hashToken(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}
