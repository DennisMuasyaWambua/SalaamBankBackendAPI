package services

import (
	"fmt"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Client onboarding: bringing a client's pre-existing investments onto the
// books at a cutover date from four files — holdings.csv, lines.csv,
// custodian_balances.csv, custodian_positions.csv — replacing the old
// single-file Opening Balance import. See models/onboarding.go for the
// shapes this stages, and docs/CLAUDE.md's "journal engine" section for the
// v8 template this posts lines.csv through rather than inventing a second
// posting path: lines.csv becomes one real journal per distinct currency it
// carries (CaptureJournal), captured PENDING, and only ApproveOnboardingBatch
// actually writes it to journal_entries. Self-approval is allowed, the same
// exception Opening Balance batches already carry — see
// approveOnboardingJournal.
//
// A holding becomes a live Order or Property record only once its batch is
// approved, never at Submit: nothing is live while the batch is still
// PENDING_APPROVAL.

/* ---- Inputs, as parsed from the four CSVs ------------------------------ */

type OnboardingHoldingInput struct {
	HoldingID      string
	AssetClass     string
	CustodyAccount string
	Currency       string
	Counterparty   string
	FaceAmount     float64
	Nominal        float64
	ProfitRate     float64
	DayBasis       int
	StartDate      string
	MaturityDate   string
	MonthlyRent    float64
	ShariahCertRef string
	ExternalRef    string
	Description    string
	IsPlaceholder  bool
}

type LineInput struct {
	AccountCode string
	HoldingID   string
	Currency    string
	Debit       float64
	Credit      float64
	Description string
}

type CustodianBalanceInput struct {
	CustodyAccount string
	AsOf           string
	Balance        float64
	StatementRef   string
}

type CustodianPositionInput struct {
	HoldingID    string
	AsOf         string
	Amount       float64
	StatementRef string
}

/* ---- Validation result -------------------------------------------------- */

// ValidationIssue is one finding, blocking or not. File names which of the
// four CSVs it's about; Row is 1-based within that file (the header row is
// not counted); Subject is whichever holding_id or account_code it's
// about, for a reader scanning a long list. Message repeats File and Row in
// plain language too, so a caller rendering only Message still sees them.
type ValidationIssue struct {
	Code    string `json:"code"`
	File    string `json:"file,omitempty"`
	Row     int    `json:"row,omitempty"`
	Subject string `json:"subject,omitempty"`
	Message string `json:"message"`
}

// HoldingAssignment is a holding_id ValidateOnboardingBatch generated because
// the uploaded row left it blank — returned so the preparer can copy it into
// lines.csv before the next upload.
type HoldingAssignment struct {
	Row       int    `json:"row"`
	HoldingID string `json:"holding_id"`
}

type ValidationResult struct {
	Errors             []ValidationIssue   `json:"errors"`
	Warnings           []ValidationIssue   `json:"warnings"`
	AssignedHoldingIDs []HoldingAssignment `json:"assigned_holding_ids,omitempty"`
	Balanced           bool                `json:"balanced"`
	// Holdings and Lines are handed back with every holding_id resolved
	// (assigned ones filled in) — Submit takes exactly this shape rather
	// than re-deriving it, so a caller cannot submit against a different
	// set of generated ids than the ones it was shown.
	Holdings []OnboardingHoldingInput `json:"holdings"`
	Lines    []LineInput              `json:"lines"`
}

// issueAdder is bound to one of the four CSVs, so every finding it raises
// carries that file's name without the caller having to repeat it.
type issueAdder func(code, subject string, row int, format string, args ...any)

func (r *ValidationResult) issueAdder(file string, warning bool) issueAdder {
	return func(code, subject string, row int, format string, args ...any) {
		message := fmt.Sprintf(format, args...)
		located := message
		switch {
		case file != "" && row > 0:
			located = fmt.Sprintf("%s row %d: %s", file, row, message)
		case file != "":
			located = fmt.Sprintf("%s: %s", file, message)
		}
		issue := ValidationIssue{Code: code, File: file, Subject: subject, Row: row, Message: located}
		if warning {
			r.Warnings = append(r.Warnings, issue)
		} else {
			r.Errors = append(r.Errors, issue)
		}
	}
}

/* ---- Validation ---------------------------------------------------------- */

// ValidateOnboardingBatch is stateless: every rule the four files must pass
// before a batch can be Submitted, run fresh against whatever is currently
// uploaded — nothing here is persisted. Called as many times as the
// preparer needs while fixing their CSVs.
func ValidateOnboardingBatch(clientID, cutoverDate string, holdings []OnboardingHoldingInput, lines []LineInput,
	custodianBalances []CustodianBalanceInput, custodianPositions []CustodianPositionInput) (*ValidationResult, error) {

	// Errors/Warnings start as empty slices, not nil — a nil slice marshals
	// to JSON null, and a caller that reads result.warnings.length or maps
	// over it (there being nothing wrong yet, the common case) should never
	// have to guard against that first.
	result := &ValidationResult{Errors: []ValidationIssue{}, Warnings: []ValidationIssue{}}

	profile, err := loadClient(DB, clientID)
	if err != nil {
		return nil, err
	}
	cutover, err := optionalDate(cutoverDate)
	if err != nil {
		return nil, err
	}
	if cutover == nil {
		return nil, BadRequest("Give the cutover date")
	}

	accounts, err := journalAccounts(DB)
	if err != nil {
		return nil, err
	}
	existingHoldingIDs, err := knownHoldingIDs()
	if err != nil {
		return nil, err
	}

	holdingByID := validateHoldings(result, clientID, *cutover, holdings, accounts, existingHoldingIDs)
	validateLines(result, clientID, *cutover, lines, accounts, holdingByID)
	validateCustodianBalances(result, lines, custodianBalances)
	validateCustodianPositions(result, holdingByID, custodianPositions)

	result.Balanced = len(result.Errors) == 0
	result.Holdings = holdings
	if result.Holdings == nil {
		result.Holdings = []OnboardingHoldingInput{}
	}
	result.Lines = lines
	if result.Lines == nil {
		result.Lines = []LineInput{}
	}
	_ = profile
	return result, nil
}

// knownHoldingIDs is every holding_id already on file, across both an
// already-approved onboarding batch and a holding promoted off one — a
// fresh batch must not reuse any of them.
func knownHoldingIDs() (map[string]bool, error) {
	known := map[string]bool{}
	var ids []string
	if err := DB.Model(&models.ClientHolding{}).Pluck("holding_id", &ids).Error; err != nil {
		return nil, err
	}
	for _, id := range ids {
		known[id] = true
	}
	ids = nil
	if err := DB.Model(&models.Order{}).Where("external_ref <> ''").Pluck("external_ref", &ids).Error; err != nil {
		return nil, err
	}
	for _, id := range ids {
		known[id] = true
	}
	ids = nil
	if err := DB.Model(&models.Property{}).Where("external_ref <> ''").Pluck("external_ref", &ids).Error; err != nil {
		return nil, err
	}
	for _, id := range ids {
		known[id] = true
	}
	return known, nil
}

// nextGeneratedHoldingID finds the next unused HLD-##### id, checked against
// both what is already on file and whatever this same validation run has
// already assigned — known is mutated to reserve it.
func nextGeneratedHoldingID(known map[string]bool, nextSeq *int) string {
	for {
		*nextSeq++
		id := fmt.Sprintf("HLD-%05d", *nextSeq)
		if !known[id] {
			known[id] = true
			return id
		}
	}
}

func validateHoldings(result *ValidationResult, clientID, cutover string, holdings []OnboardingHoldingInput,
	accounts map[string]models.LedgerAccount, known map[string]bool) map[string]OnboardingHoldingInput {

	addError := result.issueAdder("holdings.csv", false)
	byID := make(map[string]OnboardingHoldingInput, len(holdings))
	seq := 0
	for i := range holdings {
		row := i + 1
		h := holdings[i]
		id := strings.TrimSpace(h.HoldingID)
		if id == "" {
			id = nextGeneratedHoldingID(known, &seq)
			result.AssignedHoldingIDs = append(result.AssignedHoldingIDs, HoldingAssignment{Row: row, HoldingID: id})
		} else if known[id] {
			addError("HOLDING_ID_DUPLICATE", id, row,
				"holding_id %q already exists on the books or elsewhere in this file", id)
			continue
		} else {
			known[id] = true
		}
		h.HoldingID = id

		code := strings.ToUpper(strings.TrimSpace(h.CustodyAccount))
		account, ok := accounts[code]
		switch {
		case !ok || !account.IsActive || !account.Postable():
			addError("HOLDING_ACCOUNT_INVALID", id, row,
				"custody_account %q is not a real, active, postable account", h.CustodyAccount)
		case account.ClientID != nil && *account.ClientID != clientID:
			addError("HOLDING_ACCOUNT_OTHER_CLIENT", id, row,
				"custody_account %q belongs to a different client", h.CustodyAccount)
		}

		if h.FaceAmount <= 0 {
			addError("HOLDING_FACE_AMOUNT", id, row, "face_amount must be greater than zero")
		}
		if strings.TrimSpace(h.MaturityDate) != "" && h.MaturityDate <= cutover {
			addError("HOLDING_MATURED", id, row,
				"maturity_date %s is not after the cutover date %s — a matured deal isn't a holding any more", h.MaturityDate, cutover)
		}
		if !h.IsPlaceholder && strings.TrimSpace(h.ShariahCertRef) == "" {
			addError("HOLDING_SHARIAH_REF_REQUIRED", id, row,
				"shariah_cert_ref is required unless is_placeholder=1")
		}
		if !h.IsPlaceholder && needsTerms(h.AssetClass) {
			if h.ProfitRate <= 0 || strings.TrimSpace(h.StartDate) == "" || strings.TrimSpace(h.MaturityDate) == "" {
				addError("HOLDING_TERMS_REQUIRED", id, row,
					"profit_rate, start_date and maturity_date are all required unless is_placeholder=1")
			}
		}
		byID[id] = h
	}
	return byID
}

// needsTerms reports whether an asset class is one the spec requires full
// profit terms for (Wakala, Sukuk) absent a placeholder — private financing
// and property carry their own schedules/leases instead, so this mirrors
// isFixedDepositClass's own reasoning without extending it to classes the
// spec does not name here.
func needsTerms(assetClass string) bool {
	normalised := strings.ToLower(assetClass)
	return isFixedDepositClass(assetClass) || strings.Contains(normalised, "sukuk")
}

func validateLines(result *ValidationResult, clientID, cutover string, lines []LineInput,
	accounts map[string]models.LedgerAccount, holdingByID map[string]OnboardingHoldingInput) {

	addError := result.issueAdder("lines.csv", false)
	addWarning := result.issueAdder("lines.csv", true)
	type currencyTotal struct{ debit, credit float64 }
	totals := map[string]*currencyTotal{}
	investmentSums := map[string]float64{} // holding_id -> net debit against a NeedsHolding account
	var baseDebit, baseCredit float64
	var clientLiabilityBase, nonClientLiabilityBase, assetBase float64
	suspenseDescriptions := map[string]bool{}

	for i := range lines {
		row := i + 1
		l := lines[i]
		debit, credit := round2(l.Debit), round2(l.Credit)
		if debit > 0 && credit > 0 {
			addError("LINE_BOTH_SIDES", l.AccountCode, row, "a line is either a debit or a credit, never both")
			continue
		}
		if debit == 0 && credit == 0 {
			continue
		}
		code := strings.ToUpper(strings.TrimSpace(l.AccountCode))
		account, ok := accounts[code]
		if !ok {
			addError("LINE_ACCOUNT_UNKNOWN", code, row, "ledger account %s does not exist", code)
			continue
		}
		if !account.IsActive || !account.Postable() {
			addError("LINE_ACCOUNT_NOT_POSTABLE", code, row, "ledger account %s is not active and postable", code)
			continue
		}
		if account.ClientID != nil && *account.ClientID != clientID {
			addError("LINE_ACCOUNT_OTHER_CLIENT", code, row, "ledger account %s belongs to a different client", code)
			continue
		}
		if account.Type == models.AccountEquity && code != AccOtherInvestments {
			addError("LINE_ACCOUNT_FIRM_EQUITY", code, row,
				"ledger account %s is firm equity and cannot be posted to directly", code)
			continue
		}

		holdingID := strings.TrimSpace(l.HoldingID)
		if account.NeedsHolding {
			if holdingID == "" {
				addError("LINE_HOLDING_REQUIRED", code, row,
					"ledger account %s is a sub-ledger account; name the holding_id this line belongs to", code)
			} else if holding, exists := holdingByID[holdingID]; !exists {
				addError("LINE_HOLDING_UNKNOWN", holdingID, row,
					"holding_id %q is not in holdings.csv", holdingID)
			} else if code == strings.ToUpper(strings.TrimSpace(holding.CustodyAccount)) {
				// Only the holding's own investment/custody account counts
				// toward "this holding's lines must equal its face amount" —
				// a NeedsHolding account for something else (1310 accrued
				// income against a Wakala deposit, say) is its own figure,
				// not part of the principal.
				investmentSums[holdingID] = round2(investmentSums[holdingID] + debit - credit)
			}
		}
		if code == AccOtherInvestments && strings.TrimSpace(l.Description) != "" {
			suspenseDescriptions[strings.TrimSpace(l.Description)] = true
		}

		currency := strings.ToUpper(strings.TrimSpace(l.Currency))
		if currency == "" {
			currency = baseCurrency
		}
		if totals[currency] == nil {
			totals[currency] = &currencyTotal{}
		}
		totals[currency].debit = round2(totals[currency].debit + debit)
		totals[currency].credit = round2(totals[currency].credit + credit)

		rate, rateErr := holdingExchangeRate(currency, cutover)
		if rateErr != nil {
			addError("LINE_FX_RATE", code, row, "%s", rateErr.Error())
			continue
		}
		baseDebit = round2(baseDebit + debit*rate)
		baseCredit = round2(baseCredit + credit*rate)

		switch {
		case account.ClientID != nil && *account.ClientID == clientID && account.Type == models.AccountLiability:
			clientLiabilityBase = round2(clientLiabilityBase + credit*rate - debit*rate)
		case account.Type == models.AccountLiability:
			nonClientLiabilityBase = round2(nonClientLiabilityBase + credit*rate - debit*rate)
		case account.Type == models.AccountAsset:
			assetBase = round2(assetBase + debit*rate - credit*rate)
		}
	}

	for holdingID, net := range investmentSums {
		holding, ok := holdingByID[holdingID]
		if !ok {
			continue
		}
		expected := holding.FaceAmount
		if strings.Contains(strings.ToLower(holding.AssetClass), "sukuk") && holding.Nominal > 0 {
			expected = holding.Nominal
		}
		if round2(net) != round2(expected) {
			addError("LINE_HOLDING_AMOUNT_MISMATCH", holdingID, 0,
				"the lines posted against holding %q come to %.2f, not its face amount of %.2f", holdingID, net, expected)
		}
	}

	for currency, total := range totals {
		if total.debit != total.credit {
			addError("LINES_NOT_BALANCED", currency, 0,
				"%s does not balance: debits %.2f against credits %.2f", currency, total.debit, total.credit)
		}
	}
	if baseDebit != baseCredit {
		addError("LINES_NOT_BALANCED_BASE", "", 0,
			"converted to %s at the cutover-date rate, debits %.2f do not equal credits %.2f", baseCurrency, baseDebit, baseCredit)
	}

	netAssets := round2(assetBase - nonClientLiabilityBase)
	if netAssets != clientLiabilityBase {
		difference := round2(netAssets - clientLiabilityBase)
		if !suspenseDescriptions[fmt.Sprintf("%.2f", difference)] && len(suspenseDescriptions) == 0 {
			addError("A_NOT_EQUAL_B", "", 0,
				"client capital and profit (%.2f) does not equal net assets (%.2f) — a difference of %.2f must be posted to account %s with a reason, or corrected",
				clientLiabilityBase, netAssets, difference, AccOtherInvestments)
		} else {
			addWarning("A_NOT_EQUAL_B_SUSPENSE", "", 0,
				"a difference of %.2f between net assets and client capital/profit was posted to %s and will stay flagged until cleared",
				difference, AccOtherInvestments)
		}
	}
}

func validateCustodianBalances(result *ValidationResult, lines []LineInput, balances []CustodianBalanceInput) {
	addError := result.issueAdder("custodian_balances.csv", false)
	net := map[string]float64{}
	for _, l := range lines {
		code := strings.ToUpper(strings.TrimSpace(l.AccountCode))
		net[code] = round2(net[code] + l.Debit - l.Credit)
	}
	for i, balance := range balances {
		row := i + 1
		code := strings.ToUpper(strings.TrimSpace(balance.CustodyAccount))
		ours := net[code]
		if ours != round2(balance.Balance) {
			addError("CUSTODIAN_BALANCE_MISMATCH", code, row,
				"our own lines.csv figure for %s is %.2f; the custodian's own statement says %.2f as of %s",
				code, ours, balance.Balance, balance.AsOf)
		}
	}
}

func validateCustodianPositions(result *ValidationResult, holdingByID map[string]OnboardingHoldingInput, positions []CustodianPositionInput) {
	addError := result.issueAdder("custodian_positions.csv", false)
	for i, position := range positions {
		row := i + 1
		holding, ok := holdingByID[position.HoldingID]
		if !ok {
			addError("CUSTODIAN_POSITION_UNKNOWN_HOLDING", position.HoldingID, row,
				"holding_id %q is not in holdings.csv", position.HoldingID)
			continue
		}
		expected := holding.FaceAmount
		if strings.Contains(strings.ToLower(holding.AssetClass), "sukuk") && holding.Nominal > 0 {
			expected = holding.Nominal
		}
		if round2(position.Amount) != round2(expected) {
			addError("CUSTODIAN_POSITION_MISMATCH", position.HoldingID, row,
				"we hold %q at %.2f; the custodian's own report says %.2f as of %s",
				position.HoldingID, expected, position.Amount, position.AsOf)
		}
	}
}

/* ---- Submit --------------------------------------------------------------- */

// SubmitOnboardingBatch re-validates, persists the batch as PENDING_APPROVAL,
// and captures lines.csv as one journal per currency — PENDING, not yet
// posted. Nothing here is live: ApproveOnboardingBatch is the only thing
// that posts the journal(s) and promotes a holding to a real Order/Property.
func SubmitOnboardingBatch(actor *models.User, clientID, cutoverDate, portfolioID, note string,
	holdings []OnboardingHoldingInput, lines []LineInput, custodianBalances []CustodianBalanceInput,
	custodianPositions []CustodianPositionInput, acknowledgements map[string]string) (*models.ClientOnboardingBatch, error) {

	result, err := ValidateOnboardingBatch(clientID, cutoverDate, holdings, lines, custodianBalances, custodianPositions)
	if err != nil {
		return nil, err
	}
	if len(result.Errors) > 0 {
		return nil, BadRequest(fmt.Sprintf("This batch has %d unresolved error(s); fix them before submitting", len(result.Errors)))
	}
	for _, warning := range result.Warnings {
		note := strings.TrimSpace(acknowledgements[warning.Code])
		if note == "" {
			return nil, BadRequest(fmt.Sprintf("Acknowledge warning %s with a written note before submitting", warning.Code))
		}
	}
	holdings, lines = result.Holdings, result.Lines

	var portfolio *string
	if trimmed := strings.TrimSpace(portfolioID); trimmed != "" {
		if _, err := GetPortfolio(trimmed); err != nil {
			return nil, err
		}
		portfolio = &trimmed
	}

	batch := &models.ClientOnboardingBatch{
		ID:          uuid.NewString(),
		ClientID:    clientID,
		PortfolioID: portfolio,
		CutoverDate: cutoverDate,
		Status:      models.OnboardingPendingApproval,
		MakerID:     actor.ID,
		Note:        strings.TrimSpace(note),
		CreatedAt:   time.Now(),
	}

	holdingRows := make([]models.ClientHolding, 0, len(holdings))
	for _, h := range holdings {
		holdingRows = append(holdingRows, models.ClientHolding{
			ID: uuid.NewString(), BatchID: batch.ID, HoldingID: h.HoldingID, ClientID: clientID,
			AssetClass: strings.TrimSpace(h.AssetClass), CustodyAccount: strings.ToUpper(strings.TrimSpace(h.CustodyAccount)),
			Currency: strings.ToUpper(strings.TrimSpace(h.Currency)), Counterparty: strings.TrimSpace(h.Counterparty),
			FaceAmount: h.FaceAmount, Nominal: h.Nominal, ProfitRate: h.ProfitRate, DayBasis: h.DayBasis,
			StartDate: blankToNil(h.StartDate), MaturityDate: blankToNil(h.MaturityDate), MonthlyRent: h.MonthlyRent,
			ShariahCertRef: strings.TrimSpace(h.ShariahCertRef), ExternalRef: strings.TrimSpace(h.ExternalRef),
			Description: strings.TrimSpace(h.Description), IsPlaceholder: h.IsPlaceholder,
		})
	}
	lineRows := make([]models.ClientOnboardingLine, 0, len(lines))
	byCurrency := map[string][]JournalLineInput{}
	for _, l := range lines {
		if l.Debit == 0 && l.Credit == 0 {
			continue
		}
		currency := strings.ToUpper(strings.TrimSpace(l.Currency))
		if currency == "" {
			currency = baseCurrency
		}
		lineRows = append(lineRows, models.ClientOnboardingLine{
			ID: uuid.NewString(), BatchID: batch.ID, AccountCode: strings.ToUpper(strings.TrimSpace(l.AccountCode)),
			HoldingID: strings.TrimSpace(l.HoldingID), Currency: currency, Debit: round2(l.Debit), Credit: round2(l.Credit),
			Description: strings.TrimSpace(l.Description),
		})
		byCurrency[currency] = append(byCurrency[currency], JournalLineInput{
			Account: strings.ToUpper(strings.TrimSpace(l.AccountCode)), Debit: round2(l.Debit), Credit: round2(l.Credit),
			ClientID: clientID, InvestmentRef: strings.TrimSpace(l.HoldingID), Category: "OPENING",
			Narrative: strings.TrimSpace(l.Description),
		})
	}
	ackRows := make([]models.ClientOnboardingAcknowledgement, 0, len(acknowledgements))
	for code, note := range acknowledgements {
		ackRows = append(ackRows, models.ClientOnboardingAcknowledgement{
			ID: uuid.NewString(), BatchID: batch.ID, WarningCode: code, Note: strings.TrimSpace(note),
			UserID: actor.ID, CreatedAt: time.Now(),
		})
	}

	var journalIDs []string
	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Omit("Holdings", "Lines", "Acknowledgements").Create(batch).Error; err != nil {
			return err
		}
		if len(holdingRows) > 0 {
			if err := tx.Create(&holdingRows).Error; err != nil {
				return err
			}
		}
		if len(lineRows) > 0 {
			if err := tx.Create(&lineRows).Error; err != nil {
				return err
			}
		}
		if len(ackRows) > 0 {
			if err := tx.Create(&ackRows).Error; err != nil {
				return err
			}
		}
		for _, currency := range onboardingCurrencyKeys(byCurrency) {
			journal, err := captureJournalTx(tx, actor.ID, JournalInput{
				TxnType: models.TxnTypeOpeningBalance, Source: JournalSourceOpeningBalance,
				Date: cutoverDate, Currency: currency, ClientID: clientID,
				PortfolioID: stringValue(portfolio), Reference: batch.ID,
				Narration: fmt.Sprintf("Client onboarding — cutover %s", cutoverDate),
				Lines:     byCurrency[currency], IsOpening: true,
			})
			if err != nil {
				return err
			}
			journalIDs = append(journalIDs, journal.ID)
		}
		return tx.Model(&models.ClientOnboardingBatch{}).Where("id = ?", batch.ID).
			Update("journal_ids", strings.Join(journalIDs, ",")).Error
	})
	if err != nil {
		return nil, err
	}
	batch.JournalIDs = strings.Join(journalIDs, ",")
	batch.Holdings, batch.Lines, batch.Acknowledgements = holdingRows, lineRows, ackRows
	RecordAudit(actor, AuditModuleOnboarding, "Submitted a client onboarding batch", batch.ID,
		fmt.Sprintf("%d holdings, %d lines, cutover %s", len(holdingRows), len(lineRows), cutoverDate))
	return batch, nil
}

