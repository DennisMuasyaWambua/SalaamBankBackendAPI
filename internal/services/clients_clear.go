package services

import (
	"maps"
	"sort"
	"strings"

	"fundmanagementbackend/internal/models"
)

// Emptying a field on a client's file.
//
// A blank in a PATCH means "keep what is on file", which is what lets an edit
// carry only what changed. That leaves no way to say the opposite — that what
// is on file is wrong and should go — so an edit names those fields in `clear`
// and they are emptied after everything else has been applied.
//
// Only free text and dates can be emptied. A choice (risk tolerance, the
// horizon), a flag, a name the record is identified by and the client's type
// all have to hold some value, so they are not offered here: a field that
// cannot be blank is better refused by name than quietly ignored.

// clearText empties a plain text column.
func clearText(dst *string) func() { return func() { *dst = "" } }

// clearNullable empties a column that is NULL rather than "" when unset — a
// date, or an identifier under a unique index where many blanks would collide.
func clearNullable(dst **string) func() { return func() { *dst = nil } }

// clearProfileFields are the client-level fields an edit may empty.
func clearProfileFields(profile *models.ClientProfile) map[string]func() {
	return map[string]func(){
		"legacy_file_reference":       clearText(&profile.LegacyFileReference),
		"original_onboarding_date":    clearNullable(&profile.OriginalOnboardingDate),
		"prior_investment_experience": clearText(&profile.PriorInvestmentExperience),
		"declaration_signatory_name":  clearText(&profile.DeclarationSignatoryName),
		"declaration_signed_on":       clearNullable(&profile.DeclarationSignedOn),
		"terms_signatory_name":        clearText(&profile.TermsSignatoryName),
		"terms_signed_on":             clearNullable(&profile.TermsSignedOn),
		"date_received":               clearNullable(&profile.DateReceived),
		"remarks":                     clearText(&profile.Remarks),
	}
}

// clearIndividualFields are the Section 2 fields an edit may empty. The full
// legal name is not among them: it is what the file is in the name of.
func clearIndividualFields(detail *models.ClientIndividualDetail) map[string]func() {
	return map[string]func(){
		"date_of_birth":              clearNullable(&detail.DateOfBirth),
		"nationality":                clearText(&detail.Nationality),
		"kra_pin":                    clearNullable(&detail.KRAPIN),
		"id_passport_number":         clearNullable(&detail.IDPassportNumber),
		"issuing_authority_and_date": clearText(&detail.IssuingAuthorityAndDate),
		"residential_address":        clearText(&detail.ResidentialAddress),
		"city":                       clearText(&detail.City),
		"county":                     clearText(&detail.County),
		"mailing_address":            clearText(&detail.MailingAddress),
		"mailing_city":               clearText(&detail.MailingCity),
		"mailing_postal_code":        clearText(&detail.MailingPostalCode),
		"mobile_number":              clearText(&detail.MobileNumber),
		"email_address":              clearText(&detail.EmailAddress),
		"occupation":                 clearText(&detail.Occupation),
		"employer_name":              clearText(&detail.EmployerName),
		"source_of_funds":            clearText(&detail.SourceOfFunds),
	}
}

// clearCorporateFields are the Section 3 fields an edit may empty. The company
// name stays, for the same reason an individual's name does.
func clearCorporateFields(detail *models.ClientCorporateDetail) map[string]func() {
	return map[string]func(){
		"registration_number":         clearNullable(&detail.RegistrationNumber),
		"date_of_incorporation":       clearNullable(&detail.DateOfIncorporation),
		"place_of_incorporation":      clearText(&detail.PlaceOfIncorporation),
		"kra_pin":                     clearNullable(&detail.KRAPIN),
		"registered_office_address":   clearText(&detail.RegisteredOfficeAddress),
		"registered_office_city":      clearText(&detail.RegisteredOfficeCity),
		"registered_office_county":    clearText(&detail.RegisteredOfficeCounty),
		"business_address":            clearText(&detail.BusinessAddress),
		"business_city":               clearText(&detail.BusinessCity),
		"business_postal_code":        clearText(&detail.BusinessPostalCode),
		"primary_contact_name":        clearText(&detail.PrimaryContactName),
		"primary_contact_designation": clearText(&detail.PrimaryContactDesignation),
		"primary_contact_mobile":      clearText(&detail.PrimaryContactMobile),
		"primary_contact_email":       clearText(&detail.PrimaryContactEmail),
		"nature_of_business":          clearText(&detail.NatureOfBusiness),
		"source_of_funds":             clearText(&detail.SourceOfFunds),
	}
}

// applyClears empties every field the edit named. `detail` is whichever of the
// two detail rows the client's type carries; a field that belongs to the other
// kind of client, or to nothing at all, is refused by name rather than
// silently skipped — a typo that quietly does nothing is worse than an error.
func applyClears(profile *models.ClientProfile, detail any, keys []string) error {
	if len(keys) == 0 {
		return nil
	}

	clearers := clearProfileFields(profile)
	switch typed := detail.(type) {
	case *models.ClientIndividualDetail:
		maps.Copy(clearers, clearIndividualFields(typed))
	case *models.ClientCorporateDetail:
		maps.Copy(clearers, clearCorporateFields(typed))
	}

	for _, key := range keys {
		clear, ok := clearers[strings.ToLower(strings.TrimSpace(key))]
		if !ok {
			return BadRequest(strings.TrimSpace(key) + " cannot be emptied. " + clearableFields(clearers))
		}
		clear()
	}
	return nil
}

// clearableFields names what may be emptied, so a refusal says what would
// have worked.
func clearableFields(clearers map[string]func()) string {
	names := make([]string, 0, len(clearers))
	for key := range clearers {
		names = append(names, key)
	}
	sort.Strings(names)
	return "These can: " + strings.Join(names, ", ") + "."
}
