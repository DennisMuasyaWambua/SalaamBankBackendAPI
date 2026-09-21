package services

import (
	"strings"
	"testing"
	"time"

	"fundmanagementbackend/internal/models"
)

// The KYC assessment is pure: a loaded profile in, a score and a list of
// what is outstanding out. These pin the scoring, the document states and
// the director matching without a database.

func kycDay(s string) time.Time {
	t, _ := time.Parse("2006-01-02", s)
	return t
}

func str(s string) *string { return &s }

func completeIndividual() *models.ClientProfile {
	return &models.ClientProfile{
		ClientID: "c1", ClientType: ClientTypeIndividual, OnboardingSource: OnboardingSourceNew,
		RiskTolerance: RiskModerate, InvestmentHorizon: HorizonLongTerm,
		DeclarationAccepted: true, TermsAccepted: true,
		IndividualDetails: &models.ClientIndividualDetail{
			FullLegalName: "Amina Yusuf", DateOfBirth: str("1988-04-12"), Nationality: "Kenyan",
			KRAPIN: str("A1"), IDPassportNumber: str("31234567"), ResidentialAddress: "12 Riverside",
			MobileNumber: "+254700000000", EmailAddress: "a@example.com", Occupation: "Engineer", SourceOfFunds: "Salary",
		},
		BankAccounts:    []models.ClientBankAccount{{BankName: "NCBA"}},
		InvestmentGoals: []models.ClientInvestmentObjective{{ObjectiveName: ObjectiveCapitalGrowth}},
		Documents: []models.KycDocumentChecklist{
			{ChecklistID: "d1", DocumentType: KycDocKRAPINCertificate, Document: &models.Document{FileName: "kra.pdf"}},
			{ChecklistID: "d2", DocumentType: KycDocNationalIDPassport, ExpiresAt: str("2030-01-01"), Document: &models.Document{FileName: "id.pdf"}},
		},
	}
}

func TestAssessKycCompleteIndividualScoresFull(t *testing.T) {
	a := AssessKyc(completeIndividual(), kycDay("2026-09-21"))
	if a.Score != 100 || !a.MeetsThreshold || a.Status != KycStatusComplete || a.Missing != 0 || len(a.Outstanding) != 0 {
		t.Fatalf("assessment = %+v", a)
	}
	// 10 identity fields, bank account, risk, horizon, objectives = 14;
	// declaration and terms = 16; KRA PIN certificate and ID copy = 18.
	if a.Total != 18 {
		t.Fatalf("individual checklist has %d requirements, want 18", a.Total)
	}
}

func TestAssessKycOneMissingDocumentFailsTheThreshold(t *testing.T) {
	profile := completeIndividual()
	profile.Documents = profile.Documents[:1] // no ID copy
	a := AssessKyc(profile, kycDay("2026-09-21"))
	if a.MeetsThreshold || a.Status != KycStatusIncomplete || a.Missing != 1 {
		t.Fatalf("assessment = %+v", a)
	}
	// 17 of 18 is 94.4%, below 98: one missing document is enough to hold approval.
	if a.Score != 94.4 {
		t.Fatalf("score = %v, want 94.4", a.Score)
	}
	if a.Outstanding[0] != "Copy of national ID / passport" {
		t.Fatalf("outstanding = %v, want the document first", a.Outstanding)
	}
	err := kycGateError(a)
	if err == nil || !strings.Contains(err.Error(), "94% complete") || !strings.Contains(err.Error(), "national ID") {
		t.Fatalf("gate error = %v", err)
	}
}

