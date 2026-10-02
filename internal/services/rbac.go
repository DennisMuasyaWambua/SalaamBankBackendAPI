package services

import (
	"log/slog"
	"time"

	"fundmanagementbackend/internal/models"
)

// Permission names follow a resource:action convention and are the values held
// in the permissions table of the ERD.
const (
	PermDashboardRead    = "dashboard:read"
	PermClientsRead      = "clients:read"
	PermClientsWrite     = "clients:write"
	PermClientsVerifyKYC = "clients:verify_kyc"
	PermPortfoliosRead   = "portfolios:read"
	PermPortfoliosWrite  = "portfolios:write"
	PermOrdersRead       = "orders:read"
	PermOrdersCreate     = "orders:create"
	PermOrdersCheck      = "orders:check"
	PermOrdersApprove    = "orders:approve"
	PermApprovalsRead    = "approvals:read"
	PermShariahReview    = "shariah:review"
	PermRiskRead         = "risk:read"
	PermComplianceRead   = "compliance:read"
	PermReportsGenerate  = "reports:generate"
	PermAuditRead        = "audit:read"
	PermAccountingRead   = "accounting:read"
	PermAccountingWrite  = "accounting:write"
	PermAccountingPost   = "accounting:post"
	PermAdminUsers       = "admin:users"
	PermAdminRoles       = "admin:roles"

	// The two risk assessments, each with its own owner: Compliance screens
	// the entity, Finance assesses the books.
	PermComplianceRiskRead   = "compliance_risk:read"
	PermComplianceRiskScreen = "compliance_risk:screen"
	PermComplianceRiskDecide = "compliance_risk:decide"
	PermFinancialRiskRead    = "financial_risk:read"
	PermFinancialRiskAssess  = "financial_risk:assess"
	PermFinancialRiskReview  = "financial_risk:review"

	// The KYC override for a new client below the threshold.
	PermKycExceptionRequest = "kyc:exception_request"
	PermKycExceptionApprove = "kyc:exception_approve"

	// The onboarding process. Submitting a file is part of capturing it and
	// rides on clients:write; the two decisions that follow belong to desks
	// that do not capture files, which is the point of separating them:
	// legal approves the onboarding, finance executes the agreement and puts
	// the client on the books.
	PermOnboardingApprove  = "onboarding:approve"
	PermOnboardingActivate = "onboarding:activate"

	// The Board's risk appetite limits: editable by Admin, CEO or Finance
	// Manager, published with the Board approval recorded.
	PermRiskAppetiteRead    = "risk_appetite:read"
	PermRiskAppetiteWrite   = "risk_appetite:write"
	PermRiskAppetitePublish = "risk_appetite:publish"

	// Investment policy, the asset class universe and the funds.
	PermIPSRead                  = "ips:read"
	PermIPSWrite                 = "ips:write"
	PermIPSPublish               = "ips:publish"
	PermAssetClassesWrite        = "asset_classes:write"
	PermFundsRead                = "funds:read"
	PermFundsWrite               = "funds:write"
	PermFundsAssignClients       = "funds:assign_clients"
	PermFundsHoldingsWrite       = "funds:holdings_write"
	PermPortfoliosActivate       = "portfolios:activate"
	PermPortfoliosAllocate       = "portfolios:allocate"
	PermPortfoliosAssign         = "portfolios:assign"
	PermPortfoliosPartialApprove = "portfolios:partial_approve"
	PermPortfoliosLegacyImport   = "portfolios:legacy_import"
)

// AllPermissions is the catalogue seeded into the permissions table.
var AllPermissions = []string{
	PermDashboardRead,
	PermClientsRead,
	PermClientsWrite,
	PermClientsVerifyKYC,
	PermPortfoliosRead,
	PermPortfoliosWrite,
	PermOrdersRead,
	PermOrdersCreate,
	PermOrdersCheck,
	PermOrdersApprove,
	PermApprovalsRead,
	PermShariahReview,
	PermRiskRead,
	PermComplianceRead,
	PermReportsGenerate,
	PermAuditRead,
	PermAccountingRead,
	PermAccountingWrite,
	PermAccountingPost,
	PermAdminUsers,
	PermAdminRoles,
	PermComplianceRiskRead,
	PermComplianceRiskScreen,
	PermComplianceRiskDecide,
	PermFinancialRiskRead,
	PermFinancialRiskAssess,
	PermFinancialRiskReview,
	PermKycExceptionRequest,
	PermKycExceptionApprove,
	PermOnboardingApprove,
	PermOnboardingActivate,
	PermRiskAppetiteRead,
	PermRiskAppetiteWrite,
	PermRiskAppetitePublish,
	PermIPSRead,
	PermIPSWrite,
	PermIPSPublish,
	PermAssetClassesWrite,
	PermFundsRead,
	PermFundsWrite,
	PermFundsAssignClients,
	PermFundsHoldingsWrite,
	PermPortfoliosActivate,
	PermPortfoliosAllocate,
	PermPortfoliosAssign,
	PermPortfoliosPartialApprove,
	PermPortfoliosLegacyImport,
}

