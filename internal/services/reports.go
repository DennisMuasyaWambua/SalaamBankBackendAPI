package services

import (
	"fmt"
	"strconv"
	"time"

	"fundmanagementbackend/internal/models"
)

// Report is a rendered tabular export. Handlers turn it into CSV.
type Report struct {
	Filename string
	Title    string
	Header   []string
	Rows     [][]string
}

// ReportKind identifies an export. Every kind below is derived from live data;
// nothing here is generated from placeholder figures.
const (
	ReportClients       = "clients"
	ReportPortfolios    = "portfolios"
	ReportOrders        = "orders"
	ReportApprovals     = "approvals"
	ReportCash          = "cash"
	ReportMaturity      = "maturity"
	ReportKYCCompliance = "kyc-compliance"
	ReportManagement    = "management-pack"
	ReportClientFunds   = "client-funds"
	ReportGeneralLedger = "general-ledger"
	ReportTrialBalance  = "trial-balance"
)

// AvailableReports is the catalogue the reporting centre offers.
var AvailableReports = []string{
	ReportManagement,
	ReportClients,
	ReportPortfolios,
	ReportOrders,
	ReportApprovals,
	ReportCash,
	ReportMaturity,
	ReportKYCCompliance,
	ReportClientFunds,
	ReportGeneralLedger,
	ReportTrialBalance,
}

// BuildReport assembles the named export.
func BuildReport(kind string) (*Report, error) {
	stamp := time.Now().Format("2006-01-02")

	switch kind {
	case ReportClients:
		return buildClientsReport(stamp)
	case ReportPortfolios:
		return buildPortfoliosReport(stamp)
	case ReportOrders:
		return buildOrdersReport(stamp)
	case ReportApprovals:
		return buildApprovalsReport(stamp)
	case ReportCash:
		return buildCashReport(stamp)
	case ReportMaturity:
		return buildMaturityReport(stamp)
	case ReportKYCCompliance:
		return buildKYCReport(stamp)
	case ReportManagement:
		return buildManagementReport(stamp)
	case ReportClientFunds:
		return buildClientFundsReport(stamp)
	case ReportGeneralLedger:
		return buildGeneralLedgerReport(stamp)
	case ReportTrialBalance:
		return buildTrialBalanceReport(stamp)
	default:
		return nil, BadRequest("Unknown report: " + kind)
	}
}

func buildClientsReport(stamp string) (*Report, error) {
	clients, err := ListClients(ClientFilters{})
	if err != nil {
		return nil, err
	}

	rows := make([][]string, 0, len(clients))
	for _, client := range clients {
		rows = append(rows, []string{
			client.ClientID,
			client.ClientName,
			client.ClientType,
			client.OnboardingStatus,
			client.RiskTolerance,
			strconv.FormatInt(client.PortfolioCount, 10),
			plainAmount(client.AUM),
			fmt.Sprintf("%d/%d", client.DocumentsVerified, client.DocumentsTotal),
		})
	}

	return &Report{
		Filename: "clients-" + stamp + ".csv",
		Title:    "Client Register",
		Header: []string{
			"Client ID", "Client", "Type", "Onboarding Status", "Risk Tolerance",
			"Portfolios", "AUM (KES)", "KYC Verified",
		},
		Rows: rows,
	}, nil
}

func buildPortfoliosReport(stamp string) (*Report, error) {
	portfolios, err := ListPortfolios("")
	if err != nil {
		return nil, err
	}

	rows := make([][]string, 0, len(portfolios))
	for _, portfolio := range portfolios {
		rows = append(rows, []string{
			portfolio.ID,
			portfolio.Name,
			portfolio.ClientName,
			portfolio.MandateType,
			portfolio.Custodian,
			portfolio.ManagerName,
			plainAmount(portfolio.AUM),
			plainAmount(portfolio.CashBalance),
		})
	}

	return &Report{
		Filename: "portfolio-statement-" + stamp + ".csv",
		Title:    "Portfolio Statement",
		Header: []string{
			"Portfolio ID", "Portfolio", "Client", "Mandate", "Custodian",
			"Manager", "AUM (KES)", "Cash (KES)",
		},
		Rows: rows,
	}, nil
}