func blankToNil(value string) *string {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	return &value
}

func onboardingCurrencyKeys(m map[string][]JournalLineInput) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	for i := 1; i < len(keys); i++ {
		for j := i; j > 0 && keys[j-1] > keys[j]; j-- {
			keys[j-1], keys[j] = keys[j], keys[j-1]
		}
	}
	return keys
}

/* ---- Approve / Reject ------------------------------------------------------ */

func loadOnboardingBatch(batchID string) (*models.ClientOnboardingBatch, error) {
	var batch models.ClientOnboardingBatch
	err := DB.Preload("Holdings").Preload("Lines").Where("id = ?", batchID).First(&batch).Error
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, NotFound("Onboarding batch not found")
		}
		return nil, err
	}
	return &batch, nil
}

// approveOnboardingJournal posts one of a cutover batch's journals —
// ApproveJournal's own logic, minus its maker-checker guard: a cutover
// batch allows self-approval by design (see ApproveOnboardingBatch), so
// this never refuses on that basis the way ApproveJournal otherwise would.
//
// Already POSTED is treated as done, not an error: SubmitOnboardingBatch's
// own CaptureJournal call posts at once rather than leaving PENDING
// whenever maker-checker is off system-wide (captureJournalTx's own rule,
// shared with every other journal), so by the time this runs there may be
// nothing left for it to do — the batch's own status and holding
// promotion must still go ahead, not be blocked by a journal that is
// already exactly where it needs to be.
func approveOnboardingJournal(actor *models.User, journalID string) (*models.Transaction, error) {
	var journal *models.Transaction
	err := DB.Transaction(func(tx *gorm.DB) error {
		var err error
		journal, err = lockJournal(tx, journalID)
		if err != nil {
			return err
		}
		switch journal.Status {
		case models.TxnPending:
		case models.TxnPosted:
			return nil
		case models.TxnDraft:
			return Conflict("This journal is still a draft; submit it for approval first")
		case models.TxnReversed:
			return Conflict("This journal has already been reversed")
		default:
			return Conflict("This journal is " + strings.ToLower(journal.Status) + ", not pending")
		}
		return postJournalTx(tx, actor.ID, journal, true)
	})
	if err != nil {
		return nil, err
	}
	if journal.Status == models.TxnPosted {
		return journal, nil
	}
	auditJournal(actor, journal, "Approved and posted journal (client cutover, self-approval allowed)")
	return journal, nil
}

