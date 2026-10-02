package services

import (
	"fmt"
	"math"
	"path"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"
)

// KYC completeness. A client's file is scored against the requirements the
// onboarding form and the Part D checklist set out — the identity fields,
// the signatures and the documents — and a new client is only approved once
// the score reaches the threshold. Documents also carry an expiry, so a file
// that was complete can fall below the line again when an ID or a CR12 goes
// stale; KYC monitoring watches for that.

const (
	// KycApprovalThreshold is the share of requirements, in percent, a new
	// client must meet before the onboarding decision can be "approved".
	KycApprovalThreshold = 98.0
	// KycExpiryWarningDays is how far ahead a document's expiry is flagged.
	KycExpiryWarningDays = 30

	OnboardingSourceNew      = "NEW"
	OnboardingSourceHardCopy = "HARD_COPY"

	KycRequirementField     = "FIELD"
	KycRequirementSignature = "SIGNATURE"
	KycRequirementDocument  = "DOCUMENT"

	// Per requirement.
	KycMet      = "MET"
	KycMissing  = "MISSING"
	KycExpiring = "EXPIRING" // met, but not for much longer
	KycExpired  = "EXPIRED"

	// Overall.
	KycStatusComplete   = "COMPLETE"
	KycStatusIncomplete = "INCOMPLETE"
	KycStatusExpired    = "EXPIRED"
)

var onboardingSources = []string{OnboardingSourceNew, OnboardingSourceHardCopy}

// KycRequirement is one line of the assessment: what is required, whether
// the file meets it, and for a document which checklist item does so.
type KycRequirement struct {
	Key         string  `json:"key"`
	Label       string  `json:"label"`
	Kind        string  `json:"kind"`
	Status      string  `json:"status"`
	Detail      string  `json:"detail,omitempty"`
	ExpiresAt   *string `json:"expires_at,omitempty"`
	ChecklistID string  `json:"checklist_id,omitempty"`
}

// KycAssessment is a client's file scored against its requirements.
type KycAssessment struct {
	ClientID         string  `json:"client_id"`
	ClientName       string  `json:"client_name"`
	ClientType       string  `json:"client_type"`
	OnboardingSource string  `json:"onboarding_source"`
	OnboardingStatus string  `json:"onboarding_status"`
	AccountOfficerID int64   `json:"account_officer_id"`
	Score            float64 `json:"score"` // percent of requirements met
	Threshold        float64 `json:"threshold"`
	MeetsThreshold   bool    `json:"meets_threshold"`
	Status           string  `json:"status"` // COMPLETE, INCOMPLETE, EXPIRED
	Met              int     `json:"met"`
	Total            int     `json:"total"`
	Missing          int     `json:"missing"`
	Expiring         int     `json:"expiring"`
	Expired          int     `json:"expired"`
	// The labels of everything not met, documents first, for a message or a
	// table cell.
	Outstanding  []string         `json:"outstanding"`
	Requirements []KycRequirement `json:"requirements"`
	AssessedOn   string           `json:"assessed_on"`
}

