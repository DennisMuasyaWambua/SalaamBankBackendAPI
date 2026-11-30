package services

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"

	"github.com/google/uuid"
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

	// The date an opening balance posted here — whether a first one, for a
	// portfolio that never had one struck, or a correction to one already on
	// file — is struck on. Blank means today. Only read alongside a
	// PlacementAmount change; it does nothing on its own.
	OpeningBalanceDate string `json:"opening_balance_date"`

	// This mandate's own client-share split for a fixed-deposit placement's
	// profit, standing over the asset class's approved default — see
	// scheduleFor in fixed_deposit_profit.go. Nil (the zero value, since this
	// is a pointer) leaves whatever is already on file; clear it by name to
	// fall back to the asset class's own default.
	ManagementFeeClientSharePct *float64 `json:"management_fee_client_share_pct"`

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
	if input.ManagementFeeClientSharePct != nil {
		pct := *input.ManagementFeeClientSharePct
		if pct < 0 || pct > 100 {
			return nil, BadRequest("The client's share must be between 0 and 100 per cent")
		}
		portfolio.ManagementFeeClientSharePct = &pct
	}

	if err := applyPortfolioClears(portfolio, input.Clear); err != nil {
		return nil, err
	}

	err = DB.Transaction(func(tx *gorm.DB) error {
		if err := applyPortfolioFinancials(tx, actor.ID, portfolio, input); err != nil {
			return err
		}
		return tx.Omit(clause.Associations).Save(portfolio).Error
	})
	if err != nil {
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
// Two separate things can strike that:
//
//   - An allocation has been saved. Its own lines freeze an absolute amount
//     per asset class, computed from the placement amount at the time (see
//     models.PortfolioAllocation.Amount) — not only the percentage. Moving
//     the total afterwards would leave those frozen amounts answering a
//     split that no longer adds up to it. Changing currency or placement
//     amount is refused outright once this has happened — there is no
//     correcting entry that fixes lines that no longer sum to the total.
//   - The client's own opening cash receipt has posted. That receipt (see
//     recordPortfolioOpeningCashReceipt) put the placement amount, as it
//     stood that day, into the ledger — Dr custody cash, Cr Client Trust
//     Funds. In practice this usually posts in the very same transaction as
//     the portfolio's own creation — a zero placement, or a portfolio
//     raised before its custodian is settled, posts nothing there and
//     leaves the account with no opening balance at all. Rather than lock
//     the figure out for the life of the portfolio, a placement-amount
//     change here posts straight into the ledger: a first opening receipt
//     if the account never had one (OpeningBalanceDate lets this be struck
//     on the day it should have been, not just today), or, once one has
//     posted, the difference as its own correcting entry (see
//     recordOpeningReceiptCorrection) — never rewriting the original
//     posting, only adding to it, the same way a reversal corrects a
//     mis-posted journal elsewhere in this package. Currency is not
//     corrected this way: a currency change once real cash has posted would
//     need every historical FX conversion redone, not just one entry, so
//     that stays refused.
func applyPortfolioFinancials(tx *gorm.DB, actorID int64, portfolio *models.Portfolio, input PortfolioUpdateInput) error {
	currency := strings.ToUpper(strings.TrimSpace(input.Currency))
	changingCurrency := currency != "" && currency != portfolio.Currency
	changingPlacement := input.PlacementAmount != nil && *input.PlacementAmount != portfolio.PlacementAmount
	if !changingCurrency && !changingPlacement {
		return nil
	}
	if changingPlacement && *input.PlacementAmount <= 0 {
		return BadRequest("Placement amount must be greater than zero")
	}

	if portfolio.CurrentAllocationVersion > 0 {
		return Conflict("An allocation has been saved against this placement; the currency and " +
			"placement amount are frozen once one has. Save a new allocation instead.")
	}

	if changingCurrency {
		receiptPosted, err := portfolioOpeningReceiptPosted(portfolio.ID)
		if err != nil {
			return err
		}
		if receiptPosted {
			return Conflict("The opening cash receipt for this placement has already posted in the " +
				"ledger in its original currency, so the currency it was struck in can no longer " +
				"move. Post a transfer or a withdrawal to correct the balance instead.")
		}
		portfolio.Currency = currency
	}

	if changingPlacement {
		openingDate, err := optionalDate(input.OpeningBalanceDate)
		if err != nil {
			return err
		}
		date := time.Now().Format(dateLayout)
		if openingDate != nil {
			if *openingDate > date {
				return BadRequest("The opening balance date cannot be in the future")
			}
			date = *openingDate
		}

		receiptPosted, err := portfolioOpeningReceiptPosted(portfolio.ID)
		if err != nil {
			return err
		}
		previous := portfolio.PlacementAmount
		portfolio.PlacementAmount = *input.PlacementAmount
		if receiptPosted {
			if err := recordOpeningReceiptCorrection(tx, actorID, portfolio, previous, *input.PlacementAmount, date); err != nil {
				return err
			}
		} else {
			if strings.TrimSpace(portfolio.Custodian) == "" {
				return BadRequest("A custodian must be set before an opening balance can be posted")
			}
			if _, err := recordPortfolioOpeningCashReceipt(tx, actorID, portfolio, portfolio.Custodian, date); err != nil {
				return err
			}
		}
	}
	return nil
}

// recordOpeningReceiptCorrection posts the ledger adjustment for a placement
// amount corrected after its opening cash receipt has already posted — the
// common case, since that receipt posts in the same transaction as the
// portfolio's own creation (see applyPortfolioFinancials). The original
// posting is never rewritten; a second entry for just the difference is
// posted instead — dated today unless the caller gives this correction its
// own as-of date — a top-up receipt if the corrected figure is higher than
// what was first recorded, a correcting withdrawal if it is lower.
func recordOpeningReceiptCorrection(tx *gorm.DB, actorID int64, portfolio *models.Portfolio, previousAmount, correctedAmount float64, date string) error {
	delta := round2(correctedAmount - previousAmount)
	if delta == 0 {
		return nil
	}

	cashAccount, err := cashAccountFor(portfolio.Custodian, portfolio.Currency)
	if err != nil {
		return err
	}
	clientAccount, err := clientFundsAccount(portfolio.ClientID)
	if err != nil {
		return err
	}
	if err := requireAccount(cashAccount); err != nil {
		return err
	}
	if err := requireAccount(clientAccount); err != nil {
		return err
	}

	currency := strings.ToUpper(strings.TrimSpace(portfolio.Currency))
	if currency == "" {
		currency = baseCurrency
	}
	fxRate := 1.0
	if currency != baseCurrency {
		rate, err := holdingExchangeRate(currency, date)
		if err != nil {
			return err
		}
		fxRate = rate
	}

	txnType := models.TxnTypeReceipt
	debitAccount, creditAccount := cashAccount, clientAccount
	amount := delta
	if delta < 0 {
		txnType = models.TxnTypeWithdrawal
		debitAccount, creditAccount = clientAccount, cashAccount
		amount = -delta
	}

	now := time.Now()
	narration := fmt.Sprintf("Correction to the opening cash balance for %s on %s — adjusted from %.2f to %.2f %s",
		portfolio.Name, portfolio.Custodian, previousAmount, correctedAmount, currency)
	txn := &models.Transaction{
		ID:            uuid.NewString(),
		Reference:     generateReference(txnType),
		TxnType:       txnType,
		TxnDate:       date,
		PortfolioID:   &portfolio.ID,
		ClientID:      &portfolio.ClientID,
		Currency:      currency,
		Amount:        amount,
		FXRate:        fxRate,
		BaseAmount:    round2(amount * fxRate),
		DebitAccount:  debitAccount,
		CreditAccount: creditAccount,
		Narration:     narration,
		Status:        models.TxnPosted,
		MakerID:       actorID,
		CheckerID:     &actorID,
		PostedAt:      &now,
		CreatedAt:     now,
	}
	if err := tx.Create(txn).Error; err != nil {
		return err
	}
	return writeJournalPair(tx, txn, narration)
}

// portfolioClearers are the fields an edit may empty. Name, currency and the
// placement amount are not among them: a portfolio has to hold some value for
// each of those, so there is no "empty" for them to fall back to.
func portfolioClearers(portfolio *models.Portfolio) map[string]func() {
	return map[string]func(){
		"mandate_type":                    func() { portfolio.MandateType = "" },
		"legacy_reference":                func() { portfolio.LegacyReference = "" },
		"inception_date":                  func() { portfolio.InceptionDate = nil },
		"custodian_id":                    func() { portfolio.CustodianID = nil; portfolio.Custodian = "" },
		"fund_id":                         func() { portfolio.FundID = nil },
		"management_fee_client_share_pct": func() { portfolio.ManagementFeeClientSharePct = nil },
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
