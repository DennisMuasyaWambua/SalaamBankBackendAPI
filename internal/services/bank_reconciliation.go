package services

// Proving the book against the bank. Sprint 7 of docs/PHASE_3_4_SPEC.md.
//
// This is the control the Conduct of Business regulations 28 to 30 are
// actually about. Client money sits in trust accounts, and the only evidence
// it is all still there is that the bank's statement and the firm's ledger
// say the same thing about the same account on the same day.
//
// Three rules shape the file.
//
// Matching is conservative. A line is matched automatically only on an exact
// amount within a few days, and anything else is left for a person — an
// aggressive matcher that pairs a 4,339,125.00 receipt with a 4,339,125.00
// payment because the figures agree is how a reconciliation comes out clean
// while the money is in the wrong place.
//
// A break is a question with an owner, not an error to be cleared. It has a
// status, an age in business days, and closing one needs a written
// resolution. A reconciliation that showed only its matched lines would be a
// report of the good news.
//
// And the preparer cannot sign it off. A reconciliation signed by whoever
// prepared it proves nothing, which is why the separation is in the service
// and in a check constraint.

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"
	"fundmanagementbackend/internal/money"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// autoMatchWindowDays is how far either side of a ledger entry's settlement
// date a statement line may fall and still match it automatically.
//
// Three business days, because a payment instructed on a Thursday can land on
// the following Tuesday and that is normal rather than a break. Wider than
// this and genuinely different payments of the same amount start pairing up.
const autoMatchWindowDays = 3

/* ---- Loading a statement ---------------------------------------------- */

// StatementLineInput is one movement the bank says happened.
type StatementLineInput struct {
	LineNo      int    `json:"line_no"`
	ValueDate   string `json:"value_date"`
	Description string `json:"description"`
	Reference   string `json:"reference"`
	// Signed: positive is money in, negative is money out, as the bank
	// states it.
	Amount   string `json:"amount"`
	Currency string `json:"currency"`
}

// StatementInput is one statement being loaded.
type StatementInput struct {
	CashAccountID  string               `json:"cash_account_id"`
	StatementDate  string               `json:"statement_date"`
	OpeningBalance string               `json:"opening_balance"`
	ClosingBalance string               `json:"closing_balance"`
	Currency       string               `json:"currency"`
	Source         string               `json:"source"`
	FileDocumentID string               `json:"file_document_id"`
	FileSHA256     string               `json:"file_sha256"`
	Lines          []StatementLineInput `json:"lines"`
}

