package services

// The client onboarding process — "1.1 Client Onboarding Process" — as a
// pipeline a file is handed along rather than a single decision one person
// makes.
//
// Four desks own the file in turn, and none of them can do another's work:
//
//	Onboarding officer  captures the file and submits it once the documents
//	                    are complete
//	Compliance / risk   screens for adverse findings, then runs the AML,
//	                    sanctions/PEP, source-of-funds and risk assessment
//	Legal               approves the onboarding, sends it back for
//	                    remediation, or rejects it
//	Finance             executes and records the client agreement and
//	                    customer mandate, then activates the client
//
// OnboardingStatus is left exactly as it was — the outcome, PENDING until the
// process finishes and ACTIVE once it does — because the portfolio gate, the
// KYC sweep and the risk appetite measurements all read it. What is new here
// is the stage: where an unfinished file is sitting and whose move it is.
//
// Every gate the process relies on already existed and is reused rather than
// restated: AssessKyc scores the documents, enforceScreeningGate reads the
// compliance screening, and the financial risk assessment carries its own
// reviewed state. This only decides when each is asked.

import (
	"fmt"
	"log/slog"
	"os"
	"slices"
	"strings"
	"time"

	"fundmanagementbackend/internal/mail"
	"fundmanagementbackend/internal/models"

	"gorm.io/gorm"
)

// frontendURL is where a notice points the officer who reads it. The auth
// package has the same helper, but it imports this one, so the two cannot be
// shared without a cycle.
func frontendURL() string {
	if value := strings.TrimSpace(os.Getenv("FRONTEND_URL")); value != "" {
		return strings.TrimSuffix(value, "/")
	}
	return "http://localhost:3000"
}

// The stages of the process, in the order a file moves through them.
const (
	// With the onboarding officer: the file is being built.
	OnboardingCapture = "CAPTURE"
	// With compliance: screen for adverse findings.
	OnboardingScreening = "SCREENING"
	// With compliance: AML, sanctions/PEP, source-of-funds and risk assessment.
	OnboardingRiskAssessment = "RISK_ASSESSMENT"
	// With legal: approve, send back, or reject.
	OnboardingLegalApproval = "LEGAL_APPROVAL"
	// With finance: record the agreement and mandate, then activate.
	OnboardingActivation = "ACTIVATION"
	// Finished — the client is on the books.
	OnboardingActive = "ACTIVE"
	// A screening came back against the client and compliance is reviewing it.
	OnboardingOnHold = "ON_HOLD"
	// The file was declined and the process ended.
	OnboardingRejected = "REJECTED"
)

// OnboardingStages is the catalogue, in process order.
var OnboardingStages = []string{
	OnboardingCapture, OnboardingScreening, OnboardingRiskAssessment,
	OnboardingLegalApproval, OnboardingActivation, OnboardingActive,
	OnboardingOnHold, OnboardingRejected,
}

// stageOwners names the desk a file at each stage is waiting on, so a screen
// can say whose move it is without hard-coding the process twice.
var stageOwners = map[string]string{
	OnboardingCapture:        RoleOnboardingClerk,
	OnboardingScreening:      RoleRisk,
	OnboardingRiskAssessment: RoleRisk,
	OnboardingLegalApproval:  RoleLegal,
	OnboardingActivation:     RoleFinanceManager,
	OnboardingOnHold:         RoleRisk,
}

// StageOwner is the role a file at this stage is waiting on, or "" where it
// is waiting on nobody.
func StageOwner(stage string) string { return stageOwners[stage] }

// The decisions legal may record against a file in front of it.
const (
	OnboardingDecisionApprove   = "APPROVE"
	OnboardingDecisionRemediate = "REMEDIATE"
	OnboardingDecisionReject    = "REJECT"
)

var onboardingDecisions = []string{OnboardingDecisionApprove, OnboardingDecisionRemediate, OnboardingDecisionReject}

/* ---- Moving a file along ---- */

// setStage writes the stage and the note that goes with it, and records the
// move in the audit trail. The caller has already decided the move is allowed.
func setStage(tx *gorm.DB, actor *models.User, profile *models.ClientProfile, stage, note, action string) error {
	updates := map[string]any{
		"onboarding_stage":      stage,
		"onboarding_stage_note": note,
	}
	if err := tx.Model(&models.ClientProfile{}).
		Where("client_id = ?", profile.ClientID).Updates(updates).Error; err != nil {
		return err
	}
	from := profile.OnboardingStage
	profile.OnboardingStage, profile.OnboardingStageNote = stage, note

	detail := fmt.Sprintf("%s: %s → %s", clientDisplayName(*profile), from, stage)
	if note != "" {
		detail += " — " + note
	}
	RecordAudit(actor, AuditModuleClients, action, profile.ClientID, detail)
	return nil
}

