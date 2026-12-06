package services

// Recognising what an investment earns, as against collecting it.
//
// Collecting profit was always posted — cash landing in custody against a
// receivable (see recordProfitReceivedJournal). Raising that receivable in
// the first place was not, so the income itself never reached the ledger:
// Accrued Income ran to a credit balance it has no business holding, and the
// income and expense accounts the firm's chart lays out for each asset class
// stayed empty. This file is the missing half.
//
// What one period's accrual books, in the client fund's own books:
//
//	Dr Accrued Income          the amount the custodian will actually pay —
//	                           gross less only the withholding the payer
//	                           deducts at source
//	Dr Withholding Tax         what the payer deducted at source
//	  Cr Investment Income     the gross the investment earned
//	Dr Withholding Tax Final   the second deduction, due to KRA
//	  Cr Final WHT Payable
//	Dr Custody Fee             the custodian's own fee
//	  Cr Custody Fee Payable
//	Dr Management Fee          the manager's share of what is left
//	  Cr Fee Payable — SIBK
//
// What remains after all of it is the client's own share, which is exactly
// the ClientShare the schedule already worked out: the accrual neither pays
// it out nor moves client money, it only states where the money stands. The
// cash leg that follows clears Accrued Income and nothing else.
//
// A transaction here carries one debit and one credit — the only shape the
// posting engine writes — so a period's accrual is several transactions
// sharing a date and a reference rather than one compound entry, and is
// posted as a Journal: an accrual moves no client money, so it must not
// register on the client-funds control total the way a receipt or a fee
// does. See fundsMovementSign.