// ApproveOnboardingBatch posts lines.csv's journal(s) and promotes every
// non-placeholder holding to a live Order or Property record. Self-approval
// is allowed here — unlike the rest of this ledger's maker-checker flows,
// the same exception Opening Balance batches already carry — so whoever
// submitted a cutover may also approve it.
func ApproveOnboardingBatch(actor *models.User, batchID string) (*models.ClientOnboardingBatch, error) {
	batch, err := loadOnboardingBatch(batchID)
	if err != nil {
		return nil, err
	}
	if batch.Status != models.OnboardingPendingApproval {
		return nil, Conflict("This batch is not awaiting approval")
	}

	for _, journalID := range strings.Split(batch.JournalIDs, ",") {
		journalID = strings.TrimSpace(journalID)
		if journalID == "" {
			continue
		}
		if _, err := approveOnboardingJournal(actor, journalID); err != nil {
			return nil, err
		}
	}

	// Promoted first, pushed second: applyCutoverToPortfolio below seeds the
	// portfolio's placement amount from the cutover's own lines, but only
	// while it still reads as zero — a guard against double-counting a
	// portfolio funded some other way. Pushing elapsed profit before that
	// seeding ran would credit onto a placement amount still sitting at
	// zero, which that same guard then reads as "already funded" and skips
	// seeding the real opening figure altogether — leaving the portfolio's
	// AUM as whatever scraps of profit happened to be pushed first, not the
	// principal actually placed. So every holding is promoted (and the
	// portfolio seeded) in full before a single month of profit moves.
	now := time.Now()
	fixedDepositOrders := make([]*models.Order, 0, len(batch.Holdings))
	for i := range batch.Holdings {
		holding := &batch.Holdings[i]
		if holding.IsPlaceholder {
			continue
		}
		if isPropertyAssetClass(holding.AssetClass) {
			property, err := promoteHoldingToProperty(actor, *holding)
			if err != nil {
				return nil, err
			}
			holding.PropertyID = &property.ID
		} else {
			order, err := promoteHoldingToOrder(actor, batch, *holding)
			if err != nil {
				return nil, err
			}
			holding.OrderID = &order.ID
			if isFixedDepositClass(holding.AssetClass) {
				fixedDepositOrders = append(fixedDepositOrders, order)
			}
		}
		if err := DB.Model(&models.ClientHolding{}).Where("id = ?", holding.ID).
			Updates(map[string]any{"order_id": holding.OrderID, "property_id": holding.PropertyID}).Error; err != nil {
			return nil, err
		}
	}

	if err := applyCutoverToPortfolio(batch); err != nil {
		return nil, err
	}

	// A Wakala placement is rolled over from its own start date, with profit
	// paid out one elapsed month at a time — the same monthly push
	// StartFixedDepositProfitMonitor otherwise only reaches on its next 24h
	// sweep. A cutover routinely raises a placement already months into its
	// term (its start date is the real rollover date, not today), so
	// catching every month already elapsed here rather than waiting for the
	// monitor — but only now that the portfolio's own opening figure is
	// correctly seeded, so each push lands on top of it rather than before it.
	for _, order := range fixedDepositOrders {
		if err := pushElapsedFixedDepositProfit(actor, order, now); err != nil {
			return nil, err
		}
	}

	if err := DB.Model(&models.ClientOnboardingBatch{}).Where("id = ?", batch.ID).Updates(map[string]any{
		"status": models.OnboardingApproved, "checker_id": actor.ID, "approved_at": now,
	}).Error; err != nil {
		return nil, err
	}
	batch.Status, batch.CheckerID, batch.ApprovedAt = models.OnboardingApproved, &actor.ID, &now
	RecordAudit(actor, AuditModuleOnboarding, "Approved a client onboarding batch", batch.ID, "")
	return batch, nil
}

