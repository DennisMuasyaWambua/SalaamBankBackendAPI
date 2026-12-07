package services

import (
	"fmt"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// TransactionCorrectionInput is what a correction may change about a posted
// transaction. A blank field keeps what the original carried.
type TransactionCorrectionInput struct {
	Amount    *float64 `json:"amount"`
	TxnDate   string   `json:"txn_date"`
	Narration string   `json:"narration"`
	// Redirects whichever side of the posting is a custody cash account
	// onto a different account in the chart — any postable account, not
	// only the four custody cash ones. The asset, income or client-funds
	// side a posting also carries is never touched this way: redirecting
	// is only ever offered for whichever side was already custody cash,
	// never the other. Blank keeps the original's own accounts. Ignored
	// once Breakdown is given — a breakdown is several such redirects at
	// once, not one.
	CashAccount string `json:"cash_account"`
	// Splits the corrected amount across several accounts instead of
	// moving it onto just one — the custody side posts once per line,
	// each its own balanced entry against the line's own account, and the
	// lines must add up to the corrected amount exactly. The fixed side
	// (whichever is not custody cash) is unchanged on every line.
	Breakdown []TransactionCorrectionBreakdownLine `json:"breakdown"`
	Reason    string                               `json:"reason"`
}

// TransactionCorrectionBreakdownLine is one of a correction's breakdown —
// a single balanced posting the custody side of the correction splits
// into. Side is which side this line's own account sits on ("debit" or
// "credit"); the fixed (non-custody) account takes the opposite side for
// that one line. Blank defaults to whichever side the custody account
// itself originally held, so an untouched line behaves exactly as a
// plain redirect would.
type TransactionCorrectionBreakdownLine struct {
	Account string  `json:"account"`
	Side    string  `json:"side"`
	Amount  float64 `json:"amount"`
}

// isCustodyCashAccount reports whether code is one of the four accounts
// cashAccountFor ever resolves to — the only accounts a correction may
// redirect a posting's cash leg onto, the same set ResolveCustodyCashAccount
// and ListCustodyCashAccounts already offer as a picker.
func isCustodyCashAccount(code string) bool {
	switch code {
	case AccCashAbsaUSD, AccCashAbsaKES, AccCashBOAUSD, AccCashBOAKES:
		return true
	default:
		return false
	}
}

// CorrectedTransactionResult is the reversal that backs the mistake out,
// and whatever replaces it — a single pending replacement ordinarily, or
// one per breakdown line once a breakdown is given.
type CorrectedTransactionResult struct {
	Reversal     *models.Transaction   `json:"reversal"`
	Replacement  *models.Transaction   `json:"replacement,omitempty"`
	Replacements []*models.Transaction `json:"replacements,omitempty"`
}

// CorrectTransaction is the one-click version of what fixing a posted
// figure has always taken under the hood: reverse the original with a
// linked contra entry (see reverseTransactionTx), then capture its
// replacement at the corrected amount, date, or narration — same accounts,
// same portfolio, same everything else that was not asked to change — left
// PENDING for a checker other than this actor to post, the same separation
// CreateTransaction/PostTransaction already enforce on an ordinary capture.
// Nothing here edits a posted row in place; it only collapses the several
// separate calls that used to take into one.
func CorrectTransaction(actor *models.User, transactionID string, input TransactionCorrectionInput) (*CorrectedTransactionResult, error) {
	original, err := loadTransaction(transactionID)
	if err != nil {
		return nil, err
	}

	amount := original.Amount
	if input.Amount != nil {
		if *input.Amount <= 0 {
			return nil, BadRequest("Amount must be greater than zero")
		}
		amount = *input.Amount
	}

	txnDate := original.TxnDate
	if strings.TrimSpace(input.TxnDate) != "" {
		txnDate, err = requiredDate(input.TxnDate)
		if err != nil {
			return nil, err
		}
	}

	narration := strings.TrimSpace(input.Narration)
	if narration == "" {
		narration = original.Narration
	}

	// Which side is the custody leg a breakdown or a single redirect may
	// move — never the asset, income or client-funds side a posting also
	// carries. Resolved once, up front, since both paths below need it.
	fixedIsDebit := isCustodyCashAccount(original.CreditAccount) && !isCustodyCashAccount(original.DebitAccount)
	fixedIsCredit := isCustodyCashAccount(original.DebitAccount) && !isCustodyCashAccount(original.CreditAccount)

	if len(input.Breakdown) > 0 {
		if !fixedIsDebit && !fixedIsCredit {
			return nil, BadRequest("This posting does not touch a custody cash account")
		}
		fixedAccount := original.CreditAccount
		fixedSide := "credit"
		if fixedIsDebit {
			fixedAccount = original.DebitAccount
			fixedSide = "debit"
		}
		// The side the custody account itself originally held — what an
		// untouched line (one that does not say) keeps behaving as.
		custodyDefaultSide := "credit"
		if fixedSide == "credit" {
			custodyDefaultSide = "debit"
		}

		type resolvedLine struct {
			account string
			side    string
			amount  float64
		}
		resolved := make([]resolvedLine, 0, len(input.Breakdown))
		var totalDebit, totalCredit float64
		for _, line := range input.Breakdown {
			code := strings.TrimSpace(line.Account)
			if code == "" || line.Amount <= 0 {
				return nil, BadRequest("Every breakdown line needs an account and a positive amount")
			}
			if err := requireAccount(code); err != nil {
				return nil, err
			}
			side := strings.ToLower(strings.TrimSpace(line.Side))
			if side == "" {
				side = custodyDefaultSide
			}
			if side != "debit" && side != "credit" {
				return nil, BadRequest("Each breakdown line must be marked debit or credit")
			}
			resolved = append(resolved, resolvedLine{account: code, side: side, amount: round2(line.Amount)})
			if side == "debit" {
				totalDebit = round2(totalDebit + line.Amount)
			} else {
				totalCredit = round2(totalCredit + line.Amount)
			}
		}
		// The fixed account's own line joins the same two totals, on the
		// side it has always held — the breakdown only ever redistributes
		// what sits opposite it, never the fixed account's own side.
		if fixedSide == "debit" {
			totalDebit = round2(totalDebit + amount)
		} else {
			totalCredit = round2(totalCredit + amount)
		}
		if totalDebit != totalCredit {
			return nil, BadRequest(fmt.Sprintf(
				"The breakdown does not balance — total debit %s, total credit %s",
				plainAmount(totalDebit), plainAmount(totalCredit)))
		}

		reason := strings.TrimSpace(input.Reason)
		if reason == "" {
			reason = "Correcting " + original.Reference
		}

		var result CorrectedTransactionResult
		err = DB.Transaction(func(tx *gorm.DB) error {
			reversal, err := reverseJournalTx(tx, actor.ID, original, reason, "", false)
			if err != nil {
				return err
			}
			result.Reversal = reversal

			for _, line := range resolved {
				now := time.Now()
				replacement := &models.Transaction{
					ID:                 uuid.NewString(),
					Reference:          "COR-" + original.Reference,
					TxnType:            original.TxnType,
					TxnDate:            txnDate,
					PortfolioID:        original.PortfolioID,
					ClientID:           original.ClientID,
					OrderID:            original.OrderID,
					CounterPortfolioID: original.CounterPortfolioID,
					Currency:           original.Currency,
					Amount:             line.amount,
					FXRate:             original.FXRate,
					BaseAmount:         round2(line.amount * original.FXRate),
					Narration:          narration,
					Status:             models.TxnPending,
					MakerID:            actor.ID,
					CreatedAt:          now,
				}
				if line.side == "debit" {
					replacement.DebitAccount = line.account
					replacement.CreditAccount = fixedAccount
				} else {
					replacement.DebitAccount = fixedAccount
					replacement.CreditAccount = line.account
				}
				replacement.Source = original.Source
				if err := captureSinglePairTx(tx, actor.ID, replacement); err != nil {
					return err
				}
				result.Replacements = append(result.Replacements, replacement)
			}
			return nil
		})
		if err != nil {
			return nil, err
		}

		RecordAudit(actor, AuditModuleAccounting, "Corrected transaction", original.Reference,
			fmt.Sprintf("Reversed and replaced with %d line(s) totalling %s %s, through maker-checker",
				len(result.Replacements), original.Currency, plainAmount(amount)))
		return &result, nil
	}

	debitAccount, creditAccount := original.DebitAccount, original.CreditAccount
	if cashAccount := strings.TrimSpace(input.CashAccount); cashAccount != "" {
		if err := requireAccount(cashAccount); err != nil {
			return nil, err
		}
		switch {
		case isCustodyCashAccount(original.DebitAccount):
			debitAccount = cashAccount
		case isCustodyCashAccount(original.CreditAccount):
			creditAccount = cashAccount
		default:
			return nil, BadRequest("This posting does not touch a custody cash account")
		}
	}

	if amount == original.Amount && txnDate == original.TxnDate && narration == original.Narration &&
		debitAccount == original.DebitAccount && creditAccount == original.CreditAccount {
		return nil, BadRequest("Nothing about this transaction has changed")
	}

	reason := strings.TrimSpace(input.Reason)
	if reason == "" {
		reason = "Correcting " + original.Reference
	}

	var result CorrectedTransactionResult
	err = DB.Transaction(func(tx *gorm.DB) error {
		reversal, err := reverseJournalTx(tx, actor.ID, original, reason, "", false)
		if err != nil {
			return err
		}
		result.Reversal = reversal

		now := time.Now()
		replacement := &models.Transaction{
			ID:                 uuid.NewString(),
			Reference:          "COR-" + original.Reference,
			TxnType:            original.TxnType,
			TxnDate:            txnDate,
			PortfolioID:        original.PortfolioID,
			ClientID:           original.ClientID,
			OrderID:            original.OrderID,
			CounterPortfolioID: original.CounterPortfolioID,
			Currency:           original.Currency,
			Amount:             amount,
			FXRate:             original.FXRate,
			BaseAmount:         round2(amount * original.FXRate),
			DebitAccount:       debitAccount,
			CreditAccount:      creditAccount,
			Narration:          narration,
			Status:             models.TxnPending,
			MakerID:            actor.ID,
			CreatedAt:          now,
		}
		replacement.Source = original.Source
		if err := captureSinglePairTx(tx, actor.ID, replacement); err != nil {
			return err
		}
		result.Replacement = replacement
		return nil
	})
	if err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleAccounting, "Corrected transaction", original.Reference,
		fmt.Sprintf("Reversed and replaced with %s %s, through maker-checker",
			result.Replacement.Currency, plainAmount(result.Replacement.Amount)))
	return &result, nil
}

