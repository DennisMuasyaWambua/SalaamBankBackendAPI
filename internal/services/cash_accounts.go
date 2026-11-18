package services

// The register of bank accounts a portfolio's cash moves through.
//
// Conduct of Business regs 28 to 30 require client money to be held in
// segregated trust accounts. Evidencing that needs the accounts to be a
// register rather than an assumption: a cash flow names the account it moved
// through, and the account says whether it is a segregated trust account and
// when it was open.
//
// The account number is never returned by any of these functions. Reading it
// is RevealCashAccountNumber, which is its own permission and writes its own
// audit entry — see the note in models/cash_accounts.go for why that, rather
// than encryption, is the control that actually reduces the exposure here.

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

var cashAccountKinds = map[string]bool{
	models.CashAccountTrust:      true,
	models.CashAccountCustody:    true,
	models.CashAccountSettlement: true,
}

// CashAccountView is one account as a screen sees it: no account number.
type CashAccountView struct {
	models.PortfolioCashAccount
	CustodianName string `json:"custodian_name,omitempty"`
	Open          bool   `json:"open"`
	// How many cash flows name it, so closing one shows what it would touch.
	CashFlows int64 `json:"cash_flows"`
}

// ListPortfolioCashAccounts returns a portfolio's accounts, open first.
func ListPortfolioCashAccounts(portfolioID string) ([]CashAccountView, error) {
	var accounts []models.PortfolioCashAccount
	err := DB.Where("portfolio_id = ?", portfolioID).
		Order(`CASE WHEN closed_on IS NULL THEN 0 ELSE 1 END,
			is_primary DESC, currency, bank_name`).Find(&accounts).Error
	if err != nil {
		return nil, err
	}
	return decorateCashAccounts(accounts)
}

// CashAccountInput is one account as it is added.
type CashAccountInput struct {
	PortfolioID   string `json:"portfolio_id"`
	Currency      string `json:"currency"`
	AccountKind   string `json:"account_kind"`
	BankName      string `json:"bank_name"`
	AccountName   string `json:"account_name"`
	AccountNumber string `json:"account_number"`
	SwiftBICCode  string `json:"swift_bic_code"`
	CustodianID   string `json:"custodian_id"`
	IsPrimary     bool   `json:"is_primary"`
	OpenedOn      string `json:"opened_on"`
	Notes         string `json:"notes"`
}

// CreatePortfolioCashAccount adds an account to the register.
//
// A trust account is required to be segregated: the kind and the flag saying
// so cannot disagree, because the flag is what regs 28 to 30 are evidenced
// against and an unsegregated trust account is a contradiction rather than a
// configuration.
func CreatePortfolioCashAccount(actor *models.User, input CashAccountInput) (*CashAccountView, error) {
	portfolio, err := getPortfolioRow(strings.TrimSpace(input.PortfolioID))
	if err != nil {
		return nil, err
	}

	currency := strings.ToUpper(strings.TrimSpace(input.Currency))
	if currency == "" {
		currency = strings.ToUpper(strings.TrimSpace(portfolio.Currency))
	}
	if len(currency) != 3 {
		return nil, BadRequest("The currency must be a three-letter ISO code")
	}

	kind := strings.ToUpper(strings.TrimSpace(input.AccountKind))
	if kind == "" {
		kind = models.CashAccountTrust
	}
	if !cashAccountKinds[kind] {
		return nil, BadRequest("An account is TRUST, CUSTODY or SETTLEMENT")
	}

	bankName := strings.TrimSpace(input.BankName)
	if bankName == "" {
		return nil, BadRequest("Name the bank the account is held with")
	}
	accountName := strings.TrimSpace(input.AccountName)
	if accountName == "" {
		return nil, BadRequest("Give the name the account is held in")
	}
	number := strings.TrimSpace(input.AccountNumber)
	if len(number) < 4 {
		return nil, BadRequest("The account number is required")
	}

	openedOn, err := requireDate(input.OpenedOn, "opened_on")
	if err != nil {
		return nil, err
	}

	var custodianID *string
	if stated := strings.TrimSpace(input.CustodianID); stated != "" {
		custodian, err := getCustodian(stated)
		if err != nil {
			return nil, err
		}
		if !custodian.Active {
			return nil, BadRequest(custodian.Name + " is deactivated")
		}
		custodianID = &custodian.ID
	}

	// The same number twice on one portfolio is a duplicate, not a second
	// account: reconciliation matches on it.
	var clash models.PortfolioCashAccount
	err = DB.Where("portfolio_id = ? AND account_number = ?", portfolio.ID, number).
		First(&clash).Error
	if err == nil {
		return nil, Conflict("That account number is already on this portfolio's register")
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}

	account := models.PortfolioCashAccount{
		ID:            uuid.NewString(),
		PortfolioID:   portfolio.ID,
		Currency:      currency,
		AccountKind:   kind,
		BankName:      bankName,
		AccountName:   accountName,
		AccountNumber: number,
		Last4:         number[len(number)-4:],
		SwiftBICCode:  strings.ToUpper(strings.TrimSpace(input.SwiftBICCode)),
		CustodianID:   custodianID,
		// Regs 28 to 30: a trust account is segregated by definition.
		IsSegregatedTrust: kind == models.CashAccountTrust,
		OpenedOn:          openedOn,
		Notes:             strings.TrimSpace(input.Notes),
		CreatedByUserID:   actor.ID,
	}

	err = DB.Transaction(func(tx *gorm.DB) error {
		// The first account for a portfolio and currency is the primary one
		// whether or not anybody asked: a cash flow has to default somewhere,
		// and a register with no primary makes every movement a choice.
		var existing int64
		if err := tx.Model(&models.PortfolioCashAccount{}).
			Where("portfolio_id = ? AND currency = ? AND closed_on IS NULL",
				portfolio.ID, currency).Count(&existing).Error; err != nil {
			return err
		}
		account.IsPrimary = input.IsPrimary || existing == 0

		if account.IsPrimary {
			if err := demoteOtherPrimaries(tx, portfolio.ID, currency, account.ID); err != nil {
				return err
			}
		}
		return tx.Create(&account).Error
	})
	if err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModulePortfolios, "Added a portfolio cash account",
		portfolio.Name, fmt.Sprintf("%s %s at %s ending %s, open from %s",
			kind, currency, bankName, account.Last4, openedOn))
	return describeCashAccount(account)
}