// requireStage refuses a move made out of turn, naming where the file
// actually is so the caller knows who to chase rather than guessing.
func requireStage(profile *models.ClientProfile, want ...string) error {
	if slices.Contains(want, profile.OnboardingStage) {
		return nil
	}
	owner := StageOwner(profile.OnboardingStage)
	message := fmt.Sprintf("This client is at the %s stage of onboarding, not %s",
		humanStage(profile.OnboardingStage), humanStage(want[0]))
	if owner != "" {
		message += ", and is waiting on " + owner
	}
	return Conflict(message + ".")
}

func humanStage(stage string) string {
	return strings.ToLower(strings.ReplaceAll(stage, "_", " "))
}

// legacyOnboarding reports a file the process does not apply to: a client
// approved on paper long before the system existed is captured as a record,
// not onboarded through the desks.
func legacyOnboarding(profile *models.ClientProfile) bool {
	return profile.OnboardingSource == OnboardingSourceHardCopy
}

/* ---- 1. Onboarding officer: submit once the documents are complete ---- */

// SubmitClientForScreening hands a captured file to compliance. This is the
// "documents complete?" decision of the process: a file that does not meet
// the KYC threshold is refused and stays with the officer to finish, which is
// the loop the chart draws back to capture.
func SubmitClientForScreening(actor *models.User, clientID string) (*models.ClientProfile, error) {
	profile, err := loadClient(DB, clientID)
	if err != nil {
		return nil, err
	}
	if legacyOnboarding(profile) {
		return nil, BadRequest("This is a pre-existing hard-copy client, which is recorded rather than onboarded; the onboarding process does not apply to it")
	}
	if err := requireStage(profile, OnboardingCapture, OnboardingOnHold); err != nil {
		return nil, err
	}

	// The documents gate, scored by the same assessment the client's file and
	// the KYC sweep show, so a file that reads complete on screen is one that
	// can be submitted.
	assessment := AssessKyc(profile, time.Now())
	if !assessment.MeetsThreshold {
		return nil, kycGateError(assessment)
	}

	// The AML/CFT/CPF assessment is computed from the same file on every
	// save, so by the time the documents are complete it is too — but it
	// still needs a second pair of eyes before the file can move on. A
	// draft is sent for review right here rather than making the clerk find
	// a separate button for it; a rejected one is sent again the same way,
	// since by then the clerk has corrected whatever the reviewer flagged.
	if err := ensureAmlAssessmentSubmitted(actor, clientID); err != nil {
		return nil, err
	}
	reviewed, err := LatestReviewedAmlAssessment(clientID)
	if err != nil {
		return nil, err
	}
	if reviewed == nil && !riskGatesDisabled() {
		return nil, BadRequest("This client's AML/CFT/CPF assessment has been sent for review. " +
			"The file moves to screening automatically once the risk desk approves it.")
	}

	if err := setStage(DB, actor, profile, OnboardingScreening, "",
		"Submitted client for compliance screening"); err != nil {
		return nil, err
	}
	return profile, nil
}

// ensureAmlAssessmentSubmitted sends the client's current computed
// assessment for review if it is sitting as a draft or was previously
// rejected and has since been recomputed. Already submitted or reviewed, it
// is left alone.
func ensureAmlAssessmentSubmitted(actor *models.User, clientID string) error {
	if riskGatesDisabled() {
		return nil
	}
	latest, err := LatestAmlAssessment(clientID)
	if err != nil {
		return err
	}
	if latest == nil || latest.Status != models.AmlAssessmentDraft {
		return nil
	}
	_, err = SubmitAmlAssessment(actor, latest.ID)
	return err
}

/* ---- 2. Compliance: screening, and the adverse-finding branch ---- */