func buildOrdersReport(stamp string) (*Report, error) {
	orders, err := ListOrders("", "")
	if err != nil {
		return nil, err
	}

	rows := make([][]string, 0, len(orders))
	for _, order := range orders {
		stage := ""
		if order.Approval != nil {
			stage = order.Approval.Stage
		}
		rows = append(rows, []string{
			order.ID,
			order.PortfolioName,
			order.InstrumentID,
			order.AssetClass,
			order.Side,
			plainAmount(order.Amount),
			strconv.FormatFloat(order.PriceRate, 'f', -1, 64),
			order.Status,
			stage,
			order.MakerName,
			dateOrBlank(order.MaturityDate),
		})
	}

	return &Report{
		Filename: "orders-" + stamp + ".csv",
		Title:    "Order Blotter",
		Header: []string{
			"Order ID", "Portfolio", "Instrument", "Asset Class", "Side",
			"Amount (KES)", "Price/Rate", "Status", "Stage", "Maker", "Maturity",
		},
		Rows: rows,
	}, nil
}

func buildApprovalsReport(stamp string) (*Report, error) {
	approvals, err := ListApprovals(true)
	if err != nil {
		return nil, err
	}

	rows := make([][]string, 0, len(approvals))
	for _, approval := range approvals {
		rows = append(rows, []string{
			approval.ID,
			approval.Module,
			approval.ReferenceID,
			approval.Stage,
			userRef(approval.CheckerID),
			userRef(approval.ApproverID),
			timeOrBlank(approval.ApprovedAt),
		})
	}

	return &Report{
		Filename: "approvals-" + stamp + ".csv",
		Title:    "Approval Register",
		Header:   []string{"Approval ID", "Module", "Reference", "Stage", "Checker", "Approver", "Decided"},
		Rows:     rows,
	}, nil
}

// buildCashReport shows the cash position per portfolio and what is committed
// to approved orders against it.
func buildCashReport(stamp string) (*Report, error) {
	portfolios, err := ListPortfolios("")
	if err != nil {
		return nil, err
	}

	committed, err := committedByPortfolio()
	if err != nil {
		return nil, err
	}

	rows := make([][]string, 0, len(portfolios))
	for _, portfolio := range portfolios {
		outstanding := committed[portfolio.ID]
		rows = append(rows, []string{
			portfolio.Name,
			portfolio.ClientName,
			plainAmount(portfolio.AUM),
			plainAmount(portfolio.CashBalance),
			plainAmount(outstanding),
			plainAmount(portfolio.CashBalance - outstanding),
		})
	}

	return &Report{
		Filename: "cash-position-" + stamp + ".csv",
		Title:    "Cash Position",
		Header: []string{
			"Portfolio", "Client", "AUM (KES)", "Cash (KES)",
			"Committed to Approved Orders (KES)", "Uncommitted Cash (KES)",
		},
		Rows: rows,
	}, nil
}

// buildMaturityReport buckets dated instruments by how far out they redeem.
func buildMaturityReport(stamp string) (*Report, error) {
	var orders []models.Order
	if err := DB.Where("maturity_date IS NOT NULL AND status = ?", OrderApproved).
		Order("maturity_date").Find(&orders).Error; err != nil {
		return nil, err
	}

	portfolioNames, err := portfolioNameLookup()
	if err != nil {
		return nil, err
	}

	rows := make([][]string, 0, len(orders))
	for _, order := range orders {
		rows = append(rows, []string{
			order.InstrumentID,
			order.AssetClass,
			portfolioNames[order.PortfolioID],
			plainAmount(order.Amount),
			dateOrBlank(order.MaturityDate),
			maturityBucket(order.MaturityDate),
		})
	}

	return &Report{
		Filename: "maturity-ladder-" + stamp + ".csv",
		Title:    "Maturity Ladder",
		Header:   []string{"Instrument", "Asset Class", "Portfolio", "Amount (KES)", "Maturity", "Bucket"},
		Rows:     rows,
	}, nil
}

