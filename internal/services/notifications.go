package services

// Notifications: how one desk tells the next that work has arrived.
//
// Every handoff in the onboarding chain sends two things — a row in the
// app and an email — because a desk cannot be relied on to be looking at
// the screen, and an inbox cannot be relied on to be read before the work
// is wanted. Both carry the same words and the same link.
//
// Sending is best-effort and never fails the move that caused it: a file
// that advanced but whose notification did not go out is recoverable, where
// a decision rolled back because an SMTP server was down is just lost work.

import (
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"fundmanagementbackend/internal/mail"
	"fundmanagementbackend/internal/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// NotifyInput is one message to one desk.
type NotifyInput struct {
	// The role the work is waiting on.
	Role    string
	Kind    string
	Title   string
	Message string
	// Path within the app where the work is, e.g. "/clients/{id}".
	Link       string
	ClientID   string
	ClientName string
	Actor      *models.User
}

// NotifyRole writes a notification to every active holder of a role and
// emails them. Errors are logged, never returned: see the file comment.
func NotifyRole(input NotifyInput) {
	if strings.TrimSpace(input.Role) == "" {
		return
	}

	var recipients []models.User
	err := DB.Joins("JOIN roles ON roles.id = users.role_id").
		Where("roles.name = ? AND users.suspended_at IS NULL", input.Role).
		Find(&recipients).Error
	if err != nil {
		slog.Error("Could not find who to notify", "role", input.Role, "error", err)
		return
	}
	if len(recipients) == 0 {
		// Worth saying plainly: a desk with nobody on it means the file is
		// sitting where no one will see it.
		slog.Warn("Nobody holds the role a file was handed to",
			"role", input.Role, "client", input.ClientID, "kind", input.Kind)
		return
	}

	now := time.Now()
	emailed := sendNotificationEmails(recipients, input)

	rows := make([]models.Notification, 0, len(recipients))
	for _, user := range recipients {
		row := models.Notification{
			ID:         uuid.NewString(),
			UserID:     user.ID,
			Role:       input.Role,
			Kind:       input.Kind,
			Title:      input.Title,
			Message:    input.Message,
			Link:       input.Link,
			ClientID:   input.ClientID,
			ClientName: input.ClientName,
			CreatedAt:  now,
		}
		if input.Actor != nil {
			row.ActorID = &input.Actor.ID
			row.ActorName = input.Actor.Name
		}
		if emailed {
			row.EmailedAt = &now
		}
		rows = append(rows, row)
	}
	if err := DB.Create(&rows).Error; err != nil {
		slog.Error("Could not write notifications", "role", input.Role, "error", err)
	}
}

// NotifyUser tells one named person rather than a whole desk — the shape a
// register needs, where work is owned by somebody rather than waiting on a
// role. Same best-effort contract as NotifyRole.
func NotifyUser(userID int64, input NotifyInput) {
	if userID == 0 {
		return
	}

	var user models.User
	if err := DB.Where("id = ? AND suspended_at IS NULL", userID).First(&user).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			slog.Warn("Notification raised for a user who cannot receive it",
				"user", userID, "kind", input.Kind)
			return
		}
		slog.Error("Could not find who to notify", "user", userID, "error", err)
		return
	}

	now := time.Now()
	row := models.Notification{
		ID:         uuid.NewString(),
		UserID:     user.ID,
		Role:       input.Role,
		Kind:       input.Kind,
		Title:      input.Title,
		Message:    input.Message,
		Link:       input.Link,
		ClientID:   input.ClientID,
		ClientName: input.ClientName,
		CreatedAt:  now,
	}
	if input.Actor != nil {
		row.ActorID = &input.Actor.ID
		row.ActorName = input.Actor.Name
	}
	if sendNotificationEmails([]models.User{user}, input) {
		row.EmailedAt = &now
	}
	if err := DB.Create(&row).Error; err != nil {
		slog.Error("Could not write notification", "user", userID, "error", err)
	}
}

// sendNotificationEmails mails every recipient who has an address, and
// reports whether the mail actually left the building.
func sendNotificationEmails(recipients []models.User, input NotifyInput) bool {
	if !mail.Configured() {
		slog.Warn("Notification raised but outbound mail is not configured",
			"role", input.Role, "kind", input.Kind, "client", input.ClientID)
		return false
	}

	link := strings.TrimRight(frontendURL(), "/") + input.Link
	sent := false
	for _, user := range recipients {
		if strings.TrimSpace(user.Email) == "" {
			continue
		}
		body := fmt.Sprintf(`Hello %s,

%s

%s
`, user.Name, input.Message, link)
		if err := mail.Send(user.Email, input.Title, body); err != nil {
			slog.Error("Notification email failed", "to", user.Email, "kind", input.Kind, "error", err)
			continue
		}
		sent = true
	}
	return sent
}

/* ---- Reading them ---- */

// NotificationList is one user's notifications and how many are unread.
type NotificationList struct {
	Unread        int64                 `json:"unread"`
	Notifications []models.Notification `json:"notifications"`
}

// ListNotifications returns a user's own notifications, newest first.
func ListNotifications(user *models.User, includeRead bool, limit int) (*NotificationList, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}

	query := DB.Where("user_id = ?", user.ID)
	if !includeRead {
		query = query.Where("read_at IS NULL")
	}

	rows := []models.Notification{}
	if err := query.Order("created_at DESC").Limit(limit).Find(&rows).Error; err != nil {
		return nil, err
	}

	var unread int64
	if err := DB.Model(&models.Notification{}).
		Where("user_id = ? AND read_at IS NULL", user.ID).
		Count(&unread).Error; err != nil {
		return nil, err
	}

	return &NotificationList{Unread: unread, Notifications: rows}, nil
}

// MarkNotificationRead marks one of the caller's own notifications read. A
// row belonging to someone else is simply not found: one officer marking a
// colleague's copy read would hide work from them.
func MarkNotificationRead(user *models.User, notificationID string) error {
	var row models.Notification
	err := DB.Where("id = ? AND user_id = ?", notificationID, user.ID).First(&row).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return NotFound("Notification not found")
		}
		return err
	}
	if row.ReadAt != nil {
		return nil
	}
	now := time.Now()
	return DB.Model(&models.Notification{}).Where("id = ?", row.ID).
		Update("read_at", now).Error
}

// MarkAllNotificationsRead clears the caller's own unread count.
func MarkAllNotificationsRead(user *models.User) error {
	return DB.Model(&models.Notification{}).
		Where("user_id = ? AND read_at IS NULL", user.ID).
		Update("read_at", time.Now()).Error
}

// DeleteNotification removes one of the caller's own notifications outright
// — read or not. Marking read only says it has been seen; this is for
// actually clearing it from the list, the same distinction an inbox draws
// between read and archived. A row belonging to someone else is simply not
// found, the same as MarkNotificationRead.
func DeleteNotification(user *models.User, notificationID string) error {
	result := DB.Where("id = ? AND user_id = ?", notificationID, user.ID).
		Delete(&models.Notification{})
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected == 0 {
		return NotFound("Notification not found")
	}
	return nil
}

// ClearReadNotifications deletes every one of the caller's own notifications
// already marked read. Unread ones are left alone — they are still live
// handoffs nobody has looked at yet, not clutter to sweep away.
func ClearReadNotifications(user *models.User) error {
	return DB.Where("user_id = ? AND read_at IS NOT NULL", user.ID).
		Delete(&models.Notification{}).Error
}