// advanceOnScreeningDecision moves a file on the compliance officer's
// decision, and is called from DecideScreening so the officer records the
// decision once rather than deciding and then advancing.
//
// A screening that came back against the client holds the file and tells
// compliance to review it; anything else sends it on to the assessment.
// Failures to move are logged rather than returned: the decision itself is
// recorded either way, and a file stuck at a stage is recoverable where a
// lost screening decision is not.
func advanceOnScreeningDecision(actor *models.User, clientID, decision string) {
	profile, err := loadClient(DB, clientID)
	if err != nil {
		slog.Error("Screening decided but the client could not be read to move it on",
			"client", clientID, "error", err)
		return
	}
	if legacyOnboarding(profile) || profile.OnboardingStage != OnboardingScreening {
		return
	}

	if decision == models.DecisionCleared {
		if err := setStage(DB, actor, profile, OnboardingRiskAssessment, "",
			"Screening cleared — sent for risk assessment"); err != nil {
			slog.Error("Could not move the client on after a cleared screening",
				"client", clientID, "error", err)
		}
		return
	}

	// Escalated or declined: the file is held and compliance reviews it.
	note := "Screening " + strings.ToLower(decision) + " — held for compliance review"
	if err := setStage(DB, actor, profile, OnboardingOnHold, note, "Held client onboarding on an adverse screening"); err != nil {
		slog.Error("Could not hold the client after an adverse screening",
			"client", clientID, "error", err)
		return
	}
	go notifyComplianceOfAdverseFinding(*profile, decision)
}

// advanceOnFinancialRiskReviewed moves a file off the assessment stage once
// the financial risk assessment has been reviewed, and is called from
// ReviewFinancialRisk. The AML/CFT/CPF assessment is never outstanding here:
// it gates the earlier move from CAPTURE to SCREENING, so a file cannot
// reach this stage without it already reviewed.
//
// Failures to move are logged rather than returned: the review itself is
// recorded either way, and a file stuck at a stage is recoverable where a
// lost review is not.
func advanceOnFinancialRiskReviewed(actor *models.User, clientID string) {
	profile, err := loadClient(DB, clientID)
	if err != nil {
		slog.Error("Assessment reviewed but the client could not be read to move it on",
			"client", clientID, "error", err)
		return
	}
	if legacyOnboarding(profile) || profile.OnboardingStage != OnboardingRiskAssessment {
		return
	}
	if err := setStage(DB, actor, profile, OnboardingLegalApproval, "",
		"Financial risk assessment reviewed — sent to legal for approval"); err != nil {
		slog.Error("Could not move the client on after the assessment was reviewed",
			"client", clientID, "error", err)
	}
}

// advanceOnAmlRiskReviewed moves a file off CAPTURE once its AML/CFT/CPF
// assessment is approved, provided its KYC documents are also complete —
// the other half of what SubmitClientForScreening checks. Called from
// ReviewAmlAssessment. Where the documents are not yet complete the file
// stays at CAPTURE; the clerk's own submit, once they finish the file, picks
// up from there.
func advanceOnAmlRiskReviewed(actor *models.User, clientID string) {
	profile, err := loadClient(DB, clientID)
	if err != nil {
		slog.Error("AML assessment reviewed but the client could not be read to move it on",
			"client", clientID, "error", err)
		return
	}
	if legacyOnboarding(profile) {
		return
	}
	if profile.OnboardingStage != OnboardingCapture && profile.OnboardingStage != OnboardingOnHold {
		return
	}
	if kyc := AssessKyc(profile, time.Now()); !kyc.MeetsThreshold {
		return
	}
	if err := setStage(DB, actor, profile, OnboardingScreening, "",
		"AML/CFT/CPF assessment reviewed — sent for compliance screening"); err != nil {
		slog.Error("Could not move the client on after the AML assessment was reviewed",
			"client", clientID, "error", err)
	}
}

/* ---- 3. Legal: approve, send back, or reject ---- */

// OnboardingDecisionInput is what legal records against a file.
type OnboardingDecisionInput struct {
	Decision string `json:"decision"` // APPROVE, REMEDIATE or REJECT
	Note     string `json:"note"`
}

