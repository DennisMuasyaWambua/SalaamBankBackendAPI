package services

// Month-end FX revaluation: re-marking a foreign-currency custody cash
// balance to what it is worth in the book's own currency today, rather
// than at whatever rate happened to be in force on the day each movement
// into or out of it posted.
//
// The book is kept in USD (see baseCurrency); every KES custody cash
// account carries a running KES quantity, and every transaction that ever
// touched it already recorded its own BaseAmount — the USD equivalent at
// that day's rate. Add those BaseAmounts up and they total the account's
// carrying value as things stand; multiply the account's own KES quantity
// by today's rate and that is what it is actually worth. The difference
// between the two, if any, is an unrealised FX gain or loss nobody has
// recognised yet.
//
// Only monetary balance-sheet accounts are revalued this way — cash, here.
// A Wakala deposit or a Sukuk holding carried in KES stays at the rate it
// was struck at: a non-monetary asset is not marked to a currency rate any
// more than it is marked to a market price by this. Posting the delta
// straight onto the custody cash account itself (debiting or crediting it
// directly, in the book's own currency) changes only its carrying value,
// never the KES quantity the account actually holds — a later revaluation
// still reads that same quantity off the KES-denominated postings alone,
// since a revaluation entry's own Currency is USD and so never counts
// towards it.
//
// Safe to run as often as anyone likes, the same way the security
// revaluation in valuation_revaluation.go is: it posts the delta between
// what is already carried and what today's rate says it should be, so a
// second run the same day — or the same rate run again next week — finds
// nothing left to post.

