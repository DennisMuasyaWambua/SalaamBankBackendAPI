package services

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/mail"
	"strconv"
	"strings"
	"time"
	"unicode"

	"fundmanagementbackend/internal/models"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Client types the register accepts (form Section 1). A pension scheme is an
// institution like a company — it has a registered name, a registration
// number and a PIN — so it keeps its disclosures on the corporate detail row
// rather than a third table that would repeat the same columns.
const (
	ClientTypeIndividual = "INDIVIDUAL"
	ClientTypeCorporate  = "CORPORATE"
	ClientTypePension    = "PENSION"
)

// The tick-box choices of Section 4, spelled as the form prints them, and the
// bank-use decision of Part D. Input is matched against these ignoring case,
// spacing and punctuation, so "short term" and "SHORT_TERM" both land on
// HorizonShortTerm.
const (
	ObjectiveCapitalGrowth        = "Capital Growth"
	ObjectiveIncomeGeneration     = "Income Generation"
	ObjectiveCapitalPreservation  = "Capital Preservation"
	ObjectiveDiversification      = "Diversification"
	ObjectiveShortTermSpeculation = "Short-term Speculation"
	ObjectiveOther                = "Other"

	HorizonShortTerm  = "SHORT_TERM"  // less than 1 year
	HorizonMediumTerm = "MEDIUM_TERM" // 1 to 5 years
	HorizonLongTerm   = "LONG_TERM"   // more than 5 years

	RiskConservative = "Conservative"
	RiskModerate     = "Moderate"
	RiskAggressive   = "Aggressive"

	StatusPending   = "PENDING"
	StatusActive    = "ACTIVE" // approved
	StatusSuspended = "SUSPENDED"
	StatusRejected  = "REJECTED" // declined

	// Residency: a KYC classification distinct from Nationality — a Kenyan
	// citizen can be non-resident, and a foreign national can be resident.
	ResidencyResident        = "RESIDENT"
	ResidencyForeignNational = "FOREIGN_NATIONAL"

	// Whether the client is domestic or foreign, asked of every client type.
	// It decides which identity documents the file is held to: a KRA PIN and
	// a CR12 are Kenyan instruments, and a client who is not Kenyan has
	// neither to give.
	OriginLocal   = "LOCAL"
	OriginForeign = "FOREIGN"
)

var (
	validClientTypes = map[string]bool{
		ClientTypeIndividual: true,
		ClientTypeCorporate:  true,
		ClientTypePension:    true,
	}
	investmentObjectives = []string{
		ObjectiveCapitalGrowth, ObjectiveIncomeGeneration, ObjectiveCapitalPreservation,
		ObjectiveDiversification, ObjectiveShortTermSpeculation, ObjectiveOther,
	}
	investmentHorizons = []string{HorizonShortTerm, HorizonMediumTerm, HorizonLongTerm}
	riskLevels         = []string{RiskConservative, RiskModerate, RiskAggressive}
	onboardingStatuses = []string{StatusPending, StatusActive, StatusSuspended, StatusRejected}
	residencyStatuses  = []string{ResidencyResident, ResidencyForeignNational}
	clientOrigins      = []string{OriginLocal, OriginForeign}
)

// ClientSummary is a client profile plus the figures the clients register shows
// but does not store on the profile itself.
type ClientSummary struct {
	models.ClientProfile
	ClientName        string  `json:"client_name"`
	PortfolioCount    int64   `json:"portfolio_count"`
	AUM               float64 `json:"aum"`
	DocumentsTotal    int64   `json:"documents_total"`
	DocumentsVerified int64   `json:"documents_verified"`
	// KYC completeness, scored the same way the approval gate scores it.
	KycScore       float64  `json:"kyc_score"`
	KycStatus      string   `json:"kyc_status"`
	KycMissing     int      `json:"kyc_missing"`
	KycExpiring    int      `json:"kyc_expiring"`
	KycExpired     int      `json:"kyc_expired"`
	KycOutstanding []string `json:"kyc_outstanding"`
}

type ClientFilters struct {
	ClientType string
	Status     string
	Source     string // NEW or HARD_COPY
	Origin     string // LOCAL or FOREIGN
}

type portfolioRollup struct {
	ClientID string
	Count    int64
	AUM      float64
}

type documentRollup struct {
	ClientID string `gorm:"column:client_id"`
	Total    int64  `gorm:"column:total"`
	Verified int64  `gorm:"column:verified"`
}

// ListClients returns every client profile with its derived portfolio and KYC
// figures, aggregated in two grouped queries rather than per row.
func ListClients(filters ClientFilters) ([]ClientSummary, error) {
	// Everything the KYC assessment reads is loaded, so the register can show
	// each client's completeness without a query per row.
	query := clientQuery(DB)

	if filters.ClientType != "" {
		query = query.Where("client_type = ?", strings.ToUpper(filters.ClientType))
	}
	if filters.Status != "" {
		query = query.Where("onboarding_status = ?", strings.ToUpper(filters.Status))
	}
	if filters.Source != "" {
		query = query.Where("onboarding_source = ?", strings.ToUpper(filters.Source))
	}
	if filters.Origin != "" {
		query = query.Where("client_origin = ?", strings.ToUpper(filters.Origin))
	}

	var profiles []models.ClientProfile
	if err := query.Order("created_at DESC").Find(&profiles).Error; err != nil {
		return nil, err
	}

	// AUM is live — every approved order converted from its own currency to
	// KES and summed, plus each portfolio's own cash balance converted the
	// same way — so a client's total moves with the published rate and with
	// every order raised, rather than sitting at whatever was recorded when a
	// portfolio opened.
	var portfolios []struct {
		ID       string `gorm:"column:id"`
		ClientID string `gorm:"column:client_id"`
	}
	if err := DB.Model(&models.Portfolio{}).Select("id, client_id").Scan(&portfolios).Error; err != nil {
		return nil, err
	}
	book, err := computeBookAUM()
	if err != nil {
		return nil, err
	}

	rollupByClient := map[string]portfolioRollup{}
	for _, row := range portfolios {
		rollup := rollupByClient[row.ClientID]
		rollup.ClientID = row.ClientID
		rollup.Count++
		rollup.AUM += book.ByPortfolio[row.ID]
		rollupByClient[row.ClientID] = rollup
	}
	portfolioRows := make([]portfolioRollup, 0, len(rollupByClient))
	for _, rollup := range rollupByClient {
		portfolioRows = append(portfolioRows, rollup)
	}

	var documentRows []documentRollup
	if err := DB.Model(&models.KycDocumentChecklist{}).
		Select("client_id, COUNT(*) AS total, COALESCE(SUM(CASE WHEN is_verified THEN 1 ELSE 0 END), 0) AS verified").
		Group("client_id").
		Scan(&documentRows).Error; err != nil {
		return nil, err
	}

	portfoliosByClient := make(map[string]portfolioRollup, len(portfolioRows))
	for _, row := range portfolioRows {
		portfoliosByClient[row.ClientID] = row
	}
	documentsByClient := make(map[string]documentRollup, len(documentRows))
	for _, row := range documentRows {
		documentsByClient[row.ClientID] = row
	}

	today := time.Now()
	summaries := make([]ClientSummary, 0, len(profiles))
	for _, profile := range profiles {
		normaliseClientDates(&profile)
		portfolios := portfoliosByClient[profile.ClientID]
		documents := documentsByClient[profile.ClientID]
		kyc := AssessKyc(&profile, today)

		summaries = append(summaries, ClientSummary{
			ClientProfile:     profile,
			ClientName:        clientDisplayName(profile),
			PortfolioCount:    portfolios.Count,
			AUM:               portfolios.AUM,
			DocumentsTotal:    documents.Total,
			DocumentsVerified: documents.Verified,
			KycScore:          kyc.Score,
			KycStatus:         kyc.Status,
			KycMissing:        kyc.Missing,
			KycExpiring:       kyc.Expiring,
			KycExpired:        kyc.Expired,
			KycOutstanding:    kyc.Outstanding,
		})
	}

	return summaries, nil
}