// DecideClientOnboarding is the approval decision. Approving sends the file to
// finance to be activated; it does not activate the client, which is a
// separate desk's move.
//
// Remediation and rejection both tell the onboarding officer, which is what
// the process asks for on the no branch: a file is either sent back to be put
// right or declined outright, and either way the officer who built it hears.
func DecideClientOnboarding(actor *models.User, clientID string, input OnboardingDecisionInput) (*models.ClientProfile, error) {
	decision, ok := matchChoice(input.Decision, onboardingDecisions)
	if !ok {
		return nil, BadRequest("Decision must be APPROVE, REMEDIATE or REJECT")
	}
	note := strings.TrimSpace(input.Note)
	if decision != OnboardingDecisionApprove && note == "" {
		return nil, BadRequest("Say what has to be put right, or why the client is being declined")
	}

	profile, err := loadClient(DB, clientID)
	if err != nil {
		return nil, err
	}
	if err := requireStage(profile, OnboardingLegalApproval); err != nil {
		return nil, err
	}

	switch decision {
	case OnboardingDecisionApprove:
		// Everything the firm said it would check before taking a client on,
		// checked once more at the moment of the decision rather than trusted
		// from when the file passed through the earlier desks.
		if err := enforceOnboardingGate(DB, clientID); err != nil {
			return nil, err
		}
		if err := enforceAssessmentGate(profile); err != nil {
			return nil, err
		}
		if err := setStage(DB, actor, profile, OnboardingActivation, note,
			"Approved client onboarding"); err != nil {
			return nil, err
		}

	case OnboardingDecisionRemediate:
		if err := setStage(DB, actor, profile, OnboardingCapture, note,
			"Sent client onboarding back for remediation"); err != nil {
			return nil, err
		}
		go notifyOnboardingOfficer(*profile, "sent back for remediation", note)

	case OnboardingDecisionReject:
		err := DB.Transaction(func(tx *gorm.DB) error {
			if err := setStage(tx, actor, profile, OnboardingRejected, note, "Rejected client onboarding"); err != nil {
				return err
			}
			return tx.Model(&models.ClientProfile{}).Where("client_id = ?", clientID).
				Update("onboarding_status", StatusRejected).Error
		})
		if err != nil {
			return nil, err
		}
		profile.OnboardingStatus = StatusRejected
		go notifyOnboardingOfficer(*profile, "declined", note)
	}

	return profile, nil
}

// enforceAssessmentGate refuses an approval where the financial risk
// assessment has not been reviewed. The screening says whether the client is
// who they say they are; the AML/CFT/CPF assessment says what
// financial-crime risk they carry, and is already guaranteed reviewed by
// this point — it gates the earlier move from CAPTURE to SCREENING; the
// financial assessment says whether the firm can carry them, which is the
// one thing left to check here.
func enforceAssessmentGate(profile *models.ClientProfile) error {
	if riskGatesDisabled() {
		return nil
	}
	var reviewed int64
	if err := DB.Model(&models.FinancialRiskAssessment{}).
		Where("client_id = ? AND status = ?", profile.ClientID, models.FinancialReviewed).
		Count(&reviewed).Error; err != nil {
		return err
	}
	if reviewed == 0 {
		return BadRequest("This client has no reviewed financial risk assessment. " +
			"It is prepared and reviewed before onboarding is approved.")
	}
	return nil
}

/* ---- 4. Finance: the agreement and mandate, then activation ---- */

// ClientAgreementInput is the client agreement and customer mandate as finance
// records them.
type ClientAgreementInput struct {
	AgreementReference  string `json:"agreement_reference"`
	AgreementSignatory  string `json:"agreement_signatory"`
	AgreementExecutedOn string `json:"agreement_executed_on"`
	MandateReference    string `json:"mandate_reference"`
	MandateRecordedOn   string `json:"mandate_recorded_on"`
}

// RecordClientAgreement records the executed client agreement and the customer
// mandate against an approved file. It is deliberately a separate move from
// activation: the agreement is executed with the client, and only then is the
// client put on the books.
func RecordClientAgreement(actor *models.User, clientID string, input ClientAgreementInput) (*models.ClientProfile, error) {
	profile, err := loadClient(DB, clientID)
	if err != nil {
		return nil, err
	}
	if err := requireStage(profile, OnboardingActivation); err != nil {
		return nil, err
	}

	agreement := strings.TrimSpace(input.AgreementReference)
	mandate := strings.TrimSpace(input.MandateReference)
	signatory := strings.TrimSpace(input.AgreementSignatory)
	if agreement == "" {
		return nil, BadRequest("The client agreement reference is required")
	}
	if mandate == "" {
		return nil, BadRequest("The customer mandate reference is required")
	}
	if signatory == "" {
		return nil, BadRequest("Name the person who signed the client agreement")
	}

	var executedOn, recordedOn *string
	if err := setDate(&executedOn, input.AgreementExecutedOn, "Agreement execution date"); err != nil {
		return nil, err
	}
	if err := setDate(&recordedOn, input.MandateRecordedOn, "Mandate date"); err != nil {
		return nil, err
	}
	if executedOn == nil {
		return nil, BadRequest("The date the client agreement was executed is required")
	}

	now := time.Now()
	updates := map[string]any{
		"agreement_reference":   agreement,
		"agreement_signatory":   signatory,
		"agreement_executed_on": executedOn,
		"mandate_reference":     mandate,
		"mandate_recorded_on":   recordedOn,
		"agreement_recorded_by": actor.ID,
		"agreement_recorded_at": now,
	}
	if err := DB.Model(&models.ClientProfile{}).
		Where("client_id = ?", clientID).Updates(updates).Error; err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleClients, "Recorded client agreement and mandate", clientID,
		fmt.Sprintf("%s — agreement %s, mandate %s", clientDisplayName(*profile), agreement, mandate))

	return loadClient(DB, clientID)
}

