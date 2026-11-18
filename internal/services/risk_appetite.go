package services

import (
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"fundmanagementbackend/internal/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// The Risk Appetite Register. The Board's statement sets the limits, reviews
// them annually and changes them whenever regulation or strategy moves, so
// they are data rather than constants: an Admin, CEO or Finance Manager edits
// a draft, publishing records the Board approval, and every gate reads the
// published version through LimitValue.

// Limit codes the platform itself enforces. The rest of the register is
// monitored rather than enforced.
const (
	LimitKycCompleteness    = "KYC_COMPLETENESS_MIN"
	LimitScreeningValidity  = "SCREENING_VALIDITY_DAYS"
	LimitFinancialValidity  = "FINANCIAL_ASSESSMENT_VALIDITY_DAYS"
	LimitPlacementTurnover  = "FIN_PLACEMENT_TO_TURNOVER_MAX"
	LimitPlacementLiquid    = "FIN_PLACEMENT_TO_LIQUID_MAX"
	LimitDebtToEquity       = "FIN_DEBT_TO_EQUITY_MAX"
	LimitCurrentRatio       = "FIN_CURRENT_RATIO_MIN"
	LimitFinancialGateFloor = "FINANCIAL_GATE_INDIVIDUAL_MIN"
	LimitScreeningWarnDays  = "SCREENING_EXPIRY_WARNING_DAYS"
	LimitKycOverdueReviews  = "KYC_OVERDUE_REVIEWS_MAX"
	LimitSanctionsFailures  = "SANCTIONS_SCREENING_FAILURES_MAX"
	LimitSingleCounterparty = "SINGLE_COUNTERPARTY_MAX"
	LimitTop5Counterparty   = "TOP5_COUNTERPARTY_MAX"
	LimitCashNearCash       = "CASH_NEAR_CASH_MIN"
	LimitFXOpenPosition     = "FX_OPEN_POSITION_MAX"

	// The CMA's own Risk-Based Capital Adequacy minimums, read by the CMA
	// report's Other Disclosures section — see services/cma_reports.go. The
	// regulator has moved these before (minimum capital fell from KES 250m to
	// KES 150m), which is exactly why they are data here rather than typed
	// onto each report.
	LimitCMAMinCapital            = "CMA_MIN_CAPITAL"
	LimitCMAMinShareholdersFunds  = "CMA_MIN_SHAREHOLDERS_FUNDS"
	LimitCMAMinLiquidCapitalFloor = "CMA_MIN_LIQUID_CAPITAL_FLOOR"
	LimitCMALiquidCapitalPct      = "CMA_LIQUID_CAPITAL_PCT_OF_PAYABLES"

	// SIBK's own issued and paid-up share capital. A standing fact about the
	// firm, not a figure of the period, and nothing in this ledger posts to
	// equity — so it lives here, maintained once in the limits register under
	// the Finance Manager's name with a full change history, rather than
	// being typed onto each return by whoever happens to prepare it. Read by
	// ComputeCMAReportFigures as Paid Up Capital.
	LimitCMAShareCapital = "CMA_SHARE_CAPITAL"

	// Conduct of Business reg 16 and reg 12 timing. The regulation states
	// three months and 24 hours today; both have been restated before, and a
	// register whose clock was a constant in Go would need a release to
	// follow a change in the rules. The conflicts review interval is the
	// firm's own policy rather than a regulation, which is all the more
	// reason for the Board to hold it.
	LimitComplaintUpdateDays     = "COMPLAINT_UPDATE_INTERVAL_DAYS"
	LimitComplaintEscalationDays = "COMPLAINT_ESCALATION_DAYS"
	LimitComplaintNotifyHours    = "COMPLAINT_CMA_NOTIFY_HOURS"
	LimitConflictReviewDays      = "CONFLICT_REVIEW_INTERVAL_DAYS"
)

// limitDefaults is the register as the current Risk Appetite Statement sets
// it, used to seed a fresh install and as the fallback if no version is
// published. Editing happens in the database, never here.
var limitDefaults = []models.RiskAppetiteLimit{
	// 4.1 Credit risk — Moderate and Controlled
	{Category: models.RiskCategoryCredit, Code: "NPF_RATIO_MAX", Name: "Non-performing financing ratio", Operator: models.LimitOperatorLTE, Value: f(5), Unit: "PERCENT", Basis: "of financing book", EarlyWarning: f(4), AppetiteLevel: "Moderate and Controlled", OwnerRole: "RISK", Frequency: "MONTHLY", SourceClause: "4.1", GuardMin: f(0), GuardMax: f(20)},
	{Category: models.RiskCategoryCredit, Code: LimitSingleCounterparty, Name: "Single counterparty exposure", Operator: models.LimitOperatorLTE, Value: f(20), Unit: "PERCENT", Basis: "of capital", EarlyWarning: f(17), AppetiteLevel: "Moderate and Controlled", OwnerRole: "RISK", Frequency: "MONTHLY", SourceClause: "4.1", GuardMin: f(0), GuardMax: f(50), UsedBy: "Fund holdings concentration monitor"},
	{Category: models.RiskCategoryCredit, Code: LimitTop5Counterparty, Name: "Top 5 counterparty concentration", Operator: models.LimitOperatorLTE, Value: f(60), Unit: "PERCENT", Basis: "of total portfolio", EarlyWarning: f(55), AppetiteLevel: "Moderate and Controlled", OwnerRole: "RISK", Frequency: "MONTHLY", SourceClause: "4.1", GuardMin: f(0), GuardMax: f(100), UsedBy: "Fund holdings concentration monitor"},

	// 4.2 Market risk — Limited to Moderate
	{Category: models.RiskCategoryMarket, Code: LimitFXOpenPosition, Name: "FX open position", Operator: models.LimitOperatorLTE, Value: f(10), Unit: "PERCENT", Basis: "of capital", EarlyWarning: f(8), AppetiteLevel: "Limited to Moderate", OwnerRole: "RISK", Frequency: "MONTHLY", SourceClause: "4.2", GuardMin: f(0), GuardMax: f(50), UsedBy: "Fund holdings FX monitor"},
	{Category: models.RiskCategoryMarket, Code: "MTM_LOSS_MAX", Name: "Mark-to-market loss", Operator: models.LimitOperatorLTE, Value: f(5), Unit: "PERCENT", Basis: "of capital", EarlyWarning: f(4), AppetiteLevel: "Limited to Moderate", OwnerRole: "RISK", Frequency: "MONTHLY", SourceClause: "4.2", GuardMin: f(0), GuardMax: f(25)},
	{Category: models.RiskCategoryMarket, Code: "PROFIT_RATE_RISK_LIMIT", Name: "Profit rate risk", Kind: models.LimitKindQualitative, AppetiteLevel: "Limited to Moderate", OwnerRole: "RISK", Frequency: "QUARTERLY", SourceClause: "4.2", Notes: "Within Board-approved investment limits."},

	// 4.3 Liquidity risk — Very Low
	{Category: models.RiskCategoryLiquidity, Code: "LCR_MIN", Name: "Liquidity coverage ratio", Operator: models.LimitOperatorGTE, Value: f(110), Unit: "PERCENT", Basis: "of net outflows", EarlyWarning: f(120), AppetiteLevel: "Very Low", OwnerRole: "FINANCE MANAGER", Frequency: "MONTHLY", SourceClause: "4.3", GuardMin: f(100), GuardMax: f(300)},
	{Category: models.RiskCategoryLiquidity, Code: LimitCashNearCash, Name: "Cash and near-cash holdings", Operator: models.LimitOperatorGTE, Value: f(20), Unit: "PERCENT", Basis: "of total liabilities", EarlyWarning: f(22), AppetiteLevel: "Very Low", OwnerRole: "FINANCE MANAGER", Frequency: "MONTHLY", SourceClause: "4.3", GuardMin: f(0), GuardMax: f(100), UsedBy: "Fund holdings liquidity monitor"},
	{Category: models.RiskCategoryLiquidity, Code: "TOP3_FUNDER_CONCENTRATION_MAX", Name: "Funding concentration (top 3 funders)", Operator: models.LimitOperatorLTE, Value: f(50), Unit: "PERCENT", Basis: "of funding base", EarlyWarning: f(45), AppetiteLevel: "Very Low", OwnerRole: "FINANCE MANAGER", Frequency: "MONTHLY", SourceClause: "4.3", GuardMin: f(0), GuardMax: f(100)},
	{Category: models.RiskCategoryLiquidity, Code: "STRESS_SURVIVAL_DAYS_MIN", Name: "Survival under stress without external support", Operator: models.LimitOperatorGTE, Value: f(30), Unit: "DAYS", EarlyWarning: f(35), AppetiteLevel: "Very Low", OwnerRole: "FINANCE MANAGER", Frequency: "QUARTERLY", SourceClause: "4.3", GuardMin: f(7), GuardMax: f(180)},

	// 4.4 Operational risk — Moderate within controlled parameters
	{Category: models.RiskCategoryOperational, Code: "OPERATIONAL_LOSS_MAX", Name: "Annual operational losses", Operator: models.LimitOperatorLTE, Value: f(3), Unit: "PERCENT", Basis: "of gross income", EarlyWarning: f(2), AppetiteLevel: "Moderate within controlled parameters", OwnerRole: "RISK", Frequency: "QUARTERLY", SourceClause: "4.4", GuardMin: f(0), GuardMax: f(20)},
	{Category: models.RiskCategoryOperational, Code: "SYSTEM_DOWNTIME_MAX", Name: "System downtime per quarter", Operator: models.LimitOperatorLTE, Value: f(4), Unit: "HOURS", EarlyWarning: f(3), AppetiteLevel: "Moderate within controlled parameters", OwnerRole: "ADMIN", Frequency: "QUARTERLY", SourceClause: "4.4", GuardMin: f(0), GuardMax: f(72)},
	{Category: models.RiskCategoryOperational, Code: "AUDIT_FINDINGS_OVER_90D_MAX", Name: "Outstanding audit findings over 90 days", Operator: models.LimitOperatorLTE, Value: f(10), Unit: "PERCENT", Basis: "of total findings", EarlyWarning: f(7), AppetiteLevel: "Moderate within controlled parameters", OwnerRole: "RISK", Frequency: "QUARTERLY", SourceClause: "4.4", GuardMin: f(0), GuardMax: f(50)},

	// 4.5 Compliance / regulatory — Zero tolerance
	{Category: models.RiskCategoryCompliance, Code: "REGULATORY_BREACHES_MAX", Name: "Regulatory breaches", Operator: models.LimitOperatorEQ, Value: f(0), Unit: "COUNT", AppetiteLevel: "Zero tolerance", OwnerRole: "LEGAL", Frequency: "MONTHLY", SourceClause: "4.5", GuardMin: f(0), GuardMax: f(0)},
	{Category: models.RiskCategoryCompliance, Code: "SHARIAH_BREACHES_MAX", Name: "Shariah breaches", Operator: models.LimitOperatorEQ, Value: f(0), Unit: "COUNT", AppetiteLevel: "Zero tolerance", OwnerRole: "LEGAL", Frequency: "MONTHLY", SourceClause: "4.5", GuardMin: f(0), GuardMax: f(0)},
	{Category: models.RiskCategoryCompliance, Code: LimitComplaintUpdateDays, Name: "Complainant update interval", Operator: models.LimitOperatorLTE, Value: f(90), Unit: "DAYS", Basis: "since the last update sent", AppetiteLevel: "Zero tolerance", OwnerRole: "LEGAL", Frequency: "MONTHLY", SourceClause: "CoB reg 16", GuardMin: f(7), GuardMax: f(180), UsedBy: "Complaints register"},
	{Category: models.RiskCategoryCompliance, Code: LimitComplaintEscalationDays, Name: "Complaint age before the CMA is told", Operator: models.LimitOperatorLTE, Value: f(90), Unit: "DAYS", Basis: "since receipt, unresolved", AppetiteLevel: "Zero tolerance", OwnerRole: "LEGAL", Frequency: "MONTHLY", SourceClause: "CoB reg 16", GuardMin: f(30), GuardMax: f(180), UsedBy: "Complaints register"},
	{Category: models.RiskCategoryCompliance, Code: LimitComplaintNotifyHours, Name: "Hours to report an unresolved complaint", Operator: models.LimitOperatorLTE, Value: f(24), Unit: "HOURS", AppetiteLevel: "Zero tolerance", OwnerRole: "LEGAL", Frequency: "MONTHLY", SourceClause: "CoB reg 16", GuardMin: f(4), GuardMax: f(72), UsedBy: "Complaints register"},
	{Category: models.RiskCategoryCompliance, Code: LimitConflictReviewDays, Name: "Conflict of interest review interval", Operator: models.LimitOperatorLTE, Value: f(180), Unit: "DAYS", Basis: "since the entry was last reviewed", AppetiteLevel: "Low", OwnerRole: "LEGAL", Frequency: "QUARTERLY", SourceClause: "CoB reg 12", GuardMin: f(30), GuardMax: f(365), UsedBy: "Conflicts of interest register"},
	// The statement leaves this figure blank; it is seeded unset so the Board
	// can put a number to it, and is not monitored until they do.
	{Category: models.RiskCategoryCompliance, Code: "FINDINGS_OVER_60D_MAX", Name: "Outstanding compliance findings over 60 days", Operator: models.LimitOperatorLTE, Unit: "PERCENT", Basis: "of total findings", AppetiteLevel: "Very Low", OwnerRole: "LEGAL", Frequency: "QUARTERLY", SourceClause: "4.5", GuardMin: f(0), GuardMax: f(50), Notes: "Left blank in the statement — to be set by the Board."},

	// 3.6 AML / financial crime — Zero tolerance
	{Category: models.RiskCategoryAML, Code: "ML_TF_INCIDENTS_MAX", Name: "Money laundering / terrorist financing incidents", Operator: models.LimitOperatorEQ, Value: f(0), Unit: "COUNT", AppetiteLevel: "Zero tolerance", OwnerRole: "RISK", Frequency: "MONTHLY", SourceClause: "3.6", GuardMin: f(0), GuardMax: f(0)},
	{Category: models.RiskCategoryAML, Code: "REGULATORY_FINES_MAX", Name: "Regulatory fines or enforcement actions", Operator: models.LimitOperatorEQ, Value: f(0), Unit: "COUNT", AppetiteLevel: "Zero tolerance", OwnerRole: "RISK", Frequency: "MONTHLY", SourceClause: "3.6", GuardMin: f(0), GuardMax: f(0)},
	{Category: models.RiskCategoryAML, Code: "STR_FILING_DELAYS_MAX", Name: "Suspicious transaction report filing delays", Operator: models.LimitOperatorEQ, Value: f(0), Unit: "COUNT", AppetiteLevel: "Zero tolerance", OwnerRole: "RISK", Frequency: "MONTHLY", SourceClause: "3.6", GuardMin: f(0), GuardMax: f(0)},
	{Category: models.RiskCategoryAML, Code: LimitSanctionsFailures, Name: "Sanctions screening failures", Operator: models.LimitOperatorEQ, Value: f(0), Unit: "COUNT", AppetiteLevel: "Zero tolerance", OwnerRole: "RISK", Frequency: "MONTHLY", SourceClause: "3.6", GuardMin: f(0), GuardMax: f(0), UsedBy: "Compliance screening monitor"},
	{Category: models.RiskCategoryAML, Code: LimitKycOverdueReviews, Name: "KYC overdue periodic reviews", Operator: models.LimitOperatorLTE, Value: f(10), Unit: "PERCENT", Basis: "of active clients", EarlyWarning: f(7), AppetiteLevel: "Very Low", OwnerRole: "RISK", Frequency: "MONTHLY", SourceClause: "3.6", GuardMin: f(0), GuardMax: f(50), UsedBy: "KYC monitoring sweep"},

	// 3.7 IT / cyber, 3.8 reputational, 4.0 strategic — qualitative appetites
	{Category: models.RiskCategoryITCyber, Code: "IT_CYBER_APPETITE", Name: "IT and cybersecurity risk", Kind: models.LimitKindQualitative, AppetiteLevel: "Low to Moderate", OwnerRole: "ADMIN", Frequency: "QUARTERLY", SourceClause: "3.7", Notes: "Zero tolerance for deliberate control breaches; very low tolerance for material data loss."},
	{Category: models.RiskCategoryReputation, Code: "REPUTATIONAL_APPETITE", Name: "Reputational risk", Kind: models.LimitKindQualitative, AppetiteLevel: "Very Low", OwnerRole: "CEO", Frequency: "QUARTERLY", SourceClause: "3.8"},
	{Category: models.RiskCategoryStrategic, Code: "STRATEGIC_APPETITE", Name: "Strategic risk", Kind: models.LimitKindQualitative, AppetiteLevel: "Moderate", OwnerRole: "CEO", Frequency: "ANNUAL", SourceClause: "4.0"},

	// 3.9 Fraud — Zero tolerance
	{Category: models.RiskCategoryFraud, Code: "FRAUD_LOSSES_MAX", Name: "Confirmed fraud losses", Operator: models.LimitOperatorLTE, Value: f(1), Unit: "PERCENT", Basis: "of annual profit", EarlyWarning: f(0.5), AppetiteLevel: "Zero tolerance", OwnerRole: "RISK", Frequency: "QUARTERLY", SourceClause: "3.9", GuardMin: f(0), GuardMax: f(10)},
	{Category: models.RiskCategoryFraud, Code: "OPEN_FRAUD_CASES_OVER_30D_MAX", Name: "Open fraud cases over 30 days", Operator: models.LimitOperatorEQ, Value: f(0), Unit: "COUNT", AppetiteLevel: "Zero tolerance", OwnerRole: "RISK", Frequency: "MONTHLY", SourceClause: "3.9", GuardMin: f(0), GuardMax: f(0)},
	{Category: models.RiskCategoryFraud, Code: "BACKGROUND_CHECKS_MIN", Name: "Background checks before engagement", Operator: models.LimitOperatorGTE, Value: f(100), Unit: "PERCENT", Basis: "of engagements", AppetiteLevel: "Zero tolerance", OwnerRole: "ADMIN", Frequency: "QUARTERLY", SourceClause: "3.9", GuardMin: f(50), GuardMax: f(100)},
	{Category: models.RiskCategoryFraud, Code: "HIGH_RISK_ACCOUNT_REVIEW_MIN", Name: "High-risk account quarterly review", Operator: models.LimitOperatorGTE, Value: f(100), Unit: "PERCENT", Basis: "of high-risk accounts", AppetiteLevel: "Zero tolerance", OwnerRole: "RISK", Frequency: "QUARTERLY", SourceClause: "3.9", GuardMin: f(50), GuardMax: f(100)},

	// Client onboarding — the platform's own enforced parameters.
	{Category: models.RiskCategoryOnboarding, Code: LimitKycCompleteness, Name: "KYC completeness to activate a portfolio", Operator: models.LimitOperatorGTE, Value: f(98), Unit: "PERCENT", Basis: "of KYC requirements", AppetiteLevel: "Very Low", OwnerRole: "RISK", Frequency: "DAILY", Enforced: true, SourceClause: "Platform", GuardMin: f(80), GuardMax: f(100), UsedBy: "Client approval gate; portfolio activation gate"},
	{Category: models.RiskCategoryOnboarding, Code: LimitScreeningValidity, Name: "Compliance screening validity", Operator: models.LimitOperatorLTE, Value: f(90), Unit: "DAYS", AppetiteLevel: "Very Low", OwnerRole: "RISK", Frequency: "DAILY", Enforced: true, SourceClause: "Platform", GuardMin: f(30), GuardMax: f(730), UsedBy: "Portfolio activation gate; KYC sweep"},
	{Category: models.RiskCategoryOnboarding, Code: LimitScreeningWarnDays, Name: "Screening expiry warning", Operator: models.LimitOperatorLTE, Value: f(30), Unit: "DAYS", OwnerRole: "RISK", Frequency: "DAILY", Enforced: true, SourceClause: "Platform", GuardMin: f(1), GuardMax: f(180), UsedBy: "KYC sweep"},
	{Category: models.RiskCategoryOnboarding, Code: LimitFinancialValidity, Name: "Financial risk assessment validity", Operator: models.LimitOperatorLTE, Value: f(365), Unit: "DAYS", OwnerRole: "FINANCE MANAGER", Frequency: "DAILY", Enforced: true, SourceClause: "Platform", GuardMin: f(90), GuardMax: f(1095), UsedBy: "Portfolio activation gate"},
	{Category: models.RiskCategoryOnboarding, Code: LimitPlacementTurnover, Name: "Placement to turnover", Operator: models.LimitOperatorLTE, Value: f(0.30), Unit: "RATIO", Basis: "of annual turnover", OwnerRole: "FINANCE MANAGER", Frequency: "DAILY", Enforced: true, SourceClause: "Platform", GuardMin: f(0.05), GuardMax: f(5), UsedBy: "Financial risk assessment"},
	{Category: models.RiskCategoryOnboarding, Code: LimitPlacementLiquid, Name: "Placement to liquid assets", Operator: models.LimitOperatorLTE, Value: f(0.50), Unit: "RATIO", Basis: "of liquid assets", OwnerRole: "FINANCE MANAGER", Frequency: "DAILY", Enforced: true, SourceClause: "Platform", GuardMin: f(0.05), GuardMax: f(5), UsedBy: "Financial risk assessment"},
	{Category: models.RiskCategoryOnboarding, Code: LimitDebtToEquity, Name: "Debt to equity", Operator: models.LimitOperatorLTE, Value: f(2.0), Unit: "RATIO", OwnerRole: "FINANCE MANAGER", Frequency: "DAILY", Enforced: true, SourceClause: "Platform", GuardMin: f(0.5), GuardMax: f(10), UsedBy: "Financial risk assessment"},
	{Category: models.RiskCategoryOnboarding, Code: LimitCurrentRatio, Name: "Current ratio", Operator: models.LimitOperatorGTE, Value: f(1.0), Unit: "RATIO", OwnerRole: "FINANCE MANAGER", Frequency: "DAILY", Enforced: true, SourceClause: "Platform", GuardMin: f(0.25), GuardMax: f(5), UsedBy: "Financial risk assessment"},
	{Category: models.RiskCategoryOnboarding, Code: LimitFinancialGateFloor, Name: "Placement above which an individual needs a financial assessment", Operator: models.LimitOperatorGTE, Value: f(50000), Unit: "CURRENCY", Basis: "USD", OwnerRole: "FINANCE MANAGER", Frequency: "DAILY", Enforced: true, SourceClause: "Platform", GuardMin: f(0), GuardMax: f(10000000), UsedBy: "Portfolio activation gate"},

	// CMA Risk-Based Capital Adequacy minimums — the Capital Markets
	// (Licensing Requirements) Regulations' own floors, not the firm's
	// appetite for them, carried here so a regulatory change (as when the
	// minimum capital fell to KES 150m) is one edit rather than a hunt
	// through old reports for a figure to copy forward.
	{Category: models.RiskCategoryCompliance, Code: LimitCMAMinCapital, Name: "CMA minimum capital required", Operator: models.LimitOperatorGTE, Value: f(150000000), Unit: "CURRENCY", Basis: "KES", OwnerRole: "FINANCE MANAGER", Frequency: "QUARTERLY", Enforced: true, SourceClause: "CMA Capital Markets (Licensing Requirements) Regulations", GuardMin: f(0), GuardMax: f(1000000000), UsedBy: "CMA RBCA report"},
	{Category: models.RiskCategoryCompliance, Code: LimitCMAMinShareholdersFunds, Name: "CMA minimum shareholders' funds required", Operator: models.LimitOperatorGTE, Value: f(150000000), Unit: "CURRENCY", Basis: "KES", OwnerRole: "FINANCE MANAGER", Frequency: "QUARTERLY", Enforced: true, SourceClause: "CMA Capital Markets (Licensing Requirements) Regulations", GuardMin: f(0), GuardMax: f(1000000000), UsedBy: "CMA RBCA report"},
	{Category: models.RiskCategoryCompliance, Code: LimitCMAMinLiquidCapitalFloor, Name: "CMA minimum liquid capital floor", Operator: models.LimitOperatorGTE, Value: f(50000000), Unit: "CURRENCY", Basis: "KES", OwnerRole: "FINANCE MANAGER", Frequency: "QUARTERLY", Enforced: true, SourceClause: "CMA Capital Markets (Licensing Requirements) Regulations", GuardMin: f(0), GuardMax: f(1000000000), UsedBy: "CMA RBCA report", Notes: "The minimum liquid capital required is the greater of this floor and the percentage below, applied to current liabilities (Other payables)."},
	{Category: models.RiskCategoryCompliance, Code: LimitCMALiquidCapitalPct, Name: "CMA liquid capital requirement, % of current liabilities", Operator: models.LimitOperatorGTE, Value: f(8), Unit: "PERCENT", Basis: "of current liabilities", OwnerRole: "FINANCE MANAGER", Frequency: "QUARTERLY", Enforced: true, SourceClause: "CMA Capital Markets (Licensing Requirements) Regulations", GuardMin: f(0), GuardMax: f(100), UsedBy: "CMA RBCA report"},
	// Not a regulatory floor like the four above but the firm's own paid-up
	// capital, kept alongside them because it is the figure they are tested
	// against and has the same shape: one standing number, owned by Finance,
	// changed rarely and deliberately. Seeded at 0 — a firm's real paid-up
	// capital is not something this system can invent, so it reads zero until
	// Finance publishes it here, and the return says zero rather than
	// inventing a figure of its own.
	{Category: models.RiskCategoryCompliance, Code: LimitCMAShareCapital, Name: "SIBK issued and paid-up share capital", Operator: models.LimitOperatorGTE, Value: f(0), Unit: "CURRENCY", Basis: "KES", OwnerRole: "FINANCE MANAGER", Frequency: "ANNUALLY", Enforced: false, SourceClause: "Firm's own capital structure", GuardMin: f(0), GuardMax: f(100000000000), UsedBy: "CMA RBCA report", Notes: "Paid Up Capital on the CMA return, and the base of Total Shareholders' Funds. Update it here when capital is issued or called up; the return reads it on every open."},
}

func f(v float64) *float64 { return &v }

// limitCache holds the published version's limits. Publishing invalidates it;
// otherwise it is refreshed every minute, so a gate never queries per call.
var limitCache = struct {
	sync.RWMutex
	versionID string
	values    map[string]models.RiskAppetiteLimit
	loadedAt  time.Time
}{}

// EnsureRiskAppetiteSeeded publishes version 1 from the statement on a fresh
// install. It never touches an existing published version.
func EnsureRiskAppetiteSeeded() {
	var count int64
	if err := DB.Model(&models.RiskAppetiteVersion{}).Count(&count).Error; err != nil {
		slog.Error("Risk appetite seeding failed", "error", err)
		return
	}
	if count > 0 {
		return
	}

	now := time.Now()
	today := now.Format(dateLayout)
	version := models.RiskAppetiteVersion{
		ID:              uuid.NewString(),
		Version:         1,
		Status:          models.RiskAppetitePublished,
		OverallAppetite: "Moderate and Controlled",
		EffectiveFrom:   &today,
		ChangeSummary:   "Seeded from the Risk Appetite Statement.",
		PublishedAt:     &now,
	}
	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Omit("Limits").Create(&version).Error; err != nil {
			return err
		}
		return tx.Create(limitsFor(version.ID, limitDefaults)).Error
	})
	if err != nil {
		slog.Error("Risk appetite seeding failed", "error", err)
		return
	}
	invalidateLimitCache()
	slog.Info("Risk appetite register seeded", "limits", len(limitDefaults))
}