// LoadBankStatement records what the bank says.
//
// Refuses a statement whose lines do not carry it from its opening balance to
// its closing one. A statement that does not add up is a statement that was
// transcribed wrongly, and reconciling the book against it would produce
// breaks that are artefacts of the transcription.
func LoadBankStatement(actor *models.User, input StatementInput) (*models.BankStatement, error) {
	account, err := getCashAccount(strings.TrimSpace(input.CashAccountID))
	if err != nil {
		return nil, err
	}
	statementDate, err := requireDate(input.StatementDate, "statement_date")
	if err != nil {
		return nil, err
	}
	if statementDate > time.Now().Format(dateLayout) {
		return nil, BadRequest("A statement cannot be dated in the future")
	}

	opening, err := money.NumericFromString(orDefault(input.OpeningBalance, "0"))
	if err != nil {
		return nil, BadRequest("opening_balance must be a decimal number")
	}
	closing, err := money.NumericFromString(orDefault(input.ClosingBalance, "0"))
	if err != nil {
		return nil, BadRequest("closing_balance must be a decimal number")
	}

	currency := strings.ToUpper(strings.TrimSpace(input.Currency))
	if currency == "" {
		currency = account.Currency
	}
	if currency != account.Currency {
		return nil, BadRequest(fmt.Sprintf(
			"that account is held in %s and the statement is in %s",
			account.Currency, currency))
	}

	source := strings.ToUpper(strings.TrimSpace(input.Source))
	if source == "" {
		source = models.StatementSourceUpload
	}
	switch source {
	case models.StatementSourceUpload, models.StatementSourceAPI, models.StatementSourceCustodian:
	default:
		return nil, BadRequest("A statement arrives by UPLOAD, API or from the CUSTODIAN")
	}

	if len(input.Lines) == 0 {
		return nil, BadRequest("A statement with no lines reconciles nothing")
	}

	lines := make([]models.BankStatementLine, 0, len(input.Lines))
	movement := money.Numeric{}
	for index, row := range input.Lines {
		amount, err := money.NumericFromString(strings.TrimSpace(row.Amount))
		if err != nil {
			return nil, BadRequest(fmt.Sprintf(
				"line %d: amount must be a decimal number, signed as the bank states it",
				index+1))
		}
		valueDate, err := requireDate(row.ValueDate, fmt.Sprintf("line %d value_date", index+1))
		if err != nil {
			return nil, err
		}
		lineNo := row.LineNo
		if lineNo == 0 {
			lineNo = index + 1
		}
		lines = append(lines, models.BankStatementLine{
			ID: uuid.NewString(), LineNo: lineNo,
			ValueDate: valueDate, Description: strings.TrimSpace(row.Description),
			Reference: strings.TrimSpace(row.Reference),
			Amount:    amount, Currency: currency,
			MatchState: models.MatchUnmatched,
		})
		movement = movement.Add(amount)
	}

	// The arithmetic check: opening plus every movement has to be the closing
	// balance the bank states.
	expected := opening.Add(movement).Money()
	if !expected.Equal(closing.Money()) {
		return nil, BadRequest(fmt.Sprintf(
			"the lines carry %s from an opening %s to %s, but the statement says it closed at %s — "+
				"check the transcription before reconciling against it",
			movement.StringFixed(money.PresentScale),
			opening.StringFixed(money.PresentScale),
			expected.StringFixed(money.PresentScale),
			closing.StringFixed(money.PresentScale)))
	}

	statement := models.BankStatement{
		ID: uuid.NewString(), CashAccountID: account.ID,
		StatementDate: statementDate, OpeningBalance: opening, ClosingBalance: closing,
		Currency: currency, Source: source,
		FileSHA256:       strings.TrimSpace(input.FileSHA256),
		UploadedByUserID: actor.ID, UploadedByName: actor.Name, UploadedAt: time.Now(),
	}
	statement.FileDocumentID = trimmedPointer(&input.FileDocumentID)

	err = DB.Transaction(func(tx *gorm.DB) error {
		var existing models.BankStatement
		err := tx.Where("cash_account_id = ? AND statement_date = ?",
			account.ID, statementDate).First(&existing).Error
		if err == nil {
			return Conflict(fmt.Sprintf(
				"a statement for that account on %s was already loaded by %s",
				statementDate, existing.UploadedByName))
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}

		if err := tx.Create(&statement).Error; err != nil {
			return err
		}
		for _, line := range lines {
			row := line
			row.StatementID = statement.ID
			if err := tx.Create(&row).Error; err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleAccounting, "Loaded a bank statement",
		fmt.Sprintf("%s %s on %s", account.BankName, account.Last4, statementDate),
		fmt.Sprintf("%d lines, closing %s %s", len(lines), currency,
			closing.StringFixed(money.PresentScale)))
	return &statement, nil
}

// BankStatementFor is one statement with its lines.
func BankStatementFor(statementID string) (*models.BankStatement, error) {
	var statement models.BankStatement
	err := DB.Preload("Lines", func(db *gorm.DB) *gorm.DB {
		return db.Order("line_no")
	}).Where("id = ?", statementID).First(&statement).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("Statement not found")
		}
		return nil, err
	}
	return &statement, nil
}

// ListBankStatements is the statements on file for an account, newest first.
func ListBankStatements(cashAccountID string) ([]models.BankStatement, error) {
	query := DB.Order("statement_date DESC")
	if strings.TrimSpace(cashAccountID) != "" {
		query = query.Where("cash_account_id = ?", cashAccountID)
	}
	var statements []models.BankStatement
	err := query.Limit(200).Find(&statements).Error
	return statements, err
}

/* ---- Reconciling ------------------------------------------------------- */

