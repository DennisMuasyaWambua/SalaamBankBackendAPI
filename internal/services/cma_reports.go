package services

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// The CMA Risk-Based Capital Adequacy (RBCA) return. SIBK's own corporate
// Statement of Comprehensive Income, Statement of Financial Position and the
// capital-adequacy disclosures the CMA reads off them — see
// models/cma_report.go for why this is a free list of labelled lines rather
// than a GL roll-up like the client/fund ledger's own statements.
//
// cmaDefaultLines is the skeleton a new period starts from: the same labels,
// in the same order, as the firm's own template. A label here that nets to
// zero all period is simply left at zero rather than removed — unlike the
// workbook, which drops it — so a period never has to be recreated just
// because a line that used to matter stopped.
var cmaDefaultLines = []struct {
	Section string
	Label   string
}{
	{models.CMALineIncome, "Fund Management Fees"},
	{models.CMALineIncome, "Fixed Deposit income"},
	{models.CMALineIncome, "Private Financing"},
	{models.CMALineIncome, "Rental Income"},
	{models.CMALineIncome, "Advisory Services"},
	{models.CMALineIncome, "Other Income"},

	{models.CMALineExpense, "Employee Cost"},
	{models.CMALineExpense, "Office Rent Expenses"},
	{models.CMALineExpense, "Depreciation & Amortization"},
	{models.CMALineExpense, "Direct Expenses-Fund Mgt"},
	{models.CMALineExpense, "Other Admin and Operating expenses"},

	{models.CMALineBelowOperating, "Finance Costs"},
	{models.CMALineBelowOperating, "Exchange Gain/(Loss)"},
	{models.CMALineBelowOperating, "Revaluation Gain"},
	{models.CMALineBelowOperating, "Tax"},

	{models.CMALineNonCurrentAsset, "Property, Plant & Equipment"},
	{models.CMALineNonCurrentAsset, "Investment Properties"},
	{models.CMALineNonCurrentAsset, "Intangible Assets"},
	{models.CMALineNonCurrentAsset, "Deferred Tax Asset"},

	// The three lines Liquid Capital is struck on — see
	// liquidCurrentAssetLabels below. Renaming one of them on a report takes
	// it out of that calculation, so keep the wording if the figure it
	// stands for is still a liquid one.
	{models.CMALineCurrentAsset, "Cash on hand"},
	{models.CMALineCurrentAsset, "Company Bank Account"},
	{models.CMALineCurrentAsset, "Short term Deposits"},
	{models.CMALineCurrentAsset, "Trade Receivables"},
	{models.CMALineCurrentAsset, "Other Current Assets"},

	{models.CMALineNonCurrentLiability, "Client Account Long-Term"},
	{models.CMALineNonCurrentLiability, "Lease liabilities"},

	{models.CMALineCurrentLiability, "Other payables"},
}

// liquidCurrentAssetLabels are the current-asset lines Liquid Capital sums —
// the firm's own template's formula (+Cash on hand +Company Bank Account
// +Short term Deposits -Total current liabilities), not every current asset:
// Trade Receivables and Other Current Assets are current but not liquid.
var liquidCurrentAssetLabels = map[string]bool{
	"cash on hand":         true,
	"company bank account": true,
	"short term deposits":  true,
}

// systemSourcedCMALines is every CMA line this system can state with
// confidence rather than ask a preparer to type — keyed by the exact label
// cmaDefaultLines carries, so CreateCMAReport can seed them and
// UpdateCMAReport can recompute and re-assert them on every save, the
// preparer's own figure for either one discarded rather than kept.
//
// Every other line — payroll, PPE, share capital movements, lease
// liabilities, trade receivables, advisory fees and the rest — has no
// account anywhere in this ledger: it tracks client funds and the firm's
// own fee income, not SIBK's full corporate books, so those stay genuinely
// manual. See models/cma_report.go.
func systemSourcedCMALines(periodStart, periodEnd time.Time) map[string]float64 {
	lines := sibkFeeIncomeByCMALineForPeriod(periodStart, periodEnd)
	lines["Other Income"] = round2(lines["Other Income"] + sibkOtherIncomeForPeriod(periodStart, periodEnd))
	lines["Company Bank Account"] = sibkHouseCashAsAt(periodEnd)
	return lines
}