// limitsFor copies a template set onto a version, giving each row an id.
func limitsFor(versionID string, source []models.RiskAppetiteLimit) *[]models.RiskAppetiteLimit {
	rows := make([]models.RiskAppetiteLimit, 0, len(source))
	for _, limit := range source {
		limit.ID = uuid.NewString()
		limit.VersionID = versionID
		if limit.Kind == "" {
			limit.Kind = models.LimitKindQuantitative
		}
		limit.CreatedAt, limit.UpdatedAt = time.Time{}, time.Time{}
		rows = append(rows, limit)
	}
	return &rows
}

// EnsureCMALimitsBackfilled adds the CMA capital-adequacy limits to a
// deployment's published version seeded before they existed — a no-op once
// every code below is on file, and left alone entirely if nothing has been
// published yet (EnsureRiskAppetiteSeeded, which runs first, is what seeds
// that from limitDefaults, CMA limits included).
func EnsureCMALimitsBackfilled() {
	var version models.RiskAppetiteVersion
	if err := DB.Where("status = ?", models.RiskAppetitePublished).First(&version).Error; err != nil {
		return
	}
	codes := []string{LimitCMAMinCapital, LimitCMAMinShareholdersFunds,
		LimitCMAMinLiquidCapitalFloor, LimitCMALiquidCapitalPct, LimitCMAShareCapital,
		// The governance registers' own clocks, added with them.
		LimitComplaintUpdateDays, LimitComplaintEscalationDays,
		LimitComplaintNotifyHours, LimitConflictReviewDays}
	missing := make([]models.RiskAppetiteLimit, 0, len(codes))
	for _, code := range codes {
		var existing models.RiskAppetiteLimit
		err := DB.Where("version_id = ? AND code = ?", version.ID, code).First(&existing).Error
		if err == nil {
			continue
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			continue
		}
		for _, limit := range limitDefaults {
			if limit.Code == code {
				missing = append(missing, limit)
				break
			}
		}
	}
	if len(missing) == 0 {
		return
	}
	if err := DB.Create(limitsFor(version.ID, missing)).Error; err != nil {
		slog.Error("Could not backfill the CMA capital-adequacy limits", "error", err)
		return
	}
	invalidateLimitCache()
}

