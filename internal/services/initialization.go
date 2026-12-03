package services

import (
	"fmt"
	"log"
	"log/slog"
	"os"
	"time"

	"fundmanagementbackend/internal/models"

	"github.com/joho/godotenv"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	gormlogger "gorm.io/gorm/logger"
)

var DB *gorm.DB

func LoadConfiguration() {
	// loading environment variables
	err := godotenv.Load()
	if err != nil {
		slog.Error("Error loading .env file")
	}

}

// databaseLogger is the query logger the service runs on.
//
// "Record not found" is an answer, not a fault, and a great deal of this
// package asks questions that expect it: whether the chart of accounts
// already holds a code before seeding it, whether a client has a trust-funds
// account yet, whether a rate was published on a given day. Every one of
// those handles the miss deliberately. GORM's default logger reports each as
// an error regardless, which on this system meant a boot printed a screenful
// of alarming "record not found" lines that all described the seed working
// exactly as intended — and would have buried a real error among them.
//
// Slow queries and genuine failures still log. Only the expected miss is
// quiet.
func databaseLogger() gormlogger.Interface {
	return gormlogger.New(
		log.New(os.Stdout, "\r\n", log.LstdFlags),
		gormlogger.Config{
			SlowThreshold:             200 * time.Millisecond,
			LogLevel:                  gormlogger.Warn,
			IgnoreRecordNotFoundError: true,
			Colorful:                  false,
		},
	)
}

// ConnectToDatabase opens the pool and blocks the boot sequence until it is
// actually reachable, retrying with a short backoff rather than handing a
// broken *gorm.DB to SynchronizeDatabase the moment the very first dial
// fails — a cloud Postgres instance (or the pooler in front of it) is not
// always up the instant this process is, and failing fast on one clear
// error here beats a boot log full of "sql: database is closed" from every
// migration step that follows a connection that never came up.
//
// Exits the process once every attempt is spent: there is nothing useful
// this service can do without its own database, so running on anyway would
// only turn one clear failure into dozens of confusing ones downstream.
func ConnectToDatabase() {
	dsn := os.Getenv("DB_DSN_URL")
	if dsn == "" {
		slog.Error("Database DSN not found in environment variables")
		os.Exit(1)
	}

	const attempts = 5
	var lastErr error
	for attempt := 1; attempt <= attempts; attempt++ {
		db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: databaseLogger()})
		if err == nil {
			sqlDB, pingErr := db.DB()
			if pingErr == nil {
				pingErr = sqlDB.Ping()
			}
			if pingErr == nil {
				// A connection the pool has held idle longer than this is
				// recycled before use rather than trusted — a managed
				// Postgres instance (and any pooler sitting in front of it,
				// like Supabase's Supavisor) commonly drops a connection
				// server-side well before this driver would otherwise
				// notice on its own.
				sqlDB.SetMaxOpenConns(10)
				sqlDB.SetMaxIdleConns(5)
				sqlDB.SetConnMaxLifetime(5 * time.Minute)
				sqlDB.SetConnMaxIdleTime(2 * time.Minute)
				DB = db
				slog.Info("Successfully connected to the database")
				return
			}
			err = pingErr
		}
		lastErr = err
		slog.Error("Could not connect to the database, retrying",
			"attempt", attempt, "of", attempts, "error", err)
		if attempt < attempts {
			time.Sleep(time.Duration(attempt) * 2 * time.Second)
		}
	}
	slog.Error("Giving up connecting to the database", "error", lastErr)
	os.Exit(1)
}