// buildKYCReport is the CMA-facing view of onboarding completeness.
func buildKYCReport(stamp string) (*Report, error) {
	clients, err := ListClients(ClientFilters{})
	if err != nil {
		return nil, err
	}

	rows := make([][]string, 0, len(clients))
	for _, client := range clients {
		outcome := "Complete"
		switch {
		case client.DocumentsTotal == 0:
			outcome = "No documents submitted"
		case client.DocumentsVerified < client.DocumentsTotal:
			outcome = "Verification outstanding"
		}
		rows = append(rows, []string{
			client.ClientID,
			client.ClientName,
			client.ClientType,
			client.OnboardingStatus,
			strconv.FormatInt(client.DocumentsTotal, 10),
			strconv.FormatInt(client.DocumentsVerified, 10),
			outcome,
		})
	}

	return &Report{
		Filename: "kyc-compliance-" + stamp + ".csv",
		Title:    "KYC / AML Completeness",
		Header: []string{
			"Client ID", "Client", "Type", "Onboarding Status",
			"Documents", "Verified", "Outcome",
		},
		Rows: rows,
	}, nil
}

func buildManagementReport(stamp string) (*Report, error) {
	summary, err := BuildDashboardSummary()
	if err != nil {
		return nil, err
	}

	rows := [][]string{
		{"Total AUM (KES)", plainAmount(summary.TotalAUM)},
		{"Invested (KES)", plainAmount(summary.InvestedAmount)},
		{"Cash (KES)", plainAmount(summary.CashBalance)},
		{"Clients", strconv.FormatInt(summary.ClientCount, 10)},
		{"Active clients", strconv.FormatInt(summary.ActiveClients, 10)},
		{"Clients pending KYC", strconv.FormatInt(summary.PendingKYC, 10)},
		{"Portfolios", strconv.FormatInt(summary.PortfolioCount, 10)},
		{"Open orders", strconv.FormatInt(summary.OpenOrders, 10)},
		{"Pending approvals", strconv.FormatInt(summary.PendingApprovals, 10)},
	}
	for _, slice := range summary.Allocation {
		rows = append(rows, []string{"Allocation — " + slice.AssetClass + " (KES)", plainAmount(slice.Amount)})
	}

	return &Report{
		Filename: "management-pack-" + stamp + ".csv",
		Title:    "Management Pack",
		Header:   []string{"Measure", "Value"},
		Rows:     rows,
	}, nil
}

// buildClientFundsReport exports the client funds ledger with the control
// columns the statement formula is built from.
func buildClientFundsReport(stamp string) (*Report, error) {
	ledger, err := BuildFundsLedger(TransactionFilters{})
	if err != nil {
		return nil, err
	}

	rows := make([][]string, 0, len(ledger.Rows)+1)
	for _, row := range ledger.Rows {
		rows = append(rows, []string{
			row.Date, row.ClientName, row.PortfolioName, row.TxnType, row.Reference, row.Currency,
			plainAmount(row.Receipts), plainAmount(row.Investments), plainAmount(row.Profit),
			plainAmount(row.Fees), plainAmount(row.Withdrawals), plainAmount(row.Transfers), plainAmount(row.Closing),
		})
	}
	rows = append(rows, []string{
		"", "", "", "TOTAL", "", baseCurrency,
		plainAmount(ledger.Totals.Receipts), plainAmount(ledger.Totals.Investments), plainAmount(ledger.Totals.Profit),
		plainAmount(ledger.Totals.Fees), plainAmount(ledger.Totals.Withdrawals), plainAmount(ledger.Totals.Transfers),
		plainAmount(ledger.Totals.Closing),
	})

	return &Report{
		Filename: "client-funds-ledger-" + stamp + ".csv",
		Title:    "Client Funds Ledger",
		Header: []string{
			"Date", "Client", "Portfolio", "Type", "Reference", "Currency",
			"Receipts", "Investments", "Profit", "Fees", "Withdrawals", "Transfers", "Closing",
		},
		Rows: rows,
	}, nil
}