func invalidateLimitCache() {
	limitCache.Lock()
	limitCache.values = nil
	limitCache.Unlock()
}

// publishedLimits returns the published version's limits, by code.
func publishedLimits() (string, map[string]models.RiskAppetiteLimit) {
	limitCache.RLock()
	if limitCache.values != nil && time.Since(limitCache.loadedAt) < time.Minute {
		id, values := limitCache.versionID, limitCache.values
		limitCache.RUnlock()
		return id, values
	}
	limitCache.RUnlock()

	var version models.RiskAppetiteVersion
	err := DB.Preload("Limits").Where("status = ?", models.RiskAppetitePublished).First(&version).Error
	values := make(map[string]models.RiskAppetiteLimit)
	if err != nil {
		// No published version (a fresh database mid-migration): fall back to
		// the statement's own figures so a gate still has a threshold.
		for _, limit := range limitDefaults {
			values[limit.Code] = limit
		}
		version.ID = ""
	} else {
		for _, limit := range version.Limits {
			values[limit.Code] = limit
		}
	}

	limitCache.Lock()
	limitCache.versionID, limitCache.values, limitCache.loadedAt = version.ID, values, time.Now()
	limitCache.Unlock()
	return version.ID, values
}

// LimitValue returns a limit's current figure, and whether it is set at all.
// Every gate reads its threshold this way rather than from a constant.
func LimitValue(code string) (float64, bool) {
	_, values := publishedLimits()
	limit, ok := values[code]
	if !ok || limit.Value == nil {
		return 0, false
	}
	return *limit.Value, true
}

