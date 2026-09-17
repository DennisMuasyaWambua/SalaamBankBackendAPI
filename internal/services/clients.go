package services

import (
	"errors"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Client types the register accepts. A pension scheme is an institution like
// a company — it has a registered name, a registration number and a PIN — so
// it keeps its disclosures on the corporate detail row rather than a third
// table that would repeat the same columns.
const (
	ClientTypeIndividual = "INDIVIDUAL"
	ClientTypeCorporate  = "CORPORATE"
	ClientTypePension    = "PENSION"
)

var (
	validClientTypes = map[string]bool{
		ClientTypeIndividual: true,
		ClientTypeCorporate:  true,
		ClientTypePension:    true,
	}
	validRiskLevels = map[string]bool{"Conservative": true, "Moderate": true, "Aggressive": true}
	validStatuses   = map[string]bool{"PENDING": true, "ACTIVE": true, "SUSPENDED": true, "REJECTED": true}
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
}

type ClientFilters struct {
	ClientType string
	Status     string
}

type portfolioRollup struct {
	ClientID string  `gorm:"column:client_id"`
	Count    int64   `gorm:"column:portfolio_count"`
	AUM      float64 `gorm:"column:total_aum"`
}

type documentRollup struct {
	ClientID string `gorm:"column:client_id"`
	Total    int64  `gorm:"column:total"`
	Verified int64  `gorm:"column:verified"`
}

// ListClients returns every client profile with its derived portfolio and KYC
// figures, aggregated in two grouped queries rather than per row.
func ListClients(filters ClientFilters) ([]ClientSummary, error) {
	query := DB.Preload("IndividualDetails").
		Preload("CorporateDetails").
		Preload("AccountOfficer")

	if filters.ClientType != "" {
		query = query.Where("client_type = ?", strings.ToUpper(filters.ClientType))
	}
	if filters.Status != "" {
		query = query.Where("onboarding_status = ?", strings.ToUpper(filters.Status))
	}

	var profiles []models.ClientProfile
	if err := query.Order("created_at DESC").Find(&profiles).Error; err != nil {
		return nil, err
	}

	var portfolioRows []portfolioRollup
	if err := DB.Model(&models.Portfolio{}).
		Select("client_id, COUNT(*) AS portfolio_count, COALESCE(SUM(aum), 0) AS total_aum").
		Group("client_id").
		Scan(&portfolioRows).Error; err != nil {
		return nil, err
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

	summaries := make([]ClientSummary, 0, len(profiles))
	for _, profile := range profiles {
		portfolios := portfoliosByClient[profile.ClientID]
		documents := documentsByClient[profile.ClientID]

		summaries = append(summaries, ClientSummary{
			ClientProfile:     profile,
			ClientName:        clientDisplayName(profile),
			PortfolioCount:    portfolios.Count,
			AUM:               portfolios.AUM,
			DocumentsTotal:    documents.Total,
			DocumentsVerified: documents.Verified,
		})
	}

	return summaries, nil
}

// GetClient returns one profile with every related record the ERD hangs off it.
func GetClient(clientID string) (*models.ClientProfile, error) {
	var profile models.ClientProfile
	err := DB.Preload("IndividualDetails").
		Preload("CorporateDetails.BeneficialOwners").
		Preload("BankAccounts").
		Preload("Documents").
		Preload("InvestmentGoals").
		Preload("AccountOfficer").
		Preload("PortalUser").
		Where("client_id = ?", clientID).
		First(&profile).Error

	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("Client not found")
		}
		return nil, err
	}
	return &profile, nil
}

type CreateClientInput struct {
	ClientType       string `json:"client_type"`
	RiskTolerance    string `json:"risk_tolerance"`
	OnboardingStatus string `json:"onboarding_status"`

	// Individual disclosures
	FullLegalName    string `json:"full_legal_name"`
	IDPassportNumber string `json:"id_passport_number"`
	DateOfBirth      string `json:"date_of_birth"`
	Nationality      string `json:"nationality"`

	// Corporate and pension disclosures. For a pension scheme CompanyName is
	// the scheme's registered name and RegistrationNumber its RBA
	// registration number.
	CompanyName         string `json:"company_name"`
	RegistrationNumber  string `json:"registration_number"`
	DateOfIncorporation string `json:"date_of_incorporation"`

	KRAPIN     string   `json:"kra_pin"`
	Objectives []string `json:"objectives"`
}