// cmaPeriodStart is the day a report's own period opens: the day after the
// period before it closed. A firm filing quarterly or annually is then
// covered as naturally as one filing monthly, and two consecutive returns
// can never count the same income twice — the second opens exactly where
// the first left off, whatever the gap between them.
//
// A first report, with no period before it to run from, opens on 1 January
// of its own year: the year to date, which is what a return states when
// there is nothing prior to carry on from. Reading only the calendar month
// the period ends in — which is what this used to do — silently dropped
// every month of income before it, and reported a period with no accrual
// of its own as a month of nothing earned.
func cmaPeriodStart(priorPeriodID *string, periodEnd time.Time) time.Time {
	yearStart := time.Date(periodEnd.Year(), time.January, 1, 0, 0, 0, 0, time.UTC)
	if priorPeriodID == nil {
		return yearStart
	}

	var prior models.CMAReport
	if err := DB.Select("period_end").Where("id = ?", *priorPeriodID).First(&prior).Error; err != nil {
		return yearStart
	}
	priorEnd, err := time.Parse(dateLayout, normaliseDate(prior.PeriodEnd))
	if err != nil {
		return yearStart
	}
	return priorEnd.AddDate(0, 0, 1)
}

// formatSystemLineSeed states what a report's system-sourced lines came to,
// labels in a fixed order so the same report always audits identically
// rather than however a map happened to range this time.
func formatSystemLineSeed(systemLines map[string]float64) string {
	order := []string{
		"Fixed Deposit income", "Private Financing", "Rental Income",
		"Fund Management Fees", "Other Income", "Company Bank Account",
	}
	parts := make([]string, 0, len(order))
	for _, label := range order {
		if amount, ok := systemLines[label]; ok {
			parts = append(parts, fmt.Sprintf("%s %.2f", label, amount))
		}
	}
	return strings.Join(parts, "; ")
}

// cmaLineForManagementFeeAccount names which CMA income line one asset
// class's own management-fee account attributes to — the same account
// managementFeeAccount (services/profit_accrual.go) resolves an accrual's
// firm-share leg onto, read backwards. A class with no line of its own
// (sukuk, special fund, and anything managementFeeAccount cannot place)
// falls to "Fund Management Fees" — the one line general enough to be the
// right home for a share of SIBK's income this template never gave its own
// row to, rather than inventing a label the firm's own form does not carry.
var cmaLineForManagementFeeAccount = map[string]string{
	AccFixedDepositManagementFee:     "Fixed Deposit income",
	AccPrivateFinancingManagementFee: "Private Financing",
	AccRentalManagementFee:           "Rental Income",
}