// LimitOr returns the limit's figure, or the fallback when it is unset.
func LimitOr(code string, fallback float64) float64 {
	if value, ok := LimitValue(code); ok {
		return value
	}
	return fallback
}

// CurrentRiskAppetiteVersionID identifies the version a decision was judged
// against, stored alongside the decision so a later change never rewrites it.
func CurrentRiskAppetiteVersionID() string {
	id, _ := publishedLimits()
	return id
}

/* ---- Reading and editing ---- */

// RiskAppetiteView is a version with its limits grouped by category.
type RiskAppetiteView struct {
	models.RiskAppetiteVersion
	Categories []RiskAppetiteCategory `json:"categories"`
}

type RiskAppetiteCategory struct {
	Category      string                     `json:"category"`
	AppetiteLevel string                     `json:"appetite_level"`
	Limits        []models.RiskAppetiteLimit `json:"limits"`
}

var categoryOrder = []string{
	models.RiskCategoryOnboarding, models.RiskCategoryCredit, models.RiskCategoryMarket,
	models.RiskCategoryLiquidity, models.RiskCategoryOperational, models.RiskCategoryCompliance,
	models.RiskCategoryAML, models.RiskCategoryITCyber, models.RiskCategoryReputation,
	models.RiskCategoryFraud, models.RiskCategoryStrategic,
}

