package services

// Migrating the existing book into the ledger.
//
// What the legacy records actually contain shapes everything here, so it is
// worth stating. The orders table holds investment commitments. The
// transactions table holds the firm's own house journals — on the live book
// every row is a JOURNAL with no portfolio against it. Portfolio.AUM equals
// the placement amount and the cash column is a round figure beside it.
// There is no client-money transaction history to migrate.
//
// So this does not reconstruct a history that was never recorded. It posts
// what the source records actually support — an approved order is a holding —
// and puts the other side of each entry in a suspense account, because
// nothing in the legacy data says what paid for it.
//
// That means the parity report will NOT come out clean after a backfill, and
// it should not. The difference between the stored balances and what the
// orders actually support is the finding: it is the number nobody could see
// before, and inventing an opening entry to make it disappear would be
// destroying the only evidence of it. AcceptLegacyOpeningBalances exists for
// when the business decides to accept those balances, and it is a separate,
// deliberate act.

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"fundmanagementbackend/internal/models"
	"fundmanagementbackend/internal/money"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// BackfillOptions controls one run.
type BackfillOptions struct {
	// Nothing is written unless this is explicitly false. A migration that
	// posts client positions by default, because somebody called the wrong
	// endpoint, is not a migration anybody should be able to run by accident.
	Commit bool
	// Narrow to named portfolios, so the migration can be done one portfolio
	// at a time and checked between each — which is how the cutover is
	// sequenced in docs/GAP_ANALYSIS.md §6.
	PortfolioIDs []string
}

// BackfillReport is what a run did, or would do.
type BackfillReport struct {
	Committed         bool            `json:"committed"`
	RanAt             time.Time       `json:"ran_at"`
	OrdersConsidered  int             `json:"orders_considered"`
	Posted            int             `json:"posted"`
	AlreadyMigrated   int             `json:"already_migrated"`
	Skipped           int             `json:"skipped"`
	SecuritiesCreated int             `json:"securities_created"`
	Entries           []BackfillEntry `json:"entries"`
	Problems          []BackfillSkip  `json:"problems,omitempty"`
}

// BackfillEntry is one order as the ledger would hold it.
type BackfillEntry struct {
	OrderNumber  string        `json:"order_number"`
	OrderID      string        `json:"order_id"`
	PortfolioID  string        `json:"portfolio_id"`
	SecurityCode string        `json:"security_code"`
	AssetClass   string        `json:"asset_class"`
	Currency     string        `json:"currency"`
	Cost         money.Numeric `json:"cost"`
	TradeDate    string        `json:"trade_date"`
	Reference    string        `json:"reference,omitempty"`
}

// BackfillSkip is one order the migration would not touch, and why.
type BackfillSkip struct {
	OrderNumber string `json:"order_number"`
	OrderID     string `json:"order_id"`
	Reason      string `json:"reason"`
}

