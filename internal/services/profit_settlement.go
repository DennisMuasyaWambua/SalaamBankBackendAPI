package services

import (
	"strings"
	"time"

	"fundmanagementbackend/internal/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Settling the payables a month's fixed-deposit (and other scheduled) profit
// accrual carves off: SIBK's own management fee (2320), the custodian's fee
// (2330) and the final withholding tax due to KRA (2360) — accrualLegsFor
// raises all three as liabilities against custody cash the moment profit is
// recognised; nothing in this codebase clears them afterwards. This is that
// clearing action: Dr the payable, Cr custody cash, the same "Dr Payables,
// Cr Cash" shape PayBill already uses for an ordinary bill.
//
// The client's own share is never settled here — accrualLegsFor's own last
// leg credits it straight onto the client's Client Trust Funds account
// (clientFundsAccount) the moment it accrues, so it is already a real,
// withdrawable balance; paying it out is the ordinary WITHDRAWAL flow this
// system already has, not a second path invented here.

// PayableBalance is one settleable payable's current outstanding balance.
type PayableBalance struct {
	AccountCode string  `json:"account_code"`
	AccountName string  `json:"account_name"`
	Balance     float64 `json:"balance"`
}

// payableAccounts names the three liabilities a profit-share accrual raises
// that are ever settled this way — in the order a settlement screen reads
// best, custody-and-tax first, the firm's own share last.
var payableAccounts = []string{AccCustodyFeePayable, AccFinalWHTPayable, AccFeePayableSIBK}

// OutstandingPayables lists the current balance on each of the three
// payables a profit-share accrual raises, for a settlement screen to show
// before anyone decides how much of each to clear.
func OutstandingPayables() ([]PayableBalance, error) {
	balances, err := accountBalances("", time.Now().Format(dateLayout))
	if err != nil {
		return nil, err
	}
	byCode := make(map[string]accountBalance, len(balances))
	for _, balance := range balances {
		byCode[balance.account.Code] = balance
	}

	rows := make([]PayableBalance, 0, len(payableAccounts))
	for _, code := range payableAccounts {
		balance := byCode[code]
		rows = append(rows, PayableBalance{
			AccountCode: code,
			AccountName: balance.account.Name,
			// A liability's healthy balance is a credit, which accountBalances
			// nets as negative (see BuildTrialBalance) — restated positive
			// here, since nothing about "how much is still owed" should ask
			// the reader to read a negative number as an amount due.
			Balance: round2(-balance.net),
		})
	}
	return rows, nil
}

// SettlePayablesInput is how much of each payable to clear, against which
// cash account it is actually paid from — the custodian's own cash, where
// the custodian pays itself and remits KRA's withholding out of it
// directly, or the firm's own house account, where SIBK's own share is
// being moved onto its own books instead.
type SettlePayablesInput struct {
	CustodyFee  float64 `json:"custody_fee"`
	FinalWHT    float64 `json:"final_wht"`
	SIBKShare   float64 `json:"sibk_share"`
	CashAccount string  `json:"cash_account"`
	Date        string  `json:"date"`
	Narration   string  `json:"narration"`
}

// SettlePayables clears part or all of the three payables a profit-share
// accrual raises, each its own Dr Payable / Cr Cash posting — so a
// settlement that clears only two of the three still leaves a clean audit
// trail for the one left outstanding, rather than one entry that has to be
// unpicked later.
func SettlePayables(actor *models.User, input SettlePayablesInput) ([]*models.Transaction, error) {
	cash := strings.TrimSpace(input.CashAccount)
	if cash == "" {
		cash = AccCashHouse
	}
	if err := requireAccount(cash); err != nil {
		return nil, err
	}

	date, err := requiredDate(input.Date)
	if err != nil {
		return nil, err
	}

	// Custody fee is settled separately, below: it is cleared per fixed
	// deposit, out of that placement's own custody cash, not a single
	// anonymous posting against whichever cash account the desk names here —
	// see SettleOutstandingCustodyFees.
	legs := []struct {
		code   string
		amount float64
		label  string
	}{
		{AccFinalWHTPayable, round2(input.FinalWHT), "final withholding tax"},
		{AccFeePayableSIBK, round2(input.SIBKShare), "SIBK's own management fee"},
	}

	narration := strings.TrimSpace(input.Narration)
	if narration == "" {
		narration = "Profit-share settlement"
	}

	var posted []*models.Transaction
	err = DB.Transaction(func(tx *gorm.DB) error {
		for _, leg := range legs {
			if leg.amount <= 0 {
				continue
			}
			now := time.Now()
			txn := &models.Transaction{
				ID:            uuid.NewString(),
				Reference:     generateReference(models.TxnTypeJournal),
				TxnType:       models.TxnTypeJournal,
				TxnDate:       date,
				Currency:      baseCurrency,
				Amount:        leg.amount,
				FXRate:        1,
				BaseAmount:    leg.amount,
				DebitAccount:  leg.code,
				CreditAccount: cash,
				Narration:     narration + " — " + leg.label,
				Status:        models.TxnPosted,
				MakerID:       actor.ID,
				CheckerID:     &actor.ID,
				PostedAt:      &now,
				CreatedAt:     now,
			}
			if err := tx.Create(txn).Error; err != nil {
				return err
			}
			if err := writeJournalPair(tx, txn, txn.Narration); err != nil {
				return err
			}
			posted = append(posted, txn)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	// Asking to settle the custody fee settles whatever is actually
	// outstanding, fixed deposit by fixed deposit, out of each one's own
	// custody cash — not the figure typed here, which is only ever a
	// snapshot of OutstandingPayables taken when the screen loaded and may
	// already be stale by the time Settle is clicked.
	var custodySettled float64
	if round2(input.CustodyFee) > 0 {
		custodySettled, err = SettleOutstandingCustodyFees(actor)
		if err != nil {
			return nil, err
		}
	}

	if len(posted) == 0 && custodySettled <= 0 {
		return nil, BadRequest("Give at least one payable a positive amount to settle")
	}

	total := round2(custodySettled + input.FinalWHT + input.SIBKShare)
	auditSubject := "no reference"
	if len(posted) > 0 {
		auditSubject = posted[0].ID
	}
	RecordAudit(actor, AuditModuleAccounting, "Settled profit-share payables", auditSubject,
		plainAmount(total)+" cleared out of "+cash)
	return posted, nil
}