// clientQuery preloads every record that hangs off a profile — what GetClient
// returns and what the KYC assessment reads.
func clientQuery(db *gorm.DB) *gorm.DB {
	return db.Preload("IndividualDetails").
		Preload("CorporateDetails.BeneficialOwners").
		Preload("BankAccounts").
		Preload("Documents.Document").
		Preload("InvestmentGoals").
		Preload("AccountOfficer").
		Preload("PortalUser").
		Preload("AmlProfile").
		Preload("AmlAnswers")
}

// loadClient reads one fully loaded profile through db, which may be a
// transaction so the approval gate can score what is about to be committed.
func loadClient(db *gorm.DB, clientID string) (*models.ClientProfile, error) {
	var profile models.ClientProfile
	err := clientQuery(db).Where("client_id = ?", clientID).First(&profile).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("Client not found")
		}
		return nil, err
	}
	normaliseClientDates(&profile)
	return &profile, nil
}

// GetClient returns one profile with every related record the ERD hangs off it.
func GetClient(clientID string) (*models.ClientProfile, error) {
	return loadClient(DB, clientID)
}

// DeleteClient removes a client whose file never came to anything — the same
// philosophy as DeletePortfolio: a real record survives, closed rather than
// erased, and only a draft that never got that far can be deleted outright.
//
// Refused outright for an approved client, one with a portfolio, or one
// carrying a compliance screening, a financial risk assessment, a KYC
// override history, or a verified document — each of those is a real record
// regardless of how the onboarding itself ended.
func DeleteClient(ctx context.Context, actor *models.User, clientID string) error {
	profile, err := loadClient(DB, clientID)
	if err != nil {
		return err
	}

	if profile.OnboardingStatus == StatusActive {
		return Conflict("An approved client cannot be deleted. Suspend or reject the client instead; an approved client's file is never erased.")
	}

	var portfolios int64
	if err := DB.Model(&models.Portfolio{}).Where("client_id = ?", clientID).
		Count(&portfolios).Error; err != nil {
		return err
	}
	if portfolios > 0 {
		return Conflict("This client has a portfolio on file. Delete or close it first; a client with a portfolio is never deleted.")
	}

	var screenings int64
	if err := DB.Model(&models.ScreeningRecord{}).Where("client_id = ?", clientID).
		Count(&screenings).Error; err != nil {
		return err
	}
	if screenings > 0 {
		return Conflict("This client has a compliance screening on file. That record is kept regardless of the onboarding outcome.")
	}

	var assessments int64
	if err := DB.Model(&models.FinancialRiskAssessment{}).Where("client_id = ?", clientID).
		Count(&assessments).Error; err != nil {
		return err
	}
	if assessments > 0 {
		return Conflict("This client has a financial risk assessment on file. That record is kept regardless of the onboarding outcome.")
	}

	var exceptions int64
	if err := DB.Model(&models.KycException{}).Where("client_id = ?", clientID).
		Count(&exceptions).Error; err != nil {
		return err
	}
	if exceptions > 0 {
		return Conflict("This client has a KYC override history on file. That record is kept.")
	}

	for i := range profile.Documents {
		if profile.Documents[i].IsVerified {
			return Conflict("This client has a verified document on file. That record is kept.")
		}
	}

	// Each checklist item carries stored bytes of its own, so it goes through
	// the same removal a single delete uses rather than a raw row delete that
	// would orphan the file in the store.
	for _, item := range profile.Documents {
		if err := DeleteKycDocument(ctx, actor, clientID, item.ChecklistID); err != nil {
			return err
		}
	}

	err = DB.Transaction(func(tx *gorm.DB) error {
		if profile.CorporateDetails != nil {
			if err := tx.Where("corporate_id = ?", profile.CorporateDetails.CorporateID).
				Delete(&models.CorporateBeneficialOwner{}).Error; err != nil {
				return err
			}
			if err := tx.Where("client_id = ?", clientID).
				Delete(&models.ClientCorporateDetail{}).Error; err != nil {
				return err
			}
		}
		if err := tx.Where("client_id = ?", clientID).
			Delete(&models.ClientIndividualDetail{}).Error; err != nil {
			return err
		}
		if err := tx.Where("client_id = ?", clientID).
			Delete(&models.ClientBankAccount{}).Error; err != nil {
			return err
		}
		if err := tx.Where("client_id = ?", clientID).
			Delete(&models.ClientInvestmentObjective{}).Error; err != nil {
			return err
		}
		return tx.Where("client_id = ?", clientID).Delete(&models.ClientProfile{}).Error
	})
	if err != nil {
		return err
	}

	RecordAudit(actor, AuditModuleClients, "Deleted client", clientID,
		fmt.Sprintf("%s — never approved, no portfolio or compliance/financial record on file", clientDisplayName(*profile)))
	return nil
}

// normaliseClientDates trims the timestamp the driver hands back for each
// date column on the form to the plain date the API documents, so a value
// read back can be sent again unchanged.
func normaliseClientDates(profile *models.ClientProfile) {
	dates := []**string{&profile.DeclarationSignedOn, &profile.TermsSignedOn, &profile.DateReceived, &profile.OriginalOnboardingDate}
	if profile.IndividualDetails != nil {
		dates = append(dates, &profile.IndividualDetails.DateOfBirth)
	}
	if profile.CorporateDetails != nil {
		dates = append(dates, &profile.CorporateDetails.DateOfIncorporation)
	}
	for _, date := range dates {
		if *date != nil {
			trimmed := normaliseDate(**date)
			*date = &trimmed
		}
	}
	for i := range profile.Documents {
		normaliseKycDocumentDates(&profile.Documents[i])
	}
}