// UpdateCashAccountInput carries only what is changing.
type UpdateCashAccountInput struct {
	BankName     *string `json:"bank_name"`
	AccountName  *string `json:"account_name"`
	SwiftBICCode *string `json:"swift_bic_code"`
	CustodianID  *string `json:"custodian_id"`
	Notes        *string `json:"notes"`
	IsPrimary    *bool   `json:"is_primary"`
	// Closing the account. Dated rather than a flag, because a cash flow is
	// checked against whether the account was open on its own value date.
	ClosedOn *string `json:"closed_on"`
}

// UpdatePortfolioCashAccount amends the register.
//
// The account number is not amendable. A number typed wrong is a different
// account: it is closed and the right one added, so the cash flows that named
// the wrong one still point at what they were actually told at the time.
func UpdatePortfolioCashAccount(actor *models.User, accountID string, input UpdateCashAccountInput) (*CashAccountView, error) {
	account, err := getCashAccount(accountID)
	if err != nil {
		return nil, err
	}

	updates := map[string]any{"updated_at": time.Now()}
	changes := []string{}

	if input.BankName != nil {
		name := strings.TrimSpace(*input.BankName)
		if name == "" {
			return nil, BadRequest("Name the bank the account is held with")
		}
		updates["bank_name"] = name
		changes = append(changes, "bank "+account.BankName+" → "+name)
	}
	if input.AccountName != nil {
		updates["account_name"] = strings.TrimSpace(*input.AccountName)
	}
	if input.SwiftBICCode != nil {
		updates["swift_bic_code"] = strings.ToUpper(strings.TrimSpace(*input.SwiftBICCode))
	}
	if input.Notes != nil {
		updates["notes"] = strings.TrimSpace(*input.Notes)
	}
	if input.CustodianID != nil {
		if stated := strings.TrimSpace(*input.CustodianID); stated == "" {
			updates["custodian_id"] = nil
		} else {
			custodian, err := getCustodian(stated)
			if err != nil {
				return nil, err
			}
			updates["custodian_id"] = custodian.ID
			changes = append(changes, "custodian set to "+custodian.Name)
		}
	}

	closing := false
	if input.ClosedOn != nil {
		if strings.TrimSpace(*input.ClosedOn) == "" {
			updates["closed_on"] = nil
			changes = append(changes, "reopened")
		} else {
			closedOn, err := requireDate(*input.ClosedOn, "closed_on")
			if err != nil {
				return nil, err
			}
			if closedOn < dateOnlyString(account.OpenedOn) {
				return nil, BadRequest("An account cannot close before it opened")
			}
			updates["closed_on"] = closedOn
			closing = true
			changes = append(changes, "closed on "+closedOn)
		}
	}

	err = DB.Transaction(func(tx *gorm.DB) error {
		// A closed account cannot be the primary one: the next movement would
		// default to an account the money cannot go through.
		if closing {
			updates["is_primary"] = false
		} else if input.IsPrimary != nil && *input.IsPrimary {
			if err := demoteOtherPrimaries(tx, account.PortfolioID, account.Currency, account.ID); err != nil {
				return err
			}
			updates["is_primary"] = true
			changes = append(changes, "made the primary account")
		}
		return tx.Model(&models.PortfolioCashAccount{}).
			Where("id = ?", account.ID).Updates(updates).Error
	})
	if err != nil {
		return nil, err
	}

	updated, err := getCashAccount(accountID)
	if err != nil {
		return nil, err
	}
	if len(changes) > 0 {
		RecordAudit(actor, AuditModulePortfolios, "Updated a portfolio cash account",
			updated.BankName+" ending "+updated.Last4, strings.Join(changes, "; "))
	}
	return describeCashAccount(*updated)
}