// optionalDate turns a possibly blank YYYY-MM-DD string into a nullable value,
// since a date column cannot take an empty string.
func optionalDate(value string) (*string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil, nil
	}
	if _, err := time.Parse("2006-01-02", value); err != nil {
		return nil, BadRequest("Dates must be formatted YYYY-MM-DD")
	}
	return &value, nil
}

// CreateClient writes the master profile and its type-specific detail row in
// one transaction, so a client can never exist without its disclosures.
func CreateClient(actor *models.User, input CreateClientInput) (*models.ClientProfile, error) {
	clientType := strings.ToUpper(strings.TrimSpace(input.ClientType))
	if !validClientTypes[clientType] {
		return nil, BadRequest("Client type must be INDIVIDUAL, CORPORATE or PENSION")
	}

	risk := strings.TrimSpace(input.RiskTolerance)
	if risk == "" {
		risk = "Moderate"
	}
	if !validRiskLevels[risk] {
		return nil, BadRequest("Risk tolerance must be Conservative, Moderate or Aggressive")
	}

	status := strings.ToUpper(strings.TrimSpace(input.OnboardingStatus))
	if status == "" {
		status = "PENDING"
	}
	if !validStatuses[status] {
		return nil, BadRequest("Onboarding status is not recognised")
	}

	switch clientType {
	case ClientTypeIndividual:
		if strings.TrimSpace(input.FullLegalName) == "" {
			return nil, BadRequest("Full legal name is required for an individual client")
		}
	case ClientTypeCorporate:
		if strings.TrimSpace(input.CompanyName) == "" {
			return nil, BadRequest("Company name is required for a corporate client")
		}
	case ClientTypePension:
		if strings.TrimSpace(input.CompanyName) == "" {
			return nil, BadRequest("Scheme name is required for a pension client")
		}
	}

	dateOfBirth, err := optionalDate(input.DateOfBirth)
	if err != nil {
		return nil, err
	}
	dateOfIncorporation, err := optionalDate(input.DateOfIncorporation)
	if err != nil {
		return nil, err
	}

	profile := models.ClientProfile{
		ClientID:         uuid.NewString(),
		ClientType:       clientType,
		RiskTolerance:    risk,
		OnboardingStatus: status,
		AccountOfficerID: actor.ID,
	}

	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(&profile).Error; err != nil {
			return err
		}

		if clientType == ClientTypeIndividual {
			detail := models.ClientIndividualDetail{
				DetailID:         uuid.NewString(),
				ClientID:         profile.ClientID,
				FullLegalName:    strings.TrimSpace(input.FullLegalName),
				IDPassportNumber: strings.TrimSpace(input.IDPassportNumber),
				DateOfBirth:      dateOfBirth,
				Nationality:      strings.TrimSpace(input.Nationality),
				KRAPIN:           strings.TrimSpace(input.KRAPIN),
			}
			if err := tx.Create(&detail).Error; err != nil {
				return err
			}
		} else {
			detail := models.ClientCorporateDetail{
				CorporateID:         uuid.NewString(),
				ClientID:            profile.ClientID,
				CompanyName:         strings.TrimSpace(input.CompanyName),
				RegistrationNumber:  strings.TrimSpace(input.RegistrationNumber),
				DateOfIncorporation: dateOfIncorporation,
				KRAPIN:              strings.TrimSpace(input.KRAPIN),
			}
			if err := tx.Create(&detail).Error; err != nil {
				return err
			}
		}

		for _, objective := range input.Objectives {
			objective = strings.TrimSpace(objective)
			if objective == "" {
				continue
			}
			goal := models.ClientInvestmentObjective{
				ClientID:      profile.ClientID,
				ObjectiveName: objective,
			}
			if err := tx.Create(&goal).Error; err != nil {
				return err
			}
		}

		return nil
	})
	if err != nil {
		return nil, err
	}

	return GetClient(profile.ClientID)
}

