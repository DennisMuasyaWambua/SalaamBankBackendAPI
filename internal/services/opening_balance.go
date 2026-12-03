package services

import (
	"fmt"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Capturing a client's historical position as of a date — what a client
// already held before onboarding onto this system, brought in as several
// figures across several accounts rather than the single lump sum
// NewPortfolioInput.PlacementAmount / PortfolioUpdateInput.OpeningBalanceDate
// already cover. That stays for the simple one-account case; this is for the
// general one: N lines, each resolved to a real ledger account the same way
// every other posting in this package resolves one, that must net to zero
// before any of it reaches the ledger.
//
// A batch is captured as a Draft — nothing posted yet, so it can be checked
// and corrected freely — then posted in one step, each line becoming its own
// Transaction against the Opening Balance Equity pivot (AccOpeningBalanceEquity)
// rather than against each other, since pairing N arbitrary lines against one
// another is not how the firm's chart's Transaction/JournalEntry pair is
// shaped. Self-approval is allowed here, unlike the rest of this ledger's
// maker-checker flows — the same person may capture and post a batch.
//
// A batch — Draft or Posted — is corrected by editing it in place (see
// UpdateOpeningBalanceBatch): editing a Posted one reverses every line's
// standing Transaction with its own contra entry first, then posts the
// corrected lines fresh, so the ledger underneath still never has a posting
// rewritten even though the batch itself just reads as edited.

// OpeningBalanceLineInput is one figure as the caller gives it — never a raw
// ledger code, except for Kind GENERIC, which still only ever resolves to a
// real, active, postable account.
type OpeningBalanceLineInput struct {
	Kind           string  `json:"kind"`
	AssetClassCode string  `json:"asset_class_code"`
	CustodianID    string  `json:"custodian_id"`
	Custodian      string  `json:"custodian"`
	Currency       string  `json:"currency"`
	AccountCode    string  `json:"account_code"`
	Side           string  `json:"side"`
	Amount         float64 `json:"amount"`
	Memo           string  `json:"memo"`
}

// CreateOpeningBalanceBatchInput is the batch as captured.
type CreateOpeningBalanceBatchInput struct {
	ClientID    string                    `json:"client_id"`
	PortfolioID string                    `json:"portfolio_id"`
	AsOfDate    string                    `json:"as_of_date"`
	Narration   string                    `json:"narration"`
	Lines       []OpeningBalanceLineInput `json:"lines"`
}

// OpeningBalanceBatchView is a batch with what it resolves to.
type OpeningBalanceBatchView struct {
	models.OpeningBalanceBatch
	ClientName  string  `json:"client_name"`
	TotalDebit  float64 `json:"total_debit"`
	TotalCredit float64 `json:"total_credit"`
	Balanced    bool    `json:"balanced"`
}

// CreateOpeningBalanceBatch takes a batch down as a Draft. Every line is
// resolved and validated — including that the whole batch balances — before
// anything is stored, so a batch that can never post is refused at capture
// rather than discovered by whoever comes to post it. Nothing reaches the
// ledger here.
func CreateOpeningBalanceBatch(actor *models.User, input CreateOpeningBalanceBatchInput) (*OpeningBalanceBatchView, error) {
	profile, err := loadClient(DB, input.ClientID)
	if err != nil {
		return nil, err
	}

	var portfolioID *string
	if id := strings.TrimSpace(input.PortfolioID); id != "" {
		portfolio, err := GetPortfolio(id)
		if err != nil {
			return nil, err
		}
		if portfolio.ClientID != profile.ClientID {
			return nil, BadRequest("That portfolio does not belong to this client")
		}
		portfolioID = &portfolio.ID
	}

	asOf, err := optionalDate(input.AsOfDate)
	if err != nil {
		return nil, err
	}
	if asOf == nil {
		return nil, BadRequest("Give the date these balances are as of")
	}
	if *asOf > time.Now().Format(dateLayout) {
		return nil, BadRequest("The opening balance date cannot be in the future")
	}

	if len(input.Lines) == 0 {
		return nil, BadRequest("An opening balance needs at least one line")
	}

	lines := make([]models.OpeningBalanceLine, 0, len(input.Lines))
	var totalDebit, totalCredit float64
	for i, lineInput := range input.Lines {
		line, err := buildOpeningBalanceLine(profile.ClientID, lineInput)
		if err != nil {
			return nil, lineError(i, err)
		}
		switch line.Side {
		case models.SideDebit:
			totalDebit = round2(totalDebit + line.Amount)
		case models.SideCredit:
			totalCredit = round2(totalCredit + line.Amount)
		}
		lines = append(lines, *line)
	}
	if totalDebit != totalCredit {
		return nil, BadRequest(fmt.Sprintf(
			"The batch does not balance: debits come to %.2f against credits of %.2f", totalDebit, totalCredit))
	}

	batch := models.OpeningBalanceBatch{
		ID:          uuid.NewString(),
		ClientID:    profile.ClientID,
		PortfolioID: portfolioID,
		AsOfDate:    *asOf,
		Narration:   strings.TrimSpace(input.Narration),
		Status:      models.OpeningBalanceDraft,
		MakerID:     actor.ID,
		CreatedAt:   time.Now(),
	}
	for i := range lines {
		lines[i].ID = uuid.NewString()
		lines[i].BatchID = batch.ID
		lines[i].CreatedAt = time.Now()
	}

	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Omit("Lines").Create(&batch).Error; err != nil {
			return err
		}
		return tx.Create(&lines).Error
	})
	if err != nil {
		return nil, err
	}
	batch.Lines = lines

	RecordAudit(actor, AuditModuleAccounting, "Captured an opening balance batch", batch.ID,
		fmt.Sprintf("%s — %d lines, %.2f as of %s", clientDisplayName(*profile), len(lines), totalDebit, batch.AsOfDate))
	return describeOpeningBalanceBatch(batch, clientDisplayName(*profile)), nil
}