// CorrectProfitReceivedDate fixes only the date a profit receipt was posted
// under — when the custodian's or the borrower's money is said to have
// landed, never its amount or accounts. Unlike CorrectTransaction, this
// carries no permission gate of its own: any signed-in user may call it, by
// deliberate choice, not only whoever holds Finance's own posting
// permission (see CorrectProfitReceivedDateHandler). Restricted to
// PROFIT_RECEIVED postings alone, so this open door can never be used to
// redate anything else in the ledger.
//
// Still reuses CorrectTransaction's own reverse-then-replace machinery —
// nothing here edits a posted row in place — and while maker-checker is off
// (the default) that replacement posts immediately, in the same call.
func CorrectProfitReceivedDate(actor *models.User, transactionID, newDate, reason string) (*CorrectedTransactionResult, error) {
	original, err := loadTransaction(transactionID)
	if err != nil {
		return nil, err
	}
	if original.TxnType != models.TxnTypeProfitReceived {
		return nil, BadRequest("Only a profit-received posting's own date can be corrected here")
	}
	return CorrectTransaction(actor, transactionID, TransactionCorrectionInput{
		TxnDate: newDate,
		Reason:  reason,
	})
}

// ProfitReceivedTransaction is the slim, order-scoped view a date-only
// correction is offered against — just enough to show which receipt is
// which and let one be picked, never the whole ledger row.
type ProfitReceivedTransaction struct {
	ID        string  `json:"id"`
	TxnDate   string  `json:"txn_date"`
	Amount    float64 `json:"amount"`
	Currency  string  `json:"currency"`
	Narration string  `json:"narration"`
}

// ListProfitReceivedTransactions is every still-posted profit receipt
// against one order, newest first — what CorrectProfitReceivedDate's own
// picker is built from. Deliberately narrow: only PROFIT_RECEIVED rows for
// this one order come back, nothing else in the ledger, which is what lets
// the handler built on this skip a permission check entirely.
func ListProfitReceivedTransactions(orderID string) ([]ProfitReceivedTransaction, error) {
	var rows []models.Transaction
	// A correction's own reversal is a contra entry, not a receipt in its
	// own right — carries the same order, type and POSTED status as any
	// other, but reversal_of_id marks it as bookkeeping to leave out here.
	if err := DB.Where("order_id = ? AND txn_type = ? AND status = ? AND reversal_of_id IS NULL",
		orderID, models.TxnTypeProfitReceived, models.TxnPosted).
		Order("txn_date DESC, created_at DESC").
		Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]ProfitReceivedTransaction, 0, len(rows))
	for _, row := range rows {
		out = append(out, ProfitReceivedTransaction{
			ID:        row.ID,
			TxnDate:   row.TxnDate,
			Amount:    row.Amount,
			Currency:  row.Currency,
			Narration: row.Narration,
		})
	}
	return out, nil
}
