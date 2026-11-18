package services

import (
	"errors"
	"net/http"
	"strings"
	"testing"

	"fundmanagementbackend/internal/models"
)

// The onboarding form's rules are pure: which tick-box a value lands on, what
// each section requires, and when a signature or an approval holds. They are
// pinned here without a database.

func wantBadRequest(t *testing.T, err error, fragment string) {
	t.Helper()
	var serviceErr *Error
	if !errors.As(err, &serviceErr) || serviceErr.Status != http.StatusBadRequest {
		t.Fatalf("got %v, want a 400 mentioning %q", err, fragment)
	}
	if fragment != "" && !strings.Contains(serviceErr.Message, fragment) {
		t.Fatalf("got %q, want a message mentioning %q", serviceErr.Message, fragment)
	}
}

func wantConflict(t *testing.T, err error, fragment string) {
	t.Helper()
	var serviceErr *Error
	if !errors.As(err, &serviceErr) || serviceErr.Status != http.StatusConflict {
		t.Fatalf("got %v, want a 409 mentioning %q", err, fragment)
	}
	if fragment != "" && !strings.Contains(serviceErr.Message, fragment) {
		t.Fatalf("got %q, want a message mentioning %q", serviceErr.Message, fragment)
	}
}

func boolPtr(v bool) *bool { return &v }

func TestMatchChoiceIgnoresCaseSpacingAndPunctuation(t *testing.T) {
	cases := []struct {
		value   string
		choices []string
		want    string
		ok      bool
	}{
		{"short term", investmentHorizons, HorizonShortTerm, true},
		{"Long-Term", investmentHorizons, HorizonLongTerm, true},
		{"MEDIUM_TERM", investmentHorizons, HorizonMediumTerm, true},
		{"conservative", riskLevels, RiskConservative, true},
		{"short-term speculation", investmentObjectives, ObjectiveShortTermSpeculation, true},
		{"Income", investmentObjectives, "", false}, // not a box on the form
		{"", riskLevels, "", false},
		{"active", onboardingStatuses, StatusActive, true},
	}
	for _, c := range cases {
		got, ok := matchChoice(c.value, c.choices)
		if got != c.want || ok != c.ok {
			t.Errorf("matchChoice(%q) = %q,%v want %q,%v", c.value, got, ok, c.want, c.ok)
		}
	}
}

func TestBuildObjectivesCarriesTheOtherText(t *testing.T) {
	rows, err := buildObjectives("c1", []string{"capital growth", "Capital Growth", "Other"}, "Hajj savings")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 { // the duplicate collapses
		t.Fatalf("got %d rows, want 2: %+v", len(rows), rows)
	}
	if rows[0].ObjectiveName != ObjectiveCapitalGrowth || rows[0].Details != "" {
		t.Fatalf("first row = %+v", rows[0])
	}
	if rows[1].ObjectiveName != ObjectiveOther || rows[1].Details != "Hajj savings" {
		t.Fatalf("other row = %+v", rows[1])
	}

	// Text without the box ticked counts as ticking it.
	rows, err = buildObjectives("c1", []string{"Diversification"}, "Property")
	if err != nil || len(rows) != 2 || rows[1].ObjectiveName != ObjectiveOther || rows[1].Details != "Property" {
		t.Fatalf("got %+v, %v", rows, err)
	}

	// The box ticked without the text is refused, as is a box not on the form.
	_, err = buildObjectives("c1", []string{"Other"}, "")
	wantBadRequest(t, err, "specify")
	_, err = buildObjectives("c1", []string{"Income"}, "")
	wantBadRequest(t, err, "not on the form")
}

