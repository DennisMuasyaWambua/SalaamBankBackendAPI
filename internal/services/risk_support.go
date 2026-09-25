package services

import (
	"io"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"fundmanagementbackend/internal/mail"
	"fundmanagementbackend/internal/models"

	"github.com/google/uuid"
)

// Shared support for the risk modules: the audit module they write under,
// the deployment switches that decide how strict they are, and the small
// date and alert helpers they have in common.

// AuditModuleRisk covers both risk assessments — the compliance screening and
// the financial books review — and the risk appetite register.
const AuditModuleRisk = "Risk"

// Portfolio lifecycle. A portfolio is created DRAFT or PENDING_ACTIVATION and
// only becomes ACTIVE when the gates pass; it can later be suspended for a
// screening review or marked KYC_LAPSED when a new client's file falls below
// the threshold.
const (
	PortfolioDraft             = "DRAFT"
	PortfolioPendingActivation = "PENDING_ACTIVATION"
	PortfolioActive            = "ACTIVE"
	PortfolioSuspendedReview   = "SUSPENDED_REVIEW"
	PortfolioKycLapsed         = "KYC_LAPSED"
	PortfolioClosed            = "CLOSED"
)

/* ---- Deployment switches ----------------------------------------------
   Thresholds live in the risk appetite register; these are the few choices
   about how the platform behaves that are not the Board's to set. */

// envFlag reads a boolean setting with a default.
func envFlag(name string, fallback bool) bool {
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		return fallback
	}
	parsed, err := strconv.ParseBool(value)
	if err != nil {
		return fallback
	}
	return parsed
}

// screeningFourEyes: whether the officer who recorded a screening may also
// decide it. Off by default — a single-officer team would deadlock.
func screeningFourEyes() bool { return envFlag("SCREENING_FOUR_EYES", false) }

// screeningEvidenceRequired: whether the portal's PDF report must be attached
// before a screening can be completed.
func screeningEvidenceRequired() bool { return envFlag("SCREENING_EVIDENCE_REQUIRED", true) }

// legacyRedSuspends: whether a sanctions hit on a historical client suspends
// their portfolios. A hard-copy client is outside the KYC gate, but a
// confirmed sanctions match is a sanctions obligation, not a KYC gap.
func legacyRedSuspends() bool { return envFlag("LEGACY_RED_SUSPENDS", true) }

// screeningExpirySuspends: whether an expired screening suspends a new
// client's portfolios, or only alerts. Off until the queue is under control.
func screeningExpirySuspends() bool { return envFlag("SCREENING_EXPIRY_SUSPENDS", false) }

// featureFinancialGate: whether the financial risk assessment blocks
// activation, or is recorded and shown without gating.
func featureFinancialGate() bool { return envFlag("FEATURE_FINANCIAL_GATE", true) }

var riskGatesDisabledWarnOnce sync.Once

// riskGatesDisabled: an operator switch that stands down the KYC
// completeness, compliance screening and financial risk gates on client
// approval and portfolio activation — for a period where the file cannot be
// completed in time and the business has decided to proceed anyway.
// Restoring enforcement is flipping this back off and restarting; nothing
// in the codebase needs to change back.
//
// It never reaches the hard block on an adverse finding: a RED or declined
// screening, or a PROHIBITED rating, refuses a client or a portfolio the
// same as it always has. This flag lets an incomplete file through, not one
// the firm has found something on — the same line a KYC override draws.
func riskGatesDisabled() bool {
	disabled := envFlag("RISK_GATES_DISABLED", false)
	if disabled {
		riskGatesDisabledWarnOnce.Do(func() {
			slog.Warn("RISK_GATES_DISABLED is set: KYC completeness, compliance screening and " +
				"financial risk assessment are not being enforced for client approval or portfolio activation")
		})
	}
	return disabled
}

// screeningPortalURL is where the officer runs the case.
func screeningPortalURL() string {
	if url := strings.TrimSpace(os.Getenv("SCREENING_PORTAL_URL")); url != "" {
		return url
	}
	return "https://qaapp.prescreening.io/"
}

/* ---- Dates ---- */

// addDays returns the plain date n days after a YYYY-MM-DD date.
func addDays(date string, days int) (string, error) {
	parsed, err := time.Parse(dateLayout, normaliseDate(date))
	if err != nil {
		return "", BadRequest("Dates must be formatted YYYY-MM-DD")
	}
	return parsed.AddDate(0, 0, days).Format(dateLayout), nil
}

// withinDays reports whether target falls within n days of today.
func withinDays(target, today string, days int) bool {
	targetDate, err := time.Parse(dateLayout, normaliseDate(target))
	if err != nil {
		return false
	}
	todayDate, err := time.Parse(dateLayout, normaliseDate(today))
	if err != nil {
		return false
	}
	return !targetDate.After(todayDate.AddDate(0, 0, days))
}

// daysBetween is target − today in whole days; negative once target has passed.
func daysBetween(target, today string) int {
	targetDate, err := time.Parse(dateLayout, normaliseDate(target))
	if err != nil {
		return 0
	}
	todayDate, err := time.Parse(dateLayout, normaliseDate(today))
	if err != nil {
		return 0
	}
	return int(targetDate.Sub(todayDate).Hours() / 24)
}

/* ---- Readers ---- */

// ioReadCloser keeps the document service's reader type at hand for the
// handlers that stream a file.
type ioReadCloser = io.ReadCloser

/* ---- Alerts ---- */

// raiseKycAlert opens one alert against a client and tells the account
// officer, unless the same finding is already open. The KYC monitor's alert
// table carries these too, so one screen shows everything outstanding.
func raiseKycAlert(profile *models.ClientProfile, kind, requirement, message string) {
	key := "risk:" + strings.ToLower(kind)

	var existing models.KycAlert
	err := DB.Where("client_id = ? AND requirement_key = ? AND kind = ? AND resolved_at IS NULL",
		profile.ClientID, key, kind).First(&existing).Error
	if err == nil {
		return // already open; nothing new to say
	}

	alert := models.KycAlert{
		ID:               uuid.NewString(),
		ClientID:         profile.ClientID,
		RequirementKey:   key,
		RequirementLabel: requirement,
		Kind:             kind,
		Message:          message,
		AccountOfficerID: profile.AccountOfficerID,
	}
	if err := DB.Create(&alert).Error; err != nil {
		slog.Error("Could not raise risk alert", "client", profile.ClientID, "kind", kind, "error", err)
		return
	}

	officer := profile.AccountOfficer
	if officer.Email == "" {
		if err := DB.Where("id = ?", profile.AccountOfficerID).First(&officer).Error; err != nil {
			return
		}
	}
	subject := "Risk alert: " + clientDisplayName(*profile)
	body := "Hello " + officer.Name + ",\n\n" + message + "\n\n— Salaam Fund Management\n"
	if err := mail.Send(officer.Email, subject, body); err != nil {
		slog.Error("Risk alert email failed", "to", officer.Email, "error", err)
		return
	}
	now := time.Now()
	DB.Model(&models.KycAlert{}).Where("id = ?", alert.ID).Update("notified_at", now)
}

// resolveRiskAlerts closes alerts of a kind once the finding is answered.
func resolveRiskAlerts(clientID, kind string) {
	DB.Model(&models.KycAlert{}).
		Where("client_id = ? AND kind = ? AND resolved_at IS NULL", clientID, kind).
		Update("resolved_at", time.Now())
}
