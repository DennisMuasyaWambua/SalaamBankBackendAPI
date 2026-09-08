package models

import (
	"time"

)

// Role model representing system roles (e.g., Admin, Portfolio Manager, Shariah Auditor)
type Role struct {
	ID          int64           `gorm:"primaryKey;autoIncrement" json:"id"`
	Name        string          `gorm:"size:100;unique;not null" json:"name"`
	Description string          `gorm:"type:text" json:"description"`
	CreatedAt   *time.Time      `json:"created_at"`
	UpdatedAt   *time.Time      `json:"updated_at"`
	
	// Relations
	Users       []User          `gorm:"foreignKey:RoleID" json:"users,omitempty"`
	Permissions []Permission    `gorm:"many2many:role_permissions;" json:"permissions,omitempty"`
}

// Permission model representing granular access tokens
type Permission struct {
	ID        int64      `gorm:"primaryKey;autoIncrement" json:"id"`
	Name      string     `gorm:"size:150;unique;not null" json:"name"`
	CreatedAt *time.Time `json:"created_at"`
	UpdatedAt *time.Time `json:"updated_at"`
	
	// Relations
	Roles     []Role     `gorm:"many2many:role_permissions;" json:"roles,omitempty"`
}

// User model (Enforces single-role rule via RoleID)
type User struct {
	ID        int64      `gorm:"primaryKey;autoIncrement" json:"id"`
	RoleID    int64      `gorm:"not null" json:"role_id"`
	Role      Role       `gorm:"foreignKey:RoleID" json:"role"`
	Name      string     `gorm:"size:255;not null" json:"name"`
	Email     string     `gorm:"size:255;unique;not null" json:"email"`
	Password  string     `gorm:"size:255;not null" json:"-"` // Hidden from JSON responses
	CreatedAt *time.Time `json:"created_at"`
	UpdatedAt *time.Time `json:"updated_at"`

	// Relations
	ManagedClients []ClientProfile `gorm:"foreignKey:AccountOfficerID" json:"managed_clients,omitempty"`
}

// ClientProfile master table for Individual and Corporate onboarding/KYC
type ClientProfile struct {
	ClientID         string     `gorm:"type:char(36);primaryKey" json:"client_id"`
	UserID           *int64     `gorm:"unique" json:"user_id"` // Nullable: Links client to portal login user
	PortalUser       *User      `gorm:"foreignKey:UserID" json:"portal_user,omitempty"`
	ClientType       string     `gorm:"size:20;not null" json:"client_type"`       // 'INDIVIDUAL' or 'CORPORATE'
	OnboardingStatus string     `gorm:"size:20;default:'PENDING'" json:"onboarding_status"`
	RiskTolerance    string     `gorm:"size:50" json:"risk_tolerance"`           // 'Conservative', 'Moderate', 'Aggressive'
	AccountOfficerID int64      `json:"account_officer_id"`                      // Internal staff managing the client
	AccountOfficer   User       `gorm:"foreignKey:AccountOfficerID" json:"account_officer,omitempty"`
	CreatedAt        time.Time  `json:"created_at"`
	UpdatedAt        time.Time  `json:"updated_at"`

	// Sub-relations
	IndividualDetails *ClientIndividualDetail   `gorm:"foreignKey:ClientID" json:"individual_details,omitempty"`
	CorporateDetails  *ClientCorporateDetail    `gorm:"foreignKey:ClientID" json:"corporate_details,omitempty"`
	BankAccounts      []ClientBankAccount       `gorm:"foreignKey:ClientID" json:"bank_accounts,omitempty"`
	Documents         []KycDocumentChecklist    `gorm:"foreignKey:ClientID" json:"documents,omitempty"`
	InvestmentGoals   []ClientInvestmentObjective `gorm:"foreignKey:ClientID" json:"investment_goals,omitempty"`
}