// migrationOrder is every table this system owns, in the order it is
// migrated. The order is the dependency order: a model is listed after
// whatever it references.
//
// Applied one model at a time by SynchronizeDatabase rather than handed to
// AutoMigrate as a batch — see the note there for why that matters.
var migrationOrder = []any{
	&models.User{},
	&models.Role{},
	&models.PasswordResetToken{},
	&models.ClientProfile{},
	&models.Permission{},
	&models.ClientIndividualDetail{},
	&models.ClientCorporateDetail{},
	&models.CorporateBeneficialOwner{},
	&models.ClientBankAccount{},
	&models.KycDocumentChecklist{},
	&models.KycAlert{},
	&models.KycException{},
	&models.ClientConsent{},
	&models.ClientInvestmentObjective{},
	// Risk appetite, the two risk assessments, and the funds module.
	&models.RiskAppetiteVersion{},
	&models.RiskAppetiteLimit{},
	&models.RiskAppetiteMeasurement{},
	&models.ScreeningRecord{},
	&models.ScreeningSubject{},
	&models.ScreeningEvidence{},
	&models.FinancialRiskAssessment{},
	&models.AmlRiskFactor{},
	&models.AmlRiskFactorRule{},
	&models.ClientAmlProfile{},
	&models.ClientAmlAnswer{},
	&models.AmlRiskAssessment{},
	&models.AmlRiskAssessmentRating{},
	&models.AssetClass{},
	&models.AssetClassProfitShare{},
	&models.IPSDocument{},
	&models.IPSAllocationRule{},
	&models.Fund{},
	&models.FundClient{},
	&models.FundAssetClass{},
	&models.FundValuation{},
	&models.FundHolding{},
	&models.PortfolioAssignment{},
	&models.PortfolioAllocationVersion{},
	&models.PortfolioAllocation{},
	&models.Custodian{},
	&models.Portfolio{},
	&models.CustodianCashStatement{},
	&models.CustodianCashStatementLine{},
	&models.IPSMandate{},
	&models.Document{},
	&models.Property{},
	&models.Tenant{},
	&models.Lease{},
	&models.PropertyValuation{},
	&models.Order{},
	&models.ApprovalRequest{},
	&models.LedgerAccount{},
	&models.Transaction{},
	&models.JournalEntry{},
	&models.SystemSetting{},
	// A client's historical position captured as a batch of balanced lines
	// — after Transaction/JournalEntry, which PostOpeningBalanceBatch posts
	// each line through.
	&models.OpeningBalanceBatch{},
	&models.OpeningBalanceLine{},
	// Client onboarding — after Transaction/JournalEntry/Order/Property,
	// which ApproveOnboardingBatch posts through and promotes holdings into.
	&models.ClientOnboardingBatch{},
	&models.ClientHolding{},
	&models.ClientOnboardingLine{},
	&models.ClientOnboardingAcknowledgement{},
	&models.Invoice{},
	&models.Bill{},
	&models.Notification{},
	&models.AuditLog{},
	&models.ExchangeRate{},
	&models.CMAReport{},
	&models.CMAReportLine{},
	&models.CMAReturnType{},
	&models.CMAReturnObligation{},
	&models.ContractNote{},
	&models.ModelPortfolio{},
	&models.ModelAllocation{},
	&models.Complaint{},
	&models.ComplaintUpdate{},
	&models.ConflictOfInterest{},
	&models.Issuer{},
	&models.Security{},
	// The special fund monthly schedule: the rates a fund is worked out
	// under, and the month-by-month profit and market value recorded
	// against it. Neither can be derived from the placement — the fund
	// manager declares both — so both are stored.
	&models.SpecialFundSettings{},
	&models.SpecialFundMonth{},
	&models.HolidayCalendar{},
	&models.HolidayDate{},
	&models.SettlementRule{},
	// The client-portfolio ledger. Its chart first, then the entries, then
	// the staging the entries are approved through.
	&models.LedgerAccountDef{},
	&models.LedgerTransaction{},
	&models.TransactionLine{},
	&models.TransactionDraft{},
	&models.TransactionDraftVersion{},
	&models.APIIdempotencyKey{},
	&models.PositionSnapshot{},
	&models.PositionDivergence{},
	&models.ClientCashFlow{},
	&models.PortfolioCashAccount{},
	&models.AccrualState{},
	&models.ExpectedIncomeItem{},
	// The price master. After Security, which a price points at, and before
	// nothing in particular — valuation reads it but owns no tables yet.
	&models.Price{},
	&models.PriceStalenessRule{},
	&models.PriceOverrideRequest{},
	&models.Benchmark{},
	&models.BenchmarkLevel{},
	// Valuation, and the fee terms its NAV is struck after. After prices,
	// which a valuation line points at.
	&models.MandateFeeTerms{},
	&models.MandateFeeTier{},
	&models.FeeAccrualState{},
	&models.PortfolioValuation{},
	&models.PortfolioValuationLine{},
	// The day lock, and the two registers its gates read. The lock table
	// first: the gate results reference its dates, and the write guard reads
	// it on every posted line.
	&models.DayLock{},
	&models.DayCloseGateResult{},
	&models.DayReopenRequest{},
	&models.BankStatement{},
	&models.BankStatementLine{},
	&models.Reconciliation{},
	&models.ReconciliationBreak{},
	&models.MandateRule{},
	&models.MandateBreach{},
	// Pre-trade checks and the suitability matrix they read -- Sprint 8.
	// After securities and mandate rules, which a check points at and
	// measures against.
	&models.SuitabilityRule{},
	&models.PreTradeCheck{},
}