// GetRiskAppetite returns one version, or the published one for "current"
// and the open draft for "draft".
func GetRiskAppetite(selector string) (*RiskAppetiteView, error) {
	var version models.RiskAppetiteVersion
	query := DB.Preload("Limits")

	switch strings.ToLower(strings.TrimSpace(selector)) {
	case "", "current", "published":
		query = query.Where("status = ?", models.RiskAppetitePublished)
	case "draft":
		query = query.Where("status = ?", models.RiskAppetiteDraft)
	default:
		query = query.Where("id = ?", selector)
	}

	if err := query.First(&version).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("No risk appetite version found")
		}
		return nil, err
	}
	return groupLimits(version), nil
}

func groupLimits(version models.RiskAppetiteVersion) *RiskAppetiteView {
	byCategory := map[string][]models.RiskAppetiteLimit{}
	for _, limit := range version.Limits {
		byCategory[limit.Category] = append(byCategory[limit.Category], limit)
	}
	view := RiskAppetiteView{RiskAppetiteVersion: version, Categories: []RiskAppetiteCategory{}}
	for _, category := range categoryOrder {
		limits, ok := byCategory[category]
		if !ok {
			continue
		}
		level := ""
		for _, limit := range limits {
			if limit.AppetiteLevel != "" {
				level = limit.AppetiteLevel
				break
			}
		}
		view.Categories = append(view.Categories, RiskAppetiteCategory{
			Category: category, AppetiteLevel: level, Limits: limits,
		})
	}
	view.Limits = nil // the grouped view carries them
	return &view
}

