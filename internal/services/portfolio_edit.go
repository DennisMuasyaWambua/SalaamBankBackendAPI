package services

import (
	"errors"
	"sort"
	"strings"

	"fundmanagementbackend/internal/models"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Editing a portfolio already opened.
//
// A blank field means "keep what is on file", the same convention the client
// edit uses, so a caller sends only what changed. What is never here is the
// state frozen at activation — the KYC score, the risk ratings, who activated
// it and when: those are the record of a decision already made, and editing
// a portfolio is not a way to rewrite that decision.

// PortfolioUpdateInput is what an edit may change.
type PortfolioUpdateInput struct {
	Name            string `json:"name"`
	MandateType     string `json:"mandate_type"`
	CustodianID     string `json:"custodian_id"`
	Custodian       string `json:"custodian"`
	LegacyReference string `json:"legacy_reference"`
	InceptionDate   string `json:"inception_date"`
	// Given as an id rather than left blank-means-keep, since 0 is not a valid
	// manager and so can never be mistaken for "no change".
	ManagerID *int64 `json:"manager_id"`
	FundID    string `json:"fund_id"`

	// Currency and PlacementAmount feed every order and allocation figure, so
	// they may only move while nothing has been placed against them yet — see
	// financialsLocked below. Pointers, since a placement of exactly what is
	// already on file must still count as "no change" rather than a refusal.
	Currency        string   `json:"currency"`
	PlacementAmount *float64 `json:"placement_amount"`

	// Fields to empty, named by their JSON key — the same idiom the client
	// edit uses for the same reason: a blank alone only ever means "leave this
	// alone", so emptying a field has to be said explicitly.
	Clear []string `json:"clear"`
}

// UpdatePortfolio amends a portfolio already opened. The compliance and risk
// state frozen at activation is never touched here; SetPortfolioStatus is the
// only way a portfolio's lifecycle moves, and re-running the gate is the only
// way its risk state does.
func UpdatePortfolio(actor *models.User, portfolioID string, input PortfolioUpdateInput) (*PortfolioSummary, error) {
	portfolio, err := GetPortfolio(portfolioID)
	if err != nil {
		return nil, err
	}

	if name := strings.TrimSpace(input.Name); name != "" {
		portfolio.Name = name
	}
	if mandate := strings.TrimSpace(input.MandateType); mandate != "" {
		portfolio.MandateType = mandate
	}
	if ref := strings.TrimSpace(input.LegacyReference); ref != "" {
		portfolio.LegacyReference = ref
	}
	if input.InceptionDate != "" {
		date, err := optionalDate(input.InceptionDate)
		if err != nil {
			return nil, err
		}
		portfolio.InceptionDate = date
	}
	if input.CustodianID != "" || input.Custodian != "" {
		custodian, err := resolveCustodian(input.CustodianID, input.Custodian)
		if err != nil {
			return nil, err
		}
		if custodian != nil {
			portfolio.CustodianID = &custodian.ID
			portfolio.Custodian = custodian.Name
		}
	}
	if input.ManagerID != nil {
		var manager models.User
		if err := DB.First(&manager, *input.ManagerID).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, BadRequest("Manager not found")
			}
			return nil, err
		}
		portfolio.ManagerID = manager.ID
	}
	if fundID := strings.TrimSpace(input.FundID); fundID != "" {
		var fund models.Fund
		if err := DB.Where("id = ?", fundID).First(&fund).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil, BadRequest("Fund not found")
			}
			return nil, err
		}
		portfolio.FundID = &fund.ID
	}

	if err := applyPortfolioFinancials(portfolio, input); err != nil {
		return nil, err
	}
	if err := applyPortfolioClears(portfolio, input.Clear); err != nil {
		return nil, err
	}

	if err := DB.Omit(clause.Associations).Save(portfolio).Error; err != nil {
		return nil, err
	}
	RecordAudit(actor, AuditModulePortfolios, "Updated portfolio", portfolio.ID, portfolio.Name)
	return GetPortfolioSummary(portfolio.ID)
}

