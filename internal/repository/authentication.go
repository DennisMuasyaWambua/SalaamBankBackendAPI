package repository

import (
	"context"
	"fundmanagementbackend/internal/models"
)

type AuthenticationRepository interface {
	ManualRegistration(ctx context.Context, user *models.User) error
}
