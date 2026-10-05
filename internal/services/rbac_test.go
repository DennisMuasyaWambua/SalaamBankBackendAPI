package services

import (
	"slices"
	"testing"
)

// The onboarding process rests on no one desk being able to carry a client
// from capture to the books. That separation lives in the default grants, and
// is pinned here so a change to the map that collapses two desks into one
// fails the build rather than quietly going out.
//
// How the grants reach a role is the other half of it: the defaults are
// applied to an editable role once and then belong to the administrators, so
// a permission added to the map afterwards reaches nobody. That is exactly how
// onboarding:approve and onboarding:activate ended up held by no one but
// ADMIN, leaving legal unable to approve and finance unable to activate on a
// system that had already been seeded.

func TestOnboardingDecisionsAreSplitAcrossDesks(t *testing.T) {
	for _, check := range []struct {
		role       string
		holds      []string
		doesntHold []string
	}{
		// Legal decides, and cannot then put the client on the books.
		{RoleLegal, []string{PermOnboardingApprove}, []string{PermOnboardingActivate, PermClientsWrite}},
		// Finance activates, and cannot approve the file it is activating.
		{RoleFinanceManager, []string{PermOnboardingActivate}, []string{PermOnboardingApprove}},
		// The desk that builds the file decides none of it.
		{RoleOnboardingClerk, nil, []string{PermOnboardingApprove, PermOnboardingActivate}},
		// Compliance screens and assesses, and approves neither.
		{RoleRisk, []string{PermComplianceRiskScreen, PermComplianceRiskDecide},
			[]string{PermOnboardingApprove, PermOnboardingActivate}},
	} {
		granted := RolePermissions[check.role]
		for _, permission := range check.holds {
			if !slices.Contains(granted, permission) {
				t.Errorf("%s does not hold %s, which the process gives it", check.role, permission)
			}
		}
		for _, permission := range check.doesntHold {
			if slices.Contains(granted, permission) {
				t.Errorf("%s holds %s, which belongs to another desk", check.role, permission)
			}
		}
	}
}

// Every permission a role is granted has to be in the catalogue, or seeding
// looks it up, finds nothing, and silently grants a zero-valued row.
func TestEveryGrantedPermissionIsInTheCatalogue(t *testing.T) {
	for role, granted := range RolePermissions {
		for _, permission := range granted {
			if !slices.Contains(AllPermissions, permission) {
				t.Errorf("%s is granted %q, which is not in AllPermissions and would never be seeded",
					role, permission)
			}
		}
	}
}

// Only the two roles whose grants are not the administrators' to change are
// rewritten on every boot. Every other role needs the revision stamp to
// receive a permission added after it was seeded.
func TestOnlyAdminAndDefaultUserAreRewrittenEveryBoot(t *testing.T) {
	for role := range RolePermissions {
		fixed := IsFixedRole(role)
		want := role == RoleAdmin || role == RoleDefaultUser
		if fixed != want {
			t.Errorf("IsFixedRole(%q) = %v, want %v", role, fixed, want)
		}
	}
	// A deployment seeded before the revision is the one that needs repairing;
	// leaving the stamp at the zero time would repair nothing.
	if defaultsRevision.IsZero() {
		t.Error("defaultsRevision is unset, so a role seeded earlier would never receive a new default")
	}
}