// RunCashReconciliation compares one trust account's statement against the
// ledger and opens a break for everything that does not agree.
//
// Re-runnable: a second run on the same date replaces the matching and the
// breaks that are still open, and leaves alone any break somebody has
// already resolved — their work is not undone by the job running again.
func RunCashReconciliation(actor *models.User, cashAccountID, asOf string) (
	*models.Reconciliation, error) {

	account, err := getCashAccount(strings.TrimSpace(cashAccountID))
	if err != nil {
		return nil, err
	}
	asOf, err = requireDate(asOf, "as_of")
	if err != nil {
		return nil, err
	}

	statement, err := statementFor(account.ID, asOf)
	if err != nil {
		return nil, err
	}

	// The book's side: every cash line on the portfolio's trust account up to
	// the date, on the settlement basis — that is when money actually moves,
	// which is what a bank statement records.
	entries, err := ledgerCashMovements(account.PortfolioID, account.Currency, asOf)
	if err != nil {
		return nil, err
	}

	var reconciliation *models.Reconciliation
	err = DB.Transaction(func(tx *gorm.DB) error {
		recon, err := loadOrOpenReconciliation(tx, actor, models.ReconCashDaily,
			account.ID, asOf, account.Currency)
		if err != nil {
			return err
		}
		if recon.Status == models.ReconSignedOff {
			return Conflict(fmt.Sprintf(
				"the reconciliation for %s was signed off by %s; reopen it to run again",
				asOf, recon.SignedOffByName))
		}

		matched, breaks, internal, external, err := matchStatement(tx, statement, entries, account)
		if err != nil {
			return err
		}

		// Clear only the breaks nobody has worked. A resolved break stays
		// resolved however many times the job runs.
		err = tx.Where("reconciliation_id = ? AND status IN ?", recon.ID,
			[]string{models.BreakOpen}).Delete(&models.ReconciliationBreak{}).Error
		if err != nil {
			return err
		}

		kept := 0
		for _, item := range breaks {
			row := item
			row.ReconciliationID = recon.ID
			// A break somebody is already investigating or has resolved is
			// not raised again.
			var existing int64
			err := tx.Model(&models.ReconciliationBreak{}).
				Where(`reconciliation_id = ? AND break_type = ? AND difference = ?
				       AND status IN ?`, recon.ID, row.BreakType, row.Difference,
					[]string{models.BreakInvestigating, models.BreakResolved, models.BreakWrittenOff}).
				Count(&existing).Error
			if err != nil {
				return err
			}
			if existing > 0 {
				continue
			}
			if err := tx.Create(&row).Error; err != nil {
				return err
			}
			kept++
		}

		var open int64
		err = tx.Model(&models.ReconciliationBreak{}).
			Where("reconciliation_id = ? AND status IN ?", recon.ID,
				[]string{models.BreakOpen, models.BreakInvestigating}).Count(&open).Error
		if err != nil {
			return err
		}

		status := models.ReconComplete
		if open > 0 {
			status = models.ReconOpen
		}
		err = tx.Model(&models.Reconciliation{}).Where("id = ?", recon.ID).
			Updates(map[string]any{
				"matched_count":  matched,
				"break_count":    int(open),
				"internal_total": internal,
				"external_total": external,
				"status":         status,
				"updated_at":     time.Now(),
			}).Error
		if err != nil {
			return err
		}
		_ = kept

		return tx.Preload("Breaks").Where("id = ?", recon.ID).First(&reconciliation).Error
	})
	if err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleAccounting, "Reconciled a trust account",
		fmt.Sprintf("%s %s as at %s", account.BankName, account.Last4, asOf),
		fmt.Sprintf("%d matched, %d open %s; book %s, bank %s",
			reconciliation.MatchedCount, reconciliation.BreakCount,
			pluraliseWord(int64(reconciliation.BreakCount), "break", "breaks"),
			reconciliation.InternalTotal.StringFixed(money.PresentScale),
			reconciliation.ExternalTotal.StringFixed(money.PresentScale)))
	return reconciliation, nil
}