// buildOpeningBalanceLine validates one line and resolves the account it
// posts to.
func buildOpeningBalanceLine(clientID string, input OpeningBalanceLineInput) (*models.OpeningBalanceLine, error) {
	side := strings.ToUpper(strings.TrimSpace(input.Side))
	if side != models.SideDebit && side != models.SideCredit {
		return nil, BadRequest("side must be DEBIT or CREDIT")
	}
	amount := round2(input.Amount)
	if amount <= 0 {
		return nil, BadRequest("amount must be greater than zero")
	}

	code, name, err := resolveOpeningBalanceLineAccount(clientID, input)
	if err != nil {
		return nil, err
	}

	return &models.OpeningBalanceLine{
		Kind:                strings.ToUpper(strings.TrimSpace(input.Kind)),
		AssetClassCode:      strings.TrimSpace(input.AssetClassCode),
		CustodianID:         strings.TrimSpace(input.CustodianID),
		Custodian:           strings.TrimSpace(input.Custodian),
		Currency:            strings.ToUpper(strings.TrimSpace(input.Currency)),
		AccountCode:         strings.TrimSpace(input.AccountCode),
		ResolvedAccountCode: code,
		ResolvedAccountName: name,
		Side:                side,
		Amount:              amount,
		Memo:                strings.TrimSpace(input.Memo),
	}, nil
}