func SynchronizeDatabase() {
	// One model at a time, in the order declared above, rather than a single
	// AutoMigrate call over the whole list.
	//
	// GORM reorders a batch by the dependencies it can infer, and on an empty
	// database that reordering puts a table before one it references:
	// AutoMigrate(everything...) fails with `relation "portfolios" does not
	// exist`, and because the first error aborts the entire call, nothing at
	// all is created — a brand-new deployment could not be migrated. Applied
	// in the declared order each model migrates cleanly, bringing its own
	// relations with it, which is also more predictable than a sort this
	// codebase does not control.
	//
	// For a database that already holds the tables nothing changes: each call
	// adds whatever columns and indexes are missing, and the order is
	// immaterial. A failure is logged against the model that caused it and
	// the rest still run, so one bad table no longer hides the other sixty.
	failed := 0
	for _, model := range migrationOrder {
		if err := DB.AutoMigrate(model); err != nil {
			failed++
			slog.Error("Failed to synchronize a table",
				"model", fmt.Sprintf("%T", model), "error", err)
		}
	}
	if failed > 0 {
		slog.Error("Some tables could not be synchronized", "tables", failed)
	}
	tidyClientIdentifiers()
	MigrateLegacyOnboardingStages()
	backfillPortfolioStatus()
	backfillOnboardingStage()
	backfillClientOrigin()
	ensureClientNumberSequence()
	backfillClientNumbers()
	ensureOrderNumberSequence()
	backfillOrderNumbers()
	ensureGovernanceSequences()
	EnsureBusinessCalendarSeeded()
	EnsureSettlementRulesSeeded()
	// The six returns the Licensing Regulations 2025 (reg 40) list, so a
	// filing window a future amendment changes is a row edited, not a
	// deploy.
	EnsureCMAReturnTypesSeeded()
	EnsureClientChartSeeded()
	// Everything the models cannot declare: the balance trigger, the
	// immutability guards and the partial unique indexes. Applied after
	// AutoMigrate, because it depends on the tables being there.
	ensureLedgerSchema()
	// The same for the price master: one active price per security, date and
	// type, and the separation on an override.
	ensurePriceSchema()
	EnsureStalenessRulesSeeded()
	// One live valuation per portfolio and date, the fee-schedule shape
	// rules, and the one-off move of the fee payable onto its own role.
	ensureValuationSchema()
	// The day lock's trigger — which is what actually refuses a backdated
	// write — plus the shape rules behind the reconciliation and mandate
	// registers.
	ensureDayCloseSchema()
	ensureJournalSchema()
	backfillJournalLineDimensions()
	EnsureMandateRulesSeeded()
	// The pre-trade check's own reference sequence and shape rules, and the
	// suitability matrix's starting cells.
	ensurePreTradeSchema()
	EnsureSuitabilityMatrixSeeded()
	// A profit-share proposal's status enum, percentage range and month shape.
	ensureAssetClassProfitShareSchema()
	// A forecast now hangs off an order rather than a security, so the
	// column that used to demand one has to let go.
	ensureExpectedIncomeSchema()
	backfillPropertyReferences()
	slog.Info("Migrations applied successfully!")
}

