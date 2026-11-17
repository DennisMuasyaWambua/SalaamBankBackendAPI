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
	Reason    string   `json:"reason"`
}

// CorrectedTransactionResult is both halves of one correction: the reversal
// that backs the mistake out, and the pending replacement waiting on a
// checker.
type CorrectedTransactionResult struct {
	Reversal    *models.Transaction `json:"reversal"`
	Replacement *models.Transaction `json:"replacement"`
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

	if amount == original.Amount && txnDate == original.TxnDate && narration == original.Narration {
		return nil, BadRequest("Nothing about this transaction has changed")
	}

	reason := strings.TrimSpace(input.Reason)
	if reason == "" {
		reason = "Correcting " + original.Reference
	}

	var result CorrectedTransactionResult
	err = DB.Transaction(func(tx *gorm.DB) error {
		reversal, err := reverseTransactionTx(tx, actor, original, reason)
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
			DebitAccount:       original.DebitAccount,
			CreditAccount:      original.CreditAccount,
			Narration:          narration,
			Status:             models.TxnPending,
			MakerID:            actor.ID,
			CreatedAt:          now,
		}
		if err := tx.Create(replacement).Error; err != nil {
			return err
		}
		result.Replacement = replacement
		return nil
	})
	if err != nil {
		return nil, err
	}

	RecordAudit(actor, AuditModuleAccounting, "Corrected transaction", original.Reference,
		fmt.Sprintf("Reversed and replaced with %s %s, awaiting a checker's post",
			result.Replacement.Currency, plainAmount(result.Replacement.Amount)))
	return &result, nil
}
