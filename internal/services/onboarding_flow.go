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
	"context"
	"errors"
	"fmt"
	"io"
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
//
// Three desks, in a line. The clerk captures; the risk officer decides on
// what the file scores; legal approves, and that approval is what puts the
// client on the books.
//
// Compliance screening and the financial risk assessment are still part of
// the system and still recorded against a client — they are simply not steps
// in this chain, so neither holds the file up.
const (
	// With the onboarding clerk: the file and its KYC documents are being
	// captured. The clerk's whole job.
	OnboardingCapture = "CAPTURE"
	// With the risk officer: the customer's AML/CFT/CPF score is in front of
	// them, and they approve or reject on it.
	OnboardingRiskReview = "RISK_REVIEW"
	// With legal: approve, send back, or decline.
	OnboardingLegalApproval = "LEGAL_APPROVAL"
	// Finished — the client is on the books.
	OnboardingActive = "ACTIVE"
	// Held for the risk desk to look at again.
	OnboardingOnHold = "ON_HOLD"
	// The file was declined and the process ended.
	OnboardingRejected = "REJECTED"

	// Retired stages, kept as constants so a file captured under the older
	// five-stage process still reads rather than showing a blank, and so
	// the migration below can recognise them.
	OnboardingScreening      = "SCREENING"
	OnboardingRiskAssessment = "RISK_ASSESSMENT"
	OnboardingActivation     = "ACTIVATION"
)

// OnboardingStages is the catalogue, in process order.
var OnboardingStages = []string{
	OnboardingCapture, OnboardingRiskReview, OnboardingLegalApproval,
	OnboardingActive, OnboardingOnHold, OnboardingRejected,
}

// stageOwners names the desk a file at each stage is waiting on, so a screen
// can say whose move it is without hard-coding the process twice — and so a
// handoff knows which desk to notify.
var stageOwners = map[string]string{
	OnboardingCapture:       RoleOnboardingClerk,
	OnboardingRiskReview:    RoleRisk,
	OnboardingOnHold:        RoleRisk,
	OnboardingLegalApproval: RoleLegal,

	// The retired stages still name a desk, so a file left sitting on one
	// from before the change says who to chase.
	OnboardingScreening:      RoleRisk,
	OnboardingRiskAssessment: RoleRisk,
	OnboardingActivation:     RoleFinanceManager,
}

// legacyStages are the stages of the older five-stage process. A file left on
// one of them is moved onto the nearest stage of the new chain at boot, so
// nothing is stranded on a stage no desk works any more.
var legacyStages = map[string]string{
	OnboardingScreening:      OnboardingRiskReview,
	OnboardingRiskAssessment: OnboardingRiskReview,
	OnboardingActivation:     OnboardingLegalApproval,
}

// MigrateLegacyOnboardingStages moves files off the stages the process no
// longer has. Safe to run on every boot: it only touches rows actually
// sitting on a retired stage.
func MigrateLegacyOnboardingStages() {
	for from, to := range legacyStages {
		result := DB.Model(&models.ClientProfile{}).
			Where("onboarding_stage = ?", from).
			Updates(map[string]any{
				"onboarding_stage":      to,
				"onboarding_stage_note": "Moved from the retired " + humanStage(from) + " stage",
			})
		if result.Error != nil {
			slog.Error("Could not move clients off a retired onboarding stage",
				"from", from, "error", result.Error)
			continue
		}
		if result.RowsAffected > 0 {
			slog.Info("Moved clients off a retired onboarding stage",
				"from", from, "to", to, "clients", result.RowsAffected)
		}
	}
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

/* ---- 1. The onboarding clerk: capture, then hand to risk ---- */

// SubmitClientForScreening hands a captured file to the risk desk. This is
// the clerk's one move and the end of their part: the documents have to be
// complete, and from here the file belongs to risk.
//
// The name is kept because the route and the frontend call it, and renaming
// it would be churn for no gain.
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

	// The customer's AML/CFT/CPF score is computed from the file on every
	// save, so it is already waiting. Putting it in front of the risk desk
	// is this move's job — the clerk does not review it, the risk officer
	// does, which is the whole point of handing the file over.
	if err := ensureAmlAssessmentSubmitted(actor, clientID); err != nil {
		return nil, err
	}

	if err := setStage(DB, actor, profile, OnboardingRiskReview, "",
		"Captured and sent to the risk desk"); err != nil {
		return nil, err
	}

	notifyRiskOfCapture(actor, profile)
	return profile, nil
}

