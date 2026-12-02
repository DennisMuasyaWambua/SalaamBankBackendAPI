package services

import (
	"log/slog"
	"slices"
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
	// The firm-wide switches: maker-checker, and where AUM and cash are read
	// from. Held by ADMIN alone, which is rewritten every boot, so adding it
	// needs no defaultsRevision bump.
	PermAdminSettings = "admin:settings"

	// The two risk assessments, each with its own owner: Compliance screens
	// the entity, Finance assesses the books.
	PermComplianceRiskRead   = "compliance_risk:read"
	PermComplianceRiskScreen = "compliance_risk:screen"
	PermComplianceRiskDecide = "compliance_risk:decide"
	PermFinancialRiskRead    = "financial_risk:read"
	PermFinancialRiskAssess  = "financial_risk:assess"
	PermFinancialRiskReview  = "financial_risk:review"

	// The customer AML/CFT/CPF risk assessment run at onboarding, and the
	// weighted factor grid it scores against.
	//
	// Configuring is held apart from assessing on purpose: the weights are
	// the firm's calibration of its own risk model, and an assessor able to
	// move them could make any customer score whatever was convenient. Only
	// administrators and the risk/compliance desk hold aml_risk:configure.
	PermAmlRiskRead      = "aml_risk:read"
	PermAmlRiskAssess    = "aml_risk:assess"
	PermAmlRiskReview    = "aml_risk:review"
	PermAmlRiskConfigure = "aml_risk:configure"

	// The risk desk's own decision on a customer: the onboarding process
	// puts it between the clerk who captured the file and the legal officer
	// who approves it.
	PermOnboardingRiskDecide = "onboarding:risk_decide"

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

	// The CMA Risk-Based Capital Adequacy return: the Finance desk prepares a
	// draft, and whoever signs as approver — the CEO, ordinarily — cannot be
	// the one who prepared it, the same no-self-approval rule every other
	// maker-checker flow in this app holds to.
	PermCMAReportsRead    = "cma_reports:read"
	PermCMAReportsWrite   = "cma_reports:write"
	PermCMAReportsApprove = "cma_reports:approve"

	// The two governance registers, Conduct of Business regs 16 and 12.
	//
	// Logging a complaint is open to any desk that might take one — a
	// complaint refused at the front door because the person taking the call
	// lacked a permission is the worst possible failure here. Closing one is
	// not: it is a judgement about the firm's own conduct, so it sits with
	// compliance and legal, and the service additionally refuses a closure by
	// the complaint's own owner.
	PermComplaintsRead     = "complaints:read"
	PermComplaintsWrite    = "complaints:write"
	PermComplaintsClose    = "complaints:close"
	PermComplaintsEscalate = "complaints:escalate"

	// Anyone may declare a conflict they have spotted — most are spotted by
	// the person in them. Reviewing the register is held apart, and the
	// service refuses a review by whoever identified the entry or by the
	// person it concerns.
	PermConflictsRead   = "conflicts:read"
	PermConflictsWrite  = "conflicts:write"
	PermConflictsReview = "conflicts:review"

	// The security master and the business calendar. Reading is wide — every
	// desk needs to know what an instrument is — and adding one is the
	// portfolio and finance desks' work. Approving an instrument into the
	// tradeable universe is held apart from both, and the service refuses an
	// approval by whoever added it.
	PermSecuritiesRead    = "securities:read"
	PermSecuritiesWrite   = "securities:write"
	PermSecuritiesApprove = "securities:approve"
	// The working week and the settlement cycles. A reference-data change
	// that moves every settlement date in the book, so writing it sits with
	// operations and finance rather than with whoever captures a trade.
	PermCalendarRead  = "calendar:read"
	PermCalendarWrite = "calendar:write"

	// The client-portfolio ledger. The split mirrors the accounting module's,
	// and for the same reason: whoever captures an entry is not the person
	// who commits it to the book. The service refuses a posting by the
	// capturing user on top of the permission the route checks, so holding
	// both grants still does not let one person post unaided.
	PermLedgerRead    = "ledger:read"
	PermLedgerWrite   = "ledger:write"
	PermLedgerPost    = "ledger:post"
	PermLedgerReverse = "ledger:reverse"

	// The register of bank accounts client money moves through (Conduct of
	// Business regs 28 to 30). Reading the register is wide, because a cash
	// flow has to name an account from it; reading an account number in full
	// is its own grant, held narrowly, and every such read is audited.
	PermCashAccountsRead   = "cash_accounts:read"
	PermCashAccountsWrite  = "cash_accounts:write"
	PermCashAccountsReveal = "cash_accounts:reveal"

	// The price master. Reading is wide, because a price is what every
	// valuation and statement is read off. Loading a feed is operational
	// work; setting a price by hand is not, and it is split into asking and
	// agreeing so the figure a valuation turns on carries two names.
	//
	// prices:override_approve also gates the staleness windows. Widening a
	// window is how a stale book stops looking stale, so it belongs with the
	// grant that signs off a hand-typed price rather than with the one that
	// loads the feed.
	PermPricesRead            = "prices:read"
	PermPricesWrite           = "prices:write"
	PermPricesOverride        = "prices:override"
	PermPricesOverrideApprove = "prices:override_approve"

	// Valuation. Running one and signing it off are separate acts and
	// separate grants: a draft may be run twenty times while prices are
	// chased, and only one of those is the figure a client statement is
	// printed from. The service refuses a sign-off by whoever ran it.
	PermValuationRead     = "valuation:read"
	PermValuationRun      = "valuation:run"
	PermValuationFinalise = "valuation:finalise"

	// The fee schedules, and the accrual that makes a fee a liability of the
	// portfolio day by day. Setting what a client is charged is the firm's
	// own commercial decision and is held narrowly; accruing against it is
	// operational, and posting the accrual needs a checker like every other
	// posting.
	PermFeesRead   = "fees:read"
	PermFeesWrite  = "fees:write"
	PermFeesAccrue = "fees:accrue"

	// The day close. Running the preflight is wide — it is the report that
	// says what is outstanding, and every desk with something outstanding
	// needs to see it. Locking is narrow, and reopening a locked day is
	// narrower still and needs an approved request on top of the grant: it is
	// the one act that lets figures already published change.
	PermDayCloseRead          = "dayclose:preflight"
	PermDayCloseLock          = "dayclose:lock"
	PermDayCloseReopen        = "dayclose:reopen"
	PermDayCloseReopenApprove = "dayclose:reopen_approve"

	// The trust reconciliation (Conduct of Business regs 28 to 30). Preparing
	// one and signing it off are separate grants, and the service refuses a
	// sign-off by whoever prepared it — a reconciliation signed by its own
	// preparer is not evidence of anything.
	PermReconRead    = "reconciliation:read"
	PermReconPrepare = "reconciliation:prepare"
	PermReconSignOff = "reconciliation:sign_off"

	// What a portfolio may hold, and the breaches when it does not. Writing a
	// rule is the mandate owner's act; reviewing a breach is the risk desk's,
	// and the day cannot close while one is unreviewed.
	PermMandateRulesRead    = "mandate_rules:read"
	PermMandateRulesWrite   = "mandate_rules:write"
	PermMandateBreachReview = "mandate_rules:review"

	// The pre-trade simulation (Conduct of Business reg 4). Running one is
	// held with orders:create — a check is exactly what a trader runs before
	// committing to the order it precedes, and the specification's own
	// orders:write names the same act under a label this codebase does not
	// otherwise use. The suitability matrix is its own grant, held narrowly:
	// widening what counts as suitable for a conservative client is a firm
	// decision, not a trading one.
	PermSuitabilityMatrixRead  = "suitability_matrix:read"
	PermSuitabilityMatrixWrite = "suitability_matrix:write"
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
	PermAdminSettings,
	PermComplianceRiskRead,
	PermComplianceRiskScreen,
	PermComplianceRiskDecide,
	PermFinancialRiskRead,
	PermFinancialRiskAssess,
	PermFinancialRiskReview,
	PermAmlRiskRead,
	PermAmlRiskAssess,
	PermAmlRiskReview,
	PermAmlRiskConfigure,
	PermOnboardingRiskDecide,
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
	PermCMAReportsRead,
	PermCMAReportsWrite,
	PermCMAReportsApprove,
	PermComplaintsRead,
	PermComplaintsWrite,
	PermComplaintsClose,
	PermComplaintsEscalate,
	PermConflictsRead,
	PermConflictsWrite,
	PermConflictsReview,
	PermSecuritiesRead,
	PermSecuritiesWrite,
	PermSecuritiesApprove,
	PermCalendarRead,
	PermCalendarWrite,
	PermLedgerRead,
	PermCashAccountsRead,
	PermLedgerWrite,
	PermLedgerPost,
	PermLedgerReverse,
	PermCashAccountsWrite,
	PermCashAccountsReveal,
	PermPricesRead,
	PermPricesWrite,
	PermPricesOverride,
	PermPricesOverrideApprove,
	PermValuationRead,
	PermValuationRun,
	PermValuationFinalise,
	PermFeesRead,
	PermFeesWrite,
	PermFeesAccrue,
	PermDayCloseRead,
	PermDayCloseLock,
	PermDayCloseReopen,
	PermDayCloseReopenApprove,
	PermReconRead,
	PermReconPrepare,
	PermReconSignOff,
	PermMandateRulesRead,
	PermMandateRulesWrite,
	PermMandateBreachReview,
	PermSuitabilityMatrixRead,
	PermSuitabilityMatrixWrite,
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
	// The senior risk desk, which calibrates the model the risk officer
	// judges customers by rather than judging them itself.
	RoleSeniorRiskOfficer = "SENIOR RISK OFFICER"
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
		PermKycExceptionApprove, PermAmlRiskRead, PermRiskAppetiteRead, PermRiskAppetiteWrite,
		PermRiskAppetitePublish, PermIPSRead, PermIPSWrite, PermIPSPublish,
		PermFundsRead, PermPortfoliosActivate, PermPortfoliosPartialApprove,
		PermCMAReportsRead, PermCMAReportsApprove,
		PermComplaintsRead, PermComplaintsWrite, PermComplaintsClose, PermComplaintsEscalate,
		PermConflictsRead, PermConflictsWrite, PermConflictsReview,
		PermSecuritiesRead, PermSecuritiesApprove, PermCalendarRead,
		PermLedgerRead, PermLedgerPost, PermLedgerReverse,
		PermCashAccountsRead, PermCashAccountsWrite, PermCashAccountsReveal,
		PermPricesRead, PermPricesOverrideApprove,
		PermValuationRead, PermValuationFinalise, PermFeesRead,
		PermDayCloseRead, PermDayCloseReopenApprove,
		PermReconRead, PermReconSignOff,
		PermMandateRulesRead, PermMandateBreachReview,
	},

	RoleDirector: {
		PermDashboardRead, PermClientsRead, PermPortfoliosRead, PermOrdersRead,
		PermOrdersApprove, PermApprovalsRead, PermRiskRead, PermComplianceRead,
		PermReportsGenerate, PermAuditRead, PermAccountingRead,
		PermComplianceRiskRead, PermFinancialRiskRead, PermAmlRiskRead,
		PermRiskAppetiteRead, PermIPSRead, PermFundsRead, PermCMAReportsRead,
		PermComplaintsRead, PermConflictsRead,
		PermSecuritiesRead, PermCalendarRead,
		PermLedgerRead,
		PermCashAccountsRead,
		PermPricesRead, PermValuationRead, PermFeesRead,
		PermDayCloseRead, PermReconRead, PermMandateRulesRead,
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
		PermKycExceptionRequest, PermAmlRiskRead, PermOnboardingActivate,
		PermRiskAppetiteRead, PermRiskAppetiteWrite,
		PermRiskAppetitePublish, PermIPSRead, PermIPSWrite, PermIPSPublish,
		PermAssetClassesWrite, PermFundsRead, PermFundsWrite,
		PermFundsAssignClients, PermFundsHoldingsWrite,
		PermPortfoliosActivate, PermPortfoliosAllocate, PermPortfoliosAssign,
		PermPortfoliosPartialApprove, PermPortfoliosLegacyImport,
		PermCMAReportsRead, PermCMAReportsWrite,
		PermComplaintsRead, PermComplaintsWrite, PermConflictsRead, PermConflictsWrite,
		PermSecuritiesRead, PermSecuritiesWrite, PermCalendarRead, PermCalendarWrite,
		PermLedgerRead, PermLedgerWrite, PermLedgerPost, PermLedgerReverse,
		PermCashAccountsRead, PermCashAccountsWrite, PermCashAccountsReveal,
		PermPricesRead, PermPricesWrite, PermPricesOverride, PermPricesOverrideApprove,
		PermValuationRead, PermValuationRun, PermValuationFinalise,
		PermFeesRead, PermFeesWrite, PermFeesAccrue,
		PermDayCloseRead, PermDayCloseLock, PermDayCloseReopen,
		PermReconRead, PermReconPrepare, PermReconSignOff,
		PermMandateRulesRead, PermMandateRulesWrite, PermMandateBreachReview,
		PermSuitabilityMatrixRead, PermSuitabilityMatrixWrite,
	},

	// The risk and compliance desk. It runs the customer AML/CFT/CPF
	// assessment and is one of the two holders — with an administrator — of
	// the weights that assessment scores against.
	RoleRisk: {
		PermDashboardRead, PermClientsRead, PermPortfoliosRead, PermOrdersRead,
		PermOrdersCheck, PermApprovalsRead, PermRiskRead, PermComplianceRead,
		PermAccountingRead, PermClientsVerifyKYC,
		PermComplianceRiskRead, PermComplianceRiskScreen, PermComplianceRiskDecide,
		PermFinancialRiskRead, PermKycExceptionApprove,
		PermAmlRiskRead, PermAmlRiskAssess, PermAmlRiskReview,
		PermOnboardingRiskDecide,
		PermRiskAppetiteRead, PermIPSRead, PermFundsRead,
		PermComplaintsRead, PermComplaintsWrite, PermConflictsRead, PermConflictsWrite,
		PermConflictsReview,
		PermSecuritiesRead, PermSecuritiesApprove, PermCalendarRead,
		PermLedgerRead,
		PermCashAccountsRead,
		PermPricesRead, PermPricesOverrideApprove,
		PermValuationRead, PermFeesRead,
		PermDayCloseRead, PermDayCloseReopenApprove,
		PermReconRead, PermMandateRulesRead, PermMandateBreachReview,
	},

	// The senior risk desk owns the model the risk officer judges by: the
	// factors collected, their weights, and what each answer counts as. It
	// deliberately does not hold onboarding:risk_decide — whoever calibrates
	// the model is not the one applying it to a customer, so a score cannot
	// be tuned to suit the decision being made on it.
	RoleSeniorRiskOfficer: {
		PermDashboardRead, PermClientsRead, PermRiskRead, PermComplianceRead,
		PermComplianceRiskRead, PermFinancialRiskRead,
		PermAmlRiskRead, PermAmlRiskConfigure,
		PermRiskAppetiteRead, PermIPSRead, PermFundsRead, PermAuditRead,
		PermComplaintsRead, PermConflictsRead, PermConflictsReview,
		PermSecuritiesRead, PermCalendarRead,
		PermLedgerRead,
		PermCashAccountsRead,
		PermPricesRead, PermValuationRead,
		PermDayCloseRead, PermReconRead, PermMandateRulesRead,
	},

	// Legal approves the onboarding itself: the decision the process puts
	// between the risk assessment and activation. It reads the file and the
	// risk work behind it but captures neither, so the desk that approves a
	// client is never the desk that built their file.
	RoleLegal: {
		PermDashboardRead, PermClientsRead, PermComplianceRead, PermAuditRead,
		PermShariahReview, PermComplianceRiskRead, PermFinancialRiskRead, PermAmlRiskRead,
		PermOnboardingApprove, PermRiskAppetiteRead, PermIPSRead,
		PermComplaintsRead, PermComplaintsWrite, PermComplaintsClose, PermComplaintsEscalate,
		PermConflictsRead, PermConflictsWrite, PermConflictsReview,
		PermSecuritiesRead, PermCalendarRead,
		PermLedgerRead,
		PermCashAccountsRead,
		PermPricesRead, PermValuationRead,
		PermDayCloseRead, PermReconRead, PermMandateRulesRead,
	},

	RoleAccount: {
		PermDashboardRead, PermClientsRead, PermClientsWrite, PermClientsVerifyKYC,
		PermPortfoliosRead, PermOrdersRead, PermReportsGenerate,
		PermAccountingRead, PermAccountingWrite, PermAuditRead,
		PermFinancialRiskRead, PermFinancialRiskAssess, PermComplianceRiskRead, PermAmlRiskRead,
		PermRiskAppetiteRead, PermIPSRead, PermFundsRead, PermFundsHoldingsWrite,
		PermCMAReportsRead, PermCMAReportsWrite,
		PermComplaintsRead, PermComplaintsWrite, PermConflictsRead, PermConflictsWrite,
		PermSecuritiesRead, PermSecuritiesWrite, PermCalendarRead,
		PermLedgerRead, PermLedgerWrite,
		PermCashAccountsRead, PermCashAccountsWrite,
		PermPricesRead, PermPricesWrite, PermPricesOverride,
		PermValuationRead, PermValuationRun, PermFeesRead, PermFeesAccrue,
		PermDayCloseRead, PermReconRead, PermReconPrepare,
		PermMandateRulesRead, PermSuitabilityMatrixRead,
	},

	// Builds portfolios and their allocations, and runs the funds they sit in.
	RolePortfolioManager: {
		PermDashboardRead, PermClientsRead, PermPortfoliosRead, PermPortfoliosWrite,
		PermPortfoliosAllocate, PermPortfoliosAssign, PermOrdersRead, PermOrdersCreate,
		PermReportsGenerate, PermComplianceRiskRead, PermFinancialRiskRead,
		PermKycExceptionRequest, PermRiskAppetiteRead, PermIPSRead, PermIPSWrite,
		PermFundsRead, PermFundsWrite, PermFundsAssignClients, PermFundsHoldingsWrite,
		PermPortfoliosLegacyImport,
		PermComplaintsRead, PermComplaintsWrite, PermConflictsRead, PermConflictsWrite,
		PermSecuritiesRead, PermSecuritiesWrite, PermCalendarRead,
		PermLedgerRead, PermLedgerWrite,
		PermCashAccountsRead, PermCashAccountsWrite,
		PermPricesRead, PermPricesWrite, PermPricesOverride,
		PermValuationRead, PermValuationRun, PermFeesRead,
		PermDayCloseRead, PermReconRead,
		PermMandateRulesRead, PermMandateRulesWrite, PermSuitabilityMatrixRead,
	},

	// Sees only the portfolios they are allocated to.
	RolePortfolioUser: {
		PermDashboardRead, PermPortfoliosRead, PermIPSRead, PermFundsRead,
		PermSecuritiesRead, PermPricesRead, PermValuationRead,
	},

	// Captures client files and legacy portfolios; decides nothing.
	RoleOnboardingClerk: {
		PermDashboardRead, PermClientsRead, PermClientsWrite,
		PermPortfoliosRead, PermComplianceRiskRead, PermFinancialRiskRead,
		PermKycExceptionRequest, PermAmlRiskRead, PermPortfoliosLegacyImport, PermFundsRead,
		PermComplaintsRead, PermComplaintsWrite, PermConflictsRead, PermConflictsWrite,
		PermSecuritiesRead,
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

// defaultsRevision is the day RolePermissions last gained a grant that
// deployments already running need. A role seeded before it has whatever it
// is missing from its defaults appended once, and is re-stamped so it is left
// alone from then on.
//
// It exists because the defaults are applied to an editable role exactly once
// — after which the grants belong to the administrators — so a permission
// added to the map later reaches nobody but ADMIN, whose grants are rewritten
// every boot. That is how onboarding:approve and onboarding:activate came to
// be held by no one but an administrator, leaving the desks the onboarding
// process is built around unable to approve or activate anything.
//
// Bump this when a role's defaults gain something an existing deployment
// must have.
//
// 2026-10-05: the customer AML/CFT/CPF assessment. Without this the risk desk
// would never receive aml_risk:assess or aml_risk:configure, leaving the
// assessment the onboarding gate now insists on impossible for anyone but an
// administrator to make.
//
// 2026-10-07: the onboarding chain — clerk captures, risk decides, legal
// approves. The risk desk needs onboarding:risk_decide to make its decision
// at all, and the new senior risk desk needs aml_risk:configure to calibrate
// the model that decision is made on.
// 2026-11-06: the price master. Without this nobody but an administrator
// could load a feed, and no valuation could be struck at all — the desks that
// price the book need prices:read and prices:write, and the override needs
// its two sides held by different people to be worth anything.
//
// 2026-11-07: valuation and fees. The NAV is what a client statement and the
// CMA return are both read off, so every desk that reports needs
// valuation:read; running it and signing it off are held by different people,
// and the fee schedules sit with finance alone.
//
// 2026-11-08: the day close, the trust reconciliation and the mandate rules.
// Without this nobody could close a day, and the two separations the close
// depends on would be unreachable: the risk desk needs mandate_rules:review
// because the day cannot close while a breach is unreviewed, and the
// reconciliation's preparer and signatory have to be different people.
//
// 2026-11-09: the suitability matrix. Without this nobody but an
// administrator could read or set it, which would leave every pre-trade
// check's WARN or BLOCK unexplainable to the desk that triggered it.
//
// Dated a day ahead deliberately: a deployment that already booted earlier
// today carries today's date on its roles, and Before() would then skip the
// append. The field is a revision marker, not a calendar fact.
var defaultsRevision = time.Date(2026, 11, 9, 0, 0, 0, 0, time.UTC)

// appendMissingDefaults gives a role the defaults it does not already hold.
// Appending rather than replacing is the whole point: the role's other grants
// are the administrators', and a boot must not undo their work.
func appendMissingDefaults(role models.Role, granted []string, catalogue map[string]models.Permission, now time.Time) {
	var held []models.Permission
	if err := DB.Model(&role).Association("Permissions").Find(&held); err != nil {
		slog.Error("Failed to read a role's permissions", "role", role.Name, "error", err)
		return
	}
	holds := make(map[string]bool, len(held))
	for _, permission := range held {
		holds[permission.Name] = true
	}

	additions := make([]models.Permission, 0, len(granted))
	names := make([]string, 0, len(granted))
	for _, name := range granted {
		if holds[name] {
			continue
		}
		if permission, ok := catalogue[name]; ok {
			additions = append(additions, permission)
			names = append(names, name)
		}
	}

	if len(additions) > 0 {
		if err := DB.Model(&role).Association("Permissions").Append(additions); err != nil {
			slog.Error("Failed to append a role's missing defaults", "role", role.Name, "error", err)
			return
		}
		slog.Info("Granted a role the defaults it was missing", "role", role.Name, "permissions", names)
	}
	if err := DB.Model(&models.Role{ID: role.ID}).Update("permissions_seeded_at", now).Error; err != nil {
		slog.Error("Failed to re-stamp role permissions", "role", role.Name, "error", err)
	}
}

// separatedDuties are grants a role must no longer hold because the process
// has since put that work on a different desk. The seeding rule everywhere
// else is that nothing is ever taken away — the grants belong to the
// administrators once a role has been seeded — and this is the one deliberate
// exception to it.
//
// It exists because a separation of duties that is only applied to fresh
// installs is not a separation at all: an existing deployment would leave the
// risk officer holding the very permission the split was introduced to take
// off them. Narrow on purpose — it names the exact role and the exact grant,
// runs once with the revision bump, and an administrator who genuinely wants
// the grant back can give it back on the roles screen.
var separatedDuties = map[string][]string{
	// Calibrating the AML model moved to the senior risk desk when the
	// onboarding chain was introduced: whoever sets the weights a customer
	// is scored against is not the officer deciding on that customer.
	RoleRisk: {PermAmlRiskConfigure},
}

func revokeSeparatedDuties(role models.Role) {
	revoke, ok := separatedDuties[role.Name]
	if !ok {
		return
	}
	var held []models.Permission
	if err := DB.Model(&role).Association("Permissions").Find(&held); err != nil {
		slog.Error("Failed to read a role's permissions before revoking", "role", role.Name, "error", err)
		return
	}
	var drop []models.Permission
	var names []string
	for _, permission := range held {
		if slices.Contains(revoke, permission.Name) {
			drop = append(drop, permission)
			names = append(names, permission.Name)
		}
	}
	if len(drop) == 0 {
		return
	}
	if err := DB.Model(&role).Association("Permissions").Delete(drop); err != nil {
		slog.Error("Failed to revoke a role's separated duties", "role", role.Name, "error", err)
		return
	}
	slog.Warn("Revoked a grant that now belongs to another desk",
		"role", role.Name, "permissions", names)
}

// SeedPermissions creates the permission catalogue and gives each role its
// default grants — once. After that the grants are the administrators' to
// change through the admin API, and a restart leaves their edits alone. The
// two fixed roles are the exception and are rewritten every boot, which is
// also how a permission added to the catalogue reaches administrators
// without anyone having to grant it. Safe to run on every boot.
// SeedPermissions lays down every permission AllPermissions names and
// grants each role its own defaults — on a deployment with nothing yet, or
// catching one up after a grant was added to RolePermissions since.
//
// Reads and writes in batches rather than one row at a time: against a
// local database the difference is immaterial, but against a managed
// Postgres instance behind a pooler — where every round trip costs what a
// local one does not — one existence check per permission and one lookup
// per role turns what should be two or three queries into several hundred,
// which is minutes of boot time this function alone has no business
// costing.
func SeedPermissions() {
	var existingPermissions []models.Permission
	if err := DB.Find(&existingPermissions).Error; err != nil {
		slog.Error("Failed to load existing permissions", "error", err)
		return
	}
	catalogue := make(map[string]models.Permission, len(AllPermissions))
	for _, permission := range existingPermissions {
		catalogue[permission.Name] = permission
	}

	missing := make([]models.Permission, 0)
	for _, name := range AllPermissions {
		if _, found := catalogue[name]; found {
			continue
		}
		permission := models.Permission{Name: name}
		missing = append(missing, permission)
		// Queued immediately, not only once the batch below actually
		// creates it — AllPermissions names the same permission more than
		// once here and there, and without this a fresh database would see
		// every repeat as still missing and try to insert the same unique
		// name twice in one batch, which the chart's own constraint refuses
		// outright.
		catalogue[name] = permission
	}
	if len(missing) > 0 {
		if err := DB.Create(&missing).Error; err != nil {
			slog.Error("Failed to seed permissions", "error", err)
			return
		}
		for _, permission := range missing {
			catalogue[permission.Name] = permission
		}
	}

	roleNames := make([]string, 0, len(RolePermissions))
	for roleName := range RolePermissions {
		roleNames = append(roleNames, roleName)
	}
	var roleRows []models.Role
	if err := DB.Where("name IN ?", roleNames).Find(&roleRows).Error; err != nil {
		slog.Error("Failed to load roles for permission seeding", "error", err)
		return
	}
	rolesByName := make(map[string]models.Role, len(roleRows))
	for _, role := range roleRows {
		rolesByName[role.Name] = role
	}

	now := time.Now()
	for roleName, granted := range RolePermissions {
		role, found := rolesByName[roleName]
		if !found {
			slog.Error("Failed to load role for permission seeding", "role", roleName)
			continue
		}

		if role.PermissionsSeededAt != nil && !IsFixedRole(role.Name) {
			// Seeded before a grant was added to the defaults: the role is
			// missing something the process now depends on, and would never
			// receive it, since its grants are left alone from the first boot
			// onwards. Only what is missing is added — nothing is taken away,
			// so an administrator's own edits survive.
			if role.PermissionsSeededAt.Before(defaultsRevision) {
				appendMissingDefaults(role, granted, catalogue, now)
				revokeSeparatedDuties(role)
			}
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