func buildGeneralLedgerReport(stamp string) (*Report, error) {
	entries, err := BuildGeneralLedger("", "", "")
	if err != nil {
		return nil, err
	}

	rows := make([][]string, 0, len(entries))
	for _, entry := range entries {
		rows = append(rows, []string{
			entry.EntryDate, entry.EntryNo, entry.Narrative,
			entry.DebitAccount + " · " + entry.DebitName,
			entry.CreditAccount + " · " + entry.CreditName,
			plainAmount(entry.Amount), entry.Currency, entry.Status,
		})
	}

	return &Report{
		Filename: "general-ledger-" + stamp + ".csv",
		Title:    "General Ledger",
		Header:   []string{"Date", "JE No.", "Narrative", "Debit Account", "Credit Account", "Amount", "Currency", "Status"},
		Rows:     rows,
	}, nil
}

func buildTrialBalanceReport(stamp string) (*Report, error) {
	trialBalance, err := BuildTrialBalance("", "")
	if err != nil {
		return nil, err
	}

	rows := make([][]string, 0, len(trialBalance.Rows)+1)
	for _, row := range trialBalance.Rows {
		rows = append(rows, []string{
			row.Code, row.Name, row.Type, plainAmount(row.Debit), plainAmount(row.Credit),
		})
	}
	rows = append(rows, []string{
		"", "Total", "", plainAmount(trialBalance.TotalDebit), plainAmount(trialBalance.TotalCredit),
	})

	return &Report{
		Filename: "trial-balance-" + stamp + ".csv",
		Title:    "Trial Balance",
		Header:   []string{"Account", "Name", "Type", "Debit (KES)", "Credit (KES)"},
		Rows:     rows,
	}, nil
}

/* ---- helpers ---- */

func committedByPortfolio() (map[string]float64, error) {
	var rows []struct {
		PortfolioID string  `gorm:"column:portfolio_id"`
		Total       float64 `gorm:"column:total"`
	}
	if err := DB.Model(&models.Order{}).
		Select("portfolio_id, COALESCE(SUM(amount), 0) AS total").
		Where("status = ?", OrderApproved).
		Group("portfolio_id").
		Scan(&rows).Error; err != nil {
		return nil, err
	}

	totals := make(map[string]float64, len(rows))
	for _, row := range rows {
		totals[row.PortfolioID] = row.Total
	}
	return totals, nil
}

func portfolioNameLookup() (map[string]string, error) {
	var portfolios []models.Portfolio
	if err := DB.Find(&portfolios).Error; err != nil {
		return nil, err
	}
	names := make(map[string]string, len(portfolios))
	for _, portfolio := range portfolios {
		names[portfolio.ID] = portfolio.Name
	}
	return names, nil
}

func maturityBucket(value *string) string {
	if value == nil {
		return "Undated"
	}
	maturity, err := time.Parse("2006-01-02", *value)
	if err != nil {
		return "Undated"
	}

	days := int(time.Until(maturity).Hours() / 24)
	switch {
	case days < 0:
		return "Matured"
	case days <= 30:
		return "0-30 days"
	case days <= 90:
		return "31-90 days"
	default:
		return "90+ days"
	}
}

// plainAmount renders a float64 figure to two decimals, unadorned, for an
// audit line or a narration — as against search.go's formatAmount, which
// prefixes a currency and blanks a zero.
//
// Renamed from money: a package-level identifier is visible in every file of
// the package whether that file imports anything or not, so a function
// called money made it impossible to import internal/money — the decimal
// package the Phase 3 ledger is built on — under its own name.
func plainAmount(value float64) string {
	return strconv.FormatFloat(value, 'f', 2, 64)
}

func dateOrBlank(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func timeOrBlank(value *time.Time) string {
	if value == nil {
		return ""
	}
	return value.Format(time.RFC3339)
}

func userRef(id *int64) string {
	if id == nil {
		return ""
	}
	return strconv.FormatInt(*id, 10)
}
