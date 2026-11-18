package services

import (
	"strings"
	"testing"

	"fundmanagementbackend/internal/models"
)

// Whether a client is domestic or foreign decides which identity documents
// their file is held to. A KRA PIN is a Kenyan tax registration and a CR12
// comes from the Kenyan companies registry, so asking a foreign client for
// either leaves their file permanently short of the threshold — unable to be
// submitted, screened or approved. What is pinned here is that it no longer
// does, and that the substitutes are asked for in their place.

/* ---- Deciding the origin ---- */

// An individual states their residency in Section 2, so the origin follows
// from it rather than being asked a second time.
func TestClientOriginFollowsResidencyForAnIndividual(t *testing.T) {
	for _, check := range []struct {
		residency, want string
	}{
		{ResidencyForeignNational, OriginForeign},
		{ResidencyResident, OriginLocal},
		{"", OriginLocal}, // nothing said: the book is Kenyan
	} {
		profile := &models.ClientProfile{ClientType: ClientTypeIndividual}
		if err := applyClientOrigin(profile, ClientInput{ResidencyStatus: check.residency}, false); err != nil {
			t.Fatalf("residency %q: %v", check.residency, err)
		}
		if profile.ClientOrigin != check.want {
			t.Errorf("residency %q gives origin %q, want %q", check.residency, profile.ClientOrigin, check.want)
		}
	}
}

// Stating the origin outright wins over the residency, which is what records
// a foreign national living in Kenya as the local client they are — they do
// hold a KRA PIN, whatever their passport says.
func TestStatedOriginOverridesTheResidency(t *testing.T) {
	profile := &models.ClientProfile{ClientType: ClientTypeIndividual}
	input := ClientInput{ResidencyStatus: ResidencyForeignNational, ClientOrigin: "local"}
	if err := applyClientOrigin(profile, input, false); err != nil {
		t.Fatal(err)
	}
	if profile.ClientOrigin != OriginLocal {
		t.Errorf("origin = %q, want %q", profile.ClientOrigin, OriginLocal)
	}
}

func TestCorporateOriginIsStatedAndRefusesNonsense(t *testing.T) {
	profile := &models.ClientProfile{ClientType: ClientTypeCorporate}
	if err := applyClientOrigin(profile, ClientInput{ClientOrigin: "FOREIGN"}, true); err != nil {
		t.Fatal(err)
	}
	if profile.ClientOrigin != OriginForeign {
		t.Errorf("origin = %q, want %q", profile.ClientOrigin, OriginForeign)
	}
	// Said nothing: it keeps what is on file rather than flipping.
	if err := applyClientOrigin(profile, ClientInput{}, true); err != nil {
		t.Fatal(err)
	}
	if profile.ClientOrigin != OriginForeign {
		t.Errorf("a blank origin changed what was on file to %q", profile.ClientOrigin)
	}

	fresh := &models.ClientProfile{ClientType: ClientTypeCorporate}
	wantBadRequest(t, applyClientOrigin(fresh, ClientInput{ClientOrigin: "offshore"}, true), "Client origin")
}

/* ---- What the file is then held to ---- */

// The case that was impossible before: a foreign individual with no KRA PIN
// and no PIN certificate, whose file is nevertheless complete.
func TestForeignIndividualIsNotHeldToAKenyanTaxRegistration(t *testing.T) {
	profile := completeIndividual()
	profile.ClientOrigin = OriginForeign
	profile.IndividualDetails.Nationality = "Somali"
	profile.IndividualDetails.KRAPIN = nil
	// Drop the KRA PIN certificate, keeping the passport copy.
	profile.Documents = profile.Documents[1:]

	assessment := AssessKyc(profile, kycDay("2026-09-21"))
	if !assessment.MeetsThreshold || assessment.Score != 100 {
		t.Fatalf("a foreign file with no KRA PIN must still be completable: %+v", assessment)
	}
	// Two requirements fewer than the local checklist: the PIN and its
	// certificate.
	if assessment.Total != 16 {
		t.Errorf("foreign individual checklist has %d requirements, want 16", assessment.Total)
	}
	for _, requirement := range assessment.Requirements {
		if strings.Contains(strings.ToLower(requirement.Label), "kra pin") {
			t.Errorf("a foreign client is still asked for %q", requirement.Label)
		}
	}
}

// The same file as a local client is incomplete, which is the point: the
// requirement is relaxed for those who cannot meet it, not for everyone.
func TestLocalIndividualIsStillHeldToTheKRAPIN(t *testing.T) {
	profile := completeIndividual()
	profile.ClientOrigin = OriginLocal
	profile.IndividualDetails.KRAPIN = nil
	profile.Documents = profile.Documents[1:]

	assessment := AssessKyc(profile, kycDay("2026-09-21"))
	if assessment.MeetsThreshold {
		t.Fatal("a local client with no KRA PIN must not pass")
	}
	if assessment.Total != 18 {
		t.Errorf("local individual checklist has %d requirements, want 18", assessment.Total)
	}
}

// A company registered abroad files its own registrar's certificate; the CR12
// the Kenyan registry issues is not something it can produce.
func TestForeignCorporateFilesItsOwnRegistrarsCertificate(t *testing.T) {
	profile := &models.ClientProfile{
		ClientType:   ClientTypeCorporate,
		ClientOrigin: OriginForeign,
		CorporateDetails: &models.ClientCorporateDetail{
			CompanyName: "Horn Trading FZE", PlaceOfIncorporation: "United Arab Emirates",
		},
		Documents: []models.KycDocumentChecklist{
			{DocumentType: KycDocCertificateOfIncorporation, Document: &models.Document{FileName: "coi.pdf"}},
		},
	}

	labels := documentLabels(AssessKyc(profile, kycDay("2026-09-21")))
	if strings.Contains(labels, KycDocCR12) {
		t.Errorf("a foreign company is asked for a CR12: %s", labels)
	}
	if strings.Contains(labels, KycDocKRAPINCertificate) {
		t.Errorf("a foreign company is asked for a KRA PIN certificate: %s", labels)
	}
	if !strings.Contains(labels, KycDocCertificateOfIncorporation+"=MET") {
		t.Errorf("the registrar's certificate was not accepted in place of the CR12: %s", labels)
	}

	// Where it is registered decides which registry the certificate comes
	// from, so it is required rather than merely noted.
	profile.CorporateDetails.PlaceOfIncorporation = ""
	if assessment := AssessKyc(profile, kycDay("2026-09-21")); !missing(assessment, "Country of incorporation") {
		t.Error("a foreign company's country of incorporation must be required")
	}
}

func documentLabels(assessment KycAssessment) string {
	var labels []string
	for _, requirement := range assessment.Requirements {
		if requirement.Kind == KycRequirementDocument {
			labels = append(labels, requirement.Label+"="+requirement.Status)
		}
	}
	return strings.Join(labels, ",")
}

func missing(assessment KycAssessment, label string) bool {
	for _, requirement := range assessment.Requirements {
		if requirement.Label == label {
			return requirement.Status == KycMissing
		}
	}
	return false
}