const (
	RoleAdmin          = "ADMIN"
	RoleCEO            = "CEO"
	RoleDirector       = "DIRECTOR"
	RoleFinanceManager = "FINANCE MANAGER"
	RoleRisk           = "RISK"
	RoleLegal          = "LEGAL"
	RoleAccount        = "ACCOUNT"
	RoleDefaultUser    = "DEFAULT USER"
	// Added with the Funds module: the manager who builds portfolios, the
	// user a portfolio is allocated to, and the clerk who captures files.
	RolePortfolioManager = "PORTFOLIO MANAGER"
	RolePortfolioUser    = "PORTFOLIO USER"
	RoleOnboardingClerk  = "ONBOARDING CLERK"
)

// RolePermissions maps each seeded role onto its grants. Segregation of duties
// is enforced here: the role that creates an order cannot also approve it.
var RolePermissions = map[string][]string{
	RoleAdmin: AllPermissions,

	RoleCEO: {
		PermDashboardRead, PermClientsRead, PermPortfoliosRead, PermOrdersRead,
		PermOrdersApprove, PermApprovalsRead, PermRiskRead, PermComplianceRead,
		PermReportsGenerate, PermAuditRead, PermAccountingRead,
		PermComplianceRiskRead, PermFinancialRiskRead, PermFinancialRiskReview,
		PermKycExceptionApprove, PermRiskAppetiteRead, PermRiskAppetiteWrite,
		PermRiskAppetitePublish, PermIPSRead, PermIPSWrite, PermIPSPublish,
		PermFundsRead, PermPortfoliosActivate, PermPortfoliosPartialApprove,
	},

	RoleDirector: {
		PermDashboardRead, PermClientsRead, PermPortfoliosRead, PermOrdersRead,
		PermOrdersApprove, PermApprovalsRead, PermRiskRead, PermComplianceRead,
		PermReportsGenerate, PermAuditRead, PermAccountingRead,
		PermComplianceRiskRead, PermFinancialRiskRead, PermRiskAppetiteRead,
		PermIPSRead, PermFundsRead,
	},

	// Accounting mirrors the order blotter's split: the accountant captures a
	// movement and the finance manager posts it, so no one person can move
	// client money into the ledger unaided.
	RoleFinanceManager: {
		PermDashboardRead, PermClientsRead, PermClientsWrite,
		PermPortfoliosRead, PermPortfoliosWrite,
		PermOrdersRead, PermOrdersCreate, PermApprovalsRead, PermReportsGenerate,
		PermAccountingRead, PermAccountingPost, PermAuditRead,
		PermComplianceRiskRead, PermFinancialRiskRead, PermFinancialRiskReview,
		PermKycExceptionRequest, PermOnboardingActivate,
		PermRiskAppetiteRead, PermRiskAppetiteWrite,
		PermRiskAppetitePublish, PermIPSRead, PermIPSWrite, PermIPSPublish,
		PermAssetClassesWrite, PermFundsRead, PermFundsWrite,
		PermFundsAssignClients, PermFundsHoldingsWrite,
		PermPortfoliosActivate, PermPortfoliosAllocate, PermPortfoliosAssign,
		PermPortfoliosPartialApprove, PermPortfoliosLegacyImport,
	},

	RoleRisk: {
		PermDashboardRead, PermClientsRead, PermPortfoliosRead, PermOrdersRead,
		PermOrdersCheck, PermApprovalsRead, PermRiskRead, PermComplianceRead,
		PermAccountingRead, PermClientsVerifyKYC,
		PermComplianceRiskRead, PermComplianceRiskScreen, PermComplianceRiskDecide,
		PermFinancialRiskRead, PermKycExceptionApprove,
		PermRiskAppetiteRead, PermIPSRead, PermFundsRead,
	},

	// Legal approves the onboarding itself: the decision the process puts
	// between the risk assessment and activation. It reads the file and the
	// risk work behind it but captures neither, so the desk that approves a
	// client is never the desk that built their file.
	RoleLegal: {
		PermDashboardRead, PermClientsRead, PermComplianceRead, PermAuditRead,
		PermShariahReview, PermComplianceRiskRead, PermFinancialRiskRead,
		PermOnboardingApprove, PermRiskAppetiteRead, PermIPSRead,
	},

	RoleAccount: {
		PermDashboardRead, PermClientsRead, PermClientsWrite, PermClientsVerifyKYC,
		PermPortfoliosRead, PermOrdersRead, PermReportsGenerate,
		PermAccountingRead, PermAccountingWrite, PermAuditRead,
		PermFinancialRiskRead, PermFinancialRiskAssess, PermComplianceRiskRead,
		PermRiskAppetiteRead, PermIPSRead, PermFundsRead, PermFundsHoldingsWrite,
	},

	// Builds portfolios and their allocations, and runs the funds they sit in.
	RolePortfolioManager: {
		PermDashboardRead, PermClientsRead, PermPortfoliosRead, PermPortfoliosWrite,
		PermPortfoliosAllocate, PermPortfoliosAssign, PermOrdersRead, PermOrdersCreate,
		PermReportsGenerate, PermComplianceRiskRead, PermFinancialRiskRead,
		PermKycExceptionRequest, PermRiskAppetiteRead, PermIPSRead, PermIPSWrite,
		PermFundsRead, PermFundsWrite, PermFundsAssignClients, PermFundsHoldingsWrite,
		PermPortfoliosLegacyImport,
	},

	// Sees only the portfolios they are allocated to.
	RolePortfolioUser: {
		PermDashboardRead, PermPortfoliosRead, PermIPSRead, PermFundsRead,
	},

	// Captures client files and legacy portfolios; decides nothing.
	RoleOnboardingClerk: {
		PermDashboardRead, PermClientsRead, PermClientsWrite,
		PermPortfoliosRead, PermComplianceRiskRead, PermFinancialRiskRead,
		PermKycExceptionRequest, PermPortfoliosLegacyImport, PermFundsRead,
	},

	// New sign-ups land here with no domain access until an administrator
	// assigns a working role.
	RoleDefaultUser: {},
}