// ClientIndividualDetail for individual client disclosures
type ClientIndividualDetail struct {
	DetailID                string `gorm:"type:char(36);primaryKey" json:"detail_id"`
	ClientID                string `gorm:"type:char(36);unique;not null" json:"client_id"`
	FullLegalName           string `gorm:"size:255;not null" json:"full_legal_name"`
	DateOfBirth             string `gorm:"type:date" json:"date_of_birth"`
	Nationality             string `gorm:"size:100" json:"nationality"`
	KRAPIN                  string `gorm:"size:50;unique" json:"kra_pin"`
	IDPassportNumber        string `gorm:"size:50;unique" json:"id_passport_number"`
	IssuingAuthorityAndDate string `gorm:"size:255" json:"issuing_authority_and_date"`
	ResidentialAddress      string `gorm:"type:text" json:"residential_address"`
	City                    string `gorm:"size:100" json:"city"`
	County                  string `gorm:"size:100" json:"county"`
	MobileNumber            string `gorm:"size:50" json:"mobile_number"`
	EmailAddress            string `gorm:"size:255" json:"email_address"`
	Occupation              string `gorm:"size:150" json:"occupation"`
	EmployerName            string `gorm:"size:150" json:"employer_name"`
}

// ClientCorporateDetail for corporate client disclosures
type ClientCorporateDetail struct {
	CorporateID             string                   `gorm:"type:char(36);primaryKey" json:"corporate_id"`
	ClientID                string                   `gorm:"type:char(36);unique;not null" json:"client_id"`
	CompanyName             string                   `gorm:"size:255;not null" json:"company_name"`
	RegistrationNumber      string                   `gorm:"size:100;unique" json:"registration_number"`
	DateOfIncorporation     string                   `gorm:"type:date" json:"date_of_incorporation"`
	PlaceOfIncorporation    string                   `gorm:"size:100" json:"place_of_incorporation"`
	KRAPIN                  string                   `gorm:"size:50;unique" json:"kra_pin"`
	RegisteredOfficeAddress string                   `gorm:"type:text" json:"registered_office_address"`
	PrimaryContactName      string                   `gorm:"size:255" json:"primary_contact_name"`
	PrimaryContactMobile    string                   `gorm:"size:50" json:"primary_contact_mobile"`
	PrimaryContactEmail     string                   `gorm:"size:255" json:"primary_contact_email"`
	NatureOfBusiness        string                   `gorm:"size:255" json:"nature_of_business"`
	
	// Relations
	BeneficialOwners        []CorporateBeneficialOwner `gorm:"foreignKey:CorporateID" json:"beneficial_owners,omitempty"`
}

// CorporateBeneficialOwner for directors and owners
type CorporateBeneficialOwner struct {
	OwnerID              string  `gorm:"type:char(36);primaryKey" json:"owner_id"`
	CorporateID          string  `gorm:"type:char(36);not null" json:"corporate_id"`
	FullLegalName        string  `gorm:"size:255;not null" json:"full_legal_name"`
	Nationality          string  `gorm:"size:100" json:"nationality"`
	KRAPIN               string  `gorm:"size:50" json:"kra_pin"`
	IDPassportNumber     string  `gorm:"size:50" json:"id_passport_number"`
	ResidentialAddress   string  `gorm:"type:text" json:"residential_address"`
	OwnershipPercentage  float64 `gorm:"type:decimal(5,2)" json:"ownership_percentage"`
}

// ClientBankAccount for fund transfers/disbursements
type ClientBankAccount struct {
	BankAccountID string `gorm:"type:char(36);primaryKey" json:"bank_account_id"`
	ClientID      string `gorm:"type:char(36);not null" json:"client_id"`
	BankName      string `gorm:"size:150;not null" json:"bank_name"`
	AccountName   string `gorm:"size:255;not null" json:"account_name"`
	AccountNumber string `gorm:"size:100;not null" json:"account_number"`
	SwiftBICCode  string `gorm:"size:50" json:"swift_bic_code"`
	IsPrimary     bool   `gorm:"default:true" json:"is_primary"`
}

// KycDocumentChecklist tracks compliance checklist items
type KycDocumentChecklist struct {
	ChecklistID  string     `gorm:"type:char(36);primaryKey" json:"checklist_id"`
	ClientID     string     `gorm:"type:char(36);not null" json:"client_id"`
	DocumentType string     `gorm:"size:100;not null" json:"document_type"` // e.g., 'National ID', 'KRA PIN'
	DocumentURL  string     `gorm:"size:500" json:"document_url"`
	IsVerified   bool       `gorm:"default:false" json:"is_verified"`
	VerifiedBy   *int64     `json:"verified_by"`
	VerifiedAt   *time.Time `json:"verified_at"`
}

// ClientInvestmentObjective handles multi-select risk goals
type ClientInvestmentObjective struct {
	ClientID      string `gorm:"type:char(36);primaryKey" json:"client_id"`
	ObjectiveName string `gorm:"size:100;primaryKey" json:"objective_name"`
}