// resolveOpeningBalanceLineAccount turns a line's own kind and parameters
// into the real ledger account it posts to — the same functions every other
// posting in this package resolves an account through, never a code taken
// as given except for GENERIC, which still has to be a real, active,
// postable account by the time requireAccount is done with it.
func resolveOpeningBalanceLineAccount(clientID string, input OpeningBalanceLineInput) (string, string, error) {
	var code string
	switch strings.ToUpper(strings.TrimSpace(input.Kind)) {
	case models.OpeningBalanceLineAsset:
		assetClass := strings.TrimSpace(input.AssetClassCode)
		if assetClass == "" {
			return "", "", BadRequest("an asset holding needs its asset class")
		}
		var class models.AssetClass
		if err := DB.Where("code = ?", assetClass).First(&class).Error; err != nil {
			return "", "", BadRequest("unknown asset class " + assetClass)
		}
		code = investmentAccount(assetClass)
		if isFixedDepositClass(assetClass) {
			custodian, err := resolveCustodian(input.CustodianID, input.Custodian)
			if err != nil {
				return "", "", err
			}
			if custodian != nil && strings.Contains(strings.ToLower(custodian.Name), "boa") {
				code = AccFixedDepositsBOA
			}
		}

	case models.OpeningBalanceLineCustodyCash:
		custodian, err := resolveCustodian(input.CustodianID, input.Custodian)
		if err != nil {
			return "", "", err
		}
		if custodian == nil {
			return "", "", BadRequest("a custody cash balance needs its custodian")
		}
		currency := strings.ToUpper(strings.TrimSpace(input.Currency))
		if currency == "" {
			return "", "", BadRequest("a custody cash balance needs its currency")
		}
		code, err = cashAccountFor(custodian.Name, currency)
		if err != nil {
			return "", "", err
		}

	case models.OpeningBalanceLineClientFunds:
		var err error
		code, err = clientFundsAccount(clientID)
		if err != nil {
			return "", "", err
		}

	case models.OpeningBalanceLineGeneric:
		code = strings.TrimSpace(input.AccountCode)
		if code == "" {
			return "", "", BadRequest("name the account this line posts to")
		}

	default:
		return "", "", BadRequest("unknown line kind " + input.Kind)
	}

	if err := requireAccount(code); err != nil {
		return "", "", err
	}
	var account models.LedgerAccount
	if err := DB.Where("code = ?", code).First(&account).Error; err != nil {
		return "", "", err
	}
	return code, account.Name, nil
}

// lineError prefixes a line-level failure with which line it was, keeping
// the original's HTTP status.
func lineError(index int, err error) error {
	if svcErr, ok := err.(*Error); ok {
		return NewError(svcErr.Status, fmt.Sprintf("Line %d: %s", index+1, svcErr.Message))
	}
	return err
}

// GetOpeningBalanceBatch returns one batch with its lines.
func GetOpeningBalanceBatch(batchID string) (*OpeningBalanceBatchView, error) {
	batch, err := loadOpeningBalanceBatch(batchID)
	if err != nil {
		return nil, err
	}
	profile, err := loadClient(DB, batch.ClientID)
	if err != nil {
		return nil, err
	}
	return describeOpeningBalanceBatch(*batch, clientDisplayName(*profile)), nil
}

// ListOpeningBalanceBatches returns a client's own batches, newest first.
// portfolioID narrows to one portfolio's own when given.
func ListOpeningBalanceBatches(clientID, portfolioID string) ([]OpeningBalanceBatchView, error) {
	query := DB.Preload("Lines").Where("client_id = ?", clientID)
	if portfolioID != "" {
		query = query.Where("portfolio_id = ?", portfolioID)
	}
	var batches []models.OpeningBalanceBatch
	if err := query.Order("created_at DESC").Find(&batches).Error; err != nil {
		return nil, err
	}

	profile, err := loadClient(DB, clientID)
	if err != nil {
		return nil, err
	}
	views := make([]OpeningBalanceBatchView, 0, len(batches))
	for _, batch := range batches {
		views = append(views, *describeOpeningBalanceBatch(batch, clientDisplayName(*profile)))
	}
	return views, nil
}

