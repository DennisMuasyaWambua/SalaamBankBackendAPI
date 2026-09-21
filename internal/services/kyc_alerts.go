package services

import (
	"fmt"
	"log/slog"
	"strings"
	"time"

	"fundmanagementbackend/internal/mail"
	"fundmanagementbackend/internal/models"

	"github.com/google/uuid"
)

// KYC monitoring. The sweep scores every client on the books, opens an alert
// for each required document that is missing, about to expire or expired,
// resolves alerts whose requirement has since been met, and tells the
// account officer about anything new. It runs on a schedule and on demand.

// KycMonitorRow is one client on the monitoring screen.
type KycMonitorRow struct {
	ClientID            string     `json:"client_id"`
	ClientName          string     `json:"client_name"`
	ClientType          string     `json:"client_type"`
	OnboardingSource    string     `json:"onboarding_source"`
	OnboardingStatus    string     `json:"onboarding_status"`
	LegacyFileReference string     `json:"legacy_file_reference"`
	AccountOfficerName  string     `json:"account_officer_name"`
	Score               float64    `json:"score"`
	Status              string     `json:"status"`
	Met                 int        `json:"met"`
	Total               int        `json:"total"`
	Missing             int        `json:"missing"`
	Expiring            int        `json:"expiring"`
	Expired             int        `json:"expired"`
	Outstanding         []string   `json:"outstanding"`
	OpenAlerts          int        `json:"open_alerts"`
	LastAlertAt         *time.Time `json:"last_alert_at"`
}

// KycMonitorFilters narrows the monitoring screen.
type KycMonitorFilters struct {
	Source string // NEW or HARD_COPY
	Status string // COMPLETE, INCOMPLETE or EXPIRED
}

// KycSweepSummary is what one run of the sweep did.
type KycSweepSummary struct {
	RanAt          time.Time `json:"ran_at"`
	ClientsChecked int       `json:"clients_checked"`
	AlertsRaised   int       `json:"alerts_raised"`
	AlertsResolved int       `json:"alerts_resolved"`
	EmailsSent     int       `json:"emails_sent"`
}

// ClientKyc is a client's assessment with its open alerts.
type ClientKyc struct {
	KycAssessment
	Alerts []models.KycAlert `json:"alerts"`
}

type alertRollup struct {
	ClientID string     `gorm:"column:client_id"`
	Open     int        `gorm:"column:open"`
	Latest   *time.Time `gorm:"column:latest"`
}

// GetClientKyc scores one client and lists their open alerts.
func GetClientKyc(clientID string) (*ClientKyc, error) {
	profile, err := GetClient(clientID)
	if err != nil {
		return nil, err
	}
	alerts, err := ListKycAlerts(clientID, false)
	if err != nil {
		return nil, err
	}
	return &ClientKyc{KycAssessment: AssessKyc(profile, time.Now()), Alerts: alerts}, nil
}

// ListKycAlerts returns a client's alerts, or everyone's with a blank
// clientID; open ones only unless includeResolved.
func ListKycAlerts(clientID string, includeResolved bool) ([]models.KycAlert, error) {
	query := DB.Order("created_at DESC")
	if clientID != "" {
		query = query.Where("client_id = ?", clientID)
	}
	if !includeResolved {
		query = query.Where("resolved_at IS NULL")
	}
	alerts := []models.KycAlert{}
	if err := query.Find(&alerts).Error; err != nil {
		return nil, err
	}
	return alerts, nil
}