// pushElapsedFixedDepositProfit credits every month of profit a Wakala
// placement has already earned as of asOf — the same per-month loop
// AutoPushFixedDepositProfit runs on its own 24h sweep, reused here so a
// cutover's own placements (routinely raised months into their real term,
// since their start date is the actual rollover date, not today) don't sit
// waiting for the next sweep to catch up. Each month posts in its own
// transaction, same as the sweep; order.ProfitReceivedToDate is advanced
// in memory between iterations rather than reread, matching how the sweep
// itself carries it forward.
func pushElapsedFixedDepositProfit(actor *models.User, order *models.Order, asOf time.Time) error {
	for {
		var amount float64
		if err := DB.Transaction(func(tx *gorm.DB) error {
			var pushErr error
			amount, pushErr = pushOneMonthFixedDepositProfit(tx, actor, *order, asOf)
			return pushErr
		}); err != nil {
			return err
		}
		if amount <= 0 {
			return nil
		}
		order.ProfitReceivedToDate += amount
		RecordOrderAudit(actor, "Pushed profit to cash", order.ID, placementLabel(*order),
			fmt.Sprintf("%.2f %s credited to the portfolio's cash balance (client cutover — catching up elapsed months)",
				amount, order.Currency))
	}
}

// canonicalAssetClassName resolves a holding's own label (e.g. "WAKALA",
// however the preparer's source system spelled it) to the firm's actually
// registered asset-class name (e.g. "Fixed Deposit") — reusing the same
// heuristic matchAssetClass already applies to a guessed opening-balance
// row. An order carrying the registered name, not a free-text label, is
// what every other class-keyed lookup in the system expects: the desk's
// own "push profit" action matches an order's AssetClass against the
// registered class by exact name, and a raw CSV label that merely
// contains the right keyword (isFixedDepositClass's own test) fails that
// exact match even though it is unambiguously the same class. Falls back
// to the raw label, unresolved, only if nothing in the universe matches —
// never blocks promotion over a naming mismatch.
func canonicalAssetClassName(raw string) string {
	classes, err := ListAssetClasses(false)
	if err != nil {
		return raw
	}
	if class, ok := matchAssetClass(strings.ToLower(raw), classes); ok {
		return class.Name
	}
	return raw
}