// ListRiskAppetiteVersions returns the version history, newest first.
func ListRiskAppetiteVersions() ([]models.RiskAppetiteVersion, error) {
	versions := []models.RiskAppetiteVersion{}
	if err := DB.Order("version DESC").Find(&versions).Error; err != nil {
		return nil, err
	}
	return versions, nil
}

// StartRiskAppetiteDraft opens a draft copied from the published version, so
// an edit never touches what the gates are reading.
func StartRiskAppetiteDraft(actor *models.User) (*RiskAppetiteView, error) {
	var existing models.RiskAppetiteVersion
	err := DB.Where("status = ?", models.RiskAppetiteDraft).First(&existing).Error
	if err == nil {
		return GetRiskAppetite(existing.ID)
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}

	var published models.RiskAppetiteVersion
	if err := DB.Preload("Limits").Where("status = ?", models.RiskAppetitePublished).
		First(&published).Error; err != nil {
		return nil, NotFound("There is no published risk appetite version to copy")
	}

	draft := models.RiskAppetiteVersion{
		ID:              uuid.NewString(),
		Version:         published.Version + 1,
		Status:          models.RiskAppetiteDraft,
		OverallAppetite: published.OverallAppetite,
		SupersedesID:    &published.ID,
		CreatedBy:       actor.ID,
	}
	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Omit("Limits").Create(&draft).Error; err != nil {
			return err
		}
		return tx.Create(limitsFor(draft.ID, published.Limits)).Error
	})
	if err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleRisk, "Opened risk appetite draft", draft.ID,
		fmt.Sprintf("Version %d copied from version %d", draft.Version, published.Version))
	return GetRiskAppetite(draft.ID)
}