// BackfillLedgerFromOrders migrates approved orders into the ledger.
//
// Safe to run repeatedly: each entry claims the idempotency key
// "backfill:order:<id>", which carries a partial unique index, so the
// database refuses a second posting for the same order even if two runs
// overlap. A re-run reports what was already migrated rather than doubling it.
//
// Needs a maker and a checker, like any other posting. A migration that puts
// client positions on the books is the last thing that should be able to
// happen on one person's authority, and the maker-is-not-the-checker check
// constraint means it cannot.
func BackfillLedgerFromOrders(maker, checker *models.User, options BackfillOptions) (*BackfillReport, error) {
	if maker == nil || checker == nil {
		return nil, Forbidden("A backfill needs both a maker and a checker")
	}
	if maker.ID == checker.ID {
		return nil, Forbidden("A backfill cannot be authorised by one person alone")
	}

	query := DB.Where("status = ?", OrderApproved)
	if len(options.PortfolioIDs) > 0 {
		query = query.Where("portfolio_id IN ?", options.PortfolioIDs)
	}
	var orders []models.Order
	if err := query.Order("created_at").Find(&orders).Error; err != nil {
		return nil, err
	}

	report := &BackfillReport{
		Committed: options.Commit, RanAt: time.Now(),
		OrdersConsidered: len(orders),
	}

	for _, order := range orders {
		entry, skip, err := planBackfillEntry(order)
		if err != nil {
			return nil, err
		}
		if skip != nil {
			report.Skipped++
			report.Problems = append(report.Problems, *skip)
			continue
		}

		migrated, err := alreadyMigrated(order.ID)
		if err != nil {
			return nil, err
		}
		if migrated {
			report.AlreadyMigrated++
			continue
		}

		if !options.Commit {
			report.Entries = append(report.Entries, *entry)
			continue
		}

		security, created, err := securityForLegacyOrder(order, maker)
		if err != nil {
			return nil, err
		}
		if created {
			report.SecuritiesCreated++
		}
		entry.SecurityCode = security.Code

		posted, err := postBackfillEntry(maker, checker, order, security, *entry)
		if err != nil {
			// One bad order must not abandon the rest: it is reported and the
			// migration carries on, so a run over a hundred portfolios is not
			// undone by one malformed row.
			report.Skipped++
			report.Problems = append(report.Problems, BackfillSkip{
				OrderNumber: order.OrderNumber, OrderID: order.ID,
				Reason: err.Error(),
			})
			continue
		}
		entry.Reference = posted.Reference
		report.Posted++
		report.Entries = append(report.Entries, *entry)
	}

	if options.Commit {
		RecordAudit(maker, AuditModuleAccounting, "Migrated orders into the ledger",
			fmt.Sprintf("%d orders", report.Posted),
			fmt.Sprintf("%d posted, %d already migrated, %d skipped, authorised by %s",
				report.Posted, report.AlreadyMigrated, report.Skipped, checker.Name))
	}
	return report, nil
}

// planBackfillEntry works out what one order would become, and refuses what
// it cannot represent honestly.
func planBackfillEntry(order models.Order) (*BackfillEntry, *BackfillSkip, error) {
	skip := func(reason string) (*BackfillEntry, *BackfillSkip, error) {
		return nil, &BackfillSkip{
			OrderNumber: order.OrderNumber, OrderID: order.ID, Reason: reason,
		}, nil
	}

	if strings.TrimSpace(order.PortfolioID) == "" {
		return skip("The order names no portfolio")
	}
	cost := money.NumericFromFloat(order.Amount).Money()
	if !cost.IsPositive() {
		return skip("The order is for nothing")
	}
	currency := strings.ToUpper(strings.TrimSpace(order.Currency))
	if len(currency) != 3 {
		return skip("The order carries no currency")
	}

	// The trade date: the placement date where the order has one, otherwise
	// the date it was raised. Dating it to today would put a historical
	// position on today's book and make every as-at date before now wrong.
	tradeDate := order.CreatedAt
	if order.PlacementDate != nil {
		parsed, err := time.Parse(dateLayout, normaliseDate(*order.PlacementDate))
		if err == nil {
			tradeDate = parsed
		}
	}
	if tradeDate.IsZero() {
		return skip("The order has neither a placement date nor a creation date")
	}

	return &BackfillEntry{
		OrderNumber: order.OrderNumber,
		OrderID:     order.ID,
		PortfolioID: order.PortfolioID,
		AssetClass:  order.AssetClass,
		Currency:    currency,
		Cost:        cost,
		TradeDate:   tradeDate.Format(dateLayout),
	}, nil, nil
}