// KycMonitor scores every client not declined and pairs each with their
// open alerts.
func KycMonitor(filters KycMonitorFilters) ([]KycMonitorRow, error) {
	query := clientQuery(DB).Where("onboarding_status <> ?", StatusRejected)
	if filters.Source != "" {
		query = query.Where("onboarding_source = ?", strings.ToUpper(filters.Source))
	}
	var profiles []models.ClientProfile
	if err := query.Order("created_at DESC").Find(&profiles).Error; err != nil {
		return nil, err
	}

	var rollups []alertRollup
	if err := DB.Model(&models.KycAlert{}).
		Select("client_id, COUNT(*) AS open, MAX(created_at) AS latest").
		Where("resolved_at IS NULL").Group("client_id").Scan(&rollups).Error; err != nil {
		return nil, err
	}
	alertsByClient := make(map[string]alertRollup, len(rollups))
	for _, rollup := range rollups {
		alertsByClient[rollup.ClientID] = rollup
	}

	today := time.Now()
	status := strings.ToUpper(strings.TrimSpace(filters.Status))
	rows := make([]KycMonitorRow, 0, len(profiles))
	for i := range profiles {
		profile := &profiles[i]
		normaliseClientDates(profile)
		assessment := AssessKyc(profile, today)
		if status != "" && assessment.Status != status {
			continue
		}
		alerts := alertsByClient[profile.ClientID]
		rows = append(rows, KycMonitorRow{
			ClientID:            profile.ClientID,
			ClientName:          assessment.ClientName,
			ClientType:          profile.ClientType,
			OnboardingSource:    profile.OnboardingSource,
			OnboardingStatus:    profile.OnboardingStatus,
			LegacyFileReference: profile.LegacyFileReference,
			AccountOfficerName:  profile.AccountOfficer.Name,
			Score:               assessment.Score,
			Status:              assessment.Status,
			Met:                 assessment.Met,
			Total:               assessment.Total,
			Missing:             assessment.Missing,
			Expiring:            assessment.Expiring,
			Expired:             assessment.Expired,
			Outstanding:         assessment.Outstanding,
			OpenAlerts:          alerts.Open,
			LastAlertAt:         alerts.Latest,
		})
	}
	return rows, nil
}

// RunKycAlertSweep checks every client on the books. A new client still
// being captured (PENDING) is left alone — everything is missing until the
// form is done — but an approved client and every hard-copy client is
// watched for documents missing, expiring within KycExpiryWarningDays or
// expired. One open alert stands per requirement; when a document's state
// moves on (expiring, then expired) the old alert is resolved and a new one
// raised, and the account officer is emailed once per sweep per client with
// whatever is new.
func RunKycAlertSweep(now time.Time) (KycSweepSummary, error) {
	summary := KycSweepSummary{RanAt: now}

	var profiles []models.ClientProfile
	if err := clientQuery(DB).Where("onboarding_status <> ?", StatusRejected).Find(&profiles).Error; err != nil {
		return summary, err
	}

	for i := range profiles {
		profile := &profiles[i]
		if profile.OnboardingStatus == StatusPending && profile.OnboardingSource != OnboardingSourceHardCopy {
			continue
		}
		summary.ClientsChecked++

		assessment := AssessKyc(profile, now)
		raised, resolved, err := reconcileKycAlerts(profile, assessment, now)
		if err != nil {
			return summary, err
		}
		summary.AlertsRaised += len(raised)
		summary.AlertsResolved += resolved

		if len(raised) > 0 && notifyAccountOfficer(profile, assessment, raised, now) {
			summary.EmailsSent++
		}
	}
	slog.Info("KYC sweep complete", "clients", summary.ClientsChecked,
		"raised", summary.AlertsRaised, "resolved", summary.AlertsResolved, "emails", summary.EmailsSent)
	return summary, nil
}

// reconcileKycAlerts brings one client's open alerts into line with their
// assessment and returns the alerts it raised and how many it resolved.
func reconcileKycAlerts(profile *models.ClientProfile, assessment KycAssessment, now time.Time) ([]models.KycAlert, int, error) {
	var open []models.KycAlert
	if err := DB.Where("client_id = ? AND resolved_at IS NULL", profile.ClientID).Find(&open).Error; err != nil {
		return nil, 0, err
	}
	openByKey := make(map[string]models.KycAlert, len(open))
	for _, alert := range open {
		openByKey[alert.RequirementKey] = alert
	}

	wanted := map[string]KycRequirement{}
	for _, requirement := range assessment.Requirements {
		if requirement.Kind == KycRequirementDocument && requirement.Status != KycMet {
			wanted[requirement.Key] = requirement
		}
	}

	var raised []models.KycAlert
	resolved := 0
	resolve := func(alert models.KycAlert) error {
		resolved++
		return DB.Model(&models.KycAlert{}).Where("id = ?", alert.ID).Update("resolved_at", now).Error
	}

	for key, requirement := range wanted {
		kind := alertKindFor(requirement.Status)
		if existing, ok := openByKey[key]; ok {
			if existing.Kind == kind {
				continue // already raised, nothing new to say
			}
			if err := resolve(existing); err != nil {
				return nil, resolved, err
			}
		}
		alert := models.KycAlert{
			ID:               uuid.NewString(),
			ClientID:         profile.ClientID,
			RequirementKey:   key,
			RequirementLabel: requirement.Label,
			Kind:             kind,
			Message:          alertMessage(assessment.ClientName, requirement, kind),
			AccountOfficerID: profile.AccountOfficerID,
		}
		if err := DB.Create(&alert).Error; err != nil {
			return nil, resolved, err
		}
		raised = append(raised, alert)
	}
	for key, existing := range openByKey {
		if _, still := wanted[key]; !still {
			if err := resolve(existing); err != nil {
				return nil, resolved, err
			}
		}
	}
	return raised, resolved, nil
}