// backfillPropertyReferences gives every property registered before the
// register carried a reference one of its own, oldest first, so PROP-0001
// is the first property the firm bought rather than whichever row a query
// happens to return first.
func backfillPropertyReferences() {
	var propertyIDs []string
	if err := DB.Model(&models.Property{}).
		Where("reference IS NULL OR reference = ''").
		Order("created_at ASC").
		Pluck("id", &propertyIDs).Error; err != nil {
		slog.Error("Failed to find properties needing a reference", "error", err)
		return
	}
	for _, propertyID := range propertyIDs {
		reference, err := nextPropertyReference()
		if err != nil {
			slog.Error("Failed to draw a property reference", "error", err)
			return
		}
		if err := DB.Model(&models.Property{}).Where("id = ?", propertyID).
			Update("reference", reference).Error; err != nil {
			slog.Error("Failed to backfill property reference", "property_id", propertyID, "error", err)
		}
	}
	if len(propertyIDs) > 0 {
		slog.Info("Backfilled property references", "properties", len(propertyIDs))
	}
}

// ensureClientNumberSequence creates the sequence CreateClient draws from to
// assign each new client its human-readable number. A plain SQL sequence
// rather than "SELECT MAX + 1": two staff onboarding a client at the same
// moment can never be handed the same number.
func ensureClientNumberSequence() {
	if err := DB.Exec(`CREATE SEQUENCE IF NOT EXISTS client_number_seq START 1`).Error; err != nil {
		slog.Error("Failed to create client_number_seq", "error", err)
	}
}

// nextClientNumber draws the next value and formats it the way every client
// number is shown: "CL-000001".
func nextClientNumber(tx *gorm.DB) (string, error) {
	var next int64
	if err := tx.Raw(`SELECT nextval('client_number_seq')`).Scan(&next).Error; err != nil {
		return "", err
	}
	return fmt.Sprintf("CL-%06d", next), nil
}

// backfillClientNumbers gives every client that predates this field a number,
// oldest first, so the register reads in the order clients were actually
// taken on rather than however they happen to come back from a query.
func backfillClientNumbers() {
	var clientIDs []string
	if err := DB.Model(&models.ClientProfile{}).
		Where("client_number IS NULL OR client_number = ''").
		Order("created_at ASC").
		Pluck("client_id", &clientIDs).Error; err != nil {
		slog.Error("Failed to find clients needing a client number", "error", err)
		return
	}
	for _, clientID := range clientIDs {
		number, err := nextClientNumber(DB)
		if err != nil {
			slog.Error("Failed to draw a client number", "error", err)
			return
		}
		if err := DB.Model(&models.ClientProfile{}).Where("client_id = ?", clientID).
			Update("client_number", number).Error; err != nil {
			slog.Error("Failed to backfill client number", "client_id", clientID, "error", err)
		}
	}
	if len(clientIDs) > 0 {
		slog.Info("Backfilled client numbers", "clients", len(clientIDs))
	}
}

// ensureOrderNumberSequence creates the sequence an order draws its
// human-readable number from, on the same reasoning as
// ensureClientNumberSequence: a plain SQL sequence rather than "SELECT MAX +
// 1", so two desks raising an order at the same moment can never be handed
// the same number.
func ensureOrderNumberSequence() {
	if err := DB.Exec(`CREATE SEQUENCE IF NOT EXISTS order_number_seq START 1`).Error; err != nil {
		slog.Error("Failed to create order_number_seq", "error", err)
	}
}

// ensureGovernanceSequences does the same for the complaints and conflicts
// registers. Separate sequences, because the two registers are numbered
// independently and a shared one would leave gaps in both.
func ensureGovernanceSequences() {
	for _, sequence := range []string{
		"complaint_reference_seq", "conflict_reference_seq",
		// A contract note is numbered on its own sequence for the same
		// reason: notes and complaints are counted independently, and a
		// shared sequence would leave gaps in both.
		"contract_note_reference_seq",
	} {
		if err := DB.Exec(`CREATE SEQUENCE IF NOT EXISTS ` + sequence + ` START 1`).Error; err != nil {
			slog.Error("Failed to create a governance reference sequence",
				"sequence", sequence, "error", err)
		}
	}
}

