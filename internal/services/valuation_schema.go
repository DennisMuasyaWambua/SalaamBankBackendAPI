package services

// What the valuation and fee models cannot declare, plus the one backfill
// Sprint 6 needs on a database seeded before it.
//
// Same reasoning as ledger_schema.go and prices_schema.go: the engine is one
// way into these tables and the rules below are the ones a reader of a NAV
// depends on without knowing it.

import (
	"log/slog"

	"fundmanagementbackend/internal/models"
)

func ensureValuationSchema() {
	for _, statement := range valuationSchemaStatements() {
		if err := DB.Exec(statement.sql).Error; err != nil {
			slog.Error("Could not apply a valuation schema rule",
				"rule", statement.name, "error", err)
		}
	}
	backfillFeePayableRole()
}

func valuationSchemaStatements() []schemaStatement {
	return []schemaStatement{
		// One live valuation per portfolio and date. Partial, because the
		// superseded rows are deliberately kept: a client statement printed
		// last month was printed from one of them, and it has to stay
		// readable.
		{"one live valuation per portfolio and date", `
CREATE UNIQUE INDEX IF NOT EXISTS uq_valuation_live
    ON portfolio_valuations (portfolio_id, as_of)
    WHERE status <> 'SUPERSEDED'`},

		// The chain is meaningful one way round only, the same as a price.
		{"only a superseded valuation names its replacement", `
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'ck_valuation_supersede_shape') THEN
        ALTER TABLE portfolio_valuations
            ADD CONSTRAINT ck_valuation_supersede_shape
            CHECK ((status = 'SUPERSEDED') = (superseded_by_valuation_id IS NOT NULL));
    END IF;
END $$`},
		{"a signed-off valuation records who and when", `
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'ck_valuation_finalise_shape') THEN
        ALTER TABLE portfolio_valuations
            ADD CONSTRAINT ck_valuation_finalise_shape
            CHECK ((status <> 'FINAL')
                   OR (finalised_by_user_id IS NOT NULL AND finalised_at IS NOT NULL));
    END IF;
END $$`},
		// The separation, in the database as well as the service. A valuation
		// signed off by whoever ran it is the one state this table must not
		// be able to hold.
		{"a valuation is not signed off by whoever ran it", `
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'ck_valuation_maker_not_checker') THEN
        ALTER TABLE portfolio_valuations
            ADD CONSTRAINT ck_valuation_maker_not_checker
            CHECK (finalised_by_user_id IS NULL
                   OR computed_by_user_id IS NULL
                   OR finalised_by_user_id <> computed_by_user_id);
    END IF;
END $$`},
		// A valuation with no inputs hash cannot be checked against a re-run,
		// which is the whole point of storing one.
		{"a valuation carries its inputs hash", `
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'ck_valuation_inputs_hash') THEN
        ALTER TABLE portfolio_valuations
            ADD CONSTRAINT ck_valuation_inputs_hash CHECK (length(inputs_sha256) = 64);
    END IF;
END $$`},
		// Units and a unit price travel together: a per-unit figure with no
		// units behind it is a number nobody can check.
		{"a unit price has units behind it", `
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'ck_valuation_units_shape') THEN
        ALTER TABLE portfolio_valuations
            ADD CONSTRAINT ck_valuation_units_shape
            CHECK ((units_in_issue IS NULL) = (nav_per_unit IS NULL));
    END IF;
END $$`},

		// Fee terms.
		{"a fee period runs forwards", `
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'ck_fee_terms_period') THEN
        ALTER TABLE mandate_fee_terms
            ADD CONSTRAINT ck_fee_terms_period
            CHECK (effective_to IS NULL OR effective_to >= effective_from);
    END IF;
END $$`},
		{"a fee rate is sane", `
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'ck_fee_terms_rate') THEN
        ALTER TABLE mandate_fee_terms
            ADD CONSTRAINT ck_fee_terms_rate
            CHECK (annual_rate_bps IS NULL
                   OR (annual_rate_bps >= 0 AND annual_rate_bps <= 1000));
    END IF;
END $$`},
		// Each scope names exactly what it is scoped to, and nothing else.
		{"a fee schedule names its scope", `
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'ck_fee_terms_scope') THEN
        ALTER TABLE mandate_fee_terms
            ADD CONSTRAINT ck_fee_terms_scope
            CHECK ((scope = 'FIRM'      AND portfolio_id IS NULL AND fund_id IS NULL)
                OR (scope = 'FUND'      AND portfolio_id IS NULL AND fund_id IS NOT NULL)
                OR (scope = 'PORTFOLIO' AND portfolio_id IS NOT NULL AND fund_id IS NULL));
    END IF;
END $$`},
		// One schedule in force at a time per scope and fee type. Two
		// overlapping schedules would make the resolution order decide what a
		// client is charged.
		{"one open fee schedule per scope", `
CREATE UNIQUE INDEX IF NOT EXISTS uq_fee_terms_open_firm
    ON mandate_fee_terms (fee_type)
    WHERE scope = 'FIRM' AND effective_to IS NULL`},
		{"one open fee schedule per fund", `
CREATE UNIQUE INDEX IF NOT EXISTS uq_fee_terms_open_fund
    ON mandate_fee_terms (fund_id, fee_type)
    WHERE scope = 'FUND' AND effective_to IS NULL`},
		{"one open fee schedule per portfolio", `
CREATE UNIQUE INDEX IF NOT EXISTS uq_fee_terms_open_portfolio
    ON mandate_fee_terms (portfolio_id, fee_type)
    WHERE scope = 'PORTFOLIO' AND effective_to IS NULL`},

		{"a fee accrual never runs backwards", `
DO $$ BEGIN
    IF NOT EXISTS (SELECT 1 FROM pg_constraint WHERE conname = 'ck_fee_state_unsigned') THEN
        ALTER TABLE fee_accrual_states
            ADD CONSTRAINT ck_fee_state_unsigned
            CHECK (cumulative_posted >= 0 AND cumulative_exact >= 0);
    END IF;
END $$`},
	}
}

// backfillFeePayableRole moves C2020 onto ACCRUED_EXPENSE.
//
// The account was seeded as PAYABLE_SETTLEMENT, which the cash derivation
// reads as money owed on an unsettled trade. A fee accrual landing there
// would both understate what a portfolio can spend and be taken off its NAV
// twice — once as an unsettled payable and again as accrued fees. No fee has
// ever been accrued, so this moves an account with no entries behind it; it
// is written as a backfill rather than a seed change because
// EnsureClientChartSeeded leaves an existing row exactly as it found it, on
// purpose, so that a correction an administrator made survives a restart.
func backfillFeePayableRole() {
	result := DB.Model(&models.LedgerAccountDef{}).
		Where("code = ? AND account_role = ?", AccClientFeePayable, models.RolePayableSettlement).
		Update("account_role", models.RoleAccruedExpense)
	if result.Error != nil {
		slog.Error("Could not move the fee payable onto its own role", "error", result.Error)
		return
	}
	if result.RowsAffected > 0 {
		slog.Info("Moved the management fee payable onto ACCRUED_EXPENSE",
			"account", AccClientFeePayable)
		invalidateChartCache()
	}
}