import (
	"fmt"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// accrualLeg is one debit/credit pair of an accrual, in the investment's own
// currency. A leg that comes to nothing is not posted: a month with no
// custody fee charged on it, or a placement whose terms carry no final
// withholding, should leave no empty entry behind.
type accrualLeg struct {
	Debit  string
	Credit string
	Amount float64
	Detail string
}

// postAccrualLegs writes each leg as its own posted transaction, dated the
// day the profit was earned rather than the day the desk got to it, so the
// income lands in the period that actually earned it. Run inside the
// caller's own transaction, so an accrual is never left half made.
//
// Every account is checked before anything posts: a chart missing one of the
// accounts an accrual needs fails the whole push rather than booking the
// half of it that happens to resolve.
// Returns the id of every transaction it actually posted, in the order it
// posted them, so a caller that has to be able to show where a figure came
// from can record the link rather than leave the two to be matched up by
// date and narration later.
func postAccrualLegs(tx *gorm.DB, actorID int64, portfolioID, clientID, orderID, date, currency string,
	legs []accrualLeg) ([]string, error) {

	posted, err := postAccrualLegsOnly(tx, actorID, portfolioID, clientID, orderID, date, currency, legs)
	if err != nil {
		return nil, err
	}
	fxRate := 1.0
	if c := strings.ToUpper(strings.TrimSpace(currency)); c != "" && c != baseCurrency {
		rate, err := holdingExchangeRate(c, date)
		if err != nil {
			return nil, err
		}
		fxRate = rate
	}
	if currency = strings.ToUpper(strings.TrimSpace(currency)); currency == "" {
		currency = baseCurrency
	}
	if err := settleCustodyFeeFromCash(tx, actorID, portfolioID, clientID, orderID, date,
		currency, fxRate, custodyFeeAmongLegs(legsWithAmount(legs))); err != nil {
		return nil, err
	}
	return posted, nil
}

// legsWithAmount drops the legs that come to nothing, the way posting does.
func legsWithAmount(legs []accrualLeg) []accrualLeg {
	out := make([]accrualLeg, 0, len(legs))
	for _, leg := range legs {
		if round2(leg.Amount) > 0 {
			out = append(out, leg)
		}
	}
	return out
}

// postAccrualLegsOnly books the legs and nothing else: it recognises income,
// raises the fee and tax payables and credits the client's share, and moves no
// cash. The custodian's fee is taken from custody cash when the profit is
// received (settleCustodyFeesForMonths), not when it is accrued, so an accrual
// is purely a statement of what is owed.
func postAccrualLegsOnly(tx *gorm.DB, actorID int64, portfolioID, clientID, orderID, date, currency string,
	legs []accrualLeg) ([]string, error) {

	currency = strings.ToUpper(strings.TrimSpace(currency))
	if currency == "" {
		currency = baseCurrency
	}
	fxRate := 1.0
	if currency != baseCurrency {
		rate, err := holdingExchangeRate(currency, date)
		if err != nil {
			return nil, err
		}
		fxRate = rate
	}

	posting := make([]accrualLeg, 0, len(legs))
	for _, leg := range legs {
		if round2(leg.Amount) <= 0 {
			continue
		}
		if err := requireAccount(leg.Debit); err != nil {
			return nil, err
		}
		if err := requireAccount(leg.Credit); err != nil {
			return nil, err
		}
		posting = append(posting, leg)
	}

	now := time.Now()
	posted := make([]string, 0, len(posting))
	for _, leg := range posting {
		amount := round2(leg.Amount)
		txn := &models.Transaction{
			ID:            uuid.NewString(),
			Reference:     generateReference(models.TxnTypeJournal),
			TxnType:       models.TxnTypeJournal,
			TxnDate:       date,
			PortfolioID:   &portfolioID,
			ClientID:      &clientID,
			OrderID:       &orderID,
			Currency:      currency,
			Amount:        amount,
			FXRate:        fxRate,
			BaseAmount:    round2(amount * fxRate),
			DebitAccount:  leg.Debit,
			CreditAccount: leg.Credit,
			Narration:     leg.Detail,
			Status:        models.TxnPosted,
			MakerID:       actorID,
			CheckerID:     &actorID,
			PostedAt:      &now,
			CreatedAt:     now,
		}
		if err := tx.Create(txn).Error; err != nil {
			return nil, err
		}
		if err := writeJournalPair(tx, txn, leg.Detail); err != nil {
			return nil, err
		}
		posted = append(posted, txn.ID)
	}

	return posted, nil
}

// custodyFeeAmongLegs is the custody fee a run of accrual legs carries, if
// any — picked out by the account it is charged to rather than by its
// position, so it stays found if the legs are ever reordered.
func custodyFeeAmongLegs(legs []accrualLeg) float64 {
	for _, leg := range legs {
		if leg.Debit == AccCustodyFeeExpense {
			return round2(leg.Amount)
		}
	}
	return 0
}

// settleCustodyFeeFromCash takes the custody fee out of the custody account
// it is charged against, clearing the payable the accrual just raised.
//
// Accruing the fee alone only ever recognised it — debit the expense,
// credit a payable — and left it sitting there, so the payable grew every
// month and the cash account never showed a fee at all. The custodian does
// not wait: it debits the account it holds, which is exactly how its own
// statement reads it (see the fixture cash_statement_test.go is pinned
// against, where every custody fee is money out). This is the "settled
// separately" half the accrual's own comment always pointed at.
//
// It is posted as a journal rather than a FEE. TxnTypeFee means the
// management fee charged to a client: it carries a −1 in fundsMovementSign
// and reports sum it as the firm's own fee income. A custody fee paid out
// to the custodian moves neither, and typing it as one would quietly
// overstate fee income and understate the client-funds control by the same
// amount. What it reads as on a statement is a labelling question, settled
// in cashStatementCategory, not a reason to mistype the posting.
func settleCustodyFeeFromCash(tx *gorm.DB, actorID int64, portfolioID, clientID, orderID,
	date, currency string, fxRate, fee float64) error {

	if round2(fee) <= 0 {
		return nil
	}

	portfolio, err := GetPortfolio(portfolioID)
	if err != nil {
		return err
	}
	cashAccount, err := cashAccountFor(portfolio.Custodian, currency)
	if err != nil {
		return err
	}
	if err := requireAccount(cashAccount); err != nil {
		return err
	}
	if err := requireAccount(AccCustodyFeePayable); err != nil {
		return err
	}

	now := time.Now()
	narration := fmt.Sprintf("Custody fee taken from %s", portfolio.Custodian)
	txn := &models.Transaction{
		ID:            uuid.NewString(),
		Reference:     generateReference(models.TxnTypeJournal),
		TxnType:       models.TxnTypeJournal,
		TxnDate:       date,
		PortfolioID:   &portfolioID,
		ClientID:      &clientID,
		OrderID:       &orderID,
		Currency:      currency,
		Amount:        round2(fee),
		FXRate:        fxRate,
		BaseAmount:    round2(fee * fxRate),
		DebitAccount:  AccCustodyFeePayable,
		CreditAccount: cashAccount,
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

// investmentIncomeAccount maps an asset class onto the income account its
// profit is recognised in — the mirror of investmentAccount, which maps the
// same class onto where the principal is capitalised.
func investmentIncomeAccount(assetClass string) string {
	normalised := strings.ToLower(assetClass)
	switch {
	case strings.Contains(normalised, "sukuk"):
		return AccSukukIncome
	case strings.Contains(normalised, "propert"), strings.Contains(normalised, "real estate"):
		return AccRentalIncome
	case isFixedDepositClass(assetClass):
		return AccFixedDepositIncome
	case isPrivateFinancingClass(assetClass):
		return AccPrivateFinancingIncome
	case strings.Contains(normalised, "special"), strings.Contains(normalised, "mansa"):
		return AccSpecialFundIncome
	default:
		return AccFeeIncome
	}
}

// managementFeeAccount maps an asset class onto the expense account the
// manager's profit-share is charged to. These are the firm's "Fund
// Management Costs" lines — the same ones the reporting workbook carries one
// per asset class.
func managementFeeAccount(assetClass string) string {
	normalised := strings.ToLower(assetClass)
	switch {
	case strings.Contains(normalised, "sukuk"):
		return AccSukukManagementFee
	case strings.Contains(normalised, "propert"), strings.Contains(normalised, "real estate"):
		return AccRentalManagementFee
	case isFixedDepositClass(assetClass):
		return AccFixedDepositManagementFee
	case isPrivateFinancingClass(assetClass):
		return AccPrivateFinancingManagementFee
	case strings.Contains(normalised, "special"), strings.Contains(normalised, "mansa"):
		return AccSpecialFundManagementFee
	default:
		return AccOperatingExpenses
	}
}

// accrualLegsFor is the six legs one period's figures come to, for any asset
// class: the class decides which income and management-fee accounts they
// land in, the figures decide the amounts, and a figure of nothing posts
// nothing. Shared by every class that earns on a schedule, so a fixed
// deposit, a financing facility and a let property all accrue the same shape
// and the income statement adds up the same way for each.
//
// clientFundsCode is the client's own Client Trust Funds account — resolved
// once by the caller (accrueScheduledProfit), since finding or provisioning
// it needs the database and this function otherwise stays checked without
// one. The sixth leg below is what actually carries the client's own share
// out of income and onto that liability; see its own comment.
func accrualLegsFor(assetClass string, figures ProfitScheduleFigures, label, period, clientFundsCode string) []accrualLeg {
	when := ""
	if strings.TrimSpace(period) != "" {
		when = " for " + period
	}
	income := investmentIncomeAccount(assetClass)

	// Only say tax was withheld where some actually was. Plenty of income
	// bears none — a special fund bears no withholding at all, and nor do
	// BOA's own Wakala placements (see defaultProfitScheduleTerms) — and a
	// narration claiming a deduction that was never made is a statement
	// about tax that happens to be false.
	netOfTax := ""
	if round2(figures.WithholdingTax) > 0 {
		netOfTax = ", net of withholding tax deducted at source"
	}

	return []accrualLeg{
		{
			Debit: AccAccruedIncome, Credit: income, Amount: figures.AmountReceivable,
			Detail: fmt.Sprintf("Profit earned on %s%s%s", label, when, netOfTax),
		},
		{
			Debit: AccWithholdingTaxAtSource, Credit: income, Amount: figures.WithholdingTax,
			Detail: fmt.Sprintf("Withholding tax deducted at source on %s%s", label, when),
		},
		{
			Debit: AccWithholdingTaxFinal, Credit: AccFinalWHTPayable, Amount: figures.FinalWithholdingTax,
			Detail: fmt.Sprintf("Final withholding tax due on %s%s", label, when),
		},
		{
			Debit:  AccCustodyFeeExpense,
			Credit: AccCustodyFeePayable,
			Amount: round2(figures.CustodyFee),
			Detail: fmt.Sprintf("Custody fee on %s%s", label, when),
		},
		{
			Debit: managementFeeAccount(assetClass), Credit: AccFeePayableSIBK, Amount: figures.FirmShare,
			Detail: fmt.Sprintf("SIBK profit-share on %s%s", label, when),
		},
		// What is left after every claim against the gross — tax, custody,
		// the manager's own share — belongs to the client, not to the firm:
		// see the same reasoning against TxnTypeProfit in accounting.go. This
		// leg carries exactly that remainder out of income and onto the
		// client's own liability, so what the client is owed is a real
		// posted balance rather than only the figure the schedule happens to
		// come to. Carried on the same income account the gross was
		// recognised in, so the two net to the firm's own retained share —
		// nothing, once every other leg above has also cleared.
		{
			Debit: income, Credit: clientFundsCode, Amount: figures.ClientShare,
			Detail: fmt.Sprintf("Profit credited to client on %s%s", label, when),
		},
	}
}

// accrueScheduledProfit books every month of a selection, each dated the day
// its own month ran to — so a backlog pushed in one go still lands month by
// month on the income statement rather than piling onto the day the desk
// cleared it.
func accrueScheduledProfit(tx *gorm.DB, actorID int64, order models.Order, clientID string,
	months []ProfitScheduleMonth) error {

	clientFundsCode, err := clientFundsAccount(clientID)
	if err != nil {
		return err
	}
	locked, err := LatestLockedDay()
	if err != nil {
		return err
	}

	label := placementLabel(order)
	for _, month := range months {
		date := strings.TrimSpace(month.End)
		if date == "" {
			date = time.Now().Format(dateLayout)
		}
		if locked != "" && date <= locked {
			return Conflict(fmt.Sprintf(
				"%s is on or before %s, which is locked; reopen the day or push this placement's "+
					"profit again once a later period is open", date, locked))
		}
		legs := accrualLegsFor(order.AssetClass, month.ProfitScheduleFigures, label, month.Period, clientFundsCode)
		if _, err := postAccrualLegsOnly(tx, actorID, order.PortfolioID, clientID, order.ID,
			date, order.Currency, legs); err != nil {
			return err
		}
	}
	return nil
}