// nextOrderNumber draws the next value and formats it the way every order
// is shown on the blotter: "ODR000001".
func nextOrderNumber(tx *gorm.DB) (string, error) {
	var next int64
	if err := tx.Raw(`SELECT nextval('order_number_seq')`).Scan(&next).Error; err != nil {
		return "", err
	}
	return fmt.Sprintf("ODR%06d", next), nil
}

// nextGovernanceReference draws the next value of a register's own sequence
// and formats it the way the register reads it out: "CMP000001", "COI000001".
// A sequence rather than a count, for the same reason order numbers use one —
// two desks logging at the same moment can never be handed the same
// reference, and a sequence does not go backwards when an entry is withdrawn.
func nextGovernanceReference(tx *gorm.DB, sequence, prefix string) (string, error) {
	var next int64
	if err := tx.Raw(`SELECT nextval(?)`, sequence).Scan(&next).Error; err != nil {
		return "", err
	}
	return fmt.Sprintf("%s%06d", prefix, next), nil
}

// backfillOrderNumbers gives every order that predates this field a number,
// oldest first, so the blotter reads in the order orders were actually
// raised rather than however they happen to come back from a query.
func backfillOrderNumbers() {
	var orderIDs []string
	if err := DB.Model(&models.Order{}).
		Where("order_number IS NULL OR order_number = ''").
		Order("created_at ASC").
		Pluck("id", &orderIDs).Error; err != nil {
		slog.Error("Failed to find orders needing an order number", "error", err)
		return
	}
	for _, orderID := range orderIDs {
		number, err := nextOrderNumber(DB)
		if err != nil {
			slog.Error("Failed to draw an order number", "error", err)
			return
		}
		if err := DB.Model(&models.Order{}).Where("id = ?", orderID).
			Update("order_number", number).Error; err != nil {
			slog.Error("Failed to backfill order number", "order_id", orderID, "error", err)
		}
	}
	if len(orderIDs) > 0 {
		slog.Info("Backfilled order numbers", "orders", len(orderIDs))
	}
}

// BackfillMissingAmlAssessments computes an AML/CFT/CPF assessment for any
// client already past capture that has none on file at all.
//
// A client's assessment is meant to always exist by the time their file
// reaches the risk desk — recomputed on every save, and ensured again at
// submission. A client captured before either of those existed, or
// otherwise never resaved since, can reach the risk desk with nothing on
// file regardless; see ensureAmlAssessmentSubmitted for the submission-time
// fix. This is the other half of it: a client already sitting past capture
// when that fix lands has to be caught up once, which submission alone will
// not do for a file that already passed through it.
//
// Safe to run on every boot: it only touches a client genuinely missing an
// assessment, and does nothing once every such client has been caught up.
// Attributed to no one in particular — the computation a save would have
// triggered, run late by the system rather than by whoever happened to be
// signed in when the gap was finally closed.
func BackfillMissingAmlAssessments() {
	var clientIDs []string
	err := DB.Model(&models.ClientProfile{}).
		Where("onboarding_stage IN ?", []string{OnboardingRiskReview, OnboardingLegalApproval, OnboardingActive}).
		Where("client_id NOT IN (SELECT client_id FROM aml_risk_assessments)").
		Pluck("client_id", &clientIDs).Error
	if err != nil {
		slog.Error("Failed to find clients missing an AML assessment", "error", err)
		return
	}
	if len(clientIDs) == 0 {
		return
	}

	system := &models.User{Name: "System"}
	caughtUp := 0
	for _, clientID := range clientIDs {
		if _, err := RecomputeAmlAssessment(system, clientID); err != nil {
			slog.Error("Failed to backfill a missing AML assessment", "client_id", clientID, "error", err)
			continue
		}
		caughtUp++
	}
	if caughtUp > 0 {
		slog.Info("Backfilled missing AML assessments", "clients", caughtUp)
	}
}