// matchStatement pairs statement lines against ledger entries and reports
// what is left over on each side.
func matchStatement(tx *gorm.DB, statement *models.BankStatement,
	entries []cashMovement, account *models.PortfolioCashAccount) (
	matched int, breaks []models.ReconciliationBreak, internal, external money.Numeric, err error) {

	// Which ledger entries have been claimed, so two statement lines cannot
	// both match the same payment.
	claimed := make(map[string]bool, len(entries))

	for _, line := range statement.Lines {
		external = external.Add(line.Amount)

		// A line somebody matched by hand stays matched: the job must not
		// undo a person's judgement.
		if line.MatchState == models.MatchManual || line.MatchState == models.MatchDisputed {
			if line.MatchState == models.MatchManual {
				matched++
			}
			if line.MatchedTransactionID != nil {
				claimed[*line.MatchedTransactionID] = true
			}
			continue
		}

		entry, found := findMatchingEntry(line, entries, claimed)
		if found {
			claimed[entry.TransactionID] = true
			matched++
			err = tx.Model(&models.BankStatementLine{}).Where("id = ?", line.ID).
				Updates(map[string]any{
					"match_state":            models.MatchAuto,
					"matched_transaction_id": entry.TransactionID,
					"matched_at":             time.Now(),
				}).Error
			if err != nil {
				return 0, nil, internal, external, err
			}
			continue
		}

		// Nothing in the book accounts for it. The bank says money moved and
		// the firm has no record — which is the break that matters most.
		if err := tx.Model(&models.BankStatementLine{}).Where("id = ?", line.ID).
			Updates(map[string]any{
				"match_state":            models.MatchUnmatched,
				"matched_transaction_id": nil,
			}).Error; err != nil {
			return 0, nil, internal, external, err
		}
		lineID := line.ID
		portfolioID := account.PortfolioID
		externalValue := line.Amount
		breaks = append(breaks, models.ReconciliationBreak{
			ID: uuid.NewString(), PortfolioID: &portfolioID, StatementLineID: &lineID,
			BreakType: models.BreakMissingInternal, ExternalValue: &externalValue,
			Difference: line.Amount, Currency: line.Currency,
			Description: fmt.Sprintf("the bank shows %s on %s (%s) with nothing in the book",
				line.Amount.StringFixed(money.PresentScale), normaliseDate(line.ValueDate),
				firstWords(line.Description, 60)),
			OwnerUserID: account.CreatedByUserID, Status: models.BreakOpen,
		})
	}

	// And the other way round: what the book says moved that the bank has
	// not shown. Money the firm thinks it sent and the bank has not.
	for _, entry := range entries {
		internal = internal.Add(entry.Amount)
		if claimed[entry.TransactionID] {
			continue
		}
		portfolioID := account.PortfolioID
		internalValue := entry.Amount
		breaks = append(breaks, models.ReconciliationBreak{
			ID: uuid.NewString(), PortfolioID: &portfolioID,
			BreakType: models.BreakMissingExternal, InternalValue: &internalValue,
			Difference: entry.Amount, Currency: entry.Currency,
			Description: fmt.Sprintf("the book shows %s on %s (%s) and the bank has not",
				entry.Amount.StringFixed(money.PresentScale), entry.ValueDate, entry.Reference),
			OwnerUserID: account.CreatedByUserID, Status: models.BreakOpen,
		})
	}
	return matched, breaks, internal, external, nil
}

// findMatchingEntry is the conservative matcher: an exact amount within the
// window, nearest date first.
//
// Deliberately not fuzzy on the amount. A tolerance would turn a genuine
// short payment into a match and the difference would never be looked at,
// which is the opposite of what a reconciliation is for.
func findMatchingEntry(line models.BankStatementLine, entries []cashMovement,
	claimed map[string]bool) (cashMovement, bool) {

	lineDate, err := time.Parse(dateLayout, normaliseDate(line.ValueDate))
	if err != nil {
		return cashMovement{}, false
	}

	best := cashMovement{}
	bestGap := autoMatchWindowDays + 1
	for _, entry := range entries {
		if claimed[entry.TransactionID] {
			continue
		}
		if !entry.Amount.Equal(line.Amount) {
			continue
		}
		entryDate, err := time.Parse(dateLayout, entry.ValueDate)
		if err != nil {
			continue
		}
		gap := int(entryDate.Sub(lineDate).Hours() / 24)
		if gap < 0 {
			gap = -gap
		}
		if gap > autoMatchWindowDays {
			continue
		}
		// A reference the bank carried through is the strongest signal there
		// is, so it wins regardless of the date gap.
		if line.Reference != "" && strings.EqualFold(line.Reference, entry.Reference) {
			return entry, true
		}
		if gap < bestGap {
			best, bestGap = entry, gap
		}
	}
	return best, bestGap <= autoMatchWindowDays
}