// ClientInput is the CLIENT ONBOARDING FORM as a request body, one field per
// blank on the form, grouped here in the form's own order. The same shape
// creates a client (POST) and amends one (PATCH): on an amendment a field left
// out keeps its value on file, so a caller sends only what changed. Fields of
// the section that does not apply to the client's type are ignored.
type ClientInput struct {
	// Section 1: client type — INDIVIDUAL, CORPORATE or PENSION.
	ClientType string `json:"client_type"`
	// Section 1: LOCAL or FOREIGN. Left blank on an individual it follows
	// from the residency recorded in Section 2, so the same question is not
	// asked twice; blank on a corporate it stays as whatever is on file, and
	// LOCAL on a client being created.
	ClientOrigin string `json:"client_origin"`

	// How the client is coming onto the system: NEW (the default) for a
	// client onboarded through this form, HARD_COPY for an existing client
	// whose paper file is being captured. A hard-copy client can carry the
	// file number and the date they were first onboarded.
	OnboardingSource       string `json:"onboarding_source"`
	LegacyFileReference    string `json:"legacy_file_reference"`
	OriginalOnboardingDate string `json:"original_onboarding_date"`

	// Section 2: individual client details.
	FullLegalName           string `json:"full_legal_name"`
	DateOfBirth             string `json:"date_of_birth"`
	Nationality             string `json:"nationality"`
	ResidencyStatus         string `json:"residency_status"` // 'RESIDENT' or 'FOREIGN_NATIONAL'
	IDPassportNumber        string `json:"id_passport_number"`
	IssuingAuthorityAndDate string `json:"issuing_authority_and_date"`
	ResidentialAddress      string `json:"residential_address"`
	City                    string `json:"city"`
	County                  string `json:"county"`
	MailingAddress          string `json:"mailing_address"` // if different from the residential address
	MailingCity             string `json:"mailing_city"`
	MailingPostalCode       string `json:"mailing_postal_code"`
	MobileNumber            string `json:"mobile_number"`
	EmailAddress            string `json:"email_address"`
	Occupation              string `json:"occupation"`
	EmployerName            string `json:"employer_name"`

	// Section 3: corporate client details. For a pension scheme CompanyName is
	// the scheme's registered name and RegistrationNumber its RBA number.
	CompanyName               string                 `json:"company_name"`
	RegistrationNumber        string                 `json:"registration_number"`
	DateOfIncorporation       string                 `json:"date_of_incorporation"`
	PlaceOfIncorporation      string                 `json:"place_of_incorporation"`
	RegisteredOfficeAddress   string                 `json:"registered_office_address"`
	RegisteredOfficeCity      string                 `json:"registered_office_city"`
	RegisteredOfficeCounty    string                 `json:"registered_office_county"`
	BusinessAddress           string                 `json:"business_address"` // if different from the registered office
	BusinessCity              string                 `json:"business_city"`
	BusinessPostalCode        string                 `json:"business_postal_code"`
	PrimaryContactName        string                 `json:"primary_contact_name"`
	PrimaryContactDesignation string                 `json:"primary_contact_designation"`
	PrimaryContactMobile      string                 `json:"primary_contact_mobile"`
	PrimaryContactEmail       string                 `json:"primary_contact_email"`
	NatureOfBusiness          string                 `json:"nature_of_business"`
	BeneficialOwners          []BeneficialOwnerInput `json:"beneficial_owners"` // directors and beneficial owners; on PATCH replaces the list

	// Blanks that appear in both Section 2 and Section 3.
	KRAPIN        string            `json:"kra_pin"`
	SourceOfFunds string            `json:"source_of_funds"`
	BankAccount   *BankAccountInput `json:"bank_account"` // for disbursements and withdrawals; POST only

	// AML/CFT/CPF risk inputs. Fixed classification buckets, not risk
	// judgements — the risk each one carries is the firm's own policy, set
	// on the AML Risk Model screen. Saving the form recomputes the
	// customer's AML/CFT/CPF assessment from whichever of these are filled
	// in, so the figure on the client's file is always what is on it today.
	IsPEP                  *bool    `json:"is_pep"`
	SourceOfFundsCategory  string   `json:"source_of_funds_category"`
	ExpectedProduct        string   `json:"expected_product"`
	TransactionCountries   string   `json:"transaction_countries"`
	ExpectedActivityAmount *float64 `json:"expected_activity_amount"`
	TransactionPattern     string   `json:"transaction_pattern"`

	// Answers to the questions the senior risk desk added to the form,
	// keyed by factor code. Only the keys sent are written, as everywhere
	// else on this form; sending a key with a blank value clears that
	// answer, which then scores at the factor's default rating again.
	AmlAnswers map[string]string `json:"aml_answers"`

	// Section 4: investment objectives and risk profile.
	Objectives     []string `json:"objectives"`      // tick all that apply; on PATCH replaces the list
	OtherObjective string   `json:"other_objective"` // the text behind "Other (please specify)"

	// Fields to empty, named by their JSON key. A blank value means "keep what
	// is on file", so that a PATCH need only carry what changed; this is how
	// an edit says the opposite — that what is on file is wrong and should go.
	// Only the free-text and dated fields can be cleared: a choice, a flag and
	// the client's type all have to hold some value.
	Clear                        []string `json:"clear"`
	InvestmentHorizon            string   `json:"investment_horizon"`
	RiskTolerance                string   `json:"risk_tolerance"`
	HasPriorInvestmentExperience *bool    `json:"has_prior_investment_experience"`
	PriorInvestmentExperience    string   `json:"prior_investment_experience"`

	// Part B: declaration. The two corporate flags are ignored for an individual.
	DeclarationAccepted          *bool  `json:"declaration_accepted"`
	DeclarationSignatoryName     string `json:"declaration_signatory_name"`
	DeclarationSignedOn          string `json:"declaration_signed_on"`
	AuthorisedSignatoryConfirmed *bool  `json:"authorised_signatory_confirmed"`
	CompanySealAffixed           *bool  `json:"company_seal_affixed"`

	// Part C: terms and conditions of service.
	TermsAccepted      *bool  `json:"terms_accepted"`
	TermsSignatoryName string `json:"terms_signatory_name"`
	TermsSignedOn      string `json:"terms_signed_on"`

	// Part D: bank use only. The account officer is the signed-in caller.
	DateReceived     string `json:"date_received"`
	Remarks          string `json:"remarks"`
	OnboardingStatus string `json:"onboarding_status"` // ACTIVE approves, REJECTED declines
}

// BeneficialOwnerInput is one row of the directors / beneficial owners table.
type BeneficialOwnerInput struct {
	FullLegalName       string  `json:"full_legal_name"`
	Nationality         string  `json:"nationality"`
	KRAPIN              string  `json:"kra_pin"`
	IDPassportNumber    string  `json:"id_passport_number"`
	ResidentialAddress  string  `json:"residential_address"`
	OwnershipPercentage float64 `json:"ownership_percentage"`
	// Whether this director/beneficial owner is a politically exposed
	// person. Feeds the Political Exposure factor of the customer's
	// AML/CFT/CPF assessment: any one of them being a PEP is enough.
	IsPEP bool `json:"is_pep"`
}

type BankAccountInput struct {
	BankName      string `json:"bank_name"`
	AccountName   string `json:"account_name"`
	AccountNumber string `json:"account_number"`
	SwiftBICCode  string `json:"swift_bic_code"`
	IsPrimary     bool   `json:"is_primary"`
}

// foldChoice reduces a tick-box label to its letters and digits so the form's
// own spelling, an enum constant and a hand-typed value all compare equal.
func foldChoice(value string) string {
	var folded strings.Builder
	for _, r := range strings.ToLower(value) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			folded.WriteRune(r)
		}
	}
	return folded.String()
}

// matchChoice returns the canonical spelling of value among choices.
func matchChoice(value string, choices []string) (string, bool) {
	key := foldChoice(value)
	if key == "" {
		return "", false
	}
	for _, choice := range choices {
		if foldChoice(choice) == key {
			return choice, true
		}
	}
	return "", false
}

// The set* helpers apply one form blank onto its column. Each leaves the
// column alone when the blank was not filled in, which is what lets a PATCH
// carry only the fields that changed.

func setText(dst *string, value string) {
	if value = strings.TrimSpace(value); value != "" {
		*dst = value
	}
}

// setIdentifier is setText for the nullable identifiers under a unique index.
func setIdentifier(dst **string, value string) {
	if value = strings.TrimSpace(value); value != "" {
		*dst = &value
	}
}

func setDate(dst **string, value, label string) error {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	if _, err := time.Parse("2006-01-02", value); err != nil {
		return BadRequest(label + " must be formatted YYYY-MM-DD")
	}
	*dst = &value
	return nil
}

// optionalDate turns a possibly blank YYYY-MM-DD string into a nullable value,
// since a date column cannot take an empty string.
func optionalDate(value string) (*string, error) {
	var date *string
	if err := setDate(&date, value, "Dates"); err != nil {
		return nil, err
	}
	return date, nil
}

func setEmail(dst *string, value, label string) error {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	if _, err := mail.ParseAddress(value); err != nil {
		return BadRequest(label + " is not a valid email address")
	}
	*dst = value
	return nil
}