// promoteHoldingToOrder raises a live, already-approved order for a Wakala,
// Sukuk or Private Financing holding — insertApprovedOrder's own
// construction, not CreateOrder's: the principal already posted through
// lines.csv's own journal, so this must not post a second time.
func promoteHoldingToOrder(actor *models.User, batch *models.ClientOnboardingBatch, holding models.ClientHolding) (*models.Order, error) {
	if batch.PortfolioID == nil {
		return nil, BadRequest(fmt.Sprintf(
			"holding %q needs a portfolio before it can be raised as a live position — set one on this onboarding batch", holding.HoldingID))
	}
	maturity, startDate := holding.MaturityDate, holding.StartDate
	order := &models.Order{
		ID: uuid.NewString(), PortfolioID: *batch.PortfolioID, InstrumentID: holding.HoldingID,
		AssetClass: canonicalAssetClassName(holding.AssetClass), Side: "PLACE", Amount: holding.FaceAmount, Currency: holding.Currency,
		PriceRate: holding.ProfitRate, PlacementDate: startDate, MaturityDate: maturity,
		Counterparty: holding.Counterparty, Rationale: "Raised from client onboarding at cutover",
		Status: OrderApproved, MakerID: actor.ID, CreatedAt: time.Now(),
		ExternalRef: holding.HoldingID, ShariahCertRef: holding.ShariahCertRef,
	}
	var created *models.Order
	err := DB.Transaction(func(tx *gorm.DB) error {
		if err := insertApprovedOrder(tx, actor, order); err != nil {
			return err
		}
		created = order
		return nil
	})
	return created, err
}