// tidyClientIdentifiers finishes what AutoMigrate leaves alone on the client
// detail tables. The KRA PIN, ID number and registration number sit under a
// unique index, and a client onboarded before one was known used to be stored
// as "" — so the second such client was refused as a duplicate. Those blanks
// become NULL, which the index ignores. The tables also carry a kr_api_n
// column from before the PIN column was named explicitly; nothing reads or
// writes it, and its own unique index would trip the same way, so it goes.
func tidyClientIdentifiers() {
	tables := map[string][]string{
		"client_individual_details": {"kra_pin", "id_passport_number"},
		"client_corporate_details":  {"kra_pin", "registration_number"},
	}
	for table, columns := range tables {
		for _, column := range columns {
			if err := DB.Exec("UPDATE " + table + " SET " + column + " = NULL WHERE " + column + " = ''").Error; err != nil {
				slog.Error("Failed to null blank client identifiers", "table", table, "column", column, "error", err)
			}
		}
		if DB.Migrator().HasColumn(table, "kr_api_n") {
			if err := DB.Exec("ALTER TABLE " + table + " DROP COLUMN kr_api_n").Error; err != nil {
				slog.Error("Failed to drop stale kr_api_n column", "table", table, "error", err)
			}
		}
	}
}

// backfillPortfolioStatus gives portfolios that predate the gate a status and
// a placement, so the register and the wizard read them the same way as new
// ones. A portfolio created before there was a gate is taken as active.
func backfillPortfolioStatus() {
	if err := DB.Exec(`UPDATE portfolios SET status = ? WHERE status IS NULL OR status = ''`,
		PortfolioActive).Error; err != nil {
		slog.Error("Failed to backfill portfolio status", "error", err)
	}
	if err := DB.Exec(`UPDATE portfolios SET placement_amount = aum
		WHERE (placement_amount IS NULL OR placement_amount = 0) AND aum > 0`).Error; err != nil {
		slog.Error("Failed to backfill portfolio placement", "error", err)
	}
	if err := DB.Exec(`UPDATE portfolios SET currency = 'USD' WHERE currency IS NULL OR currency = ''`).Error; err != nil {
		slog.Error("Failed to backfill portfolio currency", "error", err)
	}
	migrateCurrencyColumnDefaultsToUSD()
	// Clients carry an unassessed rating until a screening or an assessment
	// says otherwise.
	for _, column := range []string{"compliance_risk_rating", "financial_risk_rating", "overall_risk_rating"} {
		if err := DB.Exec(`UPDATE client_profiles SET `+column+` = ? WHERE `+column+` IS NULL OR `+column+` = ''`,
			RatingUnassessed).Error; err != nil {
			slog.Error("Failed to backfill client rating", "column", column, "error", err)
		}
	}
}

// migrateCurrencyColumnDefaultsToUSD moves every currency column's own
// default from the shilling to the dollar, now that the dollar is the
// currency the book is kept in.
//
// GORM's AutoMigrate adds a column it does not find, but it does not alter
// one it does — so changing the struct tag above only sets the right default
// on a column this creates fresh. A column already sitting in a database
// from before this change keeps its old default until told otherwise, which
// is what this does: it runs on every boot, and setting a default that is
// already set is a no-op, so it costs nothing to run again.
//
// This changes what a future row defaults to if its currency is left
// unstated. It touches no row already on file — a placement genuinely made
// in shillings stays recorded in shillings; only a blank going forward reads
// USD instead of KES.
func migrateCurrencyColumnDefaultsToUSD() {
	columns := []struct{ Table, Column string }{
		{"orders", "currency"},
		{"portfolios", "currency"},
		{"transactions", "currency"},
		{"journal_entries", "currency"},
		{"invoices", "currency"},
		{"bills", "currency"},
		{"financial_risk_assessments", "currency"},
		{"funds", "base_currency"},
		{"fund_holdings", "currency"},
	}
	for _, column := range columns {
		stmt := fmt.Sprintf(`ALTER TABLE %s ALTER COLUMN %s SET DEFAULT 'USD'`, column.Table, column.Column)
		if err := DB.Exec(stmt).Error; err != nil {
			slog.Error("Failed to move a currency column's default to USD",
				"table", column.Table, "column", column.Column, "error", err)
		}
	}
}