// IsFixedRole reports whether a role's grants are off limits to administrators.
// ADMIN always holds the whole catalogue — revoking admin:roles from it would
// lock everyone out of this very screen — and DEFAULT USER always holds
// nothing, because every new sign-up lands there before anyone has looked at
// them. Both are reasserted on every boot.
func IsFixedRole(name string) bool {
	return name == RoleAdmin || name == RoleDefaultUser
}

// SeedPermissions creates the permission catalogue and gives each role its
// default grants — once. After that the grants are the administrators' to
// change through the admin API, and a restart leaves their edits alone. The
// two fixed roles are the exception and are rewritten every boot, which is
// also how a permission added to the catalogue reaches administrators
// without anyone having to grant it. Safe to run on every boot.
func SeedPermissions() {
	catalogue := make(map[string]models.Permission, len(AllPermissions))

	for _, name := range AllPermissions {
		permission := models.Permission{Name: name}
		if err := DB.Where("name = ?", name).FirstOrCreate(&permission).Error; err != nil {
			slog.Error("Failed to seed permission", "permission", name, "error", err)
			return
		}
		catalogue[name] = permission
	}

	now := time.Now()
	for roleName, granted := range RolePermissions {
		var role models.Role
		if err := DB.Where("name = ?", roleName).First(&role).Error; err != nil {
			slog.Error("Failed to load role for permission seeding", "role", roleName, "error", err)
			continue
		}

		if role.PermissionsSeededAt != nil && !IsFixedRole(role.Name) {
			continue
		}

		permissions := make([]models.Permission, 0, len(granted))
		for _, name := range granted {
			permissions = append(permissions, catalogue[name])
		}

		if err := DB.Model(&role).Association("Permissions").Replace(permissions); err != nil {
			slog.Error("Failed to assign role permissions", "role", roleName, "error", err)
			continue
		}
		if role.PermissionsSeededAt == nil {
			if err := DB.Model(&models.Role{ID: role.ID}).Update("permissions_seeded_at", now).Error; err != nil {
				slog.Error("Failed to stamp role permissions as seeded", "role", roleName, "error", err)
			}
		}
	}

	slog.Info("Permissions seeded successfully")
}