func setChoice(dst *string, value string, choices []string, label string) error {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	match, ok := matchChoice(value, choices)
	if !ok {
		return BadRequest(fmt.Sprintf("%s must be one of: %s", label, strings.Join(choices, ", ")))
	}
	*dst = match
	return nil
}

func setFlag(dst *bool, value *bool) {
	if value != nil {
		*dst = *value
	}
}

// applyIndividualDetails writes Section 2 onto the individual detail row.
func applyIndividualDetails(detail *models.ClientIndividualDetail, input ClientInput) error {
	setText(&detail.FullLegalName, input.FullLegalName)
	if err := setDate(&detail.DateOfBirth, input.DateOfBirth, "Date of birth"); err != nil {
		return err
	}
	setText(&detail.Nationality, input.Nationality)
	if err := setChoice(&detail.ResidencyStatus, input.ResidencyStatus, residencyStatuses, "Residency"); err != nil {
		return err
	}
	setIdentifier(&detail.KRAPIN, input.KRAPIN)
	setIdentifier(&detail.IDPassportNumber, input.IDPassportNumber)
	setText(&detail.IssuingAuthorityAndDate, input.IssuingAuthorityAndDate)
	setText(&detail.ResidentialAddress, input.ResidentialAddress)
	setText(&detail.City, input.City)
	setText(&detail.County, input.County)
	setText(&detail.MailingAddress, input.MailingAddress)
	setText(&detail.MailingCity, input.MailingCity)
	setText(&detail.MailingPostalCode, input.MailingPostalCode)
	setText(&detail.MobileNumber, input.MobileNumber)
	if err := setEmail(&detail.EmailAddress, input.EmailAddress, "Email address"); err != nil {
		return err
	}
	setText(&detail.Occupation, input.Occupation)
	setText(&detail.EmployerName, input.EmployerName)
	setText(&detail.SourceOfFunds, input.SourceOfFunds)

	if detail.FullLegalName == "" {
		return BadRequest("Full legal name is required for an individual client")
	}
	return nil
}

// applyCorporateDetails writes Section 3 onto the corporate detail row, which
// a pension scheme shares.
func applyCorporateDetails(detail *models.ClientCorporateDetail, input ClientInput, clientType string) error {
	setText(&detail.CompanyName, input.CompanyName)
	setIdentifier(&detail.RegistrationNumber, input.RegistrationNumber)
	if err := setDate(&detail.DateOfIncorporation, input.DateOfIncorporation, "Date of incorporation"); err != nil {
		return err
	}
	setText(&detail.PlaceOfIncorporation, input.PlaceOfIncorporation)
	setIdentifier(&detail.KRAPIN, input.KRAPIN)
	setText(&detail.RegisteredOfficeAddress, input.RegisteredOfficeAddress)
	setText(&detail.RegisteredOfficeCity, input.RegisteredOfficeCity)
	setText(&detail.RegisteredOfficeCounty, input.RegisteredOfficeCounty)
	setText(&detail.BusinessAddress, input.BusinessAddress)
	setText(&detail.BusinessCity, input.BusinessCity)
	setText(&detail.BusinessPostalCode, input.BusinessPostalCode)
	setText(&detail.PrimaryContactName, input.PrimaryContactName)
	setText(&detail.PrimaryContactDesignation, input.PrimaryContactDesignation)
	setText(&detail.PrimaryContactMobile, input.PrimaryContactMobile)
	if err := setEmail(&detail.PrimaryContactEmail, input.PrimaryContactEmail, "Primary contact email address"); err != nil {
		return err
	}
	setText(&detail.NatureOfBusiness, input.NatureOfBusiness)
	setText(&detail.SourceOfFunds, input.SourceOfFunds)

	if detail.CompanyName == "" {
		if clientType == ClientTypePension {
			return BadRequest("Scheme name is required for a pension client")
		}
		return BadRequest("Company name is required for a corporate client")
	}
	return nil
}

// applyAmlProfile writes the AML/CFT/CPF risk inputs onto the client's
// profile. Every field here is a fixed classification bucket, not a risk
// judgement — invalid input is refused the same way any other choice field
// on this form is, but a value simply left blank is left as it was, same as
// every other field on a PATCH.
func applyAmlProfile(aml *models.ClientAmlProfile, input ClientInput) error {
	setFlag(&aml.IsPEP, input.IsPEP)
	if err := setChoice(&aml.SourceOfFundsCategory, input.SourceOfFundsCategory,
		models.SourceOfFundsCategories, "Source of funds category"); err != nil {
		return err
	}
	if err := setChoice(&aml.ExpectedProduct, input.ExpectedProduct,
		models.ExpectedProducts, "Expected product"); err != nil {
		return err
	}
	setText(&aml.TransactionCountries, input.TransactionCountries)
	if input.ExpectedActivityAmount != nil {
		if *input.ExpectedActivityAmount < 0 {
			return BadRequest("Expected activity amount cannot be negative")
		}
		aml.ExpectedActivityAmount = *input.ExpectedActivityAmount
	}
	if err := setChoice(&aml.TransactionPattern, input.TransactionPattern,
		models.TransactionPatterns, "Transaction pattern"); err != nil {
		return err
	}
	return nil
}

// saveAmlProfileTx finds or creates the client's AML input row and writes
// whatever the save carried onto it, inside the caller's own transaction.
func saveAmlProfileTx(tx *gorm.DB, clientID string, input ClientInput) error {
	var aml models.ClientAmlProfile
	err := tx.Where("client_id = ?", clientID).First(&aml).Error
	switch {
	case errors.Is(err, gorm.ErrRecordNotFound):
		aml = models.ClientAmlProfile{ClientID: clientID}
	case err != nil:
		return err
	}
	if err := applyAmlProfile(&aml, input); err != nil {
		return err
	}
	aml.UpdatedAt = time.Now()
	return tx.Save(&aml).Error
}

// saveAmlAnswersTx writes the clerk's answers to the senior risk desk's
// questions, after checking each against the question it answers.
//
// The checking is the reason this is not a plain upsert. An answer is scored
// by its factor's own rules, so an answer those rules could never match
// would quietly score at the default rating and look like a question nobody
// asked — a SELECT is therefore held to the options the factor offers, a
// NUMBER has to be a number, and a yes/no is normalised to the TRUE/FALSE
// the rules are keyed by. Better to refuse the save than to record an
// answer that cannot be read.
func saveAmlAnswersTx(tx *gorm.DB, clientID string, answers map[string]string) error {
	if len(answers) == 0 {
		return nil
	}

	var factors []models.AmlRiskFactor
	err := tx.Preload("Rules", func(db *gorm.DB) *gorm.DB { return db.Order("sort_order") }).
		Where("active = ?", true).Find(&factors).Error
	if err != nil {
		return err
	}
	byCode := make(map[string]models.AmlRiskFactor, len(factors))
	for _, factor := range factors {
		byCode[factor.Code] = factor
	}

	now := time.Now()
	for rawCode, rawValue := range answers {
		code := strings.ToUpper(strings.TrimSpace(rawCode))
		factor, ok := byCode[code]
		if !ok {
			return BadRequest(fmt.Sprintf("%s is not a question on this form", code))
		}
		if factor.Source != models.AmlFactorCustom {
			return BadRequest(fmt.Sprintf(
				"%s is computed from a field already on the form, so it is not answered separately", factor.Name))
		}

		// A blank clears the answer rather than storing an empty one, so the
		// factor goes back to scoring at its default rating.
		if strings.TrimSpace(rawValue) == "" {
			if err := tx.Where("client_id = ? AND factor_code = ?", clientID, code).
				Delete(&models.ClientAmlAnswer{}).Error; err != nil {
				return err
			}
			continue
		}

		value, err := normaliseAmlAnswer(factor, rawValue)
		if err != nil {
			return err
		}
		answer := models.ClientAmlAnswer{
			ClientID: clientID, FactorCode: code, Value: value, UpdatedAt: now,
		}
		if err := tx.Clauses(clause.OnConflict{
			Columns:   []clause.Column{{Name: "client_id"}, {Name: "factor_code"}},
			DoUpdates: clause.AssignmentColumns([]string{"value", "updated_at"}),
		}).Create(&answer).Error; err != nil {
			return err
		}
	}
	return nil
}