type UpdateClientInput struct {
	RiskTolerance    string `json:"risk_tolerance"`
	OnboardingStatus string `json:"onboarding_status"`
}

func UpdateClient(clientID string, input UpdateClientInput) (*models.ClientProfile, error) {
	profile, err := GetClient(clientID)
	if err != nil {
		return nil, err
	}

	updates := map[string]any{}
	if risk := strings.TrimSpace(input.RiskTolerance); risk != "" {
		if !validRiskLevels[risk] {
			return nil, BadRequest("Risk tolerance is not recognised")
		}
		updates["risk_tolerance"] = risk
	}
	if status := strings.ToUpper(strings.TrimSpace(input.OnboardingStatus)); status != "" {
		if !validStatuses[status] {
			return nil, BadRequest("Onboarding status is not recognised")
		}
		updates["onboarding_status"] = status
	}
	if len(updates) == 0 {
		return profile, nil
	}

	if err := DB.Model(&models.ClientProfile{}).
		Where("client_id = ?", clientID).
		Updates(updates).Error; err != nil {
		return nil, err
	}

	return GetClient(clientID)
}

type BankAccountInput struct {
	BankName      string `json:"bank_name"`
	AccountName   string `json:"account_name"`
	AccountNumber string `json:"account_number"`
	SwiftBICCode  string `json:"swift_bic_code"`
	IsPrimary     bool   `json:"is_primary"`
}

func AddBankAccount(clientID string, input BankAccountInput) (*models.ClientBankAccount, error) {
	if _, err := GetClient(clientID); err != nil {
		return nil, err
	}
	if strings.TrimSpace(input.BankName) == "" || strings.TrimSpace(input.AccountNumber) == "" {
		return nil, BadRequest("Bank name and account number are required")
	}

	account := models.ClientBankAccount{
		BankAccountID: uuid.NewString(),
		ClientID:      clientID,
		BankName:      strings.TrimSpace(input.BankName),
		AccountName:   strings.TrimSpace(input.AccountName),
		AccountNumber: strings.TrimSpace(input.AccountNumber),
		SwiftBICCode:  strings.TrimSpace(input.SwiftBICCode),
		IsPrimary:     input.IsPrimary,
	}
	if err := DB.Create(&account).Error; err != nil {
		return nil, err
	}
	return &account, nil
}

type DocumentInput struct {
	DocumentType string `json:"document_type"`
	DocumentURL  string `json:"document_url"`
}

func AddDocument(clientID string, input DocumentInput) (*models.KycDocumentChecklist, error) {
	if _, err := GetClient(clientID); err != nil {
		return nil, err
	}
	if strings.TrimSpace(input.DocumentType) == "" {
		return nil, BadRequest("Document type is required")
	}

	document := models.KycDocumentChecklist{
		ChecklistID:  uuid.NewString(),
		ClientID:     clientID,
		DocumentType: strings.TrimSpace(input.DocumentType),
		DocumentURL:  strings.TrimSpace(input.DocumentURL),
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

// SetObjectives replaces the client's investment objectives.
func SetObjectives(clientID string, names []string) ([]models.ClientInvestmentObjective, error) {
	if _, err := GetClient(clientID); err != nil {
		return nil, err
	}

	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("client_id = ?", clientID).
			Delete(&models.ClientInvestmentObjective{}).Error; err != nil {
			return err
		}
		for _, name := range names {
			name = strings.TrimSpace(name)
			if name == "" {
				continue
			}
			goal := models.ClientInvestmentObjective{ClientID: clientID, ObjectiveName: name}
			if err := tx.Create(&goal).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	var objectives []models.ClientInvestmentObjective
	if err := DB.Where("client_id = ?", clientID).Find(&objectives).Error; err != nil {
		return nil, err
	}
	return objectives, nil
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