// AssessKyc scores a fully loaded profile — details, owners, bank accounts,
// objectives and documents — as of today. It is pure; nothing is read or
// written.
func AssessKyc(profile *models.ClientProfile, today time.Time) KycAssessment {
	var requirements []KycRequirement
	field := func(key, label, value string) {
		status := KycMet
		if strings.TrimSpace(value) == "" {
			status = KycMissing
		}
		requirements = append(requirements, KycRequirement{Key: "field:" + key, Label: label, Kind: KycRequirementField, Status: status})
	}
	present := func(key, label string, ok bool) {
		status := KycMet
		if !ok {
			status = KycMissing
		}
		requirements = append(requirements, KycRequirement{Key: "field:" + key, Label: label, Kind: KycRequirementField, Status: status})
	}
	signature := func(key, label string, ok bool) {
		status := KycMet
		if !ok {
			status = KycMissing
		}
		requirements = append(requirements, KycRequirement{Key: "signature:" + key, Label: label, Kind: KycRequirementSignature, Status: status})
	}
	text := func(v *string) string {
		if v == nil {
			return ""
		}
		return *v
	}

	corporate := profile.ClientType != ClientTypeIndividual
	// A KRA PIN is a Kenyan tax registration and a CR12 comes from the Kenyan
	// companies registry. A foreign client has neither, so holding their file
	// to them would leave it permanently short of the threshold — unable to be
	// submitted, screened or approved — rather than properly scrutinised. What
	// stands in their place is asked for instead.
	foreign := ForeignClient(profile)
	if !corporate {
		detail := profile.IndividualDetails
		if detail == nil {
			detail = &models.ClientIndividualDetail{}
		}
		field("full_legal_name", "Full legal name", detail.FullLegalName)
		field("date_of_birth", "Date of birth", text(detail.DateOfBirth))
		field("nationality", "Nationality", detail.Nationality)
		if !foreign {
			field("kra_pin", "KRA PIN", text(detail.KRAPIN))
		}
		if foreign {
			field("id_passport_number", "Passport number", text(detail.IDPassportNumber))
		} else {
			field("id_passport_number", "National ID / passport number", text(detail.IDPassportNumber))
		}
		field("residential_address", "Residential address", detail.ResidentialAddress)
		field("mobile_number", "Mobile number", detail.MobileNumber)
		field("email_address", "Email address", detail.EmailAddress)
		field("occupation", "Occupation", detail.Occupation)
		field("source_of_funds", "Source of funds", detail.SourceOfFunds)
	} else {
		detail := profile.CorporateDetails
		if detail == nil {
			detail = &models.ClientCorporateDetail{}
		}
		field("company_name", "Registered name", detail.CompanyName)
		field("registration_number", "Registration number", text(detail.RegistrationNumber))
		field("date_of_incorporation", "Date of incorporation", text(detail.DateOfIncorporation))
		if foreign {
			// Where a foreign company is registered is the thing that decides
			// which registry its certificate must come from, so it is required
			// rather than merely noted.
			field("place_of_incorporation", "Country of incorporation", detail.PlaceOfIncorporation)
		} else {
			field("kra_pin", "KRA PIN", text(detail.KRAPIN))
		}
		field("registered_office_address", "Registered office address", detail.RegisteredOfficeAddress)
		field("primary_contact_name", "Primary contact name", detail.PrimaryContactName)
		field("primary_contact_mobile", "Primary contact mobile", detail.PrimaryContactMobile)
		field("primary_contact_email", "Primary contact email", detail.PrimaryContactEmail)
		field("nature_of_business", "Nature of business", detail.NatureOfBusiness)
		field("source_of_funds", "Source of funds", detail.SourceOfFunds)
		present("beneficial_owners", "Directors / beneficial owners listed", len(detail.BeneficialOwners) > 0)
	}
	present("bank_account", "Bank account for disbursements", len(profile.BankAccounts) > 0)
	field("risk_tolerance", "Risk tolerance", profile.RiskTolerance)
	field("investment_horizon", "Investment horizon", profile.InvestmentHorizon)
	present("objectives", "Investment objectives", len(profile.InvestmentGoals) > 0)

	signature("declaration", "Declaration signed (Part B)", profile.DeclarationAccepted)
	signature("terms", "Terms and conditions signed (Part C)", profile.TermsAccepted)
	if corporate {
		signature("authorised_signatory", "Authorised signatory confirmed", profile.AuthorisedSignatoryConfirmed)
	}

	// Documents. Every checklist item of a type counts towards that type's
	// requirement; the one in the best state decides it.
	byType := map[string][]models.KycDocumentChecklist{}
	for _, item := range profile.Documents {
		byType[item.DocumentType] = append(byType[item.DocumentType], item)
	}
	if !foreign {
		requirements = append(requirements, documentRequirement("document:kra_pin_certificate", KycDocKRAPINCertificate, byType[KycDocKRAPINCertificate], today))
	}
	if !corporate {
		label := "Copy of national ID / passport"
		if foreign {
			label = "Copy of passport"
		}
		requirements = append(requirements, documentRequirement("document:national_id_passport", label, byType[KycDocNationalIDPassport], today))
	} else {
		if foreign {
			requirements = append(requirements, documentRequirement("document:certificate_of_incorporation",
				KycDocCertificateOfIncorporation, byType[KycDocCertificateOfIncorporation], today))
		} else {
			requirements = append(requirements, documentRequirement("document:cr12", KycDocCR12, byType[KycDocCR12], today))
		}
		var owners []models.CorporateBeneficialOwner
		if profile.CorporateDetails != nil {
			owners = profile.CorporateDetails.BeneficialOwners
		}
		for i, items := range directorDocuments(owners, byType[KycDocDirectorID]) {
			owner := owners[i]
			requirements = append(requirements, documentRequirement(
				"document:director_id:"+owner.OwnerID, "ID / passport — "+owner.FullLegalName, items, today))
		}
	}

	assessment := KycAssessment{
		ClientID:         profile.ClientID,
		ClientName:       clientDisplayName(*profile),
		ClientType:       profile.ClientType,
		OnboardingSource: profile.OnboardingSource,
		OnboardingStatus: profile.OnboardingStatus,
		AccountOfficerID: profile.AccountOfficerID,
		Threshold:        KycApprovalThreshold,
		Total:            len(requirements),
		Requirements:     requirements,
		Outstanding:      []string{},
		AssessedOn:       today.Format("2006-01-02"),
	}
	for _, requirement := range requirements {
		switch requirement.Status {
		case KycMet:
			assessment.Met++
		case KycExpiring:
			assessment.Met++
			assessment.Expiring++
		case KycExpired:
			assessment.Expired++
		default:
			assessment.Missing++
		}
	}
	// Documents first: they are what a file is usually waiting on.
	for _, kind := range []string{KycRequirementDocument, KycRequirementSignature, KycRequirementField} {
		for _, requirement := range requirements {
			if requirement.Kind == kind && requirement.Status != KycMet && requirement.Status != KycExpiring {
				assessment.Outstanding = append(assessment.Outstanding, requirement.Label)
			}
		}
	}
	if assessment.Total > 0 {
		assessment.Score = math.Round(float64(assessment.Met)/float64(assessment.Total)*1000) / 10
	}
	assessment.MeetsThreshold = assessment.Score >= assessment.Threshold
	switch {
	case assessment.Expired > 0:
		assessment.Status = KycStatusExpired
	case !assessment.MeetsThreshold:
		assessment.Status = KycStatusIncomplete
	default:
		assessment.Status = KycStatusComplete
	}
	return assessment
}