// normaliseAmlAnswer puts one answer into the form its factor's rules are
// written to match, or refuses it.
func normaliseAmlAnswer(factor models.AmlRiskFactor, raw string) (string, error) {
	value := strings.TrimSpace(raw)

	switch factor.InputType {
	case models.AmlInputNumber:
		amount, err := strconv.ParseFloat(value, 64)
		if err != nil {
			return "", BadRequest(fmt.Sprintf("%q needs a number as its answer", factor.Prompt))
		}
		if amount < 0 {
			return "", BadRequest(fmt.Sprintf("The answer to %q cannot be negative", factor.Prompt))
		}
		return strconv.FormatFloat(amount, 'f', -1, 64), nil

	case models.AmlInputBoolean:
		switch strings.ToUpper(value) {
		case "TRUE", "YES", "Y", "1":
			return "TRUE", nil
		case "FALSE", "NO", "N", "0":
			return "FALSE", nil
		}
		return "", BadRequest(fmt.Sprintf("%q is a yes/no question", factor.Prompt))

	default: // SELECT
		value = strings.ToUpper(value)
		options := make([]string, 0, len(factor.Rules))
		for _, rule := range factor.Rules {
			if rule.MatchValue == "" {
				continue
			}
			options = append(options, rule.MatchValue)
			if rule.MatchValue == value {
				return value, nil
			}
		}
		if len(options) == 0 {
			return "", BadRequest(fmt.Sprintf(
				"%q has no answers to choose from yet — the senior risk officer has still to set its scoring table", factor.Prompt))
		}
		return "", BadRequest(fmt.Sprintf("The answer to %q must be one of %s",
			factor.Prompt, strings.Join(options, ", ")))
	}
}

// buildBeneficialOwners turns the directors / beneficial owners table into
// rows. Ownership is a share of the company, so no row may exceed 100% and
// the rows together may not either; a director with no shares is 0%.
func buildBeneficialOwners(corporateID string, inputs []BeneficialOwnerInput) ([]models.CorporateBeneficialOwner, error) {
	owners := make([]models.CorporateBeneficialOwner, 0, len(inputs))
	var total float64
	for i, input := range inputs {
		name := strings.TrimSpace(input.FullLegalName)
		if name == "" {
			return nil, BadRequest(fmt.Sprintf("Director/beneficial owner %d needs a full legal name", i+1))
		}
		if input.OwnershipPercentage < 0 || input.OwnershipPercentage > 100 {
			return nil, BadRequest(fmt.Sprintf("Ownership percentage for %s must be between 0 and 100", name))
		}
		total += input.OwnershipPercentage
		owners = append(owners, models.CorporateBeneficialOwner{
			OwnerID:             uuid.NewString(),
			CorporateID:         corporateID,
			FullLegalName:       name,
			Nationality:         strings.TrimSpace(input.Nationality),
			KRAPIN:              strings.TrimSpace(input.KRAPIN),
			IDPassportNumber:    strings.TrimSpace(input.IDPassportNumber),
			ResidentialAddress:  strings.TrimSpace(input.ResidentialAddress),
			OwnershipPercentage: input.OwnershipPercentage,
			IsPEP:               input.IsPEP,
		})
	}
	if total > 100.005 {
		return nil, BadRequest("Ownership percentages of the directors/beneficial owners add up to more than 100%")
	}
	return owners, nil
}

// buildObjectives turns the ticked objectives into rows. "Other" carries the
// text that specifies it; giving that text without ticking the box counts as
// ticking it, and ticking it without the text is refused.
func buildObjectives(clientID string, names []string, other string) ([]models.ClientInvestmentObjective, error) {
	other = strings.TrimSpace(other)
	seen := map[string]bool{}
	rows := make([]models.ClientInvestmentObjective, 0, len(names)+1)
	for _, name := range names {
		if strings.TrimSpace(name) == "" {
			continue
		}
		match, ok := matchChoice(name, investmentObjectives)
		if !ok {
			return nil, BadRequest(fmt.Sprintf("Investment objective %q is not on the form; choose from: %s",
				name, strings.Join(investmentObjectives, ", ")))
		}
		if seen[match] {
			continue
		}
		seen[match] = true
		rows = append(rows, models.ClientInvestmentObjective{ClientID: clientID, ObjectiveName: match})
	}
	if other != "" && !seen[ObjectiveOther] {
		rows = append(rows, models.ClientInvestmentObjective{ClientID: clientID, ObjectiveName: ObjectiveOther})
	}
	for i := range rows {
		if rows[i].ObjectiveName != ObjectiveOther {
			continue
		}
		if other == "" {
			return nil, BadRequest("Please specify the other investment objective")
		}
		rows[i].Details = other
	}
	return rows, nil
}

// bankAccountFilledIn reports whether any blank of the bank details block was
// completed, so an empty block sent by a form is the same as none.
func bankAccountFilledIn(input BankAccountInput) bool {
	return strings.TrimSpace(input.BankName) != "" || strings.TrimSpace(input.AccountName) != "" ||
		strings.TrimSpace(input.AccountNumber) != "" || strings.TrimSpace(input.SwiftBICCode) != ""
}

func buildBankAccount(clientID string, input BankAccountInput) (*models.ClientBankAccount, error) {
	if strings.TrimSpace(input.BankName) == "" || strings.TrimSpace(input.AccountNumber) == "" {
		return nil, BadRequest("Bank name and account number are required for the bank account")
	}
	return &models.ClientBankAccount{
		BankAccountID: uuid.NewString(),
		ClientID:      clientID,
		BankName:      strings.TrimSpace(input.BankName),
		AccountName:   strings.TrimSpace(input.AccountName),
		AccountNumber: strings.TrimSpace(input.AccountNumber),
		SwiftBICCode:  strings.TrimSpace(input.SwiftBICCode),
		IsPrimary:     input.IsPrimary,
	}, nil
}