// cashMovement is one ledger cash line as the matcher sees it.
type cashMovement struct {
	TransactionID string
	Reference     string
	ValueDate     string
	// Signed the way a bank states it: positive is money into the account.
	Amount   money.Numeric
	Currency string
}

// ledgerCashMovements is the book's side: every movement on the portfolio's
// cash, signed as the bank would state it.
func ledgerCashMovements(portfolioID, currency, asOf string) ([]cashMovement, error) {
	var rows []struct {
		TransactionID string
		Reference     string
		ValueDate     string
		Amount        string
		Currency      string
	}
	err := DB.Raw(`
		SELECT l.transaction_id,
		       t.reference,
		       l.value_date::text AS value_date,
		       SUM(CASE WHEN l.side = 'DEBIT' THEN l.amount ELSE -l.amount END)::text AS amount,
		       l.currency
		  FROM transaction_lines l
		  JOIN ledger_transactions t ON t.id = l.transaction_id
		 WHERE l.portfolio_id = ? AND l.account_role = ? AND l.currency = ?
		   AND l.value_date <= ?
		 GROUP BY l.transaction_id, t.reference, l.value_date, l.currency
		 HAVING SUM(CASE WHEN l.side = 'DEBIT' THEN l.amount ELSE -l.amount END) <> 0
		 ORDER BY l.value_date`,
		portfolioID, models.RoleCash, currency, normaliseDate(asOf)).Scan(&rows).Error
	if err != nil {
		return nil, err
	}

	movements := make([]cashMovement, 0, len(rows))
	for _, row := range rows {
		amount, err := money.NumericFromString(row.Amount)
		if err != nil {
			return nil, err
		}
		movements = append(movements, cashMovement{
			TransactionID: row.TransactionID, Reference: row.Reference,
			ValueDate: normaliseDate(row.ValueDate),
			Amount:    amount, Currency: row.Currency,
		})
	}
	return movements, nil
}

/* ---- Breaks ------------------------------------------------------------ */

// AssignBreak hands a break to somebody, which is what makes it work rather
// than a line on a report.
func AssignBreak(actor *models.User, breakID string, ownerUserID int64, status string) (
	*models.ReconciliationBreak, error) {

	item, err := loadBreak(breakID)
	if err != nil {
		return nil, err
	}
	if !item.Open() {
		return nil, Conflict("That break has already been closed")
	}

	var owner models.User
	if err := DB.Where("id = ?", ownerUserID).First(&owner).Error; err != nil {
		return nil, BadRequest("The person named does not exist")
	}
	if owner.IsSuspended() {
		return nil, BadRequest(owner.Name + " is suspended and cannot be given a break to work")
	}
	status = strings.ToUpper(strings.TrimSpace(status))
	if status == "" {
		status = models.BreakInvestigating
	}
	if status != models.BreakOpen && status != models.BreakInvestigating {
		return nil, BadRequest("A break is assigned as OPEN or INVESTIGATING")
	}

	err = DB.Model(&models.ReconciliationBreak{}).Where("id = ?", item.ID).
		Updates(map[string]any{
			"owner_user_id": owner.ID, "owner_name": owner.Name,
			"status": status, "updated_at": time.Now(),
		}).Error
	if err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleAccounting, "Assigned a reconciliation break",
		item.ID, fmt.Sprintf("%s, difference %s, to %s",
			strings.ToLower(strings.ReplaceAll(item.BreakType, "_", " ")),
			item.Difference.StringFixed(money.PresentScale), owner.Name))
	NotifyUser(owner.ID, NotifyInput{
		Kind: "RECON_BREAK_ASSIGNED", Title: "A reconciliation break is yours",
		Message: item.Description, Link: "/reconciliation", Actor: actor,
	})
	return loadBreak(item.ID)
}