// sibkFeeIncomeByCMALineForPeriod is what SIBK actually earned in
// management fees over the report's whole period — periodStart to periodEnd
// inclusive, as cmaPeriodStart strikes it — split across
// the CMA template's own income lines by the asset class that earned each
// share — Wakala Fixed Deposit, Private Financing and Rental each read
// their own line; Sukuk, Special Fund and anything else fall to the
// template's one general line, "Fund Management Fees", so no class's
// income is silently dropped for having no row of its own.
//
// Read off Fund Management Fee Payable — SIBK (2320), the account every
// class's accrual credits with the firm's own share the moment profit is
// recognised (see accrualLegsFor), attributed by the debit leg of the same
// journal entry — the class-specific management-fee expense account the
// accrual charged to raise that credit. The chart also carries a 4800
// group, one mirror income account per class, which would be the more
// direct read if anything ever posted to it — nothing does, there is no
// step that sweeps 2320 into it — so reading "48"-prefixed income the way
// the trial balance reads any other income account would silently report
// every period's true fee income as zero. 2320 is where the money
// genuinely lands, which is why the firm's own SIBK Statement
// (services/period_statements.go) is built from the same account.
//
// Errors are swallowed to zero: a ledger that cannot be read yet must not
// block a report being drafted, only leave the figures blank until it can.
func sibkFeeIncomeByCMALineForPeriod(periodStart, periodEnd time.Time) map[string]float64 {
	lines := map[string]float64{
		"Fixed Deposit income": 0, "Private Financing": 0, "Rental Income": 0, "Fund Management Fees": 0,
	}

	var credits []models.JournalEntry
	if err := DB.Where("account_code = ? AND side = ? AND entry_date >= ? AND entry_date <= ?",
		AccFeePayableSIBK, models.SideCredit,
		periodStart.Format(dateLayout), periodEnd.Format(dateLayout)).
		Find(&credits).Error; err != nil {
		return lines
	}
	if len(credits) == 0 {
		return lines
	}

	// Paired by transaction id, never by entry number: nextEntryNo allocates
	// from a count of the numbers already used, so several transactions
	// posted inside one database transaction — which is exactly what an
	// accrual's own legs are — come out carrying the same JE number. One
	// such number on this book covers thirty-two legs across sixteen
	// transactions. transaction_id is what writeJournalPair actually writes
	// one debit and one credit against, so it is the only key that pairs a
	// leg with its own counterpart rather than with a stranger's.
	transactionIDs := make([]string, 0, len(credits))
	for _, credit := range credits {
		transactionIDs = append(transactionIDs, credit.TransactionID)
	}
	var debits []models.JournalEntry
	if err := DB.Where("transaction_id IN ? AND side = ?", transactionIDs, models.SideDebit).
		Find(&debits).Error; err != nil {
		return lines
	}
	debitAccountByTransaction := make(map[string]string, len(debits))
	for _, debit := range debits {
		debitAccountByTransaction[debit.TransactionID] = debit.AccountCode
	}

	for _, credit := range credits {
		label, known := cmaLineForManagementFeeAccount[debitAccountByTransaction[credit.TransactionID]]
		if !known {
			label = "Fund Management Fees"
		}
		lines[label] = round2(lines[label] + credit.Amount)
	}
	return lines
}

// sibkOtherIncomeForPeriod is SIBK's own income that does not belong to any
// asset class's management fee — an ad-hoc client fee captured through the
// accounting module's own Fee transaction type, a bill raised on a client
// not tied to a mandate, or the accrual of an asset class the chart has no
// class-specific income line for. All three post to Other Income (4220) —
// see postingRules' Fee entry, billing.go's own default, and
// investmentIncomeAccount's fallback — which is exactly what the CMA
// template's "Other Income" line means.
func sibkOtherIncomeForPeriod(periodStart, periodEnd time.Time) float64 {
	var total float64
	if err := DB.Model(&models.JournalEntry{}).
		Where("account_code = ? AND side = ? AND entry_date >= ? AND entry_date <= ?",
			AccFeeIncome, models.SideCredit,
			periodStart.Format(dateLayout), periodEnd.Format(dateLayout)).
		Select("COALESCE(SUM(amount), 0)").Scan(&total).Error; err != nil {
		return 0
	}
	return round2(total)
}

// sibkHouseCashAsAt is the balance of SIBK's own operating cash account
// (1190) — the firm's house account, separate from any client's custody
// cash — as at periodEnd. The nearest thing this ledger carries to "Company
// Bank Account" on the firm's own statement of financial position: real
// money, on a real account, genuinely tracked here, rather than a figure
// with nowhere in the chart to come from.
func sibkHouseCashAsAt(periodEnd time.Time) float64 {
	var debit, credit float64
	if err := DB.Model(&models.JournalEntry{}).
		Where("account_code = ? AND side = ? AND entry_date <= ?",
			AccCashHouse, models.SideDebit, periodEnd.Format(dateLayout)).
		Select("COALESCE(SUM(amount), 0)").Scan(&debit).Error; err != nil {
		return 0
	}
	if err := DB.Model(&models.JournalEntry{}).
		Where("account_code = ? AND side = ? AND entry_date <= ?",
			AccCashHouse, models.SideCredit, periodEnd.Format(dateLayout)).
		Select("COALESCE(SUM(amount), 0)").Scan(&credit).Error; err != nil {
		return 0
	}
	return round2(debit - credit)
}