// notifyRiskOfCapture tells the risk desk a client has been onboarded and is
// waiting on their decision, with the score already on the file.
func notifyRiskOfCapture(actor *models.User, profile *models.ClientProfile) {
	name := clientDisplayName(*profile)
	summary := "Their AML/CFT/CPF score is on the file."
	if latest, err := LatestAmlAssessment(profile.ClientID); err == nil && latest != nil {
		summary = fmt.Sprintf("They score %.2f of 12 — %s (%s).",
			latest.TotalScore, strings.ToLower(latest.RiskLevel), latest.DueDiligence)
	}

	go NotifyRole(NotifyInput{
		Role:  RoleRisk,
		Kind:  models.NotificationClientCaptured,
		Title: "Client onboarded and waiting on risk: " + name,
		Message: fmt.Sprintf(
			"%s has been onboarded by %s and is waiting on the risk desk. %s Review the file and approve or reject the client.",
			name, actor.Name, summary),
		Link:       "/clients/" + profile.ClientID,
		ClientID:   profile.ClientID,
		ClientName: name,
		Actor:      actor,
	})
}

// ensureAmlAssessmentSubmitted sends the client's current computed
// assessment for review if it is sitting as a draft or was previously
// rejected and has since been recomputed. Already submitted or reviewed, it
// is left alone.
//
// A client captured before the assessment existed, or otherwise never
// resaved since, reaches here with none on file at all — nothing to submit,
// which used to read as nothing to do. It is not: the risk desk is about to
// receive a file with no score on it to decide on. So a missing assessment
// is computed here, on the spot, rather than assumed to have already been
// made — the same computation a save would have triggered, just late.
func ensureAmlAssessmentSubmitted(actor *models.User, clientID string) error {
	if riskGatesDisabled() {
		return nil
	}
	latest, err := LatestAmlAssessment(clientID)
	if err != nil {
		return err
	}
	if latest == nil {
		if _, err := RecomputeAmlAssessment(actor, clientID); err != nil {
			return err
		}
		if latest, err = LatestAmlAssessment(clientID); err != nil {
			return err
		}
	}
	if latest == nil || latest.Status != models.AmlAssessmentDraft {
		return nil
	}
	_, err = SubmitAmlAssessment(actor, latest.ID)
	return err
}

/* ---- 2. The risk officer: decide on the customer's risk ---- */

// The decisions the risk desk may record against a file in front of it.
const (
	RiskDecisionApprove = "APPROVE"
	RiskDecisionReject  = "REJECT"
)

var riskDecisions = []string{RiskDecisionApprove, RiskDecisionReject}

// RiskDecisionInput is what the risk officer records.
type RiskDecisionInput struct {
	Decision string `json:"decision"` // APPROVE or REJECT
	Note     string `json:"note"`
	// The officer's designation, as the assessment's approvals block records
	// it — Risk Manager, Compliance Manager, and so on.
	Designation string `json:"designation"`
}

// DecideClientRisk is the risk desk's decision on a customer: they have the
// AML/CFT/CPF score in front of them, worked out against the model the
// senior risk desk calibrated, and they either let the file go on to legal
// or send it back.
//
// Approving also marks the underlying assessment reviewed, so the score the
// decision was made on is frozen as evidence rather than left to be
// recomputed later under a different calibration.
func DecideClientRisk(actor *models.User, clientID string, input RiskDecisionInput) (*models.ClientProfile, error) {
	decision, ok := matchChoice(input.Decision, riskDecisions)
	if !ok {
		return nil, BadRequest("Decision must be APPROVE or REJECT")
	}
	note := strings.TrimSpace(input.Note)
	if decision == RiskDecisionReject && note == "" {
		return nil, BadRequest("Say why the client is being rejected")
	}

	profile, err := loadClient(DB, clientID)
	if err != nil {
		return nil, err
	}
	if legacyOnboarding(profile) {
		return nil, BadRequest("This is a pre-existing hard-copy client, which is recorded rather than onboarded; the onboarding process does not apply to it")
	}
	if err := requireStage(profile, OnboardingRiskReview, OnboardingOnHold); err != nil {
		return nil, err
	}

	name := clientDisplayName(*profile)

	if decision == RiskDecisionReject {
		err := DB.Transaction(func(tx *gorm.DB) error {
			if err := setStage(tx, actor, profile, OnboardingRejected, note,
				"Rejected client on risk"); err != nil {
				return err
			}
			return tx.Model(&models.ClientProfile{}).Where("client_id = ?", clientID).
				Update("onboarding_status", StatusRejected).Error
		})
		if err != nil {
			return nil, err
		}
		profile.OnboardingStatus = StatusRejected

		go NotifyRole(NotifyInput{
			Role:       RoleOnboardingClerk,
			Kind:       models.NotificationReturned,
			Title:      "Client rejected on risk: " + name,
			Message:    fmt.Sprintf("%s was rejected by the risk desk. Reason given: %s", name, note),
			Link:       "/clients/" + clientID,
			ClientID:   clientID,
			ClientName: name,
			Actor:      actor,
		})
		return profile, nil
	}

	// Approving freezes the score this decision was made on.
	if err := markAmlAssessmentReviewed(actor, clientID, input.Designation, note); err != nil {
		return nil, err
	}

	if err := setStage(DB, actor, profile, OnboardingLegalApproval, note,
		"Approved client on risk — sent to legal"); err != nil {
		return nil, err
	}

	notifyLegalOfRiskApproval(actor, profile, note)
	return profile, nil
}

