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

// Authentication providers a user account can originate from.
const (
	ProviderLocal     = "LOCAL"
	ProviderMicrosoft = "MICROSOFT"
)

// User model (Enforces single-role rule via RoleID)
type User struct {
	ID        int64      `gorm:"primaryKey;autoIncrement" json:"id"`
	RoleID    int64      `gorm:"not null" json:"role_id"`
	Role      Role       `gorm:"foreignKey:RoleID" json:"role"`
	Name      string     `gorm:"size:255;not null" json:"name"`
	Email     string     `gorm:"size:255;unique;not null" json:"email"`
	Password  string     `gorm:"size:255;not null" json:"-"` // Hidden from JSON responses; empty for OAuth accounts
	Provider  string     `gorm:"size:20;not null;default:'LOCAL'" json:"provider"`
	// Subject claim from the identity provider, empty for local accounts.
	ProviderID  string     `gorm:"size:255" json:"-"`
	LastLoginAt *time.Time `json:"last_login_at"`
	CreatedAt   *time.Time `json:"created_at"`
	UpdatedAt   *time.Time `json:"updated_at"`

	// Relations
	ManagedClients []ClientProfile `gorm:"foreignKey:AccountOfficerID" json:"managed_clients,omitempty"`
}

// HasPermission reports whether the user's role grants the named permission.
// Role.Permissions must be preloaded.
func (u *User) HasPermission(name string) bool {
	for _, permission := range u.Role.Permissions {
		if permission.Name == name {
			return true
		}
	}
	return false
}

// PermissionNames lists the permissions granted by the user's role.
func (u *User) PermissionNames() []string {
	names := make([]string, 0, len(u.Role.Permissions))
	for _, permission := range u.Role.Permissions {
		names = append(names, permission.Name)
	}
	return names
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
	DetailID      string `gorm:"type:char(36);primaryKey" json:"detail_id"`
	ClientID      string `gorm:"type:char(36);unique;not null" json:"client_id"`
	FullLegalName string `gorm:"size:255;not null" json:"full_legal_name"`
	// Pointer so an unknown date is stored as NULL; a date column rejects "".
	DateOfBirth             *string `gorm:"type:date" json:"date_of_birth"`
	Nationality             string  `gorm:"size:100" json:"nationality"`
	KRAPIN                  string  `gorm:"column:kra_pin;size:50;unique" json:"kra_pin"`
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
	DateOfIncorporation     *string                  `gorm:"type:date" json:"date_of_incorporation"`
	PlaceOfIncorporation    string                   `gorm:"size:100" json:"place_of_incorporation"`
	KRAPIN                  string                   `gorm:"column:kra_pin;size:50;unique" json:"kra_pin"`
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
	KRAPIN               string  `gorm:"column:kra_pin;size:50" json:"kra_pin"`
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
	SwiftBICCode  string `gorm:"column:swift_bic_code;size:50" json:"swift_bic_code"`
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
type Order struct {
	ID            string    `gorm:"type:char(36);primaryKey" json:"id"`
	PortfolioID   string    `gorm:"type:char(36);not null;index" json:"portfolio_id"`
	InstrumentID  string    `gorm:"size:100;not null" json:"instrument_id"` // e.g., ISIN 'XS3072231809'
	AssetClass    string    `gorm:"size:50" json:"asset_class"`             // Sukuk, FD, Property
	Side          string    `gorm:"size:10" json:"side"`                    // BUY, SELL, PLACE
	Amount        float64   `gorm:"type:decimal(15,2);not null" json:"amount"`
	PriceRate     float64   `gorm:"type:decimal(10,4)" json:"price_rate"`
	Status        string    `gorm:"size:50;default:'PENDING_APPROVAL'" json:"status"`
	MakerID       int64     `gorm:"not null" json:"maker_id"`
	// Nullable: only dated instruments (placements, sukuk) redeem on a date.
	// Drives the maturity ladder.
	MaturityDate  *string   `gorm:"type:date" json:"maturity_date"`
	Counterparty  string    `gorm:"size:255" json:"counterparty"`
	Rationale     string    `gorm:"type:text" json:"rationale"`
	CreatedAt     time.Time `json:"created_at"`

	// Relations
	Approval      ApprovalRequest `gorm:"foreignKey:ReferenceID" json:"approval,omitempty"`
}

type ApprovalRequest struct {
	ID            string     `gorm:"type:char(36);primaryKey" json:"id"`
	ReferenceID   string     `gorm:"type:char(36);not null;index" json:"reference_id"` // Links to Order/Financing
	Module        string     `gorm:"size:50" json:"module"` // 'ORDER', 'SHARIAH_REVIEW', 'KYC'
	CheckerID     *int64     `json:"checker_id"`
	ApproverID    *int64     `json:"approver_id"`
	Stage         string     `gorm:"size:50;default:'CHECKER'" json:"stage"`
	ApprovedAt    *time.Time `json:"approved_at"`
}

type Portfolio struct {
	ID            string       `gorm:"type:char(36);primaryKey" json:"id"`
	ClientID      string       `gorm:"type:char(36);not null;index" json:"client_id"`
	ManagerID     int64        `gorm:"not null" json:"manager_id"` // Internal PM
	Name          string       `gorm:"size:255;not null" json:"name"`
	MandateType   string       `gorm:"size:100" json:"mandate_type"` // e.g., 'Balanced Shariah'
	Custodian     string       `gorm:"size:100" json:"custodian"`
	AUM           float64      `gorm:"type:decimal(15,2);default:0.00" json:"aum"`
	CashBalance   float64      `gorm:"type:decimal(15,2);default:0.00" json:"cash_balance"`
	CreatedAt     time.Time    `json:"created_at"`
	
	// Relations
	IPS           IPSMandate   `gorm:"foreignKey:PortfolioID" json:"ips"`
	Orders        []Order      `gorm:"foreignKey:PortfolioID" json:"orders,omitempty"`
}

type IPSMandate struct {
	ID             string    `gorm:"type:char(36);primaryKey" json:"id"`
	PortfolioID    string    `gorm:"type:char(36);unique;not null" json:"portfolio_id"`
	MinCashPct     float64   `gorm:"type:decimal(5,2)" json:"min_cash_pct"`
	SukukMaxPct    float64   `gorm:"type:decimal(5,2)" json:"sukuk_max_pct"`
	PropertyMaxPct float64   `gorm:"type:decimal(5,2)" json:"property_max_pct"`
	ReviewDate     time.Time `gorm:"type:date" json:"review_date"`
}