// ResolveBreak closes one, with a written explanation.
//
// Writing a break off is the same act with a different name, and both need a
// note of at least ten characters: "fixed" tells whoever reads the file next
// year nothing at all.
func ResolveBreak(actor *models.User, breakID, status, note string) (
	*models.ReconciliationBreak, error) {

	item, err := loadBreak(breakID)
	if err != nil {
		return nil, err
	}
	if !item.Open() {
		return nil, Conflict("That break has already been closed")
	}
	status = strings.ToUpper(strings.TrimSpace(status))
	if status != models.BreakResolved && status != models.BreakWrittenOff {
		return nil, BadRequest("A break is closed as RESOLVED or WRITTEN_OFF")
	}
	note = strings.TrimSpace(note)
	if len(note) < 10 {
		return nil, BadRequest(
			"Say how the break was resolved, in at least 10 characters — this is the " +
				"explanation an inspector reads")
	}

	now := time.Now()
	err = DB.Model(&models.ReconciliationBreak{}).Where("id = ?", item.ID).
		Updates(map[string]any{
			"status": status, "resolution_note": note,
			"resolved_by_user_id": actor.ID, "resolved_by_name": actor.Name,
			"resolved_at": now, "updated_at": now,
		}).Error
	if err != nil {
		return nil, err
	}

	// The reconciliation's count follows the breaks rather than being kept in
	// step by hand.
	if err := refreshBreakCount(item.ReconciliationID); err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleAccounting,
		"Closed a reconciliation break", item.ID,
		fmt.Sprintf("%s: %s", strings.ToLower(status), note))
	return loadBreak(item.ID)
}

// ListBreaks is the breaks, open ones first and oldest first within that —
// which is the order they should be worked in.
func ListBreaks(status, reconciliationID string) ([]models.ReconciliationBreak, error) {
	query := DB.Order(`CASE status WHEN 'OPEN' THEN 0 WHEN 'INVESTIGATING' THEN 1 ELSE 2 END,
	                   created_at`)
	if status = strings.ToUpper(strings.TrimSpace(status)); status != "" && status != "ALL" {
		if status == "OPEN_ANY" {
			query = query.Where("status IN ?",
				[]string{models.BreakOpen, models.BreakInvestigating})
		} else {
			query = query.Where("status = ?", status)
		}
	}
	if strings.TrimSpace(reconciliationID) != "" {
		query = query.Where("reconciliation_id = ?", reconciliationID)
	}

	var breaks []models.ReconciliationBreak
	if err := query.Limit(500).Find(&breaks).Error; err != nil {
		return nil, err
	}
	// The age is computed rather than stored: a stored age is wrong by the
	// next morning.
	calendar, calendarErr := LoadCalendar(CalendarKenya)
	today := time.Now()
	for index := range breaks {
		if calendarErr != nil {
			continue
		}
		breaks[index].AgeBusinessDays = calendar.BusinessDaysBetween(
			breaks[index].CreatedAt, today)
	}
	return breaks, nil
}

/* ---- Sign-off ---------------------------------------------------------- */

// SignOffReconciliation is the second signature Conduct of Business regs 28
// to 30 ask for.
//
// Refused to the preparer, and refused while a break is still open: a
// reconciliation signed with money unaccounted for says the opposite of what
// signing it is meant to say.
func SignOffReconciliation(actor *models.User, reconciliationID string) (
	*models.Reconciliation, error) {

	recon, err := loadReconciliation(reconciliationID)
	if err != nil {
		return nil, err
	}
	if recon.Status == models.ReconSignedOff {
		return nil, Conflict("That reconciliation has already been signed off by " +
			recon.SignedOffByName)
	}
	if recon.PreparedByUserID == actor.ID {
		return nil, Forbidden(
			"Whoever prepared a trust reconciliation cannot sign it off — Conduct of " +
				"Business regs 28 to 30 put the two on different desks")
	}

	var open int64
	err = DB.Model(&models.ReconciliationBreak{}).
		Where("reconciliation_id = ? AND status IN ?", recon.ID,
			[]string{models.BreakOpen, models.BreakInvestigating}).Count(&open).Error
	if err != nil {
		return nil, err
	}
	if open > 0 {
		return nil, Conflict(fmt.Sprintf(
			"%d %s still open; resolve or write them off before signing off",
			open, pluraliseWord(open, "break is", "breaks are")))
	}

	now := time.Now()
	err = DB.Model(&models.Reconciliation{}).Where("id = ?", recon.ID).
		Updates(map[string]any{
			"status":                models.ReconSignedOff,
			"signed_off_by_user_id": actor.ID,
			"signed_off_by_name":    actor.Name,
			"signed_off_at":         now, "updated_at": now,
		}).Error
	if err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleAccounting, "Signed off a reconciliation",
		fmt.Sprintf("%s as at %s", recon.ReconType, recon.AsOf),
		fmt.Sprintf("Prepared by %s; book %s against bank %s",
			recon.PreparedByName,
			recon.InternalTotal.StringFixed(money.PresentScale),
			recon.ExternalTotal.StringFixed(money.PresentScale)))
	return loadReconciliation(recon.ID)
}