// markAmlAssessmentReviewed puts the risk officer's approval onto the
// client's current assessment, so the document carries the decision and the
// score behind it stops being recomputed.
func markAmlAssessmentReviewed(actor *models.User, clientID, designation, note string) error {
	if riskGatesDisabled() {
		return nil
	}
	latest, err := LatestAmlAssessment(clientID)
	if err != nil {
		return err
	}
	if latest == nil {
		return BadRequest("This client has no AML/CFT/CPF assessment to decide on. Save their details to compute one.")
	}
	if latest.Status == models.AmlAssessmentReviewed {
		return nil
	}
	if latest.Status == models.AmlAssessmentDraft {
		if err := submitAmlAssessmentTx(DB, actor, latest); err != nil {
			return err
		}
	}
	_, err = ReviewAmlAssessment(actor, latest.ID, AmlReviewInput{
		Decision:    AmlReviewApprove,
		Designation: designation,
		Note:        note,
	})
	return err
}

// notifyLegalOfRiskApproval tells legal a file has cleared risk and is
// waiting on them, with what it scored.
func notifyLegalOfRiskApproval(actor *models.User, profile *models.ClientProfile, note string) {
	name := clientDisplayName(*profile)
	summary := ""
	if latest, err := LatestAmlAssessment(profile.ClientID); err == nil && latest != nil {
		summary = fmt.Sprintf(" They score %.2f of 12 — %s (%s).",
			latest.TotalScore, strings.ToLower(latest.RiskLevel), latest.DueDiligence)
	}
	if note != "" {
		summary += " Risk noted: " + note
	}

	go NotifyRole(NotifyInput{
		Role:  RoleLegal,
		Kind:  models.NotificationRiskDecided,
		Title: "Cleared risk and waiting on legal: " + name,
		Message: fmt.Sprintf(
			"%s was approved by %s on the risk desk and is waiting on legal.%s Review the file and approve or decline the client.",
			name, actor.Name, summary),
		Link:       "/clients/" + profile.ClientID,
		ClientID:   profile.ClientID,
		ClientName: name,
		Actor:      actor,
	})
}

// advanceOnScreeningDecision is kept because DecideScreening calls it, but
// the screening no longer moves a file along: it is recorded against the
// client and read wherever compliance risk is shown, while the onboarding
// chain runs clerk → risk → legal. An adverse finding still tells compliance.
func advanceOnScreeningDecision(actor *models.User, clientID, decision string) {
	if decision == models.DecisionCleared {
		return
	}
	profile, err := loadClient(DB, clientID)
	if err != nil {
		slog.Error("Screening decided but the client could not be read",
			"client", clientID, "error", err)
		return
	}
	go notifyComplianceOfAdverseFinding(*profile, decision)
}

// advanceOnFinancialRiskReviewed is likewise kept for ReviewFinancialRisk to
// call. The financial assessment is recorded against the client and read on
// their file; it is not a step of the onboarding chain, so it moves nothing.
func advanceOnFinancialRiskReviewed(actor *models.User, clientID string) {}

/* ---- 3. Legal: approve, send back, or reject ---- */

// OnboardingDecisionInput is what legal records against a file.
type OnboardingDecisionInput struct {
	Decision string `json:"decision"` // APPROVE, REMEDIATE or REJECT
	Note     string `json:"note"`
}