func TestBuildBeneficialOwnersBoundsOwnership(t *testing.T) {
	owners, err := buildBeneficialOwners("corp", []BeneficialOwnerInput{
		{FullLegalName: " Ali Hassan ", OwnershipPercentage: 60},
		{FullLegalName: "Fatma Omar", OwnershipPercentage: 40},
		{FullLegalName: "Non-shareholding director"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(owners) != 3 || owners[0].FullLegalName != "Ali Hassan" || owners[0].CorporateID != "corp" {
		t.Fatalf("owners = %+v", owners)
	}

	_, err = buildBeneficialOwners("corp", []BeneficialOwnerInput{{FullLegalName: "A", OwnershipPercentage: 70}, {FullLegalName: "B", OwnershipPercentage: 40}})
	wantBadRequest(t, err, "more than 100%")
	_, err = buildBeneficialOwners("corp", []BeneficialOwnerInput{{FullLegalName: "A", OwnershipPercentage: 101}})
	wantBadRequest(t, err, "between 0 and 100")
	_, err = buildBeneficialOwners("corp", []BeneficialOwnerInput{{OwnershipPercentage: 10}})
	wantBadRequest(t, err, "full legal name")
}

func TestApplyIndividualDetailsStoresBlankIdentifiersAsNull(t *testing.T) {
	detail := models.ClientIndividualDetail{}
	err := applyIndividualDetails(&detail, ClientInput{
		FullLegalName:  " Amina Yusuf ",
		DateOfBirth:    "1988-04-12",
		EmailAddress:   "amina@example.com",
		MailingAddress: "P.O. Box 1",
		SourceOfFunds:  "Salary",
	})
	if err != nil {
		t.Fatal(err)
	}
	if detail.FullLegalName != "Amina Yusuf" || *detail.DateOfBirth != "1988-04-12" || detail.SourceOfFunds != "Salary" {
		t.Fatalf("detail = %+v", detail)
	}
	if detail.KRAPIN != nil || detail.IDPassportNumber != nil {
		t.Fatalf("blank identifiers must stay NULL, got %+v", detail)
	}

	// A PATCH that leaves a field out keeps what is on file.
	if err := applyIndividualDetails(&detail, ClientInput{KRAPIN: "A012345678Z"}); err != nil {
		t.Fatal(err)
	}
	if detail.FullLegalName != "Amina Yusuf" || *detail.KRAPIN != "A012345678Z" || detail.MailingAddress != "P.O. Box 1" {
		t.Fatalf("after patch detail = %+v", detail)
	}

	wantBadRequest(t, applyIndividualDetails(&models.ClientIndividualDetail{}, ClientInput{}), "Full legal name")
	wantBadRequest(t, applyIndividualDetails(&detail, ClientInput{DateOfBirth: "12/04/1988"}), "YYYY-MM-DD")
	wantBadRequest(t, applyIndividualDetails(&detail, ClientInput{EmailAddress: "not-an-email"}), "email")
}

func TestApplyCorporateDetailsNamesTheSchemeForAPension(t *testing.T) {
	detail := models.ClientCorporateDetail{}
	err := applyCorporateDetails(&detail, ClientInput{
		CompanyName:               "ABC Holdings Ltd",
		RegistrationNumber:        "CPR-2019-0041",
		PrimaryContactDesignation: "Finance Director",
		BusinessCity:              "Mombasa",
	}, ClientTypeCorporate)
	if err != nil {
		t.Fatal(err)
	}
	if *detail.RegistrationNumber != "CPR-2019-0041" || detail.KRAPIN != nil || detail.PrimaryContactDesignation != "Finance Director" {
		t.Fatalf("detail = %+v", detail)
	}

	wantBadRequest(t, applyCorporateDetails(&models.ClientCorporateDetail{}, ClientInput{}, ClientTypePension), "Scheme name")
	wantBadRequest(t, applyCorporateDetails(&models.ClientCorporateDetail{}, ClientInput{}, ClientTypeCorporate), "Company name")
}

func TestApprovalNeedsBothSignatures(t *testing.T) {
	profile := models.ClientProfile{ClientType: ClientTypeIndividual, RiskTolerance: RiskModerate, OnboardingStatus: StatusPending}

	// Unsigned: capture is fine, approval is not.
	if err := applyOnboardingProfile(&profile, ClientInput{InvestmentHorizon: "long term"}); err != nil {
		t.Fatal(err)
	}
	if profile.InvestmentHorizon != HorizonLongTerm || profile.OnboardingStatus != StatusPending {
		t.Fatalf("profile = %+v", profile)
	}
	// Approving is the onboarding process's to do, not an edit's: legal
	// approves the file and finance activates it, each from their own desk.
	wantConflict(t, applyOnboardingProfile(&profile, ClientInput{OnboardingStatus: "ACTIVE"}),
		"onboarding process")

	// A signature is a name plus a tick. Each check gets its own copy: a failed
	// apply leaves the copy half-written, which the service discards.
	unsignedCopy := profile
	wantBadRequest(t, applyOnboardingProfile(&unsignedCopy, ClientInput{DeclarationAccepted: boolPtr(true)}), "signing the declaration")
	unsignedCopy = profile
	wantBadRequest(t, applyOnboardingProfile(&unsignedCopy, ClientInput{TermsAccepted: boolPtr(true)}), "terms and conditions")

	signed := ClientInput{
		DeclarationAccepted: boolPtr(true), DeclarationSignatoryName: "Amina Yusuf", DeclarationSignedOn: "2026-09-21",
		TermsAccepted: boolPtr(true), TermsSignatoryName: "Amina Yusuf", TermsSignedOn: "2026-09-21",
		DateReceived: "2026-09-21", Remarks: "Docs complete",
	}
	if err := applyOnboardingProfile(&profile, signed); err != nil {
		t.Fatal(err)
	}
	if !profile.DeclarationAccepted || *profile.TermsSignedOn != "2026-09-21" || profile.Remarks != "Docs complete" {
		t.Fatalf("profile = %+v", profile)
	}

	// A pre-existing hard-copy client was approved on paper before the system
	// existed, so it is still recorded by edit — and the signatures are still
	// what the approval rests on.
	legacy := models.ClientProfile{
		ClientType: ClientTypeIndividual, RiskTolerance: RiskModerate,
		OnboardingStatus: StatusPending, OnboardingSource: OnboardingSourceHardCopy,
	}
	wantBadRequest(t, applyOnboardingProfile(&legacy, ClientInput{OnboardingStatus: "ACTIVE"}), "declaration")
	if err := applyOnboardingProfile(&legacy, signed); err != nil {
		t.Fatal(err)
	}
	if err := applyOnboardingProfile(&legacy, ClientInput{OnboardingStatus: "active"}); err != nil {
		t.Fatalf("a signed hard-copy client is still recorded by edit: %v", err)
	}
	if legacy.OnboardingStatus != StatusActive {
		t.Fatalf("legacy profile = %+v", legacy)
	}
	// The corporate-only flags never land on an individual.
	if err := applyOnboardingProfile(&profile, ClientInput{AuthorisedSignatoryConfirmed: boolPtr(true), CompanySealAffixed: boolPtr(true)}); err != nil {
		t.Fatal(err)
	}
	if profile.AuthorisedSignatoryConfirmed || profile.CompanySealAffixed {
		t.Fatalf("corporate flags set on an individual: %+v", profile)
	}

	// A client approved before signatures were recorded can still be amended.
	unsigned := models.ClientProfile{
		ClientType: ClientTypeIndividual, OnboardingStatus: StatusActive,
		OnboardingStage: OnboardingActive,
	}
	if err := applyOnboardingProfile(&unsigned, ClientInput{RiskTolerance: "aggressive"}); err != nil {
		t.Fatalf("amending an approved client must not be refused: %v", err)
	}

	// Suspending a client who has been through the process, and putting them
	// back, are operational moves — not the approval the process owns, which
	// they already passed.
	onboarded := models.ClientProfile{
		ClientType: ClientTypeIndividual, OnboardingStatus: StatusActive,
		OnboardingStage: OnboardingActive, DeclarationAccepted: true, TermsAccepted: true,
		DeclarationSignatoryName: "Amina Yusuf", TermsSignatoryName: "Amina Yusuf",
	}
	if err := applyOnboardingProfile(&onboarded, ClientInput{OnboardingStatus: "SUSPENDED"}); err != nil {
		t.Fatalf("suspending an onboarded client must not be refused: %v", err)
	}
	if err := applyOnboardingProfile(&onboarded, ClientInput{OnboardingStatus: "ACTIVE"}); err != nil {
		t.Fatalf("reinstating a suspended client must not be refused: %v", err)
	}
	if onboarded.OnboardingStatus != StatusActive {
		t.Fatalf("reinstated client = %+v", onboarded)
	}
}

// A client onboarded here is approved through the process, so the signatory
// rule is exercised on the one file still recorded by edit: a pre-existing
// hard-copy corporate.
func TestCorporateApprovalNeedsAuthorisedSignatory(t *testing.T) {
	profile := models.ClientProfile{
		ClientType: ClientTypeCorporate, OnboardingStatus: StatusPending,
		OnboardingSource: OnboardingSourceHardCopy,
	}
	signed := ClientInput{
		DeclarationAccepted: boolPtr(true), DeclarationSignatoryName: "Ali Hassan",
		TermsAccepted: boolPtr(true), TermsSignatoryName: "Ali Hassan",
		OnboardingStatus: StatusActive,
	}
	wantBadRequest(t, applyOnboardingProfile(&profile, signed), "authorised")

	signed.AuthorisedSignatoryConfirmed = boolPtr(true)
	signed.CompanySealAffixed = boolPtr(true)
	if err := applyOnboardingProfile(&profile, signed); err != nil {
		t.Fatal(err)
	}
	if profile.OnboardingStatus != StatusActive || !profile.CompanySealAffixed {
		t.Fatalf("profile = %+v", profile)
	}

	wantBadRequest(t, applyOnboardingProfile(&profile, ClientInput{InvestmentHorizon: "forever"}), "Investment horizon")
	wantBadRequest(t, applyOnboardingProfile(&profile, ClientInput{OnboardingStatus: "APPROVED"}), "Onboarding status")
}

func TestBankAccountBlockIsOptionalButWholeWhenGiven(t *testing.T) {
	if bankAccountFilledIn(BankAccountInput{}) || bankAccountFilledIn(BankAccountInput{BankName: "  "}) {
		t.Fatal("an empty block is not filled in")
	}
	_, err := buildBankAccount("c1", BankAccountInput{BankName: "NCBA"})
	wantBadRequest(t, err, "account number")
	account, err := buildBankAccount("c1", BankAccountInput{BankName: "NCBA", AccountNumber: "123", SwiftBICCode: " CBAFKENX "})
	if err != nil || account.SwiftBICCode != "CBAFKENX" || account.ClientID != "c1" {
		t.Fatalf("got %+v, %v", account, err)
	}
}

func TestKycChecklistDependsOnClientTypeAndOrigin(t *testing.T) {
	cases := []struct {
		clientType, origin, typed string
		want                      string
		ok                        bool
	}{
		{ClientTypeIndividual, OriginLocal, "kra pin certificate", KycDocKRAPINCertificate, true},
		{ClientTypeIndividual, OriginLocal, "National ID/Passport", KycDocNationalIDPassport, true},
		{ClientTypeIndividual, OriginLocal, "CR12", "", false}, // a company's document
		{ClientTypeCorporate, OriginLocal, "cr12", KycDocCR12, true},
		{ClientTypeCorporate, OriginLocal, "director / beneficial owner id", KycDocDirectorID, true},
		{ClientTypePension, OriginLocal, "National ID / Passport", "", false}, // directors' IDs go under their own type
		{ClientTypePension, OriginLocal, "other", KycDocOther, true},
		{ClientTypeCorporate, OriginLocal, "", "", false},

		// A KRA PIN is a Kenyan tax registration, so a foreign client is never
		// asked for the certificate — there is none to file.
		{ClientTypeIndividual, OriginForeign, "kra pin certificate", "", false},
		{ClientTypeCorporate, OriginForeign, "kra pin certificate", "", false},
		// A CR12 comes from the Kenyan registry; a company registered abroad
		// files its own registrar's certificate instead.
		{ClientTypeCorporate, OriginForeign, "cr12", "", false},
		{ClientTypeCorporate, OriginForeign, "certificate of incorporation", KycDocCertificateOfIncorporation, true},
		{ClientTypeCorporate, OriginLocal, "certificate of incorporation", "", false},
		// What does not change with origin: the passport, the directors' IDs.
		{ClientTypeIndividual, OriginForeign, "national id / passport", KycDocNationalIDPassport, true},
		{ClientTypeCorporate, OriginForeign, "director / beneficial owner id", KycDocDirectorID, true},
	}
	for _, c := range cases {
		got, err := matchKycDocumentType(c.clientType, c.origin, c.typed)
		if c.ok && (err != nil || got != c.want) {
			t.Errorf("%s/%s %q = %q, %v; want %q", c.clientType, c.origin, c.typed, got, err, c.want)
		}
		if !c.ok {
			wantBadRequest(t, err, "Document type must be one of")
		}
	}
}

// Screening is part of Know Your Investor, so a client is screened before
// they are taken on rather than after. These pin which screening states let
// an approval through and what the refusal says, without a database.

func TestScreeningGate(t *testing.T) {
	cleared := ComplianceSummary{
		State: "CURRENT", Outcome: models.OutcomeGreen,
		Decision: models.DecisionCleared, Met: true,
	}

	cases := []struct {
		name     string
		summary  ComplianceSummary
		fragment string
	}{
		{"cleared and current", cleared, ""},
		{
			"never screened",
			ComplianceSummary{State: "NONE"},
			"has not been screened",
		},
		{
			"recorded but undecided",
			ComplianceSummary{State: "NEEDS_DECISION", Outcome: models.OutcomeGreen},
			"only once their screening is cleared",
		},
		{
			"still being recorded",
			ComplianceSummary{State: "IN_PROGRESS"},
			"in progress",
		},
		{
			"expired",
			ComplianceSummary{State: "EXPIRED", Decision: models.DecisionCleared, ValidUntil: "2026-01-01"},
			"expired on 2026-01-01",
		},
		{
			"directors changed since the case was run",
			ComplianceSummary{State: "STALE", Decision: models.DecisionCleared},
			"re-screen",
		},
		{
			"confirmed match",
			ComplianceSummary{State: "BLOCKED", Outcome: models.OutcomeRed},
			"cannot be approved",
		},
		{
			"declined by the officer",
			ComplianceSummary{State: "BLOCKED", Decision: models.DecisionDeclined},
			"cannot be approved",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := screeningGateError(c.summary)
			if c.fragment == "" {
				if err != nil {
					t.Fatalf("a cleared screening should let the approval through: %v", err)
				}
				return
			}
			wantBadRequest(t, err, c.fragment)
		})
	}
}

// A confirmed match is refused on the outcome alone, whatever state the
// summary carries: there is no override for it.
func TestScreeningGateRefusesRedWithoutAnOverride(t *testing.T) {
	err := screeningGateError(ComplianceSummary{
		State: "NEEDS_DECISION", Outcome: models.OutcomeRed,
	})
	wantBadRequest(t, err, "no override")
}