// CreateCMAReportInput is what starts a new period's return.
type CreateCMAReportInput struct {
	PeriodEnd       string   `json:"period_end"`
	ShareCapital    *float64 `json:"share_capital"`
	PreparedByTitle string   `json:"prepared_by_title"`
}

// CreateCMAReport opens a draft for one period end, carrying forward what a
// new period inherits from the one before it — share capital and the
// retained-earnings opening balance — rather than letting the preparer
// invent either.
func CreateCMAReport(actor *models.User, input CreateCMAReportInput) (*models.CMAReport, error) {
	periodEnd, err := time.Parse(dateLayout, normaliseDate(strings.TrimSpace(input.PeriodEnd)))
	if err != nil {
		return nil, BadRequest("period_end must be a date formatted YYYY-MM-DD")
	}

	var existing models.CMAReport
	err = DB.Where("period_end = ?", periodEnd.Format(dateLayout)).First(&existing).Error
	if err == nil {
		return nil, Conflict("A CMA report already exists for this period")
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}

	var prior models.CMAReport
	var priorID *string
	shareCapital := 0.0
	openingRetained := 0.0
	err = DB.Preload("Lines").Where("period_end < ?", periodEnd.Format(dateLayout)).
		Order("period_end DESC").First(&prior).Error
	if err == nil {
		id := prior.ID
		priorID = &id
		shareCapital = prior.ShareCapital
		openingRetained = retainedEarningsClosing(prior)
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}
	if input.ShareCapital != nil {
		shareCapital = *input.ShareCapital
	}

	title := strings.TrimSpace(input.PreparedByTitle)
	if title == "" {
		title = "Finance Manager"
	}

	report := models.CMAReport{
		ID:                      uuid.NewString(),
		PeriodEnd:               periodEnd.Format(dateLayout),
		PriorPeriodID:           priorID,
		ShareCapital:            round2(shareCapital),
		OpeningRetainedEarnings: round2(openingRetained),
		PreparedByUserID:        actor.ID,
		PreparedByName:          actor.Name,
		PreparedByTitle:         title,
		Status:                  models.CMAReportDraft,
	}

	systemLines := systemSourcedCMALines(cmaPeriodStart(priorID, periodEnd), periodEnd)
	lines := make([]models.CMAReportLine, 0, len(cmaDefaultLines))
	for i, defaultLine := range cmaDefaultLines {
		line := models.CMAReportLine{
			ID: uuid.NewString(), ReportID: report.ID,
			Section: defaultLine.Section, Label: defaultLine.Label,
			Source: models.CMALineSourceManual, SortOrder: i,
		}
		if amount, ok := systemLines[defaultLine.Label]; ok {
			line.Amount = amount
			line.Source = models.CMALineSourceSystem
		}
		lines = append(lines, line)
	}

	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Omit("Lines").Create(&report).Error; err != nil {
			return err
		}
		return tx.Create(&lines).Error
	})
	if err != nil {
		return nil, err
	}
	report.Lines = lines

	RecordAudit(actor, AuditModuleReports, "Opened CMA report", report.PeriodEnd,
		fmt.Sprintf("Draft, %d line(s) seeded from the ledger: %s", len(systemLines), formatSystemLineSeed(systemLines)))
	return &report, nil
}

// ListCMAReports returns every period on file, newest first.
func ListCMAReports() ([]models.CMAReport, error) {
	reports := []models.CMAReport{}
	if err := DB.Order("period_end DESC").Find(&reports).Error; err != nil {
		return nil, err
	}
	return reports, nil
}

// GetCMAReport loads one period with its lines, a draft's system-sourced
// figures re-read from the ledger first — see refreshSystemLines.
func GetCMAReport(id string) (*models.CMAReport, error) {
	report, err := loadCMAReport(id)
	if err != nil {
		return nil, err
	}
	if report.Status != models.CMAReportDraft {
		return report, nil
	}
	if !refreshSystemLines(report) {
		return report, nil
	}
	return loadCMAReport(id)
}