func promoteHoldingToProperty(actor *models.User, holding models.ClientHolding) (*models.Property, error) {
	property, err := CreateProperty(actor, CreatePropertyInput{
		Name: holding.Description, Location: holding.Counterparty,
		AcquisitionValue: holding.FaceAmount, Currency: holding.Currency,
		AcquisitionDate: stringValue(holding.StartDate), HeldBy: models.HeldByClient,
	})
	if err != nil {
		return nil, err
	}
	if err := DB.Model(&models.Property{}).Where("id = ?", property.ID).Updates(map[string]any{
		"external_ref": holding.HoldingID, "shariah_cert_ref": holding.ShariahCertRef,
	}).Error; err != nil {
		return nil, err
	}
	return property, nil
}

// RejectOnboardingBatch turns a pending batch down — rejecting its own
// captured journal(s) too, so nothing is left PENDING once it's gone.
func RejectOnboardingBatch(actor *models.User, batchID, reason string) (*models.ClientOnboardingBatch, error) {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return nil, BadRequest("Say why this batch is being rejected")
	}
	batch, err := loadOnboardingBatch(batchID)
	if err != nil {
		return nil, err
	}
	if batch.Status != models.OnboardingPendingApproval {
		return nil, Conflict("Only a batch awaiting approval can be rejected")
	}
	for _, journalID := range strings.Split(batch.JournalIDs, ",") {
		journalID = strings.TrimSpace(journalID)
		if journalID == "" {
			continue
		}
		if _, err := RejectJournal(actor, journalID, reason); err != nil {
			return nil, err
		}
	}
	if err := DB.Model(&models.ClientOnboardingBatch{}).Where("id = ?", batch.ID).
		Update("status", models.OnboardingRejected).Error; err != nil {
		return nil, err
	}
	batch.Status = models.OnboardingRejected
	RecordAudit(actor, AuditModuleOnboarding, "Rejected a client onboarding batch", batch.ID, reason)
	return batch, nil
}