func alertKindFor(status string) string {
	switch status {
	case KycExpired:
		return models.KycAlertExpired
	case KycExpiring:
		return models.KycAlertExpiring
	default:
		return models.KycAlertMissing
	}
}

func alertMessage(clientName string, requirement KycRequirement, kind string) string {
	switch kind {
	case models.KycAlertExpired:
		return fmt.Sprintf("%s: %s expired on %s", clientName, requirement.Label, expiryText(requirement.ExpiresAt))
	case models.KycAlertExpiring:
		return fmt.Sprintf("%s: %s expires on %s", clientName, requirement.Label, expiryText(requirement.ExpiresAt))
	default:
		return fmt.Sprintf("%s: %s is missing from the file", clientName, requirement.Label)
	}
}

func expiryText(date *string) string {
	if date == nil {
		return "an unrecorded date"
	}
	return normaliseDate(*date)
}

// notifyAccountOfficer emails the client's account officer about the alerts
// just raised and stamps them as notified. Reports whether a message was
// actually delivered rather than logged.
func notifyAccountOfficer(profile *models.ClientProfile, assessment KycAssessment, raised []models.KycAlert, now time.Time) bool {
	officer := profile.AccountOfficer
	if officer.Email == "" {
		var err error
		if err = DB.Where("id = ?", profile.AccountOfficerID).First(&officer).Error; err != nil || officer.Email == "" {
			slog.Warn("KYC alert has no account officer to notify", "client", profile.ClientID)
			return false
		}
	}

	var lines []string
	for _, alert := range raised {
		lines = append(lines, "  - "+alert.Message)
	}
	subject := fmt.Sprintf("KYC alert: %s (%d %s)", assessment.ClientName, len(raised), plural(len(raised), "document", "documents"))
	body := fmt.Sprintf(`Hello %s,

KYC monitoring found the following on the file of %s (%s, %s):

%s

The file scores %.0f%% against the KYC checklist (%s). Please obtain the outstanding document(s) and file them against the client.

— Salaam Fund Management
`, officer.Name, assessment.ClientName, strings.ToLower(profile.ClientType), strings.ToLower(strings.ReplaceAll(profile.OnboardingSource, "_", " ")),
		strings.Join(lines, "\n"), assessment.Score, strings.ToLower(assessment.Status))

	if err := mail.Send(officer.Email, subject, body); err != nil {
		slog.Error("KYC alert email failed", "to", officer.Email, "client", profile.ClientID, "error", err)
		return false
	}
	ids := make([]string, 0, len(raised))
	for _, alert := range raised {
		ids = append(ids, alert.ID)
	}
	if err := DB.Model(&models.KycAlert{}).Where("id IN ?", ids).Update("notified_at", now).Error; err != nil {
		slog.Error("Could not stamp KYC alerts as notified", "error", err)
	}
	return mail.Configured()
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// StartKycMonitor runs the sweep once now and then every interval, for the
// life of the process. A failed run is logged and the next one still fires.
func StartKycMonitor(interval time.Duration) {
	run := func() {
		if _, err := RunKycAlertSweep(time.Now()); err != nil {
			slog.Error("KYC sweep failed", "error", err)
		}
	}
	go func() {
		run()
		ticker := time.NewTicker(interval)
		defer ticker.Stop()
		for range ticker.C {
			run()
		}
	}()
	slog.Info("KYC monitor scheduled", "interval", interval)
}