// ListReconciliations is the reconciliations on file, newest first.
func ListReconciliations(reconType, scopeRef, asOf string) ([]models.Reconciliation, error) {
	query := DB.Order("as_of DESC, created_at DESC")
	if reconType = strings.ToUpper(strings.TrimSpace(reconType)); reconType != "" {
		query = query.Where("recon_type = ?", reconType)
	}
	if strings.TrimSpace(scopeRef) != "" {
		query = query.Where("scope_ref = ?", scopeRef)
	}
	if asOf = normaliseDate(strings.TrimSpace(asOf)); asOf != "" {
		query = query.Where("as_of = ?", asOf)
	}
	var reconciliations []models.Reconciliation
	err := query.Limit(200).Find(&reconciliations).Error
	return reconciliations, err
}

// ReconciliationFor is one with its breaks.
func ReconciliationFor(reconciliationID string) (*models.Reconciliation, error) {
	var recon models.Reconciliation
	err := DB.Preload("Breaks").Where("id = ?", reconciliationID).First(&recon).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("Reconciliation not found")
		}
		return nil, err
	}
	recon.AsOf = normaliseDate(recon.AsOf)
	return &recon, nil
}

/* ---- internals -------------------------------------------------------- */

func statementFor(cashAccountID, asOf string) (*models.BankStatement, error) {
	var statement models.BankStatement
	err := DB.Preload("Lines", func(db *gorm.DB) *gorm.DB {
		return db.Order("line_no")
	}).Where("cash_account_id = ? AND statement_date = ?", cashAccountID, asOf).
		First(&statement).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound(
				"No bank statement is on file for that account on " + asOf +
					" — load it before reconciling")
		}
		return nil, err
	}
	return &statement, nil
}

func loadOrOpenReconciliation(tx *gorm.DB, actor *models.User,
	reconType, scopeRef, asOf, currency string) (*models.Reconciliation, error) {

	var recon models.Reconciliation
	err := tx.Where("recon_type = ? AND scope_ref = ? AND as_of = ?",
		reconType, scopeRef, asOf).First(&recon).Error
	if err == nil {
		return &recon, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}

	recon = models.Reconciliation{
		ID: uuid.NewString(), ReconType: reconType, ScopeRef: scopeRef,
		AsOf: asOf, Currency: currency, Status: models.ReconOpen,
		PreparedByUserID: actor.ID, PreparedByName: actor.Name,
	}
	if err := tx.Create(&recon).Error; err != nil {
		return nil, err
	}
	return &recon, nil
}

func loadReconciliation(reconciliationID string) (*models.Reconciliation, error) {
	var recon models.Reconciliation
	err := DB.Where("id = ?", reconciliationID).First(&recon).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("Reconciliation not found")
		}
		return nil, err
	}
	recon.AsOf = normaliseDate(recon.AsOf)
	return &recon, nil
}

func loadBreak(breakID string) (*models.ReconciliationBreak, error) {
	var item models.ReconciliationBreak
	err := DB.Where("id = ?", breakID).First(&item).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("Break not found")
		}
		return nil, err
	}
	return &item, nil
}

func refreshBreakCount(reconciliationID string) error {
	var open int64
	err := DB.Model(&models.ReconciliationBreak{}).
		Where("reconciliation_id = ? AND status IN ?", reconciliationID,
			[]string{models.BreakOpen, models.BreakInvestigating}).Count(&open).Error
	if err != nil {
		return err
	}
	status := models.ReconComplete
	if open > 0 {
		status = models.ReconOpen
	}
	return DB.Model(&models.Reconciliation{}).
		Where("id = ? AND status <> ?", reconciliationID, models.ReconSignedOff).
		Updates(map[string]any{"break_count": int(open), "status": status}).Error
}

func firstWords(text string, limit int) string {
	text = strings.Join(strings.Fields(text), " ")
	if len(text) <= limit {
		return text
	}
	return text[:limit] + "…"
}