// ListOnboardingBatches returns a client's own batches, newest first.
func ListOnboardingBatches(clientID string) ([]models.ClientOnboardingBatch, error) {
	var batches []models.ClientOnboardingBatch
	err := DB.Preload("Holdings").Preload("Lines").Preload("Acknowledgements").
		Where("client_id = ?", clientID).Order("created_at DESC").Find(&batches).Error
	return batches, err
}

// GetOnboardingBatch returns one batch with its holdings and lines.
func GetOnboardingBatch(batchID string) (*models.ClientOnboardingBatch, error) {
	return loadOnboardingBatch(batchID)
}

// DeleteOnboardingBatch discards a batch's own staging rows — never the
// ledger. Refused while any journal it captured is still POSTED (reverse
// it first, the same "never rewrite history" rule the rest of this ledger
// follows) or while any holding has already been promoted to a live Order
// or Property record (nothing here ever touches those once they exist).
func DeleteOnboardingBatch(actor *models.User, batchID string) error {
	batch, err := loadOnboardingBatch(batchID)
	if err != nil {
		return err
	}
	for _, journalID := range strings.Split(batch.JournalIDs, ",") {
		journalID = strings.TrimSpace(journalID)
		if journalID == "" {
			continue
		}
		var journal models.Transaction
		if err := DB.Where("id = ?", journalID).First(&journal).Error; err != nil {
			if err == gorm.ErrRecordNotFound {
				continue
			}
			return err
		}
		if journal.Status == models.TxnPosted {
			return Conflict("This batch's journal has posted; reverse it before deleting the batch")
		}
	}
	for _, holding := range batch.Holdings {
		if holding.OrderID != nil {
			var count int64
			if err := DB.Model(&models.Order{}).Where("id = ?", *holding.OrderID).Count(&count).Error; err != nil {
				return err
			}
			if count > 0 {
				return Conflict(fmt.Sprintf(
					"holding %q has already been raised as a live position; this batch can no longer be deleted", holding.HoldingID))
			}
		}
		if holding.PropertyID != nil {
			var count int64
			if err := DB.Model(&models.Property{}).Where("id = ?", *holding.PropertyID).Count(&count).Error; err != nil {
				return err
			}
			if count > 0 {
				return Conflict(fmt.Sprintf(
					"holding %q has already been raised as a live position; this batch can no longer be deleted", holding.HoldingID))
			}
		}
	}

	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("batch_id = ?", batch.ID).Delete(&models.ClientOnboardingLine{}).Error; err != nil {
			return err
		}
		if err := tx.Where("batch_id = ?", batch.ID).Delete(&models.ClientHolding{}).Error; err != nil {
			return err
		}
		if err := tx.Where("batch_id = ?", batch.ID).Delete(&models.ClientOnboardingAcknowledgement{}).Error; err != nil {
			return err
		}
		return tx.Where("id = ?", batch.ID).Delete(&models.ClientOnboardingBatch{}).Error
	})
	if err != nil {
		return err
	}
	RecordAudit(actor, AuditModuleOnboarding, "Deleted a client onboarding batch", batch.ID, "")
	return nil
}