// applyOnboardingProfile writes the parts every client completes — Section 4
// (bar the objectives), the Part B declaration, the Part C terms and the Part
// D bank-use block — onto the profile, then checks the signatures hold
// together: a signature needs a name, and approval needs both signatures.
func applyOnboardingProfile(profile *models.ClientProfile, input ClientInput) error {
	corporate := profile.ClientType != ClientTypeIndividual

	if err := setChoice(&profile.OnboardingSource, input.OnboardingSource, onboardingSources, "Onboarding source"); err != nil {
		return err
	}
	setText(&profile.LegacyFileReference, input.LegacyFileReference)
	if err := setDate(&profile.OriginalOnboardingDate, input.OriginalOnboardingDate, "Original onboarding date"); err != nil {
		return err
	}

	if err := applyClientOrigin(profile, input, corporate); err != nil {
		return err
	}

	if err := setChoice(&profile.RiskTolerance, input.RiskTolerance, riskLevels, "Risk tolerance"); err != nil {
		return err
	}
	if err := setChoice(&profile.InvestmentHorizon, input.InvestmentHorizon, investmentHorizons, "Investment horizon"); err != nil {
		return err
	}
	setFlag(&profile.HasPriorInvestmentExperience, input.HasPriorInvestmentExperience)
	setText(&profile.PriorInvestmentExperience, input.PriorInvestmentExperience)

	setFlag(&profile.DeclarationAccepted, input.DeclarationAccepted)
	setText(&profile.DeclarationSignatoryName, input.DeclarationSignatoryName)
	if err := setDate(&profile.DeclarationSignedOn, input.DeclarationSignedOn, "Declaration date"); err != nil {
		return err
	}
	if corporate {
		setFlag(&profile.AuthorisedSignatoryConfirmed, input.AuthorisedSignatoryConfirmed)
		setFlag(&profile.CompanySealAffixed, input.CompanySealAffixed)
	}

	setFlag(&profile.TermsAccepted, input.TermsAccepted)
	setText(&profile.TermsSignatoryName, input.TermsSignatoryName)
	// Part C is where the client consents to their data being processed and
	// screened, so signing it is what lets a screening be run at all.
	if profile.TermsAccepted && profile.ScreeningConsentAt == nil {
		now := time.Now()
		profile.ScreeningConsentAt = &now
	}
	if err := setDate(&profile.TermsSignedOn, input.TermsSignedOn, "Terms and conditions date"); err != nil {
		return err
	}

	if err := setDate(&profile.DateReceived, input.DateReceived, "Date received"); err != nil {
		return err
	}
	setText(&profile.Remarks, input.Remarks)
	// A client who has been through the process has finished it, whatever
	// their status reads now: reinstating someone suspended is an ordinary
	// operational move, and only the first approval is the process's to make.
	onboarded := profile.OnboardingStage == OnboardingActive
	if err := setChoice(&profile.OnboardingStatus, input.OnboardingStatus, onboardingStatuses, "Onboarding status"); err != nil {
		return err
	}

	if profile.DeclarationAccepted && profile.DeclarationSignatoryName == "" {
		return BadRequest("Name of the person signing the declaration is required")
	}
	if profile.TermsAccepted && profile.TermsSignatoryName == "" {
		return BadRequest("Name of the person accepting the terms and conditions is required")
	}

	// Part D approval follows Parts B and C. The check is on the status being
	// set, not the one on file, so amending some other field of a client
	// approved before signatures were recorded is not refused.
	if requested, _ := matchChoice(input.OnboardingStatus, onboardingStatuses); requested == StatusActive {
		// Approving is a decision the onboarding process makes, not a field on
		// a form: legal approves the file and finance activates it, each from
		// their own desk. Letting an edit set ACTIVE would hand whoever can
		// edit a client the power to skip both. A client already on the books
		// is unaffected — this refuses the jump, not the amendment.
		if !onboarded && !legacyOnboarding(profile) {
			return Conflict("A client is approved through the onboarding process, not by editing their file: " +
				"submit the file for screening, then legal approves it and finance activates it.")
		}
		if !profile.DeclarationAccepted || !profile.TermsAccepted {
			return BadRequest("A client can only be approved (ACTIVE) once the declaration and the terms and conditions have been accepted")
		}
		if corporate && !profile.AuthorisedSignatoryConfirmed {
			return BadRequest("A corporate client can only be approved (ACTIVE) once its signatory has confirmed they are authorised by the company")
		}
	}
	return nil
}

// applyClientOrigin settles whether the client is domestic or foreign.
//
// An individual is asked about their residency in Section 2 already, so the
// answer is taken from there rather than put to the officer a second time: a
// foreign national is a foreign client. Stating the origin outright still
// wins, which is what lets a foreign national resident in Kenya — who does
// hold a KRA PIN — be recorded as the local client they are.
//
// A corporate has no such field to read, so it is stated or left as it is.
func applyClientOrigin(profile *models.ClientProfile, input ClientInput, corporate bool) error {
	if strings.TrimSpace(input.ClientOrigin) != "" {
		return setChoice(&profile.ClientOrigin, input.ClientOrigin, clientOrigins, "Client origin")
	}

	if !corporate {
		switch residency, _ := matchChoice(input.ResidencyStatus, residencyStatuses); residency {
		case ResidencyForeignNational:
			profile.ClientOrigin = OriginForeign
		case ResidencyResident:
			profile.ClientOrigin = OriginLocal
		}
	}
	if profile.ClientOrigin == "" {
		profile.ClientOrigin = OriginLocal
	}
	return nil
}

// ForeignClient reports a client whose file cannot be held to the Kenyan
// identity documents — no KRA PIN, and no CR12 for a company registered
// somewhere else.
func ForeignClient(profile *models.ClientProfile) bool {
	return profile.ClientOrigin == OriginForeign
}

// approving reports whether the input sets the decision to approved.
func approving(input ClientInput) bool {
	requested, _ := matchChoice(input.OnboardingStatus, onboardingStatuses)
	return requested == StatusActive
}

// enforceOnboardingGate refuses to approve a new client whose file is not yet
// good enough to take on. Two things have to hold, and both are Know Your
// Investor: the KYC file scores at or above the threshold, and the compliance
// screening has been run and cleared.
//
// It runs inside the transaction that writes the approval, on what that
// transaction is about to commit, so the decision and the file it was made on
// are one and the same. A hard-copy client — approved on paper before the
// system existed — is not gated; monitoring flags their gaps.
func enforceOnboardingGate(tx *gorm.DB, clientID string) error {
	profile, err := loadClient(tx, clientID)
	if err != nil {
		return err
	}
	if profile.OnboardingSource == OnboardingSourceHardCopy {
		return nil
	}

	// An approved override is the sanctioned way past a file that is not yet
	// complete: justified, with the residual risk accepted, signed off by
	// someone other than the requester and in date. It carries both the KYC
	// score and a screening still outstanding — but never a screening that
	// came back against the client.
	//
	// The operator flag stands in for an override across every client at
	// once, on the same terms: it still runs into adverseScreening below,
	// which no override — standing or flagged — ever passes.
	exception, err := activeException(clientID)
	if err != nil {
		return err
	}
	override := hasApprovedException(exception) || riskGatesDisabled()

	if assessment := AssessKyc(profile, time.Now()); !assessment.MeetsThreshold && !override {
		return kycGateError(assessment)
	}

	// The compliance screening is recorded against a client and read on their
	// file, but it is no longer a step of the onboarding chain — clerk, risk,
	// legal — and so does not hold an approval up. The one thing it still
	// does is stop a client it came back against: a confirmed sanctions match
	// is an obligation in its own right, not a stage of a workflow, and no
	// override has ever passed it.
	if adverseScreening(profile, complianceSummaryFor(profile)) {
		return BadRequest("Compliance screening returned against this client — they cannot be approved, and there is no override")
	}
	return nil
}

// complianceSummaryFor reads where a client's screening stands, for the one
// check above that still cares.
func complianceSummaryFor(profile *models.ClientProfile) ComplianceSummary {
	summary := &Eligibility{}
	if err := fillComplianceSummary(summary, profile, time.Now()); err != nil {
		slog.Error("Could not read the screening when approving a client",
			"client", profile.ClientID, "error", err)
		return ComplianceSummary{}
	}
	return summary.Compliance
}

// adverseScreening reports a screening that came back against the client:
// RED, declined by the reviewer, or a rating of prohibited. No override
// reaches one of these — an override is for a file that is incomplete, not
// for a client the screening has found something on.
//
// These are the same conditions the portfolio gate refuses outright, checked
// here too so the two gates cannot disagree: a client the portfolio gate will
// never pass must not be approvable in the first place.
func adverseScreening(profile *models.ClientProfile, summary ComplianceSummary) bool {
	return summary.Outcome == models.OutcomeRed ||
		summary.Decision == models.DecisionDeclined ||
		summary.Rating == RatingProhibited ||
		profile.ComplianceRiskRating == RatingProhibited ||
		profile.OverallRiskRating == RatingProhibited
}

