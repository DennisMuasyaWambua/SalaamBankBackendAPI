package services

import (
	"fmt"
	"math"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// The month-end accrual behind a Wakala fixed deposit: recognising what a
// placement earned in a month, and everything carved out of it, before any
// cash moves.
//
// This is the non-cash half of the monthly routine. The cash half —
// custody receiving the bank's payout, net of the withholding deducted at
// source — is recordProfitReceivedJournal, which clears the receivable this
// raises. Run on its own, that cash leg credits Accrued Income without
// anything ever having debited it, which is how the ledger ends up carrying
// a negative receivable and no fixed-deposit income at all.
//
// Seven lines, over two sets of books kept in one ledger:
//
//	Dr 1310 Accrued Income        Cr 4110 FD Income        G − W1
//	Dr 5210 WHT at source         Cr 4110 FD Income        W1
//	Dr 5220 WHT final             Cr 2360 WHT payable      W2
//	Dr 5230 Custody fee+VAT+duty  Cr 2330 Custody payable  CF + V + X
//	Dr 5110 FD management fee     Cr 2320 Mgmt fee payable F
//	Dr 4110 FD Income             Cr 22x0 Client profits   CL
//	Dr 1320 Receivable            Cr 4810 SIBK fee income  F
//
// The firm's share is recognised when it is earned, against a receivable
// from the fund — not against cash, which only moves when the share is
// actually transferred out of custody.

// journalLine is one side of a journal that has more than two of them.
type journalLine struct {
	Account string
	Side    string
	Amount  float64
}

// writeJournalLines posts a journal of any number of sides under a single
// entry number, after checking it balances to the cent and that every
// account it addresses exists and is postable. writeJournalPair is the
// two-sided case; this is the general one.
func writeJournalLines(tx *gorm.DB, transaction *models.Transaction, narrative string, lines []journalLine) error {
	if len(lines) == 0 {
		return nil
	}

	var debits, credits float64
	for _, line := range lines {
		if line.Amount < 0 {
			return fmt.Errorf("journal line for %s carries a negative amount", line.Account)
		}
		if err := requireAccount(line.Account); err != nil {
			return err
		}
		if line.Side == models.SideDebit {
			debits += line.Amount
		} else {
			credits += line.Amount
		}
	}
	// Every journal balances or none of it is written: a ledger that does
	// not balance is worse than one that is missing an entry.
	if math.Abs(round2(debits)-round2(credits)) >= 0.005 {
		return fmt.Errorf("journal does not balance: debits %.2f against credits %.2f", debits, credits)
	}

	entryNo, err := nextEntryNo(tx)
	if err != nil {
		return err
	}
	if strings.TrimSpace(narrative) == "" {
		narrative = transaction.Reference
	}

	now := time.Now()
	entries := make([]models.JournalEntry, 0, len(lines))
	for _, line := range lines {
		if round2(line.Amount) == 0 {
			continue // a nil line states nothing; leave it off the journal
		}
		entries = append(entries, models.JournalEntry{
			ID:            uuid.NewString(),
			EntryNo:       entryNo,
			TransactionID: transaction.ID,
			EntryDate:     transaction.TxnDate,
			Narrative:     narrative,
			AccountCode:   line.Account,
			Side:          line.Side,
			Amount:        round2(line.Amount),
			Currency:      baseCurrency,
			CreatedAt:     now,
		})
	}
	if len(entries) == 0 {
		return nil
	}
	return tx.Create(&entries).Error
}

// clientAccruedProfitsAccount finds — or, the first time, provisions — the
// client's own Client Profits account. Profit owed to a client is kept
// apart from the capital they placed: capital sits in their Client Trust
// Funds account under 2100, what it earned under 2200, so a statement can
// say what was put in and what it made without the two blurring together.
func clientAccruedProfitsAccount(clientID string) (string, error) {
	return clientAccountUnder(AccClientProfitsGroup, "Accrued Profits — ", clientID)
}

// fixedDepositAccrualLines is the month-end accrual of one month of one
// placement, as journal lines. Pure: it decides nothing about dates or
// persistence, so the arithmetic can be checked on its own.
func fixedDepositAccrualLines(month ProfitScheduleFigures, clientProfitsAccount string) []journalLine {
	custodyCost := round2(month.CustodyFee + month.VAT + month.ExciseDuty)

	return []journalLine{
		// What the bank will actually pay over, recognised as income and as
		// a receivable until it does.
		{Account: AccAccruedIncome, Side: models.SideDebit, Amount: month.AmountReceivable},
		{Account: AccFixedDepositIncome, Side: models.SideCredit, Amount: month.AmountReceivable},

		// The withholding the bank keeps at source is still income earned;
		// it is simply handed to the revenue authority rather than to us.
		{Account: AccWithholdingTaxAtSource, Side: models.SideDebit, Amount: month.WithholdingTax},
		{Account: AccFixedDepositIncome, Side: models.SideCredit, Amount: month.WithholdingTax},

		// The second withholding, owed onward to the revenue authority.
		{Account: AccWithholdingTaxFinal, Side: models.SideDebit, Amount: month.FinalWithholdingTax},
		{Account: AccFinalWithholdingTaxPayable, Side: models.SideCredit, Amount: month.FinalWithholdingTax},

		// The custodian's fee, with the duty and VAT charged on it.
		{Account: AccCustodyFeeExpense, Side: models.SideDebit, Amount: custodyCost},
		{Account: AccCustodyFeePayable, Side: models.SideCredit, Amount: custodyCost},

		// The firm's share of what is left, owed out of custody.
		{Account: AccFixedDepositMgmtFee, Side: models.SideDebit, Amount: month.FirmShare},
		{Account: AccFundMgmtFeePayable, Side: models.SideCredit, Amount: month.FirmShare},

		// What remains is the client's, closed out of income into what the
		// fund owes them.
		{Account: AccFixedDepositIncome, Side: models.SideDebit, Amount: month.ClientShare},
		{Account: clientProfitsAccount, Side: models.SideCredit, Amount: month.ClientShare},

		// The same share again in the firm's own books: earned now,
		// collected when it is transferred out of custody.
		{Account: AccReceivables, Side: models.SideDebit, Amount: month.FirmShare},
		{Account: AccFixedDepositMgmtFeeIncome, Side: models.SideCredit, Amount: month.FirmShare},
	}
}

// recordFixedDepositAccrualJournal posts one month's accrual against a
// placement. Written inside the caller's own transaction, so an accrual is
// never left half made.
func recordFixedDepositAccrualJournal(tx *gorm.DB, actorID int64, order models.Order,
	clientID, period string, month ProfitScheduleFigures) error {

	if round2(month.GrossProfit) <= 0 {
		return nil // a month that earned nothing has nothing to recognise
	}

	profitsAccount, err := clientAccruedProfitsAccount(clientID)
	if err != nil {
		return err
	}
	lines := fixedDepositAccrualLines(month, profitsAccount)

	// The accrual is dated to the month it belongs to, not to the day it
	// happens to be posted: profit earned in January belongs in January
	// however late the desk gets to it.
	entryDate := periodEndDate(period)
	narration := fmt.Sprintf("Profit accrued on %s for %s", placementLabel(order), period)

	now := time.Now()
	txn := &models.Transaction{
		ID:          uuid.NewString(),
		Reference:   generateReference(models.TxnTypeProfit),
		TxnType:     models.TxnTypeProfit,
		TxnDate:     entryDate,
		PortfolioID: &order.PortfolioID,
		ClientID:    &clientID,
		OrderID:     &order.ID,
		Currency:    baseCurrency,
		Amount:      round2(month.GrossProfit),
		FXRate:      1,
		BaseAmount:  round2(month.GrossProfit),
		// The headline pair of a journal that has seven sides; the lines
		// themselves are what the ledger reads.
		DebitAccount:  AccAccruedIncome,
		CreditAccount: AccFixedDepositIncome,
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
	return writeJournalLines(tx, txn, narration, lines)
}

// FixedDepositAccrualResult is an accrual's outcome: the month it covered
// and the gross profit recognised — zero where the month was already
// accrued, which the caller tells apart from an error by reading Accrued
// rather than catching one.
type FixedDepositAccrualResult struct {
	OrderID string  `json:"order_id"`
	Period  string  `json:"period"`
	Accrued float64 `json:"accrued"`
	// True where this call found the month already on the ledger and left
	// it alone.
	AlreadyAccrued bool `json:"already_accrued"`
}

// AccrueFixedDepositProfit recognises one month of a placement's profit:
// what it earned, the withholding and custody costs carved out of it, and
// the split between the client and the firm — all before any cash moves.
//
// Safe to call again on a month already accrued: it finds the posting and
// leaves it alone rather than recognising the same profit twice. Posting
// twice is the one mistake an append-only ledger cannot take back.
func AccrueFixedDepositProfit(actor *models.User, orderID, period string) (*FixedDepositAccrualResult, error) {
	order, err := getOrder(orderID)
	if err != nil {
		return nil, err
	}
	if !strings.EqualFold(order.AssetClass, fixedDepositAssetClass) {
		return nil, BadRequest("Only a fixed deposit placement accrues profit this way")
	}
	if strings.TrimSpace(period) == "" {
		return nil, BadRequest("Give the month to accrue, as YYYY-MM")
	}

	schedule, err := FixedDepositProfitScheduleFor(orderID, "")
	if err != nil {
		return nil, err
	}

	var month *ProfitScheduleMonth
	for i := range schedule.Months {
		if schedule.Months[i].Period == period {
			month = &schedule.Months[i]
			break
		}
	}
	if month == nil {
		return nil, BadRequest("This placement's term does not cover " + period)
	}
	if !month.Elapsed {
		return nil, BadRequest("That month has not run yet, so there is nothing earned to recognise")
	}

	result := &FixedDepositAccrualResult{OrderID: orderID, Period: period}

	accrued, err := alreadyAccrued(orderID, period)
	if err != nil {
		return nil, err
	}
	if accrued {
		result.AlreadyAccrued = true
		return result, nil
	}

	if err := DB.Transaction(func(tx *gorm.DB) error {
		return recordFixedDepositAccrualJournal(tx, actor.ID, *order,
			schedule.ClientID, period, month.ProfitScheduleFigures)
	}); err != nil {
		return nil, err
	}

	result.Accrued = round2(month.GrossProfit)
	RecordAudit(actor, AuditModuleAccounting, "Accrued fixed deposit profit", placementLabel(*order),
		fmt.Sprintf("%s: %.2f gross recognised", period, result.Accrued))
	return result, nil
}

// alreadyAccrued reports whether this placement's month is already on the
// ledger — one profit recognition per placement per month, keyed on the
// month-end date the accrual is dated to.
func alreadyAccrued(orderID, period string) (bool, error) {
	var count int64
	err := DB.Model(&models.Transaction{}).
		Where("order_id = ? AND txn_type = ? AND txn_date = ? AND status <> ?",
			orderID, models.TxnTypeProfit, periodEndDate(period), models.TxnReversed).
		Count(&count).Error
	return count > 0, err
}

// periodEndDate is the last day of a YYYY-MM period, which is the day a
// month-end accrual is dated to. An unparseable period falls back to today
// rather than to the year-1 zero date.
func periodEndDate(period string) string {
	parsed, err := time.Parse("2006-01", strings.TrimSpace(period))
	if err != nil {
		return time.Now().UTC().Format(dateLayout)
	}
	return parsed.AddDate(0, 1, -1).Format(dateLayout)
}