import (
	"fmt"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// FXRevaluationLine is one custody cash account's own revaluation, whether
// or not it actually needed posting.
type FXRevaluationLine struct {
	Account         string  `json:"account"`
	AccountName     string  `json:"account_name"`
	Currency        string  `json:"currency"`
	NativeBalance   float64 `json:"native_balance"`
	Rate            float64 `json:"rate"`
	TargetCarrying  float64 `json:"target_carrying"`
	CurrentCarrying float64 `json:"current_carrying"`
	Delta           float64 `json:"delta"`
	// Set only where Delta was actually posted.
	TransactionID string `json:"transaction_id,omitempty"`
}

// FXRevaluationResult is one run's outcome, over every foreign-currency
// custody cash account on file.
type FXRevaluationResult struct {
	AsOf       string              `json:"as_of"`
	Lines      []FXRevaluationLine `json:"lines"`
	TotalDelta float64             `json:"total_delta"`
}

// fxCustodyCashCurrencies is every custody cash account cashAccountFor ever
// resolves to, and the currency each one carries — the same pairing
// ListCustodyCashAccounts already offers a picker, kept here rather than
// exported again since this file is the only other place it is needed.
func fxCustodyCashCurrencies() map[string]string {
	return map[string]string{
		AccCashAbsaUSD: "USD", AccCashBOAUSD: "USD",
		AccCashAbsaKES: "KES", AccCashBOAKES: "KES",
	}
}

// signedSumOnAccount totals a signed figure for one account over every
// posted transaction up to a date, read off either Amount (the account's
// own native currency, optionally filtered to one) or BaseAmount (the
// book's own currency, whatever currency each posting itself carried) — a
// debit adds, a credit subtracts, the ordinary rule for an account whose
// healthy balance sits on the debit side, which every one of these does.
func signedSumOnAccount(tx *gorm.DB, account, asOf, onlyCurrency, column string) (float64, error) {
	query := tx.Model(&models.Transaction{}).
		Where("status = ? AND txn_date <= ?", models.TxnPosted, asOf)
	if onlyCurrency != "" {
		query = query.Where("currency = ?", onlyCurrency)
	}

	var debited, credited float64
	if err := query.Session(&gorm.Session{}).
		Where("debit_account = ?", account).
		Select("COALESCE(SUM(" + column + "), 0)").Scan(&debited).Error; err != nil {
		return 0, err
	}
	if err := query.Session(&gorm.Session{}).
		Where("credit_account = ?", account).
		Select("COALESCE(SUM(" + column + "), 0)").Scan(&credited).Error; err != nil {
		return 0, err
	}
	return round2(debited - credited), nil
}

// RunFXRevaluation re-marks every foreign-currency custody cash account to
// asOf's own rate and posts the delta, account by account. Never refuses
// for want of anything to revalue: a line with nothing to post is simply a
// line whose Delta reads zero.
func RunFXRevaluation(actor *models.User, asOf string) (*FXRevaluationResult, error) {
	asOf, err := requireDate(asOf, "as_of")
	if err != nil {
		return nil, err
	}
	if locked, err := LatestLockedDay(); err != nil {
		return nil, err
	} else if locked != "" && asOf <= locked {
		return nil, Conflict(fmt.Sprintf(
			"%s is on or before %s, which is locked; reopen the day to revalue into it", asOf, locked))
	}

	currencies := fxCustodyCashCurrencies()
	codes := make([]string, 0, len(currencies))
	for code := range currencies {
		codes = append(codes, code)
	}

	accounts, err := accountLookup()
	if err != nil {
		return nil, err
	}

	result := &FXRevaluationResult{AsOf: asOf}
	err = DB.Transaction(func(tx *gorm.DB) error {
		for _, code := range codes {
			currency := currencies[code]
			if strings.EqualFold(currency, baseCurrency) {
				continue // already in the book's own currency; nothing to revalue
			}
			account, known := accounts[code]
			if !known {
				continue // not in this deployment's chart
			}

			native, err := signedSumOnAccount(tx, code, asOf, currency, "amount")
			if err != nil {
				return err
			}
			current, err := signedSumOnAccount(tx, code, asOf, "", "base_amount")
			if err != nil {
				return err
			}
			rate, err := holdingExchangeRate(currency, asOf)
			if err != nil {
				return err
			}
			target := round2(native * rate)
			delta := round2(target - current)

			line := FXRevaluationLine{
				Account: code, AccountName: account.Name, Currency: currency,
				NativeBalance: native, Rate: rate, TargetCarrying: target,
				CurrentCarrying: current, Delta: delta,
			}

			if delta != 0 {
				txnID, err := postFXRevaluationDelta(tx, actor.ID, code, currency, asOf, delta)
				if err != nil {
					return err
				}
				line.TransactionID = txnID
			}
			result.Lines = append(result.Lines, line)
			result.TotalDelta = round2(result.TotalDelta + delta)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	if result.TotalDelta != 0 {
		RecordAudit(actor, AuditModuleAccounting, "Ran FX revaluation", asOf,
			fmt.Sprintf("Net %.2f %s moved to FX gain/loss across %d account(s)",
				result.TotalDelta, baseCurrency, len(result.Lines)))
	}
	return result, nil
}

// postFXRevaluationDelta books one account's own movement — in the book's
// own currency, so the KES quantity the account is read to hold (off its
// own KES-denominated postings alone) never moves, only what that quantity
// is carried at. A positive delta means the account is worth more than it
// is carried at, which is a gain; a negative one is a loss.
func postFXRevaluationDelta(tx *gorm.DB, actorID int64, cashAccount, currency, asOf string, delta float64) (string, error) {
	amount := round2(delta)
	debit, credit := cashAccount, AccFXGain
	if amount < 0 {
		amount = -amount
		debit, credit = AccFXLoss, cashAccount
	}
	if err := requireAccount(debit); err != nil {
		return "", err
	}
	if err := requireAccount(credit); err != nil {
		return "", err
	}

	now := time.Now()
	narration := fmt.Sprintf("FX revaluation of %s at %s, as at %s", cashAccount, currency, asOf)
	txn := &models.Transaction{
		ID:            uuid.NewString(),
		Reference:     generateReference(models.TxnTypeJournal),
		TxnType:       models.TxnTypeJournal,
		TxnDate:       asOf,
		Currency:      baseCurrency,
		Amount:        amount,
		FXRate:        1,
		BaseAmount:    amount,
		DebitAccount:  debit,
		CreditAccount: credit,
		Narration:     narration,
		Status:        models.TxnPosted,
		MakerID:       actorID,
		CheckerID:     &actorID,
		PostedAt:      &now,
		CreatedAt:     now,
	}
	if err := tx.Create(txn).Error; err != nil {
		return "", err
	}
	if err := writeJournalPair(tx, txn, narration); err != nil {
		return "", err
	}
	return txn.ID, nil
}