// enforceScreeningGate refuses to approve a client who has not been screened
// and cleared. A client is screened before they are taken on, not after:
// sanctions, PEP and adverse-media exposure is part of knowing the investor,
// and an unscreened client is one the firm cannot say it knows.
//
// The case itself is run in the provider portal; this reads what the officer
// recorded, through the same summary the portfolio gate uses, so the two can
// never disagree about what "cleared" means.
//
// An approved override carries a screening that is merely outstanding, on the
// firm's own recorded decision to accept that risk. It does not carry one that
// came back RED or was declined: that is not an incomplete file but an adverse
// finding, and nothing overrides it.
func enforceScreeningGate(profile *models.ClientProfile, override bool) error {
	summary := &Eligibility{}
	if err := fillComplianceSummary(summary, profile, time.Now()); err != nil {
		return err
	}
	if override && !adverseScreening(profile, summary.Compliance) {
		return nil
	}
	return screeningGateError(summary.Compliance)
}

// screeningGateError is the refusal an unscreened client draws, or nil when
// the screening on file is good enough to take them on.
func screeningGateError(summary ComplianceSummary) error {
	switch {
	case summary.Met:
		return nil
	case summary.State == "NONE":
		return BadRequest("This client has not been screened. Run the sanctions, PEP and adverse-media " +
			"case in the screening portal, record it here and clear it, then approve.")
	case summary.Outcome == models.OutcomeRed || summary.Decision == models.DecisionDeclined:
		return BadRequest("Compliance screening returned RED — this client cannot be approved, and there is no override")
	default:
		return BadRequest(complianceReason(summary) + "; a client is approved only once their screening is cleared")
	}
}

// onboardingConflict turns a unique-index violation into a 409 naming the
// identifier that clashed, and passes every other error through.
func onboardingConflict(err error) error {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23505" {
		return err
	}
	switch {
	case strings.Contains(pgErr.ConstraintName, "kra_pin"):
		return Conflict("A client with this KRA PIN already exists")
	case strings.Contains(pgErr.ConstraintName, "id_passport_number"):
		return Conflict("A client with this ID/passport number already exists")
	case strings.Contains(pgErr.ConstraintName, "registration_number"):
		return Conflict("A client with this registration number already exists")
	}
	return Conflict("A client with these details already exists")
}

// CreateClient writes the onboarding form in one transaction — the master
// profile, its type-specific disclosures, directors, objectives and bank
// account — so a client can never exist without its disclosures.
func CreateClient(actor *models.User, input ClientInput) (*models.ClientProfile, error) {
	clientType := strings.ToUpper(strings.TrimSpace(input.ClientType))
	if !validClientTypes[clientType] {
		return nil, BadRequest("Client type must be INDIVIDUAL, CORPORATE or PENSION")
	}

	profile := models.ClientProfile{
		ClientID:         uuid.NewString(),
		ClientType:       clientType,
		OnboardingSource: OnboardingSourceNew,
		RiskTolerance:    RiskModerate,
		OnboardingStatus: StatusPending,
		OnboardingStage:  OnboardingCapture,
		ClientOrigin:     OriginLocal,
		AccountOfficerID: actor.ID,
	}
	if err := applyOnboardingProfile(&profile, input); err != nil {
		return nil, err
	}

	var (
		individual *models.ClientIndividualDetail
		corporate  *models.ClientCorporateDetail
		owners     []models.CorporateBeneficialOwner
		err        error
	)
	if clientType == ClientTypeIndividual {
		individual = &models.ClientIndividualDetail{DetailID: uuid.NewString(), ClientID: profile.ClientID}
		if err := applyIndividualDetails(individual, input); err != nil {
			return nil, err
		}
	} else {
		corporate = &models.ClientCorporateDetail{CorporateID: uuid.NewString(), ClientID: profile.ClientID}
		if err := applyCorporateDetails(corporate, input, clientType); err != nil {
			return nil, err
		}
		if owners, err = buildBeneficialOwners(corporate.CorporateID, input.BeneficialOwners); err != nil {
			return nil, err
		}
	}

	objectives, err := buildObjectives(profile.ClientID, input.Objectives, input.OtherObjective)
	if err != nil {
		return nil, err
	}

	var bankAccount *models.ClientBankAccount
	if input.BankAccount != nil && bankAccountFilledIn(*input.BankAccount) {
		if bankAccount, err = buildBankAccount(profile.ClientID, *input.BankAccount); err != nil {
			return nil, err
		}
		bankAccount.IsPrimary = true // the account on the form is the one disbursements go to
	}

	aml := models.ClientAmlProfile{ClientID: profile.ClientID}
	if err := applyAmlProfile(&aml, input); err != nil {
		return nil, err
	}

	err = DB.Transaction(func(tx *gorm.DB) error {
		number, err := nextClientNumber(tx)
		if err != nil {
			return err
		}
		profile.ClientNumber = number
		if err := tx.Omit(clause.Associations).Create(&profile).Error; err != nil {
			return err
		}
		if individual != nil {
			if err := tx.Create(individual).Error; err != nil {
				return err
			}
			profile.IndividualDetails = individual
		}
		if corporate != nil {
			if err := tx.Omit(clause.Associations).Create(corporate).Error; err != nil {
				return err
			}
			if len(owners) > 0 {
				if err := tx.Create(&owners).Error; err != nil {
					return err
				}
				corporate.BeneficialOwners = owners
			}
			profile.CorporateDetails = corporate
		}
		if len(objectives) > 0 {
			if err := tx.Create(&objectives).Error; err != nil {
				return err
			}
		}
		if bankAccount != nil {
			if err := tx.Create(bankAccount).Error; err != nil {
				return err
			}
		}
		aml.UpdatedAt = time.Now()
		if err := tx.Create(&aml).Error; err != nil {
			return err
		}
		if err := saveAmlAnswersTx(tx, profile.ClientID, input.AmlAnswers); err != nil {
			return err
		}
		// Onboarding at CAPTURE, which it always is for a client just
		// created, is exactly when this should compute: the clerk has just
		// finished (or is still filling in) the file the assessment reads.
		if _, err := recomputeAmlAssessmentTx(tx, actor, &profile); err != nil {
			return err
		}
		if approving(input) {
			return enforceOnboardingGate(tx, profile.ClientID)
		}
		return nil
	})
	if err != nil {
		return nil, onboardingConflict(err)
	}

	return GetClient(profile.ClientID)
}