// LimitUpdate is what an editor may change. Operator, unit and basis are
// fixed per code because the code that reads a limit relies on them.
type LimitUpdate struct {
	Value         *float64 `json:"value"`
	EarlyWarning  *float64 `json:"early_warning_value"`
	AppetiteLevel string   `json:"appetite_level"`
	Frequency     string   `json:"monitoring_frequency"`
	OwnerRole     string   `json:"owner_role"`
	Notes         string   `json:"notes"`
}

// UpdateRiskAppetiteLimit edits one limit of the open draft.
func UpdateRiskAppetiteLimit(actor *models.User, limitID string, input LimitUpdate) (*models.RiskAppetiteLimit, error) {
	var limit models.RiskAppetiteLimit
	if err := DB.Where("id = ?", limitID).First(&limit).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("Limit not found")
		}
		return nil, err
	}

	var version models.RiskAppetiteVersion
	if err := DB.Where("id = ?", limit.VersionID).First(&version).Error; err != nil {
		return nil, err
	}
	if version.Status != models.RiskAppetiteDraft {
		return nil, Conflict("Only a draft can be edited; open a new draft to change a published limit")
	}

	before := limit
	if input.Value != nil {
		if limit.Kind == models.LimitKindQualitative {
			return nil, BadRequest("A qualitative appetite has no figure to set")
		}
		value := *input.Value
		// Zero tolerance is a Board position, not a number to drift: raising
		// one off zero takes an administrator and a note.
		if before.Value != nil && *before.Value == 0 && value != 0 {
			if !actor.HasPermission(PermAdminRoles) {
				return nil, Forbidden("Only an administrator can raise a zero-tolerance limit")
			}
			if strings.TrimSpace(input.Notes) == "" {
				return nil, BadRequest("Raising a zero-tolerance limit needs a note explaining why")
			}
		}
		if limit.GuardMin != nil && value < *limit.GuardMin {
			return nil, BadRequest(fmt.Sprintf("%s cannot be set below %s (%s)",
				limit.Name, trimNumber(*limit.GuardMin), limit.Unit))
		}
		if limit.GuardMax != nil && value > *limit.GuardMax {
			return nil, BadRequest(fmt.Sprintf("%s cannot be set above %s (%s)",
				limit.Name, trimNumber(*limit.GuardMax), limit.Unit))
		}
		limit.Value = &value
	}
	if input.EarlyWarning != nil {
		limit.EarlyWarning = input.EarlyWarning
	}
	setText(&limit.AppetiteLevel, input.AppetiteLevel)
	setText(&limit.Frequency, input.Frequency)
	setText(&limit.OwnerRole, input.OwnerRole)
	if strings.TrimSpace(input.Notes) != "" {
		limit.Notes = strings.TrimSpace(input.Notes)
	}

	if err := DB.Save(&limit).Error; err != nil {
		return nil, err
	}
	RecordAudit(actor, AuditModuleRisk, "Edited risk appetite limit", limit.Code,
		fmt.Sprintf("%s: %s → %s", limit.Name, describeLimit(before), describeLimit(limit)))
	return &limit, nil
}

// PublishRiskAppetite makes the draft the version every gate reads. The
// statement requires formal Board approval for a material change, so the
// minute reference and date are mandatory.
type PublishRiskAppetiteInput struct {
	EffectiveFrom    string `json:"effective_from"`
	ChangeSummary    string `json:"change_summary"`
	BoardApprovalRef string `json:"board_approval_ref"`
	BoardApprovedOn  string `json:"board_approved_on"`
	OverallAppetite  string `json:"overall_appetite"`
}

func PublishRiskAppetite(actor *models.User, versionID string, input PublishRiskAppetiteInput) (*RiskAppetiteView, error) {
	var version models.RiskAppetiteVersion
	if err := DB.Where("id = ?", versionID).First(&version).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("Version not found")
		}
		return nil, err
	}
	if version.Status != models.RiskAppetiteDraft {
		return nil, Conflict("Only a draft can be published")
	}
	if strings.TrimSpace(input.ChangeSummary) == "" {
		return nil, BadRequest("Say what changed in this version")
	}
	if strings.TrimSpace(input.BoardApprovalRef) == "" || strings.TrimSpace(input.BoardApprovedOn) == "" {
		return nil, BadRequest("Board approval reference and date are required to publish a risk appetite version")
	}
	effectiveFrom, err := optionalDate(input.EffectiveFrom)
	if err != nil {
		return nil, err
	}
	if effectiveFrom == nil {
		today := time.Now().Format(dateLayout)
		effectiveFrom = &today
	}
	approvedOn, err := optionalDate(input.BoardApprovedOn)
	if err != nil {
		return nil, err
	}

	now := time.Now()
	version.Status = models.RiskAppetitePublished
	version.EffectiveFrom = effectiveFrom
	version.ChangeSummary = strings.TrimSpace(input.ChangeSummary)
	version.BoardApprovalRef = strings.TrimSpace(input.BoardApprovalRef)
	version.BoardApprovedOn = approvedOn
	version.PublishedBy = &actor.ID
	version.PublishedAt = &now
	setText(&version.OverallAppetite, input.OverallAppetite)

	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&models.RiskAppetiteVersion{}).
			Where("status = ?", models.RiskAppetitePublished).
			Update("status", models.RiskAppetiteSuperseded).Error; err != nil {
			return err
		}
		return tx.Omit("Limits").Save(&version).Error
	})
	if err != nil {
		return nil, err
	}

	invalidateLimitCache()
	RecordAudit(actor, AuditModuleRisk, "Published risk appetite version", version.ID,
		fmt.Sprintf("Version %d effective %s, Board ref %s", version.Version, *effectiveFrom, version.BoardApprovalRef))
	return GetRiskAppetite(version.ID)
}

/* ---- Measurement ---- */