func loadCMAReport(id string) (*models.CMAReport, error) {
	var report models.CMAReport
	if err := DB.Preload("Lines", func(db *gorm.DB) *gorm.DB {
		return db.Order("sort_order")
	}).Where("id = ?", id).First(&report).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("CMA report not found")
		}
		return nil, err
	}
	return &report, nil
}

// refreshSystemLines brings a draft's ledger-sourced lines up to date with
// the books as they stand now, and reports whether anything moved.
//
// A draft is opened far more often than it is saved, and the ledger behind it
// keeps moving while it sits open: a report created before a period's
// accruals were posted was seeded with the zeros that were true at the time,
// and showing those zeros until somebody happens to press Save states, on a
// regulatory return, that nothing was earned. Only a draft is touched — an
// approved period is signed-off history and never re-reads anything.
//
// Failures are swallowed: this is a read path, and a ledger or a write that
// cannot be completed must leave the report readable rather than make it
// unopenable.
func refreshSystemLines(report *models.CMAReport) bool {
	periodEnd, err := time.Parse(dateLayout, normaliseDate(report.PeriodEnd))
	if err != nil {
		return false
	}
	systemLines := systemSourcedCMALines(cmaPeriodStart(report.PriorPeriodID, periodEnd), periodEnd)

	changed := false
	for i := range report.Lines {
		line := report.Lines[i]
		amount, isSystem := systemLines[line.Label]
		if !isSystem || (line.Amount == amount && line.Source == models.CMALineSourceSystem) {
			continue
		}
		if err := DB.Model(&models.CMAReportLine{}).Where("id = ?", line.ID).
			Updates(map[string]any{"amount": amount, "source": models.CMALineSourceSystem}).Error; err != nil {
			return changed
		}
		changed = true
	}
	return changed
}

// CMAReportLineInput is one line on a draft report.
type CMAReportLineInput struct {
	Section string  `json:"section"`
	Label   string  `json:"label"`
	Amount  float64 `json:"amount"`
}

// UpdateCMAReportInput replaces a draft's figures.
type UpdateCMAReportInput struct {
	ShareCapital            *float64             `json:"share_capital"`
	OpeningRetainedEarnings *float64             `json:"opening_retained_earnings"`
	Lines                   []CMAReportLineInput `json:"lines"`
}

var cmaLineSections = map[string]bool{
	models.CMALineIncome: true, models.CMALineExpense: true, models.CMALineBelowOperating: true,
	models.CMALineNonCurrentAsset: true, models.CMALineCurrentAsset: true,
	models.CMALineNonCurrentLiability: true, models.CMALineCurrentLiability: true,
}

