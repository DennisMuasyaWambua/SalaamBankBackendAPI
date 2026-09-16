package services

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"

	"gorm.io/gorm"
)

const (
	AuditModuleAdmin = "Administration"

	// SuspendedAccountMessage is what a suspended user sees whichever way they
	// try to get in: password login, single sign-on or an existing token.
	SuspendedAccountMessage = "This account has been suspended. Contact an administrator."
)

func ListUsers() ([]models.User, error) {
	var users []models.User
	if err := DB.Preload("Role").Order("id").Find(&users).Error; err != nil {
		return nil, err
	}
	return users, nil
}

func ListRoles() ([]models.Role, error) {
	var roles []models.Role
	if err := DB.Preload("Permissions").Order("name").Find(&roles).Error; err != nil {
		return nil, err
	}
	return roles, nil
}

func ListPermissions() ([]models.Permission, error) {
	var permissions []models.Permission
	if err := DB.Order("name").Find(&permissions).Error; err != nil {
		return nil, err
	}
	return permissions, nil
}

// AssignRole moves a user onto a different role. An administrator cannot change
// their own role, which stops the last admin from locking everyone out.
func AssignRole(actor *models.User, userID int64, roleName string) (*models.User, error) {
	if actor.ID == userID {
		return nil, Forbidden("You cannot change your own role")
	}

	roleName = strings.ToUpper(strings.TrimSpace(roleName))
	if roleName == "" {
		return nil, BadRequest("Role name is required")
	}

	var role models.Role
	if err := DB.Where("name = ?", roleName).First(&role).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("Role not found")
		}
		return nil, err
	}

	user, err := LoadUserWithPermissions(userID)
	if err != nil {
		return nil, err
	}

	if err := updateUser(userID, "role_id", role.ID); err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleAdmin, "Assigned role "+role.Name, user.Email,
		"Previously "+user.Role.Name)
	return LoadUserWithPermissions(userID)
}

// SuspendUser locks an account. Sign-in is refused from now on and any bearer
// token the user already holds stops working on its next request, because the
// middleware re-reads the account each time rather than trusting the token.
// An administrator cannot suspend themselves, for the same reason they cannot
// change their own role.
func SuspendUser(actor *models.User, userID int64) (*models.User, error) {
	if actor.ID == userID {
		return nil, Forbidden("You cannot suspend your own account")
	}

	user, err := LoadUserWithPermissions(userID)
	if err != nil {
		return nil, err
	}
	if user.IsSuspended() {
		return nil, Conflict("This account is already suspended")
	}

	if err := updateUser(userID, "suspended_at", time.Now()); err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleAdmin, "Suspended user", user.Email, user.Name)
	return LoadUserWithPermissions(userID)
}

// ReinstateUser lifts a suspension. The account comes back exactly as it was,
// role included; an administrator who wants it back with less access changes
// the role separately.
func ReinstateUser(actor *models.User, userID int64) (*models.User, error) {
	user, err := LoadUserWithPermissions(userID)
	if err != nil {
		return nil, err
	}
	if !user.IsSuspended() {
		return nil, Conflict("This account is not suspended")
	}

	if err := updateUser(userID, "suspended_at", nil); err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleAdmin, "Reinstated user", user.Email, user.Name)
	return LoadUserWithPermissions(userID)
}

// DeleteUser removes an account outright.
//
// It is refused while the user is on record anywhere in the business data — as
// a client's account officer or portal login, or as the maker or checker of an
// order or an accounting transaction — because those rows have to keep naming
// a real person for the trail to mean anything. Such an account is suspended
// instead, which locks it out and leaves the history intact. Deletion is for
// accounts that never did anything: a mistaken sign-up, a leaver who never
// logged in.
func DeleteUser(actor *models.User, userID int64) error {
	if actor.ID == userID {
		return Forbidden("You cannot delete your own account")
	}

	user, err := LoadUserWithPermissions(userID)
	if err != nil {
		return err
	}

	history, err := userHistory(userID)
	if err != nil {
		return err
	}
	if len(history) > 0 {
		return Conflict("This account cannot be deleted because it is " +
			strings.Join(history, ", ") + ". Suspend it instead to keep the record intact.")
	}

	err = DB.Transaction(func(tx *gorm.DB) error {
		// Reset links are the only rows that hang off a user with no history;
		// they hold nothing worth keeping once the account is gone.
		if err := tx.Where("user_id = ?", userID).Delete(&models.PasswordResetToken{}).Error; err != nil {
			return err
		}
		return tx.Delete(&models.User{}, userID).Error
	})
	if err != nil {
		return err
	}

	// The audit row carries the name and role because the user_id it points at
	// no longer resolves.
	RecordAudit(actor, AuditModuleAdmin, "Deleted user", user.Email,
		user.Name+" ("+user.Role.Name+")")
	return nil
}

// updateUser sets one column by primary key.
//
// It deliberately addresses the row through a bare struct rather than the
// loaded user: GORM's belongs-to hook copies a preloaded Role's id back into
// role_id on every update, which would silently undo a role change and write
// the role and its permissions again on every suspension.
func updateUser(userID int64, column string, value any) error {
	return DB.Model(&models.User{ID: userID}).Update(column, value).Error
}

// userHistory names every place the business data still refers to the user.
// Empty means the account can be deleted without leaving a dangling reference.
func userHistory(userID int64) ([]string, error) {
	checks := []struct {
		model    any
		where    string
		args     []any
		singular string
		plural   string
	}{
		{&models.ClientProfile{}, "account_officer_id = ?", []any{userID},
			"the account officer of %d client", "the account officer of %d clients"},
		{&models.ClientProfile{}, "user_id = ?", []any{userID},
			"the portal login of %d client", "the portal login of %d clients"},
		{&models.Order{}, "maker_id = ?", []any{userID},
			"the maker of %d order", "the maker of %d orders"},
		{&models.ApprovalRequest{}, "checker_id = ? OR approver_id = ?", []any{userID, userID},
			"the checker or approver of %d order", "the checker or approver of %d orders"},
		{&models.Transaction{}, "maker_id = ? OR checker_id = ?", []any{userID, userID},
			"the maker or checker of %d accounting transaction", "the maker or checker of %d accounting transactions"},
	}

	var history []string
	for _, check := range checks {
		var count int64
		if err := DB.Model(check.model).Where(check.where, check.args...).Count(&count).Error; err != nil {
			return nil, err
		}
		if count == 0 {
			continue
		}
		format := check.plural
		if count == 1 {
			format = check.singular
		}
		history = append(history, fmt.Sprintf(format, count))
	}
	return history, nil
}
