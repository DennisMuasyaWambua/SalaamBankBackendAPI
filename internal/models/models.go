package models

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"time"
)

// Role model representing system roles (e.g., Admin, Portfolio Manager, Shariah Auditor)
type Role struct {
	ID          int64  `gorm:"primaryKey;autoIncrement" json:"id"`
	Name        string `gorm:"size:100;unique;not null" json:"name"`
	Description string `gorm:"type:text" json:"description"`
	// Set once the role has received its default grants. From then on the
	// grants belong to the administrators and a boot leaves them alone.
	PermissionsSeededAt *time.Time `json:"-"`
	// True for the roles whose grants cannot be edited: ADMIN always holds
	// everything and DEFAULT USER nothing. Computed, never stored.
	PermissionsFixed bool       `gorm:"-" json:"permissions_fixed,omitempty"`
	CreatedAt        *time.Time `json:"created_at"`
	UpdatedAt        *time.Time `json:"updated_at"`

	// Relations
	Users       []User       `gorm:"foreignKey:RoleID" json:"users,omitempty"`
	Permissions []Permission `gorm:"many2many:role_permissions;" json:"permissions,omitempty"`
}

// Permission model representing granular access tokens
type Permission struct {
	ID        int64      `gorm:"primaryKey;autoIncrement" json:"id"`
	Name      string     `gorm:"size:150;unique;not null" json:"name"`
	CreatedAt *time.Time `json:"created_at"`
	UpdatedAt *time.Time `json:"updated_at"`

	// Relations
	Roles []Role `gorm:"many2many:role_permissions;" json:"roles,omitempty"`
}

// Authentication providers a user account can originate from.
const (
	ProviderLocal     = "LOCAL"
	ProviderMicrosoft = "MICROSOFT"
)

// User model (Enforces single-role rule via RoleID)
type User struct {
	ID       int64  `gorm:"primaryKey;autoIncrement" json:"id"`
	RoleID   int64  `gorm:"not null" json:"role_id"`
	Role     Role   `gorm:"foreignKey:RoleID" json:"role"`
	Name     string `gorm:"size:255;not null" json:"name"`
	Email    string `gorm:"size:255;unique;not null" json:"email"`
	Password string `gorm:"size:255;not null" json:"-"` // Hidden from JSON responses; empty for OAuth accounts
	Provider string `gorm:"size:20;not null;default:'LOCAL'" json:"provider"`
	// Subject claim from the identity provider, empty for local accounts.
	ProviderID  string     `gorm:"size:255" json:"-"`
	LastLoginAt *time.Time `json:"last_login_at"`
	// Bearer tokens issued before this instant are refused, so a reset or
	// change signs out every other session that knew the old password.
	PasswordChangedAt *time.Time `json:"-"`
	// Set while an administrator has the account locked. A suspended user
	// cannot sign in, and any bearer token they already hold is refused.
	SuspendedAt *time.Time `json:"suspended_at"`
	CreatedAt   *time.Time `json:"created_at"`
	UpdatedAt   *time.Time `json:"updated_at"`

	// Relations
	ManagedClients []ClientProfile `gorm:"foreignKey:AccountOfficerID" json:"managed_clients,omitempty"`
}