// PostOpeningBalanceBatch posts a Draft batch's lines to the ledger, each as
// its own Transaction against the Opening Balance Equity pivot. Everything
// is re-validated here rather than trusted from capture — an account
// deactivated since, or a chart edit — and the whole batch posts in one
// database transaction, so it either lands in full or not at all.
//
// Self-approval is allowed: the poster may be whoever captured the batch.
func PostOpeningBalanceBatch(actor *models.User, batchID string) (*OpeningBalanceBatchView, error) {
	batch, err := loadOpeningBalanceBatch(batchID)
	if err != nil {
		return nil, err
	}
	if batch.Status != models.OpeningBalanceDraft {
		return nil, Conflict("This batch is not awaiting posting")
	}

	var totalDebit, totalCredit float64
	for _, line := range batch.Lines {
		if err := requireAccount(line.ResolvedAccountCode); err != nil {
			return nil, err
		}
		switch line.Side {
		case models.SideDebit:
			totalDebit = round2(totalDebit + line.Amount)
		case models.SideCredit:
			totalCredit = round2(totalCredit + line.Amount)
		}
	}
	if totalDebit != totalCredit {
		return nil, Conflict(fmt.Sprintf(
			"The batch no longer balances: debits come to %.2f against credits of %.2f", totalDebit, totalCredit))
	}

	now := time.Now()
	err = DB.Transaction(func(tx *gorm.DB) error {
		for i := range batch.Lines {
			line := &batch.Lines[i]
			txn, err := postOpeningBalanceLine(tx, actor.ID, *batch, *line)
			if err != nil {
				return err
			}
			line.TransactionID = &txn.ID
			if err := tx.Model(&models.OpeningBalanceLine{}).Where("id = ?", line.ID).
				Update("transaction_id", txn.ID).Error; err != nil {
				return err
			}
		}
		return tx.Model(&models.OpeningBalanceBatch{}).Where("id = ?", batch.ID).
			Updates(map[string]any{
				"status":     models.OpeningBalancePosted,
				"checker_id": actor.ID,
				"posted_at":  now,
			}).Error
	})
	if err != nil {
		return nil, err
	}
	batch.Status = models.OpeningBalancePosted
	batch.CheckerID = &actor.ID
	batch.PostedAt = &now

	profile, err := loadClient(DB, batch.ClientID)
	if err != nil {
		return nil, err
	}
	RecordAudit(actor, AuditModuleAccounting, "Posted an opening balance batch", batch.ID,
		fmt.Sprintf("%s — %d lines, %.2f as of %s", clientDisplayName(*profile), len(batch.Lines), totalDebit, batch.AsOfDate))
	return describeOpeningBalanceBatch(*batch, clientDisplayName(*profile)), nil
}

// postOpeningBalanceLine posts one line's own Transaction, debiting or
// crediting its resolved account against the Opening Balance Equity pivot.
func postOpeningBalanceLine(tx *gorm.DB, actorID int64, batch models.OpeningBalanceBatch, line models.OpeningBalanceLine) (*models.Transaction, error) {
	currency := strings.ToUpper(strings.TrimSpace(line.Currency))
	if currency == "" {
		currency = baseCurrency
	}
	fxRate := 1.0
	if currency != baseCurrency {
		rate, err := holdingExchangeRate(currency, batch.AsOfDate)
		if err != nil {
			return nil, err
		}
		fxRate = rate
	}

	debitAccount, creditAccount := line.ResolvedAccountCode, AccOpeningBalanceEquity
	if line.Side == models.SideCredit {
		debitAccount, creditAccount = AccOpeningBalanceEquity, line.ResolvedAccountCode
	}

	narration := strings.TrimSpace(batch.Narration)
	if narration == "" {
		narration = "Opening balance"
	}
	narration = fmt.Sprintf("%s — %s as of %s", narration, line.ResolvedAccountName, batch.AsOfDate)
	if memo := strings.TrimSpace(line.Memo); memo != "" {
		narration += " (" + memo + ")"
	}

	now := time.Now()
	txn := &models.Transaction{
		ID:            uuid.NewString(),
		Reference:     generateReference(models.TxnTypeOpeningBalance),
		TxnType:       models.TxnTypeOpeningBalance,
		TxnDate:       batch.AsOfDate,
		PortfolioID:   batch.PortfolioID,
		ClientID:      &batch.ClientID,
		Currency:      currency,
		Amount:        line.Amount,
		FXRate:        fxRate,
		BaseAmount:    round2(line.Amount * fxRate),
		DebitAccount:  debitAccount,
		CreditAccount: creditAccount,
		Narration:     narration,
		Status:        models.TxnPosted,
		MakerID:       batch.MakerID,
		CheckerID:     &actorID,
		PostedAt:      &now,
		CreatedAt:     now,
	}
	if err := tx.Create(txn).Error; err != nil {
		return nil, err
	}
	if err := writeJournalPair(tx, txn, narration); err != nil {
		return nil, err
	}
	return txn, nil
}