// RevealCashAccountNumber returns the full number, once, to somebody who
// holds the right to see it — and says so in the audit trail.
//
// This is the control that stands in for encryption at rest, and it is the
// one that matches the actual risk: the exposure in a column like this is
// almost always somebody reading a list they should not have, not somebody
// reading the disk. Every read is attributable.
func RevealCashAccountNumber(actor *models.User, accountID string) (string, error) {
	account, err := getCashAccount(accountID)
	if err != nil {
		return "", err
	}

	portfolioName := account.PortfolioID
	if portfolio, err := getPortfolioRow(account.PortfolioID); err == nil {
		portfolioName = portfolio.Name
	}
	RecordAudit(actor, AuditModulePortfolios, "Read a cash account number in full",
		account.BankName+" ending "+account.Last4,
		"On "+portfolioName+"; "+account.AccountKind+" "+account.Currency)
	return account.AccountNumber, nil
}

/* ---- Resolution for a cash flow ---------------------------------------- */

// resolveTrustAccount is the check a client cash flow runs.
//
// Four conditions, each of which has been a real failure somewhere: the
// account belongs to this portfolio, it is a segregated trust account, it was
// open on the value date, and it is in the currency of the money. Without
// them the register exists but evidences nothing — naming an account proves
// segregation only if the account actually is one.
func resolveTrustAccount(portfolioID, currency, valueDate, accountID string) (*models.PortfolioCashAccount, error) {
	currency = strings.ToUpper(strings.TrimSpace(currency))
	accountID = strings.TrimSpace(accountID)

	if accountID == "" {
		// Fall back to the portfolio's primary account for that currency,
		// which is the ordinary case: one trust account per currency.
		var primary models.PortfolioCashAccount
		err := DB.Where(`portfolio_id = ? AND currency = ? AND account_kind = ?
			AND is_primary = ? AND closed_on IS NULL`,
			portfolioID, currency, models.CashAccountTrust, true).First(&primary).Error
		if err == nil {
			if !primary.OpenOn(valueDate) {
				return nil, Conflict(fmt.Sprintf(
					"The primary %s trust account was not open on %s", currency, valueDate))
			}
			return &primary, nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, err
		}
		return nil, Conflict(fmt.Sprintf(
			"This portfolio has no open %s trust account on its register. "+
				"Add one before recording money in that currency — Conduct of Business regs 28 to 30.",
			currency))
	}

	account, err := getCashAccount(accountID)
	if err != nil {
		return nil, err
	}
	if account.PortfolioID != portfolioID {
		return nil, BadRequest("That cash account belongs to a different portfolio")
	}
	if account.AccountKind != models.CashAccountTrust || !account.IsSegregatedTrust {
		return nil, Conflict(
			"Client money moves through a segregated trust account, and that account is not one")
	}
	if account.Currency != currency {
		return nil, BadRequest(fmt.Sprintf(
			"That account is in %s and the money is in %s", account.Currency, currency))
	}
	if !account.OpenOn(valueDate) {
		return nil, Conflict(fmt.Sprintf(
			"That account was not open on %s", valueDate))
	}
	return account, nil
}

/* ---- internals -------------------------------------------------------- */

func getCashAccount(accountID string) (*models.PortfolioCashAccount, error) {
	if strings.TrimSpace(accountID) == "" {
		return nil, BadRequest("Name the cash account")
	}
	var account models.PortfolioCashAccount
	if err := DB.Where("id = ?", accountID).First(&account).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("Cash account not found")
		}
		return nil, err
	}
	return &account, nil
}

func demoteOtherPrimaries(tx *gorm.DB, portfolioID, currency, keepID string) error {
	return tx.Model(&models.PortfolioCashAccount{}).
		Where("portfolio_id = ? AND currency = ? AND id <> ?", portfolioID, currency, keepID).
		Update("is_primary", false).Error
}

func describeCashAccount(account models.PortfolioCashAccount) (*CashAccountView, error) {
	views, err := decorateCashAccounts([]models.PortfolioCashAccount{account})
	if err != nil {
		return nil, err
	}
	if len(views) == 0 {
		return nil, NotFound("Cash account not found")
	}
	return &views[0], nil
}

func decorateCashAccounts(accounts []models.PortfolioCashAccount) ([]CashAccountView, error) {
	views := make([]CashAccountView, 0, len(accounts))
	today := time.Now().Format(dateLayout)

	for _, account := range accounts {
		view := CashAccountView{
			PortfolioCashAccount: account,
			Open:                 account.OpenOn(today),
		}
		if account.CustodianID != nil {
			if custodian, err := getCustodian(*account.CustodianID); err == nil {
				view.CustodianName = custodian.Name
			}
		}
		DB.Model(&models.ClientCashFlow{}).
			Where("cash_account_id = ?", account.ID).Count(&view.CashFlows)
		views = append(views, view)
	}
	return views, nil
}

func dateOnlyString(value string) string {
	if len(value) >= 10 {
		return value[:10]
	}
	return value
}