// applyCutoverToPortfolio gives the batch's portfolio the opening position
// the cutover just posted, so the portfolio's AUM and cash read right
// without anyone keying a placement amount by hand: placement is the
// invested principal plus custody cash, accrued income and payables are kept
// in their own columns (see models.Portfolio). A portfolio that already has
// a placement is left alone — it was funded some other way, and overwriting
// it here would double count what it holds.
func applyCutoverToPortfolio(batch *models.ClientOnboardingBatch) error {
	if batch.PortfolioID == nil {
		return nil
	}
	var portfolio models.Portfolio
	if err := DB.Where("id = ?", *batch.PortfolioID).First(&portfolio).Error; err != nil {
		return err
	}
	if round2(portfolio.PlacementAmount) != 0 || round2(portfolio.AccruedIncome) != 0 || round2(portfolio.Payables) != 0 {
		return nil
	}

	accounts, err := journalAccounts(DB)
	if err != nil {
		return err
	}
	cutover := batch.CutoverDate
	if len(cutover) > 10 {
		cutover = cutover[:10]
	}
	cashCodes := map[string]bool{}
	for _, code := range cashAccounts {
		cashCodes[code] = true
	}

	var invested, cash, accrued, payables float64 // USD, the book's base currency
	for _, line := range batch.Lines {
		code := strings.ToUpper(strings.TrimSpace(line.AccountCode))
		account, ok := accounts[code]
		if !ok {
			continue
		}
		currency := strings.ToUpper(strings.TrimSpace(line.Currency))
		if currency == "" {
			currency = baseCurrency
		}
		rate, err := holdingExchangeRate(currency, cutover)
		if err != nil {
			return err
		}
		debit, credit := line.Debit*rate, line.Credit*rate
		switch {
		case code == AccAccruedIncome:
			accrued += debit - credit
		case cashCodes[code]:
			cash += debit - credit
		case account.Type == models.AccountAsset && account.NeedsHolding:
			invested += debit - credit
		case account.Type == models.AccountLiability && account.ParentCode == "2300":
			payables += credit - debit
		}
	}

	toPortfolio := func(usd float64) (float64, error) {
		currency := strings.ToUpper(strings.TrimSpace(portfolio.Currency))
		if currency == "" || currency == baseCurrency {
			return round2(usd), nil
		}
		rate, err := holdingExchangeRate(currency, cutover)
		if err != nil {
			return 0, err
		}
		return round2(usd / rate), nil
	}
	placement, err := toPortfolio(invested + cash)
	if err != nil {
		return err
	}
	accruedIncome, err := toPortfolio(accrued)
	if err != nil {
		return err
	}
	owed, err := toPortfolio(payables)
	if err != nil {
		return err
	}
	return DB.Model(&models.Portfolio{}).Where("id = ?", portfolio.ID).Updates(map[string]any{
		"placement_amount": placement, "accrued_income": accruedIncome, "payables": owed,
	}).Error
}