// postBackfillEntry writes one migrated holding.
//
// Two legs: the holding at what the order committed, against the legacy
// carry-over suspense account. The cost is exact — it is the order amount —
// which is what the parity report compares. The quantity is the same figure,
// because a legacy order carries no unit count and no security master link:
// for a fixed-deposit placement the principal genuinely is the quantity, and
// for anything priced per unit it is nominal and labelled as such rather than
// invented.
func postBackfillEntry(maker, checker *models.User, order models.Order,
	security *models.Security, entry BackfillEntry) (*models.LedgerTransaction, error) {

	securityID := security.ID
	unitPrice := money.NumericFromInt(1)
	lines := []ledgerLine{
		{
			AccountCode: AccClientInvestments, AccountRole: models.RoleHolding,
			Side: models.SideDebit, ValueDate: entry.TradeDate,
			Currency: entry.Currency, Amount: entry.Cost,
			FXRate: money.NumericFromInt(1), Quantity: entry.Cost,
			SecurityID: &securityID, UnitPrice: &unitPrice,
		},
		{
			AccountCode: AccClientLegacyCarryOver, AccountRole: models.RoleClientCapital,
			Side: models.SideCredit, ValueDate: entry.TradeDate,
			Currency: entry.Currency, Amount: entry.Cost,
			FXRate: money.NumericFromInt(1),
		},
	}

	key := "backfill:order:" + order.ID
	payload := marshalPayload(map[string]any{
		"migrated_from": "orders",
		"order_id":      order.ID,
		"order_number":  order.OrderNumber,
		"asset_class":   order.AssetClass,
		"instrument_id": order.InstrumentID,
		"counterparty":  order.Counterparty,
		"amount":        entry.Cost.StringFixed(money.PresentScale),
	})

	var posted *models.LedgerTransaction
	err := withLedgerTransaction(func(tx *gorm.DB) error {
		var err error
		posted, err = postLedgerTransaction(tx, maker, checker, PostLedgerInput{
			TransactionType: models.LedgerOpeningBalance,
			PortfolioID:     order.PortfolioID,
			SecurityID:      &securityID,
			OrderID:         &order.ID,
			BaseCurrency:    entry.Currency,
			TradeDate:       entry.TradeDate,
			SettlementDate:  entry.TradeDate,
			Narration: fmt.Sprintf("Migrated from %s (%s, %s) — opening position",
				order.OrderNumber, order.AssetClass, order.Counterparty),
			Payload:        payload,
			IdempotencyKey: &key,
			SourceSystem:   "BACKFILL",
			Lines:          lines,
		})
		return err
	})
	return posted, err
}

// securityForLegacyOrder finds or creates the master row a migrated holding
// needs.
//
// Created PENDING, never approved. The instrument exists so the holding can
// name it, and the firm still has to decide whether it belongs in the
// tradeable universe — which is a decision, not a side effect of a migration.
// Every instrument the backfill creates is therefore a worklist item, which
// is the honest outcome of discovering that the legacy book held things
// nobody had ever put on a master.
func securityForLegacyOrder(order models.Order, actor *models.User) (*models.Security, bool, error) {
	code := legacySecurityCode(order)

	var existing models.Security
	err := DB.Where("upper(code) = ?", code).First(&existing).Error
	if err == nil {
		return &existing, false, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, false, err
	}

	assetClass, err := assetClassByName(order.AssetClass)
	if err != nil {
		// The class on the order is free text and may name nothing on the
		// register. Fall back to the code so the migration is not blocked by
		// a label, and leave the instrument for review.
		assetClass, err = assetClassByCode(order.AssetClass)
		if err != nil {
			return nil, false, fmt.Errorf(
				"asset class %q on %s is not on the register", order.AssetClass, order.OrderNumber)
		}
	}

	security := models.Security{
		ID:             uuid.NewString(),
		Code:           code,
		Name:           legacySecurityName(order),
		AssetClassID:   assetClass.ID,
		AssetClassCode: assetClass.Code,
		InstrumentType: legacyInstrumentType(assetClass.Code),
		MarketCode:     models.MarketOTC,
		Currency:       strings.ToUpper(strings.TrimSpace(order.Currency)),
		PriceQuotation: models.QuotationUnit,
		// Carried over, not cleared for trading: see the note above.
		UniverseStatus:  models.UniversePending,
		ShariahStatus:   models.ShariahUnderReview,
		StatusNote:      "Created by the ledger migration from " + order.OrderNumber + "; needs review",
		CreatedByUserID: actor.ID,
		CreatedByName:   actor.Name,
	}
	issuer, err := legacyIssuer(order, actor)
	if err != nil {
		return nil, false, err
	}
	security.IssuerID = issuer.ID

	if err := DB.Create(&security).Error; err != nil {
		return nil, false, err
	}
	RecordAudit(actor, AuditModuleMarketData, "Created a security from the migration",
		security.Code, "From "+order.OrderNumber+"; awaiting universe review")
	return &security, true, nil
}

