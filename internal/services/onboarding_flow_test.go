package services

import (
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"fundmanagementbackend/internal/models"
)

// The onboarding process is a sequence of hand-offs, and what matters about it
// is who may move a file and when. Those two things are pinned here against
// "1.1 Client Onboarding Process" so a change to the pipeline that quietly
// lets one desk do another's work fails the build.
//
// The moves themselves read and write the database; the rules they turn on do
// not, and it is the rules that encode the process.

// Each stage waits on the desk the chart puts it with. Capture is the
// onboarding officer's, both risk stages are compliance's, approval is
// legal's, and activation is finance's.
func TestStageOwnersFollowTheProcess(t *testing.T) {
	for _, check := range []struct {
		stage, owner string
	}{
		{OnboardingCapture, RoleOnboardingClerk},
		{OnboardingScreening, RoleRisk},
		{OnboardingRiskAssessment, RoleRisk},
		{OnboardingLegalApproval, RoleLegal},
		{OnboardingActivation, RoleFinanceManager},
		{OnboardingOnHold, RoleRisk},
	} {
		if got := StageOwner(check.stage); got != check.owner {
			t.Errorf("%s waits on %q, want %q", check.stage, got, check.owner)
		}
	}
	// A file that has finished, or been declined, waits on nobody.
	for _, stage := range []string{OnboardingActive, OnboardingRejected} {
		if got := StageOwner(stage); got != "" {
			t.Errorf("%s waits on %q, want nobody", stage, got)
		}
	}
}

// Legal approves and finance activates, and neither can do the other's move:
// the whole point of splitting the two is that one person cannot carry a
// client from decision to the books.
func TestApprovalAndActivationAreDifferentDesks(t *testing.T) {
	legal := RolePermissions[RoleLegal]
	finance := RolePermissions[RoleFinanceManager]

	if !slices.Contains(legal, PermOnboardingApprove) {
		t.Error("legal cannot approve an onboarding, which is the decision the process gives it")
	}
	if slices.Contains(legal, PermOnboardingActivate) {
		t.Error("legal can activate a client; activation belongs to finance")
	}
	if !slices.Contains(finance, PermOnboardingActivate) {
		t.Error("finance cannot activate a client, which is the move the process gives it")
	}
	if slices.Contains(finance, PermOnboardingApprove) {
		t.Error("finance can approve an onboarding; approval belongs to legal")
	}
	// The desk that builds the file decides nothing.
	clerk := RolePermissions[RoleOnboardingClerk]
	if slices.Contains(clerk, PermOnboardingApprove) || slices.Contains(clerk, PermOnboardingActivate) {
		t.Error("the onboarding clerk can decide its own file")
	}
}

// A move made out of turn is refused, and the refusal says where the file
// actually is and who is holding it — otherwise the caller is left guessing
// which desk to chase.
func TestRequireStageRefusesAMoveOutOfTurn(t *testing.T) {
	profile := &models.ClientProfile{OnboardingStage: OnboardingScreening}

	if err := requireStage(profile, OnboardingScreening); err != nil {
		t.Fatalf("a file at the stage asked for must pass: %v", err)
	}
	if err := requireStage(profile, OnboardingCapture, OnboardingScreening); err != nil {
		t.Fatalf("one of several accepted stages must pass: %v", err)
	}

	err := requireStage(profile, OnboardingLegalApproval)
	var serviceErr *Error
	if !errors.As(err, &serviceErr) || serviceErr.Status != http.StatusConflict {
		t.Fatalf("got %v, want a 409", err)
	}
	for _, fragment := range []string{"screening", "legal approval", RoleRisk} {
		if !strings.Contains(serviceErr.Message, fragment) {
			t.Errorf("refusal %q does not mention %q", serviceErr.Message, fragment)
		}
	}
}

// A pre-existing hard-copy client was taken on long before the system existed.
// The process does not apply to them: there is no file to hand between desks.
func TestLegacyClientsAreOutsideTheProcess(t *testing.T) {
	legacy := &models.ClientProfile{OnboardingSource: OnboardingSourceHardCopy}
	if !legacyOnboarding(legacy) {
		t.Error("a hard-copy client must be outside the onboarding process")
	}
	fresh := &models.ClientProfile{OnboardingSource: OnboardingSourceNew}
	if legacyOnboarding(fresh) {
		t.Error("a client onboarded here must run through the process")
	}
}

// Legal records one of three things, and anything else is refused rather than
// read as the nearest match.
func TestOnboardingDecisionsAreTheThreeTheProcessAllows(t *testing.T) {
	for _, decision := range []string{"approve", "REMEDIATE", " reject "} {
		if _, ok := matchChoice(decision, onboardingDecisions); !ok {
			t.Errorf("%q is one of the decisions the process allows", decision)
		}
	}
	if _, ok := matchChoice("hold", onboardingDecisions); ok {
		t.Error("a decision the process does not name must be refused")
	}
}

func TestHumanStageReadsAsProse(t *testing.T) {
	if got := humanStage(OnboardingRiskAssessment); got != "risk assessment" {
		t.Errorf("humanStage = %q, want %q", got, "risk assessment")
	}
}