// UpdateCMAReport rewrites a draft's lines and opening figures — refused once
// a report is approved, the same immutability every other filed document in
// this app holds to once it is no longer a draft.
func UpdateCMAReport(actor *models.User, id string, input UpdateCMAReportInput) (*models.CMAReport, error) {
	report, err := GetCMAReport(id)
	if err != nil {
		return nil, err
	}
	if report.Status != models.CMAReportDraft {
		return nil, Conflict("An approved CMA report cannot be edited; open a new period instead")
	}

	if input.ShareCapital != nil {
		report.ShareCapital = round2(*input.ShareCapital)
	}
	if input.OpeningRetainedEarnings != nil {
		report.OpeningRetainedEarnings = round2(*input.OpeningRetainedEarnings)
	}

	// Recomputed on every save, whether or not this call touches the lines
	// at all: the ledger a system line reads moves on its own, and a draft
	// left open across several postings must read today's figure each time
	// it is saved, not whatever it happened to read when it was opened.
	periodEnd, err := time.Parse(dateLayout, normaliseDate(report.PeriodEnd))
	if err != nil {
		return nil, err
	}
	systemLines := systemSourcedCMALines(cmaPeriodStart(report.PriorPeriodID, periodEnd), periodEnd)

	var lines []models.CMAReportLine
	if input.Lines != nil {
		lines = make([]models.CMAReportLine, 0, len(input.Lines)+len(systemLines))
		seen := map[string]bool{}
		for i, line := range input.Lines {
			section := strings.ToUpper(strings.TrimSpace(line.Section))
			if !cmaLineSections[section] {
				return nil, BadRequest("Unknown CMA report section " + line.Section)
			}
			label := strings.TrimSpace(line.Label)
			if label == "" {
				return nil, BadRequest("Every CMA report line needs a label")
			}
			entry := models.CMAReportLine{
				ID: uuid.NewString(), ReportID: report.ID,
				Section: section, Label: label, Amount: round2(line.Amount),
				Source: models.CMALineSourceManual, SortOrder: i,
			}
			// A system-sourced line keeps the ledger's own figure, whatever
			// amount the submitted form carried for it — the distinction only
			// means something if it cannot be typed over.
			if amount, ok := systemLines[label]; ok {
				entry.Amount = amount
				entry.Source = models.CMALineSourceSystem
				seen[label] = true
			}
			lines = append(lines, entry)
		}
		// A system line the submitted form dropped — deliberately or by a
		// stale copy of the draft — is put back rather than let the report
		// file without a figure the ledger can state. Appended after
		// whatever was submitted, not re-sorted to cmaDefaultLines' own
		// position, so the rest of an existing report's order is left alone.
		for _, defaultLine := range cmaDefaultLines {
			amount, isSystem := systemLines[defaultLine.Label]
			if !isSystem || seen[defaultLine.Label] {
				continue
			}
			lines = append(lines, models.CMAReportLine{
				ID: uuid.NewString(), ReportID: report.ID,
				Section: defaultLine.Section, Label: defaultLine.Label,
				Amount: amount, Source: models.CMALineSourceSystem, SortOrder: len(lines),
			})
		}
	}

	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Omit("Lines").Save(report).Error; err != nil {
			return err
		}
		if lines != nil {
			if err := tx.Where("report_id = ?", report.ID).Delete(&models.CMAReportLine{}).Error; err != nil {
				return err
			}
			return tx.Create(&lines).Error
		}
		// Lines were not touched this save, but a system line's figure is
		// refreshed regardless — see the comment above systemLines.
		for label, amount := range systemLines {
			if err := tx.Model(&models.CMAReportLine{}).
				Where("report_id = ? AND label = ?", report.ID, label).
				Updates(map[string]any{"amount": amount, "source": models.CMALineSourceSystem}).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleReports, "Amended CMA report draft", report.PeriodEnd, "")
	return GetCMAReport(report.ID)
}

// ApproveCMAReportInput carries the sign-off.
type ApproveCMAReportInput struct {
	ApprovedByName  string `json:"approved_by_name"`
	ApprovedByTitle string `json:"approved_by_title"`
}

// ApproveCMAReport signs a draft off, final. The preparer may not also be the
// approver — the same no-self-approval rule every maker-checker flow in this
// app holds to, even for an Admin.
func ApproveCMAReport(actor *models.User, id string, input ApproveCMAReportInput) (*models.CMAReport, error) {
	report, err := GetCMAReport(id)
	if err != nil {
		return nil, err
	}
	if report.Status != models.CMAReportDraft {
		return nil, Conflict("This CMA report has already been approved")
	}
	if report.PreparedByUserID == actor.ID {
		return nil, Forbidden("Whoever prepared this report cannot also approve it")
	}

	name := strings.TrimSpace(input.ApprovedByName)
	if name == "" {
		name = actor.Name
	}
	title := strings.TrimSpace(input.ApprovedByTitle)
	if title == "" {
		title = "C.E.O"
	}

	now := time.Now()
	report.Status = models.CMAReportApproved
	report.ApprovedByUserID = &actor.ID
	report.ApprovedByName = name
	report.ApprovedByTitle = title
	report.ApprovedAt = &now

	if err := DB.Omit("Lines").Save(report).Error; err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleReports, "Approved CMA report", report.PeriodEnd,
		fmt.Sprintf("Signed by %s, %s", name, title))
	return GetCMAReport(report.ID)
}