// applyPortfolioFinancials moves the currency and the placement amount, where
// asked and where it is still safe to.
//
// Both feed the allocation and every order raised against the portfolio: the
// allocation's amounts are struck from the placement at the moment it is
// saved, and an order's own figures are keyed against what the portfolio was
// understood to hold. Moving either once something has actually been
// struck from the figure as it then stood would leave that thing answering
// a question that has since changed, with nothing to say it no longer does.
//
// Two separate things can strike that, and both still gate this — neither
// "an order exists" does on its own, which used to be the broader, blunter
// check here. An order carries its own amount; nothing about raising one
// assumes a fixed total for the portfolio it sits in, so an order existing
// is not, by itself, a reason the placement amount can no longer move:
//
//   - An allocation has been saved. Its own lines freeze an absolute amount
//     per asset class, computed from the placement amount at the time (see
//     models.PortfolioAllocation.Amount) — not only the percentage. Moving
//     the total afterwards would leave those frozen amounts answering a
//     split that no longer adds up to it.
//   - The client's own opening cash receipt has posted. That receipt (see
//     recordPortfolioOpeningCashReceipt) put the placement amount, as it
//     stood that day, into the ledger — Dr custody cash, Cr Client Trust
//     Funds. Changing the figure afterwards would leave the portfolio's own
//     record disagreeing with what the books already show was received,
//     exactly the history-rewriting UpdateOrder refuses for the same reason
//     once a placement's own draw-down has posted.
func applyPortfolioFinancials(portfolio *models.Portfolio, input PortfolioUpdateInput) error {
	currency := strings.ToUpper(strings.TrimSpace(input.Currency))
	changingCurrency := currency != "" && currency != portfolio.Currency
	changingPlacement := input.PlacementAmount != nil && *input.PlacementAmount != portfolio.PlacementAmount
	if !changingCurrency && !changingPlacement {
		return nil
	}

	if portfolio.CurrentAllocationVersion > 0 {
		return Conflict("An allocation has been saved against this placement; the currency and " +
			"placement amount are frozen once one has. Save a new allocation instead.")
	}
	receiptPosted, err := portfolioOpeningReceiptPosted(portfolio.ID)
	if err != nil {
		return err
	}
	if receiptPosted {
		return Conflict("The opening cash receipt for this placement has already posted in the " +
			"ledger, so the currency and placement amount it was struck at can no longer move. " +
			"Post a transfer or a withdrawal to correct the balance instead.")
	}

	if changingCurrency {
		portfolio.Currency = currency
	}
	if changingPlacement {
		if *input.PlacementAmount <= 0 {
			return BadRequest("Placement amount must be greater than zero")
		}
		portfolio.PlacementAmount = *input.PlacementAmount
	}
	return nil
}

// portfolioClearers are the fields an edit may empty. Name, currency and the
// placement amount are not among them: a portfolio has to hold some value for
// each of those, so there is no "empty" for them to fall back to.
func portfolioClearers(portfolio *models.Portfolio) map[string]func() {
	return map[string]func(){
		"mandate_type":     func() { portfolio.MandateType = "" },
		"legacy_reference": func() { portfolio.LegacyReference = "" },
		"inception_date":   func() { portfolio.InceptionDate = nil },
		"custodian_id":     func() { portfolio.CustodianID = nil; portfolio.Custodian = "" },
		"fund_id":          func() { portfolio.FundID = nil },
	}
}

func applyPortfolioClears(portfolio *models.Portfolio, keys []string) error {
	if len(keys) == 0 {
		return nil
	}
	clearers := portfolioClearers(portfolio)
	for _, key := range keys {
		clear, ok := clearers[strings.ToLower(strings.TrimSpace(key))]
		if !ok {
			return BadRequest(strings.TrimSpace(key) + " cannot be emptied. " + clearablePortfolioFields(clearers))
		}
		clear()
	}
	return nil
}

func clearablePortfolioFields(clearers map[string]func()) string {
	names := make([]string, 0, len(clearers))
	for key := range clearers {
		names = append(names, key)
	}
	sort.Strings(names)
	return "These can: " + strings.Join(names, ", ") + "."
}

// portfolioOpeningReceiptPosted reports whether a portfolio's own opening
// cash receipt has reached the ledger — matched the same way
// transactionOpeningBalanceLookup reads one back off the one shape
// recordPortfolioOpeningCashReceipt ever posts (TxnTypeReceipt, a
// narration beginning "Opening cash balance for "), so a later, ordinary
// client receipt captured the same way is never mistaken for it.
func portfolioOpeningReceiptPosted(portfolioID string) (bool, error) {
	var count int64
	if err := DB.Model(&models.Transaction{}).
		Where("portfolio_id = ? AND txn_type = ? AND narration LIKE ?",
			portfolioID, models.TxnTypeReceipt, openingBalanceNarrationPrefix+"%").
		Count(&count).Error; err != nil {
		return false, err
	}
	return count > 0, nil
}
