package services

import (
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"fundmanagementbackend/internal/mail"
	"fundmanagementbackend/internal/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// cashStatementTolerance absorbs rounding on decimal(15,2) columns, the same
// margin RunReconciliation gives the internal check.
const cashStatementTolerance = 0.01

// cashStatementAliases are the column headings a custodian's daily cash
// extract is accepted under. A portfolio is keyed by its own id or by the
// legacy reference carried over from a hard-copy file, whichever the
// custodian's own systems hand back.
var cashStatementAliases = map[string]string{
	"portfolio id": "portfolio_id", "portfolio_id": "portfolio_id",
	"account reference": "reference", "legacy reference": "reference",
	"reference":    "reference",
	"cash balance": "cash_balance", "cash_balance": "cash_balance",
	"balance": "cash_balance", "closing balance": "cash_balance",
}

// CustodianCashStatementLineView is a statement line as the screen reads it
// — a reported figure that disagrees with the ledger, a reference the file
// names that matches no portfolio, or a portfolio of the custodian's own
// book that the file left off entirely.
type CustodianCashStatementLineView struct {
	PortfolioID   string   `json:"portfolio_id"`
	PortfolioName string   `json:"portfolio_name"`
	Reference     string   `json:"reference"`
	ReportedCash  *float64 `json:"reported_cash"`
	InternalCash  float64  `json:"internal_cash"`
	Difference    float64  `json:"difference"`
	Matched       bool     `json:"matched"`
	Reason        string   `json:"reason"`
}

// CustodianCashStatementResult is one day's reconciliation of a custodian's
// cash statement against the ledger.
type CustodianCashStatementResult struct {
	ID            string                           `json:"id"`
	CustodianID   string                           `json:"custodian_id"`
	CustodianName string                           `json:"custodian_name"`
	StatementDate string                           `json:"statement_date"`
	UploadedAt    time.Time                        `json:"uploaded_at"`
	Matched       int                              `json:"matched"`
	Exceptions    int                              `json:"exceptions"`
	Lines         []CustodianCashStatementLineView `json:"lines"`
}

// ImportCustodianCashStatement reconciles one custodian's daily cash extract
// against the ledger: every line in the file is matched to a portfolio under
// that custodian and its reported cash compared to Portfolio.CashBalance,
// and every active portfolio of the custodian's that the file never
// mentions is raised as an exception in its own right. Re-running for a
// custodian and date already on file replaces what is there — only the
// day's last word is kept.
func ImportCustodianCashStatement(actor *models.User, custodianID, statementDateInput, fileName string, reader io.Reader) (*CustodianCashStatementResult, error) {
	custodian, err := getCustodian(custodianID)
	if err != nil {
		return nil, err
	}
	statementDate, err := requiredDate(statementDateInput)
	if err != nil {
		return nil, err
	}

	records, err := csv.NewReader(reader).ReadAll()
	if err != nil {
		return nil, BadRequest("The file could not be read as CSV: " + err.Error())
	}
	if len(records) < 2 {
		return nil, BadRequest("The file has no rows")
	}

	index := map[string]int{}
	for i, heading := range records[0] {
		key := strings.ToLower(strings.TrimSpace(heading))
		if mapped, ok := cashStatementAliases[key]; ok {
			index[mapped] = i
		}
	}
	if _, ok := index["cash_balance"]; !ok {
		return nil, BadRequest("The file is missing a column for the cash balance")
	}
	if _, ok := index["portfolio_id"]; !ok {
		if _, ok := index["reference"]; !ok {
			return nil, BadRequest("The file is missing a column naming the portfolio (portfolio id or account reference)")
		}
	}

	get := func(row []string, field string) string {
		if i, ok := index[field]; ok && i < len(row) {
			return strings.TrimSpace(row[i])
		}
		return ""
	}

	var portfolios []models.Portfolio
	if err := DB.Where("custodian_id = ?", custodian.ID).Find(&portfolios).Error; err != nil {
		return nil, err
	}
	byID := make(map[string]models.Portfolio, len(portfolios))
	byLegacyRef := make(map[string]models.Portfolio, len(portfolios))
	for _, p := range portfolios {
		byID[p.ID] = p
		if p.LegacyReference != "" {
			byLegacyRef[strings.ToLower(p.LegacyReference)] = p
		}
	}
	covered := make(map[string]bool, len(portfolios))

	lines := make([]models.CustodianCashStatementLine, 0, len(records))
	for _, row := range records[1:] {
		if strings.TrimSpace(strings.Join(row, "")) == "" {
			continue
		}
		reference := get(row, "portfolio_id")
		if reference == "" {
			reference = get(row, "reference")
		}
		reportedValue := strings.ReplaceAll(get(row, "cash_balance"), ",", "")
		reported, parseErr := strconv.ParseFloat(reportedValue, 64)
		if parseErr != nil {
			lines = append(lines, models.CustodianCashStatementLine{
				ID:        uuid.NewString(),
				Reference: reference,
				Reason:    "The reported cash balance could not be read as a number",
			})
			continue
		}

		portfolio, ok := byID[reference]
		if !ok {
			portfolio, ok = byLegacyRef[strings.ToLower(reference)]
		}
		if !ok {
			lines = append(lines, models.CustodianCashStatementLine{
				ID:           uuid.NewString(),
				Reference:    reference,
				ReportedCash: &reported,
				Reason:       fmt.Sprintf("%s holds no portfolio matching %q", custodian.Name, reference),
			})
			continue
		}

		covered[portfolio.ID] = true
		difference := round2(reported - portfolio.CashBalance)
		matched := difference < cashStatementTolerance && difference > -cashStatementTolerance
		reason := ""
		if !matched {
			reason = "Custodian's reported cash disagrees with the ledger"
		}
		lines = append(lines, models.CustodianCashStatementLine{
			ID:            uuid.NewString(),
			PortfolioID:   portfolio.ID,
			PortfolioName: portfolio.Name,
			Reference:     reference,
			ReportedCash:  &reported,
			InternalCash:  portfolio.CashBalance,
			Difference:    difference,
			Matched:       matched,
			Reason:        reason,
		})
	}

	// A portfolio of the custodian's own book that the file never mentioned
	// is as much a discrepancy as a wrong figure — the custodian's statement
	// should account for everything it holds.
	for _, p := range portfolios {
		if covered[p.ID] || p.Status != PortfolioActive {
			continue
		}
		lines = append(lines, models.CustodianCashStatementLine{
			ID:            uuid.NewString(),
			PortfolioID:   p.ID,
			PortfolioName: p.Name,
			InternalCash:  p.CashBalance,
			Difference:    p.CashBalance,
			Matched:       false,
			Reason:        "This portfolio is not on the custodian's statement",
		})
	}

	statement := models.CustodianCashStatement{
		ID:             uuid.NewString(),
		CustodianID:    custodian.ID,
		StatementDate:  statementDate,
		FileName:       fileName,
		UploadedByID:   actor.ID,
		UploadedByName: actor.Name,
		CreatedAt:      time.Now(),
	}
	for _, line := range lines {
		if line.Matched {
			statement.Matched++
		} else {
			statement.Exceptions++
		}
	}

	err = DB.Transaction(func(tx *gorm.DB) error {
		var existing models.CustodianCashStatement
		err := tx.Where("custodian_id = ? AND statement_date = ?", custodian.ID, statementDate).
			First(&existing).Error
		if err == nil {
			if err := tx.Where("statement_id = ?", existing.ID).
				Delete(&models.CustodianCashStatementLine{}).Error; err != nil {
				return err
			}
			if err := tx.Delete(&existing).Error; err != nil {
				return err
			}
		} else if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}

		if err := tx.Create(&statement).Error; err != nil {
			return err
		}
		for i := range lines {
			lines[i].StatementID = statement.ID
		}
		if len(lines) > 0 {
			if err := tx.Create(&lines).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModulePortfolios, "Uploaded custodian cash statement", custodian.Name,
		fmt.Sprintf("%s: %d matched, %d exception(s)", statementDate, statement.Matched, statement.Exceptions))

	result := cashStatementResult(statement, custodian.Name, lines)
	if statement.Exceptions > 0 {
		notifyCashStatementExceptions(custodian.Name, result)
	}
	return result, nil
}

func cashStatementResult(statement models.CustodianCashStatement, custodianName string, lines []models.CustodianCashStatementLine) *CustodianCashStatementResult {
	views := make([]CustodianCashStatementLineView, 0, len(lines))
	for _, line := range lines {
		views = append(views, CustodianCashStatementLineView{
			PortfolioID:   line.PortfolioID,
			PortfolioName: line.PortfolioName,
			Reference:     line.Reference,
			ReportedCash:  line.ReportedCash,
			InternalCash:  line.InternalCash,
			Difference:    line.Difference,
			Matched:       line.Matched,
			Reason:        line.Reason,
		})
	}
	return &CustodianCashStatementResult{
		ID:            statement.ID,
		CustodianID:   statement.CustodianID,
		CustodianName: custodianName,
		StatementDate: statement.StatementDate,
		UploadedAt:    statement.CreatedAt,
		Matched:       statement.Matched,
		Exceptions:    statement.Exceptions,
		Lines:         views,
	}
}

// notifyCashStatementExceptions tells whoever may maintain the portfolio
// register that today's custodian statement did not fully reconcile. Sent in
// the background and never returned as an error: the exceptions are on
// record whether or not the mailbox is reachable.
func notifyCashStatementExceptions(custodianName string, result *CustodianCashStatementResult) {
	if !mail.Configured() {
		slog.Warn("Custodian cash statement has exceptions but outbound mail is not configured",
			"custodian", custodianName, "date", result.StatementDate, "exceptions", result.Exceptions)
		return
	}

	var recipients []models.User
	err := DB.Joins("JOIN roles ON roles.id = users.role_id").
		Joins("JOIN role_permissions ON role_permissions.role_id = roles.id").
		Joins("JOIN permissions ON permissions.id = role_permissions.permission_id").
		Where("permissions.name = ? AND users.suspended_at IS NULL", PermPortfoliosWrite).
		Find(&recipients).Error
	if err != nil {
		slog.Error("Could not find who to notify of a custodian cash exception", "error", err)
		return
	}

	var lines []string
	for _, line := range result.Lines {
		if line.Matched {
			continue
		}
		label := line.PortfolioName
		if label == "" {
			label = line.Reference
		}
		lines = append(lines, fmt.Sprintf("  - %s: %s", label, line.Reason))
	}

	subject := fmt.Sprintf("Custodian cash statement exceptions: %s (%s)", custodianName, result.StatementDate)
	body := fmt.Sprintf(`%s's cash statement for %s did not fully reconcile against the ledger: %d of %d position(s) need attention.

%s

— Salaam Fund Management
`, custodianName, result.StatementDate, result.Exceptions, result.Matched+result.Exceptions, strings.Join(lines, "\n"))

	for _, user := range recipients {
		if user.Email == "" {
			continue
		}
		if err := mail.Send(user.Email, subject, body); err != nil {
			slog.Error("Custodian cash exception notice failed", "to", user.Email, "error", err)
		}
	}
}

// ListCustodianCashStatements returns one custodian's reconciliation history,
// most recent day first.
func ListCustodianCashStatements(custodianID string) ([]CustodianCashStatementResult, error) {
	custodian, err := getCustodian(custodianID)
	if err != nil {
		return nil, err
	}
	var statements []models.CustodianCashStatement
	if err := DB.Where("custodian_id = ?", custodian.ID).
		Order("statement_date DESC").Find(&statements).Error; err != nil {
		return nil, err
	}
	results := make([]CustodianCashStatementResult, 0, len(statements))
	for _, statement := range statements {
		var lines []models.CustodianCashStatementLine
		if err := DB.Where("statement_id = ?", statement.ID).Find(&lines).Error; err != nil {
			return nil, err
		}
		results = append(results, *cashStatementResult(statement, custodian.Name, lines))
	}
	return results, nil
}

// GetCustodianCashStatement returns one day's reconciliation in full.
func GetCustodianCashStatement(custodianID, statementID string) (*CustodianCashStatementResult, error) {
	custodian, err := getCustodian(custodianID)
	if err != nil {
		return nil, err
	}
	var statement models.CustodianCashStatement
	err = DB.Where("id = ? AND custodian_id = ?", statementID, custodian.ID).First(&statement).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("Custodian cash statement not found")
		}
		return nil, err
	}
	var lines []models.CustodianCashStatementLine
	if err := DB.Where("statement_id = ?", statement.ID).Find(&lines).Error; err != nil {
		return nil, err
	}
	return cashStatementResult(statement, custodian.Name, lines), nil
}