// PasswordResetToken is one emailed reset link. Only a SHA-256 of the token is
// stored, so a copy of the table cannot be used to take over an account.
type PasswordResetToken struct {
	ID        int64      `gorm:"primaryKey;autoIncrement" json:"-"`
	UserID    int64      `gorm:"not null;index" json:"-"`
	User      User       `gorm:"foreignKey:UserID" json:"-"`
	TokenHash string     `gorm:"size:64;uniqueIndex;not null" json:"-"`
	ExpiresAt time.Time  `gorm:"not null" json:"-"`
	UsedAt    *time.Time `json:"-"`
	CreatedAt time.Time  `json:"-"`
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

// IsSuspended reports whether an administrator has locked the account.
func (u *User) IsSuspended() bool {
	return u.SuspendedAt != nil
}

// PermissionNames lists the permissions granted by the user's role.
func (u *User) PermissionNames() []string {
	names := make([]string, 0, len(u.Role.Permissions))
	for _, permission := range u.Role.Permissions {
		names = append(names, permission.Name)
	}
	return names
}

// ClientProfile is the master onboarding record, one per client. It carries
// the parts of the CLIENT ONBOARDING FORM that every client completes
// (Section 4, and Parts B to D); the identity disclosures of Sections 2 and 3
// hang off it on the individual or corporate detail row.
type ClientProfile struct {
	ClientID string `gorm:"type:char(36);primaryKey" json:"client_id"`
	// A short, sequential, human-readable identifier — "CL-000001" — for
	// staff to reference a client by, since the primary key is a UUID nobody
	// can read out over the phone. Assigned once at creation from a database
	// sequence, so it is unique and never reused even if a client is later
	// deleted.
	ClientNumber string `gorm:"size:20;uniqueIndex" json:"client_number"`
	UserID       *int64 `gorm:"unique" json:"user_id"` // Nullable: Links client to portal login user
	PortalUser   *User  `gorm:"foreignKey:UserID" json:"portal_user,omitempty"`
	ClientType   string `gorm:"size:20;not null" json:"client_type"` // Section 1: 'INDIVIDUAL', 'CORPORATE' or 'PENSION'
	// Section 1: whether the client is domestic or foreign — 'LOCAL' or
	// 'FOREIGN'. Asked of every client type, and what decides which identity
	// documents their file is held to, since a KRA PIN and a CR12 are Kenyan
	// instruments a foreign client has no way to produce. For an individual
	// this follows from the residency recorded in Section 2; a corporate is
	// local where it is incorporated in Kenya.
	ClientOrigin string `gorm:"size:10;not null;default:'LOCAL';index" json:"client_origin"`

	// How the client came onto the system: onboarded through this form (NEW),
	// or an existing client whose hard-copy file was captured after the fact
	// (HARD_COPY). A hard-copy client was approved on paper long before the
	// system existed, so the KYC threshold that gates a new approval does not
	// bar them; KYC monitoring flags whatever their file is missing instead.
	OnboardingSource       string  `gorm:"size:20;not null;default:'NEW'" json:"onboarding_source"`
	LegacyFileReference    string  `gorm:"size:100" json:"legacy_file_reference"` // the hard-copy file number
	OriginalOnboardingDate *string `gorm:"type:date" json:"original_onboarding_date"`

	// The two risk assessments each carry their own rating; the overall is
	// the worse of the two. Compliance owns one, Finance the other.
	ComplianceRiskRating string     `gorm:"size:20;default:'UNASSESSED'" json:"compliance_risk_rating"`
	ComplianceRiskReason string     `gorm:"type:text" json:"compliance_risk_reason"`
	ComplianceRiskSetBy  *int64     `json:"compliance_risk_set_by"`
	ComplianceRiskAt     *time.Time `json:"compliance_risk_at"`
	FinancialRiskRating  string     `gorm:"size:20;default:'UNASSESSED'" json:"financial_risk_rating"`
	FinancialRiskReason  string     `gorm:"type:text" json:"financial_risk_reason"`
	FinancialRiskSetBy   *int64     `json:"financial_risk_set_by"`
	FinancialRiskAt      *time.Time `json:"financial_risk_at"`
	OverallRiskRating    string     `gorm:"size:20;default:'UNASSESSED';index" json:"overall_risk_rating"`
	LastScreeningID      *string    `gorm:"type:char(36)" json:"last_screening_id"`
	LastFinancialRiskID  *string    `gorm:"type:char(36)" json:"last_financial_risk_id"`
	ScreeningConsentAt   *time.Time `json:"screening_consent_at"`

	// Section 4: investment objectives and risk profile. The objectives
	// themselves are the InvestmentGoals rows.
	RiskTolerance                string `gorm:"size:50" json:"risk_tolerance"`     // 'Conservative', 'Moderate', 'Aggressive'
	InvestmentHorizon            string `gorm:"size:20" json:"investment_horizon"` // 'SHORT_TERM', 'MEDIUM_TERM', 'LONG_TERM'
	HasPriorInvestmentExperience bool   `json:"has_prior_investment_experience"`
	PriorInvestmentExperience    string `gorm:"type:text" json:"prior_investment_experience"`

	// Part B: declaration by the individual client or, for a corporate, its
	// authorised signatory. The two corporate flags stay false on an individual.
	DeclarationAccepted          bool    `json:"declaration_accepted"`
	DeclarationSignatoryName     string  `gorm:"size:255" json:"declaration_signatory_name"`
	DeclarationSignedOn          *string `gorm:"type:date" json:"declaration_signed_on"`
	AuthorisedSignatoryConfirmed bool    `json:"authorised_signatory_confirmed"`
	CompanySealAffixed           bool    `json:"company_seal_affixed"`

	// Part C: terms and conditions of service.
	TermsAccepted      bool    `json:"terms_accepted"`
	TermsSignatoryName string  `gorm:"size:255" json:"terms_signatory_name"`
	TermsSignedOn      *string `gorm:"type:date" json:"terms_signed_on"`

	// Part D: bank use only. The account officer is the staff member who
	// captured the form; OnboardingStatus carries the approved (ACTIVE) or
	// declined (REJECTED) decision.
	AccountOfficerID int64   `json:"account_officer_id"`
	AccountOfficer   User    `gorm:"foreignKey:AccountOfficerID" json:"account_officer,omitempty"`
	DateReceived     *string `gorm:"type:date" json:"date_received"`
	Remarks          string  `gorm:"type:text" json:"remarks"`
	OnboardingStatus string  `gorm:"size:20;default:'PENDING'" json:"onboarding_status"` // 'PENDING', 'ACTIVE', 'SUSPENDED', 'REJECTED'

	// Where the file sits in the onboarding process, and whose desk it is on.
	// OnboardingStatus above stays the outcome — PENDING while the process
	// runs, ACTIVE once it finishes — so everything that reads it is
	// unaffected; this records the journey rather than the verdict.
	OnboardingStage string `gorm:"size:30;not null;default:'CAPTURE';index" json:"onboarding_stage"`
	// Why the file was held or sent back, as the officer who did it put it.
	OnboardingStageNote string `gorm:"type:text" json:"onboarding_stage_note"`

	// Activation: the client agreement and customer mandate Finance executes
	// and records once Legal has approved, and before the client is activated.
	// Separate from the declaration and terms of Parts B and C, which the
	// client signs on the onboarding form itself.
	AgreementReference  string     `gorm:"size:100" json:"agreement_reference"`
	AgreementSignatory  string     `gorm:"size:255" json:"agreement_signatory"`
	AgreementExecutedOn *string    `gorm:"type:date" json:"agreement_executed_on"`
	MandateReference    string     `gorm:"size:100" json:"mandate_reference"`
	MandateRecordedOn   *string    `gorm:"type:date" json:"mandate_recorded_on"`
	AgreementRecordedBy *int64     `json:"agreement_recorded_by"`
	AgreementRecordedAt *time.Time `json:"agreement_recorded_at"`

	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`

	// Sub-relations
	IndividualDetails *ClientIndividualDetail     `gorm:"foreignKey:ClientID" json:"individual_details,omitempty"`
	CorporateDetails  *ClientCorporateDetail      `gorm:"foreignKey:ClientID" json:"corporate_details,omitempty"`
	BankAccounts      []ClientBankAccount         `gorm:"foreignKey:ClientID" json:"bank_accounts,omitempty"`
	Documents         []KycDocumentChecklist      `gorm:"foreignKey:ClientID" json:"documents,omitempty"`
	InvestmentGoals   []ClientInvestmentObjective `gorm:"foreignKey:ClientID" json:"investment_goals,omitempty"`
	// The AML/CFT/CPF risk inputs, read alongside Sections 2–4 and written
	// back through the same form.
	AmlProfile *ClientAmlProfile `gorm:"foreignKey:ClientID" json:"aml_profile,omitempty"`
	// The clerk's answers to the questions the senior risk desk added, which
	// have no column of their own because they were defined after the schema
	// was. Carried on the file so the risk officer and legal see what was
	// asked and what came back, not only what it scored.
	AmlAnswers []ClientAmlAnswer `gorm:"foreignKey:ClientID" json:"aml_answers,omitempty"`
}

// ClientIndividualDetail is Section 2 of the onboarding form. The KRA PIN and
// ID number are pointers so a client onboarded before either is known stores
// NULL rather than "", which would collide with every other blank on the
// unique index.
type ClientIndividualDetail struct {
	DetailID      string `gorm:"type:char(36);primaryKey" json:"detail_id"`
	ClientID      string `gorm:"type:char(36);unique;not null" json:"client_id"`
	FullLegalName string `gorm:"size:255;not null" json:"full_legal_name"`
	// Pointer so an unknown date is stored as NULL; a date column rejects "".
	DateOfBirth *string `gorm:"type:date" json:"date_of_birth"`
	Nationality string  `gorm:"size:100" json:"nationality"`
	// A KYC classification distinct from Nationality: a Kenyan citizen can be
	// non-resident, and a foreign national can be resident. 'RESIDENT' or
	// 'FOREIGN_NATIONAL'.
	ResidencyStatus         string  `gorm:"size:20" json:"residency_status"`
	KRAPIN                  *string `gorm:"column:kra_pin;size:50;unique" json:"kra_pin"`
	IDPassportNumber        *string `gorm:"size:50;unique" json:"id_passport_number"`
	IssuingAuthorityAndDate string  `gorm:"size:255" json:"issuing_authority_and_date"`
	ResidentialAddress      string  `gorm:"type:text" json:"residential_address"`
	City                    string  `gorm:"size:100" json:"city"`
	County                  string  `gorm:"size:100" json:"county"`
	MailingAddress          string  `gorm:"type:text" json:"mailing_address"` // only when it differs from the residential address
	MailingCity             string  `gorm:"size:100" json:"mailing_city"`
	MailingPostalCode       string  `gorm:"size:20" json:"mailing_postal_code"`
	MobileNumber            string  `gorm:"size:50" json:"mobile_number"`
	EmailAddress            string  `gorm:"size:255" json:"email_address"`
	Occupation              string  `gorm:"size:150" json:"occupation"`
	EmployerName            string  `gorm:"size:150" json:"employer_name"`
	SourceOfFunds           string  `gorm:"size:255" json:"source_of_funds"` // e.g. Salary, Business Income, Inheritance
}

// ClientCorporateDetail is Section 3 of the onboarding form. A PENSION client
// keeps its disclosures here too: CompanyName is the scheme's registered name
// and RegistrationNumber its RBA registration number. The registration number
// and KRA PIN are nullable for the same reason as on the individual row.
type ClientCorporateDetail struct {
	CorporateID               string  `gorm:"type:char(36);primaryKey" json:"corporate_id"`
	ClientID                  string  `gorm:"type:char(36);unique;not null" json:"client_id"`
	CompanyName               string  `gorm:"size:255;not null" json:"company_name"`
	RegistrationNumber        *string `gorm:"size:100;unique" json:"registration_number"`
	DateOfIncorporation       *string `gorm:"type:date" json:"date_of_incorporation"`
	PlaceOfIncorporation      string  `gorm:"size:100" json:"place_of_incorporation"`
	KRAPIN                    *string `gorm:"column:kra_pin;size:50;unique" json:"kra_pin"`
	RegisteredOfficeAddress   string  `gorm:"type:text" json:"registered_office_address"`
	RegisteredOfficeCity      string  `gorm:"size:100" json:"registered_office_city"`
	RegisteredOfficeCounty    string  `gorm:"size:100" json:"registered_office_county"`
	BusinessAddress           string  `gorm:"type:text" json:"business_address"` // only when it differs from the registered office
	BusinessCity              string  `gorm:"size:100" json:"business_city"`
	BusinessPostalCode        string  `gorm:"size:20" json:"business_postal_code"`
	PrimaryContactName        string  `gorm:"size:255" json:"primary_contact_name"`
	PrimaryContactDesignation string  `gorm:"size:150" json:"primary_contact_designation"`
	PrimaryContactMobile      string  `gorm:"size:50" json:"primary_contact_mobile"`
	PrimaryContactEmail       string  `gorm:"size:255" json:"primary_contact_email"`
	NatureOfBusiness          string  `gorm:"size:255" json:"nature_of_business"`
	SourceOfFunds             string  `gorm:"size:255" json:"source_of_funds"`
	// A short reference the screening provider can carry, and when the
	// directors last changed — a screening older than that no longer covers
	// the same people.
	ScreeningRef       string     `gorm:"size:12" json:"screening_ref"`
	DirectorsChangedAt *time.Time `json:"directors_changed_at"`

	// Relations
	BeneficialOwners []CorporateBeneficialOwner `gorm:"foreignKey:CorporateID" json:"beneficial_owners,omitempty"`
}

// CorporateBeneficialOwner is one director or beneficial owner listed under
// Section 3. A director who holds no shares has an ownership percentage of 0.
type CorporateBeneficialOwner struct {
	OwnerID             string  `gorm:"type:char(36);primaryKey" json:"owner_id"`
	CorporateID         string  `gorm:"type:char(36);not null" json:"corporate_id"`
	FullLegalName       string  `gorm:"size:255;not null" json:"full_legal_name"`
	Nationality         string  `gorm:"size:100" json:"nationality"`
	KRAPIN              string  `gorm:"column:kra_pin;size:50" json:"kra_pin"`
	IDPassportNumber    string  `gorm:"size:50" json:"id_passport_number"`
	ResidentialAddress  string  `gorm:"type:text" json:"residential_address"`
	OwnershipPercentage float64 `gorm:"type:decimal(5,2)" json:"ownership_percentage"`
	// Screening: a short provider reference, the date of birth a search needs,
	// and whether the last screening found them politically exposed.
	ScreeningRef string  `gorm:"size:12" json:"screening_ref"`
	DateOfBirth  *string `gorm:"type:date" json:"date_of_birth"`
	IsPEP        bool    `json:"is_pep"`
}

// ClientBankAccount is the "Bank Account Details for Fund Transfers" block of
// Sections 2 and 3: where disbursements and withdrawals are paid to.
type ClientBankAccount struct {
	BankAccountID string `gorm:"type:char(36);primaryKey" json:"bank_account_id"`
	ClientID      string `gorm:"type:char(36);not null" json:"client_id"`
	BankName      string `gorm:"size:150;not null" json:"bank_name"`
	AccountName   string `gorm:"size:255;not null" json:"account_name"`
	AccountNumber string `gorm:"size:100;not null" json:"account_number"`
	SwiftBICCode  string `gorm:"column:swift_bic_code;size:50" json:"swift_bic_code"` // for international transfers
	IsPrimary     bool   `gorm:"default:true" json:"is_primary"`
}

// KycDocumentChecklist is one item of the Part D documents checklist: which
// document it is, the copy on file, and who verified it. The copy is either
// an upload in the document store (DocumentID) or, for a copy held elsewhere,
// a link (DocumentURL).
type KycDocumentChecklist struct {
	ChecklistID  string `gorm:"type:char(36);primaryKey" json:"checklist_id"`
	ClientID     string `gorm:"type:char(36);not null;index" json:"client_id"`
	DocumentType string `gorm:"size:100;not null" json:"document_type"` // e.g. 'KRA PIN Certificate', 'CR12'
	// What distinguishes this copy, such as which director's ID it is.
	Description string    `gorm:"size:255" json:"description"`
	DocumentURL string    `gorm:"size:500" json:"document_url"`
	DocumentID  *string   `gorm:"type:char(36);index" json:"document_id"`
	Document    *Document `gorm:"foreignKey:DocumentID" json:"document,omitempty"`
	// When the document stops being current — an ID or passport's expiry, the
	// date a CR12 is considered stale. NULL for one that does not expire, such
	// as a KRA PIN certificate. KYC monitoring reads this.
	ExpiresAt  *string    `gorm:"type:date" json:"expires_at"`
	IsVerified bool       `gorm:"default:false" json:"is_verified"`
	VerifiedBy *int64     `json:"verified_by"`
	VerifiedAt *time.Time `json:"verified_at"`
}

// KYC alert kinds, in the order a document passes through them.
const (
	KycAlertMissing  = "MISSING"
	KycAlertExpiring = "EXPIRING"
	KycAlertExpired  = "EXPIRED"
)

// KycAlert is one open finding of KYC monitoring: a required document a
// client's file is missing, or one that is about to expire or has. One open
// alert exists per client, requirement and kind; the sweep resolves it once
// the requirement is met again, and records when the account officer was
// told.
type KycAlert struct {
	ID               string     `gorm:"type:char(36);primaryKey" json:"id"`
	ClientID         string     `gorm:"type:char(36);not null;index" json:"client_id"`
	RequirementKey   string     `gorm:"size:150;not null" json:"requirement_key"`
	RequirementLabel string     `gorm:"size:255" json:"requirement_label"`
	Kind             string     `gorm:"size:20;not null" json:"kind"` // MISSING, EXPIRING, EXPIRED
	Message          string     `gorm:"type:text" json:"message"`
	AccountOfficerID int64      `json:"account_officer_id"`
	NotifiedAt       *time.Time `json:"notified_at"` // when the account officer was emailed
	ResolvedAt       *time.Time `json:"resolved_at"`
	CreatedAt        time.Time  `json:"created_at"`
	UpdatedAt        time.Time  `json:"updated_at"`
}

// ClientInvestmentObjective is one ticked box under Section 4's "primary
// investment objectives". Details carries the free text behind "Other (please
// specify)" and is blank for the named objectives.
type ClientInvestmentObjective struct {
	ClientID      string `gorm:"type:char(36);primaryKey" json:"client_id"`
	ObjectiveName string `gorm:"size:100;primaryKey" json:"objective_name"`
	Details       string `gorm:"size:255" json:"details,omitempty"`
}

type Order struct {
	ID string `gorm:"type:char(36);primaryKey" json:"id"`
	// The human-readable identity of this order — "ODR000001" — assigned
	// once, in the order orders are actually raised. The ID above is what
	// every foreign key and URL addresses it by; this is what a person reads
	// off the blotter and says out loud.
	OrderNumber  string  `gorm:"size:20;uniqueIndex" json:"order_number"`
	PortfolioID  string  `gorm:"type:char(36);not null;index" json:"portfolio_id"`
	InstrumentID string  `gorm:"size:100;not null" json:"instrument_id"` // e.g., ISIN 'XS3072231809'
	AssetClass   string  `gorm:"size:50" json:"asset_class"`             // Sukuk, FD, Property
	Side         string  `gorm:"size:10" json:"side"`                    // BUY, SELL, PLACE
	Amount       float64 `gorm:"type:decimal(15,2);not null" json:"amount"`
	// What Amount is denominated in. An order is placed in the currency of the
	// instrument, which is not always the currency the books are kept in.
	Currency  string  `gorm:"size:3;not null;default:'USD'" json:"currency"`
	PriceRate float64 `gorm:"type:decimal(10,4)" json:"price_rate"`
	Status    string  `gorm:"size:50;default:'PENDING_APPROVAL'" json:"status"`
	MakerID   int64   `gorm:"not null" json:"maker_id"`
	// The date the money is placed, which is the operator's to state: an order
	// captured today may settle on a date agreed with the counterparty, and it
	// is that date the placement runs from. Nullable, since an order that is
	// not a placement has none.
	PlacementDate *string `gorm:"type:date" json:"placement_date"`
	// Nullable: only dated instruments (placements, sukuk) redeem on a date.
	// Drives the maturity ladder.
	MaturityDate *string   `gorm:"type:date" json:"maturity_date"`
	Counterparty string    `gorm:"size:255" json:"counterparty"`
	Rationale    string    `gorm:"type:text" json:"rationale"`
	CreatedAt    time.Time `json:"created_at"`
	// An explicit choice of which ledger account the principal posts to,
	// overriding the asset class's own automatic resolution (investmentAccount
	// — see postOrderPrincipalMovement). Nil on every order that leaves this
	// to resolve itself, which is still most of them; validated against the
	// chart of accounts the same way a GENERIC opening-balance line is (see
	// resolveOpeningBalanceLineAccount), and locked once anything has posted,
	// alongside the order's other financial terms.
	AccountCode *string `gorm:"size:20" json:"account_code,omitempty"`
	// Set on a rollover's second leg, pointing back at the placement it
	// replaced — nil on every order that is not itself one. The matured
	// placement is never rewritten, only its status changes, so what it
	// actually earned over its own term stays on the record exactly as it
	// was.
	RolloverOfID *string `gorm:"type:char(36);index" json:"rollover_of_id,omitempty"`
	// What the order's own asset class asks for over and above the terms
	// above: a sukuk's issuer and clean price, a placement's bank, a
	// facility's repayment schedule, a property's tenant. Every class shares
	// the money, the dates and the counterparty, and differs only here, so
	// the blotter stays one table however many classes the universe grows
	// to. Keys are the ones the class's capture spec names; see
	// services/order_capture.go.
	Details OrderDetails `gorm:"type:jsonb" json:"details,omitempty"`

	// How much of a fixed deposit's profit has actually been pushed into
	// its portfolio's cash balance and the ledger, in the order's own
	// currency, cumulatively over its term. Zero until the desk pushes it
	// by hand, or the placement is rolled over or liquidated, either of
	// which pushes whatever is left unpushed as its last act. What a push
	// adds is always this subtracted from the schedule's own earned-to-date
	// figure — never the whole figure again — so the same profit is never
	// credited twice. See postFixedDepositProfitReceived.
	ProfitReceivedToDate float64 `gorm:"type:decimal(18,2);not null;default:0" json:"profit_received_to_date"`

	// How much of a financing facility's principal has actually been repaid,
	// in the order's own currency, cumulatively over its term — the profit
	// half of the same repayments advances ProfitReceivedToDate above. The
	// two are tracked apart because only this one runs the facility's
	// receivable down: profit is income, principal is the money coming back.
	// Always the facility's own amount less this, never a figure recomputed
	// from the schedule, so a repayment is never collected twice. See
	// RecordPrivateFinancingRepayment.
	PrincipalRepaidToDate float64 `gorm:"type:decimal(18,2);not null;default:0" json:"principal_repaid_to_date"`

	// How far a position's profit has been *recognised* — accrued into income,
	// the fees and taxes carved off it and the client's share — as against
	// ProfitReceivedToDate, how much of it has landed in custody cash. The
	// two are one running total of amount receivable each, and accrual always
	// runs at or ahead of receipt: a month cannot be received before it has
	// been raised. Zero on a position that predates the split, which reads as
	// "accrued as far as received". See accruePendingProfit.
	ProfitAccruedToDate float64 `gorm:"type:decimal(18,2);not null;default:0" json:"profit_accrued_to_date"`

	// The client-cutover date this position was brought onto the books at,
	// where it came from one rather than a live order. Profit earned up to
	// and including this date is already inside the cutover's own opening
	// journal (Accrued Income, payables, client funds), so ProfitReceivedToDate
	// and PrincipalRepaidToDate are seeded past it and the accrual engine
	// only ever recognises what falls after. Nil for a position raised live.
	CutoverDate *string `gorm:"type:date" json:"cutover_date,omitempty"`

	// True once anything has posted against this order in the ledger — the
	// point past which its own terms (amount, currency, placement date, the
	// portfolio it belongs to, its rate) can no longer move, because moving
	// them would leave a posting already struck disagreeing with the order
	// that raised it. Not persisted: computed fresh by OrderDetailFor, which
	// is the one place this is ever worth knowing, so an edit form can grey
	// those fields out rather than let a reader fill in a whole correction
	// only to have UpdateOrder refuse it at the end. See UpdateOrder.
	TermsLocked bool `gorm:"-" json:"terms_locked,omitempty"`

	// Carried through from a ClientHolding once onboarding promotes it to a
	// live order — see services.ApproveOnboardingBatch. Blank on every order
	// raised the ordinary way through CreateOrder.
	ExternalRef    string `gorm:"size:120" json:"external_ref,omitempty"`
	ShariahCertRef string `gorm:"size:120" json:"shariah_cert_ref,omitempty"`

	// Relations
	Approval ApprovalRequest `gorm:"foreignKey:ReferenceID" json:"approval,omitempty"`
}

// OrderDetails is an order's asset-class-specific terms, stored as one jsonb
// column rather than a column per class: the universe is a register a user
// edits, so the set of classes is not known at build time and a schema that
// had to grow a column per class could never keep up with it.
type OrderDetails map[string]string

// Value renders the detail bag for the driver, writing SQL NULL rather than
// an empty object when there is nothing to store.
func (d OrderDetails) Value() (driver.Value, error) {
	if len(d) == 0 {
		return nil, nil
	}
	return json.Marshal(d)
}

// Scan reads the bag back, tolerating a NULL column as the empty bag.
func (d *OrderDetails) Scan(value any) error {
	if value == nil {
		*d = nil
		return nil
	}
	var raw []byte
	switch typed := value.(type) {
	case []byte:
		raw = typed
	case string:
		raw = []byte(typed)
	default:
		return fmt.Errorf("cannot read order details from %T", value)
	}
	return json.Unmarshal(raw, d)
}

type ApprovalRequest struct {
	ID          string     `gorm:"type:char(36);primaryKey" json:"id"`
	ReferenceID string     `gorm:"type:char(36);not null;index" json:"reference_id"` // Links to Order/Financing
	Module      string     `gorm:"size:50" json:"module"`                            // 'ORDER', 'SHARIAH_REVIEW', 'KYC'
	CheckerID   *int64     `json:"checker_id"`
	ApproverID  *int64     `json:"approver_id"`
	Stage       string     `gorm:"size:50;default:'CHECKER'" json:"stage"`
	ApprovedAt  *time.Time `json:"approved_at"`
}

// Custodian is an institution that holds a portfolio's assets in safekeeping.
// The register is the only source of custodian names a portfolio may carry;
// reconciliation later matches each portfolio's position against the statement
// its custodian sends, so the name has to be one and the same everywhere.
type Custodian struct {
	ID           string `gorm:"type:char(36);primaryKey" json:"id"`
	Name         string `gorm:"size:150;unique;not null" json:"name"`
	ContactName  string `gorm:"size:150" json:"contact_name"`
	ContactEmail string `gorm:"size:255" json:"contact_email"`
	ContactPhone string `gorm:"size:50" json:"contact_phone"`
	Notes        string `gorm:"type:text" json:"notes"`
	// A custodian no longer used for new portfolios is deactivated, never
	// deleted: existing portfolios and every past reconciliation still name it.
	Active    bool      `gorm:"not null;default:true" json:"active"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

type Portfolio struct {
	ID          string `gorm:"type:char(36);primaryKey" json:"id"`
	ClientID    string `gorm:"type:char(36);not null;index" json:"client_id"`
	ManagerID   int64  `gorm:"not null" json:"manager_id"` // Internal PM
	Name        string `gorm:"size:255;not null" json:"name"`
	MandateType string `gorm:"size:100" json:"mandate_type"` // e.g., 'Balanced Shariah'
	// CustodianID points at the register; Custodian carries the name so the
	// reports and reconciliation that read it keep working, and so a
	// portfolio created before the register existed still shows what it had.
	CustodianID *string `gorm:"type:char(36);index" json:"custodian_id"`
	Custodian   string  `gorm:"size:150" json:"custodian"`
	// The model portfolio this mandate follows, where it follows one — see
	// model_portfolio.go. Nil for a mandate allocated on its own terms,
	// which is then measured against its own approved allocation version
	// instead. Only a model is shared across portfolios, which is what
	// makes rebalancing many of them at once possible.
	ModelPortfolioID *string `gorm:"type:char(36);index" json:"model_portfolio_id"`
	AUM              float64 `gorm:"type:decimal(15,2);default:0.00" json:"aum"`
	CashBalance      float64 `gorm:"type:decimal(15,2);default:0.00" json:"cash_balance"`

	// What the client placed, and the state of the mandate.
	PlacementAmount  float64 `gorm:"type:decimal(18,2)" json:"placement_amount"`
	// What a client cutover brought across alongside the placement, kept in
	// their own columns so neither is folded into the placement (and so into
	// the portfolio's cash): profit earned but not yet received, and what the
	// client's own books owed at the cutover date (custody fee, withholding
	// tax, management fee). Both are in the portfolio's own currency and are
	// zero for any portfolio that never came through a cutover. AUM adds the
	// first and deducts the second; cash is still placement less invested.
	AccruedIncome float64 `gorm:"type:decimal(18,2);not null;default:0" json:"accrued_income"`
	Payables      float64 `gorm:"type:decimal(18,2);not null;default:0" json:"payables"`
	Currency         string  `gorm:"size:3;default:'USD'" json:"currency"`
	FXRateAtCreation float64 `gorm:"type:decimal(12,6);default:1" json:"fx_rate_at_creation"`
	Status           string  `gorm:"size:25;not null;default:'ACTIVE';index" json:"status"`
	// A portfolio captured from a hard-copy file: never gated, flagged, and
	// its allocation stored as it stands.
	IsLegacy        bool    `gorm:"index" json:"is_legacy"`
	LegacyReference string  `gorm:"size:100" json:"legacy_reference"`
	InceptionDate   *string `gorm:"type:date" json:"inception_date"`
	// The fund it is invested through, when it is not held directly.
	FundID *string `gorm:"type:char(36);index" json:"fund_id"`
	Units  float64 `gorm:"type:decimal(20,6)" json:"units"`
	// The policy it was built on and the state of the client's file at
	// activation, frozen so a later change never rewrites the decision.
	IPSDocumentID            *string    `gorm:"type:char(36)" json:"ips_document_id"`
	KycScoreAtCreation       float64    `gorm:"type:decimal(5,1)" json:"kyc_score_at_creation"`
	KycExceptionID           *string    `gorm:"type:char(36)" json:"kyc_exception_id"`
	ScreeningRecordID        *string    `gorm:"type:char(36)" json:"screening_record_id"`
	FinancialRiskID          *string    `gorm:"type:char(36)" json:"financial_risk_id"`
	ComplianceRiskAtCreation string     `gorm:"size:20" json:"compliance_risk_at_creation"`
	FinancialRiskAtCreation  string     `gorm:"size:20" json:"financial_risk_at_creation"`
	OverallRiskAtCreation    string     `gorm:"size:20" json:"overall_risk_at_creation"`
	RiskAppetiteVersion      string     `gorm:"type:char(36)" json:"risk_appetite_version_id"`
	CurrentAllocationVersion int        `json:"current_allocation_version"`
	ActivatedBy              *int64     `json:"activated_by"`
	ActivatedAt              *time.Time `json:"activated_at"`
	CreatedBy                int64      `json:"created_by"`
	CreatedAt                time.Time  `json:"created_at"`

	// The client's share of a fixed-deposit placement's profit, for this
	// mandate specifically — between the asset class's own approved default
	// and whatever one placement states for itself (see termsFor and
	// scheduleFor in fixed_deposit_profit.go). Nil leaves the asset class's
	// default standing, the same as before this field existed.
	ManagementFeeClientSharePct *float64 `gorm:"type:decimal(5,2)" json:"management_fee_client_share_pct"`

	// Whether the daily profit monitor is allowed to touch this portfolio's
	// own placements at all — accrual and reception both, not just the
	// accrue-vs-receive choice SettingProfitAutoReceive makes firm-wide. On
	// by default, same as before this existed; a cutover just captured is
	// the common reason to turn it off, so every placement it brought in
	// can be stepped through by hand (Accrue, then Receive) instead of the
	// monitor racing ahead of whoever is reviewing it. See
	// AutoPushFixedDepositProfit.
	AutoProfitEnabled bool `gorm:"not null;default:true" json:"auto_profit_enabled"`

	// True once the currency can no longer move through a plain edit —
	// either an allocation has been saved (its own lines are struck in that
	// currency) or the client's own opening cash receipt has already
	// posted in the ledger in it. A currency change once real cash has
	// moved would need every historical FX conversion redone, not just one
	// entry, so there is no correcting path for this the way there is for
	// PlacementAmount below. Not persisted: computed fresh by
	// GetPortfolioSummary. See UpdatePortfolio.
	CurrencyLocked bool `gorm:"-" json:"currency_locked,omitempty"`

	// True once the placement amount can no longer move at all, even by a
	// correcting entry — an allocation has been saved against it, whose
	// own lines freeze an absolute amount per asset class (see
	// models.PortfolioAllocation.Amount) that a later change would leave
	// disagreeing with. Unlike CurrencyLocked, this is NOT also set once
	// the opening cash receipt has posted: that is the common case (the
	// receipt posts in the same transaction as the portfolio's own
	// creation), and a correction there is posted as its own ledger entry
	// rather than refused outright. See applyPortfolioFinancials.
	PlacementAmountLocked bool `gorm:"-" json:"placement_amount_locked,omitempty"`

	// Relations
	IPS         IPSMandate            `gorm:"foreignKey:PortfolioID" json:"ips"`
	Orders      []Order               `gorm:"foreignKey:PortfolioID" json:"orders,omitempty"`
	Assignments []PortfolioAssignment `gorm:"foreignKey:PortfolioID" json:"assignments,omitempty"`
}

type IPSMandate struct {
	ID             string    `gorm:"type:char(36);primaryKey" json:"id"`
	PortfolioID    string    `gorm:"type:char(36);unique;not null" json:"portfolio_id"`
	MinCashPct     float64   `gorm:"type:decimal(5,2)" json:"min_cash_pct"`
	SukukMaxPct    float64   `gorm:"type:decimal(5,2)" json:"sukuk_max_pct"`
	PropertyMaxPct float64   `gorm:"type:decimal(5,2)" json:"property_max_pct"`
	ReviewDate     time.Time `gorm:"type:date" json:"review_date"`
}

/* ---- Documents ---------------------------------------------------------
   Physical files — facility agreements, security documents, board
   resolutions — live in the document store (internal/storage); this table is
   the index. A row names the business record the file belongs to through
   OwnerType and OwnerID, so the same table serves orders today and anything
   else later. */

const (
	DocumentOwnerOrder     = "ORDER"
	DocumentOwnerProperty  = "PROPERTY"
	DocumentOwnerClient    = "CLIENT"    // KYC copies: ID, KRA PIN certificate, CR12
	DocumentOwnerScreening = "SCREENING" // compliance screening evidence and reports
	DocumentOwnerIPS       = "IPS"       // Investment Policy Statement versions
	DocumentOwnerBooks     = "BOOKS"     // financial risk assessment evidence
	DocumentOwnerPolicy    = "POLICY"    // the signed Risk Appetite Statement
)

type Document struct {
	ID          string `gorm:"type:char(36);primaryKey" json:"id"`
	OwnerType   string `gorm:"size:30;not null;index:idx_documents_owner" json:"owner_type"`
	OwnerID     string `gorm:"type:char(36);not null;index:idx_documents_owner" json:"owner_id"`
	Category    string `gorm:"size:100;not null" json:"category"` // e.g. 'Facility agreement'
	Description string `gorm:"type:text" json:"description"`
	// A label such as "v2" for paperwork that is re-issued, and the date a
	// title, insurance or rates certificate stops being current. Both are
	// optional; an order's paperwork rarely carries either.
	Version     string  `gorm:"size:30" json:"version"`
	ExpiresAt   *string `gorm:"type:date" json:"expires_at"`
	FileName    string  `gorm:"size:255;not null" json:"file_name"`
	ContentType string  `gorm:"size:100;not null" json:"content_type"`
	SizeBytes   int64   `gorm:"not null" json:"size_bytes"`
	// SHA-256 of the stored bytes, so a download can be shown to be the file
	// that was uploaded.
	SHA256 string `gorm:"size:64;not null" json:"sha256"`
	// Where the bytes sit in the store. Never exposed: the download endpoint
	// is the only way to the file.
	StorageKey     string    `gorm:"size:500;not null;unique" json:"-"`
	UploadedByID   int64     `gorm:"not null" json:"uploaded_by_id"`
	UploadedByName string    `gorm:"size:255" json:"uploaded_by_name"`
	CreatedAt      time.Time `json:"created_at"`
}

/* ---- Accounting -------------------------------------------------------
   The accounting hub is double-entry: a Transaction is the business event a
   user captures, and posting it writes the two JournalEntry rows that move the
   ledger. Nothing reaches the financial statements until a second person posts
   it, and a posted entry is never rewritten — it is reversed by a linked
   contra transaction. */

// Ledger account classifications.
const (
	AccountAsset     = "ASSET"
	AccountLiability = "LIABILITY"
	AccountEquity    = "EQUITY"
	AccountIncome    = "INCOME"
	AccountExpense   = "EXPENSE"
)

// LedgerAccount is one line of the chart of accounts. The code is the key
// because journal entries, posting rules and statements all address accounts
// by their code rather than a surrogate id.
// Account levels. A CLASS or GROUP row is a heading the chart is organised
// under — "ASSETS", "Cash & Bank — Custody Accounts" — and is never posted
// to; only an ACCOUNT row is addressable by a transaction or journal entry.
const (
	AccountLevelClass   = "CLASS"
	AccountLevelGroup   = "GROUP"
	AccountLevelAccount = "ACCOUNT"
)

// Normal balance sides, as the firm's own chart of accounts states them.
const (
	NormalBalanceDebit  = "DR"
	NormalBalanceCredit = "CR"
)

// Which financial statement an account's balance feeds.
const (
	StatementBalanceSheet = "BS"
	StatementIncome       = "IS"
)

type LedgerAccount struct {
	Code string `gorm:"size:20;primaryKey" json:"code"`
	Name string `gorm:"size:150;not null" json:"name"`
	Type string `gorm:"size:20;not null;index" json:"type"`
	// Where this account sits in the chart: a Class or Group heading, or a
	// postable Account. Headings exist so the Chart of Accounts reads the way
	// the firm's own document does; postings only ever address an Account row.
	Level string `gorm:"size:10;not null;default:'ACCOUNT';index" json:"level"`
	// The heading immediately above this one — a Group's Class, an Account's
	// Group. Empty on a Class, which sits at the top.
	ParentCode string `gorm:"size:20;index" json:"parent_code"`
	// DR or CR — the side a healthy balance sits on, independent of Type: an
	// equity account can still carry a Dr balance (Profit Distributions to
	// Clients, a contra-equity drawings account), which Type alone can't say.
	NormalBalance string `gorm:"size:4" json:"normal_balance"`
	// BS or IS — which financial statement the balance feeds.
	Statement string `gorm:"size:4" json:"statement"`
	SubLedger string `gorm:"size:50" json:"sub_ledger"`
	Currency  string `gorm:"size:10;default:'MULTI'" json:"currency"`
	// Free text carried over from the firm's own chart — what the account is
	// for, what clears it, anything that would otherwise only live in a
	// spreadsheet comment.
	Notes string `gorm:"type:text" json:"notes"`
	// Set only on an account the posting engine provisioned for one specific
	// client — a trust-funds account under 2100, say. Lets the engine find
	// "this client's own account" again without parsing the name.
	ClientID  *string   `gorm:"type:char(36);index" json:"client_id,omitempty"`
	IsActive  bool      `gorm:"default:true" json:"is_active"`
	// A sub-ledger account — a deal is posted against it, not just a control
	// balance (Wakala/Sukuk/Private Financing/Investment Property, Accrued
	// Income) — so a line onboarding posts against it must name which
	// holding it belongs to. See services.ValidateOnboardingBatch.
	NeedsHolding bool      `gorm:"not null;default:false" json:"needs_holding"`
	CreatedAt    time.Time `json:"created_at"`
}

// Postable reports whether a transaction or journal entry may address this
// account directly — true for everything but a Class or Group heading.
func (a LedgerAccount) Postable() bool {
	return a.Level == AccountLevelAccount || a.Level == ""
}

// Transaction lifecycle. A journal is captured as DRAFT (the maker is still
// working on it) or PENDING (waiting for a checker); a different person posts
// it, which is the point the journal entries are written. A checker — or the
// maker withdrawing it — can REJECT a draft or pending journal instead, which
// keeps it on record with no accounting effect. A POSTED journal is never
// edited: a reversal journal backs it out, and once that reversal posts the
// original is marked REVERSED.
const (
	TxnDraft    = "DRAFT"
	TxnPending  = "PENDING"
	TxnPosted   = "POSTED"
	TxnReversed = "REVERSED"
	TxnRejected = "REJECTED"
)

// Journal line categories: what a line on a custody cash account did to the
// client's money, which is what the client funds statement buckets by —
// opening + receipts − investments + proceeds − fees − withdrawals ± transfers.
// Alloc marks the automatic allocation of a client journal's net profit or
// loss to the client's trust funds.
const (
	LineReceipt    = "receipt"
	LineInvestment = "investment"
	LineProceeds   = "proceeds"
	LineFee        = "fee"
	LineWithdrawal = "withdrawal"
	LineTransfer   = "transfer"
	LineOpening    = "opening"
	LineAlloc      = "alloc"
)

// JournalLine is one line of a journal before it is posted: the account, the
// amount in the journal's own currency and in base currency, and the
// dimensions the line belongs to. Held on the Transaction while the journal
// is a draft or pending, and written out as JournalEntry rows when it posts.
type JournalLine struct {
	Account string `json:"account"`
	// In the journal's own currency.
	Debit  float64 `json:"debit"`
	Credit float64 `json:"credit"`
	// Restated into base currency at the journal's rate.
	BaseDebit  float64 `json:"base_debit"`
	BaseCredit float64 `json:"base_credit"`

	ClientID      string `json:"client_id,omitempty"`
	PortfolioID   string `json:"portfolio_id,omitempty"`
	CustodianID   string `json:"custodian_id,omitempty"`
	OrderID       string `json:"order_id,omitempty"`
	InvestmentRef string `json:"investment_ref,omitempty"`
	Category      string `json:"category,omitempty"`
	Narrative     string `json:"narrative,omitempty"`
}

// JournalLines is stored as one jsonb column on the journal header.
type JournalLines []JournalLine

func (l JournalLines) Value() (driver.Value, error) {
	if len(l) == 0 {
		return nil, nil
	}
	return json.Marshal(l)
}

func (l *JournalLines) Scan(value any) error {
	return scanJSON(value, l, "journal lines")
}

// StringList is a list of strings stored as one jsonb column.
type StringList []string

func (s StringList) Value() (driver.Value, error) {
	if len(s) == 0 {
		return nil, nil
	}
	return json.Marshal(s)
}

func (s *StringList) Scan(value any) error {
	return scanJSON(value, s, "string list")
}

// JSONMap is a small bag of keyed values stored as one jsonb column.
type JSONMap map[string]any

func (m JSONMap) Value() (driver.Value, error) {
	if len(m) == 0 {
		return nil, nil
	}
	return json.Marshal(m)
}

func (m *JSONMap) Scan(value any) error {
	return scanJSON(value, m, "json map")
}

// scanJSON reads a jsonb column into target, treating NULL as empty.
func scanJSON(value any, target any, what string) error {
	if value == nil {
		return nil
	}
	var raw []byte
	switch typed := value.(type) {
	case []byte:
		raw = typed
	case string:
		raw = []byte(typed)
	default:
		return fmt.Errorf("cannot read %s from %T", what, value)
	}
	if len(raw) == 0 {
		return nil
	}
	return json.Unmarshal(raw, target)
}

// Transaction types recognised by the posting engine.
const (
	TxnTypeReceipt    = "RECEIPT"
	TxnTypeInvestment = "INVESTMENT"
	// Profit recognised as earned and owed to the client — raises the
	// client-money liability against a receivable from whoever owes it (the
	// bank, on a Wakala fixed deposit). Not cash: nothing has been paid yet.
	TxnTypeProfit = "PROFIT"
	// Cash actually landing in custody against profit already recognised —
	// clears the receivable above, rather than touching client funds again.
	// For a Wakala fixed deposit this is the bank's payout net of the
	// withholding it deducts at source; see fixed_deposit_profit.go.
	TxnTypeProfitReceived = "PROFIT_RECEIVED"
	TxnTypeFee            = "FEE"
	TxnTypeWithdrawal     = "WITHDRAWAL"
	TxnTypeTransfer       = "TRANSFER"
	TxnTypeJournal        = "JOURNAL"
	// A line of a client's historical position, captured before this system
	// existed — see OpeningBalanceBatch. Posts against the Opening Balance
	// Equity pivot (AccOpeningBalanceEquity) rather than a counter-account of
	// its own, since the batch it belongs to is what actually balances.
	TxnTypeOpeningBalance = "OPENING_BALANCE"
)

// Transaction is the single capture point behind the client funds ledger, the
// general ledger and the audit trail.
type Transaction struct {
	ID        string `gorm:"type:char(36);primaryKey" json:"id"`
	Reference string `gorm:"size:60;not null;index" json:"reference"`
	TxnType   string `gorm:"size:20;not null;index" json:"txn_type"`
	// Stored as a date string for the same reason as Order.MaturityDate: the
	// column is a date, and Go's zero time would land in year 1.
	TxnDate string `gorm:"type:date;not null;index" json:"txn_date"`
	// Nullable so a house journal (an operating expense, say) can be posted
	// without belonging to any client portfolio.
	PortfolioID *string `gorm:"type:char(36);index" json:"portfolio_id"`
	ClientID    *string `gorm:"type:char(36);index" json:"client_id"`
	// Links an investment or profit movement back to the order that caused it,
	// which is what lets investment accounting show profit received per trade.
	OrderID *string `gorm:"type:char(36);index" json:"order_id"`
	// The receiving portfolio on a TRANSFER. A transfer is one event with two
	// sides, so the funds ledger debits PortfolioID and credits this one; a
	// one-sided transfer would leave client money unaccounted for.
	CounterPortfolioID *string `gorm:"type:char(36);index" json:"counter_portfolio_id"`

	Currency string  `gorm:"size:10;not null;default:'USD'" json:"currency"`
	Amount   float64 `gorm:"type:decimal(18,2);not null" json:"amount"`
	FXRate   float64 `gorm:"type:decimal(18,6);not null;default:1" json:"fx_rate"`
	// Amount restated into the reporting currency. The general ledger is kept
	// in base currency only; the transaction currency is retained for the
	// client statement.
	BaseAmount float64 `gorm:"type:decimal(18,2);not null" json:"base_amount"`

	DebitAccount  string `gorm:"size:20;not null" json:"debit_account"`
	CreditAccount string `gorm:"size:20;not null" json:"credit_account"`
	Narration     string `gorm:"type:text" json:"narration"`
	DocumentURL   string `gorm:"size:500" json:"document_url"`

	Status    string     `gorm:"size:20;not null;default:'PENDING';index" json:"status"`
	MakerID   int64      `gorm:"not null" json:"maker_id"`
	CheckerID *int64     `json:"checker_id"`
	PostedAt  *time.Time `json:"posted_at"`
	// Set on the contra transaction a reversal creates, pointing at the
	// transaction it backs out. The original is left exactly as posted.
	ReversalOfID *string   `gorm:"type:char(36);index" json:"reversal_of_id"`
	CreatedAt    time.Time `json:"created_at"`

	// Which module raised the journal (CLIENT_FUNDS, INVESTMENT, PROPERTY,
	// RECEIVABLES, PAYABLES, BANKING, MANUAL, OPENING_BALANCE, VALUATION,
	// REVERSAL) and what for (ORDER_PLACEMENT, FD_ACCRUAL…). Purpose is what
	// the journal hooks key on, so a module's own record follows its
	// journal's approval, rejection and reversal.
	Source  string  `gorm:"size:30;index" json:"source,omitempty"`
	Purpose string  `gorm:"size:40;index" json:"purpose,omitempty"`
	Meta    JSONMap `gorm:"type:jsonb" json:"meta,omitempty"`
	// The journal's lines while it is a draft or pending. Posting writes them
	// out as JournalEntry rows; journal_entries only ever holds posted lines,
	// which is what keeps every ledger report free of unapproved figures.
	ProposedLines JournalLines `gorm:"type:jsonb" json:"lines,omitempty"`
	// Warnings raised against the journal at capture — an investment policy
	// limit it would breach, cash it would overdraw while the ledger is not
	// yet the book of record. Flagged for the checker, not a refusal.
	Exceptions StringList `gorm:"type:jsonb" json:"exceptions,omitempty"`
	// Funds and holdings brought forward at go-live rather than a movement in
	// the period: shown as opening funds, never as a receipt.
	IsOpening bool `gorm:"not null;default:false" json:"is_opening"`

	RejectedByID    *int64     `json:"rejected_by_id,omitempty"`
	RejectedAt      *time.Time `json:"rejected_at,omitempty"`
	RejectionReason string     `gorm:"type:text" json:"rejection_reason,omitempty"`
}

// Journal entry sides.
const (
	SideDebit  = "DEBIT"
	SideCredit = "CREDIT"
)

// JournalEntry is one leg of a posted transaction. Two rows share an EntryNo:
// the debit and the credit. Keeping the legs as separate rows makes the trial
// balance a group-by rather than a special case.
type JournalEntry struct {
	ID            string    `gorm:"type:char(36);primaryKey" json:"id"`
	EntryNo       string    `gorm:"size:30;not null;index" json:"entry_no"`
	TransactionID string    `gorm:"type:char(36);not null;index" json:"transaction_id"`
	EntryDate     string    `gorm:"type:date;not null;index" json:"entry_date"`
	Narrative     string    `gorm:"type:text" json:"narrative"`
	AccountCode   string    `gorm:"size:20;not null;index" json:"account_code"`
	Side          string    `gorm:"size:10;not null" json:"side"`
	Amount        float64   `gorm:"type:decimal(18,2);not null" json:"amount"`
	Currency      string    `gorm:"size:10;not null;default:'USD'" json:"currency"`
	CreatedAt     time.Time `json:"created_at"`

	// The line's dimensions: whose money it is, which portfolio, which
	// custodian holds it, and which investment it belongs to. Balances by
	// client, portfolio, custodian or investment are sums over these.
	ClientID      *string `gorm:"type:char(36);index" json:"client_id,omitempty"`
	PortfolioID   *string `gorm:"type:char(36);index" json:"portfolio_id,omitempty"`
	CustodianID   *string `gorm:"type:char(36);index" json:"custodian_id,omitempty"`
	OrderID       *string `gorm:"type:char(36);index" json:"order_id,omitempty"`
	InvestmentRef string  `gorm:"size:60;index" json:"investment_ref,omitempty"`
	// See the Line* constants.
	Category      string `gorm:"size:20;index" json:"category,omitempty"`
	LineNarrative string `gorm:"type:text" json:"line_narrative,omitempty"`
	// The line in the journal's own currency. Amount above is base currency.
	NativeAmount   float64 `gorm:"type:decimal(18,2);not null;default:0" json:"native_amount"`
	NativeCurrency string  `gorm:"size:10" json:"native_currency,omitempty"`
	FXRate         float64 `gorm:"type:decimal(18,6);not null;default:1" json:"fx_rate"`
}

// SystemSetting is one firm-wide switch an administrator can change without
// a release: whether postings need a second person, and which source the
// AUM and cash figures are read from while the ledger takes over.
type SystemSetting struct {
	Key         string    `gorm:"size:60;primaryKey" json:"key"`
	Value       string    `gorm:"size:200;not null" json:"value"`
	UpdatedByID *int64    `json:"updated_by_id,omitempty"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// Billing sub-ledger statuses. An invoice or bill opens unpaid, moves to
// PART_PAID as money is applied, and closes at PAID once the balance is nil.
const (
	BillingOpen     = "OPEN"
	BillingPartPaid = "PART_PAID"
	BillingPaid     = "PAID"
)

// Invoice is one accounts-receivable item — rent, a management fee, or other
// income the firm has billed. Raising it accrues income against receivables;
// each payment clears the receivable into cash. Paid never exceeds Amount, so
// the outstanding balance is Amount − Paid.
type Invoice struct {
	ID       string  `gorm:"type:char(36);primaryKey" json:"id"`
	Number   string  `gorm:"size:40;not null;uniqueIndex" json:"number"`
	Customer string  `gorm:"size:200;not null" json:"customer"`
	ClientID *string `gorm:"type:char(36);index" json:"client_id"`
	// Set on a rent invoice: the lease it bills and the property the lease is
	// on. Rent is collected through the same receivable as any other invoice;
	// these links are what let the property module show it per lease.
	LeaseID    *string `gorm:"type:char(36);index" json:"lease_id"`
	PropertyID *string `gorm:"type:char(36);index" json:"property_id"`
	// The period a recurring invoice covers, e.g. "2026-09" or "Q3 2026".
	Period        string    `gorm:"size:40" json:"period"`
	Kind          string    `gorm:"size:60" json:"kind"`
	IssueDate     string    `gorm:"type:date;not null;index" json:"issue_date"`
	DueDate       string    `gorm:"type:date;index" json:"due_date"`
	IncomeAccount string    `gorm:"size:20;not null" json:"income_account"`
	Currency      string    `gorm:"size:10;not null;default:'USD'" json:"currency"`
	Amount        float64   `gorm:"type:decimal(18,2);not null" json:"amount"`
	Paid          float64   `gorm:"type:decimal(18,2);not null;default:0" json:"paid"`
	Status        string    `gorm:"size:20;not null;index" json:"status"`
	Description   string    `gorm:"type:text" json:"description"`
	CreatedBy     int64     `json:"created_by"`
	CreatedAt     time.Time `json:"created_at"`

	// Set on a rent invoice raised from the rent schedule: the untaxed lines
	// it was built from, the sales tax on them, and how the rent and parking
	// line (never the service charge) divided between the client and SIBK —
	// the breakdown the bill itself shows, kept rather than re-derived so a
	// posted bill's own figures never drift from what the tenant was shown.
	// All zero on any invoice raised the plain way, where none of this
	// applies.
	RentAmount    float64 `gorm:"type:decimal(18,2);not null;default:0" json:"rent_amount,omitempty"`
	ServiceAmount float64 `gorm:"type:decimal(18,2);not null;default:0" json:"service_amount,omitempty"`
	TaxAmount     float64 `gorm:"type:decimal(18,2);not null;default:0" json:"tax_amount,omitempty"`
	ClientShare   float64 `gorm:"type:decimal(18,2);not null;default:0" json:"client_share,omitempty"`
	SIBKShare     float64 `gorm:"type:decimal(18,2);not null;default:0" json:"sibk_share,omitempty"`
}

// Bill is one accounts-payable item — a supplier or operating cost the firm
// owes. Entering it accrues the expense against payables; each payment clears
// the payable out of cash.
type Bill struct {
	ID       string `gorm:"type:char(36);primaryKey" json:"id"`
	Number   string `gorm:"size:40;not null;uniqueIndex" json:"number"`
	Supplier string `gorm:"size:200;not null" json:"supplier"`
	Category string `gorm:"size:80" json:"category"`
	// Set when the cost belongs to an investment property, so the property
	// module can show it against the asset.
	PropertyID     *string   `gorm:"type:char(36);index" json:"property_id"`
	IssueDate      string    `gorm:"type:date;not null;index" json:"issue_date"`
	DueDate        string    `gorm:"type:date;index" json:"due_date"`
	ExpenseAccount string    `gorm:"size:20;not null" json:"expense_account"`
	Currency       string    `gorm:"size:10;not null;default:'USD'" json:"currency"`
	Amount         float64   `gorm:"type:decimal(18,2);not null" json:"amount"`
	Paid           float64   `gorm:"type:decimal(18,2);not null;default:0" json:"paid"`
	Status         string    `gorm:"size:20;not null;index" json:"status"`
	Description    string    `gorm:"type:text" json:"description"`
	CreatedBy      int64     `json:"created_by"`
	CreatedAt      time.Time `json:"created_at"`
}

/* ---- Investment property --------------------------------------------
   A property is an asset the fund holds directly. Tenants lease it, rent is
   billed through the receivables ledger and costs through payables, so the
   module keeps no ledger of its own: these tables hold the asset, the parties
   and the contracts, and link to the invoices, bills and documents the rest
   of the system already keeps. Amounts are in the base currency, like every
   other balance. */

// What kind of building it is. The register filters and groups on this, so
// it is a closed list rather than free text.
const (
	PropertyOffice      = "Commercial Office"
	PropertyRetail      = "Retail"
	PropertyIndustrial  = "Industrial"
	PropertyResidential = "Residential"
	PropertyLand        = "Land"
	PropertyMixedUse    = "Mixed-use"
)

// Who holds the title. Free text is not accepted: the four below are the
// only arrangements the bank uses.
const (
	HeldBySPV     = "SPV (property holding company)"
	HeldByNominee = "Custodian nominee"
	HeldByBank    = "Salaam Investment Bank"
	HeldByClient  = "Client directly"
)

type Property struct {
	ID string `gorm:"type:char(36);primaryKey" json:"id"`
	// PROP-0001, drawn in the order properties were registered.
	Reference string `gorm:"size:20;index" json:"reference"`
	Name      string `gorm:"size:200;not null;uniqueIndex" json:"name"`
	Type      string `gorm:"size:40" json:"type"`
	Location  string `gorm:"size:200" json:"location"`
	// The registered title the building sits on — "LR No. 209/1234".
	TitleNumber      string  `gorm:"size:120" json:"title_number"`
	AcquisitionValue float64 `gorm:"type:decimal(18,2);not null;default:0" json:"acquisition_value"`
	// Legal fees, stamp duty, agency fees — whatever else it cost to get the
	// property onto the register, over and above AcquisitionValue. Added to
	// it to reach the total cost basis carried on the register.
	OtherCosts float64 `gorm:"type:decimal(18,2);not null;default:0" json:"other_costs"`
	// Set on the property and inherited by its leases, bills and valuations,
	// so a total is never struck across two currencies.
	Currency string `gorm:"size:10;not null;default:'USD'" json:"currency"`
	// When it was bought, who holds the title, and the portfolio it is
	// allocated to — nil being the fund itself rather than any one mandate.
	AcquisitionDate *string `gorm:"type:date" json:"acquisition_date"`
	HeldBy          string  `gorm:"size:60" json:"held_by"`
	PortfolioID     *string `gorm:"type:char(36);index" json:"portfolio_id"`
	// Kept in step with the latest valuation; the valuation history is the
	// record of how it got here.
	CurrentValue float64 `gorm:"type:decimal(18,2);not null;default:0" json:"current_value"`
	// The valuation CurrentValue came from, and who signed it.
	ValuationDate *string `gorm:"type:date" json:"valuation_date"`
	Valuer        string  `gorm:"size:150" json:"valuer"`
	// Nullable: a date column rejects "".
	NextValuation *string `gorm:"type:date" json:"next_valuation"`
	// The lettable area a lease's leasable area is checked against, and
	// occupancy % is derived from. Blank on a property captured before this
	// existed, which leaves occupancy uncalculated rather than guessed at.
	LettableAreaSqft float64 `gorm:"type:decimal(18,2);not null;default:0" json:"lettable_area_sqft"`
	// Marked disposed rather than deleted once it has leases or bills on file.
	Disposed  bool      `gorm:"not null;default:false" json:"disposed"`
	CreatedBy int64     `json:"created_by"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`

	// Carried through from a ClientHolding once onboarding promotes it to a
	// live property record — see services.ApproveOnboardingBatch. Blank on
	// every property registered the ordinary way through CreateProperty.
	ExternalRef    string `gorm:"size:120" json:"external_ref,omitempty"`
	ShariahCertRef string `gorm:"size:120" json:"shariah_cert_ref,omitempty"`
}

// Tenant is a party that leases property from the fund. It is kept apart
// from the client register: a tenant owes the fund rent, a client entrusts
// it with money, and the two are rarely the same party.
type Tenant struct {
	ID           string    `gorm:"type:char(36);primaryKey" json:"id"`
	Name         string    `gorm:"size:200;not null;uniqueIndex" json:"name"`
	ContactName  string    `gorm:"size:150" json:"contact_name"`
	ContactEmail string    `gorm:"size:255" json:"contact_email"`
	ContactPhone string    `gorm:"size:50" json:"contact_phone"`
	Notes        string    `gorm:"type:text" json:"notes"`
	CreatedBy    int64     `json:"created_by"`
	CreatedAt    time.Time `json:"created_at"`
}

// How often a lease bills its rent.
const (
	RentMonthly    = "MONTHLY"
	RentQuarterly  = "QUARTERLY"
	RentSemiAnnual = "SEMI_ANNUAL"
	RentAnnual     = "ANNUAL"
)

// Lease is one tenant's contract on one property. Whether it is active,
// upcoming or expired is read off the dates rather than stored.
//
// The fields below AnnualRent are the commercial terms a rent schedule is
// worked out from — area by rate, escalating each anniversary, billed a
// quarter in advance. They are optional: a lease that states none is a flat
// AnnualRent billed on its Frequency, which is how every lease on the book
// was captured before the schedule existed, and still bills correctly. See
// services/rent_schedule.go.
type Lease struct {
	ID         string    `gorm:"type:char(36);primaryKey" json:"id"`
	PropertyID string    `gorm:"type:char(36);not null;index" json:"property_id"`
	TenantID   string    `gorm:"type:char(36);not null;index" json:"tenant_id"`
	StartDate  string    `gorm:"type:date;not null" json:"start_date"`
	EndDate    string    `gorm:"type:date;not null" json:"end_date"`
	AnnualRent float64   `gorm:"type:decimal(18,2);not null" json:"annual_rent"`
	Frequency  string    `gorm:"size:20;not null" json:"frequency"`
	CreatedBy  int64     `json:"created_by"`
	CreatedAt  time.Time `json:"created_at"`
	// The term in whole months. Kept in step with StartDate/EndDate: setting
	// any one of the three on an update recomputes whichever of the other
	// two was not itself just given. Blank (zero) on a lease captured before
	// this existed, which is read off the dates instead.
	TermMonths int `gorm:"not null;default:0" json:"term_months"`

	// Lettable area the rent is struck on, and the two rates per square
	// foot: what the tenant pays for rent and parking, and the service
	// charge billed alongside it. The service charge is billed but never
	// shared — it reimburses a cost rather than earning anything.
	AreaSqft           float64 `gorm:"type:decimal(18,2);not null;default:0" json:"area_sqft"`
	RentRatePerSqft    float64 `gorm:"type:decimal(18,4);not null;default:0" json:"rent_rate_per_sqft"`
	ServiceRatePerSqft float64 `gorm:"type:decimal(18,4);not null;default:0" json:"service_rate_per_sqft"`
	// Whether the rates above are quoted per month or per quarter. A
	// monthly rate bills three months to a quarterly invoice; a quarterly
	// one bills as stated. See RateBasisMonthly.
	RateBasis string `gorm:"size:10;not null;default:'MONTHLY'" json:"rate_basis"`
	// Put up by this much on each lease anniversary.
	EscalationPct float64 `gorm:"type:decimal(6,3);not null;default:0" json:"escalation_pct"`
	// Whether the escalation lifts the service charge too, or the rent
	// alone. Most leases escalate the rent only.
	EscalateService bool `gorm:"not null;default:false" json:"escalate_service"`
	// The client's share of the rent — not of the service charge. Blank
	// (zero) on a lease captured before the split existed, which the
	// schedule reads as the firm's standard share rather than as nothing.
	ClientSharePct float64 `gorm:"type:decimal(5,2);not null;default:0" json:"client_share_pct"`
	// Renegotiations of that share, and of the rent rate, each effective
	// from the start of a month — "2026-08=80;2027-01=60". Stored as one
	// string for the same reason a facility's are: they are read together,
	// written rarely, and never queried on.
	ShareChanges string `gorm:"type:text" json:"share_changes"`
	RateChanges  string `gorm:"type:text" json:"rate_changes"`

	// Where the tenant pays. RentCustodianID points at the custodian
	// register and RentCustodian carries the name alongside it, the same
	// pairing a portfolio keeps — reconciliation matches a receipt against
	// the statement this custodian sends, so the name has to be the
	// register's own rather than one typed afresh on every lease. The
	// account is that custodian's collection account.
	RentCustodianID *string `gorm:"type:char(36);index" json:"rent_custodian_id"`
	RentCustodian   string  `gorm:"size:150" json:"rent_custodian"`
	RentAccount     string  `gorm:"size:150" json:"rent_account"`
}

// How a lease's rates are quoted. Quarterly is kept alongside Annual for the
// leases already captured against it; Annual is what the spec itself names —
// a per-year rate billed by dividing it by 12.
const (
	RateBasisMonthly   = "MONTHLY"
	RateBasisQuarterly = "QUARTERLY"
	RateBasisAnnual    = "ANNUAL"
)

// PropertyValuation is one revaluation. Recording it moves the property's
// current value; the previous value is copied here so the history stands
// even after the next valuation moves it again.
type PropertyValuation struct {
	ID            string    `gorm:"type:char(36);primaryKey" json:"id"`
	PropertyID    string    `gorm:"type:char(36);not null;index" json:"property_id"`
	ValuationDate string    `gorm:"type:date;not null" json:"valuation_date"`
	Valuer        string    `gorm:"size:200" json:"valuer"`
	PreviousValue float64   `gorm:"type:decimal(18,2);not null" json:"previous_value"`
	CurrentValue  float64   `gorm:"type:decimal(18,2);not null" json:"current_value"`
	NextValuation *string   `gorm:"type:date" json:"next_valuation"`
	CreatedBy     int64     `json:"created_by"`
	CreatedAt     time.Time `json:"created_at"`
}

// AuditLog is the append-only record behind the audit trail screen. Nothing
// updates or deletes a row here.
type AuditLog struct {
	ID        string `gorm:"type:char(36);primaryKey" json:"id"`
	EntityID  string `gorm:"size:36;index" json:"entity_id,omitempty"`
	UserID    *int64 `gorm:"index" json:"user_id"`
	UserName  string `gorm:"size:255" json:"user_name"`
	Module    string `gorm:"size:50;index" json:"module"`
	Action    string `gorm:"size:150" json:"action"`
	Reference string `gorm:"size:120" json:"reference"`
	Detail    string `gorm:"type:text" json:"detail"`
	Source    string `gorm:"size:50" json:"source"`

	// What changed, and what it changed from and to — Conduct of Business
	// reg 33, and docs/GAP_ANALYSIS.md §4, which flagged that Detail alone
	// cannot answer "what was it before".
	//
	// Nullable, and written only by RecordAuditChange: every entry already on
	// file reads NULL here, and the forty-odd callers of RecordAudit keep
	// working unchanged. JSON rather than text so a value of any shape — a
	// number, a date, a whole nested record — round-trips without each caller
	// inventing a format.
	FieldName string  `gorm:"size:80" json:"field_name,omitempty"`
	OldValue  *string `gorm:"type:jsonb" json:"old_value,omitempty"`
	NewValue  *string `gorm:"type:jsonb" json:"new_value,omitempty"`

	CreatedAt time.Time `gorm:"index" json:"created_at"`
}

/* ---- Foreign exchange -------------------------------------------------
   The Central Bank of Kenya publishes an indicative mean rate per currency
   each business day and offers no API, so the service scrapes it. Every rate
   it uses is stored: a statement or valuation produced today has to reproduce
   identically next year, which it cannot do if the rate is re-fetched at read
   time. Storing it also means a CBK outage degrades to yesterday's published
   rate rather than to no dashboard. */

// ExchangeRate is one currency's indicative mean against the shilling on one
// published date.
type ExchangeRate struct {
	ID string `gorm:"type:char(36);primaryKey" json:"id"`
	// ISO code, normalised from the label CBK publishes under.
	Currency string `gorm:"size:10;not null;uniqueIndex:idx_fx_currency_date" json:"currency"`
	// The date CBK published the rate for, not the date it was fetched. Rates
	// exist on business days only, so this is frequently before today.
	RateDate string `gorm:"type:date;not null;uniqueIndex:idx_fx_currency_date" json:"rate_date"`
	// Shillings per one unit of Currency, the direction CBK quotes in.
	KESPerUnit float64 `gorm:"type:decimal(18,6);not null" json:"kes_per_unit"`
	Source     string  `gorm:"size:60;not null" json:"source"`
	// The raw label the rate was published under, kept so a renamed row on the
	// CBK side is diagnosable rather than merely missing.
	SourceLabel string    `gorm:"size:60" json:"source_label"`
	FetchedAt   time.Time `json:"fetched_at"`
}
