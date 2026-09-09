package services

import (
	"errors"
	"strings"

	"fundmanagementbackend/internal/models"

	"gorm.io/gorm"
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

	var user models.User
	if err := DB.First(&user, userID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("User not found")
		}
		return nil, err
	}

	if err := DB.Model(&user).Update("role_id", role.ID).Error; err != nil {
		return nil, err
	}

	return LoadUserWithPermissions(userID)
}