// RecordMeasurement stores one observation against a limit and returns where
// it stands: within, at the early warning, or in breach.
func RecordMeasurement(actor *models.User, code string, asOf string, value float64, source, note string) (*models.RiskAppetiteMeasurement, error) {
	_, values := publishedLimits()
	limit, ok := values[code]
	if !ok {
		return nil, NotFound("Limit " + code + " is not in the register")
	}
	// The caller may pass a date the driver handed back as a timestamp.
	date, err := optionalDate(normaliseDate(asOf))
	if err != nil {
		return nil, err
	}
	if date == nil {
		today := time.Now().Format(dateLayout)
		date = &today
	}

	measurement := models.RiskAppetiteMeasurement{
		ID:            uuid.NewString(),
		LimitCode:     code,
		AsOf:          *date,
		MeasuredValue: value,
		Status:        MeasurementStatus(limit, value),
		Source:        source,
		Note:          strings.TrimSpace(note),
	}
	if actor != nil {
		measurement.CapturedBy = &actor.ID
	}
	if err := DB.Create(&measurement).Error; err != nil {
		return nil, err
	}
	if measurement.Status == models.MeasurementBreach {
		slog.Warn("Risk appetite limit breached", "limit", code, "value", value)
	}
	return &measurement, nil
}

// MeasurementStatus places a measured figure against its limit.
func MeasurementStatus(limit models.RiskAppetiteLimit, value float64) string {
	if limit.Value == nil {
		return models.MeasurementWithin
	}
	switch limit.Operator {
	case models.LimitOperatorLTE:
		if value > *limit.Value {
			return models.MeasurementBreach
		}
		if limit.EarlyWarning != nil && value >= *limit.EarlyWarning {
			return models.MeasurementEarlyWarning
		}
	case models.LimitOperatorGTE:
		if value < *limit.Value {
			return models.MeasurementBreach
		}
		if limit.EarlyWarning != nil && value <= *limit.EarlyWarning {
			return models.MeasurementEarlyWarning
		}
	case models.LimitOperatorEQ:
		if value != *limit.Value {
			return models.MeasurementBreach
		}
	}
	return models.MeasurementWithin
}

// LimitStatus is one limit with its latest measurement, for the dashboard.
type LimitStatus struct {
	models.RiskAppetiteLimit
	MeasuredValue *float64 `json:"measured_value"`
	MeasuredOn    string   `json:"measured_on"`
	Status        string   `json:"status"`
}

// RiskAppetiteDashboard returns every limit with where it currently stands.
func RiskAppetiteDashboard() ([]LimitStatus, error) {
	view, err := GetRiskAppetite("current")
	if err != nil {
		return nil, err
	}

	var latest []models.RiskAppetiteMeasurement
	if err := DB.Raw(`SELECT DISTINCT ON (limit_code) * FROM risk_appetite_measurements
		ORDER BY limit_code, as_of DESC, created_at DESC`).Scan(&latest).Error; err != nil {
		return nil, err
	}
	byCode := make(map[string]models.RiskAppetiteMeasurement, len(latest))
	for _, measurement := range latest {
		byCode[measurement.LimitCode] = measurement
	}

	rows := []LimitStatus{}
	for _, category := range view.Categories {
		for _, limit := range category.Limits {
			status := LimitStatus{RiskAppetiteLimit: limit}
			if measurement, ok := byCode[limit.Code]; ok {
				value := measurement.MeasuredValue
				status.MeasuredValue = &value
				status.MeasuredOn = normaliseDate(measurement.AsOf)
				status.Status = measurement.Status
			}
			rows = append(rows, status)
		}
	}
	return rows, nil
}

// MeasureSystemLimits computes the limits the platform can see for itself —
// KYC overdue reviews, sanctions screening failures, and the concentration
// and liquidity figures that fall out of fund holdings — and records them.
func MeasureSystemLimits(now time.Time) error {
	today := now.Format(dateLayout)

	// KYC overdue periodic reviews: active clients whose file is below the
	// completeness limit or whose screening has lapsed.
	var activeClients, overdue int64
	if err := DB.Model(&models.ClientProfile{}).
		Where("onboarding_status = ?", StatusActive).Count(&activeClients).Error; err != nil {
		return err
	}
	if activeClients > 0 {
		if err := DB.Raw(`SELECT COUNT(*) FROM client_profiles c
			WHERE c.onboarding_status = ?
			AND NOT EXISTS (
				SELECT 1 FROM screening_records s
				WHERE s.client_id = c.client_id AND s.decision = ?
				AND s.status = ? AND s.valid_until >= ? AND s.stale = false
			)`, StatusActive, models.DecisionCleared, models.ScreeningCompleted, today).
			Scan(&overdue).Error; err != nil {
			return err
		}
		percent := float64(overdue) / float64(activeClients) * 100
		if _, err := RecordMeasurement(nil, LimitKycOverdueReviews, today, round2(percent), "SYSTEM",
			fmt.Sprintf("%d of %d active clients without a current cleared screening", overdue, activeClients)); err != nil {
			return err
		}
	}

	// Sanctions screening failures: clients carrying a RED outcome.
	var sanctioned int64
	if err := DB.Model(&models.ScreeningRecord{}).
		Where("outcome = ? AND superseded_by_id IS NULL", models.OutcomeRed).
		Count(&sanctioned).Error; err != nil {
		return err
	}
	if _, err := RecordMeasurement(nil, LimitSanctionsFailures, today, float64(sanctioned), "SYSTEM",
		"Clients with an unresolved RED screening outcome"); err != nil {
		return err
	}

	// Concentration and liquidity, from the latest final fund valuations.
	if err := measureHoldingLimits(today); err != nil {
		return err
	}
	return nil
}

// describeLimit renders a limit for an audit line.
func describeLimit(limit models.RiskAppetiteLimit) string {
	if limit.Value == nil {
		return "unset"
	}
	operator := map[string]string{models.LimitOperatorLTE: "≤", models.LimitOperatorGTE: "≥", models.LimitOperatorEQ: "="}[limit.Operator]
	return strings.TrimSpace(fmt.Sprintf("%s %s %s %s", operator, trimNumber(*limit.Value), limit.Unit, limit.Basis))
}

func trimNumber(value float64) string {
	return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%.4f", value), "0"), ".")
}