// ReopenCMAReport returns an approved period to draft so a mistake can be
// corrected before it is resubmitted — the sign-off it already carried is
// cleared, not erased: the audit trail still shows who approved it and when,
// and who later reopened it.
//
// Refused once a later period has already been created from this one's
// closing retained earnings (see CreateCMAReport): changing this period's
// figures after that would leave the later one filed on a balance that no
// longer traces back to it. Reopen that one too, or correct the mistake
// forward on it instead.
func ReopenCMAReport(actor *models.User, id string) (*models.CMAReport, error) {
	report, err := GetCMAReport(id)
	if err != nil {
		return nil, err
	}
	if report.Status != models.CMAReportApproved {
		return nil, Conflict("Only an approved CMA report can be reopened")
	}

	var dependent models.CMAReport
	err = DB.Where("prior_period_id = ?", report.ID).First(&dependent).Error
	if err == nil {
		return nil, Conflict(fmt.Sprintf(
			"The %s period was opened from this one's closing figures; reopen that period first, or correct this one forward instead",
			dependent.PeriodEnd))
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}

	previousApprover := report.ApprovedByName
	report.Status = models.CMAReportDraft
	report.ApprovedByUserID = nil
	report.ApprovedByName = ""
	report.ApprovedByTitle = ""
	report.ApprovedAt = nil

	if err := DB.Omit("Lines").Save(report).Error; err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleReports, "Reopened CMA report", report.PeriodEnd,
		fmt.Sprintf("Returned to draft for correction; the approval by %s is cleared pending resubmission", previousApprover))
	return GetCMAReport(report.ID)
}

/* ---- The figures a report prints, computed from its lines ---- */

// CMAReportFigures is everything derived from a report's lines — the
// subtotals the statement prints and the three capital-adequacy checks,
// computed the same way for a report and the one before it so the two line
// up as the template's own current/prior columns do.
type CMAReportFigures struct {
	TotalIncome            float64 `json:"total_income"`
	TotalExpenses          float64 `json:"total_expenses"`
	NetOperatingIncome     float64 `json:"net_operating_income"`
	NetIncome              float64 `json:"net_income"`
	TotalNonCurrentAssets  float64 `json:"total_non_current_assets"`
	TotalCurrentAssets     float64 `json:"total_current_assets"`
	TotalAssets            float64 `json:"total_assets"`
	RetainedEarnings       float64 `json:"retained_earnings"`
	TotalShareholdersFunds float64 `json:"total_shareholders_funds"`
	TotalNonCurrentLiab    float64 `json:"total_non_current_liabilities"`
	TotalCurrentLiab       float64 `json:"total_current_liabilities"`
	TotalEquityAndLiab     float64 `json:"total_equity_and_liabilities"`
	Balanced               bool    `json:"balanced"`

	PaidUpCapital           float64 `json:"paid_up_capital"`
	MinCapitalRequired      float64 `json:"minimum_capital_required"`
	CapitalExcess           float64 `json:"capital_excess"`
	MinShareholdersFunds    float64 `json:"minimum_shareholders_funds_required"`
	ShareholdersFundsExcess float64 `json:"shareholders_funds_excess"`
	LiquidCapital           float64 `json:"liquid_capital"`
	MinLiquidCapital        float64 `json:"minimum_liquid_capital_required"`
	LiquidCapitalExcess     float64 `json:"liquid_capital_excess"`
}

func sumLines(lines []models.CMAReportLine, section string) float64 {
	total := 0.0
	for _, line := range lines {
		if line.Section == section {
			total += line.Amount
		}
	}
	return total
}

// retainedEarningsClosing is what a period's retained earnings closes at:
// its own opening balance plus the net income it earned — the figure the
// next period's CreateCMAReport carries forward as its opening balance.
func retainedEarningsClosing(report models.CMAReport) float64 {
	netIncome := round2(sumLines(report.Lines, models.CMALineIncome) +
		sumLines(report.Lines, models.CMALineExpense) +
		sumLines(report.Lines, models.CMALineBelowOperating))
	return round2(report.OpeningRetainedEarnings + netIncome)
}