// ActivateClientOnboarding puts an approved client with an executed agreement
// on the books. This is the one move that writes ACTIVE, and the gates are
// run once more against what is about to be committed.
func ActivateClientOnboarding(actor *models.User, clientID string) (*models.ClientProfile, error) {
	profile, err := loadClient(DB, clientID)
	if err != nil {
		return nil, err
	}
	if err := requireStage(profile, OnboardingActivation); err != nil {
		return nil, err
	}
	if profile.AgreementRecordedAt == nil {
		return nil, BadRequest("Record the executed client agreement and customer mandate before activating the client")
	}

	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := enforceOnboardingGate(tx, clientID); err != nil {
			return err
		}
		if err := enforceAssessmentGate(profile); err != nil {
			return err
		}
		if err := setStage(tx, actor, profile, OnboardingActive, "", "Activated client"); err != nil {
			return err
		}
		return tx.Model(&models.ClientProfile{}).Where("client_id = ?", clientID).
			Update("onboarding_status", StatusActive).Error
	})
	if err != nil {
		return nil, err
	}
	profile.OnboardingStatus = StatusActive

	return profile, nil
}

/* ---- The two notifications the process calls for ---- */

// notifyComplianceOfAdverseFinding tells the compliance desk a file is waiting
// on their review. Sent in the background and never returned as an error: the
// finding is recorded whether or not the mailbox is reachable, and a
// notification that failed must not undo a screening decision.
func notifyComplianceOfAdverseFinding(profile models.ClientProfile, decision string) {
	var officers []models.User
	if err := DB.Joins("JOIN roles ON roles.id = users.role_id").
		Where("roles.name = ? AND users.suspended_at IS NULL", RoleRisk).
		Find(&officers).Error; err != nil {
		slog.Error("Could not find a compliance officer to notify", "client", profile.ClientID, "error", err)
		return
	}
	if len(officers) == 0 {
		slog.Warn("No compliance officer to notify of an adverse screening", "client", profile.ClientID)
		return
	}

	subject := "Onboarding held: " + clientDisplayName(profile)
	body := fmt.Sprintf(`The compliance screening for %s (%s) came back %s, and their onboarding is on hold.

Review the screening and either clear the file or decline the client.

%s/clients/%s
`, clientDisplayName(profile), profile.ClientNumber, strings.ToLower(decision),
		strings.TrimRight(frontendURL(), "/"), profile.ClientID)

	for _, officer := range officers {
		if officer.Email == "" {
			continue
		}
		if err := mail.Send(officer.Email, subject, body); err != nil {
			slog.Error("Adverse screening notice failed", "to", officer.Email,
				"client", profile.ClientID, "error", err)
		}
	}
}

// notifyOnboardingOfficer tells the officer who built the file that legal has
// sent it back or declined it, with the reason they gave.
func notifyOnboardingOfficer(profile models.ClientProfile, outcome, note string) {
	officer := profile.AccountOfficer
	if officer.Email == "" {
		if err := DB.Where("id = ?", profile.AccountOfficerID).First(&officer).Error; err != nil || officer.Email == "" {
			slog.Warn("Onboarding decision has no officer to notify", "client", profile.ClientID)
			return
		}
	}

	subject := fmt.Sprintf("Onboarding %s: %s", outcome, clientDisplayName(profile))
	body := fmt.Sprintf(`Hello %s,

The onboarding file for %s (%s) was %s by legal.

Reason given: %s

%s/clients/%s
`, officer.Name, clientDisplayName(profile), profile.ClientNumber, outcome, note,
		strings.TrimRight(frontendURL(), "/"), profile.ClientID)

	if err := mail.Send(officer.Email, subject, body); err != nil {
		slog.Error("Onboarding decision notice failed", "to", officer.Email,
			"client", profile.ClientID, "error", err)
	}
}