// backfillOnboardingStage places clients who predate the onboarding process
// at the stage their outcome implies, so the pipeline reads the existing book
// correctly rather than showing everyone as freshly captured.
//
// A client already on the books is finished, however they got there; a
// declined one ended at the decision; a suspended one was active once and is
// suspended from that. Everything still pending is with the officer, which is
// where an unfinished file belongs.
// It corrects a contradiction rather than filling a blank: the column carries
// a default, so every existing row already reads CAPTURE by the time this
// runs, and a client who is on the books reading "with the onboarding officer"
// is the thing to put right. A client still pending is left where they are —
// CAPTURE is correct for a fresh file, and one already part-way through the
// process must not be dragged back to the start by a restart.
func backfillOnboardingStage() {
	settled := map[string][]string{
		// On the books, however they got there: the process is behind them.
		OnboardingActive: {StatusActive, StatusSuspended},
		// Declined: the process ended at the decision.
		OnboardingRejected: {StatusRejected},
	}
	for stage, statuses := range settled {
		if err := DB.Exec(`UPDATE client_profiles SET onboarding_stage = ?
			WHERE onboarding_status IN ? AND onboarding_stage <> ?`,
			stage, statuses, stage).Error; err != nil {
			slog.Error("Failed to backfill onboarding stage", "stage", stage, "error", err)
		}
	}
	// A row that somehow carries no stage at all still needs one to sit at.
	if err := DB.Exec(`UPDATE client_profiles SET onboarding_stage = ?
		WHERE onboarding_stage IS NULL OR onboarding_stage = ''`, OnboardingCapture).Error; err != nil {
		slog.Error("Failed to backfill remaining onboarding stages", "error", err)
	}
}

// backfillClientOrigin classifies the existing book as domestic or foreign.
//
// The column defaults to LOCAL, which is deliberate: every client already on
// the book was captured under a checklist that asked for a KRA PIN, so
// treating them as local leaves their files exactly as they are. The one
// correction is the individual who was recorded as a foreign national — they
// were being held to a Kenyan tax registration they have no way to obtain,
// and reading their origin off the residency already on file puts that right.
func backfillClientOrigin() {
	if err := DB.Exec(`UPDATE client_profiles SET client_origin = ?
		WHERE client_origin <> ?
		  AND client_id IN (SELECT client_id FROM client_individual_details WHERE residency_status = ?)`,
		OriginForeign, OriginForeign, ResidencyForeignNational).Error; err != nil {
		slog.Error("Failed to backfill foreign client origin", "error", err)
	}
	if err := DB.Exec(`UPDATE client_profiles SET client_origin = ?
		WHERE client_origin IS NULL OR client_origin = ''`, OriginLocal).Error; err != nil {
		slog.Error("Failed to backfill remaining client origins", "error", err)
	}
}

func SeedRolesAndUser() {
	roles := []models.Role{
		{Name: "RISK"},
		{Name: "ADMIN"},
		{Name: "ACCOUNT"},
		{Name: "FINANCE MANAGER"},
		{Name: "LEGAL"},
		{Name: "DIRECTOR"},
		{Name: "DEFAULT USER"},
		{Name: "CEO"},
		{Name: RolePortfolioManager},
		{Name: RolePortfolioUser},
		{Name: RoleOnboardingClerk},
		{Name: RoleSeniorRiskOfficer},
	}

	for _, role := range roles {
		if err := DB.Where("name = ?", role.Name).FirstOrCreate(&role).Error; err != nil {
			slog.Error("Failed to seed role", "role", role.Name, "error", err)
			return
		}
	}

	slog.Info("Roles seeded successfully")
}