// DeleteOpeningBalanceBatch removes a batch still being prepared — nothing
// has posted, so there is nothing to reverse. A Posted batch is corrected
// with ReverseOpeningBalanceBatch instead, never deleted.
func DeleteOpeningBalanceBatch(actor *models.User, batchID string) error {
	batch, err := loadOpeningBalanceBatch(batchID)
	if err != nil {
		return err
	}
	if batch.Status != models.OpeningBalanceDraft {
		return Conflict("Only a batch still being prepared can be deleted; a posted one is corrected by editing it instead")
	}
	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Where("batch_id = ?", batch.ID).Delete(&models.OpeningBalanceLine{}).Error; err != nil {
			return err
		}
		return tx.Where("id = ?", batch.ID).Delete(&models.OpeningBalanceBatch{}).Error
	})
	if err != nil {
		return err
	}
	RecordAudit(actor, AuditModuleAccounting, "Deleted an opening balance batch", batch.ID, "")
	return nil
}

// UpdateOpeningBalanceBatch corrects a batch in place, Draft or Posted —
// there is no separate reversal step the preparer has to reach for.
//
// A Draft has posted nothing, so its lines are simply replaced. A Posted
// batch's underlying ledger is never rewritten even so: every line that had
// already posted gets its own standing Transaction reversed with a contra
// entry first (reverseTransactionTx — the same mechanism any other posted
// Transaction in this ledger is corrected with), and only then do the
// corrected lines post fresh. The batch itself reads as "what the client
// actually held" once this returns; the superseded postings stay on record
// underneath it, same as everywhere else in this ledger.
func UpdateOpeningBalanceBatch(actor *models.User, batchID string, input CreateOpeningBalanceBatchInput) (*OpeningBalanceBatchView, error) {
	batch, err := loadOpeningBalanceBatch(batchID)
	if err != nil {
		return nil, err
	}

	profile, err := loadClient(DB, input.ClientID)
	if err != nil {
		return nil, err
	}
	if profile.ClientID != batch.ClientID {
		return nil, BadRequest("An opening balance batch cannot be moved to a different client")
	}

	var portfolioID *string
	if id := strings.TrimSpace(input.PortfolioID); id != "" {
		portfolio, err := GetPortfolio(id)
		if err != nil {
			return nil, err
		}
		if portfolio.ClientID != profile.ClientID {
			return nil, BadRequest("That portfolio does not belong to this client")
		}
		portfolioID = &portfolio.ID
	}

	asOf, err := optionalDate(input.AsOfDate)
	if err != nil {
		return nil, err
	}
	if asOf == nil {
		return nil, BadRequest("Give the date these balances are as of")
	}
	if *asOf > time.Now().Format(dateLayout) {
		return nil, BadRequest("The opening balance date cannot be in the future")
	}
	if len(input.Lines) == 0 {
		return nil, BadRequest("An opening balance needs at least one line")
	}

	newLines := make([]models.OpeningBalanceLine, 0, len(input.Lines))
	var totalDebit, totalCredit float64
	for i, lineInput := range input.Lines {
		line, err := buildOpeningBalanceLine(profile.ClientID, lineInput)
		if err != nil {
			return nil, lineError(i, err)
		}
		switch line.Side {
		case models.SideDebit:
			totalDebit = round2(totalDebit + line.Amount)
		case models.SideCredit:
			totalCredit = round2(totalCredit + line.Amount)
		}
		line.ID = uuid.NewString()
		line.BatchID = batch.ID
		line.CreatedAt = time.Now()
		newLines = append(newLines, *line)
	}
	if totalDebit != totalCredit {
		return nil, BadRequest(fmt.Sprintf(
			"The batch does not balance: debits come to %.2f against credits of %.2f", totalDebit, totalCredit))
	}

	wasPosted := batch.Status == models.OpeningBalancePosted
	if wasPosted && !actor.HasPermission(PermAccountingPost) {
		return nil, Forbidden("Editing a posted opening balance requires the " + PermAccountingPost + " permission")
	}
	oldLines := batch.Lines
	batch.PortfolioID = portfolioID
	batch.AsOfDate = *asOf
	batch.Narration = strings.TrimSpace(input.Narration)

	now := time.Now()
	err = DB.Transaction(func(tx *gorm.DB) error {
		if wasPosted {
			for _, old := range oldLines {
				if old.TransactionID == nil {
					continue
				}
				var original models.Transaction
				if err := tx.Where("id = ?", *old.TransactionID).First(&original).Error; err != nil {
					return err
				}
				if original.Status != models.TxnPosted {
					continue // already reversed by an earlier edit
				}
				if _, err := reverseTransactionTx(tx, actor, &original,
					"Superseded by an edit to this opening balance batch"); err != nil {
					return err
				}
			}
		}

		if err := tx.Where("batch_id = ?", batch.ID).Delete(&models.OpeningBalanceLine{}).Error; err != nil {
			return err
		}
		if err := tx.Create(&newLines).Error; err != nil {
			return err
		}

		updates := map[string]any{
			"portfolio_id": batch.PortfolioID,
			"as_of_date":   batch.AsOfDate,
			"narration":    batch.Narration,
		}
		if wasPosted {
			for i := range newLines {
				line := &newLines[i]
				txn, err := postOpeningBalanceLine(tx, actor.ID, *batch, *line)
				if err != nil {
					return err
				}
				line.TransactionID = &txn.ID
				if err := tx.Model(&models.OpeningBalanceLine{}).Where("id = ?", line.ID).
					Update("transaction_id", txn.ID).Error; err != nil {
					return err
				}
			}
			updates["checker_id"] = actor.ID
			updates["posted_at"] = now
		}
		return tx.Model(&models.OpeningBalanceBatch{}).Where("id = ?", batch.ID).Updates(updates).Error
	})
	if err != nil {
		return nil, err
	}
	batch.Lines = newLines
	if wasPosted {
		batch.CheckerID = &actor.ID
		batch.PostedAt = &now
	}

	RecordAudit(actor, AuditModuleAccounting, "Edited an opening balance batch", batch.ID,
		fmt.Sprintf("%s — %d lines, %.2f as of %s", clientDisplayName(*profile), len(newLines), totalDebit, batch.AsOfDate))
	return describeOpeningBalanceBatch(*batch, clientDisplayName(*profile)), nil
}

func loadOpeningBalanceBatch(batchID string) (*models.OpeningBalanceBatch, error) {
	var batch models.OpeningBalanceBatch
	err := DB.Preload("Lines").Where("id = ?", batchID).First(&batch).Error
	if err != nil {
		if err == gorm.ErrRecordNotFound {
			return nil, NotFound("Opening balance batch not found")
		}
		return nil, err
	}
	return &batch, nil
}

func describeOpeningBalanceBatch(batch models.OpeningBalanceBatch, clientName string) *OpeningBalanceBatchView {
	var totalDebit, totalCredit float64
	for _, line := range batch.Lines {
		switch line.Side {
		case models.SideDebit:
			totalDebit = round2(totalDebit + line.Amount)
		case models.SideCredit:
			totalCredit = round2(totalCredit + line.Amount)
		}
	}
	return &OpeningBalanceBatchView{
		OpeningBalanceBatch: batch,
		ClientName:          clientName,
		TotalDebit:          totalDebit,
		TotalCredit:         totalCredit,
		Balanced:            totalDebit == totalCredit,
	}
}