// ComputeCMAReportFigures derives everything the statement prints, and the
// three Other Disclosures checks, from one report's lines and the firm's own
// CMA minimums (services/risk_appetite.go) — read fresh each time, so a
// regulatory change to a minimum is reflected on every report, past periods
// included, the moment it is published.
func ComputeCMAReportFigures(report models.CMAReport) CMAReportFigures {
	figures := CMAReportFigures{}
	figures.TotalIncome = round2(sumLines(report.Lines, models.CMALineIncome))
	figures.TotalExpenses = round2(sumLines(report.Lines, models.CMALineExpense))
	figures.NetOperatingIncome = round2(figures.TotalIncome + figures.TotalExpenses)
	belowOperating := round2(sumLines(report.Lines, models.CMALineBelowOperating))
	figures.NetIncome = round2(figures.NetOperatingIncome + belowOperating)

	figures.TotalNonCurrentAssets = round2(sumLines(report.Lines, models.CMALineNonCurrentAsset))
	figures.TotalCurrentAssets = round2(sumLines(report.Lines, models.CMALineCurrentAsset))
	figures.TotalAssets = round2(figures.TotalNonCurrentAssets + figures.TotalCurrentAssets)

	figures.RetainedEarnings = retainedEarningsClosing(report)
	figures.TotalShareholdersFunds = round2(report.ShareCapital + figures.RetainedEarnings)

	figures.TotalNonCurrentLiab = round2(sumLines(report.Lines, models.CMALineNonCurrentLiability))
	figures.TotalCurrentLiab = round2(sumLines(report.Lines, models.CMALineCurrentLiability))
	figures.TotalEquityAndLiab = round2(figures.TotalCurrentLiab + figures.TotalNonCurrentLiab + figures.TotalShareholdersFunds)
	figures.Balanced = round2(figures.TotalEquityAndLiab-figures.TotalAssets) == 0

	liquidAssets := 0.0
	for _, line := range report.Lines {
		if line.Section == models.CMALineCurrentAsset && liquidCurrentAssetLabels[strings.ToLower(strings.TrimSpace(line.Label))] {
			liquidAssets += line.Amount
		}
	}
	figures.LiquidCapital = round2(liquidAssets - figures.TotalCurrentLiab)

	figures.PaidUpCapital = round2(report.ShareCapital)
	figures.MinCapitalRequired = LimitOr(LimitCMAMinCapital, 150000000)
	figures.CapitalExcess = round2(figures.PaidUpCapital - figures.MinCapitalRequired)

	figures.MinShareholdersFunds = LimitOr(LimitCMAMinShareholdersFunds, 150000000)
	figures.ShareholdersFundsExcess = round2(figures.TotalShareholdersFunds - figures.MinShareholdersFunds)

	floor := LimitOr(LimitCMAMinLiquidCapitalFloor, 50000000)
	pct := LimitOr(LimitCMALiquidCapitalPct, 8)
	byPct := round2(figures.TotalCurrentLiab * pct / 100)
	figures.MinLiquidCapital = floor
	if byPct > floor {
		figures.MinLiquidCapital = byPct
	}
	figures.LiquidCapitalExcess = round2(figures.LiquidCapital - figures.MinLiquidCapital)

	return figures
}

// CMAReportView is one period's report with its figures and, where one
// exists, the prior period's own — the shape the screen and the Excel export
// both render as current/prior columns.
type CMAReportView struct {
	models.CMAReport
	Figures      CMAReportFigures  `json:"figures"`
	Prior        *models.CMAReport `json:"prior,omitempty"`
	PriorFigures *CMAReportFigures `json:"prior_figures,omitempty"`
}

// ViewCMAReport loads one report and its prior period, fully computed.
func ViewCMAReport(id string) (*CMAReportView, error) {
	report, err := GetCMAReport(id)
	if err != nil {
		return nil, err
	}
	view := &CMAReportView{CMAReport: *report, Figures: ComputeCMAReportFigures(*report)}
	if report.PriorPeriodID != nil {
		prior, err := GetCMAReport(*report.PriorPeriodID)
		if err == nil {
			priorFigures := ComputeCMAReportFigures(*prior)
			view.Prior = prior
			view.PriorFigures = &priorFigures
		}
	}
	return view, nil
}
