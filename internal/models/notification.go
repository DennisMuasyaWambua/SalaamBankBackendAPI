package models

import "time"

/* ---- Notifications -----------------------------------------------------
   What one desk tells the next when it hands work on. The onboarding chain
   is the reason this exists: a clerk finishes capturing a file and the risk
   officer has to learn of it without anyone telephoning them, and the same
   again when risk decides and legal takes over.

   Addressed to a role rather than a person: the work belongs to whichever
   officer on that desk picks it up, not to one named individual, and a desk
   with three officers should not have the file land silently with the one
   who happens to be on leave. A row is written per user holding the role at
   the time, so each of them can mark their own copy read without clearing
   it from under their colleagues. */

// What a notification is about. The kind travels with the row so a screen can
// group or filter without parsing the message.
const (
	// A clerk finished capturing a client file and the risk desk is next.
	NotificationClientCaptured = "CLIENT_CAPTURED"
	// The risk desk decided on a client and legal is next.
	NotificationRiskDecided = "RISK_DECIDED"
	// Legal decided, which ends the onboarding one way or the other.
	NotificationLegalDecided = "LEGAL_DECIDED"
	// A file was sent back down the chain for correction.
	NotificationReturned = "RETURNED"
)

// Notification is one message waiting for one user. Its Link is where the
// work actually is, so reading the notification and doing the work are one
// click apart.
type Notification struct {
	ID string `gorm:"type:char(36);primaryKey" json:"id"`
	// Who it is for, and the desk it was addressed to. The role is kept
	// alongside the user so a screen can say which hat this arrived under.
	UserID int64  `gorm:"not null;index:idx_notification_user_read" json:"user_id"`
	Role   string `gorm:"size:40" json:"role"`

	Kind    string `gorm:"size:40;not null;index" json:"kind"`
	Title   string `gorm:"size:200;not null" json:"title"`
	Message string `gorm:"type:text" json:"message"`
	// Where to go to act on it, as a path the frontend can route to.
	Link string `gorm:"size:255" json:"link"`

	// The client it concerns, where it concerns one.
	ClientID   string `gorm:"type:char(36);index" json:"client_id"`
	ClientName string `gorm:"size:255" json:"client_name"`

	// Who caused it — the officer whose action sent it, so a desk can see
	// where a handoff came from.
	ActorID   *int64 `json:"actor_id"`
	ActorName string `gorm:"size:160" json:"actor_name"`

	ReadAt *time.Time `gorm:"index:idx_notification_user_read" json:"read_at"`
	// Whether the matching email went out. Recorded rather than assumed:
	// outbound mail is best-effort and a desk should be able to tell whether
	// the message only ever appeared in the app.
	EmailedAt *time.Time `json:"emailed_at"`
	CreatedAt time.Time  `gorm:"index" json:"created_at"`
}