// legacyIssuer finds or creates the counterparty as an issuer. A placement's
// counterparty is the institution that owes the money, which is what an
// issuer is.
func legacyIssuer(order models.Order, actor *models.User) (*models.Issuer, error) {
	name := strings.TrimSpace(order.Counterparty)
	if name == "" {
		name = "Unidentified (migrated)"
	}

	var issuer models.Issuer
	err := DB.Where("lower(name) = lower(?)", name).First(&issuer).Error
	if err == nil {
		return &issuer, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, err
	}

	issuer = models.Issuer{
		ID: uuid.NewString(), Name: name, CountryCode: "KE", Active: true,
		RelatedPartyNote: "Created by the ledger migration; related-party status not assessed",
		CreatedByUserID:  actor.ID,
	}
	if err := DB.Create(&issuer).Error; err != nil {
		return nil, err
	}
	return &issuer, nil
}

// legacySecurityCode is a stable code for the migrated instrument, so a
// second run finds the same row rather than making another.
func legacySecurityCode(order models.Order) string {
	if instrument := strings.TrimSpace(order.InstrumentID); instrument != "" {
		return strings.ToUpper("LEG-" + sanitiseCode(instrument))
	}
	return strings.ToUpper("LEG-" + order.OrderNumber)
}

func legacySecurityName(order models.Order) string {
	parts := []string{}
	if order.AssetClass != "" {
		parts = append(parts, order.AssetClass)
	}
	if order.Counterparty != "" {
		parts = append(parts, order.Counterparty)
	}
	if len(parts) == 0 {
		return "Migrated holding " + order.OrderNumber
	}
	return strings.Join(parts, " — ") + " (migrated)"
}

func legacyInstrumentType(assetClassCode string) string {
	switch strings.ToUpper(assetClassCode) {
	case "WAKALA_FD":
		return models.InstrumentFixedDeposit
	case "SUKUK":
		return models.InstrumentSukuk
	case "PROPERTY":
		return models.InstrumentProperty
	case "CASH":
		return models.InstrumentCash
	case "PRIVATE_CREDIT":
		return models.InstrumentFixedDeposit
	default:
		return models.InstrumentUnitTrust
	}
}

func sanitiseCode(value string) string {
	var builder strings.Builder
	for _, character := range value {
		switch {
		case character >= 'A' && character <= 'Z',
			character >= 'a' && character <= 'z',
			character >= '0' && character <= '9':
			builder.WriteRune(character)
		case character == '-' || character == '_':
			builder.WriteRune(character)
		}
	}
	code := builder.String()
	if len(code) > 30 {
		code = code[:30]
	}
	return code
}

func alreadyMigrated(orderID string) (bool, error) {
	var count int64
	err := DB.Model(&models.LedgerTransaction{}).
		Where("idempotency_key = ?", "backfill:order:"+orderID).
		Count(&count).Error
	return count > 0, err
}

/* ---- Accepting the legacy balances ------------------------------------- */