// documentRequirement decides one document requirement from the checklist
// items filed under its type. With none it is missing; otherwise the item in
// the best state — current beats expiring beats expired — decides it.
func documentRequirement(key, label string, items []models.KycDocumentChecklist, today time.Time) KycRequirement {
	requirement := KycRequirement{Key: key, Label: label, Kind: KycRequirementDocument, Status: KycMissing}
	rank := map[string]int{KycMet: 3, KycExpiring: 2, KycExpired: 1}
	best := 0
	for _, item := range items {
		status := documentStatus(item.ExpiresAt, today)
		if rank[status] <= best {
			continue
		}
		best = rank[status]
		requirement.Status = status
		requirement.ChecklistID = item.ChecklistID
		requirement.ExpiresAt = item.ExpiresAt
		switch {
		case item.Document != nil:
			requirement.Detail = item.Document.FileName
		case item.DocumentURL != "":
			requirement.Detail = "Copy held at " + path.Base(item.DocumentURL)
		default:
			requirement.Detail = "Recorded without a copy"
		}
	}
	return requirement
}

// documentStatus reads a document's state off its expiry date.
func documentStatus(expiresAt *string, today time.Time) string {
	if expiresAt == nil || strings.TrimSpace(*expiresAt) == "" {
		return KycMet
	}
	expiry, err := time.Parse("2006-01-02", normaliseDate(*expiresAt))
	if err != nil {
		return KycMet
	}
	day := today.Truncate(24 * time.Hour)
	switch {
	case expiry.Before(day):
		return KycExpired
	case !expiry.After(day.AddDate(0, 0, KycExpiryWarningDays)):
		return KycExpiring
	default:
		return KycMet
	}
}

// directorDocuments pairs each director with the ID copies filed for them:
// by the name on the item first, then whatever unnamed copies remain, in
// order. Returns one slice per director, index-aligned with owners.
func directorDocuments(owners []models.CorporateBeneficialOwner, items []models.KycDocumentChecklist) [][]models.KycDocumentChecklist {
	matched := make([][]models.KycDocumentChecklist, len(owners))
	used := make([]bool, len(items))
	for i, owner := range owners {
		name := foldChoice(owner.FullLegalName)
		for j, item := range items {
			if !used[j] && name != "" && foldChoice(item.Description) == name {
				matched[i] = append(matched[i], item)
				used[j] = true
			}
		}
	}
	next := 0
	for i := range owners {
		if len(matched[i]) > 0 {
			continue
		}
		for next < len(items) && used[next] {
			next++
		}
		if next < len(items) {
			matched[i] = append(matched[i], items[next])
			used[next] = true
		}
	}
	return matched
}

// kycGateError explains why an approval was refused, naming what is still
// outstanding so the account officer knows what to chase.
func kycGateError(assessment KycAssessment) error {
	outstanding := assessment.Outstanding
	more := ""
	if len(outstanding) > 6 {
		more = fmt.Sprintf(" and %d more", len(outstanding)-6)
		outstanding = outstanding[:6]
	}
	return BadRequest(fmt.Sprintf(
		"KYC is %.0f%% complete; approval needs %.0f%%. Outstanding: %s%s",
		assessment.Score, assessment.Threshold, strings.Join(outstanding, ", "), more))
}