// DecideClientOnboarding is legal's decision, and the end of the chain.
// Legal sees the whole file — what was captured, what it scored, and what
// the risk desk decided — and approving is what puts the client on the
// books: there is no further desk after this one.
//
// Remediation and rejection both tell the onboarding clerk, which is what
// the process asks for on the no branch: a file is either sent back to be put
// right or declined outright, and either way the clerk who built it hears.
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
	name := clientDisplayName(*profile)

	switch decision {
	case OnboardingDecisionApprove:
		// Everything the firm said it would check before taking a client on,
		// checked once more at the moment of the decision rather than trusted
		// from when the file passed through the earlier desks. This approval
		// is what makes the client live, so it is the last chance to look.
		if err := enforceOnboardingGate(DB, clientID); err != nil {
			return nil, err
		}
		if err := enforceAssessmentGate(profile); err != nil {
			return nil, err
		}
		err := DB.Transaction(func(tx *gorm.DB) error {
			if err := setStage(tx, actor, profile, OnboardingActive, note,
				"Approved client onboarding — client is on the books"); err != nil {
				return err
			}
			return tx.Model(&models.ClientProfile{}).Where("client_id = ?", clientID).
				Update("onboarding_status", StatusActive).Error
		})
		if err != nil {
			return nil, err
		}
		profile.OnboardingStatus = StatusActive

		go NotifyRole(NotifyInput{
			Role:       RoleOnboardingClerk,
			Kind:       models.NotificationLegalDecided,
			Title:      "Client approved and active: " + name,
			Message:    fmt.Sprintf("%s was approved by %s in legal and is now on the books.", name, actor.Name),
			Link:       "/clients/" + clientID,
			ClientID:   clientID,
			ClientName: name,
			Actor:      actor,
		})

	case OnboardingDecisionRemediate:
		if err := setStage(DB, actor, profile, OnboardingCapture, note,
			"Sent client onboarding back for remediation"); err != nil {
			return nil, err
		}
		go notifyOnboardingOfficer(*profile, "sent back for remediation", note)
		go NotifyRole(NotifyInput{
			Role:       RoleOnboardingClerk,
			Kind:       models.NotificationReturned,
			Title:      "Sent back for remediation: " + name,
			Message:    fmt.Sprintf("%s was sent back by %s in legal. What to put right: %s", name, actor.Name, note),
			Link:       "/clients/" + clientID,
			ClientID:   clientID,
			ClientName: name,
			Actor:      actor,
		})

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
		go NotifyRole(NotifyInput{
			Role:       RoleOnboardingClerk,
			Kind:       models.NotificationLegalDecided,
			Title:      "Client declined: " + name,
			Message:    fmt.Sprintf("%s was declined by %s in legal. Reason given: %s", name, actor.Name, note),
			Link:       "/clients/" + clientID,
			ClientID:   clientID,
			ClientName: name,
			Actor:      actor,
		})
	}

	return profile, nil
}

// enforceAssessmentGate refuses a legal approval where the risk desk has not
// decided on the customer. The AML/CFT/CPF assessment carries that decision:
// the risk officer approving a client is what marks it reviewed.
//
// Legal approval is now the move that puts a client on the books, so this is
// the last point anything is checked, and it checks the thing directly
// rather than trusting that the file could only have reached this stage by
// passing the risk desk. A staged invariant is not a substitute for looking.
//
// The financial risk assessment no longer appears here: it is recorded
// against a client and read on their file, but it is not a step of the
// onboarding chain and does not hold a client up.
func enforceAssessmentGate(profile *models.ClientProfile) error {
	if riskGatesDisabled() {
		return nil
	}

	aml, err := LatestReviewedAmlAssessment(profile.ClientID)
	if err != nil {
		return err
	}
	if aml == nil {
		return BadRequest("The risk desk has not approved this client. " +
			"Their AML/CFT/CPF assessment is decided on by risk before legal approves the onboarding.")
	}
	return nil
}