// AcceptLegacyOpeningBalances posts the stored portfolio balances into the
// ledger as an opening position.
//
// Deliberately not part of the backfill, and deliberately awkward to reach.
// The backfill reconstructs what the source records support; this asserts
// that the stored figures are right regardless. Doing it makes the parity
// report clean by construction, which means it also ends the report's
// usefulness as evidence — so it is a decision for the business to take once,
// knowingly, and not a step in a migration script.
//
// What it posts, per portfolio: the stored cash balance against the legacy
// carry-over suspense account. Only cash, and only where the ledger derives a
// different figure. Holdings are left to the backfill, which has source
// records behind it.
func AcceptLegacyOpeningBalances(maker, checker *models.User, asOf string,
	portfolioIDs []string, commit bool) (*BackfillReport, error) {

	if maker == nil || checker == nil || maker.ID == checker.ID {
		return nil, Forbidden("Accepting the legacy balances needs two people")
	}
	if len(portfolioIDs) == 0 {
		return nil, BadRequest(
			"Name the portfolios explicitly — this is not an operation to run over the whole book at once")
	}
	if strings.TrimSpace(asOf) == "" {
		asOf = time.Now().Format(dateLayout)
	}
	asOf = normaliseDate(asOf)

	report := &BackfillReport{Committed: commit, RanAt: time.Now()}

	for _, portfolioID := range portfolioIDs {
		var portfolio models.Portfolio
		if err := DB.Where("id = ?", portfolioID).First(&portfolio).Error; err != nil {
			report.Problems = append(report.Problems, BackfillSkip{
				OrderID: portfolioID, Reason: "No such portfolio",
			})
			report.Skipped++
			continue
		}

		currency := strings.ToUpper(strings.TrimSpace(portfolio.Currency))
		if len(currency) != 3 {
			currency = "KES"
		}
		stored := money.NumericFromFloat(portfolio.CashBalance).Money()
		derived, err := settledCash(portfolioID, currency, asOf)
		if err != nil {
			return nil, err
		}
		difference := stored.Sub(derived).Money()
		if difference.IsZero() {
			continue
		}

		entry := BackfillEntry{
			PortfolioID: portfolioID, Currency: currency,
			Cost: difference, TradeDate: asOf,
			AssetClass: "CASH",
		}
		if !commit {
			report.Entries = append(report.Entries, entry)
			continue
		}

		key := "opening:cash:" + portfolioID + ":" + asOf
		cash := ledgerLine{
			AccountCode: AccClientCash, AccountRole: models.RoleCash,
			ValueDate: asOf, Currency: currency, Amount: difference.Abs(),
			FXRate: money.NumericFromInt(1),
		}
		suspense := ledgerLine{
			AccountCode: AccClientLegacyCarryOver, AccountRole: models.RoleClientCapital,
			ValueDate: asOf, Currency: currency, Amount: difference.Abs(),
			FXRate: money.NumericFromInt(1),
		}
		if difference.IsNegative() {
			cash.Side, suspense.Side = models.SideCredit, models.SideDebit
		} else {
			cash.Side, suspense.Side = models.SideDebit, models.SideCredit
		}

		err = withLedgerTransaction(func(tx *gorm.DB) error {
			posted, err := postLedgerTransaction(tx, maker, checker, PostLedgerInput{
				TransactionType: models.LedgerOpeningBalance,
				PortfolioID:     portfolioID,
				BaseCurrency:    currency,
				TradeDate:       asOf, SettlementDate: asOf,
				Narration: "Opening cash accepted from the legacy balance for " + portfolio.Name,
				Payload: marshalPayload(map[string]any{
					"accepted_from": "portfolios.cash_balance",
					"stored":        stored.StringFixed(money.PresentScale),
					"derived":       derived.StringFixed(money.PresentScale),
				}),
				IdempotencyKey: &key,
				SourceSystem:   "OPENING",
				Lines:          []ledgerLine{cash, suspense},
			})
			if err != nil {
				return err
			}
			entry.Reference = posted.Reference
			return nil
		})
		if err != nil {
			report.Skipped++
			report.Problems = append(report.Problems, BackfillSkip{
				OrderID: portfolioID, Reason: err.Error(),
			})
			continue
		}
		report.Posted++
		report.Entries = append(report.Entries, entry)
	}

	if commit {
		RecordAudit(maker, AuditModuleAccounting, "Accepted legacy opening cash balances",
			fmt.Sprintf("%d portfolios", report.Posted),
			"Authorised by "+checker.Name+
				". The parity report no longer evidences the stored cash figures for these portfolios.")
	}
	return report, nil
}