// UpdateClient amends any part of the form after onboarding. Fields left out
// keep their value; the beneficial owners and objectives lists are replaced
// when sent. The client type is fixed, and bank accounts have their own route.
func UpdateClient(actor *models.User, clientID string, input ClientInput) (*models.ClientProfile, error) {
	var profile models.ClientProfile
	if err := DB.Where("client_id = ?", clientID).First(&profile).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("Client not found")
		}
		return nil, err
	}
	if requested := strings.ToUpper(strings.TrimSpace(input.ClientType)); requested != "" && requested != profile.ClientType {
		return nil, BadRequest("Client type cannot be changed after onboarding")
	}
	if err := applyOnboardingProfile(&profile, input); err != nil {
		return nil, err
	}

	// Objectives are validated before anything is written, so a mistyped box
	// cannot leave the profile amended and the objectives untouched.
	var objectives []models.ClientInvestmentObjective
	replaceObjectives := input.Objectives != nil || strings.TrimSpace(input.OtherObjective) != ""
	if replaceObjectives {
		var err error
		if objectives, err = buildObjectives(clientID, input.Objectives, input.OtherObjective); err != nil {
			return nil, err
		}
	}

	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Omit(clause.Associations).Save(&profile).Error; err != nil {
			return err
		}
		if replaceObjectives {
			if err := tx.Where("client_id = ?", clientID).
				Delete(&models.ClientInvestmentObjective{}).Error; err != nil {
				return err
			}
			if len(objectives) > 0 {
				if err := tx.Create(&objectives).Error; err != nil {
					return err
				}
			}
		}

		if profile.ClientType == ClientTypeIndividual {
			var detail models.ClientIndividualDetail
			err := tx.Where("client_id = ?", clientID).First(&detail).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				detail = models.ClientIndividualDetail{DetailID: uuid.NewString(), ClientID: clientID}
			} else if err != nil {
				return err
			}
			if err := applyIndividualDetails(&detail, input); err != nil {
				return err
			}
			// Emptying comes last, so a field named in `clear` wins over the
			// blank that would otherwise have kept it.
			if err := applyClears(&profile, &detail, input.Clear); err != nil {
				return err
			}
			if len(input.Clear) > 0 {
				if err := tx.Omit(clause.Associations).Save(&profile).Error; err != nil {
					return err
				}
			}
			if err := tx.Save(&detail).Error; err != nil {
				return err
			}
			profile.IndividualDetails = &detail
			if err := saveAmlProfileTx(tx, clientID, input); err != nil {
				return err
			}
			if err := saveAmlAnswersTx(tx, clientID, input.AmlAnswers); err != nil {
				return err
			}
			if _, err := recomputeAmlAssessmentTx(tx, actor, &profile); err != nil {
				return err
			}
			if approving(input) {
				return enforceOnboardingGate(tx, clientID)
			}
			return nil
		}

		var detail models.ClientCorporateDetail
		err := tx.Where("client_id = ?", clientID).First(&detail).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			detail = models.ClientCorporateDetail{CorporateID: uuid.NewString(), ClientID: clientID}
		} else if err != nil {
			return err
		}
		if err := applyCorporateDetails(&detail, input, profile.ClientType); err != nil {
			return err
		}
		if err := applyClears(&profile, &detail, input.Clear); err != nil {
			return err
		}
		if len(input.Clear) > 0 {
			if err := tx.Omit(clause.Associations).Save(&profile).Error; err != nil {
				return err
			}
		}
		if err := tx.Omit(clause.Associations).Save(&detail).Error; err != nil {
			return err
		}
		if input.BeneficialOwners != nil {
			owners, err := buildBeneficialOwners(detail.CorporateID, input.BeneficialOwners)
			if err != nil {
				return err
			}
			if err := tx.Where("corporate_id = ?", detail.CorporateID).
				Delete(&models.CorporateBeneficialOwner{}).Error; err != nil {
				return err
			}
			if len(owners) > 0 {
				if err := tx.Create(&owners).Error; err != nil {
					return err
				}
			}
			detail.BeneficialOwners = owners
		} else if err := tx.Where("corporate_id = ?", detail.CorporateID).
			Find(&detail.BeneficialOwners).Error; err != nil {
			// Owners were not touched this save; loaded as they stand so the
			// Political Exposure factor still sees all of them, not just
			// whichever ones happened to be in memory.
			return err
		}
		profile.CorporateDetails = &detail
		if err := saveAmlProfileTx(tx, clientID, input); err != nil {
			return err
		}
		if err := saveAmlAnswersTx(tx, clientID, input.AmlAnswers); err != nil {
			return err
		}
		if _, err := recomputeAmlAssessmentTx(tx, actor, &profile); err != nil {
			return err
		}
		if approving(input) {
			return enforceOnboardingGate(tx, clientID)
		}
		return nil
	})
	if err != nil {
		return nil, onboardingConflict(err)
	}

	return GetClient(clientID)
}

func AddBankAccount(clientID string, input BankAccountInput) (*models.ClientBankAccount, error) {
	if _, err := GetClient(clientID); err != nil {
		return nil, err
	}
	account, err := buildBankAccount(clientID, input)
	if err != nil {
		return nil, err
	}
	if err := DB.Create(account).Error; err != nil {
		return nil, err
	}
	return account, nil
}

// DocumentInput records a checklist document whose copy is held elsewhere,
// by link. A copy to be kept in the document store is uploaded instead — see
// UploadKycDocument.
type DocumentInput struct {
	DocumentType string `json:"document_type"`
	Description  string `json:"description"`
	DocumentURL  string `json:"document_url"`
	ExpiresAt    string `json:"expires_at"` // YYYY-MM-DD; blank for a document that does not expire
}

func AddDocument(clientID string, input DocumentInput) (*models.KycDocumentChecklist, error) {
	profile, err := getClientProfile(clientID)
	if err != nil {
		return nil, err
	}
	documentType, err := matchKycDocumentType(profile.ClientType, profile.ClientOrigin, input.DocumentType)
	if err != nil {
		return nil, err
	}
	description := strings.TrimSpace(input.Description)
	if documentType == KycDocOther && description == "" {
		return nil, BadRequest("Say what the document is when the type is Other")
	}
	expiresAt, err := optionalDate(input.ExpiresAt)
	if err != nil {
		return nil, err
	}

	document := models.KycDocumentChecklist{
		ChecklistID:  uuid.NewString(),
		ClientID:     clientID,
		DocumentType: documentType,
		Description:  description,
		DocumentURL:  strings.TrimSpace(input.DocumentURL),
		ExpiresAt:    expiresAt,
	}
	if err := DB.Create(&document).Error; err != nil {
		return nil, err
	}
	return &document, nil
}

// VerifyDocument records who signed off a KYC item and when.
func VerifyDocument(actor *models.User, clientID, checklistID string) (*models.KycDocumentChecklist, error) {
	var document models.KycDocumentChecklist
	err := DB.Where("checklist_id = ? AND client_id = ?", checklistID, clientID).First(&document).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("Document not found for this client")
		}
		return nil, err
	}

	if document.IsVerified {
		return nil, Conflict("Document is already verified")
	}

	now := time.Now()
	document.IsVerified = true
	document.VerifiedBy = &actor.ID
	document.VerifiedAt = &now

	if err := DB.Save(&document).Error; err != nil {
		return nil, err
	}
	return &document, nil
}

// SetObjectives replaces the client's ticked investment objectives; other is
// the text behind "Other (please specify)".
func SetObjectives(clientID string, names []string, other string) ([]models.ClientInvestmentObjective, error) {
	if _, err := GetClient(clientID); err != nil {
		return nil, err
	}
	objectives, err := buildObjectives(clientID, names, other)
	if err != nil {
		return nil, err
	}

	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("client_id = ?", clientID).
			Delete(&models.ClientInvestmentObjective{}).Error; err != nil {
			return err
		}
		if len(objectives) == 0 {
			return nil
		}
		return tx.Create(&objectives).Error
	})
	if err != nil {
		return nil, err
	}

	var saved []models.ClientInvestmentObjective
	if err := DB.Where("client_id = ?", clientID).Order("objective_name").Find(&saved).Error; err != nil {
		return nil, err
	}
	return saved, nil
}

func clientDisplayName(profile models.ClientProfile) string {
	if profile.IndividualDetails != nil && profile.IndividualDetails.FullLegalName != "" {
		return profile.IndividualDetails.FullLegalName
	}
	if profile.CorporateDetails != nil && profile.CorporateDetails.CompanyName != "" {
		return profile.CorporateDetails.CompanyName
	}
	return "Unnamed client"
}
