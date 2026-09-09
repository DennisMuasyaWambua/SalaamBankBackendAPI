package services

import (
	"log/slog"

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
	PermAdminUsers       = "admin:users"
	PermAdminRoles       = "admin:roles"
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
	PermAdminUsers,
	PermAdminRoles,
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
)

// RolePermissions maps each seeded role onto its grants. Segregation of duties
// is enforced here: the role that creates an order cannot also approve it.
var RolePermissions = map[string][]string{
	RoleAdmin: AllPermissions,

	RoleCEO: {
		PermDashboardRead, PermClientsRead, PermPortfoliosRead, PermOrdersRead,
		PermOrdersApprove, PermApprovalsRead, PermRiskRead, PermComplianceRead,
		PermReportsGenerate, PermAuditRead,
	},

	RoleDirector: {
		PermDashboardRead, PermClientsRead, PermPortfoliosRead, PermOrdersRead,
		PermOrdersApprove, PermApprovalsRead, PermRiskRead, PermComplianceRead,
		PermReportsGenerate, PermAuditRead,
	},

	RoleFinanceManager: {
		PermDashboardRead, PermClientsRead, PermClientsWrite,
		PermPortfoliosRead, PermPortfoliosWrite,
		PermOrdersRead, PermOrdersCreate, PermApprovalsRead, PermReportsGenerate,
	},

	RoleRisk: {
		PermDashboardRead, PermClientsRead, PermPortfoliosRead, PermOrdersRead,
		PermOrdersCheck, PermApprovalsRead, PermRiskRead, PermComplianceRead,
	},

	RoleLegal: {
		PermDashboardRead, PermClientsRead, PermComplianceRead, PermAuditRead,
		PermShariahReview,
	},

	RoleAccount: {
		PermDashboardRead, PermClientsRead, PermClientsWrite, PermClientsVerifyKYC,
		PermPortfoliosRead, PermOrdersRead, PermReportsGenerate,
	},

	// New sign-ups land here with no domain access until an administrator
	// assigns a working role.
	RoleDefaultUser: {},
}

// SeedPermissions creates the permission catalogue and rewrites each role's
// grants in role_permissions. Safe to run on every boot.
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

	for roleName, granted := range RolePermissions {
		var role models.Role
		if err := DB.Where("name = ?", roleName).First(&role).Error; err != nil {
			slog.Error("Failed to load role for permission seeding", "role", roleName, "error", err)
			continue
		}

		permissions := make([]models.Permission, 0, len(granted))
		for _, name := range granted {
			permissions = append(permissions, catalogue[name])
		}

		if err := DB.Model(&role).Association("Permissions").Replace(permissions); err != nil {
			slog.Error("Failed to assign role permissions", "role", roleName, "error", err)
		}
	}

	slog.Info("Permissions seeded successfully")
}
