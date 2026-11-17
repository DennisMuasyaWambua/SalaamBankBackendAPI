package services

import (
	"errors"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// ListCustodians returns the register, active custodians first, each with the
// number of portfolios that name it so the screen can show what deactivating
// one would touch.
func ListCustodians() ([]CustodianSummary, error) {
	var custodians []models.Custodian
	if err := DB.Order("active DESC, name").Find(&custodians).Error; err != nil {
		return nil, err
	}
	if len(custodians) == 0 {
		return []CustodianSummary{}, nil
	}

	type count struct {
		CustodianID string
		Portfolios  int64
	}
	var counts []count
	err := DB.Model(&models.Portfolio{}).
		Select("custodian_id, count(*) AS portfolios").
		Where("custodian_id IS NOT NULL").
		Group("custodian_id").Scan(&counts).Error
	if err != nil {
		return nil, err
	}
	portfoliosByCustodian := make(map[string]int64, len(counts))
	for _, c := range counts {
		portfoliosByCustodian[c.CustodianID] = c.Portfolios
	}

	summaries := make([]CustodianSummary, 0, len(custodians))
	for _, custodian := range custodians {
		summaries = append(summaries, CustodianSummary{
			Custodian:  custodian,
			Portfolios: portfoliosByCustodian[custodian.ID],
		})
	}
	return summaries, nil
}

type CustodianSummary struct {
	models.Custodian
	Portfolios int64 `json:"portfolios"`
}

type CustodianInput struct {
	Name         string `json:"name"`
	ContactName  string `json:"contact_name"`
	ContactEmail string `json:"contact_email"`
	ContactPhone string `json:"contact_phone"`
	Notes        string `json:"notes"`
}

// CreateCustodian adds an institution to the register. Names are unique,
// compared case-insensitively, because reconciliation matches on them.
func CreateCustodian(actor *models.User, input CustodianInput) (*models.Custodian, error) {
	name := strings.TrimSpace(input.Name)
	if name == "" {
		return nil, BadRequest("Custodian name is required")
	}
	if len(name) > 150 {
		return nil, BadRequest("Custodian name must be 150 characters or fewer")
	}

	var existing models.Custodian
	err := DB.Where("lower(name) = lower(?)", name).First(&existing).Error
	if err == nil {
		return nil, Conflict("A custodian named " + existing.Name + " already exists")
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}

	now := time.Now()
	custodian := models.Custodian{
		ID:           uuid.NewString(),
		Name:         name,
		ContactName:  strings.TrimSpace(input.ContactName),
		ContactEmail: NormalizeEmail(input.ContactEmail),
		ContactPhone: strings.TrimSpace(input.ContactPhone),
		Notes:        strings.TrimSpace(input.Notes),
		Active:       true,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	if err := DB.Create(&custodian).Error; err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModulePortfolios, "Added custodian", custodian.Name, "")
	return &custodian, nil
}

// UpdateCustodianInput carries only the fields being changed; a nil pointer
// leaves the current value alone.
type UpdateCustodianInput struct {
	Name         *string `json:"name"`
	ContactName  *string `json:"contact_name"`
	ContactEmail *string `json:"contact_email"`
	ContactPhone *string `json:"contact_phone"`
	Notes        *string `json:"notes"`
	Active       *bool   `json:"active"`
}

// UpdateCustodian edits the register entry. A renamed custodian is renamed on
// every portfolio that carries it and on every order whose own counterparty
// names it — a fixed-deposit placement records who it was placed with as
// free text at capture time, not a link to the register, so it only follows
// a rename when the text actually matches. Deactivating hides it from new
// portfolios; existing ones keep it.
func UpdateCustodian(actor *models.User, custodianID string, input UpdateCustodianInput) (*models.Custodian, error) {
	custodian, err := getCustodian(custodianID)
	if err != nil {
		return nil, err
	}

	updates := map[string]any{"updated_at": time.Now()}
	var changes []string

	if input.Name != nil {
		name := strings.TrimSpace(*input.Name)
		if name == "" {
			return nil, BadRequest("Custodian name is required")
		}
		if len(name) > 150 {
			return nil, BadRequest("Custodian name must be 150 characters or fewer")
		}
		if !strings.EqualFold(name, custodian.Name) {
			var clash models.Custodian
			err := DB.Where("lower(name) = lower(?) AND id <> ?", name, custodian.ID).First(&clash).Error
			if err == nil {
				return nil, Conflict("A custodian named " + clash.Name + " already exists")
			}
			if !errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, err
			}
		}
		if name != custodian.Name {
			updates["name"] = name
			changes = append(changes, "renamed from "+custodian.Name+" to "+name)
		}
	}
	if input.ContactName != nil {
		updates["contact_name"] = strings.TrimSpace(*input.ContactName)
	}
	if input.ContactEmail != nil {
		updates["contact_email"] = NormalizeEmail(*input.ContactEmail)
	}
	if input.ContactPhone != nil {
		updates["contact_phone"] = strings.TrimSpace(*input.ContactPhone)
	}
	if input.Notes != nil {
		updates["notes"] = strings.TrimSpace(*input.Notes)
	}
	if input.Active != nil && *input.Active != custodian.Active {
		updates["active"] = *input.Active
		if *input.Active {
			changes = append(changes, "reactivated")
		} else {
			changes = append(changes, "deactivated")
		}
	}

	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Model(&models.Custodian{ID: custodian.ID}).Updates(updates).Error; err != nil {
			return err
		}
		if name, renamed := updates["name"]; renamed {
			if err := tx.Model(&models.Portfolio{}).
				Where("custodian_id = ?", custodian.ID).
				Update("custodian", name).Error; err != nil {
				return err
			}
			return tx.Model(&models.Order{}).
				Where("lower(counterparty) = lower(?)", custodian.Name).
				Update("counterparty", name).Error
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	updated, err := getCustodian(custodianID)
	if err != nil {
		return nil, err
	}
	if len(changes) > 0 {
		RecordAudit(actor, AuditModulePortfolios, "Updated custodian", updated.Name, strings.Join(changes, "; "))
	}
	return updated, nil
}

func getCustodian(custodianID string) (*models.Custodian, error) {
	var custodian models.Custodian
	if err := DB.Where("id = ?", custodianID).First(&custodian).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("Custodian not found")
		}
		return nil, err
	}
	return &custodian, nil
}