/* ---- Finance: the agreement and mandate ----

   No longer a step in the onboarding chain. Legal's approval puts the client
   on the books, so the client agreement and customer mandate are executed
   with a client who is already live rather than being something they wait
   behind. Finance still records both, and the record is still theirs alone —
   what changed is that onboarding no longer stops for it. */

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
// mandate against a client legal has passed.
//
// The gate is "legal has approved", not a stage of its own: a file at
// LEGAL_APPROVAL has not been passed yet, and one that was declined never
// will be. Anything beyond that — on the books, or suspended from it — may
// have its agreement recorded or corrected, which is what finance needs,
// since the paperwork is often executed after the client is already live.
func RecordClientAgreement(actor *models.User, clientID string, input ClientAgreementInput) (*models.ClientProfile, error) {
	profile, err := loadClient(DB, clientID)
	if err != nil {
		return nil, err
	}
	if err := requireStage(profile, OnboardingActive, OnboardingActivation); err != nil {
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

/* ---- The agreement and mandate as filed — the signed paper itself ---- */

// The two kinds of paper finance attaches against the reference numbers
// above — the only two: a signed client agreement, and the customer mandate
// recorded against it. Anything else belongs on the Part D KYC checklist,
// which this is kept apart from on purpose — that checklist is read for
// onboarding completeness, and a signed agreement is neither required nor
// relevant to it, since it is only ever executed once a client is already
// live.
const (
	AgreementDocClientAgreement = "Client Agreement"
	AgreementDocCustomerMandate = "Customer Mandate"
)

var agreementDocumentCategories = []string{AgreementDocClientAgreement, AgreementDocCustomerMandate}

// ListAgreementDocuments returns the signed copies filed against a client's
// agreement and mandate, newest first.
func ListAgreementDocuments(clientID string) ([]models.Document, error) {
	if _, err := getClientProfile(clientID); err != nil {
		return nil, err
	}
	var documents []models.Document
	err := DB.Where("owner_type = ? AND owner_id = ? AND category IN ?",
		models.DocumentOwnerClient, clientID, agreementDocumentCategories).
		Order("created_at DESC").Find(&documents).Error
	if err != nil {
		return nil, err
	}
	if documents == nil {
		documents = []models.Document{}
	}
	for i := range documents {
		normaliseDocumentDates(&documents[i])
	}
	return documents, nil
}

// UploadAgreementDocument files a scanned copy of the signed client
// agreement or the customer mandate against a client. Kept to the client
// document store the same way a KYC copy is — attachDocument is what
// actually writes it — but filed under its own category rather than the
// checklist, and with no stage gate: finance may attach the signed paper
// whenever it is actually signed, which the reference numbers in
// RecordClientAgreement already assume may be before or after the client
// goes live.
func UploadAgreementDocument(ctx context.Context, actor *models.User, clientID, category string, upload DocumentUpload) (*models.Document, error) {
	matched, ok := matchChoice(category, agreementDocumentCategories)
	if !ok {
		return nil, BadRequest("Document must be either the Client Agreement or the Customer Mandate")
	}
	upload.Category = matched
	return attachDocument(ctx, actor, clientDocuments, clientID, upload)
}

// OpenAgreementDocument returns one filed agreement/mandate copy and a
// reader over its bytes. The caller closes the reader. Refuses a document ID
// that exists on this client but under some other category — a KYC copy,
// say — so this route can only ever hand back what it claims to.
func OpenAgreementDocument(ctx context.Context, clientID, documentID string) (*models.Document, io.ReadCloser, error) {
	document, reader, err := openDocument(ctx, clientDocuments, clientID, documentID)
	if err != nil {
		return nil, nil, err
	}
	if !slices.Contains(agreementDocumentCategories, document.Category) {
		reader.Close()
		return nil, nil, NotFound("Document not found on this client's agreement and mandate")
	}
	return document, reader, nil
}

// DeleteAgreementDocument removes one filed agreement/mandate copy. Same
// category check as OpenAgreementDocument, for the same reason.
func DeleteAgreementDocument(ctx context.Context, actor *models.User, clientID, documentID string) error {
	var document models.Document
	err := DB.Where("id = ? AND owner_type = ? AND owner_id = ?",
		documentID, models.DocumentOwnerClient, clientID).First(&document).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return NotFound("Document not found on this client's agreement and mandate")
		}
		return err
	}
	if !slices.Contains(agreementDocumentCategories, document.Category) {
		return NotFound("Document not found on this client's agreement and mandate")
	}
	return deleteDocument(ctx, actor, clientDocuments, clientID, documentID)
}

// ActivateClientOnboarding puts a client sitting at the retired ACTIVATION
// stage on the books.
//
// Vestigial: legal's approval is what activates a client now, so nothing new
// ever reaches ACTIVATION, and the boot migration moves any file left there
// back to LEGAL_APPROVAL for legal to pass. It is kept because the gates it
// runs are the last check before ACTIVE is written, and a deployment part-way
// through the change may still have a file to finish by this route — a
// deployment where it has nothing to do refuses the call, which is correct.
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