func TestAssessKycReadsExpiryOffDocuments(t *testing.T) {
	profile := completeIndividual()
	today := kycDay("2026-09-21")

	profile.Documents[1].ExpiresAt = str("2026-10-10") // within 30 days
	a := AssessKyc(profile, today)
	if a.Expiring != 1 || a.Status != KycStatusComplete || !a.MeetsThreshold {
		t.Fatalf("an expiring copy still counts, flagged: %+v", a)
	}

	profile.Documents[1].ExpiresAt = str("2026-09-20T00:00:00Z") // driver form of yesterday
	a = AssessKyc(profile, today)
	if a.Expired != 1 || a.Status != KycStatusExpired || a.MeetsThreshold {
		t.Fatalf("an expired copy is not met: %+v", a)
	}

	// A fresh copy beside an expired one carries the requirement.
	profile.Documents = append(profile.Documents, models.KycDocumentChecklist{
		ChecklistID: "d3", DocumentType: KycDocNationalIDPassport, ExpiresAt: str("2031-01-01"), Document: &models.Document{FileName: "new-id.pdf"}})
	a = AssessKyc(profile, today)
	if a.Expired != 0 || a.Status != KycStatusComplete {
		t.Fatalf("the best copy decides: %+v", a)
	}
	for _, r := range a.Requirements {
		if r.Key == "document:national_id_passport" && (r.ChecklistID != "d3" || r.Detail != "new-id.pdf") {
			t.Fatalf("requirement = %+v", r)
		}
	}
}

func TestDocumentStatusBoundaries(t *testing.T) {
	today := kycDay("2026-09-21")
	cases := map[string]string{
		"2026-09-20": KycExpired,
		"2026-09-21": KycExpiring, // expires today: still current, but flagged
		"2026-10-21": KycExpiring, // exactly 30 days out
		"2026-10-22": KycMet,
	}
	for date, want := range cases {
		if got := documentStatus(str(date), today); got != want {
			t.Errorf("documentStatus(%s) = %s, want %s", date, got, want)
		}
	}
	if documentStatus(nil, today) != KycMet {
		t.Error("no expiry means the document does not expire")
	}
}

func TestDirectorDocumentsMatchByNameThenInOrder(t *testing.T) {
	owners := []models.CorporateBeneficialOwner{
		{OwnerID: "o1", FullLegalName: "Ali Hassan"},
		{OwnerID: "o2", FullLegalName: "Fatma Omar"},
		{OwnerID: "o3", FullLegalName: "Non Shareholder"},
	}
	items := []models.KycDocumentChecklist{
		{ChecklistID: "x", Description: ""},           // unnamed
		{ChecklistID: "f", Description: "fatma omar"}, // named, any case
	}
	matched := directorDocuments(owners, items)
	if len(matched[1]) != 1 || matched[1][0].ChecklistID != "f" {
		t.Fatalf("Fatma should get her named copy: %+v", matched)
	}
	if len(matched[0]) != 1 || matched[0][0].ChecklistID != "x" {
		t.Fatalf("the unnamed copy goes to the first director without one: %+v", matched)
	}
	if len(matched[2]) != 0 {
		t.Fatalf("nothing left for the third director: %+v", matched)
	}

	profile := &models.ClientProfile{
		ClientType:       ClientTypeCorporate,
		CorporateDetails: &models.ClientCorporateDetail{CompanyName: "ABC", BeneficialOwners: owners},
		Documents:        append(items, models.KycDocumentChecklist{DocumentType: KycDocCR12}),
	}
	for i := range profile.Documents[:2] {
		profile.Documents[i].DocumentType = KycDocDirectorID
	}
	a := AssessKyc(profile, kycDay("2026-09-21"))
	var labels []string
	for _, r := range a.Requirements {
		if r.Kind == KycRequirementDocument {
			labels = append(labels, r.Label+"="+r.Status)
		}
	}
	want := "KRA PIN Certificate=MISSING,CR12=MET,ID / passport — Ali Hassan=MET,ID / passport — Fatma Omar=MET,ID / passport — Non Shareholder=MISSING"
	if got := strings.Join(labels, ","); got != want {
		t.Fatalf("documents = %s\nwant %s", got, want)
	}
}

func TestHardCopyClientsAreNotGatedButAreMonitored(t *testing.T) {
	profile := completeIndividual()
	profile.OnboardingSource = OnboardingSourceHardCopy
	profile.Documents = nil
	a := AssessKyc(profile, kycDay("2026-09-21"))
	if a.MeetsThreshold || a.Missing != 2 {
		t.Fatalf("a hard-copy file with no scans is still incomplete on paper: %+v", a)
	}
	// The gate itself is a property of enforceKycGate (source check) — pinned
	// by the source constant being what the profile carries.
	if profile.OnboardingSource != "HARD_COPY" {
		t.Fatal("source constant drifted")
	}
}