// resolveCustodian turns what a portfolio request names — an id, or a name for
// callers that predate the register — into a register entry. Nothing named
// means no custodian, which is allowed; a name the register does not hold is
// refused so the register stays the single list.
func resolveCustodian(custodianID, name string) (*models.Custodian, error) {
	custodianID = strings.TrimSpace(custodianID)
	name = strings.TrimSpace(name)

	if custodianID != "" {
		custodian, err := getCustodian(custodianID)
		if err != nil {
			return nil, err
		}
		if !custodian.Active {
			return nil, BadRequest(custodian.Name + " is deactivated and cannot take new portfolios")
		}
		return custodian, nil
	}
	if name == "" {
		return nil, nil
	}

	var custodian models.Custodian
	err := DB.Where("lower(name) = lower(?)", name).First(&custodian).Error
	if err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, BadRequest("Custodian " + name + " is not in the register. Add it under Funds / Portfolios first.")
		}
		return nil, err
	}
	if !custodian.Active {
		return nil, BadRequest(custodian.Name + " is deactivated and cannot take new portfolios")
	}
	return &custodian, nil
}

// ResolveCustodyCashAccount answers, ahead of any posting, which cash
// account a placement in this custodian and currency would actually land
// in or draw down from — the same lookup recordPortfolioOpeningCashReceipt
// and every order's own draw-down already resolve silently via
// cashAccountFor. Surfacing it here is what lets the portfolio edit dialog
// show where a placement amount is actually held before anyone changes it,
// rather than only after the fact when a correction is already needed.
func ResolveCustodyCashAccount(custodianID, custodianName, currency string) (*models.LedgerAccount, error) {
	custodian, err := resolveCustodian(custodianID, custodianName)
	if err != nil {
		return nil, err
	}
	if custodian == nil {
		return nil, BadRequest("Choose a custodian first")
	}

	code, err := cashAccountFor(custodian.Name, currency)
	if err != nil {
		return nil, err
	}

	var account models.LedgerAccount
	if err := DB.Where("code = ?", code).First(&account).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, NotFound("Account " + code + " is not in the chart of accounts")
		}
		return nil, err
	}
	return &account, nil
}

// CustodyCashAccountOption is one account ResolveCustodyCashAccount could
// ever resolve to — the inverse of cashAccountFor, listed out so a caller
// can offer a direct choice among them rather than only the one currency
// and custodian combination implies.
type CustodyCashAccountOption struct {
	Code           string `json:"code"`
	Name           string `json:"name"`
	Currency       string `json:"currency"`
	CustodianLabel string `json:"custodian_label"`
}

// ListCustodyCashAccounts is every account cashAccountFor is wired to
// produce, each with the custodian name and currency that resolves to it
// — so a picker can offer the account directly while staying exactly the
// pairing the ledger already posts against, never a value the rest of the
// system would resolve differently.
func ListCustodyCashAccounts() ([]CustodyCashAccountOption, error) {
	// The accounts' own Currency column reads "MULTI" — chart-wide
	// accounts never carry one currency — so which of these is USD or KES
	// is read off cashAccountFor's own split instead, the one place it is
	// actually decided.
	currencyOf := map[string]string{
		AccCashAbsaUSD: "USD", AccCashBOAUSD: "USD",
		AccCashAbsaKES: "KES", AccCashBOAKES: "KES",
	}
	codes := []string{AccCashAbsaUSD, AccCashAbsaKES, AccCashBOAUSD, AccCashBOAKES}
	var accounts []models.LedgerAccount
	if err := DB.Where("code IN ?", codes).Order("code").Find(&accounts).Error; err != nil {
		return nil, err
	}
	byCode := make(map[string]models.LedgerAccount, len(accounts))
	for _, account := range accounts {
		byCode[account.Code] = account
	}

	options := make([]CustodyCashAccountOption, 0, len(codes))
	for _, code := range codes {
		account, known := byCode[code]
		if !known {
			continue
		}
		options = append(options, CustodyCashAccountOption{
			Code:           account.Code,
			Name:           account.Name,
			Currency:       currencyOf[code],
			CustodianLabel: custodianBankLabel(code),
		})
	}
	return options, nil
}
